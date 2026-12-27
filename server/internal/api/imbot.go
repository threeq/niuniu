// IM Bot management REST endpoints (Epic #555). Bot-first convergence (task
// #28) retired the project-scoped configuration/routing surface, and task #44
// removed the last read-only project compatibility endpoints: every
// /api/projects/:id/imbot/* route now returns PROJECT_IM_API_DEPRECATED with
// migration guidance. Owner-level channels, chat requests, Bot bindings and
// Owner/Bot onboarding tokens live in bot_im.go / bot_binding.go. Credentials
// are write-only over the API and are never echoed back in a DTO.
package api

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// IMBotHandler binds the project-scoped IM channel + chat endpoints.
type IMBotHandler struct {
	svc   *service.IMBotService
	authz *service.Authz
	db    *sql.DB // for ParseOwnerFilter (org-by-slug resolution) on owner-level routes
}

// NewIMBotHandler wires service + authz into the handler.
func NewIMBotHandler(svc *service.IMBotService, authz *service.Authz, db *sql.DB) *IMBotHandler {
	return &IMBotHandler{svc: svc, authz: authz, db: db}
}

func imbotIDParam(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad " + name})
		return 0, false
	}
	return id, true
}

func (h *IMBotHandler) callerUserID(c *gin.Context) (int64, bool) {
	uid := c.GetInt64("auth_user_id")
	if uid <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
		return 0, false
	}
	return uid, true
}

// readAccess resolves project id + caller and enforces read access.
func (h *IMBotHandler) readAccess(c *gin.Context) (projectID, uid int64, ok bool) {
	projectID, ok = imbotIDParam(c, "id")
	if !ok {
		return
	}
	uid, ok = h.callerUserID(c)
	if !ok {
		return
	}
	if _, err := h.authz.CanAccessProject(c.Request.Context(), uid, projectID); err != nil {
		writeAuthzError(c, err)
		ok = false
	}
	return
}

// writeAccessWithOwner resolves project id + caller, enforces write access, and
// returns the OwnerRef so callers that need it (e.g. StartOnboarding) can use it.
func (h *IMBotHandler) writeAccessWithOwner(c *gin.Context) (projectID, uid int64, owner service.OwnerRef, ok bool) {
	projectID, ok = imbotIDParam(c, "id")
	if !ok {
		return
	}
	uid, ok = h.callerUserID(c)
	if !ok {
		return
	}
	owner, err := h.authz.CanAccessProject(c.Request.Context(), uid, projectID)
	if err != nil {
		writeAuthzError(c, err)
		ok = false
		return
	}
	if err := h.authz.EnsureOwnerWritable(c.Request.Context(), uid, owner); err != nil {
		writeAuthzError(c, err)
		ok = false
	}
	return
}

// writeAccess additionally enforces write access on the project owner.
func (h *IMBotHandler) writeAccess(c *gin.Context) (projectID, uid int64, ok bool) {
	projectID, uid, _, ok = h.writeAccessWithOwner(c)
	return
}

func (h *IMBotHandler) mapErr(c *gin.Context, err error) {
	if errors.Is(err, service.ErrIMBotNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if errors.Is(err, service.ErrInvalidChannelConfig) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, service.ErrDuplicateIMBotCredential) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, service.ErrForbidden) {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

// ownerReadScope resolves which owners' bots/chats the caller may see on the
// owner-level settings page.
//
// An explicit `?owner=` keeps the historical single-owner semantics (the org
// detail view scopes to exactly one owner). With no filter the page aggregates by
// role, because a bot lives under whichever owner the wizard's project belonged
// to — so scoping the page to `user:<uid>` alone rendered an empty list for every
// org-owned bot, which is the bug this fixes:
//
//	global admin (users.role='admin') → every owner (scopeAll=true)
//	org owner/admin                   → personal space + the orgs they administer
//	plain member                      → personal space only
//
// A plain member deliberately does NOT see their org's bots: the credential is an
// org-level secret and its chat routing spans projects, so read access follows
// org administration rather than mere membership.
func (h *IMBotHandler) ownerReadScope(c *gin.Context) (owners []service.OwnerRef, scopeAll bool, uid int64, ok bool) {
	uid, ok = h.callerUserID(c)
	if !ok {
		return nil, false, 0, false
	}
	isGlobalAdmin := h.authz != nil && h.authz.IsGlobalAdmin(c.Request.Context(), uid)
	// Explicit ?owner= narrows to a single owner. A global admin may narrow to any
	// owner: CanAccessOwner only knows org membership, so routing an admin through
	// ownerReadAccess would 403 them out of the very owners the unfiltered call
	// already returns. Everyone else is authorized exactly as before.
	if raw := strings.TrimSpace(c.Query("owner")); raw != "" {
		if isGlobalAdmin {
			f, err := ParseOwnerFilter(c, h.db)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return nil, false, 0, false
			}
			return []service.OwnerRef{{Type: f.Type, ID: f.ID}}, false, uid, true
		}
		owner, uid2, ok2 := h.ownerReadAccess(c)
		if !ok2 {
			return nil, false, 0, false
		}
		return []service.OwnerRef{owner}, false, uid2, true
	}
	if isGlobalAdmin {
		return nil, true, uid, true
	}
	owners = []service.OwnerRef{{Type: "user", ID: uid}}
	if h.db == nil {
		return owners, false, uid, true
	}
	orgs, err := store.Wrap(h.db).Queries().ListOrganizationsForUser(c.Request.Context(), uid)
	if err != nil {
		// Degrade to personal scope rather than failing the page: the caller can
		// still manage their own bots while the org lookup is broken.
		slog.Warn("imbot: list orgs for owner scope failed", "userID", uid, "error", err)
		return owners, false, uid, true
	}
	for _, o := range orgs {
		if o.Role == "owner" || o.Role == "admin" {
			owners = append(owners, service.OwnerRef{Type: "org", ID: o.ID})
		}
	}
	return owners, false, uid, true
}

// ownerWriteAccess resolves the owner from the `?owner=` query (default: the
// caller's personal user owner) and enforces the caller may write to it. It is
// the gate for the owner-level bot CRUD + pending-chat routes (design §9).
func (h *IMBotHandler) ownerWriteAccess(c *gin.Context) (owner service.OwnerRef, uid int64, ok bool) {
	owner, uid, ok = h.ownerReadAccess(c)
	if !ok {
		return
	}
	if err := h.authz.EnsureOwnerWritable(c.Request.Context(), uid, owner); err != nil {
		writeAuthzError(c, err)
		return service.OwnerRef{}, 0, false
	}
	return owner, uid, true
}

// ownerReadAccess resolves the owner (default personal) and enforces read
// access. Owner comes from `?owner=user:<id>|org:<slug|id>`; absent = personal.
func (h *IMBotHandler) ownerReadAccess(c *gin.Context) (owner service.OwnerRef, uid int64, ok bool) {
	uid, ok = h.callerUserID(c)
	if !ok {
		return
	}
	f, err := ParseOwnerFilter(c, h.db)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return service.OwnerRef{}, 0, false
	}
	if f.Type == "" {
		owner = service.OwnerRef{Type: "user", ID: uid}
	} else {
		owner = service.OwnerRef{Type: f.Type, ID: f.ID}
	}
	if err := h.authz.CanAccessOwner(c.Request.Context(), uid, owner); err != nil {
		writeAuthzError(c, err)
		return service.OwnerRef{}, 0, false
	}
	return owner, uid, true
}

// --- channels ---

type createChannelBody struct {
	ChannelType    string         `json:"channel_type" binding:"required"`
	Name           string         `json:"name" binding:"required"`
	ConnectionMode string         `json:"connection_mode"`
	WebhookSecret  string         `json:"webhook_secret"`
	Credential     map[string]any `json:"credential"`
	OwnerActorID   string         `json:"owner_actor_id"`
}

func (h *IMBotHandler) CreateChannel(c *gin.Context) {
	_, _, owner, ok := h.writeAccessWithOwner(c)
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
		OwnerActorID:   b.OwnerActorID,
	})
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, dto)
}

type updateChannelBody struct {
	Name           string         `json:"name"`
	ConnectionMode string         `json:"connection_mode"`
	WebhookSecret  string         `json:"webhook_secret"`
	Status         string         `json:"status"`
	Credential     map[string]any `json:"credential"`
	OwnerActorID   string         `json:"owner_actor_id"`
}

func (h *IMBotHandler) UpdateChannel(c *gin.Context) {
	_, _, owner, ok := h.writeAccessWithOwner(c)
	if !ok {
		return
	}
	cid, ok := imbotIDParam(c, "cid")
	if !ok {
		return
	}
	var b updateChannelBody
	if err := c.ShouldBindJSON(&b); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	dto, err := h.svc.UpdateChannel(c.Request.Context(), owner, cid, service.UpdateChannelInput{
		Name:           b.Name,
		ConnectionMode: b.ConnectionMode,
		WebhookSecret:  b.WebhookSecret,
		Status:         b.Status,
		Credential:     b.Credential,
		OwnerActorID:   b.OwnerActorID,
	})
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusOK, dto)
}

func (h *IMBotHandler) DeleteChannel(c *gin.Context) {
	_, _, owner, ok := h.writeAccessWithOwner(c)
	if !ok {
		return
	}
	cid, ok := imbotIDParam(c, "cid")
	if !ok {
		return
	}
	if err := h.svc.DeleteChannel(c.Request.Context(), owner, cid); err != nil {
		h.mapErr(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *IMBotHandler) TestChannel(c *gin.Context) {
	_, _, owner, ok := h.writeAccessWithOwner(c)
	if !ok {
		return
	}
	cid, ok := imbotIDParam(c, "cid")
	if !ok {
		return
	}
	if err := h.svc.TestChannel(c.Request.Context(), owner, cid); err != nil {
		if errors.Is(err, service.ErrIMBotNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type addChatBody struct {
	ChatExtID string `json:"chat_ext_id" binding:"required"`
	ChatName  string `json:"chat_name"`
}


// --- chats ---


type patchChatBody struct {
	BindMode      string `json:"bind_mode"`
	PinnedIssueID *int64 `json:"pinned_issue_id"`
	ActiveIssueID *int64 `json:"active_issue_id"`
	Status        string `json:"status"`
	// AgentMode switches the Agent-employee initiative level (issue #664):
	// "command" acts only when addressed, "observe" also records chatter and
	// periodically analyzes it. Omitted/empty preserves the current mode.
	AgentMode string `json:"agent_mode"`
	// IntakeMode switches this chat's intake mode (design §6.9):
	// "inherit" | "off" | "observe" | "auto". Omitted/empty preserves the
	// current mode.
	IntakeMode string `json:"intake_mode"`
}



// ─── Owner-level bot + pending-chat endpoints (shared-bot / multi-project) ────
// These mount under /api/imbot/bots... and /api/imbot/pending-chats and are
// authorized by owner (?owner=, default personal). A bot is owner-level and
// belongs to no project; chats are routed to a project at approval time.

// imbotBotResponse is a bot DTO plus its resolved owner, so the settings page can
// group bots by owner ("这个机器人属于谁") when the list spans several owners.
// Embedded rather than re-declared: every existing field keeps its JSON name.
type imbotBotResponse struct {
	service.IMBotChannelDTO
	Owner OwnerDTO `json:"owner"`
}

// botsWithOwner enriches each bot with its owner's display name via one batched
// lookup (two queries total, not per row). On a nil DB the owner still carries
// type+id, which is all the frontend needs to group — only the label is missing.
func (h *IMBotHandler) botsWithOwner(c *gin.Context, items []service.IMBotChannelDTO) []imbotBotResponse {
	refs := make([]ownerRef, len(items))
	for i, it := range items {
		refs[i] = ownerRef{it.OwnerType, it.OwnerID}
	}
	var lk *ownerLookup
	if h.db != nil {
		lk, _ = newOwnerLookup(c.Request.Context(), h.db, refs)
	}
	out := make([]imbotBotResponse, len(items))
	for i, it := range items {
		out[i] = imbotBotResponse{IMBotChannelDTO: it, Owner: lk.Build(it.OwnerType, it.OwnerID)}
	}
	return out
}

// ListBots handles GET /api/imbot/bots — the bots visible to the caller. Scope
// follows ownerReadScope (global admin: all; org admin: personal + administered
// orgs; member: personal), so an org-owned bot shows up for its administrators.
func (h *IMBotHandler) ListBots(c *gin.Context) {
	owners, scopeAll, _, ok := h.ownerReadScope(c)
	if !ok {
		return
	}
	var items []service.IMBotChannelDTO
	var err error
	if scopeAll {
		items, err = h.svc.ListAllBots(c.Request.Context())
	} else {
		items, err = h.svc.ListBotsByOwners(c.Request.Context(), owners)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": h.botsWithOwner(c, items)})
}

type createBotBody struct {
	ProjectID      int64          `json:"project_id"`
	ChannelType    string         `json:"channel_type" binding:"required"`
	Name           string         `json:"name" binding:"required"`
	ConnectionMode string         `json:"connection_mode"`
	WebhookSecret  string         `json:"webhook_secret"`
	Credential     map[string]any `json:"credential"`
	OwnerActorID   string         `json:"owner_actor_id"`
}

// CreateBot handles POST /api/imbot/bots. The bot is created owner-level under
// the resolved ?owner= (default personal); the caller must be able to write to
// that owner. project_id in the body is the project the caller ran the wizard in
// (used only to validate the caller/owner has that project); the bot itself is
// not bound to it.
func (h *IMBotHandler) CreateBot(c *gin.Context) {
	owner, uid, ok := h.ownerWriteAccess(c)
	if !ok {
		return
	}
	var b createBotBody
	if err := c.ShouldBindJSON(&b); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// project_id is optional: when supplied it must belong to the resolved owner
	// (owner-consistent); channels themselves are Owner-level and project-free.
	if b.ProjectID > 0 {
		projOwner, err := h.authz.CanAccessProject(c.Request.Context(), uid, b.ProjectID)
		if err != nil {
			writeAuthzError(c, err)
			return
		}
		if projOwner.Type != owner.Type || projOwner.ID != owner.ID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "project owner mismatch"})
			return
		}
	}
	dto, err := h.svc.CreateChannel(c.Request.Context(), owner, service.CreateChannelInput{
		ChannelType:    b.ChannelType,
		Name:           b.Name,
		ConnectionMode: b.ConnectionMode,
		WebhookSecret:  b.WebhookSecret,
		Credential:     b.Credential,
		OwnerActorID:   b.OwnerActorID,
	})
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, dto)
}

// botWriteAccess resolves a bot id (:cid), enforces the caller may write to the
// bot's owner, and returns that owner for the owner-keyed service calls. Hides
// existence as 404 on cross-owner access.
func (h *IMBotHandler) botWriteAccess(c *gin.Context) (owner service.OwnerRef, uid int64, ok bool) {
	cid, ok := imbotIDParam(c, "cid")
	if !ok {
		return service.OwnerRef{}, 0, false
	}
	uid, ok = h.callerUserID(c)
	if !ok {
		return service.OwnerRef{}, 0, false
	}
	owner, err := h.svc.BotOwner(c.Request.Context(), cid)
	if err != nil {
		h.mapErr(c, err)
		return service.OwnerRef{}, 0, false
	}
	if err := h.authz.EnsureOwnerWritable(c.Request.Context(), uid, owner); err != nil {
		writeAuthzError(c, err)
		return service.OwnerRef{}, 0, false
	}
	return owner, uid, true
}

// UpdateBot handles PUT /api/imbot/bots/:cid.
func (h *IMBotHandler) UpdateBot(c *gin.Context) {
	owner, _, ok := h.botWriteAccess(c)
	if !ok {
		return
	}
	cid, _ := imbotIDParam(c, "cid")
	var b updateChannelBody
	if err := c.ShouldBindJSON(&b); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	dto, err := h.svc.UpdateChannel(c.Request.Context(), owner, cid, service.UpdateChannelInput{
		Name:           b.Name,
		ConnectionMode: b.ConnectionMode,
		WebhookSecret:  b.WebhookSecret,
		Status:         b.Status,
		Credential:     b.Credential,
		OwnerActorID:   b.OwnerActorID,
	})
	if err != nil {
		h.mapErr(c, err)
		return
	}
	c.JSON(http.StatusOK, dto)
}

// DeleteBot handles DELETE /api/imbot/bots/:cid.
func (h *IMBotHandler) DeleteBot(c *gin.Context) {
	owner, _, ok := h.botWriteAccess(c)
	if !ok {
		return
	}
	cid, _ := imbotIDParam(c, "cid")
	if err := h.svc.DeleteChannel(c.Request.Context(), owner, cid); err != nil {
		h.mapErr(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// TestBot handles POST /api/imbot/bots/:cid/test.
func (h *IMBotHandler) TestBot(c *gin.Context) {
	owner, _, ok := h.botWriteAccess(c)
	if !ok {
		return
	}
	cid, _ := imbotIDParam(c, "cid")
	if err := h.svc.TestChannel(c.Request.Context(), owner, cid); err != nil {
		if errors.Is(err, service.ErrIMBotNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}




type approveChatBody struct {
	ProjectID int64 `json:"project_id" binding:"required"`
}




// ─── AI-onboarding endpoints (Epic #555 T3) ──────────────────────────────────

// GetOnboardingInfo handles GET /api/imbot/onboarding/:token/info.
// Public endpoint (token is the auth). Returns platform/channel_name/connection_mode
// so the credential form can render platform-correct fields. Read-only — does NOT
// consume the token. Returns 410 for invalid/expired/used tokens.
func (h *IMBotHandler) GetOnboardingInfo(c *gin.Context) {
	token := c.Param("token")
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing token"})
		return
	}

	platform, channelName, connectionMode, err := h.svc.GetOnboardingTokenInfo(c.Request.Context(), token)
	if err != nil {
		if errors.Is(err, service.ErrOnboardingTokenInvalid) {
			c.JSON(http.StatusGone, gin.H{"error": "invalid or expired token"})
			return
		}
		slog.ErrorContext(c.Request.Context(), "imbot: GetOnboardingTokenInfo unexpected error", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"platform":        platform,
		"channel_name":    channelName,
		"connection_mode": connectionMode,
	})
}

// SubmitOnboardingCredential handles POST /api/imbot/onboarding/:token/credential.
// This endpoint is token-authenticated (the one-time token IS the authorization)
// and is mounted OUTSIDE the authenticated api group. The credential map is bound
// from the JSON body; no submitted value is ever echoed in the response.
func (h *IMBotHandler) SubmitOnboardingCredential(c *gin.Context) {
	token := c.Param("token")
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing token"})
		return
	}

	var credential map[string]any
	if err := c.ShouldBindJSON(&credential); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}

	channelID, err := h.svc.SubmitOnboardingCredential(c.Request.Context(), token, credential)
	if err != nil {
		if errors.Is(err, service.ErrOnboardingTokenInvalid) {
			c.JSON(http.StatusGone, gin.H{"error": "invalid or expired token"})
			return
		}
		if errors.Is(err, service.ErrInvalidChannelConfig) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		slog.ErrorContext(c.Request.Context(), "imbot: SubmitOnboardingCredential unexpected error", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}

	// Never echo any submitted value — only return the new channel id.
	c.JSON(http.StatusOK, gin.H{"ok": true, "channel_id": channelID})
}


// WechatLoginStart handles POST /api/imbot/onboarding/:token/wechat/login/start.
// Token-authenticated (mounted outside the auth group). It kicks off the WeChat
// QR-scan handshake and returns the URL to render as a scannable QR image.
func (h *IMBotHandler) WechatLoginStart(c *gin.Context) {
	token := c.Param("token")
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing token"})
		return
	}
	img, err := h.svc.StartWechatLogin(c.Request.Context(), token)
	if err != nil {
		h.writeWechatLoginError(c, err, "StartWechatLogin")
		return
	}
	c.JSON(http.StatusOK, gin.H{"qrcode_img_content": img})
}

// WechatLoginPoll handles POST /api/imbot/onboarding/:token/wechat/login/poll.
// Body is optional {verify_code}. Returns {status, channel_id?}; on
// status=="confirmed" the WeChat channel has been created.
func (h *IMBotHandler) WechatLoginPoll(c *gin.Context) {
	token := c.Param("token")
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing token"})
		return
	}
	var body struct {
		VerifyCode string `json:"verify_code"`
	}
	_ = c.ShouldBindJSON(&body) // body is optional; an empty body is fine

	res, err := h.svc.PollWechatLogin(c.Request.Context(), token, body.VerifyCode)
	if err != nil {
		h.writeWechatLoginError(c, err, "PollWechatLogin")
		return
	}
	resp := gin.H{"status": res.Status}
	if res.ChannelID != 0 {
		resp["channel_id"] = res.ChannelID
	}
	c.JSON(http.StatusOK, resp)
}

// writeWechatLoginError maps login-flow errors: an invalid/expired onboarding
// token is 410, a non-wechat/invalid config is 400, and an upstream iLink
// failure is 502 (generic message; details are logged, never echoed).
func (h *IMBotHandler) writeWechatLoginError(c *gin.Context, err error, op string) {
	switch {
	case errors.Is(err, service.ErrOnboardingTokenInvalid):
		c.JSON(http.StatusGone, gin.H{"error": "invalid or expired token"})
	case errors.Is(err, service.ErrInvalidChannelConfig):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	default:
		slog.ErrorContext(c.Request.Context(), "imbot: "+op+" failed", "err", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "wechat login failed, please retry"})
	}
}

// ─── MCP handler methods (Epic #555 T4) ──────────────────────────────────────
// All five methods follow the same pattern: resolve uid from MCPTokenAuth context,
// resolve pid from the URL param, enforce CanAccessProject, then call the service.

// mcpReadAccess resolves the project ID from the URL :id param, validates the
// caller's identity from auth_user_id (set by MCPTokenAuth), and calls
// CanAccessProject. Used by the /mcp/projects/:id/imbot/* handlers. The :id
// param name is shared with other /mcp/projects/:id/* routes in the same gin group.
func (h *IMBotHandler) mcpReadAccess(c *gin.Context) (projectID, uid int64, ok bool) {
	projectID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || projectID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad project id"})
		return 0, 0, false
	}
	uid = c.GetInt64("auth_user_id")
	if uid <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
		return 0, 0, false
	}
	if _, err := h.authz.CanAccessProject(c.Request.Context(), uid, projectID); err != nil {
		writeAuthzError(c, err)
		return 0, 0, false
	}
	return projectID, uid, true
}






// Webhook is the optional public inbound entry (design §5.2), mounted WITHOUT
// auth (external platforms call it). It answers the URL-verification challenge,
// then feeds the normalized event through the same HandleInbound pipeline as the
// stream long connection. The pairing-approval gate is the security boundary
// (an unknown chat only ever creates a pending record).
func (h *IMBotHandler) Webhook(c *gin.Context) {
	channelID, ok := imbotIDParam(c, "channelId")
	if !ok {
		return
	}
	echo, isChallenge, err := h.svc.HandleWebhook(c.Request.Context(), channelID, c.Request)
	if err != nil {
		if errors.Is(err, service.ErrIMBotNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "channel not found"})
			return
		}
		if errors.Is(err, service.ErrWebhookUnauthorized) {
			// Failed platform signature verification: reject a forged webhook.
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		// A malformed / non-actionable body is acknowledged (200) so the platform
		// stops retrying; details are logged in the service layer.
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	if isChallenge {
		c.Data(http.StatusOK, "application/json; charset=utf-8", echo)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
