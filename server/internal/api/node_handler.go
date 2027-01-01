package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// NodeHandler exposes the node management / pairing API and the outbound node
// WebSocket channel.
//
// Control plane (owner-authenticated):
//
//	GET    /api/nodes
//	GET    /api/nodes/:id
//	DELETE /api/nodes/:id                  (revoke + remove)
//	POST   /api/nodes/pairing/claim
//	POST   /api/nodes/pairing/confirm
//	POST   /api/nodes/pairing/start        (alias of public pairing start)
//
// Node-facing (token / pairing-secret authenticated, no user JWT):
//
//	POST   /api/node-pairing/sessions
//	GET    /api/node-pairing/sessions/:id
//	GET    /ws/nodes/:id
type NodeHandler struct {
	svc   *service.NodeService
	authz *service.Authz
	DB    *sql.DB
	Bots  *service.BotService

	// HeartbeatInterval/HeartbeatTimeout configure the node channel timing.
	// Zero values fall back to node.DefaultHeartbeatInterval/Timeout.
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
}

func NewNodeHandler(svc *service.NodeService, authz *service.Authz) *NodeHandler {
	return &NodeHandler{svc: svc, authz: authz}
}

const nodeHandshakeTimeout = 10 * time.Second

func (h *NodeHandler) heartbeatInterval() time.Duration {
	if h.HeartbeatInterval > 0 {
		return h.HeartbeatInterval
	}
	return node.DefaultHeartbeatInterval
}

func (h *NodeHandler) heartbeatTimeout() time.Duration {
	if h.HeartbeatTimeout > 0 {
		return h.HeartbeatTimeout
	}
	return node.DefaultHeartbeatTimeout
}

// NodeResponse is the owner-facing node DTO. It never includes token hashes.
type NodeResponse struct {
	ID           int64           `json:"id"`
	OwnerType    string          `json:"owner_type"`
	OwnerID      int64           `json:"owner_id"`
	Name         string          `json:"name"`
	Kind         string          `json:"kind"`
	Status       string          `json:"status"`
	Fingerprint  string          `json:"fingerprint"`
	PublicKey    string          `json:"public_key"`
	Version      string          `json:"version"`
	OS           string          `json:"os"`
	Arch         string          `json:"arch"`
	Capabilities json.RawMessage `json:"capabilities"`
	Inventory    json.RawMessage `json:"inventory"`
	PairedAt     *time.Time      `json:"paired_at"`
	LastSeen     *time.Time      `json:"last_seen"`
	RevokedAt    *time.Time      `json:"revoked_at"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	Online       bool            `json:"online"`
}

func nodeNullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func rawJSONOrObject(s string) json.RawMessage {
	s = strings.TrimSpace(s)
	if s == "" || !json.Valid([]byte(s)) {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(s)
}

func toNodeResponse(n *store.Node) NodeResponse {
	return NodeResponse{
		ID:           n.ID,
		OwnerType:    n.OwnerType,
		OwnerID:      n.OwnerID,
		Name:         n.Name,
		Kind:         n.Kind,
		Status:       n.Status,
		Fingerprint:  n.Fingerprint,
		PublicKey:    n.PublicKey,
		Version:      n.Version,
		OS:           n.Os,
		Arch:         n.Arch,
		Capabilities: rawJSONOrObject(n.Capabilities),
		Inventory:    rawJSONOrObject(n.Inventory),
		PairedAt:     nodeNullTimePtr(n.PairedAt),
		LastSeen:     nodeNullTimePtr(n.LastSeen),
		RevokedAt:    nodeNullTimePtr(n.RevokedAt),
		CreatedAt:    n.CreatedAt,
		UpdatedAt:    n.UpdatedAt,
		Online:       n.Status == "online",
	}
}

func writeNodeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrNodeNotFound):
		RespondError(c, http.StatusNotFound, "NODE_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrNodeForbidden):
		RespondError(c, http.StatusForbidden, "NODE_FORBIDDEN", err.Error())
	case errors.Is(err, service.ErrNodeUnauthorized):
		RespondError(c, http.StatusUnauthorized, "NODE_UNAUTHORIZED", err.Error())
	case errors.Is(err, service.ErrNodeRemoved):
		RespondError(c, http.StatusGone, "NODE_REMOVED", err.Error())
	case errors.Is(err, service.ErrNodeFingerprintConflict):
		RespondError(c, http.StatusConflict, "NODE_FINGERPRINT_CONFLICT", err.Error())
	case errors.Is(err, service.ErrInvalidNodeIdentity):
		RespondError(c, http.StatusBadRequest, "INVALID_NODE_IDENTITY", err.Error())
	case errors.Is(err, service.ErrInvalidInventory):
		RespondError(c, http.StatusBadRequest, "INVALID_INVENTORY", err.Error())
	case errors.Is(err, service.ErrPairingNotFound):
		RespondError(c, http.StatusNotFound, "PAIRING_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrPairingInvalidCode):
		RespondError(c, http.StatusBadRequest, "PAIRING_INVALID_CODE", err.Error())
	case errors.Is(err, service.ErrPairingSecretInvalid):
		RespondError(c, http.StatusForbidden, "PAIRING_SECRET_INVALID", err.Error())
	case errors.Is(err, service.ErrPairingExpired):
		RespondError(c, http.StatusGone, "PAIRING_EXPIRED", err.Error())
	case errors.Is(err, service.ErrPairingAlreadyUsed):
		RespondError(c, http.StatusConflict, "PAIRING_ALREADY_USED", err.Error())
	case errors.Is(err, service.ErrPairingNotClaimed):
		RespondError(c, http.StatusConflict, "PAIRING_NOT_CLAIMED", err.Error())
	case errors.Is(err, service.ErrPairingClaimedByOther), errors.Is(err, service.ErrPairingForbidden):
		RespondError(c, http.StatusForbidden, "PAIRING_FORBIDDEN", err.Error())
	case errors.Is(err, service.ErrPairingTooManyAttempts):
		RespondError(c, http.StatusTooManyRequests, "PAIRING_TOO_MANY_ATTEMPTS", err.Error())
	case errors.Is(err, service.ErrPairingRateLimited):
		RespondError(c, http.StatusTooManyRequests, "RATE_LIMITED", err.Error())
	case errors.Is(err, service.ErrPairingCancelled):
		RespondError(c, http.StatusGone, "PAIRING_CANCELLED", err.Error())
	default:
		InternalError(c, err)
	}
}

func (h *NodeHandler) resolveOwner(c *gin.Context, forWrite bool) (service.OwnerRef, bool) {
	uid := c.GetInt64("auth_user_id")
	owner := service.OwnerRef{Type: "user", ID: uid}
	if raw := strings.TrimSpace(c.Query("owner")); raw != "" {
		f, err := ParseOwnerFilter(c, h.DB)
		if err != nil {
			BadRequest(c, err.Error())
			return service.OwnerRef{}, false
		}
		owner = service.OwnerRef{Type: f.Type, ID: f.ID}
	}
	if uid > 0 && h.authz != nil {
		var err error
		if forWrite {
			// Node management (pairing claim/confirm, removal) is limited to the
			// personal owner or an org owner/admin (coarse first-version RBAC).
			if owner.Type == "org" {
				err = h.authz.CanManageOrg(c.Request.Context(), uid, owner.ID)
			} else {
				err = h.authz.EnsureOwnerWritable(c.Request.Context(), uid, owner)
			}
		} else {
			err = h.authz.CanAccessOwner(c.Request.Context(), uid, owner)
		}
		if err != nil {
			writeAuthzError(c, err)
			return service.OwnerRef{}, false
		}
	}
	return owner, true
}

// nodeResponseFor returns the node DTO with its inventory filtered to records
// the caller is allowed to see. The node-reported inventory is only a summary;
// every retained item must match a control-plane Bot/session owned by the same
// owner and assigned to this node, and the caller must be authorized for it.
func (h *NodeHandler) nodeResponseFor(c *gin.Context, owner service.OwnerRef, n *store.Node) NodeResponse {
	resp := toNodeResponse(n)
	if h.DB == nil || n == nil {
		return resp
	}
	ctx := c.Request.Context()
	uid := c.GetInt64("auth_user_id")
	resp.Inventory = h.filteredInventory(ctx, uid, owner, n)
	return resp
}

func (h *NodeHandler) filteredInventory(ctx context.Context, uid int64, owner service.OwnerRef, n *store.Node) json.RawMessage {
	raw := strings.TrimSpace(n.Inventory)
	if raw == "" || !json.Valid([]byte(raw)) {
		return json.RawMessage(`{}`)
	}
	var inv node.Inventory
	if err := json.Unmarshal([]byte(raw), &inv); err != nil {
		return json.RawMessage(`{}`)
	}
	q := store.Wrap(h.DB).Queries()
	bots := make([]node.InventoryBot, 0, len(inv.Bots))
	for _, b := range inv.Bots {
		bot, err := q.GetBot(ctx, b.ID)
		if err != nil || bot.OwnerType != owner.Type || bot.OwnerID != owner.ID {
			continue
		}
		if uid > 0 && h.authz != nil {
			if aerr := h.authz.CanAccessOwner(ctx, uid, service.OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}); aerr != nil {
				continue
			}
		}
		bots = append(bots, node.InventoryBot{ID: bot.ID, Name: bot.Name, Status: bot.Status})
	}
	tasks := make([]node.InventoryTask, 0, len(inv.Tasks))
	for _, t := range inv.Tasks {
		sess, err := q.GetSession(ctx, t.ID)
		if err != nil || sess.OwnerType != owner.Type || sess.OwnerID != owner.ID {
			continue
		}
		if uid > 0 && h.authz != nil {
			if _, aerr := h.authz.CanAccessWorkspace(ctx, uid, sess.ID); aerr != nil {
				continue
			}
		}
		nid, nerr := q.GetSessionNodeID(ctx, sess.ID)
		if nerr != nil || nid != n.ID {
			continue
		}
		botID := int64(0)
		if sess.BotID.Valid {
			botID = sess.BotID.Int64
		}
		tasks = append(tasks, node.InventoryTask{
			ID: sess.ID, Title: sess.Title, Status: sess.Status, Kind: sess.Kind, BotID: botID,
		})
	}
	inv.Bots = bots
	inv.Tasks = tasks
	inv.BotCount = len(bots)
	inv.TaskCount = len(tasks)
	out, err := json.Marshal(inv)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

func parseNodeID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		BadRequest(c, "invalid node id")
		return 0, false
	}
	return id, true
}

// List — GET /api/nodes
func (h *NodeHandler) List(c *gin.Context) {
	owner, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	includeRemoved := false
	if raw := strings.ToLower(strings.TrimSpace(c.Query("include_removed"))); raw == "1" || raw == "true" {
		includeRemoved = true
	}
	nodes, err := h.svc.ListNodes(c.Request.Context(), owner, includeRemoved)
	if err != nil {
		writeNodeError(c, err)
		return
	}
	resp := make([]NodeResponse, 0, len(nodes))
	for i := range nodes {
		resp = append(resp, h.nodeResponseFor(c, owner, &nodes[i]))
	}
	c.JSON(http.StatusOK, resp)
}

// Get — GET /api/nodes/:id
func (h *NodeHandler) Get(c *gin.Context) {
	owner, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	id, ok := parseNodeID(c)
	if !ok {
		return
	}
	n, err := h.svc.GetNode(c.Request.Context(), owner, id)
	if err != nil {
		writeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.nodeResponseFor(c, owner, n))
}

// Remove — DELETE /api/nodes/:id (revoke token, mark removed, close channel)
func (h *NodeHandler) Remove(c *gin.Context) {
	owner, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseNodeID(c)
	if !ok {
		return
	}
	n, err := h.svc.RemoveNode(c.Request.Context(), owner, id)
	if err != nil {
		writeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.nodeResponseFor(c, owner, n))
}

type createNodePairingRequest struct {
	PublicKey    string          `json:"public_key"`
	Fingerprint  string          `json:"fingerprint"`
	Name         string          `json:"name"`
	OS           string          `json:"os"`
	Arch         string          `json:"arch"`
	Version      string          `json:"version"`
	Capabilities json.RawMessage `json:"capabilities"`
}

type createNodePairingResponse struct {
	PairingID  string    `json:"pairing_id"`
	Code       string    `json:"code"`
	ExpiresAt  time.Time `json:"expires_at"`
	TTLSeconds int       `json:"ttl_seconds"`
	PairSecret string    `json:"pair_secret"`
	PairingURL string    `json:"pairing_url"`
	NodeID     int64     `json:"node_id"`
}

// StartPairing — POST /api/node-pairing/sessions and /api/nodes/pairing/start.
// The node creates a one-time 6-digit pairing code after presenting its public
// identity; the control plane later claims/confirms the code.
func (h *NodeHandler) StartPairing(c *gin.Context) {
	var req createNodePairingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	created, err := h.svc.CreatePairingSession(c.Request.Context(), service.CreatePairingSessionInput{
		PublicKey:    req.PublicKey,
		Fingerprint:  req.Fingerprint,
		Name:         req.Name,
		OS:           req.OS,
		Arch:         req.Arch,
		Version:      req.Version,
		Capabilities: req.Capabilities,
		ClientKey:    c.ClientIP(),
	})
	if err != nil {
		writeNodeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, createNodePairingResponse{
		PairingID:  created.PairingID,
		Code:       created.Code,
		ExpiresAt:  created.ExpiresAt,
		TTLSeconds: created.TTLSeconds,
		PairSecret: created.PairSecret,
		PairingURL: "niuniu://node-pair?code=" + created.Code,
		NodeID:     created.NodeID,
	})
}

// PollPairing — GET /api/node-pairing/sessions/:id
// Authenticated by the node-held X-Pair-Secret header (not a user JWT).
func (h *NodeHandler) PollPairing(c *gin.Context) {
	pairingID := strings.TrimSpace(c.Param("id"))
	if pairingID == "" {
		BadRequest(c, "invalid pairing id")
		return
	}
	secret := strings.TrimSpace(c.GetHeader("X-Pair-Secret"))
	if secret == "" {
		if auth := strings.TrimSpace(c.GetHeader("Authorization")); strings.HasPrefix(auth, "Bearer ") {
			secret = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	res, err := h.svc.PollPairingSession(c.Request.Context(), pairingID, secret)
	if err != nil {
		writeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

type claimNodePairingRequest struct {
	PairingID string `json:"pairing_id"`
	Code      string `json:"code"`
}

type pairingActionResponse struct {
	Node      NodeResponse `json:"node"`
	PairingID string       `json:"pairing_id"`
	Status    string       `json:"status"`
}

// ClaimPairing — POST /api/nodes/pairing/claim
func (h *NodeHandler) ClaimPairing(c *gin.Context) {
	owner, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	uid := c.GetInt64("auth_user_id")
	var req claimNodePairingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	n, session, err := h.svc.ClaimPairingSession(c.Request.Context(), service.ClaimPairingInput{
		PairingID: req.PairingID,
		Code:      req.Code,
		Owner:     owner,
		UserID:    uid,
		ClientKey: c.ClientIP(),
	})
	if err != nil {
		writeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, pairingActionResponse{
		Node:      h.nodeResponseFor(c, owner, n),
		PairingID: session.ID,
		Status:    session.Status,
	})
}

// ConfirmPairing — POST /api/nodes/pairing/confirm
func (h *NodeHandler) ConfirmPairing(c *gin.Context) {
	owner, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	uid := c.GetInt64("auth_user_id")
	var req claimNodePairingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	n, session, err := h.svc.ConfirmPairingSession(c.Request.Context(), service.ClaimPairingInput{
		PairingID: req.PairingID,
		Code:      req.Code,
		Owner:     owner,
		UserID:    uid,
		ClientKey: c.ClientIP(),
	})
	if err != nil {
		writeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, pairingActionResponse{
		Node:      h.nodeResponseFor(c, owner, n),
		PairingID: session.ID,
		Status:    session.Status,
	})
}

// ---- Node WebSocket channel ---------------------------------------------

func bearerToken(c *gin.Context) string {
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return ""
}

func writeNodeClose(conn *websocket.Conn, code int, reason string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	_ = conn.Close()
}

func writeNodeJSON(conn *websocket.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteMessage(websocket.TextMessage, data)
}

// NodeChannel — GET /ws/nodes/:id (node-initiated outbound WebSocket).
// Auth: node bearer token (SHA-256 hash pinned) + Ed25519 challenge-response
// handshake using the node's fixed fingerprint, followed by per-frame signed
// messages with monotonic sequence numbers (basic anti-replay).
func (h *NodeHandler) NodeChannel(c *gin.Context) {
	nodeID, ok := parseNodeID(c)
	if !ok {
		return
	}
	token := bearerToken(c)
	nodeRow, err := h.svc.AuthenticateNodeToken(c.Request.Context(), nodeID, token)
	if err != nil {
		writeNodeError(c, err)
		return
	}
	if hdrFP := strings.TrimSpace(c.GetHeader("X-Niuniu-Node-Fingerprint")); hdrFP != "" && hdrFP != nodeRow.Fingerprint {
		RespondError(c, http.StatusUnauthorized, "NODE_UNAUTHORIZED", "node fingerprint mismatch")
		return
	}
	pubRaw, err := base64.StdEncoding.DecodeString(nodeRow.PublicKey)
	if err != nil || node.ComputeFingerprint(pubRaw) != nodeRow.Fingerprint {
		RespondError(c, http.StatusUnauthorized, "NODE_UNAUTHORIZED", "node identity invalid")
		return
	}

	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		slog.Warn("node ws upgrade failed", "node_id", nodeID, "error", err)
		return
	}
	conn.SetReadLimit(4 * 1024 * 1024)
	ctx := context.Background()

	// Challenge
	nonceRaw := make([]byte, 32)
	if _, err := rand.Read(nonceRaw); err != nil {
		writeNodeClose(conn, node.CloseProtocolError, "server challenge failure")
		return
	}
	challengeTS := time.Now().Unix()
	challenge := node.ChallengeFrame{
		Type:  node.FrameChallenge,
		Nonce: base64.StdEncoding.EncodeToString(nonceRaw),
		TS:    challengeTS,
	}
	if err := writeNodeJSON(conn, challenge); err != nil {
		_ = conn.Close()
		return
	}

	// Read hello
	_ = conn.SetReadDeadline(time.Now().Add(nodeHandshakeTimeout))
	_, helloData, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return
	}
	var hello node.HelloFrame
	if err := json.Unmarshal(helloData, &hello); err != nil || hello.Type != node.FrameHello {
		writeNodeClose(conn, node.CloseHandshakeFailed, "invalid hello frame")
		return
	}
	nodeIDStr := strconv.FormatInt(nodeID, 10)
	handshakeOK := hello.NodeID == nodeIDStr &&
		hello.Fingerprint != "" && hello.Fingerprint == nodeRow.Fingerprint &&
		hello.Nonce == challenge.Nonce &&
		abs64(time.Now().Unix()-hello.TS) <= node.HandshakeMaxSkewSeconds
	var helloPayload node.HelloPayload
	if handshakeOK {
		if err := json.Unmarshal(hello.Payload, &helloPayload); err != nil {
			handshakeOK = false
		}
	}
	if handshakeOK {
		sig, err := base64.StdEncoding.DecodeString(hello.Sig)
		if err != nil || !node.VerifyHandshake(pubRaw, nodeIDStr, hello.Fingerprint, nonceRaw, hello.TS, hello.Payload, sig) {
			handshakeOK = false
		}
	}
	if !handshakeOK {
		writeNodeClose(conn, node.CloseHandshakeFailed, "handshake verification failed")
		return
	}

	capsJSON, err := json.Marshal(helloPayload.Capabilities)
	if err != nil || len(capsJSON) > 64*1024 {
		writeNodeClose(conn, node.CloseHandshakeFailed, "invalid capabilities")
		return
	}

	var writeMu sync.Mutex
	writeRaw := func(data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, data)
	}
	writeFrame := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return writeRaw(data)
	}
	closeConn := func(code int, reason string) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
		_ = conn.Close()
	}
	closeFn := func() {
		closeConn(node.CloseNodeRemoved, "node connection closed")
	}
	connID, _, err := h.svc.AttachConnectionWithSender(ctx, nodeID, service.NodeHelloInfo{
		Version:      helloPayload.Version,
		OS:           helloPayload.OS,
		Arch:         helloPayload.Arch,
		Capabilities: string(capsJSON),
	}, closeFn, writeRaw)
	if err != nil {
		writeNodeClose(conn, node.CloseUnauthorized, "node rejected")
		return
	}
	defer func() {
		h.svc.UnregisterConnection(nodeID, connID)
		_ = conn.Close()
	}()

	ack := node.HelloAckFrame{
		Type:                 node.FrameHelloAck,
		NodeID:               nodeID,
		HeartbeatIntervalSec: int(math.Max(1, math.Ceil(h.heartbeatInterval().Seconds()))),
		HeartbeatTimeoutSec:  int(math.Max(1, math.Ceil(h.heartbeatTimeout().Seconds()))),
		ServerTime:           time.Now().Unix(),
	}
	if err := writeFrame(ack); err != nil {
		return
	}

	timeout := h.heartbeatTimeout()
	var lastSeq int64
	for {
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var frame node.SignedFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			closeConn(node.CloseProtocolError, "malformed frame")
			return
		}
		nowUnix := time.Now().Unix()
		if frame.Seq <= lastSeq || abs64(nowUnix-frame.TS) > node.MessageMaxSkewSeconds {
			closeConn(node.CloseProtocolError, "stale or replayed frame")
			return
		}
		if !node.VerifyFrame(pubRaw, nodeIDStr, frame.Type, frame.Seq, frame.TS, frame.Payload, frame.Sig) {
			closeConn(node.CloseProtocolError, "invalid frame signature")
			return
		}
		lastSeq = frame.Seq

		switch frame.Type {
		case node.FrameHeartbeat:
			if err := h.svc.TouchNode(ctx, nodeID, time.Now().UTC()); err != nil {
				slog.Warn("node heartbeat update failed", "node_id", nodeID, "error", err)
			}
			if err := writeFrame(node.ServerAckFrame{Type: node.FrameHeartbeatAck, Seq: frame.Seq, TS: nowUnix}); err != nil {
				return
			}
		case node.FrameInventory:
			if len(frame.Payload) == 0 || len(frame.Payload) > node.MaxInventoryBytes {
				closeConn(node.CloseProtocolError, "invalid inventory size")
				return
			}
			var inv node.Inventory
			if err := json.Unmarshal(frame.Payload, &inv); err != nil {
				closeConn(node.CloseProtocolError, "invalid inventory payload")
				return
			}
			if err := h.svc.SaveInventory(ctx, nodeID, string(frame.Payload), time.Now().UTC()); err != nil {
				if errors.Is(err, service.ErrInvalidInventory) {
					closeConn(node.CloseProtocolError, "invalid inventory")
					return
				}
				slog.Warn("node inventory save failed", "node_id", nodeID, "error", err)
			}
			if err := writeFrame(node.ServerAckFrame{Type: node.FrameInventoryAck, Seq: frame.Seq, TS: nowUnix}); err != nil {
				return
			}
		case node.FrameJobAck, node.FrameJobEvent, node.FrameJobBroadcast,
			node.FrameJobSessionStatus, node.FrameJobOutcome, node.FrameJobState:
			if len(frame.Payload) > 4*1024*1024 {
				closeConn(node.CloseProtocolError, "job frame too large")
				return
			}
			h.svc.HandleNodeFrame(nodeID, frame.Type, frame.Payload)
		default:
			closeConn(node.CloseProtocolError, "unsupported frame type")
			return
		}
	}
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
