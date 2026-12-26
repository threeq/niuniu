package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// mcpManagementControl is the optional policy-control block accepted by every
// Bot management MCP endpoint. source_type is advisory only: the server
// classifies trust from its own workspace input-origin tracker, and an
// explicit untrusted value can only make the gate stricter.
type mcpManagementControl struct {
	SourceType        string `json:"source_type"`
	TriggerRef        string `json:"trigger_ref"`
	ApprovalRequestID int64  `json:"approval_request_id"`
}

func mcpManagementControlFromQuery(c *gin.Context) mcpManagementControl {
	ctl := mcpManagementControl{
		SourceType: strings.TrimSpace(c.Query("source_type")),
		TriggerRef: strings.TrimSpace(c.Query("trigger_ref")),
	}
	if raw := strings.TrimSpace(c.Query("approval_request_id")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			ctl.ApprovalRequestID = n
		}
	}
	return ctl
}

func mergeManagementControl(body, query mcpManagementControl) mcpManagementControl {
	if body.SourceType == "" {
		body.SourceType = query.SourceType
	}
	if body.TriggerRef == "" {
		body.TriggerRef = query.TriggerRef
	}
	if body.ApprovalRequestID <= 0 {
		body.ApprovalRequestID = query.ApprovalRequestID
	}
	return body
}

// mcpManagementGate runs the server-side policy gate for one management
// action. When the decision is pending owner approval it writes the 202
// envelope and returns ok=false. A denial is written as a normal error.
func (h *BotHandler) mcpManagementGate(c *gin.Context, wsID int64, category, target, operation string, readOnly bool, ctl mcpManagementControl) (service.BotManagementActionDecision, bool) {
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return service.BotManagementActionDecision{}, false
	}
	svc, ok := h.policySvc(c)
	if !ok {
		return service.BotManagementActionDecision{}, false
	}
	queryCtl := mcpManagementControlFromQuery(c)
	ctl = mergeManagementControl(ctl, queryCtl)
	dec, err := svc.AuthorizeManagementAction(c.Request.Context(), service.BotManagementActionRequest{
		WorkspaceID:       wsID,
		Category:          category,
		Target:            target,
		Operation:         operation,
		ReadOnly:          readOnly,
		SourceType:        ctl.SourceType,
		TriggerRef:        ctl.TriggerRef,
		ApprovalRequestID: ctl.ApprovalRequestID,
	})
	if err != nil {
		writeBotError(c, err)
		return dec, false
	}
	if dec.Status == service.BotPolicyStatusPendingApproval {
		c.JSON(http.StatusAccepted, dec)
		return dec, false
	}
	return dec, true
}

func managementMeta(dec service.BotManagementActionDecision) service.BotManagementMeta {
	actor := service.BotAssetActorBot
	// BotAssetService validates asset source enums; map server-classified
	// trusted sources that are not asset-enum values to user_message.
	source := dec.SourceType
	if !service.IsValidBotAssetSource(source) {
		source = service.BotAssetSourceUserMessage
	}
	return service.BotManagementMeta{
		Actor:      actor,
		SourceType: source,
		SourceRef:  fmt.Sprintf("workspace:%d", dec.Workspace.ID),
	}
}

// ---------------------------------------------------------------------------
// Automation management
// ---------------------------------------------------------------------------

// MCPBotListAutomations GET /mcp/workspaces/:id/bot/automations
func (h *BotHandler) MCPBotListAutomations(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation, "automation", "list", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	filter := service.BotAutomationListFilter{}
	if raw := strings.TrimSpace(strings.ToLower(c.Query("enabled"))); raw == "true" || raw == "false" {
		v := raw == "true"
		filter.Enabled = &v
	}
	rows, err := svc.List(c.Request.Context(), dec.Owner, dec.Bot.ID, filter)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	resp := make([]BotAutomationResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, toBotAutomationResponse(row))
	}
	c.JSON(http.StatusOK, resp)
}

type mcpCreateAutomationRequest struct {
	ProjectID    *int64          `json:"project_id"`
	Name         string          `json:"name"`
	ScheduleSpec json.RawMessage `json:"schedule_spec"`
	TriggerSpec  json.RawMessage `json:"trigger_spec"`
	ActionSpec   json.RawMessage `json:"action_spec"`
	Enabled      *bool           `json:"enabled"`
	mcpManagementControl
}

// MCPBotCreateAutomation POST /mcp/workspaces/:id/bot/automations
func (h *BotHandler) MCPBotCreateAutomation(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpCreateAutomationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation, "automation", "create", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	scheduleRaw, _, err := decodeAutomationSpec(req.ScheduleSpec)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	triggerRaw, _, err := decodeAutomationSpec(req.TriggerSpec)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	actionRaw, _, err := decodeAutomationSpec(req.ActionSpec)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	auto, err := svc.Create(c.Request.Context(), service.CreateBotAutomationInput{
		Owner:        dec.Owner,
		BotID:        dec.Bot.ID,
		ProjectID:    req.ProjectID,
		Name:         req.Name,
		ScheduleSpec: scheduleRaw,
		TriggerSpec:  triggerRaw,
		ActionSpec:   actionRaw,
		Enabled:      req.Enabled,
		Meta:         managementMeta(dec),
	})
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotAutomationResponse(auto))
}

// MCPBotGetAutomation GET /mcp/workspaces/:id/bot/automations/:automationId
func (h *BotHandler) MCPBotGetAutomation(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation,
		fmt.Sprintf("automation:%d", automationID), "read", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	auto, err := svc.Get(c.Request.Context(), dec.Owner, dec.Bot.ID, automationID)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationResponse(auto))
}

type mcpUpdateAutomationRequest struct {
	ProjectID    json.RawMessage `json:"project_id"`
	ClearProject bool            `json:"clear_project"`
	Name         *string         `json:"name"`
	ScheduleSpec json.RawMessage `json:"schedule_spec"`
	TriggerSpec  json.RawMessage `json:"trigger_spec"`
	ActionSpec   json.RawMessage `json:"action_spec"`
	Enabled      *bool           `json:"enabled"`
	mcpManagementControl
}

// MCPBotUpdateAutomation PATCH /mcp/workspaces/:id/bot/automations/:automationId
func (h *BotHandler) MCPBotUpdateAutomation(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpUpdateAutomationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation,
		fmt.Sprintf("automation:%d", automationID), "update", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	in := service.UpdateBotAutomationInput{
		Name:    req.Name,
		Enabled: req.Enabled,
		Meta:    managementMeta(dec),
	}
	if req.ClearProject {
		in.ClearProject = true
	} else if len(req.ProjectID) > 0 {
		present, value, clear, err := parseOptionalNullableInt64(req.ProjectID)
		if err != nil {
			BadRequest(c, err.Error())
			return
		}
		if present {
			if clear {
				in.ClearProject = true
			} else {
				in.ProjectID = value
			}
		}
	}
	if raw, present, err := decodeAutomationSpec(req.ScheduleSpec); err != nil {
		BadRequest(c, err.Error())
		return
	} else if present {
		in.ScheduleSpec = &raw
	}
	if raw, present, err := decodeAutomationSpec(req.TriggerSpec); err != nil {
		BadRequest(c, err.Error())
		return
	} else if present {
		in.TriggerSpec = &raw
	}
	if raw, present, err := decodeAutomationSpec(req.ActionSpec); err != nil {
		BadRequest(c, err.Error())
		return
	} else if present {
		in.ActionSpec = &raw
	}
	auto, err := svc.Update(c.Request.Context(), dec.Owner, dec.Bot.ID, automationID, in)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationResponse(auto))
}

// MCPBotDeleteAutomation DELETE /mcp/workspaces/:id/bot/automations/:automationId
func (h *BotHandler) MCPBotDeleteAutomation(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation,
		fmt.Sprintf("automation:%d", automationID), "delete", false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	if err := svc.DeleteWithMeta(c.Request.Context(), dec.Owner, dec.Bot.ID, automationID, managementMeta(dec)); err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BotHandler) mcpSetAutomationEnabled(c *gin.Context, enabled bool) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	op := "disable"
	if enabled {
		op = "enable"
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation,
		fmt.Sprintf("automation:%d", automationID), op, false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	auto, err := svc.SetEnabledWithMeta(c.Request.Context(), dec.Owner, dec.Bot.ID, automationID, enabled, managementMeta(dec))
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationResponse(auto))
}

// MCPBotEnableAutomation POST /mcp/workspaces/:id/bot/automations/:automationId/enable
func (h *BotHandler) MCPBotEnableAutomation(c *gin.Context) { h.mcpSetAutomationEnabled(c, true) }

// MCPBotDisableAutomation POST /mcp/workspaces/:id/bot/automations/:automationId/disable
func (h *BotHandler) MCPBotDisableAutomation(c *gin.Context) { h.mcpSetAutomationEnabled(c, false) }

type mcpTriggerAutomationRequest struct {
	IdempotencyKey string         `json:"idempotency_key"`
	TriggerRef     string         `json:"trigger_ref"`
	Payload        map[string]any `json:"payload"`
	mcpManagementControl
}

// MCPBotTriggerAutomation POST /mcp/workspaces/:id/bot/automations/:automationId/trigger
func (h *BotHandler) MCPBotTriggerAutomation(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpTriggerAutomationRequest
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(c, err.Error())
			return
		}
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation,
		fmt.Sprintf("automation:%d", automationID), "trigger", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	triggerRef := strings.TrimSpace(req.TriggerRef)
	if triggerRef == "" {
		triggerRef = fmt.Sprintf("workspace:%d", wsID)
	}
	res, err := svc.TriggerManual(c.Request.Context(), dec.Owner, dec.Bot.ID, automationID, service.TriggerBotAutomationInput{
		IdempotencyKey: strings.TrimSpace(req.IdempotencyKey),
		TriggerRef:     triggerRef,
		EventKind:      "manual",
		EventPayload:   req.Payload,
	})
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	resp := BotAutomationTriggerResponse{
		Run:          toBotAutomationRunResponse(res.Run),
		Deduplicated: res.Deduplicated,
	}
	if res.Task != nil {
		task := toBotTaskResponse(*res.Task)
		resp.Task = &task
	}
	status := http.StatusOK
	if !res.Deduplicated && res.Run.Status == service.BotAutomationRunSuccess {
		status = http.StatusCreated
	}
	c.JSON(status, resp)
}

// MCPBotListAutomationRuns GET /mcp/workspaces/:id/bot/automations/:automationId/runs
func (h *BotHandler) MCPBotListAutomationRuns(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	automationID, ok := parseBotIDParam(c, "automationId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation,
		fmt.Sprintf("automation:%d", automationID), "runs", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	filter := service.BotAutomationRunListFilter{Status: strings.TrimSpace(c.Query("status"))}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = n
	}
	rows, err := svc.ListRuns(c.Request.Context(), dec.Owner, dec.Bot.ID, automationID, filter)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	resp := make([]BotAutomationRunResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, toBotAutomationRunResponse(row))
	}
	c.JSON(http.StatusOK, resp)
}

// MCPBotGetAutomationRun GET /mcp/workspaces/:id/bot/automations/:automationId/runs/:runId
func (h *BotHandler) MCPBotGetAutomationRun(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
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
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryAutomation,
		fmt.Sprintf("automation:%d", automationID), "run_read", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	run, err := svc.GetRun(c.Request.Context(), dec.Owner, dec.Bot.ID, automationID, runID)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationRunResponse(run))
}

// ---------------------------------------------------------------------------
// Skill management
// ---------------------------------------------------------------------------

// MCPBotListSkills GET /mcp/workspaces/:id/bot/skills
func (h *BotHandler) MCPBotListSkills(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill, "skill", "list", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	filter := service.BotSkillFilter{
		Scope:  strings.TrimSpace(c.Query("scope")),
		Status: strings.TrimSpace(c.Query("status")),
	}
	if raw := strings.TrimSpace(c.Query("project_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid project_id")
			return
		}
		filter.ProjectID = id
	}
	skills, err := svc.ListSkills(c.Request.Context(), dec.Owner, dec.Bot.ID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAssetResponse, 0, len(skills))
	for _, a := range skills {
		out = append(out, toBotAssetResponse(a))
	}
	c.JSON(http.StatusOK, out)
}

type mcpCreateSkillRequest struct {
	Key         string                      `json:"key"`
	Name        string                      `json:"name"`
	Description string                      `json:"description"`
	Content     string                      `json:"content"`
	Scope       string                      `json:"scope"`
	ProjectID   *int64                      `json:"project_id"`
	EvalCases   *[]service.BotAssetEvalCase `json:"eval_cases"`
	SourceRef   string                      `json:"source_ref"`
	Enabled     *bool                       `json:"enabled"`
	mcpManagementControl
}

// MCPBotCreateSkill POST /mcp/workspaces/:id/bot/skills
func (h *BotHandler) MCPBotCreateSkill(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpCreateSkillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		BadRequest(c, "content is required")
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill, "skill", "create", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	var evals []service.BotAssetEvalCase
	if req.EvalCases != nil {
		evals = *req.EvalCases
	}
	res, err := svc.CreateSkill(c.Request.Context(), dec.Owner, dec.Bot.ID, service.CreateBotSkillInput{
		Key: req.Key, Name: req.Name, Description: req.Description, Content: req.Content,
		Scope: req.Scope, ProjectID: req.ProjectID, EvalCases: evals,
		SourceType: service.BotAssetSourceUserMessage, SourceRef: req.SourceRef,
		Enabled: req.Enabled, Meta: managementMeta(dec),
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotAssetModifyResponse(res))
}

// MCPBotGetSkill GET /mcp/workspaces/:id/bot/skills/:skillId
func (h *BotHandler) MCPBotGetSkill(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill,
		fmt.Sprintf("skill:%d", skillID), "read", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	skill, err := svc.GetSkill(c.Request.Context(), dec.Owner, dec.Bot.ID, skillID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetResponse(skill))
}

type mcpUpdateSkillRequest struct {
	Content     string                      `json:"content"`
	Name        *string                     `json:"name"`
	Description *string                     `json:"description"`
	Summary     string                      `json:"summary"`
	BaseVersion *int64                      `json:"base_version"`
	EvalCases   *[]service.BotAssetEvalCase `json:"eval_cases"`
	SourceRef   string                      `json:"source_ref"`
	mcpManagementControl
}

// MCPBotUpdateSkill PATCH /mcp/workspaces/:id/bot/skills/:skillId
func (h *BotHandler) MCPBotUpdateSkill(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpUpdateSkillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		BadRequest(c, "content is required")
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill,
		fmt.Sprintf("skill:%d", skillID), "update", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	res, err := svc.UpdateSkill(c.Request.Context(), dec.Owner, dec.Bot.ID, skillID, service.UpdateBotSkillInput{
		Content: req.Content, Name: req.Name, Description: req.Description, Summary: req.Summary,
		BaseVersion: req.BaseVersion, EvalCases: req.EvalCases,
		SourceType: service.BotAssetSourceUserMessage, SourceRef: req.SourceRef,
		Meta: managementMeta(dec),
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetModifyResponse(res))
}

// MCPBotValidateSkill POST /mcp/workspaces/:id/bot/skills/:skillId/validate
func (h *BotHandler) MCPBotValidateSkill(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req struct {
		Content *string `json:"content"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			BadRequest(c, err.Error())
			return
		}
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill,
		fmt.Sprintf("skill:%d", skillID), "validate", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	res, err := svc.ValidateSkill(c.Request.Context(), dec.Owner, dec.Bot.ID, skillID, req.Content)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

type mcpTestSkillRequest struct {
	Content   string                      `json:"content"`
	Input     map[string]any              `json:"input"`
	EvalCases *[]service.BotAssetEvalCase `json:"eval_cases"`
	mcpManagementControl
}

// MCPBotTestSkill POST /mcp/workspaces/:id/bot/skills/:skillId/test
func (h *BotHandler) MCPBotTestSkill(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpTestSkillRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			BadRequest(c, err.Error())
			return
		}
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill,
		fmt.Sprintf("skill:%d", skillID), "test", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	res, err := svc.TestSkill(c.Request.Context(), dec.Owner, dec.Bot.ID, skillID, service.BotSkillTestInput{
		Content: req.Content, Input: req.Input, EvalCases: req.EvalCases,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *BotHandler) mcpSetSkillEnabled(c *gin.Context, enabled bool) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	op := "disable"
	if enabled {
		op = "enable"
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill,
		fmt.Sprintf("skill:%d", skillID), op, false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	updated, err := svc.SetSkillEnabledWithMeta(c.Request.Context(), dec.Owner, dec.Bot.ID, skillID, enabled, managementMeta(dec))
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetResponse(updated))
}

// MCPBotEnableSkill POST /mcp/workspaces/:id/bot/skills/:skillId/enable
func (h *BotHandler) MCPBotEnableSkill(c *gin.Context) { h.mcpSetSkillEnabled(c, true) }

// MCPBotDisableSkill POST /mcp/workspaces/:id/bot/skills/:skillId/disable
func (h *BotHandler) MCPBotDisableSkill(c *gin.Context) { h.mcpSetSkillEnabled(c, false) }

// MCPBotListSkillVersions GET /mcp/workspaces/:id/bot/skills/:skillId/versions
func (h *BotHandler) MCPBotListSkillVersions(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill,
		fmt.Sprintf("skill:%d", skillID), "versions", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	versions, err := svc.ListSkillVersions(c.Request.Context(), dec.Owner, dec.Bot.ID, skillID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAssetVersionResponse, 0, len(versions))
	for _, v := range versions {
		out = append(out, toBotAssetVersionResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

type mcpRollbackSkillRequest struct {
	Version int64  `json:"version"`
	Summary string `json:"summary"`
	mcpManagementControl
}

// MCPBotRollbackSkill POST /mcp/workspaces/:id/bot/skills/:skillId/rollback
func (h *BotHandler) MCPBotRollbackSkill(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpRollbackSkillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.Version <= 0 {
		BadRequest(c, "version is required")
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategorySkill,
		fmt.Sprintf("skill:%d", skillID), "rollback", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	res, err := svc.RollbackSkill(c.Request.Context(), dec.Owner, dec.Bot.ID, skillID, req.Version, req.Summary)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetModifyResponse(res))
}

// ---------------------------------------------------------------------------
// Connector management
// ---------------------------------------------------------------------------

// MCPBotListConnectors GET /mcp/workspaces/:id/bot/connectors
func (h *BotHandler) MCPBotListConnectors(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryConnector, "connector", "list", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	rows, err := svc.ListConnectors(c.Request.Context(), dec.Owner, dec.Bot.ID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotConnectorResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBotConnectorResponse(row))
	}
	c.JSON(http.StatusOK, out)
}

type mcpCreateConnectorRequest struct {
	Kind              string         `json:"kind"`
	Key               string         `json:"key"`
	Name              string         `json:"name"`
	Description       string         `json:"description"`
	TargetRef         string         `json:"target_ref"`
	CredentialRef     string         `json:"credential_ref"`
	AllowedOperations []string       `json:"allowed_operations"`
	ApprovalMode      string         `json:"approval_mode"`
	Enabled           *bool          `json:"enabled"`
	Metadata          map[string]any `json:"metadata"`
	mcpManagementControl
}

// MCPBotCreateConnector POST /mcp/workspaces/:id/bot/connectors
func (h *BotHandler) MCPBotCreateConnector(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpCreateConnectorRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(req.Kind) == "" {
		BadRequest(c, "kind is required")
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryConnector, "connector", "create", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	row, err := svc.CreateConnector(c.Request.Context(), dec.Owner, dec.Bot.ID, service.CreateBotConnectorInput{
		Kind: req.Kind, Key: req.Key, Name: req.Name, Description: req.Description,
		TargetRef: req.TargetRef, CredentialRef: req.CredentialRef,
		AllowedOperations: req.AllowedOperations, ApprovalMode: req.ApprovalMode,
		Enabled: req.Enabled, Metadata: req.Metadata, Meta: managementMeta(dec),
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotConnectorResponse(row))
}

// MCPBotGetConnector GET /mcp/workspaces/:id/bot/connectors/:connectorId
func (h *BotHandler) MCPBotGetConnector(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryConnector,
		fmt.Sprintf("connector:%d", connectorID), "read", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	row, err := svc.GetConnector(c.Request.Context(), dec.Owner, dec.Bot.ID, connectorID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotConnectorResponse(row))
}

type mcpUpdateConnectorRequest struct {
	Kind              *string         `json:"kind"`
	Name              *string         `json:"name"`
	Description       *string         `json:"description"`
	TargetRef         *string         `json:"target_ref"`
	CredentialRef     *string         `json:"credential_ref"`
	AllowedOperations *[]string       `json:"allowed_operations"`
	ApprovalMode      *string         `json:"approval_mode"`
	Metadata          *map[string]any `json:"metadata"`
	mcpManagementControl
}

// MCPBotUpdateConnector PATCH /mcp/workspaces/:id/bot/connectors/:connectorId
func (h *BotHandler) MCPBotUpdateConnector(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpUpdateConnectorRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryConnector,
		fmt.Sprintf("connector:%d", connectorID), "update", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	row, err := svc.UpdateConnector(c.Request.Context(), dec.Owner, dec.Bot.ID, connectorID, service.UpdateBotConnectorInput{
		Kind: req.Kind, Name: req.Name, Description: req.Description,
		TargetRef: req.TargetRef, CredentialRef: req.CredentialRef,
		AllowedOperations: req.AllowedOperations, ApprovalMode: req.ApprovalMode,
		Metadata: req.Metadata, Meta: managementMeta(dec),
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotConnectorResponse(row))
}

// MCPBotDeleteConnector DELETE /mcp/workspaces/:id/bot/connectors/:connectorId
func (h *BotHandler) MCPBotDeleteConnector(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryConnector,
		fmt.Sprintf("connector:%d", connectorID), "delete", false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	if err := svc.DeleteConnectorWithMeta(c.Request.Context(), dec.Owner, dec.Bot.ID, connectorID, managementMeta(dec)); err != nil {
		writeBotError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BotHandler) mcpSetConnectorEnabled(c *gin.Context, enabled bool) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	op := "disable"
	if enabled {
		op = "enable"
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryConnector,
		fmt.Sprintf("connector:%d", connectorID), op, false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	row, err := svc.SetConnectorEnabledWithMeta(c.Request.Context(), dec.Owner, dec.Bot.ID, connectorID, enabled, managementMeta(dec))
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotConnectorResponse(row))
}

// MCPBotEnableConnector POST /mcp/workspaces/:id/bot/connectors/:connectorId/enable
func (h *BotHandler) MCPBotEnableConnector(c *gin.Context) { h.mcpSetConnectorEnabled(c, true) }

// MCPBotDisableConnector POST /mcp/workspaces/:id/bot/connectors/:connectorId/disable
func (h *BotHandler) MCPBotDisableConnector(c *gin.Context) { h.mcpSetConnectorEnabled(c, false) }

// ---------------------------------------------------------------------------
// Bot memory management
// ---------------------------------------------------------------------------

func normalBotMemorySource(requested string, dec service.BotManagementActionDecision) string {
	s := strings.TrimSpace(requested)
	if service.IsValidBotMemorySourceType(s) {
		return s
	}
	return service.BotMemorySourceManual
}

// MCPBotListMemories GET /mcp/workspaces/:id/bot/memories
func (h *BotHandler) MCPBotListMemories(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory, "memory", "list", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	filter := service.BotMemoryListFilter{
		Scope: strings.TrimSpace(c.Query("scope")),
		Query: strings.TrimSpace(c.Query("q")),
	}
	if raw := strings.TrimSpace(c.Query("scope_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			BadRequest(c, "invalid scope_id")
			return
		}
		filter.ScopeID = &id
	}
	filter.IncludeInactive = parseQueryBool(c.Query("include_inactive"))
	filter.IncludeDeleted = parseQueryBool(c.Query("include_deleted"))
	filter.IncludeSuperseded = parseQueryBool(c.Query("include_superseded"))
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = n
	}
	rows, err := svc.List(c.Request.Context(), dec.Owner, dec.Bot.ID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotMemoryResponse, 0, len(rows))
	for _, m := range rows {
		resp = append(resp, toBotMemoryResponse(m))
	}
	c.JSON(http.StatusOK, resp)
}

// MCPBotGetMemory GET /mcp/workspaces/:id/bot/memories/:memoryId
func (h *BotHandler) MCPBotGetMemory(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory:%d", memoryID), "read", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	m, err := svc.Get(c.Request.Context(), dec.Owner, dec.Bot.ID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(m))
}

type mcpUpdateMemoryRequest struct {
	Kind          string     `json:"kind"`
	Content       string     `json:"content"`
	Confidence    *float64   `json:"confidence"`
	SourceType    string     `json:"source_type"`
	SourceRef     string     `json:"source_ref"`
	CredentialRef string     `json:"credential_ref"`
	ExpiresAt     *time.Time `json:"expires_at"`
	ClearExpiry   bool       `json:"clear_expiry"`
	mcpManagementControl
}

// MCPBotUpdateMemory PATCH /mcp/workspaces/:id/bot/memories/:memoryId
func (h *BotHandler) MCPBotUpdateMemory(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpUpdateMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory:%d", memoryID), "update", false,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef, ApprovalRequestID: req.ApprovalRequestID})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	m, err := svc.Update(c.Request.Context(), dec.Owner, dec.Bot.ID, memoryID, service.UpdateBotMemoryInput{
		Kind: req.Kind, Content: req.Content, Confidence: req.Confidence,
		SourceType: normalBotMemorySource(req.SourceType, dec), SourceRef: req.SourceRef,
		CredentialRef: req.CredentialRef, ExpiresAt: req.ExpiresAt, ClearExpiry: req.ClearExpiry,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(m))
}

// MCPBotDeleteMemory DELETE /mcp/workspaces/:id/bot/memories/:memoryId
func (h *BotHandler) MCPBotDeleteMemory(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory:%d", memoryID), "delete", false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	// Bot-initiated deletion: core memories stay protected and user-scope
	// memories still require explicit Owner confirmation.
	if err := svc.DeleteByActor(c.Request.Context(), dec.Owner, dec.Bot.ID, memoryID, service.BotMemoryActorBot, false); err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// MCPBotRestoreMemory POST /mcp/workspaces/:id/bot/memories/:memoryId/restore
func (h *BotHandler) MCPBotRestoreMemory(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory:%d", memoryID), "restore", false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	m, err := svc.Restore(c.Request.Context(), dec.Owner, dec.Bot.ID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(m))
}

// MCPBotMemoryChain GET /mcp/workspaces/:id/bot/memories/:memoryId/chain
func (h *BotHandler) MCPBotMemoryChain(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory:%d", memoryID), "chain", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	chain, err := svc.SupersedeChain(c.Request.Context(), dec.Owner, dec.Bot.ID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotMemoryResponse, 0, len(chain))
	for _, m := range chain {
		resp = append(resp, toBotMemoryResponse(m))
	}
	c.JSON(http.StatusOK, resp)
}

type mcpRetrieveMemoriesRequest struct {
	Scopes []service.MemoryScopeRef `json:"scopes"`
	Query  string                   `json:"query"`
	Limit  int                      `json:"limit"`
	mcpManagementControl
}

// MCPBotRetrieveMemories POST /mcp/workspaces/:id/bot/memory-retrieve
func (h *BotHandler) MCPBotRetrieveMemories(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpRetrieveMemoriesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if len(req.Scopes) == 0 {
		BadRequest(c, "scopes is required")
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory, "memory", "retrieve", true,
		mcpManagementControl{SourceType: req.SourceType, TriggerRef: req.TriggerRef})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	hits, err := svc.Retrieve(c.Request.Context(), service.RetrieveBotMemoriesInput{
		Owner: dec.Owner, BotID: dec.Bot.ID, Scopes: req.Scopes, Query: req.Query, Limit: req.Limit,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotMemoryScoredResponse, 0, len(hits))
	for _, hit := range hits {
		resp = append(resp, BotMemoryScoredResponse{
			Memory: toBotMemoryResponse(hit.Memory),
			Score:  hit.Score,
		})
	}
	c.JSON(http.StatusOK, resp)
}

// MCPBotExpireMemories POST /mcp/workspaces/:id/bot/memory-expire
func (h *BotHandler) MCPBotExpireMemories(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory, "memory", "expire", false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	n, err := svc.ExpireDue(c.Request.Context(), dec.Owner, dec.Bot.ID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"expired": n})
}

// MCPBotRunMemoryUpkeep POST /mcp/workspaces/:id/bot/memory-upkeep/run
func (h *BotHandler) MCPBotRunMemoryUpkeep(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory, "memory", "upkeep", false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	res, err := svc.RunMemoryUpkeep(c.Request.Context(), dec.Owner, dec.Bot.ID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryUpkeepResponse(res))
}

// MCPBotListMemoryVersions GET /mcp/workspaces/:id/bot/memory-versions
func (h *BotHandler) MCPBotListMemoryVersions(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory, "memory", "versions", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	versions, err := svc.ListMemoryVersions(c.Request.Context(), dec.Owner, dec.Bot.ID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotMemoryVersionResponse, 0, len(versions))
	for _, v := range versions {
		out = append(out, toBotMemoryVersionResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

// MCPBotGetMemoryVersion GET /mcp/workspaces/:id/bot/memory-versions/:versionId
func (h *BotHandler) MCPBotGetMemoryVersion(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	versionID, ok := parsePositiveIDParam(c, "versionId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory-version:%d", versionID), "version_read", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	v, err := svc.GetMemoryVersion(c.Request.Context(), dec.Owner, dec.Bot.ID, versionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryVersionResponse(v))
}

// MCPBotDiffMemoryVersion GET /mcp/workspaces/:id/bot/memory-versions/:versionId/diff
func (h *BotHandler) MCPBotDiffMemoryVersion(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	versionID, ok := parsePositiveIDParam(c, "versionId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory-version:%d", versionID), "version_diff", true, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	diff, err := svc.DiffMemoryVersion(c.Request.Context(), dec.Owner, dec.Bot.ID, versionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, diff)
}

// MCPBotUndoMemoryVersion POST /mcp/workspaces/:id/bot/memory-versions/:versionId/undo
func (h *BotHandler) MCPBotUndoMemoryVersion(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	versionID, ok := parsePositiveIDParam(c, "versionId")
	if !ok {
		return
	}
	dec, ok := h.mcpManagementGate(c, wsID, service.BotManagementCategoryMemory,
		fmt.Sprintf("memory-version:%d", versionID), "version_undo", false, mcpManagementControl{})
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	res, err := svc.UndoMemoryVersion(c.Request.Context(), dec.Owner, dec.Bot.ID, versionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryUpkeepResponse(res))
}
