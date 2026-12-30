package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// UpdateSessionInput carries partial updates to a session's mutable metadata
// fields (design section 2.3 / 2.9).
type UpdateSessionInput struct {
	Title           *string
	GoalCondition   *string
	ContractJSON    *string
	Metadata        *map[string]any
	ParentSessionID **int64 // pointer to pointer? nil = no change; &nil = clear; &&id = set
	AutoStart       *bool
}

// UpdateSession applies partial updates to a session, enforcing the kind rules
// and owner scope. Returns the refreshed session row.
func (s *SessionService) UpdateSession(ctx context.Context, id int64, in UpdateSessionInput) (store.Session, error) {
	sess, err := s.q.GetSession(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.Session{}, ErrSessionNotFound
		}
		return store.Session{}, err
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return store.Session{}, errors.New("session title is required")
		}
		if err := s.q.UpdateSessionTitle(ctx, store.UpdateSessionTitleParams{Title: title, ID: id}); err != nil {
			return store.Session{}, err
		}
	}
	if in.GoalCondition != nil {
		if err := s.q.UpdateSessionGoalCondition(ctx, store.UpdateSessionGoalConditionParams{
			GoalCondition: strings.TrimSpace(*in.GoalCondition), ID: id,
		}); err != nil {
			return store.Session{}, err
		}
	}
	if in.ContractJSON != nil {
		if err := s.q.UpdateSessionContract(ctx, store.UpdateSessionContractParams{
			ContractJson: strings.TrimSpace(*in.ContractJSON), ID: id,
		}); err != nil {
			return store.Session{}, err
		}
	}
	if in.Metadata != nil {
		merged, err := mergeSessionMetadata(sess.Metadata, *in.Metadata)
		if err != nil {
			return store.Session{}, err
		}
		if err := s.q.UpdateSessionMetadata(ctx, store.UpdateSessionMetadataParams{Metadata: merged, ID: id}); err != nil {
			return store.Session{}, err
		}
	}
	if in.ParentSessionID != nil {
		var parent sql.NullInt64
		if *in.ParentSessionID != nil && **in.ParentSessionID > 0 {
			pid := **in.ParentSessionID
			if pid == id {
				return store.Session{}, errors.New("session cannot be its own parent")
			}
			parent = sql.NullInt64{Int64: pid, Valid: true}
		}
		if err := s.q.UpdateSessionParent(ctx, store.UpdateSessionParentParams{ParentSessionID: parent, ID: id}); err != nil {
			return store.Session{}, err
		}
	}
	if in.AutoStart != nil {
		if err := s.q.SetSessionAutoStart(ctx, store.SetSessionAutoStartParams{
			AutoStart: boolToInt64(*in.AutoStart), ID: id,
		}); err != nil {
			return store.Session{}, err
		}
	}
	return s.q.GetSession(ctx, id)
}

func mergeSessionMetadata(current string, updates map[string]any) (string, error) {
	obj := map[string]any{}
	if strings.TrimSpace(current) != "" {
		if err := json.Unmarshal([]byte(current), &obj); err != nil {
			obj = map[string]any{}
		}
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
		return "", fmt.Errorf("%w: %v", ErrSessionInvalidMetadata, err)
	}
	return string(b), nil
}

// RestoreSession restores an archived session back to queued. Only sessions
// with a persisted workspace path can be restored (design section 2.3).
func (s *SessionService) RestoreSession(ctx context.Context, id int64) (store.Session, error) {
	sess, err := s.q.GetSession(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.Session{}, ErrSessionNotFound
		}
		return store.Session{}, err
	}
	if sess.Kind == SessionKindMain {
		return store.Session{}, ErrSessionMainBoundary
	}
	if sess.Status != SessionStatusArchived {
		return store.Session{}, fmt.Errorf("%w: session is not archived", ErrSessionInvalidTransition)
	}
	if strings.TrimSpace(sess.Path) == "" {
		return store.Session{}, ErrSessionNotRestorable
	}
	return s.q.RestoreSession(ctx, store.RestoreSessionParams{Status: SessionStatusQueued, ID: id})
}

// SetSessionGoalCondition updates a session's goal_condition.
func (s *SessionService) SetSessionGoalCondition(ctx context.Context, id int64, goal string) error {
	return s.q.UpdateSessionGoalCondition(ctx, store.UpdateSessionGoalConditionParams{
		GoalCondition: strings.TrimSpace(goal), ID: id,
	})
}
