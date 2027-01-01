package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func pairNodeViaService(t *testing.T, env *nodeTestEnv, uid int64, ident nodeTestIdentity) (*store.Node, string) {
	t.Helper()
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: uid}
	created, err := env.svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey:   ident.pub,
		Fingerprint: ident.fp,
		Name:        "ws-node",
		OS:          "linux",
		Arch:        "arm64",
		Version:     "1.0.0",
		ClientKey:   "test",
	})
	if err != nil {
		t.Fatalf("create pairing: %v", err)
	}
	if _, _, err := env.svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: created.Code, Owner: owner, UserID: uid, ClientKey: "test",
	}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, _, err := env.svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created.PairingID, Code: created.Code, Owner: owner, UserID: uid, ClientKey: "test",
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	poll, err := env.svc.PollPairingSession(ctx, created.PairingID, created.PairSecret)
	if err != nil || poll.NodeToken == "" {
		t.Fatalf("poll token: %+v err=%v", poll, err)
	}
	n, err := env.svc.GetNode(ctx, owner, created.NodeID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	return n, poll.NodeToken
}

func waitCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestNodeWebSocket_LifecycleHeartbeatInventoryReconnectRevoke(t *testing.T) {
	env := setupNodeTestEnv(t)
	env.handler.HeartbeatInterval = 30 * time.Millisecond
	env.handler.HeartbeatTimeout = 500 * time.Millisecond
	srv := httptest.NewServer(env.router)
	defer srv.Close()

	ident := newNodeTestIdentity(t)
	nodeRow, token := pairNodeViaService(t, env, 1, ident)
	owner := service.OwnerRef{Type: "user", ID: 1}
	ctx := context.Background()

	caps := node.Capabilities{
		OS: "testos", Arch: "testarch", Version: "1.2.3",
		CLIs: []node.CLIInfo{{Name: "claude", Available: true}},
	}
	inventoryFn := func() node.Inventory {
		return node.Inventory{
			Source:    "mock",
			BotCount:  2,
			TaskCount: 1,
			Bots: []node.InventoryBot{
				{ID: 1, Name: "alpha", Status: "active"},
				{ID: 2, Name: "beta", Status: "active"},
			},
			Tasks: []node.InventoryTask{{ID: 5, Title: "build feature", Status: "running", Kind: "agent"}},
		}
	}
	newClient := func(connected chan struct{}) *node.Client {
		return node.NewClient(node.RunOptions{
			ServerURL:         srv.URL,
			NodeID:            nodeRow.ID,
			NodeToken:         token,
			Identity:          ident.id,
			Fingerprint:       ident.fp,
			Version:           "1.2.3",
			Capabilities:      caps,
			Inventory:         inventoryFn,
			HeartbeatInterval: 30 * time.Millisecond,
			InventoryInterval: time.Hour,
			BackoffMin:        20 * time.Millisecond,
			BackoffMax:        100 * time.Millisecond,
			OnConnected: func(node.HelloAckFrame) {
				select {
				case connected <- struct{}{}:
				default:
				}
			},
		})
	}
	runClient := func(ctx context.Context) (chan struct{}, chan error, chan struct{}) {
		connected := make(chan struct{}, 1)
		errCh := make(chan error, 1)
		done := make(chan struct{})
		client := newClient(connected)
		go func() {
			defer close(done)
			errCh <- client.Run(ctx)
		}()
		return connected, errCh, done
	}

	// 1) Connect: online, capabilities, inventory.
	ctx1, cancel1 := context.WithCancel(ctx)
	connected1, errCh1, done1 := runClient(ctx1)
	select {
	case <-connected1:
	case <-time.After(3 * time.Second):
		t.Fatal("node did not connect")
	}
	waitCondition(t, 3*time.Second, "node online", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.Status == "online"
	})
	n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n.Version != "1.2.3" || n.Os != "testos" || n.Arch != "testarch" {
		t.Fatalf("hello metadata not stored: %+v", n)
	}
	if !strings.Contains(n.Capabilities, "testos") || !strings.Contains(n.Capabilities, "claude") {
		t.Fatalf("capabilities not stored: %s", n.Capabilities)
	}
	if !n.LastSeen.Valid {
		t.Fatal("last_seen not set on connect")
	}
	waitCondition(t, 3*time.Second, "inventory saved", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && strings.Contains(n.Inventory, "alpha") && strings.Contains(n.Inventory, `"bot_count":2`)
	})
	initialSeen := n.LastSeen.Time
	waitCondition(t, 2*time.Second, "heartbeat last_seen update", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.LastSeen.Valid && n.LastSeen.Time.After(initialSeen)
	})

	// 2) Disconnect -> offline, inventory retained.
	cancel1()
	select {
	case err := <-errCh1:
		if err != nil {
			t.Fatalf("client run error on cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client did not stop")
	}
	<-done1
	waitCondition(t, 3*time.Second, "node offline after disconnect", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.Status == "offline"
	})
	n, _ = env.svc.GetNode(ctx, owner, nodeRow.ID)
	if !strings.Contains(n.Inventory, "alpha") {
		t.Fatalf("inventory not retained while offline: %s", n.Inventory)
	}
	if env.svc.IsNodeConnected(nodeRow.ID) {
		t.Fatal("connection still registered after disconnect")
	}

	// 3) Reconnect -> online again.
	ctx2, cancel2 := context.WithCancel(ctx)
	connected2, errCh2, _ := runClient(ctx2)
	select {
	case <-connected2:
	case <-time.After(3 * time.Second):
		t.Fatal("node did not reconnect")
	}
	waitCondition(t, 3*time.Second, "node online after reconnect", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.Status == "online"
	})
	if !strings.Contains(n.Inventory, "alpha") {
		t.Fatal("inventory lost across reconnect")
	}
	// Keep this connection live and revoke while connected.
	_ = errCh2

	// 4) Revoke while connected: node removed, connection closed, client
	// terminates with ErrUnauthorized (no endless retry), token rejected.
	removed, err := env.svc.RemoveNode(ctx, owner, nodeRow.ID)
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if removed.Status != "removed" {
		t.Fatalf("status after remove = %q", removed.Status)
	}
	select {
	case err := <-errCh2:
		if !errors.Is(err, node.ErrUnauthorized) {
			t.Fatalf("expected terminal ErrUnauthorized after revoke, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client did not terminate after node removal")
	}
	cancel2()
	waitCondition(t, 2*time.Second, "connection unregistered after remove", func() bool {
		return !env.svc.IsNodeConnected(nodeRow.ID)
	})
	if _, err := env.svc.AuthenticateNodeToken(ctx, nodeRow.ID, token); !errors.Is(err, service.ErrNodeUnauthorized) {
		t.Fatalf("removed token err = %v, want ErrNodeUnauthorized", err)
	}
	// New connection with revoked token is rejected immediately.
	badClient := node.NewClient(node.RunOptions{
		ServerURL:   srv.URL,
		NodeID:      nodeRow.ID,
		NodeToken:   token,
		Identity:    ident.id,
		Fingerprint: ident.fp,
		Version:     "1.2.3",
		BackoffMin:  10 * time.Millisecond,
	})
	runCtx, cancelRun := context.WithTimeout(ctx, 2*time.Second)
	defer cancelRun()
	if err := badClient.Run(runCtx); !errors.Is(err, node.ErrUnauthorized) {
		t.Fatalf("revoked reconnect err = %v, want ErrUnauthorized", err)
	}
	n, _ = env.svc.GetNode(ctx, owner, nodeRow.ID)
	if n.Status != "removed" {
		t.Fatalf("status after rejected reconnect = %q, want removed", n.Status)
	}
}

func rawNodeWSURL(srv *httptest.Server, nodeID int64) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/nodes/" + strconv.FormatInt(nodeID, 10)
}

func rawNodeWSConnect(t *testing.T, wsURL string, nodeID int64, token string, ident nodeTestIdentity) *websocket.Conn {
	t.Helper()
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+token)
	hdr.Set("X-Niuniu-Node-Fingerprint", ident.fp)
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("raw dial failed (status=%d): %v", status, err)
	}
	var challenge node.ChallengeFrame
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	if err := json.Unmarshal(data, &challenge); err != nil || challenge.Type != node.FrameChallenge {
		t.Fatalf("bad challenge: %s err=%v", data, err)
	}
	nonce, err := base64.StdEncoding.DecodeString(challenge.Nonce)
	if err != nil {
		t.Fatalf("decode nonce: %v", err)
	}
	nodeIDStr := strconv.FormatInt(nodeID, 10)
	payload := []byte(`{"version":"raw","os":"test","arch":"test","capabilities":{}}`)
	ts := time.Now().Unix()
	sig := node.SignHandshake(ident.id, nodeIDStr, ident.fp, nonce, ts, payload)
	hello := node.HelloFrame{
		Type:        node.FrameHello,
		NodeID:      nodeIDStr,
		Fingerprint: ident.fp,
		Nonce:       challenge.Nonce,
		TS:          ts,
		Sig:         base64.StdEncoding.EncodeToString(sig),
		Payload:     payload,
	}
	helloData, _ := json.Marshal(hello)
	if err := conn.WriteMessage(websocket.TextMessage, helloData); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_, ackData, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read hello_ack: %v", err)
	}
	var ack node.HelloAckFrame
	if err := json.Unmarshal(ackData, &ack); err != nil || ack.Type != node.FrameHelloAck {
		t.Fatalf("bad hello_ack: %s err=%v", ackData, err)
	}
	return conn
}

func readCloseCode(t *testing.T, conn *websocket.Conn) int {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			var ce *websocket.CloseError
			if errors.As(err, &ce) {
				return ce.Code
			}
			t.Fatalf("expected close error, got %v (data=%s)", err, data)
		}
	}
}

func TestNodeWebSocket_RejectsBadAuthFingerprintReplayAndStale(t *testing.T) {
	env := setupNodeTestEnv(t)
	env.handler.HeartbeatTimeout = 300 * time.Millisecond
	srv := httptest.NewServer(env.router)
	defer srv.Close()

	ident := newNodeTestIdentity(t)
	nodeRow, token := pairNodeViaService(t, env, 1, ident)
	owner := service.OwnerRef{Type: "user", ID: 1}
	ctx := context.Background()
	wsURL := rawNodeWSURL(srv, nodeRow.ID)

	// Wrong bearer token -> HTTP 401 before upgrade.
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer wrong-token")
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token dial: err=%v resp=%v", err, resp)
	}

	// Wrong fingerprint header -> 401.
	hdr = http.Header{}
	hdr.Set("Authorization", "Bearer "+token)
	hdr.Set("X-Niuniu-Node-Fingerprint", "other-fingerprint")
	_, resp, err = websocket.DefaultDialer.Dial(wsURL, hdr)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong fingerprint header dial: err=%v resp=%v", err, resp)
	}

	// Handshake signed by a different identity is rejected with 4002.
	other := newNodeTestIdentity(t)
	hdr = http.Header{}
	hdr.Set("Authorization", "Bearer "+token)
	badConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial bad hello: %v", err)
	}
	var challenge node.ChallengeFrame
	_, data, _ := badConn.ReadMessage()
	_ = json.Unmarshal(data, &challenge)
	nonce, _ := base64.StdEncoding.DecodeString(challenge.Nonce)
	payload := []byte(`{"version":"raw","os":"test","arch":"test","capabilities":{}}`)
	ts := time.Now().Unix()
	sig := node.SignHandshake(other.id, strconv.FormatInt(nodeRow.ID, 10), ident.fp, nonce, ts, payload)
	hello := node.HelloFrame{
		Type: node.FrameHello, NodeID: strconv.FormatInt(nodeRow.ID, 10), Fingerprint: ident.fp,
		Nonce: challenge.Nonce, TS: ts, Sig: base64.StdEncoding.EncodeToString(sig), Payload: payload,
	}
	helloData, _ := json.Marshal(hello)
	_ = badConn.WriteMessage(websocket.TextMessage, helloData)
	if code := readCloseCode(t, badConn); code != node.CloseHandshakeFailed {
		t.Fatalf("bad signature close code = %d, want %d", code, node.CloseHandshakeFailed)
	}
	_ = badConn.Close()

	// Fingerprint mismatch in hello (signed by real key) rejected.
	badConn2, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial bad fp: %v", err)
	}
	_, data, _ = badConn2.ReadMessage()
	_ = json.Unmarshal(data, &challenge)
	nonce, _ = base64.StdEncoding.DecodeString(challenge.Nonce)
	otherFP := "feedface"
	sig = node.SignHandshake(ident.id, strconv.FormatInt(nodeRow.ID, 10), otherFP, nonce, ts, payload)
	hello = node.HelloFrame{
		Type: node.FrameHello, NodeID: strconv.FormatInt(nodeRow.ID, 10), Fingerprint: otherFP,
		Nonce: challenge.Nonce, TS: ts, Sig: base64.StdEncoding.EncodeToString(sig), Payload: payload,
	}
	helloData, _ = json.Marshal(hello)
	_ = badConn2.WriteMessage(websocket.TextMessage, helloData)
	if code := readCloseCode(t, badConn2); code != node.CloseHandshakeFailed {
		t.Fatalf("bad fingerprint close code = %d, want %d", code, node.CloseHandshakeFailed)
	}
	_ = badConn2.Close()
	n, _ := env.svc.GetNode(ctx, owner, nodeRow.ID)
	if n.Status == "online" {
		t.Fatal("rejected handshake marked node online")
	}

	// Replay of the same signed frame (seq not increasing) closes with 4003.
	conn := rawNodeWSConnect(t, wsURL, nodeRow.ID, token, ident)
	defer conn.Close()
	nodeIDStr := strconv.FormatInt(nodeRow.ID, 10)
	ts = time.Now().Unix()
	sigStr := node.SignFrame(ident.id, nodeIDStr, node.FrameHeartbeat, 1, ts, nil)
	frame := node.SignedFrame{Type: node.FrameHeartbeat, Seq: 1, TS: ts, Sig: sigStr}
	frameData, _ := json.Marshal(frame)
	if err := conn.WriteMessage(websocket.TextMessage, frameData); err != nil {
		t.Fatalf("write heartbeat: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, ackData, err := conn.ReadMessage(); err != nil {
		t.Fatalf("read heartbeat ack: %v", err)
	} else {
		var ack node.ServerAckFrame
		if json.Unmarshal(ackData, &ack) != nil || ack.Type != node.FrameHeartbeatAck {
			t.Fatalf("bad heartbeat ack: %s", ackData)
		}
	}
	// Replay same frame.
	if err := conn.WriteMessage(websocket.TextMessage, frameData); err != nil {
		t.Fatalf("write replay: %v", err)
	}
	if code := readCloseCode(t, conn); code != node.CloseProtocolError {
		t.Fatalf("replay close code = %d, want %d", code, node.CloseProtocolError)
	}
	waitCondition(t, 2*time.Second, "node offline after replay disconnect", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.Status == "offline"
	})

	// Tampered signature -> 4003 and offline.
	conn2 := rawNodeWSConnect(t, wsURL, nodeRow.ID, token, ident)
	defer conn2.Close()
	ts = time.Now().Unix()
	badFrame := node.SignedFrame{
		Type:    node.FrameInventory,
		Seq:     1,
		TS:      ts,
		Payload: json.RawMessage(`{"source":"evil"}`),
		Sig:     node.SignFrame(ident.id, nodeIDStr, node.FrameHeartbeat, 1, ts, nil),
	}
	badData, _ := json.Marshal(badFrame)
	_ = conn2.WriteMessage(websocket.TextMessage, badData)
	if code := readCloseCode(t, conn2); code != node.CloseProtocolError {
		t.Fatalf("tampered frame close code = %d, want %d", code, node.CloseProtocolError)
	}
	waitCondition(t, 2*time.Second, "node offline after tampered frame", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.Status == "offline"
	})

	// Stale timestamp (> MessageMaxSkewSeconds) -> 4003.
	conn3 := rawNodeWSConnect(t, wsURL, nodeRow.ID, token, ident)
	defer conn3.Close()
	oldTS := time.Now().Unix() - node.MessageMaxSkewSeconds - 10
	staleFrame := node.SignedFrame{
		Type: node.FrameHeartbeat, Seq: 1, TS: oldTS,
		Sig: node.SignFrame(ident.id, nodeIDStr, node.FrameHeartbeat, 1, oldTS, nil),
	}
	staleData, _ := json.Marshal(staleFrame)
	_ = conn3.WriteMessage(websocket.TextMessage, staleData)
	if code := readCloseCode(t, conn3); code != node.CloseProtocolError {
		t.Fatalf("stale frame close code = %d, want %d", code, node.CloseProtocolError)
	}

	// Heartbeat timeout -> offline.
	conn4 := rawNodeWSConnect(t, wsURL, nodeRow.ID, token, ident)
	defer conn4.Close()
	waitCondition(t, 2*time.Second, "node online before heartbeat timeout", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.Status == "online"
	})
	waitCondition(t, 3*time.Second, "node offline after heartbeat timeout", func() bool {
		n, err := env.svc.GetNode(ctx, owner, nodeRow.ID)
		return err == nil && n.Status == "offline"
	})
}
