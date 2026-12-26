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
	ID               int64      `json:"id"`
	BotID            int64      `json:"bot_id"`
	ChannelID        int64      `json:"channel_id"`
	ExternalChatID   string     `json:"external_chat_id"`
	ExternalThreadID string     `json:"external_thread_id"`
	Purpose          string     `json:"purpose"`
	DefaultProjectID *int64     `json:"default_project_id"`
	Allowlist        []string   `json:"allowlist"`
	Enabled          bool       `json:"enabled"`
	Status           string     `json:"status"`
	TriggerMode      string     `json:"trigger_mode"`
	ReplyPolicy      string     `json:"reply_policy"`
	ExternalChatName string     `json:"external_chat_name"`
	ExternalChatType string     `json:"external_chat_type"`
	LastMessageAt    *time.Time `json:"last_message_at"`
	PairedBy         *int64     `json:"paired_by"`
	PairedAt         *time.Time `json:"paired_at"`
	OwnerActorID     string     `json:"owner_actor_id"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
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
