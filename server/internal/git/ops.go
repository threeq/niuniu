package git

import (
	"fmt"
	"os"
	"os/exec"
	stdpath "path"
	"path/filepath"
	"strings"
)

// FileStatus represents the status of a file in the working tree.
type FileStatus struct {
	Path   string `json:"path"`
	Status string `json:"status"` // M, A, D, ??, etc.
}

// LogEntry represents a single commit log entry.
type LogEntry struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Message string `json:"message"`
}

// WorktreeChangeStatus represents change details for a worktree.
type WorktreeChangeStatus struct {
	WorktreePath       string       `json:"worktree_path"`
	RepoName           string       `json:"repo_name"`
	Branch             string       `json:"branch"`
	BaseBranch         string       `json:"base_branch"`
	UnstagedFiles      []FileStatus `json:"unstaged_files"`
	StagedFiles        []FileStatus `json:"staged_files"`
	AheadCount         int          `json:"ahead_count"`
	AheadCommits       []LogEntry   `json:"ahead_commits"`
	AheadOfBaseCount   int          `json:"ahead_of_base_count"`
	AheadOfBaseCommits []LogEntry   `json:"ahead_of_base_commits"`
	HasMergeConflict   bool         `json:"has_merge_conflict"`
	UnmergedFiles      []FileStatus `json:"unmerged_files"`
}

// Status returns the status of files in the working tree.
func Status(worktreePath string) ([]FileStatus, error) {
	cmd := exec.Command("git", "-C", worktreePath, "status", "--porcelain")
	// Ensure UTF-8 output on all platforms
	cmd.Env = append(os.Environ(), "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}

	output := strings.TrimRight(string(out), " \r\n")
	if output == "" {
		return []FileStatus{}, nil
	}

	lines := strings.Split(output, "\n")
	statuses := make([]FileStatus, 0, len(lines))

	for _, line := range lines {
		if len(line) < 3 {
			continue
		}

		// Status format: "XY PATH" where XY is the status code
		status := strings.TrimSpace(line[:2])
		path := strings.TrimSpace(line[3:])
		// Decode quoted paths (git uses C-style quoting for non-ASCII filenames on Windows)
		path = decodeQuotedPath(path)

		statuses = append(statuses, FileStatus{
			Path:   path,
			Status: status,
		})
	}

	return statuses, nil
}

// decodeQuotedPath decodes git's C-style quoted path (used for non-ASCII filenames on Windows)
func decodeQuotedPath(path string) string {
	// Git uses C-style quoting for paths with non-ASCII or special characters:
	// - Wrapped in double quotes
	// - Backslash escapes for special chars: \a, \b, \f, \n, \r, \t, \v, \\
	// - Octal escapes for bytes: \NNN (three digits)
	// - \uNNNN for Unicode code points (in newer git versions)

	if !strings.HasPrefix(path, "\"") || !strings.HasSuffix(path, "\"") {
		return path
	}

	// Strip the outer quotes
	path = path[1 : len(path)-1]
	result := make([]byte, 0, len(path))
	i := 0

	for i < len(path) {
		if path[i] == '\\' && i+1 < len(path) {
			next := path[i+1]
			switch next {
			case 'a':
				result = append(result, '\a')
				i += 2
			case 'b':
				result = append(result, '\b')
				i += 2
			case 'f':
				result = append(result, '\f')
				i += 2
			case 'n':
				result = append(result, '\n')
				i += 2
			case 'r':
				result = append(result, '\r')
				i += 2
			case 't':
				result = append(result, '\t')
				i += 2
			case 'v':
				result = append(result, '\v')
				i += 2
			case '\\':
				result = append(result, '\\')
				i += 2
			case 'u', 'U': // Unicode escapes
				if next == 'u' && i+4 < len(path) {
					// \uNNNN (4 hex digits)
					val := parseHex(path[i+2 : i+6])
					if val > 0 {
						result = appendRune(result, rune(val))
					}
					i += 6
				} else if next == 'U' && i+8 < len(path) {
					// \UNNNNNNNN (8 hex digits)
					val := parseHex(path[i+2 : i+10])
					if val > 0 {
						result = appendRune(result, rune(val))
					}
					i += 10
				} else {
					result = append(result, path[i])
					i++
				}
			default:
				// Octal escape \NNN (1-3 digits)
				if next >= '0' && next <= '7' {
					j := i + 2
					for j < i+4 && j < len(path) && path[j] >= '0' && path[j] <= '7' {
						j++
					}
					val := parseOctal(path[i+1 : j])
					result = append(result, val)
					i = j
				} else {
					result = append(result, path[i])
					i++
				}
			}
		} else {
			result = append(result, path[i])
			i++
		}
	}

	return string(result)
}

func parseOctal(s string) byte {
	var val byte
	for _, c := range s {
		val = val*8 + byte(c-'0')
	}
	return val
}

func parseHex(s string) rune {
	var val rune
	for _, c := range s {
		if c >= '0' && c <= '9' {
			val = val*16 + rune(c-'0')
		} else if c >= 'a' && c <= 'f' {
			val = val*16 + rune(c-'a'+10)
		} else if c >= 'A' && c <= 'F' {
			val = val*16 + rune(c-'A'+10)
		}
	}
	return val
}

func appendRune(b []byte, r rune) []byte {
	// Encode rune as UTF-8
	if r < 0x80 {
		return append(b, byte(r))
	} else if r < 0x800 {
		return append(b, byte(0xC0|r>>6), byte(0x80|(r&0x3F)))
	} else if r < 0x10000 {
		return append(b, byte(0xE0|r>>12), byte(0x80|(r>>6&0x3F)), byte(0x80|(r&0x3F)))
	} else {
		return append(b, byte(0xF0|r>>18), byte(0x80|(r>>12&0x3F)), byte(0x80|(r>>6&0x3F)), byte(0x80|(r&0x3F)))
	}
}

// Log returns commit history for the repository.
func Log(worktreePath string, limit int) ([]LogEntry, error) {
	args := []string{"-C", worktreePath, "log", "--format=%H|%an|%ai|%s"}
	if limit > 0 {
		args = append(args, "-n", fmt.Sprintf("%d", limit))
	}

	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}

	output := strings.TrimSpace(string(out))
	if output == "" {
		return []LogEntry{}, nil
	}

	lines := strings.Split(output, "\n")
	entries := make([]LogEntry, 0, len(lines))

	for _, line := range lines {
		parts := strings.SplitN(line, "|", 4)
		if len(parts) != 4 {
			continue
		}

		entries = append(entries, LogEntry{
			Hash:    parts[0],
			Author:  parts[1],
			Date:    parts[2],
			Message: parts[3],
		})
	}

	return entries, nil
}

// FileLogEntry is one commit that touched a specific file. PathAtCommit is the
// name the file had in that commit, which differs from the caller's path once
// `--follow` walks past a rename — a diff request for the *current* name at an
// older commit would come back empty, so the caller must use this instead.
type FileLogEntry struct {
	Hash         string `json:"hash"`
	Author       string `json:"author"`
	Date         string `json:"date"`
	Message      string `json:"message"`
	PathAtCommit string `json:"path_at_commit"`
}

// FileLog returns the commit history of a single file, following renames.
//
// A file that no longer exists still has history, so the path is NOT required
// to be present on disk — only to be repo-relative.
func FileLog(repoPath, filePath string, limit int) ([]FileLogEntry, error) {
	rel, err := cleanRepoRelPath(filePath)
	if err != nil {
		return nil, err
	}

	// A NUL prefix marks commit-header lines so they can never be confused with
	// a filename emitted by --name-only (a filename may legitimately contain
	// '|', but not NUL).
	args := []string{"-C", repoPath, "log", "--follow", "--name-only", "--format=%x00%H|%an|%ai|%s"}
	if limit > 0 {
		args = append(args, "-n", fmt.Sprintf("%d", limit))
	}
	args = append(args, "--", rel)

	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log --follow %s: %w", rel, err)
	}

	entries := make([]FileLogEntry, 0)
	var cur *FileLogEntry
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "\x00") {
			// Flush the previous commit before starting the next one.
			if cur != nil {
				entries = append(entries, *cur)
			}
			cur = nil
			parts := strings.SplitN(strings.TrimPrefix(line, "\x00"), "|", 4)
			if len(parts) != 4 {
				continue
			}
			cur = &FileLogEntry{
				Hash:    parts[0],
				Author:  parts[1],
				Date:    parts[2],
				Message: parts[3],
				// Default to the requested path; overwritten by the --name-only
				// line below when the file went by another name back then.
				PathAtCommit: rel,
			}
			continue
		}
		if cur == nil || line == "" {
			continue
		}
		// First filename after the header is this commit's name for the file.
		cur.PathAtCommit = line
	}
	if cur != nil {
		entries = append(entries, *cur)
	}

	return entries, nil
}

// cleanRepoRelPath collapses a caller-supplied path to a repo-relative form and
// rejects traversal. It is purely lexical — it never touches the filesystem, so
// it also works for paths that exist only in history.
func cleanRepoRelPath(filePath string) (string, error) {
	// Normalise separators first so a Windows-style path is handled too.
	unified := strings.ReplaceAll(filePath, "\\", "/")

	// Reject traversal outright rather than clamping into the repo. Anchoring at
	// "/" would rewrite "../other.txt" to "other.txt" — safe from escape, but it
	// would answer with a DIFFERENT file's history than the caller asked for.
	// For a history view that silent substitution is worse than an error.
	for _, seg := range strings.Split(unified, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path escape attempt detected: %q", filePath)
		}
	}

	rel := strings.TrimPrefix(stdpath.Clean("/"+unified), "/")
	if rel == "" || rel == "." {
		return "", fmt.Errorf("invalid path: %q", filePath)
	}
	return rel, nil
}

// FileDiffAtCommit returns the structured diff a single commit introduced to one
// file. Backs "what did this commit change here" in the history view, and feeds
// the same DiffViewer component as workspace diffs — so the frontend never has
// to parse a unified patch itself.
func FileDiffAtCommit(repoPath, commitHash, filePath string) (*FileDiff, error) {
	rel, err := cleanRepoRelPath(filePath)
	if err != nil {
		return nil, err
	}
	if err := validateCommitish(commitHash); err != nil {
		return nil, err
	}

	all, err := CommitDiff(repoPath, commitHash)
	if err != nil {
		return nil, err
	}
	for _, fd := range all {
		// Match on either current or old name — the FileLog entry gives the
		// path as it was at that commit, so Path == rel for most entries, and
		// OldPath == rel when the file was renamed INTO its current name right
		// at that commit.
		if fd.Path == rel || fd.OldPath == rel {
			return &fd, nil
		}
	}
	return nil, fmt.Errorf("file %q not found in commit %s", filePath, commitHash)
}

// validateCommitish rejects anything that is not a plausible git object name, so
// a caller-supplied value can never be mistaken for a flag. Accepts hex SHAs and
// ordinary ref names.
func validateCommitish(s string) error {
	if s == "" {
		return fmt.Errorf("empty commit-ish")
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid commit-ish: %q", s)
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_', r == '-', r == '.', r == '/', r == '^', r == '~':
		default:
			return fmt.Errorf("invalid commit-ish: %q", s)
		}
	}
	return nil
}

// LogRange returns commit history between two refs (e.g., "main..feature").
func LogRange(worktreePath string, rangeExpr string) ([]LogEntry, error) {
	return logRange(worktreePath, rangeExpr)
}

// LogRangeNoMerges is LogRange without merge commits. Paired with
// AheadCountNoMerges so the commit list matches the sidebar ahead badge and a
// sync merge with no work of its own does not appear as an unmerged commit.
func LogRangeNoMerges(worktreePath string, rangeExpr string) ([]LogEntry, error) {
	return logRange(worktreePath, rangeExpr, "--no-merges")
}

func logRange(worktreePath string, rangeExpr string, extraArgs ...string) ([]LogEntry, error) {
	args := append([]string{"-C", worktreePath, "log", "--format=%H|%an|%ai|%s"}, extraArgs...)
	args = append(args, rangeExpr)

	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log %s: %w", rangeExpr, err)
	}

	output := strings.TrimSpace(string(out))
	if output == "" {
		return []LogEntry{}, nil
	}

	lines := strings.Split(output, "\n")
	entries := make([]LogEntry, 0, len(lines))

	for _, line := range lines {
		parts := strings.SplitN(line, "|", 4)
		if len(parts) != 4 {
			continue
		}

		entries = append(entries, LogEntry{
			Hash:    parts[0],
			Author:  parts[1],
			Date:    parts[2],
			Message: parts[3],
		})
	}

	return entries, nil
}

// WorktreeChangeCheck collects change details for a worktree.
func WorktreeChangeCheck(worktreePath, repoName, branch, baseBranch string) WorktreeChangeStatus {
	status := WorktreeChangeStatus{
		WorktreePath:       worktreePath,
		RepoName:           repoName,
		Branch:             branch,
		BaseBranch:         baseBranch,
		UnstagedFiles:      []FileStatus{},
		StagedFiles:        []FileStatus{},
		UnmergedFiles:      []FileStatus{},
		AheadCommits:       []LogEntry{},
		AheadOfBaseCommits: []LogEntry{},
	}

	// Get porcelain status — parse raw output directly instead of using Status()
	// because Status() applies TrimSpace which collapses " M" and "M " both to "M",
	// losing the XY column distinction needed to classify staged vs unstaged.
	cmd := exec.Command("git", "-C", worktreePath, "status", "--porcelain")
	cmd.Env = append(os.Environ(), "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8")
	out, _ := cmd.Output()
	lines := strings.Split(strings.TrimRight(string(out), " \r\n"), "\n")
	for _, line := range lines {
		if len(line) < 3 {
			continue
		}
		xy := line[:2]
		x := xy[0] // index (staged)
		y := xy[1] // worktree (unstaged)
		path := strings.TrimSpace(line[3:])
		path = decodeQuotedPath(path)

		fs := FileStatus{Path: path, Status: xy}

		// Check for merge conflicts
		isUnmerged := (x == 'U' || y == 'U') || xy == "AA" || xy == "DD" || xy == "AU" || xy == "UA" || xy == "DU" || xy == "UD"
		if isUnmerged {
			status.HasMergeConflict = true
			status.UnmergedFiles = append(status.UnmergedFiles, fs)
			continue
		}

		// Staged: X is non-space and non-'?'
		if x != ' ' && x != '?' {
			status.StagedFiles = append(status.StagedFiles, fs)
		}

		// Unstaged: Y is non-space and non-'?'
		if y != ' ' && y != '?' {
			status.UnstagedFiles = append(status.UnstagedFiles, fs)
		}

		// Untracked: status is "??"
		if xy == "??" {
			status.UnstagedFiles = append(status.UnstagedFiles, fs)
		}
	}

	// Commits ahead of remote
	aheadRemote, _ := AheadCount(worktreePath, "origin/"+branch, branch)
	status.AheadCount = aheadRemote
	if aheadRemote > 0 {
		commits, _ := LogRange(worktreePath, "origin/"+branch+".."+branch)
		status.AheadCommits = commits
	}

	// Commits ahead of base branch (not merged to base)
	if baseBranch != "" && baseBranch != branch {
		aheadBase, _ := AheadCountNoMerges(worktreePath, baseBranch, branch)
		status.AheadOfBaseCount = aheadBase
		if aheadBase > 0 {
			commits, _ := LogRangeNoMerges(worktreePath, baseBranch+".."+branch)
			status.AheadOfBaseCommits = commits
		}
	}

	return status
}

// WorktreeHasChanges returns true if the WorktreeChangeStatus has any changes.
func WorktreeHasChanges(s WorktreeChangeStatus) bool {
	return len(s.UnstagedFiles) > 0 ||
		len(s.StagedFiles) > 0 ||
		s.AheadCount > 0 ||
		s.AheadOfBaseCount > 0 ||
		s.HasMergeConflict
}

// DiscardAll discards all staged and unstaged changes, and removes untracked files.
func DiscardAll(worktreePath string) error {
	// Unstage all staged changes first
	resetCmd := exec.Command("git", "-C", worktreePath, "reset", "HEAD")
	resetCmd.CombinedOutput() // ignore error (fails if no commits yet)

	checkoutCmd := exec.Command("git", "-C", worktreePath, "checkout", "--", ".")
	if out, err := checkoutCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git checkout: %s: %w", strings.TrimSpace(string(out)), err)
	}
	cleanCmd := exec.Command("git", "-C", worktreePath, "clean", "-fd")
	if out, err := cleanCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git clean: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// DiscardFile discards changes for a single file. For untracked files, deletes them.
func DiscardFile(worktreePath, filePath string) error {
	absWorktree, err := filepath.Abs(worktreePath)
	if err != nil {
		return fmt.Errorf("resolve worktree path: %w", err)
	}
	absPath := filepath.Clean(filepath.Join(absWorktree, filePath))
	if !strings.HasPrefix(absPath, absWorktree+string(filepath.Separator)) && absPath != absWorktree {
		return fmt.Errorf("path traversal denied")
	}

	// Try git checkout first (works for tracked files)
	cmd := exec.Command("git", "-C", worktreePath, "checkout", "--", filePath)
	if _, err := cmd.CombinedOutput(); err != nil {
		// If checkout fails, it might be an untracked file — remove it
		if _, statErr := os.Stat(absPath); statErr == nil {
			return os.Remove(absPath)
		}
		return fmt.Errorf("git checkout file: %w", err)
	}
	return nil
}

// CommitAll stages all changes and creates a commit with the given message.
func CommitAll(worktreePath, message string) error {
	// Stage all changes
	addCmd := exec.Command("git", "-C", worktreePath, "add", "-A")
	if out, err := addCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git add: %s: %w", strings.TrimSpace(string(out)), err)
	}

	// Create commit
	commitCmd := exec.Command("git", "-C", worktreePath, "commit", "-m", message)
	if out, err := commitCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git commit: %s: %w", strings.TrimSpace(string(out)), err)
	}

	return nil
}

// withExtraEnv attaches per-operation environment entries (credential helper /
// GIT_SSH_COMMAND assembled by the caller) to a git command. A no-op when the
// caller has no auth to inject, so unauthenticated remotes keep working.
func withExtraEnv(cmd *exec.Cmd, extraEnv []string) *exec.Cmd {
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	return cmd
}

// Pull fetches and merges changes from the remote repository.
func Pull(worktreePath string) error { return PullEnv(worktreePath, nil) }

// PullEnv is Pull with extra environment (credential helper / SSH command).
func PullEnv(worktreePath string, extraEnv []string) error {
	cmd := withExtraEnv(exec.Command("git", "-C", worktreePath, "pull"), extraEnv)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git pull: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// Push pushes local changes to the remote repository.
func Push(worktreePath string) error { return PushEnv(worktreePath, nil) }

// PushEnv is Push with extra environment (credential helper / SSH command).
func PushEnv(worktreePath string, extraEnv []string) error {
	cmd := withExtraEnv(exec.Command("git", "-C", worktreePath, "push"), extraEnv)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git push: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// upstreamRemote returns the remote the branch tracks, falling back to origin.
func upstreamRemote(repoPath, branch string) string {
	out, err := exec.Command("git", "-C", repoPath, "config", "--get", "branch."+branch+".remote").Output()
	if err == nil {
		if r := strings.TrimSpace(string(out)); r != "" {
			return r
		}
	}
	return "origin"
}

// PullBranch pulls the named local branch. When it is the checked-out branch
// this is a normal merge pull; otherwise the local ref is fast-forwarded via
// fetch, which (like a pull on a clean tree) refuses non-fast-forward updates.
func PullBranch(repoPath, branch string) error {
	return PullBranchEnv(repoPath, branch, nil)
}

// PullBranchEnv is PullBranch with extra environment (credential helper / SSH
// command) applied to whichever git command ends up running.
func PullBranchEnv(repoPath, branch string, extraEnv []string) error {
	current, err := CurrentBranch(repoPath)
	if err != nil {
		return err
	}
	if current == branch {
		return PullEnv(repoPath, extraEnv)
	}
	remote := upstreamRemote(repoPath, branch)
	ref := "refs/heads/" + branch
	cmd := withExtraEnv(exec.Command("git", "-C", repoPath, "fetch", remote, ref+":"+ref), extraEnv)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git fetch %s %s: %s: %w", remote, branch, strings.TrimSpace(string(out)), err)
	}
	return nil
}

// PushBranch pushes the named local branch to its upstream remote (origin when
// the branch has no upstream). The checked-out branch uses a plain git push so
// a configured push refspec is honored.
func PushBranch(repoPath, branch string) error {
	return PushBranchEnv(repoPath, branch, nil)
}

// PushBranchEnv is PushBranch with extra environment (credential helper / SSH
// command) applied to whichever git command ends up running.
func PushBranchEnv(repoPath, branch string, extraEnv []string) error {
	current, err := CurrentBranch(repoPath)
	if err != nil {
		return err
	}
	if current == branch {
		return PushEnv(repoPath, extraEnv)
	}
	remote := upstreamRemote(repoPath, branch)
	ref := "refs/heads/" + branch
	cmd := withExtraEnv(exec.Command("git", "-C", repoPath, "push", remote, ref+":"+ref), extraEnv)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git push %s %s: %s: %w", remote, branch, strings.TrimSpace(string(out)), err)
	}
	return nil
}

// GetCommitCount returns the total number of commits in the repository.
func GetCommitCount(repoPath string) (int, error) {
	cmd := exec.Command("git", "-C", repoPath, "rev-list", "--count", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("git rev-list count: %w", err)
	}
	var count int
	fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &count)
	return count, nil
}

// GetContributorCount returns the number of unique contributors.
func GetContributorCount(repoPath string) (int, error) {
	cmd := exec.Command("git", "-C", repoPath, "shortlog", "-sn", "--no-merges")
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("git shortlog: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	count := 0
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count, nil
}

// GetLastCommitDate returns the date of the most recent commit.
func GetLastCommitDate(repoPath string) (string, error) {
	cmd := exec.Command("git", "-C", repoPath, "log", "-1", "--format=%ai")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git log: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Fetch fetches remote branches without merging.
func Fetch(worktreePath string) error {
	cmd := exec.Command("git", "-C", worktreePath, "fetch", "--all")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git fetch: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// Merge merges the source branch into the target branch without switching branches.
// Strategy: fast-forward if possible, otherwise create a merge commit using
// git merge-tree (requires Git 2.38+) to avoid branch checkout in worktrees.
//
// The resulting merge commit (when one is needed) is authored with the ambient
// repo/global git config. Use MergeAs to attribute it to a specific niuniu user.
func Merge(worktreePath, sourceBranch, targetBranch string) error {
	return MergeAs(worktreePath, sourceBranch, targetBranch, Identity{})
}

// MergeConflictError reports a merge that git could not complete without
// conflict resolution. Files carries the conflicted paths parsed from the
// merge-tree --write-tree output (its ls-files -u style section lists one
// entry per conflicted path per stage, so paths are de-duplicated here).
// Callers may errors.As into it to surface a structured conflict (spec
// 2026-09-28 §4); Error() renders the same "conflicts detected" message the
// plain error path has always produced, so existing log/error handling and
// string-matching callers are unaffected.
type MergeConflictError struct {
	Source string
	Target string
	// Output is the raw merge-tree output (conflicted-file entries plus
	// informational CONFLICT lines), preserved for logs and debugging.
	Output string
	// Files lists the conflicted paths, de-duplicated in first-seen order.
	Files []string
}

func (e *MergeConflictError) Error() string {
	return fmt.Sprintf("merge %s into %s: conflicts detected:\n%s", e.Source, e.Target, e.Output)
}

// parseMergeTreeConflicts extracts the conflicted paths from merge-tree
// --write-tree output. Its conflicted-file section lists entries in the
// `git ls-files -u` shape — "<mode> <object> <stage>\t<path>" — one line per
// stage of each conflict, followed by a blank line and human-readable
// "CONFLICT (...)" informational messages. Matching the entry shape (rather
// than parsing the prose) keeps the parse reliable across conflict kinds;
// stages collapse into one path, first-seen order preserved.
func parseMergeTreeConflicts(output string) []string {
	var files []string
	seen := map[string]struct{}{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		mode, rest, ok := strings.Cut(line, " ")
		if !ok || len(mode) != 6 {
			continue
		}
		isOctal := true
		for _, r := range mode {
			if r < '0' || r > '7' {
				isOctal = false
				break
			}
		}
		if !isOctal {
			continue
		}
		// rest = "<object> <stage>\t<path>"
		obj, rest2, ok := strings.Cut(rest, " ")
		if !ok || len(obj) != 40 {
			continue
		}
		hexOK := true
		for _, r := range obj {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				hexOK = false
				break
			}
		}
		if !hexOK {
			continue
		}
		stage, path, ok := strings.Cut(rest2, "\t")
		if !ok || stage == "" {
			continue
		}
		stageOK := true
		for _, r := range stage {
			if r < '0' || r > '9' {
				stageOK = false
				break
			}
		}
		if !stageOK || path == "" {
			continue
		}
		if _, dup := seen[path]; dup {
			continue
		}
		seen[path] = struct{}{}
		files = append(files, path)
	}
	return files
}

// MergeAs is Merge with explicit author/committer attribution for the merge
// commit. A zero id falls through to repo-local then OS-global git config.
//
// Note the asymmetry with CommitAs: a fast-forward merge creates no commit at
// all, so id is simply unused on that path — there is nothing to attribute.
//
// A conflicted merge returns a *MergeConflictError (errors.As-able) carrying
// the conflicted file list; Error() keeps the historical message shape.
func MergeAs(worktreePath, sourceBranch, targetBranch string, id Identity) error {
	if err := validateIdentity(id); err != nil {
		return err
	}
	// Resolve both branches to commit hashes
	sourceHash, err := resolveRef(worktreePath, sourceBranch)
	if err != nil {
		return fmt.Errorf("merge %s into %s: cannot resolve source: %w", sourceBranch, targetBranch, err)
	}
	targetHash, err := resolveRef(worktreePath, targetBranch)
	if err != nil {
		return fmt.Errorf("merge %s into %s: cannot resolve target: %w", sourceBranch, targetBranch, err)
	}

	// Already up-to-date?
	if sourceHash == targetHash {
		return nil
	}

	// Try fast-forward: target must be an ancestor of source
	isAncestor := exec.Command("git", "-C", worktreePath, "merge-base", "--is-ancestor", targetHash, sourceHash)
	if isAncestor.Run() == nil {
		// Fast-forward: just move the target ref
		return updateBranchRef(worktreePath, targetBranch, sourceHash, sourceBranch)
	}

	// Not fast-forward — create a real merge commit using merge-tree
	mergeTreeCmd := exec.Command("git", "-C", worktreePath, "merge-tree", "--write-tree", targetHash, sourceHash)
	mtOut, mtErr := mergeTreeCmd.CombinedOutput()
	if mtErr != nil {
		output := strings.TrimSpace(string(mtOut))
		if strings.Contains(output, "CONFLICT") {
			return &MergeConflictError{
				Source: sourceBranch,
				Target: targetBranch,
				Output: output,
				Files:  parseMergeTreeConflicts(output),
			}
		}
		return fmt.Errorf("merge %s into %s: merge-tree failed: %s: %w", sourceBranch, targetBranch, output, mtErr)
	}

	treeHash := strings.TrimSpace(strings.SplitN(string(mtOut), "\n", 2)[0])

	// Create a merge commit with two parents
	msg := fmt.Sprintf("Merge branch '%s' into %s", sourceBranch, targetBranch)
	ctArgs := []string{"-C", worktreePath}
	if !id.IsZero() {
		ctArgs = append(ctArgs, "-c", "user.name="+id.Name, "-c", "user.email="+id.Email)
	}
	ctArgs = append(ctArgs,
		"commit-tree", treeHash,
		"-p", targetHash, "-p", sourceHash,
		"-m", msg)
	commitTreeCmd := exec.Command("git", ctArgs...)
	ctOut, ctErr := commitTreeCmd.Output()
	if ctErr != nil {
		return fmt.Errorf("merge %s into %s: commit-tree failed: %w", sourceBranch, targetBranch, ctErr)
	}
	mergeCommitHash := strings.TrimSpace(string(ctOut))

	return updateBranchRef(worktreePath, targetBranch, mergeCommitHash, sourceBranch)
}

func resolveRef(worktreePath, ref string) (string, error) {
	cmd := exec.Command("git", "-C", worktreePath, "rev-parse", "--verify", ref)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func updateBranchRef(worktreePath, branch, commitHash, sourceBranch string) error {
	cmd := exec.Command("git", "-C", worktreePath, "update-ref", "refs/heads/"+branch, commitHash)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("merge %s into %s: update-ref: %s: %w", sourceBranch, branch, strings.TrimSpace(string(out)), err)
	}
	return nil
}

// GenerateCommitMessage creates a conventional commit message by analyzing git status.
func GenerateCommitMessage(worktreePath string) (string, error) {
	statuses, err := Status(worktreePath)
	if err != nil {
		return "", err
	}
	if len(statuses) == 0 {
		return "", fmt.Errorf("no changes to commit")
	}

	var modified, added, deleted int
	for _, s := range statuses {
		switch {
		case s.Status == "M" || s.Status == "MM" || s.Status == "AM":
			modified++
		case s.Status == "A" || s.Status == "??" || s.Status == "UU":
			added++
		case s.Status == "D":
			deleted++
		default:
			modified++
		}
	}

	commitType := "chore"
	if added > modified && added > deleted {
		commitType = "feat"
	} else if deleted > modified && deleted > added {
		commitType = "refactor"
	} else if modified > 0 {
		commitType = "fix"
	}

	parts := make([]string, 0, 3)
	if modified > 0 {
		parts = append(parts, fmt.Sprintf("%d modified", modified))
	}
	if added > 0 {
		parts = append(parts, fmt.Sprintf("%d added", added))
	}
	if deleted > 0 {
		parts = append(parts, fmt.Sprintf("%d deleted", deleted))
	}

	message := fmt.Sprintf("%s: update %d files (%s)", commitType, len(statuses), strings.Join(parts, ", "))
	return message, nil
}

// PushSetUpstream pushes the current branch and sets upstream tracking.
func PushSetUpstream(worktreePath string) error {
	branch, err := CurrentBranch(worktreePath)
	if err != nil {
		return err
	}
	cmd := exec.Command("git", "-C", worktreePath, "push", "-u", "origin", "--", branch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git push -u origin %s: %s: %w", branch, strings.TrimSpace(string(out)), err)
	}
	return nil
}
