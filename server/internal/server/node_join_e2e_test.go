package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/niuniu-dev/niuniu/internal/consent"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/nodejoin"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

// TestDesktopNodeJoinThroughLANGatewayEndToEnd wires the real control-plane
// server (real node pairing service + real node WebSocket handler) behind the
// node-dedicated LAN gateway and drives the embedded node-join manager through
// the full pairing flow: start pairing -> claim+confirm -> poll token ->
// Ed25519 node handshake -> online.
func TestDesktopNodeJoinThroughLANGatewayEndToEnd(t *testing.T) {
	srv, db := testutil.SetupTestServer(t)
	defer srv.Shutdown()
	if _, err := db.Exec(`INSERT OR IGNORE INTO users (id, username, password_hash, role) VALUES (1,'local','x','admin')`); err != nil {
		t.Fatalf("seed local user: %v", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO user_consents (user_id, version) VALUES (1, ?)`, consent.CurrentVersion); err != nil {
		t.Fatalf("seed consent: %v", err)
	}
	ts := httptest.NewServer(srv.Engine())
	defer ts.Close()

	ctx := context.Background()
	gwStatus, err := srv.EnableNodeGateway(ctx, ts.URL, true)
	require.NoError(t, err)
	require.True(t, gwStatus.Running)
	require.True(t, gwStatus.Waiting)
	require.Greater(t, gwStatus.Port, 0)
	defer srv.DisableNodeGateway(context.Background())

	gwBase := "http://127.0.0.1:" + strconv.Itoa(gwStatus.Port)

	// The gateway must not expose the full control-plane API.
	resp, err := http.Get(gwBase + "/api/nodes")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	// ...while the loopback control plane still serves it.
	resp, err = http.Get(ts.URL + "/api/nodes")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	mgr := nodejoin.NewManager(nodejoin.Options{
		DataDir: t.TempDir(),
		Version: "test",
		ProbeCapabilities: func(string) node.Capabilities {
			return node.Capabilities{OS: "linux", Arch: "amd64", Version: "test"}
		},
		PollInterval:    15 * time.Millisecond,
		PairTimeout:     5 * time.Second,
		BackoffMin:      20 * time.Millisecond,
		BackoffMax:      100 * time.Millisecond,
		HTTPClient:      &http.Client{Timeout: 3 * time.Second},
		DiscoverTimeout: 100 * time.Millisecond,
	})
	defer mgr.Close()

	st, err := mgr.StartJoin(ctx, nodejoin.StartRequest{ServerURL: gwBase, Name: "desktop-node-a"})
	require.NoError(t, err)
	require.Equal(t, nodejoin.StatePairing, st.State)
	require.Regexp(t, `^\d{6}$`, st.PairingCode)
	require.NotNil(t, st.PairingExpiresAt)

	// Control plane UI claim + confirm (real handlers through the loopback API).
	loopReq := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:44444"
		w := httptest.NewRecorder()
		srv.Engine().ServeHTTP(w, req)
		return w
	}
	claimBody, _ := json.Marshal(map[string]string{"code": st.PairingCode})
	w := loopReq("/api/nodes/pairing/claim", string(claimBody))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = loopReq("/api/nodes/pairing/confirm", string(claimBody))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	deadline := time.Now().Add(5 * time.Second)
	var online nodejoin.Status
	for time.Now().Before(deadline) {
		online = mgr.Status()
		if online.State == nodejoin.StateOnline && online.Connected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	require.Equal(t, nodejoin.StateOnline, online.State, "last status: %+v", online)
	require.True(t, online.Connected)
	require.Greater(t, online.NodeID, int64(0))
	require.True(t, online.Paired)

	// Control plane sees the node online through its own node list API.
	req := httptest.NewRequest(http.MethodGet, "/api/nodes", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	w = httptest.NewRecorder()
	srv.Engine().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var nodes []struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
		Name   string `json:"name"`
		Online bool   `json:"online"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &nodes))
	require.Len(t, nodes, 1)
	require.Equal(t, online.NodeID, nodes[0].ID)
	require.Equal(t, "online", nodes[0].Status)
	require.True(t, nodes[0].Online)
	require.Equal(t, "desktop-node-a", nodes[0].Name)

	// Disconnect closes the live channel (node goes offline on the control plane).
	_, err = mgr.Disconnect()
	require.NoError(t, err)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		req = httptest.NewRequest(http.MethodGet, "/api/nodes", nil)
		req.RemoteAddr = "127.0.0.1:44444"
		w = httptest.NewRecorder()
		srv.Engine().ServeHTTP(w, req)
		_ = json.Unmarshal(w.Body.Bytes(), &nodes)
		if len(nodes) == 1 && !nodes[0].Online {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.Len(t, nodes, 1)
	require.False(t, nodes[0].Online)

}
