package nodegateway_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/nodegateway"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

// TestGatewayMCPForwardPreservesTokenAuthAndLocalhostOnly spins up a real
// /mcp group guarded by the exact production LocalhostOnly + MCPTokenAuth
// middleware and proves the LAN gateway forwards authenticated MCP requests to
// it while still enforcing the bearer token.
func TestGatewayMCPForwardPreservesTokenAuthAndLocalhostOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	ctx := context.Background()
	ws, err := q.CreateSession(ctx, store.CreateSessionParams{
		Title: "remote-node-ws", Path: t.TempDir(), Status: "queued",
		OwnerType: "user", OwnerID: 7,
		ProjectID: sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)
	mcpSess := service.NewMCPSessionService(q)
	token, err := mcpSess.Create(ctx, ws.ID, time.Hour)
	require.NoError(t, err)

	r := gin.New()
	g := r.Group("/mcp")
	g.Use(api.LocalhostOnly())
	g.Use(api.MCPTokenAuth(mcpSess, store.New(db)))
	g.GET("/probe", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"uid": c.GetInt64("auth_user_id"), "ws": c.GetInt64("mcp_workspace_id")})
	})
	target := httptest.NewServer(r)
	defer target.Close()

	gw := nodegateway.New(nodegateway.Options{
		DataDir:     t.TempDir(),
		TargetURL:   target.URL,
		Host:        "127.0.0.1",
		DisableMDNS: true,
	})
	st, err := gw.Start(ctx)
	require.NoError(t, err)
	defer gw.Stop(context.Background())
	base := "http://127.0.0.1:" + strconv.Itoa(st.Port)

	client := &http.Client{Timeout: 5 * time.Second}

	// Valid token through the gateway reaches the MCP route; LocalhostOnly sees
	// the gateway's loopback connection.
	req, err := http.NewRequest(http.MethodGet, base+"/mcp/probe", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// Missing token is still rejected by MCPTokenAuth (gateway does not bypass it).
	req, err = http.NewRequest(http.MethodGet, base+"/mcp/probe", nil)
	require.NoError(t, err)
	resp2, err := client.Do(req)
	require.NoError(t, err)
	_ = resp2.Body.Close()
	require.Equal(t, http.StatusUnauthorized, resp2.StatusCode)

	// Invalid token is rejected too.
	req, err = http.NewRequest(http.MethodGet, base+"/mcp/probe", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	resp3, err := client.Do(req)
	require.NoError(t, err)
	_ = resp3.Body.Close()
	require.Equal(t, http.StatusUnauthorized, resp3.StatusCode)

	// The full API is never exposed on the gateway port.
	req, err = http.NewRequest(http.MethodGet, base+"/api/health", nil)
	require.NoError(t, err)
	resp4, err := client.Do(req)
	require.NoError(t, err)
	_ = resp4.Body.Close()
	require.Equal(t, http.StatusNotFound, resp4.StatusCode)
}
