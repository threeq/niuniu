package service

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

// ---- fixtures -------------------------------------------------------------

func newCleanupSvc(t *testing.T) (*SessionCleanupService, *store.Queries, *sql.DB, context.Context) {
	t.Helper()
	db := setupMemoryTestDB(t)
	q := store.New(db)
	svc := &SessionCleanupService{q: q, db: db, now: time.Now}
	return svc, q, db, context.Background()
}

func mkProject(t *testing.T, q *store.Queries, ctx context.Context, name string) int64 {
	t.Helper()
	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: name, OwnerType: "user"})
	require.NoError(t, err)
	return p.ID
}

// mkSession inserts an agent session in the given status with explicit
// updated_at and agent status fields.
func mkSession(t *testing.T, db *sql.DB, projectID int64, status, agentStatus, runtimeStatus string, updatedAt time.Time) int64 {
	t.Helper()
	res, err := db.Exec(
		"INSERT INTO sessions (project_id, kind, title, path, status, agent_status, agent_runtime_status, updated_at) VALUES (?, 'agent', 's', '/tmp/ws', ?, ?, ?, ?)",
		projectID, status, agentStatus, runtimeStatus, updatedAt.UTC())
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

func setLastActivity(t *testing.T, db *sql.DB, sessionID int64, at time.Time) {
	t.Helper()
	_, err := db.Exec("INSERT INTO session_stats (session_id, last_activity_at) VALUES (?, ?)", sessionID, at.UTC())
	require.NoError(t, err)
}

// stubDeletes wires the destructive callbacks to real DB row deletes so tests can
// assert the session rows are gone, plus a controllable change gate.
func stubDeletes(svc *SessionCleanupService, q *store.Queries, changed map[int64]bool) {
	svc.deleteSession = func(ctx context.Context, id int64) error { return q.DeleteSession(ctx, id) }
	svc.hasChanges = func(ctx context.Context, id int64) (bool, error) { return changed[id], nil }
}

// ---- policy get/set -------------------------------------------------------

func TestCleanupPolicy_DefaultOffAndToggle(t *testing.T) {
	svc, q, _, ctx := newCleanupSvc(t)
	pid := mkProject(t, q, ctx, "p")

	pol, err := svc.GetPolicy(ctx, pid)
	require.NoError(t, err)
	require.False(t, pol.Enabled, "new project defaults OFF")
	require.Equal(t, 0, pol.InactiveDays)
	require.False(t, pol.Active(), "inert by default")
	// schema default targets both categories
	require.ElementsMatch(t, []string{CleanupCategoryCompleted, CleanupCategoryNotStarted}, pol.Statuses)

	require.NoError(t, svc.SetPolicy(ctx, pid, CleanupPolicy{
		Enabled: true, InactiveDays: 7, Statuses: []string{CleanupCategoryCompleted},
	}))
	pol, err = svc.GetPolicy(ctx, pid)
	require.NoError(t, err)
	require.True(t, pol.Enabled)
	require.Equal(t, 7, pol.InactiveDays)
	require.Equal(t, []string{CleanupCategoryCompleted}, pol.Statuses)
	require.True(t, pol.Active())
}

func TestCleanupPolicy_SetNormalizesStatusesAndClampsDays(t *testing.T) {
	svc, q, _, ctx := newCleanupSvc(t)
	pid := mkProject(t, q, ctx, "p")

	require.NoError(t, svc.SetPolicy(ctx, pid, CleanupPolicy{
		Enabled:      true,
		InactiveDays: -5, // clamped to 0
		Statuses:     []string{"completed", "bogus", " not_started ", "completed"},
	}))
	pol, err := svc.GetPolicy(ctx, pid)
	require.NoError(t, err)
	require.Equal(t, 0, pol.InactiveDays, "negative days clamped")
	require.Equal(t, []string{CleanupCategoryCompleted, CleanupCategoryNotStarted}, pol.Statuses,
		"unknown dropped, whitespace trimmed, duplicates removed")
	require.False(t, pol.Active(), "0 days is inert even when enabled")
}

// ---- pure classification / evaluation -------------------------------------

func TestClassifySession(t *testing.T) {
	require.Equal(t, CleanupCategoryCompleted, classifySession(SessionStatusDone))
	require.Equal(t, CleanupCategoryNotStarted, classifySession(SessionStatusQueued))
	// in-progress / non-terminal states must be kept
	for _, st := range []string{
		SessionStatusRunning, SessionStatusNeedsReview, SessionStatusWaitingHuman,
		SessionStatusAttention, SessionStatusBlocked, SessionStatusFailed,
		SessionStatusCancelled, SessionStatusArchived,
	} {
		require.Equal(t, "", classifySession(st), "status %q must not be auto-cleaned", st)
	}
}

func cleanupRow(id int64, status, agent, runtime string, updated time.Time, last *time.Time) store.ListSessionsForCleanupRow {
	r := store.ListSessionsForCleanupRow{
		SessionID:          id,
		Status:             status,
		AgentStatus:        sql.NullString{String: agent, Valid: true},
		AgentRuntimeStatus: sql.NullString{String: runtime, Valid: true},
		UpdatedAt:          updated,
	}
	if last != nil {
		r.LastActivityAt = sql.NullTime{Time: *last, Valid: true}
	}
	return r
}

func TestEvaluateCandidate(t *testing.T) {
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	pol := CleanupPolicy{Enabled: true, InactiveDays: 7, Statuses: DefaultCleanupStatuses}
	old := now.Add(-10 * 24 * time.Hour)
	recent := now.Add(-2 * 24 * time.Hour)

	// done + idle for 10 days -> candidate
	c, ok := evaluateCandidate(cleanupRow(1, SessionStatusDone, "idle", "idle", old, nil), pol, now)
	require.True(t, ok)
	require.Equal(t, CleanupCategoryCompleted, c.Category)
	require.Equal(t, int64(1), c.SessionID)

	// queued + idle for 10 days -> candidate
	c, ok = evaluateCandidate(cleanupRow(2, SessionStatusQueued, "idle", "idle", old, nil), pol, now)
	require.True(t, ok)
	require.Equal(t, CleanupCategoryNotStarted, c.Category)

	// done but active within window -> kept
	_, ok = evaluateCandidate(cleanupRow(3, SessionStatusDone, "idle", "idle", recent, nil), pol, now)
	require.False(t, ok, "recent activity keeps it")

	// in-progress session old -> kept
	_, ok = evaluateCandidate(cleanupRow(4, SessionStatusRunning, "idle", "idle", old, nil), pol, now)
	require.False(t, ok)

	// running agent, otherwise a candidate -> kept
	_, ok = evaluateCandidate(cleanupRow(5, SessionStatusDone, "running", "idle", old, nil), pol, now)
	require.False(t, ok, "never delete a running session")

	// running runtime, otherwise a candidate -> kept
	_, ok = evaluateCandidate(cleanupRow(5, SessionStatusDone, "idle", "running", old, nil), pol, now)
	require.False(t, ok, "never delete a session with a live agent runtime")

	// last_activity_at overrides updated_at: updated_at old but stats recent -> kept
	_, ok = evaluateCandidate(cleanupRow(6, SessionStatusDone, "idle", "idle", old, &recent), pol, now)
	require.False(t, ok)

	// category not targeted by policy -> kept
	polCompletedOnly := CleanupPolicy{Enabled: true, InactiveDays: 7, Statuses: []string{CleanupCategoryCompleted}}
	_, ok = evaluateCandidate(cleanupRow(7, SessionStatusQueued, "idle", "idle", old, nil), polCompletedOnly, now)
	require.False(t, ok, "not_started excluded when policy targets completed only")
}

// ---- end-to-end sweep -----------------------------------------------------

func TestSweepProject_DeletesQualifyingSessions(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	stubDeletes(svc, q, nil)

	pid := mkProject(t, q, ctx, "p")
	old := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-1 * 24 * time.Hour)

	// qualifying: done + idle 30d
	doneID := mkSession(t, db, pid, SessionStatusDone, "idle", "idle", old)
	// qualifying: queued (never started) 30d
	newID := mkSession(t, db, pid, SessionStatusQueued, "idle", "idle", old)
	// kept: in-progress
	wipID := mkSession(t, db, pid, SessionStatusRunning, "running", "running", old)
	// kept: done but recent activity
	freshID := mkSession(t, db, pid, SessionStatusDone, "idle", "idle", old)
	setLastActivity(t, db, freshID, recent)

	require.NoError(t, svc.SetPolicy(ctx, pid, CleanupPolicy{
		Enabled: true, InactiveDays: 7, Statuses: DefaultCleanupStatuses,
	}))

	res, err := svc.SweepProject(ctx, pid)
	require.NoError(t, err)
	require.Equal(t, 3, res.Scanned)
	require.ElementsMatch(t, []int64{doneID, newID}, res.Deleted)
	require.Equal(t, 0, res.Errors)

	requireSessionGone(t, q, ctx, doneID)
	requireSessionGone(t, q, ctx, newID)
	requireSessionExists(t, q, ctx, wipID)
	requireSessionExists(t, q, ctx, freshID)
}

func TestSweepProject_QueuedSessionWithMessageExcludedByQuery(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	stubDeletes(svc, q, nil)

	pid := mkProject(t, q, ctx, "p")
	old := now.Add(-30 * 24 * time.Hour)
	withMsg := mkSession(t, db, pid, SessionStatusQueued, "idle", "idle", old)
	_, err := db.Exec(
		`INSERT INTO session_messages (id, session_id, role, content, message_id, event_type, created_at)
		 VALUES ('m1', ?, 'user', 'hi', 'm1', 'text', ?)`, withMsg, old.UTC())
	require.NoError(t, err)

	require.NoError(t, svc.SetPolicy(ctx, pid, CleanupPolicy{
		Enabled: true, InactiveDays: 7, Statuses: DefaultCleanupStatuses,
	}))
	res, err := svc.SweepProject(ctx, pid)
	require.NoError(t, err)
	require.Equal(t, 0, res.Scanned, "queued session with a message is not a not_started candidate")
	requireSessionExists(t, q, ctx, withMsg)
}

func TestSweepProject_SkipsSessionsWithUncommittedChanges(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }

	pid := mkProject(t, q, ctx, "p")
	old := now.Add(-30 * 24 * time.Hour)
	ws := mkSession(t, db, pid, SessionStatusDone, "idle", "idle", old)
	stubDeletes(svc, q, map[int64]bool{ws: true}) // has uncommitted changes

	require.NoError(t, svc.SetPolicy(ctx, pid, CleanupPolicy{
		Enabled: true, InactiveDays: 7, Statuses: DefaultCleanupStatuses,
	}))

	res, err := svc.SweepProject(ctx, pid)
	require.NoError(t, err)
	require.Equal(t, 1, res.Scanned)
	require.Empty(t, res.Deleted)
	require.Equal(t, 1, res.SkippedChanges)
	requireSessionExists(t, q, ctx, ws)
}

func TestSweepProject_InertPolicyIsNoop(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	stubDeletes(svc, q, nil)
	pid := mkProject(t, q, ctx, "p")
	ws := mkSession(t, db, pid, SessionStatusDone, "idle", "idle", time.Now().Add(-100*24*time.Hour))

	// disabled (default) -> nothing scanned, nothing deleted
	res, err := svc.SweepProject(ctx, pid)
	require.NoError(t, err)
	require.Equal(t, 0, res.Scanned)
	require.Empty(t, res.Deleted)
	requireSessionExists(t, q, ctx, ws)
}

func TestRunDueCleanup_OnlyEnabledProjects(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	stubDeletes(svc, q, nil)
	old := now.Add(-30 * 24 * time.Hour)

	// enabled project with a qualifying session
	on := mkProject(t, q, ctx, "on")
	onWs := mkSession(t, db, on, SessionStatusDone, "idle", "idle", old)
	require.NoError(t, svc.SetPolicy(ctx, on, CleanupPolicy{Enabled: true, InactiveDays: 7, Statuses: DefaultCleanupStatuses}))

	// disabled project with an equally-qualifying session
	off := mkProject(t, q, ctx, "off")
	offWs := mkSession(t, db, off, SessionStatusDone, "idle", "idle", old)

	svc.runDueCleanup(ctx)

	requireSessionGone(t, q, ctx, onWs)
	requireSessionExists(t, q, ctx, offWs)
}

// ---- global expiry --------------------------------------------------------

func TestSweepExpired_DeletesStaleSessions(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }

	pid := mkProject(t, q, ctx, "p")
	old := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-1 * 24 * time.Hour)

	// stale in-progress session: the global expiry has no status filter
	staleID := mkSession(t, db, pid, SessionStatusBlocked, "idle", "idle", old)

	// recent activity: kept.
	freshID := mkSession(t, db, pid, SessionStatusDone, "idle", "idle", old)
	setLastActivity(t, db, freshID, recent)

	// old but running: kept.
	runID := mkSession(t, db, pid, SessionStatusRunning, "running", "running", old)

	// old but uncommitted changes: kept.
	dirtyID := mkSession(t, db, pid, SessionStatusDone, "idle", "idle", old)

	stubDeletes(svc, q, map[int64]bool{dirtyID: true})

	res, err := svc.SweepExpired(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, 4, res.Scanned)
	require.ElementsMatch(t, []int64{staleID}, res.Deleted)
	require.Equal(t, 1, res.SkippedChanges)
	require.Equal(t, 0, res.Errors)

	requireSessionGone(t, q, ctx, staleID)
	requireSessionExists(t, q, ctx, freshID)
	requireSessionExists(t, q, ctx, runID)
	requireSessionExists(t, q, ctx, dirtyID)
}

func TestSweepExpired_ExcludesMainAndArchived(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	stubDeletes(svc, q, nil)

	// main kind is excluded by ListSessionsForExpiry regardless of status.
	res, err := db.Exec(
		"INSERT INTO sessions (bot_id, kind, title, path, status, updated_at) VALUES (1, 'main', 'main', '/tmp/main', 'done', ?)",
		now.Add(-30*24*time.Hour))
	require.NoError(t, err)
	mainID, err := res.LastInsertId()
	require.NoError(t, err)

	got, err := svc.SweepExpired(ctx, 7)
	require.NoError(t, err)
	require.Empty(t, got.Deleted)
	requireSessionExists(t, q, ctx, mainID)
}

func TestSweepExpired_ZeroDaysIsNoop(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	svc.now = func() time.Time { return time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC) }
	stubDeletes(svc, q, nil)

	pid := mkProject(t, q, ctx, "p")
	ws := mkSession(t, db, pid, SessionStatusDone, "idle", "idle", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))

	res, err := svc.SweepExpired(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, 0, res.Scanned)
	require.Empty(t, res.Deleted)
	requireSessionExists(t, q, ctx, ws)
}

func TestSweepExpired_BoundsConcurrency(t *testing.T) {
	svc, q, db, ctx := newCleanupSvc(t)
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }

	pid := mkProject(t, q, ctx, "p")
	old := now.Add(-30 * 24 * time.Hour)
	const n = 8
	for i := 0; i < n; i++ {
		mkSession(t, db, pid, SessionStatusDone, "idle", "idle", old)
	}

	var (
		inFlight int32
		maxSeen  int32
	)
	svc.hasChanges = func(ctx context.Context, id int64) (bool, error) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			prev := atomic.LoadInt32(&maxSeen)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxSeen, prev, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		return false, nil
	}
	svc.deleteSession = func(ctx context.Context, id int64) error { return q.DeleteSession(ctx, id) }

	res, err := svc.SweepExpired(ctx, 7)
	require.NoError(t, err)
	require.Len(t, res.Deleted, n)
	require.LessOrEqual(t, atomic.LoadInt32(&maxSeen), int32(sweepExpiredConcurrency),
		"teardown concurrency must stay bounded")
	require.Greater(t, atomic.LoadInt32(&maxSeen), int32(1), "teardown should use the bounded pool")
}

// ---- assertion helpers ----------------------------------------------------

func requireSessionGone(t *testing.T, q *store.Queries, ctx context.Context, id int64) {
	t.Helper()
	_, err := q.GetSession(ctx, id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func requireSessionExists(t *testing.T, q *store.Queries, ctx context.Context, id int64) {
	t.Helper()
	_, err := q.GetSession(ctx, id)
	require.NoError(t, err)
}
