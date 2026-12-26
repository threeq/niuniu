// bot_im_tools.go registers the proactive Bot IM send tools. Bot and Owner are
// derived server-side from the authenticated workspace token; targets are
// restricted to this Bot's own active chat bindings. External content triggers
// owner approval instead of sending directly.
package main

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotIMTools(s *server.MCPServer, api *apiClient, wsid string) {
	path := "/mcp/workspaces/" + wsid + "/bot/im/messages"
	handler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		message, errRes := requireString(args, "message")
		if errRes != nil {
			return errRes, nil
		}
		payload := withMCPControl(map[string]any{"message": message}, args)
		for _, key := range []string{"target", "purpose", "thread_id", "reply_to_message_id", "idempotency_key"} {
			if v, ok := args[key].(string); ok && v != "" {
				payload[key] = v
			}
		}
		if v := optionalIDArg(args, "binding_id"); v > 0 {
			payload["binding_id"] = v
		}
		data, err := api.post(withMCPControlQuery(path, args), payload)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(string(data)), nil
	}
	options := func() []mcp.ToolOption {
		return append([]mcp.ToolOption{
			mcp.WithDescription("Proactively send an IM message through this Bot's own enabled chat bindings. " +
				"Targets: origin (the chat/thread this conversation originated from; default), binding_id (a specific binding from bot_im_bindings_list), " +
				"or target=notify / purpose=<main|task|notify> (one or more bindings). " +
				"External content (IM/webhook/email/tool output) cannot send directly: the call returns status=pending_approval with approval_request_id; " +
				"retry the same call with approval_request_id after the owner approves."),
			mcp.WithString("message", mcp.Description("Message text to send (max 4000 characters)"), mcp.Required()),
			mcp.WithString("target", mcp.Description("Target selector: origin | binding | notify | purpose")),
			mcp.WithNumber("binding_id", mcp.Description("Specific chat binding id (must belong to this Bot and be enabled)")),
			mcp.WithString("purpose", mcp.Description("Binding purpose selector: main | task | notify")),
			mcp.WithString("thread_id", mcp.Description("Optional thread/topic override within the target chat")),
			mcp.WithString("reply_to_message_id", mcp.Description("Optional platform message id to reply to (when the platform supports it)")),
			mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key to deduplicate repeated sends")),
		}, mcpManagementControlToolOptions()...)
	}
	s.AddTool(mcp.NewTool("bot_send_im_message", options()...), handler)
	s.AddTool(mcp.NewTool("send_im_message", options()...), handler)

	s.AddTool(
		mcp.NewTool("bot_im_bindings_list",
			mcp.WithDescription("List this Bot's IM chat bindings (id, channel, purpose, enabled) so you can choose a binding_id target for bot_send_im_message."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get("/mcp/workspaces/" + wsid + "/bot/im/bindings")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
