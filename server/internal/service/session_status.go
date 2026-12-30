package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Unified Session model constants (docs/architecture/session-model-unification.md
// section 2.4). A Session is the single entity behind workspaces and Bot tasks.
const (
	SessionKindMain     = "main"
	SessionKindAgent    = "agent"
	SessionKindTerminal = "terminal"

	SessionStatusQueued       = "queued"
	SessionStatusRunning      = "running"
	SessionStatusNeedsReview  = "needs_review"
	SessionStatusWaitingHuman = "waiting_human"
	SessionStatusAttention    = "attention"
	SessionStatusBlocked      = "blocked"
	SessionStatusDone         = "done"
	SessionStatusFailed       = "failed"
	SessionStatusCancelled    = "cancelled"
	SessionStatusArchived     = "archived"

	SessionSourceUser       = "user"
	SessionSourceBot        = "bot"
	SessionSourceAutomation = "automation"
	SessionSourceIM         = "im"
)

var (
	ErrSessionNotFound          = errors.New("session not found")
	ErrSessionInvalidKind       = errors.New("invalid session kind")
	ErrSessionInvalidStatus     = errors.New("invalid session status")
	ErrSessionInvalidSource     = errors.New("invalid session source")
	ErrSessionInvalidTransition = errors.New("invalid session status transition")
	ErrSessionKindStatus        = errors.New("session kind does not allow this status")
	ErrSessionOwnerMismatch     = errors.New("session owner mismatch")
	ErrSessionProjectRequired   = errors.New("session requires project_id or bot_id")
	ErrSessionMainKindRule      = errors.New("kind=main requires bot_id and project_id NULL")
	ErrSessionBotProjectACL     = errors.New("bot is not bound to the session project")
	ErrSessionProjectNotFound   = errors.New("project not found")
	ErrSessionBotNotFound       = errors.New("bot not found")
	ErrSessionMainBoundary      = errors.New("bot main session cannot be archived, deleted or used for project work")
	ErrSessionArchived          = errors.New("session is archived")
	ErrSessionNotRestorable     = errors.New("archived session cannot be restored (missing workspace path)")
	ErrSessionInvalidMetadata   = errors.New("invalid session metadata")
)

// IsValidSessionKind reports whether kind is one of main/agent/terminal.
func IsValidSessionKind(kind string) bool {
	return kind == SessionKindMain || kind == SessionKindAgent || kind == SessionKindTerminal
}

// IsValidSessionStatus reports whether status is one of the 10 unified statuses.
func IsValidSessionStatus(status string) bool {
	switch status {
	case SessionStatusQueued, SessionStatusRunning, SessionStatusNeedsReview,
		SessionStatusWaitingHuman, SessionStatusAttention, SessionStatusBlocked,
		SessionStatusDone, SessionStatusFailed, SessionStatusCancelled, SessionStatusArchived:
		return true
	}
	return false
}

// IsValidSessionSource reports whether source is one of user/bot/automation/im.
func IsValidSessionSource(source string) bool {
	switch source {
	case SessionSourceUser, SessionSourceBot, SessionSourceAutomation, SessionSourceIM:
		return true
	}
	return false
}

// IsTerminalSessionStatus reports whether status is a terminal outcome. Archived
// is treated separately (it is restorable and not a run outcome).
func IsTerminalSessionStatus(status string) bool {
	switch status {
	case SessionStatusDone, SessionStatusFailed, SessionStatusCancelled:
		return true
	}
	return false
}

// IsActiveSessionStatus reports whether the session currently holds an active
// slot for concurrency accounting.
func IsActiveSessionStatus(status string) bool {
	return status == SessionStatusRunning || status == SessionStatusWaitingHuman
}

// sessionTransitions is the normative transition table (design section 2.4.3).
// "done" is only reachable through finalizeSessionDone (mark-done / complete /
// terminal result); it is idempotent.
var sessionTransitions = map[string]map[string]struct{}{
	SessionStatusQueued: {
		SessionStatusRunning:      {},
		SessionStatusBlocked:      {},
		SessionStatusDone:         {},
		SessionStatusCancelled:    {},
		SessionStatusArchived:     {},
		SessionStatusWaitingHuman: {}, // manual terminal attach / answer
		SessionStatusAttention:    {}, // shell session failed to provision
	},
	SessionStatusRunning: {
		SessionStatusNeedsReview:  {},
		SessionStatusWaitingHuman: {},
		SessionStatusAttention:    {},
		SessionStatusDone:         {},
		SessionStatusFailed:       {},
		SessionStatusCancelled:    {},
		SessionStatusArchived:     {},
	},
	SessionStatusNeedsReview: {
		SessionStatusRunning:      {},
		SessionStatusAttention:    {},
		SessionStatusDone:         {},
		SessionStatusCancelled:    {},
		SessionStatusArchived:     {},
		SessionStatusWaitingHuman: {},
	},
	SessionStatusWaitingHuman: {
		SessionStatusRunning:   {},
		SessionStatusAttention: {},
		SessionStatusDone:      {},
		SessionStatusCancelled: {},
		SessionStatusArchived:  {},
		SessionStatusFailed:    {},
	},
	SessionStatusAttention: {
		SessionStatusQueued:    {},
		SessionStatusRunning:   {},
		SessionStatusDone:      {},
		SessionStatusFailed:    {},
		SessionStatusCancelled: {},
		SessionStatusArchived:  {},
	},
	SessionStatusBlocked: {
		SessionStatusQueued:    {},
		SessionStatusRunning:   {},
		SessionStatusCancelled: {},
		SessionStatusArchived:  {},
	},
	SessionStatusDone: {
		SessionStatusQueued:   {}, // reopen (new message / parent session)
		SessionStatusRunning:  {},
		SessionStatusArchived: {},
	},
	SessionStatusFailed: {
		SessionStatusQueued:    {},
		SessionStatusBlocked:   {},
		SessionStatusCancelled: {},
		SessionStatusArchived:  {},
	},
	SessionStatusCancelled: {
		SessionStatusQueued:   {},
		SessionStatusBlocked:  {},
		SessionStatusArchived: {},
	},
	SessionStatusArchived: {
		SessionStatusQueued: {},
	},
}

// ValidateSessionTransition checks whether a transition from -> to is legal for
// the given session kind. Same-state transitions are treated as idempotent
// no-ops (allowed) unless the target status is disallowed for the kind.
func ValidateSessionTransition(kind, from, to string) error {
	if !IsValidSessionStatus(from) || !IsValidSessionStatus(to) {
		return fmt.Errorf("%w: %s -> %s", ErrSessionInvalidTransition, from, to)
	}
	if err := validateKindStatus(kind, to); err != nil {
		return err
	}
	if from == to {
		return nil
	}
	if targets, ok := sessionTransitions[from]; ok {
		if _, ok := targets[to]; ok {
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s", ErrSessionInvalidTransition, from, to)
}

// validateKindStatus enforces the kind-specific status rules (design 2.4.4).
func validateKindStatus(kind, status string) error {
	switch kind {
	case SessionKindMain:
		switch status {
		case SessionStatusQueued, SessionStatusRunning, SessionStatusNeedsReview, SessionStatusAttention:
			return nil
		}
		return fmt.Errorf("%w: kind=main cannot be %s", ErrSessionKindStatus, status)
	case SessionKindTerminal:
		switch status {
		case SessionStatusNeedsReview, SessionStatusAttention:
			return fmt.Errorf("%w: kind=terminal cannot be %s", ErrSessionKindStatus, status)
		}
		return nil
	default:
		return nil
	}
}

// validateKindStatusStrict applies the allowed status set when creating a
// session of a given kind.
func validateKindStatusStrict(kind, status string) error {
	if !IsValidSessionKind(kind) {
		return ErrSessionInvalidKind
	}
	if !IsValidSessionStatus(status) {
		return ErrSessionInvalidStatus
	}
	return validateKindStatus(kind, status)
}

// NormalizeSessionMetadata validates and normalizes the session metadata JSON.
// Empty input yields "{}". The recognized low-frequency keys are documented in
// the design doc section 2.3: im_origin, dag_blocked_signal, prompt_template,
// migration_note, autohost, previous_status.
func NormalizeSessionMetadata(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "{}", nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(s), &obj); err != nil || obj == nil {
		return "", fmt.Errorf("%w: must be a JSON object", ErrSessionInvalidMetadata)
	}
	return s, nil
}

// SessionAutohostPolicy is the per-session autohost policy folded from the
// removed completion profiles into metadata.autohost (design section 2.3 / D6).
type SessionAutohostPolicy struct {
	Enabled       *bool `json:"enabled,omitempty"`
	MaxRounds     *int  `json:"max_rounds,omitempty"`
	TokenBudget   *int  `json:"token_budget,omitempty"`
	StopOnDecision *bool `json:"stop_on_decision,omitempty"`
	RequireReview *bool `json:"require_review,omitempty"`
}

// UpdateSessionMetadataKey merges updates into the session's metadata JSON and
// persists it through the canonical UpdateSessionMetadata query.
func (s *SessionService) UpdateSessionMetadataKey(ctx context.Context, sessionID int64, updates map[string]any) error {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	obj := map[string]any{}
	if strings.TrimSpace(sess.Metadata) != "" {
		_ = json.Unmarshal([]byte(sess.Metadata), &obj)
	}
	if obj == nil {
		obj = map[string]any{}
	}
	for k, v := range updates {
		if v == nil {
			delete(obj, k)
		} else {
			obj[k] = v
		}
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	return s.q.UpdateSessionMetadata(ctx, store.UpdateSessionMetadataParams{
		Metadata: string(b),
		ID:       sessionID,
	})
}
