package store

import (
	"testing"
)

func TestBotTaskMessageSchema_ConstraintsIndexesAndCascade(t *testing.T) {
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
		VALUES (1, 1, 'user', 1, 1, 'agent', 't1', 'running', 'bot')`)
	mustExec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, task_type, title, status, source)
		VALUES (2, 1, 'user', 1, 1, 'agent', 't2', 'running', 'bot')`)

	// Valid message.
	mustExec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content, payload, idempotency_key)
		VALUES (1, 'user', 1, 1, 'instruction', 'main', 'hello', '{}', 'key-1')`)

	// Invalid kind / sender_role are rejected by CHECK constraints.
	if _, err := db.Exec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content)
		VALUES (1, 'user', 1, 1, 'bogus', 'main', 'x')`); err == nil {
		t.Fatal("expected check violation on bot_task_messages.kind")
	}
	if _, err := db.Exec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content)
		VALUES (1, 'user', 1, 1, 'progress', 'bogus', 'x')`); err == nil {
		t.Fatal("expected check violation on bot_task_messages.sender_role")
	}

	// FK to bot_tasks must reject unknown tasks.
	if _, err := db.Exec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content)
		VALUES (1, 'user', 1, 999, 'progress', 'task', 'x')`); err == nil {
		t.Fatal("expected FK violation on bot_task_messages.task_id")
	}

	// Idempotency key is unique per task when non-empty.
	if _, err := db.Exec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content, idempotency_key)
		VALUES (1, 'user', 1, 1, 'progress', 'task', 'dup', 'key-1')`); err == nil {
		t.Fatal("expected unique violation on (task_id, idempotency_key)")
	}
	// Same key on another task is allowed.
	mustExec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content, idempotency_key)
		VALUES (1, 'user', 1, 2, 'progress', 'task', 'other', 'key-1')`)
	// Empty idempotency keys do not collide.
	mustExec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content)
		VALUES (1, 'user', 1, 1, 'progress', 'task', 'a')`)
	mustExec(`INSERT INTO bot_task_messages (bot_id, owner_type, owner_id, task_id, kind, sender_role, content)
		VALUES (1, 'user', 1, 1, 'progress', 'task', 'b')`)

	// Indexes exist.
	for _, idx := range []string{
		"idx_bot_task_messages_task",
		"idx_bot_task_messages_bot_task_created",
		"idx_bot_task_messages_idempotency",
	} {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("index %s missing: %v", idx, err)
		}
	}

	// Deleting a task cascades its messages.
	mustExec(`DELETE FROM bot_tasks WHERE id = 1`)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_task_messages WHERE task_id = 1`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected task messages to cascade delete, got %d", count)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_task_messages WHERE task_id = 2`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected other task message to remain, got %d", count)
	}
}
