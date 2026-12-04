package agentproxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDshMcpServersFromFile covers the scene-projected MCP half of the DSH
// session/new payload: stdio and HTTP survive, SSE is rejected.
func TestDshMcpServersFromFile(t *testing.T) {
	dir := t.TempDir()
	raw := `{
	  "mcpServers": {
	    "filesystem": {"command": "mcp-fs", "args": ["--root", "."], "env": {"K": "V"}},
	    "remote": {"type": "http", "url": "https://mcp.example.com/mcp",
	               "headers": [{"name": "Authorization", "value": "Bearer x"}]},
	    "legacy": {"url": "https://legacy.example.com/mcp"},
	    "sse-only": {"type": "sse", "url": "https://sse.example.com/sse"}
	  }
	}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(raw), 0o600))

	servers, rejected := dshMcpServersFromFile(filepath.Join(dir, ".mcp.json"))
	byName := map[string]dshbackend.McpServer{}
	for _, s := range servers {
		byName[s.Name] = s
	}
	require.Len(t, servers, 3)
	assert.Equal(t, "mcp-fs", byName["filesystem"].Command)
	assert.Equal(t, "V", byName["filesystem"].Env["K"])
	assert.Equal(t, "https://mcp.example.com/mcp", byName["remote"].URL)
	assert.Equal(t, "Bearer x", byName["remote"].Headers["Authorization"])
	assert.Equal(t, dshbackend.McpTransportHTTP, byName["legacy"].Type)
	assert.Equal(t, []string{"sse-only"}, rejected)
}

func TestDshScenePromptPrefix(t *testing.T) {
	dir := t.TempDir()
	body := "## Scene\n\nUse the kanban tools.\n"
	text := "# CLAUDE\n\n<!-- BEGIN niuniu scene fragments -->\n" + body +
		"<!-- END niuniu scene fragments -->\n\nmore"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(text), 0o644))

	assert.Equal(t, "## Scene\n\nUse the kanban tools.", dshScenePromptPrefix(dir))
	assert.Empty(t, dshScenePromptPrefix(t.TempDir()))
}

func TestDshMcpDegradedNoticeMentionsMcp(t *testing.T) {
	notice := dshMcpDegradedNotice(errors.New("server exited"))
	assert.Contains(t, notice, "MCP")
	assert.Contains(t, notice, "server exited")
}

// dshTestMCPWriter serves a fixed niuniu entry; Generate is a no-op so the test
// can pre-write .mcp.json with the scene half.
type dshTestMCPWriter struct {
	sceneMCPWriter
	entry config.McpServerEntry
}

func (w *dshTestMCPWriter) NiuniuMcpServer(config.MCPGenerateOptions) (config.McpServerEntry, error) {
	return w.entry, nil
}

// degradedDSHBackend reports a survived MCP startup failure through the
// optional host interface.
type degradedDSHBackend struct {
	fakeDSHBackend
	err error
}

func (d *degradedDSHBackend) McpStartupError() error { return d.err }

// TestDSHSceneMcpInjectionAndStartupDegradation is the agentproxy-level
// contract from design §9/§12: DSH receives niuniu-mcp plus scene MCP (stdio /
// HTTP; SSE rejected), autohost marks MCP failure terminal, and the interactive
// degradation path broadcasts a banner.
func TestDSHSceneMcpInjectionAndStartupDegradation(t *testing.T) {
	s := newDSHTestSession(t)
	ctx := context.Background()

	sceneJSON := `{
	  "mcpServers": {
	    "scene-http": {"type": "http", "url": "https://mcp.example.com/mcp",
	                   "headers": {"Authorization": "Bearer scene"}},
	    "scene-sse": {"type": "sse", "url": "https://sse.example.com/sse"}
	  }
	}`
	require.NoError(t, os.WriteFile(filepath.Join(s.workDir, ".mcp.json"), []byte(sceneJSON), 0o600))
	promptMD := "<!-- BEGIN niuniu scene fragments -->\nScene rule: use niuniu-mcp.\n<!-- END niuniu scene fragments -->\n"
	require.NoError(t, os.WriteFile(filepath.Join(s.workDir, "CLAUDE.md"), []byte(promptMD), 0o644))

	s.mcpWriter = &dshTestMCPWriter{entry: config.McpServerEntry{
		Name:    "niuniu",
		Command: "niuniu-mcp",
		Args:    []string{"--stdio"},
		Env:     map[string]string{"NIUNIU_MCP_TOKEN": "tok"},
	}}

	servers, failOnStartup, prefix := s.dshRuntimeMcp(ctx, s.workDir)
	byName := map[string]dshbackend.McpServer{}
	for _, server := range servers {
		byName[server.Name] = server
	}
	require.Contains(t, byName, "niuniu", "niuniu-mcp must be injected")
	require.Contains(t, byName, "scene-http", "scene HTTP MCP must be injected")
	assert.NotContains(t, byName, "scene-sse", "SSE must be rejected")
	assert.Equal(t, "https://mcp.example.com/mcp", byName["scene-http"].URL)
	assert.Equal(t, "Bearer scene", byName["scene-http"].Headers["Authorization"])
	assert.Contains(t, prefix, "Scene rule: use niuniu-mcp.")
	assert.False(t, failOnStartup, "interactive sessions degrade instead of failing")

	// Autohost turns an MCP startup failure into a terminal error.
	require.NoError(t, s.q.SetWorkspaceEnv(ctx, store.SetWorkspaceEnvParams{
		WorkspaceID: s.workspaceID,
		Key:         "NIUNIU_PERMISSION_MODE",
		Value:       AutohostMode,
	}))
	_, failOnStartup, _ = s.dshRuntimeMcp(ctx, s.workDir)
	assert.True(t, failOnStartup)

	// Interactive degradation banner reaches the SPA stream.
	events := s.hub.Subscribe(s.workspaceID, "test-window")
	be := &degradedDSHBackend{err: errors.New("mcp server failed to start")}
	require.True(t, s.broadcastDSHMcpDegraded(ctx, "msg-degraded", be))
	select {
	case ev := <-events:
		assert.Equal(t, EventSystemInfo, ev.Type)
		assert.Contains(t, ev.Content, "MCP")
		assert.Contains(t, ev.Content, "mcp server failed to start")
	default:
		t.Fatal("degraded banner was not broadcast")
	}
}
