package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot memory upkeep and version history (design 2026-12-23 section 6.3).
// Upkeep is a server-side, tool-less maintenance pass: it only summarises,
// merges duplicates (exact and semantic), resolves conflicts, decays stale
// confidence, cleans low-value entries and expires run-scoped memories. It
// can never invoke tools, change permissions or hard-delete memory rows, and
// it never touches Owner-protected core memories or user-scope memories
// (user memories require explicit Owner confirmation). Every state change
// records a full before/after snapshot version with a diff; Undo restores the
// previous state by creating a NEW version, never deleting history.

const (
	BotMemoryVersionKindUpkeep = "upkeep"
	BotMemoryVersionKindUndo   = "undo"

	BotMemoryVersionStatusApplied = "applied"
	BotMemoryVersionStatusFailed  = "failed"

	BotMemoryUpkeepSource     = "memory_upkeep"
	BotMemoryUpkeepUndoSource = "memory_upkeep_undo"

	BotMemoryActorBot   = "bot"
	BotMemoryActorOwner = "owner"

	botMemorySnapshotRev = 2

	// BotMemorySnapshotRev marks snapshots that carry the full restorable row
	// state (source fields, expiry, deletion and supersession). Older snapshots
	// only restore maintenance flags.
	BotMemorySnapshotRev = botMemorySnapshotRev

	// botMemoryUpkeepLeaseTTL bounds how long a crashed instance can block
	// upkeep for a Bot. A live holder renews at a third of the TTL.
	botMemoryUpkeepLeaseTTL = 2 * time.Minute
)

var (
	ErrBotMemoryVersionNotFound = errors.New("bot memory version not found")
	ErrBotMemoryVersionConflict = errors.New("bot memory version is not the latest")
	ErrBotMemoryActorInvalid    = errors.New("invalid bot memory actor")
	ErrBotMemoryUpkeepLocked    = errors.New("bot memory upkeep is already in progress")
)

// BotMemoryUpkeepConfig tunes the deterministic maintenance heuristics. Zero
// values fall back to the defaults when the config is installed via
// SetUpkeepConfig; NewBotMemoryService installs DefaultBotMemoryUpkeepConfig.
type BotMemoryUpkeepConfig struct {
	DecayAfter        time.Duration
	DecayFactor       float64
	MinConfidence     float64
	LowValueThreshold float64
	LowValueIdle      time.Duration
	RunMemoryMaxAge   time.Duration
	SemanticThreshold float64
	LLMTimeout        time.Duration
	LLMMaxMemories    int
}

func DefaultBotMemoryUpkeepConfig() BotMemoryUpkeepConfig {
	return BotMemoryUpkeepConfig{
		DecayAfter:        30 * 24 * time.Hour,
		DecayFactor:       0.9,
		MinConfidence:     0.05,
		LowValueThreshold: 0.15,
		LowValueIdle:      90 * 24 * time.Hour,
		RunMemoryMaxAge:   7 * 24 * time.Hour,
		SemanticThreshold: 0.85,
		LLMTimeout:        30 * time.Second,
		LLMMaxMemories:    200,
	}
}

func (c BotMemoryUpkeepConfig) withDefaults() BotMemoryUpkeepConfig {
	d := DefaultBotMemoryUpkeepConfig()
	if c.DecayAfter <= 0 {
		c.DecayAfter = d.DecayAfter
	}
	if c.DecayFactor <= 0 || c.DecayFactor > 1 {
		c.DecayFactor = d.DecayFactor
	}
	if c.MinConfidence < 0 || c.MinConfidence > 1 {
		c.MinConfidence = d.MinConfidence
	}
	if c.LowValueThreshold <= 0 || c.LowValueThreshold > 1 {
		c.LowValueThreshold = d.LowValueThreshold
	}
	if c.LowValueIdle <= 0 {
		c.LowValueIdle = d.LowValueIdle
	}
	if c.RunMemoryMaxAge <= 0 {
		c.RunMemoryMaxAge = d.RunMemoryMaxAge
	}
	if c.SemanticThreshold <= 0 || c.SemanticThreshold > 1 {
		c.SemanticThreshold = d.SemanticThreshold
	}
	if c.LLMTimeout <= 0 {
		c.LLMTimeout = d.LLMTimeout
	}
	if c.LLMMaxMemories <= 0 {
		c.LLMMaxMemories = d.LLMMaxMemories
	}
	return c
}

// SetUpkeepLLM installs the optional model-backed analysis hook. When nil (or
// when the hook returns an error), upkeep falls back to deterministic
// maintenance without failing the pass.
func (s *BotMemoryService) SetUpkeepLLM(llm BotMemoryUpkeepLLM) {
	if s == nil {
		return
	}
	s.upkeepLLM = llm
}

// SetUpkeepConfig overrides upkeep thresholds. Zero fields keep defaults.
func (s *BotMemoryService) SetUpkeepConfig(cfg BotMemoryUpkeepConfig) {
	if s == nil {
		return
	}
	s.upkeepConfig = cfg.withDefaults()
}

// BotMemorySnapshotEntry is one memory row captured in a version snapshot.
type BotMemorySnapshotEntry struct {
	ID            int64      `json:"id"`
	Scope         string     `json:"scope"`
	ScopeID       int64      `json:"scope_id"`
	Kind          string     `json:"kind"`
	Content       string     `json:"content"`
	Confidence    float64    `json:"confidence"`
	Version       int64      `json:"version"`
	SourceType    string     `json:"source_type,omitempty"`
	SourceRef     string     `json:"source_ref,omitempty"`
	CredentialRef string     `json:"credential_ref,omitempty"`
	LastUsedAt    *time.Time `json:"last_used_at,omitempty"`
	SupersededBy  *int64     `json:"superseded_by,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	ExpiredAt     *time.Time `json:"expired_at,omitempty"`
	DeletedAt     *time.Time `json:"deleted_at,omitempty"`
	SnapshotRev   int        `json:"snapshot_rev,omitempty"`
}

// BotMemoryUpkeepResult summarizes one upkeep or undo pass. Version and
// AuditEvent are only set when a state change was recorded.
type BotMemoryUpkeepResult struct {
	Changed        bool                    `json:"changed"`
	Scanned        int                     `json:"scanned"`
	Expired        int                     `json:"expired"`
	RunExpired     int                     `json:"run_expired"`
	Merged         int                     `json:"merged"`
	SemanticMerged int                     `json:"semantic_merged"`
	Summarized     int                     `json:"summarized"`
	Conflicts      int                     `json:"conflicts"`
	Decayed        int                     `json:"decayed"`
	Cleaned        int                     `json:"cleaned"`
	Restored       int                     `json:"restored"`
	Skipped        int                     `json:"skipped"`
	LeaseSkipped   bool                    `json:"lease_skipped,omitempty"`
	Active         int                     `json:"active"`
	LLMUsed        bool                    `json:"llm_used"`
	Fallback       bool                    `json:"fallback"`
	LLMSummary     string                  `json:"llm_summary,omitempty"`
	Summary        string                  `json:"summary"`
	Version        *store.BotMemoryVersion `json:"version,omitempty"`
	AuditEvent     *store.BotAuditEvent    `json:"audit_event,omitempty"`
}

// BotMemoryVersionDiff exposes the stored diff and snapshots of one version.
type BotMemoryVersionDiff struct {
	VersionID      int64                    `json:"version_id"`
	Version        int64                    `json:"version"`
	Kind           string                   `json:"kind"`
	Summary        string                   `json:"summary"`
	Diff           string                   `json:"diff"`
	BeforeSnapshot []BotMemorySnapshotEntry `json:"before_snapshot"`
	AfterSnapshot  []BotMemorySnapshotEntry `json:"after_snapshot"`
}

func botMemorySnapshot(m store.BotMemory) BotMemorySnapshotEntry {
	e := BotMemorySnapshotEntry{
		ID:            m.ID,
		Scope:         m.Scope,
		ScopeID:       m.ScopeID,
		Kind:          m.Kind,
		Content:       m.Content,
		Confidence:    m.Confidence,
		Version:       m.Version,
		SourceType:    m.SourceType,
		SourceRef:     m.SourceRef,
		CredentialRef: m.CredentialRef,
		SnapshotRev:   botMemorySnapshotRev,
	}
	if m.LastUsedAt.Valid {
		t := m.LastUsedAt.Time
		e.LastUsedAt = &t
	}
	if m.SupersededBy.Valid {
		v := m.SupersededBy.Int64
		e.SupersededBy = &v
	}
	if m.ExpiresAt.Valid {
		t := m.ExpiresAt.Time
		e.ExpiresAt = &t
	}
	if m.ExpiredAt.Valid {
		t := m.ExpiredAt.Time
		e.ExpiredAt = &t
	}
	if m.DeletedAt.Valid {
		t := m.DeletedAt.Time
		e.DeletedAt = &t
	}
	return e
}

func botMemorySnapshots(rows []store.BotMemory) []BotMemorySnapshotEntry {
	out := make([]BotMemorySnapshotEntry, 0, len(rows))
	for _, m := range rows {
		out = append(out, botMemorySnapshot(m))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func encodeBotMemorySnapshot(entries []BotMemorySnapshotEntry) string {
	sorted := append([]BotMemorySnapshotEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	b, err := json.Marshal(sorted)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// ParseBotMemorySnapshot decodes a stored snapshot. Invalid or empty JSON
// yields an empty slice so API responses stay well-formed.
func ParseBotMemorySnapshot(raw string) []BotMemorySnapshotEntry {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return []BotMemorySnapshotEntry{}
	}
	var entries []BotMemorySnapshotEntry
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		return []BotMemorySnapshotEntry{}
	}
	if entries == nil {
		return []BotMemorySnapshotEntry{}
	}
	return entries
}

func renderBotMemorySnapshot(entries []BotMemorySnapshotEntry) string {
	sorted := append([]BotMemorySnapshotEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	var sb strings.Builder
	for _, e := range sorted {
		status := "active"
		switch {
		case e.DeletedAt != nil:
			status = "deleted"
		case e.SupersededBy != nil:
			status = fmt.Sprintf("superseded_by=%d", *e.SupersededBy)
		case e.ExpiredAt != nil:
			status = "expired"
		}
		fmt.Fprintf(&sb, "memory %d scope=%s:%d kind=%s status=%s confidence=%.2f",
			e.ID, e.Scope, e.ScopeID, e.Kind, status, e.Confidence)
		if e.ExpiresAt != nil {
			fmt.Fprintf(&sb, " expires_at=%s", e.ExpiresAt.UTC().Format(time.RFC3339))
		}
		if e.SourceType != "" {
			fmt.Fprintf(&sb, " source=%s", e.SourceType)
		}
		if e.SourceRef != "" {
			fmt.Fprintf(&sb, " source_ref=%s", e.SourceRef)
		}
		sb.WriteString("\n")
		content := strings.ReplaceAll(e.Content, "\n", "\n  ")
		fmt.Fprintf(&sb, "  %s\n", content)
	}
	return sb.String()
}

func renderBotMemoryDiff(before, after []BotMemorySnapshotEntry) string {
	return computeBotAssetDiff(renderBotMemorySnapshot(before), renderBotMemorySnapshot(after))
}

func nullInt64FromPtr(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func sameNullInt64(a, b sql.NullInt64) bool {
	if a.Valid != b.Valid {
		return false
	}
	return !a.Valid || a.Int64 == b.Int64
}

func sameNullTime(a, b sql.NullTime) bool {
	if a.Valid != b.Valid {
		return false
	}
	if !a.Valid {
		return true
	}
	return a.Time.Equal(b.Time)
}

func countActiveBotMemories(rows []store.BotMemory, now time.Time) int {
	n := 0
	for _, m := range rows {
		if botMemoryActive(m, now) {
			n++
		}
	}
	return n
}

func preferMemoryKeeper(a, b store.BotMemory) bool {
	at := EffectiveBotMemoryTrust(a) == BotMemoryTrustTrusted
	bt := EffectiveBotMemoryTrust(b) == BotMemoryTrustTrusted
	if at != bt {
		return at
	}
	if a.Confidence != b.Confidence {
		return a.Confidence > b.Confidence
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	return a.ID > b.ID
}

// botMemoryEligibleForMaintenance reports whether upkeep may auto-modify a
// row. Core memories are Owner-protected and user-scope memories require
// explicit Owner confirmation, so both are always excluded.
func botMemoryEligibleForMaintenance(m store.BotMemory, now time.Time) bool {
	return m.Kind != BotMemoryKindCore && m.Scope != BotMemoryScopeUser && botMemoryActive(m, now)
}

func botMemoryIdleSince(m store.BotMemory) time.Time {
	ref := m.UpdatedAt
	if m.LastUsedAt.Valid && m.LastUsedAt.Time.After(ref) {
		ref = m.LastUsedAt.Time
	}
	if ref.IsZero() && !m.CreatedAt.IsZero() {
		ref = m.CreatedAt
	}
	return ref
}

func botMemoryRunExpired(ctx context.Context, qtx *store.Queries, botID int64, m store.BotMemory, now time.Time, maxAge time.Duration) bool {
	run, err := qtx.GetSessionRun(ctx, m.ScopeID)
	if errors.Is(err, sql.ErrNoRows) {
		return true
	}
	if err != nil {
		return false
	}
	if nullInt64Value(run.BotID) != botID {
		return true
	}
	switch run.Status {
	case "done", "failed", "cancelled":
		return true
	}
	if run.FinishedAt.Valid && !run.FinishedAt.Time.Add(maxAge).After(now) {
		return true
	}
	if !m.CreatedAt.IsZero() && now.Sub(m.CreatedAt) > maxAge {
		return true
	}
	return false
}

func botMemorySemanticTokens(s string) map[string]struct{} {
	tokens := map[string]struct{}{}
	var ascii strings.Builder
	var han []rune
	flushASCII := func() {
		if ascii.Len() >= 2 {
			tokens[ascii.String()] = struct{}{}
		}
		ascii.Reset()
	}
	flushHan := func() {
		if len(han) >= 2 {
			for i := 0; i+1 < len(han); i++ {
				tokens[string(han[i:i+2])] = struct{}{}
			}
		} else if len(han) == 1 {
			tokens[string(han)] = struct{}{}
		}
		han = han[:0]
	}
	for _, r := range strings.ToLower(s) {
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'):
			flushHan()
			ascii.WriteRune(r)
		case unicode.Is(unicode.Han, r):
			flushASCII()
			han = append(han, r)
		default:
			flushASCII()
			flushHan()
		}
	}
	flushASCII()
	flushHan()
	return tokens
}

func botMemorySemanticSimilarity(a, b string) float64 {
	na := strings.Join(strings.Fields(strings.ToLower(a)), " ")
	nb := strings.Join(strings.Fields(strings.ToLower(b)), " ")
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1
	}
	short, long := na, nb
	if len([]rune(short)) > len([]rune(long)) {
		short, long = long, short
	}
	if len([]rune(short)) >= 10 && strings.Contains(long, short) {
		return 0.95
	}
	ta := botMemorySemanticTokens(na)
	tb := botMemorySemanticTokens(nb)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for t := range ta {
		if _, ok := tb[t]; ok {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func supersedeMemoryRow(ctx context.Context, qtx *store.Queries, rows []store.BotMemory, idx, keeperIdx int) error {
	if idx == keeperIdx {
		return nil
	}
	if err := qtx.SupersedeBotMemory(ctx, store.SupersedeBotMemoryParams{
		SupersededBy: sql.NullInt64{Int64: rows[keeperIdx].ID, Valid: true},
		ID:           rows[idx].ID,
	}); err != nil {
		return err
	}
	rows[idx].SupersededBy = sql.NullInt64{Int64: rows[keeperIdx].ID, Valid: true}
	return nil
}

func updateBotMemoryKeeperRow(ctx context.Context, qtx *store.Queries, row *store.BotMemory, content, kind string, confidence float64) error {
	normalized, err := normalizeBotMemoryContent(content)
	if err != nil {
		return err
	}
	normalizedKind, kerr := normalizeBotMemoryKind(kind)
	if kerr != nil {
		normalizedKind = row.Kind
	}
	if confidence < 0 || confidence > 1 || math.IsNaN(confidence) {
		confidence = row.Confidence
	}
	updated, err := qtx.UpdateBotMemoryContent(ctx, store.UpdateBotMemoryContentParams{
		Kind:          normalizedKind,
		Content:       normalized,
		Confidence:    confidence,
		SourceType:    row.SourceType,
		SourceRef:     row.SourceRef,
		CredentialRef: row.CredentialRef,
		ExpiresAt:     row.ExpiresAt,
		DedupKey:      botMemoryDedupKey(normalized),
		ID:            row.ID,
	})
	if err != nil {
		return err
	}
	*row = updated
	return nil
}

func suggestedBotMemoryConfidence(current float64, suggested *float64) float64 {
	if suggested == nil {
		return current
	}
	if *suggested < 0 || *suggested > 1 || math.IsNaN(*suggested) {
		return current
	}
	return *suggested
}

func maxBotMemoryConfidence(rows []store.BotMemory, idxs []int, suggested *float64) float64 {
	maxConf := 0.0
	for _, idx := range idxs {
		if rows[idx].Confidence > maxConf {
			maxConf = rows[idx].Confidence
		}
	}
	if suggested != nil && *suggested >= 0 && *suggested <= 1 && !math.IsNaN(*suggested) {
		return *suggested
	}
	if maxConf == 0 {
		return defaultBotMemoryConfidence
	}
	return maxConf
}

func buildBotMemoryUpkeepLLMRequest(botID int64, rows []store.BotMemory, now time.Time, maxMemories int) BotMemoryUpkeepLLMRequest {
	memories := make([]BotMemoryUpkeepLLMMemory, 0, len(rows))
	for _, m := range rows {
		if !botMemoryEligibleForMaintenance(m, now) {
			continue
		}
		// Never ship content or credential refs carrying secrets to a model.
		if containsSensitiveMemoryValue(m.Content) || containsSensitiveMemoryValue(m.CredentialRef) {
			continue
		}
		memories = append(memories, BotMemoryUpkeepLLMMemory{
			ID:         m.ID,
			Scope:      m.Scope,
			ScopeID:    m.ScopeID,
			Kind:       m.Kind,
			Content:    m.Content,
			Confidence: m.Confidence,
			SourceType: m.SourceType,
		})
	}
	sort.Slice(memories, func(i, j int) bool { return memories[i].ID < memories[j].ID })
	if maxMemories > 0 && len(memories) > maxMemories {
		memories = memories[:maxMemories]
	}
	return BotMemoryUpkeepLLMRequest{BotID: botID, Memories: memories}
}

// applyBotMemoryUpkeepLLMSuggestions applies validated model suggestions to
// the in-memory rows and database. It enforces the safety boundary: only
// active non-core, non-user memories in the same scope slice may be merged,
// summarized or superseded; invalid/secret content is skipped.
func applyBotMemoryUpkeepLLMSuggestions(ctx context.Context, qtx *store.Queries, rows []store.BotMemory, now time.Time, resp BotMemoryUpkeepLLMResponse, result *BotMemoryUpkeepResult) (map[int64]bool, error) {
	byID := make(map[int64]int, len(rows))
	for i := range rows {
		byID[rows[i].ID] = i
	}
	validMember := func(id int64) (int, bool) {
		idx, ok := byID[id]
		if !ok {
			return 0, false
		}
		if !botMemoryEligibleForMaintenance(rows[idx], now) {
			return 0, false
		}
		if containsSensitiveMemoryValue(rows[idx].Content) {
			return 0, false
		}
		return idx, true
	}
	memberSet := func(ids []int64) []int {
		out := make([]int, 0, len(ids))
		seen := map[int]bool{}
		var scope string
		var scopeID int64
		for _, id := range ids {
			idx, ok := validMember(id)
			if !ok || seen[idx] {
				continue
			}
			m := rows[idx]
			if len(out) == 0 {
				scope, scopeID = m.Scope, m.ScopeID
			} else if m.Scope != scope || m.ScopeID != scopeID {
				continue
			}
			seen[idx] = true
			out = append(out, idx)
		}
		return out
	}

	// 1. Conflicts: retire contradicting rows to the chosen winner.
	for _, c := range resp.Conflicts {
		idxs := memberSet(c.MemberIDs)
		if len(idxs) < 1 {
			continue
		}
		winnerIdx, ok := validMember(c.WinnerID)
		if !ok {
			continue
		}
		if rows[winnerIdx].Scope != rows[idxs[0]].Scope || rows[winnerIdx].ScopeID != rows[idxs[0]].ScopeID {
			continue
		}
		if strings.TrimSpace(c.Content) != "" {
			normalized, nerr := normalizeBotMemoryContent(c.Content)
			if nerr != nil {
				continue
			}
			if normalized != rows[winnerIdx].Content {
				conf := maxBotMemoryConfidence(rows, append(append([]int{}, idxs...), winnerIdx), c.Confidence)
				if uerr := updateBotMemoryKeeperRow(ctx, qtx, &rows[winnerIdx], normalized, rows[winnerIdx].Kind, conf); uerr != nil {
					return nil, uerr
				}
			}
		}
		resolved := false
		for _, idx := range idxs {
			if idx == winnerIdx || !botMemoryActive(rows[idx], now) || !botMemoryActive(rows[winnerIdx], now) {
				continue
			}
			if err := supersedeMemoryRow(ctx, qtx, rows, idx, winnerIdx); err != nil {
				return nil, err
			}
			resolved = true
		}
		if resolved {
			result.Conflicts++
		}
	}

	// 2. Semantic merges: combine duplicates into one keeper.
	for _, mg := range resp.Merges {
		idxs := memberSet(mg.MemberIDs)
		if len(idxs) == 0 {
			continue
		}
		keeper := -1
		if mg.KeeperID > 0 {
			if ki, ok := validMember(mg.KeeperID); ok {
				for _, idx := range idxs {
					if idx == ki {
						keeper = ki
						break
					}
				}
			}
		}
		if keeper == -1 {
			keeper = idxs[0]
			for _, idx := range idxs[1:] {
				if preferMemoryKeeper(rows[idx], rows[keeper]) {
					keeper = idx
				}
			}
		}
		if !botMemoryActive(rows[keeper], now) {
			continue
		}
		newConf := maxBotMemoryConfidence(rows, idxs, mg.Confidence)
		changed := false
		if strings.TrimSpace(mg.Content) != "" {
			normalized, nerr := normalizeBotMemoryContent(mg.Content)
			if nerr != nil {
				continue
			}
			if normalized != rows[keeper].Content || newConf != rows[keeper].Confidence {
				if uerr := updateBotMemoryKeeperRow(ctx, qtx, &rows[keeper], normalized, rows[keeper].Kind, newConf); uerr != nil {
					return nil, uerr
				}
				changed = true
			}
		} else if newConf != rows[keeper].Confidence {
			if uerr := updateBotMemoryKeeperRow(ctx, qtx, &rows[keeper], rows[keeper].Content, rows[keeper].Kind, newConf); uerr != nil {
				return nil, uerr
			}
			changed = true
		}
		superseded := 0
		for _, idx := range idxs {
			if idx == keeper || !botMemoryActive(rows[idx], now) || !botMemoryActive(rows[keeper], now) {
				continue
			}
			if err := supersedeMemoryRow(ctx, qtx, rows, idx, keeper); err != nil {
				return nil, err
			}
			superseded++
		}
		if superseded > 0 {
			result.Merged += superseded
			result.SemanticMerged += superseded
		} else if changed {
			result.SemanticMerged++
		}
	}

	// 3. Summaries / compression: rewrite the keeper and supersede members.
	for _, sg := range resp.Summaries {
		idxs := memberSet(sg.MemberIDs)
		if len(idxs) == 0 {
			continue
		}
		normalized, nerr := normalizeBotMemoryContent(sg.Content)
		if nerr != nil {
			continue
		}
		keeper := idxs[0]
		for _, idx := range idxs[1:] {
			if preferMemoryKeeper(rows[idx], rows[keeper]) {
				keeper = idx
			}
		}
		if !botMemoryActive(rows[keeper], now) {
			continue
		}
		newConf := maxBotMemoryConfidence(rows, idxs, sg.Confidence)
		kind := strings.TrimSpace(sg.Kind)
		if kind == "" {
			kind = "summary"
		} else if _, kerr := normalizeBotMemoryKind(kind); kerr != nil {
			kind = "summary"
		}
		changed := false
		if normalized != rows[keeper].Content || kind != rows[keeper].Kind || newConf != rows[keeper].Confidence {
			if uerr := updateBotMemoryKeeperRow(ctx, qtx, &rows[keeper], normalized, kind, newConf); uerr != nil {
				return nil, uerr
			}
			changed = true
		}
		superseded := 0
		for _, idx := range idxs {
			if idx == keeper || !botMemoryActive(rows[idx], now) || !botMemoryActive(rows[keeper], now) {
				continue
			}
			if err := supersedeMemoryRow(ctx, qtx, rows, idx, keeper); err != nil {
				return nil, err
			}
			superseded++
		}
		if changed || superseded > 0 {
			result.Summarized++
		}
	}

	lowValue := map[int64]bool{}
	for _, id := range resp.LowValueIDs {
		if _, ok := validMember(id); ok {
			lowValue[id] = true
		}
	}
	return lowValue, nil
}

// mergeBotMemorySemanticDuplicatesFallback is the deterministic fallback used
// when no model is configured or the model call fails. It only merges rows in
// the same scope slice with very high lexical similarity so nothing is lost.
func mergeBotMemorySemanticDuplicatesFallback(ctx context.Context, qtx *store.Queries, rows []store.BotMemory, now time.Time, threshold float64, result *BotMemoryUpkeepResult) error {
	type scopeKey struct {
		scope   string
		scopeID int64
	}
	groups := map[scopeKey][]int{}
	var order []scopeKey
	for i := range rows {
		if !botMemoryEligibleForMaintenance(rows[i], now) {
			continue
		}
		if containsSensitiveMemoryValue(rows[i].Content) {
			continue
		}
		k := scopeKey{scope: rows[i].Scope, scopeID: rows[i].ScopeID}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].scope != order[j].scope {
			return order[i].scope < order[j].scope
		}
		return order[i].scopeID < order[j].scopeID
	})
	for _, k := range order {
		idxs := groups[k]
		sort.SliceStable(idxs, func(i, j int) bool {
			return preferMemoryKeeper(rows[idxs[i]], rows[idxs[j]])
		})
		used := map[int]bool{}
		for a := 0; a < len(idxs); a++ {
			if used[idxs[a]] || !botMemoryActive(rows[idxs[a]], now) {
				continue
			}
			keeper := idxs[a]
			used[keeper] = true
			for b := a + 1; b < len(idxs); b++ {
				if used[idxs[b]] || !botMemoryActive(rows[idxs[b]], now) || !botMemoryActive(rows[keeper], now) {
					continue
				}
				if botMemorySemanticSimilarity(rows[keeper].Content, rows[idxs[b]].Content) < threshold {
					continue
				}
				if err := supersedeMemoryRow(ctx, qtx, rows, idxs[b], keeper); err != nil {
					return err
				}
				used[idxs[b]] = true
				result.Merged++
				result.SemanticMerged++
			}
		}
	}
	return nil
}

// RunMemoryUpkeep performs a tool-less maintenance pass for a Bot:
//   - expire TTL-due memories (core protected),
//   - expire run-scope memories whose run is terminal/missing/too old,
//   - merge exact duplicates,
//   - LLM or deterministic semantic summarization/merge/conflict resolution,
//   - decay the confidence of idle memories,
//   - clean up low-value memories (expired, never deleted),
//
// and records a version with full snapshots + diff + audit when anything
// changed. It never deletes rows, never touches core or user-scope memories
// (user memories require explicit Owner confirmation) and exposes no tool or
// permission capabilities.// acquireMemoryUpkeepLease takes the per-Bot distributive lease used to
// serialize Memory Upkeep / Undo across server instances. Expiry is epoch
// milliseconds so stale-lease reclaim works on SQLite and PostgreSQL alike.
func (s *BotMemoryService) acquireMemoryUpkeepLease(ctx context.Context, owner OwnerRef, botID int64) (bool, error) {
	if s.db == nil {
		return true, nil
	}
	now := time.Now().UnixMilli()
	expires := now + botMemoryUpkeepLeaseTTL.Milliseconds()
	holder := s.holderID
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO bot_memory_upkeep_leases
		    (bot_id, owner_type, owner_id, holder, lease_expires_at_ms, acquired_at_ms, updated_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(bot_id) DO NOTHING`,
		botID, owner.Type, owner.ID, holder, expires, now, now)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return true, nil
	}
	res, err = s.db.ExecContext(ctx,
		`UPDATE bot_memory_upkeep_leases
		 SET holder = ?, lease_expires_at_ms = ?, acquired_at_ms = ?, updated_at_ms = ?
		 WHERE bot_id = ? AND owner_type = ? AND owner_id = ? AND lease_expires_at_ms <= ?`,
		holder, expires, now, now, botID, owner.Type, owner.ID, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *BotMemoryService) renewMemoryUpkeepLease(ctx context.Context, botID int64) {
	if s.db == nil {
		return
	}
	now := time.Now().UnixMilli()
	expires := now + botMemoryUpkeepLeaseTTL.Milliseconds()
	if _, err := s.db.ExecContext(ctx,
		`UPDATE bot_memory_upkeep_leases
		 SET lease_expires_at_ms = ?, updated_at_ms = ?
		 WHERE bot_id = ? AND holder = ?`,
		expires, now, botID, s.holderID); err != nil {
		slog.Warn("bot memory upkeep: renew lease failed", "bot_id", botID, "error", err)
	}
}

func (s *BotMemoryService) startUpkeepLeaseRenewal(botID int64) func() {
	if s.db == nil {
		return func() {}
	}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(botMemoryUpkeepLeaseTTL / 3)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				s.renewMemoryUpkeepLease(ctx, botID)
				cancel()
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

func (s *BotMemoryService) releaseMemoryUpkeepLease(ctx context.Context, botID int64) {
	if s.db == nil {
		return
	}
	relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := s.db.ExecContext(relCtx,
		`DELETE FROM bot_memory_upkeep_leases WHERE bot_id = ? AND holder = ?`,
		botID, s.holderID); err != nil {
		slog.Warn("bot memory upkeep: release lease failed", "bot_id", botID, "error", err)
	}
}

func (s *BotMemoryService) RunMemoryUpkeep(ctx context.Context, owner OwnerRef, botID int64) (BotMemoryUpkeepResult, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	acquired, err := s.acquireMemoryUpkeepLease(ctx, owner, bot.ID)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if !acquired {
		slog.Info("bot memory upkeep: skipped, lease held by another instance", "bot_id", botID, "holder", s.holderID)
		return BotMemoryUpkeepResult{
			LeaseSkipped: true,
			Summary:      "upkeep skipped: another instance holds the lease",
		}, nil
	}
	stopRenew := s.startUpkeepLeaseRenewal(bot.ID)
	defer func() {
		stopRenew()
		s.releaseMemoryUpkeepLease(ctx, bot.ID)
	}()
	now := time.Now()
	cfg := s.upkeepConfig.withDefaults()

	// Run the optional model analysis before opening the write transaction so a
	// slow model call never holds a database write lock. Suggestions are
	// re-validated against the fresh rows inside the transaction.
	var (
		llmResp      BotMemoryUpkeepLLMResponse
		llmRequested bool
		llmUsed      bool
		llmFallback  bool
		llmSummary   string
	)
	preRows, err := s.q.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if req := buildBotMemoryUpkeepLLMRequest(bot.ID, preRows, now, cfg.LLMMaxMemories); len(req.Memories) > 0 {
		llmRequested = true
		if s.upkeepLLM == nil {
			llmFallback = true
		} else {
			llmCtx, cancel := context.WithTimeout(ctx, cfg.LLMTimeout)
			resp, lerr := s.upkeepLLM.AnalyzeBotMemories(llmCtx, req)
			cancel()
			if lerr != nil {
				slog.Warn("bot memory upkeep: LLM analysis failed, using deterministic fallback",
					"bot_id", bot.ID, "error", lerr)
				llmFallback = true
			} else {
				llmUsed = true
				llmResp = resp
				llmSummary = truncateBotMemoryText(strings.TrimSpace(resp.Summary), 500)
			}
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	rows, err := listBotMemoriesForVersion(ctx, qtx, bot.ID, owner)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	beforeRowsCopy := append([]store.BotMemory(nil), rows...)
	result := BotMemoryUpkeepResult{
		Scanned:    len(rows),
		LLMUsed:    llmUsed,
		Fallback:   llmFallback,
		LLMSummary: llmSummary,
	}

	// 1. Expire TTL-due memories. Core memories are owner-protected and never
	// touched by upkeep.
	for i := range rows {
		m := &rows[i]
		if m.Kind == BotMemoryKindCore {
			continue
		}
		if m.DeletedAt.Valid || m.SupersededBy.Valid || m.ExpiredAt.Valid {
			continue
		}
		if m.ExpiresAt.Valid && !m.ExpiresAt.Time.After(now) {
			if err := qtx.ExpireBotMemory(ctx, m.ID); err != nil {
				return BotMemoryUpkeepResult{}, err
			}
			m.ExpiredAt = sql.NullTime{Time: now.UTC(), Valid: true}
			result.Expired++
		}
	}

	// 2. Run-scope expiry cleanup: run memories are temporary and disappear once
	// their run reached a terminal state (or the run is gone / too old).
	for i := range rows {
		m := &rows[i]
		if m.Scope != BotMemoryScopeRun || m.Kind == BotMemoryKindCore {
			continue
		}
		if !botMemoryActive(*m, now) {
			continue
		}
		if botMemoryRunExpired(ctx, qtx, bot.ID, *m, now, cfg.RunMemoryMaxAge) {
			if err := qtx.ExpireBotMemory(ctx, m.ID); err != nil {
				return BotMemoryUpkeepResult{}, err
			}
			m.ExpiredAt = sql.NullTime{Time: now.UTC(), Valid: true}
			result.RunExpired++
		}
	}

	// 3. Merge exact duplicate active memories within the same scope slice.
	// Core memories and user-scope memories are excluded: user memories may
	// only be modified with explicit Owner confirmation.
	type dupGroupKey struct {
		scope   string
		scopeID int64
		dedup   string
	}
	groups := make(map[dupGroupKey][]int)
	for i := range rows {
		m := &rows[i]
		if !botMemoryEligibleForMaintenance(*m, now) {
			continue
		}
		key := m.DedupKey
		if key == "" {
			key = botMemoryDedupKey(m.Content)
		}
		gk := dupGroupKey{scope: m.Scope, scopeID: m.ScopeID, dedup: key}
		groups[gk] = append(groups[gk], i)
	}
	for _, idxs := range groups {
		if len(idxs) < 2 {
			continue
		}
		keeper := idxs[0]
		for _, idx := range idxs[1:] {
			if preferMemoryKeeper(rows[idx], rows[keeper]) {
				keeper = idx
			}
		}
		for _, idx := range idxs {
			if idx == keeper {
				continue
			}
			if !botMemoryActive(rows[idx], now) || !botMemoryActive(rows[keeper], now) {
				continue
			}
			if err := supersedeMemoryRow(ctx, qtx, rows, idx, keeper); err != nil {
				return BotMemoryUpkeepResult{}, err
			}
			result.Merged++
		}
	}

	// 4. Apply LLM summarization / semantic merge / conflict resolution (with a
	// deterministic fallback when no model is configured or the call failed).
	var llmLowValue map[int64]bool
	if llmRequested {
		if result.LLMUsed {
			lowValue, aerr := applyBotMemoryUpkeepLLMSuggestions(ctx, qtx, rows, now, llmResp, &result)
			if aerr != nil {
				return BotMemoryUpkeepResult{}, aerr
			}
			llmLowValue = lowValue
		} else {
			if ferr := mergeBotMemorySemanticDuplicatesFallback(ctx, qtx, rows, now, cfg.SemanticThreshold, &result); ferr != nil {
				return BotMemoryUpkeepResult{}, ferr
			}
		}
	}

	// 5. Confidence decay for idle active memories. Decay is applied at most
	// once per idle window because updating confidence bumps updated_at. Keep
	// the pre-decay idle durations so low-value cleanup in the same pass still
	// sees the original staleness instead of the just-touched timestamp.
	idleByID := make(map[int64]time.Duration, len(rows))
	for i := range rows {
		m := &rows[i]
		if !botMemoryEligibleForMaintenance(*m, now) {
			continue
		}
		idle := now.Sub(botMemoryIdleSince(*m))
		idleByID[m.ID] = idle
		if idle < cfg.DecayAfter {
			continue
		}
		if m.Confidence <= cfg.MinConfidence {
			continue
		}
		newConf := m.Confidence * cfg.DecayFactor
		if newConf < cfg.MinConfidence {
			newConf = cfg.MinConfidence
		}
		if newConf >= m.Confidence {
			continue
		}
		updated, uerr := qtx.UpdateBotMemoryConfidence(ctx, store.UpdateBotMemoryConfidenceParams{
			Confidence: newConf,
			ID:         m.ID,
		})
		if uerr != nil {
			return BotMemoryUpkeepResult{}, uerr
		}
		*m = updated
		result.Decayed++
	}

	// 6. Low-value cleanup: expire active memories that are either flagged by
	// the model or deterministically low-confidence and long idle. Rows are
	// marked expired (never deleted) so the cleanup is fully reversible.
	for i := range rows {
		m := &rows[i]
		if !botMemoryEligibleForMaintenance(*m, now) {
			continue
		}
		byLLM := llmLowValue != nil && llmLowValue[m.ID]
		idle, ok := idleByID[m.ID]
		if !ok {
			idle = now.Sub(botMemoryIdleSince(*m))
		}
		byRule := m.Confidence <= cfg.LowValueThreshold && idle >= cfg.LowValueIdle
		if !byLLM && !byRule {
			continue
		}
		if err := qtx.ExpireBotMemory(ctx, m.ID); err != nil {
			return BotMemoryUpkeepResult{}, err
		}
		m.ExpiredAt = sql.NullTime{Time: now.UTC(), Valid: true}
		result.Cleaned++
	}

	result.Active = countActiveBotMemories(rows, now)
	summaryParts := []string{
		fmt.Sprintf("upkeep: expired=%d run_expired=%d merged=%d semantic_merged=%d summarized=%d conflicts=%d decayed=%d cleaned=%d active=%d",
			result.Expired, result.RunExpired, result.Merged, result.SemanticMerged, result.Summarized,
			result.Conflicts, result.Decayed, result.Cleaned, result.Active),
	}
	if result.LLMUsed {
		summaryParts = append(summaryParts, "llm=used")
	} else if result.Fallback {
		summaryParts = append(summaryParts, "llm=fallback")
	}
	if result.LLMSummary != "" {
		summaryParts = append(summaryParts, "index="+result.LLMSummary)
	}
	result.Summary = strings.Join(summaryParts, " ")

	changed := result.Expired > 0 || result.RunExpired > 0 || result.Merged > 0 ||
		result.Summarized > 0 || result.Conflicts > 0 || result.Decayed > 0 || result.Cleaned > 0
	if !changed {
		return result, nil
	}

	ver, ev, err := recordBotMemoryVersion(ctx, qtx, bot, owner, beforeRowsCopy, rows, botMemoryVersionMeta{
		Kind:           BotMemoryVersionKindUpkeep,
		Summary:        result.Summary,
		Author:         BotAssetActorSystem,
		SourceType:     BotMemoryUpkeepSource,
		SourceRef:      "upkeep",
		AuditEventType: BotAuditEventMemoryUpkeep,
		AuditDetails: map[string]any{
			"expired":         result.Expired,
			"run_expired":     result.RunExpired,
			"merged":          result.Merged,
			"semantic_merged": result.SemanticMerged,
			"summarized":      result.Summarized,
			"conflicts":       result.Conflicts,
			"decayed":         result.Decayed,
			"cleaned":         result.Cleaned,
			"active":          result.Active,
			"llm_used":        result.LLMUsed,
			"fallback":        result.Fallback,
			"llm_summary":     result.LLMSummary,
		},
	})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	s.invalidateMemoryCache(owner, bot.ID)
	s.notifyMemoryContextChanged(ctx, owner, bot)
	result.Changed = true
	result.Version = &ver
	result.AuditEvent = &ev
	return result, nil
}

func truncateBotMemoryText(s string, maxChars int) string {
	if maxChars <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	return string(r[:maxChars])
}

// DefaultBotMemoryUpkeepInterval is the period of the background Memory Upkeep
// sweep (design 2026-12-23 section 6.3: periodic/nightly maintenance).
const DefaultBotMemoryUpkeepInterval = 24 * time.Hour

// RunScheduledUpkeep runs the tool-less Memory Upkeep pass across every active
// Bot, skipping Owners whose Kill switch is enabled. It returns the number of
// Bots whose memory state changed. It never invokes tools, changes
// permissions or deletes rows — it only expires, merges and versions memory.
func (s *BotMemoryService) RunScheduledUpkeep(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, owner_type, owner_id FROM bots WHERE status = 'active' ORDER BY id`)
	if err != nil {
		return 0, err
	}
	type upkeepTarget struct {
		botID int64
		owner OwnerRef
	}
	var targets []upkeepTarget
	for rows.Next() {
		var t upkeepTarget
		if err := rows.Scan(&t.botID, &t.owner.Type, &t.owner.ID); err != nil {
			_ = rows.Close()
			return 0, err
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	changed := 0
	for _, t := range targets {
		blocked, kerr := isBotKillSwitchEnabled(ctx, s.db, t.owner)
		if kerr != nil {
			slog.Warn("bot memory upkeep: kill switch check failed", "bot_id", t.botID, "error", kerr)
			continue
		}
		if blocked {
			continue
		}
		res, rerr := s.RunMemoryUpkeep(ctx, t.owner, t.botID)
		if rerr != nil {
			slog.Warn("bot memory upkeep: scheduled pass failed", "bot_id", t.botID, "error", rerr)
			continue
		}
		if res.Changed {
			changed++
		}
	}
	return changed, nil
}

// StartMemoryUpkeepScheduler runs RunScheduledUpkeep once per interval until
// ctx is cancelled. The first pass fires after the first interval (not at
// startup) so process boot stays read-only.
func (s *BotMemoryService) StartMemoryUpkeepScheduler(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := s.RunScheduledUpkeep(ctx); err != nil {
					slog.Warn("bot memory upkeep: scheduled pass failed", "error", err)
				}
			}
		}
	}()
}

// ListMemoryVersions returns the upkeep/undo/operation version history for a
// Bot, newest first. Versions are append-only.
func (s *BotMemoryService) ListMemoryVersions(ctx context.Context, owner OwnerRef, botID int64) ([]store.BotMemoryVersion, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	return s.q.ListBotMemoryVersions(ctx, store.ListBotMemoryVersionsParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
}

// GetMemoryVersion returns one version owned by the caller's owner and Bot.
func (s *BotMemoryService) GetMemoryVersion(ctx context.Context, owner OwnerRef, botID, versionID int64) (store.BotMemoryVersion, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotMemoryVersion{}, err
	}
	v, err := s.q.GetBotMemoryVersionForOwner(ctx, store.GetBotMemoryVersionForOwnerParams{
		ID: versionID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotMemoryVersion{}, ErrBotMemoryVersionNotFound
	}
	if err != nil {
		return store.BotMemoryVersion{}, err
	}
	if v.BotID != botID {
		return store.BotMemoryVersion{}, ErrBotMemoryVersionNotFound
	}
	return v, nil
}

// DiffMemoryVersion returns the stored diff and decoded snapshots of a version.
func (s *BotMemoryService) DiffMemoryVersion(ctx context.Context, owner OwnerRef, botID, versionID int64) (BotMemoryVersionDiff, error) {
	v, err := s.GetMemoryVersion(ctx, owner, botID, versionID)
	if err != nil {
		return BotMemoryVersionDiff{}, err
	}
	return BotMemoryVersionDiff{
		VersionID:      v.ID,
		Version:        v.Version,
		Kind:           v.Kind,
		Summary:        v.Summary,
		Diff:           v.Diff,
		BeforeSnapshot: ParseBotMemorySnapshot(v.BeforeSnapshot),
		AfterSnapshot:  ParseBotMemorySnapshot(v.AfterSnapshot),
	}, nil
}

func botMemorySnapshotDiffers(cur store.BotMemory, e BotMemorySnapshotEntry) bool {
	if e.SnapshotRev < botMemorySnapshotRev {
		if !sameNullInt64(cur.SupersededBy, nullInt64FromPtr(e.SupersededBy)) {
			return true
		}
		return !sameNullTime(cur.ExpiredAt, nullTimeFromPtr(e.ExpiredAt))
	}
	if cur.Kind != e.Kind || cur.Content != e.Content {
		return true
	}
	if math.Abs(cur.Confidence-e.Confidence) > 1e-9 {
		return true
	}
	if cur.SourceType != e.SourceType || cur.SourceRef != e.SourceRef || cur.CredentialRef != e.CredentialRef {
		return true
	}
	if !sameNullTime(cur.ExpiresAt, nullTimeFromPtr(e.ExpiresAt)) {
		return true
	}
	if !sameNullInt64(cur.SupersededBy, nullInt64FromPtr(e.SupersededBy)) {
		return true
	}
	if !sameNullTime(cur.ExpiredAt, nullTimeFromPtr(e.ExpiredAt)) {
		return true
	}
	return !sameNullTime(cur.DeletedAt, nullTimeFromPtr(e.DeletedAt))
}

// UndoMemoryVersion restores the state captured in the target version's
// before-snapshot by creating a new version. Only the latest version can be
// undone so concurrent/later work is never silently overwritten. User-scope
// rows are left untouched unless the Owner confirms explicitly.
func (s *BotMemoryService) UndoMemoryVersion(ctx context.Context, owner OwnerRef, botID, versionID int64) (BotMemoryUpkeepResult, error) {
	return s.UndoMemoryVersionWithConfirmation(ctx, owner, botID, versionID, false)
}

// UndoMemoryVersionWithConfirmation is UndoMemoryVersion with explicit Owner
// confirmation for user-scope memories. Core memories are never modified or
// deleted by Undo; user-scope rows are only reverted when ownerConfirmed.
func (s *BotMemoryService) UndoMemoryVersionWithConfirmation(ctx context.Context, owner OwnerRef, botID, versionID int64, ownerConfirmed bool) (BotMemoryUpkeepResult, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	acquired, err := s.acquireMemoryUpkeepLease(ctx, owner, bot.ID)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if !acquired {
		return BotMemoryUpkeepResult{}, ErrBotMemoryUpkeepLocked
	}
	stopRenew := s.startUpkeepLeaseRenewal(bot.ID)
	defer func() {
		stopRenew()
		s.releaseMemoryUpkeepLease(ctx, bot.ID)
	}()
	now := time.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	target, err := qtx.GetBotMemoryVersionForOwner(ctx, store.GetBotMemoryVersionForOwnerParams{
		ID: versionID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return BotMemoryUpkeepResult{}, ErrBotMemoryVersionNotFound
	}
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if target.BotID != botID {
		return BotMemoryUpkeepResult{}, ErrBotMemoryVersionNotFound
	}
	latest, err := qtx.GetLatestBotMemoryVersion(ctx, store.GetLatestBotMemoryVersionParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return BotMemoryUpkeepResult{}, ErrBotMemoryVersionNotFound
		}
		return BotMemoryUpkeepResult{}, err
	}
	if latest.ID != target.ID {
		return BotMemoryUpkeepResult{}, ErrBotMemoryVersionConflict
	}

	rows, err := listBotMemoriesForVersion(ctx, qtx, bot.ID, owner)
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	beforeRowsCopy := append([]store.BotMemory(nil), rows...)
	result := BotMemoryUpkeepResult{Scanned: len(rows)}

	byID := make(map[int64]int, len(rows))
	for i := range rows {
		byID[rows[i].ID] = i
	}
	beforeEntries := ParseBotMemorySnapshot(target.BeforeSnapshot)
	beforeIDs := make(map[int64]bool, len(beforeEntries))
	for _, entry := range beforeEntries {
		beforeIDs[entry.ID] = true
		idx, ok := byID[entry.ID]
		if !ok {
			continue
		}
		cur := &rows[idx]
		if !botMemorySnapshotDiffers(*cur, entry) {
			continue
		}
		// Core memories are owner-protected and never touched by Undo.
		if cur.Kind == BotMemoryKindCore {
			result.Skipped++
			continue
		}
		// User-scope memories require explicit Owner confirmation.
		if cur.Scope == BotMemoryScopeUser && !ownerConfirmed {
			result.Skipped++
			continue
		}
		if entry.SnapshotRev >= botMemorySnapshotRev {
			kind := entry.Kind
			if kind == "" {
				kind = cur.Kind
			}
			sourceType := entry.SourceType
			if sourceType == "" {
				sourceType = cur.SourceType
			}
			content := entry.Content
			if _, nerr := normalizeBotMemoryContent(content); nerr != nil {
				result.Skipped++
				continue
			}
			restored, rerr := qtx.RestoreBotMemorySnapshot(ctx, store.RestoreBotMemorySnapshotParams{
				Kind:          kind,
				Content:       content,
				Confidence:    entry.Confidence,
				SourceType:    sourceType,
				SourceRef:     entry.SourceRef,
				CredentialRef: entry.CredentialRef,
				DedupKey:      botMemoryDedupKey(content),
				ExpiresAt:     nullTimeFromPtr(entry.ExpiresAt),
				ExpiredAt:     nullTimeFromPtr(entry.ExpiredAt),
				SupersededBy:  nullInt64FromPtr(entry.SupersededBy),
				DeletedAt:     nullTimeFromPtr(entry.DeletedAt),
				ID:            cur.ID,
			})
			if rerr != nil {
				return BotMemoryUpkeepResult{}, rerr
			}
			*cur = restored
		} else {
			desiredSup := nullInt64FromPtr(entry.SupersededBy)
			desiredExp := nullTimeFromPtr(entry.ExpiredAt)
			restored, rerr := qtx.RestoreBotMemoryMaintenanceState(ctx, store.RestoreBotMemoryMaintenanceStateParams{
				SupersededBy: desiredSup,
				ExpiredAt:    desiredExp,
				ID:           cur.ID,
			})
			if rerr != nil {
				return BotMemoryUpkeepResult{}, rerr
			}
			*cur = restored
		}
		result.Restored++
	}

	// Rows created after the target version did not exist in its before
	// snapshot: revert them by soft-deleting (never hard delete). Core memories
	// and unconfirmed user-scope rows are skipped.
	for i := range rows {
		if beforeIDs[rows[i].ID] {
			continue
		}
		cur := &rows[i]
		if cur.Kind == BotMemoryKindCore {
			result.Skipped++
			continue
		}
		if cur.Scope == BotMemoryScopeUser && !ownerConfirmed {
			result.Skipped++
			continue
		}
		if cur.DeletedAt.Valid {
			continue
		}
		if err := qtx.DeleteBotMemory(ctx, cur.ID); err != nil {
			return BotMemoryUpkeepResult{}, err
		}
		cur.DeletedAt = sql.NullTime{Time: now.UTC(), Valid: true}
		result.Restored++
	}

	result.Active = countActiveBotMemories(rows, now)
	result.Summary = fmt.Sprintf("undo memory version v%d: restored=%d skipped=%d active=%d",
		target.Version, result.Restored, result.Skipped, result.Active)
	if result.Restored == 0 {
		if result.Skipped > 0 {
			reason := "protected memory cannot be reverted"
			if !ownerConfirmed {
				reason = "user-scope memory undo requires owner confirmation"
			}
			ev, aerr := appendBotAuditEvent(ctx, qtx, bot, BotAuditEventMemoryUpkeepUndo, BotMemoryActorOwner,
				BotMemoryUpkeepUndoSource, fmt.Sprintf("undo:%d", target.Version), nil, "", "", target.Version,
				BotAuditOutcomeDenied, reason, map[string]any{
					"target_version":  target.Version,
					"skipped":         result.Skipped,
					"owner_confirmed": ownerConfirmed,
				})
			if aerr != nil {
				return BotMemoryUpkeepResult{}, aerr
			}
			if err := tx.Commit(); err != nil {
				return BotMemoryUpkeepResult{}, err
			}
			result.AuditEvent = &ev
		}
		return result, nil
	}

	ver, ev, err := recordBotMemoryVersion(ctx, qtx, bot, owner, beforeRowsCopy, rows, botMemoryVersionMeta{
		Kind:           BotMemoryVersionKindUndo,
		Summary:        result.Summary,
		Author:         BotMemoryActorOwner,
		SourceType:     BotMemoryUpkeepUndoSource,
		SourceRef:      fmt.Sprintf("undo:%d", target.Version),
		AuditEventType: BotAuditEventMemoryUpkeepUndo,
		AuditDetails: map[string]any{
			"target_version":  target.Version,
			"restored":        result.Restored,
			"skipped":         result.Skipped,
			"owner_confirmed": ownerConfirmed,
		},
	})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	s.invalidateMemoryCache(owner, bot.ID)
	s.notifyMemoryContextChanged(ctx, owner, bot)
	result.Changed = true
	result.Version = &ver
	result.AuditEvent = &ev
	return result, nil
}
