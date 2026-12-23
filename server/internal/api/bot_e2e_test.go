package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotE2E_Phase1Acceptance walks the full Phase 1 scenario through the HTTP
// API: create Bot -> open the single main conversation -> link multiple
// projects -> create Agent and Terminal tasks -> see the same task/workspace on
// both the Bot and project sides with synced status -> open the conversation
// and terminal surfaces. It also covers task source tracking, multi-Run
// history, archive/restore and terminal sandbox boundaries.
func TestBotE2E_Phase1Acceptance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	createProject := func(name string) store.Project {
		p, err := q.CreateProject(ctx, store.CreateProjectParams{
			Name: name, OwnerType: "user", OwnerID: 0,
		})
		require.NoError(t, err)
		return p
	}
	p1 := createProject("alpha")
	p2 := createProject("beta")
	p3 := createProject("gamma")
	h := srv.Engine()

	// 1. Create a Bot linked to two projects with a default project.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"运营助手","default_project_id":`+itoa(p1.ID)+`,"project_ids":[`+itoa(p1.ID)+`,`+itoa(p2.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID

	// 2. The Bot has exactly one hidden main workspace, excluded from the
	// regular workspace list, and clicking the Bot opens it.
	w = botReq(t, h, http.MethodGet, "/api/workspaces", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var workspaces []api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &workspaces))
	for _, item := range workspaces {
		assert.NotEqual(t, itoa(mainID), item.ID, "main workspace must stay hidden")
	}

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/main/open", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainOpen api.BotMainOpenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainOpen))
	assert.Equal(t, mainID, mainOpen.MainWorkspaceID)
	assert.Nil(t, mainOpen.Workspace.IssueID)
	// Existing conversation APIs open the main workspace directly.
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(mainID)+"/messages?limit=10", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Main workspace is chat-only: terminal and project operations are blocked.
	w = botReq(t, h, http.MethodGet, "/ws/workspaces/"+itoa(mainID)+"/terminal", "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_MAIN_WORKSPACE_BOUNDARY", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(mainID)+"/repositories",
		`{"repository_id":"1","branch":"main"}`)
	assert.Equal(t, http.StatusConflict, w.Code)

	// 3. Associate a third project (Bot <-> project many-to-many).
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/projects",
		`{"project_id":`+itoa(p3.ID)+`,"role":"member"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/projects", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var links []api.BotProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &links))
	assert.Len(t, links, 3)

	// 4. Create an Agent task from the main chat: no explicit project, resolves
	// to the Bot default (p1). Source and source_ref are recorded.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"agent","title":"修复登录页构建失败","source":"bot","source_ref":"main:msg-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var agentTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &agentTask))
	require.NotNil(t, agentTask.ProjectID)
	assert.Equal(t, p1.ID, *agentTask.ProjectID)
	assert.Equal(t, "bot", agentTask.Source)
	assert.Equal(t, "main:msg-1", agentTask.SourceRef)
	require.NotNil(t, agentTask.WorkspaceID)
	agentWSID := *agentTask.WorkspaceID
	assert.NotEqual(t, mainID, agentWSID)

	// 5. Create a Terminal task explicitly bound to p2.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"terminal","title":"检查服务器磁盘占用","project_id":`+itoa(p2.ID)+`,"source":"im","source_ref":"im:chat-42"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var termTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &termTask))
	require.NotNil(t, termTask.ProjectID)
	assert.Equal(t, p2.ID, *termTask.ProjectID)
	assert.Equal(t, "terminal", termTask.TaskType)
	assert.Equal(t, "im", termTask.Source)
	require.NotNil(t, termTask.WorkspaceID)
	termWSID := *termTask.WorkspaceID

	// Project resolution branch "binding default" wins over the Bot default.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"agent","title":"绑定默认项目","bound_default_project_id":`+itoa(p3.ID)+`,"source":"automation","source_ref":"auto:9"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var boundTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &boundTask))
	require.NotNil(t, boundTask.ProjectID)
	assert.Equal(t, p3.ID, *boundTask.ProjectID)

	// 6. Terminal task using the Bot controlled sandbox (unbound, no project).
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"terminal","title":"Bot 沙箱","sandbox":true,"source":"user"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var sandboxTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sandboxTask))
	assert.Nil(t, sandboxTask.ProjectID)
	require.NotNil(t, sandboxTask.WorkspaceID)
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(*sandboxTask.WorkspaceID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var sandboxWS api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sandboxWS))
	assert.DirExists(t, sandboxWS.Path)
	assert.Contains(t, filepath.ToSlash(sandboxWS.Path), "/workspaces/")
	assert.Equal(t, "terminal", sandboxWS.BotTaskType)

	// The unbound terminal sandbox workspace stays out of the normal workspace
	// list; only project-bound task workspaces appear there.
	w = botReq(t, h, http.MethodGet, "/api/workspaces", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &workspaces))
	for _, item := range workspaces {
		assert.NotEqual(t, itoa(*sandboxTask.WorkspaceID), item.ID,
			"unbound terminal sandbox workspace must only appear under the Bot")
	}

	// 7. Visibility: all tasks appear under the Bot; project-bound tasks appear
	// on the matching project side pointing at the same workspace.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var botTasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botTasks))
	assert.Len(t, botTasks, 4)

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks?task_type=terminal", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var terminalTasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &terminalTasks))
	assert.Len(t, terminalTasks, 2)

	projectTasks := func(projectID int64) []api.BotTaskResponse {
		t.Helper()
		w := botReq(t, h, http.MethodGet, "/api/projects/"+itoa(projectID)+"/bot-tasks", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var out []api.BotTaskResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return out
	}
	p1Tasks := projectTasks(p1.ID)
	require.Len(t, p1Tasks, 1)
	assert.Equal(t, agentTask.ID, p1Tasks[0].ID)
	require.NotNil(t, p1Tasks[0].WorkspaceID)
	assert.Equal(t, agentWSID, *p1Tasks[0].WorkspaceID)

	p2Tasks := projectTasks(p2.ID)
	require.Len(t, p2Tasks, 1)
	assert.Equal(t, termTask.ID, p2Tasks[0].ID)
	require.NotNil(t, p2Tasks[0].WorkspaceID)
	assert.Equal(t, termWSID, *p2Tasks[0].WorkspaceID)

	p3Tasks := projectTasks(p3.ID)
	require.Len(t, p3Tasks, 1)
	assert.Equal(t, boundTask.ID, p3Tasks[0].ID)

	// 8. Status sync: updating the task once is reflected on both the Bot side
	// and the project side, and in the generic workspace metadata.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID),
		`{"status":"running"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &agentTask))
	assert.Equal(t, "running", agentTask.Status)
	p1Tasks = projectTasks(p1.ID)
	require.Len(t, p1Tasks, 1)
	assert.Equal(t, "running", p1Tasks[0].Status)
	assert.Equal(t, agentWSID, *p1Tasks[0].WorkspaceID)

	// 9. Open the Agent task conversation surface via existing workspace APIs.
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(agentWSID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var agentWS api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &agentWS))
	assert.DirExists(t, agentWS.Path)
	require.NotNil(t, agentWS.BotTaskID)
	assert.Equal(t, agentTask.ID, *agentWS.BotTaskID)
	assert.Equal(t, "agent", agentWS.BotTaskType)
	assert.Equal(t, "running", agentWS.BotTaskStatus)
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(agentWSID)+"/messages?limit=10", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 10. Open the Terminal task terminal surface: manual restart/stop work and
	// agent sessions are refused on terminal task workspaces.
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(termWSID)+"/agent/start", `{}`)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "TERMINAL_TASK_AGENT_DISABLED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(termWSID)+"/terminal/restart", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(termWSID)+"/agent/status", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var statusResp map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &statusResp))
	assert.Equal(t, "running", statusResp["status"])
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(termWSID)+"/terminal/stop", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// Terminal task updates stay in sync across sides too.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(termTask.ID),
		`{"status":"waiting_human"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	p2Tasks = projectTasks(p2.ID)
	require.Len(t, p2Tasks, 1)
	assert.Equal(t, "waiting_human", p2Tasks[0].Status)

	// 11. Multi-Run history under a task, with trigger source tracking.
	for i, trigger := range []string{"message", "bot"} {
		w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/runs",
			`{"trigger_type":"`+trigger+`","trigger_ref":"ref-`+itoa(int64(i+1))+`"}`)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var run api.BotRunResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
		assert.Equal(t, p1.ID, run.ProjectID)
		assert.Equal(t, trigger, run.TriggerType)
		assert.Equal(t, "ref-"+itoa(int64(i+1)), run.TriggerRef)
	}
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runs []api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runs))
	assert.Len(t, runs, 2)

	// 12. Archive/restore preserves the task's Run history.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/archive", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botTasks))
	for _, tk := range botTasks {
		assert.NotEqual(t, agentTask.ID, tk.ID, "archived task hidden by default")
	}
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runs))
	assert.Len(t, runs, 2)
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/restore", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &agentTask))
	assert.Equal(t, "queued", agentTask.Status)
	assert.Nil(t, agentTask.ArchivedAt)
	p1Tasks = projectTasks(p1.ID)
	require.Len(t, p1Tasks, 1)
	assert.Equal(t, "queued", p1Tasks[0].Status)

	// 13. Project resolution branch "clarification": a Bot with no default and
	// no explicit/bound project cannot create an Agent task or any executable
	// Run (no row is written).
	w = botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"无默认项目","project_ids":[`+itoa(p1.ID)+`,`+itoa(p2.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var clarBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &clarBot))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(clarBot.ID)+"/tasks",
		`{"task_type":"agent","title":"needs project"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(clarBot.ID)+"/runs", `{}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", decodeErrorCode(t, w))
	var gotTasks, gotRuns int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM bot_tasks WHERE bot_id = ?`, clarBot.ID).Scan(&gotTasks))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM bot_runs WHERE bot_id = ?`, clarBot.ID).Scan(&gotRuns))
	assert.Equal(t, 0, gotTasks)
	assert.Equal(t, 0, gotRuns)

	// 14. Terminal sandbox boundary: arbitrary host paths are rejected and a
	// tampered terminal workspace fails closed.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"terminal","title":"escape","workspace_path":"/etc"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "WORKSPACE_PATH_NOT_ALLOWED", decodeErrorCode(t, w))
	_, err := db.Exec(`UPDATE workspaces SET path = ? WHERE id = ?`, t.TempDir(), *sandboxTask.WorkspaceID)
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(*sandboxTask.WorkspaceID)+"/terminal/restart", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "WORKSPACE_PATH_NOT_ALLOWED", decodeErrorCode(t, w))

	// 15. Owner isolation: another owner cannot see or use the Bot or its tasks.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"?owner=user:2", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots?owner=user:2", "")
	require.Equal(t, http.StatusOK, w.Code)
	var otherBots []api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherBots))
	assert.Empty(t, otherBots)
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(p1.ID)+"/bot-tasks?owner=user:2", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks?owner=user:1",
		`{"task_type":"agent","title":"steal","project_id":`+itoa(p1.ID)+`}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
