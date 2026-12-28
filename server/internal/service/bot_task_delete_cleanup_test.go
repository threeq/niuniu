package service_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (e *botTestEnv) newIssue(t *testing.T, projectID int64, title string) int64 {
	t.Helper()
	res, err := e.db.Exec(`INSERT INTO columns (project_id, name, position) VALUES (?, 'todo', 0)`, projectID)
	require.NoError(t, err)
	colID, err := res.LastInsertId()
	require.NoError(t, err)
	res, err = e.db.Exec(`INSERT INTO issues (column_id, title) VALUES (?, ?)`, colID, title)
	require.NoError(t, err)
	issueID, err := res.LastInsertId()
	require.NoError(t, err)
	return issueID
}

func latestTaskDeleteAuditDetails(t *testing.T, db *sql.DB, botID int64) (outcome, reason, details string) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT outcome, reason, details FROM bot_audit_events
		WHERE bot_id = ? AND event_type = ? ORDER BY id DESC LIMIT 1`,
		botID, service.BotAuditEventTaskDelete).Scan(&outcome, &reason, &details))
	return outcome, reason, details
}

func TestBotService_DeleteBotTask_ProtectsManualAndIssueSharedWorkspaces(t *testing.T) {
	e := newBotTestEnv(t)
	bot := newStopTestBot(t, e, "protect-bot")

	// 1. Manually linked workspace: never destroyed, only detached.
	manualDir := filepath.Join(t.TempDir(), "manual-ws")
	require.NoError(t, os.MkdirAll(manualDir, 0o755))
	manualWS, err := e.q.CreateWorkspace(e.ctx, store.CreateWorkspaceParams{
		Name: "user-owned", Path: manualDir, Status: "created",
		OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	manualTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		WorkspaceID: int64Ptr(manualWS.ID),
		TaskType:    service.BotTaskTypeAgent, Title: "手动关联任务", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), manualTask.WorkspaceOwned)
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, manualTask.ID))
	gotManual, err := e.q.GetWorkspace(e.ctx, manualWS.ID)
	require.NoError(t, err)
	assert.Equal(t, manualDir, gotManual.Path)
	assert.DirExists(t, manualDir, "manually linked workspace directory must survive task delete")
	outcome, _, details := latestTaskDeleteAuditDetails(t, e.db, bot.ID)
	assert.Equal(t, service.BotAuditOutcomeAllowed, outcome)
	assert.Contains(t, details, `"workspace_cleanup":"skipped"`)
	assert.Contains(t, details, `"workspace_cleanup_reason":"not_task_owned"`)

	// 2. Reused issue-linked workspace: task reuses it and delete leaves it intact.
	issueID := e.newIssue(t, e.p1.ID, "shared issue")
	issueDir := filepath.Join(t.TempDir(), "issue-ws")
	require.NoError(t, os.MkdirAll(issueDir, 0o755))
	issueWS, err := e.q.CreateWorkspace(e.ctx, store.CreateWorkspaceParams{
		IssueID: sql.NullInt64{Int64: issueID, Valid: true},
		Name:    "issue-shared", Path: issueDir, Status: "created",
		OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	reusedTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID), IssueID: int64Ptr(issueID),
		TaskType: service.BotTaskTypeAgent, Title: "复用 issue 任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	require.True(t, reusedTask.WorkspaceID.Valid)
	assert.Equal(t, issueWS.ID, reusedTask.WorkspaceID.Int64)
	assert.Equal(t, int64(0), reusedTask.WorkspaceOwned, "reused issue workspace is not task-owned")
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, reusedTask.ID))
	_, err = e.q.GetWorkspace(e.ctx, issueWS.ID)
	require.NoError(t, err)
	assert.DirExists(t, issueDir, "issue-shared workspace directory must survive task delete")
	_, _, details = latestTaskDeleteAuditDetails(t, e.db, bot.ID)
	assert.Contains(t, details, `"workspace_cleanup":"skipped"`)
	assert.Contains(t, details, `"workspace_cleanup_reason":"issue_shared"`)

	// 3. Auto-created workspace for an issue also stays (issue-linked shared).
	issue2 := e.newIssue(t, e.p1.ID, "auto issue")
	autoIssueTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID), IssueID: int64Ptr(issue2),
		TaskType: service.BotTaskTypeAgent, Title: "issue 自动任务", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	require.True(t, autoIssueTask.WorkspaceID.Valid)
	autoIssueWS, err := e.q.GetWorkspace(e.ctx, autoIssueTask.WorkspaceID.Int64)
	require.NoError(t, err)
	require.True(t, autoIssueWS.IssueID.Valid)
	require.DirExists(t, autoIssueWS.Path)
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, autoIssueTask.ID))
	_, err = e.q.GetWorkspace(e.ctx, autoIssueWS.ID)
	require.NoError(t, err)
	assert.DirExists(t, autoIssueWS.Path, "issue-linked workspace must not be destroyed")
	_, _, details = latestTaskDeleteAuditDetails(t, e.db, bot.ID)
	assert.Contains(t, details, `"workspace_cleanup":"skipped"`)
	assert.Contains(t, details, `"workspace_cleanup_reason":"issue_shared"`)

	// Bot main workspace and its directory survive every delete above.
	mainWS, err := e.q.GetWorkspace(e.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	assert.DirExists(t, mainWS.Path)
}

func TestBotService_DeleteBotTask_CleansAutoProvisionedNoRepoWorkspace(t *testing.T) {
	e := newBotTestEnv(t)
	bot := newStopTestBot(t, e, "norepo-bot")

	// Terminal task with no project -> owner-isolated no-repo sandbox workspace.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "no-repo sandbox", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	assert.Equal(t, int64(1), task.WorkspaceOwned)
	ws, err := e.q.GetWorkspace(e.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.False(t, ws.IssueID.Valid)
	require.DirExists(t, ws.Path)
	worktrees, err := e.q.ListWorktrees(e.ctx, ws.ID)
	require.NoError(t, err)
	assert.Empty(t, worktrees)

	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID))
	_, err = e.q.GetWorkspace(e.ctx, ws.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.NoDirExists(t, ws.Path, "task sandbox directory must be removed")
	outcome, _, details := latestTaskDeleteAuditDetails(t, e.db, bot.ID)
	assert.Equal(t, service.BotAuditOutcomeAllowed, outcome)
	assert.Contains(t, details, `"workspace_cleanup":"deleted"`)

	// Clearing/replacing the workspace link marks the task as no longer owning it.
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "detached workspace", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), task2.WorkspaceOwned)
	detached, err := e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, task2.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(0), detached.WorkspaceOwned)
}

func TestBotService_DeleteBotTask_WorkspaceCleanupFailureIsRetryable(t *testing.T) {
	e := newBotTestEnv(t)
	bot := newStopTestBot(t, e, "retry-bot")
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "清理失败可重试", Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	ws, err := e.q.GetWorkspace(e.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)

	_, err = e.db.Exec(fmt.Sprintf(`CREATE TRIGGER block_task_ws_delete BEFORE DELETE ON workspaces
		WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, 'workspace delete blocked'); END`, ws.ID))
	require.NoError(t, err)

	err = e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delete task workspace")
	// Task + workspace rows remain so the caller can retry; failure is audited.
	_, err = e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err, "task row must be kept when workspace cleanup fails")
	_, err = e.q.GetWorkspace(e.ctx, ws.ID)
	require.NoError(t, err, "workspace row must remain retryable")
	outcome, reason, details := latestTaskDeleteAuditDetails(t, e.db, bot.ID)
	assert.Equal(t, service.BotAuditOutcomeDenied, outcome)
	assert.Contains(t, reason, "workspace cleanup failed")
	assert.Contains(t, details, `"workspace_cleanup":"failed"`)
	assert.Contains(t, details, "workspace delete blocked")

	_, err = e.db.Exec(`DROP TRIGGER block_task_ws_delete`)
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID))
	_, err = e.q.GetBotTask(e.ctx, task.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = e.q.GetWorkspace(e.ctx, ws.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.NoDirExists(t, ws.Path)
	outcome, _, details = latestTaskDeleteAuditDetails(t, e.db, bot.ID)
	assert.Equal(t, service.BotAuditOutcomeAllowed, outcome)
	assert.Contains(t, details, `"workspace_cleanup":"deleted"`)
}
