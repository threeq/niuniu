package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type BotChatBindingResponse struct {
	ID               int64           `json:"id"`
	BotID            int64           `json:"bot_id"`
	ChannelID        int64           `json:"channel_id"`
	ExternalChatID   string          `json:"external_chat_id"`
	ExternalThreadID string          `json:"external_thread_id"`
	Purpose          string          `json:"purpose"`
	DefaultProjectID *int64          `json:"default_project_id"`
	Allowlist        []string        `json:"allowlist"`
	Enabled          bool            `json:"enabled"`
	ObserveConfig    json.RawMessage `json:"observe_config,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

func toBotChatBindingResponse(b store.BotChatBinding) BotChatBindingResponse {
	return BotChatBindingResponse{
		ID:               b.ID,
		BotID:            b.BotID,
		ChannelID:        b.ChannelID,
		ExternalChatID:   b.ExternalChatID,
		ExternalThreadID: b.ExternalThreadID,
		Purpose:          b.Purpose,
		DefaultProjectID: nullableInt64(b.DefaultProjectID),
		Allowlist:        service.DecodeBotChatBindingAllowlist(b.Allowlist),
		Enabled:          b.Enabled != 0,
		CreatedAt:        b.CreatedAt,
		UpdatedAt:        b.UpdatedAt,
	}
}

func (h *BotHandler) bindingResponse(c *gin.Context, owner service.OwnerRef, b store.BotChatBinding) BotChatBindingResponse {
	resp := toBotChatBindingResponse(b)
	if b.Purpose == service.BotChatBindingPurposeObserve && h.svc != nil {
		if cfg, err := h.svc.GetBotObserveConfig(c.Request.Context(), owner, b.BotID, b.ID); err == nil {
			if raw, merr := json.Marshal(cfg); merr == nil {
				resp.ObserveConfig = raw
			}
		}
	}
	return resp
}

type createBotChatBindingRequest struct {
	ChannelID        int64           `json:"channel_id" binding:"required"`
	ExternalChatID   string          `json:"external_chat_id"`
	ExternalThreadID string          `json:"external_thread_id"`
	Purpose          string          `json:"purpose"`
	DefaultProjectID *int64          `json:"default_project_id"`
	Allowlist        json.RawMessage `json:"allowlist"`
	Enabled          *bool           `json:"enabled"`
	ObserveConfig    json.RawMessage `json:"observe_config"`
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
		resp = append(resp, h.bindingResponse(c, owner, row))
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
		Purpose:          req.Purpose,
		DefaultProjectID: req.DefaultProjectID,
		Allowlist:        req.Allowlist,
		Enabled:          req.Enabled,
		ObserveConfig:    req.ObserveConfig,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, h.bindingResponse(c, owner, row))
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
	c.JSON(http.StatusOK, h.bindingResponse(c, owner, row))
}

type updateBotChatBindingRequest struct {
	ExternalChatID   *string         `json:"external_chat_id"`
	ExternalThreadID *string         `json:"external_thread_id"`
	Purpose          *string         `json:"purpose"`
	DefaultProjectID json.RawMessage `json:"default_project_id"`
	Allowlist        json.RawMessage `json:"allowlist"`
	Enabled          *bool           `json:"enabled"`
	ObserveConfig    json.RawMessage `json:"observe_config"`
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
		Purpose:          req.Purpose,
		Allowlist:        req.Allowlist,
		Enabled:          req.Enabled,
		ObserveConfig:    req.ObserveConfig,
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
	c.JSON(http.StatusOK, h.bindingResponse(c, owner, row))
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

// GetBindingObserveConfig returns the observe-mode configuration for a binding.
func (h *BotHandler) GetBindingObserveConfig(c *gin.Context) {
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
	cfg, err := h.svc.GetBotObserveConfig(c.Request.Context(), owner, botID, bindingID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, cfg)
}

// SetBindingObserveConfig replaces the observe-mode configuration for a
// purpose=observe binding. The body may be the config object directly or
// wrapped as {"observe_config": {...}}.
func (h *BotHandler) SetBindingObserveConfig(c *gin.Context) {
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
	var raw json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		BadRequest(c, err.Error())
		return
	}
	cfgRaw := raw
	var wrapper struct {
		ObserveConfig json.RawMessage `json:"observe_config"`
	}
	if json.Unmarshal(raw, &wrapper) == nil && len(wrapper.ObserveConfig) > 0 {
		cfgRaw = wrapper.ObserveConfig
	}
	cfg, err := h.svc.SetBotObserveConfig(c.Request.Context(), owner, botID, bindingID, cfgRaw)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, cfg)
}

// ListObserveMessages returns recent observation context rows for a Bot,
// owner/bot isolated, with optional binding_id/chat_id/limit filters.
func (h *BotHandler) ListObserveMessages(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	filter := service.BotObserveMessageFilter{
		ExternalChatID:   c.Query("external_chat_id"),
		ExternalThreadID: c.Query("external_thread_id"),
	}
	if v := c.Query("binding_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid binding_id")
			return
		}
		filter.BindingID = id
	}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = n
	}
	items, err := h.svc.ListBotObserveMessages(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// MigrateLegacyObserve maps legacy project-level observe/Agent-employee chats
// onto Bot observe bindings for this Bot's owner. Additive and idempotent.
func (h *BotHandler) MigrateLegacyObserve(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	if _, err := h.svc.GetBot(c.Request.Context(), owner, botID); err != nil {
		writeBotError(c, err)
		return
	}
	report, err := h.svc.MigrateLegacyObserveChats(c.Request.Context(), owner, &botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, report)
}
