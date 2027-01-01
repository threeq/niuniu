package agentproxy

import (
	"context"
	"database/sql"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// RemoteExecution is the control-plane bridge for workspaces assigned to a
// remote execution node (task #148). When a workspace is remote, AgentProxy
// routes deliveries/stop/clear through this hook instead of starting a local
// CLI process, while the rest of the control plane (message storage, SSE hub,
// task manager) keeps working unchanged.
type RemoteExecution interface {
	HandlesWorkspace(ctx context.Context, workspaceID int64) bool
	Deliver(ctx context.Context, workspaceID int64, workDir, content, attachments string) (queued bool, queueID int64, err error)
	Stop(ctx context.Context, workspaceID int64) error
	Clear(ctx context.Context, workspaceID int64) error
	SessionInfo(ctx context.Context, workspaceID int64) (exists bool, status string, workDir string, err error)
}

// SetRemoteExecution wires the optional remote-node execution bridge.
func (p *AgentProxy) SetRemoteExecution(r RemoteExecution) {
	p.mu.Lock()
	p.remoteExecution = r
	p.mu.Unlock()
}

func (p *AgentProxy) remoteExec() RemoteExecution {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.remoteExecution
}

// IsRemoteWorkspace reports whether workspaceID is handled by the remote
// execution bridge.
func (p *AgentProxy) IsRemoteWorkspace(ctx context.Context, workspaceID int64) bool {
	r := p.remoteExec()
	return r != nil && r.HandlesWorkspace(ctx, workspaceID)
}

// StopWorkspace stops a workspace's agent: routed to the remote node when the
// workspace is remote, otherwise stops the local session. The bool reports
// whether the workspace was remote.
func (p *AgentProxy) StopWorkspace(ctx context.Context, workspaceID int64) (bool, error) {
	r := p.remoteExec()
	if r != nil && r.HandlesWorkspace(ctx, workspaceID) {
		return true, r.Stop(ctx, workspaceID)
	}
	if session := p.GetSession(workspaceID); session != nil {
		session.Stop(ctx)
	}
	return false, nil
}

// ClearWorkspace clears a workspace's conversation: routed to the remote node
// when remote, otherwise clears the local session / persisted session id.
func (p *AgentProxy) ClearWorkspace(ctx context.Context, workspaceID int64) (bool, error) {
	r := p.remoteExec()
	if r != nil && r.HandlesWorkspace(ctx, workspaceID) {
		return true, r.Clear(ctx, workspaceID)
	}
	if session := p.GetSession(workspaceID); session != nil {
		session.ClearSession(ctx)
	} else {
		if err := p.q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
			AgentSessionID:     sql.NullString{Valid: false},
			AgentRuntimeStatus: sql.NullString{String: "idle", Valid: true},
			ID:                 workspaceID,
		}); err != nil {
			return false, err
		}
	}
	return false, nil
}

// WorkspaceSessionState reports live session state for the /workspaces/:id/session
// API, including remote-node sessions.
func (p *AgentProxy) WorkspaceSessionState(ctx context.Context, workspaceID int64) (exists bool, sessionID string, status string, workDir string, err error) {
	r := p.remoteExec()
	if r != nil && r.HandlesWorkspace(ctx, workspaceID) {
		exists, status, workDir, err = r.SessionInfo(ctx, workspaceID)
		return exists, "", status, workDir, err
	}
	session := p.GetSession(workspaceID)
	if session == nil {
		return false, "", "idle", "", nil
	}
	return true, session.SessionID(), string(session.Status()), session.WorkDir(), nil
}
