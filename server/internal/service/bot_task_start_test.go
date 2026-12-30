package service_test

import (
	"context"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingDeliverer struct {
	calls []deliverCall
	err   error
}

type deliverCall struct {
	workspaceID int64
	workDir     string
	content     string
}

func (r *recordingDeliverer) Deliver(_ context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	r.calls = append(r.calls, deliverCall{workspaceID: workspaceID, workDir: workDir, content: content})
	return false, 0, r.err
}

func TestBotService_StartBotTaskLaunchesAgentAndTracksRun(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)

	bot := e.newBot(t, e.owner1, "starter-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"cli_type":"claude"}`
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "实现功能 A",
		Metadata: `{"description":"先读 README","instructions":"只读检查并总结"}`,
	})
	require.NoError(t, err)
	require.True(t, task.ID != 0)

	startedTask, run, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, startedTask.Status)
	assert.Equal(t, service.BotRunStatusRunning, run.Status)
	assert.True(t, run.StartedAt.Valid)
	require.Len(t, deliverer.calls, 1)
	assert.Equal(t, task.ID, deliverer.calls[0].workspaceID)
	assert.Contains(t, deliverer.calls[0].content, "实现功能 A")
	assert.Contains(t, deliverer.calls[0].content, "只读检查并总结")
	assert.True(t, strings.Contains(deliverer.calls[0].content, "任务 #"))

	stored, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, stored.Status)
	runs, err := e.q.ListSessionRunsBySession(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, run.ID, runs[0].ID)

	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskAlreadyRunning)

	term, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "手动终端任务", Sandbox: true,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, term.ID)
	assert.ErrorIs(t, err, service.ErrBotTerminalAgentDisabled)
}

func TestBotService_StartBotTaskMarksFailedWhenDeliveryFails(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{err: assert.AnError}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "fail-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "会失败的任务",
	})
	require.NoError(t, err)

	started, run, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.Error(t, err)
	assert.Equal(t, service.BotTaskStatusFailed, started.Status)
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusFailed, runs[0].Status)
	assert.Equal(t, run.ID, runs[0].ID)
}
