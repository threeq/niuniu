package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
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
	Status           string          `json:"status"`
	TriggerMode      string          `json:"trigger_mode"`
	ReplyPolicy      string          `json:"reply_policy"`
	ExternalChatName string          `json:"external_chat_name"`
	ExternalChatType string          `json:"external_chat_type"`
	LastMessageAt    *time.Time      `json:"last_message_at"`
	PairedBy         *int64          `json:"paired_by"`
	PairedAt         *time.Time      `json:"paired_at"`
	OwnerActorID     string          `json:"owner_actor_id"`
	ObserveConfig    json.RawMessage `json:"observe_config,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

func toBotChatBindingResponse(b store.BotChatBinding) BotChatBindingResponse {
	var lastMessageAt, pairedAt *time.Time
	if b.LastMessageAt.Valid {
		t := b.LastMessageAt.Time
		lastMessageAt = &t
	}
	if b.PairedAt.Valid {
		t := b.PairedAt.Time
		pairedAt = &t
	}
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
		Status:           b.Status,
		TriggerMode:      b.TriggerMode,
		ReplyPolicy:      b.ReplyPolicy,
		ExternalChatName: b.ExternalChatName,
		ExternalChatType: b.ExternalChatType,
		LastMessageAt:    lastMessageAt,
		PairedBy:         nullableInt64(b.PairedBy),
		PairedAt:         pairedAt,
		OwnerActorID:     b.OwnerActorID,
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
	TriggerMode      string          `json:"trigger_mode"`
	ReplyPolicy      string          `json:"reply_policy"`
	DefaultProjectID *int64          `json:"default_project_id"`
	Allowlist        json.RawMessage `json:"allowlist"`
	Enabled          *bool           `json:"enabled"`
	Status           string          `json:"status"`
	ExternalChatName string          `json:"external_chat_name"`
	ExternalChatType string          `json:"external_chat_type"`
	OwnerActorID     string          `json:"owner_actor_id"`
	PairedBy         *int64          `json:"paired_by"`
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
		TriggerMode:      req.TriggerMode,
		ReplyPolicy:      req.ReplyPolicy,
		DefaultProjectID: req.DefaultProjectID,
		Allowlist:        req.Allowlist,
		Enabled:          req.Enabled,
		Status:           req.Status,
		ExternalChatName: req.ExternalChatName,
		ExternalChatType: req.ExternalChatType,
		OwnerActorID:     req.OwnerActorID,
		PairedBy:         req.PairedBy,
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
	TriggerMode      *string         `json:"trigger_mode"`
	ReplyPolicy      *string         `json:"reply_policy"`
	DefaultProjectID json.RawMessage `json:"default_project_id"`
	Allowlist        json.RawMessage `json:"allowlist"`
	Enabled          *bool           `json:"enabled"`
	Status           *string         `json:"status"`
	ExternalChatName *string         `json:"external_chat_name"`
	ExternalChatType *string         `json:"external_chat_type"`
	OwnerActorID     *string         `json:"owner_actor_id"`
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
		TriggerMode:      req.TriggerMode,
		ReplyPolicy:      req.ReplyPolicy,
		Allowlist:        req.Allowlist,
		Enabled:          req.Enabled,
		Status:           req.Status,
		ExternalChatName: req.ExternalChatName,
		ExternalChatType: req.ExternalChatType,
		OwnerActorID:     req.OwnerActorID,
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

type BotKnownActorResponse struct {
	ActorExtID string     `json:"actor_ext_id"`
	ActorName  string     `json:"actor_name,omitempty"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	Sources    []string   `json:"sources"`
	IsOwner    bool       `json:"is_owner"`
	Allowed    bool       `json:"allowed"`
}

func toBotKnownActorsResponse(items []service.BotKnownActor) []BotKnownActorResponse {
	resp := make([]BotKnownActorResponse, 0, len(items))
	for _, item := range items {
		sources := item.Sources
		if sources == nil {
			sources = []string{}
		}
		resp = append(resp, BotKnownActorResponse{
			ActorExtID: item.ActorExtID,
			ActorName:  item.ActorName,
			LastSeenAt: item.LastSeenAt,
			Sources:    sources,
			IsOwner:    item.IsOwner,
			Allowed:    item.Allowed,
		})
	}
	return resp
}

// ListBindingKnownActors handles GET /api/bots/:id/im/bindings/:bindingId/known-actors.
func (h *BotHandler) ListBindingKnownActors(c *gin.Context) {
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
	items, err := h.svc.ListBotKnownActors(c.Request.Context(), owner, botID, service.BotKnownActorFilter{
		BindingID: bindingID,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": toBotKnownActorsResponse(items)})
}

// ListKnownActors handles GET /api/bots/:id/im/known-actors?channel_id=&chat_ext_id=&thread_ext_id=.
func (h *BotHandler) ListKnownActors(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	channelID, err := strconv.ParseInt(strings.TrimSpace(c.Query("channel_id")), 10, 64)
	if err != nil || channelID <= 0 {
		BadRequest(c, "invalid channel_id")
		return
	}
	chatExtID := strings.TrimSpace(c.Query("chat_ext_id"))
	if chatExtID == "" {
		chatExtID = strings.TrimSpace(c.Query("external_chat_id"))
	}
	threadExtID := strings.TrimSpace(c.Query("thread_ext_id"))
	if threadExtID == "" {
		threadExtID = strings.TrimSpace(c.Query("external_thread_id"))
	}
	items, err := h.svc.ListBotKnownActors(c.Request.Context(), owner, botID, service.BotKnownActorFilter{
		ChannelID:   channelID,
		ChatExtID:   chatExtID,
		ThreadExtID: threadExtID,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": toBotKnownActorsResponse(items)})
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

// --- chat pairing requests ---------------------------------------------------

type BotChatRequestResponse struct {
	ID                int64      `json:"id"`
	OwnerType         string     `json:"owner_type"`
	OwnerID           int64      `json:"owner_id"`
	ChannelID         int64      `json:"channel_id"`
	ExternalChatID    string     `json:"external_chat_id"`
	ExternalThreadID  string     `json:"external_thread_id"`
	ChatName          string     `json:"chat_name"`
	ChatType          string     `json:"chat_type"`
	ActorExtID        string     `json:"actor_ext_id"`
	SampleMessage     string     `json:"sample_message"`
	Status            string     `json:"status"`
	ApprovedBotID     *int64     `json:"approved_bot_id"`
	ApprovedBindingID *int64     `json:"approved_binding_id"`
	ApprovedBy        *int64     `json:"approved_by"`
	RejectedBy        *int64     `json:"rejected_by"`
	DecidedAt         *time.Time `json:"decided_at"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func toBotChatRequestResponse(r store.BotChatRequest) BotChatRequestResponse {
	var decidedAt *time.Time
	if r.DecidedAt.Valid {
		t := r.DecidedAt.Time
		decidedAt = &t
	}
	return BotChatRequestResponse{
		ID:                r.ID,
		OwnerType:         r.OwnerType,
		OwnerID:           r.OwnerID,
		ChannelID:         r.ChannelID,
		ExternalChatID:    r.ExternalChatID,
		ExternalThreadID:  r.ExternalThreadID,
		ChatName:          r.ChatName,
		ChatType:          r.ChatType,
		ActorExtID:        r.ActorExtID,
		SampleMessage:     r.SampleMessage,
		Status:            r.Status,
		ApprovedBotID:     nullableInt64(r.ApprovedBotID),
		ApprovedBindingID: nullableInt64(r.ApprovedBindingID),
		ApprovedBy:        nullableInt64(r.ApprovedBy),
		RejectedBy:        nullableInt64(r.RejectedBy),
		DecidedAt:         decidedAt,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}
}

// ListChatRequests handles GET /api/imbot/chat-requests. Optional ?status=
// filters pending/approved/rejected (default: all).
func (h *BotHandler) ListChatRequests(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	rows, err := h.svc.ListBotChatRequests(c.Request.Context(), owner, c.Query("status"))
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotChatRequestResponse, 0, len(rows))
	for _, r := range rows {
		resp = append(resp, toBotChatRequestResponse(r))
	}
	c.JSON(http.StatusOK, resp)
}

type approveChatRequestRequest struct {
	BotID            int64           `json:"bot_id" binding:"required"`
	Purpose          string          `json:"purpose"`
	TriggerMode      string          `json:"trigger_mode"`
	ReplyPolicy      string          `json:"reply_policy"`
	DefaultProjectID *int64          `json:"default_project_id"`
	Allowlist        json.RawMessage `json:"allowlist"`
	ExternalChatName string          `json:"external_chat_name"`
	ExternalChatType string          `json:"external_chat_type"`
	OwnerActorID     string          `json:"owner_actor_id"`
}

// ApproveChatRequest handles POST /api/imbot/chat-requests/:id/approve.
func (h *BotHandler) ApproveChatRequest(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	requestID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req approveChatRequestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	binding, err := h.svc.ApproveBotChatRequest(c.Request.Context(), owner, requestID, uid, service.ApproveBotChatRequestInput{
		BotID:            req.BotID,
		Purpose:          req.Purpose,
		TriggerMode:      req.TriggerMode,
		ReplyPolicy:      req.ReplyPolicy,
		DefaultProjectID: req.DefaultProjectID,
		Allowlist:        req.Allowlist,
		ExternalChatName: req.ExternalChatName,
		ExternalChatType: req.ExternalChatType,
		OwnerActorID:     req.OwnerActorID,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotChatBindingResponse(binding))
}

// RejectChatRequest handles POST /api/imbot/chat-requests/:id/reject.
func (h *BotHandler) RejectChatRequest(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	requestID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	row, err := h.svc.RejectBotChatRequest(c.Request.Context(), owner, requestID, uid)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotChatRequestResponse(row))
}

// --- Bot observe mode endpoints (task #26) ----------------------------------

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
