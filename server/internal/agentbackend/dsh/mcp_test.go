package dsh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSessionNewIncludesMcpServers pins that both niuniu-mcp and scene-declared
// MCP servers are handed to DSH at session/new.
func TestSessionNewIncludesMcpServers(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "mcp.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_MCP_MARKER="+marker)
		o.McpServers = []McpServer{
			{Name: "niuniu-mcp", Command: "niuniu-mcp", Args: []string{"--stdio"}},
			{Name: "scene-filesystem", URL: "https://mcp.example.com/mcp"},
		}
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "niuniu-mcp")
	assert.Contains(t, string(raw), "scene-filesystem")
}

// TestSSEMcpRejected: ACP has no SSE transport in this integration; a scene
// that declares one must fail loudly rather than be silently dropped.
func TestSSEMcpRejected(t *testing.T) {
	err := ValidateMcpServers([]McpServer{{
		Name: "x",
		URL:  "https://x.example.com/sse",
		Type: McpTransportSSE,
	}})
	require.Error(t, err)
	assert.Contains(t, strings.ToUpper(err.Error()), "SSE")
}

func TestValidateMcpServersAcceptsStdioAndHTTP(t *testing.T) {
	require.NoError(t, ValidateMcpServers([]McpServer{
		{Name: "local", Command: "niuniu-mcp", Args: []string{"--stdio"}},
		{Name: "remote", URL: "https://mcp.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer x"}},
	}))

	assert.Error(t, ValidateMcpServers([]McpServer{{Name: "no-transport"}}))
	assert.Error(t, ValidateMcpServers([]McpServer{{Name: "both", Command: "x", URL: "https://x"}}))
	assert.Error(t, ValidateMcpServers([]McpServer{{Name: "bad-url", URL: "not-a-url", Type: McpTransportHTTP}}))
}

func TestHttpMcpServerParamShape(t *testing.T) {
	out := mcpServersParam([]McpServer{{
		Name:    "remote",
		URL:     "https://mcp.example.com/mcp",
		Headers: map[string]string{"Authorization": "Bearer x"},
	}})
	require.Len(t, out, 1)
	entry := out[0].(map[string]any)
	assert.Equal(t, "remote", entry["name"])
	assert.Equal(t, McpTransportHTTP, entry["type"])
	assert.Equal(t, "https://mcp.example.com/mcp", entry["url"])
	headers, ok := entry["headers"].([]any)
	require.True(t, ok)
	require.Len(t, headers, 1)
	assert.Equal(t, "Authorization", headers[0].(map[string]any)["name"])
	assert.Equal(t, "Bearer x", headers[0].(map[string]any)["value"])
	assert.NotContains(t, entry, "command")
}

// TestMcpStartupFailureDegrades: interactive mode retries session/new without
// MCP, keeps the session alive, and emits a one-time banner.
func TestMcpStartupFailureDegrades(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "mcp-error", func(o *Options) {
		o.McpServers = []McpServer{{Name: "niuniu-mcp", Command: "niuniu-mcp"}}
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	assert.True(t, be.McpDegraded())
	require.Error(t, be.McpStartupError())
	assert.Contains(t, be.McpStartupError().Error(), "mcp")
	assert.NotEmpty(t, be.SessionID(), "session must still be usable without MCP")

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "hi"})
	require.NoError(t, err)
	evs := drain(t, ch)
	require.NotEmpty(t, evs)
	assert.Equal(t, agentbackend.EventNotice, evs[0].Type)
	assert.Contains(t, evs[0].Text, "MCP")
	assert.Equal(t, agentbackend.EventDone, evs[len(evs)-1].Type)

	// The banner is not repeated on later turns.
	ch, err = be.Prompt(ctx, agentbackend.PromptRequest{Message: "again"})
	require.NoError(t, err)
	for _, ev := range drain(t, ch) {
		assert.NotEqual(t, agentbackend.EventNotice, ev.Type)
	}
}

// TestMcpStartupFailureFailsAutohost: an unattended run must not silently lose
// niuniu's kanban tools, so MCP startup failure is terminal.
func TestMcpStartupFailureFailsAutohost(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "mcp-error", func(o *Options) {
		o.McpServers = []McpServer{{Name: "niuniu-mcp", Command: "niuniu-mcp"}}
		o.FailOnMcpStartup = true
	})
	err := be.Start(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mcp")
}

// TestPromptPrefixInjectedOnce: scene prompt fragments are prepended to the
// first user turn only, so a long session does not repeat them every turn.
func TestPromptPrefixInjectedOnce(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "prompt.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_PROMPT_MARKER="+marker)
		o.PromptPrefix = "SCENE RULE: prefer the kanban tools."
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "first"})
	require.NoError(t, err)
	drain(t, ch)
	ch, err = be.Prompt(ctx, agentbackend.PromptRequest{Message: "second"})
	require.NoError(t, err)
	drain(t, ch)

	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	text := string(raw)
	assert.Contains(t, text, "SCENE RULE: prefer the kanban tools.\n\nfirst")
	assert.Equal(t, 1, strings.Count(text, "SCENE RULE"))
	assert.Contains(t, text, "second")
}
