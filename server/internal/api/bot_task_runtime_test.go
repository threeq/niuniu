package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotHandler_TaskRunningChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Create a Bot whose default project resolves agent/terminal tasks.
	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"runner","default_project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	// Agent task gets a real workspace automatically.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"agent","title":"fix build","source":"bot","source_ref":"chat:7"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var agentTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &agentTask))
	require.NotNil(t, agentTask.WorkspaceID)
	assert.Equal(t, p1.ID, *agentTask.ProjectID)
	assert.Equal(t, "queued", agentTask.Status)

	// The workspace exists on disk under a controlled workspace directory and
	// carries the bot task linkage in the generic workspace listing.
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(*agentTask.WorkspaceID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var wsResp api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &wsResp))
	assert.DirExists(t, wsResp.Path)
	assert.Equal(t, "p1", *wsResp.ProjectName)
	require.NotNil(t, wsResp.BotTaskID)
	assert.Equal(t, agentTask.ID, *wsResp.BotTaskID)
	assert.Equal(t, "agent", wsResp.BotTaskType)
	assert.Equal(t, "queued", wsResp.BotTaskStatus)

	// Project-side view lists the same task/workspace.
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(p1.ID)+"/bot-tasks", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var projectTasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectTasks))
	require.Len(t, projectTasks, 1)
	assert.Equal(t, agentTask.ID, projectTasks[0].ID)
	require.NotNil(t, projectTasks[0].WorkspaceID)
	assert.Equal(t, *agentTask.WorkspaceID, *projectTasks[0].WorkspaceID)

	// Status updates are reflected on both sides (same underlying row).
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID), `{"status":"running"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(p1.ID)+"/bot-tasks", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectTasks))
	require.Len(t, projectTasks, 1)
	assert.Equal(t, "running", projectTasks[0].Status)

	// Terminal task rejects arbitrary host path fields outright.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"terminal","title":"escape","path":"/etc"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "WORKSPACE_PATH_NOT_ALLOWED", decodeErrorCode(t, w))

	// Terminal task without a project gets an owner-controlled sandbox workspace.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"terminal","title":"sandbox","source":"user","sandbox":true}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var termTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &termTask))
	require.NotNil(t, termTask.WorkspaceID)
	assert.Nil(t, termTask.ProjectID)
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(*termTask.WorkspaceID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var termWS api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &termWS))
	assert.DirExists(t, termWS.Path)
	assert.Contains(t, filepath.ToSlash(termWS.Path), "/workspaces/")

	// Linking a terminal task to a workspace pointing at an arbitrary host path
	// is rejected.
	hostDir := t.TempDir()
	evil, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "host-dir", Path: hostDir, Status: "created",
		OwnerType: "user", OwnerID: 0, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"terminal","title":"evil","workspace_id":`+itoa(evil.ID)+`}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "WORKSPACE_PATH_NOT_ALLOWED", decodeErrorCode(t, w))

	// Terminal task workspaces refuse agent sessions.
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(*termTask.WorkspaceID)+"/agent/start", `{}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "TERMINAL_TASK_AGENT_DISABLED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(*termTask.WorkspaceID)+"/messages", `{"content":"hi"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "TERMINAL_TASK_AGENT_DISABLED", decodeErrorCode(t, w))

	// Manual terminal shell: restart works and stop returns the workspace idle.
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(*termTask.WorkspaceID)+"/terminal/restart", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(*termTask.WorkspaceID)+"/agent/status", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var statusResp map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &statusResp))
	assert.Equal(t, "running", statusResp["status"])
	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(*termTask.WorkspaceID)+"/terminal/stop", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(*termTask.WorkspaceID)+"/agent/status", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &statusResp))
	assert.Equal(t, "idle", statusResp["status"])

	// Task-scoped runs allow multiple runs under one task.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/runs", `{"trigger_type":"message"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/runs", `{"trigger_type":"manual"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runs []api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runs))
	assert.Len(t, runs, 2)

	// Archive/restore convenience endpoints preserve runs.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/archive", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var archived api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &archived))
	assert.Equal(t, "archived", archived.Status)
	assert.NotNil(t, archived.ArchivedAt)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runs))
	assert.Len(t, runs, 2)
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/"+itoa(agentTask.ID)+"/restore", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var restored api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &restored))
	assert.Equal(t, "queued", restored.Status)
	assert.Nil(t, restored.ArchivedAt)
}

func TestBotHandler_TerminalWorkspacePathTamperFailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"term-bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"terminal","title":"sandbox"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.WorkspaceID)

	outside := t.TempDir()
	_, err := db.Exec(`UPDATE workspaces SET path = ? WHERE id = ?`, outside, *task.WorkspaceID)
	require.NoError(t, err)

	w = botReq(t, h, http.MethodPost, "/api/workspaces/"+itoa(*task.WorkspaceID)+"/terminal/restart", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "WORKSPACE_PATH_NOT_ALLOWED", decodeErrorCode(t, w))
	_, statErr := os.Stat(outside)
	assert.NoError(t, statErr)
}
