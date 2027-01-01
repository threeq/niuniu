package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/niuniu-dev/niuniu/internal/nodegateway"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

func TestNodeGatewayAndNodeJoinLocalAPI(t *testing.T) {
	srv, _ := testutil.SetupTestServer(t)
	defer srv.Shutdown()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	srv.SetLocalBaseURL(target.URL)

	do := func(method, path, body, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.RemoteAddr = remote
		w := httptest.NewRecorder()
		srv.Engine().ServeHTTP(w, req)
		return w
	}
	loopback := "127.0.0.1:45678"
	remote := "192.168.1.50:45678"

	// Local-only guard: LAN callers must not be able to drive these controls.
	require.Equal(t, http.StatusForbidden, do(http.MethodGet, "/api/node-join/status", "", remote).Code)
	require.Equal(t, http.StatusForbidden, do(http.MethodPost, "/api/node-join/start", `{}`, remote).Code)
	require.Equal(t, http.StatusForbidden, do(http.MethodGet, "/api/nodes/gateway/status", "", remote).Code)
	require.Equal(t, http.StatusForbidden, do(http.MethodPost, "/api/nodes/gateway/start", `{}`, remote).Code)

	// Node-join status starts idle.
	w := do(http.MethodGet, "/api/node-join/status", "", loopback)
	require.Equal(t, http.StatusOK, w.Code)
	var st struct {
		State string `json:"state"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &st))
	require.Equal(t, "idle", st.State)

	// Invalid control-plane URL is rejected with a typed 400.
	w = do(http.MethodPost, "/api/node-join/start", `{"server_url":"ftp://127.0.0.1:1"}`, loopback)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_SERVER_URL")

	// Gateway status starts stopped.
	w = do(http.MethodGet, "/api/nodes/gateway/status", "", loopback)
	require.Equal(t, http.StatusOK, w.Code)
	var gwStatus nodegateway.Status
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gwStatus))
	require.False(t, gwStatus.Running)

	// Start the gateway through the local API ("add node" flow).
	w = do(http.MethodPost, "/api/nodes/gateway/start", `{}`, loopback)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gwStatus))
	require.True(t, gwStatus.Running)
	require.True(t, gwStatus.Waiting)
	require.Greater(t, gwStatus.Port, 0)
	require.Equal(t, "_niuniu-node-pair._tcp", gwStatus.ServiceName)

	w = do(http.MethodGet, "/api/nodes/gateway/status", "", loopback)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gwStatus))
	require.True(t, gwStatus.Running)
	require.True(t, gwStatus.Waiting)

	w = do(http.MethodPost, "/api/nodes/gateway/waiting", `{"waiting":false}`, loopback)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gwStatus))
	require.True(t, gwStatus.Running)
	require.False(t, gwStatus.Waiting)

	w = do(http.MethodPost, "/api/nodes/gateway/stop", `{}`, loopback)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gwStatus))
	require.False(t, gwStatus.Running)

	// Direct server methods used by main()/tests.
	enableStatus, err := srv.EnableNodeGateway(context.Background(), target.URL, true)
	require.NoError(t, err)
	require.True(t, enableStatus.Running)
	require.NoError(t, srv.DisableNodeGateway(context.Background()))
	require.False(t, srv.NodeGatewayStatus().Running)
}
