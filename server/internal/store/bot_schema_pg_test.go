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
	"bot_tasks",
	"bot_runs",
	"bot_task_messages",
	"bot_task_dependencies",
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
		"fk_bot_tasks_bot_run_id",
		"bot_audit_events_append_only",
		"trg_bot_audit_events_append_only",
		"project_id            BIGINT NOT NULL",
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

// TestBotSchemas_PostgresConstraints verifies the PostgreSQL Bot DDL end to
// end: every table applies, every CHECK/UNIQUE/NOT NULL/FK constraint fires,
// and the append-only audit trigger plus Bot-delete cascade behave correctly.
// Auto-skips when Docker / NIUNIU_TEST_PG_DSN is unavailable.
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
	mustFail := func(label, q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err == nil {
			t.Fatalf("expected failure: %s (%q)", label, q)
		}
	}

	// Every Bot table exists in the isolated PG schema.
	for _, table := range botSchemaTables {
		var n int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1`,
			table,
		).Scan(&n); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if n != 1 {
			t.Errorf("PG table %s missing (count=%d)", table, n)
		}
	}

	// Seed base rows.
	mustExec(`INSERT INTO projects (id, name) VALUES (1, 'p1'), (2, 'p2')`)
	mustExec(`INSERT INTO workspaces (id, name, path) VALUES (10, 'w10', '/w10'), (11, 'w11', '/w11'), (12, 'w12', '/w12')`)
	mustExec(`INSERT INTO columns (id, project_id, name) VALUES (1, 1, 'Todo')`)
	mustExec(`INSERT INTO issues (id, column_id, title) VALUES (1, 1, 'tracked issue')`)
	mustExec(`INSERT INTO im_bot_channels (id, channel_type, name) VALUES (1, 'lark', 'pg-ch')`)

	// bots: unique main workspace, status/owner checks.
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id) VALUES (1, 'user', 1, 'b1', 10)`)
	mustFail("bots.main_workspace_id unique",
		`INSERT INTO bots (owner_type, owner_id, name, main_workspace_id) VALUES ('user', 1, 'b2', 10)`)
	mustFail("bots.status check",
		`INSERT INTO bots (owner_type, owner_id, name, status) VALUES ('user', 1, 'bad', 'weird')`)

	// bot_projects: composite PK + one default per bot.
	mustExec(`INSERT INTO bot_projects (bot_id, project_id, is_default) VALUES (1, 1, 1)`)
	mustFail("bot_projects composite PK",
		`INSERT INTO bot_projects (bot_id, project_id) VALUES (1, 1)`)
	mustFail("bot_projects one default",
		`INSERT INTO bot_projects (bot_id, project_id, is_default) VALUES (1, 2, 1)`)
	mustExec(`INSERT INTO bot_projects (bot_id, project_id, is_default) VALUES (1, 2, 0)`)

	// bot_tasks: unique workspace, closed sets, issue FK, bot_run deferred FK.
	mustExec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, issue_id, workspace_id, task_type, title, status, source)
		VALUES (1, 1, 'user', 1, 1, 1, 11, 'agent', 't1', 'queued', 'user')`)
	mustFail("bot_tasks.workspace_id unique",
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		 VALUES (1, 'user', 1, 1, 11, 'agent', 't2', 'queued', 'user')`)
	mustFail("bot_tasks.task_type check",
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		 VALUES (1, 'user', 1, 'bogus', 't', 'queued', 'user')`)
	mustFail("bot_tasks.source check",
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		 VALUES (1, 'user', 1, 'terminal', 't', 'queued', 'bogus')`)
	mustFail("bot_tasks.status check",
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		 VALUES (1, 'user', 1, 'terminal', 't', 'bogus', 'user')`)
	mustFail("bot_tasks.issue FK",
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, issue_id, task_type, title, status, source)
		 VALUES (1, 'user', 1, 999, 'terminal', 't', 'queued', 'user')`)
	mustFail("bot_tasks.bot_run_id deferred FK",
		`UPDATE bot_tasks SET bot_run_id = 999 WHERE id = 1`)

	// bot_runs: project_id NOT NULL + closed trigger/status sets.
	mustExec(`INSERT INTO bot_runs (id, bot_id, task_id, project_id, trigger_type, status, cost_usd, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, asset_version_digest, trace_id)
		VALUES (1, 1, 1, 1, 'manual', 'queued', 0.5, 10, 20, 2, 3, 'digest', 'trace')`)
	mustExec(`UPDATE bot_tasks SET bot_run_id = 1 WHERE id = 1`)
	mustFail("bot_runs.project_id NOT NULL",
		`INSERT INTO bot_runs (bot_id, project_id) VALUES (1, NULL)`)
	mustFail("bot_runs.trigger_type check",
		`INSERT INTO bot_runs (bot_id, project_id, trigger_type) VALUES (1, 1, 'bogus')`)
	mustFail("bot_runs.status check",
		`INSERT INTO bot_runs (bot_id, project_id, status) VALUES (1, 1, 'bogus')`)

	// bot_automations + bot_automation_runs: closed sets, idempotency unique.
	mustExec(`INSERT INTO bot_automations (id, bot_id, owner_type, owner_id, project_id, name, schedule_spec, trigger_spec, action_spec)
		VALUES (1, 1, 'user', 1, 1, 'auto', '{}', '{}', '{}')`)
	mustFail("bot_automations.enabled check",
		`INSERT INTO bot_automations (bot_id, owner_type, owner_id, name, enabled) VALUES (1, 'user', 1, 'bad', 2)`)
	mustExec(`INSERT INTO bot_automation_runs (id, automation_id, bot_id, owner_type, owner_id, trigger_type, idempotency_key, status)
		VALUES (1, 1, 1, 'user', 1, 'manual', 'key-1', 'success')`)
	mustFail("bot_automation_runs idempotency unique",
		`INSERT INTO bot_automation_runs (automation_id, bot_id, owner_type, owner_id, trigger_type, idempotency_key, status)
		 VALUES (1, 1, 'user', 1, 'manual', 'key-1', 'success')`)
	mustExec(`INSERT INTO bot_automation_runs (automation_id, bot_id, owner_type, owner_id, trigger_type, status)
		VALUES (1, 1, 'user', 1, 'manual', 'success')`)
	mustExec(`INSERT INTO bot_automation_runs (automation_id, bot_id, owner_type, owner_id, trigger_type, status)
		VALUES (1, 1, 'user', 1, 'manual', 'success')`)
	mustFail("bot_automation_runs.status check",
		`INSERT INTO bot_automation_runs (automation_id, bot_id, owner_type, owner_id, trigger_type, status)
		 VALUES (1, 1, 'user', 1, 'manual', 'bogus')`)
	mustFail("bot_automation_runs.trigger_type check",
		`INSERT INTO bot_automation_runs (automation_id, bot_id, owner_type, owner_id, trigger_type)
		 VALUES (1, 1, 'user', 1, 'bogus')`)

	// bot_memories: four scopes, confidence range, source set, supersede FK.
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (1, 1, 'user', 1, 'bot', 0, 'bot fact')`)
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (2, 1, 'user', 1, 'project', 1, 'project fact')`)
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (3, 1, 'user', 1, 'user', 1, 'user fact')`)
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (4, 1, 'user', 1, 'run', 1, 'run fact')`)
	mustExec(`UPDATE bot_memories SET superseded_by = 2 WHERE id = 1`)
	mustFail("bot_memories.scope check",
		`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (1, 'user', 1, 'global', 0, 'x')`)
	mustFail("bot_memories.confidence check",
		`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content, confidence) VALUES (1, 'user', 1, 'bot', 0, 'x', 1.5)`)
	mustFail("bot_memories.source_type check",
		`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content, source_type) VALUES (1, 'user', 1, 'bot', 0, 'x', 'rumor')`)
	mustFail("bot_memories.superseded_by FK",
		`UPDATE bot_memories SET superseded_by = 999 WHERE id = 2`)

	// bot_chat_bindings: purpose set, uniqueness, channel FK.
	mustExec(`INSERT INTO bot_chat_bindings (id, bot_id, channel_id, external_chat_id, purpose) VALUES (1, 1, 1, 'oc_1', 'main')`)
	mustFail("bot_chat_bindings unique",
		`INSERT INTO bot_chat_bindings (bot_id, channel_id, external_chat_id, purpose) VALUES (1, 1, 'oc_1', 'main')`)
	mustFail("bot_chat_bindings.purpose check",
		`INSERT INTO bot_chat_bindings (bot_id, channel_id, external_chat_id, purpose) VALUES (1, 1, 'oc_2', 'bogus')`)
	mustFail("bot_chat_bindings channel FK",
		`INSERT INTO bot_chat_bindings (bot_id, channel_id, external_chat_id, purpose) VALUES (1, 999, 'oc_3', 'main')`)

	// bot_connectors: kind set, unique (bot, key).
	mustExec(`INSERT INTO bot_connectors (id, bot_id, kind, "key", target_ref, allowed_operations) VALUES (1, 1, 'integration', 'gh', 'github', '["listIssues"]')`)
	mustFail("bot_connectors unique",
		`INSERT INTO bot_connectors (bot_id, kind, "key", target_ref, allowed_operations) VALUES (1, 'integration', 'gh', 'github', '["listIssues"]')`)
	mustFail("bot_connectors.kind check",
		`INSERT INTO bot_connectors (bot_id, kind, "key") VALUES (1, 'bogus', 'k2')`)

	// bot_assets + versions: unique (bot, kind, key), applied-version partial unique.
	mustExec(`INSERT INTO bot_assets (id, bot_id, owner_type, owner_id, kind, "key", content, current_version) VALUES (1, 1, 'user', 1, 'soul_learned', 'default', 'v1', 1)`)
	mustFail("bot_assets unique",
		`INSERT INTO bot_assets (bot_id, owner_type, owner_id, kind, "key", content) VALUES (1, 'user', 1, 'soul_learned', 'default', 'dup')`)
	mustFail("bot_assets.kind check",
		`INSERT INTO bot_assets (bot_id, owner_type, owner_id, kind, "key", content) VALUES (1, 'user', 1, 'governance_policy', 'default', 'x')`)
	mustExec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status, author, eval_status) VALUES (1, 1, 1, 'v1', 'applied', 'bot', 'passed')`)
	mustFail("bot_asset_versions applied unique",
		`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 1, 'dup', 'applied')`)
	mustExec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 2, 'p1', 'pending')`)
	mustExec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 2, 'p2', 'pending')`)
	mustFail("bot_asset_versions.status check",
		`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 3, 'x', 'bogus')`)
	mustFail("bot_asset_versions.author check",
		`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, author) VALUES (1, 1, 3, 'x', 'external')`)
	mustFail("bot_asset_versions.eval_status check",
		`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, eval_status) VALUES (1, 1, 3, 'x', 'bogus')`)

	// bot_memory_versions: unique (bot, version), closed kind/author sets.
	mustExec(`INSERT INTO bot_memory_versions (id, bot_id, owner_type, owner_id, version, kind, author, source_type) VALUES (1, 1, 'user', 1, 1, 'upkeep', 'system', 'memory_upkeep')`)
	mustFail("bot_memory_versions unique",
		`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version) VALUES (1, 'user', 1, 1)`)
	mustFail("bot_memory_versions.kind check",
		`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, kind) VALUES (1, 'user', 1, 2, 'bogus')`)
	mustFail("bot_memory_versions.author check",
		`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, author) VALUES (1, 'user', 1, 2, 'external')`)

	// bot_memory_upkeep_leases: one row per bot, owner_type check, cascade.
	mustExec(`INSERT INTO bot_memory_upkeep_leases (bot_id, owner_type, owner_id, holder, lease_expires_at_ms) VALUES (1, 'user', 1, 'instance-a', 123456)`)
	mustFail("bot_memory_upkeep_leases unique",
		`INSERT INTO bot_memory_upkeep_leases (bot_id, owner_type, owner_id, holder) VALUES (1, 'user', 1, 'dup')`)
	mustFail("bot_memory_upkeep_leases.owner_type check",
		`INSERT INTO bot_memory_upkeep_leases (bot_id, owner_type, owner_id, holder) VALUES (99, 'bogus', 1, 'x')`)

	// bot_safety_controls: owner-level unique row, closed enabled set.
	mustExec(`INSERT INTO bot_safety_controls (id, owner_type, owner_id, kill_switch_enabled, reason) VALUES (1, 'user', 1, 0, '')`)
	mustFail("bot_safety_controls owner unique",
		`INSERT INTO bot_safety_controls (owner_type, owner_id) VALUES ('user', 1)`)
	mustFail("bot_safety_controls.kill_switch check",
		`UPDATE bot_safety_controls SET kill_switch_enabled = 2 WHERE id = 1`)

	// bot_audit_events: outcome set + append-only trigger + Bot-delete cascade.
	mustExec(`INSERT INTO bot_audit_events (id, bot_id, owner_type, owner_id, event_type, actor, outcome) VALUES (1, 1, 'user', 1, 'asset_update', 'bot', 'allowed')`)
	mustFail("bot_audit_events.outcome check",
		`INSERT INTO bot_audit_events (bot_id, owner_type, owner_id, event_type, actor, outcome) VALUES (1, 'user', 1, 'x', 'bot', 'maybe')`)
	mustFail("bot_audit_events UPDATE rejected",
		`UPDATE bot_audit_events SET outcome = 'denied' WHERE id = 1`)
	mustFail("bot_audit_events DELETE rejected while Bot exists",
		`DELETE FROM bot_audit_events WHERE id = 1`)
	mustExec(`DELETE FROM bots WHERE id = 1`)
	for _, table := range []string{
		"bot_projects", "bot_tasks", "bot_runs", "bot_automations", "bot_automation_runs",
		"bot_workflow_runs", "bot_workflow_steps",
		"bot_memories", "bot_chat_bindings", "bot_connectors", "bot_assets",
		"bot_asset_versions", "bot_audit_events", "bot_memory_versions", "bot_memory_upkeep_leases",
	} {
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
			t.Fatalf("count %s after cascade: %v", table, err)
		}
		if count != 0 {
			t.Errorf("expected cascade delete of %s, got %d rows", table, count)
		}
	}
}
