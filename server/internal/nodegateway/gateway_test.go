package nodegateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

type recordedRequest struct {
	Method     string
	Path       string
	RawQuery   string
	Headers    http.Header
	RemoteAddr string
	Body       string
}

type requestRecorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (r *requestRecorder) add(req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.reqs = append(r.reqs, recordedRequest{
		Method:     req.Method,
		Path:       req.URL.Path,
		RawQuery:   req.URL.RawQuery,
		Headers:    req.Header.Clone(),
		RemoteAddr: req.RemoteAddr,
		Body:       string(body),
	})
	r.mu.Unlock()
}

func (r *requestRecorder) snapshot() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recordedRequest, len(r.reqs))
	copy(out, r.reqs)
	return out
}

func (r *requestRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func newRecordingTarget(t *testing.T, status int) (*httptest.Server, *requestRecorder) {
	t.Helper()
	rec := &requestRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"path":   r.URL.Path,
			"query":  r.URL.RawQuery,
			"method": r.Method,
		})
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func startTestGateway(t *testing.T, targetURL string, opts Options) *Gateway {
	t.Helper()
	if opts.DataDir == "" {
		opts.DataDir = t.TempDir()
	}
	if opts.Host == "" {
		opts.Host = "127.0.0.1"
	}
	if opts.TargetURL == "" {
		opts.TargetURL = targetURL
	}
	opts.DisableMDNS = true
	gw := New(opts)
	require.NoError(t, gw.SetTargetURL(targetURL))
	st, err := gw.Start(context.Background())
	require.NoError(t, err)
	require.True(t, st.Running)
	require.Greater(t, st.Port, 0)
	t.Cleanup(func() { _ = gw.Stop(context.Background()) })
	return gw
}

func gatewayBaseURL(gw *Gateway) string {
	return "http://127.0.0.1:" + strconv.Itoa(gw.Status().Port)
}

func TestDefaultListenHostIsAllInterfaces(t *testing.T) {
	gw := New(Options{DataDir: t.TempDir()})
	require.Equal(t, "0.0.0.0", gw.opts.Host)
}

func TestGatewayAllowlistForwarding(t *testing.T) {
	target, rec := newRecordingTarget(t, http.StatusOK)
	gw := startTestGateway(t, target.URL, Options{})
	base := gatewayBaseURL(gw)
	client := &http.Client{Timeout: 5 * time.Second}

	// 1. POST /api/node-pairing/sessions is forwarded.
	req, err := http.NewRequest(http.MethodPost, base+"/api/node-pairing/sessions", strings.NewReader(`{"name":"n"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	// 2. GET /api/node-pairing/sessions/:id with X-Pair-Secret is forwarded.
	req, err = http.NewRequest(http.MethodGet, base+"/api/node-pairing/sessions/pair-123", nil)
	require.NoError(t, err)
	req.Header.Set("X-Pair-Secret", "secret-value")
	resp, err = client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	// 3. GET /ws/nodes/:id is forwarded (non-upgrade probe is enough here;
	// TestGatewayWebSocketForward covers the real upgrade).
	req, err = http.NewRequest(http.MethodGet, base+"/ws/nodes/42", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer node-token")
	resp, err = client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	// 4. /mcp/* preserves path, query, Authorization and strips reserved headers.
	req, err = http.NewRequest(http.MethodPost, base+"/mcp/sessions/7/bot/tasks?limit=5", strings.NewReader(`{"x":1}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer mcp-token")
	req.Header.Set("X-Niuniu-Internal-Token", "must-not-forward")
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	req.Header.Set("X-Real-IP", "1.2.3.4")
	req.Header.Set("Forwarded", "for=1.2.3.4")
	resp, err = client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	reqs := rec.snapshot()
	require.Len(t, reqs, 4)
	require.Equal(t, http.MethodPost, reqs[0].Method)
	require.Equal(t, "/api/node-pairing/sessions", reqs[0].Path)
	require.Equal(t, http.MethodGet, reqs[1].Method)
	require.Equal(t, "/api/node-pairing/sessions/pair-123", reqs[1].Path)
	require.Equal(t, "secret-value", reqs[1].Headers.Get("X-Pair-Secret"))
	require.Equal(t, "/ws/nodes/42", reqs[2].Path)
	require.Equal(t, "Bearer node-token", reqs[2].Headers.Get("Authorization"))
	require.Equal(t, "/mcp/sessions/7/bot/tasks", reqs[3].Path)
	require.Equal(t, "limit=5", reqs[3].RawQuery)
	require.Equal(t, "Bearer mcp-token", reqs[3].Headers.Get("Authorization"))
	require.Equal(t, `{"x":1}`, reqs[3].Body)
	require.Empty(t, reqs[3].Headers.Get("X-Niuniu-Internal-Token"))
	// The local control plane sees the gateway's loopback connection, which is
	// what lets LocalhostOnly() accept forwarded requests.
	host, _, err := splitHostPort(reqs[3].RemoteAddr)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", host)
	// Real client IP is propagated for control-plane rate limiting/audit and
	// caller-supplied forwarding headers are not trusted.
	require.Equal(t, "127.0.0.1", reqs[3].Headers.Get("X-Forwarded-For"))
	require.Empty(t, reqs[3].Headers.Get("X-Real-IP"))
	require.Empty(t, reqs[3].Headers.Get("Forwarded"))
}

func splitHostPort(addr string) (string, string, error) {
	idx := strings.LastIndex(addr, ":")
	if idx < 0 {
		return addr, "", nil
	}
	return strings.Trim(addr[:idx], "[]"), addr[idx+1:], nil
}

func TestGatewayRejectsNonAllowlistedRoutes(t *testing.T) {
	target, rec := newRecordingTarget(t, http.StatusOK)
	gw := startTestGateway(t, target.URL, Options{Host: "127.0.0.1"})
	base := gatewayBaseURL(gw)
	client := &http.Client{Timeout: 5 * time.Second}

	denied := []struct{ method, path string }{
		{http.MethodGet, "/api/health"},
		{http.MethodGet, "/api/nodes"},
		{http.MethodPost, "/api/nodes/pairing/claim"},
		{http.MethodGet, "/api/config"},
		{http.MethodDelete, "/api/workspaces/1"},
		{http.MethodPost, "/api/workspaces/1/messages"},
		{http.MethodGet, "/workspaces/1"},
		{http.MethodGet, "/"},
		{http.MethodGet, "/index.html"},
		{http.MethodGet, "/ws/sessions/1/terminal"},
		{http.MethodGet, "/api/node-pairing/sessions"},
		{http.MethodPost, "/api/node-pairing/sessions/extra"},
		{http.MethodGet, "/api/node-pairing/sessions/"},
		{http.MethodGet, "/api/node-pairing/sessions/a/b"},
		{http.MethodPost, "/ws/nodes/1"},
		{http.MethodGet, "/ws/nodes/not-a-number"},
		{http.MethodGet, "/ws/nodes/0"},
		{http.MethodGet, "/ws/nodes/1/extra"},
		{http.MethodDelete, "/api/node-pairing/sessions/abc"},
	}
	for _, tc := range denied {
		req, err := http.NewRequest(tc.method, base+tc.path, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err, "%s %s", tc.method, tc.path)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusNotFound, resp.StatusCode, "%s %s -> %s", tc.method, tc.path, string(body))
	}
	require.Equal(t, 0, rec.count(), "denied routes must never reach the local control plane")
}

func TestGatewayRejectsTraversalPathsAtHandler(t *testing.T) {
	target, rec := newRecordingTarget(t, http.StatusOK)
	gw := New(Options{DataDir: t.TempDir(), TargetURL: target.URL, RateLimits: RateLimits{Window: time.Minute, PairCreate: -1, MCP: -1}})
	h := gw.Handler()
	cases := []string{
		"/mcp/../api/nodes",
		"/mcp/%2e%2e/api/nodes",
		"/mcp/..%2fapi/nodes",
		"/mcp//sessions/1",
		"/api/node-pairing/sessions/../nodes",
	}
	for _, raw := range cases {
		req := httptest.NewRequest(http.MethodGet, raw, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, raw)
	}
	require.Equal(t, 0, rec.count())
}

func TestGatewayRateLimitsPerSource(t *testing.T) {
	target, rec := newRecordingTarget(t, http.StatusCreated)
	gw := New(Options{
		DataDir:   t.TempDir(),
		TargetURL: target.URL,
		RateLimits: RateLimits{
			PairCreate: 2,
			PairPoll:   -1,
			WS:         -1,
			MCP:        -1,
			Window:     time.Minute,
		},
	})
	h := gw.Handler()
	send := func(remote string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/node-pairing/sessions", strings.NewReader(`{}`))
		req.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusCreated, send("10.0.0.5:1000"))
	require.Equal(t, http.StatusCreated, send("10.0.0.5:1001"))
	require.Equal(t, http.StatusTooManyRequests, send("10.0.0.5:1002"))
	// A different LAN source has its own bucket.
	require.Equal(t, http.StatusCreated, send("10.0.0.6:2000"))
	require.Equal(t, 3, rec.count())
}

func TestGatewayDefaultBindsIPv4Wildcard(t *testing.T) {
	target, _ := newRecordingTarget(t, http.StatusOK)
	gw := New(Options{DataDir: t.TempDir(), TargetURL: target.URL, DisableMDNS: true})
	st, err := gw.Start(context.Background())
	require.NoError(t, err)
	defer gw.Stop(context.Background())
	require.Equal(t, "0.0.0.0:"+strconv.Itoa(st.Port), gw.listener.Addr().String())
}

func TestGatewayPersistsStablePort(t *testing.T) {
	target, _ := newRecordingTarget(t, http.StatusOK)
	dir := t.TempDir()
	opts := Options{DataDir: dir, TargetURL: target.URL, Host: "127.0.0.1", DisableMDNS: true}

	gw1 := New(opts)
	st1, err := gw1.Start(context.Background())
	require.NoError(t, err)
	require.True(t, st1.Running)
	require.Greater(t, st1.Port, 0)
	raw, err := os.ReadFile(filepath.Join(dir, PortFileName))
	require.NoError(t, err)
	require.Equal(t, strconv.Itoa(st1.Port), strings.TrimSpace(string(raw)))
	require.NoError(t, gw1.Stop(context.Background()))
	require.False(t, gw1.Status().Running)

	gw2 := New(opts)
	st2, err := gw2.Start(context.Background())
	require.NoError(t, err)
	require.Equal(t, st1.Port, st2.Port, "restart must reuse the persisted stable port")
	require.NoError(t, gw2.Stop(context.Background()))
}

func TestGatewayStatusShape(t *testing.T) {
	target, _ := newRecordingTarget(t, http.StatusOK)
	gw := startTestGateway(t, target.URL, Options{})
	st := gw.Status()
	require.True(t, st.Running)
	require.Equal(t, "_niuniu-node-pair._tcp", st.ServiceName)
	require.NotNil(t, st.Addresses)
	for _, ip := range st.Addresses {
		require.NotEqual(t, "127.0.0.1", ip)
		require.False(t, strings.HasPrefix(ip, "127."))
		require.NotEqual(t, "::1", ip)
	}
	for i, u := range st.URLs {
		require.Contains(t, u, fmt.Sprintf(":%d", st.Port))
		require.Contains(t, u, st.Addresses[i])
	}
	require.False(t, st.MDNS, "DisableMDNS must keep mdns false")
}

func TestGatewayLoopbackTargetValidation(t *testing.T) {
	gw := New(Options{DataDir: t.TempDir()})
	require.NoError(t, gw.SetTargetURL("http://127.0.0.1:3000"))
	require.NoError(t, gw.SetTargetURL("http://localhost:3000/"))
	require.NoError(t, gw.SetTargetURL("http://[::1]:3000"))
	for _, bad := range []string{
		"",
		"http://192.168.1.10:3000",
		"http://example.com:3000",
		"ftp://127.0.0.1:3000",
		"http://127.0.0.1:3000/some/path",
		"http://user:pass@127.0.0.1:3000",
	} {
		require.Error(t, gw.SetTargetURL(bad), bad)
	}
	// Start without a target fails cleanly.
	gw2 := New(Options{DataDir: t.TempDir(), DisableMDNS: true})
	_, err := gw2.Start(context.Background())
	require.Error(t, err)
}

func TestGatewayWebSocketForward(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var gotAuth, gotFP, gotRemote string
	done := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotFP = r.Header.Get("X-Niuniu-Node-Fingerprint")
		gotRemote = r.RemoteAddr
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteJSON(map[string]string{"type": "challenge", "nonce": "abc"})
		var hello map[string]string
		if err := c.ReadJSON(&hello); err != nil {
			return
		}
		if hello["type"] == "hello" {
			_ = c.WriteJSON(map[string]string{"type": "hello_ack"})
		}
		close(done)
	}))
	defer target.Close()

	gw := startTestGateway(t, target.URL, Options{})
	wsURL := "ws://127.0.0.1:" + strconv.Itoa(gw.Status().Port) + "/ws/nodes/9"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer node-tok")
	hdr.Set("X-Niuniu-Node-Fingerprint", "fp-123")
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	defer conn.Close()

	var challenge map[string]string
	require.NoError(t, conn.ReadJSON(&challenge))
	require.Equal(t, "challenge", challenge["type"])
	require.Equal(t, "abc", challenge["nonce"])
	require.NoError(t, conn.WriteJSON(map[string]string{"type": "hello"}))
	var ack map[string]string
	require.NoError(t, conn.ReadJSON(&ack))
	require.Equal(t, "hello_ack", ack["type"])
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("target websocket handler did not finish")
	}
	require.Equal(t, "Bearer node-tok", gotAuth)
	require.Equal(t, "fp-123", gotFP)
	require.True(t, strings.HasPrefix(gotRemote, "127.0.0.1:"), gotRemote)
}
