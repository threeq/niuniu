// bot_group_tools.go registers the Bot<->Bot discussion group MCP tools
// (task #53). Bot and Owner identity are derived server-side from the
// authenticated workspace token; group management stays on the owner REST/UI.
package main

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// intListArg normalises an MCP number-array argument (or a single number /
// numeric string) into a positive int64 slice.
func intListArg(v any) []int64 {
	out := make([]int64, 0)
	appendOne := func(raw any) {
		switch t := raw.(type) {
		case float64:
			if t > 0 {
				out = append(out, int64(t))
			}
		case int64:
			if t > 0 {
				out = append(out, t)
			}
		case int:
			if t > 0 {
				out = append(out, int64(t))
			}
		case string:
			if id, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64); err == nil && id > 0 {
				out = append(out, id)
			}
		}
	}
	switch t := v.(type) {
	case []any:
		for _, item := range t {
			appendOne(item)
		}
	case []int64:
		for _, item := range t {
			if item > 0 {
				out = append(out, item)
			}
		}
	default:
		appendOne(v)
	}
	return out
}

func optionalIDArgFlexible(args map[string]any, key string) int64 {
	if v := optionalIDArg(args, key); v > 0 {
		return v
	}
	if s, ok := args[key].(string); ok {
		if id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func registerBotGroupTools(s *server.MCPServer, api *apiClient, wsid string) {
	base := "/mcp/workspaces/" + wsid + "/bot/groups"

	s.AddTool(
		mcp.NewTool("bot_group_list",
			mcp.WithDescription("List the Bot discussion groups this Bot belongs to (id, name, description, role, member_count, status). "+
				"Group membership is managed by the owner in Settings; only groups of the same owner are visible."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get(base)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_group_members",
			mcp.WithDescription("List the other member Bots of a discussion group this Bot belongs to (id, name, description, role, status, capabilities). "+
				"Only members of the same group may read the roster."),
			mcp.WithNumber("group_id", mcp.Description("Discussion group id"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			groupID := optionalIDArgFlexible(args, "group_id")
			if groupID <= 0 {
				return mcp.NewToolResultError("group_id is required"), nil
			}
			data, err := api.get(base + "/" + strconv.FormatInt(groupID, 10) + "/members")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_group_send",
			mcp.WithDescription("Send a message to a Bot discussion group. Without to_bot_id/to_bot_ids/mentions the message is a broadcast: "+
				"it is persisted to group history but wakes NO Bot. Explicit targets persist the message and deliver it into each target Bot's main conversation. "+
				"Sending to yourself is rejected; targets must be members of the same group. Use reply_to/thread_id to continue a thread. "+
				"Rate limits, cooldown and hop depth limits apply; exceeded calls are rejected and audited."),
			mcp.WithNumber("group_id", mcp.Description("Discussion group id"), mcp.Required()),
			mcp.WithString("text", mcp.Description("Message text"), mcp.Required()),
			mcp.WithNumber("to_bot_id", mcp.Description("Explicit target Bot id (member of the same group)")),
			mcp.WithArray("to_bot_ids", mcp.Description("Multiple explicit target Bot ids (deduplicated)")),
			mcp.WithArray("mentions", mcp.Description("Target Bot ids mentioned in the message (treated as explicit targets)")),
			mcp.WithNumber("reply_to", mcp.Description("Optional parent message id in the same group")),
			mcp.WithString("thread_id", mcp.Description("Optional thread id; inherited from the parent message when replying")),
			mcp.WithString("kind", mcp.Description("Optional message kind: message (default) | delegate")),
			mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key; repeated calls return the existing message without re-delivery")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			groupID := optionalIDArgFlexible(args, "group_id")
			if groupID <= 0 {
				return mcp.NewToolResultError("group_id is required"), nil
			}
			text, errRes := requireString(args, "text")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{"text": text}
			if v := optionalIDArgFlexible(args, "to_bot_id"); v > 0 {
				payload["to_bot_id"] = v
			}
			if list := intListArg(args["to_bot_ids"]); len(list) > 0 {
				payload["to_bot_ids"] = list
			}
			if list := intListArg(args["mentions"]); len(list) > 0 {
				payload["mentions"] = list
			}
			if v := optionalIDArgFlexible(args, "reply_to"); v > 0 {
				payload["reply_to"] = v
			}
			for _, key := range []string{"thread_id", "kind", "idempotency_key"} {
				if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
					payload[key] = v
				}
			}
			data, err := api.post(base+"/"+strconv.FormatInt(groupID, 10)+"/messages", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_group_messages",
			mcp.WithDescription("Read recent message history of a discussion group this Bot belongs to. "+
				"Use limit (default 50, max 200), since_id (messages after id, ascending) or before_id (cursor pagination). "+
				"Only members of the same group may read."),
			mcp.WithNumber("group_id", mcp.Description("Discussion group id"), mcp.Required()),
			mcp.WithNumber("limit", mcp.Description("Max messages to return (default 50, max 200)")),
			mcp.WithNumber("since_id", mcp.Description("Return only messages with id > since_id")),
			mcp.WithNumber("before_id", mcp.Description("Return only messages with id < before_id")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			groupID := optionalIDArgFlexible(args, "group_id")
			if groupID <= 0 {
				return mcp.NewToolResultError("group_id is required"), nil
			}
			q := url.Values{}
			for _, key := range []string{"limit", "since_id", "before_id"} {
				if v, ok := args[key].(float64); ok && v > 0 {
					q.Set(key, strconv.FormatInt(int64(v), 10))
				}
			}
			path := base + "/" + strconv.FormatInt(groupID, 10) + "/messages"
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_group_retry_delivery",
			mcp.WithDescription("Retry delivery of a persisted group message to targets whose delivery failed or was skipped. "+
				"Already delivered targets are never re-delivered. Omit target_bot_id to retry every non-delivered target; "+
				"pass target_bot_id to retry one target. Paused/archived targets return a clear error. "+
				"Retries per target are capped (configurable via group settings delivery_max_retries)."),
			mcp.WithNumber("group_id", mcp.Description("Discussion group id"), mcp.Required()),
			mcp.WithNumber("message_id", mcp.Description("Group message id to retry delivery for"), mcp.Required()),
			mcp.WithNumber("target_bot_id", mcp.Description("Optional single target Bot id to retry")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			groupID := optionalIDArgFlexible(args, "group_id")
			if groupID <= 0 {
				return mcp.NewToolResultError("group_id is required"), nil
			}
			messageID := optionalIDArgFlexible(args, "message_id")
			if messageID <= 0 {
				return mcp.NewToolResultError("message_id is required"), nil
			}
			payload := map[string]any{}
			if v := optionalIDArgFlexible(args, "target_bot_id"); v > 0 {
				payload["target_bot_id"] = v
			}
			path := base + "/" + strconv.FormatInt(groupID, 10) + "/messages/" + strconv.FormatInt(messageID, 10) + "/retry"
			data, err := api.post(path, payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
