package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
)

func TestNodeWebSocket_JobFramesRoundTrip(t *testing.T) {
	env := setupNodeTestEnv(t)
	env.handler.HeartbeatInterval = 30 * time.Millisecond
	env.handler.HeartbeatTimeout = 800 * time.Millisecond
	srv := httptest.NewServer(env.router)
	defer srv.Close()

	ident := newNodeTestIdentity(t)
	nodeRow, token := pairNodeViaService(t, env, 1, ident)

	frameCh := make(chan node.ServerCommandFrame, 4)
	senderCh := make(chan func(string, any) error, 1)
	connected := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := node.NewClient(node.RunOptions{
		ServerURL:         srv.URL,
		NodeID:            nodeRow.ID,
		NodeToken:         token,
		Identity:          ident.id,
		Fingerprint:       ident.fp,
		Version:           "1.2.3",
		Capabilities:      node.Capabilities{OS: "testos", Arch: "testarch", Version: "1.2.3"},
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
		OnSender: func(send func(string, any) error) {
			select {
			case senderCh <- send:
			default:
			}
		},
		OnServerFrame: func(typ string, payload json.RawMessage) {
			var p json.RawMessage = payload
			frameCh <- node.ServerCommandFrame{Type: typ, Payload: p}
		},
	})
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()
	select {
	case <-connected:
	case <-time.After(3 * time.Second):
		t.Fatal("node did not connect")
	}
	waitCondition(t, 2*time.Second, "node connection registered", func() bool {
		return env.svc.IsNodeConnected(nodeRow.ID)
	})

	// server -> node command frame arrives via OnServerFrame.
	payload, err := json.Marshal(node.JobStartPayload{JobID: "job-1", SessionID: 42, Kind: "agent", Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.svc.SendCommand(context.Background(), nodeRow.ID, node.FrameJobStart, json.RawMessage(payload)); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	select {
	case fr := <-frameCh:
		if fr.Type != node.FrameJobStart {
			t.Fatalf("frame type = %q, want %q", fr.Type, node.FrameJobStart)
		}
		raw, _ := json.Marshal(fr.Payload)
		var got node.JobStartPayload
		if err := json.Unmarshal(raw, &got); err != nil || got.SessionID != 42 || got.JobID != "job-1" {
			t.Fatalf("job_start payload = %s err=%v", string(raw), err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for job_start on node")
	}

	// node -> server signed job frame reaches the registered frame handler.
	received := make(chan struct {
		nodeID int64
		typ    string
		data   json.RawMessage
	}, 2)
	env.svc.SetFrameHandler(func(nodeID int64, typ string, payload json.RawMessage) {
		received <- struct {
			nodeID int64
			typ    string
			data   json.RawMessage
		}{nodeID, typ, payload}
	})
	var send func(string, any) error
	select {
	case send = <-senderCh:
	case <-time.After(3 * time.Second):
		t.Fatal("no node sender registered")
	}
	ackPayload := node.JobAckPayload{JobID: "job-1", SessionID: 42, Action: "start", OK: true}
	if err := send(node.FrameJobAck, ackPayload); err != nil {
		t.Fatalf("send job ack: %v", err)
	}
	select {
	case got := <-received:
		if got.nodeID != nodeRow.ID || got.typ != node.FrameJobAck {
			t.Fatalf("frame handler got node=%d typ=%q", got.nodeID, got.typ)
		}
		var ack node.JobAckPayload
		if err := json.Unmarshal(got.data, &ack); err != nil || !ack.OK || ack.JobID != "job-1" {
			t.Fatalf("ack payload = %s err=%v", string(got.data), err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for job ack at server")
	}

	// Removing the node closes the connection and marks it removed; new sends
	// are rejected as offline.
	owner := service.OwnerRef{Type: "user", ID: 1}
	if _, err := env.svc.RemoveNode(context.Background(), owner, nodeRow.ID); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	if err := env.svc.SendCommand(context.Background(), nodeRow.ID, node.FrameJobCancel, node.JobCancelPayload{}); err == nil {
		t.Fatal("expected SendCommand to removed node to fail")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("node client did not stop after removal")
	}
}
