package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot memory upkeep and version history (design 2026-12-23 section 6.3).
// Upkeep is a server-side, tool-less maintenance pass: it only summarises,
// merges duplicates, de-duplicates and marks expired memories. It can never
// invoke tools, change permissions or delete memory rows. Every state change
// records a full before/after snapshot version with a diff; Undo restores the
// previous maintenance state by creating a NEW version, never deleting history.

const (
	BotMemoryVersionKindUpkeep = "upkeep"
	BotMemoryVersionKindUndo   = "undo"

	BotMemoryVersionStatusApplied = "applied"
	BotMemoryVersionStatusFailed  = "failed"

	BotMemoryUpkeepSource     = "memory_upkeep"
	BotMemoryUpkeepUndoSource = "memory_upkeep_undo"

	BotMemoryActorBot   = "bot"
	BotMemoryActorOwner = "owner"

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

// BotMemorySnapshotEntry is one memory row captured in a version snapshot.
type BotMemorySnapshotEntry struct {
	ID           int64      `json:"id"`
	Scope        string     `json:"scope"`
	ScopeID      int64      `json:"scope_id"`
	Kind         string     `json:"kind"`
	Content      string     `json:"content"`
	Confidence   float64    `json:"confidence"`
	Version      int64      `json:"version"`
	SupersededBy *int64     `json:"superseded_by,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	ExpiredAt    *time.Time `json:"expired_at,omitempty"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
}

// BotMemoryUpkeepResult summarizes one upkeep or undo pass. Version and
// AuditEvent are only set when a state change was recorded.
type BotMemoryUpkeepResult struct {
	Changed    bool                    `json:"changed"`
	Skipped    bool                    `json:"skipped,omitempty"`
	Scanned    int                     `json:"scanned"`
	Expired    int                     `json:"expired"`
	Merged     int                     `json:"merged"`
	Restored   int                     `json:"restored"`
	Active     int                     `json:"active"`
	Summary    string                  `json:"summary"`
	Version    *store.BotMemoryVersion `json:"version,omitempty"`
	AuditEvent *store.BotAuditEvent    `json:"audit_event,omitempty"`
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
		ID:         m.ID,
		Scope:      m.Scope,
		ScopeID:    m.ScopeID,
		Kind:       m.Kind,
		Content:    m.Content,
		Confidence: m.Confidence,
		Version:    m.Version,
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
		content := strings.ReplaceAll(e.Content, "\n", "\n  ")
		fmt.Fprintf(&sb, "memory %d scope=%s:%d kind=%s status=%s confidence=%.2f\n  %s\n",
			e.ID, e.Scope, e.ScopeID, e.Kind, status, e.Confidence, content)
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
	if a.Confidence != b.Confidence {
		return a.Confidence > b.Confidence
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	return a.ID > b.ID
}

// acquireMemoryUpkeepLease takes the per-Bot distributive lease used to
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

// RunMemoryUpkeep performs a deterministic, tool-less maintenance pass for a
// Bot: mark due memories expired, merge duplicate active memories (excluding
// core memories and owner user-scope memories), and record a version with
// snapshots and diff when anything changed. It never deletes rows and never
// exposes tool or permission capabilities. A per-Bot lease ensures only one
// instance runs it at a time; a losing instance returns Skipped without error.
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
			Skipped: true,
			Summary: "upkeep skipped: another instance holds the lease",
		}, nil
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

	rows, err := qtx.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	before := botMemorySnapshots(rows)
	result := BotMemoryUpkeepResult{Scanned: len(rows)}

	// 1. Expire due memories. Core memories are owner-protected and never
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

	// 2. Merge exact duplicate active memories within the same scope slice.
	// Core memories and user-scope memories are excluded: user memories may
	// only be removed with explicit Owner confirmation.
	type dupGroupKey struct {
		scope   string
		scopeID int64
		dedup   string
	}
	groups := make(map[dupGroupKey][]int)
	for i := range rows {
		m := &rows[i]
		if m.Kind == BotMemoryKindCore || m.Scope == BotMemoryScopeUser {
			continue
		}
		if !botMemoryActive(*m, now) {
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
			if err := qtx.SupersedeBotMemory(ctx, store.SupersedeBotMemoryParams{
				SupersededBy: sql.NullInt64{Int64: rows[keeper].ID, Valid: true},
				ID:           rows[idx].ID,
			}); err != nil {
				return BotMemoryUpkeepResult{}, err
			}
			rows[idx].SupersededBy = sql.NullInt64{Int64: rows[keeper].ID, Valid: true}
			result.Merged++
		}
	}

	result.Active = countActiveBotMemories(rows, now)
	result.Summary = fmt.Sprintf("upkeep: expired=%d merged=%d active=%d", result.Expired, result.Merged, result.Active)
	if result.Expired == 0 && result.Merged == 0 {
		return result, nil
	}

	after := botMemorySnapshots(rows)
	diff := renderBotMemoryDiff(before, after) // before/after snapshots share content; diff state lines
	latestVersion := int64(0)
	if latest, lerr := qtx.GetLatestBotMemoryVersion(ctx, store.GetLatestBotMemoryVersionParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	}); lerr == nil {
		latestVersion = latest.Version
	} else if !errors.Is(lerr, sql.ErrNoRows) {
		return BotMemoryUpkeepResult{}, lerr
	}
	ver, err := qtx.CreateBotMemoryVersion(ctx, store.CreateBotMemoryVersionParams{
		BotID:          botID,
		OwnerType:      owner.Type,
		OwnerID:        owner.ID,
		Version:        latestVersion + 1,
		Kind:           BotMemoryVersionKindUpkeep,
		Summary:        result.Summary,
		Diff:           diff,
		BeforeSnapshot: encodeBotMemorySnapshot(before),
		AfterSnapshot:  encodeBotMemorySnapshot(after),
		Author:         BotAssetActorSystem,
		SourceType:     BotMemoryUpkeepSource,
		SourceRef:      fmt.Sprintf("upkeep:v%d", latestVersion+1),
		BaseVersion:    latestVersion,
		Status:         BotMemoryVersionStatusApplied,
	})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	ev, err := appendBotAuditEvent(ctx, qtx, bot, BotAuditEventMemoryUpkeep, BotAssetActorSystem,
		BotMemoryUpkeepSource, ver.SourceRef, nil, "", "", ver.Version, BotAuditOutcomeAllowed, "",
		map[string]any{
			"memory_version_id": ver.ID,
			"memory_version":    ver.Version,
			"expired":           result.Expired,
			"merged":            result.Merged,
			"active":            result.Active,
		})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	s.invalidateMemoryCache(owner, bot.ID)
	result.Changed = true
	result.Version = &ver
	result.AuditEvent = &ev
	return result, nil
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

// ListMemoryVersions returns the upkeep/undo version history for a Bot, newest
// first. Versions are append-only.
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

// UndoMemoryVersion restores the maintenance state captured in the target
// version's before-snapshot by creating a new version. Only the latest version
// can be undone so concurrent/later upkeep is never silently overwritten.
func (s *BotMemoryService) UndoMemoryVersion(ctx context.Context, owner OwnerRef, botID, versionID int64) (BotMemoryUpkeepResult, error) {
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

	rows, err := qtx.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	before := botMemorySnapshots(rows)
	result := BotMemoryUpkeepResult{Scanned: len(rows)}

	byID := make(map[int64]int, len(rows))
	for i := range rows {
		byID[rows[i].ID] = i
	}
	for _, entry := range ParseBotMemorySnapshot(target.BeforeSnapshot) {
		idx, ok := byID[entry.ID]
		if !ok {
			continue
		}
		cur := &rows[idx]
		desiredSup := nullInt64FromPtr(entry.SupersededBy)
		desiredExp := nullTimeFromPtr(entry.ExpiredAt)
		if sameNullInt64(cur.SupersededBy, desiredSup) && cur.ExpiredAt.Valid == desiredExp.Valid {
			continue
		}
		if _, err := qtx.RestoreBotMemoryMaintenanceState(ctx, store.RestoreBotMemoryMaintenanceStateParams{
			SupersededBy: desiredSup,
			ExpiredAt:    desiredExp,
			ID:           cur.ID,
		}); err != nil {
			return BotMemoryUpkeepResult{}, err
		}
		cur.SupersededBy = desiredSup
		cur.ExpiredAt = desiredExp
		result.Restored++
	}
	result.Active = countActiveBotMemories(rows, now)
	result.Summary = fmt.Sprintf("undo memory version v%d: restored=%d active=%d", target.Version, result.Restored, result.Active)
	if result.Restored == 0 {
		return result, nil
	}

	after := botMemorySnapshots(rows)
	diff := renderBotMemoryDiff(before, after)
	newVersion := latest.Version + 1
	ver, err := qtx.CreateBotMemoryVersion(ctx, store.CreateBotMemoryVersionParams{
		BotID:          botID,
		OwnerType:      owner.Type,
		OwnerID:        owner.ID,
		Version:        newVersion,
		Kind:           BotMemoryVersionKindUndo,
		Summary:        result.Summary,
		Diff:           diff,
		BeforeSnapshot: encodeBotMemorySnapshot(before),
		AfterSnapshot:  encodeBotMemorySnapshot(after),
		Author:         BotAssetActorOwner,
		SourceType:     BotMemoryUpkeepUndoSource,
		SourceRef:      fmt.Sprintf("undo:%d", target.Version),
		BaseVersion:    latest.Version,
		Status:         BotMemoryVersionStatusApplied,
	})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	ev, err := appendBotAuditEvent(ctx, qtx, bot, BotAuditEventMemoryUpkeepUndo, BotAssetActorOwner,
		BotMemoryUpkeepUndoSource, ver.SourceRef, nil, "", "", ver.Version, BotAuditOutcomeAllowed, "",
		map[string]any{
			"target_version":    target.Version,
			"memory_version_id": ver.ID,
			"memory_version":    ver.Version,
			"restored":          result.Restored,
		})
	if err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotMemoryUpkeepResult{}, err
	}
	s.invalidateMemoryCache(owner, bot.ID)
	result.Changed = true
	result.Version = &ver
	result.AuditEvent = &ev
	return result, nil
}
