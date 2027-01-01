package node

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestClient_ReconnectBackoffAndSignedFrames(t *testing.T) {
	id, err := newTestIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var connCount atomic.Int32
	var heartbeats atomic.Int32
	var badSig atomic.Int32
	connected := make(chan int, 8)
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/nodes/1" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		n := int(connCount.Add(1))
		nonce := make([]byte, 32)
		_, _ = rand.Read(nonce)
		chal := ChallengeFrame{Type: FrameChallenge, Nonce: base64.StdEncoding.EncodeToString(nonce), TS: time.Now().Unix()}
		_ = conn.WriteJSON(chal)
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, helloData, err := conn.ReadMessage()
		if err != nil {
			_ = conn.Close()
			return
		}
		var hello HelloFrame
		if err := json.Unmarshal(helloData, &hello); err != nil {
			_ = conn.Close()
			return
		}
		sig, _ := base64.StdEncoding.DecodeString(hello.Sig)
		if hello.Type != FrameHello || hello.NodeID != "1" || hello.Fingerprint != id.Fingerprint ||
			!VerifyHandshake(id.Identity.EdPub, "1", id.Fingerprint, nonce, hello.TS, hello.Payload, sig) {
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(CloseHandshakeFailed, "bad hello"), time.Now().Add(time.Second))
			_ = conn.Close()
			return
		}
		_ = conn.SetReadDeadline(time.Time{})
		_ = conn.WriteJSON(HelloAckFrame{Type: FrameHelloAck, NodeID: 1, HeartbeatIntervalSec: 1, HeartbeatTimeoutSec: 5, ServerTime: time.Now().Unix()})
		connected <- n
		if n == 1 {
			// Abrupt transport drop: the client must reconnect with backoff.
			_ = conn.Close()
			return
		}
		defer conn.Close()
		var lastSeq int64
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var sf SignedFrame
			if err := json.Unmarshal(data, &sf); err != nil {
				return
			}
			if sf.Seq <= lastSeq || !VerifyFrame(id.Identity.EdPub, "1", sf.Type, sf.Seq, sf.TS, sf.Payload, sf.Sig) {
				badSig.Add(1)
				return
			}
			lastSeq = sf.Seq
			switch sf.Type {
			case FrameHeartbeat:
				heartbeats.Add(1)
				_ = conn.WriteJSON(ServerAckFrame{Type: FrameHeartbeatAck, Seq: sf.Seq})
			case FrameInventory:
				_ = conn.WriteJSON(ServerAckFrame{Type: FrameInventoryAck, Seq: sf.Seq})
			}
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var disconnects atomic.Int32
	client := NewClient(RunOptions{
		ServerURL:    srv.URL,
		NodeID:       1,
		NodeToken:    "test-token",
		Identity:     id.Identity,
		Fingerprint:  id.Fingerprint,
		Version:      "test",
		Capabilities: ProbeCapabilities("test"),
		Inventory: func() Inventory {
			return Inventory{Source: "mock", BotCount: 1, Bots: []InventoryBot{{ID: 1, Name: "b"}}}
		},
		HeartbeatInterval: 25 * time.Millisecond,
		InventoryInterval: time.Hour,
		BackoffMin:        20 * time.Millisecond,
		BackoffMax:        100 * time.Millisecond,
		OnDisconnected:    func(error) { disconnects.Add(1) },
	})
	errCh := make(chan error, 1)
	go func() { errCh <- client.Run(ctx) }()

	// Wait for first (dropped) and second (healthy) connections.
	deadline := time.After(3 * time.Second)
	got := 0
	for got < 2 {
		select {
		case <-connected:
			got++
		case <-deadline:
			t.Fatalf("client did not reconnect (connections=%d, disconnects=%d)", connCount.Load(), disconnects.Load())
		}
	}
	// Wait for at least one heartbeat on the second connection.
	hbDeadline := time.Now().Add(2 * time.Second)
	for heartbeats.Load() == 0 && time.Now().Before(hbDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if heartbeats.Load() == 0 {
		t.Fatal("no signed heartbeat frames received after reconnect")
	}
	if badSig.Load() != 0 {
		t.Fatal("server observed an invalid frame signature")
	}
	if disconnects.Load() == 0 {
		t.Fatal("OnDisconnected was not called after transport drop")
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run returned error after cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client did not stop after context cancel")
	}
}

func TestClient_UnauthorizedIsTerminal(t *testing.T) {
	id, err := newTestIdentity()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"node unauthorized"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()

	client := NewClient(RunOptions{
		ServerURL:   srv.URL,
		NodeID:      1,
		NodeToken:   "revoked",
		Identity:    id.Identity,
		Fingerprint: id.Fingerprint,
		Version:     "test",
		BackoffMin:  10 * time.Millisecond,
		BackoffMax:  20 * time.Millisecond,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err = client.Run(ctx)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("unauthorized should not retry with backoff")
	}
}

func TestStartPairingAndPollHTTP(t *testing.T) {
	id, err := newTestIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var gotAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/node-pairing/sessions":
			var req PairingCreateRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if req.Fingerprint != id.Fingerprint || req.PublicKey == "" {
				http.Error(w, "bad identity", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(PairingCreateResponse{
				PairingID: "pid", Code: "123456", PairSecret: "secret", TTLSeconds: 600, ExpiresAt: time.Now().Add(10 * time.Minute),
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/node-pairing/sessions/"):
			gotAuth.Store(r.Header.Get("X-Pair-Secret"))
			_ = json.NewEncoder(w).Encode(PairingPollResponse{ID: "pid", Status: "pending", NodeID: 5, ExpiresAt: time.Now().Add(time.Minute)})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	created, err := StartPairing(ctx, srv.Client(), srv.URL, id, "test-node", Capabilities{Version: "test"})
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	if created.PairingID != "pid" || created.Code != "123456" || created.PairSecret == "" {
		t.Fatalf("unexpected create response: %+v", created)
	}
	polled, err := PollPairing(ctx, srv.Client(), srv.URL, created.PairingID, created.PairSecret)
	if err != nil {
		t.Fatalf("PollPairing: %v", err)
	}
	if polled.Status != "pending" || gotAuth.Load() != "secret" {
		t.Fatalf("unexpected poll: %+v secret=%v", polled, gotAuth.Load())
	}
}
