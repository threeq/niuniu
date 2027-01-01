// bot_task_tools.go registers the Bot task MCP tools available to sessions
// owned by a Bot. Creation is a formal server-side write (a sessions row with
// kind=agent|terminal + provisioned session directory), not an in-conversation
// todo: the server derives the Bot and Owner from the authenticated session,
// applies the Bot project resolution order, and records source=bot + audit.
package main

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerBotTaskTools(s *server.MCPServer, api *apiClient, wsid string) {
	s.AddTool(
		mcp.NewTool("bot_task_create",
			mcp.WithDescription("Create a formal Bot task session (kind=agent|terminal, persisted in sessions and visible in the Bot task list / project side). "+
				"Use this whenever a user asks to create an Agent or Terminal task. "+
				"When the new task has upstream dependencies (it must run after existing tasks), pass their session ids via depends_on so the DAG blocks and schedules it correctly; leave depends_on omitted for independent tasks and never invent dependencies. "+
				"Agent tasks must resolve a target project via the Bot project resolution order (explicit project_id, otherwise Bot default, otherwise the call returns PROJECT_CLARIFICATION_REQUIRED). "+
				"Scene selection: by default the server automatically selects extra scenes for the task (project default scenes always stay as baseline) and mounts them; pass optional scene_ids (ids from bot_scene_list) to explicitly specify scenes, and/or auto_scene_selection=false to disable automatic selection (only explicit scene_ids + project default baseline are used). "+
				"Only use from the Bot main conversation. Never claim a task was created unless this tool returns a session id."),
			mcp.WithString("title", mcp.Description("Task title"), mcp.Required()),
			mcp.WithString("task_type", mcp.Description("Task session kind: agent (default) | terminal (stored as sessions.kind)")),
			mcp.WithNumber("project_id", mcp.Description("Explicit target project id; omit to use the Bot default project")),
			mcp.WithString("project_name", mcp.Description("Explicit target project name (resolved among the Bot's associated projects, e.g. from bot_project_list)")),
			mcp.WithString("description", mcp.Description("Task description / goal")),
			mcp.WithString("instructions", mcp.Description("Detailed instructions for the task")),
			mcp.WithString("prompt_template_key", mcp.Description("Optional prompt_template asset key used to render the task instructions")),
			mcp.WithObject("template_input", mcp.Description("Template variables available as {{input.<key>}} when rendering prompt_template_key")),
			mcp.WithBoolean("sandbox", mcp.Description("Terminal tasks only: use the Bot isolated sandbox when no project resolves")),
			mcp.WithString("goal", mcp.Description("Goal / completion condition (stored in the session goal_condition and rendered into the task start prompt)")),
			mcp.WithArray("context_refs", mcp.Description("Context references for the task: strings or objects pointing at parent conversation/messages/memories/files/projects/sessions")),
			mcp.WithArray("constraints", mcp.Description("Constraints the task must respect (string array)")),
			mcp.WithArray("acceptance", mcp.Description("Acceptance criteria for the task (string array)")),
			mcp.WithArray("artifacts", mcp.Description("Expected artifacts/deliverables (string array)")),
			mcp.WithNumber("parent_session_id", mcp.Description("Optional parent session id (DAG parent link; must belong to the same Bot/Owner)")),
			mcp.WithArray("depends_on", mcp.Description("Optional upstream session ids this task depends on (same Bot/Owner). Pass it when the new task should wait for existing tasks; omit for independent tasks. When non-empty the task starts blocked and is auto-started once all dependencies complete.")),
			mcp.WithBoolean("auto_start", mcp.Description("Whether the DAG scheduler may auto-start this Agent task once dependencies are satisfied (defaults to true for Bot/automation tasks, false for manual tasks)")),
			mcp.WithArray("scene_ids", mcp.Description("Optional explicit scene ids (from bot_scene_list) to mount on the task workspace; project default scenes always stay as baseline")),
			mcp.WithBoolean("auto_scene_selection", mcp.Description("Whether the server may automatically select and mount extra scenes for this task (defaults to true; set false to use only explicit scene_ids + project default baseline)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			title, errRes := requireString(args, "title")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{"title": title}
			if v, ok := args["task_type"].(string); ok && v != "" {
				payload["task_type"] = v
			}
			if v, ok := args["project_name"].(string); ok && v != "" {
				payload["project_name"] = v
			}
			for _, key := range []string{"project_id"} {
				if v, ok := args[key].(float64); ok && v > 0 {
					payload[key] = int64(v)
				}
			}
			if v, ok := args["description"].(string); ok && v != "" {
				payload["description"] = v
			}
			if v, ok := args["instructions"].(string); ok && v != "" {
				payload["instructions"] = v
			}
			if v, ok := args["prompt_template_key"].(string); ok && v != "" {
				payload["prompt_template_key"] = v
			}
			if v, ok := args["template_input"].(map[string]any); ok && len(v) > 0 {
				payload["template_input"] = v
			}
			if v, ok := args["sandbox"].(bool); ok && v {
				payload["sandbox"] = true
			}
			if v, ok := args["goal"].(string); ok && strings.TrimSpace(v) != "" {
				payload["goal"] = v
			}
			if v, ok := args["context_refs"]; ok && v != nil {
				payload["context_refs"] = v
			}
			for _, key := range []string{"constraints", "acceptance", "artifacts"} {
				if list := stringListArg(args[key]); len(list) > 0 {
					payload[key] = list
				}
			}
			if v, ok := args["parent_session_id"].(float64); ok && v > 0 {
				payload["parent_session_id"] = int64(v)
			}
			if deps := numberListArg(args["depends_on"]); len(deps) > 0 {
				payload["depends_on"] = deps
			}
			if v, ok := args["auto_start"].(bool); ok {
				payload["auto_start"] = v
			}
			if ids := numberListArg(args["scene_ids"]); len(ids) > 0 {
				payload["scene_ids"] = ids
			}
			if v, ok := args["auto_scene_selection"].(bool); ok {
				payload["auto_scene_selection"] = v
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_project_list",
			mcp.WithDescription("List the projects associated with this Bot (id, name, default flag) so the main conversation can map a project name to its project id before creating tasks."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get("/mcp/sessions/" + wsid + "/bot/projects")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_scene_list",
			mcp.WithDescription("List the scene templates accessible to this Bot's owner (id, slug, display_name, description, tags, source, enabled). Read-only: use it to pick scene_ids for bot_task_create when the user wants a specific scene."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get("/mcp/sessions/" + wsid + "/bot/scenes")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_list",
			mcp.WithDescription("List this Bot's formal tasks (newest activity first) so the main conversation can report real session ids and statuses."),
			mcp.WithString("task_type", mcp.Description("Filter by task type: agent | terminal")),
			mcp.WithString("status", mcp.Description("Filter by canonical session status: queued | running | needs_review | waiting_human | attention | blocked | done | failed | cancelled | archived")),
			mcp.WithBoolean("include_archived", mcp.Description("Include archived tasks")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			q := url.Values{}
			if v, ok := args["task_type"].(string); ok && v != "" {
				q.Set("task_type", v)
			}
			if v, ok := args["status"].(string); ok && v != "" {
				q.Set("status", v)
			}
			if v, ok := args["include_archived"].(bool); ok && v {
				q.Set("include_archived", "true")
			}
			path := "/mcp/sessions/" + wsid + "/bot/tasks"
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
		mcp.NewTool("bot_task_start",
			mcp.WithDescription("Start/restart an Agent task session: creates a session run, launches the task session agent with the task title/description/instructions, "+
				"and moves the task + run to running. Use this after bot_task_create (or to retry/restart an existing queued/failed/done/cancelled Agent task with its ORIGINAL instructions). "+
				"It cannot attach a new instruction: if the user wants to CONTINUE an old task with a new instruction, call bot_task_continue instead. "+
				"Terminal tasks are manual-only and cannot be auto-started. Returns the updated task and run."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task) to start"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks/"+strconv.FormatInt(int64(raw), 10)+"/start", map[string]any{})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_continue",
			mcp.WithDescription("Continue an OLD Agent task with a new instruction (only available from the Bot main conversation). "+
				"Use this when the user's request is a continuation of an existing task (e.g. \"continue\", \"based on the previous task\", \"fix the same issue\") rather than a new task. "+
				"Accepts done/failed/cancelled Agent tasks: keeps the task workspace, history messages and contract, creates a new run, moves the task back to running, "+
				"records the instruction as a main->task message and delivers a continuation prompt with the new instruction + original description/requirements/contract to the task workspace. "+
				"Rejects archived/running/queued/blocked/non-terminal-kind tasks, tasks with unsatisfied dependencies, tasks without a valid workspace and Terminal tasks. "+
				"Returns JSON: {task, run, message}."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task) to continue"), mcp.Required()),
			mcp.WithString("instruction", mcp.Description("New instruction for the continued task (alias: text)"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			instruction, _ := args["instruction"].(string)
			if strings.TrimSpace(instruction) == "" {
				instruction, _ = args["text"].(string)
			}
			if strings.TrimSpace(instruction) == "" {
				return mcp.NewToolResultError("instruction is required"), nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks/"+strconv.FormatInt(int64(raw), 10)+"/continue", map[string]any{
				"instruction": instruction,
			})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_stop",
			mcp.WithDescription("Stop the current execution of a Bot task owned by this Bot (only available from the Bot main conversation). "+
				"Cancels active session runs as cancelled, stops the task session's running agent, and moves the task to cancelled so late agent outcomes cannot overwrite it. "+
				"Idempotent: a queued task is marked cancelled; a task already done/failed/cancelled/archived with no active run is returned unchanged with stopped=false. "+
				"Never stops the Bot main conversation or tasks owned by another Bot/Owner. "+
				"Returns JSON: {task, stopped, cancelled_runs}."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task) to stop"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks/"+strconv.FormatInt(int64(raw), 10)+"/stop", map[string]any{})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_delete",
			mcp.WithDescription("Permanently delete a Bot task owned by this Bot (only available from the Bot main conversation). "+
				"If the task is still running it is stopped first with the same flow as bot_task_stop (active run cancelled, agent session stopped). "+
				"IRREVERSIBLE: ask the user to confirm before calling unless the user has already explicitly instructed you to delete this specific task. "+
				"Deleting a task also removes its task-exclusive session directory to free disk space: git worktrees and branches, the session directory, and the sessions row. "+
				"The Bot main session and shared project sessions are preserved; manually linked/reused sessions (workspace_owned=0) are detached but not deleted. "+
				"If session-directory cleanup fails, an error is returned and the session record is kept so deletion can be retried. "+
				"Run history rows are kept with session_id set to null. "+
				"Never deletes the Bot main conversation or tasks owned by another Bot/Owner. "+
				"Returns JSON: {session_id, deleted}."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task) to delete"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			data, err := api.delete("/mcp/sessions/" + wsid + "/bot/tasks/" + strconv.FormatInt(int64(raw), 10))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_get",
			mcp.WithDescription("Get one formal Bot task session by id, including its project, path, status and metadata."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task)"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			data, err := api.get("/mcp/sessions/" + wsid + "/bot/tasks/" + strconv.FormatInt(int64(raw), 10))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_update_dependencies",
			mcp.WithDescription("Dynamically replace a Bot task's DAG dependencies (or only change on_failure) — only available from the Bot main conversation. "+
				"depends_on lists upstream session ids in the same Bot/Owner that must finish before this task can start. "+
				"Self-dependencies, cross-Bot/Owner targets and cycles are rejected. Tasks that are running/waiting_human/done/archived cannot be modified. "+
				"If depends_on is omitted, only on_failure is updated on existing edges. "+
				"Returns JSON: {task, depends_on}."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task) to update"), mcp.Required()),
			mcp.WithArray("depends_on", mcp.Description("Complete replacement list of upstream session ids (empty array removes all dependencies)")),
			mcp.WithString("on_failure", mcp.Description("Downstream handling policy when an upstream fails/cancels: block (default) | continue")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			payload := map[string]any{}
			if v, ok := args["depends_on"]; ok && v != nil {
				payload["depends_on"] = numberListArg(v)
			}
			if v, ok := args["on_failure"].(string); ok && strings.TrimSpace(v) != "" {
				payload["on_failure"] = strings.TrimSpace(v)
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks/"+strconv.FormatInt(int64(raw), 10)+"/dependencies", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_cancel_subtree",
			mcp.WithDescription("Cancel a Bot task and every transitive downstream task in its DAG subtree (only available from the Bot main conversation). "+
				"Running tasks have their active runs/sessions stopped (same semantics as bot_task_stop); already terminal tasks are left unchanged. Idempotent. "+
				"Returns JSON: {root_session_id, cancelled_session_ids, skipped_session_ids, cancelled_runs, sessions}."),
			mcp.WithNumber("session_id", mcp.Description("Root session id of the subtree to cancel"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks/"+strconv.FormatInt(int64(raw), 10)+"/cancel-subtree", map[string]any{})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_retry",
			mcp.WithDescription("Retry a failed or cancelled Bot task (only available from the Bot main conversation). "+
				"When its dependencies are satisfied the task is reset to queued and started with a new run (subject to kill switch, Bot active status and concurrency limits); "+
				"otherwise it is reset to blocked and scheduled once prerequisites resolve. "+
				"Returns JSON: {task, run} (run omitted when still blocked/deferred)."),
			mcp.WithNumber("session_id", mcp.Description("Session id (Bot task) to retry"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			raw, ok := args["session_id"].(float64)
			if !ok || raw <= 0 {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/bot/tasks/"+strconv.FormatInt(int64(raw), 10)+"/retry", map[string]any{})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("bot_task_plan_status",
			mcp.WithDescription("Inspect this Bot's task DAG: every task's status, depends_on edges (with on_failure), blocked/ready state and reason, "+
				"dependents, latest result and progress summary, plus ready/blocked/running session id lists. "+
				"Use this to decide how to re-plan (bot_task_update_dependencies / bot_task_retry / bot_task_cancel_subtree)."),
			mcp.WithNumber("session_id", mcp.Description("Optional focus session id to include focus_session_id in the response")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			path := "/mcp/sessions/" + wsid + "/bot/task-plan"
			if v, ok := args["session_id"].(float64); ok && v > 0 {
				path += "?session_id=" + strconv.FormatInt(int64(v), 10)
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}

// numberListArg normalises an MCP array argument into a list of positive int64
// ids, tolerating []any/[]float64/[]int64/[]int.
func numberListArg(v any) []int64 {
	out := []int64{}
	add := func(n int64) {
		if n > 0 {
			out = append(out, n)
		}
	}
	switch t := v.(type) {
	case []int64:
		for _, n := range t {
			add(n)
		}
	case []int:
		for _, n := range t {
			add(int64(n))
		}
	case []float64:
		for _, n := range t {
			add(int64(n))
		}
	case []any:
		for _, item := range t {
			switch n := item.(type) {
			case float64:
				add(int64(n))
			case int64:
				add(n)
			case int:
				add(int64(n))
			}
		}
	}
	return out
}

// stringListArg normalises an MCP array/string argument into a string slice.
func stringListArg(v any) []string {
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return []string{strings.TrimSpace(t)}
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}
