package service_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func msgItoa(v int64) string {
	return fmt.Sprintf("%d", v)
}

func messageKinds(msgs []store.BotTaskMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Kind)
	}
	return out
}

func countMessagesOfKind(msgs []store.BotTaskMessage, kind string) int {
	n := 0
	for _, m := range msgs {
		if m.Kind == kind {
			n++
		}
	}
	return n
}

func TestBotTaskContract_CreateAndPromptRender(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "contract-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})

	parent, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "父任务",
	})
	require.NoError(t, err)

	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "带契约的任务",
		Goal:         "重构任务消息通道",
		ContextRefs:  json.RawMessage(`["msg:12",{"type":"issue","id":5}]`),
		Constraints:  service.BotTaskStringList{"不得破坏现有 IM 回传", "只改 server"},
		Acceptance:   service.BotTaskStringList{"双库迁移通过", "测试全绿"},
		Artifacts:    service.BotTaskStringList{"验收报告"},
		ParentTaskID: &parent.ID,
	})
	require.NoError(t, err)
	assert.Contains(t, task.Metadata, `"task_contract"`)
	contract := service.TaskContractFromMetadata(task.Metadata)
	require.NotNil(t, contract)
	assert.Equal(t, "重构任务消息通道", contract.Goal)
	require.NotNil(t, contract.ParentTaskID)
	assert.Equal(t, parent.ID, *contract.ParentTaskID)
	assert.Equal(t, []string{"不得破坏现有 IM 回传", "只改 server"}, contract.Constraints)

	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Len(t, deliverer.calls, 1)
	prompt := deliverer.calls[0].content
	assert.Contains(t, prompt, "任务契约")
	assert.Contains(t, prompt, "重构任务消息通道")
	assert.Contains(t, prompt, "msg:12")
	assert.Contains(t, prompt, "不得破坏现有 IM 回传")
	assert.Contains(t, prompt, "双库迁移通过")
	assert.Contains(t, prompt, "验收报告")
	assert.Contains(t, prompt, "父任务：#"+msgItoa(parent.ID))

	// Missing contract keeps the prompt unchanged (no contract section).
	plain, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "无契约任务",
		Metadata: `{"description":"简单描述"}`,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, plain.ID)
	require.NoError(t, err)
	require.Len(t, deliverer.calls, 2)
	assert.NotContains(t, deliverer.calls[1].content, "任务契约")
	assert.Contains(t, deliverer.calls[1].content, "简单描述")

	// Invalid parent task (not owned / missing) is rejected.
	badParent := int64(99999)
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "坏父任务", ParentTaskID: &badParent,
	})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageInvalidParent)
}

func TestBotTaskMessages_MainToTaskInstructionAndRejectClosed(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "msg-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "可交互任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Len(t, deliverer.calls, 1)

	msg, err := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindInstruction, Text: "追加要求：只改 A 模块",
		IdempotencyKey: "instr-1",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskMessageKindInstruction, msg.Kind)
	assert.Equal(t, service.BotTaskMessageSenderMain, msg.SenderRole)
	assert.True(t, msg.DeliveredAt.Valid)
	require.Len(t, deliverer.calls, 2)
	assert.Equal(t, task.WorkspaceID.Int64, deliverer.calls[1].workspaceID)
	assert.Contains(t, deliverer.calls[1].content, "只改 A 模块")

	// Same idempotency key is a no-op (no duplicate row, no second delivery).
	dup, err := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindInstruction, Text: "追加要求：只改 A 模块",
		IdempotencyKey: "instr-1",
	})
	require.NoError(t, err)
	assert.Equal(t, msg.ID, dup.ID)
	assert.Len(t, deliverer.calls, 2)

	answer, err := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindAnswer, Text: "使用方案 B",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskMessageKindAnswer, answer.Kind)
	require.Len(t, deliverer.calls, 3)
	assert.Contains(t, deliverer.calls[2].content, "使用方案 B")

	// Validation errors.
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{Text: "   "})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageEmpty)
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{Text: strings.Repeat("x", 9000)})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageTooLong)
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{Kind: "progress", Text: "x"})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageInvalidKind)

	// Closed tasks reject instructions.
	_, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{Text: "太晚了"})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageTaskClosed)

	// done/failed/archived are also closed.
	for _, st := range []string{service.BotTaskStatusDone, service.BotTaskStatusFailed, service.BotTaskStatusArchived} {
		_, uerr := e.q.UpdateBotTaskStatus(e.ctx, store.UpdateBotTaskStatusParams{Status: st, ID: task.ID})
		require.NoError(t, uerr)
		_, serr := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{Text: "closed"})
		assert.ErrorIs(t, serr, service.ErrBotTaskMessageTaskClosed, "status %s must reject", st)
	}
}

func TestBotTaskMessages_QueuedInstructionStartsTaskOnce(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "queued-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "排队任务",
		Metadata: `{"instructions":"先看 README"}`,
		Source:   service.BotTaskSourceBot,
		Goal:     "补充测试",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusQueued, task.Status)

	msg, err := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Text: "先别改代码，只输出计划", IdempotencyKey: "queued-instr",
	})
	require.NoError(t, err)
	require.NotNil(t, msg)
	require.Len(t, deliverer.calls, 1)
	assert.Equal(t, task.WorkspaceID.Int64, deliverer.calls[0].workspaceID)
	assert.Contains(t, deliverer.calls[0].content, "排队任务")
	assert.Contains(t, deliverer.calls[0].content, "补充测试")
	assert.Contains(t, deliverer.calls[0].content, "先别改代码，只输出计划")

	running, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, running.Status)
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusRunning, runs[0].Status)

	// The task manager must not auto-start it again.
	started, err := e.svc.AutoStartQueuedAgentTasks(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, started)
	assert.Len(t, deliverer.calls, 1)

	// Idempotent replay does not re-deliver.
	dup, err := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Text: "先别改代码，只输出计划", IdempotencyKey: "queued-instr",
	})
	require.NoError(t, err)
	assert.Equal(t, msg.ID, dup.ID)
	assert.Len(t, deliverer.calls, 1)
}

func TestBotTaskMessages_TaskToMainProgressQuestionAnswerLoop(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "loop-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "双向任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.True(t, bot.MainWorkspaceID.Valid)
	mainWS := bot.MainWorkspaceID.Int64
	taskWS := task.WorkspaceID.Int64
	require.Len(t, deliverer.calls, 1)

	progress, err := e.svc.PostTaskProgress(e.ctx, taskWS, service.BotTaskProgressInput{
		Text: "已完成一半", Payload: json.RawMessage(`{"step":1}`), IdempotencyKey: "p-1",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskMessageKindProgress, progress.Kind)
	assert.Equal(t, service.BotTaskMessageSenderTask, progress.SenderRole)
	assert.Equal(t, `{"step":1}`, progress.Payload)
	assert.True(t, progress.DeliveredAt.Valid)
	require.Len(t, deliverer.calls, 2)
	assert.Equal(t, mainWS, deliverer.calls[1].workspaceID)
	assert.Contains(t, deliverer.calls[1].content, "已完成一半")

	// Idempotent replay does not re-deliver.
	dup, err := e.svc.PostTaskProgress(e.ctx, taskWS, service.BotTaskProgressInput{
		Text: "已完成一半", IdempotencyKey: "p-1",
	})
	require.NoError(t, err)
	assert.Equal(t, progress.ID, dup.ID)
	assert.Len(t, deliverer.calls, 2)

	running, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, running.Status)

	question, err := e.svc.AskMainFromTask(e.ctx, taskWS, service.BotTaskQuestionInput{
		Question: "要删除旧数据吗？", Options: []string{"是", "否"},
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskMessageKindQuestion, question.Kind)
	assert.Contains(t, question.Payload, `"options":["是","否"]`)
	require.Len(t, deliverer.calls, 3)
	assert.Equal(t, mainWS, deliverer.calls[2].workspaceID)
	assert.Contains(t, deliverer.calls[2].content, "要删除旧数据吗")
	assert.Contains(t, deliverer.calls[2].content, "要删除旧数据吗")

	waiting, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusWaitingHuman, waiting.Status)
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusWaitingHuman, runs[0].Status)

	// Main answers: delivered back to task workspace, task + run resume running.
	answer, err := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindAnswer, Text: "不要删除",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskMessageKindAnswer, answer.Kind)
	require.Len(t, deliverer.calls, 4)
	assert.Equal(t, taskWS, deliverer.calls[3].workspaceID)
	assert.Contains(t, deliverer.calls[3].content, "不要删除")
	resumed, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, resumed.Status)
	runs, err = e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	assert.Equal(t, service.BotRunStatusRunning, runs[0].Status)

	msgs, err := e.svc.ListTaskMessages(e.ctx, e.owner1, bot.ID, task.ID, 0)
	require.NoError(t, err)
	kinds := messageKinds(msgs)
	assert.Contains(t, kinds, service.BotTaskMessageKindProgress)
	assert.Contains(t, kinds, service.BotTaskMessageKindQuestion)
	assert.Contains(t, kinds, service.BotTaskMessageKindAnswer)
	assert.Equal(t, []string{
		service.BotTaskMessageKindProgress,
		service.BotTaskMessageKindQuestion,
		service.BotTaskMessageKindAnswer,
	}, []string{
		msgs[findKindIndex(msgs, service.BotTaskMessageKindProgress)].Kind,
		msgs[findKindIndex(msgs, service.BotTaskMessageKindQuestion)].Kind,
		msgs[findKindIndex(msgs, service.BotTaskMessageKindAnswer)].Kind,
	})
	// since_id filter.
	since, err := e.svc.ListTaskMessages(e.ctx, e.owner1, bot.ID, task.ID, question.ID)
	require.NoError(t, err)
	require.NotEmpty(t, since)
	for _, m := range since {
		assert.Greater(t, m.ID, question.ID)
		if m.Kind == service.BotTaskMessageKindAnswer {
			assert.Equal(t, answer.ID, m.ID)
		}
	}
	assert.Equal(t, 0, countMessagesOfKind(since, service.BotTaskMessageKindProgress))
	assert.Equal(t, 0, countMessagesOfKind(since, service.BotTaskMessageKindQuestion))

	// Closed task rejects task-side progress/question.
	_, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	_, err = e.svc.PostTaskProgress(e.ctx, taskWS, service.BotTaskProgressInput{Text: "late"})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageTaskClosed)
	_, err = e.svc.AskMainFromTask(e.ctx, taskWS, service.BotTaskQuestionInput{Question: "late?"})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageTaskClosed)
}

func findKindIndex(msgs []store.BotTaskMessage, kind string) int {
	for i, m := range msgs {
		if m.Kind == kind {
			return i
		}
	}
	return 0
}

func TestBotTaskMessages_RateLimitAndValidation(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "rate-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "限频任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)

	for i := 0; i < 30; i++ {
		_, serr := e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
			Text: "msg " + msgItoa(int64(i)),
		})
		require.NoError(t, serr, "message %d should pass", i)
	}
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{Text: "one too many"})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageRateLimited)

	// Task-side rate limit uses its own bucket.
	for i := 0; i < 30; i++ {
		_, perr := e.svc.PostTaskProgress(e.ctx, task.WorkspaceID.Int64, service.BotTaskProgressInput{
			Text: "progress " + msgItoa(int64(i)),
		})
		require.NoError(t, perr, "progress %d should pass", i)
	}
	_, err = e.svc.PostTaskProgress(e.ctx, task.WorkspaceID.Int64, service.BotTaskProgressInput{Text: "too many"})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageRateLimited)

	// Payload must be JSON.
	_, err = e.svc.PostTaskProgress(e.ctx, task.WorkspaceID.Int64, service.BotTaskProgressInput{
		Text: "bad payload", Payload: json.RawMessage(`{not-json`),
	})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageInvalidPayload)
}

func TestBotTaskMessages_IsolationAndWorkspaceAuth(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	botA := e.newBot(t, e.owner1, "iso-a", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	botB := e.newBot(t, e.owner1, "iso-b", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	taskA, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: botA.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "A 的任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, botA.ID, taskA.ID)
	require.NoError(t, err)

	// Cross-owner / cross-bot access is rejected.
	_, err = e.svc.ListTaskMessages(e.ctx, e.owner2, botA.ID, taskA.ID, 0)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.ListTaskMessages(e.ctx, e.owner1, botB.ID, taskA.ID, 0)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner2, botA.ID, taskA.ID, service.BotTaskMainMessageInput{Text: "越权"})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, botB.ID, taskA.ID, service.BotTaskMainMessageInput{Text: "越权"})
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)

	// Main workspace cannot call task-side tools.
	mainWS := botA.MainWorkspaceID.Int64
	owner, _, _, ws, isMain, err := e.svc.ResolveTaskForWorkspace(e.ctx, mainWS)
	require.NoError(t, err)
	assert.True(t, isMain)
	assert.Equal(t, botA.MainWorkspaceID.Int64, ws.ID)
	_, err = e.svc.PostTaskProgress(e.ctx, mainWS, service.BotTaskProgressInput{Text: "main can't"})
	assert.ErrorIs(t, err, service.ErrBotTaskTaskWorkspaceOnly)
	_, err = e.svc.AskMainFromTask(e.ctx, mainWS, service.BotTaskQuestionInput{Question: "?"})
	assert.ErrorIs(t, err, service.ErrBotTaskTaskWorkspaceOnly)

	// Task workspace resolves to its owning bot/task.
	ownerT, botT, taskT, _, isMainT, err := e.svc.ResolveTaskForWorkspace(e.ctx, taskA.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.False(t, isMainT)
	assert.Equal(t, owner.Type, ownerT.Type)
	assert.Equal(t, botA.ID, botT.ID)
	assert.Equal(t, taskA.ID, taskT.ID)

	// Non-bot workspace rejected for task-side tools.
	otherWS := e.newWorkspace(t, e.owner1, "plain-ws")
	_, err = e.svc.PostTaskProgress(e.ctx, otherWS.ID, service.BotTaskProgressInput{Text: "no"})
	assert.ErrorIs(t, err, service.ErrBotTaskTaskWorkspaceOnly)

	// ListTaskMessagesFromWorkspace: main can read any task of the bot, task
	// workspace can read only its own task.
	_, err = e.svc.ListTaskMessagesFromWorkspace(e.ctx, mainWS, taskA.ID, 0)
	require.NoError(t, err)
	_, err = e.svc.ListTaskMessagesFromWorkspace(e.ctx, taskA.WorkspaceID.Int64, taskA.ID, 0)
	require.NoError(t, err)
	_, err = e.svc.ListTaskMessagesFromWorkspace(e.ctx, taskA.WorkspaceID.Int64, 99999, 0)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)

	// Denied audit is recorded (cross-bot task lookup + main workspace misuse).
	events, err := e.q.ListBotAuditEvents(e.ctx, store.ListBotAuditEventsParams{
		BotID: botA.ID, OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, Limit: 100,
	})
	require.NoError(t, err)
	denied := 0
	for _, ev := range events {
		if ev.EventType == service.BotAuditEventTaskMessageDenied {
			denied++
		}
	}
	assert.GreaterOrEqual(t, denied, 2, "denied task message attempts must be audited")
}

func TestBotTaskMessages_PersistenceAndDeleteCleanup(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "persist-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "持久化任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	_, err = e.svc.PostTaskProgress(e.ctx, task.WorkspaceID.Int64, service.BotTaskProgressInput{Text: "progress persisted"})
	require.NoError(t, err)

	// Simulate a restart with a fresh service instance over the same database.
	restarted := service.NewBotService(e.q, e.db, service.NewAuthz(e.q, e.db))
	msgs, err := restarted.ListTaskMessages(e.ctx, e.owner1, bot.ID, task.ID, 0)
	require.NoError(t, err)
	found := false
	for _, m := range msgs {
		if m.Kind == service.BotTaskMessageKindProgress && m.Content == "progress persisted" {
			found = true
		}
	}
	assert.True(t, found, "messages must persist across service restart")

	// Deleting the task removes its messages.
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID))
	var count int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM bot_task_messages WHERE task_id = ?`, task.ID).Scan(&count))
	assert.Equal(t, 0, count)

	// Deleting the bot removes messages across its tasks.
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "删 Bot 任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, err = e.svc.PostTaskProgress(e.ctx, task2.WorkspaceID.Int64, service.BotTaskProgressInput{Text: "msg before bot delete"})
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteBot(e.ctx, e.owner1, bot.ID))
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM bot_task_messages WHERE bot_id = ?`, bot.ID).Scan(&count))
	assert.Equal(t, 0, count)
}

func TestBotTaskMessages_OutcomeResultAndToolReport(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "result-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "结果任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	mainWS := bot.MainWorkspaceID.Int64

	// Tool-side structured result report.
	reported, err := e.svc.ReportTaskResult(e.ctx, task.WorkspaceID.Int64, service.BotTaskResultInput{
		Summary: "实现完成，测试通过", Status: service.BotTaskStatusDone,
		Artifacts: []string{"report.md"}, ChangedFiles: []string{"x.go"},
		TestEvidence: []string{"go test ./... ok"}, IdempotencyKey: "res-1",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskMessageKindResult, reported.Kind)
	assert.Contains(t, reported.Payload, `"changed_files":["x.go"]`)
	assert.Contains(t, reported.Payload, `"test_evidence":["go test ./... ok"]`)

	done, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusDone, done.Status)
	assert.Contains(t, done.Metadata, `"task_result"`)
	assert.Contains(t, done.Metadata, "实现完成，测试通过")
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusDone, runs[0].Status)
	assert.Equal(t, "实现完成，测试通过", runs[0].OutputSummary)
	// Non-IM task result is also delivered to the main conversation.
	last := deliverer.calls[len(deliverer.calls)-1]
	assert.Equal(t, mainWS, last.workspaceID)
	assert.Contains(t, last.content, "实现完成，测试通过")

	// Idempotent replay of report_result (same key) returns the same row.
	dup, err := e.svc.ReportTaskResult(e.ctx, task.WorkspaceID.Int64, service.BotTaskResultInput{
		Summary: "实现完成，测试通过", Status: service.BotTaskStatusDone, IdempotencyKey: "res-1",
	})
	require.NoError(t, err)
	assert.Equal(t, reported.ID, dup.ID)

	// A later agent_done event for the same terminal status must not duplicate
	// the result row or main delivery.
	beforeCalls := len(deliverer.calls)
	e.svc.HandleTaskAgentOutcome(e.ctx, event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: task.WorkspaceID.Int64, Content: "实现完成，测试通过", Ts: 777,
	})
	msgs, err := e.svc.ListTaskMessages(e.ctx, e.owner1, bot.ID, task.ID, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, countMessagesOfKind(msgs, service.BotTaskMessageKindResult))
	assert.Len(t, deliverer.calls, beforeCalls)

	// Plain agent_done outcome (no tool report) records a result row and
	// metadata.task_result, and replays are idempotent.
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "事件结果任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task2.ID)
	require.NoError(t, err)
	ev := event.OutputEvent{Type: event.EventAgentDone, WorkspaceId: task2.WorkspaceID.Int64, Content: "事件最终结果", Ts: 888}
	e.svc.HandleTaskAgentOutcome(e.ctx, ev)
	msgs2, err := e.svc.ListTaskMessages(e.ctx, e.owner1, bot.ID, task2.ID, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, countMessagesOfKind(msgs2, service.BotTaskMessageKindResult))
	var resultMsg store.BotTaskMessage
	for _, m := range msgs2 {
		if m.Kind == service.BotTaskMessageKindResult {
			resultMsg = m
		}
	}
	assert.Equal(t, "事件最终结果", resultMsg.Content)
	assert.Contains(t, resultMsg.Payload, `"status":"done"`)
	afterFirst := len(deliverer.calls)
	e.svc.HandleTaskAgentOutcome(e.ctx, ev)
	msgs2, err = e.svc.ListTaskMessages(e.ctx, e.owner1, bot.ID, task2.ID, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, countMessagesOfKind(msgs2, service.BotTaskMessageKindResult))
	assert.Len(t, deliverer.calls, afterFirst, "duplicate outcome must not re-deliver")

	// Invalid result status rejected.
	task3, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "状态校验任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, err = e.svc.ReportTaskResult(e.ctx, task3.WorkspaceID.Int64, service.BotTaskResultInput{
		Summary: "x", Status: "bogus",
	})
	assert.ErrorIs(t, err, service.ErrBotTaskMessageInvalidStatus)
}

func TestBotTaskMessages_DelegatedTaskDeliversToMainNotIM(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "delegated-msg-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "delegated-msg-ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_del_msg",
		Purpose: service.BotChatBindingPurposeMain,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_del_msg", ActorExtID: "u1",
		MessageExtID: "om_del_msg", EventID: "evt-del-msg",
		Text: "建任务", Kind: "message",
	})
	mainWS := bot.MainWorkspaceID.Int64
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "委派任务",
		Source: service.BotTaskSourceBot, SourceRef: "workspace:" + msgItoa(mainWS),
	})
	require.NoError(t, err)
	assert.Contains(t, task.Metadata, `"delegated":true`)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	taskWS := task.WorkspaceID.Int64

	beforeCalls := len(e.deliverer.snapshot())
	_, err = e.svc.PostTaskProgress(e.ctx, taskWS, service.BotTaskProgressInput{Text: "委派任务进度"})
	require.NoError(t, err)
	calls := e.deliverer.snapshot()
	require.Greater(t, len(calls), beforeCalls)
	lastCall := calls[len(calls)-1]
	assert.Equal(t, mainWS, lastCall.WorkspaceID)
	assert.Contains(t, lastCall.Content, "委派任务进度")

	_, err = e.svc.AskMainFromTask(e.ctx, taskWS, service.BotTaskQuestionInput{Question: "委派任务需要确认"})
	require.NoError(t, err)
	calls = e.deliverer.snapshot()
	lastCall = calls[len(calls)-1]
	assert.Equal(t, mainWS, lastCall.WorkspaceID)
	assert.Contains(t, lastCall.Content, "委派任务需要确认")
	waiting, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusWaitingHuman, waiting.Status)

	// Answer flows back to the task workspace and resumes it.
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindAnswer, Text: "确认继续",
	})
	require.NoError(t, err)
	calls = e.deliverer.snapshot()
	lastCall = calls[len(calls)-1]
	assert.Equal(t, taskWS, lastCall.WorkspaceID)
	assert.Contains(t, lastCall.Content, "确认继续")
	resumed, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, resumed.Status)

	// No direct IM pushes/replies for delegated task progress/question.
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes, "delegated task progress/question must not push to IM")
	assert.Empty(t, replies, "delegated task progress/question must not reply to IM")

	// The restored origin lets the main conversation reply to the original IM
	// chat once, proving the waiting_human user-facing interaction still
	// reaches the IM origin through the main conversation.
	d := e.newDispatcher(t, e.adapter)
	defer d.Stop()
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "主对话最终回复", WorkspaceId: mainWS, Ts: 9401})
	waitTransferOutboundText(t, e.adapter, "主对话最终回复")
	settle()
	pushes, replies, _ = e.adapter.snapshot()
	assert.Equal(t, 1, len(pushes)+len(replies))
}
