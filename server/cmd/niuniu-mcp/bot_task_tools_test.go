package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func newBotTaskToolsTestServer(t *testing.T) (*server.MCPServer, *mgmtFakeAPI) {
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
	return m, fake
}

func callBotTaskTool(t *testing.T, s *server.MCPServer, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	tool := s.GetTool(name)
	if tool == nil {
		t.Fatalf("tool %q is not registered", name)
	}
	res, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: name, Arguments: args},
	})
	if err != nil {
		t.Fatalf("%s handler transport error: %v", name, err)
	}
	return res
}

func TestBotTaskTools_RegisteredAndForwarded(t *testing.T) {
	s, fake := newBotTaskToolsTestServer(t)
	for _, name := range []string{
		"bot_task_create", "bot_task_list", "bot_task_start", "bot_task_continue", "bot_task_get",
		"bot_task_stop", "bot_task_delete",
	} {
		if s.GetTool(name) == nil {
			t.Errorf("tool %q is not registered", name)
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

	res := callBotTaskTool(t, s, "bot_task_stop", map[string]any{"session_id": float64(7)})
	if res.IsError {
		t.Fatalf("bot_task_stop returned error: %+v", res.Content)
	}
	got := last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks/7/stop" {
		t.Fatalf("stop forwarded to %s %s", got.Method, got.Path)
	}

	res = callBotTaskTool(t, s, "bot_task_delete", map[string]any{"session_id": float64(9)})
	if res.IsError {
		t.Fatalf("bot_task_delete returned error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodDelete || got.Path != "/mcp/sessions/42/bot/tasks/9" {
		t.Fatalf("delete forwarded to %s %s", got.Method, got.Path)
	}

	// Missing session_id is rejected without an API call.
	fake.mu.Lock()
	before := len(fake.calls)
	fake.mu.Unlock()
	for _, name := range []string{"bot_task_stop", "bot_task_delete"} {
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

func TestBotTaskTools_ContinueForwardedAndValidated(t *testing.T) {
	s, fake := newBotTaskToolsTestServer(t)
	tool := s.GetTool("bot_task_continue")
	if tool == nil {
		t.Fatalf("bot_task_continue is not registered")
	}
	if tool.Tool.Description == "" {
		t.Fatalf("bot_task_continue needs a description")
	}

	res := callBotTaskTool(t, s, "bot_task_continue", map[string]any{
		"session_id":  float64(7),
		"instruction": "修复上次遗漏的边界用例",
	})
	if res.IsError {
		t.Fatalf("bot_task_continue returned error: %+v", res.Content)
	}
	fake.mu.Lock()
	if len(fake.calls) != 1 {
		fake.mu.Unlock()
		t.Fatalf("expected 1 API call, got %d", len(fake.calls))
	}
	got := fake.calls[0]
	fake.mu.Unlock()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks/7/continue" {
		t.Fatalf("continue forwarded to %s %s", got.Method, got.Path)
	}
	if !strings.Contains(got.Body, "修复上次遗漏的边界用例") {
		t.Fatalf("continue body missing instruction: %s", got.Body)
	}

	// text is accepted as an alias for instruction.
	res = callBotTaskTool(t, s, "bot_task_continue", map[string]any{
		"session_id": float64(7),
		"text":       "继续处理同一问题",
	})
	if res.IsError {
		t.Fatalf("bot_task_continue(text alias) returned error: %+v", res.Content)
	}

	// Missing session_id or instruction is rejected without an API call.
	fake.mu.Lock()
	before := len(fake.calls)
	fake.mu.Unlock()
	for _, args := range []map[string]any{
		{"instruction": "x"},
		{"session_id": float64(7)},
		{"session_id": float64(7), "instruction": "   "},
	} {
		res = callBotTaskTool(t, s, "bot_task_continue", args)
		if !res.IsError {
			t.Fatalf("bot_task_continue should reject %+v", args)
		}
	}
	fake.mu.Lock()
	after := len(fake.calls)
	fake.mu.Unlock()
	if after != before {
		t.Fatalf("invalid calls reached API: %d -> %d", before, after)
	}
}
