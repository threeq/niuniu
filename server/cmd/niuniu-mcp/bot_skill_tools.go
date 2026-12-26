// bot_skill_tools.go exposes Bot Skill lifecycle management to the main
// conversation: list/get/create/update/validate/test/enable/disable/versions/
// rollback. All routes derive Bot/Owner from the MCP workspace token and run
// the management policy gate.
package main

import (
	"context"
	"strconv"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotSkillTools(s *server.MCPServer, api *apiClient, wsid string) {
	base := "/mcp/workspaces/" + wsid + "/bot/skills"

	s.AddTool(
		mcp.NewTool("bot_skill_list",
			append([]mcp.ToolOption{
				mcp.WithDescription("List this Bot's Skills (id, key, name, scope, status, version)."),
				mcp.WithString("scope", mcp.Description("Optional filter: bot | project")),
				mcp.WithString("status", mcp.Description("Optional filter: active | disabled | draft")),
				mcp.WithNumber("project_id", mcp.Description("Optional project id filter")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			path := withMCPControlQuery(base, args)
			for _, key := range []string{"scope", "status"} {
				if v, ok := args[key].(string); ok && v != "" {
					path = appendQuery(path, key, v)
				}
			}
			if v := optionalIDArg(args, "project_id"); v > 0 {
				path = appendQuery(path, "project_id", strconv.FormatInt(v, 10))
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_skill_get",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get one Bot Skill by id (content, scope, status, eval config, version)."),
				mcp.WithNumber("skill_id", mcp.Description("Skill id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "skill_id")
			if id <= 0 {
				return mcp.NewToolResultError("skill_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10), args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_skill_create",
			append([]mcp.ToolOption{
				mcp.WithDescription("Create a Bot Skill (versioned asset). Content is validated for capability/injection safety; sensitive values are rejected."),
				mcp.WithString("key", mcp.Description("Skill key (optional; derived when omitted)")),
				mcp.WithString("name", mcp.Description("Display name")),
				mcp.WithString("description", mcp.Description("Short description")),
				mcp.WithString("content", mcp.Description("Skill content / instructions"), mcp.Required()),
				mcp.WithString("scope", mcp.Description("Scope: bot (default) | project")),
				mcp.WithNumber("project_id", mcp.Description("Project id (required when scope=project)")),
				mcp.WithArray("eval_cases", mcp.Description("Optional regression eval cases")),
				mcp.WithBoolean("enabled", mcp.Description("Whether the skill starts active (default true)")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			content, errRes := requireString(args, "content")
			if errRes != nil {
				return errRes, nil
			}
			payload := withMCPControl(map[string]any{"content": content}, args)
			for _, key := range []string{"key", "name", "description", "scope"} {
				if v, ok := args[key].(string); ok && v != "" {
					payload[key] = v
				}
			}
			if v := optionalIDArg(args, "project_id"); v > 0 {
				payload["project_id"] = v
			}
			if v, ok := args["eval_cases"]; ok && v != nil {
				payload["eval_cases"] = v
			}
			if v, ok := args["enabled"].(bool); ok {
				payload["enabled"] = v
			}
			data, err := api.post(withMCPControlQuery(base, args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_skill_update",
			append([]mcp.ToolOption{
				mcp.WithDescription("Update a Bot Skill's content/metadata (new version, audited; previous version kept)."),
				mcp.WithNumber("skill_id", mcp.Description("Skill id"), mcp.Required()),
				mcp.WithString("content", mcp.Description("New content"), mcp.Required()),
				mcp.WithString("name", mcp.Description("New display name")),
				mcp.WithString("description", mcp.Description("New description")),
				mcp.WithString("summary", mcp.Description("Short change summary")),
				mcp.WithNumber("base_version", mcp.Description("Base version for optimistic concurrency")),
				mcp.WithArray("eval_cases", mcp.Description("Optional regression eval cases")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "skill_id")
			if id <= 0 {
				return mcp.NewToolResultError("skill_id is required"), nil
			}
			content, errRes := requireString(args, "content")
			if errRes != nil {
				return errRes, nil
			}
			payload := withMCPControl(map[string]any{"content": content}, args)
			for _, key := range []string{"name", "description", "summary"} {
				if v, ok := args[key].(string); ok && v != "" {
					payload[key] = v
				}
			}
			if v := optionalIDArg(args, "base_version"); v > 0 {
				payload["base_version"] = v
			}
			if v, ok := args["eval_cases"]; ok && v != nil {
				payload["eval_cases"] = v
			}
			data, err := api.patch(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10), args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_skill_validate",
			append([]mcp.ToolOption{
				mcp.WithDescription("Validate a Bot Skill (optionally a candidate content) without saving."),
				mcp.WithNumber("skill_id", mcp.Description("Skill id"), mcp.Required()),
				mcp.WithString("content", mcp.Description("Optional candidate content to validate instead of stored content")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "skill_id")
			if id <= 0 {
				return mcp.NewToolResultError("skill_id is required"), nil
			}
			payload := withMCPControl(map[string]any{}, args)
			if v, ok := args["content"].(string); ok && v != "" {
				payload["content"] = v
			}
			data, err := api.post(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+"/validate", args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_skill_test",
			append([]mcp.ToolOption{
				mcp.WithDescription("Run a Bot Skill test/eval with optional input and candidate content."),
				mcp.WithNumber("skill_id", mcp.Description("Skill id"), mcp.Required()),
				mcp.WithString("content", mcp.Description("Optional candidate content to test")),
				mcp.WithObject("input", mcp.Description("Template input variables for the test render")),
				mcp.WithArray("eval_cases", mcp.Description("Optional eval cases")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "skill_id")
			if id <= 0 {
				return mcp.NewToolResultError("skill_id is required"), nil
			}
			payload := withMCPControl(map[string]any{}, args)
			if v, ok := args["content"].(string); ok && v != "" {
				payload["content"] = v
			}
			if v, ok := args["input"]; ok && v != nil {
				payload["input"] = v
			}
			if v, ok := args["eval_cases"]; ok && v != nil {
				payload["eval_cases"] = v
			}
			data, err := api.post(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+"/test", args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	for _, spec := range []struct {
		name string
		path string
		verb string
	}{
		{"bot_skill_enable", "/enable", "enable"},
		{"bot_skill_disable", "/disable", "disable"},
	} {
		s.AddTool(
			mcp.NewTool(spec.name,
				append([]mcp.ToolOption{
					mcp.WithDescription("Enable or disable a Bot Skill (action: " + spec.verb + ")."),
					mcp.WithNumber("skill_id", mcp.Description("Skill id"), mcp.Required()),
				}, mcpManagementControlToolOptions()...)...,
			),
			func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := req.GetArguments()
				id := optionalIDArg(args, "skill_id")
				if id <= 0 {
					return mcp.NewToolResultError("skill_id is required"), nil
				}
				data, err := api.post(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+spec.path, args), nil)
				if err != nil {
					return mcp.NewToolResultError(err.Error()), nil
				}
				return mcp.NewToolResultText(string(data)), nil
			},
		)
	}

	s.AddTool(
		mcp.NewTool("bot_skill_versions",
			append([]mcp.ToolOption{
				mcp.WithDescription("List version history of a Bot Skill."),
				mcp.WithNumber("skill_id", mcp.Description("Skill id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "skill_id")
			if id <= 0 {
				return mcp.NewToolResultError("skill_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+"/versions", args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_skill_rollback",
			append([]mcp.ToolOption{
				mcp.WithDescription("Roll a Bot Skill back to an earlier applied version (creates a new version; audited)."),
				mcp.WithNumber("skill_id", mcp.Description("Skill id"), mcp.Required()),
				mcp.WithNumber("version", mcp.Description("Target applied version number"), mcp.Required()),
				mcp.WithString("summary", mcp.Description("Optional rollback summary")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "skill_id")
			version := optionalIDArg(args, "version")
			if id <= 0 || version <= 0 {
				return mcp.NewToolResultError("skill_id and version are required"), nil
			}
			payload := withMCPControl(map[string]any{"version": version}, args)
			if v, ok := args["summary"].(string); ok && v != "" {
				payload["summary"] = v
			}
			data, err := api.post(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+"/rollback", args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
