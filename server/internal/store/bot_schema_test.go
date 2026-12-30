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
	db.SetMaxOpenConns(1)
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
	mustExec(`INSERT INTO users (id, username, password_hash, role, display_name) VALUES (1, 'u', 'x', 'admin', 'U')`)
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 1)`)
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (2, 'p2', 'user', 1)`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (2, 'user', 1, 'b2')`)

	// Main session: per-Bot partial unique index on sessions(bot_id) WHERE kind='main'.
	mustExec(`INSERT INTO sessions (id, owner_type, owner_id, kind, bot_id, title) VALUES (10, 'user', 1, 'main', 1, 'b1 main')`)
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, bot_id, title) VALUES ('user', 1, 'main', 1, 'b1 main 2')`); err == nil {
		t.Fatal("expected partial unique violation on second main session for bot 1")
	}
	mustExec(`INSERT INTO sessions (id, owner_type, owner_id, kind, bot_id, title) VALUES (11, 'user', 1, 'main', 2, 'b2 main')`)

	// main session may not carry a project_id.
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, project_id, bot_id) VALUES ('user', 1, 'main', 1, 1)`); err == nil {
		t.Fatal("expected CHECK violation for main session with project_id")
	}
	// every session needs project_id or bot_id.
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind) VALUES ('user', 1, 'agent')`); err == nil {
		t.Fatal("expected CHECK violation for session without project or bot")
	}

	// bot_projects composite primary key + single default.
	mustExec(`INSERT INTO bot_projects (bot_id, project_id, is_default, role) VALUES (1, 1, 0, 'member')`)
	if _, err := db.Exec(`INSERT INTO bot_projects (bot_id, project_id, is_default, role) VALUES (1, 1, 0, 'member')`); err == nil {
		t.Fatal("expected primary key violation on bot_projects")
	}
	mustExec(`UPDATE bot_projects SET is_default = 1 WHERE bot_id = 1 AND project_id = 1`)
	if _, err := db.Exec(`INSERT INTO bot_projects (bot_id, project_id, is_default, role) VALUES (1, 2, 1, 'member')`); err == nil {
		t.Fatal("expected partial unique violation on bot_projects.is_default")
	}

	// session (task) closed sets: kind/source/status.
	mustExec(`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, bot_id, title, status, source) VALUES (20, 'user', 1, 'agent', 1, 1, 't1', 'queued', 'user')`)
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, project_id, bot_id, title, status, source) VALUES ('user', 1, 'bogus', 1, 1, 't', 'queued', 'user')`); err == nil {
		t.Fatal("expected CHECK violation on sessions.kind")
	}
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, project_id, bot_id, title, status, source) VALUES ('user', 1, 'terminal', 1, 1, 't', 'queued', 'bogus')`); err == nil {
		t.Fatal("expected CHECK violation on sessions.source")
	}

	// session_runs: nullable project_id, closed trigger/status sets.
	if _, err := db.Exec(`INSERT INTO session_runs (bot_id, session_id, project_id, trigger_type, status) VALUES (1, 20, NULL, 'bogus', 'queued')`); err == nil {
		t.Fatal("expected check violation on session_runs.trigger_type")
	}
	if _, err := db.Exec(`INSERT INTO session_runs (bot_id, session_id, project_id, trigger_type, status) VALUES (1, 20, NULL, 'manual', 'bogus')`); err == nil {
		t.Fatal("expected check violation on session_runs.status")
	}
	mustExec(`INSERT INTO session_runs (id, bot_id, session_id, project_id, trigger_type, status, cost_usd, input_tokens, output_tokens, asset_version_digest, trace_id)
		VALUES (1, 1, 20, 1, 'manual', 'queued', 0.5, 10, 20, 'digest', 'trace')`)
}

func TestBotSchema_UpgradeMigrationIndexes(t *testing.T) {
	db := openSchemaSeededDB(t)
	indexes := []string{
		"idx_bots_owner",
		"idx_bot_projects_project",
		"idx_bot_projects_one_default",
		"idx_bot_memories_scope",
		"idx_bot_memories_dedup",
		"idx_bot_memories_superseded",
		"idx_bot_memories_owner",
		"idx_bot_assets_bot_kind",
		"idx_bot_chat_bindings_bot",
		"idx_bot_connectors_bot",
		"idx_bot_automation_runs_approval",
		"idx_bot_audit_events_bot",
	}
	for _, idx := range indexes {
		if _, err := db.Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
			t.Fatalf("drop index %s: %v", idx, err)
		}
	}
	Migrate(db)
	for _, idx := range indexes {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("index %s missing after Migrate: %v", idx, err)
		}
	}
}

func TestBotSchema_UpgradeFromPreBotDB(t *testing.T) {
	db := openSchemaSeededDB(t)

	if _, err := db.Exec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'legacy', 'user', 1)`); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	// Simulate a pre-Bot database without any Bot tables, indexes or triggers.
	allBotTables := []string{
		"session_events", "session_dependencies", "session_runs",
		"bot_group_audit_events", "bot_group_messages", "bot_group_members", "bot_groups",
		"bot_workflow_steps", "bot_workflow_runs",
		"bot_safety_controls", "bot_memory_versions", "bot_audit_events",
		"bot_asset_versions", "bot_assets", "bot_connectors",
		"bot_chat_bindings", "bot_chat_requests", "bot_observe_messages", "bot_observe_configs",
		"bot_memories", "bot_automation_dead_letters", "bot_automation_runs",
		"bot_automations", "bot_projects", "bots",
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
	for _, trig := range []string{"trg_bot_audit_events_no_update", "trg_bot_audit_events_no_delete"} {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='trigger' AND name=?`, trig).Scan(&name); err != nil {
			t.Fatalf("trigger %s missing after upgrade: %v", trig, err)
		}
	}
	var projectName string
	if err := db.QueryRow(`SELECT name FROM projects WHERE id = 1`).Scan(&projectName); err != nil || projectName != "legacy" {
		t.Fatalf("legacy project lost after upgrade: name=%q err=%v", projectName, err)
	}
}
