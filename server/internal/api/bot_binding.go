package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type BotChatBindingResponse struct {
	ID               int64     `json:"id"`
	BotID            int64     `json:"bot_id"`
	ChannelID        int64     `json:"channel_id"`
	ExternalChatID   string    `json:"external_chat_id"`
	ExternalThreadID string    `json:"external_thread_id"`
	ExternalChatName string    `json:"external_chat_name"`
	ExternalChatType string    `json:"external_chat_type"`
	Purpose          string    `json:"purpose"`
	TriggerMode      string    `json:"trigger_mode"`
	ReplyPolicy      string    `json:"reply_policy"`
	Status           string    `json:"status"`
	DefaultProjectID *int64    `json:"default_project_id"`
	Allowlist        []string  `json:"allowlist"`
	Enabled          bool      `json:"enabled"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func toBotChatBindingResponse(b store.BotChatBinding) BotChatBindingResponse {
	status := b.Status
	if status == "" {
		status = service.BotChatBindingStatusActive
		if b.Enabled == 0 {
			status = service.BotChatBindingStatusDisabled
		}
	}
	triggerMode := b.TriggerMode
	if triggerMode == "" {
		triggerMode = service.BotChatBindingTriggerAlways
	}
	replyPolicy := b.ReplyPolicy
	if replyPolicy == "" {
		replyPolicy = service.BotChatBindingReplyPolicyReply
	}
	return BotChatBindingResponse{
		ID:               b.ID,
		BotID:            b.BotID,
		ChannelID:        b.ChannelID,
		ExternalChatID:   b.ExternalChatID,
		ExternalThreadID: b.ExternalThreadID,
		ExternalChatName: b.ExternalChatName,
		ExternalChatType: b.ExternalChatType,
		Purpose:          b.Purpose,
		TriggerMode:      triggerMode,
		ReplyPolicy:      replyPolicy,
		Status:           status,
		DefaultProjectID: nullableInt64(b.DefaultProjectID),
		Allowlist:        service.DecodeBotChatBindingAllowlist(b.Allowlist),
		Enabled:          b.Enabled != 0,
		CreatedAt:        b.CreatedAt,
		UpdatedAt:        b.UpdatedAt,
	}
}

type createBotChatBindingRequest struct {
	ChannelID        int64           `json:"channel_id" binding:"required"`
	ExternalChatID   string          `json:"external_chat_id"`
	ExternalThreadID string          `json:"external_thread_id"`
	ExternalChatName string          `json:"external_chat_name"`
	ExternalChatType string          `json:"external_chat_type"`
	Purpose          string          `json:"purpose"`
	TriggerMode      string          `json:"trigger_mode"`
	ReplyPolicy      string          `json:"reply_policy"`
	Status           string          `json:"status"`
	DefaultProjectID *int64          `json:"default_project_id"`
	Allowlist        json.RawMessage `json:"allowlist"`
	Enabled          *bool           `json:"enabled"`
}

func (h *BotHandler) ListBindings(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	rows, err := h.svc.ListBotChatBindings(c.Request.Context(), owner, botID)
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

func (h *BotHandler) CreateBinding(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req createBotChatBindingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	row, err := h.svc.CreateBotChatBinding(c.Request.Context(), owner, botID, service.CreateBotChatBindingInput{
		ChannelID:        req.ChannelID,
		ExternalChatID:   req.ExternalChatID,
		ExternalThreadID: req.ExternalThreadID,
		ExternalChatName: req.ExternalChatName,
		ExternalChatType: req.ExternalChatType,
		Purpose:          req.Purpose,
		TriggerMode:      req.TriggerMode,
		ReplyPolicy:      req.ReplyPolicy,
		Status:           req.Status,
		DefaultProjectID: req.DefaultProjectID,
		Allowlist:        req.Allowlist,
		Enabled:          req.Enabled,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotChatBindingResponse(row))
}

func (h *BotHandler) GetBinding(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	bindingID, ok := parseBotIDParam(c, "bindingId")
	if !ok {
		return
	}
	row, err := h.svc.GetBotChatBinding(c.Request.Context(), owner, botID, bindingID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotChatBindingResponse(row))
}

type updateBotChatBindingRequest struct {
	ExternalChatID   *string         `json:"external_chat_id"`
	ExternalThreadID *string         `json:"external_thread_id"`
	ExternalChatName *string         `json:"external_chat_name"`
	ExternalChatType *string         `json:"external_chat_type"`
	Purpose          *string         `json:"purpose"`
	TriggerMode      *string         `json:"trigger_mode"`
	ReplyPolicy      *string         `json:"reply_policy"`
	Status           *string         `json:"status"`
	DefaultProjectID json.RawMessage `json:"default_project_id"`
	Allowlist        json.RawMessage `json:"allowlist"`
	Enabled          *bool           `json:"enabled"`
}

func (h *BotHandler) UpdateBinding(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	bindingID, ok := parseBotIDParam(c, "bindingId")
	if !ok {
		return
	}
	var req updateBotChatBindingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	in := service.UpdateBotChatBindingInput{
		ExternalChatID:   req.ExternalChatID,
		ExternalThreadID: req.ExternalThreadID,
		ExternalChatName: req.ExternalChatName,
		ExternalChatType: req.ExternalChatType,
		Purpose:          req.Purpose,
		TriggerMode:      req.TriggerMode,
		ReplyPolicy:      req.ReplyPolicy,
		Status:           req.Status,
		Allowlist:        req.Allowlist,
		Enabled:          req.Enabled,
	}
	if present, val, clear, err := parseOptionalNullableInt64(req.DefaultProjectID); err != nil {
		BadRequest(c, "invalid default_project_id")
		return
	} else if present {
		if clear {
			in.ClearDefaultProject = true
		} else {
			in.DefaultProjectID = val
		}
	}
	row, err := h.svc.UpdateBotChatBinding(c.Request.Context(), owner, botID, bindingID, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotChatBindingResponse(row))
}

func (h *BotHandler) DeleteBinding(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	bindingID, ok := parseBotIDParam(c, "bindingId")
	if !ok {
		return
	}
	if err := h.svc.DeleteBotChatBinding(c.Request.Context(), owner, botID, bindingID); err != nil {
		writeBotError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
