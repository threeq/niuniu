package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type BotConnectorResponse struct {
	ID                int64           `json:"id"`
	BotID             int64           `json:"bot_id"`
	Kind              string          `json:"kind"`
	Key               string          `json:"key"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	TargetRef         string          `json:"target_ref"`
	CredentialRef     string          `json:"credential_ref"`
	AllowedOperations []string        `json:"allowed_operations"`
	ApprovalMode      string          `json:"approval_mode"`
	Enabled           bool            `json:"enabled"`
	Metadata          json.RawMessage `json:"metadata"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

func toBotConnectorResponse(c store.BotConnector) BotConnectorResponse {
	meta := json.RawMessage(strings.TrimSpace(c.Metadata))
	if len(meta) == 0 || !json.Valid(meta) {
		meta = json.RawMessage(`{}`)
	}
	return BotConnectorResponse{
		ID:                c.ID,
		BotID:             c.BotID,
		Kind:              c.Kind,
		Key:               c.Key,
		Name:              c.Name,
		Description:       c.Description,
		TargetRef:         c.TargetRef,
		CredentialRef:     c.CredentialRef,
		AllowedOperations: service.DecodeBotConnectorOperations(c.AllowedOperations),
		ApprovalMode:      c.ApprovalMode,
		Enabled:           c.Enabled != 0,
		Metadata:          meta,
		CreatedAt:         c.CreatedAt,
		UpdatedAt:         c.UpdatedAt,
	}
}

func (h *BotHandler) connectorSvc(c *gin.Context) (*service.BotConnectorService, bool) {
	if h.Connectors == nil {
		InternalError(c, service.ErrBotConnectorInvokeUnavailable)
		return nil, false
	}
	return h.Connectors, true
}

func (h *BotHandler) policySvc(c *gin.Context) (*service.BotPolicyService, bool) {
	if h.Policy == nil {
		InternalError(c, service.ErrBotPolicyApprovalUnavailable)
		return nil, false
	}
	return h.Policy, true
}

func (h *BotHandler) skillSvc(c *gin.Context) (*service.BotSkillService, bool) {
	if h.Skills == nil {
		InternalError(c, service.ErrBotAssetInvalidContext)
		return nil, false
	}
	return h.Skills, true
}

// ListConnectors GET /api/bots/:id/connectors
func (h *BotHandler) ListConnectors(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	rows, err := svc.ListConnectors(c.Request.Context(), owner, botID)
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

type createBotConnectorRequest struct {
	Kind              string         `json:"kind" binding:"required"`
	Key               string         `json:"key"`
	Name              string         `json:"name"`
	Description       string         `json:"description"`
	TargetRef         string         `json:"target_ref"`
	CredentialRef     string         `json:"credential_ref"`
	AllowedOperations []string       `json:"allowed_operations"`
	ApprovalMode      string         `json:"approval_mode"`
	Enabled           *bool          `json:"enabled"`
	Metadata          map[string]any `json:"metadata"`
}

// CreateConnector POST /api/bots/:id/connectors
func (h *BotHandler) CreateConnector(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	var req createBotConnectorRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	row, err := svc.CreateConnector(c.Request.Context(), owner, botID, service.CreateBotConnectorInput{
		Kind:              req.Kind,
		Key:               req.Key,
		Name:              req.Name,
		Description:       req.Description,
		TargetRef:         req.TargetRef,
		CredentialRef:     req.CredentialRef,
		AllowedOperations: req.AllowedOperations,
		ApprovalMode:      req.ApprovalMode,
		Enabled:           req.Enabled,
		Metadata:          req.Metadata,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotConnectorResponse(row))
}

// GetConnector GET /api/bots/:id/connectors/:connectorId
func (h *BotHandler) GetConnector(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	row, err := svc.GetConnector(c.Request.Context(), owner, botID, connectorID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotConnectorResponse(row))
}

type updateBotConnectorRequest struct {
	Kind              *string         `json:"kind"`
	Name              *string         `json:"name"`
	Description       *string         `json:"description"`
	TargetRef         *string         `json:"target_ref"`
	CredentialRef     *string         `json:"credential_ref"`
	AllowedOperations *[]string       `json:"allowed_operations"`
	ApprovalMode      *string         `json:"approval_mode"`
	Metadata          *map[string]any `json:"metadata"`
}

// UpdateConnector PATCH /api/bots/:id/connectors/:connectorId
func (h *BotHandler) UpdateConnector(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	var req updateBotConnectorRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	row, err := svc.UpdateConnector(c.Request.Context(), owner, botID, connectorID, service.UpdateBotConnectorInput{
		Kind:              req.Kind,
		Name:              req.Name,
		Description:       req.Description,
		TargetRef:         req.TargetRef,
		CredentialRef:     req.CredentialRef,
		AllowedOperations: req.AllowedOperations,
		ApprovalMode:      req.ApprovalMode,
		Metadata:          req.Metadata,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotConnectorResponse(row))
}

// DeleteConnector DELETE /api/bots/:id/connectors/:connectorId
func (h *BotHandler) DeleteConnector(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	if err := svc.DeleteConnector(c.Request.Context(), owner, botID, connectorID); err != nil {
		writeBotError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BotHandler) setConnectorEnabled(c *gin.Context, enabled bool) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	connectorID, ok := parsePositiveIDParam(c, "connectorId")
	if !ok {
		return
	}
	svc, ok := h.connectorSvc(c)
	if !ok {
		return
	}
	row, err := svc.SetConnectorEnabled(c.Request.Context(), owner, botID, connectorID, enabled)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotConnectorResponse(row))
}

// EnableConnector POST /api/bots/:id/connectors/:connectorId/enable
func (h *BotHandler) EnableConnector(c *gin.Context) { h.setConnectorEnabled(c, true) }

// DisableConnector POST /api/bots/:id/connectors/:connectorId/disable
func (h *BotHandler) DisableConnector(c *gin.Context) { h.setConnectorEnabled(c, false) }

type botConnectorCallRequest struct {
	Connector         string         `json:"connector" binding:"required"`
	Operation         string         `json:"operation" binding:"required"`
	Input             map[string]any `json:"input"`
	SourceType        string         `json:"source_type"`
	TriggerRef        string         `json:"trigger_ref"`
	ProjectID         int64          `json:"project_id"`
	RunID             int64          `json:"run_id"`
	IdempotencyKey    string         `json:"idempotency_key"`
	ApprovalRequestID int64          `json:"approval_request_id"`
	Actor             string         `json:"actor"`
}

// CallConnector POST /api/bots/:id/connector-call
func (h *BotHandler) CallConnector(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.policySvc(c)
	if !ok {
		return
	}
	var req botConnectorCallRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.InvokeConnector(c.Request.Context(), service.BotConnectorCallRequest{
		Owner: owner, BotID: botID, ProjectID: req.ProjectID, Connector: req.Connector,
		Operation: req.Operation, Input: req.Input, SourceType: req.SourceType,
		TriggerRef: req.TriggerRef, RunID: req.RunID, IdempotencyKey: req.IdempotencyKey,
		ApprovalRequestID: req.ApprovalRequestID, Actor: req.Actor,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	status := http.StatusOK
	if res.Status == service.BotPolicyStatusPendingApproval {
		status = http.StatusAccepted
	}
	c.JSON(status, res)
}

type botToolCallRequest struct {
	Tool              string         `json:"tool" binding:"required"`
	Operation         string         `json:"operation"`
	Input             map[string]any `json:"input"`
	SourceType        string         `json:"source_type"`
	TriggerRef        string         `json:"trigger_ref"`
	ProjectID         int64          `json:"project_id"`
	RunID             int64          `json:"run_id"`
	ApprovalRequestID int64          `json:"approval_request_id"`
	Actor             string         `json:"actor"`
}

// EvaluateToolCall POST /api/bots/:id/tool-call
func (h *BotHandler) EvaluateToolCall(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.policySvc(c)
	if !ok {
		return
	}
	var req botToolCallRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.EvaluateToolCall(c.Request.Context(), service.BotToolCallRequest{
		Owner: owner, BotID: botID, ProjectID: req.ProjectID, Tool: req.Tool,
		Operation: req.Operation, Input: req.Input, SourceType: req.SourceType,
		TriggerRef: req.TriggerRef, RunID: req.RunID, ApprovalRequestID: req.ApprovalRequestID,
		Actor: req.Actor,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	status := http.StatusOK
	if res.Status == service.BotPolicyStatusPendingApproval {
		status = http.StatusAccepted
	}
	c.JSON(status, res)
}

// MCPBotConnectorCall POST /mcp/workspaces/:id/bot/connectors/call
// Bot and Owner are derived server-side from the authenticated workspace.
func (h *BotHandler) MCPBotConnectorCall(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if tokWS := c.GetInt64("mcp_workspace_id"); tokWS <= 0 || tokWS != wsID {
		RespondError(c, http.StatusForbidden, "BOT_CONNECTOR_WORKSPACE_MISMATCH",
			"workspace does not match the authenticated MCP session")
		return
	}
	svc, ok := h.policySvc(c)
	if !ok {
		return
	}
	var req struct {
		Connector         string         `json:"connector" binding:"required"`
		Operation         string         `json:"operation" binding:"required"`
		Input             map[string]any `json:"input"`
		TriggerRef        string         `json:"trigger_ref"`
		ProjectID         int64          `json:"project_id"`
		IdempotencyKey    string         `json:"idempotency_key"`
		ApprovalRequestID int64          `json:"approval_request_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	// SourceType is deliberately not read from the request: the service derives
	// provenance from server-observed workspace state.
	res, err := svc.InvokeConnectorForWorkspace(c.Request.Context(), service.WorkspaceBotConnectorCallInput{
		WorkspaceID: wsID, ProjectID: req.ProjectID, Connector: req.Connector,
		Operation: req.Operation, Input: req.Input,
		TriggerRef: req.TriggerRef, IdempotencyKey: req.IdempotencyKey,
		ApprovalRequestID: req.ApprovalRequestID,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	status := http.StatusOK
	if res.Status == service.BotPolicyStatusPendingApproval {
		status = http.StatusAccepted
	}
	c.JSON(status, res)
}
