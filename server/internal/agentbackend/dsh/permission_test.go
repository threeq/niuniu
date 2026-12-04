package dsh

import (
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
)

func TestPermissionProfileMapping(t *testing.T) {
	cases := map[string][2]string{
		"plan":              {"read-only", "ask"},
		"default":           {"workspace-write", "ask"},
		"acceptEdits":       {"workspace-write", "ask"},
		"bypassPermissions": {"danger-full-access", "never"},
		"autohost":          {"danger-full-access", "never"},
	}
	for mode, want := range cases {
		got := PermissionProfile(mode)
		if got.Sandbox != want[0] || got.Approval != want[1] {
			t.Fatalf("%s: got %+v", mode, got)
		}
	}
}

func TestPermissionProfileUnknownFallsBackToSafe(t *testing.T) {
	for _, mode := range []string{"", "  ", "surprise"} {
		got := PermissionProfile(mode)
		if got.Sandbox != SandboxWorkspaceWrite || got.Approval != ApprovalAsk {
			t.Fatalf("%q: got %+v, want workspace-write+ask", mode, got)
		}
	}
}

func TestPlanModeRejectsWrites(t *testing.T) {
	for _, tool := range []string{"Edit", "Write", "MultiEdit", "Bash", "execute", "delete"} {
		got, auto := ResolvePermission("plan", tool, false)
		if !auto || got != OptionRejectOnce {
			t.Fatalf("plan/%s: got option=%q auto=%v, want reject-once auto", tool, got, auto)
		}
	}
}

func TestPlanModeAllowsReads(t *testing.T) {
	for _, tool := range []string{"Read", "Glob", "Grep", "LS", "search"} {
		got, auto := ResolvePermission("plan", tool, false)
		if !auto || got != OptionAllowOnce {
			t.Fatalf("plan/%s: got option=%q auto=%v, want allow-once auto", tool, got, auto)
		}
	}
}

func TestPlanModeAllowlistCannotBypassWriteReject(t *testing.T) {
	// An allowlist grant made in another mode must not punch through plan's
	// read-only boundary: the write is rejected before the allowlist is applied.
	got, auto := ResolvePermission("plan", "Edit", true)
	if !auto || got != OptionRejectOnce {
		t.Fatalf("allowlisted edit: got option=%q auto=%v, want reject-once", got, auto)
	}
}

func TestAcceptEditsOnlyAutoAllowsEdits(t *testing.T) {
	for _, tool := range []string{"Edit", "Write", "MultiEdit", "apply_patch"} {
		got, auto := ResolvePermission("acceptEdits", tool, false)
		if !auto || got != OptionAllowOnce {
			t.Fatalf("acceptEdits/%s: got option=%q auto=%v, want allow-once auto", tool, got, auto)
		}
	}
	for _, tool := range []string{"Bash", "WebFetch", "Delete"} {
		got, auto := ResolvePermission("acceptEdits", tool, false)
		if auto || got != "" {
			t.Fatalf("acceptEdits/%s: got option=%q auto=%v, want user prompt", tool, got, auto)
		}
	}
}

func TestDefaultModeAlwaysAsks(t *testing.T) {
	for _, tool := range []string{"Read", "Edit", "Bash"} {
		got, auto := ResolvePermission("default", tool, false)
		if auto || got != "" {
			t.Fatalf("default/%s: got option=%q auto=%v, want user prompt", tool, got, auto)
		}
	}
}

func TestNeverModeNeverAllows(t *testing.T) {
	for _, mode := range []string{"bypassPermissions", "autohost"} {
		got, auto := ResolvePermission(mode, "Edit", false)
		if !auto || got != OptionRejectOnce {
			t.Fatalf("%s: got option=%q auto=%v, want reject-once auto", mode, got, auto)
		}
	}
	// A never decision is not overridable by the allowlist.
	if got := MapPermissionDecision(DecisionNever, true); got != OptionRejectOnce {
		t.Fatalf("never+allowlist: got %q, want reject-once", got)
	}
}

func TestMapPermissionDecisionAllowsOnlyExplicitAllow(t *testing.T) {
	tests := []struct {
		decision       string
		allowlistMatch bool
		want           string
	}{
		{DecisionAllow, false, OptionAllowOnce},
		{DecisionAllow, true, OptionAllowOnce},
		{DecisionDeny, false, OptionRejectOnce},
		{DecisionReject, false, OptionRejectOnce},
		{DecisionCancel, false, OptionRejectOnce},
		{DecisionTimeout, false, OptionRejectOnce},
		{DecisionNever, false, OptionRejectOnce},
		{"unknown", false, OptionRejectOnce},
	}
	for _, tc := range tests {
		if got := MapPermissionDecision(tc.decision, tc.allowlistMatch); got != tc.want {
			t.Fatalf("decision=%q allowlist=%v: got %q, want %q",
				tc.decision, tc.allowlistMatch, got, tc.want)
		}
	}
}

func TestAllowlistMatchAutoAllowsOnce(t *testing.T) {
	for _, mode := range []string{"default", "acceptEdits"} {
		got, auto := ResolvePermission(mode, "Bash", true)
		if !auto || got != OptionAllowOnce {
			t.Fatalf("%s: got option=%q auto=%v, want allow-once auto", mode, got, auto)
		}
	}
	if got := MapPermissionDecision(DecisionAllow, true); got != OptionAllowOnce {
		t.Fatalf("allowlist: got %q, want allow-once", got)
	}
}

func TestPermissionTimeoutRejects(t *testing.T) {
	// The permission gate resolves a timeout as behavior "deny" (with no error),
	// and the host maps every non-allow result to reject-once.
	if got := MapPermissionBehavior("deny", nil); got != OptionRejectOnce {
		t.Fatalf("deny: got %q, want reject-once", got)
	}
	if got := MapPermissionBehavior("timeout", nil); got != OptionRejectOnce {
		t.Fatalf("timeout: got %q, want reject-once", got)
	}
	if got := MapPermissionBehavior("", errors.New("gate closed")); got != OptionRejectOnce {
		t.Fatalf("error: got %q, want reject-once", got)
	}
}

func TestMapPermissionBehaviorAllow(t *testing.T) {
	for _, behavior := range []string{"allow", "ALLOW", " allowed ", "approved"} {
		if got := MapPermissionBehavior(behavior, nil); got != OptionAllowOnce {
			t.Fatalf("%q: got %q, want allow-once", behavior, got)
		}
	}
}

func TestPermissionProfileChanged(t *testing.T) {
	if PermissionProfileChanged("default", "acceptEdits") {
		t.Fatal("default and acceptEdits share workspace-write+ask; no restart needed")
	}
	if !PermissionProfileChanged("default", "plan") {
		t.Fatal("default -> plan changes the sandbox; restart required")
	}
	if !PermissionProfileChanged("acceptEdits", "bypassPermissions") {
		t.Fatal("acceptEdits -> bypassPermissions changes sandbox+approval; restart required")
	}
	if PermissionProfileChanged("bypassPermissions", "autohost") {
		t.Fatal("bypassPermissions and autohost share danger-full-access+never")
	}
}

func TestPermissionRequestToolName(t *testing.T) {
	if got := PermissionRequestToolName(agentbackend.PermissionRequest{Title: "Edit"}); got != "Edit" {
		t.Fatalf("title: got %q", got)
	}
	if got := PermissionRequestToolName(agentbackend.PermissionRequest{Method: "confirm"}); got != "confirm" {
		t.Fatalf("method fallback: got %q", got)
	}
}

func TestToolClassification(t *testing.T) {
	for _, tool := range []string{"Edit", "Write", "apply_patch", "MultiEdit"} {
		if !IsEditTool(tool) {
			t.Fatalf("%q should be edit-class", tool)
		}
	}
	for _, tool := range []string{"Bash", "execute", "delete", "rm"} {
		if !IsWriteTool(tool) {
			t.Fatalf("%q should be write-class", tool)
		}
	}
	for _, tool := range []string{"Read", "Glob", "Grep", "LS"} {
		if !IsReadOnlyTool(tool) || IsWriteTool(tool) {
			t.Fatalf("%q should be read-only", tool)
		}
	}
}
