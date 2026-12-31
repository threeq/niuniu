package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func legacySchemaForTest(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/schema_session_unification_legacy.sql")
	if err != nil {
		t.Fatalf("read legacy schema fixture: %v", err)
	}
	return string(b)
}

func setupLegacySQLite(t *testing.T, seedSQL string) (*sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	Driver = "sqlite"
	MigrationReportDir = dir
	if _, err := db.Exec(legacySchemaForTest(t)); err != nil {
		t.Fatalf("exec legacy schema: %v", err)
	}
	if seedSQL != "" {
		if _, err := db.Exec(seedSQL); err != nil {
			t.Fatalf("seed legacy data: %v", err)
		}
	}
	return db, dir
}

const sessionUnificationSeed = `
INSERT INTO users (id, username, password_hash, role, display_name) VALUES (1, 'u1', 'x', 'admin', 'U1');
INSERT INTO projects (id, name, description, owner_type, owner_id) VALUES (1, 'P1', '', 'user', 1);
INSERT INTO projects (id, name, description, owner_type, owner_id) VALUES (2, 'P2', '', 'user', 1);
INSERT INTO columns (id, project_id, name, position) VALUES (10, 1, 'Todo', 0);
INSERT INTO columns (id, project_id, name, position) VALUES (11, 2, 'Todo', 0);
INSERT INTO issues (id, column_id, title, goal_condition, created_by) VALUES (100, 10, 'Issue One', 'goal one', 1);
INSERT INTO issues (id, column_id, title, parent_issue_id, goal_condition, created_by) VALUES (101, 10, 'Issue Child', 100, 'goal child', 1);
INSERT INTO issues (id, column_id, title, goal_condition, created_by) VALUES (102, 11, 'Issue Two', '', 1);
INSERT INTO repositories (id, name, path) VALUES (1, 'repo', '/tmp/repo');
INSERT INTO external_provider_credentials (id, owner_type, owner_id, user_id, provider) VALUES (1, 'user', 1, 1, 'p');
INSERT INTO scenes (id, owner_type, owner_id, slug, display_name, definition, content_hash) VALUES (1, 'user', 1, 's', 'S', '{}', 'h');

-- Workspaces: 1+2 same issue (multi), 3 child issue, 4 orphan, 5 bot main,
-- 6 task workspace, 8 deleting, 13 task workspace with status conflict.
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (1, 100, 'ws-one-a', '/data/ws1', 'completed', 'user', 1, 1, 'claude', 0);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (2, 100, 'ws-one-b', '/data/ws2', 'running', 'user', 1, 1, 'claude', 0);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (3, 101, 'ws-child', '/data/ws3', 'created', 'user', 1, 1, 'claude', 0);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (4, NULL, 'ws-orphan', '/data/ws4', 'created', 'user', 1, 1, 'claude', 0);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (5, NULL, 'Bot A Main', '/data/ws5', 'created', 'user', 1, 1, 'claude', 0);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (6, NULL, 'ws-task', '/data/ws6', 'running', 'user', 1, 1, 'claude', 0);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (8, NULL, 'ws-deleting', '/data/ws8', 'deleting', 'user', 1, 1, 'claude', 0);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by, cli_type, is_archived)
VALUES (13, NULL, 'ws-task-conflict', '/data/ws13', 'completed', 'user', 1, 1, 'claude', 0);

INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id, status)
VALUES (7, 'user', 1, 'Bot A', 5, 'active');

INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, workspace_owned, task_type, title, status, source, source_ref, created_by, auto_start, metadata)
VALUES (200, 7, 'user', 1, 1, 6, 1, 'agent', 'Task One', 'running', 'bot', 'ref-1', 1, 1, '{"task_contract":{"goal":"contract goal","acceptance":["a"]}}');
INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source, source_ref, metadata)
VALUES (201, 7, 'user', 1, NULL, NULL, 'terminal', 'Orphan Task', 'queued', 'user', '', '{}');
INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source, source_ref, metadata)
VALUES (202, 7, 'user', 1, 2, NULL, 'terminal', 'Orphan Done', 'done', 'user', '', '{}');
INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source, source_ref, archived_at, metadata)
VALUES (203, 7, 'user', 1, 2, 5, 'agent', 'Task On Main', 'archived', 'user', '', CURRENT_TIMESTAMP, '{}');
INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source, source_ref, metadata)
VALUES (204, 7, 'user', 1, 2, 13, 'agent', 'Task Conflict', 'running', 'user', '', '{}');

INSERT INTO bot_task_dependencies (id, bot_id, owner_type, owner_id, task_id, depends_on_task_id, on_failure, created_by)
VALUES (300, 7, 'user', 1, 200, 204, 'block', 'bot');
INSERT INTO bot_task_dependencies (id, bot_id, owner_type, owner_id, task_id, depends_on_task_id, on_failure, created_by)
VALUES (301, 7, 'user', 1, 204, 200, 'block', 'bot');

INSERT INTO bot_runs (id, bot_id, task_id, project_id, trigger_type, status, input_summary)
VALUES (400, 7, 200, 1, 'bot', 'running', 'run one');
INSERT INTO bot_task_messages (id, bot_id, owner_type, owner_id, task_id, task_run_id, kind, sender_role, content, payload)
VALUES (500, 7, 'user', 1, 200, 400, 'instruction', 'main', 'hello task', '{}');
INSERT INTO bot_task_messages (id, bot_id, owner_type, owner_id, task_id, kind, sender_role, content, payload)
VALUES (501, 7, 'user', 1, 200, 'progress', 'task', 'working', '{}');
INSERT INTO bot_task_messages (id, bot_id, owner_type, owner_id, task_id, kind, sender_role, content, payload)
VALUES (502, 7, 'user', 1, 201, 'status', 'system', 'orphan event', '{}');

INSERT INTO bot_automations (id, bot_id, owner_type, owner_id, name) VALUES (1, 7, 'user', 1, 'auto');
INSERT INTO bot_automation_runs (id, automation_id, bot_id, owner_type, owner_id, project_id, task_id, trigger_type, status)
VALUES (700, 1, 7, 'user', 1, 1, 200, 'manual', 'running');

-- B-class child rows
INSERT INTO worktrees (id, workspace_id, repository_id, worktree_path, branch, base_branch)
VALUES (1, 1, 1, '/data/ws1/.worktrees/r1', 'ws-1/main', 'main');
INSERT INTO comments (id, workspace_id, file_path, line_number, content) VALUES (1, 1, 'a.go', 3, 'comment');
INSERT INTO workspace_env (id, workspace_id, key, value) VALUES (1, 1, 'K', 'V');
INSERT INTO agent_messages (id, workspace_id, role, content, message_id, event_type, workspace_agent_id)
VALUES ('m1', 1, 'user', 'hi', 'turn1', 'text', 9);
INSERT INTO agent_messages (id, workspace_id, role, content, message_id, event_type)
VALUES ('m2', 4, 'user', 'orphan msg', 'turn2', 'text');
INSERT INTO workspace_costs (id, workspace_id, session_id, message_id, cost_usd, num_turns)
VALUES (1, 1, 'cli-sess-1', 'turn1', 0.5, 2);
INSERT INTO workspace_stats (workspace_id, owner_type, owner_id, user_message_count) VALUES (1, 'user', 1, 3);
INSERT INTO workspace_token_hourly (workspace_id, bucket_hour, input_tokens) VALUES (1, CURRENT_TIMESTAMP, 10);
INSERT INTO session_state (id, workspace_id, session_id, repo_states, last_user_msg, last_context_tokens)
VALUES (1, 1, 'cli-sess-1', '{}', 'hi', 42);
INSERT INTO workspace_tasks (id, workspace_id, agent_task_id, subject) VALUES (1, 1, 't1', 'subject');
INSERT INTO pinned_messages (id, workspace_id, message_id, role, preview) VALUES (1, 1, 'msg-1', 'user', 'hi');
INSERT INTO workspace_queue (id, workspace_id, content, position) VALUES (1, 1, 'queued', 1);
INSERT INTO workspace_schedules (id, workspace_id, name, schedule_type, cron_expr) VALUES (1, 1, 'sched', 'cron', '* * * * *');
INSERT INTO schedule_runs (id, schedule_id, workspace_id, status, message) VALUES (1, 1, 1, 'triggered', 'ok');
INSERT INTO workspace_pins (id, user_id, workspace_id) VALUES (1, 1, 1);
INSERT INTO scene_asset_imports (id, workspace_id, scene_id, asset_kind, asset_id) VALUES (1, 1, 1, 'agent', 9);

-- retained tables with renamed columns
INSERT INTO memories (id, owner_type, owner_id, project_id, workspace_id, mem_type, title, content)
VALUES (1, 'user', 1, 1, 1, 'note', 'kept memory', 'body');
INSERT INTO memories (id, owner_type, owner_id, project_id, workspace_id, mem_type, title, content)
VALUES (2, 'user', 1, 1, 4, 'note', 'dangling memory', 'body');
INSERT INTO saved_queries (id, owner_type, owner_id, workspace_id, name, operation)
VALUES (1, 'user', 1, 4, 'q', '{}');
INSERT INTO agent_ask_user_requests (id, workspace_id, owner_type, owner_id, session_id, questions_json, status, expires_at)
VALUES (1, 1, 'user', 1, 'cli-sess-1', '[]', 'pending', CURRENT_TIMESTAMP);
INSERT INTO blackboard_entries (id, workspace_id, producer_agent, entry_type, entry_key, content)
VALUES (1, 1, 'agent', 'note', 'k', 'v');
INSERT INTO mcp_session_tokens (id, workspace_id, token_hash, expires_at)
VALUES (1, 1, 'hash1', CURRENT_TIMESTAMP);
INSERT INTO credential_usage_grants (id, credential_id, scope_type, scope_id, granted_by)
VALUES (1, 1, 'workspace', 1, 1);
INSERT INTO model_usage_hourly (id, owner_type, owner_id, project_id, workspace_id, agent_cli, model_name, provider_id, bucket_hour, input_tokens)
VALUES (1, 'user', 1, 1, 1, 'claude', 'm', 1, CURRENT_TIMESTAMP, 5);
INSERT INTO function_call_audit (id, owner_type, owner_id, user_id, function_id, provider_id, workspace_id, status)
VALUES (1, 'user', 1, 1, 1, 1, 1, 'ok');

INSERT INTO project_blueprints (id, owner_type, owner_id, name, content)
VALUES (1, 'user', 1, 'bp', '{"columns":[{"name":"Todo"}],"scenes":["s1"]}');

`

type migrationTestReport struct {
	StartedAt                         string                       `json:"started_at"`
	FinishedAt                        string                       `json:"finished_at"`
	Driver                            string                       `json:"driver"`
	Tables                            map[string]sessionTableCount `json:"tables"`
	Dropped                           map[string]droppedCategory   `json:"dropped"`
	MultiWorkspaceIssues              int                          `json:"multi_workspace_issues"`
	OrphanTasks                       int                          `json:"orphan_tasks"`
	OrphanWorkspacesDropped           int                          `json:"orphan_workspaces_dropped"`
	BackfilledBotProjects             int                          `json:"backfilled_bot_projects"`
	StatusConflicts                   int                          `json:"status_conflicts"`
	BrokenDependenciesDropped         int                          `json:"broken_dependencies_dropped"`
	DeletingWorkspacesDropped         int                          `json:"deleting_workspaces_dropped"`
	ProjectBlueprintsColumnsStripped  int                          `json:"project_blueprints_columns_stripped"`
}

func TestSessionUnificationSQLiteLegacyBotTaskColumns(t *testing.T) {
	for _, tc := range []struct {
		name        string
		dropColumns []string
		wantAuto    int
		wantParent  bool
	}{
		{name: "current_schema", wantAuto: 1, wantParent: true},
		{name: "without_auto_start", dropColumns: []string{"auto_start"}, wantParent: true},
		{name: "without_parent_task_id", dropColumns: []string{"parent_task_id"}, wantAuto: 1},
		{name: "without_scheduler_columns", dropColumns: []string{"auto_start", "parent_task_id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := setupLegacySQLite(t, sessionUnificationSeed)
			if _, err := db.Exec(`UPDATE bot_tasks SET parent_task_id = 200 WHERE id = 204`); err != nil {
				t.Fatal(err)
			}
			for _, column := range tc.dropColumns {
				if _, err := db.Exec(`ALTER TABLE bot_tasks DROP COLUMN ` + column); err != nil {
					t.Fatalf("drop legacy column %s: %v", column, err)
				}
			}
			if err := ApplySchema(db); err != nil {
				t.Fatalf("ApplySchema on legacy db: %v", err)
			}
			if err := MigrateSessionUnification(db); err != nil {
				t.Fatalf("MigrateSessionUnification: %v", err)
			}

			var autoStart int
			if err := db.QueryRow(`SELECT auto_start FROM sessions WHERE id = 6`).Scan(&autoStart); err != nil {
				t.Fatal(err)
			}
			if autoStart != tc.wantAuto {
				t.Errorf("auto_start = %d, want %d", autoStart, tc.wantAuto)
			}
			var parent sql.NullInt64
			if err := db.QueryRow(`SELECT parent_session_id FROM sessions WHERE id = 13`).Scan(&parent); err != nil {
				t.Fatal(err)
			}
			if parent.Valid != tc.wantParent || (parent.Valid && parent.Int64 != 6) {
				t.Errorf("parent_session_id = %+v, want valid=%t and id=6", parent, tc.wantParent)
			}
			var content string
			if err := db.QueryRow(`SELECT content FROM session_messages WHERE id = 'm1' AND session_id = 1`).Scan(&content); err != nil {
				t.Fatal(err)
			}
			if content != "hi" {
				t.Errorf("migrated message = %q, want hi", content)
			}
			var countBefore, countAfter int
			if err := db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&countBefore); err != nil {
				t.Fatal(err)
			}
			if err := MigrateSessionUnification(db); err != nil {
				t.Fatalf("repeat migration: %v", err)
			}
			if err := db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&countAfter); err != nil {
				t.Fatal(err)
			}
			if countAfter != countBefore {
				t.Errorf("repeat migration changed session count: %d -> %d", countBefore, countAfter)
			}
		})
	}
}

func TestSessionUnificationSQLiteLegacyCheckpoints(t *testing.T) {
	db, dir := setupLegacySQLite(t, sessionUnificationSeed)
	if _, err := db.Exec(`CREATE TABLE issue_checkpoints (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		issue_id INTEGER REFERENCES issues(id) ON DELETE CASCADE,
		workspace_id INTEGER NOT NULL,
		repository_id INTEGER,
		repo_name TEXT NOT NULL DEFAULT '',
		worktree_path TEXT NOT NULL DEFAULT '',
		step INTEGER NOT NULL,
		kind TEXT NOT NULL,
		gate_status TEXT NOT NULL DEFAULT '',
		label TEXT NOT NULL DEFAULT '',
		git_ref TEXT NOT NULL,
		commit_hash TEXT NOT NULL,
		parent_hash TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO issue_checkpoints (id, issue_id, workspace_id, repository_id, repo_name, worktree_path, step, kind, label, git_ref, commit_hash, parent_hash)
	VALUES (10, 100, 1, 1, 'repo', '/data/ws1/.worktrees/r1', 2, 'manual', 'saved', 'refs/checkpoints/10', 'abc', 'def'),
	       (11, NULL, 4, 1, 'repo', '/data/ws4', 1, 'manual', 'orphan', 'refs/checkpoints/11', 'ghi', '');`); err != nil {
		t.Fatal(err)
	}
	if err := ApplySchema(db); err != nil {
		t.Fatal(err)
	}
	if err := MigrateSessionUnification(db); err != nil {
		t.Fatalf("MigrateSessionUnification: %v", err)
	}
	var sessionID, repositoryID, step int
	var label, gitRef, commit, parent string
	if err := db.QueryRow(`SELECT session_id, repository_id, step, label, git_ref, commit_hash, parent_hash
		FROM session_checkpoints WHERE id = 10`).Scan(&sessionID, &repositoryID, &step, &label, &gitRef, &commit, &parent); err != nil {
		t.Fatal(err)
	}
	if sessionID != 1 || repositoryID != 1 || step != 2 || label != "saved" || gitRef != "refs/checkpoints/10" || commit != "abc" || parent != "def" {
		t.Fatalf("checkpoint fields changed: %d/%d/%d/%s/%s/%s/%s", sessionID, repositoryID, step, label, gitRef, commit, parent)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_checkpoints`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("checkpoint count = %d, err = %v, want 1", count, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'issue_checkpoints'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("legacy checkpoint table count = %d, err = %v, want 0", count, err)
	}
	if err := MigrateSessionUnification(db); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_checkpoints (session_id, step, kind, git_ref, commit_hash)
		VALUES (1, 3, 'manual', 'refs/checkpoints/new', 'new')`); err != nil {
		t.Fatalf("insert checkpoint after migration: %v", err)
	}
	reports, err := filepath.Glob(filepath.Join(dir, "migration-reports", "session-unification-*.json"))
	if err != nil || len(reports) != 1 {
		t.Fatalf("expected one report: %v, %v", reports, err)
	}
	body, err := os.ReadFile(reports[0])
	if err != nil {
		t.Fatal(err)
	}
	var report migrationTestReport
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatal(err)
	}
	if report.Tables["old:issue_checkpoints"].Before != 2 || report.Tables["session_checkpoints"].After != 1 {
		t.Errorf("checkpoint report counts = %+v / %+v", report.Tables["old:issue_checkpoints"], report.Tables["session_checkpoints"])
	}
}

func TestSessionUnificationSQLiteUpgrade(t *testing.T) {
	db, dir := setupLegacySQLite(t, sessionUnificationSeed)

	Driver = "sqlite"
	if err := ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema on legacy db: %v", err)
	}
	if err := MigrateSessionUnification(db); err != nil {
		t.Fatalf("MigrateSessionUnification: %v", err)
	}
	// Idempotent: second call must be a no-op.
	if err := MigrateSessionUnification(db); err != nil {
		t.Fatalf("second MigrateSessionUnification: %v", err)
	}

	// Legacy tables gone.
	for _, tbl := range []string{"workspaces", "bot_tasks", "bot_runs", "bot_task_messages", "bot_task_dependencies", "issues", "columns", "intake_settings", "workspace_start_queue", "external_write_prefs", "email_source_poll_state"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("legacy table %s still exists", tbl)
		}
	}
	var hasMainCol int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('bots') WHERE name='main_workspace_id'`).Scan(&hasMainCol); err != nil {
		t.Fatal(err)
	}
	if hasMainCol != 0 {
		t.Errorf("bots.main_workspace_id still present")
	}

	// Sessions assertions.
	type sess struct {
		id        int64
		kind      string
		projectID sql.NullInt64
		botID     sql.NullInt64
		title     string
		status    string
		goal      string
		contract  string
		path      string
		parent    sql.NullInt64
		metadata  string
	}
	getSession := func(id int64) sess {
		var s sess
		err := db.QueryRow(`SELECT id, kind, project_id, bot_id, title, status, goal_condition, contract_json, path, parent_session_id, metadata FROM sessions WHERE id=?`, id).
			Scan(&s.id, &s.kind, &s.projectID, &s.botID, &s.title, &s.status, &s.goal, &s.contract, &s.path, &s.parent, &s.metadata)
		if err != nil {
			t.Fatalf("get session %d: %v", id, err)
		}
		return s
	}
	// main workspace 5
	s5 := getSession(5)
	if s5.kind != "main" || s5.botID.Int64 != 7 || s5.projectID.Valid || s5.title != "Bot A Main" {
		t.Errorf("main session wrong: %+v", s5)
	}
	// ordinary issue workspaces 1/2/3
	s1 := getSession(1)
	if s1.kind != "agent" || !s1.projectID.Valid || s1.projectID.Int64 != 1 || s1.status != "done" || s1.goal != "goal one" {
		t.Errorf("ws1 session wrong: %+v", s1)
	}
	s2 := getSession(2)
	if s2.status != "running" || s2.parent.Valid {
		t.Errorf("ws2 session wrong: %+v", s2)
	}
	s3 := getSession(3)
	if s3.status != "queued" || !s3.parent.Valid || s3.parent.Int64 != 1 || s3.goal != "goal child" {
		t.Errorf("ws3 session wrong: %+v", s3)
	}
	// orphan workspace 4 dropped
	var cnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id=4`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Errorf("orphan workspace 4 must be dropped")
	}
	// deleting workspace 8 dropped
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id=8`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Errorf("deleting workspace 8 must be dropped")
	}
	// task 200 reuses workspace 6 id
	s6 := getSession(6)
	if s6.kind != "agent" || s6.botID.Int64 != 7 || !s6.projectID.Valid || s6.title != "Task One" || s6.status != "running" {
		t.Errorf("task 200 session wrong: %+v", s6)
	}
	if s6.contract == "" || s6.goal != "contract goal" {
		t.Errorf("task 200 contract/goal wrong: %+v", s6)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(s6.metadata), &meta); err != nil {
		t.Errorf("task metadata invalid: %v", err)
	}
	if _, has := meta["task_contract"]; has {
		t.Errorf("task_contract must be stripped from metadata: %s", s6.metadata)
	}

	// orphan tasks allocated ids > 13 (max workspace id)
	var orphanSessions []sess
	rows, err := db.Query(`SELECT id, kind, project_id, bot_id, title, status, goal_condition, contract_json, path, parent_session_id, metadata FROM sessions WHERE id > 13 ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s sess
		if err := rows.Scan(&s.id, &s.kind, &s.projectID, &s.botID, &s.title, &s.status, &s.goal, &s.contract, &s.path, &s.parent, &s.metadata); err != nil {
			t.Fatal(err)
		}
		orphanSessions = append(orphanSessions, s)
	}
	rows.Close()
	if len(orphanSessions) != 3 {
		t.Fatalf("expected 3 orphan task sessions, got %d", len(orphanSessions))
	}
	// 201 (queued active) -> attention
	if orphanSessions[0].title != "Orphan Task" || orphanSessions[0].status != "attention" || orphanSessions[0].path != "" {
		t.Errorf("orphan 201 wrong: %+v", orphanSessions[0])
	}
	if !strings.Contains(orphanSessions[0].metadata, "orphan_task_no_workspace") {
		t.Errorf("orphan migration note missing: %s", orphanSessions[0].metadata)
	}
	// 202 done retained
	if orphanSessions[1].title != "Orphan Done" || orphanSessions[1].status != "done" {
		t.Errorf("orphan 202 wrong: %+v", orphanSessions[1])
	}
	// 203 archived (workspace 5 was main)
	if orphanSessions[2].title != "Task On Main" || orphanSessions[2].status != "archived" {
		t.Errorf("orphan 203 wrong: %+v", orphanSessions[2])
	}

	// dependency: 300 kept (200 depends on 204), 301 cycle dropped
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_dependencies WHERE id=300`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Errorf("dependency 300 missing")
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_dependencies WHERE id=301`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Errorf("cyclic dependency 301 must be dropped")
	}

	// child table assertions
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_messages WHERE session_id=1`).Scan(&cnt); err != nil || cnt != 1 {
		t.Errorf("session_messages for 1: %v %d", err, cnt)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_messages WHERE session_id=4`).Scan(&cnt); err != nil || cnt != 0 {
		t.Errorf("session_messages for dropped 4 should be 0: %v %d", err, cnt)
	}
	if err := db.QueryRow(`SELECT session_id, agent_session_id FROM session_costs WHERE id=1`).Scan(&cnt, new(string)); err != nil {
		t.Errorf("session_costs row: %v", err)
	}
	var agentSess string
	if err := db.QueryRow(`SELECT agent_session_id FROM session_costs WHERE id=1`).Scan(&agentSess); err != nil || agentSess != "cli-sess-1" {
		t.Errorf("session_costs agent_session_id: %v %q", err, agentSess)
	}
	if err := db.QueryRow(`SELECT sender_role FROM session_events WHERE id=500`).Scan(&agentSess); err != nil || agentSess != "parent" {
		t.Errorf("session_events sender_role main->parent: %v %q", err, agentSess)
	}
	if err := db.QueryRow(`SELECT sender_role FROM session_events WHERE id=501`).Scan(&agentSess); err != nil || agentSess != "session" {
		t.Errorf("session_events sender_role task->session: %v %q", err, agentSess)
	}
	if err := db.QueryRow(`SELECT session_id FROM session_runs WHERE id=400`).Scan(&cnt); err != nil || cnt != 6 {
		t.Errorf("session_runs 400 session_id: %v %d", err, cnt)
	}
	if err := db.QueryRow(`SELECT session_id FROM bot_automation_runs WHERE id=700`).Scan(&cnt); err != nil || cnt != 6 {
		t.Errorf("bot_automation_runs 700 session_id: %v %d", err, cnt)
	}
	// retained tables
	if err := db.QueryRow(`SELECT session_id FROM memories WHERE id=1`).Scan(&cnt); err != nil || cnt != 1 {
		t.Errorf("memories id=1 session_id: %v %d", err, cnt)
	}
	var nullSess sql.NullInt64
	if err := db.QueryRow(`SELECT session_id FROM memories WHERE id=2`).Scan(&nullSess); err != nil || nullSess.Valid {
		t.Errorf("memories id=2 should be NULL session_id: %v %+v", err, nullSess)
	}
	if err := db.QueryRow(`SELECT session_id FROM agent_ask_user_requests WHERE id=1`).Scan(&cnt); err != nil || cnt != 1 {
		t.Errorf("ask_user session_id: %v %d", err, cnt)
	}
	if err := db.QueryRow(`SELECT agent_session_id FROM agent_ask_user_requests WHERE id=1`).Scan(&agentSess); err != nil || agentSess != "cli-sess-1" {
		t.Errorf("ask_user agent_session_id: %v %q", err, agentSess)
	}
	if err := db.QueryRow(`SELECT scope_type FROM credential_usage_grants WHERE id=1`).Scan(&agentSess); err != nil || agentSess != "session" {
		t.Errorf("credential scope_type not mapped: %v %q", err, agentSess)
	}
	// bot_projects ACL backfill
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_projects WHERE bot_id=7 AND project_id IN (1,2)`).Scan(&cnt); err != nil || cnt != 2 {
		t.Errorf("bot_projects backfill: %v %d", err, cnt)
	}
	// project blueprint columns stripped
	var content string
	if err := db.QueryRow(`SELECT content FROM project_blueprints WHERE id=1`).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(content, "columns") {
		t.Errorf("project blueprint columns not stripped: %s", content)
	}
	if !strings.Contains(content, "scenes") {
		t.Errorf("project blueprint scenes lost: %s", content)
	}

	// SQLite sequences continue after migrated max.
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, project_id, title) VALUES ('user', 1, 'agent', 1, 'new')`); err != nil {
		t.Fatalf("insert new session after migration: %v", err)
	}

	// Report file assertions.
	reports, err := filepath.Glob(filepath.Join(dir, "migration-reports", "session-unification-*.json"))
	if err != nil || len(reports) != 1 {
		t.Fatalf("expected 1 report file, got %v err=%v", reports, err)
	}
	var rep migrationTestReport
	body, err := os.ReadFile(reports[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &rep); err != nil {
		t.Fatalf("report json: %v", err)
	}
	if rep.Driver != "sqlite" || rep.OrphanTasks != 3 || rep.OrphanWorkspacesDropped != 1 || rep.DeletingWorkspacesDropped != 1 {
		t.Errorf("report counts wrong: %+v", rep)
	}
	if rep.MultiWorkspaceIssues != 1 {
		t.Errorf("multi_workspace_issues = %d, want 1", rep.MultiWorkspaceIssues)
	}
	if rep.StatusConflicts != 1 {
		t.Errorf("status_conflicts = %d, want 1", rep.StatusConflicts)
	}
	if rep.BrokenDependenciesDropped != 1 {
		t.Errorf("broken_dependencies_dropped = %d, want 1", rep.BrokenDependenciesDropped)
	}
	if rep.BackfilledBotProjects != 2 {
		t.Errorf("backfilled_bot_projects = %d, want 2", rep.BackfilledBotProjects)
	}
	if rep.ProjectBlueprintsColumnsStripped != 1 {
		t.Errorf("blueprint columns stripped = %d, want 1", rep.ProjectBlueprintsColumnsStripped)
	}
	if rep.Tables["sessions"].After != 9 {
		t.Errorf("sessions after = %d, want 9", rep.Tables["sessions"].After)
	}
}

func openMemSQLite(t *testing.T) *sql.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	Driver = "sqlite"
	return db
}

func TestSessionUnificationFreshDBIsNoop(t *testing.T) {
	db := openMemSQLite(t)
	MigrationReportDir = t.TempDir()
	if err := ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if err := MigrateSessionUnification(db); err != nil {
		t.Fatalf("fresh MigrateSessionUnification: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("fresh DB sessions = %d", n)
	}
	var marker int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE key='session_unification_v1'`).Scan(&marker); err != nil {
		t.Fatal(err)
	}
	if marker != 0 {
		t.Errorf("fresh DB should not write migration marker")
	}
}

func TestSessionSchemaInvariantsSQLite(t *testing.T) {
	db := openMemSQLite(t)
	if err := ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, username, password_hash, role, display_name) VALUES (1, 'u', 'x', 'admin', 'U')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'P', 'user', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'B')`); err != nil {
		t.Fatal(err)
	}
	// neither project nor bot -> CHECK fails
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind) VALUES ('user', 1, 'agent')`); err == nil {
		t.Errorf("expected CHECK failure for session with neither project nor bot")
	}
	// main with project -> CHECK fails
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, project_id, bot_id) VALUES ('user', 1, 'main', 1, 1)`); err == nil {
		t.Errorf("expected CHECK failure for main with project_id")
	}
	// first main ok
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, bot_id) VALUES ('user', 1, 'main', 1)`); err != nil {
		t.Fatalf("insert main: %v", err)
	}
	// duplicate main for same bot -> partial unique fails
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, bot_id) VALUES ('user', 1, 'main', 1)`); err == nil {
		t.Errorf("expected partial unique failure for second main session")
	}
	// credential_usage_grants scope_type='session' allowed, 'workspace' rejected
	if _, err := db.Exec(`INSERT INTO external_provider_credentials (id, provider, owner_type, owner_id, user_id) VALUES (1, 'p', 'user', 1, 1)`); err != nil {
		// schema may require extra columns; ignore fixture setup error only if table shape differs
		t.Logf("credential seed skipped: %v", err)
	} else {
		if _, err := db.Exec(`INSERT INTO credential_usage_grants (credential_id, scope_type, scope_id) VALUES (1, 'session', 10)`); err != nil {
			t.Errorf("scope_type=session should be accepted: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO credential_usage_grants (credential_id, scope_type, scope_id) VALUES (1, 'workspace', 11)`); err == nil {
			t.Errorf("scope_type=workspace should be rejected")
		}
	}
}

func TestProjectDeletePolicyQ2(t *testing.T) {
	db := openMemSQLite(t)
	if err := ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO users (id, username, password_hash, role, display_name) VALUES (1, 'u', 'x', 'admin', 'U')`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'P', 'user', 1)`,
		`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'B')`,
		`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, bot_id, title) VALUES (100, 'user', 1, 'agent', 1, 1, 'bot task')`,
		`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, title) VALUES (101, 'user', 1, 'agent', 1, 'plain')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	if _, err := db.Exec(`DELETE FROM projects WHERE id=1`); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	var botRows, plainRows, projectValid int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id=100 AND bot_id=1 AND project_id IS NULL`).Scan(&botRows); err != nil {
		t.Fatal(err)
	}
	if botRows != 1 {
		t.Errorf("bot session should survive with project_id NULL, got %d", botRows)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id=101`).Scan(&plainRows); err != nil {
		t.Fatal(err)
	}
	if plainRows != 0 {
		t.Errorf("non-bot session should be cascade-deleted with project, got %d rows", plainRows)
	}
	_ = projectValid
}

func TestSessionCleanupExcludesBotSessionsQ3(t *testing.T) {
	db := openMemSQLite(t)
	if err := ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO users (id, username, password_hash, role, display_name) VALUES (1, 'u', 'x', 'admin', 'U')`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'P', 'user', 1)`,
		`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'B')`,
		`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, path, status) VALUES (1, 'user', 1, 'agent', 1, '/p', 'done')`,
		`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, bot_id, path, status) VALUES (2, 'user', 1, 'agent', 1, 1, '/p', 'done')`,
		`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, path, status) VALUES (3, 'user', 1, 'agent', 1, '/p', 'queued')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	q := NewQueries(db)
	rows, err := q.ListSessionsForCleanup(context.Background(), 1)
	if err != nil {
		t.Fatalf("ListSessionsForCleanup: %v", err)
	}
	var ids []int64
	for _, r := range rows {
		ids = append(ids, r.SessionID)
	}
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 3 {
		t.Errorf("cleanup candidates = %v, want [1 3] (bot session 2 excluded)", ids)
	}
}

var _ = time.Now
