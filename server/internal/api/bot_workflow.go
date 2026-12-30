package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type BotWorkflowRunResponse struct {
	ID              int64                          `json:"id"`
	AutomationID    *int64                         `json:"automation_id"`
	AutomationRunID *int64                         `json:"automation_run_id"`
	BotID           int64                          `json:"bot_id"`
	OwnerType       string                         `json:"owner_type"`
	OwnerID         int64                          `json:"owner_id"`
	ProjectID       *int64                         `json:"project_id"`
	TaskID          *int64                         `json:"session_id"`
	WorkflowKey     string                         `json:"workflow_key"`
	TriggerType     string                         `json:"trigger_type"`
	TriggerRef      string                         `json:"trigger_ref"`
	IdempotencyKey  string                         `json:"idempotency_key"`
	Status          string                         `json:"status"`
	CurrentStepID   string                         `json:"current_step_id"`
	WakeAt          *time.Time                     `json:"wake_at"`
	ResumeToken     string                         `json:"resume_token"`
	Input           json.RawMessage                `json:"input"`
	Outputs         json.RawMessage                `json:"outputs"`
	Spec            json.RawMessage                `json:"spec"`
	State           json.RawMessage                `json:"state"`
	Error           string                         `json:"error"`
	Hint            string                         `json:"hint"`
	CostUSD         float64                        `json:"cost_usd"`
	StartedAt       *time.Time                     `json:"started_at"`
	FinishedAt      *time.Time                     `json:"finished_at"`
	CreatedAt       time.Time                      `json:"created_at"`
	UpdatedAt       time.Time                      `json:"updated_at"`
	Steps           []service.BotWorkflowStepState `json:"steps"`
}

func toBotWorkflowRunResponse(view service.BotWorkflowRunView) BotWorkflowRunResponse {
	r := view.Run
	steps := view.Steps
	if steps == nil {
		steps = []service.BotWorkflowStepState{}
	}
	return BotWorkflowRunResponse{
		ID:              r.ID,
		AutomationID:    nullableInt64(r.AutomationID),
		AutomationRunID: nullableInt64(r.AutomationRunID),
		BotID:           r.BotID,
		OwnerType:       r.OwnerType,
		OwnerID:         r.OwnerID,
		ProjectID:       nullableInt64(r.ProjectID),
		TaskID:          nullableInt64(r.SessionID),
		WorkflowKey:     r.WorkflowKey,
		TriggerType:     r.TriggerType,
		TriggerRef:      r.TriggerRef,
		IdempotencyKey:  r.IdempotencyKey,
		Status:          r.Status,
		CurrentStepID:   r.CurrentStepID,
		WakeAt:          nullableTime(r.WakeAt),
		ResumeToken:     r.ResumeToken,
		Input:           rawJSONSpec(r.Input),
		Outputs:         rawJSONSpec(r.Outputs),
		Spec:            rawJSONSpec(r.Spec),
		State:           rawJSONSpec(r.State),
		Error:           r.Error,
		Hint:            r.Hint,
		CostUSD:         r.CostUsd,
		StartedAt:       nullableTime(r.StartedAt),
		FinishedAt:      nullableTime(r.FinishedAt),
		CreatedAt:       r.CreatedAt,
		UpdatedAt:       r.UpdatedAt,
		Steps:           steps,
	}
}

func writeBotWorkflowError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrBotWorkflowNotFound):
		RespondError(c, http.StatusNotFound, "BOT_WORKFLOW_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotWorkflowNotReady):
		RespondError(c, http.StatusConflict, "BOT_WORKFLOW_NOT_READY", err.Error())
	case errors.Is(err, service.ErrBotWorkflowInvalid), errors.Is(err, service.ErrBotWorkflowStepFailed):
		RespondError(c, http.StatusBadRequest, "BOT_WORKFLOW_FAILED", err.Error())
	default:
		writeBotAutomationError(c, err)
	}
}

// ListWorkflowRuns GET /api/bots/:id/workflow-runs
func (h *BotHandler) ListWorkflowRuns(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	filter := service.BotWorkflowRunFilter{Status: strings.TrimSpace(c.Query("status"))}
	if raw := strings.TrimSpace(c.Query("automation_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid automation_id")
			return
		}
		filter.AutomationID = &id
	}
	if raw := strings.TrimSpace(c.Query("automation_run_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid automation_run_id")
			return
		}
		filter.AutomationRunID = &id
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = n
	}
	rows, err := svc.ListWorkflowRuns(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotWorkflowError(c, err)
		return
	}
	resp := make([]BotWorkflowRunResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, toBotWorkflowRunResponse(row))
	}
	c.JSON(http.StatusOK, resp)
}

// GetWorkflowRun GET /api/bots/:id/workflow-runs/:workflowRunId
func (h *BotHandler) GetWorkflowRun(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	workflowRunID, ok := parseBotIDParam(c, "workflowRunId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	view, err := svc.GetWorkflowRun(c.Request.Context(), owner, botID, workflowRunID)
	if err != nil {
		writeBotWorkflowError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotWorkflowRunResponse(view))
}

type resumeBotWorkflowRequest struct {
	Force       bool           `json:"force"`
	Event       string         `json:"event"`
	ResumeToken string         `json:"resume_token"`
	Payload     map[string]any `json:"payload"`
}

func bindResumeBotWorkflowRequest(c *gin.Context) (resumeBotWorkflowRequest, bool) {
	var req resumeBotWorkflowRequest
	if c.Request.Body == nil {
		return req, true
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, err.Error())
		return req, false
	}
	return req, true
}

// ResumeWorkflowRun POST /api/bots/:id/workflow-runs/:workflowRunId/resume
func (h *BotHandler) ResumeWorkflowRun(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	workflowRunID, ok := parseBotIDParam(c, "workflowRunId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	req, ok := bindResumeBotWorkflowRequest(c)
	if !ok {
		return
	}
	view, err := svc.ResumeWorkflowRun(c.Request.Context(), owner, botID, workflowRunID, service.BotWorkflowResumeInput{
		Force: req.Force, Event: req.Event, ResumeToken: req.ResumeToken, Payload: req.Payload,
	})
	if err != nil && view.Run.ID == 0 {
		writeBotWorkflowError(c, err)
		return
	}
	resp := map[string]any{
		"run":   toBotWorkflowRunResponse(view),
		"steps": view.Steps,
	}
	if err != nil {
		resp["error"] = err.Error()
	}
	c.JSON(http.StatusOK, resp)
}

// GetAutomationRunWorkflow GET /api/bots/:id/automations/:automationId/runs/:runId/workflow
func (h *BotHandler) GetAutomationRunWorkflow(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	runID, ok := parseBotIDParam(c, "runId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	view, err := svc.GetAutomationRunWorkflow(c.Request.Context(), owner, botID, automationID, runID)
	if err != nil {
		writeBotWorkflowError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotWorkflowRunResponse(view))
}

// ResumeAutomationRunWorkflow POST /api/bots/:id/automations/:automationId/runs/:runId/resume
func (h *BotHandler) ResumeAutomationRunWorkflow(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	runID, ok := parseBotIDParam(c, "runId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	req, ok := bindResumeBotWorkflowRequest(c)
	if !ok {
		return
	}
	view, err := svc.ResumeAutomationRunWorkflow(c.Request.Context(), owner, botID, automationID, runID, service.BotWorkflowResumeInput{
		Force: req.Force, Event: req.Event, ResumeToken: req.ResumeToken, Payload: req.Payload,
	})
	if err != nil && view.Run.ID == 0 {
		writeBotWorkflowError(c, err)
		return
	}
	resp := map[string]any{
		"run":   toBotWorkflowRunResponse(view),
		"steps": view.Steps,
	}
	if err != nil {
		resp["error"] = err.Error()
	}
	c.JSON(http.StatusOK, resp)
}

// keep store import used when build tags vary
var _ = store.BotWorkflowRun{}
