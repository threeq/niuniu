package dsh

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

// fakeDSHPath is the compiled testdata/fake_dsh ACP server, built in TestMain.
// Driving the real JSON-RPC/stdio protocol (rather than mocking the backend's
// own helpers) is the point: the wire shapes are what this integration can get
// wrong.
var fakeDSHPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakedsh")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	fakeDSHPath = filepath.Join(dir, "fakedsh.exe")
	cmd := exec.Command("go", "build", "-o", fakeDSHPath, "testdata/fake_dsh.go")
	cmd.Env = os.Environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		panic("build fake_dsh: " + err.Error() + "\n" + string(out))
	}
	os.Exit(m.Run())
}

func newBackend(t *testing.T, mode string, mutate func(*Options)) *Backend {
	t.Helper()
	opts := Options{
		Command: fakeDSHPath,
		WorkDir: t.TempDir(),
		Env:     []string{"FAKEDSH_MODE=" + mode},
	}
	if mutate != nil {
		mutate(&opts)
	}
	return New(opts)
}

func drain(t *testing.T, ch <-chan agentbackend.Event) []agentbackend.Event {
	t.Helper()
	var evs []agentbackend.Event
	for ev := range ch {
		evs = append(evs, ev)
	}
	return evs
}

func ctxT(t *testing.T) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 25*time.Second)
}

func TestStartHandshakeSessionIDAndConfigOptions(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "text-only", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	// session/new's sessionId must be captured so the host can persist it.
	assert.Equal(t, "sess-fake-1", be.SessionID())
	// configOptions must be captured for the model-config mapping.
	assert.Contains(t, string(be.ConfigOptions()), "niuniu-p12")

	// Start is idempotent.
	require.NoError(t, be.Start(ctx))
}

// TestSpawnUsesACPProfile pins the launch contract: `dsh --profile acp`.
func TestSpawnUsesACPProfile(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "args.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_ARGS_MARKER="+marker)
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "--profile acp")
}

func TestPromptStreamsTextAndDone(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "text-only", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "hi"})
	require.NoError(t, err)
	evs := drain(t, ch)

	var text string
	for _, ev := range evs {
		if ev.Type == agentbackend.EventText {
			text += ev.Text
		}
	}
	assert.Equal(t, "hello world", text)
	require.NotEmpty(t, evs)
	assert.Equal(t, agentbackend.EventDone, evs[len(evs)-1].Type)
}

// TestPromptMapsThinkingToolsAndUsage covers the full update surface: thought
// chunks, a tool_call → tool_call_update cycle (with in-progress suppressed),
// usage_update captured as context pressure (not billable tokens), and text.
func TestPromptMapsThinkingToolsAndUsage(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "rich", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "go"})
	require.NoError(t, err)
	evs := drain(t, ch)

	var thinking, text string
	var uses, results []agentbackend.Event
	for _, ev := range evs {
		switch ev.Type {
		case agentbackend.EventThinking:
			thinking += ev.Thinking
		case agentbackend.EventText:
			text += ev.Text
		case agentbackend.EventToolUse:
			uses = append(uses, ev)
		case agentbackend.EventToolResult:
			results = append(results, ev)
		case agentbackend.EventError:
			t.Fatalf("unexpected error: %s", ev.Error)
		}
	}
	assert.Equal(t, "reasoning", thinking)
	assert.Equal(t, "rich answer", text)
	require.Len(t, uses, 1)
	assert.Equal(t, "Grep", uses[0].ToolName)
	assert.Equal(t, "tc-2", uses[0].ToolUseID)
	assert.Contains(t, uses[0].ToolInput, "acp")
	// in_progress must NOT produce a result.
	require.Len(t, results, 1)
	assert.Equal(t, "Grep", results[0].ToolName)
	assert.False(t, results[0].IsError)
	assert.Contains(t, results[0].Text, "matches")
	assert.Equal(t, agentbackend.EventDone, evs[len(evs)-1].Type)

	used, size := be.Usage()
	assert.EqualValues(t, 1200, used)
	assert.EqualValues(t, 128000, size)
}

func TestPromptRPCErrorSurfacesAsError(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "prompt-error", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "boom"})
	require.NoError(t, err)
	evs := drain(t, ch)
	require.NotEmpty(t, evs)
	last := evs[len(evs)-1]
	assert.Equal(t, agentbackend.EventError, last.Type)
	assert.Contains(t, last.Error, "rate limited")
}

func TestRefusalSurfacesAsError(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "refusal", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, _ := be.Prompt(ctx, agentbackend.PromptRequest{Message: "bad"})
	evs := drain(t, ch)
	require.NotEmpty(t, evs)
	last := evs[len(evs)-1]
	assert.Equal(t, agentbackend.EventError, last.Type)
	assert.Contains(t, last.Error, "refused")
}

// TestPermissionRequestAllow verifies request_permission is treated as a
// REQUEST (answered with a JSON-RPC response), not a notification.
func TestPermissionRequestAllow(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	var gotReq agentbackend.PermissionRequest
	be := newBackend(t, "permission", func(o *Options) {
		o.ResolvePermission = func(_ context.Context, req agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
			gotReq = req
			return agentbackend.PermissionDecision{Confirmed: true}, nil
		}
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, _ := be.Prompt(ctx, agentbackend.PromptRequest{Message: "rm"})
	evs := drain(t, ch)

	assert.Equal(t, "rm -rf /tmp/x", gotReq.Title)
	assert.Equal(t, "tc-perm", gotReq.ID)
	assert.Contains(t, gotReq.Message, "rm -rf /tmp/x")
	assert.NotEmpty(t, gotReq.Options)
	assert.Equal(t, "rm -rf /tmp/x", gotReq.ToolInput["command"])

	var text string
	for _, ev := range evs {
		if ev.Type == agentbackend.EventText {
			text += ev.Text
		}
	}
	assert.Contains(t, text, "decision=selected:allow-once")
}

func TestPermissionRequestDeny(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "permission", func(o *Options) {
		o.ResolvePermission = func(_ context.Context, _ agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
			return agentbackend.PermissionDecision{Cancelled: true}, nil
		}
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, _ := be.Prompt(ctx, agentbackend.PromptRequest{Message: "rm"})
	var text string
	for _, ev := range drain(t, ch) {
		if ev.Type == agentbackend.EventText {
			text += ev.Text
		}
	}
	assert.Contains(t, text, "decision=selected:reject-once")
}

// TestPermissionNoBridgeFailsClosed: an unwired gate must reject, never
// auto-approve.
func TestPermissionNoBridgeFailsClosed(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "permission", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, _ := be.Prompt(ctx, agentbackend.PromptRequest{Message: "rm"})
	var text string
	for _, ev := range drain(t, ch) {
		if ev.Type == agentbackend.EventText {
			text += ev.Text
		}
	}
	assert.Contains(t, text, "reject-once")
}

// TestPermissionNeverPolicyFailsClosed: bypassPermissions/autohost run with
// approval "never", so a request that still arrives must be rejected even when
// the bridge would allow it.
func TestPermissionNeverPolicyFailsClosed(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "permission", func(o *Options) {
		o.PermissionMode = "bypassPermissions"
		o.ResolvePermission = func(_ context.Context, _ agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
			return agentbackend.PermissionDecision{Confirmed: true}, nil
		}
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, _ := be.Prompt(ctx, agentbackend.PromptRequest{Message: "rm"})
	var text string
	for _, ev := range drain(t, ch) {
		if ev.Type == agentbackend.EventText {
			text += ev.Text
		}
	}
	assert.Contains(t, text, "reject-once")
}

// TestAbortCancelsTurn covers cooperative cancellation.
func TestAbortCancelsTurn(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "cancel", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "long"})
	require.NoError(t, err)
	require.NoError(t, be.Abort(ctx))

	evs := drain(t, ch)
	require.NotEmpty(t, evs)
	assert.Equal(t, agentbackend.EventDone, evs[len(evs)-1].Type)
}

func TestSecondPromptRejectedWhileInFlight(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "cancel", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "first"})
	require.NoError(t, err)

	_, err2 := be.Prompt(ctx, agentbackend.PromptRequest{Message: "second"})
	require.Error(t, err2)
	assert.Contains(t, err2.Error(), "in-flight")

	require.NoError(t, be.Abort(ctx))
	drain(t, ch)
}

func TestMultiTurnReusesSession(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "text-only", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	sid := be.SessionID()
	for i := 0; i < 3; i++ {
		ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "turn"})
		require.NoError(t, err, "turn %d", i)
		evs := drain(t, ch)
		require.NotEmpty(t, evs, "turn %d", i)
		assert.Equal(t, agentbackend.EventDone, evs[len(evs)-1].Type, "turn %d", i)
	}
	assert.Equal(t, sid, be.SessionID())
}

// TestCloseSendsSessionCloseAndIsIdempotent: Close must issue session/close
// before reclaiming the process, and repeated calls must be no-ops.
func TestCloseSendsSessionCloseAndIsIdempotent(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "close.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_CLOSE_MARKER="+marker)
	})
	require.NoError(t, be.Start(ctx))
	assert.False(t, be.Dead())

	ch, _ := be.Prompt(ctx, agentbackend.PromptRequest{Message: "hi"})
	drain(t, ch)

	require.NoError(t, be.Close(ctx))
	assert.True(t, be.Dead())
	raw, err := os.ReadFile(marker)
	require.NoError(t, err, "session/close must reach the agent")
	assert.Contains(t, string(raw), "closed")

	// Close is idempotent.
	require.NoError(t, be.Close(ctx))
}

// TestCloseSettlesInFlightTurn: tearing down mid-turn must close the channel so
// the host's `for ev := range ch` loop terminates.
func TestCloseSettlesInFlightTurn(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "cancel", nil)
	require.NoError(t, be.Start(ctx))

	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "long"})
	require.NoError(t, err)
	require.NoError(t, be.Close(ctx))

	evs := drain(t, ch) // must not block
	require.NotEmpty(t, evs)
	assert.Equal(t, agentbackend.EventError, evs[len(evs)-1].Type)
}

func TestResumeUsesExistingSession(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	workDir := t.TempDir()
	be := newBackend(t, "text-only", func(o *Options) {
		o.WorkDir = workDir
		o.SessionID = "sess-resume"
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	assert.True(t, be.Resumed())
	assert.Equal(t, "sess-resume", be.SessionID())
	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "hi"})
	require.NoError(t, err)
	evs := drain(t, ch)
	assert.Equal(t, agentbackend.EventDone, evs[len(evs)-1].Type)
}

func TestSessionNewErrorFailsStart(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "session-error", nil)
	err := be.Start(ctx)
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "credential")
}

// TestAuthenticateErrorTolerated: authenticate is a no-op in DSH; a redundant
// call being rejected must not abort Start.
func TestAuthenticateErrorTolerated(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "auth-error", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)
	assert.Equal(t, "sess-fake-1", be.SessionID())
}

// TestMcpServersReachSessionNew pins that niuniu-mcp is actually handed to DSH
// at session/new.
func TestMcpServersReachSessionNew(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "mcp.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_MCP_MARKER="+marker)
		o.McpServers = []McpServer{{Name: "niuniu", Command: "niuniu-mcp", Args: []string{"--workspace", "7"}}}
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "niuniu")
}

func TestChooseOption(t *testing.T) {
	documented := []permissionOption{
		{OptionID: "allow-once", Kind: "allow_once"},
		{OptionID: "reject-once", Kind: "reject_once"},
	}
	assert.Equal(t, "allow-once", chooseOption(documented, true))
	assert.Equal(t, "reject-once", chooseOption(documented, false))

	byKind := []permissionOption{
		{OptionID: "x1", Kind: "allow_once"},
		{OptionID: "x2", Kind: "reject_once"},
	}
	assert.Equal(t, "x1", chooseOption(byKind, true))
	assert.Equal(t, "x2", chooseOption(byKind, false))

	// Nothing matches → empty, and the caller cancels rather than inventing an id.
	assert.Equal(t, "", chooseOption([]permissionOption{{OptionID: "weird"}}, true))
	assert.Equal(t, "", chooseOption(nil, false))
}

func TestImageBlockDecodesDataURI(t *testing.T) {
	block := imageBlock("data:image/png;base64,AAAA")
	assert.Equal(t, "image", block["type"])
	assert.Equal(t, "image/png", block["mimeType"])
	assert.Equal(t, "AAAA", block["data"])
}

func TestMcpServersParamShape(t *testing.T) {
	out := mcpServersParam([]McpServer{{
		Name:    "niuniu",
		Command: "niuniu-mcp",
		Args:    []string{"--workspace", "7"},
		Env:     map[string]string{"NIUNIU_MCP_TOKEN": "tok"},
	}})
	require.Len(t, out, 1)
	entry := out[0].(map[string]any)
	assert.Equal(t, "niuniu", entry["name"])
	assert.Equal(t, []string{"--workspace", "7"}, entry["args"])
	envArr, ok := entry["env"].([]any)
	require.True(t, ok)
	require.Len(t, envArr, 1)
	assert.Equal(t, "NIUNIU_MCP_TOKEN", envArr[0].(map[string]any)["name"])
}

// TestResumeSessionIDAlias: hosts may name the resume intent explicitly; the
// alias must drive the same resume path as SessionID.
func TestResumeSessionIDAlias(t *testing.T) {
	be := New(Options{ResumeSessionID: "sess-alias"})
	assert.Equal(t, "sess-alias", be.opts.SessionID)

	be2 := New(Options{SessionID: "sess-primary", ResumeSessionID: "sess-alias"})
	assert.Equal(t, "sess-primary", be2.opts.SessionID, "SessionID wins when both are set")
}

// TestDSHHomeEnvInjection: DSHHome is a convenience over Env; an explicit
// DSH_HOME in Env (e.g. from HomePaths.Env) must win.
func TestDSHHomeEnvInjection(t *testing.T) {
	be := New(Options{DSHHome: "/tmp/dsh-home"})
	assert.Contains(t, be.buildEnv(), "DSH_HOME=/tmp/dsh-home")

	be2 := New(Options{
		DSHHome: "/tmp/ignored",
		Env:     []string{"DSH_HOME=/tmp/explicit"},
	})
	env := be2.buildEnv()
	assert.Contains(t, env, "DSH_HOME=/tmp/explicit")
	assert.NotContains(t, env, "DSH_HOME=/tmp/ignored")
}

// A child that dies during the handshake must explain itself: its stderr is
// appended to the startup error instead of only reporting "connection closed".
func TestStartFailureSurfacesStderr(t *testing.T) {
	be := newBackend(t, "crash-with-stderr", nil)
	ctx, cancel := ctxT(t)
	defer cancel()

	err := be.Start(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fake dsh: unsupported Node.js version v20")
}

// A silent early exit (the observed unsupported-Node.js behavior) still gets
// an actionable hint.
func TestStartFailureWithoutStderrAddsNodeHint(t *testing.T) {
	be := newBackend(t, "crash-silent", nil)
	ctx, cancel := ctxT(t)
	defer cancel()

	err := be.Start(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited during startup without output")
	assert.Contains(t, err.Error(), "Node.js")
}
