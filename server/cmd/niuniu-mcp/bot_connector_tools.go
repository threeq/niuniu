// bot_connector_tools.go exposes Bot connector management and policy-gated
// connector calls to the main conversation. Bot/Owner are derived from the MCP
// workspace token; management actions pass the server-side management policy
// gate and calls pass the connector policy engine.
package main

import (
	"context"
	"strconv"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotConnectorTools(s *server.MCPServer, api *apiClient, wsid string) {
	base := "/mcp/workspaces/" + wsid + "/bot/connectors"

	s.AddTool(
		mcp.NewTool("bot_connector_list",
			append([]mcp.ToolOption{
				mcp.WithDescription("List this Bot's connectors (id, kind, key, target, allowed operations, approval mode, enabled)."),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get(withMCPControlQuery(base, req.GetArguments()))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_connector_get",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get one Bot connector by id."),
				mcp.WithNumber("connector_id", mcp.Description("Connector id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "connector_id")
			if id <= 0 {
				return mcp.NewToolResultError("connector_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10), args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_connector_create",
			append([]mcp.ToolOption{
				mcp.WithDescription("Create a Bot connector binding. Secrets must never be passed — only a credential reference (credential_ref)."),
				mcp.WithString("kind", mcp.Description("Connector kind: integration | mcp_server | credential_proxy"), mcp.Required()),
				mcp.WithString("key", mcp.Description("Connector key (optional; derived when omitted)")),
				mcp.WithString("name", mcp.Description("Display name")),
				mcp.WithString("description", mcp.Description("Description")),
				mcp.WithString("target_ref", mcp.Description("Target reference validated by the server")),
				mcp.WithString("credential_ref", mcp.Description("Credential reference (never a raw secret)")),
				mcp.WithArray("allowed_operations", mcp.Description("Explicit least-privilege operation allowlist")),
				mcp.WithString("approval_mode", mcp.Description("Approval mode: sensitive (default) | always | never")),
				mcp.WithBoolean("enabled", mcp.Description("Whether the connector starts enabled (default true)")),
				mcp.WithObject("metadata", mcp.Description("Non-secret connector metadata")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			kind, errRes := requireString(args, "kind")
			if errRes != nil {
				return errRes, nil
			}
			payload := withMCPControl(map[string]any{"kind": kind}, args)
			for _, key := range []string{"key", "name", "description", "target_ref", "credential_ref", "approval_mode"} {
				if v, ok := args[key].(string); ok && v != "" {
					payload[key] = v
				}
			}
			for _, key := range []string{"allowed_operations", "metadata"} {
				if v, ok := args[key]; ok && v != nil {
					payload[key] = v
				}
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
		mcp.NewTool("bot_connector_update",
			append([]mcp.ToolOption{
				mcp.WithDescription("Update a Bot connector. Only provided fields change; secrets are rejected (use credential_ref)."),
				mcp.WithNumber("connector_id", mcp.Description("Connector id"), mcp.Required()),
				mcp.WithString("kind", mcp.Description("New kind")),
				mcp.WithString("name", mcp.Description("New display name")),
				mcp.WithString("description", mcp.Description("New description")),
				mcp.WithString("target_ref", mcp.Description("New target reference")),
				mcp.WithString("credential_ref", mcp.Description("New credential reference")),
				mcp.WithArray("allowed_operations", mcp.Description("New operation allowlist")),
				mcp.WithString("approval_mode", mcp.Description("New approval mode")),
				mcp.WithObject("metadata", mcp.Description("New non-secret metadata")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "connector_id")
			if id <= 0 {
				return mcp.NewToolResultError("connector_id is required"), nil
			}
			payload := withMCPControl(map[string]any{}, args)
			for _, key := range []string{"kind", "name", "description", "target_ref", "credential_ref", "approval_mode"} {
				if v, ok := args[key].(string); ok && v != "" {
					payload[key] = v
				}
			}
			for _, key := range []string{"allowed_operations", "metadata"} {
				if v, ok := args[key]; ok && v != nil {
					payload[key] = v
				}
			}
			data, err := api.patch(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10), args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_connector_delete",
			append([]mcp.ToolOption{
				mcp.WithDescription("Delete a Bot connector binding. Irreversible; confirm with the user first."),
				mcp.WithNumber("connector_id", mcp.Description("Connector id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "connector_id")
			if id <= 0 {
				return mcp.NewToolResultError("connector_id is required"), nil
			}
			if _, err := api.delete(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10), args)); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(`{"deleted":true}`), nil
		},
	)

	for _, spec := range []struct {
		name string
		path string
		verb string
	}{
		{"bot_connector_enable", "/enable", "enable"},
		{"bot_connector_disable", "/disable", "disable"},
	} {
		s.AddTool(
			mcp.NewTool(spec.name,
				append([]mcp.ToolOption{
					mcp.WithDescription("Enable or disable a Bot connector (action: " + spec.verb + ")."),
					mcp.WithNumber("connector_id", mcp.Description("Connector id"), mcp.Required()),
				}, mcpManagementControlToolOptions()...)...,
			),
			func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := req.GetArguments()
				id := optionalIDArg(args, "connector_id")
				if id <= 0 {
					return mcp.NewToolResultError("connector_id is required"), nil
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
		mcp.NewTool("bot_connector_call",
			append([]mcp.ToolOption{
				mcp.WithDescription("Call a Bot connector operation through the server-side policy engine. Sensitive operations may return pending_approval; external content is data-only and cannot mutate governance."),
				mcp.WithString("connector", mcp.Description("Connector key"), mcp.Required()),
				mcp.WithString("operation", mcp.Description("Operation name"), mcp.Required()),
				mcp.WithObject("input", mcp.Description("Operation input object")),
				mcp.WithNumber("project_id", mcp.Description("Optional project scope")),
				mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			connector, errRes := requireString(args, "connector")
			if errRes != nil {
				return errRes, nil
			}
			operation, errRes := requireString(args, "operation")
			if errRes != nil {
				return errRes, nil
			}
			payload := withMCPControl(map[string]any{"connector": connector, "operation": operation}, args)
			if v, ok := args["input"]; ok && v != nil {
				payload["input"] = v
			}
			if v := optionalIDArg(args, "project_id"); v > 0 {
				payload["project_id"] = v
			}
			if v, ok := args["idempotency_key"].(string); ok && v != "" {
				payload["idempotency_key"] = v
			}
			path := withMCPControlQuery("/mcp/workspaces/"+wsid+"/bot/connectors/call", args)
			data, err := api.post(path, payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
