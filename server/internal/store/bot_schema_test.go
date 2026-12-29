package store

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func openBotSchemaDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(Schema); err != nil {
		t.Fatalf("apply Schema: %v", err)
	}
	return db
}

func TestBotSchema_Constraints(t *testing.T) {
	db := openBotSchemaDB(t)

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 1)`)
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (2, 'p2', 'user', 1)`)
	mustExec(`INSERT INTO workspaces (id, name, path, owner_type, owner_id) VALUES (10, 'w10', '/w10', 'user', 1)`)
	mustExec(`INSERT INTO workspaces (id, name, path, owner_type, owner_id) VALUES (11, 'w11', '/w11', 'user', 1)`)
	mustExec(`INSERT INTO workspaces (id, name, path, owner_type, owner_id) VALUES (12, 'w12', '/w12', 'user', 1)`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id) VALUES (1, 'user', 1, 'b1', 10)`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (2, 'user', 1, 'b2')`)

	// main_workspace_id is 1:1 across bots.
	if _, err := db.Exec(`INSERT INTO bots (owner_type, owner_id, name, main_workspace_id) VALUES ('user', 1, 'b3', 10)`); err == nil {
		t.Fatal("expected unique violation on bots.main_workspace_id")
	}

	// NULL main_workspace_id is allowed for multiple bots.
	mustExec(`INSERT INTO bots (owner_type, owner_id, name, main_workspace_id) VALUES ('user', 1, 'b4', NULL)`)

	// bot_projects composite primary key rejects duplicates.
	mustExec(`INSERT INTO bot_projects (bot_id, project_id, is_default, role) VALUES (1, 1, 0, 'member')`)
	if _, err := db.Exec(`INSERT INTO bot_projects (bot_id, project_id, is_default, role) VALUES (1, 1, 0, 'member')`); err == nil {
		t.Fatal("expected primary key violation on bot_projects")
	}
	// Only one default association per bot.
	mustExec(`UPDATE bot_projects SET is_default = 1 WHERE bot_id = 1 AND project_id = 1`)
	if _, err := db.Exec(`INSERT INTO bot_projects (bot_id, project_id, is_default, role) VALUES (1, 2, 1, 'member')`); err == nil {
		t.Fatal("expected partial unique violation on bot_projects.is_default")
	}

	// bot_tasks: workspace_id is unique across tasks and task_type/status/source
	// enforce their closed sets.
	mustExec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		VALUES (1, 1, 'user', 1, 1, 11, 'agent', 't1', 'queued', 'user')`)
	if _, err := db.Exec(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		VALUES (1, 'user', 1, 1, 11, 'agent', 't2', 'queued', 'user')`); err == nil {
		t.Fatal("expected unique violation on bot_tasks.workspace_id")
	}
	if _, err := db.Exec(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		VALUES (1, 'user', 1, 'bogus', 't', 'queued', 'user')`); err == nil {
		t.Fatal("expected check violation on bot_tasks.task_type")
	}
	if _, err := db.Exec(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		VALUES (1, 'user', 1, 'terminal', 't', 'queued', 'bogus')`); err == nil {
		t.Fatal("expected check violation on bot_tasks.source")
	}
	// NULL workspace_id repeats are allowed.
	mustExec(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		VALUES (1, 'user', 1, 'terminal', 't3', 'queued', 'user')`)
	mustExec(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		VALUES (1, 'user', 1, 'terminal', 't4', 'queued', 'user')`)

	// bot_runs.project_id is NOT NULL.
	if _, err := db.Exec(`INSERT INTO bot_runs (bot_id, task_id, project_id) VALUES (1, 1, NULL)`); err == nil {
		t.Fatal("expected NOT NULL violation on bot_runs.project_id")
	}
	if _, err := db.Exec(`INSERT INTO bot_runs (bot_id, project_id, trigger_type, status)
		VALUES (1, 1, 'bogus', 'queued')`); err == nil {
		t.Fatal("expected check violation on bot_runs.trigger_type")
	}
	mustExec(`INSERT INTO bot_runs (bot_id, task_id, project_id, trigger_type, status, cost_usd, input_tokens, output_tokens, asset_version_digest, trace_id)
		VALUES (1, 1, 1, 'manual', 'queued', 0.5, 10, 20, 'digest', 'trace')`)

	// bot_tasks.bot_run_id references bot_runs via the deferred/inline FK.
	if _, err := db.Exec(`UPDATE bot_tasks SET bot_run_id = 999 WHERE id = 1`); err == nil {
		t.Fatal("expected FK violation on bot_tasks.bot_run_id")
	}
	mustExec(`UPDATE bot_tasks SET bot_run_id = 1 WHERE id = 1`)
}

func TestBotSchema_UpgradeMigrationIndexes(t *testing.T) {
	db := openSchemaSeededDB(t)
	// Simulate the pre-bot tables being present without their indexes.
	for _, idx := range []string{
		"idx_bots_owner",
		"idx_bot_projects_project",
		"idx_bot_projects_one_default",
		"idx_bot_tasks_bot_activity",
		"idx_bot_tasks_project_activity",
		"idx_bot_runs_bot_created",
		"idx_bot_runs_task",
		"idx_bot_runs_project_created",
		"idx_bot_runs_trace",
		"idx_bot_task_messages_task",
		"idx_bot_task_messages_bot_task_created",
		"idx_bot_task_messages_idempotency",
		"idx_bot_memories_scope",
		"idx_bot_memories_dedup",
		"idx_bot_memories_superseded",
		"idx_bot_memories_owner",
	} {
		if _, err := db.Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
			t.Fatalf("drop index %s: %v", idx, err)
		}
	}
	Migrate(db)
	for _, idx := range []string{
		"idx_bots_owner",
		"idx_bot_projects_project",
		"idx_bot_projects_one_default",
		"idx_bot_tasks_bot_activity",
		"idx_bot_tasks_project_activity",
		"idx_bot_runs_bot_created",
		"idx_bot_runs_task",
		"idx_bot_runs_project_created",
		"idx_bot_runs_trace",
		"idx_bot_task_messages_task",
		"idx_bot_task_messages_bot_task_created",
		"idx_bot_task_messages_idempotency",
		"idx_bot_memories_scope",
		"idx_bot_memories_dedup",
		"idx_bot_memories_superseded",
		"idx_bot_memories_owner",
	} {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("index %s missing after Migrate: %v", idx, err)
		}
	}
}

func TestBotSchema_UpgradeFromPreBotDB(t *testing.T) {
	db := openSchemaSeededDB(t)

	// Seed pre-existing data that must survive the upgrade.
	if _, err := db.Exec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'legacy', 'user', 1)`); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO workspaces (id, name, path, owner_type, owner_id) VALUES (10, 'legacy-ws', '/w10', 'user', 1)`); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}

	// Simulate a pre-Bot database without any Bot tables, indexes or triggers.
	allBotTables := []string{
		"bot_group_audit_events", "bot_group_messages", "bot_group_members", "bot_groups",
		"bot_workflow_steps", "bot_workflow_runs",
		"bot_safety_controls", "bot_memory_versions", "bot_audit_events",
		"bot_asset_versions", "bot_assets", "bot_connectors",
		"bot_chat_bindings", "bot_memories", "bot_automation_runs",
		"bot_automations", "bot_task_messages", "bot_runs", "bot_tasks", "bot_projects", "bots",
	}
	for _, table := range allBotTables {
		if _, err := db.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			t.Fatalf("drop table %s: %v", table, err)
		}
	}
	for _, table := range allBotTables {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err == nil {
			t.Fatalf("table %s should be absent before upgrade", table)
		}
	}

	// Startup runs the schema (CREATE TABLE IF NOT EXISTS) then Migrate.
	if err := ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	Migrate(db)

	for _, table := range allBotTables {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err != nil {
			t.Fatalf("table %s missing after upgrade: %v", table, err)
		}
	}
	for _, idx := range []string{
		"idx_bots_owner",
		"idx_bot_projects_project",
		"idx_bot_projects_one_default",
		"idx_bot_tasks_bot_activity",
		"idx_bot_tasks_project_activity",
		"idx_bot_runs_bot_created",
		"idx_bot_runs_task",
		"idx_bot_runs_project_created",
		"idx_bot_runs_trace",
		"idx_bot_task_messages_task",
		"idx_bot_task_messages_bot_task_created",
		"idx_bot_task_messages_idempotency",
		"idx_bot_automations_bot",
		"idx_bot_automations_owner",
		"idx_bot_automations_enabled_next",
		"idx_bot_automation_runs_automation_created",
		"idx_bot_automation_runs_bot_created",
		"idx_bot_automation_runs_owner",
		"idx_bot_automation_runs_idempotency",
		"idx_bot_workflow_runs_automation_run",
		"idx_bot_workflow_runs_bot_created",
		"idx_bot_workflow_runs_owner",
		"idx_bot_workflow_runs_status_wake",
		"idx_bot_workflow_runs_idempotency",
		"idx_bot_workflow_steps_run_status",
		"idx_bot_memories_scope",
		"idx_bot_memories_dedup",
		"idx_bot_memories_superseded",
		"idx_bot_memories_owner",
		"idx_bot_chat_bindings_bot",
		"idx_bot_chat_bindings_channel",
		"idx_bot_connectors_bot",
		"idx_bot_assets_bot_kind",
		"idx_bot_assets_owner",
		"idx_bot_asset_versions_asset",
		"idx_bot_asset_versions_bot",
		"idx_bot_asset_versions_applied",
		"idx_bot_audit_events_bot",
		"idx_bot_audit_events_owner",
		"idx_bot_memory_versions_bot",
		"idx_bot_safety_controls_owner",
		"idx_bot_groups_owner",
		"idx_bot_group_members_bot",
		"idx_bot_group_messages_group_id",
		"idx_bot_group_messages_idempotency",
		"idx_bot_group_audit_events_owner",
		"idx_bot_group_audit_events_group",
	} {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("index %s missing after upgrade: %v", idx, err)
		}
	}
	for _, trig := range []string{"trg_bot_audit_events_no_update", "trg_bot_audit_events_no_delete"} {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='trigger' AND name=?`, trig).Scan(&name); err != nil {
			t.Fatalf("trigger %s missing after upgrade: %v", trig, err)
		}
	}

	// Legacy data is intact.
	var projectName string
	if err := db.QueryRow(`SELECT name FROM projects WHERE id = 1`).Scan(&projectName); err != nil || projectName != "legacy" {
		t.Fatalf("legacy project lost after upgrade: name=%q err=%v", projectName, err)
	}

	// New constraints are enforced on the upgraded DB.
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO workspaces (id, name, path, owner_type, owner_id) VALUES (11, 'w11', '/w11', 'user', 1)`); err != nil {
		t.Fatalf("seed workspace 11: %v", err)
	}
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id) VALUES (1, 'user', 1, 'b1', 10)`)
	if _, err := db.Exec(`INSERT INTO bots (owner_type, owner_id, name, main_workspace_id) VALUES ('user', 1, 'b2', 10)`); err == nil {
		t.Fatal("expected unique violation on bots.main_workspace_id after upgrade")
	}
	if _, err := db.Exec(`INSERT INTO bot_runs (bot_id, project_id) VALUES (1, NULL)`); err == nil {
		t.Fatal("expected NOT NULL violation on bot_runs.project_id after upgrade")
	}
	mustExec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		VALUES (1, 1, 'user', 1, 1, 11, 'agent', 't1', 'queued', 'user')`)
}
