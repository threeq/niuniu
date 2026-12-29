package store

import (
	"testing"
)

func TestBotTaskDependencySchema_ConstraintsIndexesAndCascade(t *testing.T) {
	db := openBotSchemaDB(t)

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 1)`)
	mustExec(`INSERT INTO workspaces (id, name, path, owner_type, owner_id) VALUES (10, 'w10', '/w10', 'user', 1)`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id) VALUES (1, 'user', 1, 'b1', 10)`)
	mustExec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, task_type, title, status, source)
		VALUES (1, 1, 'user', 1, 1, 'agent', 't1', 'blocked', 'bot')`)
	mustExec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, task_type, title, status, source)
		VALUES (2, 1, 'user', 1, 1, 'agent', 't2', 'queued', 'bot')`)
	mustExec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, task_type, title, status, source)
		VALUES (3, 1, 'user', 1, 1, 'agent', 't3', 'queued', 'bot')`)

	// Valid edge.
	mustExec(`INSERT INTO bot_task_dependencies (bot_id, owner_type, owner_id, task_id, depends_on_task_id, on_failure, created_by)
		VALUES (1, 'user', 1, 2, 1, 'block', 'main')`)
	mustExec(`INSERT INTO bot_task_dependencies (bot_id, owner_type, owner_id, task_id, depends_on_task_id, on_failure)
		VALUES (1, 'user', 1, 3, 1, 'continue')`)

	// Self-dependency rejected by CHECK.
	if _, err := db.Exec(`INSERT INTO bot_task_dependencies (bot_id, owner_type, owner_id, task_id, depends_on_task_id)
		VALUES (1, 'user', 1, 2, 2)`); err == nil {
		t.Fatal("expected self-dependency CHECK violation")
	}
	// Invalid on_failure rejected.
	if _, err := db.Exec(`INSERT INTO bot_task_dependencies (bot_id, owner_type, owner_id, task_id, depends_on_task_id, on_failure)
		VALUES (1, 'user', 1, 3, 2, 'bogus')`); err == nil {
		t.Fatal("expected on_failure CHECK violation")
	}
	// UNIQUE(task_id, depends_on_task_id).
	if _, err := db.Exec(`INSERT INTO bot_task_dependencies (bot_id, owner_type, owner_id, task_id, depends_on_task_id)
		VALUES (1, 'user', 1, 2, 1)`); err == nil {
		t.Fatal("expected unique violation on (task_id, depends_on_task_id)")
	}
	// FK to unknown task rejected.
	if _, err := db.Exec(`INSERT INTO bot_task_dependencies (bot_id, owner_type, owner_id, task_id, depends_on_task_id)
		VALUES (1, 'user', 1, 2, 999)`); err == nil {
		t.Fatal("expected FK violation on depends_on_task_id")
	}

	for _, idx := range []string{
		"idx_bot_task_dependencies_bot",
		"idx_bot_task_dependencies_depends_on",
	} {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("index %s missing: %v", idx, err)
		}
	}

	// New bot_tasks fields: auto_start defaults to 0, parent_task_id accepts a
	// task reference and is cleared on delete.
	var autoStart int
	if err := db.QueryRow(`SELECT auto_start FROM bot_tasks WHERE id = 2`).Scan(&autoStart); err != nil {
		t.Fatal(err)
	}
	if autoStart != 0 {
		t.Fatalf("auto_start default = %d, want 0", autoStart)
	}
	mustExec(`UPDATE bot_tasks SET auto_start = 1, parent_task_id = 1 WHERE id = 2`)
	// archived / blocked status values admitted.
	mustExec(`UPDATE bot_tasks SET status = 'blocked' WHERE id = 1`)

	// Deleting an upstream task cascades outgoing and incoming edges.
	mustExec(`DELETE FROM bot_tasks WHERE id = 1`)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_task_dependencies`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected dependency rows to cascade delete, got %d", count)
	}
	var parentValid int
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_tasks WHERE id = 2 AND parent_task_id IS NULL`).Scan(&parentValid); err != nil {
		t.Fatal(err)
	}
	if parentValid != 1 {
		t.Fatal("expected parent_task_id to be SET NULL when parent task is deleted")
	}

	// Deleting a dependent task cascades its own edges too.
	mustExec(`INSERT INTO bot_task_dependencies (bot_id, owner_type, owner_id, task_id, depends_on_task_id) VALUES (1, 'user', 1, 3, 2)`)
	mustExec(`DELETE FROM bot_tasks WHERE id = 3`)
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_task_dependencies`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected dependent edges to cascade delete, got %d", count)
	}
}
