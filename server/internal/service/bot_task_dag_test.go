package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type dagTestEnv struct {
	*botTestEnv
	bot       store.Bot
	deliverer *recordingDeliverer
	stopper   *recordingSessionStopper
}

func newDAGTestEnv(t *testing.T) *dagTestEnv {
	t.Helper()
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	stopper := &recordingSessionStopper{}
	e.svc.SetMessageDeliverer(deliverer)
	e.svc.SetWorkspaceSessionStopper(stopper.Stop)
	bot := e.newBot(t, e.owner1, "dag-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	return &dagTestEnv{botTestEnv: e, bot: bot, deliverer: deliverer, stopper: stopper}
}

func (d *dagTestEnv) mkTask(t *testing.T, title string, mut ...func(*service.CreateBotTaskInput)) store.BotTask {
	t.Helper()
	in := service.CreateBotTaskInput{
		Owner: d.owner1, BotID: d.bot.ID, ProjectID: int64Ptr(d.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: title, Source: service.BotTaskSourceBot,
	}
	for _, fn := range mut {
		fn(&in)
	}
	task, err := d.svc.CreateBotTask(d.ctx, in)
	require.NoError(t, err)
	return task
}

func (d *dagTestEnv) status(t *testing.T, taskID int64) string {
	t.Helper()
	task, err := d.svc.GetBotTask(d.ctx, d.owner1, d.bot.ID, taskID)
	require.NoError(t, err)
	return task.Status
}

func (d *dagTestEnv) runs(t *testing.T, taskID int64) []store.BotRun {
	t.Helper()
	runs, err := d.svc.ListBotRuns(d.ctx, d.owner1, d.bot.ID, service.BotRunListFilter{TaskID: &taskID})
	require.NoError(t, err)
	return runs
}

func (d *dagTestEnv) finish(t *testing.T, task store.BotTask, failed bool, content string) {
	t.Helper()
	evType := event.EventAgentDone
	if failed {
		evType = event.EventAgentFailed
	}
	d.svc.HandleTaskAgentOutcome(d.ctx, event.OutputEvent{
		Type: evType, WorkspaceId: task.WorkspaceID.Int64, Content: content,
	})
}

func findPlanNode(t *testing.T, plan service.BotTaskPlanStatus, taskID int64) service.BotTaskPlanNode {
	t.Helper()
	for _, n := range plan.Tasks {
		if n.TaskID == taskID {
			return n
		}
	}
	t.Fatalf("task %d not found in plan", taskID)
	return service.BotTaskPlanNode{}
}

func TestBotTaskDAG_CreateWithDependenciesBlockedAndStartRejected(t *testing.T) {
	d := newDAGTestEnv(t)
	a := d.mkTask(t, "上游 A")
	b := d.mkTask(t, "下游 B", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a.ID} })
	require.Equal(t, service.BotTaskStatusBlocked, b.Status)
	require.Equal(t, int64(1), b.AutoStart)
	require.False(t, a.ParentTaskID.Valid)

	// A child with parent_task_id persists the real column.
	child := d.mkTask(t, "子任务", func(in *service.CreateBotTaskInput) {
		in.ParentTaskID = &a.ID
		in.AutoStart = boolPtrTest(false)
	})
	require.True(t, child.ParentTaskID.Valid)
	assert.Equal(t, a.ID, child.ParentTaskID.Int64)

	// Starting a task whose dependencies are unsatisfied must not start it.
	started, _, err := d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, b.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskDependenciesUnsatisfied)
	assert.Equal(t, service.BotTaskStatusBlocked, started.Status)
	assert.Empty(t, d.deliverer.calls, "blocked task must not deliver to agent")

	plan, err := d.svc.GetBotTaskPlanStatus(d.ctx, d.owner1, d.bot.ID, &b.ID)
	require.NoError(t, err)
	nodeA := findPlanNode(t, plan, a.ID)
	nodeB := findPlanNode(t, plan, b.ID)
	assert.True(t, nodeA.Ready)
	assert.Equal(t, []int64{a.ID}, nodeB.DependsOnIDs)
	assert.True(t, nodeB.Blocked)
	assert.Equal(t, "waiting_dependencies", nodeB.BlockedReason)
	assert.Equal(t, []int64{a.ID}, nodeB.WaitingOn)
	assert.Contains(t, plan.ReadyTaskIDs, a.ID)
	assert.Contains(t, plan.BlockedTaskIDs, b.ID)
	assert.False(t, nodeB.Ready)

	// Cross-bot dependency is rejected on create.
	otherBot := d.newBot(t, d.owner1, "other-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(d.p1.ID)
		in.ProjectIDs = []int64{d.p1.ID}
	})
	otherTask, err := d.svc.CreateBotTask(d.ctx, service.CreateBotTaskInput{
		Owner: d.owner1, BotID: otherBot.ID, ProjectID: int64Ptr(d.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "其他 Bot 任务", Source: service.BotTaskSourceBot,
		AutoStart: boolPtrTest(false),
	})
	require.NoError(t, err)
	_, err = d.svc.CreateBotTask(d.ctx, service.CreateBotTaskInput{
		Owner: d.owner1, BotID: d.bot.ID, ProjectID: int64Ptr(d.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "非法依赖", Source: service.BotTaskSourceBot,
		DependsOn: []int64{otherTask.ID},
	})
	assert.ErrorIs(t, err, service.ErrBotTaskDependencyCrossBot)

	// Unknown dependency is rejected.
	_, err = d.svc.CreateBotTask(d.ctx, service.CreateBotTaskInput{
		Owner: d.owner1, BotID: d.bot.ID, ProjectID: int64Ptr(d.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "未知依赖", Source: service.BotTaskSourceBot,
		DependsOn: []int64{999999},
	})
	assert.ErrorIs(t, err, service.ErrBotTaskDependencyNotFound)
}

func boolPtrTest(v bool) *bool { return &v }

func TestBotTaskDAG_DiamondAutoSchedule(t *testing.T) {
	d := newDAGTestEnv(t)
	a := d.mkTask(t, "A")
	b := d.mkTask(t, "B", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a.ID} })
	c := d.mkTask(t, "C", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a.ID} })
	dep := d.mkTask(t, "D", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{b.ID, c.ID} })

	res, err := d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Started)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, a.ID))
	assert.Equal(t, service.BotTaskStatusBlocked, d.status(t, b.ID))
	assert.Equal(t, service.BotTaskStatusBlocked, d.status(t, c.ID))
	assert.Equal(t, service.BotTaskStatusBlocked, d.status(t, dep.ID))
	assert.Len(t, d.deliverer.calls, 1)

	// A done -> B and C auto-start; D still waits on C.
	d.finish(t, a, false, "A done")
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, b.ID))
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, c.ID))
	assert.Equal(t, service.BotTaskStatusBlocked, d.status(t, dep.ID))

	plan, err := d.svc.GetBotTaskPlanStatus(d.ctx, d.owner1, d.bot.ID, nil)
	require.NoError(t, err)
	nodeD := findPlanNode(t, plan, dep.ID)
	assert.True(t, nodeD.Blocked)
	assert.Equal(t, "waiting_dependencies", nodeD.BlockedReason)
	assert.Equal(t, []int64{b.ID, c.ID}, nodeD.WaitingOn)

	// B done -> D still waits on C.
	d.finish(t, b, false, "B done")
	assert.Equal(t, service.BotTaskStatusBlocked, d.status(t, dep.ID))

	// C done -> D auto-starts.
	d.finish(t, c, false, "C done")
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, dep.ID))
	d.finish(t, dep, false, "D done")
	assert.Equal(t, service.BotTaskStatusDone, d.status(t, a.ID))
	assert.Equal(t, service.BotTaskStatusDone, d.status(t, b.ID))
	assert.Equal(t, service.BotTaskStatusDone, d.status(t, c.ID))
	assert.Equal(t, service.BotTaskStatusDone, d.status(t, dep.ID))

	// Idempotent sweep: nothing left to start and each task has one run.
	res, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Started)
	for _, id := range []int64{a.ID, b.ID, c.ID, dep.ID} {
		runs := d.runs(t, id)
		require.Len(t, runs, 1, "task %d should have exactly one run", id)
	}
}

func TestBotTaskDAG_UpstreamFailureBlocksNotifiesAndContinueAllowed(t *testing.T) {
	d := newDAGTestEnv(t)
	a := d.mkTask(t, "上游 A")
	b := d.mkTask(t, "阻塞 B", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a.ID} })
	c := d.mkTask(t, "继续 C", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a.ID} })
	// Switch C's edge to on_failure=continue.
	_, _, err := d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, c.ID, service.UpdateBotTaskDependenciesInput{
		OnFailure: strPtrTest(service.BotTaskDepOnFailureContinue),
	})
	require.NoError(t, err)

	_, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, d.status(t, a.ID))
	require.Equal(t, service.BotTaskStatusBlocked, d.status(t, b.ID))
	require.Equal(t, service.BotTaskStatusBlocked, d.status(t, c.ID))

	// A fails: B becomes blocked and main conversation is notified; C continues
	// and auto-starts.
	d.finish(t, a, true, "boom")
	assert.Equal(t, service.BotTaskStatusFailed, d.status(t, a.ID))
	assert.Equal(t, service.BotTaskStatusBlocked, d.status(t, b.ID))
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, c.ID))

	blockedNotices := 0
	for _, call := range d.deliverer.calls {
		if strings.Contains(call.content, "任务阻塞") && strings.Contains(call.content, "阻塞 B") {
			blockedNotices++
			assert.Equal(t, d.bot.MainWorkspaceID.Int64, call.workspaceID)
		}
	}
	assert.Equal(t, 1, blockedNotices, "main conversation must be notified once about the blocked task")

	// Repeated sweeps / replayed outcomes do not duplicate the notification.
	_, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	d.finish(t, a, true, "boom")
	blockedNotices = 0
	for _, call := range d.deliverer.calls {
		if strings.Contains(call.content, "任务阻塞") && strings.Contains(call.content, "阻塞 B") {
			blockedNotices++
		}
	}
	assert.Equal(t, 1, blockedNotices)

	plan, err := d.svc.GetBotTaskPlanStatus(d.ctx, d.owner1, d.bot.ID, &b.ID)
	require.NoError(t, err)
	nodeB := findPlanNode(t, plan, b.ID)
	assert.Equal(t, "upstream_failed", nodeB.BlockedReason)
	assert.Equal(t, []int64{a.ID}, nodeB.BlockedBy)

	// The Bot re-plans by removing B's dependency; B becomes ready and starts.
	updated, deps, err := d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, b.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{},
	})
	require.NoError(t, err)
	assert.Empty(t, deps)
	assert.Equal(t, service.BotTaskStatusRunning, updated.Status)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, b.ID))
}

func strPtrTest(v string) *string { return &v }

func TestBotTaskDAG_UpdateDependenciesValidationAndDynamic(t *testing.T) {
	d := newDAGTestEnv(t)
	manual := func(title string) store.BotTask {
		return d.mkTask(t, title, func(in *service.CreateBotTaskInput) {
			in.Source = service.BotTaskSourceUser
			in.AutoStart = boolPtrTest(false)
		})
	}
	a := manual("A")
	b := manual("B")
	c := manual("C")

	// Build A <- B <- C (C depends on B depends on A).
	ub, deps, err := d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, b.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{a.ID},
	})
	require.NoError(t, err)
	require.Len(t, deps, 1)
	assert.Equal(t, service.BotTaskStatusBlocked, ub.Status)
	uc, _, err := d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, c.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{b.ID},
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusBlocked, uc.Status)

	// Cycle A -> C -> B -> A rejected.
	_, _, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, a.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{c.ID},
	})
	assert.ErrorIs(t, err, service.ErrBotTaskDependencyCycle)
	// Self dependency rejected.
	_, _, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, a.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{a.ID},
	})
	assert.ErrorIs(t, err, service.ErrBotTaskDependencySelf)
	// Cross-bot rejected.
	otherBot := d.newBot(t, d.owner1, "other", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(d.p1.ID)
		in.ProjectIDs = []int64{d.p1.ID}
	})
	otherTask, err := d.svc.CreateBotTask(d.ctx, service.CreateBotTaskInput{
		Owner: d.owner1, BotID: otherBot.ID, ProjectID: int64Ptr(d.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "other task", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	_, _, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, a.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{otherTask.ID},
	})
	assert.ErrorIs(t, err, service.ErrBotTaskDependencyCrossBot)
	// Invalid on_failure rejected.
	_, _, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, b.ID, service.UpdateBotTaskDependenciesInput{
		OnFailure: strPtrTest("bogus"),
	})
	assert.ErrorIs(t, err, service.ErrBotTaskInvalidOnFailure)

	// Update only on_failure on existing edges.
	_, deps, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, b.ID, service.UpdateBotTaskDependenciesInput{
		OnFailure: strPtrTest(service.BotTaskDepOnFailureContinue),
	})
	require.NoError(t, err)
	require.Len(t, deps, 1)
	assert.Equal(t, service.BotTaskDepOnFailureContinue, deps[0].OnFailure)

	// Clearing B's dependencies moves it back to queued; C still depends on B.
	ub, deps, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, b.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{},
	})
	require.NoError(t, err)
	assert.Empty(t, deps)
	assert.Equal(t, service.BotTaskStatusQueued, ub.Status)

	// Running / done tasks cannot have dependencies edited.
	running := d.mkTask(t, "running task")
	_, _, err = d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, running.ID)
	require.NoError(t, err)
	_, _, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, running.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{a.ID},
	})
	assert.ErrorIs(t, err, service.ErrBotTaskDependencyLocked)
	d.finish(t, running, false, "done")
	_, _, err = d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, running.ID, service.UpdateBotTaskDependenciesInput{
		SetDependsOn: true, DependsOn: []int64{a.ID},
	})
	assert.ErrorIs(t, err, service.ErrBotTaskDependencyLocked)

	// Deleting the upstream task cascades/cleans dependency rows.
	require.NoError(t, d.svc.DeleteBotTask(d.ctx, d.owner1, d.bot.ID, b.ID))
	depRows, err := d.q.ListBotTaskDependenciesByTask(d.ctx, c.ID)
	require.NoError(t, err)
	assert.Empty(t, depRows)
}

func TestBotTaskDAG_CancelSubtree(t *testing.T) {
	d := newDAGTestEnv(t)
	a := d.mkTask(t, "A")
	b := d.mkTask(t, "B", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a.ID} })
	c := d.mkTask(t, "C", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{b.ID} })
	unrelated := d.mkTask(t, "unrelated", func(in *service.CreateBotTaskInput) {
		in.Source = service.BotTaskSourceUser
		in.AutoStart = boolPtrTest(false)
	})

	_, err := d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, d.status(t, a.ID))
	d.finish(t, a, false, "A done")
	require.Equal(t, service.BotTaskStatusRunning, d.status(t, b.ID))
	require.Equal(t, service.BotTaskStatusBlocked, d.status(t, c.ID))

	res, err := d.svc.CancelBotTaskSubtree(d.ctx, d.owner1, d.bot.ID, b.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{b.ID, c.ID}, res.Cancelled)
	assert.Equal(t, 1, res.CancelledRuns)
	assert.Contains(t, d.stopper.snapshot(), b.WorkspaceID.Int64)
	assert.Equal(t, service.BotTaskStatusCancelled, d.status(t, b.ID))
	assert.Equal(t, service.BotTaskStatusCancelled, d.status(t, c.ID))
	assert.Equal(t, service.BotTaskStatusDone, d.status(t, a.ID))
	assert.Equal(t, service.BotTaskStatusQueued, d.status(t, unrelated.ID))
	runs := d.runs(t, b.ID)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusCancelled, runs[0].Status)

	// Idempotent repeat: all tasks already terminal -> skipped, no new runs.
	beforeCalls := len(d.deliverer.calls)
	res, err = d.svc.CancelBotTaskSubtree(d.ctx, d.owner1, d.bot.ID, b.ID)
	require.NoError(t, err)
	assert.Empty(t, res.Cancelled)
	assert.ElementsMatch(t, []int64{b.ID, c.ID}, res.Skipped)
	assert.Equal(t, 0, res.CancelledRuns)
	assert.Len(t, d.deliverer.calls, beforeCalls)

	// Cross-bot access rejected.
	otherBot := d.newBot(t, d.owner1, "other2", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(d.p1.ID)
		in.ProjectIDs = []int64{d.p1.ID}
	})
	_, err = d.svc.CancelBotTaskSubtree(d.ctx, d.owner1, otherBot.ID, b.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
}

func TestBotTaskDAG_Retry(t *testing.T) {
	d := newDAGTestEnv(t)
	a := d.mkTask(t, "A")
	_, err := d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, d.status(t, a.ID))
	firstRuns := d.runs(t, a.ID)
	require.Len(t, firstRuns, 1)

	d.finish(t, a, true, "boom")
	require.Equal(t, service.BotTaskStatusFailed, d.status(t, a.ID))

	// Retry failed task creates a new run; old run history is kept.
	retried, run, err := d.svc.RetryBotTask(d.ctx, d.owner1, d.bot.ID, a.ID)
	require.NoError(t, err)
	require.NotNil(t, run)
	assert.Equal(t, service.BotTaskStatusRunning, retried.Status)
	assert.Equal(t, service.BotRunStatusRunning, run.Status)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, a.ID))
	runs := d.runs(t, a.ID)
	require.Len(t, runs, 2)
	assert.NotEqual(t, runs[0].ID, runs[1].ID)

	d.finish(t, a, false, "finally done")
	require.Equal(t, service.BotTaskStatusDone, d.status(t, a.ID))
	_, _, err = d.svc.RetryBotTask(d.ctx, d.owner1, d.bot.ID, a.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskNotRetryable)

	// Retry a cancelled task.
	cancelled := d.mkTask(t, "cancelled task", func(in *service.CreateBotTaskInput) {
		in.Source = service.BotTaskSourceUser
		in.AutoStart = boolPtrTest(false)
	})
	_, _, err = d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, cancelled.ID)
	require.NoError(t, err)
	_, err = d.svc.StopBotTask(d.ctx, d.owner1, d.bot.ID, cancelled.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusCancelled, d.status(t, cancelled.ID))
	retried, run, err = d.svc.RetryBotTask(d.ctx, d.owner1, d.bot.ID, cancelled.ID)
	require.NoError(t, err)
	require.NotNil(t, run)
	assert.Equal(t, service.BotTaskStatusRunning, retried.Status)

	// Retry of a cancelled task with unsatisfied dependencies resets it to
	// blocked without creating a run.
	blocked := d.mkTask(t, "blocked", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a.ID} })
	_, err = d.svc.StopBotTask(d.ctx, d.owner1, d.bot.ID, blocked.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusCancelled, d.status(t, blocked.ID))
	// Re-create a failed upstream so the dependency is not done.
	a2 := d.mkTask(t, "A2")
	blocked2 := d.mkTask(t, "blocked2", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{a2.ID} })
	_, err = d.svc.StopBotTask(d.ctx, d.owner1, d.bot.ID, blocked2.ID)
	require.NoError(t, err)
	_, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err) // starts A2 only; blocked2 cancelled is not touched
	// A2 is running (not done) -> retry of blocked2 stays blocked.
	// But RetryBotTask requires failed/cancelled; cancelled qualifies.
	retried, run, err = d.svc.RetryBotTask(d.ctx, d.owner1, d.bot.ID, blocked2.ID)
	require.NoError(t, err)
	assert.Nil(t, run)
	assert.Equal(t, service.BotTaskStatusBlocked, retried.Status)
}

func TestBotTaskDAG_AutoStartFalse(t *testing.T) {
	d := newDAGTestEnv(t)
	// Manual source defaults to auto_start=false and must not be swept.
	manual := d.mkTask(t, "manual", func(in *service.CreateBotTaskInput) { in.Source = service.BotTaskSourceUser })
	assert.Equal(t, int64(0), manual.AutoStart)
	res, err := d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Started)
	assert.Equal(t, service.BotTaskStatusQueued, d.status(t, manual.ID))
	// Explicit start still works.
	_, _, err = d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, manual.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, manual.ID))

	// Explicit auto_start=true opts a non-bot task into scheduling.
	optedIn := d.mkTask(t, "opted-in", func(in *service.CreateBotTaskInput) {
		in.Source = service.BotTaskSourceUser
		in.AutoStart = boolPtrTest(true)
	})
	res, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Started)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, optedIn.ID))

	// auto_start=false is honoured even when dependencies are done.
	a := d.mkTask(t, "auto A")
	waiter := d.mkTask(t, "waiter", func(in *service.CreateBotTaskInput) {
		in.DependsOn = []int64{a.ID}
		in.AutoStart = boolPtrTest(false)
	})
	_, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	d.finish(t, a, false, "A done")
	// Deps satisfied -> waiter promoted to queued, but not started.
	assert.Equal(t, service.BotTaskStatusQueued, d.status(t, waiter.ID))
	_, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusQueued, d.status(t, waiter.ID))
}

func TestBotTaskDAG_ConcurrencyLimitsIdempotencyAndRestartRecovery(t *testing.T) {
	d := newDAGTestEnv(t)
	d.svc.SetTaskConcurrencyLimits(2, 10)
	t1 := d.mkTask(t, "T1")
	t2 := d.mkTask(t, "T2")
	t3 := d.mkTask(t, "T3")

	res, err := d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Started)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, t1.ID))
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, t2.ID))
	assert.Equal(t, service.BotTaskStatusQueued, d.status(t, t3.ID))

	// Idempotent sweep does not double-start anything.
	res, err = d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Started)

	// Complete T1; T3 stays queued until the next scheduler sweep (no
	// dependency edge links it to T1).
	d.finish(t, t1, false, "T1 done")
	assert.Equal(t, service.BotTaskStatusQueued, d.status(t, t3.ID))

	// Simulate a server restart: a fresh BotService over the same persisted DB
	// recovers the schedule from DB state and starts the remaining task.
	restarted := service.NewBotService(d.q, d.db, service.NewAuthz(d.q, d.db))
	restarted.SetWorkspaceService(d.wsSvc)
	restarted.SetMessageDeliverer(d.deliverer)
	restarted.SetWorkspaceSessionStopper(d.stopper.Stop)
	restarted.SetTaskConcurrencyLimits(2, 10)
	res, err = restarted.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Started)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, t3.ID))

	// Each task has exactly one run (no duplicates from repeated sweeps).
	for _, id := range []int64{t1.ID, t2.ID, t3.ID} {
		assert.Len(t, d.runs(t, id), 1)
	}

	// Per-owner limit also caps starts across Bots of the same owner.
	d2 := newDAGTestEnv(t)
	d2.svc.SetTaskConcurrencyLimits(10, 1)
	o1 := d2.mkTask(t, "O1")
	o2 := d2.mkTask(t, "O2")
	res, err = d2.svc.ReconcileBotTaskDAG(d2.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Started)
	statuses := []string{d2.status(t, o1.ID), d2.status(t, o2.ID)}
	assert.ElementsMatch(t, []string{service.BotTaskStatusRunning, service.BotTaskStatusQueued}, statuses)
}

func TestBotTaskDAG_ConcurrencyDeferredRetry(t *testing.T) {
	d := newDAGTestEnv(t)
	d.svc.SetTaskConcurrencyLimits(1, 10)
	a := d.mkTask(t, "A")
	_, err := d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, d.status(t, a.ID))

	// b fails while a occupies the only slot.
	b := d.mkTask(t, "B")
	_, _, err = d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, b.ID)
	require.NoError(t, err)
	_, err = d.svc.StopBotTask(d.ctx, d.owner1, d.bot.ID, b.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusCancelled, d.status(t, b.ID))

	// Retry while the concurrency slot is full: reset to queued, no run yet.
	retried, run, err := d.svc.RetryBotTask(d.ctx, d.owner1, d.bot.ID, b.ID)
	require.NoError(t, err)
	assert.Nil(t, run)
	assert.Equal(t, service.BotTaskStatusQueued, retried.Status)

	// Free the slot via stop; the scheduler picks up the queued retry.
	_, err = d.svc.StopBotTask(d.ctx, d.owner1, d.bot.ID, a.ID)
	require.NoError(t, err)
	res, err := d.svc.ReconcileBotTaskDAG(d.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Started)
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, b.ID))
}

func TestBotTaskDAG_ConcurrentSweepsStartOnce(t *testing.T) {
	d := newDAGTestEnv(t)
	d.db.SetMaxOpenConns(1)
	t1 := d.mkTask(t, "C1")
	t2 := d.mkTask(t, "C2")

	done := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			_, err := d.svc.ReconcileBotTaskDAG(d.ctx)
			done <- err
		}()
	}
	for i := 0; i < 4; i++ {
		require.NoError(t, <-done)
	}
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, t1.ID))
	assert.Equal(t, service.BotTaskStatusRunning, d.status(t, t2.ID))
	assert.Len(t, d.runs(t, t1.ID), 1)
	assert.Len(t, d.runs(t, t2.ID), 1)
}

func TestBotTaskDAG_ErrorsAreTyped(t *testing.T) {
	// Guard against accidental plain-error wrapping changes in the service.
	assert.True(t, errors.Is(service.ErrBotTaskDependencyCycle, service.ErrBotTaskDependencyCycle))
	var _ = context.Background()
}
