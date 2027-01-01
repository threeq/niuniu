package nodejoin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/niuniu-dev/niuniu/internal/discovery"
	"github.com/niuniu-dev/niuniu/internal/node"
)

type fakePairing struct {
	id          string
	code        string
	secret      string
	status      string
	expiresAt   time.Time
	publicKey   string
	fingerprint string
	nodeID      int64
	token       string
	delivered   bool
	reject      string // optional terminal poll status
}

type fakeControlPlane struct {
	t      *testing.T
	server *httptest.Server
	mu     sync.Mutex

	pairings      map[string]*fakePairing
	createCalls   int
	pollCalls     int
	nodeID        int64
	nodeToken     string
	createdNodeID int64

	conns        map[*websocket.Conn]struct{}
	connCount    int
	wsAuthHeader string
	dropFirstN   int // drop connection immediately after handshake for reconnect test
	handshakeErr string
}

func newFakeControlPlane(t *testing.T) *fakeControlPlane {
	t.Helper()
	f := &fakeControlPlane{
		t:         t,
		pairings:  map[string]*fakePairing{},
		nodeID:    77,
		nodeToken: "nnt_testtoken_123",
		conns:     map[*websocket.Conn]struct{}{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(func() {
		f.mu.Lock()
		for c := range f.conns {
			_ = c.Close()
			delete(f.conns, c)
		}
		f.mu.Unlock()
		f.server.Close()
	})
	return f
}

func (f *fakeControlPlane) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/node-pairing/sessions":
		var req node.PairingCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.createCalls++
		id := fmt.Sprintf("pair-%d", f.createCalls)
		p := &fakePairing{
			id:          id,
			code:        fmt.Sprintf("%06d", 482900+f.createCalls),
			secret:      "secret-" + id,
			status:      "pending",
			expiresAt:   time.Now().UTC().Add(10 * time.Minute),
			publicKey:   req.PublicKey,
			fingerprint: req.Fingerprint,
			nodeID:      f.nodeID,
			token:       f.nodeToken,
		}
		f.pairings[id] = p
		resp := map[string]any{
			"pairing_id":  p.id,
			"code":        p.code,
			"expires_at":  p.expiresAt,
			"ttl_seconds": 600,
			"pair_secret": p.secret,
			"node_id":     p.nodeID,
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(resp)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/node-pairing/sessions/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/node-pairing/sessions/")
		secret := r.Header.Get("X-Pair-Secret")
		f.mu.Lock()
		f.pollCalls++
		p := f.pairings[id]
		if p == nil {
			f.mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if secret != p.secret {
			f.mu.Unlock()
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if p.reject != "" {
			p.status = p.reject
		}
		resp := map[string]any{
			"id":         p.id,
			"status":     p.status,
			"node_id":    p.nodeID,
			"expires_at": p.expiresAt,
		}
		if p.status == "confirmed" && !p.delivered {
			p.delivered = true
			resp["node_token"] = p.token
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/ws/nodes/"):
		f.handleWS(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeControlPlane) handleWS(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimPrefix(r.URL.Path, "/ws/nodes/")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "bad node id", http.StatusBadRequest)
		return
	}
	auth := r.Header.Get("Authorization")
	if auth != "Bearer "+f.nodeToken {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	connCount := f.connCount + 1
	f.connCount = connCount
	f.wsAuthHeader = auth
	handshakeErr := f.handshakeErr
	// Find the pairing that confirmed to this node id for handshake verification.
	var pub string
	var fp string
	for _, p := range f.pairings {
		if p.status == "confirmed" && p.nodeID == id {
			pub = p.publicKey
			fp = p.fingerprint
		}
	}
	f.mu.Unlock()
	if handshakeErr != "" {
		http.Error(w, handshakeErr, http.StatusUnauthorized)
		return
	}

	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	f.mu.Lock()
	f.conns[conn] = struct{}{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.conns, conn)
		f.mu.Unlock()
	}()

	nonceRaw := make([]byte, 32)
	if _, err := rand.Read(nonceRaw); err != nil {
		return
	}
	nonce := base64.StdEncoding.EncodeToString(nonceRaw)
	if err := conn.WriteJSON(node.ChallengeFrame{Type: node.FrameChallenge, Nonce: nonce, TS: time.Now().Unix()}); err != nil {
		return
	}
	var hello node.HelloFrame
	if err := conn.ReadJSON(&hello); err != nil {
		return
	}
	pubRaw, err := base64.StdEncoding.DecodeString(pub)
	if err != nil || len(pubRaw) == 0 {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(node.CloseHandshakeFailed, "no pub"), time.Now().Add(time.Second))
		return
	}
	sig, err := base64.StdEncoding.DecodeString(hello.Sig)
	if err != nil || hello.Type != node.FrameHello || hello.Fingerprint != fp || hello.NodeID != idStr ||
		!node.VerifyHandshake(pubRaw, idStr, fp, nonceRaw, hello.TS, hello.Payload, sig) {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(node.CloseHandshakeFailed, "bad handshake"), time.Now().Add(time.Second))
		return
	}
	if err := conn.WriteJSON(node.HelloAckFrame{
		Type:                 node.FrameHelloAck,
		NodeID:               id,
		HeartbeatIntervalSec: 1,
		HeartbeatTimeoutSec:  60,
		ServerTime:           time.Now().Unix(),
	}); err != nil {
		return
	}
	f.mu.Lock()
	drop := f.dropFirstN > 0
	if drop {
		f.dropFirstN--
	}
	f.mu.Unlock()
	if drop {
		// Simulate a transient network drop right after a successful handshake.
		_ = conn.Close()
		return
	}
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (f *fakeControlPlane) confirm() {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pairings {
		if p.status == "pending" {
			p.status = "confirmed"
		}
	}
}

func (f *fakeControlPlane) confirmWithToken(id string, nodeID int64, token string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.pairings[id]; p != nil {
		p.status = "confirmed"
		p.nodeID = nodeID
		p.token = token
	}
}

func (f *fakeControlPlane) rejectNext(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pairings {
		p.reject = status
	}
}

func (f *fakeControlPlane) dropConnections() {
	f.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(f.conns))
	for c := range f.conns {
		conns = append(conns, c)
	}
	f.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (f *fakeControlPlane) pairingsSnapshot() []*fakePairing {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*fakePairing, 0, len(f.pairings))
	for _, p := range f.pairings {
		cp := *p
		out = append(out, &cp)
	}
	return out
}

func (f *fakeControlPlane) stats() (createCalls, pollCalls, connCount int, active int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.createCalls, f.pollCalls, f.connCount, len(f.conns)
}

func testManager(t *testing.T, dataDir string, fake *fakeControlPlane, extra func(*Options)) *Manager {
	t.Helper()
	opts := Options{
		DataDir: dataDir,
		Version: "test",
		ProbeCapabilities: func(string) node.Capabilities {
			return node.Capabilities{OS: "linux", Arch: "amd64", Version: "test"}
		},
		PollInterval:      10 * time.Millisecond,
		PairTimeout:       5 * time.Second,
		DiscoverTimeout:   200 * time.Millisecond,
		HeartbeatInterval: time.Second,
		HandshakeTimeout:  2 * time.Second,
		BackoffMin:        20 * time.Millisecond,
		BackoffMax:        100 * time.Millisecond,
		HTTPClient:        &http.Client{Timeout: 2 * time.Second},
	}
	if extra != nil {
		extra(&opts)
	}
	m := NewManager(opts)
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func waitStatus(t *testing.T, m *Manager, timeout time.Duration, pred func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last Status
	for time.Now().Before(deadline) {
		last = m.Status()
		if pred(last) {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for node join status; last=%+v", last)
	return last
}

func TestStartJoinPairPersistConnectAndReconnect(t *testing.T) {
	fake := newFakeControlPlane(t)
	dataDir := t.TempDir()
	m := testManager(t, dataDir, fake, nil)

	st, err := m.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL, Name: "desk-node"})
	require.NoError(t, err)
	require.Equal(t, StatePairing, st.State)
	require.NotEmpty(t, st.PairingCode)
	require.NotNil(t, st.PairingExpiresAt)
	require.NotEmpty(t, st.Fingerprint)
	require.Equal(t, "http://"+strings.TrimPrefix(fake.server.URL, "http://"), st.ServerURL)
	require.False(t, st.Paired)

	// Isolation: identity lives under <data-dir>/node-join, local control-plane
	// node dir <data-dir>/node must not be created.
	identityPath := node.IdentityPath(filepath.Join(dataDir, NodeJoinDirName))
	_, err = os.Stat(identityPath)
	require.NoError(t, err, "identity must be under node-join")
	_, err = os.Stat(node.IdentityPath(dataDir))
	require.True(t, os.IsNotExist(err), "local control-plane node dir must stay untouched")
	_, err = os.Stat(node.CredentialsPath(filepath.Join(dataDir, NodeJoinDirName)))
	require.True(t, os.IsNotExist(err), "credentials must not exist before confirm")

	fake.confirm()
	online := waitStatus(t, m, 3*time.Second, func(s Status) bool {
		return s.State == StateOnline && s.Connected
	})
	require.Equal(t, int64(77), online.NodeID)
	require.True(t, online.Paired)
	require.Empty(t, online.PairingCode)
	require.NotNil(t, online.PairedAt)
	require.NotNil(t, online.Fingerprint)

	creds, err := node.LoadCredentials(filepath.Join(dataDir, NodeJoinDirName))
	require.NoError(t, err)
	require.Equal(t, int64(77), creds.NodeID)
	require.Equal(t, "nnt_testtoken_123", creds.NodeToken)
	require.Equal(t, online.Fingerprint, creds.Fingerprint)
	info, err := os.Stat(node.CredentialsPath(filepath.Join(dataDir, NodeJoinDirName)))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	createCalls, _, _, active := fake.stats()
	require.Equal(t, 1, createCalls)
	require.Equal(t, 1, active)

	// Concurrent status reads must be race-free with runtime callbacks.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = m.Status()
			}
		}()
	}
	wg.Wait()

	// Disconnect keeps credentials and closes the live channel.
	disc, err := m.Disconnect()
	require.NoError(t, err)
	require.Equal(t, StateDisconnected, disc.State)
	require.False(t, disc.Connected)
	require.True(t, disc.Paired)
	_, err = node.LoadCredentials(filepath.Join(dataDir, NodeJoinDirName))
	require.NoError(t, err)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, _, active = fake.stats()
		if active == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	require.Equal(t, 0, active)

	// Resume reconnects without creating a new pairing session.
	res, err := m.Resume(context.Background())
	require.NoError(t, err)
	require.True(t, res.Paired)
	waitStatus(t, m, 3*time.Second, func(s Status) bool { return s.State == StateOnline && s.Connected })
	createCalls, _, _, active = fake.stats()
	require.Equal(t, 1, createCalls, "resume must reuse saved credentials")
	require.Equal(t, 1, active)

	// Explicit StartJoin to the same control plane with credentials resumes too.
	st2, err := m.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL, Name: "desk-node"})
	require.NoError(t, err)
	require.NotEqual(t, StatePairing, st2.State)
	waitStatus(t, m, 3*time.Second, func(s Status) bool { return s.State == StateOnline && s.Connected })
	createCalls, _, _, _ = fake.stats()
	require.Equal(t, 1, createCalls)
}

func TestRestartResumeRestoresConnection(t *testing.T) {
	fake := newFakeControlPlane(t)
	dataDir := t.TempDir()
	m1 := testManager(t, dataDir, fake, nil)
	_, err := m1.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL})
	require.NoError(t, err)
	fake.confirm()
	waitStatus(t, m1, 3*time.Second, func(s Status) bool { return s.State == StateOnline && s.Connected })
	require.NoError(t, m1.Close())

	// New process/manager over the same data dir auto-resumes from credentials.
	m2 := testManager(t, dataDir, fake, nil)
	res, err := m2.Resume(context.Background())
	require.NoError(t, err)
	require.True(t, res.Paired)
	require.Equal(t, int64(77), res.NodeID)
	online := waitStatus(t, m2, 3*time.Second, func(s Status) bool { return s.State == StateOnline && s.Connected })
	require.Equal(t, int64(77), online.NodeID)
	createCalls, _, connCount, _ := fake.stats()
	require.Equal(t, 1, createCalls, "restart resume must not re-pair")
	require.GreaterOrEqual(t, connCount, 2)
}

func TestStartJoinDiscovery(t *testing.T) {
	fake := newFakeControlPlane(t)
	u, err := url.Parse(fake.server.URL)
	require.NoError(t, err)
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	dataDir := t.TempDir()
	m := testManager(t, dataDir, fake, func(o *Options) {
		o.Discover = func(ctx context.Context, timeout time.Duration) ([]discovery.NodePairService, error) {
			return []discovery.NodePairService{
				{Name: "other", IPv4: host, Port: port, Waiting: false},
				{Name: "waiting-cp", IPv4: host, Port: port, Waiting: true, TXT: map[string]string{"waiting": "1"}},
			}, nil
		}
	})
	planes, err := m.Discover(context.Background(), 50*time.Millisecond)
	require.NoError(t, err)
	require.Len(t, planes, 2)
	require.Equal(t, fmt.Sprintf("http://%s:%d", host, port), planes[1].URL)
	require.True(t, planes[1].Waiting)

	st, err := m.StartJoin(context.Background(), StartRequest{})
	require.NoError(t, err)
	require.Equal(t, StatePairing, st.State)
	require.Equal(t, fmt.Sprintf("http://%s:%d", host, port), st.ServerURL)
	fake.confirm()
	waitStatus(t, m, 3*time.Second, func(s Status) bool { return s.State == StateOnline && s.Connected })
}

func TestStartJoinNoControlPlaneFound(t *testing.T) {
	fake := newFakeControlPlane(t)
	m := testManager(t, t.TempDir(), fake, func(o *Options) {
		o.Discover = func(ctx context.Context, timeout time.Duration) ([]discovery.NodePairService, error) {
			return nil, nil
		}
	})
	st, err := m.StartJoin(context.Background(), StartRequest{})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoControlPlaneFound)
	require.NotNil(t, st)
	require.Equal(t, StateError, st.State)
	require.Contains(t, st.LastError, "no waiting control plane")
}

func TestStartJoinRejectsInvalidURL(t *testing.T) {
	fake := newFakeControlPlane(t)
	m := testManager(t, t.TempDir(), fake, nil)
	for _, raw := range []string{"ftp://127.0.0.1:1", "http://127.0.0.1:1/path", "http://user:pass@127.0.0.1:1"} {
		_, err := m.StartJoin(context.Background(), StartRequest{ServerURL: raw})
		require.ErrorIs(t, err, ErrInvalidServerURL, raw)
		require.Equal(t, StateError, m.Status().State)
	}
}

func TestPairingExpiredReportsError(t *testing.T) {
	fake := newFakeControlPlane(t)
	m := testManager(t, t.TempDir(), fake, nil)
	st, err := m.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL})
	require.NoError(t, err)
	require.NotNil(t, st.PairingExpiresAt)
	fake.rejectNext("expired")
	failed := waitStatus(t, m, 3*time.Second, func(s Status) bool { return s.State == StateError })
	require.False(t, failed.Paired)
	require.False(t, failed.Connected)
	require.Contains(t, failed.LastError, "expired")
	require.Empty(t, failed.PairingCode)
	_, err = node.LoadCredentials(filepath.Join(m.JoinDir()))
	require.ErrorIs(t, err, node.ErrNotPaired)
	_, _, _, active := fake.stats()
	require.Equal(t, 0, active)
}

func TestAutoReconnectAfterDrop(t *testing.T) {
	fake := newFakeControlPlane(t)
	m := testManager(t, t.TempDir(), fake, nil)
	_, err := m.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL})
	require.NoError(t, err)
	fake.confirm()
	waitStatus(t, m, 3*time.Second, func(s Status) bool { return s.State == StateOnline && s.Connected })

	fake.dropConnections()
	// The client reconnects with backoff and returns online without user action.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_, _, connCount, _ := fake.stats()
		if connCount >= 2 && m.Status().State == StateOnline && m.Status().Connected {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, _, connCount, _ := fake.stats()
	t.Fatalf("expected reconnect after drop; connCount=%d status=%+v", connCount, m.Status())
}

func TestLeaveClearsCredentialsAndStopsRuntime(t *testing.T) {
	fake := newFakeControlPlane(t)
	dataDir := t.TempDir()
	m := testManager(t, dataDir, fake, nil)
	_, err := m.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL})
	require.NoError(t, err)
	fake.confirm()
	waitStatus(t, m, 3*time.Second, func(s Status) bool { return s.State == StateOnline && s.Connected })

	st, err := m.Leave()
	require.NoError(t, err)
	require.Equal(t, StateIdle, st.State)
	require.False(t, st.Paired)
	require.False(t, st.Connected)
	require.Empty(t, st.Fingerprint)
	_, err = os.Stat(node.CredentialsPath(filepath.Join(dataDir, NodeJoinDirName)))
	require.True(t, os.IsNotExist(err))
	_, err = os.Stat(node.IdentityPath(filepath.Join(dataDir, NodeJoinDirName)))
	require.True(t, os.IsNotExist(err))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, _, active := fake.stats()
		if active == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, _, _, active := fake.stats()
	require.Equal(t, 0, active)

	// Resume after leave is a no-op.
	res, err := m.Resume(context.Background())
	require.NoError(t, err)
	require.Equal(t, StateIdle, res.State)
	require.False(t, res.Paired)
}

func TestForcePairAndTerminalAuthError(t *testing.T) {
	fake := newFakeControlPlane(t)
	fake.handshakeErr = "unauthorized"
	m := testManager(t, t.TempDir(), fake, nil)
	_, err := m.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL})
	require.NoError(t, err)
	fake.confirm()
	st := waitStatus(t, m, 3*time.Second, func(s Status) bool { return s.State == StateError })
	require.True(t, st.Paired, "credentials are saved even when the channel auth later fails")
	require.False(t, st.Connected)
	require.NotEmpty(t, st.LastError)

	// ForcePair creates a new pairing session even though credentials exist.
	fake.mu.Lock()
	fake.handshakeErr = ""
	fake.mu.Unlock()
	st2, err := m.StartJoin(context.Background(), StartRequest{ServerURL: fake.server.URL, ForcePair: true})
	require.NoError(t, err)
	require.Equal(t, StatePairing, st2.State)
	require.Equal(t, 2, len(fake.pairingsSnapshot()))
}
