package agentproxy

import (
	"testing"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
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
