package service_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingSessionStopper struct {
	mu      sync.Mutex
	stopped []int64
	err     error
}

func (r *recordingSessionStopper) Stop(_ context.Context, workspaceID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = append(r.stopped, workspaceID)
	return r.err
}

func (r *recordingSessionStopper) snapshot() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.stopped...)
}

func newStopTestBot(t *testing.T, e *botTestEnv, name string) store.Bot {
	t.Helper()
	return e.newBot(t, e.owner1, name, func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
}

func TestBotService_StopBotTask_QueuedIsCancelledAndNotAutoStarted(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	stopper := &recordingSessionStopper{}
	e.svc.SetWorkspaceSessionStopper(stopper.Stop)
	bot := newStopTestBot(t, e, "queued-stop-bot")

	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "排队中的任务",
		Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusQueued, task.Status)

	res, err := e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.True(t, res.Stopped)
	assert.Equal(t, 0, res.CancelledRuns)
	assert.Equal(t, service.BotTaskStatusCancelled, res.Task.Status)
	assert.Empty(t, stopper.snapshot(), "queued task has no live session to stop")

	// The auto-start sweep must not pick up a cancelled task.
	started, err := e.svc.AutoStartQueuedAgentTasks(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, started)
	assert.Empty(t, deliverer.calls)

	// Idempotent repeat: already cancelled, no further changes.
	res, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.False(t, res.Stopped)
	assert.Equal(t, 0, res.CancelledRuns)
	assert.Equal(t, service.BotTaskStatusCancelled, res.Task.Status)

	// Status filter understands the new value.
	listed, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{Status: service.BotTaskStatusCancelled})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, task.ID, listed[0].ID)
}

func TestBotService_StopBotTask_RunningAndWaitingHumanCancelRun(t *testing.T) {
	for _, initial := range []string{service.BotTaskStatusRunning, service.BotTaskStatusWaitingHuman} {
		t.Run(initial, func(t *testing.T) {
			e := newBotTestEnv(t)
			deliverer := &recordingDeliverer{}
			e.svc.SetMessageDeliverer(deliverer)
			stopper := &recordingSessionStopper{}
			e.svc.SetWorkspaceSessionStopper(stopper.Stop)
			bot := newStopTestBot(t, e, "stop-"+initial)

			task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
				Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
				TaskType: service.BotTaskTypeAgent, Title: "运行中的任务",
				Source: service.BotTaskSourceBot,
			})
			require.NoError(t, err)
			require.True(t, task.WorkspaceID.Valid)
			startedTask, run, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
			require.NoError(t, err)
			require.Equal(t, service.BotTaskStatusRunning, startedTask.Status)
			if initial == service.BotTaskStatusWaitingHuman {
				status := service.BotTaskStatusWaitingHuman
				_, err = e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, task.ID, service.UpdateBotTaskInput{Status: &status})
				require.NoError(t, err)
			}

			res, err := e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task.ID)
			require.NoError(t, err)
			assert.True(t, res.Stopped)
			assert.Equal(t, 1, res.CancelledRuns)
			assert.Equal(t, service.BotTaskStatusCancelled, res.Task.Status)
			assert.Equal(t, []int64{task.WorkspaceID.Int64}, stopper.snapshot())

			runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
			require.NoError(t, err)
			require.Len(t, runs, 1)
			assert.Equal(t, run.ID, runs[0].ID)
			assert.Equal(t, service.BotRunStatusCancelled, runs[0].Status)
			assert.Contains(t, runs[0].Error, "stopped")
			assert.True(t, runs[0].FinishedAt.Valid)

			// Late agent_done / agent_failed from the cancelled session must not
			// overwrite the stopped task or the cancelled run.
			e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
				Type: event.EventAgentDone, WorkspaceId: task.WorkspaceID.Int64,
				Content: "late done", CostUsd: 1.5, InputTokens: 99, OutputTokens: 42,
			})
			e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
				Type: event.EventAgentFailed, WorkspaceId: task.WorkspaceID.Int64,
				Content: "late failed",
			})
			got, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
			require.NoError(t, err)
			assert.Equal(t, service.BotTaskStatusCancelled, got.Status)
			runs, err = e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
			require.NoError(t, err)
			require.Len(t, runs, 1)
			assert.Equal(t, service.BotRunStatusCancelled, runs[0].Status)
			assert.NotContains(t, runs[0].OutputSummary, "late")
			assert.InDelta(t, 0.0, runs[0].CostUsd, 0.0001)
		})
	}
}

func TestBotService_StopBotTask_IsolatesTasksAndRejectsUnauthorized(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	stopper := &recordingSessionStopper{}
	e.svc.SetWorkspaceSessionStopper(stopper.Stop)
	bot := newStopTestBot(t, e, "iso-bot")
	bot2 := newStopTestBot(t, e, "other-bot")
	botOtherOwner := e.newBot(t, e.owner2, "foreign-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.other.ID)
		in.ProjectIDs = []int64{e.other.ID}
	})

	mkTask := func(title string) store.BotTask {
		t.Helper()
		task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
			Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
			TaskType: service.BotTaskTypeAgent, Title: title, Source: service.BotTaskSourceBot,
		})
		require.NoError(t, err)
		return task
	}

	task1 := mkTask("task-1")
	task2 := mkTask("task-2")
	_, _, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task1.ID)
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task2.ID)
	require.NoError(t, err)

	// Stopping task1 must not touch task2's session.
	res, err := e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task1.ID)
	require.NoError(t, err)
	assert.True(t, res.Stopped)
	assert.Equal(t, []int64{task1.WorkspaceID.Int64}, stopper.snapshot())
	task2Reloaded, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task2.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, task2Reloaded.Status)
	runs2, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task2.ID})
	require.NoError(t, err)
	require.Len(t, runs2, 1)
	assert.Equal(t, service.BotRunStatusRunning, runs2[0].Status)

	// Completed / archived / failed tasks are idempotent no-ops.
	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: task2.WorkspaceID.Int64, Content: "done",
	})
	res, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task2.ID)
	require.NoError(t, err)
	assert.False(t, res.Stopped)
	assert.Equal(t, service.BotTaskStatusDone, res.Task.Status)
	archived := service.BotTaskStatusArchived
	_, err = e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, task2.ID, service.UpdateBotTaskInput{Status: &archived})
	require.NoError(t, err)
	res, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task2.ID)
	require.NoError(t, err)
	assert.False(t, res.Stopped)
	assert.Equal(t, service.BotTaskStatusArchived, res.Task.Status)
	assert.Len(t, stopper.snapshot(), 1, "terminal tasks must not stop sessions")

	// Cross-bot / cross-owner access is denied.
	_, err = e.svc.StopBotTask(e.ctx, e.owner1, bot2.ID, task1.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
	_, err = e.svc.StopBotTask(e.ctx, e.owner2, bot.ID, task1.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.StopBotTask(e.ctx, e.owner2, botOtherOwner.ID, task1.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
	_, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, 999999)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)

	// A task bound to the Bot main conversation must never be stopped/deleted.
	task3 := mkTask("task-3")
	_, err = e.db.Exec(`UPDATE bot_tasks SET workspace_id = ? WHERE id = ?`, bot.MainWorkspaceID.Int64, task3.ID)
	require.NoError(t, err)
	_, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task3.ID)
	assert.ErrorIs(t, err, service.ErrBotMainWorkspaceUsed)
	assert.ErrorIs(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task3.ID), service.ErrBotMainWorkspaceUsed)
}

func TestBotService_DeleteBotTask_StopsRunningAndCleansTaskWorkspace(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	stopper := &recordingSessionStopper{}
	e.svc.SetWorkspaceSessionStopper(stopper.Stop)
	bot := newStopTestBot(t, e, "delete-bot")
	bot2 := newStopTestBot(t, e, "delete-other-bot")

	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "待删除运行任务",
		Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	wsID := task.WorkspaceID.Int64
	ws, err := e.q.GetWorkspace(e.ctx, wsID)
	require.NoError(t, err)
	_, run, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)

	// Cross-bot / cross-owner delete denied without side effects.
	assert.ErrorIs(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot2.ID, task.ID), service.ErrBotTaskNotFound)
	assert.ErrorIs(t, e.svc.DeleteBotTask(e.ctx, e.owner2, bot.ID, task.ID), service.ErrBotNotFound)

	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID))
	assert.Equal(t, []int64{wsID}, stopper.snapshot(), "running task session must be stopped before delete")

	// Task row is gone.
	_, err = e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
	_, err = e.q.GetBotTask(e.ctx, task.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// Run history is retained, cancelled, with task_id SET NULL.
	var taskID sql.NullInt64
	var status, errText string
	require.NoError(t, e.db.QueryRow(`SELECT task_id, status, error FROM bot_runs WHERE id = ?`, run.ID).Scan(&taskID, &status, &errText))
	assert.False(t, taskID.Valid, "bot_runs.task_id must be SET NULL on task delete")
	assert.Equal(t, service.BotRunStatusCancelled, status)
	assert.Contains(t, errText, "stopped")

	// Task-exclusive workspace record + directory are cleaned up to free disk.
	_, err = e.q.GetWorkspace(e.ctx, wsID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.NoDirExists(t, ws.Path)

	// Audit records the workspace cleanup outcome.
	var auditDetails string
	require.NoError(t, e.db.QueryRow(`SELECT details FROM bot_audit_events
		WHERE bot_id = ? AND event_type = ? ORDER BY id DESC LIMIT 1`,
		bot.ID, service.BotAuditEventTaskDelete).Scan(&auditDetails))
	assert.Contains(t, auditDetails, `"workspace_cleanup":"deleted"`)

	// Late agent events after delete must be ignored (no error, no row recreated).
	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: wsID, Content: "late done",
	})
	_, err = e.q.GetBotTaskByWorkspace(e.ctx, sql.NullInt64{Int64: wsID, Valid: true})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	var runCount int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM bot_runs WHERE bot_id = ?`, bot.ID).Scan(&runCount))
	assert.Equal(t, 1, runCount)
	require.NoError(t, e.db.QueryRow(`SELECT status FROM bot_runs WHERE id = ?`, run.ID).Scan(&status))
	assert.Equal(t, service.BotRunStatusCancelled, status)

	// Deleting an already-deleted task is not found (idempotent surface).
	assert.ErrorIs(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID), service.ErrBotTaskNotFound)

	// Completed task delete does not stop a session; history kept with task_id
	// NULL and the task workspace is cleaned up.
	doneTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "已完成任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	doneWS, err := e.q.GetWorkspace(e.ctx, doneTask.WorkspaceID.Int64)
	require.NoError(t, err)
	_, doneRun, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, doneTask.ID)
	require.NoError(t, err)
	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: doneTask.WorkspaceID.Int64, Content: "finished",
	})
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, doneTask.ID))
	assert.Len(t, stopper.snapshot(), 1, "completed task delete must not stop session")
	require.NoError(t, e.db.QueryRow(`SELECT task_id, status FROM bot_runs WHERE id = ?`, doneRun.ID).Scan(&taskID, &status))
	assert.False(t, taskID.Valid)
	assert.Equal(t, service.BotRunStatusDone, status)
	_, err = e.q.GetWorkspace(e.ctx, doneWS.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.NoDirExists(t, doneWS.Path)

	// A queued task delete does not emit a stop transition and frees its workspace.
	queuedTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "排队任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	queuedWS, err := e.q.GetWorkspace(e.ctx, queuedTask.WorkspaceID.Int64)
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, queuedTask.ID))
	_, err = e.q.GetBotTask(e.ctx, queuedTask.ID)
	assert.True(t, errors.Is(err, sql.ErrNoRows))
	_, err = e.q.GetWorkspace(e.ctx, queuedWS.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.NoDirExists(t, queuedWS.Path)

	// Bot main workspace remains untouched.
	mainWS, err := e.q.GetWorkspace(e.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	assert.DirExists(t, mainWS.Path)
}
