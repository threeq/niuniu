package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestBotTaskDAGTools_RegisteredAndForwarded(t *testing.T) {
	s, fake := newBotTaskToolsTestServer(t)
	for _, name := range []string{
		"bot_task_update_dependencies", "bot_task_cancel_subtree",
		"bot_task_retry", "bot_task_plan_status",
	} {
		if s.GetTool(name) == nil {
			t.Fatalf("tool %q is not registered", name)
		}
	}
	createTool := s.GetTool("bot_task_create")
	if createTool == nil || !strings.Contains(createTool.Tool.Description, "depends_on") {
		t.Fatalf("bot_task_create description should explain depends_on for dependent tasks")
	}
	last := func() mgmtRecordedCall {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.calls) == 0 {
			t.Fatalf("no API call recorded")
		}
		return fake.calls[len(fake.calls)-1]
	}

	// bot_task_create forwards depends_on / auto_start.
	res := callBotTaskTool(t, s, "bot_task_create", map[string]any{
		"title":      "DAG 任务",
		"depends_on": []any{float64(3), float64(4)},
		"auto_start": false,
	})
	if res.IsError {
		t.Fatalf("bot_task_create error: %+v", res.Content)
	}
	got := last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks" {
		t.Fatalf("create forwarded to %s %s", got.Method, got.Path)
	}
	var createBody map[string]any
	if err := json.Unmarshal([]byte(got.Body), &createBody); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	deps := numberListArg(createBody["depends_on"])
	if len(deps) != 2 || deps[0] != 3 || deps[1] != 4 {
		t.Fatalf("depends_on not forwarded: %+v", createBody)
	}
	if v, ok := createBody["auto_start"].(bool); !ok || v {
		t.Fatalf("auto_start not forwarded: %+v", createBody)
	}

	// update_dependencies with explicit empty depends_on + on_failure.
	res = callBotTaskTool(t, s, "bot_task_update_dependencies", map[string]any{
		"session_id": float64(7), "depends_on": []any{}, "on_failure": "continue",
	})
	if res.IsError {
		t.Fatalf("update_dependencies error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks/7/dependencies" {
		t.Fatalf("update_dependencies forwarded to %s %s", got.Method, got.Path)
	}
	var depBody map[string]any
	if err := json.Unmarshal([]byte(got.Body), &depBody); err != nil {
		t.Fatalf("decode deps body: %v", err)
	}
	if _, ok := depBody["depends_on"]; !ok {
		t.Fatalf("empty depends_on should be forwarded: %s", got.Body)
	}
	if depBody["on_failure"] != "continue" {
		t.Fatalf("on_failure not forwarded: %+v", depBody)
	}

	// cancel_subtree / retry.
	res = callBotTaskTool(t, s, "bot_task_cancel_subtree", map[string]any{"session_id": float64(8)})
	if res.IsError {
		t.Fatalf("cancel_subtree error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks/8/cancel-subtree" {
		t.Fatalf("cancel_subtree forwarded to %s %s", got.Method, got.Path)
	}
	res = callBotTaskTool(t, s, "bot_task_retry", map[string]any{"session_id": float64(9)})
	if res.IsError {
		t.Fatalf("retry error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks/9/retry" {
		t.Fatalf("retry forwarded to %s %s", got.Method, got.Path)
	}

	// plan_status with focus task.
	res = callBotTaskTool(t, s, "bot_task_plan_status", map[string]any{"session_id": float64(5)})
	if res.IsError {
		t.Fatalf("plan_status error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodGet || got.Path != "/mcp/sessions/42/bot/task-plan" || got.Query != "session_id=5" {
		t.Fatalf("plan_status forwarded to %s %s?%s", got.Method, got.Path, got.Query)
	}

	// Missing session_id rejected without API call.
	fake.mu.Lock()
	before := len(fake.calls)
	fake.mu.Unlock()
	for _, name := range []string{"bot_task_update_dependencies", "bot_task_cancel_subtree", "bot_task_retry"} {
		res = callBotTaskTool(t, s, name, map[string]any{})
		if !res.IsError {
			t.Fatalf("%s should require session_id", name)
		}
	}
	fake.mu.Lock()
	after := len(fake.calls)
	fake.mu.Unlock()
	if after != before {
		t.Fatalf("invalid calls reached API: %d -> %d", before, after)
	}
}
