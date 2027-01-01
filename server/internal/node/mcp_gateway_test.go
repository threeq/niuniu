package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/nodegateway"
)

// TestExecutorMCPConfigRoutesThroughNodeGateway exercises the real node
// executor end to end: a job snapshot carrying an MCP session token produces a
// workspace .mcp.json whose api-base is the node-dedicated LAN gateway URL, and
// a request built from that generated config reaches the local control plane
// through the gateway with the bearer token intact.
func TestExecutorMCPConfigRoutesThroughNodeGateway(t *testing.T) {
	var mu sync.Mutex
	var gotToken, gotPath, gotQuery, gotRemote string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotToken = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotRemote = r.RemoteAddr
		mu.Unlock()
		// Emulate the control plane's LocalhostOnly + MCPTokenAuth gates.
		if !strings.HasPrefix(r.RemoteAddr, "127.0.0.1:") {
			http.Error(w, "mcp endpoints are localhost-only", http.StatusForbidden)
			return
		}
		if r.Header.Get("Authorization") != "Bearer mcp-token-xyz" {
			http.Error(w, "MCP requires Bearer token", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "workspace_id": 501})
	}))
	defer target.Close()

	gw := nodegateway.New(nodegateway.Options{
		DataDir:     t.TempDir(),
		TargetURL:   target.URL,
		Host:        "127.0.0.1",
		DisableMDNS: true,
	})
	st, err := gw.Start(context.Background())
	require.NoError(t, err)
	defer gw.Stop(context.Background())
	require.True(t, st.Running)
	gatewayURL := "http://127.0.0.1:" + strconv.Itoa(st.Port)

	col := newFrameCollector()
	exec, err := NewExecutor(ExecutorOptions{
		DataDir:   t.TempDir(),
		ServerURL: gatewayURL,
		Version:   "test",
		Send:      col.send,
	})
	require.NoError(t, err)
	defer exec.Close()

	exec.HandleCommand(context.Background(), FrameJobStart, mustMarshal(t, JobStartPayload{
		JobID:           "job-mcp",
		SessionID:       501,
		OwnerType:       "user",
		OwnerID:         7,
		Kind:            "agent",
		Title:           "mcp over gateway",
		CliType:         "claude",
		MCPSessionToken: "mcp-token-xyz",
	}))
	ackFrame := col.waitFor(t, FrameJobAck, "start")
	var ack JobAckPayload
	require.NoError(t, json.Unmarshal(ackFrame.payload, &ack))
	require.True(t, ack.OK, ack.Error)

	wsDir := filepath.Join(exec.workspaceRoot, "user-7", "session-501")
	writer := &nodeMCPWriter{e: exec}
	_, err = writer.Generate(wsDir, config.MCPGenerateOptions{WorkspaceID: 501}, nil, "")
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(wsDir, ".mcp.json"))
	require.NoError(t, err)
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	niuniu, ok := doc.MCPServers["niuniu"]
	require.True(t, ok, "generated .mcp.json missing niuniu server: %s", string(raw))
	require.NotEmpty(t, niuniu.Command)
	require.Equal(t, "mcp-token-xyz", niuniu.Env["NIUNIU_MCP_TOKEN"])

	var apiBase string
	for i := 0; i+1 < len(niuniu.Args); i++ {
		if niuniu.Args[i] == "--api-base" {
			apiBase = niuniu.Args[i+1]
		}
	}
	require.Equal(t, gatewayURL, apiBase, "niuniu-mcp must target the node gateway, not a different address")

	// Make the request exactly as niuniu-mcp would: api-base + bearer token.
	req, err := http.NewRequest(http.MethodGet, apiBase+"/mcp/sessions/501/probe?limit=3", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+niuniu.Env["NIUNIU_MCP_TOKEN"])
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, "Bearer mcp-token-xyz", gotToken)
	require.Equal(t, "/mcp/sessions/501/probe", gotPath)
	require.Equal(t, "limit=3", gotQuery)
	require.True(t, strings.HasPrefix(gotRemote, "127.0.0.1:"), gotRemote)
}
