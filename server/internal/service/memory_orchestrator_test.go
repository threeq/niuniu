package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeMaintBoard simulates the session machinery the orchestrator drives,
// WITHOUT a live agent. onStart stands in for the agent run that happens when
// the maintenance session starts: it lets a test mutate the real memory library
// (as the agent would via niuniu-mcp) so the end-to-end "memory self-corrects
// on a project change" behaviour is observable. SessionProgress reports
// "running" for runningPolls calls, then idle with cost.
type fakeMaintBoard struct {
	mu sync.Mutex

	hasRepo bool

	nextSession int64
	created     []int64

	started  map[int64]int64 // sessionID -> sessionID (started)
	startErr error
	onStart  func(sessionID int64)

	runningPolls int
	polls        int
	cost         float64
	turns        int64
}

func newFakeBoard() *fakeMaintBoard {
	return &fakeMaintBoard{
		hasRepo:      true,
		started:      map[int64]int64{},
		runningPolls: 1,
		cost:         0.42,
		turns:        7,
	}
}

func (b *fakeMaintBoard) HasRepository(context.Context, int64) (bool, error) { return b.hasRepo, nil }

func (b *fakeMaintBoard) CreateMaintSession(_ context.Context, _ int64, _, _ string, _ int64) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextSession++
	b.created = append(b.created, b.nextSession)
	return b.nextSession, nil
}

func (b *fakeMaintBoard) StartMaintSession(_ context.Context, sessionID int64, _ string) error {
	b.mu.Lock()
	if b.startErr != nil {
		err := b.startErr
		b.mu.Unlock()
		return err
	}
	b.started[sessionID] = sessionID
	run := b.onStart
	b.mu.Unlock()
	if run != nil {
		run(sessionID)
	}
	return nil
}

func (b *fakeMaintBoard) SessionProgress(context.Context, int64) (bool, float64, int64, int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.polls++
	running := b.polls <= b.runningPolls
	interactions := int64(0)
	if b.polls > b.runningPolls {
		interactions = 3
	}
	return running, b.cost, b.turns, interactions, nil
}

var fastCfg = MemoryMaintConfig{Poll: time.Millisecond, Timeout: 2 * time.Second}

func TestBeginMaintenance_NoRepository(t *testing.T) {
	svc, q, _, ctx := newEvolveSvc(t)
	pid := newEvolveProject(t, q, ctx)
	board := newFakeBoard()
	board.hasRepo = false

	_, err := svc.StartMemoryMaintenanceOnce(ctx, board, pid, 1)
	require.ErrorIs(t, err, ErrNoRepository)
	require.Equal(t, int64(0), board.nextSession, "no session created for a repo-less project")

	runs, err := svc.ListSweepRuns(ctx, pid, 10)
	require.NoError(t, err)
	require.Empty(t, runs, "no run recorded")
}

func TestStartMemoryMaintenanceOnce_CreatesSessionAndRecords(t *testing.T) {
	svc, q, _, ctx := newEvolveSvc(t)
	pid := newEvolveProject(t, q, ctx)
	board := newFakeBoard()

	res, err := svc.StartMemoryMaintenanceOnce(ctx, board, pid, 1)
	require.NoError(t, err)
	require.Greater(t, res.SessionID, int64(0), "session created and returned")

	runs, err := svc.ListSweepRuns(ctx, pid, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, "manual", runs[0].Trigger)
}

func TestDriveMaintenance_SelfCorrectsAndBackfillsConsumption(t *testing.T) {
	svc, q, _, ctx := newEvolveSvc(t)
	pid := newEvolveProject(t, q, ctx)

	stale, err := svc.Create(ctx, CreateMemoryInput{
		Owner: OwnerRef{Type: "user", ID: 0}, ProjectID: &pid,
		MemType: "gotcha", Title: "outdated insight", Content: "old behavior", Source: "extract",
	})
	require.NoError(t, err)

	board := newFakeBoard()
	board.onStart = func(int64) { require.NoError(t, svc.SoftDelete(ctx, stale.ID)) }

	sessionID, err := board.CreateMaintSession(ctx, pid, MemoryMaintIssueTitle, memoryMaintPrompt, 1)
	require.NoError(t, err)
	runID := svc.recordMaintRun(ctx, pid, "manual", MemoryMaintResult{SessionID: sessionID})
	svc.driveMaintenance(ctx, board, pid, sessionID, runID, 1, fastCfg)

	got, err := svc.Get(ctx, stale.ID)
	require.NoError(t, err)
	require.True(t, got.DeletedAt.Valid, "stale memory archived by the maintenance agent")
	require.NoError(t, svc.Restore(ctx, stale.ID))
	got, err = svc.Get(ctx, stale.ID)
	require.NoError(t, err)
	require.False(t, got.DeletedAt.Valid, "archival is reversible")

	runs, err := svc.ListSweepRuns(ctx, pid, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Contains(t, runs[0].Detail, "\"completed\":true")
	require.Contains(t, runs[0].Detail, "cost_usd")
	require.Contains(t, runs[0].Detail, "session_id")
}

func TestDriveMaintenance_StartFailureRecorded(t *testing.T) {
	svc, q, _, ctx := newEvolveSvc(t)
	pid := newEvolveProject(t, q, ctx)
	board := newFakeBoard()
	board.startErr = context.DeadlineExceeded

	sessionID, err := board.CreateMaintSession(ctx, pid, MemoryMaintIssueTitle, memoryMaintPrompt, 1)
	require.NoError(t, err)
	runID := svc.recordMaintRun(ctx, pid, "manual", MemoryMaintResult{SessionID: sessionID})
	svc.driveMaintenance(ctx, board, pid, sessionID, runID, 1, fastCfg)

	runs, err := svc.ListSweepRuns(ctx, pid, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Contains(t, runs[0].Detail, "error")
}

func TestRunDueMaintenance_SkipsDisabledAndRepoless(t *testing.T) {
	svc, q, _, ctx := newEvolveSvc(t)
	pid := newEvolveProject(t, q, ctx)
	board := newFakeBoard()
	board.hasRepo = false

	svc.runDueMaintenance(ctx, board)
	runs, err := svc.ListSweepRuns(ctx, pid, 10)
	require.NoError(t, err)
	require.Empty(t, runs, "disabled project is skipped")

	require.NoError(t, svc.SetProjectSweepCron(ctx, pid, DefaultSweepCron))
	svc.runDueMaintenance(ctx, board)
	runs, err = svc.ListSweepRuns(ctx, pid, 10)
	require.NoError(t, err)
	require.Empty(t, runs, "enabled but repo-less project is skipped")
	require.Equal(t, int64(0), board.nextSession, "no maintenance session created")
}
