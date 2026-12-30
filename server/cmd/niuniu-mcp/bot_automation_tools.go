// bot_automation_tools.go exposes the Bot automation management tools to the
// main conversation: CRUD, enable/disable, manual trigger and run inspection.
// Every call hits the session-scoped server routes which derive Bot/Owner
// from the MCP token and run the management policy gate.
package main

import (
	"context"
	"strconv"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotAutomationTools(s *server.MCPServer, api *apiClient, wsid string) {
	base := "/mcp/sessions/" + wsid + "/bot/automations"

	s.AddTool(
		mcp.NewTool("bot_automation_list",
			append([]mcp.ToolOption{
				mcp.WithDescription("List this Bot's automations (id, name, specs, enabled, next/last run). Use before updating/enabling/disabling/triggering an automation."),
				mcp.WithBoolean("enabled", mcp.Description("Optional filter: true=enabled only, false=disabled only")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			path := withMCPControlQuery(base, args)
			if v, ok := args["enabled"].(bool); ok {
				path = appendQuery(path, "enabled", strconv.FormatBool(v))
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_automation_get",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get one Bot automation by id, including schedule/trigger/action specs and run timing."),
				mcp.WithNumber("automation_id", mcp.Description("Automation id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "automation_id")
			if id <= 0 {
				return mcp.NewToolResultError("automation_id is required"), nil
			}
			data, err := api.get(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10), args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_automation_create",
			append([]mcp.ToolOption{
				mcp.WithDescription("Create a Bot automation. Provide action_spec (required, e.g. {\"type\":\"create_task\",\"title\":\"...\",\"description\":\"...\"} or {\"type\":\"send_main_message\",\"message\":\"...\"}), plus schedule_spec (e.g. {\"type\":\"daily\",\"time\":\"09:00\"}) and/or trigger_spec (e.g. {\"type\":\"event\",\"events\":[\"session.created\",\"git.push\"]})."),
				mcp.WithString("name", mcp.Description("Automation name"), mcp.Required()),
				mcp.WithObject("schedule_spec", mcp.Description("Schedule spec object: {type: hourly|daily|weekdays|weekly|cron|rrule, ...}")),
				mcp.WithObject("trigger_spec", mcp.Description("Trigger spec object: {type: event|webhook|manual|all, events?, categories?, project_id?, session_id?}")),
				mcp.WithObject("action_spec", mcp.Description("Action spec object: {type: create_task|send_main_message|send_im_message|send_im_notification|send_im_approval|call_skill|call_connector|update_ops_draft, ...}")),
				mcp.WithNumber("project_id", mcp.Description("Optional project id to bind this automation to")),
				mcp.WithBoolean("enabled", mcp.Description("Whether the automation is enabled on creation (default true)")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			name, errRes := requireString(args, "name")
			if errRes != nil {
				return errRes, nil
			}
			payload := withMCPControl(map[string]any{"name": name}, args)
			if v := optionalIDArg(args, "project_id"); v > 0 {
				payload["project_id"] = v
			}
			for _, key := range []string{"schedule_spec", "trigger_spec", "action_spec"} {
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
		mcp.NewTool("bot_automation_update",
			append([]mcp.ToolOption{
				mcp.WithDescription("Update a Bot automation. Only provided fields change; specs are replaced wholesale when supplied."),
				mcp.WithNumber("automation_id", mcp.Description("Automation id"), mcp.Required()),
				mcp.WithString("name", mcp.Description("New name")),
				mcp.WithObject("schedule_spec", mcp.Description("New schedule spec object")),
				mcp.WithObject("trigger_spec", mcp.Description("New trigger spec object")),
				mcp.WithObject("action_spec", mcp.Description("New action spec object")),
				mcp.WithNumber("project_id", mcp.Description("New project id to bind")),
				mcp.WithBoolean("clear_project", mcp.Description("Set true to clear the bound project")),
				mcp.WithBoolean("enabled", mcp.Description("Enable/disable flag")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "automation_id")
			if id <= 0 {
				return mcp.NewToolResultError("automation_id is required"), nil
			}
			payload := withMCPControl(map[string]any{}, args)
			if v, ok := args["name"].(string); ok && v != "" {
				payload["name"] = v
			}
			for _, key := range []string{"schedule_spec", "trigger_spec", "action_spec"} {
				if v, ok := args[key]; ok && v != nil {
					payload[key] = v
				}
			}
			if v := optionalIDArg(args, "project_id"); v > 0 {
				payload["project_id"] = v
			}
			if v, ok := args["clear_project"].(bool); ok && v {
				payload["clear_project"] = true
			}
			if v, ok := args["enabled"].(bool); ok {
				payload["enabled"] = v
			}
			data, err := api.patch(withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10), args), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_automation_delete",
			append([]mcp.ToolOption{
				mcp.WithDescription("Delete a Bot automation by id. This is irreversible; confirm with the user first."),
				mcp.WithNumber("automation_id", mcp.Description("Automation id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "automation_id")
			if id <= 0 {
				return mcp.NewToolResultError("automation_id is required"), nil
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
		{"bot_automation_enable", "/enable", "enable"},
		{"bot_automation_disable", "/disable", "disable"},
	} {
		s.AddTool(
			mcp.NewTool(spec.name,
				append([]mcp.ToolOption{
					mcp.WithDescription("Enable or disable a Bot automation (action: " + spec.verb + ")."),
					mcp.WithNumber("automation_id", mcp.Description("Automation id"), mcp.Required()),
				}, mcpManagementControlToolOptions()...)...,
			),
			func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := req.GetArguments()
				id := optionalIDArg(args, "automation_id")
				if id <= 0 {
					return mcp.NewToolResultError("automation_id is required"), nil
				}
				path := withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+spec.path, args)
				data, err := api.post(path, nil)
				if err != nil {
					return mcp.NewToolResultError(err.Error()), nil
				}
				return mcp.NewToolResultText(string(data)), nil
			},
		)
	}

	s.AddTool(
		mcp.NewTool("bot_automation_trigger",
			append([]mcp.ToolOption{
				mcp.WithDescription("Manually trigger a Bot automation now. Returns the automation run (status/error/hint) and any created task."),
				mcp.WithNumber("automation_id", mcp.Description("Automation id"), mcp.Required()),
				mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key to deduplicate repeated triggers")),
				mcp.WithObject("payload", mcp.Description("Optional event payload available to templates as {{payload.*}}")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "automation_id")
			if id <= 0 {
				return mcp.NewToolResultError("automation_id is required"), nil
			}
			payload := withMCPControl(map[string]any{}, args)
			if v, ok := args["idempotency_key"].(string); ok && v != "" {
				payload["idempotency_key"] = v
			}
			if v, ok := args["payload"]; ok && v != nil {
				payload["payload"] = v
			}
			path := withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+"/trigger", args)
			data, err := api.post(path, payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_automation_runs",
			append([]mcp.ToolOption{
				mcp.WithDescription("List recent runs of a Bot automation (newest first) to troubleshoot failures: status, error, hint, task, cost, trigger."),
				mcp.WithNumber("automation_id", mcp.Description("Automation id"), mcp.Required()),
				mcp.WithString("status", mcp.Description("Optional status filter: success | failed | blocked | skipped")),
				mcp.WithNumber("limit", mcp.Description("Max runs to return (default 50, max 200)")),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "automation_id")
			if id <= 0 {
				return mcp.NewToolResultError("automation_id is required"), nil
			}
			path := withMCPControlQuery(base+"/"+strconv.FormatInt(id, 10)+"/runs", args)
			if v, ok := args["status"].(string); ok && v != "" {
				path = appendQuery(path, "status", v)
			}
			if v := optionalIDArg(args, "limit"); v > 0 {
				path = appendQuery(path, "limit", strconv.FormatInt(v, 10))
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_automation_run_get",
			append([]mcp.ToolOption{
				mcp.WithDescription("Get one automation run by id for troubleshooting (status, error, hint, details)."),
				mcp.WithNumber("automation_id", mcp.Description("Automation id"), mcp.Required()),
				mcp.WithNumber("run_id", mcp.Description("Run id"), mcp.Required()),
			}, mcpManagementControlToolOptions()...)...,
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id := optionalIDArg(args, "automation_id")
			runID := optionalIDArg(args, "run_id")
			if id <= 0 || runID <= 0 {
				return mcp.NewToolResultError("automation_id and run_id are required"), nil
			}
			path := base + "/" + strconv.FormatInt(id, 10) + "/runs/" + strconv.FormatInt(runID, 10)
			data, err := api.get(withMCPControlQuery(path, args))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
