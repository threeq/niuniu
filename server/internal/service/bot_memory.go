package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotMemoryKindCore = "core"

	BotMemoryScopeBot     = "bot"
	BotMemoryScopeProject = "project"
	BotMemoryScopeUser    = "user"
	BotMemoryScopeRun     = "run"

	BotMemorySourceUserCorrection     = "user_correction"
	BotMemorySourceTaskResult         = "task_result"
	BotMemorySourceAutomationFeedback = "automation_feedback"
	BotMemorySourceBotReflection      = "bot_reflection"
	BotMemorySourceClaudeAutoMemory   = "claude_auto_memory"
	BotMemorySourceManual             = "manual"
	BotMemorySourceSystem             = "system"

	defaultBotMemoryConfidence = 0.5
	maxBotMemoryContentBytes   = 16 * 1024
	maxBotMemoryKindLen        = 64
	maxBotMemorySourceRefLen   = 512
	maxBotMemoryCredentialRef  = 256
	maxBotMemoryQueryLimit     = 200
)

var (
	ErrBotMemoryNotFound          = errors.New("bot memory not found")
	ErrBotMemoryInvalidScope      = errors.New("invalid bot memory scope")
	ErrBotMemoryInvalidScopeID    = errors.New("invalid bot memory scope id")
	ErrBotMemoryContentRequired   = errors.New("bot memory content is required")
	ErrBotMemoryContentTooLong    = errors.New("bot memory content is too long")
	ErrBotMemoryInvalidSource     = errors.New("invalid bot memory source type")
	ErrBotMemoryInvalidConfidence = errors.New("bot memory confidence must be between 0 and 1")
	ErrBotMemoryInvalidKind       = errors.New("invalid bot memory kind")
	ErrBotMemorySensitive         = errors.New("bot memory must not contain secret values; use a credential reference")
	ErrBotMemoryInvalidCredential = errors.New("invalid bot memory credential reference")
	ErrBotMemoryInvalidSupersede  = errors.New("bot memory supersede target is invalid")
	ErrBotMemorySupersedeMismatch = errors.New("bot memory supersede target is in a different scope")
	ErrBotMemorySupersedeInactive = errors.New("bot memory supersede target is no longer active")
	ErrBotMemoryDuplicate         = errors.New("an equivalent active bot memory already exists")
	ErrBotMemoryInvalidState      = errors.New("bot memory is not active")
	ErrBotMemoryInvalidSourceRef  = errors.New("bot memory source reference is too long")
	ErrBotMemoryInvalidExpiry     = errors.New("invalid bot memory expiry")
	ErrBotMemoryProtected         = errors.New("core bot memory is protected and cannot be modified")
	ErrBotMemoryDeleteConfirm     = errors.New("deleting a user-scope memory requires owner confirmation")
)

// BotMemoryService owns the four-scope Bot memory store: bot / project /
// user / run. Every read and write is owner-isolated and bot-isolated, and
// only active (not deleted, not superseded, not expired) rows participate in
// retrieval. Secret values are rejected; only a credential reference may be
// stored alongside the memory.
type BotMemoryService struct {
	q         *store.Queries
	db        *store.DB
	relevance BotMemoryRelevanceProvider
	embedding BotMemoryEmbeddingProvider
}

func NewBotMemoryService(q *store.Queries, db *sql.DB) *BotMemoryService {
	return &BotMemoryService{
		q:         q,
		db:        store.Wrap(db),
		relevance: lexicalBotMemoryRelevanceProvider{},
	}
}

// SetRelevanceProvider replaces the relevance scorer used for query ranking.
// Passing nil resets to the default lexical BM25 provider.
func (s *BotMemoryService) SetRelevanceProvider(p BotMemoryRelevanceProvider) {
	if p == nil {
		p = lexicalBotMemoryRelevanceProvider{}
	}
	s.relevance = p
}

// SetEmbeddingProvider enables optional semantic similarity fusion on top of
// the lexical relevance provider. Passing nil disables semantic fusion.
func (s *BotMemoryService) SetEmbeddingProvider(p BotMemoryEmbeddingProvider) {
	s.embedding = p
}

// WriteBotMemoryInput is the payload for writing a memory. ScopeID is 0 for
// bot scope and required (>0) for project/user/run scopes (user defaults to
// the owner id when omitted).
type WriteBotMemoryInput struct {
	Owner         OwnerRef
	BotID         int64
	Scope         string
	ScopeID       int64
	Kind          string
	Content       string
	Confidence    *float64
	SourceType    string
	SourceRef     string
	CredentialRef string
	ExpiresAt     *time.Time
	SupersedesID  *int64
	// Actor records who initiated the write (bot / owner / system). Empty
	// defaults to owner for backward compatibility with the REST path.
	Actor string
	// Auto marks a write produced by the automatic extraction pipeline so the
	// audit trail can distinguish it from direct tool/API writes.
	Auto bool
}

// WriteBotMemoryResult reports the persisted memory and whether dedup merged
// the write into an existing active memory.
type WriteBotMemoryResult struct {
	Memory       store.BotMemory
	Deduplicated bool
	SupersededID int64
}

// UpdateBotMemoryInput updates an existing memory in place. Empty strings keep
// the existing value; a new content/confidence/etc. bumps the version.
type UpdateBotMemoryInput struct {
	Kind          string
	Content       string
	Confidence    *float64
	SourceType    string
	SourceRef     string
	CredentialRef string
	ExpiresAt     *time.Time
	ClearExpiry   bool
	Actor         string
	Auto          bool
}

// MemoryScopeRef identifies one scope slice for retrieval.
type MemoryScopeRef struct {
	Scope   string `json:"scope"`
	ScopeID int64  `json:"scope_id"`
}

// RetrieveBotMemoriesInput selects the scope slices to search.
type RetrieveBotMemoriesInput struct {
	Owner  OwnerRef
	BotID  int64
	Scopes []MemoryScopeRef
	Query  string
	Limit  int
	// MinRelevance filters candidates below this normalized query relevance
	// (0 = keep everything). Only applied when Query is non-empty.
	MinRelevance float64
	// SkipTouchLastUsed avoids recording last_used_at during retrieval. Used by
	// context assembly, which touches only the memories that survive budgeting.
	SkipTouchLastUsed bool
}

// ScoredBotMemory pairs a memory with its fused ranking score and the raw
// query relevance component (both in [0, 1] after scope weighting for Score).
type ScoredBotMemory struct {
	Memory    store.BotMemory `json:"memory"`
	Score     float64         `json:"score"`
	Relevance float64         `json:"relevance"`
}

type BotMemoryListFilter struct {
	Scope             string
	ScopeID           *int64
	Query             string
	IncludeInactive   bool
	IncludeDeleted    bool
	IncludeSuperseded bool
	Limit             int
}

func IsValidBotMemoryScope(scope string) bool {
	switch scope {
	case BotMemoryScopeBot, BotMemoryScopeProject, BotMemoryScopeUser, BotMemoryScopeRun:
		return true
	}
	return false
}

func IsValidBotMemorySourceType(source string) bool {
	switch source {
	case BotMemorySourceUserCorrection, BotMemorySourceTaskResult,
		BotMemorySourceAutomationFeedback, BotMemorySourceBotReflection,
		BotMemorySourceClaudeAutoMemory, BotMemorySourceManual, BotMemorySourceSystem:
		return true
	}
	return false
}

func (s *BotMemoryService) getBotForOwner(ctx context.Context, owner OwnerRef, botID int64) (store.Bot, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.Bot{}, err
	}
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID:        botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return bot, err
}

// resolveScope validates the scope/scope_id pair for a write and verifies the
// referenced project, user or run belongs to the same owner (and Bot for run
// scope). Bot scope always normalizes scope_id to 0.
func (s *BotMemoryService) resolveScope(ctx context.Context, owner OwnerRef, bot store.Bot, scope string, scopeID int64) (string, int64, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = BotMemoryScopeBot
	}
	if !IsValidBotMemoryScope(scope) {
		return "", 0, ErrBotMemoryInvalidScope
	}
	switch scope {
	case BotMemoryScopeBot:
		if scopeID != 0 {
			return "", 0, ErrBotMemoryInvalidScopeID
		}
		return scope, 0, nil
	case BotMemoryScopeProject:
		if scopeID <= 0 {
			return "", 0, ErrBotMemoryInvalidScopeID
		}
		p, err := s.q.GetProject(ctx, scopeID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, ErrBotMemoryInvalidScopeID
		}
		if err != nil {
			return "", 0, err
		}
		if p.OwnerType != owner.Type || p.OwnerID != owner.ID {
			return "", 0, ErrBotOwnerMismatch
		}
		return scope, scopeID, nil
	case BotMemoryScopeUser:
		if owner.Type == "user" {
			if scopeID == 0 {
				scopeID = owner.ID
			}
			if scopeID != owner.ID {
				return "", 0, ErrBotMemoryInvalidScopeID
			}
			return scope, scopeID, nil
		}
		if scopeID <= 0 {
			return "", 0, ErrBotMemoryInvalidScopeID
		}
		return scope, scopeID, nil
	case BotMemoryScopeRun:
		if scopeID <= 0 {
			return "", 0, ErrBotMemoryInvalidScopeID
		}
		run, err := s.q.GetBotRunForOwner(ctx, store.GetBotRunForOwnerParams{
			ID:        scopeID,
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, ErrBotMemoryInvalidScopeID
		}
		if err != nil {
			return "", 0, err
		}
		if run.BotID != bot.ID {
			return "", 0, ErrBotMemoryInvalidScopeID
		}
		return scope, scopeID, nil
	}
	return "", 0, ErrBotMemoryInvalidScope
}

func normalizeBotMemoryKind(kind string) (string, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return "note", nil
	}
	if len(kind) > maxBotMemoryKindLen {
		return "", ErrBotMemoryInvalidKind
	}
	for _, r := range kind {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == ':' || r == '.') {
			return "", ErrBotMemoryInvalidKind
		}
	}
	return kind, nil
}

func normalizeBotMemorySource(source string) (string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return BotMemorySourceManual, nil
	}
	if !IsValidBotMemorySourceType(source) {
		return "", ErrBotMemoryInvalidSource
	}
	return source, nil
}

func normalizeBotMemoryConfidence(c *float64) (float64, error) {
	if c == nil {
		return defaultBotMemoryConfidence, nil
	}
	if *c < 0 || *c > 1 {
		return 0, ErrBotMemoryInvalidConfidence
	}
	return *c, nil
}

func normalizeBotMemoryCredentialRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if len(ref) > maxBotMemoryCredentialRef {
		return "", ErrBotMemoryInvalidCredential
	}
	if strings.ContainsAny(ref, " \t\r\n") {
		return "", ErrBotMemoryInvalidCredential
	}
	if containsSensitiveMemoryValue(ref) {
		return "", ErrBotMemoryInvalidCredential
	}
	return ref, nil
}

func normalizeBotMemoryContent(content string) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", ErrBotMemoryContentRequired
	}
	if len(content) > maxBotMemoryContentBytes {
		return "", ErrBotMemoryContentTooLong
	}
	if containsSensitiveMemoryValue(content) {
		return "", ErrBotMemorySensitive
	}
	return content, nil
}

func botMemoryDedupKey(content string) string {
	normalized := strings.ToLower(strings.TrimSpace(content))
	normalized = strings.Join(strings.Fields(normalized), " ")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func botMemoryExpired(m store.BotMemory, now time.Time) bool {
	if m.ExpiredAt.Valid {
		return true
	}
	if m.ExpiresAt.Valid && !m.ExpiresAt.Time.After(now) {
		return true
	}
	return false
}

func botMemoryActive(m store.BotMemory, now time.Time) bool {
	return !m.DeletedAt.Valid && !m.SupersededBy.Valid && !botMemoryExpired(m, now)
}

func nullTimeFromPtr(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

func (s *BotMemoryService) getMemoryForBot(ctx context.Context, owner OwnerRef, botID, memoryID int64) (store.BotMemory, error) {
	m, err := s.q.GetBotMemoryForOwner(ctx, store.GetBotMemoryForOwnerParams{
		ID:        memoryID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotMemory{}, ErrBotMemoryNotFound
	}
	if err != nil {
		return store.BotMemory{}, err
	}
	if m.BotID != botID {
		return store.BotMemory{}, ErrBotMemoryNotFound
	}
	return m, nil
}

func normalizeBotMemoryActor(actor string) (string, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return BotMemoryActorOwner, nil
	}
	switch actor {
	case BotMemoryActorBot, BotMemoryActorOwner, BotAssetActorSystem:
		return actor, nil
	}
	return "", ErrBotMemoryActorInvalid
}

// recordMemoryAudit appends one immutable memory audit event. Audit failures
// are logged but never roll back an already-committed memory mutation.
func (s *BotMemoryService) recordMemoryAudit(ctx context.Context, bot store.Bot, eventType, actor, sourceType, sourceRef, kind string, version int64, outcome, reason string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	if _, err := appendBotAuditEvent(ctx, s.q, bot, eventType, actor, sourceType, sourceRef,
		nil, kind, "", version, outcome, reason, details); err != nil {
		slog.Warn("bot memory: audit event write failed",
			"bot_id", bot.ID, "event_type", eventType, "error", err)
	}
}

// Write creates a memory, applying dedup, scope validation, secret filtering
// and optional supersession in a single transaction.
func (s *BotMemoryService) Write(ctx context.Context, in WriteBotMemoryInput) (WriteBotMemoryResult, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	actor, err := normalizeBotMemoryActor(in.Actor)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	auditType := BotAuditEventMemoryWrite
	if in.SupersedesID != nil {
		auditType = BotAuditEventMemorySupersede
	}
	if in.Auto {
		auditType = BotAuditEventMemoryAutoWrite
	}
	auditSourceType := strings.TrimSpace(in.SourceType)
	auditSourceRef := strings.TrimSpace(in.SourceRef)
	deny := func(reason string) {
		s.recordMemoryAudit(ctx, bot, auditType, actor, auditSourceType, auditSourceRef, "", 0,
			BotAuditOutcomeDenied, reason, map[string]any{
				"scope": strings.TrimSpace(in.Scope), "scope_id": in.ScopeID, "auto": in.Auto,
			})
	}
	scope, scopeID, err := s.resolveScope(ctx, in.Owner, bot, in.Scope, in.ScopeID)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	content, err := normalizeBotMemoryContent(in.Content)
	if err != nil {
		if errors.Is(err, ErrBotMemorySensitive) {
			deny(err.Error())
		}
		return WriteBotMemoryResult{}, err
	}
	kind, err := normalizeBotMemoryKind(in.Kind)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	sourceType, err := normalizeBotMemorySource(in.SourceType)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	confidence, err := normalizeBotMemoryConfidence(in.Confidence)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	credentialRef, err := normalizeBotMemoryCredentialRef(in.CredentialRef)
	if err != nil {
		if errors.Is(err, ErrBotMemoryInvalidCredential) {
			deny(err.Error())
		}
		return WriteBotMemoryResult{}, err
	}
	sourceRef := strings.TrimSpace(in.SourceRef)
	if len(sourceRef) > maxBotMemorySourceRefLen {
		return WriteBotMemoryResult{}, ErrBotMemoryInvalidSourceRef
	}
	dedupKey := botMemoryDedupKey(content)
	now := time.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	var old *store.BotMemory
	if in.SupersedesID != nil {
		target, err := qtx.GetBotMemoryForOwner(ctx, store.GetBotMemoryForOwnerParams{
			ID:        *in.SupersedesID,
			OwnerType: in.Owner.Type,
			OwnerID:   in.Owner.ID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			deny(ErrBotMemoryInvalidSupersede.Error())
			return WriteBotMemoryResult{}, ErrBotMemoryInvalidSupersede
		}
		if err != nil {
			return WriteBotMemoryResult{}, err
		}
		if target.BotID != bot.ID {
			deny(ErrBotMemoryInvalidSupersede.Error())
			return WriteBotMemoryResult{}, ErrBotMemoryInvalidSupersede
		}
		if target.Kind == BotMemoryKindCore {
			deny(ErrBotMemoryProtected.Error())
			return WriteBotMemoryResult{}, ErrBotMemoryProtected
		}
		if target.Scope != scope || target.ScopeID != scopeID {
			deny(ErrBotMemorySupersedeMismatch.Error())
			return WriteBotMemoryResult{}, ErrBotMemorySupersedeMismatch
		}
		if !botMemoryActive(target, now) {
			deny(ErrBotMemorySupersedeInactive.Error())
			return WriteBotMemoryResult{}, ErrBotMemorySupersedeInactive
		}
		old = &target
	}

	existing, err := qtx.GetActiveBotMemoryByDedupKey(ctx, store.GetActiveBotMemoryByDedupKeyParams{
		BotID:     bot.ID,
		OwnerType: in.Owner.Type,
		OwnerID:   in.Owner.ID,
		Scope:     scope,
		ScopeID:   scopeID,
		DedupKey:  dedupKey,
	})
	if err == nil {
		if botMemoryExpired(existing, now) {
			if err := qtx.ExpireBotMemory(ctx, existing.ID); err != nil {
				return WriteBotMemoryResult{}, err
			}
		} else {
			changed := false
			if old != nil && old.ID != existing.ID {
				if err := qtx.SupersedeBotMemory(ctx, store.SupersedeBotMemoryParams{
					SupersededBy: sql.NullInt64{Int64: existing.ID, Valid: true},
					ID:           old.ID,
				}); err != nil {
					return WriteBotMemoryResult{}, err
				}
				changed = true
			}
			if confidence > existing.Confidence {
				updated, uerr := qtx.UpdateBotMemoryConfidence(ctx, store.UpdateBotMemoryConfidenceParams{
					Confidence: confidence,
					ID:         existing.ID,
				})
				if uerr != nil {
					return WriteBotMemoryResult{}, uerr
				}
				existing = updated
				changed = true
			}
			if err := tx.Commit(); err != nil {
				return WriteBotMemoryResult{}, err
			}
			if changed {
				details := map[string]any{
					"memory_id": existing.ID, "scope": existing.Scope, "scope_id": existing.ScopeID,
					"kind": existing.Kind, "confidence": existing.Confidence, "deduplicated": true,
					"auto": in.Auto,
				}
				if old != nil && old.ID != existing.ID {
					details["superseded_id"] = old.ID
				}
				s.recordMemoryAudit(ctx, bot, auditType, actor, sourceType, sourceRef, existing.Kind,
					existing.Version, BotAuditOutcomeAllowed, "", details)
			}
			return WriteBotMemoryResult{Memory: existing, Deduplicated: true}, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return WriteBotMemoryResult{}, err
	}

	version := int64(1)
	if old != nil {
		version = old.Version + 1
	}
	created, err := qtx.CreateBotMemory(ctx, store.CreateBotMemoryParams{
		BotID:         bot.ID,
		OwnerType:     in.Owner.Type,
		OwnerID:       in.Owner.ID,
		Scope:         scope,
		ScopeID:       scopeID,
		Kind:          kind,
		Content:       content,
		Confidence:    confidence,
		SourceType:    sourceType,
		SourceRef:     sourceRef,
		CredentialRef: credentialRef,
		Version:       version,
		DedupKey:      dedupKey,
		ExpiresAt:     nullTimeFromPtr(in.ExpiresAt),
	})
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	result := WriteBotMemoryResult{Memory: created}
	if old != nil {
		if err := qtx.SupersedeBotMemory(ctx, store.SupersedeBotMemoryParams{
			SupersededBy: sql.NullInt64{Int64: created.ID, Valid: true},
			ID:           old.ID,
		}); err != nil {
			return WriteBotMemoryResult{}, err
		}
		result.SupersededID = old.ID
	}
	if err := tx.Commit(); err != nil {
		return WriteBotMemoryResult{}, err
	}
	details := map[string]any{
		"memory_id": created.ID, "scope": created.Scope, "scope_id": created.ScopeID,
		"kind": created.Kind, "confidence": created.Confidence, "deduplicated": false,
		"auto": in.Auto,
	}
	if result.SupersededID > 0 {
		details["superseded_id"] = result.SupersededID
	}
	s.recordMemoryAudit(ctx, bot, auditType, actor, created.SourceType, created.SourceRef, created.Kind,
		created.Version, BotAuditOutcomeAllowed, "", details)
	return result, nil
}

// Update rewrites an active memory in place and bumps its version.
func (s *BotMemoryService) Update(ctx context.Context, owner OwnerRef, botID, memoryID int64, in UpdateBotMemoryInput) (store.BotMemory, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotMemory{}, err
	}
	actor, err := normalizeBotMemoryActor(in.Actor)
	if err != nil {
		return store.BotMemory{}, err
	}
	auditType := BotAuditEventMemoryUpdate
	if in.Auto {
		auditType = BotAuditEventMemoryAutoWrite
	}
	cur, err := s.getMemoryForBot(ctx, owner, botID, memoryID)
	if err != nil {
		return store.BotMemory{}, err
	}
	deny := func(reason string) {
		s.recordMemoryAudit(ctx, bot, auditType, actor, cur.SourceType, cur.SourceRef, cur.Kind, cur.Version,
			BotAuditOutcomeDenied, reason, map[string]any{
				"memory_id": cur.ID, "scope": cur.Scope, "scope_id": cur.ScopeID, "auto": in.Auto,
			})
	}
	if cur.Kind == BotMemoryKindCore {
		deny(ErrBotMemoryProtected.Error())
		return store.BotMemory{}, ErrBotMemoryProtected
	}
	now := time.Now()
	if !botMemoryActive(cur, now) {
		return store.BotMemory{}, ErrBotMemoryInvalidState
	}

	content := cur.Content
	if strings.TrimSpace(in.Content) != "" {
		content, err = normalizeBotMemoryContent(in.Content)
		if err != nil {
			if errors.Is(err, ErrBotMemorySensitive) {
				deny(err.Error())
			}
			return store.BotMemory{}, err
		}
	}
	kind := cur.Kind
	if strings.TrimSpace(in.Kind) != "" {
		kind, err = normalizeBotMemoryKind(in.Kind)
		if err != nil {
			return store.BotMemory{}, err
		}
	}
	sourceType := cur.SourceType
	if strings.TrimSpace(in.SourceType) != "" {
		sourceType, err = normalizeBotMemorySource(in.SourceType)
		if err != nil {
			return store.BotMemory{}, err
		}
	}
	confidence := cur.Confidence
	if in.Confidence != nil {
		confidence, err = normalizeBotMemoryConfidence(in.Confidence)
		if err != nil {
			return store.BotMemory{}, err
		}
	}
	credentialRef := cur.CredentialRef
	if in.CredentialRef != "" {
		credentialRef, err = normalizeBotMemoryCredentialRef(in.CredentialRef)
		if err != nil {
			if errors.Is(err, ErrBotMemoryInvalidCredential) {
				deny(err.Error())
			}
			return store.BotMemory{}, err
		}
	}
	sourceRef := cur.SourceRef
	if in.SourceRef != "" {
		sourceRef = strings.TrimSpace(in.SourceRef)
		if len(sourceRef) > maxBotMemorySourceRefLen {
			return store.BotMemory{}, ErrBotMemoryInvalidSourceRef
		}
	}
	expiresAt := cur.ExpiresAt
	if in.ClearExpiry {
		expiresAt = sql.NullTime{}
	} else if in.ExpiresAt != nil {
		expiresAt = nullTimeFromPtr(in.ExpiresAt)
	}
	dedupKey := botMemoryDedupKey(content)

	dup, err := s.q.GetActiveBotMemoryByDedupKey(ctx, store.GetActiveBotMemoryByDedupKeyParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		Scope:     cur.Scope,
		ScopeID:   cur.ScopeID,
		DedupKey:  dedupKey,
	})
	if err == nil && dup.ID != cur.ID && !botMemoryExpired(dup, now) {
		deny(ErrBotMemoryDuplicate.Error())
		return store.BotMemory{}, ErrBotMemoryDuplicate
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return store.BotMemory{}, err
	}

	updated, err := s.q.UpdateBotMemoryContent(ctx, store.UpdateBotMemoryContentParams{
		Kind:          kind,
		Content:       content,
		Confidence:    confidence,
		SourceType:    sourceType,
		SourceRef:     sourceRef,
		CredentialRef: credentialRef,
		ExpiresAt:     expiresAt,
		DedupKey:      dedupKey,
		ID:            cur.ID,
	})
	if err != nil {
		return store.BotMemory{}, err
	}
	s.recordMemoryAudit(ctx, bot, auditType, actor, updated.SourceType, updated.SourceRef, updated.Kind,
		updated.Version, BotAuditOutcomeAllowed, "", map[string]any{
			"memory_id": updated.ID, "scope": updated.Scope, "scope_id": updated.ScopeID,
			"kind": updated.Kind, "confidence": updated.Confidence, "auto": in.Auto,
		})
	return updated, nil
}

// Get returns one memory owned by the caller's owner and Bot.
func (s *BotMemoryService) Get(ctx context.Context, owner OwnerRef, botID, memoryID int64) (store.BotMemory, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotMemory{}, err
	}
	return s.getMemoryForBot(ctx, owner, botID, memoryID)
}

// DeleteByActor soft-deletes a single memory with explicit actor semantics:
// core memories are protected from every actor (including Bot and Owner);
// user-scope memories require explicit Owner confirmation; a Bot can never
// delete user-scope memories on its own. Every attempt is recorded in the
// append-only audit trail.
func (s *BotMemoryService) DeleteByActor(ctx context.Context, owner OwnerRef, botID, memoryID int64, actor string, ownerConfirmed bool) error {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return err
	}
	switch actor {
	case BotMemoryActorBot, BotMemoryActorOwner, BotAssetActorSystem:
	default:
		return ErrBotMemoryActorInvalid
	}
	cur, err := s.getMemoryForBot(ctx, owner, botID, memoryID)
	if err != nil {
		return err
	}
	audit := func(outcome, reason string) {
		_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventMemoryDelete, actor, "memory", "",
			nil, cur.Kind, "", cur.Version, outcome, reason, map[string]any{
				"memory_id": cur.ID, "scope": cur.Scope, "scope_id": cur.ScopeID,
			})
	}
	if cur.Kind == BotMemoryKindCore {
		audit(BotAuditOutcomeDenied, "core memory is protected")
		return ErrBotMemoryProtected
	}
	if cur.Scope == BotMemoryScopeUser && (actor != BotMemoryActorOwner || !ownerConfirmed) {
		audit(BotAuditOutcomeDenied, "user memory deletion requires owner confirmation")
		return ErrBotMemoryDeleteConfirm
	}
	if err := s.q.DeleteBotMemory(ctx, memoryID); err != nil {
		return err
	}
	audit(BotAuditOutcomeAllowed, "")
	return nil
}

// DeleteWithConfirmation soft-deletes a single memory through the owner path.
// Core memories are immutable to Bot/automation paths; deleting a user-scope
// memory requires the owner to confirm explicitly.
func (s *BotMemoryService) DeleteWithConfirmation(ctx context.Context, owner OwnerRef, botID, memoryID int64, confirmed bool) error {
	return s.DeleteByActor(ctx, owner, botID, memoryID, BotMemoryActorOwner, confirmed)
}

// DeleteByBot is the Bot-initiated delete path: it can never delete core
// memories and can never satisfy the Owner confirmation required for
// user-scope memories.
func (s *BotMemoryService) DeleteByBot(ctx context.Context, owner OwnerRef, botID, memoryID int64) error {
	return s.DeleteByActor(ctx, owner, botID, memoryID, BotMemoryActorBot, false)
}

// Delete soft-deletes a single memory. Ownership and Bot isolation are
// enforced before the row is touched.
func (s *BotMemoryService) Delete(ctx context.Context, owner OwnerRef, botID, memoryID int64) error {
	return s.DeleteWithConfirmation(ctx, owner, botID, memoryID, true)
}

// Restore clears the soft-delete flag on a memory through the owner path.
// Restoring is non-destructive, so user-scope confirmation is not required;
// ownership and Bot isolation are still enforced. Only the deleted flag is
// cleared, leaving expiry/supersession state intact for auditability.
func (s *BotMemoryService) Restore(ctx context.Context, owner OwnerRef, botID, memoryID int64) (store.BotMemory, error) {
	return s.RestoreByActor(ctx, owner, botID, memoryID, BotMemoryActorOwner)
}

// RestoreByActor is the actor-aware restore path used by the Bot MCP surface
// (actor=bot) and the owner API (actor=owner).
func (s *BotMemoryService) RestoreByActor(ctx context.Context, owner OwnerRef, botID, memoryID int64, actor string) (store.BotMemory, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotMemory{}, err
	}
	switch actor {
	case BotMemoryActorBot, BotMemoryActorOwner, BotAssetActorSystem:
	default:
		return store.BotMemory{}, ErrBotMemoryActorInvalid
	}
	cur, err := s.getMemoryForBot(ctx, owner, botID, memoryID)
	if err != nil {
		return store.BotMemory{}, err
	}
	if !cur.DeletedAt.Valid {
		return cur, nil
	}
	restored, err := s.q.RestoreBotMemory(ctx, memoryID)
	if err != nil {
		return store.BotMemory{}, err
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventMemoryRestore, actor, "memory", "",
		nil, cur.Kind, "", cur.Version, BotAuditOutcomeAllowed, "", map[string]any{
			"memory_id": cur.ID, "scope": cur.Scope, "scope_id": cur.ScopeID,
		})
	return restored, nil
}

// List returns memories for a Bot, filtered in Go so the API can expose active
// rows by default and inactive rows for auditing/management.
func (s *BotMemoryService) List(ctx context.Context, owner OwnerRef, botID int64, filter BotMemoryListFilter) ([]store.BotMemory, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	if filter.Scope != "" && !IsValidBotMemoryScope(filter.Scope) {
		return nil, ErrBotMemoryInvalidScope
	}
	rows, err := s.q.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	out := make([]store.BotMemory, 0, len(rows))
	for _, m := range rows {
		if m.DeletedAt.Valid && !filter.IncludeDeleted {
			continue
		}
		if !filter.IncludeInactive {
			if m.SupersededBy.Valid || botMemoryExpired(m, now) {
				continue
			}
		}
		if !filter.IncludeSuperseded && m.SupersededBy.Valid {
			continue
		}
		if filter.Scope != "" && m.Scope != filter.Scope {
			continue
		}
		if filter.ScopeID != nil && m.ScopeID != *filter.ScopeID {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(m.Content), query) &&
			!strings.Contains(strings.ToLower(m.Kind), query) {
			continue
		}
		out = append(out, m)
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

// Retrieve searches the supplied scope slices for active memories, filters
// out expired/secret rows, ranks them by relevance and confidence, and returns
// at most Limit results. Scope slices outside the supplied list are never read,
// so unrelated project/run/user memories cannot leak in.
func (s *BotMemoryService) Retrieve(ctx context.Context, in RetrieveBotMemoriesInput) ([]ScoredBotMemory, error) {
	if _, err := s.getBotForOwner(ctx, in.Owner, in.BotID); err != nil {
		return nil, err
	}
	now := time.Now()
	seen := map[int64]bool{}
	var candidates []store.BotMemory
	for _, ref := range in.Scopes {
		if !IsValidBotMemoryScope(ref.Scope) {
			return nil, ErrBotMemoryInvalidScope
		}
		if ref.Scope == BotMemoryScopeBot && ref.ScopeID != 0 {
			return nil, ErrBotMemoryInvalidScopeID
		}
		if ref.Scope != BotMemoryScopeBot && ref.Scope != BotMemoryScopeUser && ref.ScopeID <= 0 {
			return nil, ErrBotMemoryInvalidScopeID
		}
		rows, err := s.q.ListActiveBotMemoriesByScope(ctx, store.ListActiveBotMemoriesByScopeParams{
			BotID:     in.BotID,
			OwnerType: in.Owner.Type,
			OwnerID:   in.Owner.ID,
			Scope:     ref.Scope,
			ScopeID:   ref.ScopeID,
		})
		if err != nil {
			return nil, err
		}
		for _, m := range rows {
			if seen[m.ID] || !botMemoryActive(m, now) {
				continue
			}
			// Defensive: never surface a row whose content carries a secret,
			// even if it was inserted outside the service.
			if containsSensitiveMemoryValue(m.Content) || containsSensitiveMemoryValue(m.CredentialRef) {
				continue
			}
			seen[m.ID] = true
			candidates = append(candidates, m)
		}
	}

	query := strings.TrimSpace(in.Query)
	relevance := map[int64]float64{}
	if len(candidates) > 0 && query != "" {
		if s.relevance != nil {
			scores, err := s.relevance.ScoreBotMemories(ctx, query, candidates)
			if err != nil {
				slog.Warn("bot memory: relevance provider failed; falling back to neutral relevance",
					"error", err)
			} else {
				relevance = scores
			}
		}
		relevance = fuseBotMemoryEmbeddingScores(ctx, s.embedding, query, candidates, relevance)
	}

	scored := make([]ScoredBotMemory, 0, len(candidates))
	for _, m := range candidates {
		rel := relevance[m.ID]
		if rel < 0 {
			rel = 0
		} else if rel > 1 {
			rel = 1
		}
		if query != "" && in.MinRelevance > 0 && rel < in.MinRelevance {
			continue
		}
		scored = append(scored, ScoredBotMemory{
			Memory:    m,
			Score:     scoreBotMemory(m, rel, now),
			Relevance: rel,
		})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].Score != scored[j].Score {
			return scored[i].Score > scored[j].Score
		}
		if scored[i].Relevance != scored[j].Relevance {
			return scored[i].Relevance > scored[j].Relevance
		}
		if !scored[i].Memory.UpdatedAt.Equal(scored[j].Memory.UpdatedAt) {
			return scored[i].Memory.UpdatedAt.After(scored[j].Memory.UpdatedAt)
		}
		return scored[i].Memory.ID > scored[j].Memory.ID
	})
	limit := in.Limit
	if limit <= 0 {
		limit = maxBotMemoryQueryLimit
	}
	if limit > maxBotMemoryQueryLimit {
		limit = maxBotMemoryQueryLimit
	}
	if len(scored) > limit {
		scored = scored[:limit]
	}
	if len(scored) > 0 && !in.SkipTouchLastUsed {
		ids := make([]int64, 0, len(scored))
		for i := range scored {
			ids = append(ids, scored[i].Memory.ID)
		}
		if err := s.TouchLastUsed(ctx, ids); err != nil {
			return nil, err
		}
		for i := range scored {
			scored[i].Memory.LastUsedAt = sql.NullTime{Time: now, Valid: true}
		}
	}
	return scored, nil
}

// scoreBotMemory fuses query relevance, confidence, recency and usage feedback
// (last-used recency), then applies a scope boost so run/project memories win
// ties against bot-wide memories.
func scoreBotMemory(m store.BotMemory, relevance float64, now time.Time) float64 {
	const (
		weightRelevance  = 0.62
		weightConfidence = 0.18
		weightRecency    = 0.12
		weightUsage      = 0.08
	)
	if relevance < 0 {
		relevance = 0
	} else if relevance > 1 {
		relevance = 1
	}
	confidence := m.Confidence
	if confidence < 0 {
		confidence = 0
	} else if confidence > 1 {
		confidence = 1
	}
	recency := 0.0
	if !m.UpdatedAt.IsZero() {
		ageDays := now.Sub(m.UpdatedAt).Hours() / 24
		if ageDays < 0 {
			ageDays = 0
		}
		recency = math.Exp(-math.Ln2 * ageDays / 30)
	}
	usage := 0.0
	if m.LastUsedAt.Valid {
		ageDays := now.Sub(m.LastUsedAt.Time).Hours() / 24
		if ageDays < 0 {
			ageDays = 0
		}
		usage = 1.0 / (1.0 + ageDays/14.0)
	}
	score := relevance*weightRelevance +
		confidence*weightConfidence +
		recency*weightRecency +
		usage*weightUsage
	switch m.Scope {
	case BotMemoryScopeRun:
		score *= 1.15
	case BotMemoryScopeProject:
		score *= 1.10
	case BotMemoryScopeUser:
		score *= 1.05
	}
	return score
}

// ExpireDue marks every due active memory of the Bot as expired. Expiry is
// evaluated in Go so SQLite and PostgreSQL timestamp formats behave the same.
func (s *BotMemoryService) ExpireDue(ctx context.Context, owner OwnerRef, botID int64) (int64, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return 0, err
	}
	rows, err := s.q.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return 0, err
	}
	now := time.Now()
	var count int64
	for _, m := range rows {
		if m.DeletedAt.Valid || m.SupersededBy.Valid || m.ExpiredAt.Valid {
			continue
		}
		if m.ExpiresAt.Valid && !m.ExpiresAt.Time.After(now) {
			if err := s.q.ExpireBotMemory(ctx, m.ID); err != nil {
				return count, err
			}
			count++
		}
	}
	return count, nil
}

// SupersedeChain follows superseded_by pointers forward from memoryID and
// returns the chain oldest-to-newest. The walk is owner/bot-scoped and guarded
// against cycles.
func (s *BotMemoryService) SupersedeChain(ctx context.Context, owner OwnerRef, botID, memoryID int64) ([]store.BotMemory, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	var chain []store.BotMemory
	seen := map[int64]bool{}
	cur, err := s.getMemoryForBot(ctx, owner, botID, memoryID)
	if err != nil {
		return nil, err
	}
	for {
		if seen[cur.ID] {
			break
		}
		seen[cur.ID] = true
		chain = append(chain, cur)
		if !cur.SupersededBy.Valid {
			break
		}
		next, err := s.getMemoryForBot(ctx, owner, botID, cur.SupersededBy.Int64)
		if err != nil {
			break
		}
		cur = next
	}
	return chain, nil
}

// TouchLastUsed records that the given memories were selected for context
// injection.
func (s *BotMemoryService) TouchLastUsed(ctx context.Context, ids []int64) error {
	for _, id := range ids {
		if err := s.q.TouchBotMemoryLastUsed(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func botMemoryQueryTerms(query string) []string {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil
	}
	seen := map[string]bool{}
	var terms []string
	var ascii strings.Builder
	flushASCII := func() {
		if ascii.Len() >= 2 {
			t := ascii.String()
			if !seen[t] {
				seen[t] = true
				terms = append(terms, t)
			}
		}
		ascii.Reset()
	}
	for _, r := range query {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
			ascii.WriteRune(r)
			continue
		}
		flushASCII()
		if unicode.Is(unicode.Han, r) {
			t := string(r)
			if !seen[t] {
				seen[t] = true
				terms = append(terms, t)
			}
		}
	}
	flushASCII()
	return terms
}
