package api

import (
	"context"
	"database/sql"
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

// Bot-owned workspace MCP surface for Bot memory (bot_memory_* tools).
//
// The Bot and Owner are derived server-side from the authenticated workspace
// token (mcpWorkspaceMatchesToken + ResolveBotForWorkspace); the agent can
// never pass an owner/bot id. Scope ids are validated against the Bot's linked
// projects / runs so one Bot cannot read or write outside its own owner/bot
// boundary.

type botMemoryMCPContext struct {
	wsID   int64
	owner  service.OwnerRef
	bot    store.Bot
	isMain bool
	task   store.Session
}

func (h *BotHandler) resolveBotMemoryMCPContext(c *gin.Context) (botMemoryMCPContext, bool) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return botMemoryMCPContext{}, false
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return botMemoryMCPContext{}, false
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		if errors.Is(err, service.ErrBotInvalidWorkspace) || errors.Is(err, service.ErrBotOwnerMismatch) {
			RespondError(c, http.StatusForbidden, "BOT_WORKSPACE_NOT_OWNED",
				"workspace is not owned by a Bot")
			return botMemoryMCPContext{}, false
		}
		writeBotError(c, err)
		return botMemoryMCPContext{}, false
	}
	mc := botMemoryMCPContext{wsID: wsID, owner: owner, bot: bot}
	mc.isMain = bot.MainSessionID.Valid && bot.MainSessionID.Int64 == ws.ID
	if !mc.isMain {
		q := store.Wrap(h.DB).Queries()
		task, terr := q.GetSession(c.Request.Context(), wsID)
		if terr != nil {
			if errors.Is(terr, sql.ErrNoRows) {
				RespondError(c, http.StatusForbidden, "BOT_WORKSPACE_NOT_OWNED",
					"workspace is not owned by a Bot")
				return botMemoryMCPContext{}, false
			}
			InternalError(c, terr)
			return botMemoryMCPContext{}, false
		}
		if nullInt64Int(task.BotID) != bot.ID || task.OwnerType != owner.Type || task.OwnerID != owner.ID {
			RespondError(c, http.StatusForbidden, "BOT_WORKSPACE_NOT_OWNED",
				"workspace is not owned by this Bot")
			return botMemoryMCPContext{}, false
		}
		mc.task = task
	}
	return mc, true
}

func resolveUserScopeID(owner service.OwnerRef, scopeID int64) (int64, error) {
	if owner.Type == "user" {
		if scopeID == 0 {
			scopeID = owner.ID
		}
		if scopeID != owner.ID {
			return 0, service.ErrBotMemoryInvalidScopeID
		}
		return scopeID, nil
	}
	if scopeID <= 0 {
		return 0, service.ErrBotMemoryInvalidScopeID
	}
	return scopeID, nil
}

func (h *BotHandler) validateBotMCPProjectScope(c *gin.Context, mc botMemoryMCPContext, scopeID int64) (int64, error) {
	if scopeID <= 0 && !mc.isMain && mc.task.ProjectID.Valid {
		scopeID = mc.task.ProjectID.Int64
	}
	if scopeID <= 0 {
		return 0, service.ErrBotMemoryInvalidScopeID
	}
	q := store.Wrap(h.DB).Queries()
	p, err := q.GetProject(c.Request.Context(), scopeID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, service.ErrBotMemoryInvalidScopeID
	}
	if err != nil {
		return 0, err
	}
	if p.OwnerType != mc.owner.Type || p.OwnerID != mc.owner.ID {
		return 0, service.ErrBotOwnerMismatch
	}
	if !mc.isMain && mc.task.ProjectID.Valid && mc.task.ProjectID.Int64 == scopeID {
		return scopeID, nil
	}
	links, err := q.ListBotProjects(c.Request.Context(), mc.bot.ID)
	if err != nil {
		return 0, err
	}
	for _, l := range links {
		if l.ProjectID == scopeID {
			return scopeID, nil
		}
	}
	return 0, service.ErrBotMemoryInvalidScopeID
}

func (h *BotHandler) validateBotMCPRunScope(c *gin.Context, mc botMemoryMCPContext, runID int64) error {
	if runID <= 0 {
		return service.ErrBotMemoryInvalidScopeID
	}
	q := store.Wrap(h.DB).Queries()
	run, err := q.GetSessionRunForOwner(c.Request.Context(), store.GetSessionRunForOwnerParams{
		ID:        runID,
		OwnerType: mc.owner.Type,
		OwnerID:   mc.owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrBotMemoryInvalidScopeID
	}
	if err != nil {
		return err
	}
	if nullInt64Int(run.BotID) != mc.bot.ID {
		return service.ErrBotMemoryInvalidScopeID
	}
	return nil
}

// resolveMCPBotScope normalizes a write/update/supersede scope for this
// workspace. Empty defaults to bot scope. project/run default to the task
// workspace's own project/run when omitted.
func (h *BotHandler) resolveMCPBotScope(c *gin.Context, mc botMemoryMCPContext, rawScope string, rawScopeID int64) (string, int64, error) {
	scope := strings.ToLower(strings.TrimSpace(rawScope))
	if scope == "" {
		scope = service.BotMemoryScopeBot
	}
	switch scope {
	case service.BotMemoryScopeBot:
		if rawScopeID != 0 {
			return "", 0, service.ErrBotMemoryInvalidScopeID
		}
		return scope, 0, nil
	case service.BotMemoryScopeUser:
		id, err := resolveUserScopeID(mc.owner, rawScopeID)
		if err != nil {
			return "", 0, err
		}
		return scope, id, nil
	case service.BotMemoryScopeProject:
		id, err := h.validateBotMCPProjectScope(c, mc, rawScopeID)
		if err != nil {
			return "", 0, err
		}
		return scope, id, nil
	case service.BotMemoryScopeRun:
		runID := rawScopeID
		if runID == 0 && !mc.isMain && h.mcpTaskLatestRunID(c.Request.Context(), mc).Valid {
			runID = h.mcpTaskLatestRunID(c.Request.Context(), mc).Int64
		}
		if err := h.validateBotMCPRunScope(c, mc, runID); err != nil {
			return "", 0, err
		}
		return scope, runID, nil
	}
	return "", 0, service.ErrBotMemoryInvalidScope
}

type mcpBotMemorySearchResponse struct {
	Scopes   []service.MemoryScopeRef  `json:"scopes"`
	Query    string                    `json:"query,omitempty"`
	Count    int                       `json:"count"`
	Memories []BotMemoryScoredResponse `json:"memories"`
}

// MCPBotMemorySearch GET /mcp/workspaces/:id/bot/memories
// Query params: q (alias query), scope (bot|project|user|run|all), scope_id,
// kind, limit.
func (h *BotHandler) MCPBotMemorySearch(c *gin.Context) {
	mc, ok := h.resolveBotMemoryMCPContext(c)
	if !ok {
		return
	}
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	scopeParam := strings.ToLower(strings.TrimSpace(c.Query("scope")))
	var reqScopeID int64
	if raw := strings.TrimSpace(c.Query("scope_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			BadRequest(c, "invalid scope_id")
			return
		}
		reqScopeID = id
	}
	var scopes []service.MemoryScopeRef
	switch scopeParam {
	case "", "all":
		scopes = append(scopes, service.MemoryScopeRef{Scope: service.BotMemoryScopeBot})
		if mc.isMain {
			if uid, err := resolveUserScopeID(mc.owner, 0); err == nil {
				scopes = append(scopes, service.MemoryScopeRef{Scope: service.BotMemoryScopeUser, ScopeID: uid})
			}
		} else {
			if mc.task.ProjectID.Valid {
				scopes = append(scopes, service.MemoryScopeRef{Scope: service.BotMemoryScopeProject, ScopeID: mc.task.ProjectID.Int64})
			}
			if h.mcpTaskLatestRunID(c.Request.Context(), mc).Valid {
				scopes = append(scopes, service.MemoryScopeRef{Scope: service.BotMemoryScopeRun, ScopeID: h.mcpTaskLatestRunID(c.Request.Context(), mc).Int64})
			}
		}
	case service.BotMemoryScopeBot:
		if reqScopeID != 0 {
			writeBotError(c, service.ErrBotMemoryInvalidScopeID)
			return
		}
		scopes = []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}}
	case service.BotMemoryScopeUser:
		uid, err := resolveUserScopeID(mc.owner, reqScopeID)
		if err != nil {
			writeBotError(c, err)
			return
		}
		scopes = []service.MemoryScopeRef{{Scope: service.BotMemoryScopeUser, ScopeID: uid}}
	case service.BotMemoryScopeProject:
		pid, err := h.validateBotMCPProjectScope(c, mc, reqScopeID)
		if err != nil {
			writeBotError(c, err)
			return
		}
		scopes = []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: pid}}
	case service.BotMemoryScopeRun:
		rid := reqScopeID
		if rid == 0 && !mc.isMain && h.mcpTaskLatestRunID(c.Request.Context(), mc).Valid {
			rid = h.mcpTaskLatestRunID(c.Request.Context(), mc).Int64
		}
		if err := h.validateBotMCPRunScope(c, mc, rid); err != nil {
			writeBotError(c, err)
			return
		}
		scopes = []service.MemoryScopeRef{{Scope: service.BotMemoryScopeRun, ScopeID: rid}}
	default:
		writeBotError(c, service.ErrBotMemoryInvalidScope)
		return
	}

	limit := 20
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	kindFilter := strings.ToLower(strings.TrimSpace(c.Query("kind")))
	fetchLimit := limit
	if kindFilter != "" {
		fetchLimit = limit * 4
		if fetchLimit > 200 {
			fetchLimit = 200
		}
	}
	query := strings.TrimSpace(c.Query("q"))
	if query == "" {
		query = strings.TrimSpace(c.Query("query"))
	}
	hits, err := h.Memories.Retrieve(c.Request.Context(), service.RetrieveBotMemoriesInput{
		Owner:  mc.owner,
		BotID:  mc.bot.ID,
		Scopes: scopes,
		Query:  query,
		Limit:  fetchLimit,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := mcpBotMemorySearchResponse{
		Scopes:   scopes,
		Query:    query,
		Memories: make([]BotMemoryScoredResponse, 0, len(hits)),
	}
	for _, hit := range hits {
		if kindFilter != "" && strings.ToLower(hit.Memory.Kind) != kindFilter {
			continue
		}
		resp.Memories = append(resp.Memories, BotMemoryScoredResponse{
			Memory: toBotMemoryResponse(hit.Memory),
			Score:  hit.Score,
		})
		if len(resp.Memories) >= limit {
			break
		}
	}
	resp.Count = len(resp.Memories)
	c.JSON(http.StatusOK, resp)
}

type mcpBotMemoryWriteRequest struct {
	Scope         string     `json:"scope"`
	ScopeID       int64      `json:"scope_id"`
	Kind          string     `json:"kind"`
	Content       string     `json:"content" binding:"required"`
	Confidence    *float64   `json:"confidence"`
	SourceType    string     `json:"source_type"`
	SourceRef     string     `json:"source_ref"`
	CredentialRef string     `json:"credential_ref"`
	ExpiresAt     *time.Time `json:"expires_at"`
	SupersedesID  *int64     `json:"supersedes_id"`
}

// MCPBotMemoryWrite POST /mcp/workspaces/:id/bot/memories
func (h *BotHandler) MCPBotMemoryWrite(c *gin.Context) {
	mc, ok := h.resolveBotMemoryMCPContext(c)
	if !ok {
		return
	}
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	var req mcpBotMemoryWriteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	scope, scopeID, err := h.resolveMCPBotScope(c, mc, req.Scope, req.ScopeID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	res, err := h.Memories.Write(c.Request.Context(), service.WriteBotMemoryInput{
		Owner:         mc.owner,
		BotID:         mc.bot.ID,
		Scope:         scope,
		ScopeID:       scopeID,
		Kind:          req.Kind,
		Content:       req.Content,
		Confidence:    req.Confidence,
		SourceType:    req.SourceType,
		SourceRef:     req.SourceRef,
		CredentialRef: req.CredentialRef,
		ExpiresAt:     req.ExpiresAt,
		SupersedesID:  req.SupersedesID,
		Actor:         service.BotMemoryActorBot,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := BotMemoryWriteResponse{
		Memory:       toBotMemoryResponse(res.Memory),
		Deduplicated: res.Deduplicated,
	}
	if res.SupersededID > 0 {
		id := res.SupersededID
		resp.SupersededID = &id
	}
	status := http.StatusCreated
	if res.Deduplicated {
		status = http.StatusOK
	}
	c.JSON(status, resp)
}

type mcpBotMemoryUpdateRequest struct {
	Kind          string     `json:"kind"`
	Content       string     `json:"content"`
	Confidence    *float64   `json:"confidence"`
	SourceType    string     `json:"source_type"`
	SourceRef     string     `json:"source_ref"`
	CredentialRef string     `json:"credential_ref"`
	ExpiresAt     *time.Time `json:"expires_at"`
	ClearExpiry   bool       `json:"clear_expiry"`
}

// MCPBotMemoryUpdate PATCH /mcp/workspaces/:id/bot/memories/:memoryId
func (h *BotHandler) MCPBotMemoryUpdate(c *gin.Context) {
	mc, ok := h.resolveBotMemoryMCPContext(c)
	if !ok {
		return
	}
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	var req mcpBotMemoryUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	// Owner/bot-scoped fetch: a memory outside this Bot is reported not-found.
	if _, err := h.Memories.Get(c.Request.Context(), mc.owner, mc.bot.ID, memoryID); err != nil {
		writeBotError(c, err)
		return
	}
	updated, err := h.Memories.Update(c.Request.Context(), mc.owner, mc.bot.ID, memoryID, service.UpdateBotMemoryInput{
		Kind:          req.Kind,
		Content:       req.Content,
		Confidence:    req.Confidence,
		SourceType:    req.SourceType,
		SourceRef:     req.SourceRef,
		CredentialRef: req.CredentialRef,
		ExpiresAt:     req.ExpiresAt,
		ClearExpiry:   req.ClearExpiry,
		Actor:         service.BotMemoryActorBot,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(updated))
}

type mcpBotMemorySupersedeRequest struct {
	Content       string     `json:"content" binding:"required"`
	Kind          string     `json:"kind"`
	Confidence    *float64   `json:"confidence"`
	SourceType    string     `json:"source_type"`
	SourceRef     string     `json:"source_ref"`
	CredentialRef string     `json:"credential_ref"`
	ExpiresAt     *time.Time `json:"expires_at"`
}

// MCPBotMemorySupersede POST /mcp/workspaces/:id/bot/memories/:memoryId/supersede
func (h *BotHandler) MCPBotMemorySupersede(c *gin.Context) {
	mc, ok := h.resolveBotMemoryMCPContext(c)
	if !ok {
		return
	}
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	var req mcpBotMemorySupersedeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	target, err := h.Memories.Get(c.Request.Context(), mc.owner, mc.bot.ID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = target.Kind
	}
	sourceType := strings.TrimSpace(req.SourceType)
	if sourceType == "" {
		sourceType = target.SourceType
	}
	confidence := req.Confidence
	if confidence == nil {
		c := target.Confidence
		confidence = &c
	}
	sourceRef := strings.TrimSpace(req.SourceRef)
	if sourceRef == "" {
		sourceRef = botMemorySupersedeRef(memoryID)
	}
	res, err := h.Memories.Write(c.Request.Context(), service.WriteBotMemoryInput{
		Owner:         mc.owner,
		BotID:         mc.bot.ID,
		Scope:         target.Scope,
		ScopeID:       target.ScopeID,
		Kind:          kind,
		Content:       req.Content,
		Confidence:    confidence,
		SourceType:    sourceType,
		SourceRef:     sourceRef,
		CredentialRef: req.CredentialRef,
		ExpiresAt:     req.ExpiresAt,
		SupersedesID:  &memoryID,
		Actor:         service.BotMemoryActorBot,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := BotMemoryWriteResponse{
		Memory:       toBotMemoryResponse(res.Memory),
		Deduplicated: res.Deduplicated,
	}
	if res.SupersededID > 0 {
		id := res.SupersededID
		resp.SupersededID = &id
	}
	c.JSON(http.StatusCreated, resp)
}

func botMemorySupersedeRef(memoryID int64) string {
	return "supersede:" + strconv.FormatInt(memoryID, 10)
}

type mcpBotMemoryForgetRequest struct {
	Reason string `json:"reason"`
}

// MCPBotMemoryForget POST /mcp/workspaces/:id/bot/memories/:memoryId/forget
// Bot-initiated soft-delete/forget. Core memories are protected and user-scope
// memories still require explicit Owner confirmation (the Bot cannot confirm
// on the Owner's behalf).
func (h *BotHandler) MCPBotMemoryForget(c *gin.Context) {
	mc, ok := h.resolveBotMemoryMCPContext(c)
	if !ok {
		return
	}
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	var req mcpBotMemoryForgetRequest
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(c, err.Error())
			return
		}
	}
	target, err := h.Memories.Get(c.Request.Context(), mc.owner, mc.bot.ID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if err := h.Memories.DeleteByBot(c.Request.Context(), mc.owner, mc.bot.ID, memoryID); err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"forgotten": true,
		"memory_id": memoryID,
		"scope":     target.Scope,
		"scope_id":  target.ScopeID,
		"version":   target.Version,
	})
}

type mcpBotMemoryListResponse struct {
	Count    int                 `json:"count"`
	Memories []BotMemoryResponse `json:"memories"`
}

// MCPBotMemoryList GET /mcp/workspaces/:id/bot/memories/list
// Lists this Bot's memories including inactive/deleted/superseded rows for
// management. Query params: scope (all|bot|project|user|run), scope_id, q,
// kind, include_inactive, include_deleted, include_superseded, limit.
func (h *BotHandler) MCPBotMemoryList(c *gin.Context) {
	mc, ok := h.resolveBotMemoryMCPContext(c)
	if !ok {
		return
	}
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	filter := service.BotMemoryListFilter{
		Query: strings.TrimSpace(c.Query("q")),
	}
	if filter.Query == "" {
		filter.Query = strings.TrimSpace(c.Query("query"))
	}
	scopeParam := strings.ToLower(strings.TrimSpace(c.Query("scope")))
	var reqScopeID int64
	if raw := strings.TrimSpace(c.Query("scope_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			BadRequest(c, "invalid scope_id")
			return
		}
		reqScopeID = id
	}
	switch scopeParam {
	case "", "all":
		// all scopes of this Bot
	case service.BotMemoryScopeBot:
		if reqScopeID != 0 {
			writeBotError(c, service.ErrBotMemoryInvalidScopeID)
			return
		}
		filter.Scope = service.BotMemoryScopeBot
		filter.ScopeID = nil
	case service.BotMemoryScopeUser:
		uid, err := resolveUserScopeID(mc.owner, reqScopeID)
		if err != nil {
			writeBotError(c, err)
			return
		}
		filter.Scope = service.BotMemoryScopeUser
		filter.ScopeID = &uid
	case service.BotMemoryScopeProject:
		pid, err := h.validateBotMCPProjectScope(c, mc, reqScopeID)
		if err != nil {
			writeBotError(c, err)
			return
		}
		filter.Scope = service.BotMemoryScopeProject
		filter.ScopeID = &pid
	case service.BotMemoryScopeRun:
		rid := reqScopeID
		if rid == 0 && !mc.isMain && h.mcpTaskLatestRunID(c.Request.Context(), mc).Valid {
			rid = h.mcpTaskLatestRunID(c.Request.Context(), mc).Int64
		}
		if err := h.validateBotMCPRunScope(c, mc, rid); err != nil {
			writeBotError(c, err)
			return
		}
		filter.Scope = service.BotMemoryScopeRun
		filter.ScopeID = &rid
	default:
		writeBotError(c, service.ErrBotMemoryInvalidScope)
		return
	}
	filter.IncludeInactive = parseQueryBool(c.Query("include_inactive"))
	filter.IncludeDeleted = parseQueryBool(c.Query("include_deleted"))
	filter.IncludeSuperseded = parseQueryBool(c.Query("include_superseded"))
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	kindFilter := strings.ToLower(strings.TrimSpace(c.Query("kind")))
	rows, err := h.Memories.List(c.Request.Context(), mc.owner, mc.bot.ID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := mcpBotMemoryListResponse{Memories: make([]BotMemoryResponse, 0, limit)}
	for _, m := range rows {
		if kindFilter != "" && strings.ToLower(m.Kind) != kindFilter {
			continue
		}
		resp.Memories = append(resp.Memories, toBotMemoryResponse(m))
		if len(resp.Memories) >= limit {
			break
		}
	}
	resp.Count = len(resp.Memories)
	c.JSON(http.StatusOK, resp)
}

// MCPBotMemoryRestore POST /mcp/workspaces/:id/bot/memories/:memoryId/restore
// Restores a soft-deleted Bot memory. Restoring is non-destructive and does
// not require owner confirmation; ownership and Bot isolation are enforced.
func (h *BotHandler) MCPBotMemoryRestore(c *gin.Context) {
	mc, ok := h.resolveBotMemoryMCPContext(c)
	if !ok {
		return
	}
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	if _, err := h.Memories.Get(c.Request.Context(), mc.owner, mc.bot.ID, memoryID); err != nil {
		writeBotError(c, err)
		return
	}
	restored, err := h.Memories.RestoreByActor(c.Request.Context(), mc.owner, mc.bot.ID, memoryID, service.BotMemoryActorBot)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(restored))
}

// mcpTaskLatestRunID resolves the newest session_runs row for the task session.
func (h *BotHandler) mcpTaskLatestRunID(ctx context.Context, mc botMemoryMCPContext) sql.NullInt64 {
	if mc.isMain || mc.task.ID <= 0 || h.DB == nil {
		return sql.NullInt64{}
	}
	runs, err := store.Wrap(h.DB).Queries().ListSessionRunsBySession(ctx, mc.task.ID)
	if err != nil || len(runs) == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: runs[0].ID, Valid: true}
}
