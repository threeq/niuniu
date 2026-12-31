package service_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (e *botTestEnv) finishActiveRuns(t *testing.T, taskID int64, status string) {
	t.Helper()
	runs, err := e.q.ListSessionRunsBySession(e.ctx, taskID)
	require.NoError(t, err)
	for _, r := range runs {
		if service.IsTerminalBotRunStatus(r.Status) {
			continue
		}
		_, err := e.q.FinishSessionRun(e.ctx, store.FinishSessionRunParams{
			Status: status, OutputSummary: r.OutputSummary, Error: "",
			CostUsd: r.CostUsd, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
			CacheCreationTokens: r.CacheCreationTokens, CacheReadTokens: r.CacheReadTokens,
			ID: r.ID,
		})
		require.NoError(t, err)
	}
}

func (e *botTestEnv) setTaskStatus(t *testing.T, taskID int64, status string) {
	t.Helper()
	_, err := e.q.UpdateSessionStatus(e.ctx, store.UpdateSessionStatusParams{Status: status, ID: taskID})
	require.NoError(t, err)
}

func TestBotService_ContinueBotTaskDoneSucceedsWithNewRunInstructionAndContract(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "continue-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "实现功能 A",
		Metadata:     `{"description":"先读 README","instructions":"只读检查并总结"}`,
		Goal:         "完成功能 A",
		Constraints:  service.BotTaskStringList{"不破坏现有行为"},
		Acceptance:   service.BotTaskStringList{"测试通过"},
	})
	require.NoError(t, err)

	_, firstRun, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Len(t, deliverer.calls, 1)
	// Simulate the first execution finishing.
	e.finishActiveRuns(t, task.ID, service.BotRunStatusDone)
	e.setTaskStatus(t, task.ID, service.BotTaskStatusDone)
	deliverer.calls = nil

	instruction := "修复上次遗漏的边界用例并补充测试"
	continued, run, msg, err := e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, task.ID, instruction)
	require.NoError(t, err)

	assert.Equal(t, service.BotTaskStatusRunning, continued.Status)
	assert.Equal(t, service.BotRunStatusRunning, run.Status)
	assert.NotEqual(t, firstRun.ID, run.ID)
	assert.Equal(t, instruction, msg.Content)
	assert.Equal(t, service.BotTaskMessageKindInstruction, msg.Kind)
	assert.Equal(t, service.BotTaskMessageSenderMain, msg.SenderRole)
	assert.True(t, msg.DeliveredAt.Valid)
	require.True(t, msg.RunID.Valid)
	assert.Equal(t, run.ID, msg.RunID.Int64)

	// The continuation prompt is delivered to the original task workspace with
	// the new instruction plus the original description/requirements/contract.
	require.Len(t, deliverer.calls, 1)
	assert.Equal(t, task.ID, deliverer.calls[0].workspaceID)
	prompt := deliverer.calls[0].content
	assert.Contains(t, prompt, "任务 #")
	assert.Contains(t, prompt, "实现功能 A")
	assert.Contains(t, prompt, instruction)
	assert.Contains(t, prompt, "先读 README")
	assert.Contains(t, prompt, "只读检查并总结")
	assert.Contains(t, prompt, "完成功能 A")
	assert.Contains(t, prompt, "不破坏现有行为")
	assert.Contains(t, prompt, "测试通过")

	// New run exists alongside the historical run; contract metadata is preserved.
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 2)
	statuses := []string{runs[0].Status, runs[1].Status}
	assert.ElementsMatch(t, []string{service.BotRunStatusDone, service.BotRunStatusRunning}, statuses)

	stored, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Contains(t, stored.Metadata, `"task_contract"`)
	contract := service.TaskContractFromMetadata(stored.Metadata)
	require.NotNil(t, contract)
	assert.Equal(t, "完成功能 A", contract.Goal)

	// The instruction is part of the persisted task message timeline (history kept).
	msgs, err := e.svc.ListTaskMessagesFromWorkspace(e.ctx, bot.MainSessionID.Int64, task.ID, 0)
	require.NoError(t, err)
	foundInstruction := false
	foundHistoricalStatus := false
	for _, m := range msgs {
		if m.Kind == service.BotTaskMessageKindInstruction && m.Content == instruction {
			foundInstruction = true
		}
		if m.Kind == service.BotTaskMessageKindStatus {
			foundHistoricalStatus = true
		}
	}
	assert.True(t, foundInstruction, "continue instruction must be recorded")
	assert.True(t, foundHistoricalStatus, "historical messages must be preserved")
}

func TestBotService_ContinueBotTaskFailedAndCancelledAllowed(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "continue-soft-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})

	// failed task
	failedTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "失败任务",
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, failedTask.ID)
	require.NoError(t, err)
	e.finishActiveRuns(t, failedTask.ID, service.BotRunStatusFailed)
	e.setTaskStatus(t, failedTask.ID, service.BotTaskStatusFailed)

	got, run, _, err := e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, failedTask.ID, "重试并修复失败原因")
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, got.Status)
	assert.Equal(t, service.BotRunStatusRunning, run.Status)

	// cancelled task via StopBotTask
	cancelledTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "取消任务",
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, cancelledTask.ID)
	require.NoError(t, err)
	_, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, cancelledTask.ID)
	require.NoError(t, err)
	before, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, cancelledTask.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusCancelled, before.Status)

	got, run, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, cancelledTask.ID, "重新开始并完成")
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, got.Status)
	assert.Equal(t, service.BotRunStatusRunning, run.Status)
}

func TestBotService_ContinueBotTaskRejections(t *testing.T) {
	e := newBotTestEnv(t)
	e.svc.SetDataDir(e.dataDir)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "continue-reject-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	mkAgent := func(title string, mut ...func(*service.CreateBotTaskInput)) store.Session {
		in := service.CreateBotTaskInput{
			Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
			TaskType: service.BotTaskTypeAgent, Title: title,
		}
		for _, fn := range mut {
			fn(&in)
		}
		task, err := e.svc.CreateBotTask(e.ctx, in)
		require.NoError(t, err)
		return task
	}

	// terminal task is rejected
	term, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "手动终端", Sandbox: true,
	})
	require.NoError(t, err)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, term.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTerminalAgentDisabled)

	// archived task is rejected
	archived := mkAgent("归档任务")
	e.setTaskStatus(t, archived.ID, service.BotTaskStatusArchived)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, archived.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskArchived)

	// running task is rejected
	running := mkAgent("运行中任务")
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, running.ID)
	require.NoError(t, err)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, running.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskNotContinuable)

	// queued / blocked tasks are rejected
	queued := mkAgent("排队任务")
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, queued.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskNotContinuable)

	upstream := mkAgent("上游未完成")
	blocked := mkAgent("被阻塞任务", func(in *service.CreateBotTaskInput) { in.DependsOn = []int64{upstream.ID} })
	require.Equal(t, service.BotTaskStatusBlocked, blocked.Status)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, blocked.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskNotContinuable)

	// done task with unsatisfied dependencies is rejected
	e.setTaskStatus(t, blocked.ID, service.BotTaskStatusDone)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, blocked.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskDependenciesUnsatisfied)

	// done task with an active (non-terminal) run is rejected
	activeRunDone := mkAgent("有活跃 run 的完成任务")
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, activeRunDone.ID)
	require.NoError(t, err)
	e.setTaskStatus(t, activeRunDone.ID, service.BotTaskStatusDone)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, activeRunDone.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskAlreadyRunning)

	// instruction validation
	doneTask := mkAgent("可继续任务")
	e.setTaskStatus(t, doneTask.ID, service.BotTaskStatusDone)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, doneTask.ID, "   ")
	assert.ErrorIs(t, err, service.ErrBotTaskInstructionRequired)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, doneTask.ID, strings.Repeat("x", 9000))
	assert.ErrorIs(t, err, service.ErrBotTaskMessageTooLong)

	// task without a valid workspace is rejected
	badWS := mkAgent("无有效工作区任务")
	e.setTaskStatus(t, badWS.ID, service.BotTaskStatusDone)
	_, err = e.db.ExecContext(e.ctx, "UPDATE sessions SET path = ? WHERE id = ?", "/tmp/outside-bot-workspaces", badWS.ID)
	require.NoError(t, err)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, badWS.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)

	// cross-owner / cross-bot / unknown task is rejected
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner2, bot.ID, doneTask.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	otherBot := e.newBot(t, e.owner1, "other-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, otherBot.ID, doneTask.ID, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
	_, _, _, err = e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, 999999, "继续")
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
}

func TestBotService_ContinueBotTaskDeliveryFailureRollsBackToFailed(t *testing.T) {
	e := newBotTestEnv(t)
	deliverer := &recordingDeliverer{}
	e.svc.SetMessageDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "continue-fail-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "投递失败任务",
	})
	require.NoError(t, err)
	e.setTaskStatus(t, task.ID, service.BotTaskStatusDone)

	deliverer.err = assert.AnError
	got, run, msg, err := e.svc.ContinueBotTask(e.ctx, e.owner1, bot.ID, task.ID, "继续但会失败")
	require.Error(t, err)
	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, service.BotTaskStatusFailed, got.Status)
	assert.Equal(t, int64(0), msg.ID)
	assert.Equal(t, service.BotRunStatusFailed, run.Status)

	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusFailed, runs[0].Status)

	msgs, err := e.svc.ListTaskMessagesFromWorkspace(e.ctx, bot.MainSessionID.Int64, task.ID, 0)
	require.NoError(t, err)
	for _, m := range msgs {
		assert.False(t, m.Kind == service.BotTaskMessageKindInstruction, "failed delivery must not persist instruction")
	}
}

func TestBotMainWorkspaceInstructions_IntentRecognitionAndContinue(t *testing.T) {
	e := newBotTestEnv(t)
	bot := e.newBot(t, e.owner1, "intent-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"language":"zh-CN","cli_type":"claude"}`
	})
	_, ws, err := e.svc.OpenMainWorkspace(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(ws.Path, "CLAUDE.md"))
	require.NoError(t, err)
	text := string(raw)
	assert.Contains(t, text, "先识别意图")
	assert.Contains(t, text, "禁止仅按 task_type")
	assert.Contains(t, text, "bot_task_continue")
	assert.Contains(t, text, "bot_task_list")
	assert.Contains(t, text, "Identify intent first")
	assert.Contains(t, text, "Never auto-reuse a task solely by task_type")
}
