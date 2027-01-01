package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

type setBotNodeRequest struct {
	NodeID *int64 `json:"node_id"`
}

// SetNode — POST /api/bots/:id/node
// Reassigns the Bot's run node (or clears it back to local when node_id is
// null/0). Used for recovery after a node is removed; the main workspace is
// re-provisioned on the newly assigned online node.
func (h *BotHandler) SetNode(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req setBotNodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	in := service.UpdateBotInput{}
	if req.NodeID == nil || *req.NodeID <= 0 {
		in.ClearNode = true
	} else {
		v := *req.NodeID
		in.NodeID = &v
	}
	bot, err := h.svc.UpdateBot(c.Request.Context(), owner, id, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.botResponseFor(c.Request.Context(), bot))
}
