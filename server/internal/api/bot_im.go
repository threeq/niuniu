package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// --- Owner/Bot-scoped onboarding tokens -------------------------------------

type OnboardingTokenResponse struct {
	ID             int64      `json:"id"`
	Token          string     `json:"token,omitempty"`
	URL            string     `json:"url,omitempty"`
	Scope          string     `json:"scope"`
	OwnerType      string     `json:"owner_type"`
	OwnerID        int64      `json:"owner_id"`
	BotID          *int64     `json:"bot_id"`
	Platform       string     `json:"platform"`
	ChannelName    string     `json:"channel_name"`
	ConnectionMode string     `json:"connection_mode"`
	ExpiresAt      time.Time  `json:"expires_at"`
	UsedAt         *time.Time `json:"used_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

func toOnboardingTokenResponse(row store.ImBotOnboardingToken) OnboardingTokenResponse {
	var usedAt *time.Time
	if row.UsedAt.Valid {
		t := row.UsedAt.Time
		usedAt = &t
	}
	return OnboardingTokenResponse{
		ID:             row.ID,
		Scope:          row.Scope,
		OwnerType:      row.OwnerType,
		OwnerID:        row.OwnerID,
		BotID:          nullableInt64(row.BotID),
		Platform:       row.Platform,
		ChannelName:    row.ChannelName,
		ConnectionMode: row.ConnectionMode,
		ExpiresAt:      row.ExpiresAt,
		UsedAt:         usedAt,
		CreatedAt:      row.CreatedAt,
	}
}

type createOnboardingTokenRequest struct {
	BotID          int64  `json:"bot_id"`
	Platform       string `json:"platform" binding:"required"`
	ChannelName    string `json:"channel_name"`
	ConnectionMode string `json:"connection_mode"`
}

func (h *BotHandler) CreateOnboardingToken(c *gin.Context) {
	h.createOnboardingToken(c, nil)
}

func (h *BotHandler) CreateBotOnboardingToken(c *gin.Context) {
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	h.createOnboardingToken(c, &botID)
}

func (h *BotHandler) createOnboardingToken(c *gin.Context, pathBotID *int64) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	var req createOnboardingTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	botID := pathBotID
	if botID == nil && req.BotID > 0 {
		id := req.BotID
		botID = &id
	}
	var raw string
	var row store.ImBotOnboardingToken
	var err error
	if botID != nil {
		raw, row, err = h.svc.IssueBotOnboardingToken(c.Request.Context(), owner, *botID, uid,
			req.Platform, req.ChannelName, req.ConnectionMode)
	} else {
		raw, row, err = h.svc.IssueOwnerOnboardingToken(c.Request.Context(), owner, uid,
			req.Platform, req.ChannelName, req.ConnectionMode)
	}
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := toOnboardingTokenResponse(row)
	resp.Token = raw
	resp.URL = "/imbot/onboarding/" + raw
	c.JSON(http.StatusCreated, resp)
}

func (h *BotHandler) ListOnboardingTokens(c *gin.Context) {
	h.listOnboardingTokens(c, nil)
}

func (h *BotHandler) ListBotOnboardingTokens(c *gin.Context) {
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	h.listOnboardingTokens(c, &botID)
}

func (h *BotHandler) listOnboardingTokens(c *gin.Context, pathBotID *int64) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID := pathBotID
	if botID == nil {
		if raw := strings.TrimSpace(c.Query("bot_id")); raw != "" {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id <= 0 {
				BadRequest(c, "invalid bot_id")
				return
			}
			botID = &id
		}
	}
	rows, err := h.svc.ListOnboardingTokens(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]OnboardingTokenResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, toOnboardingTokenResponse(row))
	}
	c.JSON(http.StatusOK, gin.H{"items": resp})
}

func (h *BotHandler) RevokeOnboardingToken(c *gin.Context) {
	h.revokeOnboardingToken(c, nil)
}

func (h *BotHandler) RevokeBotOnboardingToken(c *gin.Context) {
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	h.revokeOnboardingToken(c, &botID)
}

func (h *BotHandler) revokeOnboardingToken(c *gin.Context, pathBotID *int64) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	tokenID, err := strconv.ParseInt(c.Param("tokenId"), 10, 64)
	if err != nil || tokenID <= 0 {
		BadRequest(c, "invalid tokenId")
		return
	}
	if err := h.svc.RevokeOnboardingToken(c.Request.Context(), owner, pathBotID, tokenID); err != nil {
		writeBotError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// --- Owner-level IM channel connections -------------------------------------

// ListOwnerChannels handles GET /api/imbot/channels (owner-scoped connection
// list). Reuses the /api/imbot/bots response shape.
func (h *IMBotHandler) ListOwnerChannels(c *gin.Context) {
	h.ListBots(c)
}

// CreateOwnerChannel handles POST /api/imbot/channels. Unlike the legacy
// /api/imbot/bots creation route it needs no project_id: channels are
// Owner-level connections and an Owner may have several of the same type.
func (h *IMBotHandler) CreateOwnerChannel(c *gin.Context) {
	owner, _, ok := h.ownerWriteAccess(c)
	if !ok {
		return
	}
	var b createChannelBody
	if err := c.ShouldBindJSON(&b); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	dto, err := h.svc.CreateChannel(c.Request.Context(), owner, service.CreateChannelInput{
		ChannelType:    b.ChannelType,
		Name:           b.Name,
		ConnectionMode: b.ConnectionMode,
		WebhookSecret:  b.WebhookSecret,
		Credential:     b.Credential,
	})
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, dto)
}

func (h *IMBotHandler) EnableChannel(c *gin.Context) {
	h.setChannelEnabled(c, true)
}

func (h *IMBotHandler) DisableChannel(c *gin.Context) {
	h.setChannelEnabled(c, false)
}

func (h *IMBotHandler) setChannelEnabled(c *gin.Context, enabled bool) {
	owner, _, ok := h.botWriteAccess(c)
	if !ok {
		return
	}
	cid, ok := imbotIDParam(c, "cid")
	if !ok {
		return
	}
	dto, err := h.svc.SetChannelEnabled(c.Request.Context(), owner, cid, enabled)
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusOK, dto)
}
