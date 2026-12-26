// bot_memory_tools.go registers the Bot memory MCP tools available in
// Bot-owned workspaces (the Bot main conversation and Bot task workspaces).
// The server derives the Bot and Owner from the authenticated MCP workspace
// token and validates every scope id against the Bot's linked projects/runs;
// callers can never supply an owner or bot id.
//
// Boundary: bot_memory_* is the Bot's four-scope memory (bot / project / user /
// run). The legacy memory_* tools operate on the project memory library and
// only apply to project-bound workspaces.
package main

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const botMemoryScopeDesc = "Memory scope: bot (default; shared across all this Bot's conversations), " +
	"project (requires scope_id or the task workspace's project), user (owner preferences), " +
	"run (requires scope_id or the task workspace's current run)"
const botMemorySourceDesc = "Source: user_correction | task_result | automation_feedback | bot_reflection | claude_auto_memory | manual | system"

func registerBotMemoryTools(s *server.MCPServer, api *apiClient, wsid string) {
	s.AddTool(
		mcp.NewTool("bot_memory_search",
			mcp.WithDescription("Search this Bot's durable four-scope memory (bot_memory_*). "+
				"Owner and Bot are derived server-side from this workspace; results are limited to this Bot. "+
				"Use this for Bot long-term memory; do NOT use the legacy memory_* tools in the Bot main workspace. "+
				"Returns memories with scope, source_type, source_ref, confidence and version."),
			mcp.WithString("query", mcp.Description("Search keyword; empty returns the highest-ranked memories")),
			mcp.WithString("scope", mcp.Description("Scope filter: all (default) | bot | project | user | run")),
			mcp.WithNumber("scope_id", mcp.Description("Scope id when searching project/user/run explicitly; defaults to the task workspace's project/run")),
			mcp.WithString("kind", mcp.Description("Optional kind filter (e.g. preference, correction, task_result, automation_feedback, reflection)")),
			mcp.WithNumber("limit", mcp.Description("Max memories to return (default 20, max 100)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			q := url.Values{}
			if v, ok := args["query"].(string); ok && strings.TrimSpace(v) != "" {
				q.Set("q", v)
			}
			if v, ok := args["scope"].(string); ok && strings.TrimSpace(v) != "" {
				q.Set("scope", v)
			}
			if v, ok := args["scope_id"].(float64); ok && v > 0 {
				q.Set("scope_id", strconv.FormatInt(int64(v), 10))
			}
			if v, ok := args["kind"].(string); ok && strings.TrimSpace(v) != "" {
				q.Set("kind", v)
			}
			if v, ok := args["limit"].(float64); ok && v > 0 {
				q.Set("limit", strconv.Itoa(int(v)))
			}
			path := "/mcp/workspaces/" + wsid + "/bot/memories"
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(spillToolResult(api, string(data))), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_list",
			mcp.WithDescription("List this Bot's memories for management, including deleted/inactive/superseded rows when requested. "+
				"Unlike bot_memory_search (ranked active-only retrieval), this returns exact storage rows ordered by update time "+
				"with scope, source_type, source_ref, confidence, version and lifecycle timestamps. "+
				"Owner and Bot are derived server-side from this workspace."),
			mcp.WithString("scope", mcp.Description("Scope filter: all (default) | bot | project | user | run")),
			mcp.WithNumber("scope_id", mcp.Description("Scope id for project/user/run; defaults to the task workspace's project/run")),
			mcp.WithString("query", mcp.Description("Optional keyword filter over content/kind")),
			mcp.WithString("kind", mcp.Description("Optional kind filter (e.g. preference, note, correction)")),
			mcp.WithBoolean("include_deleted", mcp.Description("Include soft-deleted memories")),
			mcp.WithBoolean("include_inactive", mcp.Description("Include expired/superseded memories")),
			mcp.WithBoolean("include_superseded", mcp.Description("Include superseded memories")),
			mcp.WithNumber("limit", mcp.Description("Max memories to return (default 50, max 200)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			q := url.Values{}
			for _, key := range []string{"scope", "query", "kind"} {
				if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
					if key == "query" {
						q.Set("q", v)
					} else {
						q.Set(key, v)
					}
				}
			}
			if v, ok := args["scope_id"].(float64); ok && v > 0 {
				q.Set("scope_id", strconv.FormatInt(int64(v), 10))
			}
			for _, key := range []string{"include_deleted", "include_inactive", "include_superseded"} {
				if v, ok := args[key].(bool); ok && v {
					q.Set(key, "true")
				}
			}
			if v, ok := args["limit"].(float64); ok && v > 0 {
				q.Set("limit", strconv.Itoa(int(v)))
			}
			path := "/mcp/workspaces/" + wsid + "/bot/memories/list"
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(spillToolResult(api, string(data))), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_write",
			mcp.WithDescription("Write a durable memory into this Bot's four-scope memory store. "+
				"Writes are owner/bot-scoped, deduplicated (identical active content returns the existing row), "+
				"secret-filtered (never store keys/tokens/passwords; use credential_ref), versioned and audited. "+
				"Use this instead of the legacy memory_* tools in Bot workspaces."),
			mcp.WithString("content", mcp.Description("Memory content (durable fact, preference, correction or decision)"), mcp.Required()),
			mcp.WithString("scope", mcp.Description(botMemoryScopeDesc)),
			mcp.WithNumber("scope_id", mcp.Description("Scope id; omit for bot scope or to use the task workspace's project/user/run")),
			mcp.WithString("kind", mcp.Description("Kind label: note (default) | preference | correction | task_result | automation_feedback | reflection")),
			mcp.WithNumber("confidence", mcp.Description("Confidence between 0 and 1 (default 0.5)")),
			mcp.WithString("source_type", mcp.Description(botMemorySourceDesc)),
			mcp.WithString("source_ref", mcp.Description("Traceability reference, e.g. message:<id> or task:<id>")),
			mcp.WithString("credential_ref", mcp.Description("Opaque credential reference; never a raw secret value")),
			mcp.WithString("expires_at", mcp.Description("Optional RFC3339 expiry timestamp")),
			mcp.WithNumber("supersedes_id", mcp.Description("Optional id of an active memory in the same scope to supersede")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			content, errRes := requireString(args, "content")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{"content": content}
			if v, ok := args["scope"].(string); ok && strings.TrimSpace(v) != "" {
				payload["scope"] = strings.TrimSpace(v)
			}
			if v, ok := args["scope_id"].(float64); ok && v > 0 {
				payload["scope_id"] = int64(v)
			}
			for _, key := range []string{"kind", "source_type", "source_ref", "credential_ref", "expires_at"} {
				if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
					payload[key] = strings.TrimSpace(v)
				}
			}
			if v, ok := args["confidence"].(float64); ok {
				payload["confidence"] = v
			}
			if v, ok := args["supersedes_id"].(float64); ok && v > 0 {
				payload["supersedes_id"] = int64(v)
			}
			data, err := api.post("/mcp/workspaces/"+wsid+"/bot/memories", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_update",
			mcp.WithDescription("Correct or refine an existing Bot memory by id (owner/bot-scoped, audited, version bumped). "+
				"Omitted fields keep their current value. Core memories are protected and cannot be modified. "+
				"Use this when the owner corrects a remembered fact."),
			mcp.WithNumber("memory_id", mcp.Description("Memory id (from bot_memory_search)"), mcp.Required()),
			mcp.WithString("content", mcp.Description("New content")),
			mcp.WithString("kind", mcp.Description("New kind label")),
			mcp.WithNumber("confidence", mcp.Description("New confidence between 0 and 1")),
			mcp.WithString("source_type", mcp.Description(botMemorySourceDesc)),
			mcp.WithString("source_ref", mcp.Description("New source reference")),
			mcp.WithString("credential_ref", mcp.Description("New credential reference")),
			mcp.WithString("expires_at", mcp.Description("New RFC3339 expiry timestamp")),
			mcp.WithBoolean("clear_expiry", mcp.Description("Clear the existing expiry")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id, errRes := requireBotMemoryID(args, "memory_id")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{}
			for _, key := range []string{"kind", "content", "source_type", "source_ref", "credential_ref", "expires_at"} {
				if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
					payload[key] = v
				}
			}
			if v, ok := args["confidence"].(float64); ok {
				payload["confidence"] = v
			}
			if v, ok := args["clear_expiry"].(bool); ok && v {
				payload["clear_expiry"] = true
			}
			data, err := api.patch("/mcp/workspaces/"+wsid+"/bot/memories/"+strconv.FormatInt(id, 10), payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_supersede",
			mcp.WithDescription("Replace an existing Bot memory with corrected content while preserving the version chain "+
				"(the old memory is marked superseded_by the new row; its version increments). Owner/bot-scoped and audited. "+
				"Use when a fact is outdated and a newer statement should take over."),
			mcp.WithNumber("memory_id", mcp.Description("Id of the active memory to supersede"), mcp.Required()),
			mcp.WithString("content", mcp.Description("New replacement content"), mcp.Required()),
			mcp.WithString("kind", mcp.Description("Replacement kind (defaults to the superseded memory's kind)")),
			mcp.WithNumber("confidence", mcp.Description("Replacement confidence between 0 and 1")),
			mcp.WithString("source_type", mcp.Description(botMemorySourceDesc)),
			mcp.WithString("source_ref", mcp.Description("Traceability reference for the replacement")),
			mcp.WithString("credential_ref", mcp.Description("Opaque credential reference; never a raw secret value")),
			mcp.WithString("expires_at", mcp.Description("Optional RFC3339 expiry timestamp")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id, errRes := requireBotMemoryID(args, "memory_id")
			if errRes != nil {
				return errRes, nil
			}
			content, errRes := requireString(args, "content")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{"content": content}
			for _, key := range []string{"kind", "source_type", "source_ref", "credential_ref", "expires_at"} {
				if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
					payload[key] = strings.TrimSpace(v)
				}
			}
			if v, ok := args["confidence"].(float64); ok {
				payload["confidence"] = v
			}
			data, err := api.post("/mcp/workspaces/"+wsid+"/bot/memories/"+strconv.FormatInt(id, 10)+"/supersede", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_forget",
			mcp.WithDescription("Forget (soft-delete) a Bot memory by id. Reversible at the data layer and audited. "+
				"Core memories are protected; user-scope memories require explicit Owner confirmation and cannot be "+
				"forgotten by the Bot on its own. Owner/bot-scoped."),
			mcp.WithNumber("memory_id", mcp.Description("Memory id (from bot_memory_search)"), mcp.Required()),
			mcp.WithString("reason", mcp.Description("Optional reason for forgetting (audit context)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id, errRes := requireBotMemoryID(args, "memory_id")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{}
			if v, ok := args["reason"].(string); ok && strings.TrimSpace(v) != "" {
				payload["reason"] = strings.TrimSpace(v)
			}
			data, err := api.post("/mcp/workspaces/"+wsid+"/bot/memories/"+strconv.FormatInt(id, 10)+"/forget", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_delete",
			mcp.WithDescription("Delete (soft-delete) a Bot memory by id. Same permission rules as bot_memory_forget: "+
				"core memories are protected and user-scope memories cannot be deleted by the Bot without Owner confirmation. "+
				"Reversible with bot_memory_restore; audited."),
			mcp.WithNumber("memory_id", mcp.Description("Memory id (from bot_memory_search / bot_memory_list)"), mcp.Required()),
			mcp.WithString("reason", mcp.Description("Optional reason for deletion (audit context)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			id, errRes := requireBotMemoryID(args, "memory_id")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{}
			if v, ok := args["reason"].(string); ok && strings.TrimSpace(v) != "" {
				payload["reason"] = strings.TrimSpace(v)
			}
			data, err := api.post("/mcp/workspaces/"+wsid+"/bot/memories/"+strconv.FormatInt(id, 10)+"/delete", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_memory_restore",
			mcp.WithDescription("Restore a previously deleted (soft-deleted) Bot memory by id. "+
				"Non-destructive; ownership and Bot isolation are enforced and the restore is audited."),
			mcp.WithNumber("memory_id", mcp.Description("Memory id (from bot_memory_list with include_deleted=true)"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			id, errRes := requireBotMemoryID(req.GetArguments(), "memory_id")
			if errRes != nil {
				return errRes, nil
			}
			data, err := api.post("/mcp/workspaces/"+wsid+"/bot/memories/"+strconv.FormatInt(id, 10)+"/restore", map[string]any{})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}

func requireBotMemoryID(args map[string]any, key string) (int64, *mcp.CallToolResult) {
	v, ok := args[key].(float64)
	if !ok || v <= 0 {
		return 0, mcp.NewToolResultError(key + " is required and must be a positive number")
	}
	return int64(v), nil
}
