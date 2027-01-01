package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/google/uuid"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
)

type remoteTerminal struct {
	id        string
	nodeID    int64
	sessionID int64
	output    chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func (t *remoteTerminal) finish() {
	t.closeOnce.Do(func() { close(t.done) })
}

// OpenRemoteTerminal starts a PTY shell on the node hosting workspaceID and
// returns a byte output channel plus a closer. Terminal access is proxied
// entirely through the control plane; the caller (WebSocket handler) never
// connects to the node directly.
func (e *NodeExecutionService) OpenRemoteTerminal(ctx context.Context, workspaceID int64, rows, cols uint16) (termID string, output <-chan []byte, done <-chan struct{}, closeFn func(), err error) {
	if e.q == nil || e.nodes == nil {
		return "", nil, nil, nil, ErrRemoteExecutionUnavailable
	}
	ws, err := e.q.GetSession(ctx, workspaceID)
	if err != nil {
		return "", nil, nil, nil, err
	}
	nodeID, err := e.q.GetSessionNodeID(ctx, workspaceID)
	if err != nil || nodeID <= 0 {
		return "", nil, nil, nil, ErrRemoteExecutionUnavailable
	}
	owner := OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}
	if err := e.requireNodeOnline(ctx, owner, nodeID); err != nil {
		return "", nil, nil, nil, err
	}
	termID = "term-" + uuid.NewString()
	env := map[string]string{}
	if rowsEnv, rerr := sceneenv.Resolve(ctx, e.q, workspaceID); rerr == nil {
		for _, row := range rowsEnv {
			env[row.Key] = row.Value
		}
	}
	payload := node.TermOpenPayload{
		TermID:       termID,
		SessionID:    workspaceID,
		OwnerType:    ws.OwnerType,
		OwnerID:      ws.OwnerID,
		WorkspaceDir: fmt.Sprintf("%s-%d/session-%d", owner.Type, owner.ID, ws.ID),
		Rows:         rows,
		Cols:         cols,
		Env:          env,
	}
	term := &remoteTerminal{
		id:        termID,
		nodeID:    nodeID,
		sessionID: workspaceID,
		output:    make(chan []byte, 256),
		done:      make(chan struct{}),
	}
	e.termMu.Lock()
	if e.terms == nil {
		e.terms = map[string]*remoteTerminal{}
	}
	e.terms[termID] = term
	e.termMu.Unlock()
	if err := e.nodes.SendCommand(ctx, nodeID, node.FrameTermOpen, payload); err != nil {
		e.termMu.Lock()
		delete(e.terms, termID)
		e.termMu.Unlock()
		term.finish()
		return "", nil, nil, nil, fmt.Errorf("open remote terminal: %w", err)
	}
	closeFn = func() {
		_ = e.nodes.SendCommand(context.Background(), nodeID, node.FrameTermClose, node.TermClosePayload{TermID: termID})
		e.termMu.Lock()
		delete(e.terms, termID)
		e.termMu.Unlock()
		term.finish()
	}
	return termID, term.output, term.done, closeFn, nil
}

// SendRemoteTerminalInput writes raw input bytes to the remote PTY.
func (e *NodeExecutionService) SendRemoteTerminalInput(termID string, data []byte) error {
	term := e.remoteTerm(termID)
	if term == nil {
		return errors.New("remote terminal not found")
	}
	return e.nodes.SendCommand(context.Background(), term.nodeID, node.FrameTermInput, node.TermInputPayload{
		TermID: termID,
		Data:   base64.StdEncoding.EncodeToString(data),
	})
}

// ResizeRemoteTerminal resizes the remote PTY.
func (e *NodeExecutionService) ResizeRemoteTerminal(termID string, rows, cols uint16) error {
	term := e.remoteTerm(termID)
	if term == nil {
		return errors.New("remote terminal not found")
	}
	return e.nodes.SendCommand(context.Background(), term.nodeID, node.FrameTermResize, node.TermResizePayload{
		TermID: termID, Rows: rows, Cols: cols,
	})
}

func (e *NodeExecutionService) remoteTerm(termID string) *remoteTerminal {
	e.termMu.Lock()
	defer e.termMu.Unlock()
	return e.terms[termID]
}

func (e *NodeExecutionService) handleTermFrame(typ string, payload json.RawMessage) {
	switch typ {
	case node.FrameTermOutput:
		var p node.TermOutputPayload
		if json.Unmarshal(payload, &p) != nil {
			return
		}
		term := e.remoteTerm(p.TermID)
		if term == nil {
			return
		}
		data, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil {
			return
		}
		select {
		case term.output <- data:
		case <-term.done:
		default:
			// Slow WS consumer: drop rather than block the node frame handler.
		}
	case node.FrameTermExit:
		var p node.TermExitPayload
		if json.Unmarshal(payload, &p) != nil {
			return
		}
		term := e.remoteTerm(p.TermID)
		if term == nil {
			return
		}
		if p.Error != "" {
			slog.Warn("node terminal exited with error", "term_id", p.TermID, "error", p.Error)
		}
		e.termMu.Lock()
		delete(e.terms, p.TermID)
		e.termMu.Unlock()
		term.finish()
	}
}

// closeTerminalsForNode finishes all remote terminal streams hosted by nodeID
// (used on node disconnect/removal so WS clients unblock).
func (e *NodeExecutionService) closeTerminalsForNode(nodeID int64) {
	e.termMu.Lock()
	var closing []*remoteTerminal
	for id, t := range e.terms {
		if t.nodeID == nodeID {
			closing = append(closing, t)
			delete(e.terms, id)
		}
	}
	e.termMu.Unlock()
	for _, t := range closing {
		t.finish()
	}
}
