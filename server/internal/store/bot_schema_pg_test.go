package store_test

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

var botSchemaTables = []string{
	"bots",
	"bot_groups",
	"bot_group_members",
	"bot_group_messages",
	"bot_group_audit_events",
	"bot_projects",
	"session_runs",
	"session_events",
	"session_dependencies",
	"bot_automations",
	"bot_automation_runs",
	"bot_workflow_runs",
	"bot_workflow_steps",
	"bot_memories",
	"bot_chat_bindings",
	"bot_chat_requests",
	"bot_observe_configs",
	"bot_observe_messages",
	"im_bot_channel_capabilities",
	"bot_connectors",
	"bot_assets",
	"bot_asset_versions",
	"bot_audit_events",
	"bot_memory_versions",
	"bot_memory_upkeep_leases",
	"bot_safety_controls",
}

var retiredOpsSchemaTokens = []string{
	"ops_bots",
	"ops_publish_records",
	"ops_metrics_daily",
	"ops_engagements",
	"ops_browser_sessions",
	"ops_bot_id",
}

// TestBotSchemas_ParityAndNoOpsRemnants is the always-on static half of the
// dual-database verification: both schemas declare the same Bot tables, the
// schema-diff reports no Bot drift, and the retired Ops Bot tables/column are
// gone from both DDL files.
func TestBotSchemas_ParityAndNoOpsRemnants(t *testing.T) {
	schemas := []struct {
		name   string
		schema string
	}{
		{"sqlite", store.Schema},
		{"postgres", store.SchemaPostgres},
	}
	for _, tc := range schemas {
		for _, table := range botSchemaTables {
			if !strings.Contains(tc.schema, "CREATE TABLE IF NOT EXISTS "+table+" (") {
				t.Errorf("%s schema missing table %s", tc.name, table)
			}
		}
		for _, token := range retiredOpsSchemaTokens {
			if strings.Contains(tc.schema, token) {
				t.Errorf("%s schema still contains retired Ops Bot token %q", tc.name, token)
			}
		}
	}

	sqliteOnly, pgOnly, differing := store.SchemaDiff(store.Schema, store.SchemaPostgres)
	isBot := func(name string) bool { return name == "bots" || strings.HasPrefix(name, "bot_") }
	for _, name := range sqliteOnly {
		if isBot(name) {
			t.Errorf("Bot table %q present only in SQLite schema", name)
		}
	}
	for _, name := range pgOnly {
		if isBot(name) {
			t.Errorf("Bot table %q present only in PostgreSQL schema", name)
		}
	}
	for name := range differing {
		if isBot(name) {
			t.Errorf("Bot table %q differs between SQLite and PostgreSQL schemas", name)
		}
	}

	// PostgreSQL-specific structure: deferred FK, append-only trigger, and the
	// constraints that back the Bot invariants.
	for _, token := range []string{
		"fk_sessions_bot_id",
		"bot_audit_events_append_only",
		"trg_bot_audit_events_append_only",
		"idx_bot_projects_one_default",
		"idx_bot_automation_runs_idempotency",
		"idx_bot_asset_versions_applied",
		"UNIQUE(bot_id, kind, key)",
		"UNIQUE(bot_id, key)",
		"UNIQUE(bot_id, version)",
	} {
		if !strings.Contains(store.SchemaPostgres, token) {
			t.Errorf("PostgreSQL schema missing expected Bot contract token %q", token)
		}
	}
}

// TestBotSchemas_PostgresConstraints verifies the PostgreSQL sessions schema
// end to end: invariants (CHECK/partial unique) and the Q2 project-delete
// trigger. Auto-skips when Docker / NIUNIU_TEST_PG_DSN is unavailable.
func TestBotSchemas_PostgresConstraints(t *testing.T) {
	dsn := pgtest.NewSchemaDSN(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open pgx: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prev := store.Driver
	t.Cleanup(func() { store.Driver = prev })
	store.Driver = "postgres"

	if _, err := db.Exec(store.SchemaPostgres); err != nil {
		t.Fatalf("apply PG schema: %v", err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO users (id, username, password_hash, role, display_name) VALUES (1, 'u', 'x', 'admin', 'U')`)
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 1), (2, 'p2', 'user', 1)`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`)
	mustExec(`INSERT INTO bot_projects (bot_id, project_id, is_default) VALUES (1, 1, 1)`)
	if _, err := db.Exec(`INSERT INTO bot_projects (bot_id, project_id, is_default) VALUES (1, 2, 1)`); err == nil {
		t.Fatal("expected partial unique violation on bot_projects.is_default (pg)")
	}

	// main session unique + CHECK constraints.
	mustExec(`INSERT INTO sessions (id, owner_type, owner_id, kind, bot_id, title) VALUES (10, 'user', 1, 'main', 1, 'main')`)
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, bot_id, title) VALUES ('user', 1, 'main', 1, 'main2')`); err == nil {
		t.Fatal("expected partial unique violation on second main session (pg)")
	}
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind, project_id, bot_id) VALUES ('user', 1, 'main', 1, 1)`); err == nil {
		t.Fatal("expected CHECK violation for main with project_id (pg)")
	}
	if _, err := db.Exec(`INSERT INTO sessions (owner_type, owner_id, kind) VALUES ('user', 1, 'agent')`); err == nil {
		t.Fatal("expected CHECK violation for session without project/bot (pg)")
	}

	// Q2: deleting a project removes non-bot sessions, keeps bot sessions with NULL project.
	mustExec(`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, title) VALUES (20, 'user', 1, 'agent', 1, 'plain')`)
	mustExec(`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, bot_id, title) VALUES (21, 'user', 1, 'agent', 1, 1, 'bot task')`)
	mustExec(`DELETE FROM projects WHERE id = 1`)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = 20`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("non-bot session should be removed with project (pg): n=%d err=%v", n, err)
	}
	var botProject sql.NullInt64
	if err := db.QueryRow(`SELECT project_id FROM sessions WHERE id = 21`).Scan(&botProject); err != nil {
		t.Fatalf("bot session should survive project delete (pg): %v", err)
	}
	if botProject.Valid {
		t.Fatalf("bot session project_id = %v, want NULL", botProject)
	}
}
