package git

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestAheadCountNoMerges distinguishes real branch work from a sync merge that
// only pulls the base branch back in: the latter is counted by AheadCount (and
// has an empty diff against the merge-base) but must not count as ahead work.
func TestAheadCountNoMerges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	dir := t.TempDir()
	runGit(t, "", "init", "-q", "-b", "main", dir)
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "test")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(dir, "a.txt"), "base\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "init")

	runGit(t, dir, "branch", "feat")
	runGit(t, dir, "checkout", "-q", "main")
	writeFile(t, filepath.Join(dir, "b.txt"), "main work\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "main work")
	runGit(t, dir, "checkout", "-q", "feat")
	runGit(t, dir, "merge", "--no-ff", "-m", "sync main", "main")

	ahead, err := AheadCount(dir, "main", "feat")
	if err != nil {
		t.Fatalf("AheadCount: %v", err)
	}
	if ahead != 1 {
		t.Fatalf("AheadCount = %d, want 1 (the merge commit itself)", ahead)
	}
	noMerges, err := AheadCountNoMerges(dir, "main", "feat")
	if err != nil {
		t.Fatalf("AheadCountNoMerges: %v", err)
	}
	if noMerges != 0 {
		t.Fatalf("AheadCountNoMerges = %d, want 0 for a sync merge with no work", noMerges)
	}
	all, err := LogRange(dir, "main..feat")
	if err != nil {
		t.Fatalf("LogRange: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("LogRange returned %d commits, want 1 (the merge commit): %+v", len(all), all)
	}
	filtered, err := LogRangeNoMerges(dir, "main..feat")
	if err != nil {
		t.Fatalf("LogRangeNoMerges: %v", err)
	}
	if len(filtered) != 0 {
		t.Fatalf("LogRangeNoMerges returned %d commits, want 0: %+v", len(filtered), filtered)
	}

	// A real feature commit on the branch still counts and stays listed.
	writeFile(t, filepath.Join(dir, "c.txt"), "feature work\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "feature work")

	noMerges, err = AheadCountNoMerges(dir, "main", "feat")
	if err != nil {
		t.Fatalf("AheadCountNoMerges after feature commit: %v", err)
	}
	if noMerges != 1 {
		t.Fatalf("AheadCountNoMerges = %d, want 1 (the feature commit)", noMerges)
	}
	filtered, err = LogRangeNoMerges(dir, "main..feat")
	if err != nil {
		t.Fatalf("LogRangeNoMerges after feature commit: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Message != "feature work" {
		t.Fatalf("LogRangeNoMerges = %+v, want only the feature commit", filtered)
	}
}
