// Package nodejoin embeds the desktop "join a control plane as an execution
// node" runtime inside the server process. It reuses the shared node identity,
// pairing protocol, outbound WebSocket client and job executor without
// requiring the user to run the `niuniu-server node` CLI.
//
// All node-side state (identity, credentials, runtime store and workspaces)
// lives under a dedicated <data-dir>/node-join directory, isolated from the
// local control plane's own data.
package nodejoin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/discovery"
	"github.com/niuniu-dev/niuniu/internal/node"
)

// NodeJoinDirName is the isolated directory (under the control-plane data dir)
// that holds node-join identity, credentials and workspaces.
const NodeJoinDirName = "node-join"

// Node join states surfaced through the local API.
const (
	StateIdle         = "idle"
	StateDiscovering  = "discovering"
	StatePairing      = "pairing"
	StateConnecting   = "connecting"
	StateOnline       = "online"
	StateReconnecting = "reconnecting"
	StateDisconnected = "disconnected"
	StateError        = "error"
)

var (
	// ErrNoControlPlaneFound is returned when discovery finds no waiting control
	// plane on the local network.
	ErrNoControlPlaneFound = errors.New("node join: no waiting control plane found on the local network")
	// ErrInvalidServerURL is returned for an unparseable/unsupported control
	// plane address.
	ErrInvalidServerURL = errors.New("node join: invalid control plane URL")
	// ErrJoinClosed is returned after Close.
	ErrJoinClosed = errors.New("node join: manager is closed")
)

// Options configures a Manager. Zero values pick production defaults.
type Options struct {
	// DataDir is the control plane data directory. The join runtime keeps all
	// of its state under <DataDir>/node-join (unless JoinDir overrides it).
	DataDir string
	// JoinDir optionally overrides the isolated node-join directory.
	JoinDir string
	// Version is the node's reported version.
	Version string
	// ProbeCapabilities is a seam for tests to avoid real CLI probes.
	ProbeCapabilities func(version string) node.Capabilities
	// Discover is a seam for tests to avoid real mDNS browsing.
	Discover          func(ctx context.Context, timeout time.Duration) ([]discovery.NodePairService, error)
	HTTPClient        *http.Client
	PollInterval      time.Duration
	PairTimeout       time.Duration
	DiscoverTimeout   time.Duration
	HeartbeatInterval time.Duration
	HandshakeTimeout  time.Duration
	BackoffMin        time.Duration
	BackoffMax        time.Duration
	// Inventory returns the read-only inventory reported to the control plane.
	Inventory func(joinDir string) node.Inventory
	Now       func() time.Time
}

// StartRequest starts joining a control plane as a node. An empty ServerURL
// triggers LAN mDNS discovery of a waiting control plane.
type StartRequest struct {
	ServerURL string `json:"server_url,omitempty"`
	Name      string `json:"name,omitempty"`
	// ForcePair ignores existing credentials and always starts a new pairing
	// session (e.g. after the control plane removed the node).
	ForcePair bool `json:"force_pair,omitempty"`
}

// Status is the local-API view of the node-join runtime. Secrets (node token,
// pair secret) are never included.
type Status struct {
	State            string     `json:"state"`
	ServerURL        string     `json:"server_url,omitempty"`
	NodeID           int64      `json:"node_id,omitempty"`
	Name             string     `json:"name,omitempty"`
	Fingerprint      string     `json:"fingerprint,omitempty"`
	Paired           bool       `json:"paired"`
	Connected        bool       `json:"connected"`
	PairingCode      string     `json:"pairing_code,omitempty"`
	PairingURL       string     `json:"pairing_url,omitempty"`
	PairingExpiresAt *time.Time `json:"pairing_expires_at,omitempty"`
	PairedAt         *time.Time `json:"paired_at,omitempty"`
	LastError        string     `json:"last_error,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// ControlPlane is one discovered control plane (LAN gateway) on the network.
type ControlPlane struct {
	Name     string `json:"name,omitempty"`
	Host     string `json:"host,omitempty"`
	Address  string `json:"address,omitempty"`
	Port     int    `json:"port,omitempty"`
	URL      string `json:"url"`
	Version  string `json:"version,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	Waiting  bool   `json:"waiting"`
}

type joinState struct {
	state            string
	serverURL        string
	nodeID           int64
	name             string
	fingerprint      string
	paired           bool
	connected        bool
	pairingID        string
	pairingCode      string
	pairingExpiresAt *time.Time
	pairedAt         *time.Time
	lastError        string
	updatedAt        time.Time
}

// Manager owns the embedded node-join lifecycle.
type Manager struct {
	opts       Options
	joinDir    string
	rootCtx    context.Context
	rootCancel context.CancelFunc
	httpClient *http.Client
	opMu       sync.Mutex
	mu         sync.Mutex
	closed     bool
	gen        uint64
	st         joinState
	cancel     context.CancelFunc
	done       chan struct{}
}

// NewManager builds a node-join manager. Call Resume to auto-restore a saved
// pairing or StartJoin to begin a new one.
func NewManager(opts Options) *Manager {
	if opts.JoinDir == "" {
		opts.JoinDir = filepath.Join(opts.DataDir, NodeJoinDirName)
	}
	if opts.ProbeCapabilities == nil {
		opts.ProbeCapabilities = node.ProbeCapabilities
	}
	if opts.Discover == nil {
		opts.Discover = func(ctx context.Context, timeout time.Duration) ([]discovery.NodePairService, error) {
			return discovery.DiscoverNodePairServices(ctx, timeout)
		}
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = time.Second
	}
	if opts.PairTimeout <= 0 {
		opts.PairTimeout = 10 * time.Minute
	}
	if opts.DiscoverTimeout <= 0 {
		opts.DiscoverTimeout = 2 * time.Second
	}
	if opts.Inventory == nil {
		opts.Inventory = func(joinDir string) node.Inventory {
			return node.CollectInventory(joinDir, "")
		}
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	m := &Manager{
		opts:       opts,
		joinDir:    opts.JoinDir,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		httpClient: opts.HTTPClient,
	}
	m.st = joinState{state: StateIdle, updatedAt: opts.Now()}
	return m
}

// JoinDir returns the isolated node-join data directory.
func (m *Manager) JoinDir() string { return m.joinDir }

// Status returns a snapshot of the node-join state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) snapshotLocked() Status {
	st := Status{
		State:       m.st.state,
		ServerURL:   m.st.serverURL,
		NodeID:      m.st.nodeID,
		Name:        m.st.name,
		Fingerprint: m.st.fingerprint,
		Paired:      m.st.paired,
		Connected:   m.st.connected,
		PairingCode: m.st.pairingCode,
		LastError:   m.st.lastError,
		UpdatedAt:   m.st.updatedAt,
	}
	if m.st.state == "" {
		st.State = StateIdle
	}
	if st.PairingCode != "" {
		st.PairingURL = "niuniu://node-pair?code=" + st.PairingCode
	}
	if m.st.pairingExpiresAt != nil {
		t := *m.st.pairingExpiresAt
		st.PairingExpiresAt = &t
	}
	if m.st.pairedAt != nil {
		t := *m.st.pairedAt
		st.PairedAt = &t
	}
	return st
}

func (m *Manager) update(gen uint64, fn func(*joinState)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen != m.gen {
		return false
	}
	fn(&m.st)
	m.st.updatedAt = m.opts.Now()
	return true
}

func (m *Manager) setError(gen uint64, err error) {
	if err == nil {
		return
	}
	m.update(gen, func(s *joinState) {
		s.state = StateError
		s.connected = false
		s.lastError = err.Error()
		s.pairingID = ""
		s.pairingCode = ""
		s.pairingExpiresAt = nil
	})
}

// cancelActive invalidates and stops any running generation. Caller must hold
// opMu (except Close, which holds it too).
func (m *Manager) cancelActiveLocked() {
	m.mu.Lock()
	cancel := m.cancel
	done := m.done
	m.gen++
	m.cancel = nil
	m.done = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// StartJoin resolves the control plane address (via discovery when ServerURL is
// empty), creates the pairing session and returns immediately with the 6-digit
// pairing code. A background goroutine waits for claim+confirm, persists the
// issued credentials and then runs the outbound node channel.
func (m *Manager) StartJoin(ctx context.Context, req StartRequest) (*Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		st := m.Status()
		return &st, ErrJoinClosed
	}
	m.cancelActiveLocked()

	m.mu.Lock()
	m.gen++
	gen := m.gen
	m.st = joinState{state: StateConnecting, name: strings.TrimSpace(req.Name), updatedAt: m.opts.Now()}
	opCtx, cancel := context.WithCancel(m.rootCtx)
	done := make(chan struct{})
	m.cancel = cancel
	m.done = done
	m.mu.Unlock()

	startedCh := make(chan error, 1)
	go func() {
		defer close(done)
		m.runStart(opCtx, gen, req, startedCh)
	}()

	select {
	case err := <-startedCh:
		if err != nil {
			cancel()
			<-done
			st := m.Status()
			return &st, err
		}
		st := m.Status()
		return &st, nil
	case <-ctx.Done():
		cancel()
		<-done
		m.setError(gen, ctx.Err())
		st := m.Status()
		return &st, ctx.Err()
	}
}

func (m *Manager) runStart(ctx context.Context, gen uint64, req StartRequest, startedCh chan<- error) {
	notify := func(err error) {
		select {
		case startedCh <- err:
		default:
		}
	}
	serverURL, err := m.resolveServerURL(ctx, gen, req.ServerURL)
	if err != nil {
		m.setError(gen, err)
		notify(err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name, _ = os.Hostname()
		if name == "" {
			name = "node"
		}
	}
	m.update(gen, func(s *joinState) {
		s.serverURL = serverURL
		s.name = name
	})

	identity, _, err := node.LoadOrCreateIdentity(m.joinDir)
	if err != nil {
		wrapped := fmt.Errorf("node join: load node identity: %w", err)
		m.setError(gen, wrapped)
		notify(wrapped)
		return
	}
	m.update(gen, func(s *joinState) {
		s.fingerprint = identity.Fingerprint
	})

	creds, credErr := node.LoadCredentials(m.joinDir)
	if credErr == nil && !req.ForcePair &&
		creds.Fingerprint == identity.Fingerprint &&
		normalizedOrSame(creds.ServerURL) == serverURL {
		pairedAt := creds.PairedAt
		m.update(gen, func(s *joinState) {
			s.paired = true
			s.nodeID = creds.NodeID
			s.serverURL = creds.ServerURL
			s.pairedAt = &pairedAt
			s.state = StateConnecting
			s.lastError = ""
		})
		notify(nil)
		m.runRuntime(ctx, gen, creds, identity, m.probeCaps())
		return
	}
	if credErr != nil && !errors.Is(credErr, node.ErrNotPaired) {
		wrapped := fmt.Errorf("node join: load credentials: %w", credErr)
		m.setError(gen, wrapped)
		notify(wrapped)
		return
	}

	caps := m.probeCaps()
	pairCtx, cancelPair := context.WithTimeout(ctx, m.opts.PairTimeout)
	defer cancelPair()
	created, err := node.StartPairing(pairCtx, m.httpClient, serverURL, identity, name, caps)
	if err != nil {
		wrapped := fmt.Errorf("node join: start pairing: %w", err)
		m.setError(gen, wrapped)
		notify(wrapped)
		return
	}
	expires := created.ExpiresAt
	m.update(gen, func(s *joinState) {
		s.state = StatePairing
		s.pairingID = created.PairingID
		s.pairingCode = created.Code
		s.pairingExpiresAt = &expires
		s.lastError = ""
	})
	notify(nil)

	polled, err := node.WaitForPairing(pairCtx, m.httpClient, serverURL, created.PairingID, created.PairSecret, m.opts.PollInterval)
	if err != nil {
		m.setError(gen, fmt.Errorf("node join: wait for pairing confirmation: %w", err))
		return
	}
	if polled.NodeID <= 0 {
		m.setError(gen, errors.New("node join: pairing confirmed without node id"))
		return
	}
	pairedAt := m.opts.Now()
	saved := &node.Credentials{
		ServerURL:   serverURL,
		NodeID:      polled.NodeID,
		NodeToken:   polled.NodeToken,
		Fingerprint: identity.Fingerprint,
		PairedAt:    pairedAt,
	}
	if err := node.SaveCredentials(m.joinDir, *saved); err != nil {
		m.setError(gen, fmt.Errorf("node join: persist credentials: %w", err))
		return
	}
	m.update(gen, func(s *joinState) {
		s.paired = true
		s.nodeID = saved.NodeID
		s.pairedAt = &pairedAt
		s.pairingID = ""
		s.pairingCode = ""
		s.pairingExpiresAt = nil
		s.state = StateConnecting
		s.lastError = ""
	})
	m.runRuntime(ctx, gen, saved, identity, caps)
}

func normalizedOrSame(raw string) string {
	if norm, err := NormalizeServerURL(raw); err == nil {
		return norm
	}
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func (m *Manager) resolveServerURL(ctx context.Context, gen uint64, raw string) (string, error) {
	if strings.TrimSpace(raw) != "" {
		return NormalizeServerURL(raw)
	}
	m.update(gen, func(s *joinState) {
		s.state = StateDiscovering
		s.serverURL = ""
		s.lastError = ""
	})
	planes, err := m.Discover(ctx, m.opts.DiscoverTimeout)
	if err != nil && len(planes) == 0 {
		return "", fmt.Errorf("%w: %v", ErrNoControlPlaneFound, err)
	}
	for _, cp := range planes {
		if !cp.Waiting || strings.TrimSpace(cp.URL) == "" {
			continue
		}
		urlStr, nerr := NormalizeServerURL(cp.URL)
		if nerr != nil {
			continue
		}
		return urlStr, nil
	}
	return "", ErrNoControlPlaneFound
}

// NormalizeServerURL validates and canonicalises a control-plane base URL.
func NormalizeServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: empty address", ErrInvalidServerURL)
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidServerURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
	case "ws":
		scheme = "http"
	case "wss":
		scheme = "https"
	default:
		return "", fmt.Errorf("%w: unsupported scheme %q", ErrInvalidServerURL, u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("%w: missing host", ErrInvalidServerURL)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: credentials in URL are not allowed", ErrInvalidServerURL)
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("%w: unexpected path %q", ErrInvalidServerURL, u.Path)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: query/fragment are not allowed", ErrInvalidServerURL)
	}
	return scheme + "://" + u.Host, nil
}

func (m *Manager) probeCaps() node.Capabilities {
	if m.opts.ProbeCapabilities == nil {
		return node.ProbeCapabilities(m.opts.Version)
	}
	return m.opts.ProbeCapabilities(m.opts.Version)
}

// Discover browses the LAN for node-pair gateways (mDNS by default).
func (m *Manager) Discover(ctx context.Context, timeout time.Duration) ([]ControlPlane, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = m.opts.DiscoverTimeout
	}
	services, err := m.opts.Discover(ctx, timeout)
	out := make([]ControlPlane, 0, len(services))
	for _, svc := range services {
		baseURL := discovery.NodePairServiceURL(svc)
		if baseURL == "" {
			continue
		}
		addr := svc.IPv4
		if addr == "" {
			addr = svc.IPv6
		}
		if addr == "" {
			addr = svc.Host
		}
		out = append(out, ControlPlane{
			Name:     svc.Name,
			Host:     svc.Host,
			Address:  addr,
			Port:     svc.Port,
			URL:      baseURL,
			Version:  svc.Version,
			Hostname: svc.Hostname,
			Waiting:  svc.Waiting,
		})
	}
	return out, err
}

// Resume restores a previously paired node from the isolated node-join
// directory. When no credentials exist it is a no-op returning the current
// (idle) status.
func (m *Manager) Resume(ctx context.Context) (*Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		st := m.Status()
		return &st, ErrJoinClosed
	}
	creds, err := node.LoadCredentials(m.joinDir)
	if errors.Is(err, node.ErrNotPaired) {
		st := m.Status()
		return &st, nil
	}
	if err != nil {
		wrapped := fmt.Errorf("node join: load credentials: %w", err)
		m.mu.Lock()
		gen := m.gen
		m.mu.Unlock()
		m.setError(gen, wrapped)
		st := m.Status()
		return &st, wrapped
	}
	identity, err := node.LoadIdentity(m.joinDir)
	if err != nil {
		wrapped := fmt.Errorf("node join: load node identity: %w", err)
		m.mu.Lock()
		gen := m.gen
		m.mu.Unlock()
		m.setError(gen, wrapped)
		st := m.Status()
		return &st, wrapped
	}
	if creds.Fingerprint != identity.Fingerprint {
		wrapped := errors.New("node join: stored credentials do not match node identity")
		m.mu.Lock()
		gen := m.gen
		m.mu.Unlock()
		m.setError(gen, wrapped)
		st := m.Status()
		return &st, wrapped
	}
	serverURL := normalizedOrSame(creds.ServerURL)
	creds.ServerURL = serverURL

	m.mu.Lock()
	if m.cancel != nil && m.st.nodeID == creds.NodeID && m.st.serverURL == serverURL &&
		(m.st.state == StateOnline || m.st.state == StateConnecting || m.st.state == StateReconnecting) {
		st := m.snapshotLocked()
		m.mu.Unlock()
		return &st, nil
	}
	m.mu.Unlock()

	m.cancelActiveLocked()

	m.mu.Lock()
	m.gen++
	gen := m.gen
	opCtx, cancel := context.WithCancel(m.rootCtx)
	done := make(chan struct{})
	pairedAt := creds.PairedAt
	m.st = joinState{
		state:       StateConnecting,
		serverURL:   serverURL,
		nodeID:      creds.NodeID,
		fingerprint: identity.Fingerprint,
		paired:      true,
		pairedAt:    &pairedAt,
		updatedAt:   m.opts.Now(),
	}
	m.cancel = cancel
	m.done = done
	st := m.snapshotLocked()
	m.mu.Unlock()

	go func() {
		defer close(done)
		m.runRuntime(opCtx, gen, creds, identity, m.probeCaps())
	}()
	return &st, nil
}

// Disconnect stops the outbound node connection but keeps the saved credentials
// so Resume (or a restart) can reconnect.
func (m *Manager) Disconnect() (*Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	paired := m.st.paired
	m.mu.Unlock()
	if closed {
		st := m.Status()
		return &st, ErrJoinClosed
	}
	m.cancelActiveLocked()
	m.mu.Lock()
	if paired {
		m.st.state = StateDisconnected
	} else {
		m.st.state = StateIdle
	}
	m.st.connected = false
	m.st.pairingID = ""
	m.st.pairingCode = ""
	m.st.pairingExpiresAt = nil
	m.st.lastError = ""
	m.st.updatedAt = m.opts.Now()
	st := m.snapshotLocked()
	m.mu.Unlock()
	return &st, nil
}

// Leave stops the runtime, forgets credentials and removes the node identity
// from the isolated node-join directory.
func (m *Manager) Leave() (*Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		st := m.Status()
		return &st, ErrJoinClosed
	}
	m.cancelActiveLocked()
	var errs []error
	for _, p := range []string{node.CredentialsPath(m.joinDir), node.IdentityPath(m.joinDir)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove %s: %w", filepath.Base(p), err))
		}
	}
	m.mu.Lock()
	m.st = joinState{state: StateIdle, updatedAt: m.opts.Now()}
	st := m.snapshotLocked()
	m.mu.Unlock()
	return &st, errors.Join(errs...)
}

// Close stops the runtime and prevents further operations / resumes.
func (m *Manager) Close() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.mu.Unlock()
	m.rootCancel()
	m.cancelActiveLocked()
	return nil
}

// senderBox holds the current connection's signed frame sender so the executor
// can emit job frames across reconnects.
type senderBox struct {
	mu sync.RWMutex
	fn func(typ string, payload any) error
}

func (b *senderBox) set(fn func(typ string, payload any) error) {
	b.mu.Lock()
	b.fn = fn
	b.mu.Unlock()
}

func (b *senderBox) clear() {
	b.mu.Lock()
	b.fn = nil
	b.mu.Unlock()
}

func (b *senderBox) send(typ string, payload any) error {
	b.mu.RLock()
	fn := b.fn
	b.mu.RUnlock()
	if fn == nil {
		return errors.New("node join: not connected")
	}
	return fn(typ, payload)
}

func (m *Manager) runRuntime(ctx context.Context, gen uint64, creds *node.Credentials, identity *node.StoredIdentity, caps node.Capabilities) {
	sender := &senderBox{}
	executor, err := node.NewExecutor(node.ExecutorOptions{
		DataDir:   m.joinDir,
		ServerURL: creds.ServerURL,
		Version:   m.opts.Version,
		Send: func(typ string, payload any) error {
			return sender.send(typ, payload)
		},
	})
	if err != nil {
		m.setError(gen, fmt.Errorf("node join: init executor: %w", err))
		return
	}
	defer executor.Close()

	pairedAt := creds.PairedAt
	m.update(gen, func(s *joinState) {
		s.state = StateConnecting
		s.connected = false
		s.paired = true
		s.nodeID = creds.NodeID
		s.serverURL = creds.ServerURL
		s.pairedAt = &pairedAt
		s.lastError = ""
	})

	invFn := m.opts.Inventory
	client := node.NewClient(node.RunOptions{
		ServerURL:         creds.ServerURL,
		NodeID:            creds.NodeID,
		NodeToken:         creds.NodeToken,
		Identity:          identity.Identity,
		Fingerprint:       identity.Fingerprint,
		Version:           m.opts.Version,
		Capabilities:      caps,
		Inventory:         func() node.Inventory { return invFn(m.joinDir) },
		HeartbeatInterval: m.opts.HeartbeatInterval,
		HandshakeTimeout:  m.opts.HandshakeTimeout,
		BackoffMin:        m.opts.BackoffMin,
		BackoffMax:        m.opts.BackoffMax,
		OnConnected: func(ack node.HelloAckFrame) {
			m.update(gen, func(s *joinState) {
				s.state = StateOnline
				s.connected = true
				s.lastError = ""
				if ack.NodeID > 0 {
					s.nodeID = ack.NodeID
				}
			})
		},
		OnSender: func(send func(typ string, payload any) error) {
			sender.set(send)
		},
		OnServerFrame: func(typ string, payload json.RawMessage) {
			switch typ {
			case node.FrameJobStart, node.FrameJobMessage, node.FrameJobCancel, node.FrameJobClear,
				node.FrameJobReconcile, node.FrameTermOpen, node.FrameTermInput, node.FrameTermResize, node.FrameTermClose:
				executor.HandleCommand(ctx, typ, payload)
			}
		},
		OnDisconnected: func(err error) {
			sender.clear()
			if err == nil {
				return
			}
			m.update(gen, func(s *joinState) {
				s.connected = false
				s.state = StateReconnecting
				s.lastError = err.Error()
			})
		},
	})
	runErr := client.Run(ctx)
	sender.clear()
	if ctx.Err() != nil {
		return
	}
	if runErr != nil {
		slog.Warn("node join: node channel stopped", "error", runErr)
		m.setError(gen, runErr)
		return
	}
	m.update(gen, func(s *joinState) {
		s.connected = false
		if s.state == StateOnline || s.state == StateConnecting || s.state == StateReconnecting {
			s.state = StateDisconnected
		}
	})
}
