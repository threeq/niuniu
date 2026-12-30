package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupBotManagementTest(t *testing.T) (*gin.Engine, *sql.DB, *store.Queries, int64, api.BotResponse, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "mgmt-project", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"mgmt-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	token := mintMCPToken(t, db, *bot.MainSessionID)
	return h, db, q, project.ID, bot, token
}

func TestBotManagementMCP_AutomationLifecycle(t *testing.T) {
	h, _, _, projectID, bot, token := setupBotManagementTest(t)
	mainID := *bot.MainSessionID
	base := "/mcp/sessions/" + itoa(mainID) + "/bot/automations"

	createBody := `{"name":"每日巡检","project_id":` + itoa(projectID) + `,` +
		`"schedule_spec":{"type":"daily","time":"09:00"},` +
		`"trigger_spec":{"type":"manual"},` +
		`"action_spec":{"type":"create_task","title":"巡检任务","description":"检查项目状态"}}`
	w := mcpBotReq(t, h, http.MethodPost, base, token, createBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var auto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &auto))
	assert.Equal(t, "每日巡检", auto.Name)
	assert.True(t, auto.Enabled)
	require.NotNil(t, auto.ProjectID)

	// List + get.
	w = mcpBotReq(t, h, http.MethodGet, base, token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, auto.ID, list[0].ID)

	w = mcpBotReq(t, h, http.MethodGet, base+"/"+itoa(auto.ID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Disable -> trigger is rejected as disabled.
	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(auto.ID)+"/disable", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var disabled api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &disabled))
	assert.False(t, disabled.Enabled)

	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(auto.ID)+"/trigger", token, `{}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_AUTOMATION_DISABLED", decodeErrorCode(t, w))

	// Enable + trigger creates a run and a task; runs list/get expose it.
	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(auto.ID)+"/enable", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(auto.ID)+"/trigger", token,
		`{"idempotency_key":"manual-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var trig api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &trig))
	assert.Equal(t, service.BotAutomationRunSuccess, trig.Run.Status)
	require.NotNil(t, trig.Task)
	assert.Equal(t, "巡检任务", trig.Task.Title)

	w = mcpBotReq(t, h, http.MethodGet, base+"/"+itoa(auto.ID)+"/runs", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runs []api.BotAutomationRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runs))
	require.Len(t, runs, 1)
	assert.Equal(t, trig.Run.ID, runs[0].ID)

	w = mcpBotReq(t, h, http.MethodGet, base+"/"+itoa(auto.ID)+"/runs/"+itoa(trig.Run.ID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Update name.
	w = mcpBotReq(t, h, http.MethodPatch, base+"/"+itoa(auto.ID), token, `{"name":"每小时巡检"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.Equal(t, "每小时巡检", updated.Name)

	// Delete.
	w = mcpBotReq(t, h, http.MethodDelete, base+"/"+itoa(auto.ID), token, "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = mcpBotReq(t, h, http.MethodGet, base, token, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list)
}

func TestBotManagementMCP_SkillAndConnectorLifecycle(t *testing.T) {
	h, _, _, _, bot, token := setupBotManagementTest(t)
	mainID := *bot.MainSessionID
	skillBase := "/mcp/sessions/" + itoa(mainID) + "/bot/skills"

	// Skill create/get/list/validate/disable/enable/update/versions/rollback.
	w := mcpBotReq(t, h, http.MethodPost, skillBase, token,
		`{"key":"daily-report","name":"日报","content":"When asked for a daily report, summarize open issues and blockers."}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotNil(t, created.Asset)
	skillID := created.Asset.ID

	w = mcpBotReq(t, h, http.MethodGet, skillBase+"/"+itoa(skillID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodGet, skillBase, token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var skills []api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &skills))
	require.Len(t, skills, 1)

	w = mcpBotReq(t, h, http.MethodPost, skillBase+"/"+itoa(skillID)+"/validate", token, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodPost, skillBase+"/"+itoa(skillID)+"/disable", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var disabled api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &disabled))
	assert.Equal(t, "archived", disabled.Status)

	w = mcpBotReq(t, h, http.MethodPost, skillBase+"/"+itoa(skillID)+"/enable", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodPatch, skillBase+"/"+itoa(skillID), token,
		`{"content":"When asked for a daily report, list open issues, blockers and next actions."}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodGet, skillBase+"/"+itoa(skillID)+"/versions", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var versions []api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &versions))
	require.GreaterOrEqual(t, len(versions), 2)

	// Connector create/get/update/disable/enable/delete.
	connBase := "/mcp/sessions/" + itoa(mainID) + "/bot/connectors"
	w = mcpBotReq(t, h, http.MethodPost, connBase, token,
		`{"kind":"mcp","key":"demo-mcp","name":"Demo MCP","target_ref":"mcp.server.demo","allowed_operations":["read"],"approval_mode":"sensitive"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var conn api.BotConnectorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conn))
	assert.Equal(t, "demo-mcp", conn.Key)

	w = mcpBotReq(t, h, http.MethodGet, connBase, token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodGet, connBase+"/"+itoa(conn.ID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodPatch, connBase+"/"+itoa(conn.ID), token, `{"name":"Demo MCP v2"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodPost, connBase+"/"+itoa(conn.ID)+"/disable", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = mcpBotReq(t, h, http.MethodPost, connBase+"/"+itoa(conn.ID)+"/enable", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodDelete, connBase+"/"+itoa(conn.ID), token, "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestBotManagementMCP_MemoryLifecycle(t *testing.T) {
	h, _, _, _, bot, token := setupBotManagementTest(t)
	mainID := *bot.MainSessionID
	base := "/mcp/sessions/" + itoa(mainID) + "/bot"

	// Seed a memory through the Bot API (the Bot memory write pipeline owns creation).
	w := botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/memories",
		`{"scope":"bot","content":"用户偏好每天早上的中文简报"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	memID := created.Memory.ID

	w = mcpBotReq(t, h, http.MethodGet, base+"/memories/list", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var memories struct {
		Memories []api.BotMemoryResponse `json:"memories"`
		Count    int                     `json:"count"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &memories))
	require.Len(t, memories.Memories, 1)

	w = mcpBotReq(t, h, http.MethodGet, base+"/memories/"+itoa(memID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodPatch, base+"/memories/"+itoa(memID), token,
		`{"content":"用户偏好每天早上 8 点的中文简报"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.Contains(t, updated.Content, "8 点")

	w = mcpBotReq(t, h, http.MethodPost, base+"/memory-retrieve", token,
		`{"scopes":[{"scope":"bot"}],"query":"简报"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodDelete, base+"/memories/"+itoa(memID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodGet, base+"/memories/"+itoa(memID), token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var deleted api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &deleted))
	assert.NotNil(t, deleted.DeletedAt)

	w = mcpBotReq(t, h, http.MethodPost, base+"/memories/"+itoa(memID)+"/restore", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodPost, base+"/memory-upkeep/run", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodGet, base+"/memory-versions", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestBotManagementMCP_ExternalContentRequiresApproval(t *testing.T) {
	h, _, q, projectID, bot, token := setupBotManagementTest(t)
	mainID := *bot.MainSessionID
	base := "/mcp/sessions/" + itoa(mainID) + "/bot/automations"
	t.Cleanup(func() { service.ClearWorkspaceInputSource(mainID) })

	// Simulate external content (IM) delivered into the main conversation. Even
	// if the caller claims source_type=user_message, the server tracker wins.
	service.MarkWorkspaceInputSource(mainID, service.WorkspaceInputSourceExternalIM)

	createBody := `{"name":"外部内容创建的自动化","project_id":` + itoa(projectID) + `,` +
		`"trigger_spec":{"type":"manual"},` +
		`"action_spec":{"type":"create_task","title":"外部任务"},` +
		`"source_type":"user_message"}`
	w := mcpBotReq(t, h, http.MethodPost, base, token, createBody)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var pending service.BotManagementActionDecision
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pending))
	assert.Equal(t, service.BotPolicyStatusPendingApproval, pending.Status)
	assert.True(t, pending.RequiresApproval)
	assert.True(t, pending.UntrustedData)
	require.Greater(t, pending.ApprovalRequestID, int64(0))

	// Nothing was created while pending.
	w = mcpBotReq(t, h, http.MethodGet, base, token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list)

	// Owner approves the pending request, then the same action succeeds with the
	// approval request id.
	askReq, err := q.GetAskUserRequest(context.Background(), pending.ApprovalRequestID)
	require.NoError(t, err)
	var questions []struct {
		Question string `json:"question"`
	}
	require.NoError(t, json.Unmarshal([]byte(askReq.QuestionsJson), &questions))
	require.NotEmpty(t, questions)
	approveBody, _ := json.Marshal(map[string]any{
		"answers": []map[string]any{{"question": questions[0].Question, "labels": []string{"批准"}}},
	})
	w = botReq(t, h, http.MethodPost, "/api/agent-ask-user-decisions/"+itoa(pending.ApprovalRequestID), string(approveBody))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	retryPath := base + "?approval_request_id=" + itoa(pending.ApprovalRequestID)
	w = mcpBotReq(t, h, http.MethodPost, retryPath, token, createBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Approval is single-use: reusing the same approval id is rejected.
	w = mcpBotReq(t, h, http.MethodPost, retryPath, token,
		`{"name":"第二个自动化","project_id":`+itoa(projectID)+`,"trigger_spec":{"type":"manual"},"action_spec":{"type":"create_task","title":"x"}}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_APPROVAL_INVALID", decodeErrorCode(t, w))
}

func TestBotManagementMCP_MainWorkspaceOnlyAndAuthz(t *testing.T) {
	h, db, q, projectID, bot, token := setupBotManagementTest(t)
	ctx := context.Background()

	// Create a formal task via MCP so we get a task workspace token.
	w := mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/tasks", token,
		`{"title":"子任务","task_type":"agent","project_id":`+itoa(projectID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.WorkspaceID)
	taskToken := mintMCPToken(t, db, *task.WorkspaceID)

	// Task workspaces cannot perform Bot management actions.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(*task.WorkspaceID)+"/bot/automations", taskToken, "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MANAGEMENT_MAIN_CHAT_ONLY", decodeErrorCode(t, w))

	// A token for an unrelated workspace cannot target the main workspace.
	other, err := q.CreateSession(ctx, store.CreateSessionParams{Title: "other", Path: "/tmp/other", Status: "queued", OwnerType: "user", OwnerID: 0, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	require.NoError(t, err)
	otherToken := mintMCPToken(t, db, other.ID)
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/skills", otherToken, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
}
