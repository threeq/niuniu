package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// IM Bot observe-mode HTTP helpers: per-channel group-message capability
// configuration. Bot observe bindings themselves live under /api/bots.

func (h *IMBotHandler) botReadAccess(c *gin.Context) (service.OwnerRef, bool) {
	cid, ok := imbotIDParam(c, "cid")
	if !ok {
		return service.OwnerRef{}, false
	}
	uid, ok := h.callerUserID(c)
	if !ok {
		return service.OwnerRef{}, false
	}
	owner, err := h.svc.BotOwner(c.Request.Context(), cid)
	if err != nil {
		h.mapErr(c, err)
		return service.OwnerRef{}, false
	}
	if h.authz != nil {
		if err := h.authz.CanAccessOwner(c.Request.Context(), uid, owner); err != nil {
			writeAuthzError(c, err)
			return service.OwnerRef{}, false
		}
	}
	return owner, true
}

// GetGroupMessageCapability handles GET /api/imbot/bots/:cid/group-message-capability.
func (h *IMBotHandler) GetGroupMessageCapability(c *gin.Context) {
	owner, ok := h.botReadAccess(c)
	if !ok {
		return
	}
	cid, _ := imbotIDParam(c, "cid")
	cap, err := h.svc.GetChannelGroupMessageCapability(c.Request.Context(), owner, cid)
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusOK, cap)
}

type setGroupMessageCapabilityBody struct {
	ReceiveAllGroupMessages bool `json:"receive_all_group_messages"`
}

// SetGroupMessageCapability handles PUT /api/imbot/bots/:cid/group-message-capability.
func (h *IMBotHandler) SetGroupMessageCapability(c *gin.Context) {
	owner, _, ok := h.botWriteAccess(c)
	if !ok {
		return
	}
	cid, _ := imbotIDParam(c, "cid")
	var b setGroupMessageCapabilityBody
	if err := c.ShouldBindJSON(&b); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.svc.SetChannelReceiveAllGroupMessages(c.Request.Context(), owner, cid, b.ReceiveAllGroupMessages); err != nil {
		if errors.Is(err, service.ErrChannelCapabilityUnsupported) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "CHANNEL_CAPABILITY_UNSUPPORTED"})
			return
		}
		h.mapErr(c, err)
		return
	}
	cap, err := h.svc.GetChannelGroupMessageCapability(c.Request.Context(), owner, cid)
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusOK, cap)
}
