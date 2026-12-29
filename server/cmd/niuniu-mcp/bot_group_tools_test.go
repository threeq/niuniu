package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"
)

func newBotGroupToolsTestServer(t *testing.T) (*server.MCPServer, *mgmtFakeAPI) {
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
	registerBotGroupTools(m, api, "42")
	return m, fake
}

func TestBotGroupTools_RegisteredAndForwarded(t *testing.T) {
	s, fake := newBotGroupToolsTestServer(t)
	for _, name := range []string{
		"bot_group_list", "bot_group_members", "bot_group_send", "bot_group_messages",
		"bot_group_retry_delivery",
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

	// List groups.
	res := callBotTaskTool(t, s, "bot_group_list", map[string]any{})
	if res.IsError {
		t.Fatalf("bot_group_list error: %+v", res.Content)
	}
	got := last()
	if got.Method != http.MethodGet || got.Path != "/mcp/workspaces/42/bot/groups" {
		t.Fatalf("list forwarded to %s %s", got.Method, got.Path)
	}

	// Members; missing group_id rejected.
	res = callBotTaskTool(t, s, "bot_group_members", map[string]any{})
	if !res.IsError {
		t.Fatalf("bot_group_members without group_id should error")
	}
	res = callBotTaskTool(t, s, "bot_group_members", map[string]any{"group_id": float64(7)})
	if res.IsError {
		t.Fatalf("bot_group_members error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodGet || got.Path != "/mcp/workspaces/42/bot/groups/7/members" {
		t.Fatalf("members forwarded to %s %s", got.Method, got.Path)
	}

	// Send: required args validated.
	res = callBotTaskTool(t, s, "bot_group_send", map[string]any{"group_id": float64(7)})
	if !res.IsError {
		t.Fatalf("bot_group_send without text should error")
	}
	res = callBotTaskTool(t, s, "bot_group_send", map[string]any{
		"group_id":        float64(7),
		"text":            "hello",
		"to_bot_id":       float64(3),
		"to_bot_ids":      []any{float64(3), float64(4)},
		"mentions":        []any{float64(5)},
		"reply_to":        "12",
		"thread_id":       "t-1",
		"kind":            "message",
		"idempotency_key": "idem-1",
	})
	if res.IsError {
		t.Fatalf("bot_group_send error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/workspaces/42/bot/groups/7/messages" {
		t.Fatalf("send forwarded to %s %s", got.Method, got.Path)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("decode send body: %v", err)
	}
	if body["text"] != "hello" {
		t.Fatalf("text not forwarded: %+v", body)
	}
	if body["to_bot_id"] != float64(3) {
		t.Fatalf("to_bot_id not forwarded: %+v", body)
	}
	if ids := intListArg(body["to_bot_ids"]); len(ids) != 2 || ids[0] != 3 || ids[1] != 4 {
		t.Fatalf("to_bot_ids not forwarded: %+v", body)
	}
	if ids := intListArg(body["mentions"]); len(ids) != 1 || ids[0] != 5 {
		t.Fatalf("mentions not forwarded: %+v", body)
	}
	if body["reply_to"] != float64(12) {
		t.Fatalf("reply_to string not converted: %+v", body)
	}
	if body["thread_id"] != "t-1" || body["idempotency_key"] != "idem-1" {
		t.Fatalf("thread/idempotency not forwarded: %+v", body)
	}

	// Broadcast send omits target fields.
	res = callBotTaskTool(t, s, "bot_group_send", map[string]any{"group_id": float64(7), "text": "broadcast"})
	if res.IsError {
		t.Fatalf("broadcast send error: %+v", res.Content)
	}
	got = last()
	body = map[string]any{}
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("decode broadcast body: %v", err)
	}
	if _, ok := body["to_bot_id"]; ok {
		t.Fatalf("broadcast should omit to_bot_id: %+v", body)
	}
	if _, ok := body["to_bot_ids"]; ok {
		t.Fatalf("broadcast should omit to_bot_ids: %+v", body)
	}

	// Messages read with pagination query.
	res = callBotTaskTool(t, s, "bot_group_messages", map[string]any{
		"group_id": float64(7), "limit": float64(5), "since_id": float64(2), "before_id": float64(9),
	})
	if res.IsError {
		t.Fatalf("bot_group_messages error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodGet || got.Path != "/mcp/workspaces/42/bot/groups/7/messages" {
		t.Fatalf("messages forwarded to %s %s", got.Method, got.Path)
	}
	q, err := url.ParseQuery(got.Query)
	if err != nil {
		t.Fatalf("parse query: %v", err)
	}
	if q.Get("limit") != "5" || q.Get("since_id") != "2" || q.Get("before_id") != "9" {
		t.Fatalf("unexpected query: %s", got.Query)
	}

	// Retry delivery validates required args and forwards optional target.
	res = callBotTaskTool(t, s, "bot_group_retry_delivery", map[string]any{"group_id": float64(7)})
	if !res.IsError {
		t.Fatalf("bot_group_retry_delivery without message_id should error")
	}
	res = callBotTaskTool(t, s, "bot_group_retry_delivery", map[string]any{
		"group_id": float64(7), "message_id": float64(33), "target_bot_id": float64(3),
	})
	if res.IsError {
		t.Fatalf("bot_group_retry_delivery error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/workspaces/42/bot/groups/7/messages/33/retry" {
		t.Fatalf("retry forwarded to %s %s", got.Method, got.Path)
	}
	body = map[string]any{}
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("decode retry body: %v", err)
	}
	if body["target_bot_id"] != float64(3) {
		t.Fatalf("target_bot_id not forwarded: %+v", body)
	}
	// Omit target_bot_id retries all failed targets.
	res = callBotTaskTool(t, s, "bot_group_retry_delivery", map[string]any{
		"group_id": float64(7), "message_id": float64(33),
	})
	if res.IsError {
		t.Fatalf("bot_group_retry_delivery retry-all error: %+v", res.Content)
	}
	got = last()
	body = map[string]any{}
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("decode retry-all body: %v", err)
	}
	if _, ok := body["target_bot_id"]; ok {
		t.Fatalf("retry-all should omit target_bot_id: %+v", body)
	}
}
