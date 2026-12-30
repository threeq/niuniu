package service

import (
	"context"
	"database/sql"
	"errors"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// PinSession pins a workspace to the top of the caller's sidebar list.
// Idempotent: re-pinning refreshes pinned_at (jumps to the top of the pinned
// zone). Authz (workspace access) is the handler's responsibility.
func (s *SessionService) PinSession(ctx context.Context, userID, workspaceID int64) error {
	return s.q.PinSession(ctx, store.PinSessionParams{UserID: userID, SessionID: workspaceID})
}

// UnpinSession removes the caller's pin for a workspace. No-op if not pinned.
func (s *SessionService) UnpinSession(ctx context.Context, userID, workspaceID int64) error {
	return s.q.UnpinSession(ctx, store.UnpinSessionParams{UserID: userID, SessionID: workspaceID})
}

// ListPinnedWorkspaceIDs returns the caller's pinned workspace ids, ordered
// most-recently-pinned first. Returns an empty slice for an unauthenticated
// caller. Stale ids (archived / out-of-scope workspaces) are the frontend's to
// filter -- it resolves ids against the currently visible workspace list.
func (s *SessionService) ListPinnedWorkspaceIDs(ctx context.Context, userID int64) ([]int64, error) {
	if userID <= 0 {
		return []int64{}, nil
	}
	ids, err := s.q.ListPinnedSessionIDsForUser(ctx, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if ids == nil {
		ids = []int64{}
	}
	return ids, nil
}
