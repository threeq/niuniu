package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// ProjectMemoryResponse is the layered-panel view of a unified project memory
// (memories table), including its project name and derived status.
type ProjectMemoryResponse struct {
	ID             int64   `json:"id"`
	OwnerType      string  `json:"owner_type"`
	OwnerID        int64   `json:"owner_id"`
	ProjectID      *int64  `json:"project_id"`
	ProjectName    string  `json:"project_name"`
	WorkspaceID    *int64  `json:"workspace_id"`
	MemType        string  `json:"mem_type"`
	Title          string  `json:"title"`
	Content        string  `json:"content"`
	Source         string  `json:"source"`
	SourcePath     string  `json:"source_path"`
	Version        int64   `json:"version"`
	SupersededBy   *int64  `json:"superseded_by"`
	PendingReview  bool    `json:"pending_review"`
	StaleReason    string  `json:"stale_reason"`
	Status         string  `json:"status"`
	DeletedAt      *string `json:"deleted_at"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
}

type RunMemoryResponse struct {
	service.RunMemoryContext
	Memories []BotMemoryResponse `json:"memories"`
}

type BotMemoryLayersResponse struct {
	BotID           int64                           `json:"bot_id"`
	GeneratedAt     time.Time                       `json:"generated_at"`
	Layers          []service.MemoryLayerSummary    `json:"layers"`
	BotMemories     []BotMemoryResponse             `json:"bot_memories"`
	ProjectMemories []ProjectMemoryResponse         `json:"project_memories"`
	LearningsFiles  []service.LearningsFile         `json:"learnings_files"`
	Runs            []RunMemoryResponse             `json:"runs"`
	Sessions        []service.SessionMemoryContext  `json:"sessions"`
	AgentNative     service.AgentNativeContext      `json:"agent_native"`
	OtherEngines    []service.OtherEngineMemory     `json:"other_engines"`
}

func toProjectMemoryResponse(entry service.ProjectMemoryEntry) ProjectMemoryResponse {
	m := entry.Memory
	return ProjectMemoryResponse{
		ID:            m.ID,
		OwnerType:     m.OwnerType,
		OwnerID:       m.OwnerID,
		ProjectID:     nullInt64Ptr(m.ProjectID),
		ProjectName:   entry.ProjectName,
		WorkspaceID:   nullInt64Ptr(m.WorkspaceID),
		MemType:       m.MemType,
		Title:         m.Title,
		Content:       m.Content,
		Source:        m.Source,
		SourcePath:    m.SourcePath,
		Version:       m.Version,
		SupersededBy:  nullInt64Ptr(m.SupersededBy),
		PendingReview: m.PendingReview != 0,
		StaleReason:   m.StaleReason,
		Status:        entry.Status,
		DeletedAt:     nullTimePtr(m.DeletedAt),
		CreatedAt:     m.CreatedAt.UTC().Format(tsLayout),
		UpdatedAt:     m.UpdatedAt.UTC().Format(tsLayout),
	}
}

func (h *BotHandler) layersSvc(c *gin.Context) (*service.BotMemoryLayersService, bool) {
	if h.Layers == nil {
		InternalError(c, service.ErrBotMemoryInvalidState)
		return nil, false
	}
	return h.Layers, true
}

// GetMemoryLayers GET /api/bots/:id/memory-layers
// Returns every memory layer belonging to the Bot: four-scope bot memories,
// project memories + .learnings.generated.md, run contexts, agent session
// state, niuniu-agent native memory and other engines' local memory.
func (h *BotHandler) GetMemoryLayers(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.layersSvc(c)
	if !ok {
		return
	}
	snap, err := svc.Snapshot(c.Request.Context(), service.BotMemoryLayersInput{
		Owner: owner,
		BotID: botID,
		Query: c.Query("q"),
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := BotMemoryLayersResponse{
		BotID:          snap.BotID,
		GeneratedAt:    snap.GeneratedAt,
		Layers:         snap.Layers,
		BotMemories:    make([]BotMemoryResponse, 0, len(snap.BotMemories)),
		ProjectMemories: make([]ProjectMemoryResponse, 0, len(snap.ProjectMemories)),
		LearningsFiles: snap.LearningsFiles,
		Runs:           make([]RunMemoryResponse, 0, len(snap.Runs)),
		Sessions:       snap.Sessions,
		AgentNative:    snap.AgentNative,
		OtherEngines:   snap.OtherEngines,
	}
	if resp.LearningsFiles == nil {
		resp.LearningsFiles = []service.LearningsFile{}
	}
	if resp.Sessions == nil {
		resp.Sessions = []service.SessionMemoryContext{}
	}
	if resp.OtherEngines == nil {
		resp.OtherEngines = []service.OtherEngineMemory{}
	}
	byID := make(map[int64]BotMemoryResponse, len(snap.BotMemories))
	for _, m := range snap.BotMemories {
		item := toBotMemoryResponse(m)
		resp.BotMemories = append(resp.BotMemories, item)
		byID[m.ID] = item
	}
	for _, pm := range snap.ProjectMemories {
		resp.ProjectMemories = append(resp.ProjectMemories, toProjectMemoryResponse(pm))
	}
	for _, rc := range snap.Runs {
		runResp := RunMemoryResponse{RunMemoryContext: rc, Memories: make([]BotMemoryResponse, 0, len(rc.MemoryIDs))}
		for _, id := range rc.MemoryIDs {
			if item, found := byID[id]; found {
				runResp.Memories = append(runResp.Memories, item)
			}
		}
		resp.Runs = append(resp.Runs, runResp)
	}
	c.JSON(http.StatusOK, resp)
}

type resetBotMemoryLayerRequest struct {
	Layer       string `json:"layer"`
	Target      string `json:"target"`
	WorkspaceID *int64 `json:"workspace_id"`
	Confirm     bool   `json:"confirm"`
}

// ResetMemoryLayer POST /api/bots/:id/memory-layers/reset
// Clears file-backed session or niuniu-agent native memory with explicit
// confirmation and an immutable audit event.
func (h *BotHandler) ResetMemoryLayer(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.layersSvc(c)
	if !ok {
		return
	}
	var req resetBotMemoryLayerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.Reset(c.Request.Context(), service.ResetBotMemoryLayerInput{
		Owner:       owner,
		BotID:       botID,
		Layer:       req.Layer,
		Target:      req.Target,
		WorkspaceID: req.WorkspaceID,
		Confirm:     req.Confirm,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrBotMemoryResetConfirmRequired):
			RespondError(c, http.StatusBadRequest, "BOT_MEMORY_RESET_CONFIRM_REQUIRED", err.Error())
		case errors.Is(err, service.ErrBotMemoryResetInvalidLayer):
			RespondError(c, http.StatusBadRequest, "BOT_MEMORY_RESET_INVALID_LAYER", err.Error())
		case errors.Is(err, service.ErrBotMemoryResetInvalidTarget):
			RespondError(c, http.StatusBadRequest, "BOT_MEMORY_RESET_INVALID_TARGET", err.Error())
		case errors.Is(err, service.ErrBotMemoryResetInvalidWorkspace):
			RespondError(c, http.StatusBadRequest, "BOT_MEMORY_RESET_INVALID_WORKSPACE", err.Error())
		default:
			writeBotError(c, err)
		}
		return
	}
	if h.Proxy != nil && res.Layer == service.MemoryResetLayerSession &&
		(res.Target == service.MemoryResetTargetAll || res.Target == service.MemoryResetTargetState) {
		for _, wsID := range res.WorkspaceIDs {
			if sess := h.Proxy.GetSession(wsID); sess != nil {
				sess.ClearSession(c.Request.Context())
			}
		}
	}
	c.JSON(http.StatusOK, res)
}
