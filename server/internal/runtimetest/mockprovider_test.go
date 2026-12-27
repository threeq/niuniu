package runtimetest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// mockProvider is a local, in-process Anthropic + OpenAI compatible mock
// provider used by the real-CLI smoke tests. Every request is recorded so the
// test can prove the real CLI actually reached this mock (and carried the
// injected instruction/context/tool definitions). It never contacts any
// external service and needs no real credentials.
//
// Supported surfaces (matched by path suffix so base URLs with or without /v1
// both work):
//   - POST .../messages            (Anthropic Messages API, streaming + JSON)
//   - POST .../messages/count_tokens
//   - POST .../responses           (OpenAI Responses API, streaming + JSON)
//   - POST .../chat/completions    (OpenAI Chat Completions, streaming + JSON)
//   - GET  .../models
//
// When the client advertises an MCP tool whose name contains bot_memory_write
// and toolCall is enabled, the mock answers the first call with a tool_use /
// tool_call / function_call for that tool (writing memory via the real
// niuniu-mcp child spawned by the CLI). The follow-up request (carrying the
// tool result) gets the final text reply.
type mockProvider struct {
	srv *httptest.Server

	cliName  string
	toolCall bool

	mu         sync.Mutex
	requests   []mockRequest
	toolIssued bool
}

type mockRequest struct {
	Method string
	Path   string
	Body   string
}

func newMockProvider(t *testing.T, cliName string, toolCall bool) *mockProvider {
	t.Helper()
	m := &mockProvider{cliName: cliName, toolCall: toolCall}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockProvider) URL() string { return m.srv.URL }

func (m *mockProvider) toolMemoryContent() string {
	return "REAL-CLI-TOOL-MEMORY-" + m.cliName
}

func (m *mockProvider) finalReply() string {
	return "REAL-CLI-" + strings.ToUpper(m.cliName) + "-FINAL-REPLY"
}

func (m *mockProvider) record(r *http.Request, body []byte) {
	m.mu.Lock()
	m.requests = append(m.requests, mockRequest{Method: r.Method, Path: r.URL.Path, Body: string(body)})
	m.mu.Unlock()
	if dir := strings.TrimSpace(os.Getenv("NIUNIU_MOCK_DUMP_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		name := fmt.Sprintf("%s/%s-req-%d-%s.json", dir, m.cliName, len(m.Requests()), strings.ReplaceAll(strings.Trim(r.URL.Path, "/"), "/", "_"))
		_ = os.WriteFile(name, body, 0o644)
	}
}

func (m *mockProvider) Requests() []mockRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mockRequest(nil), m.requests...)
}

// RequestText joins all recorded request paths + bodies, for marker assertions.
func (m *mockProvider) RequestText() string {
	var sb strings.Builder
	for _, r := range m.Requests() {
		sb.WriteString(r.Path)
		sb.WriteByte('\n')
		sb.WriteString(r.Body)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// ToolNames returns every tool name advertised in recorded requests.
func (m *mockProvider) ToolNames() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range m.Requests() {
		for _, name := range extractToolNames(r.Body) {
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

func extractToolNames(raw string) []string {
	var doc map[string]any
	if json.Unmarshal([]byte(raw), &doc) != nil {
		return nil
	}
	items, _ := doc["tools"].([]any)
	tools := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if tm, ok := item.(map[string]any); ok {
			tools = append(tools, tm)
		}
	}
	return flatToolNames(tools)
}

func (m *mockProvider) claimToolCall() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.toolIssued {
		return false
	}
	m.toolIssued = true
	return true
}

func (m *mockProvider) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.record(r, body)
	path := strings.TrimRight(r.URL.Path, "/")

	switch {
	case strings.HasSuffix(path, "/count_tokens"):
		writeJSON(w, map[string]any{"input_tokens": 10})
	case strings.HasSuffix(path, "/messages"):
		m.handleAnthropic(w, body)
	case strings.HasSuffix(path, "/responses"):
		m.handleResponses(w, body)
	case strings.HasSuffix(path, "/chat/completions"):
		m.handleChatCompletions(w, body)
	case strings.HasSuffix(path, "/props"):
		writeJSON(w, map[string]any{"model": "fake-model"})
	case strings.HasSuffix(path, "/models"):
		writeJSON(w, map[string]any{
			"object": "list",
			"data": []any{map[string]any{
				"id": "fake-model", "object": "model", "created": 0, "owned_by": "niuniu-mock",
			}},
		})
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": "mock provider: unsupported path " + r.URL.Path, "type": "not_found"},
		})
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeSSE(w http.ResponseWriter, event string, data any) {
	raw, _ := json.Marshal(data)
	if event != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", event)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func newSSEHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
}

func pickTool(tools []string) string {
	for _, n := range tools {
		if strings.Contains(strings.ToLower(n), "bot_memory_write") {
			return n
		}
	}
	return ""
}

func pickToolMaps(tools []map[string]any) string {
	return pickTool(flatToolNames(tools))
}

// flatToolNames returns tool names from a request's tools array, expanding
// nested namespace tool groups (e.g. Codex app-server's
// {type:"namespace", name:"mcp__niuniu", tools:[{type:"function", name:"bot_memory_write"}]})
// into their callable flat name "mcp__niuniu__bot_memory_write".
func flatToolNames(tools []map[string]any) []string {
	var names []string
	for _, tm := range tools {
		prefix := ""
		if name, _ := tm["name"].(string); name != "" {
			names = append(names, name)
			prefix = name
		}
		if fn, ok := tm["function"].(map[string]any); ok {
			if name, _ := fn["name"].(string); name != "" {
				names = append(names, name)
			}
		}
		if nested, ok := tm["tools"].([]any); ok {
			var nestedMaps []map[string]any
			for _, item := range nested {
				if m, ok := item.(map[string]any); ok {
					nestedMaps = append(nestedMaps, m)
				}
			}
			for _, n := range flatToolNames(nestedMaps) {
				if prefix != "" {
					n = prefix + "__" + n
				}
				names = append(names, n)
			}
		}
	}
	return names
}

// pickMemoryToolWithNamespace finds the MCP memory-write tool in a Responses
// API tools array, returning (toolName, namespace). Namespaced tool groups
// (Codex app-server) must be called with name=<nested tool> and
// namespace=<group name> in the function_call item.
func pickMemoryToolWithNamespace(tools []map[string]any) (string, string) {
	for _, tm := range tools {
		if name, _ := tm["name"].(string); name != "" && strings.Contains(name, "bot_memory_write") {
			return name, ""
		}
		if fn, ok := tm["function"].(map[string]any); ok {
			if name, _ := fn["name"].(string); strings.Contains(name, "bot_memory_write") {
				return name, ""
			}
		}
		if nested, ok := tm["tools"].([]any); ok {
			ns, _ := tm["name"].(string)
			for _, item := range nested {
				nm, _ := item.(map[string]any)
				if nm == nil {
					continue
				}
				if name, _ := nm["name"].(string); strings.Contains(name, "bot_memory_write") {
					return name, ns
				}
				if fn, ok := nm["function"].(map[string]any); ok {
					if name, _ := fn["name"].(string); strings.Contains(name, "bot_memory_write") {
						return name, ns
					}
				}
			}
		}
	}
	return "", ""
}

func hasToolNamed(tools []map[string]any, want string) bool {
	for _, n := range flatToolNames(tools) {
		if n == want {
			return true
		}
	}
	return false
}

func (m *mockProvider) toolInputJSON() string {
	b, _ := json.Marshal(map[string]any{
		"scope": "bot", "kind": "note", "content": m.toolMemoryContent(),
	})
	return string(b)
}

// --- Anthropic /v1/messages -----------------------------------------------

func (m *mockProvider) handleAnthropic(w http.ResponseWriter, raw []byte) {
	var req struct {
		Stream   bool             `json:"stream"`
		Model    string           `json:"model"`
		Messages json.RawMessage  `json:"messages"`
		Tools    []map[string]any `json:"tools"`
	}
	_ = json.Unmarshal(raw, &req)
	model := req.Model
	if model == "" {
		model = "fake-model"
	}
	resultIDs := anthropicToolResultIDs(req.Messages)
	toolName := pickToolMaps(req.Tools)
	searchName := pickToolMaps(req.Tools)
	for _, t := range req.Tools {
		if n, _ := t["name"].(string); n == "ToolSearch" {
			searchName = n
		}
	}

	var wantTool bool
	var callName, callID string
	callArgs := m.toolInputJSON()
	if m.toolCall {
		switch {
		case toolName != "" && !resultIDs["toolu_write_1"]:
			// Direct MCP tool in the top-level tools array.
			wantTool, callName, callID = true, toolName, "toolu_write_1"
		case toolName == "" && searchName != "" && deferredToolName(raw) != "":
			// Newer Claude Code defers MCP tools behind ToolSearch: first ask
			// for the schema, then call the tool, then finish.
			deferred := deferredToolName(raw)
			switch {
			case !resultIDs["toolu_search_1"]:
				wantTool, callName, callID = true, "ToolSearch", "toolu_search_1"
				callArgs = `{"query":"select:` + deferred + `"}`
			case !resultIDs["toolu_write_1"]:
				wantTool, callName, callID = true, deferred, "toolu_write_1"
			}
		}
	}
	text := m.finalReply()

	if !req.Stream {
		content := []any{map[string]any{"type": "text", "text": text}}
		stop := "end_turn"
		if wantTool {
			content = []any{map[string]any{
				"type": "tool_use", "id": callID, "name": callName,
				"input": json.RawMessage(callArgs),
			}}
			stop = "tool_use"
		}
		writeJSON(w, map[string]any{
			"id": "msg_mock", "type": "message", "role": "assistant", "model": model,
			"content": content, "stop_reason": stop, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
		return
	}

	newSSEHeaders(w)
	writeSSE(w, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": "msg_mock", "type": "message", "role": "assistant", "model": model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 10, "output_tokens": 1},
		},
	})
	if wantTool {
		writeSSE(w, "content_block_start", map[string]any{
			"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "tool_use", "id": callID, "name": callName, "input": map[string]any{}},
		})
		writeSSE(w, "content_block_delta", map[string]any{
			"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": callArgs},
		})
		writeSSE(w, "content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		writeSSE(w, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": "tool_use", "stop_sequence": nil},
			"usage": map[string]any{"output_tokens": 5},
		})
		writeSSE(w, "message_stop", map[string]any{"type": "message_stop"})
		return
	}
	writeSSE(w, "content_block_start", map[string]any{
		"type": "content_block_start", "index": 0,
		"content_block": map[string]any{"type": "text", "text": ""},
	})
	writeSSE(w, "content_block_delta", map[string]any{
		"type": "content_block_delta", "index": 0,
		"delta": map[string]any{"type": "text_delta", "text": text},
	})
	writeSSE(w, "content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	writeSSE(w, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": 5},
	})
	writeSSE(w, "message_stop", map[string]any{"type": "message_stop"})
}

func anthropicToolResultIDs(raw json.RawMessage) map[string]bool {
	out := map[string]bool{}
	var msgs []any
	if json.Unmarshal(raw, &msgs) != nil {
		return out
	}
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, item := range t {
				walk(item)
			}
		case map[string]any:
			if typ, _ := t["type"].(string); typ == "tool_result" {
				if id, _ := t["tool_use_id"].(string); id != "" {
					out[id] = true
				}
			}
			for _, item := range t {
				walk(item)
			}
		}
	}
	walk(msgs)
	return out
}

// deferredToolName returns the MCP memory-write tool name mentioned in the
// request (e.g. from Claude Code's deferred-tools system reminder), or "".
func deferredToolName(raw []byte) string {
	s := string(raw)
	idx := strings.Index(s, "bot_memory_write")
	if idx < 0 {
		return ""
	}
	isIdent := func(b byte) bool {
		return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
	}
	// The body is JSON: a literal newline in the prompt is the two bytes \n,
	// so do not absorb an identifier char that is really the tail of an escape.
	start := idx
	for start > 0 && isIdent(s[start-1]) {
		if s[start-1] == 'n' && start >= 2 && s[start-2] == '\\' {
			break
		}
		start--
	}
	end := idx + len("bot_memory_write")
	for end < len(s) && isIdent(s[end]) {
		end++
	}
	name := s[start:end]
	if strings.HasPrefix(name, "mcp__") && strings.HasSuffix(name, "bot_memory_write") {
		return name
	}
	// Prefer the canonical mcp__server__tool token from the request (deferred
	// tool lists / MCP server registries carry it; instruction text may mention
	// the bare tool name first).
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], "mcp__")
		if j < 0 {
			break
		}
		j += i
		k := j
		for k < len(s) && isIdent(s[k]) {
			k++
		}
		cand := s[j:k]
		if strings.HasSuffix(cand, "bot_memory_write") {
			return cand
		}
		i = j + len("mcp__")
	}
	if name == "" {
		return "bot_memory_write"
	}
	return name
}

// --- OpenAI /v1/chat/completions ------------------------------------------

func (m *mockProvider) handleChatCompletions(w http.ResponseWriter, raw []byte) {
	var req struct {
		Stream   bool             `json:"stream"`
		Model    string           `json:"model"`
		Messages json.RawMessage  `json:"messages"`
		Tools    []map[string]any `json:"tools"`
	}
	_ = json.Unmarshal(raw, &req)
	model := req.Model
	if model == "" {
		model = "fake-model"
	}
	hasToolResult := chatHasToolResult(req.Messages)
	toolName := pickToolMaps(req.Tools)
	var callName, callArgs string
	if m.toolCall {
		if toolName != "" {
			if !hasToolResult && m.claimToolCall() {
				callName = toolName
				callArgs = m.toolInputJSON()
			}
		} else if deferred := deferredToolName(raw); deferred != "" && hasToolNamed(req.Tools, "tool_call") {
			// Qwen Code defers MCP tools behind tool_search + tool_call: first
			// request the schema, then invoke the deferred tool through the proxy.
			hasSearch := hasToolNamed(req.Tools, "tool_search")
			switch {
			case hasSearch && !chatAssistantCalled(req.Messages, "tool_search"):
				callName = "tool_search"
				callArgs = fmt.Sprintf(`{"query":"select:%s"}`, deferred)
			case hasSearch && !chatAssistantCalled(req.Messages, "tool_call"):
				callName = "tool_call"
				callArgs = m.qwenProxyToolCallJSON()
			case !hasSearch && !hasToolResult && m.claimToolCall():
				callName = "tool_call"
				callArgs = m.qwenProxyToolCallJSON()
			}
		}
	}
	wantTool := callName != ""
	text := m.finalReply()
	if sp, ok := chatSpecialReply(req.Messages); ok {
		text = sp
		wantTool, callName, callArgs = false, "", ""
	}
	usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}

	if !req.Stream {
		msg := map[string]any{"role": "assistant", "content": text}
		finish := "stop"
		if wantTool {
			msg = map[string]any{
				"role": "assistant", "content": nil,
				"tool_calls": []any{map[string]any{
					"id": "call_mock_1", "type": "function",
					"function": map[string]any{"name": callName, "arguments": callArgs},
				}},
			}
			finish = "tool_calls"
		}
		writeJSON(w, map[string]any{
			"id": "chatcmpl_mock", "object": "chat.completion", "created": 1, "model": model,
			"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
			"usage":   usage,
		})
		return
	}

	newSSEHeaders(w)
	chunk := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{
			"id": "chatcmpl_mock", "object": "chat.completion.chunk", "created": 1, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		}
	}
	if wantTool {
		writeSSE(w, "", chunk(map[string]any{
			"role": "assistant",
			"tool_calls": []any{map[string]any{
				"index": 0, "id": "call_mock_1", "type": "function",
				"function": map[string]any{"name": callName, "arguments": ""},
			}},
		}, nil))
		writeSSE(w, "", chunk(map[string]any{
			"tool_calls": []any{map[string]any{
				"index": 0, "function": map[string]any{"arguments": callArgs},
			}},
		}, nil))
		writeSSE(w, "", chunk(map[string]any{}, "tool_calls"))
	} else {
		writeSSE(w, "", chunk(map[string]any{"role": "assistant", "content": text}, nil))
		writeSSE(w, "", chunk(map[string]any{}, "stop"))
	}
	writeSSE(w, "", map[string]any{
		"id": "chatcmpl_mock", "object": "chat.completion.chunk", "created": 1, "model": model,
		"choices": []any{}, "usage": usage,
	})
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func chatAssistantCalled(raw json.RawMessage, fnName string) bool {
	var msgs []map[string]any
	if json.Unmarshal(raw, &msgs) != nil {
		return false
	}
	for _, msg := range msgs {
		if role, _ := msg["role"].(string); role != "assistant" {
			continue
		}
		calls, _ := msg["tool_calls"].([]any)
		for _, call := range calls {
			cm, _ := call.(map[string]any)
			fn, _ := cm["function"].(map[string]any)
			if name, _ := fn["name"].(string); name == fnName {
				return true
			}
		}
	}
	return false
}

func chatHasToolResult(raw json.RawMessage) bool {
	var msgs []map[string]any
	if json.Unmarshal(raw, &msgs) != nil {
		return strings.Contains(string(raw), `"role":"tool"`) || strings.Contains(string(raw), `"tool_call_id"`)
	}
	for _, msg := range msgs {
		if role, _ := msg["role"].(string); role == "tool" {
			return true
		}
		if _, ok := msg["tool_call_id"]; ok {
			return true
		}
	}
	return false
}

// chatSpecialReply answers the small auxiliary model calls some real CLIs make
// during startup/session setup (omp's provider arithmetic probe and MCP routing
// hint) so they settle immediately instead of spinning through retries.
func chatSpecialReply(raw json.RawMessage) (string, bool) {
	var msgs []map[string]any
	if json.Unmarshal(raw, &msgs) != nil {
		return "", false
	}
	var last string
	for _, msg := range msgs {
		if role, _ := msg["role"].(string); role != "user" {
			continue
		}
		switch c := msg["content"].(type) {
		case string:
			last = c
		case []any:
			var sb strings.Builder
			for _, item := range c {
				if m, ok := item.(map[string]any); ok {
					if t, _ := m["text"].(string); t != "" {
						sb.WriteString(t)
					}
				}
			}
			last = sb.String()
		}
	}
	switch {
	case strings.Contains(last, "17 times 23"):
		return "391", true
	case strings.Contains(last, "Generate a short title"):
		return "Goose smoke test", true
	case strings.Contains(last, "Write one routing hint"):
		return "Use the niuniu tool group for Bot memory, tasks, and workspace operations.", true
	}
	return "", false
}

func (m *mockProvider) qwenProxyToolCallJSON() string {
	b, _ := json.Marshal(map[string]any{
		"name": "mcp__niuniu__bot_memory_write",
		"arguments": map[string]any{
			"scope": "bot", "kind": "note", "content": m.toolMemoryContent(),
		},
	})
	return string(b)
}

// --- OpenAI /v1/responses --------------------------------------------------

func (m *mockProvider) handleResponses(w http.ResponseWriter, raw []byte) {
	var req struct {
		Stream bool             `json:"stream"`
		Model  string           `json:"model"`
		Input  json.RawMessage  `json:"input"`
		Tools  []map[string]any `json:"tools"`
	}
	_ = json.Unmarshal(raw, &req)
	model := req.Model
	if model == "" {
		model = "fake-model"
	}
	hasToolResult := strings.Contains(string(req.Input), `"function_call_output"`)
	toolName, toolNamespace := pickMemoryToolWithNamespace(req.Tools)
	wantTool := m.toolCall && toolName != "" && !hasToolResult && m.claimToolCall()
	text := m.finalReply()
	usage := map[string]any{
		"input_tokens": 10, "input_tokens_details": map[string]any{"cached_tokens": 0},
		"output_tokens": 5, "output_tokens_details": map[string]any{"reasoning_tokens": 0},
		"total_tokens": 15,
	}

	var outputItem map[string]any
	var events []struct {
		event string
		data  map[string]any
	}
	if wantTool {
		itemAdded := map[string]any{
			"id": "fc_mock_1", "type": "function_call", "status": "in_progress",
			"call_id": "call_mock_1", "name": toolName, "arguments": "",
		}
		outputItem = map[string]any{
			"id": "fc_mock_1", "type": "function_call", "status": "completed",
			"call_id": "call_mock_1", "name": toolName, "arguments": m.toolInputJSON(),
		}
		if toolNamespace != "" {
			itemAdded["namespace"] = toolNamespace
			outputItem["namespace"] = toolNamespace
		}
		events = []struct {
			event string
			data  map[string]any
		}{
			{"response.output_item.added", map[string]any{
				"type": "response.output_item.added", "output_index": 0,
				"item": itemAdded,
			}},
			{"response.function_call_arguments.delta", map[string]any{
				"type": "response.function_call_arguments.delta", "item_id": "fc_mock_1", "output_index": 0,
				"delta": m.toolInputJSON(),
			}},
			{"response.function_call_arguments.done", map[string]any{
				"type": "response.function_call_arguments.done", "item_id": "fc_mock_1", "output_index": 0,
				"arguments": m.toolInputJSON(),
			}},
			{"response.output_item.done", map[string]any{
				"type": "response.output_item.done", "output_index": 0, "item": outputItem,
			}},
		}
	} else {
		part := map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
		outputItem = map[string]any{
			"id": "msg_mock_1", "type": "message", "status": "completed", "role": "assistant",
			"content": []any{part},
		}
		events = []struct {
			event string
			data  map[string]any
		}{
			{"response.output_item.added", map[string]any{
				"type": "response.output_item.added", "output_index": 0,
				"item": map[string]any{
					"id": "msg_mock_1", "type": "message", "status": "in_progress",
					"role": "assistant", "content": []any{},
				},
			}},
			{"response.content_part.added", map[string]any{
				"type": "response.content_part.added", "item_id": "msg_mock_1", "output_index": 0,
				"content_index": 0, "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
			}},
			{"response.output_text.delta", map[string]any{
				"type": "response.output_text.delta", "item_id": "msg_mock_1", "output_index": 0,
				"content_index": 0, "delta": text,
			}},
			{"response.output_text.done", map[string]any{
				"type": "response.output_text.done", "item_id": "msg_mock_1", "output_index": 0,
				"content_index": 0, "text": text,
			}},
			{"response.content_part.done", map[string]any{
				"type": "response.content_part.done", "item_id": "msg_mock_1", "output_index": 0,
				"content_index": 0, "part": part,
			}},
			{"response.output_item.done", map[string]any{
				"type": "response.output_item.done", "output_index": 0, "item": outputItem,
			}},
		}
	}

	fullResponse := map[string]any{
		"id": "resp_mock_1", "object": "response", "status": "completed", "model": model,
		"output": []any{outputItem}, "usage": usage,
	}
	if !req.Stream {
		writeJSON(w, fullResponse)
		return
	}
	newSSEHeaders(w)
	writeSSE(w, "response.created", map[string]any{
		"type": "response.created", "sequence_number": 0,
		"response": map[string]any{
			"id": "resp_mock_1", "object": "response", "status": "in_progress", "model": model,
			"output": []any{}, "usage": nil,
		},
	})
	for i, ev := range events {
		if ev.data["sequence_number"] == nil {
			ev.data["sequence_number"] = i + 1
		}
		writeSSE(w, ev.event, ev.data)
	}
	completed := map[string]any{"type": "response.completed", "sequence_number": len(events) + 1, "response": fullResponse}
	writeSSE(w, "response.completed", completed)
}
