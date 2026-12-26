package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

func (h *BotHandler) memoryHubSvc(c *gin.Context) (*service.BotMemoryHubService, bool) {
	if h.Hub == nil {
		InternalError(c, errors.New("bot memory hub service is unavailable"))
		return nil, false
	}
	return h.Hub, true
}

func parseOptionalPositiveInt64Query(c *gin.Context, name string) (*int64, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		BadRequest(c, "invalid "+name)
		return nil, false
	}
	return &id, true
}

func parseBotMemoryHubQuery(c *gin.Context) (service.BotMemoryHubQuery, bool) {
	workspaceID, ok := parseOptionalPositiveInt64Query(c, "workspace_id")
	if !ok {
		return service.BotMemoryHubQuery{}, false
	}
	projectID, ok := parseOptionalPositiveInt64Query(c, "project_id")
	if !ok {
		return service.BotMemoryHubQuery{}, false
	}
	runID, ok := parseOptionalPositiveInt64Query(c, "run_id")
	if !ok {
		return service.BotMemoryHubQuery{}, false
	}
	return service.BotMemoryHubQuery{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		RunID:       runID,
		Query:       strings.TrimSpace(c.Query("q")),
	}, true
}

// GetMemoryOverview GET /api/bots/:id/memory/overview
func (h *BotHandler) GetMemoryOverview(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memoryHubSvc(c)
	if !ok {
		return
	}
	in, ok := parseBotMemoryHubQuery(c)
	if !ok {
		return
	}
	overview, err := svc.Overview(c.Request.Context(), owner, botID, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, overview)
}

// GetSessionMemory GET /api/bots/:id/memory/session
func (h *BotHandler) GetSessionMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memoryHubSvc(c)
	if !ok {
		return
	}
	workspaceID, ok := parseOptionalPositiveInt64Query(c, "workspace_id")
	if !ok {
		return
	}
	payload, err := svc.SessionMemory(c.Request.Context(), owner, botID, service.BotMemoryHubQuery{WorkspaceID: workspaceID})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, payload)
}

type resetBotSessionMemoryRequest struct {
	WorkspaceID *int64   `json:"workspace_id"`
	Targets     []string `json:"targets"`
	Confirm     bool     `json:"confirm"`
}

// ResetSessionMemory POST /api/bots/:id/memory/session/reset
func (h *BotHandler) ResetSessionMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memoryHubSvc(c)
	if !ok {
		return
	}
	var req resetBotSessionMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.ResetSessionMemory(c.Request.Context(), service.ResetBotSessionMemoryInput{
		Owner:       owner,
		BotID:       botID,
		WorkspaceID: req.WorkspaceID,
		Targets:     req.Targets,
		Confirm:     req.Confirm,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// GetAgentNativeMemory GET /api/bots/:id/memory/agent-native
func (h *BotHandler) GetAgentNativeMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memoryHubSvc(c)
	if !ok {
		return
	}
	in, ok := parseBotMemoryHubQuery(c)
	if !ok {
		return
	}
	payload, err := svc.AgentNativeMemory(c.Request.Context(), owner, botID, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, payload)
}

type deleteBotAgentMemoryRequest struct {
	WorkspaceID *int64 `json:"workspace_id"`
	Layer       string `json:"layer"`
	ID          string `json:"id"`
	Confirm     bool   `json:"confirm"`
}

// DeleteAgentNativeMemory POST /api/bots/:id/memory/agent-native/delete
func (h *BotHandler) DeleteAgentNativeMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memoryHubSvc(c)
	if !ok {
		return
	}
	var req deleteBotAgentMemoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.DeleteAgentMemory(c.Request.Context(), service.DeleteBotAgentMemoryInput{
		Owner:       owner,
		BotID:       botID,
		WorkspaceID: req.WorkspaceID,
		Layer:       req.Layer,
		ID:          req.ID,
		Confirm:     req.Confirm,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// GetLocalMemory GET /api/bots/:id/memory/local
func (h *BotHandler) GetLocalMemory(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memoryHubSvc(c)
	if !ok {
		return
	}
	in, ok := parseBotMemoryHubQuery(c)
	if !ok {
		return
	}
	payload, err := svc.LocalMemory(c.Request.Context(), owner, botID, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, payload)
}

// GetProjectMemoryContext GET /api/bots/:id/memory/project
func (h *BotHandler) GetProjectMemoryContext(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.memoryHubSvc(c)
	if !ok {
		return
	}
	in, ok := parseBotMemoryHubQuery(c)
	if !ok {
		return
	}
	payload, err := svc.ProjectMemoryContext(c.Request.Context(), owner, botID, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, payload)
}
