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

type BotAutomationResponse struct {
	ID           int64           `json:"id"`
	BotID        int64           `json:"bot_id"`
	OwnerType    string          `json:"owner_type"`
	OwnerID      int64           `json:"owner_id"`
	ProjectID    *int64          `json:"project_id"`
	Name         string          `json:"name"`
	ScheduleSpec json.RawMessage `json:"schedule_spec"`
	TriggerSpec  json.RawMessage `json:"trigger_spec"`
	ActionSpec   json.RawMessage `json:"action_spec"`
	Enabled      bool            `json:"enabled"`
	LastRunAt    *time.Time      `json:"last_run_at"`
	NextRunAt    *time.Time      `json:"next_run_at"`
	Version      int64           `json:"version"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type BotAutomationRunResponse struct {
	ID                  int64           `json:"id"`
	AutomationID        int64           `json:"automation_id"`
	BotID               int64           `json:"bot_id"`
	OwnerType           string          `json:"owner_type"`
	OwnerID             int64           `json:"owner_id"`
	ProjectID           *int64          `json:"project_id"`
	TaskID              *int64          `json:"session_id"`
	TriggerType         string          `json:"trigger_type"`
	TriggerRef          string          `json:"trigger_ref"`
	IdempotencyKey      string          `json:"idempotency_key"`
	Status              string          `json:"status"`
	Error               string          `json:"error"`
	Hint                string          `json:"hint"`
	CostUSD             float64         `json:"cost_usd"`
	InputTokens         int64           `json:"input_tokens"`
	OutputTokens        int64           `json:"output_tokens"`
	CacheCreationTokens int64           `json:"cache_creation_tokens"`
	CacheReadTokens     int64           `json:"cache_read_tokens"`
	Attempts            int64           `json:"attempts"`
	SourceRef           string          `json:"source_ref"`
	Details             json.RawMessage `json:"details"`
	ApprovalRequestID   *int64          `json:"approval_request_id"`
	ResumeContext       json.RawMessage `json:"resume_context"`
	StartedAt           *time.Time      `json:"started_at"`
	FinishedAt          *time.Time      `json:"finished_at"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

type BotAutomationDeadLetterResponse struct {
	ID             int64           `json:"id"`
	AutomationID   int64           `json:"automation_id"`
	BotID          int64           `json:"bot_id"`
	OwnerType      string          `json:"owner_type"`
	OwnerID        int64           `json:"owner_id"`
	TriggerType    string          `json:"trigger_type"`
	TriggerRef     string          `json:"trigger_ref"`
	EventKind      string          `json:"event_kind"`
	EventSourceRef string          `json:"event_source_ref"`
	IdempotencyKey string          `json:"idempotency_key"`
	Payload        json.RawMessage `json:"payload"`
	Error          string          `json:"error"`
	Attempts       int64           `json:"attempts"`
	Status         string          `json:"status"`
	ReplayedRunID  *int64          `json:"replayed_run_id"`
	LastAttemptAt  *time.Time      `json:"last_attempt_at"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type BotAutomationTriggerResponse struct {
	Run          BotAutomationRunResponse `json:"run"`
	Task         *BotTaskResponse         `json:"task,omitempty"`
	Deduplicated bool                     `json:"deduplicated"`
}

func rawJSONSpec(raw string) json.RawMessage {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return json.RawMessage("{}")
	}
	if !json.Valid([]byte(trimmed)) {
		return json.RawMessage("{}")
	}
	return json.RawMessage(trimmed)
}

func toBotAutomationResponse(a store.BotAutomation) BotAutomationResponse {
	return BotAutomationResponse{
		ID:           a.ID,
		BotID:        a.BotID,
		OwnerType:    a.OwnerType,
		OwnerID:      a.OwnerID,
		ProjectID:    nullableInt64(a.ProjectID),
		Name:         a.Name,
		ScheduleSpec: rawJSONSpec(a.ScheduleSpec),
		TriggerSpec:  rawJSONSpec(a.TriggerSpec),
		ActionSpec:   rawJSONSpec(a.ActionSpec),
		Enabled:      a.Enabled != 0,
		LastRunAt:    nullableTime(a.LastRunAt),
		NextRunAt:    nullableTime(a.NextRunAt),
		Version:      a.Version,
		CreatedAt:    a.CreatedAt,
		UpdatedAt:    a.UpdatedAt,
	}
}

func toBotAutomationRunResponse(r store.BotAutomationRun) BotAutomationRunResponse {
	return BotAutomationRunResponse{
		ID:                  r.ID,
		AutomationID:        r.AutomationID,
		BotID:               r.BotID,
		OwnerType:           r.OwnerType,
		OwnerID:             r.OwnerID,
		ProjectID:           nullableInt64(r.ProjectID),
		TaskID:              nullableInt64(r.SessionID),
		TriggerType:         r.TriggerType,
		TriggerRef:          r.TriggerRef,
		IdempotencyKey:      r.IdempotencyKey,
		Status:              r.Status,
		Error:               r.Error,
		Hint:                r.Hint,
		CostUSD:             r.CostUsd,
		InputTokens:         r.InputTokens,
		OutputTokens:        r.OutputTokens,
		CacheCreationTokens: r.CacheCreationTokens,
		CacheReadTokens:     r.CacheReadTokens,
		Attempts:            r.Attempts,
		SourceRef:           r.SourceRef,
		Details:             rawJSONSpec(r.Details),
		ApprovalRequestID:   nullableInt64(r.ApprovalRequestID),
		ResumeContext:       rawJSONSpec(r.ResumeContext),
		StartedAt:           nullableTime(r.StartedAt),
		FinishedAt:          nullableTime(r.FinishedAt),
		CreatedAt:           r.CreatedAt,
		UpdatedAt:           r.UpdatedAt,
	}
}

func toBotAutomationDeadLetterResponse(l store.BotAutomationDeadLetter) BotAutomationDeadLetterResponse {
	return BotAutomationDeadLetterResponse{
		ID:             l.ID,
		AutomationID:   l.AutomationID,
		BotID:          l.BotID,
		OwnerType:      l.OwnerType,
		OwnerID:        l.OwnerID,
		TriggerType:    l.TriggerType,
		TriggerRef:     l.TriggerRef,
		EventKind:      l.EventKind,
		EventSourceRef: l.EventSourceRef,
		IdempotencyKey: l.IdempotencyKey,
		Payload:        rawJSONSpec(l.Payload),
		Error:          l.Error,
		Attempts:       l.Attempts,
		Status:         l.Status,
		ReplayedRunID:  nullableInt64(l.ReplayedRunID),
		LastAttemptAt:  nullableTime(l.LastAttemptAt),
		CreatedAt:      l.CreatedAt,
		UpdatedAt:      l.UpdatedAt,
	}
}

func (h *BotHandler) automationSvc(c *gin.Context) (*service.BotAutomationService, bool) {
	if h.Automations == nil {
		InternalError(c, errors.New("bot automation service unavailable"))
		return nil, false
	}
	return h.Automations, true
}

func decodeAutomationSpec(raw json.RawMessage) (string, bool, error) {
	if len(raw) == 0 {
		return "", false, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", false, nil
	}
	if trimmed == "null" {
		return "{}", true, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false, err
		}
		return s, true, nil
	}
	return trimmed, true, nil
}

func writeBotAutomationError(c *gin.Context, err error) {
	var execErr *service.BotAutomationExecutionError
	if errors.As(err, &execErr) {
		code := ""
		status := http.StatusConflict
		switch {
		case errors.Is(execErr.Err, service.ErrBotAutomationNoProject):
			code = "BOT_AUTOMATION_NO_PROJECT"
		case errors.Is(execErr.Err, service.ErrBotAutomationBotInactive):
			code = "BOT_AUTOMATION_BOT_INACTIVE"
		case errors.Is(execErr.Err, service.ErrBotAutomationRateLimited):
			code = "BOT_AUTOMATION_RATE_LIMITED"
			status = http.StatusTooManyRequests
		case errors.Is(execErr.Err, service.ErrBotAutomationConcurrencyLimited):
			code = "BOT_AUTOMATION_CONCURRENCY_LIMITED"
			status = http.StatusTooManyRequests
		case errors.Is(execErr.Err, service.ErrBotAutomationBudgetExceeded):
			code = "BOT_AUTOMATION_BUDGET_EXCEEDED"
		case errors.Is(execErr.Err, service.ErrBotAutomationCapabilityDenied):
			code = "BOT_AUTOMATION_CAPABILITY_DENIED"
			status = http.StatusForbidden
		case errors.Is(execErr.Err, service.ErrBotAutomationNoIMTarget):
			code = "BOT_AUTOMATION_NO_IM_TARGET"
		case errors.Is(execErr.Err, service.ErrBotAutomationSkillNotFound):
			code = "BOT_AUTOMATION_SKILL_NOT_FOUND"
			status = http.StatusNotFound
		case errors.Is(execErr.Err, service.ErrBotAutomationSOPNotFound):
			code = "BOT_AUTOMATION_SOP_NOT_FOUND"
			status = http.StatusNotFound
		case errors.Is(execErr.Err, service.ErrBotAutomationSOPScopeDenied):
			code = "BOT_AUTOMATION_SOP_SCOPE_DENIED"
			status = http.StatusForbidden
		case errors.Is(execErr.Err, service.ErrBotPromptTemplateNotFound):
			code = "BOT_PROMPT_TEMPLATE_NOT_FOUND"
			status = http.StatusNotFound
		case errors.Is(execErr.Err, service.ErrBotPromptTemplateScopeDenied):
			code = "BOT_PROMPT_TEMPLATE_SCOPE_DENIED"
			status = http.StatusForbidden
		case errors.Is(execErr.Err, service.ErrBotPromptTemplateInvalid):
			code = "BOT_PROMPT_TEMPLATE_INVALID"
			status = http.StatusBadRequest
		case errors.Is(execErr.Err, service.ErrBotAutomationIMUnavailable),
			errors.Is(execErr.Err, service.ErrBotAutomationMainChatUnavailable),
			errors.Is(execErr.Err, service.ErrBotAutomationApprovalUnavailable),
			errors.Is(execErr.Err, service.ErrBotAutomationConnectorUnavailable),
			errors.Is(execErr.Err, service.ErrBotAutomationAssetsUnavailable):
			code = "BOT_AUTOMATION_ACTION_FAILED"
		case errors.Is(execErr.Err, service.ErrBotAutomationInvalidAction),
			errors.Is(execErr.Err, service.ErrBotAutomationInvalidSchedule),
			errors.Is(execErr.Err, service.ErrBotAutomationInvalidTrigger):
			code = "BAD_REQUEST"
			status = http.StatusBadRequest
		}
		if code != "" {
			details := map[string]any{
				"hint": execErr.Hint,
				"run":  toBotAutomationRunResponse(execErr.Run),
			}
			RespondErrorWithDetails(c, status, code, err.Error(), details)
			return
		}
		writeBotError(c, err)
		return
	}
	switch {
	case errors.Is(err, service.ErrBotAutomationNotFound):
		RespondError(c, http.StatusNotFound, "BOT_AUTOMATION_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotAutomationRunNotFound):
		RespondError(c, http.StatusNotFound, "BOT_AUTOMATION_RUN_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotAutomationDeadLetterNotFound):
		RespondError(c, http.StatusNotFound, "BOT_AUTOMATION_DEAD_LETTER_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotAutomationDisabled):
		RespondError(c, http.StatusConflict, "BOT_AUTOMATION_DISABLED", err.Error())
	case errors.Is(err, service.ErrBotAutomationNameRequired),
		errors.Is(err, service.ErrBotAutomationInvalidSchedule),
		errors.Is(err, service.ErrBotAutomationInvalidTrigger),
		errors.Is(err, service.ErrBotAutomationInvalidAction),
		errors.Is(err, service.ErrBotAutomationInvalidLimits):
		RespondError(c, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	default:
		writeBotError(c, err)
	}
}

type promoteBotAutomationDraftResponse struct {
	Automation   BotAutomationResponse `json:"automation"`
	Draft        BotAssetResponse      `json:"draft"`
	Created      bool                  `json:"created"`
	DraftVersion int64                 `json:"draft_version"`
}

func toPromoteBotAutomationDraftResponse(res service.BotAutomationDraftPromotion) promoteBotAutomationDraftResponse {
	return promoteBotAutomationDraftResponse{
		Automation:   toBotAutomationResponse(res.Automation),
		Draft:        toBotAssetResponse(res.Draft),
		Created:      res.Created,
		DraftVersion: res.DraftVersion,
	}
}

// PromoteAutomationDraft POST /api/bots/:id/assets/:assetId/promote-automation
// Turns an automation_draft asset into a formal Bot automation.
func (h *BotHandler) PromoteAutomationDraft(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	res, err := svc.PromoteAutomationDraft(c.Request.Context(), owner, botID, assetID)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}
	c.JSON(status, toPromoteBotAutomationDraftResponse(res))
}

// MCPBotPromoteAutomationDraft POST /mcp/sessions/:id/bot/assets/:assetId/promote-automation
// Conversation-facing entry: the Bot/Owner are derived from the authenticated
// workspace, so the main chat can promote its own automation drafts.
func (h *BotHandler) MCPBotPromoteAutomationDraft(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	owner, bot, _, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	res, err := svc.PromoteAutomationDraft(c.Request.Context(), owner, bot.ID, assetID)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}
	c.JSON(status, toPromoteBotAutomationDraftResponse(res))
}

type createBotAutomationRequest struct {
	ProjectID    *int64          `json:"project_id"`
	Name         string          `json:"name"`
	ScheduleSpec json.RawMessage `json:"schedule_spec"`
	TriggerSpec  json.RawMessage `json:"trigger_spec"`
	ActionSpec   json.RawMessage `json:"action_spec"`
	Enabled      *bool           `json:"enabled"`
}

type GlobalBotAutomationResponse struct {
	BotAutomationResponse
	BotName   string `json:"bot_name"`
	BotStatus string `json:"bot_status"`
}

// ListGlobalAutomations GET /api/automations
// Cross-Bot automation list for the global automation center. Supports
// ?owner= (authz-checked) and ?enabled=true|false. Without ?owner=, returns
// every owner accessible to the caller (personal + orgs they belong to).
func (h *BotHandler) ListGlobalAutomations(c *gin.Context) {
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	filter := service.BotAutomationListFilter{}
	if raw := strings.TrimSpace(strings.ToLower(c.Query("enabled"))); raw == "true" || raw == "false" {
		v := raw == "true"
		filter.Enabled = &v
	}
	ctx := c.Request.Context()
	var rows []service.BotAutomationWithBot
	var err error
	if strings.TrimSpace(c.Query("owner")) != "" {
		owner, _, ok := h.resolveOwner(c, false)
		if !ok {
			return
		}
		rows, err = svc.ListByOwner(ctx, owner, filter)
	} else {
		rows, err = svc.ListAccessibleForUser(ctx, c.GetInt64("auth_user_id"), filter)
	}
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	resp := make([]GlobalBotAutomationResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, GlobalBotAutomationResponse{
			BotAutomationResponse: toBotAutomationResponse(row.Automation),
			BotName:               row.BotName,
			BotStatus:             row.BotStatus,
		})
	}
	c.JSON(http.StatusOK, resp)
}

// ListAutomations GET /api/bots/:id/automations
func (h *BotHandler) ListAutomations(c *gin.Context) {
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
	filter := service.BotAutomationListFilter{}
	if raw := strings.TrimSpace(strings.ToLower(c.Query("enabled"))); raw == "true" || raw == "false" {
		v := raw == "true"
		filter.Enabled = &v
	}
	rows, err := svc.List(c.Request.Context(), owner, botID, filter)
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

// CreateAutomation POST /api/bots/:id/automations
func (h *BotHandler) CreateAutomation(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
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
	var req createBotAutomationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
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
		Owner:        owner,
		BotID:        botID,
		ProjectID:    req.ProjectID,
		Name:         req.Name,
		ScheduleSpec: scheduleRaw,
		TriggerSpec:  triggerRaw,
		ActionSpec:   actionRaw,
		Enabled:      req.Enabled,
	})
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotAutomationResponse(auto))
}

// GetAutomation GET /api/bots/:id/automations/:automationId
func (h *BotHandler) GetAutomation(c *gin.Context) {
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
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	auto, err := svc.Get(c.Request.Context(), owner, botID, automationID)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationResponse(auto))
}

type updateBotAutomationRequest struct {
	ProjectID    json.RawMessage `json:"project_id"`
	Name         *string         `json:"name"`
	ScheduleSpec json.RawMessage `json:"schedule_spec"`
	TriggerSpec  json.RawMessage `json:"trigger_spec"`
	ActionSpec   json.RawMessage `json:"action_spec"`
	Enabled      *bool           `json:"enabled"`
}

// UpdateAutomation PATCH /api/bots/:id/automations/:automationId
func (h *BotHandler) UpdateAutomation(c *gin.Context) {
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
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	var req updateBotAutomationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	in := service.UpdateBotAutomationInput{
		Name:    req.Name,
		Enabled: req.Enabled,
	}
	if len(req.ProjectID) > 0 {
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
	auto, err := svc.Update(c.Request.Context(), owner, botID, automationID, in)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationResponse(auto))
}

// DeleteAutomation DELETE /api/bots/:id/automations/:automationId
func (h *BotHandler) DeleteAutomation(c *gin.Context) {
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
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	if err := svc.Delete(c.Request.Context(), owner, botID, automationID); err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// EnableAutomation POST /api/bots/:id/automations/:automationId/enable
func (h *BotHandler) EnableAutomation(c *gin.Context) {
	h.setAutomationEnabled(c, true)
}

// DisableAutomation POST /api/bots/:id/automations/:automationId/disable
func (h *BotHandler) DisableAutomation(c *gin.Context) {
	h.setAutomationEnabled(c, false)
}

func (h *BotHandler) setAutomationEnabled(c *gin.Context, enabled bool) {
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
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	auto, err := svc.SetEnabled(c.Request.Context(), owner, botID, automationID, enabled)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationResponse(auto))
}

type triggerBotAutomationRequest struct {
	IdempotencyKey string         `json:"idempotency_key"`
	TriggerRef     string         `json:"trigger_ref"`
	Payload        map[string]any `json:"payload"`
}

// TriggerAutomation POST /api/bots/:id/automations/:automationId/trigger
func (h *BotHandler) TriggerAutomation(c *gin.Context) {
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
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	var req triggerBotAutomationRequest
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(c, err.Error())
			return
		}
	}
	res, err := svc.TriggerManual(c.Request.Context(), owner, botID, automationID, service.TriggerBotAutomationInput{
		IdempotencyKey: strings.TrimSpace(req.IdempotencyKey),
		TriggerRef:     strings.TrimSpace(req.TriggerRef),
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
		task := h.taskResponse(c.Request.Context(), *res.Task)
		resp.Task = &task
	}
	status := http.StatusOK
	if !res.Deduplicated && (res.Run.Status == service.BotAutomationRunSuccess || res.Run.Status == service.BotAutomationRunWaitingHuman) {
		status = http.StatusCreated
	} else if !res.Deduplicated && res.Run.Status == service.BotAutomationRunRunning {
		status = http.StatusCreated
	}
	c.JSON(status, resp)
}

// ListAutomationRuns GET /api/bots/:id/automations/:automationId/runs
func (h *BotHandler) ListAutomationRuns(c *gin.Context) {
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
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	filter := service.BotAutomationRunListFilter{
		Status: strings.TrimSpace(c.Query("status")),
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = n
	}
	rows, err := svc.ListRuns(c.Request.Context(), owner, botID, automationID, filter)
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

// GetAutomationRun GET /api/bots/:id/automations/:automationId/runs/:runId
func (h *BotHandler) GetAutomationRun(c *gin.Context) {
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
	run, err := svc.GetRun(c.Request.Context(), owner, botID, automationID, runID)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAutomationRunResponse(run))
}

// ListAutomationDeadLetters GET /api/bots/:id/dead-letters
func (h *BotHandler) ListAutomationDeadLetters(c *gin.Context) {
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
	filter := service.BotAutomationDeadLetterListFilter{
		Status: strings.TrimSpace(c.Query("status")),
	}
	if raw := strings.TrimSpace(c.Query("automation_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid automation_id")
			return
		}
		filter.AutomationID = &id
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = n
	}
	rows, err := svc.ListDeadLetters(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotAutomationError(c, err)
		return
	}
	resp := make([]BotAutomationDeadLetterResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, toBotAutomationDeadLetterResponse(row))
	}
	c.JSON(http.StatusOK, resp)
}

// replayAutomationDeadLetter POST /api/bots/:id/dead-letters/:letterId/replay
func (h *BotHandler) ReplayAutomationDeadLetter(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	letterID, ok := parseBotIDParam(c, "letterId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	res, err := svc.ReplayDeadLetter(c.Request.Context(), owner, botID, letterID)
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
	c.JSON(http.StatusOK, resp)
}

// discardAutomationDeadLetter POST /api/bots/:id/dead-letters/:letterId/discard
func (h *BotHandler) DiscardAutomationDeadLetter(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	letterID, ok := parseBotIDParam(c, "letterId")
	if !ok {
		return
	}
	svc, ok := h.automationSvc(c)
	if !ok {
		return
	}
	if err := svc.DiscardDeadLetter(c.Request.Context(), owner, botID, letterID); err != nil {
		writeBotAutomationError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
