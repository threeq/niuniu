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

type capturedRequest struct {
	method string
	path   string
	query  string
	auth   string
	body   map[string]any
}

func newBotMemoryFake(t *testing.T) (*apiClient, *[]capturedRequest, func()) {
	t.Helper()
	var mu sync.Mutex
	var captured []capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		mu.Lock()
		captured = append(captured, capturedRequest{
			method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
			auth: r.Header.Get("Authorization"), body: body,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/memories/999") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"BOT_MEMORY_NOT_FOUND","message":"bot memory not found"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	api := &apiClient{base: srv.URL, client: srv.Client(), authToken: "test-token"}
	return api, &captured, srv.Close
}

func callBotMemoryTool(t *testing.T, s *server.MCPServer, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	tool := s.GetTool(name)
	if tool == nil {
		t.Fatalf("tool %q is not registered", name)
	}
	res, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: name, Arguments: args},
	})
	if err != nil {
		t.Fatalf("%s handler returned a transport error: %v", name, err)
	}
	return res
}

func TestBotMemoryTools_RegisteredAndForwarded(t *testing.T) {
	api, captured, closeFn := newBotMemoryFake(t)
	defer closeFn()
	s := server.NewMCPServer("niuniu-test", "test")
	registerBotMemoryTools(s, api, "77")

	for _, name := range []string{
		"bot_memory_search", "bot_memory_list", "bot_memory_write", "bot_memory_update",
		"bot_memory_supersede", "bot_memory_forget", "bot_memory_delete", "bot_memory_restore",
	} {
		if s.GetTool(name) == nil {
			t.Fatalf("tool %q is not registered", name)
		}
	}

	// Search -> GET with query params.
	res := callBotMemoryTool(t, s, "bot_memory_search", map[string]any{
		"query": "smoke tests", "scope": "bot", "kind": "preference", "limit": float64(5),
	})
	if res.IsError || !strings.Contains(toolResultText(t, res), `"ok":true`) {
		t.Fatalf("unexpected search result: %+v", res)
	}

	// Write -> POST body carries content/scope/confidence/source/expiry/supersedes.
	res = callBotMemoryTool(t, s, "bot_memory_write", map[string]any{
		"content": "发布前先跑 smoke tests", "scope": "project", "scope_id": float64(3),
		"kind": "note", "confidence": 0.85, "source_type": "user_correction",
		"source_ref": "msg:9", "credential_ref": "credential:provider/openai",
		"expires_at": "2027-01-01T00:00:00Z", "supersedes_id": float64(4),
	})
	if res.IsError {
		t.Fatalf("unexpected write error: %s", toolResultText(t, res))
	}

	// Update -> PATCH.
	res = callBotMemoryTool(t, s, "bot_memory_update", map[string]any{
		"memory_id": float64(5), "content": "corrected", "confidence": 0.9, "clear_expiry": true,
	})
	if res.IsError {
		t.Fatalf("unexpected update error: %s", toolResultText(t, res))
	}

	// Supersede -> POST .../supersede.
	res = callBotMemoryTool(t, s, "bot_memory_supersede", map[string]any{
		"memory_id": float64(5), "content": "replacement", "source_type": "user_correction",
	})
	if res.IsError {
		t.Fatalf("unexpected supersede error: %s", toolResultText(t, res))
	}

	// Forget -> POST .../forget with optional reason.
	res = callBotMemoryTool(t, s, "bot_memory_forget", map[string]any{
		"memory_id": float64(6), "reason": "obsolete",
	})
	if res.IsError {
		t.Fatalf("unexpected forget error: %s", toolResultText(t, res))
	}

	// List -> GET .../list including deleted rows.
	res = callBotMemoryTool(t, s, "bot_memory_list", map[string]any{
		"scope": "all", "include_deleted": true, "limit": float64(10),
	})
	if res.IsError {
		t.Fatalf("unexpected list error: %s", toolResultText(t, res))
	}

	// Delete -> POST .../delete with optional reason.
	res = callBotMemoryTool(t, s, "bot_memory_delete", map[string]any{
		"memory_id": float64(7), "reason": "cleanup",
	})
	if res.IsError {
		t.Fatalf("unexpected delete error: %s", toolResultText(t, res))
	}

	// Restore -> POST .../restore.
	res = callBotMemoryTool(t, s, "bot_memory_restore", map[string]any{
		"memory_id": float64(7),
	})
	if res.IsError {
		t.Fatalf("unexpected restore error: %s", toolResultText(t, res))
	}

	reqs := *captured
	if len(reqs) != 8 {
		t.Fatalf("expected 8 forwarded requests, got %d", len(reqs))
	}
	for _, r := range reqs {
		if r.auth != "Bearer test-token" {
			t.Fatalf("missing auth header on %s %s", r.method, r.path)
		}
		if !strings.HasPrefix(r.path, "/mcp/workspaces/77/bot/memories") {
			t.Fatalf("unexpected path %s", r.path)
		}
	}

	if reqs[0].method != http.MethodGet || reqs[0].path != "/mcp/workspaces/77/bot/memories" ||
		!strings.Contains(reqs[0].query, "q=smoke+tests") || !strings.Contains(reqs[0].query, "scope=bot") ||
		!strings.Contains(reqs[0].query, "kind=preference") || !strings.Contains(reqs[0].query, "limit=5") {
		t.Fatalf("unexpected search request: %+v", reqs[0])
	}
	if reqs[1].method != http.MethodPost || reqs[1].body["content"] != "发布前先跑 smoke tests" ||
		reqs[1].body["scope"] != "project" || reqs[1].body["scope_id"] != float64(3) ||
		reqs[1].body["confidence"] != 0.85 || reqs[1].body["source_type"] != "user_correction" ||
		reqs[1].body["source_ref"] != "msg:9" || reqs[1].body["supersedes_id"] != float64(4) {
		t.Fatalf("unexpected write request: %+v", reqs[1])
	}
	if reqs[2].method != http.MethodPatch || reqs[2].path != "/mcp/workspaces/77/bot/memories/5" ||
		reqs[2].body["clear_expiry"] != true || reqs[2].body["confidence"] != 0.9 {
		t.Fatalf("unexpected update request: %+v", reqs[2])
	}
	if reqs[3].method != http.MethodPost || reqs[3].path != "/mcp/workspaces/77/bot/memories/5/supersede" ||
		reqs[3].body["content"] != "replacement" || reqs[3].body["source_type"] != "user_correction" {
		t.Fatalf("unexpected supersede request: %+v", reqs[3])
	}
	if reqs[4].method != http.MethodPost || reqs[4].path != "/mcp/workspaces/77/bot/memories/6/forget" ||
		reqs[4].body["reason"] != "obsolete" {
		t.Fatalf("unexpected forget request: %+v", reqs[4])
	}
	if reqs[5].method != http.MethodGet || reqs[5].path != "/mcp/workspaces/77/bot/memories/list" ||
		!strings.Contains(reqs[5].query, "include_deleted=true") || !strings.Contains(reqs[5].query, "scope=all") ||
		!strings.Contains(reqs[5].query, "limit=10") {
		t.Fatalf("unexpected list request: %+v", reqs[5])
	}
	if reqs[6].method != http.MethodPost || reqs[6].path != "/mcp/workspaces/77/bot/memories/7/delete" ||
		reqs[6].body["reason"] != "cleanup" {
		t.Fatalf("unexpected delete request: %+v", reqs[6])
	}
	if reqs[7].method != http.MethodPost || reqs[7].path != "/mcp/workspaces/77/bot/memories/7/restore" {
		t.Fatalf("unexpected restore request: %+v", reqs[7])
	}

	// Server errors surface as tool errors, not silent successes.
	res = callBotMemoryTool(t, s, "bot_memory_update", map[string]any{
		"memory_id": float64(999), "content": "x",
	})
	if !res.IsError {
		t.Fatal("expected not-found update to surface as a tool error")
	}
	res = callBotMemoryTool(t, s, "bot_memory_write", map[string]any{})
	if !res.IsError {
		t.Fatal("expected missing content to surface as a tool error")
	}
}
