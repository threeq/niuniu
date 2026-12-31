package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotTaskContinue_MCPFlowMainChatOnlyAndValidation(t *testing.T) {
	e := newBotTaskDAGAPIEnv(t)
	mainTasks := "/mcp/sessions/" + itoa(e.bot.MainSessionID.Int64) + "/bot/tasks"

	task := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "可继续老任务", "project_id": e.project.ID,
		"description": "原任务描述", "instructions": "原任务要求",
	})
	// Start then stop to produce a cancelled (continuable) Agent task.
	w := mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(task.ID)+"/start", e.mainToken, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, err := e.svc.StopBotTask(t.Context(), e.owner, e.bot.ID, task.ID)
	require.NoError(t, err)
	cancelled, err := e.svc.GetBotTask(t.Context(), e.owner, e.bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusCancelled, cancelled.Status)

	before := len(e.deliverer.snapshot())
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(task.ID)+"/continue", e.mainToken,
		`{"instruction":"补充边界用例并重新验证"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp api.BotTaskContinueResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, task.ID, resp.Task.ID)
	assert.Equal(t, service.BotTaskStatusRunning, resp.Task.Status)
	assert.Equal(t, service.BotRunStatusRunning, resp.Run.Status)
	assert.Equal(t, "补充边界用例并重新验证", resp.Message.Content)
	assert.Equal(t, service.BotTaskMessageKindInstruction, resp.Message.Kind)
	require.NotNil(t, resp.Message.DeliveredAt)

	calls := e.deliverer.snapshot()
	require.Len(t, calls, before+1)
	last := calls[len(calls)-1]
	assert.Equal(t, task.ID, last.WorkspaceID)
	assert.Contains(t, last.Content, "补充边界用例并重新验证")
	assert.Contains(t, last.Content, "原任务描述")
	assert.Contains(t, last.Content, "原任务要求")

	// Missing instruction → 400.
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(task.ID)+"/continue", e.mainToken, `{}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// Task-workspace token (non-main session) cannot call continue → 403.
	taskToken := mintMCPToken(t, e.db, task.ID)
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(task.ID)+"/continue", taskToken,
		`{"instruction":"越权"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Another Bot's main token cannot continue this Bot's task → 404.
	otherMain := "/mcp/sessions/" + itoa(e.otherBot.MainSessionID.Int64) + "/bot/tasks"
	w = mcpBotReq(t, e.engine, http.MethodPost, otherMain+"/"+itoa(task.ID)+"/continue", e.otherToken,
		`{"instruction":"跨 Bot"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
