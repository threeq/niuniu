package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot task DAG scheduling endpoints (task #54): dependency edits, subtree
// cancellation, retry, and plan status. MCP handlers resolve Owner/Bot from
// the authenticated workspace token and require the Bot main conversation.

type updateTaskDependenciesRequest struct {
	DependsOn *[]int64 `json:"depends_on"`
	OnFailure *string  `json:"on_failure"`
}

func toBotTaskDependencyViews(deps []store.SessionDependency) []service.BotTaskDependencyView {
	out := make([]service.BotTaskDependencyView, 0, len(deps))
	for _, d := range deps {
		out = append(out, service.BotTaskDependencyView{
			ID: d.ID, TaskID: d.SessionID, DependsOnTaskID: d.DependsOnSessionID, OnFailure: d.OnFailure,
		})
	}
	return out
}

// BotTaskDependenciesResponse is returned by dependency update endpoints.
type BotTaskDependenciesResponse struct {
	Task      BotTaskResponse                 `json:"task"`
	DependsOn []service.BotTaskDependencyView `json:"depends_on"`
}

// BotTaskRetryResponse is returned by retry endpoints. Run is nil when the
// task is still blocked on dependencies or deferred by concurrency limits.
type BotTaskRetryResponse struct {
	Task BotTaskResponse `json:"task"`
	Run  *BotRunResponse `json:"run,omitempty"`
}

func (h *BotHandler) updateTaskDependencies(ctx *gin.Context, owner service.OwnerRef, botID, taskID int64) {
	var req updateTaskDependenciesRequest
	if ctx.Request.ContentLength != 0 {
		if err := ctx.ShouldBindJSON(&req); err != nil {
			BadRequest(ctx, err.Error())
			return
		}
	}
	in := service.UpdateBotTaskDependenciesInput{OnFailure: req.OnFailure, CreatedBy: "main"}
	if req.DependsOn != nil {
		in.SetDependsOn = true
		in.DependsOn = *req.DependsOn
	}
	task, deps, err := h.svc.UpdateBotTaskDependencies(ctx.Request.Context(), owner, botID, taskID, in)
	if err != nil {
		writeBotError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, BotTaskDependenciesResponse{
		Task:      h.taskResponse(ctx.Request.Context(), task),
		DependsOn: toBotTaskDependencyViews(deps),
	})
}

// UpdateTaskDependencies POST /api/bots/:id/sessions/:sessionId/dependencies
func (h *BotHandler) UpdateTaskDependencies(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	h.updateTaskDependencies(c, owner, botID, taskID)
}

// MCPBotUpdateTaskDependencies POST /mcp/sessions/:id/bot/tasks/:taskId/dependencies
func (h *BotHandler) MCPBotUpdateTaskDependencies(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	h.updateTaskDependencies(c, owner, bot.ID, taskID)
}

func (h *BotHandler) retryTask(ctx *gin.Context, owner service.OwnerRef, botID, taskID int64) {
	task, run, err := h.svc.RetryBotTask(ctx.Request.Context(), owner, botID, taskID)
	if err != nil {
		writeBotError(ctx, err)
		return
	}
	resp := BotTaskRetryResponse{Task: h.taskResponse(ctx.Request.Context(), task)}
	if run != nil {
		r := toBotRunResponse(*run)
		resp.Run = &r
	}
	ctx.JSON(http.StatusOK, resp)
}

// RetryTask POST /api/bots/:id/sessions/:sessionId/retry
func (h *BotHandler) RetryTask(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	h.retryTask(c, owner, botID, taskID)
}

// MCPBotRetryTask POST /mcp/sessions/:id/bot/tasks/:taskId/retry
func (h *BotHandler) MCPBotRetryTask(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	h.retryTask(c, owner, bot.ID, taskID)
}

func (h *BotHandler) cancelTaskSubtree(ctx *gin.Context, owner service.OwnerRef, botID, taskID int64) {
	res, err := h.svc.CancelBotTaskSubtree(ctx.Request.Context(), owner, botID, taskID)
	if err != nil {
		writeBotError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, res)
}

// CancelTaskSubtree POST /api/bots/:id/sessions/:sessionId/cancel-subtree
func (h *BotHandler) CancelTaskSubtree(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	h.cancelTaskSubtree(c, owner, botID, taskID)
}

// MCPBotCancelTaskSubtree POST /mcp/sessions/:id/bot/tasks/:taskId/cancel-subtree
func (h *BotHandler) MCPBotCancelTaskSubtree(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	h.cancelTaskSubtree(c, owner, bot.ID, taskID)
}

func parseOptionalPositiveQueryID(c *gin.Context, key string) (*int64, bool) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return nil, true
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		BadRequest(c, key+" must be a positive integer")
		return nil, false
	}
	return &v, true
}

func (h *BotHandler) taskPlanStatus(ctx *gin.Context, owner service.OwnerRef, botID int64, focus *int64) {
	plan, err := h.svc.GetBotTaskPlanStatus(ctx.Request.Context(), owner, botID, focus)
	if err != nil {
		writeBotError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, plan)
}

// GetTaskPlan GET /api/bots/:id/task-plan?session_id=
func (h *BotHandler) GetTaskPlan(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	focus, ok := parseOptionalPositiveQueryID(c, "session_id")
	if !ok {
		return
	}
	h.taskPlanStatus(c, owner, botID, focus)
}

// MCPBotTaskPlanStatus GET /mcp/sessions/:id/bot/task-plan?session_id=
func (h *BotHandler) MCPBotTaskPlanStatus(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	owner, bot, _, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	focus, ok := parseOptionalPositiveQueryID(c, "session_id")
	if !ok {
		return
	}
	h.taskPlanStatus(c, owner, bot.ID, focus)
}
