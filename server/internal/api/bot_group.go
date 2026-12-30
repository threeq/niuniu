package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type BotGroupHandler struct {
	svc   *service.BotGroupService
	Authz *service.Authz
	DB    *sql.DB
}

func NewBotGroupHandler(svc *service.BotGroupService, authz *service.Authz) *BotGroupHandler {
	return &BotGroupHandler{svc: svc, Authz: authz}
}

type BotGroupResponse struct {
	ID          int64           `json:"id"`
	OwnerType   string          `json:"owner_type"`
	OwnerID     int64           `json:"owner_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	Settings    json.RawMessage `json:"settings"`
	CreatedBy   *int64          `json:"created_by"`
	MemberCount int64           `json:"member_count"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type BotGroupMemberResponse struct {
	ID        int64     `json:"id"`
	GroupID   int64     `json:"group_id"`
	BotID     int64     `json:"bot_id"`
	BotName   string    `json:"bot_name"`
	BotAvatar string    `json:"bot_avatar"`
	BotStatus string    `json:"bot_status"`
	OwnerType string    `json:"owner_type"`
	OwnerID   int64     `json:"owner_id"`
	Role      string    `json:"role"`
	Enabled   bool      `json:"enabled"`
	JoinedAt  time.Time `json:"joined_at"`
	CreatedAt time.Time `json:"created_at"`
}

type BotGroupMessageResponse struct {
	ID              int64           `json:"id"`
	GroupID         int64           `json:"group_id"`
	SenderType      string          `json:"sender_type"`
	SenderBotID     *int64          `json:"sender_bot_id"`
	SenderBotName   string          `json:"sender_bot_name"`
	SenderUserID    *int64          `json:"sender_user_id"`
	ToBotID         *int64          `json:"to_bot_id"`
	ToBotName       string          `json:"to_bot_name"`
	Kind            string          `json:"kind"`
	ParentMessageID *int64          `json:"parent_message_id"`
	Content         string          `json:"content"`
	Metadata        json.RawMessage `json:"metadata"`
	CreatedAt       time.Time       `json:"created_at"`
}

func toBotGroupResponse(g store.BotGroup, memberCount int64) BotGroupResponse {
	return BotGroupResponse{
		ID:          g.ID,
		OwnerType:   g.OwnerType,
		OwnerID:     g.OwnerID,
		Name:        g.Name,
		Description: g.Description,
		Status:      g.Status,
		Settings:    rawJSONOrEmpty(g.Settings),
		CreatedBy:   nullableInt64(g.CreatedBy),
		MemberCount: memberCount,
		CreatedAt:   g.CreatedAt,
		UpdatedAt:   g.UpdatedAt,
	}
}

func toBotGroupMemberResponse(m store.ListBotGroupMembersRow) BotGroupMemberResponse {
	return BotGroupMemberResponse{
		ID:        m.ID,
		GroupID:   m.GroupID,
		BotID:     m.BotID,
		BotName:   m.BotName,
		BotAvatar: m.BotAvatar,
		BotStatus: m.BotStatus,
		OwnerType: m.BotOwnerType,
		OwnerID:   m.BotOwnerID,
		Role:      m.Role,
		Enabled:   m.Enabled == 1,
		JoinedAt:  m.JoinedAt,
		CreatedAt: m.CreatedAt,
	}
}

func toBotGroupMessageResponse(m store.ListBotGroupMessagesRow) BotGroupMessageResponse {
	return BotGroupMessageResponse{
		ID:              m.ID,
		GroupID:         m.GroupID,
		SenderType:      m.SenderType,
		SenderBotID:     nullableInt64(m.SenderBotID),
		SenderBotName:   m.SenderBotName,
		SenderUserID:    nullableInt64(m.SenderUserID),
		ToBotID:         nullableInt64(m.ToBotID),
		ToBotName:       m.TargetBotName,
		Kind:            m.Kind,
		ParentMessageID: nullableInt64(m.ParentMessageID),
		Content:         m.Content,
		Metadata:        rawJSONOrEmpty(m.Metadata),
		CreatedAt:       m.CreatedAt,
	}
}

func lookupBotGroupOwner(ctx *gin.Context, db *sql.DB, groupID int64) (service.OwnerRef, bool) {
	if db == nil || groupID <= 0 {
		return service.OwnerRef{}, false
	}
	g, err := store.Wrap(db).Queries().GetBotGroup(ctx.Request.Context(), groupID)
	if err != nil || g.OwnerType == "" {
		return service.OwnerRef{}, false
	}
	return service.OwnerRef{Type: g.OwnerType, ID: g.OwnerID}, true
}

func (h *BotGroupHandler) resolveOwner(c *gin.Context, forWrite bool) (service.OwnerRef, int64, bool) {
	uid := c.GetInt64("auth_user_id")
	owner := service.OwnerRef{Type: "user", ID: uid}
	autoResolved := false
	if raw := strings.TrimSpace(c.Query("owner")); raw != "" {
		f, err := ParseOwnerFilter(c, h.DB)
		if err != nil {
			BadRequest(c, err.Error())
			return service.OwnerRef{}, 0, false
		}
		owner = service.OwnerRef{Type: f.Type, ID: f.ID}
	} else if uid > 0 {
		if id, err := strconv.ParseInt(c.Param("id"), 10, 64); err == nil && id > 0 {
			if groupOwner, ok := lookupBotGroupOwner(c, h.DB, id); ok {
				owner = groupOwner
				autoResolved = true
			}
		}
	}
	if uid > 0 && h.Authz != nil {
		var err error
		if forWrite {
			err = h.Authz.EnsureOwnerWritable(c.Request.Context(), uid, owner)
		} else {
			err = h.Authz.CanAccessOwner(c.Request.Context(), uid, owner)
		}
		if err != nil {
			if autoResolved && errors.Is(err, service.ErrForbidden) {
				RespondError(c, http.StatusNotFound, "BOT_GROUP_NOT_FOUND", "bot group not found")
				return service.OwnerRef{}, 0, false
			}
			writeAuthzError(c, err)
			return service.OwnerRef{}, 0, false
		}
	}
	return owner, uid, true
}

func (h *BotGroupHandler) resolveCreateOwner(c *gin.Context, spec *botOwnerSpec) (service.OwnerRef, int64, bool) {
	if spec != nil && spec.Type != "" && !(spec.Type == "user" && spec.ID == 0) {
		uid := c.GetInt64("auth_user_id")
		owner := service.OwnerRef{Type: spec.Type, ID: spec.ID}
		if uid > 0 && h.Authz != nil {
			if err := h.Authz.EnsureOwnerWritable(c.Request.Context(), uid, owner); err != nil {
				writeAuthzError(c, err)
				return service.OwnerRef{}, 0, false
			}
		}
		return owner, uid, true
	}
	return h.resolveOwner(c, true)
}

func writeBotGroupError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrBotGroupNotFound):
		RespondError(c, http.StatusNotFound, "BOT_GROUP_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotGroupMemberNotFound):
		RespondError(c, http.StatusNotFound, "BOT_GROUP_MEMBER_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotGroupMessageNotFound):
		RespondError(c, http.StatusNotFound, "BOT_GROUP_MESSAGE_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotGroupBotNotFound):
		RespondError(c, http.StatusNotFound, "BOT_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotGroupNameConflict), errors.Is(err, service.ErrBotGroupMemberExists):
		RespondError(c, http.StatusConflict, "BOT_GROUP_CONFLICT", err.Error())
	case errors.Is(err, service.ErrBotGroupMemberLimit):
		RespondError(c, http.StatusConflict, "BOT_GROUP_MEMBER_LIMIT", err.Error())
	case errors.Is(err, service.ErrBotGroupOwnerMismatch):
		RespondError(c, http.StatusForbidden, "BOT_GROUP_OWNER_MISMATCH", err.Error())
	case errors.Is(err, service.ErrBotGroupSenderNotMember),
		errors.Is(err, service.ErrBotGroupTargetNotMember):
		RespondError(c, http.StatusForbidden, "BOT_GROUP_MEMBER_REQUIRED", err.Error())
	case errors.Is(err, service.ErrBotGroupNotBotWorkspace):
		RespondError(c, http.StatusForbidden, "BOT_GROUP_BOT_WORKSPACE_REQUIRED", err.Error())
	case errors.Is(err, service.ErrBotGroupHopLimit),
		errors.Is(err, service.ErrBotGroupRateLimited),
		errors.Is(err, service.ErrBotGroupRoundLimit),
		errors.Is(err, service.ErrBotGroupTargetCooldown):
		RespondError(c, http.StatusTooManyRequests, "BOT_GROUP_RATE_LIMITED", err.Error())
	case errors.Is(err, service.ErrForbidden):
		RespondError(c, http.StatusForbidden, "FORBIDDEN", err.Error())
	case errors.Is(err, service.ErrBotInvalidOwner):
		RespondError(c, http.StatusBadRequest, "INVALID_OWNER", err.Error())
	case errors.Is(err, service.ErrBotGroupSensitiveSettings),
		errors.Is(err, service.ErrBotGroupSensitiveMetadata):
		RespondError(c, http.StatusBadRequest, "BOT_GROUP_SENSITIVE", err.Error())
	case errors.Is(err, service.ErrBotGroupBotArchived):
		RespondError(c, http.StatusBadRequest, "BOT_GROUP_BOT_ARCHIVED", err.Error())
	case errors.Is(err, service.ErrBotGroupBotPaused):
		RespondError(c, http.StatusConflict, "BOT_GROUP_BOT_PAUSED", err.Error())
	case errors.Is(err, service.ErrBotGroupDeliveryRetryLimit):
		RespondError(c, http.StatusTooManyRequests, "BOT_GROUP_RETRY_LIMIT", err.Error())
	case errors.Is(err, service.ErrBotGroupNothingToRetry):
		RespondError(c, http.StatusConflict, "BOT_GROUP_NOTHING_TO_RETRY", err.Error())
	case errors.Is(err, service.ErrBotGroupNameRequired),
		errors.Is(err, service.ErrBotGroupNameInvalid),
		errors.Is(err, service.ErrBotGroupDescriptionInvalid),
		errors.Is(err, service.ErrBotGroupInvalidStatus),
		errors.Is(err, service.ErrBotGroupInvalidSettings),
		errors.Is(err, service.ErrBotGroupInvalidRole),
		errors.Is(err, service.ErrBotGroupMessageEmpty),
		errors.Is(err, service.ErrBotGroupMessageTooLong),
		errors.Is(err, service.ErrBotGroupMessageInvalidSender),
		errors.Is(err, service.ErrBotGroupMessageInvalidKind),
		errors.Is(err, service.ErrBotGroupMessageInvalidTarget),
		errors.Is(err, service.ErrBotGroupMessageSelfTarget),
		errors.Is(err, service.ErrBotGroupInvalidThread),
		errors.Is(err, service.ErrBotGroupInvalidReplyTo),
		errors.Is(err, service.ErrBotGroupInvalidMetadata),
		errors.Is(err, service.ErrBotGroupInvalidIdempotency):
		RespondError(c, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	default:
		InternalError(c, err)
	}
}

func (h *BotGroupHandler) groupMemberCount(c *gin.Context, g store.BotGroup) int64 {
	n, err := h.svc.CountBotGroupMembers(c.Request.Context(), service.OwnerRef{Type: g.OwnerType, ID: g.OwnerID}, g.ID)
	if err != nil {
		return 0
	}
	return n
}

// ListForBot handles GET /api/bots/:id/groups: the owner-scoped discussion
// groups the Bot belongs to, shaped like GET /api/bot-groups.
func (h *BotHandler) ListForBot(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	if h.Groups == nil {
		InternalError(c, errors.New("bot group service not configured"))
		return
	}
	rows, err := h.Groups.ListBotGroupsForBot(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	resp := make([]BotGroupResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, toBotGroupResponse(row.Group, row.MemberCount))
	}
	c.JSON(http.StatusOK, resp)
}

func (h *BotGroupHandler) List(c *gin.Context) {
	var groups []store.BotGroup
	var err error
	filter := service.BotGroupListFilter{Status: c.Query("status")}
	if strings.EqualFold(strings.TrimSpace(c.Query("scope")), "all") && strings.TrimSpace(c.Query("owner")) == "" {
		groups, err = h.svc.ListAccessibleBotGroups(c.Request.Context(), c.GetInt64("auth_user_id"), filter)
	} else {
		owner, _, ok := h.resolveOwner(c, false)
		if !ok {
			return
		}
		groups, err = h.svc.ListBotGroups(c.Request.Context(), owner, filter)
	}
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	resp := make([]BotGroupResponse, 0, len(groups))
	for _, g := range groups {
		resp = append(resp, toBotGroupResponse(g, h.groupMemberCount(c, g)))
	}
	c.JSON(http.StatusOK, resp)
}

type createBotGroupRequest struct {
	Owner       *botOwnerSpec   `json:"owner"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	Settings    json.RawMessage `json:"settings"`
}

func (h *BotGroupHandler) Create(c *gin.Context) {
	var req createBotGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	owner, uid, ok := h.resolveCreateOwner(c, req.Owner)
	if !ok {
		return
	}
	var createdBy *int64
	if uid > 0 {
		createdBy = &uid
	}
	group, err := h.svc.CreateBotGroup(c.Request.Context(), service.CreateBotGroupInput{
		Owner:       owner,
		Name:        req.Name,
		Description: req.Description,
		Status:      req.Status,
		Settings:    string(req.Settings),
		CreatedBy:   createdBy,
	})
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotGroupResponse(group, 0))
}

func (h *BotGroupHandler) Get(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	group, err := h.svc.GetBotGroup(c.Request.Context(), owner, id)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotGroupResponse(group, h.groupMemberCount(c, group)))
}

type updateBotGroupRequest struct {
	Name        *string         `json:"name"`
	Description *string         `json:"description"`
	Status      *string         `json:"status"`
	Settings    json.RawMessage `json:"settings"`
}

func (h *BotGroupHandler) Update(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req updateBotGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	in := service.UpdateBotGroupInput{
		Name:        req.Name,
		Description: req.Description,
		Status:      req.Status,
	}
	if len(req.Settings) > 0 {
		s := string(req.Settings)
		in.Settings = &s
	}
	if uid > 0 {
		in.ActorUserID = &uid
	}
	group, err := h.svc.UpdateBotGroup(c.Request.Context(), owner, id, in)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotGroupResponse(group, h.groupMemberCount(c, group)))
}

func (h *BotGroupHandler) Delete(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var actor *int64
	if uid > 0 {
		actor = &uid
	}
	if err := h.svc.DeleteBotGroup(c.Request.Context(), owner, id, actor); err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BotGroupHandler) ListMembers(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	members, err := h.svc.ListBotGroupMembers(c.Request.Context(), owner, id)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	resp := make([]BotGroupMemberResponse, 0, len(members))
	for _, m := range members {
		resp = append(resp, toBotGroupMemberResponse(m))
	}
	c.JSON(http.StatusOK, resp)
}

type addBotGroupMemberRequest struct {
	BotID int64  `json:"bot_id" binding:"required"`
	Role  string `json:"role"`
}

func (h *BotGroupHandler) AddMember(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req addBotGroupMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	var actor *int64
	if uid > 0 {
		actor = &uid
	}
	member, err := h.svc.AddBotGroupMember(c.Request.Context(), owner, id, service.AddBotGroupMemberInput{
		BotID:       req.BotID,
		Role:        req.Role,
		ActorUserID: actor,
	})
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	// Return the enriched member row so the UI gets bot name/status immediately.
	if members, lerr := h.svc.ListBotGroupMembers(c.Request.Context(), owner, id); lerr == nil {
		for _, m := range members {
			if m.ID == member.ID {
				c.JSON(http.StatusCreated, toBotGroupMemberResponse(m))
				return
			}
		}
	}
	c.JSON(http.StatusCreated, BotGroupMemberResponse{
		ID:        member.ID,
		GroupID:   member.GroupID,
		BotID:     member.BotID,
		Role:      member.Role,
		Enabled:   member.Enabled == 1,
		JoinedAt:  member.JoinedAt,
		CreatedAt: member.CreatedAt,
	})
}

func (h *BotGroupHandler) RemoveMember(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "botId")
	if !ok {
		return
	}
	var actor *int64
	if uid > 0 {
		actor = &uid
	}
	if err := h.svc.RemoveBotGroupMember(c.Request.Context(), owner, id, botID, actor); err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type postBotGroupMessageRequest struct {
	Content  string  `json:"content"`
	ToBotID  *int64  `json:"to_bot_id"`
	Mentions []int64 `json:"mentions"`
}

type BotGroupPostMessageResponse struct {
	BotGroupMessageResponse
	Broadcast  bool                              `json:"broadcast"`
	ToBotIDs   []int64                           `json:"to_bot_ids"`
	Deliveries []service.BotGroupMessageDelivery `json:"deliveries"`
}

// PostMessage lets the authenticated owner post into a group as sender_type=user.
// Sender fields are never read from the request body, so a client cannot
// impersonate a bot or system sender. Explicit targets wake member Bots;
// untargeted messages persist history only.
func (h *BotGroupHandler) PostMessage(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req postBotGroupMessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := h.svc.SendOwnerBotGroupMessage(c.Request.Context(), owner, uid, service.BotGroupOwnerSendInput{
		GroupID:  id,
		Content:  req.Content,
		ToBotID:  req.ToBotID,
		Mentions: req.Mentions,
	})
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	resp := BotGroupPostMessageResponse{
		BotGroupMessageResponse: BotGroupMessageResponse{
			ID:              res.Message.ID,
			GroupID:         res.Message.GroupID,
			SenderType:      res.Message.SenderType,
			SenderBotID:     nullableInt64(res.Message.SenderBotID),
			SenderUserID:    nullableInt64(res.Message.SenderUserID),
			ToBotID:         nullableInt64(res.Message.ToBotID),
			Kind:            res.Message.Kind,
			ParentMessageID: nullableInt64(res.Message.ParentMessageID),
			Content:         res.Message.Content,
			Metadata:        rawJSONOrEmpty(res.Message.Metadata),
			CreatedAt:       res.Message.CreatedAt,
		},
		Broadcast:  res.Broadcast,
		ToBotIDs:   res.ToBotIDs,
		Deliveries: res.Deliveries,
	}
	if resp.ToBotIDs == nil {
		resp.ToBotIDs = []int64{}
	}
	if resp.Deliveries == nil {
		resp.Deliveries = []service.BotGroupMessageDelivery{}
	}
	if resp.ToBotID != nil {
		if members, merr := h.svc.ListBotGroupMembers(c.Request.Context(), owner, id); merr == nil {
			for _, m := range members {
				if m.BotID == *resp.ToBotID {
					resp.ToBotName = m.BotName
					break
				}
			}
		}
	}
	c.JSON(http.StatusCreated, resp)
}

func (h *BotGroupHandler) ListMessages(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	filter := service.BotGroupMessageListFilter{}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = v
	}
	if raw := strings.TrimSpace(c.Query("before_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			BadRequest(c, "invalid before_id")
			return
		}
		filter.BeforeID = v
	}
	messages, err := h.svc.ListBotGroupMessages(c.Request.Context(), owner, id, filter)
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	resp := make([]BotGroupMessageResponse, 0, len(messages))
	for _, m := range messages {
		resp = append(resp, toBotGroupMessageResponse(m))
	}
	c.JSON(http.StatusOK, resp)
}

type retryBotGroupDeliveryRequest struct {
	TargetBotID *int64 `json:"target_bot_id"`
}

// RetryDelivery re-delivers a persisted group message to its failed/skipped
// targets. An optional target_bot_id narrows the retry to one target; already
// delivered targets are never re-delivered.
func (h *BotGroupHandler) RetryDelivery(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	messageID, ok := parseBotIDParam(c, "messageId")
	if !ok {
		return
	}
	var req retryBotGroupDeliveryRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(c, err.Error())
		return
	}
	res, err := h.svc.RetryBotGroupDelivery(c.Request.Context(), service.BotGroupRetryDeliveryInput{
		Owner:       owner,
		GroupID:     id,
		MessageID:   messageID,
		TargetBotID: req.TargetBotID,
		ActorUserID: uid,
	})
	if err != nil {
		writeBotGroupError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}
