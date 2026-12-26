package api_test

import (
	"context"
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
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID

	token := mintMCPToken(t, db, mainID)

	// Create a formal Agent task with explicit project.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(mainID)+"/bot/tasks", token,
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
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/workspaces/"+itoa(mainID)+"/bot/projects", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var projects []api.BotProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projects))
	require.Len(t, projects, 1)
	assert.Equal(t, "epic7-compat", projects[0].ProjectName)

	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(mainID)+"/bot/tasks", token,
		`{"title":"按项目名创建","task_type":"agent","project_name":"epic7-compat"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var byName api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &byName))
	require.NotNil(t, byName.ProjectID)
	assert.Equal(t, project.ID, *byName.ProjectID)

	// The task is a formal record visible in the Bot task list API.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasks))
	require.Len(t, tasks, 2)
	ids := map[int64]bool{tasks[0].ID: true, tasks[1].ID: true}
	assert.True(t, ids[task.ID])
	assert.True(t, ids[byName.ID])

	// MCP list and get report the same task.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/workspaces/"+itoa(mainID)+"/bot/tasks?task_type=agent", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 2)
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/workspaces/"+itoa(mainID)+"/bot/tasks/"+itoa(task.ID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Token for a different workspace cannot create tasks here.
	other, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "other", Path: "/tmp/other", Status: "created", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	otherToken := mintMCPToken(t, db, other.ID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(mainID)+"/bot/tasks", otherToken, `{"title":"越权任务"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_TASK_WORKSPACE_MISMATCH", decodeErrorCode(t, w))

	// A task workspace cannot create further formal tasks.
	require.NotNil(t, task.WorkspaceID)
	taskToken := mintMCPToken(t, db, *task.WorkspaceID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(*task.WorkspaceID)+"/bot/tasks", taskToken, `{"title":"子任务"}`)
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
	require.NotNil(t, bot.MainWorkspaceID)
	token := mintMCPToken(t, db, *bot.MainWorkspaceID)

	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(*bot.MainWorkspaceID)+"/bot/tasks", token,
		`{"title":"无项目任务","task_type":"agent"}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks", "")
	require.Equal(t, http.StatusOK, w.Code)
	var tasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasks))
	assert.Empty(t, tasks, "clarification must not persist a task")
}
