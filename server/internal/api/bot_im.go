package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

type botIMSendRequest struct {
	Message           string `json:"message"`
	Text              string `json:"text"`
	Target            string `json:"target"`
	BindingID         int64  `json:"binding_id"`
	Purpose           string `json:"purpose"`
	ThreadID          string `json:"thread_id"`
	ReplyToMessageID  string `json:"reply_to_message_id"`
	IdempotencyKey    string `json:"idempotency_key"`
	SourceType        string `json:"source_type"`
	TriggerRef        string `json:"trigger_ref"`
	ApprovalRequestID int64  `json:"approval_request_id"`
}

func (r botIMSendRequest) input() service.BotIMSendInput {
	content := r.Message
	if strings.TrimSpace(content) == "" {
		content = r.Text
	}
	return service.BotIMSendInput{
		Content:           content,
		Target:            r.Target,
		BindingID:         r.BindingID,
		Purpose:           r.Purpose,
		ThreadID:          r.ThreadID,
		ReplyToMessageID:  r.ReplyToMessageID,
		IdempotencyKey:    r.IdempotencyKey,
		SourceType:        r.SourceType,
		TriggerRef:        r.TriggerRef,
		ApprovalRequestID: r.ApprovalRequestID,
	}
}

func (r *botIMSendRequest) mergeMCPControlFromQuery(c *gin.Context) {
	if r.SourceType == "" {
		r.SourceType = strings.TrimSpace(c.Query("source_type"))
	}
	if r.TriggerRef == "" {
		r.TriggerRef = strings.TrimSpace(c.Query("trigger_ref"))
	}
	if r.ApprovalRequestID <= 0 {
		if raw := strings.TrimSpace(c.Query("approval_request_id")); raw != "" {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
				r.ApprovalRequestID = n
			}
		}
	}
}

func writeBotIMSendResponse(c *gin.Context, res service.BotIMSendResult, err error) {
	if err != nil {
		writeBotError(c, err)
		return
	}
	status := http.StatusOK
	if res.Status == service.BotIMSendStatusPendingApproval {
		status = http.StatusAccepted
	}
	c.JSON(status, res)
}

// SendIMMessage POST /api/bots/:id/im/messages
// Owner-authenticated proactive Bot IM send. Bot and Owner come from the
// authenticated owner + path id; targets are restricted to this Bot's active
// bindings.
func (h *BotHandler) SendIMMessage(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	if h.IM == nil {
		RespondError(c, http.StatusServiceUnavailable, "BOT_IM_UNAVAILABLE", "IM service unavailable")
		return
	}
	var req botIMSendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := h.IM.SendBotIMMessageForOwner(c.Request.Context(), owner, botID, req.input())
	writeBotIMSendResponse(c, res, err)
}

// MCPBotSendIMMessage POST /mcp/workspaces/:id/bot/im/messages
// Bot and Owner are derived server-side from the authenticated MCP workspace
// token; source_type is advisory only and can never downgrade server-derived
// untrusted provenance.
func (h *BotHandler) MCPBotSendIMMessage(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	if h.IM == nil {
		RespondError(c, http.StatusServiceUnavailable, "BOT_IM_UNAVAILABLE", "IM service unavailable")
		return
	}
	var req botIMSendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	req.mergeMCPControlFromQuery(c)
	res, err := h.IM.SendBotIMMessageForWorkspace(c.Request.Context(), wsID, req.input())
	writeBotIMSendResponse(c, res, err)
}

// MCPBotListIMBindings GET /mcp/workspaces/:id/bot/im/bindings
// Lists this Bot's chat bindings so the agent can pick a binding_id target.
func (h *BotHandler) MCPBotListIMBindings(c *gin.Context) {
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
	rows, err := h.svc.ListBotChatBindings(c.Request.Context(), owner, bot.ID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotChatBindingResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, toBotChatBindingResponse(row))
	}
	c.JSON(http.StatusOK, resp)
}
