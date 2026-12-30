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

func TestBotObservabilityE2E_StatsEvalAuditAndSafetyControls(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	project, err := q.CreateProject(ctx, store.CreateProjectParams{
		Name: "ops-project", OwnerType: "user", OwnerID: 0,
	})
	require.NoError(t, err)
	h := srv.Engine()

	// Create Bot linked to the project.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"可观测 Bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// Task create + run lifecycle feed the stats endpoint.
	w = botReq(t, h, http.MethodPost, base+"/sessions",
		`{"task_type":"agent","title":"审计任务","source":"user"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))

	w = botReq(t, h, http.MethodPost, base+"/runs",
		`{"project_id":`+itoa(project.ID)+`,"trigger_type":"message","trigger_ref":"msg-1","input_summary":"do work"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var run api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))

	w = botReq(t, h, http.MethodPatch, base+"/runs/"+itoa(run.ID),
		`{"status":"done","cost_usd":0.25,"input_tokens":120,"output_tokens":60,"cache_read_tokens":30}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodGet, base+"/stats", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stats service.BotStats
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stats))
	assert.Equal(t, 1, stats.TotalRuns)
	assert.Equal(t, 1, stats.CompletedRuns)
	assert.InDelta(t, 1.0, stats.SuccessRate, 1e-9)
	assert.InDelta(t, 0.25, stats.CostUSD, 1e-9)
	assert.Equal(t, int64(120), stats.Tokens.Input)
	assert.Equal(t, int64(60), stats.Tokens.Output)
	assert.Equal(t, int64(30), stats.Tokens.CacheRead)
	assert.Equal(t, int64(210), stats.Tokens.Total)
	require.Len(t, stats.Projects, 1)
	assert.Equal(t, "ops-project", stats.Projects[0].ProjectName)
	assert.Equal(t, 1, stats.Projects[0].RunCount)
	assert.Equal(t, 1, stats.Tasks.Total)

	// Filtered stats by project.
	w = botReq(t, h, http.MethodGet, base+"/stats?project_id="+itoa(project.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	// Invalid timestamp is rejected.
	w = botReq(t, h, http.MethodGet, base+"/stats?since=not-a-time", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Evaluation summary.
	w = botReq(t, h, http.MethodGet, base+"/evaluation?window_days=14", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var evaluation service.BotEvaluation
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &evaluation))
	assert.Equal(t, 14, evaluation.WindowDays)
	assert.NotNil(t, evaluation.Eval.Recent)
	assert.NotNil(t, evaluation.Memory.ByScope)
	assert.Equal(t, "healthy", evaluation.Health)

	// Seed an asset (v1) then update to v2 so rollback has a target.
	w = botReq(t, h, http.MethodPost, base+"/assets",
		`{"kind":"sop","key":"runbook","content":"v1 content"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var assetResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &assetResp))
	require.NotNil(t, assetResp.Asset)
	w = botReq(t, h, http.MethodPatch, base+"/assets/"+itoa(assetResp.Asset.ID),
		`{"content":"v2 content","base_version":1}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Security audit exposes categories and events (task/config events audited).
	w = botReq(t, h, http.MethodGet, base+"/security-audit", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var audit service.BotSecurityAudit
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &audit))
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryTaskConfig], 2)
	assert.NotEmpty(t, audit.Events)
	w = botReq(t, h, http.MethodGet, base+"/security-audit?category=task_config_change&event_type=task_create", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var filtered service.BotSecurityAudit
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &filtered))
	require.Len(t, filtered.Events, 1)
	assert.Equal(t, service.BotAuditEventTaskCreate, filtered.Events[0].EventType)
	w = botReq(t, h, http.MethodGet, base+"/security-audit?category=bogus", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Safety state starts unpaused with kill switch off.
	w = botReq(t, h, http.MethodGet, base+"/safety", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var safety service.BotSafetyState
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &safety))
	assert.False(t, safety.KillSwitchEnabled)
	assert.Equal(t, "active", safety.BotStatus)

	// Pause / resume.
	w = botReq(t, h, http.MethodPost, base+"/pause", `{"reason":"maintenance"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var pauseResp struct {
		Bot api.BotResponse `json:"bot"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pauseResp))
	assert.Equal(t, "paused", pauseResp.Bot.Status)
	w = botReq(t, h, http.MethodPost, base+"/resume", `{"reason":"done"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Automation + stop-all.
	w = botReq(t, h, http.MethodPost, base+"/automations",
		`{"name":"daily","project_id":`+itoa(project.ID)+`,"schedule_spec":{"type":"daily","time":"09:00"},"trigger_spec":{"type":"event","events":["issue.created"]},"action_spec":{"type":"create_task","task_type":"agent","title":"auto task"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var auto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &auto))
	w = botReq(t, h, http.MethodPost, base+"/automations/stop-all", `{"reason":"pause all"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stopResp struct {
		DisabledCount int     `json:"disabled_count"`
		AutomationIDs []int64 `json:"automation_ids"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stopResp))
	assert.Equal(t, 1, stopResp.DisabledCount)
	assert.Equal(t, []int64{auto.ID}, stopResp.AutomationIDs)

	// Kill switch ON blocks task and run creation; OFF restores.
	w = botReq(t, h, http.MethodPost, base+"/kill-switch", `{"enabled":true,"reason":"incident"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ksResp struct {
		Control service.BotSafetyControl `json:"control"`
		State   service.BotSafetyState   `json:"state"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ksResp))
	assert.True(t, ksResp.Control.KillSwitchEnabled)
	assert.True(t, ksResp.State.KillSwitchEnabled)
	assert.Equal(t, "incident", ksResp.State.KillSwitchReason)

	w = botReq(t, h, http.MethodPost, base+"/sessions",
		`{"task_type":"agent","title":"blocked","source":"user"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_KILL_SWITCH_ENABLED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/runs",
		`{"project_id":`+itoa(project.ID)+`,"trigger_type":"manual"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = botReq(t, h, http.MethodPost, base+"/kill-switch", `{"enabled":false,"reason":"resolved"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Emergency rollback of the explicit asset restores v1 content and pauses
	// the Bot.
	w = botReq(t, h, http.MethodPost, base+"/emergency-rollback",
		`{"asset_id":`+itoa(assetResp.Asset.ID)+`,"version":1,"reason":"revert bad edit"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rb service.BotEmergencyRollbackResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rb))
	require.Len(t, rb.RolledBack, 1)
	assert.Equal(t, int64(1), rb.RolledBack[0].ToVersion)
	assert.True(t, rb.BotPaused)
	assert.NotEmpty(t, rb.AuditEventIDs)

	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(assetResp.Asset.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var restored api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &restored))
	assert.Equal(t, "v1 content", restored.Content)
	assert.Equal(t, int64(3), restored.CurrentVersion)

	// Audit trail now includes task creation and safety events.
	w = botReq(t, h, http.MethodGet, base+"/security-audit?category=safety_control", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var safetyAudit service.BotSecurityAudit
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &safetyAudit))
	assert.GreaterOrEqual(t, len(safetyAudit.Events), 4)

	// Missing bot returns 404.
	w = botReq(t, h, http.MethodGet, "/api/bots/999999/stats", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}
