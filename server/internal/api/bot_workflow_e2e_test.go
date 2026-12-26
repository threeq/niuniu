package api_test

import (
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

func TestBotWorkflowE2E_ExecuteQueryAndResume(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := t.Context()
	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "workflow-proj", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"工作流助手","default_project_id":`+itoa(p.ID)+`,"project_ids":[`+itoa(p.ID)+`],`+
			`"settings":{"allowed_tools":["skill:daily","read_file"]}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// Structured skill with inputs, tool step, instruction template and outputs.
	skillBody := `{"key":"daily","name":"日报","content":` +
		`"{\"name\":\"日报\",\"inputs\":{\"date\":{\"required\":true}},\"steps\":[` +
		`{\"id\":\"fetch\",\"type\":\"tool\",\"tool\":\"read_file\",\"operation\":\"read\",\"input\":{\"path\":\"{{input.date}}\"}},` +
		`{\"id\":\"draft\",\"type\":\"instruction\",\"instruction\":\"日报 {{input.date}}: {{steps.fetch.output.status}}\"}` +
		`],\"outputs\":{\"report\":\"{{steps.draft.output}}\"}}"` +
		`,"eval_cases":[{"expect_contains":["日报"]}]}`
	w = botReq(t, h, http.MethodPost, base+"/skills", skillBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	action := `{"type":"workflow","steps":[` +
		`{"id":"skill","action":{"type":"call_skill","skill_key":"daily","input":{"date":"2026-12-26"}}},` +
		`{"id":"gate","type":"wait","wait":"1h"},` +
		`{"id":"report","type":"instruction","instruction":"final: {{steps.skill.outputs.report}}"}` +
		`]}`
	w = botReq(t, h, http.MethodPost, base+"/automations",
		`{"name":"日报工作流","action_spec":`+action+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var auto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &auto))

	// Trigger pauses at the wait step; automation run stays active (running).
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(auto.ID)+"/trigger", `{"idempotency_key":"wf-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var trigger api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &trigger))
	assert.Equal(t, service.BotAutomationRunRunning, trigger.Run.Status)
	assert.Contains(t, string(trigger.Run.Details), `"workflow_status":"waiting"`)

	// Query workflow state and steps.
	w = botReq(t, h, http.MethodGet, base+"/automations/"+itoa(auto.ID)+"/runs/"+itoa(trigger.Run.ID)+"/workflow", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var wfResp api.BotWorkflowRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &wfResp))
	assert.Equal(t, service.BotWorkflowStatusWaiting, wfResp.Status)
	assert.NotNil(t, wfResp.WakeAt)
	require.Len(t, wfResp.Steps, 5) // skill, skill.fetch, skill.draft, gate, report
	statusByID := map[string]string{}
	for _, s := range wfResp.Steps {
		statusByID[s.StepID] = s.Status
	}
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, statusByID["skill"])
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, statusByID["skill.fetch"])
	assert.Equal(t, service.BotWorkflowStepStatusWaiting, statusByID["gate"])

	// Also visible from the generic workflow-runs endpoint.
	w = botReq(t, h, http.MethodGet, base+"/workflow-runs?automation_id="+itoa(auto.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var wfList []api.BotWorkflowRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &wfList))
	require.Len(t, wfList, 1)
	assert.Equal(t, wfResp.ID, wfList[0].ID)

	// Resume without force while still waiting: no progress, same state.
	w = botReq(t, h, http.MethodPost, base+"/workflow-runs/"+itoa(wfResp.ID)+"/resume", `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resumeResp struct {
		Run api.BotWorkflowRunResponse `json:"run"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resumeResp))
	assert.Equal(t, service.BotWorkflowStatusWaiting, resumeResp.Run.Status)

	// Force resume completes the wait and the final step.
	w = botReq(t, h, http.MethodPost, base+"/workflow-runs/"+itoa(wfResp.ID)+"/resume", `{"force":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resumeResp))
	assert.Equal(t, service.BotWorkflowStatusSuccess, resumeResp.Run.Status)
	stepOutput := map[string]any{}
	for _, s := range resumeResp.Run.Steps {
		if s.StepID == "report" {
			stepOutput = s.Outputs
			assert.Equal(t, "final: 日报 2026-12-26: allowed", s.Output)
		}
	}
	_ = stepOutput

	// Automation run is now finished with success and workflow details.
	w = botReq(t, h, http.MethodGet, base+"/automations/"+itoa(auto.ID)+"/runs/"+itoa(trigger.Run.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runResp api.BotAutomationRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runResp))
	assert.Equal(t, service.BotAutomationRunSuccess, runResp.Status)
	assert.Contains(t, string(runResp.Details), `"workflow_status":"success"`)
	assert.Contains(t, string(runResp.Details), `"skill_key":"daily"`)
	assert.Contains(t, string(runResp.Details), `"report":"日报 2026-12-26: allowed"`)

	// Event wait: resumes only when the matching event arrives, and exposes its payload.
	eventAction := `{"type":"workflow","steps":[` +
		`{"id":"approval","type":"wait","wait":{"event":"approval.done"},"output":"{{result}}"},` +
		`{"id":"after","type":"instruction","instruction":"approved={{steps.approval.output.ok}}"}` +
		`]}`
	w = botReq(t, h, http.MethodPost, base+"/automations",
		`{"name":"审批事件工作流","action_spec":`+eventAction+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var eventAuto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &eventAuto))
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(eventAuto.ID)+"/trigger", `{"idempotency_key":"ev-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var eventTrigger api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &eventTrigger))

	// Wrong event keeps it waiting.
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(eventAuto.ID)+"/runs/"+itoa(eventTrigger.Run.ID)+"/resume",
		`{"event":"other"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resumeResp))
	assert.Equal(t, service.BotWorkflowStatusWaiting, resumeResp.Run.Status)

	// Matching event resumes and passes payload to the wait step output.
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(eventAuto.ID)+"/runs/"+itoa(eventTrigger.Run.ID)+"/resume",
		`{"event":"approval.done","payload":{"ok":"yes"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resumeResp))
	assert.Equal(t, service.BotWorkflowStatusSuccess, resumeResp.Run.Status)
	for _, s := range resumeResp.Run.Steps {
		if s.StepID == "after" {
			assert.Equal(t, "approved=yes", s.Output)
		}
	}
}
