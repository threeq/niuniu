package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeAutomationError(t *testing.T, body []byte) api.ErrorResponse {
	t.Helper()
	var resp api.ErrorResponse
	require.NoError(t, json.Unmarshal(body, &resp))
	return resp
}

func TestBotAutomationE2E_CRUDTriggerRunsAndConstraints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "alpha", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Create a Bot with a default project.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"自动化助手","default_project_id":`+itoa(p1.ID)+`,"project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	// Create an automation with schedule, event trigger and create_task action.
	action := `{"type":"create_task","task_type":"agent","title":"定时巡检","limits":{"max_runs_per_hour":2}}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/automations",
		`{"name":"每日巡检","schedule_spec":{"type":"daily","time":"09:00"},"trigger_spec":{"type":"event","events":["issue.created"]},"action_spec":`+action+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var auto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &auto))
	assert.Equal(t, bot.ID, auto.BotID)
	assert.True(t, auto.Enabled)
	assert.Equal(t, int64(1), auto.Version)
	require.NotNil(t, auto.NextRunAt)
	assert.True(t, auto.NextRunAt.After(time.Now().Add(-time.Minute)))
	var sched map[string]any
	require.NoError(t, json.Unmarshal(auto.ScheduleSpec, &sched))
	assert.Equal(t, "daily", sched["type"])

	// List + get.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/automations?enabled=true", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// PATCH name + disable clears next_run_at.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID),
		`{"name":"每日巡检 v2","enabled":false}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.Equal(t, "每日巡检 v2", updated.Name)
	assert.False(t, updated.Enabled)
	assert.Nil(t, updated.NextRunAt)
	assert.Equal(t, int64(2), updated.Version)

	// Disabled automations do not execute and manual trigger is rejected.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/trigger", `{}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_AUTOMATION_DISABLED", decodeErrorCode(t, w))

	// Enable again.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/enable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.True(t, updated.Enabled)
	require.NotNil(t, updated.NextRunAt)
	assert.Equal(t, int64(3), updated.Version)

	// Manual trigger with idempotency key creates a run + Agent task.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/trigger",
		`{"idempotency_key":"e2e-key-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var trigger api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &trigger))
	assert.Equal(t, service.BotAutomationRunSuccess, trigger.Run.Status)
	assert.Equal(t, service.BotAutomationTriggerManual, trigger.Run.TriggerType)
	assert.False(t, trigger.Deduplicated)
	require.NotNil(t, trigger.Run.ProjectID)
	assert.Equal(t, p1.ID, *trigger.Run.ProjectID)
	require.NotNil(t, trigger.Run.TaskID)
	require.NotNil(t, trigger.Task)
	assert.Equal(t, service.BotTaskSourceAutomation, trigger.Task.Source)
	assert.Equal(t, "automation_run:"+itoa(trigger.Run.ID), trigger.Task.SourceRef)
	assert.Equal(t, "定时巡检", trigger.Task.Title)

	// Task appears in the Bot task list.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasks))
	require.Len(t, tasks, 1)
	assert.Equal(t, trigger.Task.ID, tasks[0].ID)
	assert.Equal(t, "automation_run:"+itoa(trigger.Run.ID), tasks[0].SourceRef)

	// Same idempotency key returns the same run and does not create another task.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/trigger",
		`{"idempotency_key":"e2e-key-1"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var dup api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dup))
	assert.True(t, dup.Deduplicated)
	assert.Equal(t, trigger.Run.ID, dup.Run.ID)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/tasks", "")
	var tasksAfter []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasksAfter))
	assert.Len(t, tasksAfter, 1)

	// Run history + run detail are queryable.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runs []api.BotAutomationRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runs))
	require.Len(t, runs, 1)
	assert.Equal(t, trigger.Run.ID, runs[0].ID)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/runs/"+itoa(trigger.Run.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Rate limit: the second distinct manual trigger is rejected at 2/hour.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/trigger",
		`{"idempotency_key":"e2e-key-2"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/trigger",
		`{"idempotency_key":"e2e-key-3"}`)
	assert.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	errResp := decodeAutomationError(t, w.Body.Bytes())
	assert.Equal(t, "BOT_AUTOMATION_RATE_LIMITED", errResp.Error.Code)
	assert.Contains(t, w.Body.String(), "hint")

	// Event trigger end-to-end: creating an issue in p1 fires the automation.
	col, err := q.CreateColumn(ctx, store.CreateColumnParams{
		ProjectID: p1.ID, Name: "Todo", Position: 0, LifecycleMapping: "created",
	})
	require.NoError(t, err)
	// Raise the rate cap so the issue event can pass the hourly limit.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID),
		`{"action_spec":{"type":"create_task","task_type":"agent","title":"定时巡检"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/columns/"+itoa(col.ID)+"/issues", `{"title":"触发事件的任务"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.Eventually(t, func() bool {
		req := botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID)+"/runs", "")
		if req.Code != http.StatusOK {
			return false
		}
		var rr []api.BotAutomationRunResponse
		if json.Unmarshal(req.Body.Bytes(), &rr) != nil {
			return false
		}
		for _, r := range rr {
			if r.TriggerType == service.BotAutomationTriggerEvent && r.Status == service.BotAutomationRunSuccess {
				return true
			}
		}
		return false
	}, 5*time.Second, 50*time.Millisecond)

	// No-project automation is blocked with a hint and no task is created.
	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"无项目助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot2 api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot2))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot2.ID)+"/automations",
		`{"name":"无项目自动化","action_spec":{"type":"create_task","task_type":"agent","title":"不会创建"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var noProj api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &noProj))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot2.ID)+"/automations/"+itoa(noProj.ID)+"/trigger", `{}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	errResp = decodeAutomationError(t, w.Body.Bytes())
	assert.Equal(t, "BOT_AUTOMATION_NO_PROJECT", errResp.Error.Code)
	assert.Contains(t, w.Body.String(), "hint")
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot2.ID)+"/tasks", "")
	require.Equal(t, http.StatusOK, w.Code)
	var noTasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &noTasks))
	assert.Empty(t, noTasks)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot2.ID)+"/automations/"+itoa(noProj.ID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code)
	var blockedRuns []api.BotAutomationRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &blockedRuns))
	require.Len(t, blockedRuns, 1)
	assert.Equal(t, service.BotAutomationRunBlocked, blockedRuns[0].Status)
	assert.NotEmpty(t, blockedRuns[0].Hint)

	// Delete.
	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID), "")
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/automations/"+itoa(auto.ID), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "BOT_AUTOMATION_NOT_FOUND", decodeErrorCode(t, w))
}
