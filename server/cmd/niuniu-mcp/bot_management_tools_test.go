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
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type mgmtRecordedCall struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type mgmtFakeAPI struct {
	mu    sync.Mutex
	calls []mgmtRecordedCall
}

func (f *mgmtFakeAPI) last() mgmtRecordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return mgmtRecordedCall{}
	}
	return f.calls[len(f.calls)-1]
}

func newBotManagementTestServer(t *testing.T) (*server.MCPServer, *mgmtFakeAPI) {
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
	registerBotAutomationTools(m, api, "7")
	registerBotSkillTools(m, api, "7")
	registerBotConnectorTools(m, api, "7")
	registerBotMemoryTools(m, api, "7")
	registerBotMemoryManagementTools(m, api, "7")
	return m, fake
}

func callBotManagementTool(t *testing.T, s *server.MCPServer, name string, args map[string]any) *mcp.CallToolResult {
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
	if res.IsError {
		t.Fatalf("%s returned error: %v", name, res.Content)
	}
	return res
}

func TestBotManagementToolsRegistered(t *testing.T) {
	s, _ := newBotManagementTestServer(t)
	want := []string{
		"bot_automation_list", "bot_automation_get", "bot_automation_create", "bot_automation_update",
		"bot_automation_delete", "bot_automation_enable", "bot_automation_disable",
		"bot_automation_trigger", "bot_automation_runs", "bot_automation_run_get",
		"bot_skill_list", "bot_skill_get", "bot_skill_create", "bot_skill_update",
		"bot_skill_validate", "bot_skill_test", "bot_skill_enable", "bot_skill_disable",
		"bot_skill_versions", "bot_skill_rollback",
		"bot_connector_list", "bot_connector_get", "bot_connector_create", "bot_connector_update",
		"bot_connector_delete", "bot_connector_enable", "bot_connector_disable", "bot_connector_call",
		"bot_memory_list", "bot_memory_get", "bot_memory_update", "bot_memory_delete",
		"bot_memory_restore", "bot_memory_chain", "bot_memory_retrieve", "bot_memory_expire",
		"bot_memory_upkeep", "bot_memory_versions", "bot_memory_version_get",
		"bot_memory_version_diff", "bot_memory_version_undo",
	}
	for _, name := range want {
		if s.GetTool(name) == nil {
			t.Errorf("tool %q is not registered", name)
		}
	}
}

func TestBotAutomationToolsForwarding(t *testing.T) {
	s, fake := newBotManagementTestServer(t)
	base := "/mcp/workspaces/7/bot/automations"

	callBotManagementTool(t, s, "bot_automation_create", map[string]any{
		"name":         "daily",
		"project_id":   float64(3),
		"trigger_spec": map[string]any{"type": "manual"},
		"action_spec":  map[string]any{"type": "create_task", "title": "t"},
		"enabled":      true,
		"source_type":  "user_message",
		"trigger_ref":  "ref-1",
	})
	got := fake.last()
	if got.Method != http.MethodPost || got.Path != base {
		t.Fatalf("create forwarded to %s %s", got.Method, got.Path)
	}
	if !strings.Contains(got.Query, "source_type=user_message") || !strings.Contains(got.Query, "trigger_ref=ref-1") {
		t.Fatalf("control query not forwarded: %q", got.Query)
	}
	var createdBody map[string]any
	if err := json.Unmarshal([]byte(got.Body), &createdBody); err != nil {
		t.Fatalf("create body: %v", err)
	}
	if createdBody["name"] != "daily" || createdBody["project_id"] != float64(3) {
		t.Fatalf("create body=%s", got.Body)
	}
	if createdBody["action_spec"].(map[string]any)["type"] != "create_task" {
		t.Fatalf("action_spec not forwarded: %s", got.Body)
	}

	callBotManagementTool(t, s, "bot_automation_list", map[string]any{"enabled": true})
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base || !strings.Contains(got.Query, "enabled=true") {
		t.Fatalf("list: %+v", got)
	}

	callBotManagementTool(t, s, "bot_automation_get", map[string]any{"automation_id": float64(5)})
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base+"/5" {
		t.Fatalf("get: %+v", got)
	}

	callBotManagementTool(t, s, "bot_automation_update", map[string]any{
		"automation_id": float64(5), "name": "renamed", "clear_project": true,
	})
	got = fake.last()
	if got.Method != http.MethodPatch || got.Path != base+"/5" {
		t.Fatalf("update: %+v", got)
	}
	if !strings.Contains(got.Body, `"clear_project":true`) || !strings.Contains(got.Body, `"name":"renamed"`) {
		t.Fatalf("update body=%s", got.Body)
	}

	callBotManagementTool(t, s, "bot_automation_disable", map[string]any{"automation_id": float64(5)})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/5/disable" {
		t.Fatalf("disable: %+v", got)
	}

	callBotManagementTool(t, s, "bot_automation_trigger", map[string]any{
		"automation_id": float64(5), "idempotency_key": "k1",
		"approval_request_id": float64(42),
	})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/5/trigger" {
		t.Fatalf("trigger: %+v", got)
	}
	if !strings.Contains(got.Query, "approval_request_id=42") || !strings.Contains(got.Body, `"idempotency_key":"k1"`) {
		t.Fatalf("trigger forwarding: query=%q body=%s", got.Query, got.Body)
	}

	callBotManagementTool(t, s, "bot_automation_runs", map[string]any{
		"automation_id": float64(5), "status": "failed", "limit": float64(10),
	})
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base+"/5/runs" {
		t.Fatalf("runs: %+v", got)
	}
	if !strings.Contains(got.Query, "status=failed") || !strings.Contains(got.Query, "limit=10") {
		t.Fatalf("runs query=%q", got.Query)
	}

	callBotManagementTool(t, s, "bot_automation_run_get", map[string]any{
		"automation_id": float64(5), "run_id": float64(9),
	})
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base+"/5/runs/9" {
		t.Fatalf("run_get: %+v", got)
	}

	callBotManagementTool(t, s, "bot_automation_delete", map[string]any{"automation_id": float64(5)})
	got = fake.last()
	if got.Method != http.MethodDelete || got.Path != base+"/5" {
		t.Fatalf("delete: %+v", got)
	}
}

func TestBotSkillToolsForwarding(t *testing.T) {
	s, fake := newBotManagementTestServer(t)
	base := "/mcp/workspaces/7/bot/skills"

	callBotManagementTool(t, s, "bot_skill_create", map[string]any{
		"key": "k1", "name": "n1", "content": "hello skill", "scope": "project", "project_id": float64(2),
	})
	got := fake.last()
	if got.Method != http.MethodPost || got.Path != base {
		t.Fatalf("skill create: %+v", got)
	}
	if !strings.Contains(got.Body, `"content":"hello skill"`) || !strings.Contains(got.Body, `"project_id":2`) {
		t.Fatalf("skill create body=%s", got.Body)
	}

	callBotManagementTool(t, s, "bot_skill_list", map[string]any{"scope": "project", "project_id": float64(2)})
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base || !strings.Contains(got.Query, "scope=project") || !strings.Contains(got.Query, "project_id=2") {
		t.Fatalf("skill list: %+v", got)
	}

	callBotManagementTool(t, s, "bot_skill_update", map[string]any{
		"skill_id": float64(4), "content": "updated skill", "base_version": float64(1),
	})
	got = fake.last()
	if got.Method != http.MethodPatch || got.Path != base+"/4" || !strings.Contains(got.Body, `"base_version":1`) {
		t.Fatalf("skill update: %+v body=%s", got, got.Body)
	}

	callBotManagementTool(t, s, "bot_skill_validate", map[string]any{"skill_id": float64(4), "content": "candidate"})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/4/validate" {
		t.Fatalf("skill validate: %+v", got)
	}

	callBotManagementTool(t, s, "bot_skill_test", map[string]any{
		"skill_id": float64(4), "input": map[string]any{"name": "x"},
	})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/4/test" || !strings.Contains(got.Body, `"input"`) {
		t.Fatalf("skill test: %+v body=%s", got, got.Body)
	}

	callBotManagementTool(t, s, "bot_skill_enable", map[string]any{"skill_id": float64(4)})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/4/enable" {
		t.Fatalf("skill enable: %+v", got)
	}

	callBotManagementTool(t, s, "bot_skill_versions", map[string]any{"skill_id": float64(4)})
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base+"/4/versions" {
		t.Fatalf("skill versions: %+v", got)
	}

	callBotManagementTool(t, s, "bot_skill_rollback", map[string]any{"skill_id": float64(4), "version": float64(1), "summary": "back"})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/4/rollback" || !strings.Contains(got.Body, `"version":1`) {
		t.Fatalf("skill rollback: %+v body=%s", got, got.Body)
	}
}

func TestBotConnectorToolsForwarding(t *testing.T) {
	s, fake := newBotManagementTestServer(t)
	base := "/mcp/workspaces/7/bot/connectors"

	callBotManagementTool(t, s, "bot_connector_create", map[string]any{
		"kind": "mcp", "key": "demo", "target_ref": "mcp.server.demo",
		"allowed_operations": []any{"read"}, "approval_mode": "always",
	})
	got := fake.last()
	if got.Method != http.MethodPost || got.Path != base {
		t.Fatalf("connector create: %+v", got)
	}
	if !strings.Contains(got.Body, `"kind":"mcp"`) || !strings.Contains(got.Body, `"allowed_operations":["read"]`) {
		t.Fatalf("connector create body=%s", got.Body)
	}

	callBotManagementTool(t, s, "bot_connector_list", nil)
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base {
		t.Fatalf("connector list: %+v", got)
	}

	callBotManagementTool(t, s, "bot_connector_update", map[string]any{
		"connector_id": float64(3), "name": "renamed", "allowed_operations": []any{"read", "write"},
	})
	got = fake.last()
	if got.Method != http.MethodPatch || got.Path != base+"/3" || !strings.Contains(got.Body, `"name":"renamed"`) {
		t.Fatalf("connector update: %+v body=%s", got, got.Body)
	}

	callBotManagementTool(t, s, "bot_connector_disable", map[string]any{"connector_id": float64(3)})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/3/disable" {
		t.Fatalf("connector disable: %+v", got)
	}

	callBotManagementTool(t, s, "bot_connector_call", map[string]any{
		"connector": "demo", "operation": "read", "input": map[string]any{"q": "x"},
		"idempotency_key": "idem",
	})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/call" {
		t.Fatalf("connector call: %+v", got)
	}
	if !strings.Contains(got.Body, `"connector":"demo"`) || !strings.Contains(got.Body, `"operation":"read"`) {
		t.Fatalf("connector call body=%s", got.Body)
	}

	callBotManagementTool(t, s, "bot_connector_delete", map[string]any{"connector_id": float64(3)})
	got = fake.last()
	if got.Method != http.MethodDelete || got.Path != base+"/3" {
		t.Fatalf("connector delete: %+v", got)
	}
}

func TestBotMemoryManagementToolsForwarding(t *testing.T) {
	s, fake := newBotManagementTestServer(t)
	base := "/mcp/workspaces/7/bot"

	callBotManagementTool(t, s, "bot_memory_list", map[string]any{
		"scope": "bot", "query": "简报", "include_deleted": true, "limit": float64(20),
	})
	got := fake.last()
	if got.Method != http.MethodGet || got.Path != base+"/memories/list" {
		t.Fatalf("memory list: %+v", got)
	}
	if !strings.Contains(got.Query, "scope=bot") || !strings.Contains(got.Query, "include_deleted=true") {
		t.Fatalf("memory list query=%q", got.Query)
	}

	callBotManagementTool(t, s, "bot_memory_get", map[string]any{"memory_id": float64(8)})
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base+"/memories/8" {
		t.Fatalf("memory get: %+v", got)
	}

	callBotManagementTool(t, s, "bot_memory_update", map[string]any{
		"memory_id": float64(8), "content": "new content", "confidence": 0.9,
	})
	got = fake.last()
	if got.Method != http.MethodPatch || got.Path != base+"/memories/8" {
		t.Fatalf("memory update: %+v", got)
	}
	if !strings.Contains(got.Body, `"content":"new content"`) || !strings.Contains(got.Body, `"confidence":0.9`) {
		t.Fatalf("memory update body=%s", got.Body)
	}

	callBotManagementTool(t, s, "bot_memory_delete", map[string]any{"memory_id": float64(8)})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/memories/8/delete" {
		t.Fatalf("memory delete: %+v", got)
	}

	callBotManagementTool(t, s, "bot_memory_restore", map[string]any{"memory_id": float64(8)})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/memories/8/restore" {
		t.Fatalf("memory restore: %+v", got)
	}

	callBotManagementTool(t, s, "bot_memory_retrieve", map[string]any{
		"scopes": []any{map[string]any{"scope": "bot"}}, "query": "q",
	})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/memory-retrieve" {
		t.Fatalf("memory retrieve: %+v", got)
	}

	callBotManagementTool(t, s, "bot_memory_upkeep", nil)
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/memory-upkeep/run" {
		t.Fatalf("memory upkeep: %+v", got)
	}

	callBotManagementTool(t, s, "bot_memory_versions", nil)
	got = fake.last()
	if got.Method != http.MethodGet || got.Path != base+"/memory-versions" {
		t.Fatalf("memory versions: %+v", got)
	}

	callBotManagementTool(t, s, "bot_memory_version_undo", map[string]any{"version_id": float64(2)})
	got = fake.last()
	if got.Method != http.MethodPost || got.Path != base+"/memory-versions/2/undo" {
		t.Fatalf("memory version undo: %+v", got)
	}
}
