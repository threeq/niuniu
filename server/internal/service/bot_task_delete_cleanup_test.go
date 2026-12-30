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

func latestTaskDeleteAuditDetails(t *testing.T, db *sql.DB, botID int64) (outcome, reason, details string) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT outcome, reason, details FROM bot_audit_events
		WHERE bot_id = ? AND event_type = ? ORDER BY id DESC LIMIT 1`,
		botID, service.BotAuditEventTaskDelete).Scan(&outcome, &reason, &details))
	return outcome, reason, details
}

func TestBotService_DeleteBotTask_ProtectsManualWorkspace(t *testing.T) {
	e := newBotTestEnv(t)
	bot := newStopTestBot(t, e, "protect-bot")

	// 1. Manually linked workspace: never destroyed, only detached.
	manualDir := filepath.Join(t.TempDir(), "manual-ws")
	require.NoError(t, os.MkdirAll(manualDir, 0o755))
	manualWS, err := e.q.CreateSessionWorkspace(e.ctx, store.CreateSessionWorkspaceParams{
		ProjectID: sql.NullInt64{Int64: e.p1.ID, Valid: true},
		Name:      "user-owned", Path: manualDir, Status: "created",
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

	_, err = e.db.Exec(fmt.Sprintf(`CREATE TRIGGER block_task_ws_delete BEFORE DELETE ON sessions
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
