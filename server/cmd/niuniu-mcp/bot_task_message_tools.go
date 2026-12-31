// bot_task_message_tools.go registers the task <-> main conversation message
// channel MCP tools (task #52). The server derives Bot/Owner/Task identity from
// the authenticated session token: main-side tools reject task sessions,
// task-side tools reject the main session.
package main

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotTaskMessageTools(s *server.MCPServer, api *apiClient, wsid string) {
	s.AddTool(
		mcp.NewTool("bot_task_send_message",
			mcp.WithDescription("Send an instruction or answer from the Bot main conversation to a running/waiting Bot task. "+
				"Use kind=instruction to append a directive, or kind=answer to answer a question the task asked via bot_task_ask_main. "+
				"Delivery goes through the task session agent queue. Finished (done/failed/cancelled/archived) tasks are rejected: to continue an old task with a new instruction use bot_task_continue instead. "+
				"Only available from the Bot main conversation. Returns the persisted message row."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task)"), mcp.Required()),
			mcp.WithString("text", mcp.Description("Message text (instruction or answer)"), mcp.Required()),
			mcp.WithString("kind", mcp.Description("Message kind: instruction (default) | answer")),
			mcp.WithObject("payload", mcp.Description("Optional structured JSON payload")),
			mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key; repeated calls with the same key return the existing message")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			taskID, ok := args["session_id"].(float64)
			if !ok || taskID <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			text, ok := args["text"].(string)
			if !ok || strings.TrimSpace(text) == "" {
				return mcp.NewToolResultError("text is required"), nil
			}
			payload := map[string]any{"text": text}
			if v, ok := args["kind"].(string); ok && strings.TrimSpace(v) != "" {
				payload["kind"] = v
			}
			if v, ok := args["payload"].(map[string]any); ok && len(v) > 0 {
				payload["payload"] = v
			}
			if v, ok := args["idempotency_key"].(string); ok && strings.TrimSpace(v) != "" {
				payload["idempotency_key"] = v
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks/"+strconv.FormatInt(int64(taskID), 10)+"/messages", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_messages",
			mcp.WithDescription("Read a Bot task's message timeline (instruction/progress/question/answer/result/status), optionally after since_id. "+
				"Available from the Bot main conversation for any task of this Bot, or from the task's own session."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task)"), mcp.Required()),
			mcp.WithNumber("since_id", mcp.Description("Return only messages with id > since_id")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			taskID, ok := args["session_id"].(float64)
			if !ok || taskID <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			path := "/mcp/sessions/" + wsid + "/bot/tasks/" + strconv.FormatInt(int64(taskID), 10) + "/messages"
			q := url.Values{}
			if v, ok := args["since_id"].(float64); ok && v > 0 {
				q.Set("since_id", strconv.FormatInt(int64(v), 10))
			}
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
		mcp.NewTool("bot_task_progress",
			mcp.WithDescription("Report progress from the current Bot task session to the Bot main conversation. "+
				"Does not send to IM directly: the main conversation is the sole IM speaker. "+
				"Only available from a Bot task session."),
			mcp.WithString("text", mcp.Description("Progress update text"), mcp.Required()),
			mcp.WithObject("payload", mcp.Description("Optional structured progress payload")),
			mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			text, ok := args["text"].(string)
			if !ok || strings.TrimSpace(text) == "" {
				return mcp.NewToolResultError("text is required"), nil
			}
			payload := map[string]any{"text": text}
			if v, ok := args["payload"].(map[string]any); ok && len(v) > 0 {
				payload["payload"] = v
			}
			if v, ok := args["idempotency_key"].(string); ok && strings.TrimSpace(v) != "" {
				payload["idempotency_key"] = v
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/task/progress", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_ask_main",
			mcp.WithDescription("Ask the Bot main conversation a question / report a blocker from the current Bot task session. "+
				"The task moves to waiting_human and the main conversation is woken with the question. "+
				"The main conversation answers with bot_task_send_message(session_id, kind=answer), which is delivered back to this task session. "+
				"Only available from a Bot task session."),
			mcp.WithString("question", mcp.Description("Question or blocker for the main conversation"), mcp.Required()),
			mcp.WithArray("options", mcp.Description("Optional answer options (string array)")),
			mcp.WithObject("payload", mcp.Description("Optional structured payload")),
			mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			question, ok := args["question"].(string)
			if !ok || strings.TrimSpace(question) == "" {
				return mcp.NewToolResultError("question is required"), nil
			}
			payload := map[string]any{"question": question}
			if list := stringListArg(args["options"]); len(list) > 0 {
				payload["options"] = list
			}
			if v, ok := args["payload"].(map[string]any); ok && len(v) > 0 {
				payload["payload"] = v
			}
			if v, ok := args["idempotency_key"].(string); ok && strings.TrimSpace(v) != "" {
				payload["idempotency_key"] = v
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/task/question", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_report_result",
			mcp.WithDescription("Report a structured result summary from the current Bot task session (summary, optional status done|failed, artifacts, changed_files, test_evidence). "+
				"Saved as a result message and metadata.task_result; a terminal status also finishes the active run so the existing result/IM reply path carries the summary. "+
				"Only available from a Bot task session."),
			mcp.WithString("summary", mcp.Description("Structured result summary"), mcp.Required()),
			mcp.WithString("status", mcp.Description("Optional terminal status: done | failed")),
			mcp.WithArray("artifacts", mcp.Description("Artifacts produced (string array)")),
			mcp.WithArray("changed_files", mcp.Description("Changed files (string array)")),
			mcp.WithArray("test_evidence", mcp.Description("Test evidence (string array)")),
			mcp.WithObject("payload", mcp.Description("Optional additional structured payload")),
			mcp.WithString("idempotency_key", mcp.Description("Optional idempotency key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			summary, ok := args["summary"].(string)
			if !ok || strings.TrimSpace(summary) == "" {
				return mcp.NewToolResultError("summary is required"), nil
			}
			payload := map[string]any{"summary": summary}
			if v, ok := args["status"].(string); ok && strings.TrimSpace(v) != "" {
				payload["status"] = v
			}
			for _, key := range []string{"artifacts", "changed_files", "test_evidence"} {
				if list := stringListArg(args[key]); len(list) > 0 {
					payload[key] = list
				}
			}
			if v, ok := args["payload"].(map[string]any); ok && len(v) > 0 {
				payload["payload"] = v
			}
			if v, ok := args["idempotency_key"].(string); ok && strings.TrimSpace(v) != "" {
				payload["idempotency_key"] = v
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/task/result", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}
