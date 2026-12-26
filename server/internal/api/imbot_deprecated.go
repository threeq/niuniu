package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// ErrorCodeProjectIMDeprecated is returned by the retired project-level IM
// configuration/routing APIs (IM convergence task #28). The Bot-first model
// keeps Owner-level channel connections and Bot-level chat bindings; callers
// should migrate to the replacement endpoints listed in the migration payload.
const ErrorCodeProjectIMDeprecated = "PROJECT_IM_API_DEPRECATED"

// projectIMMigrationGuidance is the machine-readable migration pointer attached
// to every deprecated project-level IM response.
func projectIMMigrationGuidance(replacement string) gin.H {
	g := gin.H{
		"model":             "bot-first",
		"channels":          "/api/imbot/channels",
		"chat_requests":     "/api/imbot/chat-requests",
		"bindings":          "/api/bots/:id/im/bindings",
		"onboarding_tokens": "/api/imbot/onboarding-tokens",
		"docs":              "docs/operations/bot-runbook.md",
	}
	if replacement != "" {
		g["replacement"] = replacement
	}
	return g
}

// ProjectIMDeprecated is the handler for retired project-level IM management,
// routing and MCP endpoints. It fails closed with HTTP 410 and migration
// guidance instead of mutating legacy project-scoped state.
func (h *IMBotHandler) ProjectIMDeprecated(c *gin.Context) {
	RespondErrorWithDetails(c, http.StatusGone, ErrorCodeProjectIMDeprecated,
		"项目级 IM 配置/路由 API 已下线（Bot-first 收敛）。请在 Owner 设置管理渠道连接，在 Bot 的「连接 / IM」页管理会话绑定。",
		projectIMMigrationGuidance(""))
}

// LegacyOwnerChatDeprecated is the handler for the retired owner-level
// chat→project routing mutations (approve/reassign/patch/delete). Legacy
// project-routed chats are migrated to Bot bindings; new admissions go through
// the chat-request approval flow.
func (h *IMBotHandler) LegacyOwnerChatDeprecated(c *gin.Context) {
	RespondErrorWithDetails(c, http.StatusGone, ErrorCodeProjectIMDeprecated,
		"旧项目级聊天路由 API 已下线（chat→project 路由已收敛为 Bot 绑定）。请通过 /api/imbot/chat-requests 审批并指定 Bot。",
		projectIMMigrationGuidance("/api/imbot/chat-requests"))
}

// MCPProjectIMDeprecated is the MCP-facing variant of ProjectIMDeprecated; the
// envelope stays JSON so the MCP client surfaces the migration guidance.
func (h *IMBotHandler) MCPProjectIMDeprecated(c *gin.Context) {
	RespondErrorWithDetails(c, http.StatusGone, ErrorCodeProjectIMDeprecated,
		"项目级 IM MCP 工具已下线；请使用 Bot-first 绑定/渠道 API（/api/bots/:id/im/bindings、/api/imbot/channels）或 Owner 设置页面。",
		projectIMMigrationGuidance(""))
}
