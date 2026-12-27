package migration

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read testdata %s: %v", name, err)
	}
	return string(data)
}

// TestPostgresUpgradeFromV0811 reproduces a team-edition PostgreSQL database
// created by the released v0.8.11 schema (pre Bot/IM convergence, with legacy
// im_bot_* tables and retired Ops Bot tables), then runs the current main
// startup migration chain and verifies the upgraded schema, data preservation,
// legacy IM chat migration, constraints/trigger and restart idempotency.
// Auto-skips when Docker / NIUNIU_TEST_PG_DSN is unavailable.
func TestPostgresUpgradeFromV0811(t *testing.T) {
	dsn := pgtest.NewSchemaDSN(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open pg: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prev := store.Driver
	t.Cleanup(func() { store.Driver = prev })
	store.Driver = "postgres"

	if _, err := db.Exec(readTestdata(t, "schema_postgres_v0.8.11.sql")); err != nil {
		t.Fatalf("apply v0.8.11 schema: %v", err)
	}
	if _, err := db.Exec(readTestdata(t, "seed_v0811.sql")); err != nil {
		t.Fatalf("seed v0.8.11 data: %v", err)
	}

	// Pre-upgrade sanity: Bot/IM convergence tables do not exist yet while the
	// legacy IM tables and retired Ops table do.
	for _, table := range []string{"bots", "bot_projects", "bot_chat_bindings", "bot_chat_requests", "bot_observe_configs", "bot_observe_messages", "im_bot_channel_capabilities"} {
		if tableExists(t, db, table) {
			t.Fatalf("pre-upgrade schema unexpectedly has table %s", table)
		}
	}
	for _, table := range []string{"im_bot_channels", "im_bot_chats", "im_bot_threads", "im_bot_chat_messages", "ops_bots"} {
		if !tableExists(t, db, table) {
			t.Fatalf("pre-upgrade schema missing table %s", table)
		}
	}

	ctx := context.Background()
	tmp := t.TempDir()
	cfg := &config.Config{
		Auth:    config.AuthConfig{Enabled: false, SingleUser: config.UserConfig{Username: "local"}},
		DataDir: tmp,
	}
	runUpgrade := func() error {
		// Mirrors cmd/niuniu main.go (store.Open -> migration.*) and
		// internal/server.New (store.Migrate).
		if err := store.ApplySchema(db); err != nil {
			return fmt.Errorf("store.ApplySchema: %w", err)
		}
		q := store.NewQueries(db)
		if err := MigrateWTToWorktrees(ctx, q); err != nil {
			return fmt.Errorf("MigrateWTToWorktrees: %w", err)
		}
		if err := MigrateOwnerModel(ctx, db, cfg, tmp); err != nil {
			return fmt.Errorf("MigrateOwnerModel: %w", err)
		}
		if err := MigrateDropLegacyPhase7(ctx, db); err != nil {
			return fmt.Errorf("MigrateDropLegacyPhase7: %w", err)
		}
		if err := MigrateDropWorkspacesHarnessID(ctx, db); err != nil {
			return fmt.Errorf("MigrateDropWorkspacesHarnessID: %w", err)
		}
		if err := MigrateDropWorkflowTables(ctx, db); err != nil {
			return fmt.Errorf("MigrateDropWorkflowTables: %w", err)
		}
		if err := MigrateDropLegacyOpsTables(ctx, db); err != nil {
			return fmt.Errorf("MigrateDropLegacyOpsTables: %w", err)
		}
		if err := MigrateCleanupTeamCLAUDEMD(ctx, db, tmp); err != nil {
			return fmt.Errorf("MigrateCleanupTeamCLAUDEMD: %w", err)
		}
		if err := MigrateDropHarnessSpecOwner(ctx, db); err != nil {
			return fmt.Errorf("MigrateDropHarnessSpecOwner: %w", err)
		}
		store.Migrate(db)
		return nil
	}

	if err := runUpgrade(); err != nil {
		t.Fatalf("upgrade from v0.8.11: %v", err)
	}

	// 1. Every Bot/IM convergence table exists after upgrade.
	wantTables := []string{
		"bots", "bot_projects", "bot_tasks", "bot_runs", "bot_memories",
		"bot_assets", "bot_asset_versions", "bot_audit_events", "bot_automations",
		"bot_automation_runs", "bot_automation_dead_letters", "bot_workflow_runs",
		"bot_workflow_steps", "bot_workspace_provenance", "bot_chat_bindings",
		"bot_chat_requests", "bot_observe_configs", "bot_observe_messages",
		"im_bot_channels", "im_bot_channel_capabilities", "bot_connectors",
		"bot_memory_versions", "bot_memory_upkeep_leases", "bot_safety_controls",
		"memory_events",
	}
	for _, table := range wantTables {
		if !tableExists(t, db, table) {
			t.Errorf("table %s missing after upgrade", table)
		}
	}

	// 2. Bot indexes, deferred FK, NOT NULL contract and append-only trigger.
	wantIndexes := []string{
		"idx_bots_owner",
		"idx_bot_projects_one_default",
		"idx_bot_tasks_bot_activity",
		"idx_bot_runs_bot_created",
		"idx_bot_runs_trace",
		"idx_bot_memories_scope",
		"idx_bot_memories_active_scope",
		"idx_bot_chat_bindings_bot",
		"idx_bot_chat_bindings_channel",
		"idx_bot_chat_bindings_status",
		"idx_bot_chat_requests_owner",
		"idx_bot_chat_requests_channel",
		"idx_bot_observe_messages_dedupe",
		"idx_bot_asset_versions_applied",
		"idx_bot_audit_events_bot",
		"idx_bot_automations_enabled_next",
		"idx_bot_workflow_runs_idempotency",
	}
	for _, idx := range wantIndexes {
		if !indexExists(t, db, idx) {
			t.Errorf("index %s missing after upgrade", idx)
		}
	}
	if !triggerExists(t, db, "trg_bot_audit_events_append_only") {
		t.Error("trigger trg_bot_audit_events_append_only missing after upgrade")
	}
	if !constraintExists(t, db, "fk_bot_tasks_bot_run_id") {
		t.Error("deferred FK constraint fk_bot_tasks_bot_run_id missing after upgrade")
	}
	for _, con := range []string{
		"fk_workspaces_current_session_user_id",
		"fk_workspaces_created_by",
		"fk_issues_created_by",
		"fk_issue_checklists_brief_id",
		"fk_issues_completion_profile_id",
	} {
		if !constraintExists(t, db, con) {
			t.Errorf("deferred FK constraint %s missing after upgrade", con)
		}
	}
	var nullable string
	if err := db.QueryRow(`SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'bot_runs' AND column_name = 'project_id'`).Scan(&nullable); err != nil {
		t.Fatalf("inspect bot_runs.project_id: %v", err)
	}
	if nullable != "NO" {
		t.Errorf("bot_runs.project_id is_nullable = %s, want NO", nullable)
	}

	// 3. Retired Ops Bot tables are dropped; old data survives.
	for _, table := range []string{"ops_bots", "ops_publish_records", "ops_metrics_daily", "ops_engagements", "ops_browser_sessions"} {
		if tableExists(t, db, table) {
			t.Errorf("retired ops table %s still present after upgrade", table)
		}
	}
	assertScalar(t, db, `SELECT COUNT(*) FROM users WHERE username IN ('legacy-admin','legacy-member')`, 2, "legacy users")
	assertScalar(t, db, `SELECT COUNT(*) FROM organizations WHERE slug = 'legacy-org'`, 1, "legacy organization")
	assertScalar(t, db, `SELECT COUNT(*) FROM org_members`, 2, "legacy org members")
	assertScalar(t, db, `SELECT COUNT(*) FROM projects WHERE id IN (1,2)`, 2, "legacy projects")
	assertScalar(t, db, `SELECT COUNT(*) FROM project_members`, 1, "legacy project members")
	assertScalar(t, db, `SELECT COUNT(*) FROM issues WHERE title = 'legacy-issue'`, 1, "legacy issue")
	assertScalar(t, db, `SELECT COUNT(*) FROM workspaces WHERE id = 10 AND name = 'legacy-ws'`, 1, "legacy workspace")
	assertScalar(t, db, `SELECT COUNT(*) FROM im_bot_channels WHERE name = 'legacy-channel'`, 1, "legacy im_bot_channels")
	assertScalar(t, db, `SELECT COUNT(*) FROM im_bot_chats`, 1, "migrated legacy im_bot_chats cleaned; disabled retained")
	assertScalar(t, db, `SELECT COUNT(*) FROM im_bot_chats WHERE chat_ext_id = 'oc_legacy_off'`, 1, "disabled legacy chat retained")
	assertScalar(t, db, `SELECT COUNT(*) FROM im_bot_threads`, 0, "migrated legacy im_bot_threads cleaned")
	assertScalar(t, db, `SELECT COUNT(*) FROM im_bot_chat_messages`, 0, "migrated legacy im_bot_chat_messages cleaned")

	var scope, ownerType string
	var ownerID int64
	if err := db.QueryRow(`SELECT scope, owner_type, owner_id FROM im_bot_onboarding_tokens WHERE id = 1`).
		Scan(&scope, &ownerType, &ownerID); err != nil {
		t.Fatalf("legacy onboarding token missing: %v", err)
	}
	if scope != "project" || ownerType != "user" || ownerID != 1 {
		t.Errorf("legacy onboarding token backfill = %s/%s/%d, want project/user/1", scope, ownerType, ownerID)
	}

	// 4. Legacy IM chats migrated by MigrateIMBotLegacyChats: this upgrade has
	// no Bots yet, so the two active chats and the legacy thread become pending
	// bot_chat_requests for manual assignment; the disabled chat is skipped and
	// the migrated legacy chats/threads/messages are then cleaned up.
	assertScalar(t, db, `SELECT COUNT(*) FROM bot_chat_bindings`, 0, "bot_chat_bindings (no bots owned)")
	assertScalar(t, db, `SELECT COUNT(*) FROM bot_chat_requests WHERE status = 'pending'`, 3, "pending legacy chat/thread requests")
	assertScalar(t, db, `SELECT COUNT(*) FROM bot_chat_requests WHERE external_chat_id = 'oc_legacy_off'`, 0, "disabled legacy chat must not migrate")
	var note string
	if err := db.QueryRow(`SELECT sample_message FROM bot_chat_requests
		WHERE external_chat_id = 'oc_legacy_observe' AND external_thread_id = 'th_legacy_1'`).Scan(&note); err != nil {
		t.Fatalf("legacy thread request missing: %v", err)
	}
	if !strings.Contains(note, "no bot owned") || !strings.Contains(note, "issue #1") {
		t.Errorf("legacy thread request note = %q, want no-bot + issue #1", note)
	}

	// 5. Restarting the full migration chain is a no-op: every table keeps the
	// same row count, and re-running MigrateIMBotLegacyChats adds no requests.
	before := tableRowCounts(t, db)
	if err := runUpgrade(); err != nil {
		t.Fatalf("second upgrade pass: %v", err)
	}
	after := tableRowCounts(t, db)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("second startup mutated DB state:\nbefore=%v\nafter=%v", before, after)
	}
	for i := 0; i < 2; i++ {
		if err := store.MigrateIMBotLegacyChats(db); err != nil {
			t.Fatalf("MigrateIMBotLegacyChats rerun %d: %v", i+1, err)
		}
	}
	assertScalar(t, db, `SELECT COUNT(*) FROM bot_chat_requests`, 3, "requests after migration rerun")

	// 6. Constraints and audit trigger are enforced on the upgraded DB.
	execOK(t, db, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1000, 'user', 1, 'upgraded-bot')`)
	execFail(t, db, "bot_runs.project_id NOT NULL", `INSERT INTO bot_runs (bot_id, project_id) VALUES (1000, NULL)`)
	execFail(t, db, "bot_tasks task_type CHECK",
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, task_type, title, status, source)
		 VALUES (1000, 'user', 1, 'bogus', 't', 'queued', 'user')`)
	execOK(t, db, `INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, project_id, task_type, title, status, source)
		VALUES (2000, 1000, 'user', 1, 1, 'terminal', 'task', 'queued', 'user')`)
	execFail(t, db, "bot_tasks.bot_run_id deferred FK", `UPDATE bot_tasks SET bot_run_id = 999999 WHERE id = 2000`)
	execOK(t, db, `INSERT INTO bot_audit_events (bot_id, owner_type, owner_id, event_type, actor, outcome)
		VALUES (1000, 'user', 1, 'asset_update', 'bot', 'allowed')`)
	execFail(t, db, "audit append-only UPDATE", `UPDATE bot_audit_events SET outcome = 'denied' WHERE bot_id = 1000`)
	execFail(t, db, "audit append-only DELETE", `DELETE FROM bot_audit_events WHERE bot_id = 1000`)
}

func tableExists(t *testing.T, db *sql.DB, table string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_name = $1`, table).Scan(&n); err != nil {
		t.Fatalf("check table %s: %v", table, err)
	}
	return n == 1
}

func indexExists(t *testing.T, db *sql.DB, index string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pg_indexes
		WHERE schemaname = current_schema() AND indexname = $1`, index).Scan(&n); err != nil {
		t.Fatalf("check index %s: %v", index, err)
	}
	return n == 1
}

func triggerExists(t *testing.T, db *sql.DB, trigger string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND t.tgname = $1 AND NOT t.tgisinternal`, trigger).Scan(&n); err != nil {
		t.Fatalf("check trigger %s: %v", trigger, err)
	}
	return n == 1
}

func constraintExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pg_constraint con
		JOIN pg_namespace n ON n.oid = con.connamespace
		WHERE n.nspname = current_schema() AND con.conname = $1`, name).Scan(&n); err != nil {
		t.Fatalf("check constraint %s: %v", name, err)
	}
	return n == 1
}

func assertScalar(t *testing.T, db *sql.DB, query string, want int64, label string) {
	t.Helper()
	var got int64
	if err := db.QueryRow(query).Scan(&got); err != nil {
		t.Fatalf("%s query failed: %v", label, err)
	}
	if got != want {
		t.Errorf("%s = %d, want %d", label, got, want)
	}
}

func tableRowCounts(t *testing.T, db *sql.DB) map[string]int64 {
	t.Helper()
	rows, err := db.Query(`SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatalf("scan table name: %v", err)
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables rows: %v", err)
	}
	counts := make(map[string]int64, len(names))
	for _, name := range names {
		var n int64
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + name + `"`).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

func execOK(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.Exec(query); err != nil {
		t.Errorf("expected success: %q: %v", query, err)
	}
}

func execFail(t *testing.T, db *sql.DB, label, query string) {
	t.Helper()
	if _, err := db.Exec(query); err == nil {
		t.Errorf("expected failure: %s (%q)", label, query)
	}
}
