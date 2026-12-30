package service_test

import (
	"testing"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIMDispatcher_SystemTurnIgnoredOnMainConversation(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "sys-main-bot")
	ch := e.channel(t, e.owner1, "sys-main-ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_sys_main",
		Purpose: service.BotChatBindingPurposeMain,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_sys_main", ActorExtID: "u_a", ActorName: "A",
		MessageExtID: "om_sys_main", EventID: "evt-sys-main", Kind: "message",
		Text: "这个是1月4号下午3点沟通Upms升级案",
	})
	require.Len(t, e.deliverer.snapshot(), 1)

	d := e.newDispatcher(t, e.adapter)

	// System-synthesized turns must neither emit an IM message nor consume the
	// pending user origin.
	e.bus.Publish(event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: bot.MainWorkspaceID.Int64,
		Content: "上下文已同步，当前无新的 IM 请求，等待你的下一步指示。", Ts: 1001, SystemTurn: true,
	})
	e.bus.Publish(event.OutputEvent{
		Type: event.EventAgentFailed, WorkspaceId: bot.MainWorkspaceID.Int64,
		Content: "synthetic failure", Ts: 1002, SystemTurn: true,
	})
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes, "system turn must not broadcast")
	assert.Empty(t, replies, "system turn must not reply to IM")

	// The real user turn still routes FIFO to the original IM message.
	e.bus.Publish(event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: bot.MainWorkspaceID.Int64,
		Content: "收到，我会安排1月4日下午3点的UPMS升级沟通。", Ts: 1003,
	})
	waitTransferOutboundText(t, e.adapter, "收到，我会安排1月4日下午3点的UPMS升级沟通。")
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	require.Len(t, replies, 1)
	assert.Equal(t, "om_sys_main", replies[0].messageExtID)
	assert.NotContains(t, replies[0].text, "上下文已同步")
	d.Stop()
}

func TestIMDispatcher_SystemTurnIgnoredOnTaskWorkspace(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "sys-task-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "sys-task-ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_sys_task",
		Purpose: service.BotChatBindingPurposeTask,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_sys_task", ActorExtID: "u1",
		MessageExtID: "om_sys_task", EventID: "evt-sys-task", Kind: "message",
		Text: "修复登录页",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]
	require.Equal(t, service.BotTaskStatusRunning, task.Status)

	d := e.newDispatcher(t, e.adapter)

	e.bus.Publish(event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: task.WorkspaceID.Int64,
		Content: "上下文已同步，当前无新的 IM 请求，等待你的下一步指示。", Ts: 2001, SystemTurn: true,
	})
	e.bus.Publish(event.OutputEvent{
		Type: event.EventAgentFailed, WorkspaceId: task.WorkspaceID.Int64,
		Content: "synthetic failure", Ts: 2002, SystemTurn: true,
	})
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes, "system turn must not push task result")
	assert.Empty(t, replies, "system turn must not reply to task origin")

	unchanged, err := e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, unchanged.Status)
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusRunning, runs[0].Status)
	assert.Empty(t, runs[0].OutputSummary)

	// The real turn completes the task and delivers its result.
	e.bus.Publish(event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: task.WorkspaceID.Int64,
		Content: "修复完成", Ts: 2003,
	})
	waitTransferPush(t, e.adapter, 1, "修复完成")
	done, err := e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusDone, done.Status)
	d.Stop()
}

func TestBotTaskManager_IgnoresSystemTurnOutcomes(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "sys-outcome-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "系统 turn 不应完成任务",
		Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	started, err := e.svc.AutoStartQueuedAgentTasks(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, started)

	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: task.WorkspaceID.Int64,
		Content: "上下文已同步，当前无新的 IM 请求，等待你的下一步指示。", SystemTurn: true,
	})
	still, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, still.Status)
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusRunning, runs[0].Status)
	assert.Empty(t, runs[0].OutputSummary)

	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentFailed, WorkspaceId: task.WorkspaceID.Int64,
		Content: "synthetic failure", SystemTurn: true,
	})
	still, err = e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, still.Status)

	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: task.WorkspaceID.Int64,
		Content: "任务真正完成", CostUsd: 0.1,
	})
	done, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusDone, done.Status)
	runs, err = e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusDone, runs[0].Status)
	assert.Equal(t, "任务真正完成", runs[0].OutputSummary)
}
