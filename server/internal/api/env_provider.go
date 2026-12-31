package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type EnvProviderHandler struct {
	svc        *service.EnvProviderService
	presetSvc  *service.EnvPresetService
	accountSvc *service.EnvAccountService
	Authz      *service.Authz
	DB         *sql.DB // used for batch owner-name lookup on list endpoints
}

func NewEnvProviderHandler(svc *service.EnvProviderService, presetSvc *service.EnvPresetService, accountSvc *service.EnvAccountService) *EnvProviderHandler {
	return &EnvProviderHandler{svc: svc, presetSvc: presetSvc, accountSvc: accountSvc}
}

type CreateEnvProviderRequest struct {
	Name          string            `json:"name" binding:"required"`
	Platform      string            `json:"platform"`
	Description   string            `json:"description"`
	BaseUrls      map[string]string `json:"base_urls"`
	ApiKey        string            `json:"api_key"`
	Model         string            `json:"model"`
	HaikuModel    string            `json:"haiku_model"`
	SonnetModel   string            `json:"sonnet_model"`
	OpusModel     string            `json:"opus_model"`
	SubagentModel string            `json:"subagent_model"`
	CodexModel    string            `json:"codex_model"`
	ExtraEnv      map[string]string `json:"extra_env"`
	ContextWindow int64             `json:"context_window"`
	// GroupName groups interchangeable providers: when one member is
	// rate-limited, resolution falls back to another member of the same group.
	GroupName string `json:"group_name"`
	// GroupPosition is the manual order within the group (smaller = preferred
	// fallback first). 0 = unset (falls back to id order).
	GroupPosition int64 `json:"group_position"`
	// Enabled is the manual on/off switch (nil = default on for create).
	Enabled *bool `json:"enabled"`
	Owner   *struct {
		Type string `json:"type"`
		ID   int64  `json:"id"`
	} `json:"owner,omitempty"`
}

type UpdateEnvProviderRequest struct {
	Name          string            `json:"name" binding:"required"`
	Platform      string            `json:"platform"`
	Description   string            `json:"description"`
	BaseUrls      map[string]string `json:"base_urls"`
	ApiKey        string            `json:"api_key"`
	Model         string            `json:"model"`
	HaikuModel    string            `json:"haiku_model"`
	SonnetModel   string            `json:"sonnet_model"`
	OpusModel     string            `json:"opus_model"`
	SubagentModel string            `json:"subagent_model"`
	CodexModel    string            `json:"codex_model"`
	ExtraEnv      map[string]string `json:"extra_env"`
	ContextWindow int64             `json:"context_window"`
	GroupName     string            `json:"group_name"`
	GroupPosition int64             `json:"group_position"`
	Enabled       *bool             `json:"enabled"`
}

// validateProvider checks the provider payload: api_key, when set, must be a
// "${ACCOUNT:<name>}" reference — the credential always lives in an account,
// never inline. base_urls keys are validated to be known protocols.
func validateProvider(baseUrls map[string]string, apiKey string) string {
	for proto := range baseUrls {
		if proto != "anthropic" && proto != "openai" && proto != "codex" {
			return "base_urls keys must be 'anthropic', 'openai' or 'codex'"
		}
	}
	if apiKey != "" && !isAccountKeyRef(apiKey) {
		return "api_key must reference an account (${ACCOUNT:name})"
	}
	return ""
}

// isAccountKeyRef reports whether v is exactly "${ACCOUNT:<name>}".
func isAccountKeyRef(v string) bool {
	prefix := "${ACCOUNT:"
	return len(v) > len(prefix)+1 &&
		strings.HasPrefix(v, prefix) &&
		strings.HasSuffix(v, "}") &&
		!strings.Contains(v[len(prefix):len(v)-1], "}")
}

func (h *EnvProviderHandler) List(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	ctx := c.Request.Context()
	var providers []store.EnvProvider
	var err error
	if userID > 0 {
		providers, err = h.svc.ListForUser(ctx, userID)
	} else {
		providers, err = h.svc.List(ctx)
	}
	if err != nil {
		InternalError(c, err)
		return
	}
	if h.DB != nil {
		refs := make([]ownerRef, len(providers))
		for i, p := range providers {
			refs[i] = ownerRef{p.OwnerType, p.OwnerID}
		}
		lk, _ := newOwnerLookup(ctx, h.DB, refs)
		c.JSON(http.StatusOK, toEnvProviderResponsesWithLookup(providers, lk))
		return
	}
	c.JSON(http.StatusOK, toEnvProviderResponses(providers))
}

func (h *EnvProviderHandler) Get(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid env provider ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessEnvProvider(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	provider, err := h.svc.Get(c.Request.Context(), id)
	if err != nil {
		slog.Warn("GetEnvProvider failed", "id", id, "error", err)
		NotFound(c, "ENV_PROVIDER")
		return
	}
	c.JSON(http.StatusOK, toEnvProviderResponse(provider))
}

func (h *EnvProviderHandler) Create(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	var req CreateEnvProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if msg := validateProvider(req.BaseUrls, req.ApiKey); msg != "" {
		BadRequest(c, msg)
		return
	}
	var owner service.OwnerRef
	if req.Owner != nil && req.Owner.Type != "" && !(req.Owner.Type == "user" && req.Owner.ID == 0) {
		owner = service.OwnerRef{Type: req.Owner.Type, ID: req.Owner.ID}
		if err := owner.Validate(); err != nil {
			BadRequest(c, err.Error())
			return
		}
	} else {
		owner = service.OwnerRef{Type: "user", ID: userID}
	}
	if userID > 0 && h.Authz != nil {
		if err := h.Authz.EnsureOwnerWritable(c.Request.Context(), userID, owner); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	extra, _ := json.Marshal(req.ExtraEnv)
	baseURLs, _ := json.Marshal(req.BaseUrls)
	enabled := int64(1)
	if req.Enabled != nil && !*req.Enabled {
		enabled = 0
	}
	provider, err := h.svc.Create(c.Request.Context(), store.EnvProvider{
		Name: req.Name, Platform: req.Platform, Description: req.Description,
		BaseUrls: string(baseURLs), ApiKey: req.ApiKey, Model: req.Model,
		HaikuModel: req.HaikuModel, SonnetModel: req.SonnetModel, OpusModel: req.OpusModel,
		SubagentModel: req.SubagentModel, CodexModel: req.CodexModel, ExtraEnv: string(extra),
		ContextWindow: req.ContextWindow,
		GroupName:     req.GroupName,
		GroupPosition: req.GroupPosition,
		Enabled:       enabled,
		OwnerType:     owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			BadRequest(c, "provider name already exists")
			return
		}
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toEnvProviderResponse(provider))
}

func (h *EnvProviderHandler) Update(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid env provider ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessEnvProvider(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	var req UpdateEnvProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if msg := validateProvider(req.BaseUrls, req.ApiKey); msg != "" {
		BadRequest(c, msg)
		return
	}
	extra, _ := json.Marshal(req.ExtraEnv)
	baseURLs, _ := json.Marshal(req.BaseUrls)
	// Preserve the current enabled flag when the payload omits it (a partial
	// update must not silently re-enable a provider the user disabled).
	enabled := int64(1)
	if req.Enabled == nil {
		if cur, cerr := h.svc.Get(c.Request.Context(), id); cerr == nil {
			enabled = cur.Enabled
		}
	} else if !*req.Enabled {
		enabled = 0
	}
	if err := h.svc.Update(c.Request.Context(), id, store.EnvProvider{
		Name: req.Name, Platform: req.Platform, Description: req.Description,
		BaseUrls: string(baseURLs), ApiKey: req.ApiKey, Model: req.Model,
		HaikuModel: req.HaikuModel, SonnetModel: req.SonnetModel, OpusModel: req.OpusModel,
		SubagentModel: req.SubagentModel, CodexModel: req.CodexModel, ExtraEnv: string(extra),
		ContextWindow: req.ContextWindow,
		GroupName:     req.GroupName,
		GroupPosition: req.GroupPosition,
		Enabled:       enabled,
	}); err != nil {
		slog.Warn("UpdateEnvProvider failed", "id", id, "error", err)
		if isUniqueViolation(err) {
			BadRequest(c, "provider name already exists")
			return
		}
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *EnvProviderHandler) Delete(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid env provider ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessEnvProvider(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	if err := h.svc.Delete(c.Request.Context(), id); err != nil {
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ClearCooldown removes a provider's rate-limit cooldown so it becomes eligible
// again immediately. Exposed for when the platform reset earlier than the 429
// message's parsed reset time, or the user re-keyed the account.
func (h *EnvProviderHandler) ClearCooldown(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid env provider ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessEnvProvider(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	if err := h.svc.ClearCooldown(c.Request.Context(), id); err != nil {
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// SetEnabled flips a provider's manual on/off switch. Disabled providers are
// skipped by group fallback and binding until re-enabled.
func (h *EnvProviderHandler) SetEnabled(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid env provider ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessEnvProvider(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if err := h.svc.SetEnabled(c.Request.Context(), id, req.Enabled); err != nil {
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ReorderGroup sets the manual order of providers within a group from an
// ordered id list: ordered_ids[0] becomes the preferred fallback first.
func (h *EnvProviderHandler) ReorderGroup(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	var req struct {
		GroupName  string  `json:"group_name" binding:"required"`
		OrderedIDs []int64 `json:"ordered_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if userID > 0 && h.Authz != nil {
		for _, id := range req.OrderedIDs {
			if _, err := h.Authz.CanAccessEnvProvider(c.Request.Context(), userID, id); err != nil {
				writeAuthzError(c, err)
				return
			}
		}
	}
	if err := h.svc.ReorderGroup(c.Request.Context(), req.GroupName, req.OrderedIDs); err != nil {
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Env returns the environment key/value the provider expands to for a given
// agent CLI type (?cli_type=claude|codex|qwen|omp|goose). Used to preview the
// auto-generated mapping before applying.
func (h *EnvProviderHandler) Env(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid env provider ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessEnvProvider(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	provider, err := h.svc.Get(c.Request.Context(), id)
	if err != nil {
		NotFound(c, "ENV_PROVIDER")
		return
	}
	var accounts []store.EnvAccount
	if userID > 0 {
		accounts, _ = h.accountSvc.ListForUser(c.Request.Context(), userID)
	} else {
		accounts, _ = h.accountSvc.List(c.Request.Context())
	}
	// Preview resolves an account ref to the real key so the user sees what the
	// agent will actually use (masked in the UI). Scope accounts to the caller's
	// accessible owners (personal + member orgs + system defaults) — matches
	// sceneenv.Resolve so the preview never resolves another tenant's account.
	env := h.svc.Expand(c.Request.Context(), provider, c.DefaultQuery("cli_type", ""), accounts, false)
	c.JSON(http.StatusOK, env)
}

// Onboarding creates or updates the account + provider for a built-in platform
// template from a pasted API key, then binds the provider to the caller's
// unbound bots/projects/sessions. Used by the first-use configuration guide.
func (h *EnvProviderHandler) Onboarding(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	var req struct {
		Platform    string `json:"platform" binding:"required"`
		ApiKey      string `json:"api_key"`
		Model       string `json:"model"`
		Name        string `json:"name"`
		AccountName string `json:"account_name"`
		CLIType     string `json:"cli_type"`
		Runtime     string `json:"runtime"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	runtime := strings.TrimSpace(req.CLIType)
	if runtime == "" {
		runtime = strings.TrimSpace(req.Runtime)
	}
	if service.IsCliSubscriptionPlatform(strings.TrimSpace(req.Platform)) {
		res, err := h.svc.ApplySubscriptionOnboarding(c.Request.Context(), userID, req.Platform, req.Model, runtime)
		if err != nil {
			switch {
			case errors.Is(err, service.ErrEnvPlatformPresetUnknown), errors.Is(err, service.ErrInvalidCliType):
				BadRequest(c, err.Error())
			default:
				InternalError(c, err)
			}
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"kind":           "subscription",
			"platform":       res.Platform,
			"cli_type":       res.CLIType,
			"model":          res.Model,
			"bound_bots":     res.BoundBots,
			"bound_projects": res.BoundProjects,
			"bound_sessions": res.BoundSessions,
		})
		return
	}
	res, err := h.svc.ApplyOnboarding(c.Request.Context(), userID, req.Platform, req.ApiKey, req.Model, req.Name, req.AccountName, runtime)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrEnvPlatformPresetUnknown), errors.Is(err, service.ErrEnvOnboardingAPIKeyRequired), errors.Is(err, service.ErrInvalidCliType):
			BadRequest(c, err.Error())
		default:
			InternalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"kind":           "provider",
		"provider":       toEnvProviderResponse(res.Provider),
		"account":        toEnvAccountResponse(res.Account),
		"cli_type":       res.CLIType,
		"bound_bots":     res.BoundBots,
		"bound_projects": res.BoundProjects,
		"bound_sessions": res.BoundSessions,
	})
}

// --- Response types and converters ---

type EnvProviderResponse struct {
	ID            int64             `json:"id"`
	Name          string            `json:"name"`
	Platform      string            `json:"platform"`
	Description   string            `json:"description"`
	BaseUrls      map[string]string `json:"base_urls"`
	ApiKey        string            `json:"api_key"`
	Model         string            `json:"model"`
	HaikuModel    string            `json:"haiku_model"`
	SonnetModel   string            `json:"sonnet_model"`
	OpusModel     string            `json:"opus_model"`
	SubagentModel string            `json:"subagent_model"`
	CodexModel    string            `json:"codex_model"`
	ExtraEnv      map[string]string `json:"extra_env"`
	ContextWindow int64             `json:"context_window"`
	// GroupName groups interchangeable providers (fallback on rate limit).
	GroupName string `json:"group_name"`
	// GroupPosition is the manual order within the group (smaller = preferred
	// fallback first).
	GroupPosition int64 `json:"group_position"`
	// Enabled is the manual on/off switch: false = user disabled the provider.
	Enabled bool `json:"enabled"`
	// CooldownUntil is the parsed 429 reset time while the provider is
	// rate-limited, or "" when healthy. RFC3339.
	CooldownUntil string   `json:"cooldown_until"`
	Owner         OwnerDTO `json:"owner"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

func toEnvProviderResponse(p store.EnvProvider) EnvProviderResponse {
	extra := map[string]string{}
	_ = json.Unmarshal([]byte(p.ExtraEnv), &extra)
	baseURLs := map[string]string{}
	_ = json.Unmarshal([]byte(p.BaseUrls), &baseURLs)
	cooldown := ""
	if p.CooldownUntil.Valid {
		cooldown = p.CooldownUntil.Time.Format(time.RFC3339)
	}
	return EnvProviderResponse{
		ID: p.ID, Name: p.Name, Platform: p.Platform, Description: p.Description,
		BaseUrls: baseURLs, ApiKey: p.ApiKey, Model: p.Model,
		HaikuModel: p.HaikuModel, SonnetModel: p.SonnetModel, OpusModel: p.OpusModel,
		SubagentModel: p.SubagentModel, CodexModel: p.CodexModel, ExtraEnv: extra,
		ContextWindow: p.ContextWindow,
		GroupName:     p.GroupName,
		GroupPosition: p.GroupPosition,
		Enabled:       p.Enabled != 0,
		CooldownUntil: cooldown,
		Owner:         ownerDTOFromRef(p.OwnerType, p.OwnerID),
		CreatedAt:     p.CreatedAt.Format(time.RFC3339),
		UpdatedAt:     p.UpdatedAt.Format(time.RFC3339),
	}
}

func toEnvProviderResponses(ps []store.EnvProvider) []EnvProviderResponse {
	out := make([]EnvProviderResponse, len(ps))
	for i, p := range ps {
		out[i] = toEnvProviderResponse(p)
	}
	return out
}

func toEnvProviderResponsesWithLookup(ps []store.EnvProvider, lk *ownerLookup) []EnvProviderResponse {
	out := make([]EnvProviderResponse, len(ps))
	for i, p := range ps {
		resp := toEnvProviderResponse(p)
		resp.Owner = lk.Build(p.OwnerType, p.OwnerID)
		out[i] = resp
	}
	return out
}
