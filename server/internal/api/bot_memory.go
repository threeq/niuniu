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

type BotMemoryResponse struct {
	ID            int64      `json:"id"`
	BotID         int64      `json:"bot_id"`
	OwnerType     string     `json:"owner_type"`
	OwnerID       int64      `json:"owner_id"`
	Scope         string     `json:"scope"`
	ScopeID       int64      `json:"scope_id"`
	Kind          string     `json:"kind"`
	Content       string     `json:"content"`
	Confidence    float64    `json:"confidence"`
	SourceType    string     `json:"source_type"`
	SourceRef     string     `json:"source_ref"`
	CredentialRef string     `json:"credential_ref"`
	TrustLevel    string     `json:"trust_level"`
	Untrusted     bool       `json:"untrusted"`
	Version       int64      `json:"version"`
	SupersededBy  *int64     `json:"superseded_by"`
	ExpiresAt     *time.Time `json:"expires_at"`
	ExpiredAt     *time.Time `json:"expired_at"`
	LastUsedAt    *time.Time `json:"last_used_at"`
	DeletedAt     *time.Time `json:"deleted_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type BotMemoryWriteResponse struct {
	Memory       BotMemoryResponse         `json:"memory"`
	Deduplicated bool                      `json:"deduplicated"`
	SupersededID *int64                    `json:"superseded_id,omitempty"`
	Version      *BotMemoryVersionResponse `json:"version,omitempty"`
	AuditEvent   *BotAuditEventResponse    `json:"audit_event,omitempty"`
}

type BotMemoryScoredResponse struct {
	Memory BotMemoryResponse `json:"memory"`
	Score  float64           `json:"score"`
}

func toBotMemoryResponse(m store.BotMemory) BotMemoryResponse {
	trust := service.EffectiveBotMemoryTrust(m)
	return BotMemoryResponse{
		ID:            m.ID,
		BotID:         m.BotID,
		OwnerType:     m.OwnerType,
		OwnerID:       m.OwnerID,
		Scope:         m.Scope,
		ScopeID:       m.ScopeID,
		Kind:          m.Kind,
		Content:       m.Content,
		Confidence:    m.Confidence,
		SourceType:    m.SourceType,
		SourceRef:     m.SourceRef,
		CredentialRef: m.CredentialRef,
		TrustLevel:    trust,
		Untrusted:     trust == service.BotMemoryTrustUntrusted,
		Version:       m.Version,
		SupersededBy:  nullableInt64(m.SupersededBy),
		ExpiresAt:     nullableTime(m.ExpiresAt),
		ExpiredAt:     nullableTime(m.ExpiredAt),
		LastUsedAt:    nullableTime(m.LastUsedAt),
		DeletedAt:     nullableTime(m.DeletedAt),
		CreatedAt:     m.CreatedAt,
		UpdatedAt:     m.UpdatedAt,
	}
}

func (h *BotHandler) memorySvc(c *gin.Context) (*service.BotMemoryService, bool) {
	if h.Memories == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return nil, false
	}
	return h.Memories, true
}

type writeBotMemoryRequest struct {
	Scope          string     `json:"scope"`
	ScopeID        int64      `json:"scope_id"`
	Kind           string     `json:"kind"`
	Title          string     `json:"title"`
	Content        string     `json:"content" binding:"required"`
	Confidence     *float64   `json:"confidence"`
	SourceType     string     `json:"source_type"`
	SourceRef      string     `json:"source_ref"`
	CredentialRef  string     `json:"credential_ref"`
	ExpiresAt      *time.Time `json:"expires_at"`
	SupersedesID   *int64     `json:"supersedes_id"`
	OwnerConfirmed bool       `json:"owner_confirmed"`
	Confirm        bool       `json:"confirm"`
}

// CreateMemory POST /api/bots/:id/memories
func (h *BotHandler) CreateMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	var req writeBotMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if h.Unified != nil {
		uRes, uerr := h.Unified.Write(c.Request.Context(), service.UnifiedWriteInput{
			Owner:         owner,
			BotID:         botID,
			Origin:        service.UnifiedOriginBot,
			Scope:         req.Scope,
			ScopeID:       req.ScopeID,
			Kind:          req.Kind,
			Title:         req.Title,
			Content:       req.Content,
			Confidence:    req.Confidence,
			SourceType:    req.SourceType,
			SourceRef:     req.SourceRef,
			CredentialRef: req.CredentialRef,
			ExpiresAt:     req.ExpiresAt,
			SupersedesID:  req.SupersedesID,
		})
		if uerr != nil {
			writeBotError(c, uerr)
			return
		}
		if uRes.BotMemory == nil {
			InternalError(c, service.ErrBotMemoryInvalidState)
			return
		}
		resp := BotMemoryWriteResponse{
			Memory:       toBotMemoryResponse(*uRes.BotMemory),
			Deduplicated: uRes.Deduplicated,
		}
		if uRes.SupersededID > 0 {
			id := uRes.SupersededID
			resp.SupersededID = &id
		}
		status := http.StatusCreated
		if uRes.Deduplicated {
			status = http.StatusOK
		}
		c.JSON(status, resp)
		return
	}
	res, err := svc.Write(c.Request.Context(), service.WriteBotMemoryInput{
		Owner:          owner,
		BotID:          botID,
		Scope:          req.Scope,
		ScopeID:        req.ScopeID,
		Kind:           req.Kind,
		Content:        req.Content,
		Confidence:     req.Confidence,
		SourceType:     req.SourceType,
		SourceRef:      req.SourceRef,
		CredentialRef:  req.CredentialRef,
		ExpiresAt:      req.ExpiresAt,
		SupersedesID:   req.SupersedesID,
		OwnerConfirmed: req.OwnerConfirmed || req.Confirm,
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
	if res.Version != nil {
		v := toBotMemoryVersionResponse(*res.Version)
		resp.Version = &v
	}
	if res.AuditEvent != nil {
		ev := toBotAuditEventResponse(*res.AuditEvent)
		resp.AuditEvent = &ev
	}
	status := http.StatusCreated
	if res.Deduplicated {
		status = http.StatusOK
	}
	c.JSON(status, resp)
}

// ListMemories GET /api/bots/:id/memories
func (h *BotHandler) ListMemories(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	// Import any Claude auto-memory files for the Bot main workspace before
	// listing so memories written by the agent are visible without a restart.
	if h.MemoryAuto != nil {
		if _, serr := h.MemoryAuto.SyncClaudeAutoMemoryForBot(c.Request.Context(), owner, botID); serr != nil {
			slog.Debug("bot memory: Claude auto-memory sync before list failed",
				"bot_id", botID, "error", serr)
		}
	}
	filter := service.BotMemoryListFilter{
		Scope: strings.TrimSpace(c.Query("scope")),
		Query: strings.TrimSpace(c.Query("q")),
	}
	if raw := strings.TrimSpace(c.Query("scope_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			BadRequest(c, "invalid scope_id")
			return
		}
		filter.ScopeID = &id
	}
	filter.IncludeInactive = parseQueryBool(c.Query("include_inactive"))
	filter.IncludeDeleted = parseQueryBool(c.Query("include_deleted"))
	filter.IncludeSuperseded = parseQueryBool(c.Query("include_superseded"))
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			BadRequest(c, "invalid limit")
			return
		}
		filter.Limit = n
	}
	rows, err := svc.List(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotMemoryResponse, 0, len(rows))
	for _, m := range rows {
		resp = append(resp, toBotMemoryResponse(m))
	}
	c.JSON(http.StatusOK, resp)
}

// SyncClaudeAutoMemories POST /api/bots/:id/memories/sync-claude-auto
// Imports Claude Code auto-memory files from the Bot main workspace's
// ~/.claude/projects/<key>/memory directory into bot_memories (idempotent).
func (h *BotHandler) SyncClaudeAutoMemories(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	if h.MemoryAuto == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return
	}
	res, err := h.MemoryAuto.SyncClaudeAutoMemoryForBot(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// GetMemory GET /api/bots/:id/memories/:memoryId
func (h *BotHandler) GetMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	m, err := svc.Get(c.Request.Context(), owner, botID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(m))
}

type updateBotMemoryRequest struct {
	Kind          string     `json:"kind"`
	Content       string     `json:"content"`
	Confidence    *float64   `json:"confidence"`
	SourceType    string     `json:"source_type"`
	SourceRef     string     `json:"source_ref"`
	CredentialRef string     `json:"credential_ref"`
	ExpiresAt     *time.Time `json:"expires_at"`
	ClearExpiry   bool       `json:"clear_expiry"`
}

// UpdateMemory PATCH /api/bots/:id/memories/:memoryId
func (h *BotHandler) UpdateMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	var req updateBotMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	m, err := svc.Update(c.Request.Context(), owner, botID, memoryID, service.UpdateBotMemoryInput{
		Kind:          req.Kind,
		Content:       req.Content,
		Confidence:    req.Confidence,
		SourceType:    req.SourceType,
		SourceRef:     req.SourceRef,
		CredentialRef: req.CredentialRef,
		ExpiresAt:     req.ExpiresAt,
		ClearExpiry:   req.ClearExpiry,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(m))
}

// DeleteMemory DELETE /api/bots/:id/memories/:memoryId
func (h *BotHandler) DeleteMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	confirmed := c.Query("confirm") == "1" || c.Query("confirm") == "true"
	if !confirmed && c.Request.Body != nil {
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if err := c.ShouldBindJSON(&req); err == nil {
			confirmed = req.Confirm
		}
	}
	if err := svc.DeleteWithConfirmation(c.Request.Context(), owner, botID, memoryID, confirmed); err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// RestoreMemory POST /api/bots/:id/memories/:memoryId/restore
func (h *BotHandler) RestoreMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	m, err := svc.Restore(c.Request.Context(), owner, botID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryResponse(m))
}

// MemoryChain GET /api/bots/:id/memories/:memoryId/chain
func (h *BotHandler) MemoryChain(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	memoryID, ok := parseBotIDParam(c, "memoryId")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	chain, err := svc.SupersedeChain(c.Request.Context(), owner, botID, memoryID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotMemoryResponse, 0, len(chain))
	for _, m := range chain {
		resp = append(resp, toBotMemoryResponse(m))
	}
	c.JSON(http.StatusOK, resp)
}

// ExpireMemories POST /api/bots/:id/memory-expire
func (h *BotHandler) ExpireMemories(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	n, err := svc.ExpireDue(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"expired": n})
}

type retrieveBotMemoriesRequest struct {
	Scopes []service.MemoryScopeRef `json:"scopes"`
	Query  string                   `json:"query"`
	Limit  int                      `json:"limit"`
}

// RetrieveMemories POST /api/bots/:id/memory-retrieve
func (h *BotHandler) RetrieveMemories(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	var req retrieveBotMemoriesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if len(req.Scopes) == 0 {
		BadRequest(c, "scopes is required")
		return
	}
	hits, err := svc.Retrieve(c.Request.Context(), service.RetrieveBotMemoriesInput{
		Owner:  owner,
		BotID:  botID,
		Scopes: req.Scopes,
		Query:  req.Query,
		Limit:  req.Limit,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotMemoryScoredResponse, 0, len(hits))
	for _, hit := range hits {
		resp = append(resp, BotMemoryScoredResponse{
			Memory: toBotMemoryResponse(hit.Memory),
			Score:  hit.Score,
		})
	}
	c.JSON(http.StatusOK, resp)
}

type assembleBotContextRequest struct {
	Surface           string                   `json:"surface"`
	TaskID            *int64                   `json:"task_id"`
	ProjectID         *int64                   `json:"project_id"`
	RunID             *int64                   `json:"run_id"`
	OwnerInteraction  bool                     `json:"owner_interaction"`
	Query             string                   `json:"query"`
	TaskDescription   string                   `json:"task_description"`
	WorkingPolicy     string                   `json:"working_policy"`
	SoulCore          string                   `json:"soul_core"`
	SoulLearned       string                   `json:"soul_learned"`
	AllowedTools      []string                 `json:"allowed_tools"`
	AllowedConnectors []string                 `json:"allowed_connectors"`
	BudgetTokens      int                      `json:"budget_tokens"`
	MaxMemories       int                      `json:"max_memories"`
	ExtraScopes       []service.MemoryScopeRef `json:"extra_scopes"`
	WorkspaceID       *int64                   `json:"workspace_id"`
	IncludeNative     bool                     `json:"include_native"`
}

// AssembleContext POST /api/bots/:id/context/assemble
func (h *BotHandler) AssembleContext(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	if h.Context == nil {
		InternalError(c, service.ErrBotNotFound)
		return
	}
	var req assembleBotContextRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := h.Context.Assemble(c.Request.Context(), service.AssembleBotContextInput{
		Owner:             owner,
		BotID:             botID,
		Surface:           req.Surface,
		TaskID:            req.TaskID,
		ProjectID:         req.ProjectID,
		RunID:             req.RunID,
		OwnerInteraction:  req.OwnerInteraction,
		Query:             req.Query,
		TaskDescription:   req.TaskDescription,
		WorkingPolicy:     req.WorkingPolicy,
		SoulCore:          req.SoulCore,
		SoulLearned:       req.SoulLearned,
		AllowedTools:      req.AllowedTools,
		AllowedConnectors: req.AllowedConnectors,
		BudgetTokens:      req.BudgetTokens,
		MaxMemories:       req.MaxMemories,
		ExtraScopes:       req.ExtraScopes,
		WorkspaceID:       req.WorkspaceID,
		IncludeNative:     req.IncludeNative,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func parseQueryBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

type BotMemoryVersionResponse struct {
	ID             int64                            `json:"id"`
	BotID          int64                            `json:"bot_id"`
	Version        int64                            `json:"version"`
	Kind           string                           `json:"kind"`
	Summary        string                           `json:"summary"`
	Diff           string                           `json:"diff"`
	BeforeSnapshot []service.BotMemorySnapshotEntry `json:"before_snapshot"`
	AfterSnapshot  []service.BotMemorySnapshotEntry `json:"after_snapshot"`
	Author         string                           `json:"author"`
	SourceType     string                           `json:"source_type"`
	SourceRef      string                           `json:"source_ref"`
	BaseVersion    int64                            `json:"base_version"`
	Status         string                           `json:"status"`
	CreatedAt      time.Time                        `json:"created_at"`
}

type BotMemoryUpkeepResponse struct {
	Changed        bool                      `json:"changed"`
	Scanned        int                       `json:"scanned"`
	Expired        int                       `json:"expired"`
	RunExpired     int                       `json:"run_expired"`
	Merged         int                       `json:"merged"`
	SemanticMerged int                       `json:"semantic_merged"`
	Summarized     int                       `json:"summarized"`
	Conflicts      int                       `json:"conflicts"`
	Decayed        int                       `json:"decayed"`
	Cleaned        int                       `json:"cleaned"`
	Restored       int                       `json:"restored"`
	Skipped        int                       `json:"skipped"`
	LeaseSkipped   bool                      `json:"lease_skipped,omitempty"`
	Active         int                       `json:"active"`
	LLMUsed        bool                      `json:"llm_used"`
	Fallback       bool                      `json:"fallback"`
	LLMSummary     string                    `json:"llm_summary,omitempty"`
	Summary        string                    `json:"summary"`
	Version        *BotMemoryVersionResponse `json:"version,omitempty"`
	AuditEvent     *BotAuditEventResponse    `json:"audit_event,omitempty"`
}

func toBotMemoryVersionResponse(v store.BotMemoryVersion) BotMemoryVersionResponse {
	return BotMemoryVersionResponse{
		ID:             v.ID,
		BotID:          v.BotID,
		Version:        v.Version,
		Kind:           v.Kind,
		Summary:        v.Summary,
		Diff:           v.Diff,
		BeforeSnapshot: service.ParseBotMemorySnapshot(v.BeforeSnapshot),
		AfterSnapshot:  service.ParseBotMemorySnapshot(v.AfterSnapshot),
		Author:         v.Author,
		SourceType:     v.SourceType,
		SourceRef:      v.SourceRef,
		BaseVersion:    v.BaseVersion,
		Status:         v.Status,
		CreatedAt:      v.CreatedAt,
	}
}

func toBotMemoryUpkeepResponse(res service.BotMemoryUpkeepResult) BotMemoryUpkeepResponse {
	out := BotMemoryUpkeepResponse{
		Changed:        res.Changed,
		Scanned:        res.Scanned,
		Expired:        res.Expired,
		RunExpired:     res.RunExpired,
		Merged:         res.Merged,
		SemanticMerged: res.SemanticMerged,
		Summarized:     res.Summarized,
		Conflicts:      res.Conflicts,
		Decayed:        res.Decayed,
		Cleaned:        res.Cleaned,
		Restored:       res.Restored,
		Skipped:        res.Skipped,
		LeaseSkipped:   res.LeaseSkipped,
		Active:         res.Active,
		LLMUsed:        res.LLMUsed,
		Fallback:       res.Fallback,
		LLMSummary:     res.LLMSummary,
		Summary:        res.Summary}
	if res.Version != nil {
		v := toBotMemoryVersionResponse(*res.Version)
		out.Version = &v
	}
	if res.AuditEvent != nil {
		ev := toBotAuditEventResponse(*res.AuditEvent)
		out.AuditEvent = &ev
	}
	return out
}

// RunMemoryUpkeep POST /api/bots/:id/memory-upkeep/run
func (h *BotHandler) RunMemoryUpkeep(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	res, err := svc.RunMemoryUpkeep(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryUpkeepResponse(res))
}

// ListMemoryVersions GET /api/bots/:id/memory-versions
func (h *BotHandler) ListMemoryVersions(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	versions, err := svc.ListMemoryVersions(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotMemoryVersionResponse, 0, len(versions))
	for _, v := range versions {
		out = append(out, toBotMemoryVersionResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

// GetMemoryVersion GET /api/bots/:id/memory-versions/:versionId
func (h *BotHandler) GetMemoryVersion(c *gin.Context) {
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
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	v, err := svc.GetMemoryVersion(c.Request.Context(), owner, botID, versionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryVersionResponse(v))
}

// DiffMemoryVersion GET /api/bots/:id/memory-versions/:versionId/diff
func (h *BotHandler) DiffMemoryVersion(c *gin.Context) {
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
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	diff, err := svc.DiffMemoryVersion(c.Request.Context(), owner, botID, versionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, diff)
}

// UndoMemoryVersion POST /api/bots/:id/memory-versions/:versionId/undo
func (h *BotHandler) UndoMemoryVersion(c *gin.Context) {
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
	svc, ok := h.memorySvc(c)
	if !ok {
		return
	}
	confirmed := c.Query("confirm") == "1" || c.Query("confirm") == "true"
	if !confirmed && c.Request.Body != nil {
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if err := c.ShouldBindJSON(&req); err == nil {
			confirmed = req.Confirm
		}
	}
	res, err := svc.UndoMemoryVersionWithConfirmation(c.Request.Context(), owner, botID, versionID, confirmed)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotMemoryUpkeepResponse(res))
}

// --- Unified memory layer endpoints (unification of Bot / project / native) ---

func (h *BotHandler) unifiedSvc(c *gin.Context) (*service.UnifiedMemoryService, bool) {
	if h.Unified == nil {
		InternalError(c, service.ErrUnifiedMemoryUnavailable)
		return nil, false
	}
	return h.Unified, true
}

type unifiedSearchRequest struct {
	Scopes        []service.MemoryScopeRef `json:"scopes"`
	Query         string                   `json:"query"`
	Limit         int                      `json:"limit"`
	WorkspaceID   *int64                   `json:"workspace_id"`
	NativeDir     string                   `json:"native_dir"`
	IncludeNative bool                     `json:"include_native"`
}

// SearchMemories POST /api/bots/:id/memory-search
// Unified cross-store retrieval (bot_memories + project memories + native
// agent markdown) with dedup, conflict detection and hit observability.
func (h *BotHandler) SearchMemories(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.unifiedSvc(c)
	if !ok {
		return
	}
	var req unifiedSearchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if len(req.Scopes) == 0 {
		BadRequest(c, "scopes is required")
		return
	}
	res, err := svc.Search(c.Request.Context(), service.UnifiedSearchInput{
		Owner:         owner,
		BotID:         botID,
		Scopes:        req.Scopes,
		Query:         req.Query,
		Limit:         req.Limit,
		WorkspaceID:   req.WorkspaceID,
		NativeDir:     req.NativeDir,
		IncludeNative: req.IncludeNative,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

type promoteMemoryRequest struct {
	Source        string  `json:"source"`
	MemoryID      int64   `json:"memory_id"`
	TargetScope   string  `json:"target_scope"`
	TargetScopeID int64   `json:"target_scope_id"`
	MinConfidence float64 `json:"min_confidence"`
	Reason        string  `json:"reason"`
}

// PromoteMemory POST /api/bots/:id/memory-promote
func (h *BotHandler) PromoteMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.unifiedSvc(c)
	if !ok {
		return
	}
	var req promoteMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.Promote(c.Request.Context(), service.PromoteMemoryInput{
		Owner: owner, BotID: botID, Source: req.Source, MemoryID: req.MemoryID,
		TargetScope: req.TargetScope, TargetScopeID: req.TargetScopeID,
		MinConfidence: req.MinConfidence, Reason: req.Reason,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

type demoteMemoryRequest struct {
	Source         string `json:"source"`
	MemoryID       int64  `json:"memory_id"`
	TargetScope    string `json:"target_scope"`
	TargetScopeID  int64  `json:"target_scope_id"`
	Reason         string `json:"reason"`
	OwnerConfirmed bool   `json:"owner_confirmed"`
}

// DemoteMemory POST /api/bots/:id/memory-demote
func (h *BotHandler) DemoteMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.unifiedSvc(c)
	if !ok {
		return
	}
	var req demoteMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.Demote(c.Request.Context(), service.DemoteMemoryInput{
		Owner: owner, BotID: botID, Source: req.Source, MemoryID: req.MemoryID,
		TargetScope: req.TargetScope, TargetScopeID: req.TargetScopeID,
		Reason: req.Reason, OwnerConfirmed: req.OwnerConfirmed,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

type syncNativeMemoryRequest struct {
	ProjectID   int64  `json:"project_id"`
	WorkspaceID *int64 `json:"workspace_id"`
	NativeDir   string `json:"native_dir"`
}

// SyncNativeMemories POST /api/bots/:id/memory-sync-native
// Imports niuniu-agent workspace markdown memory into the project store with
// traceable source_path anchors (idempotent, reversible).
func (h *BotHandler) SyncNativeMemories(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.unifiedSvc(c)
	if !ok {
		return
	}
	if _, err := h.svc.GetBot(c.Request.Context(), owner, botID); err != nil {
		writeBotError(c, err)
		return
	}
	var req syncNativeMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.SyncNative(c.Request.Context(), service.SyncNativeMemoryInput{
		Owner: owner, ProjectID: req.ProjectID, WorkspaceID: req.WorkspaceID, NativeDir: req.NativeDir,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// ListMemoryEvents GET /api/bots/:id/memory-events
func (h *BotHandler) ListMemoryEvents(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	if _, ok := parseBotIDParam(c, "id"); !ok {
		return
	}
	svc, ok := h.unifiedSvc(c)
	if !ok {
		return
	}
	limit := 50
	if v := strings.TrimSpace(c.Query("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	events, err := svc.ListEvents(c.Request.Context(), owner, service.MemoryEventFilter{
		Source:    c.Query("source"),
		EventType: c.Query("event_type"),
		Scope:     c.Query("scope"),
		Limit:     limit,
	})
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, events)
}

// MemoryObservability GET /api/bots/:id/memory-observability
func (h *BotHandler) MemoryObservability(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	if _, ok := parseBotIDParam(c, "id"); !ok {
		return
	}
	svc, ok := h.unifiedSvc(c)
	if !ok {
		return
	}
	stats, err := svc.EventStats(c.Request.Context(), owner)
	if err != nil {
		InternalError(c, err)
		return
	}
	events, err := svc.ListEvents(c.Request.Context(), owner, service.MemoryEventFilter{Limit: 50})
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"stats": stats, "recent_events": events})
}
