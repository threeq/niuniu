package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// MCPBotOverview GET /mcp/workspaces/:id/bot/overview
// One-call snapshot of the Bot: profile, linked project progress, tasks, runs,
// automations and safety state. Exists to avoid dozens of per-resource MCP
// calls from the main conversation.
func (h *BotHandler) MCPBotOverview(c *gin.Context) {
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
	overview, err := h.svc.GetBotOverview(c.Request.Context(), owner, bot.ID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, overview)
}

// MCPBotProjectProgress GET /mcp/workspaces/:id/bot/project-progress
// Detailed progress for one linked project (columns/counts/open + recent and
// active issues). Accepts project_id or project_name, plus optional limits.
func (h *BotHandler) MCPBotProjectProgress(c *gin.Context) {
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
	var projectID int64
	if raw := strings.TrimSpace(c.Query("project_id")); raw != "" {
		id, perr := strconv.ParseInt(raw, 10, 64)
		if perr != nil || id <= 0 {
			BadRequest(c, "invalid project_id")
			return
		}
		projectID = id
	} else if name := strings.TrimSpace(c.Query("project_name")); name != "" {
		id, rerr := h.resolveBotProjectByName(c.Request.Context(), owner, bot.ID, name)
		if rerr != nil {
			writeBotError(c, rerr)
			return
		}
		projectID = id
	} else {
		BadRequest(c, "project_id or project_name is required")
		return
	}
	activeLimit := 0
	if raw := strings.TrimSpace(c.Query("active_limit")); raw != "" {
		if v, perr := strconv.Atoi(raw); perr == nil && v > 0 {
			activeLimit = v
		}
	}
	recentLimit := 0
	if raw := strings.TrimSpace(c.Query("recent_limit")); raw != "" {
		if v, perr := strconv.Atoi(raw); perr == nil && v > 0 {
			recentLimit = v
		}
	}
	progress, err := h.svc.GetBotProjectProgress(c.Request.Context(), owner, bot.ID, projectID, activeLimit, recentLimit)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, progress)
}
