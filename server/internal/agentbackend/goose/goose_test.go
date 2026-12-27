package goose

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGoosePath is the compiled testdata/fakegoose server, set in TestMain.
var fakeGoosePath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakegoose")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	fakeGoosePath = filepath.Join(dir, "fakegoose.exe")
	cmd := exec.Command("go", "build", "-o", fakeGoosePath,
		"github.com/niuniu-dev/niuniu/internal/agentbackend/goose/testdata/fakegoose")
	cmd.Env = os.Environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		panic("build fakegoose: " + err.Error() + "\n" + string(out))
	}
	os.Exit(m.Run())
}

func TestBackendFullCycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	be := New(Options{
		Command: fakeGoosePath,
		ResolvePermission: func(ctx context.Context, req agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
			assert.Equal(t, "confirm", req.Method)
			return agentbackend.PermissionDecision{Confirmed: true}, nil
		},
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "run a task"})
	require.NoError(t, err)

	var events []agentbackend.Event
	for ev := range ch {
		events = append(events, ev)
	}
	require.NotEmpty(t, events)

	// Last event must be EventDone with cost telemetry.
	last := events[len(events)-1]
	assert.Equal(t, agentbackend.EventDone, last.Type)
	assert.InDelta(t, 0.0123, last.CostUSD, 1e-6)
	assert.Equal(t, 100, last.InputTokens)

	// Verify text + tool + permission round-trip landed.
	var text strings.Builder
	var sawToolUse, sawToolResult bool
	for _, ev := range events {
		switch ev.Type {
		case agentbackend.EventText:
			text.WriteString(ev.Text)
		case agentbackend.EventToolUse:
			sawToolUse = ev.ToolName == "fake_tool"
		case agentbackend.EventToolResult:
			sawToolResult = strings.Contains(ev.Text, "true") // allow written back
		}
	}
	assert.Contains(t, text.String(), "Hello from fake goose")
	assert.True(t, sawToolUse, "expected tool_use event")
	assert.True(t, sawToolResult, "expected tool_result confirming the permission decision flowed back")
}

func TestBackendPromptFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	be := New(Options{Command: fakeGoosePath, Env: []string{"FAKE_GOOSE_FAIL_PROMPT=1"}})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "x"})
	require.NoError(t, err)
	var last agentbackend.Event
	for ev := range ch {
		last = ev
	}
	assert.Equal(t, agentbackend.EventError, last.Type)
	assert.Contains(t, last.Error, "model unavailable")
}

func TestBackendNoResolverAutoCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// No ResolvePermission bridge → the permission request is auto-denied (fail
	// closed), the fake sees allow=false, and the turn still ends done.
	be := New(Options{Command: fakeGoosePath})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "x"})
	require.NoError(t, err)
	var last agentbackend.Event
	for ev := range ch {
		last = ev
	}
	assert.Equal(t, agentbackend.EventDone, last.Type)
}

func TestBackendErrorStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	be := New(Options{Command: fakeGoosePath, Env: []string{"FAKE_GOOSE_FAIL_AFTER_PERMISSION=1"}})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "x"})
	require.NoError(t, err)
	var last agentbackend.Event
	for ev := range ch {
		last = ev
	}
	assert.Equal(t, agentbackend.EventError, last.Type)
	assert.Contains(t, last.Error, "model unavailable")
}

func TestMcpServersParamShape(t *testing.T) {
	servers := []McpServer{{
		Name:    "niuniu",
		Command: "/bin/niuniu-mcp",
		Args:    []string{"--api-base", "http://127.0.0.1:3000", "--workspace-id", "42"},
		Env:     map[string]string{"NIUNIU_MCP_TOKEN": "tok"},
	}}
	got := mcpServersParam(servers)
	require.Len(t, got, 1)
	entry := got[0].(map[string]any)
	assert.Equal(t, "stdio", entry["type"], "ACP McpServerStdio requires the type tag")
	assert.Equal(t, "niuniu", entry["name"])
	assert.Equal(t, "/bin/niuniu-mcp", entry["command"])
	assert.Equal(t, []string{"--api-base", "http://127.0.0.1:3000", "--workspace-id", "42"}, entry["args"])
	assert.Equal(t, []any{map[string]any{"name": "NIUNIU_MCP_TOKEN", "value": "tok"}}, entry["env"])

	// Empty → empty array (goose tolerates an empty mcpServers list).
	assert.Empty(t, mcpServersParam(nil))
}

func TestBackendWithMcpServers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// The fake ignores mcpServers but exercises the full session/new handshake
	// with them attached; the turn should still complete done.
	be := New(Options{
		Command: fakeGoosePath,
		McpServers: []McpServer{{
			Name:    "niuniu",
			Command: "/bin/niuniu-mcp",
			Args:    []string{"--api-base", "http://127.0.0.1:3000"},
		}},
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "x"})
	require.NoError(t, err)
	var last agentbackend.Event
	for ev := range ch {
		last = ev
	}
	assert.Equal(t, agentbackend.EventDone, last.Type)
}

func TestBackendAbortAndClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	be := New(Options{Command: fakeGoosePath})
	require.NoError(t, be.Start(ctx))
	require.NoError(t, be.Abort(ctx))
	require.NoError(t, be.Close(ctx))
	require.NoError(t, be.Close(ctx)) // Close is idempotent.
}

func TestBackendHandshakeTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// fakegoose delays its initialize response well past the handshake timeout.
	be := New(Options{Command: fakeGoosePath, Env: []string{"FAKE_GOOSE_DELAY_MS=5000"}, HandshakeTimeout: 200 * time.Millisecond})
	err := be.Start(ctx)
	require.Error(t, err)
}

func TestBackendMissingBinary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	be := New(Options{Command: "cmd-not-a-real-goose-xyz", HandshakeTimeout: time.Second})
	err := be.Start(ctx)
	require.Error(t, err)
}

func TestSessionIDCapturedAfterStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	be := New(Options{Command: fakeGoosePath})
	require.Equal(t, "", be.SessionID(), "session id must be empty before Start")
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)
	assert.Equal(t, "fake-session-1", be.SessionID())
}

func TestResumeDegradesWhenLoadSessionUnsupported(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	be := New(Options{Command: fakeGoosePath, SessionID: "persisted-session"})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)
	assert.False(t, be.Resumed(), "agent advertising loadSession=false must not resume")
	require.Error(t, be.ResumeError())
	assert.Contains(t, be.ResumeError().Error(), "loadSession")
	assert.Equal(t, "fake-session-1", be.SessionID(), "a fresh session must be opened and its id exposed")
}

func TestResumeViaSessionLoadWhenAdvertised(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	be := New(Options{
		Command:   fakeGoosePath,
		Env:       []string{"FAKE_GOOSE_LOAD_SESSION=1"},
		SessionID: "persisted-session",
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)
	assert.True(t, be.Resumed())
	require.NoError(t, be.ResumeError())
	assert.Equal(t, "persisted-session", be.SessionID())
}

func TestResumeLoadFailureFallsBackToNewSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	be := New(Options{
		Command:         fakeGoosePath,
		Env:             []string{"FAKE_GOOSE_LOAD_SESSION=1", "FAKE_GOOSE_REJECT_LOAD=1"},
		ResumeSessionID: "persisted-session",
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)
	assert.False(t, be.Resumed())
	require.Error(t, be.ResumeError())
	assert.Contains(t, be.ResumeError().Error(), "session/load")
	assert.Equal(t, "fake-session-1", be.SessionID())
}

func TestStartFailureLeavesSessionIDEmpty(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	be := New(Options{
		Command: fakeGoosePath,
		Env:     []string{"FAKE_GOOSE_FAIL_SESSION_NEW=1"},
	})
	require.Error(t, be.Start(ctx))
	assert.Equal(t, "", be.SessionID(), "a failed Start must not expose a session id")
}
