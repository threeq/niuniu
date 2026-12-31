package store_test

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

const sessionUnificationSeedPG = `
INSERT INTO users (id, username, password_hash, role, display_name) VALUES (1, 'u1', 'x', 'admin', 'U1');
INSERT INTO projects (id, name, description, owner_type, owner_id) VALUES (1, 'P1', '', 'user', 1);
INSERT INTO projects (id, name, description, owner_type, owner_id) VALUES (2, 'P2', '', 'user', 1);
INSERT INTO columns (id, project_id, name, position) VALUES (10, 1, 'Todo', 0);
INSERT INTO columns (id, project_id, name, position) VALUES (11, 2, 'Todo', 0);
INSERT INTO issues (id, column_id, title, goal_condition, created_by) VALUES (100, 10, 'Issue One', 'goal one', 1);
INSERT INTO issues (id, column_id, title, parent_issue_id, goal_condition, created_by) VALUES (101, 10, 'Issue Child', 100, 'goal child', 1);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (1, 100, 'ws-one', '/data/ws1', 'completed', 'user', 1, 1, 'claude', 0),
       (2, 101, 'ws-child', '/data/ws2', 'created', 'user', 1, 1, 'claude', 0),
       (3, NULL, 'ws-orphan', '/data/ws3', 'created', 'user', 1, 1, 'claude', 0),
       (4, NULL, 'Bot Main', '/data/ws4', 'created', 'user', 1, 1, 'claude', 0),
       (5, NULL, 'ws-task', '/data/ws5', 'running', 'user', 1, 1, 'claude', 0);
INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id, status)
VALUES (7, 'user', 1, 'Bot A', 4, 'active');
INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, workspace_owned, task_type, title, status, source, metadata)
VALUES (200, 7, 'user', 1, 1, 5, 1, 'agent', 'Task One', 'running', 'bot', '{"task_contract":{"goal":"contract goal"}}'),
       (201, 7, 'user', 1, NULL, NULL, 0, 'terminal', 'Orphan', 'queued', 'user', '{}');
INSERT INTO bot_runs (id, bot_id, task_id, project_id, trigger_type, status, input_summary)
VALUES (400, 7, 200, 1, 'bot', 'running', 'run one');
INSERT INTO bot_task_messages (id, bot_id, owner_type, owner_id, task_id, task_run_id, kind, sender_role, content, payload)
VALUES (500, 7, 'user', 1, 200, 400, 'instruction', 'main', 'hello', '{}');
INSERT INTO agent_messages (id, workspace_id, role, content, message_id, event_type)
VALUES ('m1', 1, 'user', 'hi', 'turn1', 'text');
INSERT INTO comments (id, workspace_id, file_path, line_number, content) VALUES (1, 1, 'a.go', 3, 'comment');
INSERT INTO memories (id, owner_type, owner_id, project_id, workspace_id, mem_type, title, content)
VALUES (1, 'user', 1, 1, 1, 'note', 'kept', 'body');
INSERT INTO project_blueprints (id, owner_type, owner_id, name, content)
VALUES (1, 'user', 1, 'bp', '{"columns":[{"name":"Todo"}],"scenes":["s1"]}');
`

func TestSessionUnificationPostgresUpgrade(t *testing.T) {
	t.Run("current_schema", func(t *testing.T) {
		testSessionUnificationPostgresUpgrade(t, false)
	})
	t.Run("without_scheduler_columns", func(t *testing.T) {
		testSessionUnificationPostgresUpgrade(t, true)
	})
}

func testSessionUnificationPostgresUpgrade(t *testing.T, withoutSchedulerColumns bool) {
	t.Helper()
	dsn := pgtest.NewSchemaDSN(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open pgx: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	prev := store.Driver
	t.Cleanup(func() { store.Driver = prev })
	store.Driver = "postgres"
	dir := t.TempDir()
	store.MigrationReportDir = dir

	legacy, err := os.ReadFile("testdata/schema_postgres_session_unification_legacy.sql")
	if err != nil {
		t.Fatalf("read legacy pg schema: %v", err)
	}
	if _, err := db.Exec(string(legacy)); err != nil {
		t.Fatalf("apply legacy pg schema: %v", err)
	}
	if _, err := db.Exec(sessionUnificationSeedPG); err != nil {
		t.Fatalf("seed legacy pg data: %v", err)
	}
	if _, err := db.Exec(`UPDATE bot_tasks SET auto_start = 1 WHERE id = 200;
		UPDATE bot_tasks SET parent_task_id = 200 WHERE id = 201;
		CREATE TABLE issue_checkpoints (
			id BIGSERIAL PRIMARY KEY,
			issue_id BIGINT REFERENCES issues(id) ON DELETE CASCADE,
			workspace_id BIGINT NOT NULL,
			step INTEGER NOT NULL,
			kind TEXT NOT NULL,
			git_ref TEXT NOT NULL,
			commit_hash TEXT NOT NULL
		);
		INSERT INTO issue_checkpoints (id, issue_id, workspace_id, step, kind, git_ref, commit_hash)
		VALUES (10, 100, 1, 1, 'manual', 'refs/checkpoints/10', 'abc'),
		       (11, NULL, 3, 1, 'manual', 'refs/checkpoints/11', 'def')`); err != nil {
		t.Fatalf("seed legacy scheduler/checkpoint data: %v", err)
	}
	if withoutSchedulerColumns {
		if _, err := db.Exec(`ALTER TABLE bot_tasks DROP COLUMN auto_start;
			ALTER TABLE bot_tasks DROP COLUMN parent_task_id`); err != nil {
			t.Fatalf("drop scheduler columns: %v", err)
		}
	}
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema on legacy pg db: %v", err)
	}
	if err := store.MigrateSessionUnification(db); err != nil {
		t.Fatalf("MigrateSessionUnification (pg): %v", err)
	}
	if err := store.MigrateSessionUnification(db); err != nil {
		t.Fatalf("second MigrateSessionUnification (pg): %v", err)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("sessions count: n=%d err=%v, want 5", n, err)
	}
	var kind, title, status, goal string
	if err := db.QueryRow(`SELECT kind, title, status FROM sessions WHERE id = 4`).Scan(&kind, &title, &status); err != nil {
		t.Fatalf("read main session: %v", err)
	}
	if kind != "main" || title != "Bot Main" || status != "queued" {
		t.Errorf("main session = %s/%s/%s", kind, title, status)
	}
	if err := db.QueryRow(`SELECT goal_condition FROM sessions WHERE id = 1`).Scan(&goal); err != nil || goal != "goal one" {
		t.Errorf("session 1 goal = %q err=%v", goal, err)
	}
	var sender string
	if err := db.QueryRow(`SELECT sender_role FROM session_events WHERE id = 500`).Scan(&sender); err != nil || sender != "parent" {
		t.Errorf("session_events sender_role = %q err=%v", sender, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_messages WHERE session_id = 1`).Scan(&n); err != nil || n != 1 {
		t.Errorf("session_messages count = %d err=%v", n, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = 3`).Scan(&n); err != nil || n != 0 {
		t.Errorf("orphan workspace 3 should be dropped: n=%d err=%v", n, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_projects WHERE bot_id = 7 AND project_id = 1`).Scan(&n); err != nil || n != 1 {
		t.Errorf("bot_projects backfill: n=%d err=%v", n, err)
	}
	var bp string
	if err := db.QueryRow(`SELECT content FROM project_blueprints WHERE id = 1`).Scan(&bp); err != nil {
		t.Fatalf("blueprint content: %v", err)
	}
	if len(bp) == 0 {
		t.Errorf("empty blueprint content")
	}
	var autoStart int
	wantAutoStart := 1
	if withoutSchedulerColumns {
		wantAutoStart = 0
	}
	if err := db.QueryRow(`SELECT auto_start FROM sessions WHERE id = 5`).Scan(&autoStart); err != nil || autoStart != wantAutoStart {
		t.Errorf("auto_start = %d err=%v, want %d", autoStart, err, wantAutoStart)
	}
	var parent sql.NullInt64
	if err := db.QueryRow(`SELECT parent_session_id FROM sessions WHERE title = 'Orphan'`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if parent.Valid == withoutSchedulerColumns || (parent.Valid && parent.Int64 != 5) {
		t.Errorf("parent_session_id = %+v, without scheduler columns = %t", parent, withoutSchedulerColumns)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_checkpoints WHERE id = 10 AND session_id = 1 AND commit_hash = 'abc'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("migrated checkpoint: n=%d err=%v", n, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_checkpoints`).Scan(&n); err != nil || n != 1 {
		t.Errorf("checkpoint count: n=%d err=%v, want 1", n, err)
	}
	var newCheckpointID int64
	if err := db.QueryRow(`INSERT INTO session_checkpoints (session_id, step, kind, git_ref, commit_hash)
		VALUES (1, 2, 'manual', 'refs/checkpoints/new', 'new') RETURNING id`).Scan(&newCheckpointID); err != nil || newCheckpointID <= 10 {
		t.Errorf("new checkpoint id = %d err=%v, want >10", newCheckpointID, err)
	}
	// PG sequences continue after migrated max.
	var newID int64
	if err := db.QueryRow(`INSERT INTO sessions (owner_type, owner_id, kind, project_id, title) VALUES ('user', 1, 'agent', 1, 'new') RETURNING id`).Scan(&newID); err != nil || newID <= 5 {
		t.Errorf("new session id = %d err=%v, want >5", newID, err)
	}
}
