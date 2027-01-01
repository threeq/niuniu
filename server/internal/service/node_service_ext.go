package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// ErrNodeOffline is returned when a command cannot be delivered because the
// node has no live connection.
var ErrNodeOffline = errors.New("node offline")

// SetFrameHandler registers the callback for job frames received from nodes.
func (s *NodeService) SetFrameHandler(fn func(nodeID int64, typ string, payload json.RawMessage)) {
	s.hookMu.Lock()
	s.frameHandler = fn
	s.hookMu.Unlock()
}

// SetConnectionHooks registers connect/disconnect observers used for job
// reconciliation and offline waiting semantics.
func (s *NodeService) SetConnectionHooks(onConnect, onDisconnect func(ctx context.Context, nodeID int64)) {
	s.hookMu.Lock()
	s.connectHook = onConnect
	s.disconnectHook = onDisconnect
	s.hookMu.Unlock()
}

// SetRemoveHook registers the observer invoked after a node is removed.
func (s *NodeService) SetRemoveHook(fn func(ctx context.Context, node *store.Node)) {
	s.hookMu.Lock()
	s.removeHook = fn
	s.hookMu.Unlock()
}

// SendCommand pushes a server->node command frame over the node's live
// connection. Returns ErrNodeOffline when the node is not connected.
func (s *NodeService) SendCommand(ctx context.Context, nodeID int64, typ string, payload any) error {
	if nodeID <= 0 {
		return ErrNodeOffline
	}
	frame := node.ServerCommandFrame{Type: typ, Payload: payload}
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	s.mu.Lock()
	handle, ok := s.conns[nodeID]
	var sendFn func([]byte) error
	if ok {
		sendFn = handle.sendFn
	}
	s.mu.Unlock()
	if !ok || sendFn == nil {
		return ErrNodeOffline
	}
	if err := sendFn(data); err != nil {
		slog.Warn("node command send failed", "node_id", nodeID, "type", typ, "error", err)
		return ErrNodeOffline
	}
	return nil
}

// HandleNodeFrame dispatches a verified node->server job frame to the
// registered frame handler.
func (s *NodeService) HandleNodeFrame(nodeID int64, typ string, payload json.RawMessage) {
	s.hookMu.RLock()
	fn := s.frameHandler
	s.hookMu.RUnlock()
	if fn != nil {
		fn(nodeID, typ, payload)
	}
}
