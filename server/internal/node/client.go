package node

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/niuniu-dev/niuniu/go-shared/pairingcrypto"
)

// WebSocket close codes used by the node channel handshake.
const (
	CloseUnauthorized    = 4001
	CloseHandshakeFailed = 4002
	CloseProtocolError   = 4003
	CloseNodeRemoved     = 4004
)

var (
	// ErrUnauthorized is returned when the node token is missing/invalid/revoked
	// or the node was removed (terminal — do not reconnect).
	ErrUnauthorized = errors.New("node: unauthorized or revoked")
	// ErrHandshakeRejected is returned when the control plane rejects the node
	// handshake (e.g. fingerprint mismatch or invalid signature).
	ErrHandshakeRejected = errors.New("node: handshake rejected")
)

// APIError is a structured non-2xx response from the control plane.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("control plane error %d (%s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("control plane error %d: %s", e.StatusCode, e.Message)
}

type apiErrorBody struct {
	Error   string `json:"error"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func decodeAPIError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var env apiErrorBody
	_ = json.Unmarshal(body, &env)
	msg := env.Message
	if msg == "" {
		msg = env.Error
	}
	code := env.Code
	if code == "" {
		code = env.Error
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	return &APIError{StatusCode: resp.StatusCode, Code: code, Message: msg}
}

// PairingCreateRequest is POSTed by the node to start a pairing session.
type PairingCreateRequest struct {
	PublicKey    string        `json:"public_key"`
	Fingerprint  string        `json:"fingerprint"`
	Name         string        `json:"name"`
	OS           string        `json:"os"`
	Arch         string        `json:"arch"`
	Version      string        `json:"version"`
	Capabilities *Capabilities `json:"capabilities,omitempty"`
}

// PairingCreateResponse is returned when a pairing session has been created.
// PairSecret is held only by the node and is used to poll/retrieve its token.
type PairingCreateResponse struct {
	PairingID  string    `json:"pairing_id"`
	Code       string    `json:"code"`
	ExpiresAt  time.Time `json:"expires_at"`
	TTLSeconds int       `json:"ttl_seconds"`
	PairSecret string    `json:"pair_secret"`
	PairingURL string    `json:"pairing_url,omitempty"`
}

// PairingPollResponse is the node's view of its pairing session.
type PairingPollResponse struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	NodeID    int64     `json:"node_id"`
	ExpiresAt time.Time `json:"expires_at"`
	NodeToken string    `json:"node_token,omitempty"`
}

func trimServerURL(serverURL string) string {
	return strings.TrimRight(strings.TrimSpace(serverURL), "/")
}

// StartPairing creates a pairing session on the control plane using the node's
// persisted public identity.
func StartPairing(ctx context.Context, hc *http.Client, serverURL string, stored *StoredIdentity, name string, caps Capabilities) (*PairingCreateResponse, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	if name == "" {
		name = "node"
	}
	reqBody := PairingCreateRequest{
		PublicKey:    base64.StdEncoding.EncodeToString(stored.Identity.EdPub),
		Fingerprint:  stored.Fingerprint,
		Name:         name,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Version:      caps.Version,
		Capabilities: &caps,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trimServerURL(serverURL)+"/api/node-pairing/sessions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, decodeAPIError(resp)
	}
	var out PairingCreateResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("node: decode pairing response: %w", err)
	}
	if out.PairingID == "" || out.Code == "" || out.PairSecret == "" {
		return nil, errors.New("node: incomplete pairing response")
	}
	return &out, nil
}

// PollPairing fetches the current pairing session state using the node-held
// pair secret. It is intentionally unauthenticated by user credentials.
func PollPairing(ctx context.Context, hc *http.Client, serverURL, pairingID, pairSecret string) (*PairingPollResponse, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	u := trimServerURL(serverURL) + "/api/node-pairing/sessions/" + url.PathEscape(pairingID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Pair-Secret", pairSecret)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, decodeAPIError(resp)
	}
	var out PairingPollResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("node: decode poll response: %w", err)
	}
	return &out, nil
}

// WaitForPairing polls until the control plane confirms the pairing session and
// returns the issued node token, or until ctx/timeout/error.
func WaitForPairing(ctx context.Context, hc *http.Client, serverURL, pairingID, pairSecret string, pollInterval time.Duration) (*PairingPollResponse, error) {
	if pollInterval <= 0 {
		pollInterval = time.Second
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		res, err := PollPairing(ctx, hc, serverURL, pairingID, pairSecret)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				switch apiErr.StatusCode {
				case http.StatusGone, http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
					return nil, err
				}
			}
			// Transient network error: keep polling until ctx ends.
		} else {
			switch res.Status {
			case "confirmed":
				if res.NodeToken == "" {
					return nil, errors.New("node: pairing confirmed but no node token delivered (re-pair required)")
				}
				return res, nil
			case "expired", "cancelled":
				return nil, fmt.Errorf("node: pairing session %s", res.Status)
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// RunOptions configures the node outbound long-connection client.
type RunOptions struct {
	ServerURL    string
	NodeID       int64
	NodeToken    string
	Identity     *pairingcrypto.Identity
	Fingerprint  string
	Version      string
	Capabilities Capabilities
	// Inventory returns the current inventory snapshot. It is called on connect
	// and periodically; nil means an empty inventory is sent.
	Inventory func() Inventory

	HeartbeatInterval time.Duration
	InventoryInterval time.Duration
	HandshakeTimeout  time.Duration
	BackoffMin        time.Duration
	BackoffMax        time.Duration

	OnConnected    func(HelloAckFrame)
	OnDisconnected func(error)
	// OnServerFrame receives server->node command frames (job_start/job_message/
	// job_cancel/job_clear/job_reconcile). Called in a new goroutine per frame.
	OnServerFrame func(typ string, payload json.RawMessage)
	// OnSender receives a connection-scoped signed frame sender when a
	// connection becomes ready; subsequent calls send job frames to the
	// control plane until the connection drops.
	OnSender func(send func(typ string, payload any) error)
}

// Client maintains the node's outbound WebSocket connection with exponential
// backoff reconnect.
type Client struct {
	opts RunOptions
}

// NewClient builds a node client from opts, applying defaults.
func NewClient(opts RunOptions) *Client {
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if opts.InventoryInterval <= 0 {
		opts.InventoryInterval = 60 * time.Second
	}
	if opts.HandshakeTimeout <= 0 {
		opts.HandshakeTimeout = 10 * time.Second
	}
	if opts.BackoffMin <= 0 {
		opts.BackoffMin = time.Second
	}
	if opts.BackoffMax <= 0 {
		opts.BackoffMax = 30 * time.Second
	}
	return &Client{opts: opts}
}

func (c *Client) wsURL() (string, error) {
	u, err := url.Parse(trimServerURL(c.opts.ServerURL))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("node: unsupported server scheme %q", u.Scheme)
	}
	u.Path = "/ws/nodes/" + strconv.FormatInt(c.opts.NodeID, 10)
	u.RawQuery = ""
	return u.String(), nil
}

// Run connects and keeps the node online until ctx is cancelled. Terminal auth
// or handshake failures are returned immediately; transient errors reconnect
// with exponential backoff.
func (c *Client) Run(ctx context.Context) error {
	backoff := c.opts.BackoffMin
	for {
		if ctx.Err() != nil {
			return nil
		}
		attempt := c.opts
		attempt.OnConnected = func(ack HelloAckFrame) {
			backoff = c.opts.BackoffMin
			if c.opts.OnConnected != nil {
				c.opts.OnConnected(ack)
			}
		}
		run := &Client{opts: attempt}
		err := run.runOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil && (errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrHandshakeRejected)) {
			return err
		}
		if c.opts.OnDisconnected != nil {
			c.opts.OnDisconnected(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > c.opts.BackoffMax {
			backoff = c.opts.BackoffMax
		}
	}
}

func (c *Client) runOnce(ctx context.Context) error {
	wsURL, err := c.wsURL()
	if err != nil {
		return err
	}
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+c.opts.NodeToken)
	hdr.Set("X-Niuniu-Node-Fingerprint", c.opts.Fingerprint)
	dialer := websocket.Dialer{HandshakeTimeout: c.opts.HandshakeTimeout}
	conn, resp, err := dialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
				return fmt.Errorf("%w: %w", ErrUnauthorized, err)
			}
		}
		return err
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	// --- Handshake: challenge -> hello -> hello_ack ---
	_ = conn.SetReadDeadline(time.Now().Add(c.opts.HandshakeTimeout))
	var challenge ChallengeFrame
	if err := readJSONFrame(conn, &challenge); err != nil {
		return fmt.Errorf("node: read challenge: %w", err)
	}
	if challenge.Type != FrameChallenge {
		return fmt.Errorf("%w: unexpected frame %q", ErrHandshakeRejected, challenge.Type)
	}
	nonce, err := base64.StdEncoding.DecodeString(challenge.Nonce)
	if err != nil || len(nonce) == 0 {
		return fmt.Errorf("%w: malformed challenge nonce", ErrHandshakeRejected)
	}
	nodeIDStr := strconv.FormatInt(c.opts.NodeID, 10)
	osName := c.opts.Capabilities.OS
	if osName == "" {
		osName = runtime.GOOS
	}
	arch := c.opts.Capabilities.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	ver := c.opts.Version
	if ver == "" {
		ver = c.opts.Capabilities.Version
	}
	helloPayload := HelloPayload{
		Version:      ver,
		OS:           osName,
		Arch:         arch,
		Capabilities: c.opts.Capabilities,
	}
	payloadBytes, err := json.Marshal(helloPayload)
	if err != nil {
		return err
	}
	ts := time.Now().Unix()
	sig := SignHandshake(c.opts.Identity, nodeIDStr, c.opts.Fingerprint, nonce, ts, payloadBytes)
	hello := HelloFrame{
		Type:        FrameHello,
		NodeID:      nodeIDStr,
		Fingerprint: c.opts.Fingerprint,
		Nonce:       challenge.Nonce,
		TS:          ts,
		Sig:         base64.StdEncoding.EncodeToString(sig),
		Payload:     payloadBytes,
	}
	if err := writeJSONFrame(conn, hello); err != nil {
		return fmt.Errorf("node: write hello: %w", err)
	}
	var ack HelloAckFrame
	if err := readJSONFrame(conn, &ack); err != nil {
		return classifyHandshakeReadError(err)
	}
	if ack.Type != FrameHelloAck {
		return fmt.Errorf("%w: unexpected handshake ack %q", ErrHandshakeRejected, ack.Type)
	}
	_ = conn.SetReadDeadline(time.Time{})
	if c.opts.OnConnected != nil {
		c.opts.OnConnected(ack)
	}

	interval := c.opts.HeartbeatInterval
	if ack.HeartbeatIntervalSec > 0 {
		serverInterval := time.Duration(ack.HeartbeatIntervalSec) * time.Second
		if interval <= 0 || interval > serverInterval {
			interval = serverInterval
		}
	}

	var writeMu sync.Mutex
	var seq int64
	sendSigned := func(typ string, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		seq++
		frameTS := time.Now().Unix()
		sig := SignFrame(c.opts.Identity, nodeIDStr, typ, seq, frameTS, payload)
		sf := SignedFrame{Type: typ, Seq: seq, TS: frameTS, Sig: sig}
		if len(payload) > 0 {
			sf.Payload = json.RawMessage(payload)
		}
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return writeJSONFrame(conn, sf)
	}
	sendAny := func(typ string, payload any) error {
		var data []byte
		if payload != nil {
			var err error
			data, err = json.Marshal(payload)
			if err != nil {
				return err
			}
		}
		return sendSigned(typ, data)
	}
	if c.opts.OnSender != nil {
		c.opts.OnSender(sendAny)
	}

	// Reader goroutine: drains acks, dispatches server command frames and
	// detects server disconnect.
	readErrCh := make(chan error, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			var frame struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := readJSONFrame(conn, &frame); err != nil {
				readErrCh <- classifyHandshakeReadError(err)
				return
			}
			switch frame.Type {
			case FrameHeartbeatAck, FrameInventoryAck:
				// ack only
			default:
				if c.opts.OnServerFrame != nil {
					// Synchronous dispatch preserves control-plane command order
					// (job_start before job_message, sequential job_message order).
					c.opts.OnServerFrame(frame.Type, frame.Payload)
				}
			}
		}
	}()
	sendInventory := func() error {
		inv := Inventory{GeneratedAt: time.Now().UTC(), Source: "empty", Bots: []InventoryBot{}, Tasks: []InventoryTask{}}
		if c.opts.Inventory != nil {
			inv = c.opts.Inventory()
			if inv.Bots == nil {
				inv.Bots = []InventoryBot{}
			}
			if inv.Tasks == nil {
				inv.Tasks = []InventoryTask{}
			}
		}
		payload, err := json.Marshal(inv)
		if err != nil {
			return err
		}
		return sendSigned(FrameInventory, payload)
	}
	if err := sendInventory(); err != nil {
		_ = conn.Close()
		<-readDone
		return err
	}

	heartbeatTicker := time.NewTicker(interval)
	defer heartbeatTicker.Stop()
	inventoryTicker := time.NewTicker(c.opts.InventoryInterval)
	defer inventoryTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close()
			<-readDone
			return nil
		case err := <-readErrCh:
			_ = conn.Close()
			<-readDone
			return err
		case <-heartbeatTicker.C:
			if err := sendSigned(FrameHeartbeat, nil); err != nil {
				_ = conn.Close()
				<-readDone
				return err
			}
		case <-inventoryTicker.C:
			if err := sendInventory(); err != nil {
				_ = conn.Close()
				<-readDone
				return err
			}
		}
	}
}

func writeJSONFrame(conn *websocket.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return conn.WriteMessage(websocket.TextMessage, data)
}

func readJSONFrame(conn *websocket.Conn, v any) error {
	_, data, err := conn.ReadMessage()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func classifyHandshakeReadError(err error) error {
	var ce *websocket.CloseError
	if errors.As(err, &ce) {
		switch ce.Code {
		case CloseUnauthorized, CloseNodeRemoved:
			return fmt.Errorf("%w: %s", ErrUnauthorized, ce.Text)
		case CloseHandshakeFailed, CloseProtocolError:
			return fmt.Errorf("%w: %s", ErrHandshakeRejected, ce.Text)
		}
	}
	return err
}
