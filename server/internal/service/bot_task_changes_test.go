package service

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestBotService_WorkspaceGitSummariesAggregatesAcrossRepositories verifies
// that the Bot task-level change count is a single aggregate across every
// worktree of the task workspace (no per-project / per-repository split).
func TestBotService_WorkspaceGitSummariesAggregatesAcrossRepositories(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	db := openWorkspaceTestDB(t)
	q := store.New(db)
	ctx := context.Background()

	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "multi-repo", OwnerType: "user", OwnerID: 1})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	wsDir := t.TempDir()
	ws, err := q.CreateSessionWorkspace(ctx, store.CreateSessionWorkspaceParams{
		ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true},
		Name:      "multi-repo-task", Path: wsDir, Status: "created", OwnerType: "user", OwnerID: 1,
	})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}

	// Two repositories (worktrees) in one task workspace with 2 and 1 changes.
	for i, changes := range []int{2, 1} {
		parentRepo := filepath.Join(t.TempDir(), "repo")
		initRepoOnBranch(t, parentRepo, "main")
		wtPath := filepath.Join(wsDir, ".worktrees", "wt"+string(rune('a'+i)))
		if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		mustGit(t, parentRepo, "worktree", "add", "-b", "feat"+string(rune('a'+i)), wtPath)
		for j := 0; j < changes; j++ {
			name := filepath.Join(wtPath, "change-"+string(rune('0'+j))+".txt")
			if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
				t.Fatalf("write change: %v", err)
			}
		}
		repo, err := q.CreateRepository(ctx, store.CreateRepositoryParams{
			Name: "repo-" + string(rune('a'+i)), Path: parentRepo, OwnerType: "user", OwnerID: 1,
		})
		if err != nil {
			t.Fatalf("CreateRepository: %v", err)
		}
		if _, err := q.CreateWorktree(ctx, store.CreateWorktreeParams{
			WorkspaceID: ws.ID, RepositoryID: repo.ID, WorktreePath: wtPath,
			Branch: "feat" + string(rune('a'+i)), BaseBranch: "main",
		}); err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
	}

	svc := NewBotService(q, db, nil)
	got := svc.WorkspaceGitSummaries(ctx, []int64{ws.ID, ws.ID, 0, 999999})
	summary, ok := got[ws.ID]
	if !ok {
		t.Fatalf("expected summary for workspace %d, got %+v", ws.ID, got)
	}
	if summary.ChangesCount != 3 {
		t.Fatalf("changes_count = %d, want 3 (2 + 1 aggregated across worktrees)", summary.ChangesCount)
	}
	if _, ok := got[999999]; ok {
		t.Fatalf("workspace without worktrees should not get an entry: %+v", got)
	}
}
