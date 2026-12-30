package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"
)

func newBotTaskMessageToolsTestServer(t *testing.T) (*server.MCPServer, *mgmtFakeAPI) {
	t.Helper()
	fake := &mgmtFakeAPI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fake.mu.Lock()
		fake.calls = append(fake.calls, mgmtRecordedCall{
			Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(body),
		})
		fake.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	api := &apiClient{base: srv.URL, client: &http.Client{Timeout: 5 * time.Second}, authToken: "tok"}
	m := server.NewMCPServer("niuniu-test", "test")
	registerBotTaskTools(m, api, "42")
	registerBotTaskMessageTools(m, api, "42")
	return m, fake
}

func TestBotTaskMessageTools_RegisteredAndForwarded(t *testing.T) {
	s, fake := newBotTaskMessageToolsTestServer(t)
	for _, name := range []string{
		"bot_task_send_message", "bot_task_messages", "bot_task_progress",
		"bot_task_ask_main", "bot_task_report_result",
	} {
		if s.GetTool(name) == nil {
			t.Fatalf("tool %q is not registered", name)
		}
	}
	last := func() mgmtRecordedCall {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.calls) == 0 {
			t.Fatalf("no API call recorded")
		}
		return fake.calls[len(fake.calls)-1]
	}

	// Contract fields on bot_task_create are forwarded.
	res := callBotTaskTool(t, s, "bot_task_create", map[string]any{
		"title":             "契约任务",
		"goal":              "目标 A",
		"context_refs":      []any{"msg:1", map[string]any{"type": "issue", "id": float64(5)}},
		"constraints":       []any{"约束1", "约束2"},
		"acceptance":        "验收1",
		"artifacts":         []any{"产物1"},
		"parent_session_id": float64(9),
	})
	if res.IsError {
		t.Fatalf("bot_task_create returned error: %+v", res.Content)
	}
	got := last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks" {
		t.Fatalf("create forwarded to %s %s", got.Method, got.Path)
	}
	var createBody map[string]any
	if err := json.Unmarshal([]byte(got.Body), &createBody); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	if createBody["goal"] != "目标 A" {
		t.Fatalf("goal not forwarded: %+v", createBody)
	}
	if _, ok := createBody["context_refs"]; !ok {
		t.Fatalf("context_refs not forwarded: %+v", createBody)
	}
	if len(stringListArg(createBody["constraints"])) != 2 {
		t.Fatalf("constraints not forwarded: %+v", createBody)
	}
	if len(stringListArg(createBody["acceptance"])) != 1 {
		t.Fatalf("acceptance not forwarded: %+v", createBody)
	}
	if createBody["parent_session_id"] != float64(9) {
		t.Fatalf("parent_session_id not forwarded: %+v", createBody)
	}

	// Main -> task send.
	res = callBotTaskTool(t, s, "bot_task_send_message", map[string]any{
		"session_id": float64(7), "text": "追加指令", "kind": "answer",
		"idempotency_key": "k1",
	})
	if res.IsError {
		t.Fatalf("bot_task_send_message error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks/7/messages" {
		t.Fatalf("send_message forwarded to %s %s", got.Method, got.Path)
	}
	if !strings.Contains(got.Body, `"text":"追加指令"`) || !strings.Contains(got.Body, `"kind":"answer"`) {
		t.Fatalf("send_message body=%s", got.Body)
	}

	// Timeline read with since_id.
	res = callBotTaskTool(t, s, "bot_task_messages", map[string]any{"session_id": float64(7), "since_id": float64(3)})
	if res.IsError {
		t.Fatalf("bot_task_messages error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodGet || got.Path != "/mcp/sessions/42/bot/tasks/7/messages" || got.Query != "since_id=3" {
		t.Fatalf("messages forwarded to %s %s?%s", got.Method, got.Path, got.Query)
	}

	// Task-side progress.
	res = callBotTaskTool(t, s, "bot_task_progress", map[string]any{"text": "进度 50%"})
	if res.IsError {
		t.Fatalf("bot_task_progress error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/task/progress" || !strings.Contains(got.Body, "进度 50%") {
		t.Fatalf("progress forwarded to %s %s body=%s", got.Method, got.Path, got.Body)
	}

	// Task-side question.
	res = callBotTaskTool(t, s, "bot_task_ask_main", map[string]any{
		"question": "要继续吗？", "options": []any{"是", "否"},
	})
	if res.IsError {
		t.Fatalf("bot_task_ask_main error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/task/question" {
		t.Fatalf("ask_main forwarded to %s %s", got.Method, got.Path)
	}
	if !strings.Contains(got.Body, `"question":"要继续吗？"`) || !strings.Contains(got.Body, `"options":["是","否"]`) {
		t.Fatalf("ask_main body=%s", got.Body)
	}

	// Task-side structured result.
	res = callBotTaskTool(t, s, "bot_task_report_result", map[string]any{
		"summary": "完成", "status": "done",
		"artifacts": []any{"a.md"}, "changed_files": []any{"x.go"}, "test_evidence": []any{"go test ok"},
	})
	if res.IsError {
		t.Fatalf("bot_task_report_result error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/task/result" {
		t.Fatalf("report_result forwarded to %s %s", got.Method, got.Path)
	}
	for _, want := range []string{"完成", `"status":"done"`, "a.md", "x.go", "go test ok"} {
		if !strings.Contains(got.Body, want) {
			t.Fatalf("report_result body missing %q: %s", want, got.Body)
		}
	}

	// Missing required arguments are rejected without an API call.
	fake.mu.Lock()
	before := len(fake.calls)
	fake.mu.Unlock()
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"bot_task_send_message", map[string]any{"session_id": float64(7)}},
		{"bot_task_messages", map[string]any{}},
		{"bot_task_progress", map[string]any{}},
		{"bot_task_ask_main", map[string]any{}},
		{"bot_task_report_result", map[string]any{}},
	} {
		res = callBotTaskTool(t, s, tc.name, tc.args)
		if !res.IsError {
			t.Fatalf("%s should reject missing args", tc.name)
		}
	}
	fake.mu.Lock()
	after := len(fake.calls)
	fake.mu.Unlock()
	if after != before {
		t.Fatalf("invalid calls reached API: %d -> %d", before, after)
	}
}
