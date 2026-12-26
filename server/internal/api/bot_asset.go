package api

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// InternalBotAssetTokenHeader carries the signed Bot/Owner/Run context for
// the controlled internal self-modification endpoint. External content and
// arbitrary tool inputs cannot produce a valid token.
const InternalBotAssetTokenHeader = "X-Niuniu-Internal-Token"

type BotAssetResponse struct {
	ID             int64                      `json:"id"`
	BotID          int64                      `json:"bot_id"`
	OwnerType      string                     `json:"owner_type"`
	OwnerID        int64                      `json:"owner_id"`
	Kind           string                     `json:"kind"`
	Key            string                     `json:"key"`
	Name           string                     `json:"name"`
	Description    string                     `json:"description"`
	Content        string                     `json:"content"`
	Scope          string                     `json:"scope"`
	ProjectID      *int64                     `json:"project_id"`
	Status         string                     `json:"status"`
	Enabled        bool                       `json:"enabled"`
	Locked         bool                       `json:"locked"`
	CurrentVersion int64                      `json:"current_version"`
	EvalCases      []service.BotAssetEvalCase `json:"eval_cases"`
	CreatedAt      time.Time                  `json:"created_at"`
	UpdatedAt      time.Time                  `json:"updated_at"`
}

type BotAssetVersionResponse struct {
	ID          int64     `json:"id"`
	AssetID     int64     `json:"asset_id"`
	BotID       int64     `json:"bot_id"`
	Version     int64     `json:"version"`
	Content     string    `json:"content"`
	Diff        string    `json:"diff"`
	Summary     string    `json:"summary"`
	Author      string    `json:"author"`
	SourceType  string    `json:"source_type"`
	SourceRef   string    `json:"source_ref"`
	BaseVersion int64     `json:"base_version"`
	Status      string    `json:"status"`
	EvalStatus  string    `json:"eval_status"`
	EvalResult  string    `json:"eval_result"`
	CreatedAt   time.Time `json:"created_at"`
}

type BotAuditEventResponse struct {
	ID         int64     `json:"id"`
	BotID      int64     `json:"bot_id"`
	OwnerType  string    `json:"owner_type"`
	OwnerID    int64     `json:"owner_id"`
	EventType  string    `json:"event_type"`
	Actor      string    `json:"actor"`
	SourceType string    `json:"source_type"`
	SourceRef  string    `json:"source_ref"`
	AssetID    *int64    `json:"asset_id"`
	AssetKind  string    `json:"asset_kind"`
	AssetKey   string    `json:"asset_key"`
	Version    int64     `json:"version"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason"`
	Details    string    `json:"details"`
	CreatedAt  time.Time `json:"created_at"`
}

type BotAssetModifyResponse struct {
	Asset      *BotAssetResponse           `json:"asset,omitempty"`
	Version    BotAssetVersionResponse     `json:"version"`
	Pending    bool                        `json:"pending"`
	AuditEvent BotAuditEventResponse       `json:"audit_event"`
	EvalReport *service.BotAssetEvalReport `json:"eval_report,omitempty"`
}

type BotAssetDiffResponse struct {
	AssetID     int64  `json:"asset_id"`
	FromVersion int64  `json:"from_version"`
	ToVersion   int64  `json:"to_version"`
	FromContent string `json:"from_content"`
	ToContent   string `json:"to_content"`
	Diff        string `json:"diff"`
}

func toBotAssetResponse(a store.BotAsset) BotAssetResponse {
	cases, _ := service.ParseBotAssetEvalCasesForAPI(a.EvalCases)
	if cases == nil {
		cases = []service.BotAssetEvalCase{}
	}
	return BotAssetResponse{
		ID:             a.ID,
		BotID:          a.BotID,
		OwnerType:      a.OwnerType,
		OwnerID:        a.OwnerID,
		Kind:           a.Kind,
		Key:            a.Key,
		Name:           a.Name,
		Description:    a.Description,
		Content:        a.Content,
		Scope:          a.Scope,
		ProjectID:      nullableInt64(a.ProjectID),
		Status:         a.Status,
		Enabled:        a.Status == "active",
		Locked:         a.Locked != 0,
		CurrentVersion: a.CurrentVersion,
		EvalCases:      cases,
		CreatedAt:      a.CreatedAt,
		UpdatedAt:      a.UpdatedAt,
	}
}

func toBotAssetVersionResponse(v store.BotAssetVersion) BotAssetVersionResponse {
	return BotAssetVersionResponse{
		ID:          v.ID,
		AssetID:     v.AssetID,
		BotID:       v.BotID,
		Version:     v.Version,
		Content:     v.Content,
		Diff:        v.Diff,
		Summary:     v.Summary,
		Author:      v.Author,
		SourceType:  v.SourceType,
		SourceRef:   v.SourceRef,
		BaseVersion: v.BaseVersion,
		Status:      v.Status,
		EvalStatus:  v.EvalStatus,
		EvalResult:  v.EvalResult,
		CreatedAt:   v.CreatedAt,
	}
}

func toBotAuditEventResponse(ev store.BotAuditEvent) BotAuditEventResponse {
	return BotAuditEventResponse{
		ID:         ev.ID,
		BotID:      ev.BotID,
		OwnerType:  ev.OwnerType,
		OwnerID:    ev.OwnerID,
		EventType:  ev.EventType,
		Actor:      ev.Actor,
		SourceType: ev.SourceType,
		SourceRef:  ev.SourceRef,
		AssetID:    nullableInt64(ev.AssetID),
		AssetKind:  ev.AssetKind,
		AssetKey:   ev.AssetKey,
		Version:    ev.Version,
		Outcome:    ev.Outcome,
		Reason:     ev.Reason,
		Details:    ev.Details,
		CreatedAt:  ev.CreatedAt,
	}
}

func toBotAssetModifyResponse(res service.BotAssetModifyResult) BotAssetModifyResponse {
	out := BotAssetModifyResponse{
		Version:    toBotAssetVersionResponse(res.Version),
		Pending:    res.Pending,
		AuditEvent: toBotAuditEventResponse(res.AuditEvent),
		EvalReport: res.EvalReport,
	}
	if res.Asset != nil {
		a := toBotAssetResponse(*res.Asset)
		out.Asset = &a
	}
	return out
}

func (h *BotHandler) assetSvc(c *gin.Context) (*service.BotAssetService, bool) {
	if h.Assets == nil {
		InternalError(c, service.ErrBotAssetInvalidContext)
		return nil, false
	}
	return h.Assets, true
}

func parsePositiveIDParam(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		BadRequest(c, "invalid "+name)
		return 0, false
	}
	return id, true
}

// ListAssets GET /api/bots/:id/assets
func (h *BotHandler) ListAssets(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	assets, err := svc.ListAssets(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAssetResponse, 0, len(assets))
	for _, a := range assets {
		out = append(out, toBotAssetResponse(a))
	}
	c.JSON(http.StatusOK, out)
}

type createBotAssetRequest struct {
	Kind        string                     `json:"kind" binding:"required"`
	Key         string                     `json:"key"`
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	Content     string                     `json:"content" binding:"required"`
	Scope       string                     `json:"scope"`
	ProjectID   *int64                     `json:"project_id"`
	EvalCases   []service.BotAssetEvalCase `json:"eval_cases"`
	SourceRef   string                     `json:"source_ref"`
}

// CreateAsset POST /api/bots/:id/assets
func (h *BotHandler) CreateAsset(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	var req createBotAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.CreateOwnerAsset(c.Request.Context(), service.CreateBotAssetInput{
		Owner:       owner,
		BotID:       botID,
		Kind:        req.Kind,
		Key:         req.Key,
		Name:        req.Name,
		Description: req.Description,
		Content:     req.Content,
		Scope:       req.Scope,
		ProjectID:   req.ProjectID,
		EvalCases:   req.EvalCases,
		SourceRef:   req.SourceRef,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotAssetModifyResponse(res))
}

// GetAsset GET /api/bots/:id/assets/:assetId
func (h *BotHandler) GetAsset(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	asset, err := svc.GetAsset(c.Request.Context(), owner, botID, assetID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetResponse(asset))
}

type updateBotAssetRequest struct {
	Content     string                      `json:"content" binding:"required"`
	Name        *string                     `json:"name"`
	Description *string                     `json:"description"`
	Summary     string                      `json:"summary"`
	BaseVersion *int64                      `json:"base_version"`
	EvalCases   *[]service.BotAssetEvalCase `json:"eval_cases"`
	SourceRef   string                      `json:"source_ref"`
}

// UpdateAsset PATCH /api/bots/:id/assets/:assetId
func (h *BotHandler) UpdateAsset(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	var req updateBotAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.UpdateOwnerAsset(c.Request.Context(), service.UpdateBotAssetInput{
		Owner:       owner,
		BotID:       botID,
		AssetID:     assetID,
		Content:     req.Content,
		Name:        req.Name,
		Description: req.Description,
		Summary:     req.Summary,
		BaseVersion: req.BaseVersion,
		EvalCases:   req.EvalCases,
		SourceRef:   req.SourceRef,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetModifyResponse(res))
}

// ListAssetVersions GET /api/bots/:id/assets/:assetId/versions
func (h *BotHandler) ListAssetVersions(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	versions, err := svc.ListVersions(c.Request.Context(), owner, botID, assetID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAssetVersionResponse, 0, len(versions))
	for _, v := range versions {
		out = append(out, toBotAssetVersionResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

// GetAssetVersion GET /api/bots/:id/asset-versions/:versionId
func (h *BotHandler) GetAssetVersion(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	versionID, ok := parsePositiveIDParam(c, "versionId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	v, err := svc.GetVersion(c.Request.Context(), owner, botID, versionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetVersionResponse(v))
}

type evaluateBotAssetRequest struct {
	Content   *string                     `json:"content"`
	EvalCases *[]service.BotAssetEvalCase `json:"eval_cases"`
}

// EvaluateAsset POST /api/bots/:id/assets/:assetId/evaluate
// Runs the configured regression cases (or an override) against the active or
// provided candidate content and returns the structured eval report without
// changing the active version.
func (h *BotHandler) EvaluateAsset(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	var req evaluateBotAssetRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			BadRequest(c, err.Error())
			return
		}
	}
	report, err := svc.EvaluateAsset(c.Request.Context(), owner, botID, assetID, req.Content, req.EvalCases)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, report)
}

// DiffAssetVersions GET /api/bots/:id/assets/:assetId/diff?from=&to=
func (h *BotHandler) DiffAssetVersions(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	asset, err := svc.GetAsset(c.Request.Context(), owner, botID, assetID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	toVersion := asset.CurrentVersion
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			BadRequest(c, "invalid to version")
			return
		}
		toVersion = v
	}
	var fromVersion int64
	if raw := strings.TrimSpace(c.Query("from")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			BadRequest(c, "invalid from version")
			return
		}
		fromVersion = v
	}
	diff, err := svc.DiffVersions(c.Request.Context(), owner, botID, assetID, fromVersion, toVersion)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotAssetDiffResponse{
		AssetID:     diff.AssetID,
		FromVersion: diff.FromVersion,
		ToVersion:   diff.ToVersion,
		FromContent: diff.FromContent,
		ToContent:   diff.ToContent,
		Diff:        diff.Diff,
	})
}

type rollbackBotAssetRequest struct {
	Version int64  `json:"version" binding:"required"`
	Summary string `json:"summary"`
}

// RollbackAsset POST /api/bots/:id/assets/:assetId/rollback
func (h *BotHandler) RollbackAsset(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	assetID, ok := parsePositiveIDParam(c, "assetId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	var req rollbackBotAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.RollbackAsset(c.Request.Context(), owner, botID, assetID, req.Version, req.Summary)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetModifyResponse(res))
}

// ListPendingAssetVersions GET /api/bots/:id/asset-versions/pending
func (h *BotHandler) ListPendingAssetVersions(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	versions, err := svc.ListPendingVersions(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAssetVersionResponse, 0, len(versions))
	for _, v := range versions {
		out = append(out, toBotAssetVersionResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

// ApprovePendingAssetVersion POST /api/bots/:id/asset-versions/:versionId/approve
func (h *BotHandler) ApprovePendingAssetVersion(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	versionID, ok := parsePositiveIDParam(c, "versionId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	res, err := svc.ApprovePendingVersion(c.Request.Context(), owner, botID, versionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetModifyResponse(res))
}

type rejectPendingRequest struct {
	Reason string `json:"reason"`
}

// RejectPendingAssetVersion POST /api/bots/:id/asset-versions/:versionId/reject
func (h *BotHandler) RejectPendingAssetVersion(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	versionID, ok := parsePositiveIDParam(c, "versionId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	var req rejectPendingRequest
	_ = c.ShouldBindJSON(&req)
	v, err := svc.RejectPendingVersion(c.Request.Context(), owner, botID, versionID, req.Reason)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetVersionResponse(v))
}

// ListAuditEvents GET /api/bots/:id/audit-events
func (h *BotHandler) ListAuditEvents(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	limit := 100
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	events, err := svc.ListAuditEvents(c.Request.Context(), owner, botID, limit)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAuditEventResponse, 0, len(events))
	for _, ev := range events {
		out = append(out, toBotAuditEventResponse(ev))
	}
	c.JSON(http.StatusOK, out)
}

// GetAuditEvent GET /api/bots/:id/audit-events/:eventId
func (h *BotHandler) GetAuditEvent(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	if _, ok := parseBotIDParam(c, "id"); !ok {
		return
	}
	eventID, ok := parsePositiveIDParam(c, "eventId")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	ev, err := svc.GetAuditEvent(c.Request.Context(), owner, eventID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAuditEventResponse(ev))
}

type internalSelfModifyRequest struct {
	Kind        string                     `json:"kind" binding:"required"`
	Key         string                     `json:"key"`
	Patch       map[string]any             `json:"patch" binding:"required"`
	BaseVersion *int64                     `json:"base_version"`
	EvalCases   []service.BotAssetEvalCase `json:"eval_cases"`
}

// InternalSelfModify POST /api/internal/bots/:id/assets/modify
// This is the only surface that accepts a Bot-initiated self-modification.
// The caller must present a signed internal context token bound to owner +
// Bot + Run + source; the body cannot set owner, bot, source or author.
func (h *BotHandler) InternalSelfModify(c *gin.Context) {
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	token := strings.TrimSpace(c.GetHeader(InternalBotAssetTokenHeader))
	if token == "" {
		RespondError(c, http.StatusForbidden, "BOT_ASSET_INTERNAL_CONTEXT_REQUIRED",
			"internal configuration API requires a verified Bot/Owner/Run context")
		return
	}
	modCtx, err := svc.VerifyInternalContext(token)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if modCtx.BotID != botID {
		RespondError(c, http.StatusForbidden, "BOT_ASSET_CONTEXT_MISMATCH",
			"internal context is not bound to this bot")
		return
	}
	// Trusted internal path: provenance comes from the signed context token and
	// is recorded in the append-only asset audit trail by SelfModify.
	slog.Info("bot asset: verified internal self-modify context",
		"bot_id", botID, "owner_type", modCtx.Owner.Type, "owner_id", modCtx.Owner.ID,
		"run_id", modCtx.RunID, "trigger_type", modCtx.TriggerType,
		"trigger_ref", modCtx.TriggerRef, "source_type", modCtx.SourceType)
	var req internalSelfModifyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.SelfModify(c.Request.Context(), service.SelfModifyBotAssetInput{
		Context:     modCtx,
		Kind:        req.Kind,
		Key:         req.Key,
		Patch:       req.Patch,
		BaseVersion: req.BaseVersion,
		EvalCases:   req.EvalCases,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	status := http.StatusOK
	if res.Pending {
		status = http.StatusAccepted
	} else if res.AuditEvent.EventType == service.BotAuditEventAssetCreate {
		status = http.StatusCreated
	}
	c.JSON(status, toBotAssetModifyResponse(res))
}

type mcpBotAssetModifyRequest struct {
	Kind        string                     `json:"kind" binding:"required"`
	Key         string                     `json:"key"`
	Patch       map[string]any             `json:"patch" binding:"required"`
	BaseVersion *int64                     `json:"base_version"`
	EvalCases   []service.BotAssetEvalCase `json:"eval_cases"`
}

// MCPBotAssetSelfModify POST /mcp/workspaces/:id/bot/assets/modify
// Conversation-facing entry: the MCP bearer token authenticates the workspace,
// and Bot/Owner are derived server-side from that workspace. The request body
// cannot choose the Bot, Owner, target path or provenance source; source trust
// is derived from server-observed workspace provenance. Policy gating,
// size/rate limits, escalation checks, versioning, eval and audit all run in
// BotAssetService.
func (h *BotHandler) MCPBotAssetSelfModify(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if tokWS := c.GetInt64("mcp_workspace_id"); tokWS <= 0 || tokWS != wsID {
		RespondError(c, http.StatusForbidden, "BOT_ASSET_WORKSPACE_MISMATCH",
			"workspace does not match the authenticated MCP session")
		return
	}
	svc, ok := h.assetSvc(c)
	if !ok {
		return
	}
	var req mcpBotAssetModifyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.SelfModifyFromWorkspace(c.Request.Context(), service.WorkspaceSelfModifyInput{
		WorkspaceID: wsID,
		Kind:        req.Kind,
		Key:         req.Key,
		Patch:       req.Patch,
		BaseVersion: req.BaseVersion,
		EvalCases:   req.EvalCases,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	status := http.StatusOK
	if res.Pending {
		status = http.StatusAccepted
	} else if res.AuditEvent.EventType == service.BotAuditEventAssetCreate {
		status = http.StatusCreated
	}
	c.JSON(status, toBotAssetModifyResponse(res))
}
