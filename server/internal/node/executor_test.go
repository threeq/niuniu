package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

type capturedFrame struct {
	typ     string
	payload json.RawMessage
}

type frameCollector struct {
	mu     sync.Mutex
	frames []capturedFrame
	notify chan capturedFrame
}

func newFrameCollector() *frameCollector {
	return &frameCollector{notify: make(chan capturedFrame, 64)}
}

func (c *frameCollector) send(typ string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	fr := capturedFrame{typ: typ, payload: data}
	c.mu.Lock()
	c.frames = append(c.frames, fr)
	c.mu.Unlock()
	select {
	case c.notify <- fr:
	default:
	}
	return nil
}

func (c *frameCollector) waitFor(t *testing.T, typ, action string) capturedFrame {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case fr := <-c.notify:
			if fr.typ != typ {
				continue
			}
			if action == "" {
				return fr
			}
			var ack JobAckPayload
			if json.Unmarshal(fr.payload, &ack) == nil && ack.Action == action {
				return fr
			}
		case <-deadline:
			t.Fatalf("timed out waiting for frame %s/%s", typ, action)
		}
	}
}

func (c *frameCollector) allOfType(typ string) []capturedFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []capturedFrame
	for _, f := range c.frames {
		if f.typ == typ {
			out = append(out, f)
		}
	}
	return out
}

func newTestExecutor(t *testing.T) (*Executor, *frameCollector) {
	t.Helper()
	col := newFrameCollector()
	exec, err := NewExecutor(ExecutorOptions{
		DataDir:   t.TempDir(),
		ServerURL: "http://control.example:3000",
		Version:   "test",
		Send:      col.send,
	})
	require.NoError(t, err)
	t.Cleanup(exec.Close)
	return exec, col
}

func TestExecutor_StartJobMaterializesWorkspaceAndForwardsEvents(t *testing.T) {
	exec, col := newTestExecutor(t)
	payload := JobStartPayload{
		JobID:      "job-101",
		SessionID:  101,
		OwnerType:  "org",
		OwnerID:    7,
		Kind:       "agent",
		Title:      "远程任务",
		CliType:    "claude",
		Env:        map[string]string{"ANTHROPIC_AUTH_TOKEN": "sk-ephemeral-secret", "NIUNIU_PERMISSION_MODE": "bypassPermissions"},
		MCPSessionToken: "mcp-token-1",
		MCPExtraServers: map[string]map[string]any{
			"docs": {"command": "npx", "args": []any{"-y", "docs-mcp"}},
		},
		Files: []JobFileSpec{
			{Path: "CLAUDE.md", Content: "instructions api=__NIUNIU_API_BASE__ bin=__NIUNIU_MCP_BIN__"},
			{Path: ".claude/skills/demo/SKILL.md", Content: "skill body"},
		},
	}
	ctx := context.Background()
	exec.HandleCommand(ctx, FrameJobStart, mustMarshal(t, payload))
	ackFrame := col.waitFor(t, FrameJobAck, "start")
	var ack JobAckPayload
	require.NoError(t, json.Unmarshal(ackFrame.payload, &ack))
	require.True(t, ack.OK, "ack error: %s", ack.Error)
	require.Equal(t, int64(101), ack.SessionID)

	wsDir := filepath.Join(exec.workspaceRoot, "org-7", "session-101")
	content, err := os.ReadFile(filepath.Join(wsDir, "CLAUDE.md"))
	require.NoError(t, err)
	require.Contains(t, string(content), "http://control.example:3000")
	require.NotContains(t, string(content), PlaceholderAPIBase)
	require.Contains(t, string(content), "niuniu-mcp")
	skill, err := os.ReadFile(filepath.Join(wsDir, ".claude", "skills", "demo", "SKILL.md"))
	require.NoError(t, err)
	require.Equal(t, "skill body", string(skill))

	// Ephemeral env is held in memory only and never written to workspace files.
	require.Equal(t, "sk-ephemeral-secret", exec.Proxy().EphemeralEnv(101)["ANTHROPIC_AUTH_TOKEN"])
	for _, path := range []string{"CLAUDE.md", ".claude/skills/demo/SKILL.md"} {
		b, rerr := os.ReadFile(filepath.Join(wsDir, path))
		require.NoError(t, rerr)
		require.NotContains(t, string(b), "sk-ephemeral-secret")
	}

	// Local session row exists and points at the node workspace.
	sess, err := exec.q.GetSession(ctx, 101)
	require.NoError(t, err)
	require.Equal(t, wsDir, sess.Path)
	require.Equal(t, "org", sess.OwnerType)
	require.Equal(t, int64(7), sess.OwnerID)

	// Persistence sink forwards durable message writes to the control plane.
	sink := executorPersistenceSink{e: exec}
	require.NoError(t, sink.CreateSessionMessage(ctx, 101, store.CreateSessionMessageParams{
		ID: "row-1", SessionID: 101, Role: "assistant", Content: "hello", MessageID: "m-1", EventType: "text",
	}))
	evFrame := col.waitFor(t, FrameJobEvent, "")
	var evPayload JobEventPayload
	require.NoError(t, json.Unmarshal(evFrame.payload, &evPayload))
	require.Equal(t, "create", evPayload.Action)
	require.Equal(t, "row-1", evPayload.Row.ID)
	require.Equal(t, "hello", evPayload.Row.Content)

	require.NoError(t, sink.UpdateSessionMessageContent(ctx, 101, store.UpdateSessionMessageContentParams{ID: "row-1", Content: "hello world"}))
	updateFrame := col.waitFor(t, FrameJobEvent, "")
	var upd JobEventPayload
	require.NoError(t, json.Unmarshal(updateFrame.payload, &upd))
	require.Equal(t, "update_content", upd.Action)
	require.Equal(t, "hello world", upd.Content)

	// Status hook forwards session status transitions.
	executorStatusHook{e: exec}.OnAgentEvent(ctx, 101, "done")
	statusFrame := col.waitFor(t, FrameJobSessionStatus, "")
	var st JobSessionStatusPayload
	require.NoError(t, json.Unmarshal(statusFrame.payload, &st))
	require.Equal(t, "done", st.Status)

	// Reconcile reports the active job.
	exec.HandleCommand(ctx, FrameJobReconcile, json.RawMessage(`{}`))
	stateFrame := col.waitFor(t, FrameJobState, "")
	var state JobStatePayload
	require.NoError(t, json.Unmarshal(stateFrame.payload, &state))
	require.Len(t, state.Jobs, 1)
	require.Equal(t, "job-101", state.Jobs[0].JobID)
	require.True(t, state.Jobs[0].Active)

	// Message for a session with no active job returns an error ack.
	exec.HandleCommand(ctx, FrameJobMessage, mustMarshal(t, JobMessagePayload{
		JobID: "missing", SessionID: 999, Content: "hi",
	}))
	badAckFrame := col.waitFor(t, FrameJobAck, "message")
	var badAck JobAckPayload
	require.NoError(t, json.Unmarshal(badAckFrame.payload, &badAck))
	require.False(t, badAck.OK)
	require.NotEmpty(t, badAck.Error)

	// Cancel stops the job, clears ephemeral env and acks.
	exec.HandleCommand(ctx, FrameJobCancel, mustMarshal(t, JobCancelPayload{JobID: "job-101", SessionID: 101}))
	cancelAck := col.waitFor(t, FrameJobAck, "cancel")
	var cancelPayload JobAckPayload
	require.NoError(t, json.Unmarshal(cancelAck.payload, &cancelPayload))
	require.True(t, cancelPayload.OK)
	require.Nil(t, exec.Proxy().EphemeralEnv(101))
	exec.HandleCommand(ctx, FrameJobReconcile, json.RawMessage(`{}`))
	stateFrame2 := col.waitFor(t, FrameJobState, "")
	var state2 JobStatePayload
	require.NoError(t, json.Unmarshal(stateFrame2.payload, &state2))
	require.Empty(t, state2.Jobs)

	// Cancel keeps workspace files (node removal never auto-deletes local files).
	_, err = os.Stat(filepath.Join(wsDir, "CLAUDE.md"))
	require.NoError(t, err)
}

func TestExecutor_MCPWriterUsesControlPlaneURLAndToken(t *testing.T) {
	exec, _ := newTestExecutor(t)
	exec.mu.Lock()
	exec.mcpCfg[55] = mcpWorkspaceConfig{
		token:         "mcp-tok",
		disableGroups: []string{"multi-agent"},
		enableGroups:  []string{"browser-history"},
		extras:        map[string]map[string]any{"docs": {"command": "npx", "args": []any{"-y", "docs-mcp"}}},
	}
	exec.mu.Unlock()
	wsDir := filepath.Join(exec.workspaceRoot, "mcp-ws")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	writer := &nodeMCPWriter{e: exec}
	res, err := writer.Generate(wsDir, config.MCPGenerateOptions{WorkspaceID: 55}, nil, "")
	require.NoError(t, err)
	require.Contains(t, res.WrittenServers, "niuniu")
	require.Contains(t, res.WrittenServers, "docs")
	raw, err := os.ReadFile(filepath.Join(wsDir, ".mcp.json"))
	require.NoError(t, err)
	text := string(raw)
	require.Contains(t, text, "http://control.example:3000")
	require.Contains(t, text, "mcp-tok")
	require.Contains(t, text, "--disable-tool-groups")
	require.Contains(t, text, "--enable-tool-groups")
	require.Contains(t, text, "docs-mcp")
	info, err := os.Stat(filepath.Join(wsDir, ".mcp.json"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// Qwen/OMP-style JSON config writing.
	qwenPath := filepath.Join(wsDir, ".qwen", "settings.local.json")
	require.NoError(t, writer.WriteJSONMCPServer(qwenPath, config.MCPGenerateOptions{WorkspaceID: 55}))
	qraw, err := os.ReadFile(qwenPath)
	require.NoError(t, err)
	require.Contains(t, string(qraw), "NIUNIU_MCP_TOKEN")
	require.Contains(t, string(qraw), "mcp-tok")

	// Codex config args include the token + control-plane URL.
	args, err := writer.GenerateCodexConfigArgs(config.MCPGenerateOptions{WorkspaceID: 55})
	require.NoError(t, err)
	joined := strings.Join(args, " ")
	require.Contains(t, joined, "mcp-tok")
	require.Contains(t, joined, "http://control.example:3000")
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func TestExecutor_OutcomeClearsEphemeralEnvAndForwards(t *testing.T) {
	exec, col := newTestExecutor(t)
	ctx := context.Background()
	exec.HandleCommand(ctx, FrameJobStart, mustMarshal(t, JobStartPayload{
		JobID: "job-202", SessionID: 202, OwnerType: "user", OwnerID: 1, Kind: "agent", CliType: "claude",
		Env: map[string]string{"ANTHROPIC_API_KEY": "sk-clear-me"},
	}))
	ack := col.waitFor(t, FrameJobAck, "start")
	var a JobAckPayload
	require.NoError(t, json.Unmarshal(ack.payload, &a))
	require.True(t, a.OK, a.Error)
	require.Equal(t, "sk-clear-me", exec.Proxy().EphemeralEnv(202)["ANTHROPIC_API_KEY"])

	exec.bus.Publish(event.OutputEvent{
		Type: event.EventAgentDone, Content: "done", WorkspaceId: 202, CostUsd: 0.01, InputTokens: 10, OutputTokens: 5,
	})
	outFrame := col.waitFor(t, FrameJobOutcome, "")
	var out JobOutcomePayload
	require.NoError(t, json.Unmarshal(outFrame.payload, &out))
	require.Equal(t, "agent_done", out.Type)
	require.Equal(t, int64(202), out.SessionID)
	require.Equal(t, 0.01, out.CostUsd)
	require.Nil(t, exec.Proxy().EphemeralEnv(202))
	// Job stays active for follow-up messages (resumable session).
	exec.HandleCommand(ctx, FrameJobReconcile, json.RawMessage(`{}`))
	stateFrame := col.waitFor(t, FrameJobState, "")
	var st JobStatePayload
	require.NoError(t, json.Unmarshal(stateFrame.payload, &st))
	require.Len(t, st.Jobs, 1)
}
