package service_test

import (
	"database/sql"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotTaskManager_AutoStartQueuedBotTaskAndBackflowOutcome(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "auto-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "自动启动的任务",
		Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusQueued, task.Status)
	require.True(t, task.WorkspaceID.Valid)

	started, err := e.svc.AutoStartQueuedAgentTasks(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, started)
	require.Len(t, deliverer.calls, 1)
	running, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, running.Status)

	// Second sweep is a no-op (task no longer queued).
	started, err = e.svc.AutoStartQueuedAgentTasks(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, started)

	// Agent completion finishes the task + active run and records usage.
	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: task.WorkspaceID.Int64,
		Content: "任务完成，结果如下", CostUsd: 0.25, InputTokens: 100, OutputTokens: 50,
	})
	done, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusDone, done.Status)
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusDone, runs[0].Status)
	assert.Equal(t, "任务完成，结果如下", runs[0].OutputSummary)
	assert.InDelta(t, 0.25, runs[0].CostUsd, 0.0001)
	assert.Equal(t, int64(100), runs[0].InputTokens)
	assert.Equal(t, int64(50), runs[0].OutputTokens)
}

func TestBotTaskManager_FailedOutcomeAndManualTaskNotAutoStarted(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "manual-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	manual, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "手动任务", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	started, err := e.svc.AutoStartQueuedAgentTasks(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, started, "manual UI tasks must stay manual")
	assert.Empty(t, deliverer.calls)

	// Failed outcome marks task + run failed with the error message.
	_, run, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, manual.ID)
	require.NoError(t, err)
	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentFailed, WorkspaceId: manual.WorkspaceID.Int64, Content: "boom",
	})
	failed, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, manual.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusFailed, failed.Status)
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &manual.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusFailed, runs[0].Status)
	assert.Equal(t, "boom", runs[0].Error)
	assert.Equal(t, run.ID, runs[0].ID)
}

func TestBotService_DeleteBotCleansUpTaskWorkspacesAndTasks(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "cleanup-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})

	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "任务1",
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	mainWSID := bot.MainWorkspaceID.Int64

	// Deleting the Bot removes its task rows, task workspaces and main workspace.
	require.NoError(t, e.svc.DeleteBot(e.ctx, e.owner1, bot.ID))
	_, err = e.q.GetWorkspace(e.ctx, task.WorkspaceID.Int64)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = e.q.GetWorkspace(e.ctx, mainWSID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = e.q.GetBotTask(e.ctx, task.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}
