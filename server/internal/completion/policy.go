package completion

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Package completion owns the session-scoped auto-completion (autohost)
// policy. Under the unified Session model the former project/issue completion
// profiles are folded into `sessions.metadata.autohost` (design section 2.3 /
// D6). Resolution reads the session's metadata on every call and falls back to
// the built-in defaults.
type Policy struct {
	AutohostEnabled bool  `json:"autohost_enabled"`
	MaxRounds       int64 `json:"max_rounds"`
	TokenBudget     int64 `json:"token_budget"`
	StopOnDecision  bool  `json:"stop_on_decision"`
	RequireReview   bool  `json:"require_review"`
}

// DefaultPolicy is the built-in fallback policy.
func DefaultPolicy() Policy {
	return Policy{
		AutohostEnabled: true,
		MaxRounds:       20,
		TokenBudget:     0,
		StopOnDecision:  true,
		RequireReview:   false,
	}
}

// Source says where an EffectivePolicy came from.
type Source string

const (
	SourceSessionMetadata Source = "session_metadata"
	SourceDefault         Source = "default"
)

// EffectivePolicy is the resolved policy plus its source.
type EffectivePolicy struct {
	Policy
	Source Source `json:"source"`
}

// Resolver resolves a session's effective completion policy from
// sessions.metadata.autohost. It is stateless: every Resolve call reads the
// current session row, so metadata edits take effect on the next turn.
type Resolver struct {
	q *store.Queries
}

func NewResolver(q *store.Queries) *Resolver {
	return &Resolver{q: q}
}

// ResolveCompletionPolicy resolves the effective policy for a session row.
func ResolveCompletionPolicy(ctx context.Context, q *store.Queries, session store.Session) (EffectivePolicy, error) {
	return NewResolver(q).Resolve(ctx, session)
}

// Resolve parses sessions.metadata.autohost over DefaultPolicy.
func (r *Resolver) Resolve(ctx context.Context, session store.Session) (EffectivePolicy, error) {
	return policyFromMetadata(session.Metadata), nil
}

// ResolveSessionID is the convenience form for callers holding a session id.
func (r *Resolver) ResolveSessionID(ctx context.Context, sessionID int64) (EffectivePolicy, error) {
	if r == nil || r.q == nil || sessionID <= 0 {
		return EffectivePolicy{Policy: DefaultPolicy(), Source: SourceDefault}, nil
	}
	sess, err := r.q.GetSession(ctx, sessionID)
	if err != nil {
		return EffectivePolicy{Policy: DefaultPolicy(), Source: SourceDefault}, nil
	}
	return policyFromMetadata(sess.Metadata), nil
}

func policyFromMetadata(metadata string) EffectivePolicy {
	out := EffectivePolicy{Policy: DefaultPolicy(), Source: SourceDefault}
	raw := strings.TrimSpace(metadata)
	if raw == "" {
		return out
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return out
	}
	autohostRaw, ok := obj["autohost"]
	if !ok || len(autohostRaw) == 0 {
		return out
	}
	var p Policy
	if err := json.Unmarshal(autohostRaw, &p); err != nil {
		return out
	}
	// Merge only explicitly present keys over defaults.
	var present map[string]json.RawMessage
	if json.Unmarshal(autohostRaw, &present) == nil {
		def := out.Policy
		if _, ok := present["autohost_enabled"]; !ok {
			p.AutohostEnabled = def.AutohostEnabled
		}
		if _, ok := present["max_rounds"]; !ok {
			p.MaxRounds = def.MaxRounds
		}
		if _, ok := present["token_budget"]; !ok {
			p.TokenBudget = def.TokenBudget
		}
		if _, ok := present["stop_on_decision"]; !ok {
			p.StopOnDecision = def.StopOnDecision
		}
		if _, ok := present["require_review"]; !ok {
			p.RequireReview = def.RequireReview
		}
	}
	out.Policy = p
	out.Source = SourceSessionMetadata
	return out
}

// EnsureProjectDefaults is a no-op retained for Phase 3 callers: completion
// settings now live on sessions.metadata.autohost.
func EnsureProjectDefaults(ctx context.Context, db *store.DB, projectID int64) error { return nil }

// BackfillProjectDefaults is a no-op retained for server wiring compatibility.
func BackfillProjectDefaults(ctx context.Context, db *store.DB) error { return nil }
