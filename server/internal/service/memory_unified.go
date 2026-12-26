package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// memory_unified.go is the unification layer over the three memory systems:
//
//  1. Bot memory   -> bot_memories (bot / project / user / run scopes)
//  2. Project store -> memories (owner/project-scoped, versioned, .learnings.generated.md)
//  3. niuniu-agent native memory -> <workspace>/.niuniu-agent/memory/*.md
//
// Truth ownership (single source of truth per origin):
//   - Bot-authored memories (any scope) live in bot_memories (source = bot_store).
//   - Task/agent-generated project knowledge lives in memories (source = project_store).
//   - Native agent markdown stays the agent's local source; SyncNative copies open
//     entries into memories with a .niuniu-agent/memory/<id>.md source_path anchor
//     (idempotent, reversible; closed/removed native entries archive their mirror).
//
// The unified layer never mirrors bot_memories into memories or vice versa.
// Instead it provides:
//   - scope mapping (bot/project/user/run -> both stores where applicable),
//   - one write entry (Write) that routes by origin/scope,
//   - merged retrieval (Search) with cross-source dedup and conflict detection,
//   - explicit promotion (narrow -> broad) and demotion (broad -> narrow/archive),
//   - an append-only observability log (memory_events: source, hits, conflicts).
//
// Scope mapping for project scope merges TWO complementary slices:
//   - bot_memories scope=project  (Bot-specific project notes),
//   - memories project_id=<id>     (project knowledge shared by all engines/tasks).
// Identical normalized content across sources is collapsed at retrieval time
// (and duplicate writes are reported as dedup events); same-title divergent
// content is surfaced as a conflict instead of silently dropping one side.

const (
	MemorySourceBotStore     = "bot_store"
	MemorySourceProjectStore = "project_store"
	MemorySourceAgentNative  = "agent_native"

	MemoryEventWrite    = "write"
	MemoryEventHit      = "hit"
	MemoryEventConflict = "conflict"
	MemoryEventDedup    = "dedup"
	MemoryEventPromote  = "promote"
	MemoryEventDemote   = "demote"
	MemoryEventSync     = "sync"

	UnifiedOriginBot    = "bot"
	UnifiedOriginTask   = "task"
	UnifiedOriginNative = "native"

	unifiedDefaultMinPromoteConfidence = 0.6
	unifiedProjectMemoryConfidence     = 0.8
	unifiedNativeMemoryConfidence      = 0.7
	nativeMemorySourcePathPrefix       = ".niuniu-agent/memory/"
	unifiedQueryLogMaxRunes            = 200
)

var (
	ErrUnifiedInvalidOrigin      = errors.New("invalid unified memory origin")
	ErrUnifiedInvalidScope       = errors.New("invalid unified memory scope")
	ErrUnifiedInvalidPromotion   = errors.New("invalid memory promotion")
	ErrUnifiedInvalidDemotion    = errors.New("invalid memory demotion")
	ErrUnifiedLowConfidence      = errors.New("memory confidence is below the promotion threshold")
	ErrUnifiedProjectRequired    = errors.New("project id is required")
	ErrUnifiedWorkspaceRequired  = errors.New("workspace id or native dir is required")
	ErrUnifiedBotRequired        = errors.New("bot id is required")
	ErrUnifiedMemoryUnavailable  = errors.New("memory service is unavailable")
	ErrUnifiedMemoryTitleRequire = errors.New("title is required")
)

// UnifiedMemoryService is the single coordination point for the three memory
// systems. Services hold *store.DB (never *sql.DB) for the raw observability log.
type UnifiedMemoryService struct {
	q      *store.Queries
	db     *store.DB
	botMem *BotMemoryService
	memSvc *MemoryService
}

// NewUnifiedMemoryService builds the unification layer over the Bot, project
// and native memory services.
func NewUnifiedMemoryService(q *store.Queries, db *sql.DB, botMem *BotMemoryService, memSvc *MemoryService) *UnifiedMemoryService {
	return &UnifiedMemoryService{q: q, db: store.Wrap(db), botMem: botMem, memSvc: memSvc}
}

// UnifiedMemoryRef points at a memory row in one of the stores.
type UnifiedMemoryRef struct {
	Source   string `json:"source"`
	MemoryID int64  `json:"memory_id,omitempty"`
	NativeID string `json:"native_id,omitempty"`
	Scope    string `json:"scope,omitempty"`
	ScopeID  int64  `json:"scope_id,omitempty"`
}

// UnifiedMemory is one normalized memory independent of its backing store.
type UnifiedMemory struct {
	Source        string             `json:"source"`
	MemoryID      int64              `json:"memory_id,omitempty"`
	NativeID      string             `json:"native_id,omitempty"`
	Scope         string             `json:"scope"`
	ScopeID       int64              `json:"scope_id"`
	Kind          string             `json:"kind"`
	Title         string             `json:"title,omitempty"`
	Content       string             `json:"content"`
	Confidence    float64            `json:"confidence"`
	SourceType    string             `json:"source_type,omitempty"`
	SourceRef     string             `json:"source_ref,omitempty"`
	CredentialRef string             `json:"credential_ref,omitempty"`
	UpdatedAt     time.Time          `json:"updated_at"`
	AlsoIn        []UnifiedMemoryRef `json:"also_in,omitempty"`
	Conflict      bool               `json:"conflict,omitempty"`
	// Backing rows (not serialized) let callers populate typed API responses.
	BotMemory     *store.BotMemory `json:"-"`
	ProjectMemory *store.Memory    `json:"-"`
}

// Ref returns the traceability pointer for this memory.
func (m UnifiedMemory) Ref() UnifiedMemoryRef {
	return UnifiedMemoryRef{Source: m.Source, MemoryID: m.MemoryID, NativeID: m.NativeID, Scope: m.Scope, ScopeID: m.ScopeID}
}

// ScoredUnifiedMemory pairs a unified memory with its relevance score.
type ScoredUnifiedMemory struct {
	Memory UnifiedMemory `json:"memory"`
	Score  float64       `json:"score"`
}

// MemoryConflict records same-title divergent content discovered during
// unified retrieval (both sides are returned, annotated Conflict=true).
type MemoryConflict struct {
	Scope      string             `json:"scope"`
	ScopeID    int64              `json:"scope_id"`
	Title      string             `json:"title"`
	Refs       []UnifiedMemoryRef `json:"refs"`
	Resolution string             `json:"resolution"`
}

// UnifiedSearchInput selects the scope slices to retrieve from. Project scope
// merges bot_memories project rows, the project memories store and (when a
// native dir/workspace is supplied) the workspace's native agent memory layer.
type UnifiedSearchInput struct {
	Owner         OwnerRef
	BotID         int64
	Scopes        []MemoryScopeRef
	Query         string
	Limit         int
	WorkspaceID   *int64
	NativeDir     string
	IncludeNative bool
}

// UnifiedSearchResult reports merged hits, conflicts and per-source hit counts.
type UnifiedSearchResult struct {
	Hits         []ScoredUnifiedMemory `json:"hits"`
	Conflicts    []MemoryConflict      `json:"conflicts"`
	SourceCounts map[string]int        `json:"source_counts"`
	Deduplicated int                   `json:"deduplicated"`
}

// UnifiedWriteInput is the payload for the unified write entry. Origin decides
// which store owns the memory:
//   - bot     -> bot_memories (bot/user/run and Bot-authored project notes)
//   - task    -> memories (project knowledge produced by a task/workspace)
//   - native  -> memories (imported from niuniu-agent markdown)
type UnifiedWriteInput struct {
	Owner         OwnerRef
	BotID         int64
	Origin        string
	Scope         string
	ScopeID       int64
	ProjectID     *int64
	WorkspaceID   *int64
	MemType       string
	Kind          string
	Title         string
	Content       string
	Confidence    *float64
	SourceType    string
	SourceRef     string
	SourcePath    string
	CredentialRef string
	ExpiresAt     *time.Time
	SupersedesID  *int64
}

// UnifiedWriteResult reports where the memory landed and any dedup/conflict.
type UnifiedWriteResult struct {
	Source        string           `json:"source"`
	Scope         string           `json:"scope"`
	ScopeID       int64            `json:"scope_id"`
	MemoryID      int64            `json:"memory_id"`
	Deduplicated  bool             `json:"deduplicated"`
	SupersededID  int64            `json:"superseded_id,omitempty"`
	Conflict      *MemoryConflict  `json:"conflict,omitempty"`
	BotMemory     *store.BotMemory `json:"-"`
	ProjectMemory *store.Memory    `json:"-"`
}

// PromoteMemoryInput promotes a memory from a narrower scope to a broader one.
type PromoteMemoryInput struct {
	Owner         OwnerRef
	BotID         int64
	Source        string // bot_store | project_store
	MemoryID      int64
	TargetScope   string // project | bot
	TargetScopeID int64
	MinConfidence float64
	Reason        string
}

// PromoteMemoryResult reports the promotion outcome.
type PromoteMemoryResult struct {
	Promoted       bool            `json:"promoted"`
	Deduplicated   bool            `json:"deduplicated"`
	TargetSource   string          `json:"target_source"`
	TargetScope    string          `json:"target_scope"`
	TargetScopeID  int64           `json:"target_scope_id"`
	TargetMemoryID int64           `json:"target_memory_id"`
	SourceRef      string          `json:"source_ref"`
	Conflict       *MemoryConflict `json:"conflict,omitempty"`
}

// DemoteMemoryInput demotes a memory (broad -> narrow, or archive).
type DemoteMemoryInput struct {
	Owner          OwnerRef
	BotID          int64
	Source         string // bot_store | project_store
	MemoryID       int64
	TargetScope    string // project | archive
	TargetScopeID  int64
	Reason         string
	OwnerConfirmed bool
}

// DemoteMemoryResult reports the demotion outcome.
type DemoteMemoryResult struct {
	Demoted        bool   `json:"demoted"`
	Deduplicated   bool   `json:"deduplicated"`
	Archived       bool   `json:"archived"`
	TargetSource   string `json:"target_source"`
	TargetScope    string `json:"target_scope"`
	TargetScopeID  int64  `json:"target_scope_id"`
	TargetMemoryID int64  `json:"target_memory_id"`
}

// SyncNativeMemoryInput syncs niuniu-agent markdown memory into the project store.
type SyncNativeMemoryInput struct {
	Owner       OwnerRef
	ProjectID   int64
	WorkspaceID *int64
	NativeDir   string
}

// SyncNativeResult reports incremental native-memory sync counts.
type SyncNativeResult struct {
	Scanned   int `json:"scanned"`
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Archived  int `json:"archived"`
	Conflicts int `json:"conflicts"`
}

// MemoryEvent is one observability row (memory_events).
type MemoryEvent struct {
	ID        int64     `json:"id"`
	OwnerType string    `json:"owner_type"`
	OwnerID   int64     `json:"owner_id"`
	Source    string    `json:"source"`
	EventType string    `json:"event_type"`
	Scope     string    `json:"scope"`
	ScopeID   int64     `json:"scope_id"`
	MemoryRef string    `json:"memory_ref"`
	Query     string    `json:"query"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

// MemoryEventFilter narrows ListEvents.
type MemoryEventFilter struct {
	Source    string
	EventType string
	Scope     string
	Limit     int
}

// MemoryEventStats aggregates the observability log for an owner.
type MemoryEventStats struct {
	Total      int            `json:"total"`
	BySource   map[string]int `json:"by_source"`
	ByType     map[string]int `json:"by_type"`
	Hits       int            `json:"hits"`
	Writes     int            `json:"writes"`
	Conflicts  int            `json:"conflicts"`
	Dedups     int            `json:"dedups"`
	Promotions int            `json:"promotions"`
	Demotions  int            `json:"demotions"`
	Syncs      int            `json:"syncs"`
}

func normalizeUnifiedOrigin(origin string) (string, error) {
	origin = strings.TrimSpace(origin)
	switch origin {
	case "", UnifiedOriginBot, UnifiedOriginTask, UnifiedOriginNative:
		return origin, nil
	}
	return "", ErrUnifiedInvalidOrigin
}

func normalizedMemoryKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Join(strings.Fields(s), " ")
}

func unifiedContentHash(s string) string {
	sum := sha256.Sum256([]byte(normalizedMemoryKey(s)))
	return hex.EncodeToString(sum[:])
}

func unifiedTruncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func (s *UnifiedMemoryService) recordEvent(ctx context.Context, owner OwnerRef, source, eventType, scope string, scopeID int64, ref, query string, detail map[string]any) {
	if s.db == nil {
		return
	}
	detailJSON := "{}"
	if len(detail) > 0 {
		if b, err := json.Marshal(detail); err == nil {
			detailJSON = string(b)
		}
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO memory_events (owner_type, owner_id, source, event_type, scope, scope_id, memory_ref, query, detail)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		owner.Type, owner.ID, source, eventType, scope, scopeID, ref, unifiedTruncateRunes(strings.TrimSpace(query), unifiedQueryLogMaxRunes), detailJSON,
	); err != nil {
		slog.Warn("memory: record event failed", "owner_type", owner.Type, "owner_id", owner.ID, "event", eventType, "error", err)
	}
}

// ListEvents returns observability events newest-first for an owner.
func (s *UnifiedMemoryService) ListEvents(ctx context.Context, owner OwnerRef, filter MemoryEventFilter) ([]MemoryEvent, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if s.db == nil {
		return []MemoryEvent{}, nil
	}
	q := `SELECT id, owner_type, owner_id, source, event_type, scope, scope_id, memory_ref, query, detail, created_at
	      FROM memory_events WHERE owner_type = ? AND owner_id = ?`
	args := []any{owner.Type, owner.ID}
	if src := strings.TrimSpace(filter.Source); src != "" {
		q += ` AND source = ?`
		args = append(args, src)
	}
	if et := strings.TrimSpace(filter.EventType); et != "" {
		q += ` AND event_type = ?`
		args = append(args, et)
	}
	if sc := strings.TrimSpace(filter.Scope); sc != "" {
		q += ` AND scope = ?`
		args = append(args, sc)
	}
	q += ` ORDER BY id DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemoryEvent{}
	for rows.Next() {
		var ev MemoryEvent
		if err := rows.Scan(&ev.ID, &ev.OwnerType, &ev.OwnerID, &ev.Source, &ev.EventType,
			&ev.Scope, &ev.ScopeID, &ev.MemoryRef, &ev.Query, &ev.Detail, &ev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, rows.Err()
}

// EventStats aggregates the observability log per source and event type.
func (s *UnifiedMemoryService) EventStats(ctx context.Context, owner OwnerRef) (MemoryEventStats, error) {
	stats := MemoryEventStats{BySource: map[string]int{}, ByType: map[string]int{}}
	if err := normalizeOwner(owner); err != nil {
		return stats, err
	}
	if s.db == nil {
		return stats, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT source, event_type, COUNT(*) FROM memory_events
		 WHERE owner_type = ? AND owner_id = ?
		 GROUP BY source, event_type`, owner.Type, owner.ID)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var src, typ string
		var n int
		if err := rows.Scan(&src, &typ, &n); err != nil {
			return stats, err
		}
		stats.BySource[src] += n
		stats.ByType[typ] += n
		stats.Total += n
		switch typ {
		case MemoryEventHit:
			stats.Hits += n
		case MemoryEventWrite:
			stats.Writes += n
		case MemoryEventConflict:
			stats.Conflicts += n
		case MemoryEventDedup:
			stats.Dedups += n
		case MemoryEventPromote:
			stats.Promotions += n
		case MemoryEventDemote:
			stats.Demotions += n
		case MemoryEventSync:
			stats.Syncs += n
		}
	}
	return stats, rows.Err()
}

func unifiedBotMemoryRef(id int64) string     { return fmt.Sprintf("bot:%d", id) }
func unifiedProjectMemoryRef(id int64) string { return fmt.Sprintf("project:%d", id) }
func unifiedNativeMemoryRef(id string) string { return "native:" + id }

func (s *UnifiedMemoryService) resolveProjectForOwner(ctx context.Context, owner OwnerRef, projectID int64) (store.Project, error) {
	if projectID <= 0 {
		return store.Project{}, ErrBotMemoryInvalidScopeID
	}
	p, err := s.q.GetProject(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Project{}, ErrBotMemoryInvalidScopeID
	}
	if err != nil {
		return store.Project{}, err
	}
	if p.OwnerType != owner.Type || p.OwnerID != owner.ID {
		return store.Project{}, ErrBotOwnerMismatch
	}
	return p, nil
}

// Write is the unified write entry. It validates secrets, routes by origin and
// scope, records dedup/conflict/observability events and returns the persisted
// row together with its source store.
func (s *UnifiedMemoryService) Write(ctx context.Context, in UnifiedWriteInput) (UnifiedWriteResult, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return UnifiedWriteResult{}, err
	}
	origin, err := normalizeUnifiedOrigin(in.Origin)
	if err != nil {
		return UnifiedWriteResult{}, err
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		if origin == UnifiedOriginTask || origin == UnifiedOriginNative || (in.ProjectID != nil && in.WorkspaceID != nil) {
			scope = BotMemoryScopeProject
		} else {
			scope = BotMemoryScopeBot
		}
	}
	if !IsValidBotMemoryScope(scope) {
		return UnifiedWriteResult{}, ErrUnifiedInvalidScope
	}
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return UnifiedWriteResult{}, ErrBotMemoryContentRequired
	}
	if len(content) > maxBotMemoryContentBytes {
		return UnifiedWriteResult{}, ErrBotMemoryContentTooLong
	}
	if containsSensitiveMemoryValue(content) {
		return UnifiedWriteResult{}, ErrBotMemorySensitive
	}

	// Project scope routes to bot_memories for Bot-authored notes and to the
	// shared project store for task/native-generated knowledge.
	if scope == BotMemoryScopeProject {
		projectID := in.ScopeID
		if projectID == 0 && in.ProjectID != nil {
			projectID = *in.ProjectID
		}
		if projectID <= 0 {
			return UnifiedWriteResult{}, ErrUnifiedProjectRequired
		}
		if _, err := s.resolveProjectForOwner(ctx, in.Owner, projectID); err != nil {
			return UnifiedWriteResult{}, err
		}
		if origin == "" && in.BotID > 0 && in.WorkspaceID == nil {
			origin = UnifiedOriginBot
		}
		if origin == UnifiedOriginBot {
			return s.writeBotProjectScope(ctx, in, projectID, content)
		}
		return s.writeProjectStore(ctx, in, origin, projectID, content)
	}

	// bot / user / run scopes live in bot_memories.
	if s.botMem == nil {
		return UnifiedWriteResult{}, ErrUnifiedMemoryUnavailable
	}
	if in.BotID <= 0 {
		return UnifiedWriteResult{}, ErrUnifiedBotRequired
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = strings.TrimSpace(in.MemType)
	}
	sourceType := strings.TrimSpace(in.SourceType)
	if sourceType == "" {
		switch origin {
		case UnifiedOriginTask:
			sourceType = BotMemorySourceTaskResult
		case UnifiedOriginNative:
			sourceType = BotMemorySourceBotReflection
		}
	}
	res, err := s.botMem.Write(ctx, WriteBotMemoryInput{
		Owner:         in.Owner,
		BotID:         in.BotID,
		Scope:         scope,
		ScopeID:       in.ScopeID,
		Kind:          kind,
		Content:       content,
		Confidence:    in.Confidence,
		SourceType:    sourceType,
		SourceRef:     botMemorySourceRefWithTitle(in.SourceRef, in.Title),
		CredentialRef: in.CredentialRef,
		ExpiresAt:     in.ExpiresAt,
		SupersedesID:  in.SupersedesID,
	})
	if err != nil {
		return UnifiedWriteResult{}, err
	}
	m := res.Memory
	evType := MemoryEventWrite
	if res.Deduplicated {
		evType = MemoryEventDedup
	}
	s.recordEvent(ctx, in.Owner, MemorySourceBotStore, evType, m.Scope, m.ScopeID, unifiedBotMemoryRef(m.ID), "", map[string]any{
		"kind": m.Kind, "deduplicated": res.Deduplicated, "superseded_id": res.SupersededID,
	})
	return UnifiedWriteResult{
		Source:       MemorySourceBotStore,
		Scope:        m.Scope,
		ScopeID:      m.ScopeID,
		MemoryID:     m.ID,
		Deduplicated: res.Deduplicated,
		SupersededID: res.SupersededID,
		BotMemory:    &m,
	}, nil
}

func (s *UnifiedMemoryService) writeBotProjectScope(ctx context.Context, in UnifiedWriteInput, projectID int64, content string) (UnifiedWriteResult, error) {
	if s.botMem == nil {
		return UnifiedWriteResult{}, ErrUnifiedMemoryUnavailable
	}
	if in.BotID <= 0 {
		return UnifiedWriteResult{}, ErrUnifiedBotRequired
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = strings.TrimSpace(in.MemType)
	}
	res, err := s.botMem.Write(ctx, WriteBotMemoryInput{
		Owner:         in.Owner,
		BotID:         in.BotID,
		Scope:         BotMemoryScopeProject,
		ScopeID:       projectID,
		Kind:          kind,
		Content:       content,
		Confidence:    in.Confidence,
		SourceType:    in.SourceType,
		SourceRef:     botMemorySourceRefWithTitle(in.SourceRef, in.Title),
		CredentialRef: in.CredentialRef,
		ExpiresAt:     in.ExpiresAt,
		SupersedesID:  in.SupersedesID,
	})
	if err != nil {
		return UnifiedWriteResult{}, err
	}
	m := res.Memory
	var conflict *MemoryConflict
	// Cross-source check against the shared project store: an identical
	// content already present is reported as a dedup event (both stores keep
	// their own truth, unified retrieval collapses them); a same-title
	// divergent entry is reported as a conflict.
	if s.memSvc != nil && strings.TrimSpace(in.Title) != "" {
		if existing, lerr := s.memSvc.ListForProject(ctx, projectID, ""); lerr == nil {
			titleKey := normalizedMemoryKey(in.Title)
			for _, pm := range existing {
				if normalizedMemoryKey(pm.Title) != titleKey {
					continue
				}
				if normalizedMemoryKey(pm.Content) == normalizedMemoryKey(content) {
					s.recordEvent(ctx, in.Owner, MemorySourceBotStore, MemoryEventDedup, BotMemoryScopeProject, projectID,
						unifiedBotMemoryRef(m.ID), "", map[string]any{
							"also_in": unifiedProjectMemoryRef(pm.ID), "reason": "identical_content_in_project_store",
						})
				} else {
					conflict = &MemoryConflict{
						Scope: BotMemoryScopeProject, ScopeID: projectID, Title: strings.TrimSpace(in.Title),
						Refs: []UnifiedMemoryRef{
							{Source: MemorySourceBotStore, MemoryID: m.ID, Scope: BotMemoryScopeProject, ScopeID: projectID},
							{Source: MemorySourceProjectStore, MemoryID: pm.ID, Scope: BotMemoryScopeProject, ScopeID: projectID},
						},
						Resolution: "returned_both",
					}
					s.recordEvent(ctx, in.Owner, MemorySourceProjectStore, MemoryEventConflict, BotMemoryScopeProject, projectID,
						unifiedProjectMemoryRef(pm.ID), "", map[string]any{
							"title": strings.TrimSpace(in.Title),
							"left":  unifiedBotMemoryRef(m.ID), "right": unifiedProjectMemoryRef(pm.ID),
							"resolution": "returned_both",
						})
				}
			}
		}
	}
	evType := MemoryEventWrite
	if res.Deduplicated {
		evType = MemoryEventDedup
	}
	s.recordEvent(ctx, in.Owner, MemorySourceBotStore, evType, BotMemoryScopeProject, projectID, unifiedBotMemoryRef(m.ID), "", map[string]any{
		"kind": m.Kind, "deduplicated": res.Deduplicated, "superseded_id": res.SupersededID,
	})
	return UnifiedWriteResult{
		Source:       MemorySourceBotStore,
		Scope:        BotMemoryScopeProject,
		ScopeID:      projectID,
		MemoryID:     m.ID,
		Deduplicated: res.Deduplicated,
		SupersededID: res.SupersededID,
		Conflict:     conflict,
		BotMemory:    &m,
	}, nil
}

func (s *UnifiedMemoryService) writeProjectStore(ctx context.Context, in UnifiedWriteInput, origin string, projectID int64, content string) (UnifiedWriteResult, error) {
	if s.memSvc == nil {
		return UnifiedWriteResult{}, ErrUnifiedMemoryUnavailable
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return UnifiedWriteResult{}, ErrUnifiedMemoryTitleRequire
	}
	memType := strings.TrimSpace(in.MemType)
	if memType == "" {
		memType = botKindToMemType(in.Kind)
	}
	memType = normalizeMemType(memType)
	source := strings.TrimSpace(in.SourceType)
	if source == "" {
		if origin == UnifiedOriginNative {
			source = "extract"
		} else {
			source = "generate"
		}
	}
	source = normalizeMemSource(source)

	existing, err := s.memSvc.ListForProject(ctx, projectID, "")
	if err != nil {
		return UnifiedWriteResult{}, err
	}
	titleKey := normalizedMemoryKey(title)
	var prev *store.Memory
	for i := range existing {
		if normalizedMemoryKey(existing[i].Title) == titleKey {
			prev = &existing[i]
			break
		}
	}
	if prev != nil {
		if normalizedMemoryKey(prev.Content) == normalizedMemoryKey(content) {
			s.recordEvent(ctx, in.Owner, MemorySourceProjectStore, MemoryEventDedup, BotMemoryScopeProject, projectID,
				unifiedProjectMemoryRef(prev.ID), "", map[string]any{"title": prev.Title, "reason": "identical_title_and_content"})
			cp := *prev
			return UnifiedWriteResult{
				Source: MemorySourceProjectStore, Scope: BotMemoryScopeProject, ScopeID: projectID,
				MemoryID: prev.ID, Deduplicated: true, ProjectMemory: &cp,
			}, nil
		}
		updated, uerr := s.memSvc.Update(ctx, prev.ID, UpdateMemoryInput{
			MemType: memType, Title: title, Content: content, Source: source, SourcePath: in.SourcePath,
		})
		if uerr != nil {
			return UnifiedWriteResult{}, uerr
		}
		conflict := &MemoryConflict{
			Scope: BotMemoryScopeProject, ScopeID: projectID, Title: title,
			Refs:       []UnifiedMemoryRef{{Source: MemorySourceProjectStore, MemoryID: prev.ID, Scope: BotMemoryScopeProject, ScopeID: projectID}},
			Resolution: "updated_existing",
		}
		s.recordEvent(ctx, in.Owner, MemorySourceProjectStore, MemoryEventConflict, BotMemoryScopeProject, projectID,
			unifiedProjectMemoryRef(prev.ID), "", map[string]any{
				"title": title, "resolution": "updated_existing", "version": updated.Version,
			})
		s.recordEvent(ctx, in.Owner, MemorySourceProjectStore, MemoryEventWrite, BotMemoryScopeProject, projectID,
			unifiedProjectMemoryRef(updated.ID), "", map[string]any{"title": title, "mem_type": updated.MemType, "source": updated.Source})
		return UnifiedWriteResult{
			Source: MemorySourceProjectStore, Scope: BotMemoryScopeProject, ScopeID: projectID,
			MemoryID: updated.ID, Conflict: conflict, ProjectMemory: &updated,
		}, nil
	}
	created, cerr := s.memSvc.Create(ctx, CreateMemoryInput{
		Owner:       in.Owner,
		ProjectID:   &projectID,
		WorkspaceID: in.WorkspaceID,
		MemType:     memType,
		Title:       title,
		Content:     content,
		Source:      source,
		SourcePath:  in.SourcePath,
	})
	if cerr != nil {
		return UnifiedWriteResult{}, cerr
	}
	s.recordEvent(ctx, in.Owner, MemorySourceProjectStore, MemoryEventWrite, BotMemoryScopeProject, projectID,
		unifiedProjectMemoryRef(created.ID), "", map[string]any{"title": created.Title, "mem_type": created.MemType, "source": created.Source})
	return UnifiedWriteResult{
		Source: MemorySourceProjectStore, Scope: BotMemoryScopeProject, ScopeID: projectID,
		MemoryID: created.ID, ProjectMemory: &created,
	}, nil
}

// Search merges the requested scope slices across the three memory systems,
// deduplicating identical content and surfacing same-title conflicts. Every
// returned hit is recorded in memory_events.
func (s *UnifiedMemoryService) Search(ctx context.Context, in UnifiedSearchInput) (UnifiedSearchResult, error) {
	res := UnifiedSearchResult{
		Hits:         []ScoredUnifiedMemory{},
		Conflicts:    []MemoryConflict{},
		SourceCounts: map[string]int{},
	}
	if err := normalizeOwner(in.Owner); err != nil {
		return res, err
	}
	if in.BotID > 0 && s.botMem != nil {
		if _, err := s.getBotForOwnerUnified(ctx, in.Owner, in.BotID); err != nil {
			return res, err
		}
	}
	now := time.Now()
	var candidates []UnifiedMemory
	for _, ref := range in.Scopes {
		scope := strings.TrimSpace(ref.Scope)
		if !IsValidBotMemoryScope(scope) {
			return res, ErrUnifiedInvalidScope
		}
		scopeID := ref.ScopeID
		if scope == BotMemoryScopeBot && scopeID != 0 {
			return res, ErrBotMemoryInvalidScopeID
		}
		if scope == BotMemoryScopeUser && scopeID == 0 && in.Owner.Type == "user" {
			scopeID = in.Owner.ID
		}
		if (scope == BotMemoryScopeProject || scope == BotMemoryScopeRun) && scopeID <= 0 {
			return res, ErrBotMemoryInvalidScopeID
		}
		if scope == BotMemoryScopeProject {
			if _, err := s.resolveProjectForOwner(ctx, in.Owner, scopeID); err != nil {
				return res, err
			}
		}

		// 1. bot_memories slice (bot / user / run / Bot-authored project note).
		if in.BotID > 0 && s.botMem != nil {
			rows, err := s.q.ListActiveBotMemoriesByScope(ctx, store.ListActiveBotMemoriesByScopeParams{
				BotID:     in.BotID,
				OwnerType: in.Owner.Type,
				OwnerID:   in.Owner.ID,
				Scope:     scope,
				ScopeID:   scopeID,
			})
			if err != nil {
				return res, err
			}
			for _, m := range rows {
				if !botMemoryActive(m, now) {
					continue
				}
				if containsSensitiveMemoryValue(m.Content) || containsSensitiveMemoryValue(m.CredentialRef) {
					continue
				}
				bm := m
				candidates = append(candidates, UnifiedMemory{
					Source:        MemorySourceBotStore,
					MemoryID:      m.ID,
					Scope:         m.Scope,
					ScopeID:       m.ScopeID,
					Kind:          m.Kind,
					Title:         botMemoryTitleFromSourceRef(m.SourceRef),
					Content:       m.Content,
					Confidence:    m.Confidence,
					SourceType:    m.SourceType,
					SourceRef:     m.SourceRef,
					CredentialRef: m.CredentialRef,
					UpdatedAt:     m.UpdatedAt,
					BotMemory:     &bm,
				})
			}
		}

		// 2. Shared project store + 3. native agent markdown (project scope).
		if scope == BotMemoryScopeProject {
			if s.memSvc != nil {
				rows, err := s.memSvc.ListForProject(ctx, scopeID, "")
				if err != nil {
					return res, err
				}
				for _, m := range rows {
					if containsSensitiveMemoryValue(m.Content) {
						continue
					}
					pm := m
					candidates = append(candidates, UnifiedMemory{
						Source:        MemorySourceProjectStore,
						MemoryID:      m.ID,
						Scope:         BotMemoryScopeProject,
						ScopeID:       scopeID,
						Kind:          m.MemType,
						Title:         m.Title,
						Content:       m.Content,
						Confidence:    unifiedProjectMemoryConfidence,
						SourceType:    m.Source,
						SourceRef:     m.SourcePath,
						UpdatedAt:     m.UpdatedAt,
						ProjectMemory: &pm,
					})
				}
			}
			dir, derr := s.resolveNativeDir(ctx, in.Owner, in.WorkspaceID, in.NativeDir)
			if derr != nil {
				return res, derr
			}
			if dir != "" && (in.IncludeNative || strings.TrimSpace(in.NativeDir) != "") {
				entries, _ := readNativeMemoryDir(dir)
				for _, e := range entries {
					if e.closed(now) || containsSensitiveMemoryValue(e.Content) {
						continue
					}
					candidates = append(candidates, UnifiedMemory{
						Source:     MemorySourceAgentNative,
						NativeID:   e.ID,
						Scope:      BotMemoryScopeProject,
						ScopeID:    scopeID,
						Kind:       e.Type,
						Title:      e.Title,
						Content:    e.Content,
						Confidence: unifiedNativeMemoryConfidence,
						SourceType: UnifiedOriginNative,
						SourceRef:  filepath.Join(nativeMemorySourcePathPrefix, e.ID+".md"),
						UpdatedAt:  e.Updated,
					})
				}
			}
		}
	}

	terms := botMemoryQueryTerms(in.Query)
	lowerQuery := strings.ToLower(strings.TrimSpace(in.Query))
	scored := make([]ScoredUnifiedMemory, 0, len(candidates))
	for _, c := range candidates {
		scored = append(scored, ScoredUnifiedMemory{Memory: c, Score: scoreUnifiedMemory(c, terms, lowerQuery, now)})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].Score != scored[j].Score {
			return scored[i].Score > scored[j].Score
		}
		if !scored[i].Memory.UpdatedAt.Equal(scored[j].Memory.UpdatedAt) {
			return scored[i].Memory.UpdatedAt.After(scored[j].Memory.UpdatedAt)
		}
		if scored[i].Memory.Source != scored[j].Memory.Source {
			return scored[i].Memory.Source < scored[j].Memory.Source
		}
		return scored[i].Memory.MemoryID > scored[j].Memory.MemoryID
	})

	// Cross-source dedup: identical normalized content collapses into the
	// highest-ranked candidate; the alternate ref is kept on AlsoIn and logged.
	seen := map[string]int{}
	deduped := make([]ScoredUnifiedMemory, 0, len(scored))
	for _, hit := range scored {
		key := unifiedContentHash(hit.Memory.Content)
		if idx, ok := seen[key]; ok {
			kept := deduped[idx]
			ref := hit.Memory.Ref()
			deduped[idx].Memory.AlsoIn = append(deduped[idx].Memory.AlsoIn, ref)
			res.Deduplicated++
			s.recordEvent(ctx, in.Owner, hit.Memory.Source, MemoryEventDedup, hit.Memory.Scope, hit.Memory.ScopeID,
				unifiedRefString(ref), in.Query, map[string]any{
					"kept": unifiedRefString(kept.Memory.Ref()), "dropped": unifiedRefString(ref),
					"reason": "identical_content",
				})
			continue
		}
		seen[key] = len(deduped)
		deduped = append(deduped, hit)
	}

	// Conflict detection: same non-empty normalized title, divergent content.
	byTitle := map[string][]int{}
	for i := range deduped {
		titleKey := normalizedMemoryKey(deduped[i].Memory.Title)
		if titleKey == "" {
			continue
		}
		byTitle[titleKey] = append(byTitle[titleKey], i)
	}
	conflictTitles := make([]string, 0)
	for titleKey, idxs := range byTitle {
		if len(idxs) < 2 {
			continue
		}
		distinct := map[string]bool{}
		for _, i := range idxs {
			distinct[unifiedContentHash(deduped[i].Memory.Content)] = true
		}
		if len(distinct) < 2 {
			continue
		}
		conflictTitles = append(conflictTitles, titleKey)
	}
	sort.Strings(conflictTitles)
	for _, titleKey := range conflictTitles {
		idxs := byTitle[titleKey]
		refs := make([]UnifiedMemoryRef, 0, len(idxs))
		for _, i := range idxs {
			deduped[i].Memory.Conflict = true
			refs = append(refs, deduped[i].Memory.Ref())
		}
		first := deduped[idxs[0]].Memory
		conflict := MemoryConflict{
			Scope: first.Scope, ScopeID: first.ScopeID, Title: first.Title, Refs: refs, Resolution: "returned_both",
		}
		res.Conflicts = append(res.Conflicts, conflict)
		s.recordEvent(ctx, in.Owner, MemorySourceProjectStore, MemoryEventConflict, first.Scope, first.ScopeID,
			unifiedRefString(refs[0]), in.Query, map[string]any{
				"title": first.Title, "refs": refs, "resolution": "returned_both",
			})
	}

	limit := in.Limit
	if limit <= 0 {
		limit = maxBotMemoryQueryLimit
	}
	if limit > maxBotMemoryQueryLimit {
		limit = maxBotMemoryQueryLimit
	}
	if len(deduped) > limit {
		deduped = deduped[:limit]
	}
	res.Hits = deduped

	var botHitIDs []int64
	for i := range res.Hits {
		h := &res.Hits[i]
		res.SourceCounts[h.Memory.Source]++
		s.recordEvent(ctx, in.Owner, h.Memory.Source, MemoryEventHit, h.Memory.Scope, h.Memory.ScopeID,
			unifiedRefString(h.Memory.Ref()), in.Query, map[string]any{"score": h.Score})
		if h.Memory.Source == MemorySourceBotStore && h.Memory.MemoryID > 0 {
			botHitIDs = append(botHitIDs, h.Memory.MemoryID)
		}
	}
	if len(botHitIDs) > 0 && s.botMem != nil {
		if err := s.botMem.TouchLastUsed(ctx, botHitIDs); err != nil {
			slog.Warn("memory: touch last_used_at failed", "error", err)
		}
	}
	return res, nil
}

func (s *UnifiedMemoryService) getBotForOwnerUnified(ctx context.Context, owner OwnerRef, botID int64) (store.Bot, error) {
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{ID: botID, OwnerType: owner.Type, OwnerID: owner.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return bot, err
}

func unifiedRefString(ref UnifiedMemoryRef) string {
	switch ref.Source {
	case MemorySourceBotStore:
		return unifiedBotMemoryRef(ref.MemoryID)
	case MemorySourceProjectStore:
		return unifiedProjectMemoryRef(ref.MemoryID)
	case MemorySourceAgentNative:
		return unifiedNativeMemoryRef(ref.NativeID)
	}
	return ref.Source
}

func (s *UnifiedMemoryService) resolveNativeDir(ctx context.Context, owner OwnerRef, workspaceID *int64, explicit string) (string, error) {
	if d := strings.TrimSpace(explicit); d != "" {
		return d, nil
	}
	if workspaceID == nil || *workspaceID <= 0 {
		return "", nil
	}
	ws, err := s.q.GetWorkspace(ctx, *workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrBotMemoryInvalidScopeID
	}
	if err != nil {
		return "", err
	}
	if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return "", ErrBotOwnerMismatch
	}
	if strings.TrimSpace(ws.Path) == "" {
		return "", nil
	}
	return filepath.Join(ws.Path, ".niuniu-agent", "memory"), nil
}

func scoreUnifiedMemory(m UnifiedMemory, terms []string, lowerQuery string, now time.Time) float64 {
	score := m.Confidence * 0.5
	lowerTitle := strings.ToLower(m.Title)
	lowerContent := strings.ToLower(m.Content)
	lowerKind := strings.ToLower(m.Kind)
	matched := 0
	for _, term := range terms {
		hit := false
		if strings.Contains(lowerTitle, term) {
			score += 0.5
			hit = true
		}
		if strings.Contains(lowerContent, term) || strings.Contains(lowerKind, term) {
			hit = true
		}
		if hit {
			matched++
		}
	}
	if len(terms) > 0 {
		score += float64(matched) / float64(len(terms)) * 1.5
	}
	if lowerQuery != "" && (strings.Contains(lowerTitle, lowerQuery) || strings.Contains(lowerContent, lowerQuery)) {
		score += 1.0
	}
	switch m.Source {
	case MemorySourceBotStore:
		switch m.Scope {
		case BotMemoryScopeRun:
			score *= 1.15
		case BotMemoryScopeProject:
			score *= 1.10
		case BotMemoryScopeUser:
			score *= 1.05
		}
	case MemorySourceProjectStore, MemorySourceAgentNative:
		if m.Scope == BotMemoryScopeProject {
			score *= 1.08
		}
	}
	ageDays := now.Sub(m.UpdatedAt).Hours() / 24
	if ageDays < 0 {
		ageDays = 0
	}
	score += 0.1 / (1 + ageDays/30)
	return score
}

// Promote widens a memory's scope:
//   - bot_store run -> project (shared project store) or -> bot
//   - bot_store project/user -> bot
//   - project_store -> bot
//
// Promotion is gated on active state, non-sensitive content and a confidence
// threshold (default 0.6). An identical target memory is deduplicated rather
// than duplicated. The source memory is kept (reversible) and linked through
// source_ref = "promoted_from:<source>:<id>".
func (s *UnifiedMemoryService) Promote(ctx context.Context, in PromoteMemoryInput) (PromoteMemoryResult, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return PromoteMemoryResult{}, err
	}
	minConf := in.MinConfidence
	if minConf <= 0 {
		minConf = unifiedDefaultMinPromoteConfidence
	}
	targetScope := strings.TrimSpace(in.TargetScope)
	source := strings.TrimSpace(in.Source)
	var out PromoteMemoryResult

	switch source {
	case MemorySourceBotStore:
		if s.botMem == nil {
			return out, ErrUnifiedMemoryUnavailable
		}
		if in.BotID <= 0 {
			return out, ErrUnifiedBotRequired
		}
		bm, err := s.botMem.Get(ctx, in.Owner, in.BotID, in.MemoryID)
		if err != nil {
			return out, err
		}
		if !botMemoryActive(bm, time.Now()) {
			return out, ErrUnifiedInvalidPromotion
		}
		if containsSensitiveMemoryValue(bm.Content) {
			return out, ErrBotMemorySensitive
		}
		if targetScope == BotMemoryScopeBot {
			if bm.Scope == BotMemoryScopeBot {
				return out, ErrUnifiedInvalidPromotion
			}
		} else if targetScope == BotMemoryScopeProject {
			if bm.Scope != BotMemoryScopeRun {
				return out, ErrUnifiedInvalidPromotion
			}
		} else {
			return out, ErrUnifiedInvalidPromotion
		}
		if bm.Confidence < minConf {
			return out, ErrUnifiedLowConfidence
		}
		sourceRef := fmt.Sprintf("promoted_from:%s:%d", MemorySourceBotStore, bm.ID)
		if strings.TrimSpace(in.Reason) != "" {
			sourceRef += " reason=" + strings.TrimSpace(in.Reason)
		}
		if targetScope == BotMemoryScopeProject {
			projectID := in.TargetScopeID
			if projectID <= 0 {
				projectID = bm.ScopeID
			}
			if _, err := s.resolveProjectForOwner(ctx, in.Owner, projectID); err != nil {
				return out, err
			}
			if s.memSvc == nil {
				return out, ErrUnifiedMemoryUnavailable
			}
			if existing, found, lerr := s.findProjectByContent(ctx, projectID, bm.Content); lerr != nil {
				return out, lerr
			} else if found {
				out = PromoteMemoryResult{
					Deduplicated: true, TargetSource: MemorySourceProjectStore, TargetScope: BotMemoryScopeProject,
					TargetScopeID: projectID, TargetMemoryID: existing.ID, SourceRef: sourceRef,
				}
				s.recordEvent(ctx, in.Owner, MemorySourceBotStore, MemoryEventPromote, BotMemoryScopeProject, projectID,
					unifiedBotMemoryRef(bm.ID), "", map[string]any{
						"from": unifiedBotMemoryRef(bm.ID), "to": unifiedProjectMemoryRef(existing.ID),
						"deduplicated": true, "reason": in.Reason,
					})
				return out, nil
			}
			m, cerr := s.memSvc.Create(ctx, CreateMemoryInput{
				Owner: in.Owner, ProjectID: &projectID,
				MemType: botKindToMemType(bm.Kind), Title: deriveMemoryTitle(bm.Content, 80), Content: bm.Content,
				Source: "generate", SourcePath: sourceRef,
			})
			if cerr != nil {
				return out, cerr
			}
			out = PromoteMemoryResult{
				Promoted: true, TargetSource: MemorySourceProjectStore, TargetScope: BotMemoryScopeProject,
				TargetScopeID: projectID, TargetMemoryID: m.ID, SourceRef: sourceRef,
			}
		} else {
			if existing, found, lerr := s.findBotMemoryByContent(ctx, in.Owner, in.BotID, BotMemoryScopeBot, 0, bm.Content); lerr != nil {
				return out, lerr
			} else if found {
				out = PromoteMemoryResult{
					Deduplicated: true, TargetSource: MemorySourceBotStore, TargetScope: BotMemoryScopeBot,
					TargetScopeID: 0, TargetMemoryID: existing.ID, SourceRef: sourceRef,
				}
				s.recordEvent(ctx, in.Owner, MemorySourceBotStore, MemoryEventPromote, BotMemoryScopeBot, 0,
					unifiedBotMemoryRef(bm.ID), "", map[string]any{
						"from": unifiedBotMemoryRef(bm.ID), "to": unifiedBotMemoryRef(existing.ID),
						"deduplicated": true, "reason": in.Reason,
					})
				return out, nil
			}
			res, werr := s.botMem.Write(ctx, WriteBotMemoryInput{
				Owner: in.Owner, BotID: in.BotID, Scope: BotMemoryScopeBot, Kind: bm.Kind, Content: bm.Content,
				Confidence: &bm.Confidence, SourceType: BotMemorySourceBotReflection, SourceRef: sourceRef,
			})
			if werr != nil {
				return out, werr
			}
			out = PromoteMemoryResult{
				Promoted: !res.Deduplicated, Deduplicated: res.Deduplicated, TargetSource: MemorySourceBotStore,
				TargetScope: BotMemoryScopeBot, TargetScopeID: 0, TargetMemoryID: res.Memory.ID, SourceRef: sourceRef,
			}
		}
	case MemorySourceProjectStore:
		if s.memSvc == nil {
			return out, ErrUnifiedMemoryUnavailable
		}
		m, err := s.memSvc.Get(ctx, in.MemoryID)
		if err != nil {
			return out, err
		}
		if m.OwnerType != in.Owner.Type || m.OwnerID != in.Owner.ID {
			return out, ErrMemoryNotFound
		}
		if m.DeletedAt.Valid || m.SupersededBy.Valid {
			return out, ErrUnifiedInvalidPromotion
		}
		if containsSensitiveMemoryValue(m.Content) {
			return out, ErrBotMemorySensitive
		}
		if targetScope != BotMemoryScopeBot {
			return out, ErrUnifiedInvalidPromotion
		}
		if unifiedProjectMemoryConfidence < minConf {
			return out, ErrUnifiedLowConfidence
		}
		if s.botMem == nil {
			return out, ErrUnifiedMemoryUnavailable
		}
		if in.BotID <= 0 {
			return out, ErrUnifiedBotRequired
		}
		content := m.Title + ": " + m.Content
		sourceRef := fmt.Sprintf("promoted_from:%s:%d", MemorySourceProjectStore, m.ID)
		if strings.TrimSpace(in.Reason) != "" {
			sourceRef += " reason=" + strings.TrimSpace(in.Reason)
		}
		if existing, found, lerr := s.findBotMemoryByContent(ctx, in.Owner, in.BotID, BotMemoryScopeBot, 0, content); lerr != nil {
			return out, lerr
		} else if found {
			out = PromoteMemoryResult{
				Deduplicated: true, TargetSource: MemorySourceBotStore, TargetScope: BotMemoryScopeBot,
				TargetScopeID: 0, TargetMemoryID: existing.ID, SourceRef: sourceRef,
			}
			s.recordEvent(ctx, in.Owner, MemorySourceProjectStore, MemoryEventPromote, BotMemoryScopeBot, 0,
				unifiedProjectMemoryRef(m.ID), "", map[string]any{
					"from": unifiedProjectMemoryRef(m.ID), "to": unifiedBotMemoryRef(existing.ID),
					"deduplicated": true, "reason": in.Reason,
				})
			return out, nil
		}
		conf := unifiedProjectMemoryConfidence
		res, werr := s.botMem.Write(ctx, WriteBotMemoryInput{
			Owner: in.Owner, BotID: in.BotID, Scope: BotMemoryScopeBot, Kind: memTypeToBotKind(m.MemType),
			Content: content, Confidence: &conf, SourceType: BotMemorySourceBotReflection, SourceRef: sourceRef,
		})
		if werr != nil {
			return out, werr
		}
		out = PromoteMemoryResult{
			Promoted: !res.Deduplicated, Deduplicated: res.Deduplicated, TargetSource: MemorySourceBotStore,
			TargetScope: BotMemoryScopeBot, TargetScopeID: 0, TargetMemoryID: res.Memory.ID, SourceRef: sourceRef,
		}
	default:
		return out, ErrUnifiedInvalidPromotion
	}

	fromRef := ""
	if source == MemorySourceBotStore {
		fromRef = unifiedBotMemoryRef(in.MemoryID)
	} else {
		fromRef = unifiedProjectMemoryRef(in.MemoryID)
	}
	s.recordEvent(ctx, in.Owner, source, MemoryEventPromote, out.TargetScope, out.TargetScopeID, fromRef, "", map[string]any{
		"from": fromRef, "to_source": out.TargetSource, "to_scope": out.TargetScope, "to_scope_id": out.TargetScopeID,
		"to_memory_id": out.TargetMemoryID, "reason": in.Reason, "promoted": out.Promoted, "deduplicated": out.Deduplicated,
	})
	return out, nil
}

// Demote narrows or archives a memory:
//   - bot_store bot scope -> project scope (copy into the shared project store,
//     then soft-delete the broad Bot memory)
//   - bot_store / project_store -> archive (soft-delete, reversible)
//
// Core Bot memories are never demoted/deleted; user-scope Bot memories require
// explicit Owner confirmation for the archive step.
func (s *UnifiedMemoryService) Demote(ctx context.Context, in DemoteMemoryInput) (DemoteMemoryResult, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return DemoteMemoryResult{}, err
	}
	target := strings.TrimSpace(in.TargetScope)
	source := strings.TrimSpace(in.Source)
	var out DemoteMemoryResult

	switch source {
	case MemorySourceBotStore:
		if s.botMem == nil {
			return out, ErrUnifiedMemoryUnavailable
		}
		if in.BotID <= 0 {
			return out, ErrUnifiedBotRequired
		}
		bm, err := s.botMem.Get(ctx, in.Owner, in.BotID, in.MemoryID)
		if err != nil {
			return out, err
		}
		if bm.Kind == BotMemoryKindCore {
			return out, ErrBotMemoryProtected
		}
		if !botMemoryActive(bm, time.Now()) {
			return out, ErrUnifiedInvalidDemotion
		}
		confirmed := bm.Scope != BotMemoryScopeUser || in.OwnerConfirmed
		if target == BotMemoryScopeProject {
			if bm.Scope != BotMemoryScopeBot {
				return out, ErrUnifiedInvalidDemotion
			}
			if s.memSvc == nil {
				return out, ErrUnifiedMemoryUnavailable
			}
			projectID := in.TargetScopeID
			if _, err := s.resolveProjectForOwner(ctx, in.Owner, projectID); err != nil {
				return out, err
			}
			sourceRef := fmt.Sprintf("demoted_from:%s:%d", MemorySourceBotStore, bm.ID)
			if existing, found, lerr := s.findProjectByContent(ctx, projectID, bm.Content); lerr != nil {
				return out, lerr
			} else if found {
				out = DemoteMemoryResult{
					Deduplicated: true, TargetSource: MemorySourceProjectStore, TargetScope: BotMemoryScopeProject,
					TargetScopeID: projectID, TargetMemoryID: existing.ID,
				}
			} else {
				m, cerr := s.memSvc.Create(ctx, CreateMemoryInput{
					Owner: in.Owner, ProjectID: &projectID,
					MemType: botKindToMemType(bm.Kind), Title: deriveMemoryTitle(bm.Content, 80), Content: bm.Content,
					Source: "generate", SourcePath: sourceRef,
				})
				if cerr != nil {
					return out, cerr
				}
				out = DemoteMemoryResult{
					TargetSource: MemorySourceProjectStore, TargetScope: BotMemoryScopeProject,
					TargetScopeID: projectID, TargetMemoryID: m.ID,
				}
			}
			if derr := s.botMem.DeleteByActor(ctx, in.Owner, in.BotID, bm.ID, BotMemoryActorOwner, confirmed); derr != nil {
				return out, derr
			}
			out.Demoted = true
		} else if target == "archive" {
			if derr := s.botMem.DeleteByActor(ctx, in.Owner, in.BotID, bm.ID, BotMemoryActorOwner, confirmed); derr != nil {
				return out, derr
			}
			out = DemoteMemoryResult{Demoted: true, Archived: true, TargetSource: MemorySourceBotStore,
				TargetScope: "archive", TargetScopeID: 0, TargetMemoryID: bm.ID}
		} else {
			return out, ErrUnifiedInvalidDemotion
		}
	case MemorySourceProjectStore:
		if s.memSvc == nil {
			return out, ErrUnifiedMemoryUnavailable
		}
		if target != "archive" {
			return out, ErrUnifiedInvalidDemotion
		}
		m, err := s.memSvc.Get(ctx, in.MemoryID)
		if err != nil {
			return out, err
		}
		if m.OwnerType != in.Owner.Type || m.OwnerID != in.Owner.ID {
			return out, ErrMemoryNotFound
		}
		if m.DeletedAt.Valid || m.SupersededBy.Valid {
			return out, ErrUnifiedInvalidDemotion
		}
		if err := s.memSvc.SoftDelete(ctx, m.ID); err != nil {
			return out, err
		}
		out = DemoteMemoryResult{Demoted: true, Archived: true, TargetSource: MemorySourceProjectStore,
			TargetScope: "archive", TargetScopeID: 0, TargetMemoryID: m.ID}
	default:
		return out, ErrUnifiedInvalidDemotion
	}

	fromRef := unifiedBotMemoryRef(in.MemoryID)
	if source == MemorySourceProjectStore {
		fromRef = unifiedProjectMemoryRef(in.MemoryID)
	}
	s.recordEvent(ctx, in.Owner, source, MemoryEventDemote, out.TargetScope, out.TargetScopeID, fromRef, "", map[string]any{
		"from": fromRef, "target_scope": out.TargetScope, "target_scope_id": out.TargetScopeID,
		"target_memory_id": out.TargetMemoryID, "archived": out.Archived, "reason": in.Reason,
	})
	return out, nil
}

func (s *UnifiedMemoryService) findProjectByContent(ctx context.Context, projectID int64, content string) (store.Memory, bool, error) {
	rows, err := s.memSvc.ListForProject(ctx, projectID, "")
	if err != nil {
		return store.Memory{}, false, err
	}
	want := normalizedMemoryKey(content)
	for _, m := range rows {
		if normalizedMemoryKey(m.Content) == want {
			return m, true, nil
		}
	}
	return store.Memory{}, false, nil
}

func (s *UnifiedMemoryService) findBotMemoryByContent(ctx context.Context, owner OwnerRef, botID int64, scope string, scopeID int64, content string) (store.BotMemory, bool, error) {
	rows, err := s.q.ListActiveBotMemoriesByScope(ctx, store.ListActiveBotMemoriesByScopeParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID, Scope: scope, ScopeID: scopeID,
	})
	if err != nil {
		return store.BotMemory{}, false, err
	}
	now := time.Now()
	want := normalizedMemoryKey(content)
	for _, m := range rows {
		if !botMemoryActive(m, now) {
			continue
		}
		if normalizedMemoryKey(m.Content) == want {
			return m, true, nil
		}
	}
	return store.BotMemory{}, false, nil
}

// SyncNative imports open niuniu-agent native markdown memories into the
// project store, anchored by source_path=".niuniu-agent/memory/<id>.md". It is
// idempotent: unchanged entries are skipped, changed titles update in place,
// and previously-synced mirrors whose native entry vanished or closed are
// soft-deleted. Events are logged with source=agent_native.
func (s *UnifiedMemoryService) SyncNative(ctx context.Context, in SyncNativeMemoryInput) (SyncNativeResult, error) {
	var res SyncNativeResult
	if err := normalizeOwner(in.Owner); err != nil {
		return res, err
	}
	if s.memSvc == nil {
		return res, ErrUnifiedMemoryUnavailable
	}
	if in.ProjectID <= 0 {
		return res, ErrUnifiedProjectRequired
	}
	if _, err := s.resolveProjectForOwner(ctx, in.Owner, in.ProjectID); err != nil {
		return res, err
	}
	dir := strings.TrimSpace(in.NativeDir)
	if dir == "" {
		if in.WorkspaceID == nil || *in.WorkspaceID <= 0 {
			return res, ErrUnifiedWorkspaceRequired
		}
		var derr error
		dir, derr = s.resolveNativeDir(ctx, in.Owner, in.WorkspaceID, "")
		if derr != nil {
			return res, derr
		}
	}
	entries, err := readNativeMemoryDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, err
	}
	now := time.Now()
	existing, err := s.memSvc.ListForProject(ctx, in.ProjectID, "")
	if err != nil {
		return res, err
	}
	byTitle := make(map[string]store.Memory, len(existing))
	bySourcePath := make(map[string]store.Memory, len(existing))
	for _, m := range existing {
		byTitle[normalizedMemoryKey(m.Title)] = m
		if strings.HasPrefix(m.SourcePath, nativeMemorySourcePathPrefix) {
			bySourcePath[m.SourcePath] = m
		}
	}
	seenPath := map[string]bool{}
	for _, e := range entries {
		if e.closed(now) {
			continue
		}
		res.Scanned++
		relPath := filepath.ToSlash(filepath.Join(nativeMemorySourcePathPrefix, e.ID+".md"))
		seenPath[relPath] = true
		memType := nativeTypeToMemType(e.Type)
		title := strings.TrimSpace(e.Title)
		content := strings.TrimSpace(e.Content)
		if title == "" || content == "" {
			continue
		}
		if containsSensitiveMemoryValue(content) {
			continue
		}
		prev, ok := byTitle[normalizedMemoryKey(title)]
		if ok {
			if normalizedMemoryKey(prev.Content) == normalizedMemoryKey(content) {
				res.Unchanged++
				s.recordEvent(ctx, in.Owner, MemorySourceAgentNative, MemoryEventSync, BotMemoryScopeProject, in.ProjectID,
					unifiedNativeMemoryRef(e.ID), "", map[string]any{"outcome": "unchanged", "memory_id": prev.ID})
				continue
			}
			updated, uerr := s.memSvc.Update(ctx, prev.ID, UpdateMemoryInput{
				MemType: memType, Title: title, Content: content, Source: "extract", SourcePath: relPath,
			})
			if uerr != nil {
				slog.Warn("memory: native sync update failed", "title", title, "error", uerr)
				continue
			}
			res.Updated++
			detail := map[string]any{"outcome": "updated", "memory_id": updated.ID, "native_id": e.ID}
			if prev.SourcePath == "" || !strings.HasPrefix(prev.SourcePath, nativeMemorySourcePathPrefix) {
				// A human/task-authored project memory with the same title was
				// overwritten by the native copy: surface it as a conflict.
				res.Conflicts++
				detail["conflict"] = "overwrote_existing_title"
				s.recordEvent(ctx, in.Owner, MemorySourceAgentNative, MemoryEventConflict, BotMemoryScopeProject, in.ProjectID,
					unifiedNativeMemoryRef(e.ID), "", map[string]any{
						"title": title, "resolution": "updated_existing", "previously_from": prev.SourcePath,
					})
			}
			s.recordEvent(ctx, in.Owner, MemorySourceAgentNative, MemoryEventSync, BotMemoryScopeProject, in.ProjectID,
				unifiedNativeMemoryRef(e.ID), "", detail)
			continue
		}
		created, cerr := s.memSvc.Create(ctx, CreateMemoryInput{
			Owner: in.Owner, ProjectID: &in.ProjectID, WorkspaceID: in.WorkspaceID,
			MemType: memType, Title: title, Content: content, Source: "extract", SourcePath: relPath,
		})
		if cerr != nil {
			slog.Warn("memory: native sync create failed", "title", title, "error", cerr)
			continue
		}
		res.Created++
		byTitle[normalizedMemoryKey(title)] = created
		bySourcePath[relPath] = created
		s.recordEvent(ctx, in.Owner, MemorySourceAgentNative, MemoryEventSync, BotMemoryScopeProject, in.ProjectID,
			unifiedNativeMemoryRef(e.ID), "", map[string]any{"outcome": "created", "memory_id": created.ID, "native_id": e.ID})
	}
	// Archive mirrors of native entries that vanished or became closed.
	for path, m := range bySourcePath {
		if seenPath[path] {
			continue
		}
		if err := s.memSvc.SoftDelete(ctx, m.ID); err != nil {
			slog.Warn("memory: native sync archive failed", "memory_id", m.ID, "error", err)
			continue
		}
		res.Archived++
		s.recordEvent(ctx, in.Owner, MemorySourceAgentNative, MemoryEventSync, BotMemoryScopeProject, in.ProjectID,
			unifiedProjectMemoryRef(m.ID), "", map[string]any{"outcome": "archived", "source_path": path})
	}
	return res, nil
}

// SyncNativeMemory is the agentproxy hook: it syncs the workspace's native
// agent memory layer into the project store before the session starts.
func (s *UnifiedMemoryService) SyncNativeMemory(ctx context.Context, projectID int64, workDir string) error {
	if s == nil || s.memSvc == nil {
		return nil
	}
	p, err := s.q.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	_, err = s.SyncNative(ctx, SyncNativeMemoryInput{
		Owner:     OwnerRef{Type: p.OwnerType, ID: p.OwnerID},
		ProjectID: projectID,
		NativeDir: filepath.Join(workDir, ".niuniu-agent", "memory"),
	})
	return err
}

// --- native memory file reader (mirror of agent/internal/memory format) ---

type nativeMemoryEntry struct {
	ID        string
	Title     string
	Type      string
	Domain    string
	Lifecycle string
	ExpiresAt time.Time
	Updated   time.Time
	Content   string
}

func (e nativeMemoryEntry) closed(now time.Time) bool {
	switch e.Lifecycle {
	case "", "open":
		return !e.ExpiresAt.IsZero() && now.After(e.ExpiresAt)
	case "done", "cancelled", "expired", "deprecated":
		return true
	}
	return false
}

func readNativeMemoryDir(dir string) ([]nativeMemoryEntry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []nativeMemoryEntry
	for _, f := range dirEntries {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".md") {
			continue
		}
		e, perr := parseNativeMemoryFile(filepath.Join(dir, f.Name()), strings.TrimSuffix(f.Name(), ".md"))
		if perr != nil {
			continue // corrupt entry: skip, never break sync
		}
		out = append(out, e)
	}
	return out, nil
}

func parseNativeMemoryFile(path, id string) (nativeMemoryEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nativeMemoryEntry{}, err
	}
	rest, ok := strings.CutPrefix(string(data), "---\n")
	if !ok {
		return nativeMemoryEntry{}, errors.New("no frontmatter")
	}
	fm, body, found := strings.Cut(rest, "\n---")
	if !found {
		return nativeMemoryEntry{}, errors.New("unterminated frontmatter")
	}
	e := nativeMemoryEntry{ID: id, Lifecycle: "open"}
	for _, line := range strings.Split(fm, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "title":
			e.Title = val
		case "type":
			e.Type = val
		case "domain":
			e.Domain = val
		case "lifecycle":
			e.Lifecycle = val
		case "expires_at":
			e.ExpiresAt = parseNativeTime(val)
		case "updated":
			e.Updated = parseNativeTime(val)
		}
	}
	if e.Title == "" {
		return nativeMemoryEntry{}, errors.New("entry without title")
	}
	e.Content = strings.TrimSpace(body)
	return e, nil
}

func parseNativeTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.Add(24*time.Hour - time.Second)
	}
	return time.Time{}
}

func nativeTypeToMemType(t string) string {
	switch strings.TrimSpace(t) {
	case "pattern":
		return "pattern"
	case "gotcha":
		return "gotcha"
	case "decision":
		return "decision"
	case "error_fix":
		return "error_fix"
	case "ref", "reference":
		return "reference"
	}
	return "note"
}

func botKindToMemType(kind string) string {
	switch strings.TrimSpace(kind) {
	case "pattern", "gotcha", "decision", "error_fix":
		return strings.TrimSpace(kind)
	case "ref", "reference":
		return "reference"
	}
	return "note"
}

func memTypeToBotKind(memType string) string {
	switch strings.TrimSpace(memType) {
	case "pattern", "gotcha", "decision", "error_fix":
		return strings.TrimSpace(memType)
	case "reference":
		return "ref"
	}
	return "note"
}

func deriveMemoryTitle(content string, maxRunes int) string {
	flat := strings.Join(strings.Fields(strings.TrimSpace(content)), " ")
	if flat == "" {
		return "memory"
	}
	return unifiedTruncateRunes(flat, maxRunes)
}

const botMemoryTitlePrefix = "title:"

// botMemorySourceRefWithTitle preserves the caller's title on bot_memories rows
// (the table has no title column) via the source_ref anchor so unified
// retrieval can detect same-title conflicts across stores. An explicit
// source_ref always wins.
func botMemorySourceRefWithTitle(sourceRef, title string) string {
	sourceRef = strings.TrimSpace(sourceRef)
	if sourceRef != "" {
		return sourceRef
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	return botMemoryTitlePrefix + title
}

func botMemoryTitleFromSourceRef(sourceRef string) string {
	if strings.HasPrefix(sourceRef, botMemoryTitlePrefix) {
		return strings.TrimSpace(strings.TrimPrefix(sourceRef, botMemoryTitlePrefix))
	}
	return ""
}
