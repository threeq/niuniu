package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestHasDanglingGitlink pins the detector that distinguishes a structurally
// broken worktree (gitlink whose target directory is missing — production
// case) from worktrees git can't read for other reasons (transient lock,
// permission denied, missing git binary). Only the gitlink-dangling case
// becomes a 200 broken=true response; everything else falls through and
// surfaces as a 5xx via the error path.
func TestHasDanglingGitlink(t *testing.T) {
	t.Run("dangling gitlink — production case", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /nonexistent/parent/.git/worktrees/x\n"), 0o644); err != nil {
			t.Fatalf("write .git: %v", err)
		}
		if !hasDanglingGitlink(dir) {
			t.Error("expected dangling gitlink to be detected")
		}
	})

	t.Run("gitlink target exists", func(t *testing.T) {
		dir := t.TempDir()
		target := t.TempDir() // exists
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+target+"\n"), 0o644); err != nil {
			t.Fatalf("write .git: %v", err)
		}
		if hasDanglingGitlink(dir) {
			t.Error("expected resolvable gitlink to NOT be flagged broken")
		}
	})

	t.Run("regular .git directory (full repo)", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if hasDanglingGitlink(dir) {
			t.Error("a directory-style .git is a normal repo, not a broken worktree")
		}
	})

	t.Run("no .git at all", func(t *testing.T) {
		if hasDanglingGitlink(t.TempDir()) {
			t.Error("missing .git is not a 'broken' state — it's just not a worktree")
		}
	})

	t.Run(".git file without gitdir line", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("# stray file\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		if hasDanglingGitlink(dir) {
			t.Error("malformed .git file should not be classified as broken-worktree")
		}
	})
}

// makeBrokenWorktreeWorkspace inserts a workspace row whose Path resolves to a
// real directory containing a worktree subdir whose `.git` gitlink points to a
// non-existent parent repo. Mirrors the production state seen on
// team.niu6ai.com where the user's parent repository directory was removed
// while the workspace's worktree gitlink survived.
func makeBrokenWorktreeWorkspace(t *testing.T, q *store.Queries, name string) (workspaceID int64, worktreeName string) {
	t.Helper()
	wsDir := t.TempDir()
	wt := "broken-wt"
	wtPath := filepath.Join(wsDir, ".worktrees", wt)
	if err := os.MkdirAll(wtPath, 0o755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	// Gitlink points to a path that doesn't exist — git status will fail with
	// "fatal: not a git repository: <path>".
	if err := os.WriteFile(filepath.Join(wtPath, ".git"), []byte("gitdir: /nonexistent/parent/.git/worktrees/"+wt+"\n"), 0o644); err != nil {
		t.Fatalf("write .git: %v", err)
	}

	ws, err := q.CreateSession(context.Background(), store.CreateSessionParams{
		Title:     name,
		Path:      wsDir,
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   1, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return ws.ID, wt
}

func newWorkspaceServiceForGitStatus(t *testing.T, q *store.Queries) *SessionService {
	t.Helper()
	dataDir := t.TempDir()
	cfg := &config.WorkspaceConfig{BaseDir: filepath.Join(dataDir, "workspaces")}
	if err := os.MkdirAll(cfg.BaseDir, 0o755); err != nil {
		t.Fatalf("mkdir base: %v", err)
	}
	return NewSessionService(q, nil, cfg, dataDir, nil, nil)
}

// TestGetWorktreeGitStatus_BrokenWorktreeReturnsBrokenFlag verifies the
// production bug fix: when a worktree directory exists on disk but `git
// status` fails (e.g. dangling gitlink because the parent repo was moved or
// deleted), the service returns a result with Broken=true rather than
// surfacing a generic error that the handler converts into a 404.
//
// Old behavior (the bug): handler returned 404 NotFound, frontend logged a
// "Failed to load resource" error in the network panel on every page load.
// New behavior: handler returns 200 with {broken: true, reason: "..."} so
// the frontend can render a "broken worktree" badge instead of erroring.
func TestGetWorktreeGitStatus_BrokenWorktreeReturnsBrokenFlag(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	db := openWorkspaceTestDB(t)
	q := store.New(db)
	wsID, wtName := makeBrokenWorktreeWorkspace(t, q, "broken-ws")
	svc := newWorkspaceServiceForGitStatus(t, q)

	got, err := svc.GetWorktreeGitStatus(context.Background(), wsID, wtName)
	if err != nil {
		t.Fatalf("expected no error for broken worktree (handler should not 404), got: %v", err)
	}
	if got == nil {
		t.Fatal("expected a non-nil GitStatusResult, got nil")
	}
	if !got.Broken {
		t.Errorf("expected Broken=true, got %+v", got)
	}
	if got.Reason == "" {
		t.Error("expected non-empty Reason explaining why git status failed")
	}
	// Empty change lists — broken worktree has no observable diffs.
	if len(got.Modified)+len(got.Added)+len(got.Deleted)+len(got.Untracked) != 0 {
		t.Errorf("expected empty change lists for broken worktree, got %+v", got)
	}
}

// TestGetWorktreeGitStatus_MissingPathStillErrors verifies that the
// "directory not on disk at all" case still surfaces an error (handler will
// 404). This distinguishes "broken but salvageable worktree" (200+broken)
// from "worktree row in DB but nothing on disk" (404 — a real not-found).
func TestGetWorktreeGitStatus_MissingPathStillErrors(t *testing.T) {
	db := openWorkspaceTestDB(t)
	q := store.New(db)

	// Workspace whose path exists but has NO .worktrees subdir.
	wsDir := t.TempDir()
	ws, err := q.CreateSession(context.Background(), store.CreateSessionParams{
		Title:     "no-worktree",
		Path:      wsDir,
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   1, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	svc := newWorkspaceServiceForGitStatus(t, q)
	_, err = svc.GetWorktreeGitStatus(context.Background(), ws.ID, "ghost-wt")
	if err == nil {
		t.Fatal("expected error for genuinely missing worktree directory, got nil")
	}
}

// TestSidebarGitStatus_ReportsPerWorkspaceCounts verifies the lazy sidebar-git
// fan-out (方案 B): given a workspace with a real worktree that has an
// uncommitted change, sidebarGitStatus returns that workspace's aggregate
// changes_count plus the per-worktree breakdown.
func TestSidebarGitStatus_ReportsPerWorkspaceCounts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	db := openWorkspaceTestDB(t)
	q := store.New(db)

	parentRepo := filepath.Join(t.TempDir(), "parent-repo")
	initRepoOnBranch(t, parentRepo, "main")

	wsDir := t.TempDir()
	wtPath := filepath.Join(wsDir, ".worktrees", "wt1")
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	mustGit(t, parentRepo, "worktree", "add", "-b", "feat", wtPath)
	// One untracked file => one change in git status --porcelain.
	if err := os.WriteFile(filepath.Join(wtPath, "new.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write untracked file: %v", err)
	}

	proj, err := q.CreateProject(context.Background(), store.CreateProjectParams{Name: fmt.Sprintf("lazy-git-%d", time.Now().UnixNano()), OwnerType: "user", OwnerID: 1})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	ws, err := q.CreateSession(context.Background(), store.CreateSessionParams{
		ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true},
		Title:     "lazy-git-ws",
		Path:      wsDir,
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	svc := newWorkspaceServiceForGitStatus(t, q)
	got := svc.sidebarGitStatus(context.Background(), []store.Session{ws})
	if len(got) != 1 {
		t.Fatalf("expected 1 workspace status, got %d", len(got))
	}
	if got[0].WorkspaceID != ws.ID {
		t.Errorf("workspace_id = %d, want %d", got[0].WorkspaceID, ws.ID)
	}
	if got[0].ChangesCount < 1 {
		t.Errorf("changes_count = %d, want >= 1 (one untracked file)", got[0].ChangesCount)
	}
	if len(got[0].Worktrees) != 1 || got[0].Worktrees[0].Name != "wt1" {
		t.Errorf("expected one worktree named wt1, got %+v", got[0].Worktrees)
	}
	if got[0].Worktrees[0].ChangesCount < 1 {
		t.Errorf("worktree changes_count = %d, want >= 1", got[0].Worktrees[0].ChangesCount)
	}
}

// TestSidebarGitStatus_IgnoresSyncMergeCommits pins the fix for the mismatch
// where a branch that only sync-merged main back in showed an "ahead" badge in
// the sidebar while the changes panel had an empty diff and listed no work.
func TestSidebarGitStatus_IgnoresSyncMergeCommits(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	db := openWorkspaceTestDB(t)
	q := store.New(db)

	parentRepo := filepath.Join(t.TempDir(), "parent-repo")
	initRepoOnBranch(t, parentRepo, "main")

	wsDir := t.TempDir()
	wtName := "wt1"
	wtPath := filepath.Join(wsDir, ".worktrees", wtName)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	mustGit(t, parentRepo, "worktree", "add", "-b", "feat", wtPath)

	// main moves ahead after the worktree branched off.
	if err := os.WriteFile(filepath.Join(parentRepo, "main.txt"), []byte("main"), 0o644); err != nil {
		t.Fatalf("write main file: %v", err)
	}
	mustGit(t, parentRepo, "add", "-A")
	mustGit(t, parentRepo, "commit", "-q", "-m", "main work")

	// Sync-merge main back into feat without any work of its own: HEAD is a
	// merge commit ahead of main, but the worktree tree equals main.
	mustGit(t, wtPath, "merge", "--no-ff", "-m", "sync main", "main")

	ctx := context.Background()
	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: fmt.Sprintf("sync-merge-ws-%d", time.Now().UnixNano()), OwnerType: "user", OwnerID: 1})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	ws, err := q.CreateSession(ctx, store.CreateSessionParams{
		ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true},
		Title:     "sync-merge-ws",
		Path:      wsDir,
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	repo, err := q.CreateRepository(ctx, store.CreateRepositoryParams{
		Name:      "repo",
		Path:      parentRepo,
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if _, err := q.CreateSessionWorktree(ctx, store.CreateSessionWorktreeParams{
		SessionID:    ws.ID,
		RepositoryID: repo.ID,
		WorktreePath: wtPath,
		Branch:       "feat",
		BaseBranch:   "main",
	}); err != nil {
		t.Fatalf("CreateSessionWorktree: %v", err)
	}

	svc := newWorkspaceServiceForGitStatus(t, q)
	got := svc.sidebarGitStatus(ctx, []store.Session{ws})
	if len(got) != 1 || len(got[0].Worktrees) != 1 {
		t.Fatalf("sidebarGitStatus = %+v, want 1 workspace with 1 worktree", got)
	}
	if got[0].AheadCount != 0 || got[0].Worktrees[0].AheadCount != 0 {
		t.Fatalf("ahead_count = %d (worktree %d), want 0 for a sync merge with no work",
			got[0].AheadCount, got[0].Worktrees[0].AheadCount)
	}

	commits, err := svc.GetWorktreeCommits(ctx, ws.ID, wtName)
	if err != nil {
		t.Fatalf("GetWorktreeCommits: %v", err)
	}
	if len(commits) != 0 {
		t.Fatalf("GetWorktreeCommits = %+v, want no commits for a sync merge with no work", commits)
	}
}

// TestSidebarGitStatus_IgnoresCommitsAlreadyInBase pins the diff-truth gate:
// when the branch's content already landed in base under a different commit
// hash (squash merge / cherry-pick) and the branch sync-merged base, there is
// no diff left, so the sidebar and commits endpoint must both report nothing.
func TestSidebarGitStatus_IgnoresCommitsAlreadyInBase(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	db := openWorkspaceTestDB(t)
	q := store.New(db)

	parentRepo := filepath.Join(t.TempDir(), "parent-repo")
	initRepoOnBranch(t, parentRepo, "main")

	wsDir := t.TempDir()
	wtName := "wt1"
	wtPath := filepath.Join(wsDir, ".worktrees", wtName)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	mustGit(t, parentRepo, "worktree", "add", "-b", "feat", wtPath)

	// feat commits work; main receives the same content under another commit
	// (the squash/cherry-pick outcome).
	if err := os.WriteFile(filepath.Join(wtPath, "feature.txt"), []byte("feature"), 0o644); err != nil {
		t.Fatalf("write feature file: %v", err)
	}
	mustGit(t, wtPath, "add", "-A")
	mustGit(t, wtPath, "commit", "-q", "-m", "feature work")

	if err := os.WriteFile(filepath.Join(parentRepo, "feature.txt"), []byte("feature"), 0o644); err != nil {
		t.Fatalf("write picked file: %v", err)
	}
	mustGit(t, parentRepo, "add", "-A")
	mustGit(t, parentRepo, "commit", "-q", "-m", "feature work (picked)")

	// Sync-merge main back: tree now equals main, old commit hash remains.
	mustGit(t, wtPath, "merge", "--no-ff", "-m", "sync main", "main")

	ctx := context.Background()
	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: fmt.Sprintf("contained-work-ws-%d", time.Now().UnixNano()), OwnerType: "user", OwnerID: 1})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	ws, err := q.CreateSession(ctx, store.CreateSessionParams{
		ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true},
		Title:     "contained-work-ws",
		Path:      wsDir,
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	repo, err := q.CreateRepository(ctx, store.CreateRepositoryParams{
		Name:      "repo",
		Path:      parentRepo,
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if _, err := q.CreateSessionWorktree(ctx, store.CreateSessionWorktreeParams{
		SessionID:    ws.ID,
		RepositoryID: repo.ID,
		WorktreePath: wtPath,
		Branch:       "feat",
		BaseBranch:   "main",
	}); err != nil {
		t.Fatalf("CreateSessionWorktree: %v", err)
	}

	svc := newWorkspaceServiceForGitStatus(t, q)
	got := svc.sidebarGitStatus(ctx, []store.Session{ws})
	if len(got) != 1 || len(got[0].Worktrees) != 1 {
		t.Fatalf("sidebarGitStatus = %+v, want 1 workspace with 1 worktree", got)
	}
	if got[0].AheadCount != 0 || got[0].Worktrees[0].AheadCount != 0 {
		t.Fatalf("ahead_count = %d (worktree %d), want 0 when tree matches base",
			got[0].AheadCount, got[0].Worktrees[0].AheadCount)
	}

	commits, err := svc.GetWorktreeCommits(ctx, ws.ID, wtName)
	if err != nil {
		t.Fatalf("GetWorktreeCommits: %v", err)
	}
	if len(commits) != 0 {
		t.Fatalf("GetWorktreeCommits = %+v, want no commits when tree matches base", commits)
	}
}

// TestGetWorktreeGitStatus_HealthyWorktreeUnchanged verifies the happy path:
// a real worktree on a real parent repo returns a normal (non-broken) result.
func TestGetWorktreeGitStatus_HealthyWorktreeUnchanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	db := openWorkspaceTestDB(t)
	q := store.New(db)

	// Create a real parent repo and a worktree from it under a workspace dir.
	parentRepo := filepath.Join(t.TempDir(), "parent-repo")
	initRepoOnBranch(t, parentRepo, "main")

	wsDir := t.TempDir()
	wtPath := filepath.Join(wsDir, ".worktrees", "wt1")
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	mustGit(t, parentRepo, "worktree", "add", "-b", "feat", wtPath)

	ws, err := q.CreateSession(context.Background(), store.CreateSessionParams{
		Title:     "healthy-ws",
		Path:      wsDir,
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   1, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	svc := newWorkspaceServiceForGitStatus(t, q)
	got, err := svc.GetWorktreeGitStatus(context.Background(), ws.ID, "wt1")
	if err != nil {
		t.Fatalf("unexpected error on healthy worktree: %v", err)
	}
	if got.Broken {
		t.Errorf("expected Broken=false on healthy worktree, got %+v", got)
	}
}
