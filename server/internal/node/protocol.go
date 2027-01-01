package node

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"

	"github.com/niuniu-dev/niuniu/go-shared/pairingcrypto"
)

const (
	ProtocolVersion = "node-v1"

	FrameChallenge    = "challenge"
	FrameHello        = "hello"
	FrameHelloAck     = "hello_ack"
	FrameHeartbeat    = "heartbeat"
	FrameHeartbeatAck = "heartbeat_ack"
	FrameInventory    = "inventory"
	FrameInventoryAck = "inventory_ack"

	DefaultHeartbeatInterval = 20 * time.Second
	DefaultHeartbeatTimeout  = 60 * time.Second

	HandshakeMaxSkewSeconds = 120
	MessageMaxSkewSeconds   = 300
	MaxInventoryBytes       = 512 * 1024
)

// ChallengeFrame is sent by the control plane immediately after the WebSocket
// upgrade. The node signs nonce+ts with its long-term Ed25519 identity.
type ChallengeFrame struct {
	Type  string `json:"type"`
	Nonce string `json:"nonce"`
	TS    int64  `json:"ts"`
}

// HelloPayload carries the node metadata reported during the handshake.
type HelloPayload struct {
	Version      string       `json:"version"`
	OS           string       `json:"os"`
	Arch         string       `json:"arch"`
	Capabilities Capabilities `json:"capabilities"`
}

// HelloFrame is the node's response to ChallengeFrame. Payload is signed as
// raw JSON bytes together with node id, fingerprint, nonce and ts.
type HelloFrame struct {
	Type        string          `json:"type"`
	NodeID      string          `json:"node_id"`
	Fingerprint string          `json:"fingerprint"`
	Nonce       string          `json:"nonce"`
	TS          int64           `json:"ts"`
	Sig         string          `json:"sig"`
	Payload     json.RawMessage `json:"payload"`
}

// HelloAckFrame is the control plane's confirmation of a successful handshake.
type HelloAckFrame struct {
	Type                 string `json:"type"`
	NodeID               int64  `json:"node_id"`
	HeartbeatIntervalSec int    `json:"heartbeat_interval_sec"`
	HeartbeatTimeoutSec  int    `json:"heartbeat_timeout_sec"`
	ServerTime           int64  `json:"server_time"`
}

// SignedFrame is a post-handshake node->server frame. Sig covers
// nodeID+type+seq+ts+sha256(payload); seq must be strictly increasing on a
// connection to prevent replay.
type SignedFrame struct {
	Type    string          `json:"type"`
	Seq     int64           `json:"seq"`
	TS      int64           `json:"ts"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Sig     string          `json:"sig"`
}

// ServerAckFrame is a server->node acknowledgement (heartbeat_ack / inventory_ack).
type ServerAckFrame struct {
	Type  string `json:"type"`
	Seq   int64  `json:"seq,omitempty"`
	TS    int64  `json:"ts,omitempty"`
	Error string `json:"error,omitempty"`
}

// CLIInfo describes a probed command-line tool.
type CLIInfo struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	// LoggedIn is the best-effort subscription/login status (nil = unknown).
	LoggedIn *bool  `json:"logged_in,omitempty"`
	Path     string `json:"path,omitempty"`
	Version  string `json:"version,omitempty"`
}

// GPUInfo describes a best-effort probed GPU.
type GPUInfo struct {
	Vendor   string `json:"vendor"`
	Name     string `json:"name"`
	MemoryMB int    `json:"memory_mb,omitempty"`
}

// Capabilities is the node capability snapshot reported on connect.
type Capabilities struct {
	OS         string    `json:"os"`
	Arch       string    `json:"arch"`
	Version    string    `json:"version"`
	CLIs       []CLIInfo `json:"clis"`
	Toolchains []string  `json:"toolchains"`
	GPUs       []GPUInfo `json:"gpus"`
	// Labels are optional scheduling labels (e.g. NIUNIU_NODE_LABELS).
	Labels []string `json:"labels,omitempty"`
	// ReachableRepos lists repository remotes/paths this node can fetch. Empty
	// means the selector assumes any repo with a remote URL is reachable.
	ReachableRepos []string  `json:"reachable_repos,omitempty"`
	ProbedAt       time.Time `json:"probed_at"`
}

// InventoryBot is a brief summary of a Bot present on the node.
type InventoryBot struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// InventoryTask is a brief summary of a task/agent session present on the node.
type InventoryTask struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Kind   string `json:"kind,omitempty"`
	BotID  int64  `json:"bot_id,omitempty"`
}

// Inventory is the latest summary of existing Bots/tasks on a node. It is
// intentionally small and contains no credentials or message content.
type Inventory struct {
	GeneratedAt time.Time       `json:"generated_at"`
	Source      string          `json:"source"` // local_db | empty | mock
	BotCount    int             `json:"bot_count"`
	TaskCount   int             `json:"task_count"`
	Bots        []InventoryBot  `json:"bots"`
	Tasks       []InventoryTask `json:"tasks"`
}

func handshakeInput(nodeID, fingerprint string, nonce []byte, ts int64, payload []byte) []byte {
	sum := sha256.Sum256(payload)
	out := make([]byte, 0, 96+len(nodeID)+len(fingerprint)+len(nonce))
	out = append(out, "niuniu-node-v1"...)
	out = append(out, 0x1f)
	out = append(out, nodeID...)
	out = append(out, 0x1f)
	out = append(out, fingerprint...)
	out = append(out, 0x1f)
	out = append(out, nonce...)
	out = append(out, 0x1f)
	out = append(out, strconv.FormatInt(ts, 10)...)
	out = append(out, 0x1f)
	out = append(out, hex.EncodeToString(sum[:])...)
	return out
}

// SignHandshake signs the node's hello frame.
func SignHandshake(id *pairingcrypto.Identity, nodeID, fingerprint string, nonce []byte, ts int64, payload []byte) []byte {
	return id.Sign(handshakeInput(nodeID, fingerprint, nonce, ts, payload))
}

// VerifyHandshake verifies a hello signature against the node's stored pubkey.
func VerifyHandshake(edPub []byte, nodeID, fingerprint string, nonce []byte, ts int64, payload, sig []byte) bool {
	return pairingcrypto.VerifyEd(edPub, handshakeInput(nodeID, fingerprint, nonce, ts, payload), sig)
}

func frameInput(nodeID, typ string, seq, ts int64, payload []byte) []byte {
	sum := sha256.Sum256(payload)
	out := make([]byte, 0, 80+len(nodeID)+len(typ))
	out = append(out, "niuniu-node-msg-v1"...)
	out = append(out, 0x1f)
	out = append(out, nodeID...)
	out = append(out, 0x1f)
	out = append(out, typ...)
	out = append(out, 0x1f)
	out = append(out, strconv.FormatInt(seq, 10)...)
	out = append(out, 0x1f)
	out = append(out, strconv.FormatInt(ts, 10)...)
	out = append(out, 0x1f)
	out = append(out, hex.EncodeToString(sum[:])...)
	return out
}

// SignFrame returns the base64 signature for a post-handshake frame.
func SignFrame(id *pairingcrypto.Identity, nodeID, typ string, seq, ts int64, payload []byte) string {
	return base64.StdEncoding.EncodeToString(id.Sign(frameInput(nodeID, typ, seq, ts, payload)))
}

// VerifyFrame verifies a post-handshake frame signature.
func VerifyFrame(edPub []byte, nodeID, typ string, seq, ts int64, payload []byte, sigB64 string) bool {
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return false
	}
	return pairingcrypto.VerifyEd(edPub, frameInput(nodeID, typ, seq, ts, payload), sig)
}
