package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mcpBotReq(t *testing.T, h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.RemoteAddr = "127.0.0.1:9999"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// TestBotTaskMCP_CreateFromMainConversation verifies the main-conversation
// agent can create a formal Agent task through the workspace-scoped MCP API:
// the task is persisted, project-associated, visible in the Bot task list, and
// workspace/token boundaries are enforced.
func TestBotTaskMCP_CreateFromMainConversation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "epic7-compat", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"compat-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID

	token := mintMCPToken(t, db, mainID)

	// Create a formal Agent task with explicit project.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks", token,
		`{"title":"项目 README 和目录结构检查","task_type":"agent","project_id":`+itoa(project.ID)+`,"description":"只读检查 README 与顶层目录","instructions":"禁止修改任何项目文件"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	assert.Equal(t, "项目 README 和目录结构检查", task.Title)
	assert.Equal(t, "agent", task.TaskType)
	assert.Equal(t, "bot", task.Source)
	assert.Equal(t, "queued", task.Status)
	require.NotNil(t, task.ProjectID)
	assert.Equal(t, project.ID, *task.ProjectID)
	require.NotNil(t, task.WorkspaceID)
	assert.NotEqual(t, mainID, *task.WorkspaceID)
	assert.Contains(t, string(task.Metadata), "只读检查 README 与顶层目录")

	// MCP project list exposes associated projects and project_name resolves.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(mainID)+"/bot/projects", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var projects []api.BotProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projects))
	require.Len(t, projects, 1)
	assert.Equal(t, "epic7-compat", projects[0].ProjectName)

	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks", token,
		`{"title":"按项目名创建","task_type":"agent","project_name":"epic7-compat"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var byName api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &byName))
	require.NotNil(t, byName.ProjectID)
	assert.Equal(t, project.ID, *byName.ProjectID)

	// The task is a formal record visible in the Bot task list API.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/sessions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tasks []api.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasks))
	require.Len(t, tasks, 2)
	ids := map[int64]bool{tasks[0].ID: true, tasks[1].ID: true}
	assert.True(t, ids[task.ID])
	assert.True(t, ids[byName.ID])

	// MCP list and get report the same task.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks?task_type=agent", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 2)
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task.ID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Token for a different workspace cannot create tasks here.
	other, err := q.CreateSession(ctx, store.CreateSessionParams{Title: "other", Path: "/tmp/other", Status: "queued", OwnerType: "user", OwnerID: 0, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	require.NoError(t, err)
	otherToken := mintMCPToken(t, db, other.ID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks", otherToken, `{"title":"越权任务"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_TASK_WORKSPACE_MISMATCH", decodeErrorCode(t, w))

	// A task workspace cannot create further formal tasks.
	require.NotNil(t, task.WorkspaceID)
	taskToken := mintMCPToken(t, db, *task.WorkspaceID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(*task.WorkspaceID)+"/bot/tasks", taskToken, `{"title":"子任务"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_TASK_MAIN_CHAT_ONLY", decodeErrorCode(t, w))
}

// TestBotTaskMCP_ProjectClarification confirms no formal task is created when
// the Bot has no resolvable project for an Agent task.
func TestBotTaskMCP_ProjectClarification(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"no-project-bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	token := mintMCPToken(t, db, *bot.MainSessionID)

	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/tasks", token,
		`{"title":"无项目任务","task_type":"agent"}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/sessions", "")
	require.Equal(t, http.StatusOK, w.Code)
	var tasks []api.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasks))
	assert.Empty(t, tasks, "clarification must not persist a task")
}

// TestBotTaskMCP_StopAndDeleteLifecycle verifies stopping and deleting Bot
// tasks from the main conversation (MCP) and REST: queued stop is idempotent,
// running stop cancels the active run, delete stops a running task first,
// run history is retained with task_id NULL, the task-exclusive workspace is
// cleaned up (while the Bot main workspace survives), and cross-bot /
// non-main-workspace callers are denied.
func TestBotTaskMCP_StopAndDeleteLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "stop-project", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"stop-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	token := mintMCPToken(t, db, mainID)

	createTask := func(title string) api.BotTaskResponse {
		t.Helper()
		w := mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks", token,
			`{"title":"`+title+`","task_type":"agent","project_id":`+itoa(project.ID)+`}`)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var task api.BotTaskResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
		require.NotNil(t, task.WorkspaceID)
		return task
	}

	// 1. Stopping a queued task marks it cancelled; repeating is idempotent.
	task1 := createTask("queued task")
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task1.ID)+"/stop", token, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stopRes api.BotTaskStopResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stopRes))
	assert.True(t, stopRes.Stopped)
	assert.Equal(t, 0, stopRes.CancelledRuns)
	assert.Equal(t, "cancelled", stopRes.Task.Status)

	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task1.ID)+"/stop", token, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stopRes))
	assert.False(t, stopRes.Stopped)
	assert.Equal(t, "cancelled", stopRes.Task.Status)

	// 2. REST stop on a running task cancels its active run.
	task2 := createTask("running task")
	_, err = db.Exec(`UPDATE sessions SET status = 'running' WHERE id = ?`, task2.ID)
	require.NoError(t, err)
	var run2ID int64
	require.NoError(t, db.QueryRow(`INSERT INTO session_runs (bot_id, session_id, project_id, trigger_type, status, input_summary)
		VALUES (?, ?, ?, 'bot', 'running', 'run2') RETURNING id`, bot.ID, task2.ID, project.ID).Scan(&run2ID))

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/sessions/"+itoa(task2.ID)+"/stop", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stopRes))
	assert.True(t, stopRes.Stopped)
	assert.Equal(t, 1, stopRes.CancelledRuns)
	assert.Equal(t, "cancelled", stopRes.Task.Status)
	var runStatus, runError string
	require.NoError(t, db.QueryRow(`SELECT status, error FROM session_runs WHERE id = ?`, run2ID).Scan(&runStatus, &runError))
	assert.Equal(t, "cancelled", runStatus)
	assert.Contains(t, runError, "stopped")

	// 3. MCP delete of a cancelled task removes the record, keeps the run row
	// with task_id NULL, and cleans up the task-exclusive workspace.
	task2WS := *task2.WorkspaceID
	w = mcpBotReq(t, h, http.MethodDelete, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task2.ID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var delRes api.BotTaskDeleteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &delRes))
	assert.True(t, delRes.Deleted)
	assert.Equal(t, task2.ID, delRes.SessionID)

	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task2.ID), token, "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_NOT_FOUND", decodeErrorCode(t, w))
	var nullTaskID sql.NullInt64
	require.NoError(t, db.QueryRow(`SELECT session_id, status FROM session_runs WHERE id = ?`, run2ID).Scan(&nullTaskID, &runStatus))
	assert.False(t, nullTaskID.Valid)
	assert.Equal(t, "cancelled", runStatus)
	var wsCount int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = ?`, task2WS).Scan(&wsCount))
	assert.Equal(t, 0, wsCount, "task-exclusive workspace must be removed on delete")
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = ?`, mainID).Scan(&wsCount))
	assert.Equal(t, 1, wsCount, "Bot main workspace must be preserved")

	// 4. MCP delete of a running task stops it first (one stop flow).
	task3 := createTask("delete running")
	_, err = db.Exec(`UPDATE sessions SET status = 'running' WHERE id = ?`, task3.ID)
	require.NoError(t, err)
	var run3ID int64
	require.NoError(t, db.QueryRow(`INSERT INTO session_runs (bot_id, session_id, project_id, trigger_type, status, input_summary)
		VALUES (?, ?, ?, 'bot', 'running', 'run3') RETURNING id`, bot.ID, task3.ID, project.ID).Scan(&run3ID))
	w = mcpBotReq(t, h, http.MethodDelete, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task3.ID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, db.QueryRow(`SELECT session_id, status, error FROM session_runs WHERE id = ?`, run3ID).Scan(&nullTaskID, &runStatus, &runError))
	assert.False(t, nullTaskID.Valid)
	assert.Equal(t, "cancelled", runStatus)
	assert.Contains(t, runError, "stopped")

	// 5. REST DELETE still works on a cancelled/queued task and cleans its workspace.
	task1WS := *task1.WorkspaceID
	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(bot.ID)+"/sessions/"+itoa(task1.ID), "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task1.ID), token, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = ?`, task1WS).Scan(&wsCount))
	assert.Equal(t, 0, wsCount, "REST delete must clean up the task workspace")

	// 6. Task workspaces cannot stop/delete (main conversation only), and a
	// token for another workspace is rejected.
	task4 := createTask("permission target")
	taskToken := mintMCPToken(t, db, *task4.WorkspaceID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(*task4.WorkspaceID)+"/bot/tasks/"+itoa(task4.ID)+"/stop", taskToken, `{}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_MAIN_CHAT_ONLY", decodeErrorCode(t, w))
	w = mcpBotReq(t, h, http.MethodDelete, "/mcp/sessions/"+itoa(*task4.WorkspaceID)+"/bot/tasks/"+itoa(task4.ID), taskToken, "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_MAIN_CHAT_ONLY", decodeErrorCode(t, w))

	otherWS, err := q.CreateSession(ctx, store.CreateSessionParams{Title: "other", Path: "/tmp/other", Status: "queued", OwnerType: "user", OwnerID: 0, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	require.NoError(t, err)
	otherToken := mintMCPToken(t, db, otherWS.ID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task4.ID)+"/stop", otherToken, `{}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_TASK_WORKSPACE_MISMATCH", decodeErrorCode(t, w))
	w = mcpBotReq(t, h, http.MethodDelete, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(task4.ID), otherToken, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_TASK_WORKSPACE_MISMATCH", decodeErrorCode(t, w))

	// 7. Cross-Bot task ids are not found (Bot derived server-side).
	w = botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"other-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var otherBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherBot))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(otherBot.ID)+"/sessions",
		`{"task_type":"agent","title":"other bot task","project_id":`+itoa(project.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var otherTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherTask))

	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(otherTask.ID)+"/stop", token, `{}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_NOT_FOUND", decodeErrorCode(t, w))
	w = mcpBotReq(t, h, http.MethodDelete, "/mcp/sessions/"+itoa(mainID)+"/bot/tasks/"+itoa(otherTask.ID), token, "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_NOT_FOUND", decodeErrorCode(t, w))
}
