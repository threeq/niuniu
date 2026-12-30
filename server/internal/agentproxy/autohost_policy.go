package agentproxy

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// AutohostPolicy is the session-scoped auto-completion (autohost) policy.
// Under the unified Session model the former project/issue completion profiles
// are folded into sessions.metadata.autohost (design section 2.3 / D6).
type AutohostPolicy struct {
	AutohostEnabled bool  `json:"autohost_enabled"`
	MaxRounds       int64 `json:"max_rounds"`
	TokenBudget     int64 `json:"token_budget"`
	StopOnDecision  bool  `json:"stop_on_decision"`
	RequireReview   bool  `json:"require_review"`
}

// DefaultAutohostPolicy is the built-in fallback policy.
func DefaultAutohostPolicy() AutohostPolicy {
	return AutohostPolicy{
		AutohostEnabled: true,
		MaxRounds:       20,
		TokenBudget:     0,
		StopOnDecision:  true,
		RequireReview:   false,
	}
}

// AutohostPolicySource says where an EffectiveAutohostPolicy came from.
type AutohostPolicySource string

const (
	AutohostSourceSessionMetadata AutohostPolicySource = "session_metadata"
	AutohostSourceDefault         AutohostPolicySource = "default"
)

// EffectiveAutohostPolicy is the resolved policy plus its source.
type EffectiveAutohostPolicy struct {
	AutohostPolicy
	Source AutohostPolicySource `json:"source"`
}

func autohostPolicyFromMetadata(metadata string) EffectiveAutohostPolicy {
	out := EffectiveAutohostPolicy{AutohostPolicy: DefaultAutohostPolicy(), Source: AutohostSourceDefault}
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
	var p AutohostPolicy
	if err := json.Unmarshal(autohostRaw, &p); err != nil {
		return out
	}
	var present map[string]json.RawMessage
	if json.Unmarshal(autohostRaw, &present) == nil {
		def := out.AutohostPolicy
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
	out.AutohostPolicy = p
	out.Source = AutohostSourceSessionMetadata
	return out
}

// resolveAutohostPolicyFromSessionID reads sessions.metadata.autohost fresh on
// every call, degrading to defaults on missing rows.
func resolveAutohostPolicyFromSessionID(ctx context.Context, q *store.Queries, sessionID int64) (EffectiveAutohostPolicy, error) {
	if q == nil || sessionID <= 0 {
		return EffectiveAutohostPolicy{AutohostPolicy: DefaultAutohostPolicy(), Source: AutohostSourceDefault}, nil
	}
	sess, err := q.GetSession(ctx, sessionID)
	if err != nil {
		return EffectiveAutohostPolicy{AutohostPolicy: DefaultAutohostPolicy(), Source: AutohostSourceDefault}, nil
	}
	return autohostPolicyFromMetadata(sess.Metadata), nil
}
