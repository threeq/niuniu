package runtimetest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRealNiuniuAgent_MockProvider exercises the REAL niuniu-agent binary built
// from the agent/ module inside Docker, pointed at a local mock Anthropic
// /v1/messages endpoint. It verifies the full chain: workspace AGENTS.md /
// inject.md context -> per-turn bot-context-turn prompt -> real MCP client
// connecting to the real niuniu-mcp binary over stdio -> bot_memory_write tool
// call -> final reply.
func TestRealNiuniuAgent_MockProvider(t *testing.T) {
	ctx := context.Background()

	var mu sync.Mutex
	var requests []string
	callNo := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, string(body))
		callNo++
		call := callNo
		mu.Unlock()

		var resp map[string]any
		if call == 1 {
			resp = map[string]any{
				"id": "msg_fake_1", "type": "message", "role": "assistant", "model": "fake-model",
				"content": []any{map[string]any{
					"type":  "tool_use",
					"id":    "toolu_fake_1",
					"name":  "mcp__niuniu__bot_memory_write",
					"input": map[string]any{"scope": "bot", "kind": "note", "content": "REAL-NIUNIU-TOOL-MEMORY"},
				}},
				"stop_reason": "tool_use",
				"usage":       map[string]any{"input_tokens": 12, "output_tokens": 8},
			}
		} else {
			resp = map[string]any{
				"id": "msg_fake_2", "type": "message", "role": "assistant", "model": "fake-model",
				"content":     []any{map[string]any{"type": "text", "text": "REAL-NIUNIU-FINAL-REPLY"}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 20, "output_tokens": 6},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer mock.Close()

	env := newMatrixEnv(t, matrixOptions{
		commandOverrides: map[string]string{"niuniu-agent": realAgentBinPath},
		extraEnv:         map[string]string{"NIUNIU_AGENT_STREAM": "0"},
	})

	// Fake credentials only (never real secrets).
	env.createEnvAccount("real-niuniu-acct", "test-fake-api-key")
	provider := env.createEnvProvider("real-niuniu-provider",
		map[string]string{"anthropic": mock.URL}, "fake-model", "${ACCOUNT:real-niuniu-acct}")

	bot := env.createBot("niuniu", provider.ID)
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID
	mainWS, err := env.q.GetWorkspace(ctx, mainID)
	require.NoError(t, err)

	env.writeMemory(bot.ID, map[string]any{
		"scope": "bot", "kind": "preference", "source_type": "manual",
		"content": "MEM-BOT-niuniu 发布前先跑 smoke tests",
	})
	env.waitForFileContent(filepath.Join(mainWS.Path, "MEMORY.md"), "MEM-BOT-niuniu", 3*time.Second)

	ev := env.sendAndWait(mainID, "hello real niuniu smoke tests", false)
	assert.Contains(t, ev.Content, "REAL-NIUNIU-FINAL-REPLY")

	mu.Lock()
	reqs := append([]string{}, requests...)
	mu.Unlock()
	require.GreaterOrEqual(t, len(reqs), 2, "expected tool-use round trip, got %d model calls", len(reqs))

	// System prompt carries AGENTS.md (managed bot context) + inject.md.
	readFileContains(t, filepath.Join(mainWS.Path, "AGENTS.md"),
		"<!-- BEGIN niuniu:bot-context -->", "SOUL-CORE-niuniu", "POLICY-niuniu")
	readFileContains(t, filepath.Join(mainWS.Path, ".niuniu-agent", "inject.md"), "niuniu-mcp 工具族")
	readFileContains(t, filepath.Join(mainWS.Path, ".mcp.json"), "NIUNIU_MCP_TOKEN", "--workspace-id")

	firstText := anthropicRequestText(reqs[0])
	for _, want := range []string{
		"SOUL-CORE-niuniu", "POLICY-niuniu", "niuniu-mcp 工具族",
		"<!-- BEGIN niuniu:bot-context-turn -->", "MEM-BOT-niuniu",
		"mcp__niuniu__bot_memory_write", "mcp__niuniu__bot_memory_search",
	} {
		assert.Contains(t, firstText, want)
	}
	lastText := anthropicRequestText(reqs[len(reqs)-1])
	assert.Contains(t, lastText, "REAL-NIUNIU-TOOL-MEMORY",
		"second model call should carry the MCP tool_result")

	env.waitForMemory(bot.ID, 5*time.Second, func(m api.BotMemoryResponse) bool {
		return m.Content == "REAL-NIUNIU-TOOL-MEMORY" && m.Scope == "bot"
	})

	// Auto-capture should still fire on the real agent's agent_done event.
	reflection := env.sendAndWait(mainID, "不对，以后发布前先跑 smoke tests", false)
	assert.Contains(t, reflection.Content, "REAL-NIUNIU-FINAL-REPLY")
	env.waitForMemory(bot.ID, 5*time.Second, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceUserCorrection && strings.Contains(m.Content, "smoke tests")
	})

	status, sessionID := env.waitSessionIdle(mainID)
	assert.Equal(t, "idle", status)
	t.Logf("real niuniu-agent session id: %q", sessionID)
}

func anthropicRequestText(raw string) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return raw
	}
	var sb strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			sb.WriteString(t)
			sb.WriteByte('\n')
		case []any:
			for _, item := range t {
				walk(item)
			}
		case map[string]any:
			for k, item := range t {
				if k == "text" || k == "name" || k == "content" || k == "system" {
					walk(item)
				}
			}
		}
	}
	walk(doc["system"])
	walk(doc["messages"])
	walk(doc["tools"])
	return sb.String()
}
