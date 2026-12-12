package service

import (
	"path/filepath"
	"testing"
)

func TestWorktreePathForRejectsTraversal(t *testing.T) {
	ws := t.TempDir()

	got, err := worktreePathFor(ws, "niuniu-main")
	if err != nil {
		t.Fatalf("valid worktree name rejected: %v", err)
	}
	if want := filepath.Join(ws, ".worktrees", "niuniu-main"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// Worktree directory names are single path segments. Separators (including
	// the Windows backslash, which URL-encoded route params can carry) and dot
	// entries would escape .worktrees.
	for _, name := range []string{
		"", ".", "..", "../x", `..\..\x`, "a/b", `a\b`, "/abs", `C:\x`,
	} {
		if _, err := worktreePathFor(ws, name); err == nil {
			t.Errorf("expected %q to be rejected", name)
		}
	}
}
