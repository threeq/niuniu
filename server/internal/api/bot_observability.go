package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

func (h *BotHandler) observabilitySvc(c *gin.Context) (*service.BotObservabilityService, bool) {
	if h.Observability == nil {
		InternalError(c, errors.New("bot observability service is unavailable"))
		return nil, false
	}
	return h.Observability, true
}

func (h *BotHandler) safetySvc(c *gin.Context) (*service.BotSafetyService, bool) {
	if h.Safety == nil {
		InternalError(c, errors.New("bot safety service is unavailable"))
		return nil, false
	}
	return h.Safety, true
}

func parseOptionalTimeQuery(c *gin.Context, name string) (*time.Time, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		BadRequest(c, "invalid "+name+"; expected RFC3339 timestamp")
		return nil, false
	}
	return &t, true
}

// BotStats GET /api/bots/:id/stats
func (h *BotHandler) BotStats(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.observabilitySvc(c)
	if !ok {
		return
	}
	var filter service.BotStatsFilter
	if raw := strings.TrimSpace(c.Query("project_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid project_id")
			return
		}
		filter.ProjectID = &id
	}
	if since, ok := parseOptionalTimeQuery(c, "since"); !ok {
		return
	} else {
		filter.Since = since
	}
	if until, ok := parseOptionalTimeQuery(c, "until"); !ok {
		return
	} else {
		filter.Until = until
	}
	stats, err := svc.GetStats(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, stats)
}

// BotEvaluation GET /api/bots/:id/evaluation
func (h *BotHandler) BotEvaluation(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.observabilitySvc(c)
	if !ok {
		return
	}
	windowDays := 7
	if raw := strings.TrimSpace(c.Query("window_days")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			BadRequest(c, "invalid window_days")
			return
		}
		windowDays = v
	}
	evaluation, err := svc.GetEvaluation(c.Request.Context(), owner, botID, windowDays)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, evaluation)
}

// SecurityAudit GET /api/bots/:id/security-audit
func (h *BotHandler) SecurityAudit(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.observabilitySvc(c)
	if !ok {
		return
	}
	filter := service.BotSecurityAuditFilter{
		Category:   strings.TrimSpace(c.Query("category")),
		Outcome:    strings.TrimSpace(c.Query("outcome")),
		EventType:  strings.TrimSpace(c.Query("event_type")),
		SourceType: strings.TrimSpace(c.Query("source_type")),
	}
	if since, ok := parseOptionalTimeQuery(c, "since"); !ok {
		return
	} else {
		filter.Since = since
	}
	if until, ok := parseOptionalTimeQuery(c, "until"); !ok {
		return
	} else {
		filter.Until = until
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = v
	}
	audit, err := svc.GetSecurityAudit(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, audit)
}

// SafetyState GET /api/bots/:id/safety
func (h *BotHandler) SafetyState(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.safetySvc(c)
	if !ok {
		return
	}
	state, err := svc.GetState(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}

type botKillSwitchRequest struct {
	Enabled *bool  `json:"enabled"`
	Reason  string `json:"reason"`
}

type botKillSwitchResponse struct {
	Control     service.BotSafetyControl `json:"control"`
	State       service.BotSafetyState   `json:"state"`
	AuditEvents []BotAuditEventResponse  `json:"audit_events"`
}

// SetKillSwitch POST /api/bots/:id/kill-switch
func (h *BotHandler) SetKillSwitch(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.safetySvc(c)
	if !ok {
		return
	}
	var req botKillSwitchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.Enabled == nil {
		BadRequest(c, "enabled is required")
		return
	}
	control, events, err := svc.SetKillSwitch(c.Request.Context(), owner, *req.Enabled, req.Reason)
	if err != nil {
		writeBotError(c, err)
		return
	}
	state, err := svc.GetState(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := botKillSwitchResponse{Control: control, State: state}
	resp.AuditEvents = make([]BotAuditEventResponse, 0, len(events))
	for _, ev := range events {
		resp.AuditEvents = append(resp.AuditEvents, toBotAuditEventResponse(ev))
	}
	c.JSON(http.StatusOK, resp)
}

type botSafetyActionRequest struct {
	Reason string `json:"reason"`
}

type botSafetyActionResponse struct {
	Bot        BotResponse           `json:"bot"`
	AuditEvent BotAuditEventResponse `json:"audit_event"`
}

func bindOptionalSafetyReason(c *gin.Context, req *botSafetyActionRequest) bool {
	if err := c.ShouldBindJSON(req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, err.Error())
		return false
	}
	return true
}

// PauseBot POST /api/bots/:id/pause
func (h *BotHandler) PauseBot(c *gin.Context) {
	h.setBotPaused(c, true)
}

// ResumeBot POST /api/bots/:id/resume
func (h *BotHandler) ResumeBot(c *gin.Context) {
	h.setBotPaused(c, false)
}

func (h *BotHandler) setBotPaused(c *gin.Context, paused bool) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.safetySvc(c)
	if !ok {
		return
	}
	var req botSafetyActionRequest
	if !bindOptionalSafetyReason(c, &req) {
		return
	}
	var botErr error
	var botResp BotResponse
	var evResp BotAuditEventResponse
	if paused {
		bot, ev, err := svc.PauseBot(c.Request.Context(), owner, botID, req.Reason)
		botErr = err
		if err == nil {
			botResp, evResp = toBotResponse(bot), toBotAuditEventResponse(ev)
		}
	} else {
		bot, ev, err := svc.ResumeBot(c.Request.Context(), owner, botID, req.Reason)
		botErr = err
		if err == nil {
			botResp, evResp = toBotResponse(bot), toBotAuditEventResponse(ev)
		}
	}
	if botErr != nil {
		writeBotError(c, botErr)
		return
	}
	c.JSON(http.StatusOK, botSafetyActionResponse{Bot: botResp, AuditEvent: evResp})
}

// StopAllAutomations POST /api/bots/:id/automations/stop-all
func (h *BotHandler) StopAllAutomations(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.safetySvc(c)
	if !ok {
		return
	}
	var req botSafetyActionRequest
	if !bindOptionalSafetyReason(c, &req) {
		return
	}
	disabled, ev, err := svc.StopAllAutomations(c.Request.Context(), owner, botID, req.Reason)
	if err != nil {
		writeBotError(c, err)
		return
	}
	ids := make([]int64, 0, len(disabled))
	for _, a := range disabled {
		ids = append(ids, a.ID)
	}
	c.JSON(http.StatusOK, gin.H{
		"disabled_count": len(disabled),
		"automation_ids": ids,
		"audit_event":    toBotAuditEventResponse(ev),
	})
}

type botEmergencyRollbackRequest struct {
	AssetID *int64 `json:"asset_id"`
	Version *int64 `json:"version"`
	Reason  string `json:"reason"`
}

// EmergencyRollback POST /api/bots/:id/emergency-rollback
func (h *BotHandler) EmergencyRollback(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.safetySvc(c)
	if !ok {
		return
	}
	var req botEmergencyRollbackRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, err.Error())
		return
	}
	if req.AssetID != nil && *req.AssetID <= 0 {
		BadRequest(c, "invalid asset_id")
		return
	}
	if req.Version != nil && *req.Version <= 0 {
		BadRequest(c, "invalid version")
		return
	}
	res, err := svc.EmergencyRollback(c.Request.Context(), owner, botID, service.BotEmergencyRollbackInput{
		AssetID: req.AssetID, Version: req.Version, Reason: req.Reason,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}
