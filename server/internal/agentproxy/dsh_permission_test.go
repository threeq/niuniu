package agentproxy

import (
	"context"
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func TestDSHPermissionGateToolName(t *testing.T) {
	cases := map[string]string{
		"Bash":           "Bash",
		"execute":        "Bash",
		"run_command":    "Bash",
		"Edit":           "Edit",
		"Write file":     "Write",
		"apply_patch":    "Edit",
		"WebFetch":       "WebFetch",
		"fetch":          "WebFetch",
		"Read":           "Read",
		"read_text_file": "Read",
	}
	for in, want := range cases {
		if got := dshPermissionGateToolName(in); got != want {
			t.Fatalf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestDSHPermissionToolInputPreservesStructuredInput(t *testing.T) {
	req := agentbackend.PermissionRequest{
		Method:    "confirm",
		Title:     "Bash",
		Message:   "run a command",
		Options:   []string{"allow-once", "reject-once"},
		ToolInput: map[string]any{"command": "git status"},
	}
	input := dshPermissionToolInput(req)
	if input["command"] != "git status" {
		t.Fatalf("structured command dropped: %+v", input)
	}
	if input["method"] != "confirm" || input["title"] != "Bash" {
		t.Fatalf("context missing: %+v", input)
	}
}

func TestDSHPermissionDecision(t *testing.T) {
	if got := dshPermissionDecision(dshbackend.OptionAllowOnce); !got.Confirmed {
		t.Fatal("allow-once should be Confirmed")
	}
	got := dshPermissionDecision(dshbackend.OptionRejectOnce)
	if got.Confirmed || got.Cancelled {
		t.Fatalf("reject-once: got %+v, want plain rejection", got)
	}
}

func TestDSHPermissionRestartNeeded(t *testing.T) {
	if !dshPermissionRestartNeeded("default", "plan") {
		t.Fatal("default -> plan must restart (sandbox preset changes)")
	}
	if !dshPermissionRestartNeeded("acceptEdits", "bypassPermissions") {
		t.Fatal("acceptEdits -> bypassPermissions must restart")
	}
	if dshPermissionRestartNeeded("default", "acceptEdits") {
		t.Fatal("default and acceptEdits share workspace-write+ask")
	}
}

type fakeDSHPermissionGate struct {
	behavior string
	err      error
	calls    int
	tool     string
	input    map[string]any
}

func (f *fakeDSHPermissionGate) Request(
	_ context.Context,
	_ int64, _ string, _ int64,
	_, toolName string, toolInput map[string]any,
) (string, error) {
	f.calls++
	f.tool = toolName
	f.input = toolInput
	return f.behavior, f.err
}

func newDSHPermTestSession(t *testing.T, mode string, gate PermissionGate) *WorkspaceSession {
	t.Helper()
	q := setupDispatchDB(t)
	ws, err := q.CreateWorkspace(context.Background(), store.CreateWorkspaceParams{
		Name:      "dsh-permission-test",
		Path:      t.TempDir(),
		Status:    "running",
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	setWorkspaceEnv(t, q, ws.ID, "NIUNIU_PERMISSION_MODE", mode)
	return &WorkspaceSession{
		workspaceID:    ws.ID,
		q:              q,
		ownerType:      "user",
		ownerID:        1,
		sessionId:      "dsh-session",
		permissionGate: gate,
	}
}

func TestDSHPermissionResolverPlanRejectsWritesWithoutGate(t *testing.T) {
	gate := &fakeDSHPermissionGate{behavior: "allow"}
	s := newDSHPermTestSession(t, "plan", gate)
	resolve := s.dshPermissionResolver()

	got, err := resolve(context.Background(), agentbackend.PermissionRequest{Title: "Edit"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Confirmed {
		t.Fatal("plan write must be rejected")
	}
	if gate.calls != 0 {
		t.Fatalf("plan write should not reach the gate; calls=%d", gate.calls)
	}

	got, err = resolve(context.Background(), agentbackend.PermissionRequest{Title: "Read"})
	if err != nil || !got.Confirmed {
		t.Fatalf("plan read: got %+v err=%v, want allow", got, err)
	}
	if gate.calls != 0 {
		t.Fatalf("plan read should not reach the gate; calls=%d", gate.calls)
	}
}

func TestDSHPermissionResolverAcceptEditsAutoAllowsEdits(t *testing.T) {
	gate := &fakeDSHPermissionGate{behavior: "deny"}
	s := newDSHPermTestSession(t, "acceptEdits", gate)
	resolve := s.dshPermissionResolver()

	got, err := resolve(context.Background(), agentbackend.PermissionRequest{Title: "Write"})
	if err != nil || !got.Confirmed {
		t.Fatalf("acceptEdits write: got %+v err=%v, want allow", got, err)
	}
	if gate.calls != 0 {
		t.Fatalf("acceptEdits edit should not reach the gate; calls=%d", gate.calls)
	}

	got, err = resolve(context.Background(), agentbackend.PermissionRequest{Title: "Bash"})
	if err != nil {
		t.Fatalf("resolve bash: %v", err)
	}
	if got.Confirmed {
		t.Fatal("acceptEdits bash should follow the gate (deny)")
	}
	if gate.calls != 1 || gate.tool != "Bash" {
		t.Fatalf("gate calls=%d tool=%q, want 1/Bash", gate.calls, gate.tool)
	}
}

func TestDSHPermissionResolverAllowlistAutoAllowsOnce(t *testing.T) {
	// The permission gate short-circuits an allowlist hit and returns "allow"
	// without a card; the resolver answers the ACP request with allow-once.
	gate := &fakeDSHPermissionGate{behavior: "allow"}
	s := newDSHPermTestSession(t, "default", gate)
	resolve := s.dshPermissionResolver()

	got, err := resolve(context.Background(), agentbackend.PermissionRequest{
		Title:     "Bash",
		ToolInput: map[string]any{"command": "git status"},
	})
	if err != nil || !got.Confirmed {
		t.Fatalf("allowlist hit: got %+v err=%v, want allow", got, err)
	}
	if gate.calls != 1 || gate.tool != "Bash" {
		t.Fatalf("gate calls=%d tool=%q, want 1/Bash", gate.calls, gate.tool)
	}
	if gate.input["command"] != "git status" {
		t.Fatalf("structured command not forwarded: %+v", gate.input)
	}
}

func TestDSHPermissionResolverTimeoutAndErrorsReject(t *testing.T) {
	for name, gate := range map[string]*fakeDSHPermissionGate{
		"timeout": {behavior: "timeout"},
		"deny":    {behavior: "deny"},
		"error":   {behavior: "", err: errors.New("gate unavailable")},
	} {
		s := newDSHPermTestSession(t, "default", gate)
		got, err := s.dshPermissionResolver()(context.Background(),
			agentbackend.PermissionRequest{Title: "Edit"})
		if err != nil {
			t.Fatalf("%s: resolve returned error: %v", name, err)
		}
		if got.Confirmed {
			t.Fatalf("%s: got allow, want reject", name)
		}
	}
}

func TestDSHPermissionResolverNeverModeFailsClosed(t *testing.T) {
	for _, mode := range []string{"bypassPermissions", "autohost"} {
		gate := &fakeDSHPermissionGate{behavior: "allow"}
		s := newDSHPermTestSession(t, mode, gate)
		got, err := s.dshPermissionResolver()(context.Background(),
			agentbackend.PermissionRequest{Title: "Edit"})
		if err != nil {
			t.Fatalf("%s: resolve: %v", mode, err)
		}
		if got.Confirmed {
			t.Fatalf("%s: never must not allow a host request", mode)
		}
		if gate.calls != 0 {
			t.Fatalf("%s: never should not reach the gate; calls=%d", mode, gate.calls)
		}
	}
}
