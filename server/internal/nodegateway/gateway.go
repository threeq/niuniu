// Package nodegateway implements the persistent, node-dedicated LAN listener
// exposed by a desktop control plane so that another desktop can join it as an
// execution node. It is intentionally narrow: only node pairing, the node
// authenticating WebSocket channel and loopback-forwarded MCP requests are
// reachable over the LAN; the rest of the control plane stays bound to
// loopback.
package nodegateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/discovery"
)

const (
	// PortFileName stores the last successfully bound gateway port inside the
	// control plane data dir so restarts keep a stable address for paired nodes.
	PortFileName = "node-gateway.port"

	defaultListenHost = "0.0.0.0"
	defaultRateWindow = time.Minute

	defaultPairCreateLimit = 30
	defaultPairPollLimit   = 240
	defaultWSConnectLimit  = 60
	defaultMCPLimit        = 1200
)

// RateLimits configures per-source-IP sliding-window limits at the LAN edge.
// A non-positive limit disables that limiter.
type RateLimits struct {
	PairCreate int
	PairPoll   int
	WS         int
	MCP        int
	Window     time.Duration
}

// DefaultRateLimits returns the production LAN edge limits.
func DefaultRateLimits() RateLimits {
	return RateLimits{
		PairCreate: defaultPairCreateLimit,
		PairPoll:   defaultPairPollLimit,
		WS:         defaultWSConnectLimit,
		MCP:        defaultMCPLimit,
		Window:     defaultRateWindow,
	}
}

func (r RateLimits) normalized() RateLimits {
	if r.PairCreate == 0 {
		r.PairCreate = defaultPairCreateLimit
	}
	if r.PairPoll == 0 {
		r.PairPoll = defaultPairPollLimit
	}
	if r.WS == 0 {
		r.WS = defaultWSConnectLimit
	}
	if r.MCP == 0 {
		r.MCP = defaultMCPLimit
	}
	if r.Window <= 0 {
		r.Window = defaultRateWindow
	}
	// Negative values explicitly disable a limiter; positive values were
	// filled by the defaults above. Zero from a partial struct is treated as
	// "use default" so callers can override one field.
	return r
}

// Options configures a Gateway.
type Options struct {
	// DataDir is the control plane data directory (the stable port file lives
	// here). Required for Start.
	DataDir string
	// TargetURL is the local loopback control-plane base URL. It may also be
	// supplied later via SetTargetURL.
	TargetURL string
	// Host is the listen interface, default "0.0.0.0".
	Host string
	// Version is advertised in the mDNS TXT record.
	Version string
	// DisableMDNS suppresses the `_niuniu-node-pair._tcp` mDNS advertisement.
	DisableMDNS bool
	// RateLimits overrides the LAN edge limits.
	RateLimits RateLimits
	// Now is a test clock.
	Now func() time.Time
}

// Status is the local-API view of the LAN gateway.
type Status struct {
	Running     bool      `json:"running"`
	Port        int       `json:"port,omitempty"`
	Addresses   []string  `json:"addresses"`
	URLs        []string  `json:"urls"`
	Waiting     bool      `json:"waiting"`
	MDNS        bool      `json:"mdns"`
	ServiceName string    `json:"service_name"`
	LastError   string    `json:"last_error,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Gateway owns the node-dedicated LAN listener and its mDNS advertisement.
type Gateway struct {
	opts      Options
	target    *url.URL
	portFile  string
	limiter   *rateLimiter
	now       func() time.Time
	lifecycle sync.Mutex // serialises Start/Stop/SetWaiting/SetTargetURL
	mu        sync.RWMutex

	handler    *gatewayHandler
	server     *http.Server
	listener   net.Listener
	conns      *trackingListener
	advertiser *discovery.NodePairAdvertiser
	running    bool
	port       int
	waiting    bool
	mdns       bool
	lastErr    string
	updatedAt  time.Time
}

// New builds a Gateway from opts. Call Start to bind the listener.
func New(opts Options) *Gateway {
	if strings.TrimSpace(opts.Host) == "" {
		opts.Host = defaultListenHost
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	g := &Gateway{
		opts:      opts,
		portFile:  filepath.Join(opts.DataDir, PortFileName),
		now:       now,
		limiter:   newRateLimiter(opts.RateLimits, now),
		updatedAt: now(),
	}
	if strings.TrimSpace(opts.TargetURL) != "" {
		if u, err := parseLoopbackTarget(opts.TargetURL); err == nil {
			g.target = u
		}
	}
	g.handler = newGatewayHandler(g.targetURL, g.limiter)
	return g
}

// SetTargetURL points the gateway at the local loopback control plane. Only
// loopback targets are accepted so a misconfiguration can never turn the LAN
// listener into an open proxy.
func (g *Gateway) SetTargetURL(raw string) error {
	u, err := parseLoopbackTarget(raw)
	if err != nil {
		return err
	}
	g.lifecycle.Lock()
	defer g.lifecycle.Unlock()
	g.mu.Lock()
	g.target = u
	g.mu.Unlock()
	return nil
}

func parseLoopbackTarget(raw string) (*url.URL, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return nil, errors.New("node gateway: target URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("node gateway: invalid target URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("node gateway: unsupported target scheme %q", u.Scheme)
	}
	if u.User != nil {
		return nil, errors.New("node gateway: credentials in target URL are not allowed")
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("node gateway: target URL missing host")
	}
	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("node gateway: target %q must be loopback", host)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("node gateway: target URL must be a base URL")
	}
	u.Path = ""
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u, nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func (g *Gateway) targetURL() *url.URL {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.target
}

// Start binds the stable LAN listener (reusing the persisted port when
// possible), starts serving and — while waiting for a node to join —
// advertises `_niuniu-node-pair._tcp` over mDNS.
func (g *Gateway) Start(ctx context.Context) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	g.lifecycle.Lock()
	defer g.lifecycle.Unlock()

	g.mu.RLock()
	alreadyRunning := g.running
	target := g.target
	g.mu.RUnlock()
	if target == nil && strings.TrimSpace(g.opts.TargetURL) != "" {
		u, err := parseLoopbackTarget(g.opts.TargetURL)
		if err != nil {
			return g.Status(), err
		}
		g.mu.Lock()
		g.target = u
		g.mu.Unlock()
		target = u
	}
	if target == nil {
		return g.Status(), errors.New("node gateway: target URL is required")
	}
	if alreadyRunning {
		return g.Status(), nil
	}
	if strings.TrimSpace(g.opts.DataDir) == "" {
		return g.Status(), errors.New("node gateway: data dir is required")
	}

	ln, port, err := g.listenStablePort()
	if err != nil {
		g.mu.Lock()
		g.lastErr = err.Error()
		g.updatedAt = g.now()
		g.mu.Unlock()
		return g.Status(), err
	}

	tracked := &trackingListener{Listener: ln, conns: map[net.Conn]struct{}{}}
	srv := &http.Server{
		Handler:           g.handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	g.mu.Lock()
	g.server = srv
	g.listener = tracked
	g.conns = tracked
	g.port = port
	g.running = true
	g.lastErr = ""
	g.updatedAt = g.now()
	if g.waiting && !g.opts.DisableMDNS {
		g.startMDNSLocked(port)
	}
	g.mu.Unlock()

	go func() {
		if serr := srv.Serve(tracked); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			slog.Warn("node gateway: serve stopped", "error", serr)
		}
	}()
	slog.Info("node gateway listening", "addr", ln.Addr().String(), "port", port, "waiting", g.Status().Waiting)
	return g.Status(), nil
}

func (g *Gateway) listenStablePort() (net.Listener, int, error) {
	host := g.opts.Host
	if strings.TrimSpace(host) == "" {
		host = defaultListenHost
	}
	network := listenNetwork(host)
	preferred := readPersistedPort(g.portFile)
	if preferred > 0 {
		if ln, err := net.Listen(network, net.JoinHostPort(host, strconv.Itoa(preferred))); err == nil {
			return ln, preferred, nil
		} else {
			slog.Info("node gateway: preferred port unavailable, falling back to ephemeral", "port", preferred, "error", err)
		}
	}
	ln, err := net.Listen(network, net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, 0, fmt.Errorf("node gateway: listen: %w", err)
	}
	port := 0
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		port = tcp.Port
	}
	if port <= 0 {
		_ = ln.Close()
		return nil, 0, errors.New("node gateway: failed to determine bound port")
	}
	if err := os.MkdirAll(filepath.Dir(g.portFile), 0o755); err != nil {
		_ = ln.Close()
		return nil, 0, fmt.Errorf("node gateway: prepare data dir: %w", err)
	}
	if err := os.WriteFile(g.portFile, []byte(strconv.Itoa(port)), 0o600); err != nil {
		_ = ln.Close()
		return nil, 0, fmt.Errorf("node gateway: persist port: %w", err)
	}
	return ln, port, nil
}

// listenNetwork pins literal IPv4 hosts (including 0.0.0.0) to tcp4 so the
// listener is a real IPv4 wildcard on every OS instead of a dual-stack [::]
// socket.
func listenNetwork(host string) string {
	h := strings.Trim(host, "[]")
	if ip := net.ParseIP(h); ip != nil {
		if ip.To4() != nil {
			return "tcp4"
		}
		return "tcp6"
	}
	return "tcp"
}

func readPersistedPort(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

func (g *Gateway) startMDNSLocked(port int) {
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "niuniu"
	}
	txt := []string{
		"version=" + strings.TrimSpace(g.opts.Version),
		"hostname=" + hostname,
		"waiting=1",
	}
	adv, err := discovery.PublishNodePairService("niuniu-node-"+hostname, port, txt)
	if err != nil {
		slog.Warn("node gateway: mdns advertisement failed", "error", err)
		g.mdns = false
		return
	}
	g.advertiser = adv
	g.mdns = true
}

func (g *Gateway) stopMDNSLocked() *discovery.NodePairAdvertiser {
	adv := g.advertiser
	g.advertiser = nil
	g.mdns = false
	return adv
}

// Stop shuts down the listener and mDNS advertisement. The persisted port is
// kept so the next Start reuses the same address.
func (g *Gateway) Stop(ctx context.Context) error {
	g.lifecycle.Lock()
	defer g.lifecycle.Unlock()
	g.mu.Lock()
	srv := g.server
	tracked := g.conns
	adv := g.stopMDNSLocked()
	wasRunning := g.running
	g.running = false
	g.server = nil
	g.listener = nil
	g.conns = nil
	g.port = 0
	g.waiting = false
	g.lastErr = ""
	g.updatedAt = g.now()
	g.mu.Unlock()
	if adv != nil {
		adv.Shutdown()
	}
	if !wasRunning || srv == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	err := srv.Shutdown(ctx)
	if tracked != nil {
		tracked.closeAll()
	}
	_ = srv.Close()
	return err
}

// SetWaiting toggles whether this control plane is waiting for a node to join.
// mDNS is only advertised while waiting (and the gateway is running) so the
// node-pair service is discoverable only during an explicit add-node flow.
func (g *Gateway) SetWaiting(waiting bool) {
	g.lifecycle.Lock()
	defer g.lifecycle.Unlock()
	g.mu.Lock()
	g.waiting = waiting
	g.updatedAt = g.now()
	var toStop *discovery.NodePairAdvertiser
	if g.running {
		if waiting && !g.opts.DisableMDNS && g.advertiser == nil {
			g.startMDNSLocked(g.port)
		} else if !waiting {
			toStop = g.stopMDNSLocked()
		}
	}
	g.mu.Unlock()
	if toStop != nil {
		toStop.Shutdown()
	}
}

// Status returns a snapshot of the gateway state.
func (g *Gateway) Status() Status {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.statusLocked()
}

func (g *Gateway) statusLocked() Status {
	st := Status{
		Running:     g.running,
		Port:        g.port,
		Addresses:   []string{},
		URLs:        []string{},
		Waiting:     g.waiting,
		MDNS:        g.mdns,
		ServiceName: discovery.NodePairServiceName,
		LastError:   g.lastErr,
		UpdatedAt:   g.updatedAt,
	}
	if g.running && g.port > 0 {
		ips := LANAddresses()
		// An IPv4/0.0.0.0 listener is only reachable over IPv4; avoid showing
		// IPv6 URLs that would not connect.
		if ip := net.ParseIP(strings.Trim(g.opts.Host, "[]")); ip == nil || ip.To4() != nil {
			v4 := make([]string, 0, len(ips))
			for _, candidate := range ips {
				if parsed := net.ParseIP(candidate); parsed != nil && parsed.To4() != nil {
					v4 = append(v4, candidate)
				}
			}
			ips = v4
		}
		st.Addresses = ips
		for _, ip := range ips {
			st.URLs = append(st.URLs, "http://"+net.JoinHostPort(ip, strconv.Itoa(g.port)))
		}
	}
	return st
}

// LANAddresses returns non-loopback, non-link-local addresses of active
// network interfaces, IPv4 first, suitable for showing LAN-reachable URLs.
func LANAddresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []string{}
	}
	seen := map[string]bool{}
	var ips []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
				continue
			}
			s := ip.String()
			if seen[s] {
				continue
			}
			seen[s] = true
			ips = append(ips, ip)
		}
	}
	sort.SliceStable(ips, func(i, j int) bool {
		i4 := ips[i].To4() != nil
		j4 := ips[j].To4() != nil
		if i4 != j4 {
			return i4
		}
		return ips[i].String() < ips[j].String()
	})
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.String())
	}
	return out
}

// Handler exposes the allowlist router and reverse proxy without a listener
// (tests and embedding). Normally callers use Start.
func (g *Gateway) Handler() http.Handler { return g.handler }

// ---- allowlist handler + reverse proxy -----------------------------------

type gatewayHandler struct {
	targetFn func() *url.URL
	limiter  *rateLimiter
	proxy    *httputil.ReverseProxy
}

func newGatewayHandler(targetFn func() *url.URL, limiter *rateLimiter) *gatewayHandler {
	h := &gatewayHandler{targetFn: targetFn, limiter: limiter}
	h.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			tgt := h.targetFn()
			if tgt != nil {
				pr.Out.URL.Scheme = tgt.Scheme
				pr.Out.URL.Host = tgt.Host
				pr.Out.Host = tgt.Host
			}
			// The local control plane only trusts loopback reverse proxies; set
			// the true LAN client IP in X-Forwarded-For so Gin's ClientIP (rate
			// limiting / audit) sees per-source addresses instead of 127.0.0.1.
			pr.SetXForwarded()
			// Reserve internal/forwarding headers: external LAN callers may
			// never inject them through the gateway.
			pr.Out.Header.Del("X-Niuniu-Internal-Token")
			pr.Out.Header.Del("X-Real-IP")
			pr.Out.Header.Del("Forwarded")
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Warn("node gateway: upstream request failed", "path", r.URL.Path, "error", err)
			writeJSONError(w, http.StatusBadGateway, "gateway upstream error", "UPSTREAM_ERROR")
		},
	}
	return h
}

func (h *gatewayHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if unsafeRequestPath(r) {
		http.NotFound(w, r)
		return
	}
	if h.targetFn() == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "gateway target not configured", "TARGET_UNAVAILABLE")
		return
	}
	p := r.URL.Path
	ip := clientIP(r)
	switch {
	case r.Method == http.MethodPost && p == "/api/node-pairing/sessions":
		if !h.limiter.allow("pair-create", ip) {
			writeJSONError(w, http.StatusTooManyRequests, "rate limited", "RATE_LIMITED")
			return
		}
		h.proxy.ServeHTTP(w, r)
	case r.Method == http.MethodGet && isPairingSessionPath(p):
		if !h.limiter.allow("pair-poll", ip) {
			writeJSONError(w, http.StatusTooManyRequests, "rate limited", "RATE_LIMITED")
			return
		}
		h.proxy.ServeHTTP(w, r)
	case r.Method == http.MethodGet && isNodeChannelPath(p):
		if !h.limiter.allow("ws", ip) {
			writeJSONError(w, http.StatusTooManyRequests, "rate limited", "RATE_LIMITED")
			return
		}
		h.proxy.ServeHTTP(w, r)
	case p == "/mcp" || strings.HasPrefix(p, "/mcp/"):
		if !h.limiter.allow("mcp", ip) {
			writeJSONError(w, http.StatusTooManyRequests, "rate limited", "RATE_LIMITED")
			return
		}
		h.proxy.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

func unsafeRequestPath(r *http.Request) bool {
	p := r.URL.Path
	raw := strings.ToLower(r.URL.RawPath)
	if strings.Contains(p, "..") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return true
	}
	if strings.Contains(raw, "%2e") || strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(raw, "%00") {
		return true
	}
	if p == "" || p[0] != '/' {
		return true
	}
	trimmed := p
	if len(trimmed) > 1 && strings.HasSuffix(trimmed, "/") {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	return path.Clean(p) != trimmed
}

func isPairingSessionPath(p string) bool {
	const prefix = "/api/node-pairing/sessions/"
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	rest := p[len(prefix):]
	return rest != "" && len(rest) <= 256 && !strings.Contains(rest, "/")
}

func isNodeChannelPath(p string) bool {
	const prefix = "/ws/nodes/"
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	rest := p[len(prefix):]
	if rest == "" || strings.Contains(rest, "/") {
		return false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	return err == nil && id > 0
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "unknown"
	}
	return host
}

func writeJSONError(w http.ResponseWriter, status int, msg, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
		"code":  code,
	})
}

type rateLimiter struct {
	mu     sync.Mutex
	limits RateLimits
	now    func() time.Time
	hits   map[string][]time.Time
}

func newRateLimiter(limits RateLimits, now func() time.Time) *rateLimiter {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &rateLimiter{
		limits: limits.normalized(),
		now:    now,
		hits:   map[string][]time.Time{},
	}
}

func (l *rateLimiter) limitFor(kind string) int {
	switch kind {
	case "pair-create":
		return l.limits.PairCreate
	case "pair-poll":
		return l.limits.PairPoll
	case "ws":
		return l.limits.WS
	case "mcp":
		return l.limits.MCP
	default:
		return 0
	}
}

func (l *rateLimiter) allow(kind, source string) bool {
	limit := l.limitFor(kind)
	if limit <= 0 {
		return true
	}
	now := l.now()
	cutoff := now.Add(-l.limits.Window)
	key := kind + "|" + source
	l.mu.Lock()
	defer l.mu.Unlock()
	existing := l.hits[key]
	kept := existing[:0]
	for _, t := range existing {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	if len(l.hits) > 4096 {
		for k, times := range l.hits {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(l.hits, k)
			}
		}
	}
	return true
}

// trackingListener remembers accepted connections so Gateway.Stop can close
// hijacked connections (e.g. the node WebSocket) that http.Server.Shutdown does
// not track.
type trackingListener struct {
	net.Listener
	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func (l *trackingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tc := &trackedConn{Conn: c, l: l}
	l.mu.Lock()
	l.conns[tc] = struct{}{}
	l.mu.Unlock()
	return tc, nil
}

func (l *trackingListener) remove(c net.Conn) {
	l.mu.Lock()
	delete(l.conns, c)
	l.mu.Unlock()
}

func (l *trackingListener) closeAll() {
	l.mu.Lock()
	conns := make([]net.Conn, 0, len(l.conns))
	for c := range l.conns {
		conns = append(conns, c)
	}
	l.conns = map[net.Conn]struct{}{}
	l.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

type trackedConn struct {
	net.Conn
	l    *trackingListener
	once sync.Once
}

func (c *trackedConn) Close() error {
	var err error
	c.once.Do(func() {
		c.l.remove(c)
		err = c.Conn.Close()
	})
	return err
}
