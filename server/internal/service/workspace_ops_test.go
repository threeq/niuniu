package service_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setupMarkDoneDB(t *testing.T) (*sql.DB, *store.Queries) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:?_foreign_keys=ON")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	store.Driver = "sqlite"
	require.NoError(t, store.ApplySchema(db))
	store.Migrate(db)
	return db, store.New(db)
}

func setupMarkDoneTest(t *testing.T, status string) (*service.SessionOpsService, *sql.DB, *store.Queries, int64) {
	t.Helper()
	ctx := context.Background()
	db, q := setupMarkDoneDB(t)
	_, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p-" + status, OwnerType: "user"})
	require.NoError(t, err)
	ws, err := q.CreateSession(ctx, store.CreateSessionParams{
		Title:     "ws-" + status,
		Path:      t.TempDir(),
		Status:    status,
		OwnerType: "user",
		OwnerID:   0,
		ProjectID: sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	wsSvc := service.NewSessionService(q, db, nil, t.TempDir(), nil, nil)
	activitySvc := service.NewIssueActivityService(q)
	kbSvc := service.NewKanbanService(db, q, activitySvc, nil, nil)
	ops := service.NewSessionOpsService(q, wsSvc, kbSvc, nil)
	return ops, db, q, ws.ID
}

func TestMarkSessionDone_FromQueuedNeedsReviewAttention(t *testing.T) {
	for _, status := range []string{service.SessionStatusQueued, service.SessionStatusNeedsReview, service.SessionStatusAttention} {
		t.Run(status, func(t *testing.T) {
			ops, _, q, wsID := setupMarkDoneTest(t, status)
			res, err := ops.MarkSessionDone(context.Background(), wsID)
			require.NoError(t, err)
			require.Empty(t, res.Warnings)
			ws, err := q.GetSession(context.Background(), wsID)
			require.NoError(t, err)
			require.Equal(t, service.SessionStatusDone, ws.Status)
		})
	}
}

func TestMarkSessionDone_RejectsRunning(t *testing.T) {
	ops, _, q, wsID := setupMarkDoneTest(t, service.SessionStatusRunning)
	_, err := ops.MarkSessionDone(context.Background(), wsID)
	require.ErrorIs(t, err, service.ErrSessionRunning)
	ws, err := q.GetSession(context.Background(), wsID)
	require.NoError(t, err)
	require.Equal(t, service.SessionStatusRunning, ws.Status)
}

func TestMarkSessionDone_IdempotentOnDone(t *testing.T) {
	ops, _, _, wsID := setupMarkDoneTest(t, service.SessionStatusDone)
	_, err := ops.MarkSessionDone(context.Background(), wsID)
	require.NoError(t, err)
}

func TestUnmarkSessionDone_FromDone(t *testing.T) {
	ctx := context.Background()
	ops, _, q, wsID := setupMarkDoneTest(t, service.SessionStatusDone)
	require.NoError(t, ops.UnmarkSessionDone(ctx, wsID, service.SessionStatusNeedsReview))
	ws, err := q.GetSession(ctx, wsID)
	require.NoError(t, err)
	require.Equal(t, service.SessionStatusNeedsReview, ws.Status)

	// Calling unmark while not in done is rejected.
	_, err = q.UpdateSessionStatusAndReason(ctx, store.UpdateSessionStatusAndReasonParams{Status: service.SessionStatusQueued, ID: wsID})
	require.NoError(t, err)
	require.ErrorIs(t, ops.UnmarkSessionDone(ctx, wsID, service.SessionStatusNeedsReview), service.ErrSessionNotDone)
}

func TestUnmarkSessionDone_InvalidPreviousStatus(t *testing.T) {
	ctx := context.Background()
	ops, _, _, wsID := setupMarkDoneTest(t, service.SessionStatusDone)
	require.ErrorIs(t, ops.UnmarkSessionDone(ctx, wsID, service.SessionStatusRunning), service.ErrInvalidPreviousStatus)
}

func TestReopenForMessage_RestoresDoneSession(t *testing.T) {
	ctx := context.Background()
	ops, _, q, wsID := setupMarkDoneTest(t, service.SessionStatusDone)
	require.NoError(t, ops.ReopenForMessage(ctx, wsID))

	ws, err := q.GetSession(ctx, wsID)
	require.NoError(t, err)
	require.Equal(t, service.SessionStatusQueued, ws.Status)

	// Idempotent: a second message leaves the active session untouched.
	require.NoError(t, ops.ReopenForMessage(ctx, wsID))
	ws, err = q.GetSession(ctx, wsID)
	require.NoError(t, err)
	require.Equal(t, service.SessionStatusQueued, ws.Status)
}

func TestReopenForMessage_RejectsArchived(t *testing.T) {
	ctx := context.Background()
	ops, _, q, wsID := setupMarkDoneTest(t, service.SessionStatusDone)
	require.NoError(t, q.ArchiveSessionClearingPath(ctx, wsID))

	err := ops.ReopenForMessage(ctx, wsID)
	require.Error(t, err)
	require.False(t, errors.Is(err, nil))
	ws, err := q.GetSession(ctx, wsID)
	require.NoError(t, err)
	require.Equal(t, service.SessionStatusArchived, ws.Status)
}
