package agentproxy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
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
