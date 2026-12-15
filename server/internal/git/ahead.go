package git

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// AheadCount returns the number of commits on currentBranch that are not on targetBranch.
// Returns 0 if either branch does not exist.
func AheadCount(repoPath, targetBranch, currentBranch string) (int, error) {
	return revListCount(repoPath, "--count", targetBranch+".."+currentBranch)
}

// AheadCountNoMerges returns the number of non-merge commits on currentBranch
// that are not on targetBranch. A sync merge (merging targetBranch back into
// currentBranch) adds a commit to the range without adding any work of its own,
// so counting it would show an ahead badge while the worktree diff is empty.
func AheadCountNoMerges(repoPath, targetBranch, currentBranch string) (int, error) {
	return revListCount(repoPath, "--count", "--no-merges", targetBranch+".."+currentBranch)
}

func revListCount(repoPath string, args ...string) (int, error) {
	cmdArgs := append([]string{"-C", repoPath, "rev-list"}, args...)
	cmd := exec.Command("git", cmdArgs...)
	out, err := cmd.Output()
	if err != nil {
		// Branch may not exist; treat as 0
		return 0, nil
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("parse ahead count: %w", err)
	}
	return count, nil
}

// HasDiffFromBase reports whether branch still has tree changes not present in
// baseBranch, using the three-dot baseBranch...branch comparison (merge-base
// to branch tip). This is the actual diff truth: commits that only sync base
// into the branch, or commits whose changes were already squashed/cherry-picked
// into base, yield no diff even though the commit graph says the branch is
// ahead.
func HasDiffFromBase(repoPath, baseBranch, branch string) (bool, error) {
	cmd := exec.Command("git", "-C", repoPath, "diff", "--quiet", baseBranch+"..."+branch)
	err := cmd.Run()
	if err == nil {
		return false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	return false, fmt.Errorf("git diff %s...%s: %w", baseBranch, branch, err)
}

// BaseAheadCount returns the number of commits branch has ahead of baseBranch,
// gated by the actual tree diff (HasDiffFromBase). When the branch has no diff
// to base the count is 0 regardless of commit history (sync merge, or changes
// already squashed/cherry-picked into base). When the diff is non-empty but no
// non-merge commit carries it (a conflict-resolution merge), falls back to the
// full commit count so the badge never contradicts the files view.
func BaseAheadCount(repoPath, baseBranch, branch string) (int, error) {
	hasDiff, err := HasDiffFromBase(repoPath, baseBranch, branch)
	if err != nil {
		return 0, err
	}
	if !hasDiff {
		return 0, nil
	}
	count, err := AheadCountNoMerges(repoPath, baseBranch, branch)
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return AheadCount(repoPath, baseBranch, branch)
	}
	return count, nil
}

// BaseAheadCommits returns the commit list backing BaseAheadCount: empty when
// the branch has no diff to base, non-merge commits when present, and the full
// list (including merge commits) when only a merge commit carries the diff.
func BaseAheadCommits(repoPath, baseBranch, branch string) ([]LogEntry, error) {
	hasDiff, err := HasDiffFromBase(repoPath, baseBranch, branch)
	if err != nil {
		return nil, err
	}
	if !hasDiff {
		return []LogEntry{}, nil
	}
	entries, err := LogRangeNoMerges(repoPath, baseBranch+".."+branch)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return LogRange(repoPath, baseBranch+".."+branch)
	}
	return entries, nil
}

// DetectDefaultBranch returns the default branch name for a repository.
// Checks for "master" first, then "main". Falls back to "main" if neither exists.
func DetectDefaultBranch(repoPath string) string {
	for _, branch := range []string{"master", "main"} {
		cmd := exec.Command("git", "-C", repoPath, "rev-parse", "--verify", "refs/heads/"+branch)
		if err := cmd.Run(); err == nil {
			return branch
		}
	}
	return "main"
}
