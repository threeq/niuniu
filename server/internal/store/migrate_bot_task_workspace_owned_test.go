package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestMigrateBotTaskWorkspaceOwnedBackfill covers task #48: after adding
// bot_tasks.workspace_owned, historical tasks whose workspace was clearly
// auto-provisioned (issue-less, not a Bot main workspace, same name and
// creation instant as the task) are claimed so deleting them frees disk;
// issue-shared, main, manually linked and old-dated workspaces stay 0.
func TestMigrateBotTaskWorkspaceOwnedBackfill(t *testing.T) {
	pgtest.ForEachDriver(t, func(t *testing.T, drv string) {
		db := openSchemaOnly(t, drv)
		w := store.Wrap(db)
		ctx := context.Background()

		// Simulate an upgraded DB created before the column existed.
		mustExec(t, w, ctx, `ALTER TABLE bot_tasks DROP COLUMN workspace_owned`)

		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		mustExec(t, w, ctx, `INSERT INTO projects (id, name) VALUES (1, 'p')`)
		mustExec(t, w, ctx, `INSERT INTO columns (id, project_id, name, position) VALUES (1, 1, 'todo', 0)`)
		mustExec(t, w, ctx, `INSERT INTO issues (id, column_id, title) VALUES (1, 1, 'issue')`)
		mustExec(t, w, ctx, `INSERT INTO workspaces (id, name, path, owner_type, owner_id, created_at) VALUES
			(10, 'main-a', '/w/10', 'user', 1, ?),
			(12, 'auto task', '/w/12', 'user', 1, ?),
			(13, 'user ws', '/w/13', 'user', 1, ?),
			(14, 'old task', '/w/14', 'user', 1, ?),
			(15, 'auto two', '/w/15', 'user', 1, ?)`, t0, t0, t0, t0.Add(-10*time.Minute), t0)
		mustExec(t, w, ctx, `INSERT INTO workspaces (id, name, path, owner_type, owner_id, issue_id, created_at)
			VALUES (11, 'issue task', '/w/11', 'user', 1, 1, ?)`, t0)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id)
			VALUES (1, 'user', 1, 'bot', 10)`)

		insertTask := func(id, wsID int64, title string, at time.Time) {
			mustExec(t, w, ctx, `INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, workspace_id, title, status, source, created_at)
				VALUES (?, 1, 'user', 1, ?, ?, 'done', 'bot', ?)`, id, wsID, title, at)
		}
		insertTask(1, 12, "auto task", t0)
		insertTask(2, 11, "issue task", t0)
		insertTask(3, 13, "manual task", t0)
		insertTask(4, 14, "old task", t0)
		insertTask(5, 15, "auto two", t0.Add(30*time.Second))
		insertTask(6, 10, "main-a", t0)

		store.Migrate(db)
		store.Migrate(db) // idempotent

		want := map[int64]int64{1: 1, 2: 0, 3: 0, 4: 0, 5: 1, 6: 0}
		for id, exp := range want {
			var got int64
			mustScan(t, w, ctx, `SELECT workspace_owned FROM bot_tasks WHERE id = ?`, []any{id}, &got)
			if got != exp {
				t.Errorf("task %d workspace_owned = %d, want %d", id, got, exp)
			}
		}
	})
}
