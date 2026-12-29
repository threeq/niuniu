package service_test

import (
	"database/sql"
	"errors"
	"strconv"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func deliveredPromptFor(t *testing.T, calls []deliverCall, workspaceID int64) string {
	t.Helper()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].workspaceID == workspaceID {
			return calls[i].content
		}
	}
	t.Fatalf("no delivery recorded for workspace %d", workspaceID)
	return ""
}

func assertTaskToolHints(t *testing.T, prompt string) {
	t.Helper()
	assert.Contains(t, prompt, "bot_task_progress")
	assert.Contains(t, prompt, "bot_task_ask_main")
	assert.Contains(t, prompt, "bot_task_report_result")
}

// Auto-scheduled downstream task receives the upstream task's result summary
// and artifacts in its startup prompt, and always sees the task tool hints even
// without a task contract.
func TestBotTaskUpstreamContext_AutoScheduleInjectsResultAndArtifacts(t *testing.T) {
	d := newDAGTestEnv(t)
	a := d.mkTask(t, "上游任务 A")
	b := d.mkTask(t, "下游任务 B", func(in *service.CreateBotTaskInput) {
		in.DependsOn = []int64{a.ID}
	})

	_, _, err := d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, a.ID)
	require.NoError(t, err)

	_, err = d.svc.ReportTaskResult(d.ctx, a.WorkspaceID.Int64, service.BotTaskResultInput{
		Summary:        "A 实现完成，所有测试通过",
		Status:         service.BotTaskStatusDone,
		Artifacts:      []string{"out/report.md"},
		ChangedFiles:   []string{"src/a.go"},
		TestEvidence:   []string{"go test ./a ok"},
		IdempotencyKey: "upstream-a-done",
	})
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, d.status(t, b.ID), "downstream auto-starts after upstream done")

	prompt := deliveredPromptFor(t, d.deliverer.calls, b.WorkspaceID.Int64)
	assert.Contains(t, prompt, "上游任务结果（depends_on）")
	assert.Contains(t, prompt, "#"+strconv.FormatInt(a.ID, 10))
	assert.Contains(t, prompt, "上游任务 A")
	assert.Contains(t, prompt, "状态：done")
	assert.Contains(t, prompt, "A 实现完成，所有测试通过")
	assert.Contains(t, prompt, "out/report.md")
	assert.Contains(t, prompt, "src/a.go")
	assert.Contains(t, prompt, "go test ./a ok")
	assertTaskToolHints(t, prompt)
}

// Manual bot_task_start also injects upstream context; a failed upstream with
// on_failure=continue is surfaced as failed with its error summary.
func TestBotTaskUpstreamContext_ManualStartIncludesFailedUpstream(t *testing.T) {
	d := newDAGTestEnv(t)
	a := d.mkTask(t, "上游失败任务")
	b := d.mkTask(t, "下游手动任务", func(in *service.CreateBotTaskInput) {
		in.DependsOn = []int64{a.ID}
		in.AutoStart = boolPtrTest(false)
	})
	_, _, err := d.svc.UpdateBotTaskDependencies(d.ctx, d.owner1, d.bot.ID, b.ID, service.UpdateBotTaskDependenciesInput{
		OnFailure: strPtrTest(service.BotTaskDepOnFailureContinue),
	})
	require.NoError(t, err)

	_, _, err = d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, a.ID)
	require.NoError(t, err)
	_, err = d.svc.ReportTaskResult(d.ctx, a.WorkspaceID.Int64, service.BotTaskResultInput{
		Summary:        "A 编译失败：missing import",
		Status:         service.BotTaskStatusFailed,
		IdempotencyKey: "upstream-a-failed",
	})
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusFailed, d.status(t, a.ID))
	require.Equal(t, service.BotTaskStatusQueued, d.status(t, b.ID), "on_failure=continue promotes without auto-start")

	_, _, err = d.svc.StartBotTask(d.ctx, d.owner1, d.bot.ID, b.ID)
	require.NoError(t, err)

	prompt := deliveredPromptFor(t, d.deliverer.calls, b.WorkspaceID.Int64)
	assert.Contains(t, prompt, "上游任务结果（depends_on）")
	assert.Contains(t, prompt, "#"+strconv.FormatInt(a.ID, 10))
	assert.Contains(t, prompt, "上游失败任务")
	assert.Contains(t, prompt, "状态：failed")
	assert.Contains(t, prompt, "失败")
	assert.Contains(t, prompt, "A 编译失败：missing import")
	assertTaskToolHints(t, prompt)
}

// GetProjectIDByWorkspaceID resolves a Bot task workspace through
// bot_tasks.project_id, matching GetProjectIDForWorkspace.
func TestGetProjectIDByWorkspaceID_BotTaskWorkspace(t *testing.T) {
	e := newBotTestEnv(t)
	bot := e.newBot(t, e.owner1, "project-lookup-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "任务 workspace 项目解析",
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	require.True(t, task.ProjectID.Valid)

	pid, err := e.q.GetProjectIDByWorkspaceID(e.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.Equal(t, e.p1.ID, pid)

	pid2, err := e.q.GetProjectIDForWorkspace(e.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.Equal(t, pid, pid2)

	// A workspace with no issue and no bot task still returns no rows.
	plain, err := e.q.CreateWorkspace(e.ctx, store.CreateWorkspaceParams{
		Name: "plain", Path: t.TempDir(), Status: "created",
		OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	_, err = e.q.GetProjectIDByWorkspaceID(e.ctx, plain.ID)
	assert.True(t, errors.Is(err, sql.ErrNoRows), "plain workspace project lookup = %v, want sql.ErrNoRows", err)
}
