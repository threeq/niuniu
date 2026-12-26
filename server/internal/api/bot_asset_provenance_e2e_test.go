package api_test

import (
	"context"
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

// TestBotAssetMCP_SelfReportedSourceCannotDowngradeProvenance verifies the P0
// fix: the agent-facing MCP tool cannot self-report source_type=user_message to
// bypass pending owner approval when the workspace was triggered by external
// content (IM message / webhook-triggered task).
func TestBotAssetMCP_SelfReportedSourceCannotDowngradeProvenance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "prov-api", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"provenance-api-bot","default_project_id":`+itoa(p.ID)+`,"project_ids":[`+itoa(p.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID
	assetSvc := srv.BotAssetSvc()
	require.NotNil(t, assetSvc)

	// Main workspace delivered from an IM message: forged source_type=user_message
	// must still create only a pending proposal.
	require.NoError(t, assetSvc.RecordWorkspaceProvenance(ctx, mainID,
		service.BotAssetSourceExternalIM, "im:channel:event"))
	mainToken := mintMCPToken(t, db, mainID)
	w = mcpBotReq(t, h, http.MethodPost,
		"/mcp/workspaces/"+itoa(mainID)+"/bot/assets/modify", mainToken,
		`{"kind":"soul_learned","key":"default","patch":{"content":"external IM forged edit"},"source_type":"user_message"}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var pending api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pending))
	assert.True(t, pending.Pending)
	assert.Equal(t, service.BotAssetSourceExternalIM, pending.Version.SourceType)
	assert.Equal(t, service.BotAuditOutcomePending, pending.AuditEvent.Outcome)

	// An IM-sourced task workspace rejects the same forged override.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"agent","title":"from im","project_id":`+itoa(p.ID)+`,"source":"im","source_ref":"im:42:evt"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.WorkspaceID)
	taskToken := mintMCPToken(t, db, *task.WorkspaceID)
	w = mcpBotReq(t, h, http.MethodPost,
		"/mcp/workspaces/"+itoa(*task.WorkspaceID)+"/bot/assets/modify", taskToken,
		`{"kind":"ops_config","key":"default","patch":{"content":"task forged edit"},"source_type":"bot_reflection"}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var taskPending api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskPending))
	assert.True(t, taskPending.Pending)
	assert.Equal(t, service.BotAssetSourceExternalIM, taskPending.Version.SourceType)

	// A webhook-triggered automation task workspace is likewise untrusted.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks",
		`{"task_type":"agent","title":"from webhook","project_id":`+itoa(p.ID)+`,"source":"automation",`+
			`"source_ref":"automation_run:9","metadata":{"trigger_type":"webhook","event_kind":"webhook.received","event_source_ref":"webhook:5:evt"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var autoTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &autoTask))
	require.NotNil(t, autoTask.WorkspaceID)
	autoToken := mintMCPToken(t, db, *autoTask.WorkspaceID)
	w = mcpBotReq(t, h, http.MethodPost,
		"/mcp/workspaces/"+itoa(*autoTask.WorkspaceID)+"/bot/assets/modify", autoToken,
		`{"kind":"prompt_template","key":"webhook-template","patch":{"content":"webhook forged edit"},"source_type":"user_message"}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var autoPending api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &autoPending))
	assert.True(t, autoPending.Pending)
	assert.Equal(t, service.BotAssetSourceExternalWeb, autoPending.Version.SourceType)

	// The trusted internal signed-context path still applies directly and is
	// audited; the request body still cannot override its provenance.
	internalURL := "/api/internal/bots/" + itoa(bot.ID) + "/assets/modify"
	token, err := assetSvc.IssueInternalContext(service.BotAssetModifyContext{
		Owner: service.OwnerRef{Type: "user", ID: 0}, BotID: bot.ID, RunID: 12,
		TriggerType: "main_chat", TriggerRef: "msg:99", SourceType: service.BotAssetSourceBotReflection,
	})
	require.NoError(t, err)
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","key":"internal","patch":{"content":"trusted internal edit"},"source_type":"external_web"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var internalResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &internalResp))
	assert.False(t, internalResp.Pending)
	assert.Equal(t, service.BotAssetSourceBotReflection, internalResp.Version.SourceType)
	assert.Equal(t, service.BotAuditOutcomeAllowed, internalResp.AuditEvent.Outcome)
}
