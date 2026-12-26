// bot_overview_tools.go exposes compact, aggregated Bot queries so the main
// conversation answers status/progress questions in one MCP call instead of
// fanning out across projects, columns, issues, tasks, runs and automations.
package main

import (
	"context"
	"net/url"
	"strconv"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotOverviewTools(s *server.MCPServer, api *apiClient, wsid string) {
	s.AddTool(
		mcp.NewTool("bot_overview",
			mcp.WithDescription("One-call snapshot of this Bot: profile/settings, all linked projects with development progress "+
				"(column counts, open/completed issues, active and recent issues, workspace counts), task summary + recent tasks, "+
				"run summary + recent runs, automation summary and kill-switch state. "+
				"Use this FIRST for any 'how is the Bot / project doing / current progress / what's pending' question; "+
				"it replaces many separate project/issue/task/run queries."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get("/mcp/workspaces/" + wsid + "/bot/overview")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_project_progress",
			mcp.WithDescription("Detailed development progress for one Bot-linked project: issues per board column, counts by lifecycle/exec status/type, "+
				"workspace counts, active (not completed) issues and recently updated issues. Use after bot_overview only when deeper detail for a single project is needed."),
			mcp.WithNumber("project_id", mcp.Description("Project id (from bot_overview/bot_project_list)")),
			mcp.WithString("project_name", mcp.Description("Project name (resolved among the Bot's linked projects); used when project_id is omitted")),
			mcp.WithNumber("active_limit", mcp.Description("Max active issues to return (default 20, max 100)")),
			mcp.WithNumber("recent_limit", mcp.Description("Max recently updated issues to return (default 10, max 50)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			q := url.Values{}
			if v, ok := args["project_id"].(float64); ok && v > 0 {
				q.Set("project_id", strconv.FormatInt(int64(v), 10))
			}
			if v, ok := args["project_name"].(string); ok && v != "" {
				q.Set("project_name", v)
			}
			if q.Get("project_id") == "" && q.Get("project_name") == "" {
				return mcp.NewToolResultError("project_id or project_name is required"), nil
			}
			if v, ok := args["active_limit"].(float64); ok && v > 0 {
				q.Set("active_limit", strconv.FormatInt(int64(v), 10))
			}
			if v, ok := args["recent_limit"].(float64); ok && v > 0 {
				q.Set("recent_limit", strconv.FormatInt(int64(v), 10))
			}
			data, err := api.get("/mcp/workspaces/" + wsid + "/bot/project-progress?" + q.Encode())
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
