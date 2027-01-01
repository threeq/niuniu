package agentproxy

import (
	"context"
	"sort"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// SetEphemeralEnv registers task-scoped environment variables for a workspace.
// Entries are kept in memory only, never persisted to disk or the database,
// and are merged on top of sceneenv.Resolve on every spawn. Used by remote
// node runtimes to inject provider credentials delivered by the control plane
// as ephemeral task env; ClearEphemeralEnv removes them when the task ends.
func (p *AgentProxy) SetEphemeralEnv(workspaceID int64, env map[string]string) {
	if workspaceID <= 0 {
		return
	}
	p.ephemeralEnvMu.Lock()
	defer p.ephemeralEnvMu.Unlock()
	if p.ephemeralEnv == nil {
		p.ephemeralEnv = make(map[int64]map[string]string)
	}
	if len(env) == 0 {
		delete(p.ephemeralEnv, workspaceID)
		return
	}
	copied := make(map[string]string, len(env))
	for k, v := range env {
		if k == "" {
			continue
		}
		copied[k] = v
	}
	p.ephemeralEnv[workspaceID] = copied
}

// ClearEphemeralEnv drops the in-memory env overlay for a workspace.
func (p *AgentProxy) ClearEphemeralEnv(workspaceID int64) {
	p.ephemeralEnvMu.Lock()
	defer p.ephemeralEnvMu.Unlock()
	delete(p.ephemeralEnv, workspaceID)
}

// EphemeralEnv returns a copy of the workspace's in-memory env overlay.
func (p *AgentProxy) EphemeralEnv(workspaceID int64) map[string]string {
	p.ephemeralEnvMu.RLock()
	defer p.ephemeralEnvMu.RUnlock()
	src := p.ephemeralEnv[workspaceID]
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// resolveWorkspaceEnv merges sceneenv.Resolve with the in-memory ephemeral env
// overlay (ephemeral wins). Sorted by key for deterministic child env order.
func (s *WorkspaceSession) resolveWorkspaceEnv(ctx context.Context) ([]store.SessionEnv, error) {
	rows, err := sceneenv.Resolve(ctx, s.q, s.workspaceID)
	var overlay map[string]string
	if s.parent != nil {
		overlay = s.parent.EphemeralEnv(s.workspaceID)
	}
	if err == nil && len(overlay) == 0 {
		return rows, nil
	}
	merged := make(map[string]string, len(rows)+len(overlay))
	for _, e := range rows {
		merged[e.Key] = e.Value
	}
	for k, v := range overlay {
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]store.SessionEnv, 0, len(keys))
	for _, k := range keys {
		out = append(out, store.SessionEnv{SessionID: s.workspaceID, Key: k, Value: merged[k]})
	}
	return out, nil
}
