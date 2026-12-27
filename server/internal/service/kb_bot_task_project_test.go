package service

import (
	"context"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/kbindex"
	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestKBWorkspaceDatasetDirs_BotTaskProject verifies Bot-created project task
// workspaces (issue_id NULL, project stored in bot_tasks.project_id) fall back
// to the project-bound KBs, while project-less workspaces still see none.
func TestKBWorkspaceDatasetDirs_BotTaskProject(t *testing.T) {
	allowLocal(t)
	db, q := pgtest.SetupSQLiteDB(t)
	ctx := context.Background()
	mgr := kbindex.NewManager("sqlite", nil)
	t.Cleanup(func() { mgr.Close() })
	svc := NewKBService(q, t.TempDir(), mgr)
	owner := OwnerRef{Type: "user", ID: 1}

	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p", OwnerType: "user", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	newWS := func(name string) store.Workspace {
		t.Helper()
		ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
			Name: name, Path: t.TempDir(), Status: "created",
			OwnerType: owner.Type, OwnerID: owner.ID, CliType: "claude",
		})
		if err != nil {
			t.Fatalf("CreateWorkspace(%s): %v", name, err)
		}
		return ws
	}
	botTaskWS := newWS("bot-task")
	plainWS := newWS("plain")
	unboundWS := newWS("unbound")

	if _, err := db.Exec(`INSERT INTO bots (owner_type, owner_id, name) VALUES ('user', 1, 'b')`); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		VALUES (1, 'user', 1, ?, ?, 'agent', 't', 'queued', 'user')`, proj.ID, botTaskWS.ID); err != nil {
		t.Fatalf("seed bot task: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		VALUES (1, 'user', 1, NULL, ?, 'terminal', 't2', 'queued', 'user')`, unboundWS.ID); err != nil {
		t.Fatalf("seed unbound bot task: %v", err)
	}

	src := t.TempDir()
	writeKBFile(t, src, "guide.md", "bound knowledge base\n")
	kb, err := svc.CreateKB(ctx, owner, CreateKBParams{Name: "bound", SourceKind: "local", SourceAddr: src})
	if err != nil {
		t.Fatalf("CreateKB: %v", err)
	}
	bindKB(t, svc, kb.ID, proj.ID)

	dirs, err := svc.WorkspaceDatasetDirs(ctx, botTaskWS.ID)
	if err != nil {
		t.Fatalf("WorkspaceDatasetDirs: %v", err)
	}
	if len(dirs) != 1 || dirs[0].KBID != kb.ID || dirs[0].Root != src {
		t.Fatalf("bot task workspace should see project-bound KB, got %+v", dirs)
	}

	for _, ws := range []store.Workspace{plainWS, unboundWS} {
		got, err := svc.WorkspaceDatasetDirs(ctx, ws.ID)
		if err != nil {
			t.Fatalf("WorkspaceDatasetDirs(%s): %v", ws.Name, err)
		}
		if len(got) != 0 {
			t.Fatalf("project-less workspace %s must see no KB, got %+v", ws.Name, got)
		}
	}
}
