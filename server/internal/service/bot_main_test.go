package service_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func workspaceIDs(ws []store.Session) map[int64]bool {
	out := make(map[int64]bool, len(ws))
	for _, w := range ws {
		out[w.ID] = true
	}
	return out
}

func sidebarIDs(metas []service.SessionSidebarMeta) map[int64]bool {
	out := make(map[int64]bool, len(metas))
	for _, m := range metas {
		out[m.Workspace.ID] = true
	}
	return out
}

func TestBotService_MainWorkspaceProvisioningAndIsolation(t *testing.T) {
	e := newBotTestEnv(t)
	bot := e.newBot(t, e.owner1, "运营助手", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"language":"zh-CN","cli_type":"claude"}`
	})
	require.True(t, bot.MainSessionID.Valid)
	mainID := bot.MainSessionID.Int64

	ws, err := e.q.GetSession(e.ctx, mainID)
	require.NoError(t, err)
	assert.False(t, ws.ProjectID.Valid, "main workspace must not be bound to a project")
	assert.Equal(t, "main", ws.Kind)
	assert.Equal(t, e.owner1.Type, ws.OwnerType)
	assert.Equal(t, e.owner1.ID, ws.OwnerID)
	assert.Contains(t, ws.Title, "主对话")
	assert.Equal(t, "claude", ws.CliType)
	assert.NotEqual(t, service.SessionStatusArchived, ws.Status)
	_, statErr := os.Stat(ws.Path)
	assert.NoError(t, statErr, "main workspace dir must exist")

	// No worktrees on the main workspace; approval-based permission mode; boundary instructions.
	wts, err := e.q.ListSessionSessionWorktrees(e.ctx, mainID)
	require.NoError(t, err)
	assert.Empty(t, wts)
	envs, err := e.q.GetSessionEnv(e.ctx, store.GetSessionEnvParams{
		SessionID: mainID, Key: "NIUNIU_PERMISSION_MODE",
	})
	require.NoError(t, err)
	require.Len(t, envs, 1)
	assert.Equal(t, "bypassPermissions", envs[0].Value)
	raw, err := os.ReadFile(filepath.Join(ws.Path, "CLAUDE.md"))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "Bot 主对话边界")
	assert.Contains(t, string(raw), "项目解析")

	// Hidden from normal workspace lists (auth/global and per-user) but directly readable.
	all, err := e.wsSvc.List(e.ctx)
	require.NoError(t, err)
	assert.False(t, workspaceIDs(all)[mainID], "main workspace hidden from List")
	metas, err := e.wsSvc.ListWithSidebarMeta(e.ctx)
	require.NoError(t, err)
	assert.False(t, sidebarIDs(metas)[mainID], "main workspace hidden from sidebar meta")

	forUser, err := e.wsSvc.ListForUser(e.ctx, e.owner1.ID, service.SessionListFilter{})
	require.NoError(t, err)
	assert.False(t, workspaceIDs(forUser)[mainID], "main workspace hidden from owner list")
	userMetas, err := e.wsSvc.ListWithSidebarMetaForUser(e.ctx, e.owner1.ID, service.SessionListFilter{})
	require.NoError(t, err)
	assert.False(t, sidebarIDs(userMetas)[mainID], "main workspace hidden from owner sidebar meta")

	otherList, err := e.wsSvc.ListForUser(e.ctx, e.owner2.ID, service.SessionListFilter{})
	require.NoError(t, err)
	assert.Empty(t, otherList, "other owner sees no main workspace")

	// Not part of bot_tasks; cannot be attached to a task.
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Empty(t, tasks)
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "t", ProjectID: int64Ptr(e.p1.ID), WorkspaceID: int64Ptr(mainID),
	})
	assert.ErrorIs(t, err, service.ErrBotMainWorkspaceUsed)
	terminal, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "t2",
	})
	require.NoError(t, err)
	_, err = e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, terminal.ID, int64Ptr(mainID))
	assert.ErrorIs(t, err, service.ErrBotMainWorkspaceUsed)

	// Project operations and destructive workspace operations are blocked.
	_, err = e.wsSvc.AddRepositoryToWorkspace(e.ctx, mainID, 999, "main")
	assert.ErrorIs(t, err, service.ErrWorkspaceBotMainBoundary)
	_, err = service.NewWorktreeService(e.q, nil).Create(e.ctx, service.CreateWorktreeInput{
		WorkspaceID: mainID, RepositoryID: 999,
	})
	assert.ErrorIs(t, err, service.ErrWorkspaceBotMainBoundary)
	assert.ErrorIs(t, e.wsSvc.Delete(e.ctx, mainID), service.ErrWorkspaceBotMainBoundary)
	assert.ErrorIs(t, e.wsSvc.Archive(e.ctx, mainID), service.ErrWorkspaceBotMainBoundary)
	bd := e.wsSvc.BatchDelete(e.ctx, []int64{mainID}, true, nil)
	assert.Empty(t, bd.Accepted)
	require.Len(t, bd.Skipped, 1)
	assert.Equal(t, "bot_main", bd.Skipped[0].Reason)

	// Owner isolation on main-conversation endpoints.
	_, _, err = e.svc.OpenMainWorkspace(e.ctx, e.owner2, bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.ResetMainConversation(e.ctx, e.owner2, bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotService_MainConversationResetAndContextIsolation(t *testing.T) {
	e := newBotTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	mainID := bot.MainSessionID.Int64

	// A Bot task has its own workspace and independent context.
	taskWS := e.newWorkspace(t, e.owner1, "task-ws")
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "agent task", ProjectID: int64Ptr(e.p1.ID), WorkspaceID: int64Ptr(taskWS.ID),
	})
	require.NoError(t, err)
	require.True(t, task.ID != 0)

	setSession := func(wsID int64, sid string) {
		require.NoError(t, e.q.UpdateSessionAgentRuntime(e.ctx, store.UpdateSessionAgentRuntimeParams{
			AgentSessionID:     sql.NullString{String: sid, Valid: true},
			AgentRuntimeStatus: sql.NullString{String: "idle", Valid: true},
			ID:            wsID,
		}))
	}
	setSession(mainID, "main-session-1")
	setSession(taskWS.ID, "task-session-1")

	insertMsg := func(id string, wsID int64, content string) {
		require.NoError(t, e.q.CreateSessionMessage(e.ctx, store.CreateSessionMessageParams{
			ID: id, SessionID: wsID, Role: "user", Content: content,
			MessageID: "m-" + id, EventType: "text",
		}))
	}
	insertMsg("main-msg-1", mainID, "main hello")
	insertMsg("task-msg-1", taskWS.ID, "task hello")

	res, err := e.svc.ResetMainConversation(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	assert.Equal(t, "main-session-1", res.PreviousSessionID)
	assert.Equal(t, mainID, res.Workspace.ID)

	mainWS, err := e.q.GetSession(e.ctx, mainID)
	require.NoError(t, err)
	assert.False(t, mainWS.AgentSessionID.Valid, "main session cleared")
	assert.Equal(t, "idle", mainWS.AgentRuntimeStatus.String)

	// Task session is untouched — no context cross-talk.
	taskAfter, err := e.q.GetSession(e.ctx, taskWS.ID)
	require.NoError(t, err)
	assert.True(t, taskAfter.AgentSessionID.Valid)
	assert.Equal(t, "task-session-1", taskAfter.AgentSessionID.String)

	// History is preserved for both main chat and task.
	mainMsgs, err := e.q.ListSessionMessagesLatest(e.ctx, store.ListSessionMessagesLatestParams{
		SessionID: mainID, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, mainMsgs, 1)
	assert.Equal(t, "main hello", mainMsgs[0].Content)
	taskMsgs, err := e.q.ListSessionMessagesLatest(e.ctx, store.ListSessionMessagesLatestParams{
		SessionID: taskWS.ID, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, taskMsgs, 1)
	assert.Equal(t, "task hello", taskMsgs[0].Content)

	// Shared Bot identity resolves from both main and task workspaces.
	byMain, isMain, err := e.svc.GetBotForWorkspace(e.ctx, mainID)
	require.NoError(t, err)
	assert.True(t, isMain)
	assert.Equal(t, bot.ID, byMain.ID)
	byTask, isMain, err := e.svc.GetBotForWorkspace(e.ctx, taskWS.ID)
	require.NoError(t, err)
	assert.False(t, isMain)
	assert.Equal(t, bot.ID, byTask.ID)
	_, _, err = e.svc.GetBotForWorkspace(e.ctx, e.newWorkspace(t, e.owner1, "plain-ws").ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotService_LazyMainWorkspaceProvisioningAndDeleteCleanup(t *testing.T) {
	e := newBotTestEnv(t)
	// Simulate a legacy Bot row without main_workspace_id.
	legacy, err := e.q.CreateBot(e.ctx, store.CreateBotParams{
		OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, Name: "legacy",
		Status: service.BotStatusActive, Settings: "{}",
	})
	require.NoError(t, err)
	require.False(t, legacy.MainSessionID.Valid)

	opened, ws, err := e.svc.OpenMainWorkspace(e.ctx, e.owner1, legacy.ID)
	require.NoError(t, err)
	require.True(t, opened.MainSessionID.Valid)
	assert.Equal(t, ws.ID, opened.MainSessionID.Int64)
	assert.False(t, ws.ProjectID.Valid)

	// Idempotent: opening again reuses the same workspace.
	opened2, ws2, err := e.svc.OpenMainWorkspace(e.ctx, e.owner1, legacy.ID)
	require.NoError(t, err)
	assert.Equal(t, ws.ID, ws2.ID)
	assert.Equal(t, ws.ID, opened2.MainSessionID.Int64)

	// Deleting the Bot removes its hidden main workspace so no orphan leaks
	// back into normal workspace lists.
	require.NoError(t, e.svc.DeleteBot(e.ctx, e.owner1, legacy.ID))
	_, err = e.q.GetSession(e.ctx, ws.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, statErr := os.Stat(ws.Path)
	assert.True(t, os.IsNotExist(statErr), "main workspace directory should be cleaned up")
}
