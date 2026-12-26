package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fetchBotMemories(t *testing.T, h http.Handler, botID int64, query string) []api.BotMemoryResponse {
	t.Helper()
	path := "/api/bots/" + itoa(botID) + "/memories?limit=200"
	if query != "" {
		path += "&" + query
	}
	w := botReq(t, h, http.MethodGet, path, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rows []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	return rows
}

func waitForBotMemory(t *testing.T, h http.Handler, botID int64, match func(api.BotMemoryResponse) bool) api.BotMemoryResponse {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range fetchBotMemories(t, h, botID, "") {
			if match(m) {
				return m
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for automatic Bot memory")
	return api.BotMemoryResponse{}
}

// TestBotMemoryAutoPipeline_NoManualMemoryAPICalls verifies that task outcomes,
// automation feedback and main-conversation agent turns produce traceable
// bot_memories automatically, and that an agent can search and correct them
// through the bot_memory_* MCP surface.
func TestBotMemoryAutoPipeline_NoManualMemoryAPICalls(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "auto-mem-project", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"auto-pipeline-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID
	mainToken := mintMCPToken(t, db, mainID)
	botBase := "/api/bots/" + itoa(bot.ID)

	// 1. Task completion produces a task_result memory without any memory API call.
	w = botReq(t, h, http.MethodPost, botBase+"/tasks",
		`{"task_type":"agent","title":"自动记忆任务","project_id":`+itoa(project.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	w = botReq(t, h, http.MethodPatch, botBase+"/tasks/"+itoa(task.ID), `{"status":"done"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	taskMem := waitForBotMemory(t, h, bot.ID, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceTaskResult && strings.Contains(m.SourceRef, "task:")
	})
	assert.Equal(t, "project", taskMem.Scope)
	assert.Equal(t, project.ID, taskMem.ScopeID)
	assert.Equal(t, "task_result", taskMem.Kind)
	assert.Equal(t, int64(1), taskMem.Version)
	assert.Greater(t, taskMem.Confidence, 0.0)
	assert.Contains(t, taskMem.SourceRef, itoa(task.ID))
	assert.Contains(t, taskMem.Content, "自动记忆任务")
	assert.Contains(t, taskMem.Content, "已完成")

	// 2. Automation run feedback produces an automation_feedback memory.
	w = botReq(t, h, http.MethodPost, botBase+"/automations",
		`{"name":"每日自动汇报","project_id":`+itoa(project.ID)+`,"schedule_spec":{},"trigger_spec":{},"action_spec":{"type":"create_task","task_type":"agent","title":"自动任务"},"enabled":true}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var auto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &auto))
	w = botReq(t, h, http.MethodPost, botBase+"/automations/"+itoa(auto.ID)+"/trigger", `{"trigger_ref":"manual:e2e"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var triggerResp api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &triggerResp))

	autoMem := waitForBotMemory(t, h, bot.ID, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceAutomationFeedback
	})
	assert.Equal(t, "project", autoMem.Scope)
	assert.Equal(t, "automation_feedback", autoMem.Kind)
	assert.Equal(t, int64(1), autoMem.Version)
	assert.Equal(t, "automation_run:"+itoa(triggerResp.Run.ID), autoMem.SourceRef)
	assert.Contains(t, autoMem.Content, "每日自动汇报")
	assert.Contains(t, autoMem.Content, "执行成功")

	// 3. Main-conversation agent turn: user correction + bot reflection are
	// captured from the agent_done event on the shared event bus.
	insertMsg := func(id, role, content, messageID string) {
		t.Helper()
		require.NoError(t, q.CreateAgentMessage(ctx, store.CreateAgentMessageParams{
			ID: id, WorkspaceID: mainID, Role: role, Content: content,
			MessageID: messageID, EventType: "text",
		}))
	}
	insertMsg("e2e-user-1", "user", "不对，以后发布前先跑 smoke tests", "turn-e2e-1")
	reply := "明白了，结论是我们约定以后发布前先运行 smoke tests 并确认回滚步骤。"
	insertMsg("e2e-assistant-1", "assistant", reply, "turn-e2e-1")
	srv.EventBus().Publish(event.OutputEvent{
		Type:        event.EventAgentDone,
		Content:     reply,
		WorkspaceId: mainID,
		Ts:          time.Now().UnixMilli(),
	})

	correction := waitForBotMemory(t, h, bot.ID, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceUserCorrection && strings.Contains(m.Content, "smoke tests")
	})
	assert.Equal(t, "user", correction.Scope)
	assert.Equal(t, "preference", correction.Kind)
	assert.Equal(t, int64(1), correction.Version)
	assert.Contains(t, correction.SourceRef, "e2e-user-1")
	assert.Equal(t, service.BotMemoryConfidenceUserCorrection, correction.Confidence)

	reflection := waitForBotMemory(t, h, bot.ID, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceBotReflection
	})
	assert.Equal(t, "bot", reflection.Scope)
	assert.Equal(t, "reflection", reflection.Kind)
	assert.Contains(t, reflection.SourceRef, "turn-e2e-1")
	assert.Contains(t, reflection.Content, "主对话结论")

	// Event replay is idempotent: counts stay stable. Wait for any in-flight
	// background task-result capture to settle before measuring.
	stableCount := -1
	for i := 0; i < 40; i++ {
		cur := len(fetchBotMemories(t, h, bot.ID, ""))
		if cur == stableCount {
			break
		}
		stableCount = cur
		time.Sleep(25 * time.Millisecond)
	}
	before := len(fetchBotMemories(t, h, bot.ID, ""))
	srv.EventBus().Publish(event.OutputEvent{
		Type:        event.EventAgentDone,
		Content:     reply,
		WorkspaceId: mainID,
		Ts:          time.Now().UnixMilli(),
	})
	time.Sleep(150 * time.Millisecond)
	assert.Equal(t, before, len(fetchBotMemories(t, h, bot.ID, "")))

	// 4. An agent can search the auto-written memories through bot_memory_search
	// and correct one via bot_memory_update.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/workspaces/"+itoa(mainID)+"/bot/memories?query=smoke", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var searchResp mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &searchResp))
	seenCorrection := false
	for _, hit := range searchResp.Memories {
		if hit.Memory.ID == correction.ID {
			seenCorrection = true
		}
	}
	assert.True(t, seenCorrection, "agent must find the auto-written correction via bot_memory_search")

	w = mcpBotReq(t, h, http.MethodPatch, "/mcp/workspaces/"+itoa(mainID)+"/bot/memories/"+itoa(correction.ID), mainToken,
		`{"content":"用户偏好：发布前先运行 smoke tests 并检查回滚步骤","confidence":0.95,"source_type":"user_correction"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var corrected api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &corrected))
	assert.Equal(t, int64(2), corrected.Version)
	assert.Contains(t, corrected.Content, "检查回滚步骤")
	assert.Equal(t, 0.95, corrected.Confidence)

	// 5. Audit trail is complete: automatic writes are marked with the system
	// actor and the correction is audited.
	w = botReq(t, h, http.MethodGet, botBase+"/audit-events?limit=100", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var events []api.BotAuditEventResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &events))
	autoWrites, autoUpdates := 0, 0
	for _, ev := range events {
		if ev.Outcome != service.BotAuditOutcomeAllowed {
			continue
		}
		switch ev.EventType {
		case service.BotAuditEventMemoryAutoWrite:
			autoWrites++
			assert.Equal(t, service.BotAssetActorSystem, ev.Actor)
		case service.BotAuditEventMemoryUpdate:
			autoUpdates++
			assert.Equal(t, service.BotMemoryActorBot, ev.Actor)
		}
	}
	assert.GreaterOrEqual(t, autoWrites, 4, "task, automation, correction and reflection auto writes must be audited")
	assert.Equal(t, 1, autoUpdates)
}
