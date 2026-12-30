package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// SessionMessageHandler backs the cross-session agent messaging tools
// (list_sessions / send_session_message).
//
// The SENDER is always the workspace the MCP bearer token belongs to
// (mcp_workspace_id, set by MCPTokenAuth) — never a request-body field, so one
// workspace cannot impersonate another. Peers are restricted to the sender's
// own project by the service.
type SessionMessageHandler struct {
	Svc *service.SessionMessageService
}

// ListPeers handles GET /mcp/peer-sessions.
func (h *SessionMessageHandler) ListPeers(c *gin.Context) {
	senderID := c.GetInt64("mcp_workspace_id")
	if senderID == 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "SESSION_UNBOUND", "message": "MCP token is not bound to a session"},
		})
		return
	}
	peers, err := h.Svc.List(c.Request.Context(), senderID)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": peers})
}

// SendMessage handles POST /mcp/session-messages/send.
// Body: {target_session_id, text, reply_to?}
func (h *SessionMessageHandler) SendMessage(c *gin.Context) {
	senderID := c.GetInt64("mcp_workspace_id")
	if senderID == 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "SESSION_UNBOUND", "message": "MCP token is not bound to a session"},
		})
		return
	}
	var req struct {
		TargetSessionID int64  `json:"target_session_id"`
		Text            string `json:"text"`
		ReplyTo         string `json:"reply_to"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := h.Svc.Send(c.Request.Context(), senderID, service.SessionMessageRequest{
		TargetSessionID: req.TargetSessionID,
		Text:            req.Text,
		ReplyTo:         req.ReplyTo,
	})
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":     "sent",
		"message_id": res.MessageID,
		"session_id": res.SessionID,
		"queued":     res.Queued,
	})
}
