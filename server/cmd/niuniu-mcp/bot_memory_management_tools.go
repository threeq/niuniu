// bot_memory_management_tools.go exposes Bot memory management to the main
// conversation: list/get/update/delete/restore/retrieve/expire/upkeep and
// version inspection. Memory write/search/supersede automation is owned by the
// Bot memory pipeline; these tools manage existing memories under the server
// management policy gate and Bot-scoped authorization.
package main

import (
	"context"
	"strconv"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotMemoryManagementTools(s *server.MCPServer, api *apiClient, wsid string) {
	base := "/mcp/workspaces/" + wsid + "/bot"

	s.AddTool(
		mcp.NewTool("bot_memory_get",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get one Bot memory by id."),
				mcp.WithNumber("memory_id", mcp.Description("Bot memory id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "memory_id")
			if id <= 0 {
				return mcp.NewToolResultError("memory_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/memories/"+strconv.FormatInt(id, 10), args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_chain",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get the supersede chain for a Bot memory."),
				mcp.WithNumber("memory_id", mcp.Description("Bot memory id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "memory_id")
			if id <= 0 {
				return mcp.NewToolResultError("memory_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/memories/"+strconv.FormatInt(id, 10)+"/chain", args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_retrieve",
			append([]mcp.ToolOption{
				mcp.WithDescription("Retrieve relevant active Bot memories for the given scope slices and query."),
				mcp.WithArray("scopes", mcp.Description("Scope slices to search: [{scope: bot|project|user|run, scope_id}]"), mcp.Required()),
				mcp.WithString("query", mcp.Description("Query text")),
				mcp.WithNumber("limit", mcp.Description("Max hits")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			scopes, ok := args["scopes"]
			if !ok || scopes == nil {
				return mcp.NewToolResultError("scopes is required"), nil
			}
			payload := withMCPControl(map[string]any{"scopes": scopes}, args)
			if v, ok := args["query"].(string); ok && v != "" {
				payload["query"] = v
			}
			if v := optionalIDArg(args, "limit"); v > 0 {
				payload["limit"] = v
			}
			data, err := api.post(withMCPControlQuery(base+"/memory-retrieve", args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_expire",
			append([]mcp.ToolOption{
				mcp.WithDescription("Expire due Bot memories now and return the expired count."),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.post(withMCPControlQuery(base+"/memory-expire", req.GetArguments()), nil)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_upkeep",
			append([]mcp.ToolOption{
				mcp.WithDescription("Run Bot memory upkeep now (expire/merge/dedup/restore). Returns counts, version and audit info."),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.post(withMCPControlQuery(base+"/memory-upkeep/run", req.GetArguments()), nil)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_versions",
			append([]mcp.ToolOption{
				mcp.WithDescription("List Bot memory version history entries (diff/undo candidates)."),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get(withMCPControlQuery(base+"/memory-versions", req.GetArguments()))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_version_get",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get one Bot memory version snapshot by id."),
				mcp.WithNumber("version_id", mcp.Description("Memory version id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "version_id")
			if id <= 0 {
				return mcp.NewToolResultError("version_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/memory-versions/"+strconv.FormatInt(id, 10), args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_version_diff",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get the diff of a Bot memory version against its base version."),
				mcp.WithNumber("version_id", mcp.Description("Memory version id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "version_id")
			if id <= 0 {
				return mcp.NewToolResultError("version_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/memory-versions/"+strconv.FormatInt(id, 10)+"/diff", args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_version_undo",
			append([]mcp.ToolOption{
				mcp.WithDescription("Undo a Bot memory version (revert memory state to the version's before snapshot)."),
				mcp.WithNumber("version_id", mcp.Description("Memory version id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "version_id")
			if id <= 0 {
				return mcp.NewToolResultError("version_id is required"), nil
			}
			data, err := api.post(withMCPControlQuery(base+"/memory-versions/"+strconv.FormatInt(id, 10)+"/undo", args), nil)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
