package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestBotIMTools_RegisteredAndForwarded(t *testing.T) {
	var mu sync.Mutex
	var calls []mgmtRecordedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, mgmtRecordedCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(body)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"sent","sent":1}`))
	}))
	t.Cleanup(srv.Close)
	api := &apiClient{base: srv.URL, client: srv.Client(), authToken: "tok"}
	s := server.NewMCPServer("niuniu-test", "test")
	registerBotIMTools(s, api, "77")

	for _, name := range []string{"bot_send_im_message", "send_im_message", "bot_im_bindings_list"} {
		if s.GetTool(name) == nil {
			t.Fatalf("tool %q is not registered", name)
		}
	}
	last := func() mgmtRecordedCall {
		mu.Lock()
		defer mu.Unlock()
		return calls[len(calls)-1]
	}
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		tool := s.GetTool(name)
		res, err := tool.Handler(context.Background(), mcp.CallToolRequest{
			Params: mcp.CallToolParams{Name: name, Arguments: args},
		})
		if err != nil {
			t.Fatalf("%s transport error: %v", name, err)
		}
		return res
	}

	res := call("bot_send_im_message", map[string]any{
		"message":             "构建完成",
		"target":              "binding",
		"binding_id":          float64(12),
		"thread_id":           "th_1",
		"reply_to_message_id": "om_9",
		"idempotency_key":     "send-1",
		"source_type":         "user_message",
		"trigger_ref":         "ref-1",
	})
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res.Content)
	}
	got := last()
	if got.Method != http.MethodPost || got.Path != "/mcp/workspaces/77/bot/im/messages" {
		t.Fatalf("forwarded to %s %s", got.Method, got.Path)
	}
	if !strings.Contains(got.Query, "source_type=user_message") || !strings.Contains(got.Query, "trigger_ref=ref-1") {
		t.Fatalf("control query missing: %q", got.Query)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["message"] != "构建完成" || body["target"] != "binding" || body["binding_id"] != float64(12) ||
		body["thread_id"] != "th_1" || body["reply_to_message_id"] != "om_9" || body["idempotency_key"] != "send-1" {
		t.Fatalf("unexpected body: %s", got.Body)
	}

	// Alias tool + approval_request_id forwarding.
	res = call("send_im_message", map[string]any{
		"message":             "审批后发送",
		"target":              "notify",
		"approval_request_id": float64(9),
	})
	if res.IsError {
		t.Fatalf("alias error: %+v", res.Content)
	}
	got = last()
	body = map[string]any{}
	_ = json.Unmarshal([]byte(got.Body), &body)
	if body["target"] != "notify" || body["approval_request_id"] != float64(9) {
		t.Fatalf("alias body: %s", got.Body)
	}

	// Bindings listing.
	res = call("bot_im_bindings_list", map[string]any{})
	if res.IsError {
		t.Fatalf("list error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodGet || got.Path != "/mcp/workspaces/77/bot/im/bindings" {
		t.Fatalf("list forwarded to %s %s", got.Method, got.Path)
	}

	// Missing message is an error.
	res = call("bot_send_im_message", map[string]any{"target": "notify"})
	if !res.IsError {
		t.Fatalf("expected missing message error")
	}
}
