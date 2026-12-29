package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// MCPBotGroupList GET /mcp/workspaces/:id/bot/groups
// Lists discussion groups the Bot behind the authenticated workspace belongs
// to. Bot and Owner are derived from the MCP token workspace.
func (h *BotGroupHandler) MCPBotGroupList(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	_, _, groups, err := h.svc.ListBotGroupsForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, groups)
}

// MCPBotGroupMembers GET /mcp/workspaces/:id/bot/groups/:groupId/members
func (h *BotGroupHandler) MCPBotGroupMembers(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	groupID, ok := parsePositiveIDParam(c, "groupId")
	if !ok {
		return
	}
	_, _, _, members, err := h.svc.ListBotGroupMembersForWorkspace(c.Request.Context(), wsID, groupID)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, members)
}

type mcpBotGroupSendRequest struct {
	GroupID        int64   `json:"group_id"`
	Text           string  `json:"text"`
	Message        string  `json:"message"`
	Content        string  `json:"content"`
	Kind           string  `json:"kind"`
	ToBotID        *int64  `json:"to_bot_id"`
	ToBotIDs       []int64 `json:"to_bot_ids"`
	Mentions       []int64 `json:"mentions"`
	ReplyTo        *int64  `json:"reply_to"`
	ThreadID       string  `json:"thread_id"`
	IdempotencyKey string  `json:"idempotency_key"`
}

func (r mcpBotGroupSendRequest) text() string {
	if v := strings.TrimSpace(r.Text); v != "" {
		return r.Text
	}
	if v := strings.TrimSpace(r.Message); v != "" {
		return r.Message
	}
	return r.Content
}

// MCPBotGroupSend POST /mcp/workspaces/:id/bot/groups/:groupId/messages
// Broadcast (no explicit target) persists history without waking any Bot;
// explicit targets are persisted and delivered to the target Bot main
// conversations.
func (h *BotGroupHandler) MCPBotGroupSend(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	groupID, ok := parsePositiveIDParam(c, "groupId")
	if !ok {
		return
	}
	var req mcpBotGroupSendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	groupID = req.GroupIDOr(groupID)
	res, err := h.svc.SendBotGroupMessage(c.Request.Context(), wsID, service.BotGroupSendInput{
		GroupID:        groupID,
		Text:           req.text(),
		Kind:           req.Kind,
		ToBotID:        req.ToBotID,
		ToBotIDs:       req.ToBotIDs,
		Mentions:       req.Mentions,
		ReplyTo:        req.ReplyTo,
		ThreadID:       req.ThreadID,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusCreated, res)
}

// GroupIDOr keeps the path group id authoritative unless the path was absent.
func (r mcpBotGroupSendRequest) GroupIDOr(pathID int64) int64 {
	if pathID > 0 {
		return pathID
	}
	return r.GroupID
}

// MCPBotGroupMessages GET /mcp/workspaces/:id/bot/groups/:groupId/messages
// Reads recent group history for a member Bot (limit / since_id / before_id).
func (h *BotGroupHandler) MCPBotGroupMessages(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	groupID, ok := parsePositiveIDParam(c, "groupId")
	if !ok {
		return
	}
	q := service.BotGroupMessageQuery{}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			BadRequest(c, "invalid limit")
			return
		}
		q.Limit = v
	}
	if raw := strings.TrimSpace(c.Query("since_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			BadRequest(c, "invalid since_id")
			return
		}
		q.SinceID = v
	}
	if raw := strings.TrimSpace(c.Query("before_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			BadRequest(c, "invalid before_id")
			return
		}
		q.BeforeID = v
	}
	_, _, messages, err := h.svc.ListBotGroupMessagesForWorkspace(c.Request.Context(), wsID, groupID, q)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, messages)
}

type mcpBotGroupRetryRequest struct {
	TargetBotID *int64 `json:"target_bot_id"`
}

// MCPBotGroupRetryDelivery POST /mcp/workspaces/:id/bot/groups/:groupId/messages/:messageId/retry
// Retries delivery of a persisted group message for a member Bot. Bot and
// Owner are derived from the MCP workspace token.
func (h *BotGroupHandler) MCPBotGroupRetryDelivery(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	groupID, ok := parsePositiveIDParam(c, "groupId")
	if !ok {
		return
	}
	messageID, ok := parsePositiveIDParam(c, "messageId")
	if !ok {
		return
	}
	var req mcpBotGroupRetryRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, err.Error())
		return
	}
	_, _, res, err := h.svc.RetryBotGroupDeliveryForWorkspace(c.Request.Context(), wsID, groupID, messageID, req.TargetBotID)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}
