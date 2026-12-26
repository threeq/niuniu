// bot_asset_tools.go registers the Bot operational-asset self-modification
// MCP tool. The tool is workspace-scoped: the server derives the Bot and Owner
// from the authenticated MCP workspace token and runs the change through the
// policy gate (locked core/governance rejection, capability checks, field
// whitelist, size/rate limits, concurrency, eval, versioning and audit).
package main

import (
	"context"
	"strconv"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotAssetTools(s *server.MCPServer, api *apiClient, wsid string) {
	s.AddTool(
		mcp.NewTool("bot_asset_self_modify",
			mcp.WithDescription("Update one of this Bot's operational-layer assets. Allowed kinds: soul_learned, skill, sop, "+
				"working_policy, prompt_template, automation_draft, ops_config. Locked assets (soul_core and all governance/security/"+
				"tool/credential/approval/budget/kill-switch/audit controls) can never be changed by the Bot. Changes are versioned, "+
				"audited and rollback-able; attempts to widen permissions, credentials, approvals or budgets are rejected. "+
				"The server derives the change origin from verified workspace/task/trigger provenance (never from arguments); "+
				"changes triggered by external web/IM/email/webhook/tool content are only recorded as pending owner-approved proposals."),
			mcp.WithString("kind", mcp.Description("Asset kind: soul_learned | skill | sop | working_policy | prompt_template | automation_draft | ops_config"), mcp.Required()),
			mcp.WithString("key", mcp.Description("Asset key within the kind (default: default)")),
			mcp.WithString("content", mcp.Description("New asset content"), mcp.Required()),
			mcp.WithString("summary", mcp.Description("Short summary of what changed and why")),
			mcp.WithNumber("base_version", mcp.Description("Optional base version for optimistic concurrency; omit to use current")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			kind, errRes := requireString(args, "kind")
			if errRes != nil {
				return errRes, nil
			}
			content, errRes := requireString(args, "content")
			if errRes != nil {
				return errRes, nil
			}
			patch := map[string]any{"content": content}
			payload := map[string]any{
				"kind":  kind,
				"patch": patch,
			}
			if key, ok := args["key"].(string); ok && key != "" {
				payload["key"] = key
			}
			if summary, ok := args["summary"].(string); ok && summary != "" {
				patch["summary"] = summary
			}
			if base, ok := args["base_version"].(float64); ok && base > 0 {
				payload["base_version"] = int64(base)
			}
			data, err := api.post("/mcp/workspaces/"+wsid+"/bot/assets/modify", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_automation_draft_promote",
			mcp.WithDescription("Promote an automation_draft asset (by asset_id) into a formal Bot automation. "+
				"The draft content must be a JSON object with action_spec and optional name/project_id/schedule_spec/trigger_spec/enabled. "+
				"Promoting the same draft version is idempotent; editing the draft and promoting again updates the formal automation."),
			mcp.WithNumber("asset_id", mcp.Description("automation_draft asset id"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["asset_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("asset_id is required"), nil
			}
			data, err := api.post("/mcp/workspaces/"+wsid+"/bot/assets/"+strconv.FormatInt(int64(raw), 10)+"/promote-automation", map[string]any{})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
