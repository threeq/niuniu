package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// fkType returns "BIGINT" for PostgreSQL (to match BIGSERIAL PKs) or "INTEGER" for SQLite.
func fkType() string {
	if Driver == "postgres" {
		return "BIGINT"
	}
	return "INTEGER"
}

func Migrate(db *sql.DB) {
	fk := fkType()

	// Session unification runs FIRST: on a legacy database it copies the old
	// workspaces + bot_tasks model into sessions/session_* and drops the legacy
	// tables; on a fresh database it only ensures the migrated-column indexes.
	if err := MigrateSessionUnification(db); err != nil {
		slog.Error("session unification migration failed", "error", err)
		return
	}
	ensureSessionCheckpointsTable(db)

	// A-class additive retrofits (existing databases).
	addColumnIfNotExists(db, "im_bot_onboarding_tokens", "issued_by_user_id", fk+" DEFAULT NULL REFERENCES users(id) ON DELETE CASCADE")
	addColumnIfNotExists(db, "credential_onboarding_tokens", "owner_type", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "credential_onboarding_tokens", "owner_id", fk+" NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "agents", "driver", "TEXT NOT NULL DEFAULT 'claude-cli'")
	addColumnIfNotExists(db, "agents", "capabilities", "TEXT NOT NULL DEFAULT ''")

	addColumnIfNotExists(db, "memories", "reinforce_count", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "memories", "last_reinforced_at", "TIMESTAMP")
	addColumnIfNotExists(db, "memories", "superseded_by", fk+" DEFAULT NULL REFERENCES memories(id) ON DELETE SET NULL")
	addColumnIfNotExists(db, "memories", "pending_review", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "memories", "stale_reason", "TEXT NOT NULL DEFAULT ''")

	addColumnIfNotExists(db, "projects", "memory_sweep_cron", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "projects", "cleanup_enabled", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "projects", "cleanup_inactive_days", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "projects", "cleanup_statuses", "TEXT NOT NULL DEFAULT 'completed,not_started'")
	addColumnIfNotExists(db, "projects", "floor_command", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "projects", "floor_timeout_sec", "INTEGER NOT NULL DEFAULT 600")
	addColumnIfNotExists(db, "projects", "env_provider_id", fk+" DEFAULT NULL REFERENCES env_providers(id) ON DELETE SET NULL")
	addColumnIfNotExists(db, "projects", "env_provider_group", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "projects", "status", "TEXT NOT NULL DEFAULT 'active'")
	addColumnIfNotExists(db, "projects", "color", "TEXT DEFAULT NULL")
	addColumnIfNotExists(db, "projects", "default_cli_type", "TEXT NOT NULL DEFAULT 'claude'")

	addOwnerModel(db, fk)
	dropLegacyUniqueConstraints(db)

	// Old account-pool tables removed in #653; safe IF EXISTS cleanup.
	for _, tbl := range []string{
		"claude_account_audit_log", "claude_active_account", "claude_accounts",
		"codex_account_audit_log", "codex_accounts",
	} {
		if _, err := db.Exec("DROP TABLE IF EXISTS " + tbl); err != nil {
			slog.Warn("drop account table failed", "table", tbl, "err", err)
		}
	}

	widenTokenColumnsPostgres(db)

	// env_providers additive columns + legacy base_url backfills.
	addColumnIfNotExists(db, "env_providers", "protocol", "TEXT NOT NULL DEFAULT 'anthropic'")
	addColumnIfNotExists(db, "env_providers", "codex_model", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "env_providers", "base_urls", "TEXT NOT NULL DEFAULT '{}'")
	w := Wrap(db)
	if hasLegacyURL, _ := columnExists(db, "env_providers", "base_url"); hasLegacyURL {
		var backfill string
		if Driver == "postgres" {
			backfill = `UPDATE env_providers SET base_urls = jsonb_build_object(protocol, base_url)::text WHERE (base_urls = '{}' OR base_urls IS NULL) AND COALESCE(base_url,'') <> ''`
		} else {
			backfill = `UPDATE env_providers SET base_urls = ('{"' || protocol || '":"' || base_url || '"}') WHERE (base_urls = '{}' OR base_urls = '') AND COALESCE(base_url,'') <> ''`
		}
		if _, err := db.Exec(backfill); err != nil {
			slog.Warn("backfill env_providers.base_urls failed", "error", err)
		}
	}
	openaiEndpoints := map[string]string{
		"通义千问":    "https://dashscope.aliyuncs.com/compatible-mode/v1",
		"Kimi":    "https://api.moonshot.cn/v1",
		"火山方舟":    "https://ark.cn-beijing.volces.com/api/v3",
		"MiniMax": "https://api.minimaxi.com/v1",
	}
	for name, url := range openaiEndpoints {
		q := `UPDATE env_providers SET base_urls = substr(base_urls, 1, length(base_urls) - 1) || ',"openai":"' || ? || '"}'` +
			` WHERE name = ? AND base_urls NOT LIKE '%openai%' AND base_urls LIKE '{%}'`
		if _, err := w.ExecContext(context.Background(), q, url, name); err != nil {
			slog.Warn("backfill env_providers openai base_url failed", "name", name, "error", err)
		}
	}
	addColumnIfNotExists(db, "env_providers", "context_window", "INTEGER NOT NULL DEFAULT 0")
	contextWindows := map[string]int64{
		"智谱":       1_000_000,
		"MiniMax":  1_000_000,
		"DeepSeek": 128_000,
		"通义千问":     262_144,
		"Kimi":     262_144,
		"火山方舟":     128_000,
	}
	for name, tokens := range contextWindows {
		if _, err := w.ExecContext(context.Background(), `UPDATE env_providers SET context_window = ? WHERE name = ? AND context_window = 0`, tokens, name); err != nil {
			slog.Warn("backfill env_providers context_window failed", "name", name, "error", err)
		}
	}
	if _, err := w.ExecContext(context.Background(),
		`UPDATE env_providers SET context_window = 1000000
		 WHERE model LIKE '%[1m]%' AND context_window < 1000000`); err != nil {
		slog.Warn("fix env_providers [1m] context_window failed", "error", err)
	}
	addColumnIfNotExists(db, "env_providers", "group_name", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "env_providers", "group_position", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "env_providers", "enabled", "INTEGER NOT NULL DEFAULT 1")
	addColumnIfNotExists(db, "env_providers", "cooldown_until", "TIMESTAMP")

	addColumnIfNotExists(db, "users", "email", "TEXT NOT NULL DEFAULT ''")

	// External integrations (A-class tables).
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_external_creds_owner
		ON external_provider_credentials(owner_type, owner_id, user_id)`); err != nil {
		slog.Warn("create idx_external_creds_owner failed", "error", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_project_external_sources_project
		ON project_external_sources(project_id)`); err != nil {
		slog.Warn("create idx_project_external_sources_project failed", "error", err)
	}
	migrateExternalProviderJiraSupport(db)
	if err := MigrateExternalProviders(db); err != nil {
		slog.Error("MigrateExternalProviders failed", "error", err)
	}
	MigrateIntegrationHealth(db)
	if err := MigrateIntegrationCapabilities(db); err != nil {
		slog.Error("MigrateIntegrationCapabilities failed", "error", err)
	}
	migrateExternalCredentialAlias(db)
	migrateExternalProviderDropProviderCheck(db)
	migrateAPIWritePrefsOwnerScope(db)
	addColumnIfNotExists(db, "git_remote_credentials", "kind", "TEXT NOT NULL DEFAULT 'ssh'")

	// Scenes / assets / memory legacy moves.
	addScenesTables(db)
	addAssetSlugColumns(db)
	backfillAssetSlugs(db)
	migrateLegacyToBaseLayer(db)
	migrateLearningsToMemory(db)
	dropProjectLearningsTable(db)

	if hasScope, _ := columnExists(db, "harness_specs", "scope"); hasScope {
		migrateHarnessSpecsTypedColumns(db)
		migrateHarnessSpecsGlobalOnly(db)
		migrateHarnessSpecsGlobalUnique(db)
	}
	if hasKind, _ := columnExists(db, "harness_specs", "kind"); hasKind {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_harness_specs_kind ON harness_specs(kind)`); err != nil {
			slog.Warn("create idx_harness_specs_kind failed", "error", err)
		}
	}

	addColumnIfNotExists(db, "saved_queries", "snapshot", "TEXT NOT NULL DEFAULT ''")
	if err := migrateSavedQueriesSourceNullable(db); err != nil {
		slog.Error("migrateSavedQueriesSourceNullable failed", "error", err)
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_dashboard_panels_dashboard ON dashboard_panels(dashboard_id)`,
		`CREATE INDEX IF NOT EXISTS idx_saved_queries_source ON saved_queries(source_id)`,
		`CREATE INDEX IF NOT EXISTS idx_data_source_audit_source ON data_source_audit(source_id)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			slog.Warn("dashboard index creation failed", "error", err)
		}
	}

	addColumnIfNotExists(db, "knowledge_bases", "status", "TEXT NOT NULL DEFAULT 'enabled'")
	addColumnIfNotExists(db, "knowledge_bases", "ingest_status", "TEXT NOT NULL DEFAULT 'ready'")
	addColumnIfNotExists(db, "knowledge_bases", "ingest_progress", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "knowledge_bases", "ingest_error", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "knowledge_bases", "doc_count", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "knowledge_bases", "chunk_count", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "knowledge_bases", "last_indexed_at", "TIMESTAMP DEFAULT NULL")

	if !migrationApplied(w, "drop_scene_imported_quick_actions_v1") {
		ctx := context.Background()
		_, err1 := w.ExecContext(ctx, `DELETE FROM quick_actions WHERE id IN (SELECT asset_id FROM scene_asset_imports WHERE asset_kind = 'quick_action')`)
		_, err2 := w.ExecContext(ctx, `DELETE FROM scene_asset_imports WHERE asset_kind = 'quick_action'`)
		if err1 != nil || err2 != nil {
			slog.Warn("drop_scene_imported_quick_actions failed", "err1", err1, "err2", err2)
		} else {
			markMigration(w, "drop_scene_imported_quick_actions_v1")
		}
	}
	if !migrationApplied(w, "drop_scene_imported_agents_v1") {
		ctx := context.Background()
		_, err1 := w.ExecContext(ctx, `DELETE FROM agents WHERE id IN (SELECT asset_id FROM scene_asset_imports WHERE asset_kind = 'agent')`)
		_, err2 := w.ExecContext(ctx, `DELETE FROM scene_asset_imports WHERE asset_kind = 'agent'`)
		if err1 != nil || err2 != nil {
			slog.Warn("drop_scene_imported_agents failed", "err1", err1, "err2", err2)
		} else {
			markMigration(w, "drop_scene_imported_agents_v1")
		}
	}

	addColumnIfNotExists(db, "project_blueprints", "source",
		"TEXT NOT NULL DEFAULT 'user' CHECK (source IN ('user','builtin'))")
	addColumnIfNotExists(db, "project_blueprints", "slug", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "project_blueprints", "is_default", "INTEGER NOT NULL DEFAULT 0")

	migrateIMBotOnboardingTokens(db)
	migrateIMBotSharedBot(db)
	migrateIMBotChannelsDropProjectID(db)
	migrateIMBotAllowWechat(db)

	migrateAllowOmpCLIType(db)
	migrateAllowGooseCLIType(db)
	migrateAllowCursorCLIType(db)
	migrateAllowNiuniuCLIType(db)
	migrateAllowDshCLIType(db)
	migrateRepairCLITypeEnums(db)
	migrateAllowMcpKBSource(db)

	if err := migrateAskUserRequestKind(db); err != nil {
		slog.Warn("ask-user request kind migration failed", "error", err)
	}
	migrateModels(db)
	migrateBots(db)
	migrateBotMemorySourceType(db)
	migrateIMBotBotFirst(db)
}

// migrateIMBotBotFirst implements the Bot-first IM data model foundation
// (task #22):
//   - im_bot_channels.owner_actor_id records the Owner's own IM actor identity;
//   - bot_chat_bindings gains status/trigger_mode/reply_policy/chat metadata/
//     pairing/owner-actor columns, and purpose admits 'observe';
//   - bot_chat_requests is created by the schema files (indexes ensured here);
//   - im_bot_onboarding_tokens becomes owner/bot scoped (project_id nullable,
//     legacy project-scoped rows backfilled);
//   - legacy project-level IM rows are migrated into Bot bindings (single-Bot
//     Owner) or pending chat requests (multi-Bot Owner) without deleting the
//     legacy table.
func migrateIMBotBotFirst(db *sql.DB) {
	fk := fkType()
	w := Wrap(db)

	addColumnIfNotExists(db, "im_bot_channels", "owner_actor_id", "TEXT NOT NULL DEFAULT ''")

	// Widen bot_chat_bindings.purpose to include 'observe' before adding the
	// remaining columns (SQLite rebuild copies all columns with SELECT *).
	migrateBotChatBindingPurposeObserve(db)

	addColumnIfNotExists(db, "bot_chat_bindings", "status", "TEXT NOT NULL DEFAULT 'active'")
	addColumnIfNotExists(db, "bot_chat_bindings", "trigger_mode", "TEXT NOT NULL DEFAULT 'mention'")
	addColumnIfNotExists(db, "bot_chat_bindings", "reply_policy", "TEXT NOT NULL DEFAULT 'final_only'")
	addColumnIfNotExists(db, "bot_chat_bindings", "external_chat_name", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "bot_chat_bindings", "external_chat_type", "TEXT NOT NULL DEFAULT 'group'")
	addColumnIfNotExists(db, "bot_chat_bindings", "last_message_at", "TIMESTAMP DEFAULT NULL")
	addColumnIfNotExists(db, "bot_chat_bindings", "paired_by", fk+" DEFAULT NULL")
	addColumnIfNotExists(db, "bot_chat_bindings", "paired_at", "TIMESTAMP DEFAULT NULL")
	addColumnIfNotExists(db, "bot_chat_bindings", "owner_actor_id", "TEXT NOT NULL DEFAULT ''")

	// Backfill status from the legacy enabled flag once (active -> enabled=1,
	// pending/disabled -> enabled=0).
	if !migrationApplied(w, "bot_chat_bindings_status_backfill_v1") {
		if _, err := w.ExecContext(context.Background(),
			`UPDATE bot_chat_bindings SET status = 'disabled' WHERE enabled = 0 AND status = 'active'`); err != nil {
			slog.Warn("migrateIMBotBotFirst: binding status backfill failed", "error", err)
		} else {
			markMigration(w, "bot_chat_bindings_status_backfill_v1")
		}
	}

	idxStmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_bot_chat_bindings_status ON bot_chat_bindings(channel_id, external_chat_id, external_thread_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_chat_requests_owner ON bot_chat_requests(owner_type, owner_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_chat_requests_channel ON bot_chat_requests(channel_id, external_chat_id)`,
	}
	for _, stmt := range idxStmts {
		if _, err := execMigration(db, stmt); err != nil {
			slog.Warn("migrateIMBotBotFirst: index creation failed",
				"first_line", strings.SplitN(stmt, "\n", 2)[0], "error", err)
		}
	}

	migrateIMBotOnboardingTokenScopes(db)

	if err := MigrateIMBotLegacyChats(db); err != nil {
		slog.Warn("migrateIMBotBotFirst: legacy chat migration failed", "error", err)
	}
}

// migrateBotChatBindingPurposeObserve widens bot_chat_bindings.purpose CHECK to
// admit 'observe'. Dual-driver; idempotent via the schema DDL check on SQLite
// and marker on both.
func migrateBotChatBindingPurposeObserve(db *sql.DB) {
	const (
		oldEnum = "('main','task','notify')"
		newEnum = "('main','task','observe','notify')"
	)
	w := Wrap(db)
	if migrationApplied(w, "bot_chat_bindings_purpose_observe_v1") {
		return
	}
	if Driver == "postgres" {
		stmts := []string{
			`ALTER TABLE bot_chat_bindings DROP CONSTRAINT IF EXISTS bot_chat_bindings_purpose_check`,
			`ALTER TABLE bot_chat_bindings ADD CONSTRAINT bot_chat_bindings_purpose_check CHECK (purpose IN ('main','task','observe','notify'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateBotChatBindingPurposeObserve (pg): step failed", "error", err)
				return
			}
		}
	} else if err := rebuildSQLiteWidenCheck(db, "bot_chat_bindings", oldEnum, newEnum); err != nil {
		slog.Warn("migrateBotChatBindingPurposeObserve (sqlite): rebuild failed", "error", err)
		return
	}
	markMigration(w, "bot_chat_bindings_purpose_observe_v1")
}

// migrateIMBotOnboardingTokenScopes makes im_bot_onboarding_tokens owner/bot
// scoped: project_id becomes nullable and scope/owner_type/owner_id/bot_id are
// added. Legacy project-scoped rows are backfilled with their project's owner.
func migrateIMBotOnboardingTokenScopes(db *sql.DB) {
	fk := fkType()
	w := Wrap(db)

	if Driver == "postgres" {
		if _, err := db.Exec(`ALTER TABLE im_bot_onboarding_tokens ALTER COLUMN project_id DROP NOT NULL`); err != nil {
			slog.Warn("migrateIMBotOnboardingTokenScopes (pg): drop project_id NOT NULL failed", "error", err)
			return
		}
	} else {
		var notnull int
		err := db.QueryRow(`SELECT "notnull" FROM pragma_table_info('im_bot_onboarding_tokens') WHERE name = 'project_id'`).Scan(&notnull)
		if err != nil {
			slog.Warn("migrateIMBotOnboardingTokenScopes (sqlite): inspect project_id failed", "error", err)
			return
		}
		if notnull == 1 {
			if err := rebuildSQLiteOnboardingTokensNullable(db); err != nil {
				slog.Warn("migrateIMBotOnboardingTokenScopes (sqlite): rebuild failed", "error", err)
				return
			}
		}
	}

	addColumnIfNotExists(db, "im_bot_onboarding_tokens", "scope", "TEXT NOT NULL DEFAULT 'project'")
	addColumnIfNotExists(db, "im_bot_onboarding_tokens", "owner_type", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "im_bot_onboarding_tokens", "owner_id", fk+" NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "im_bot_onboarding_tokens", "bot_id", fk+" DEFAULT NULL")

	if !migrationApplied(w, "im_bot_onboarding_tokens_scope_backfill_v1") {
		_, err := w.ExecContext(context.Background(), `UPDATE im_bot_onboarding_tokens
			SET owner_type = COALESCE((SELECT p.owner_type FROM projects p WHERE p.id = im_bot_onboarding_tokens.project_id), ''),
			    owner_id = COALESCE((SELECT p.owner_id FROM projects p WHERE p.id = im_bot_onboarding_tokens.project_id), 0),
			    scope = 'project'
			WHERE project_id IS NOT NULL AND owner_type = '' AND scope = 'project'`)
		if err != nil {
			slog.Warn("migrateIMBotOnboardingTokenScopes: backfill failed", "error", err)
		} else {
			markMigration(w, "im_bot_onboarding_tokens_scope_backfill_v1")
		}
	}

	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_im_bot_onboarding_tokens_owner ON im_bot_onboarding_tokens(owner_type, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_im_bot_onboarding_tokens_bot ON im_bot_onboarding_tokens(bot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_im_bot_channels_owner_actor ON im_bot_channels(owner_actor_id)`,
	} {
		if _, err := execMigration(db, stmt); err != nil {
			slog.Warn("migrateIMBotOnboardingTokenScopes: index failed",
				"first_line", strings.SplitN(stmt, "\n", 2)[0], "error", err)
		}
	}
}

// rebuildSQLiteOnboardingTokensNullable rebuilds im_bot_onboarding_tokens with
// a nullable project_id and the new scope columns, preserving row ids.
func rebuildSQLiteOnboardingTokensNullable(db *sql.DB) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	stmts := []string{
		`DROP TABLE IF EXISTS im_bot_onboarding_tokens_scope_new`,
		`CREATE TABLE im_bot_onboarding_tokens_scope_new (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			token_hash      TEXT NOT NULL UNIQUE,
			project_id      INTEGER REFERENCES projects(id) ON DELETE CASCADE,
			platform        TEXT NOT NULL CHECK (platform IN ('lark','dingtalk','telegram','wework','wechat')),
			channel_name    TEXT NOT NULL DEFAULT '',
			connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
			issued_by_user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
			expires_at      TIMESTAMP NOT NULL,
			used_at         TIMESTAMP,
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			scope           TEXT NOT NULL DEFAULT 'project',
			owner_type      TEXT NOT NULL DEFAULT '',
			owner_id        INTEGER NOT NULL DEFAULT 0,
			bot_id          INTEGER DEFAULT NULL
		)`,
		`INSERT INTO im_bot_onboarding_tokens_scope_new
			(id, token_hash, project_id, platform, channel_name, connection_mode,
			 issued_by_user_id, expires_at, used_at, created_at)
			SELECT id, token_hash, project_id, platform, channel_name, connection_mode,
			       issued_by_user_id, expires_at, used_at, created_at
			FROM im_bot_onboarding_tokens`,
		`DROP TABLE im_bot_onboarding_tokens`,
		`ALTER TABLE im_bot_onboarding_tokens_scope_new RENAME TO im_bot_onboarding_tokens`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// legacyIMChatObserveMode maps the legacy chat flags (agent_mode from the old
// Agent employee feature and intake_mode from the old IM intake pipeline) onto
// Bot-first binding mode plus the migrated observe proactive switch.
func legacyIMChatObserveMode(agentMode, intakeMode string) (purpose, trigger string, proactive bool) {
	am := strings.TrimSpace(agentMode)
	im := strings.TrimSpace(intakeMode)
	shouldObserve := am == "observe" || im == "observe" || im == "auto"
	if shouldObserve {
		return "observe", "observe", am == "observe" && im == "auto"
	}
	return "task", "mention", false
}

func legacyIMObserveConfigJSON(proactive bool) string {
	if proactive {
		return `{"proactive_enabled":true,"respond_mode":"task","record_memory":true}`
	}
	return `{"respond_mode":"task","record_memory":true}`
}

func normalizeLegacyAllowlist(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return "[]"
	}
	return raw
}

// MigrateIMBotLegacyChats migrates legacy project-level IM data into the
// Bot-first model and then drops the legacy tables. It covers all four legacy
// surfaces:
//   - im_bot_chats → bot_chat_bindings (or pending bot_chat_requests for an
//     Owner with zero or multiple Bots, so the Owner manually assigns a Bot);
//   - im_bot_threads → thread-scoped Bot bindings (or pending thread requests);
//   - im_bot_employee (agent_mode=observe) / im_bot_intake (intake_mode
//     observe|auto) → purpose=observe bindings + bot_observe_configs, with the
//     legacy observation log (im_bot_chat_messages) copied into the untrusted,
//     bounded bot_observe_messages table;
//   - legacy project-scoped onboarding tokens are normalized to owner scope
//     when they have no project.
//
// Once mapping completes, the legacy tables (im_bot_chat_messages,
// im_bot_threads, im_bot_chats) are dropped in one transaction so their data
// and schema are gone (task #44). im_bot_channels (reused by the Bot-first
// model), onboarding tokens, bots and projects are never dropped. Fresh
// databases no longer create the legacy tables, so the function is a no-op
// there; existing bindings, observe configs, observe messages
// (event_key=legacy:<id>) and requests are detected and skipped on re-run, and
// repeated startups remain idempotent.
// ensureSessionCheckpointsTable creates the Phase 2 session-keyed checkpoint
// table on upgraded databases that predate the unified Session schema.
func ensureSessionCheckpointsTable(db *sql.DB) {
	pk := "INTEGER PRIMARY KEY AUTOINCREMENT"
	if Driver == "postgres" {
		pk = "BIGSERIAL PRIMARY KEY"
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS session_checkpoints (
			id            ` + pk + `,
			session_id    INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
			repository_id INTEGER DEFAULT NULL REFERENCES repositories (id) ON DELETE SET NULL,
			repo_name     TEXT NOT NULL DEFAULT '',
			worktree_path TEXT NOT NULL DEFAULT '',
			step          INTEGER NOT NULL,
			kind          TEXT NOT NULL CHECK (kind IN ('advance','gate_pass','autohost_final','manual','epic_review_confirm')),
			gate_status   TEXT NOT NULL DEFAULT '',
			label         TEXT NOT NULL DEFAULT '',
			git_ref       TEXT NOT NULL,
			commit_hash   TEXT NOT NULL,
			parent_hash   TEXT NOT NULL DEFAULT '',
			created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_session_checkpoints_session ON session_checkpoints(session_id, step)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			slog.Warn("ensureSessionCheckpointsTable failed", "error", err)
			return
		}
	}
}

func MigrateIMBotLegacyChats(db *sql.DB) error {
	w := Wrap(db)
	ctx := context.Background()

	hasChats, err := tableExistsDB(db, "im_bot_chats")
	if err != nil {
		return fmt.Errorf("probe legacy im_bot_chats: %w", err)
	}
	if hasChats {
		// Older DBs may predate one or more legacy columns. Retrofit them
		// in place so the read/mapping below succeeds before the tables drop.
		addColumnIfNotExists(db, "im_bot_chats", "project_id", fkType()+" REFERENCES projects(id) ON DELETE CASCADE")
		addColumnIfNotExists(db, "im_bot_chats", "allowlist", "TEXT NOT NULL DEFAULT '[]'")
		addColumnIfNotExists(db, "im_bot_chats", "agent_mode", "TEXT NOT NULL DEFAULT 'command'")
		addColumnIfNotExists(db, "im_bot_chats", "intake_mode", "TEXT NOT NULL DEFAULT 'respond'")
	}
	if !hasChats {
		if err := dropLegacyIMBotTables(w, ctx); err != nil {
			return err
		}
		if !migrationApplied(w, "im_bot_legacy_chats_migrated_v2") {
			markMigration(w, "im_bot_legacy_chats_migrated_v2")
		}
		return nil
	}

	type legacyChat struct {
		ID         int64
		ChannelID  int64
		ProjectID  sql.NullInt64
		ChatExtID  string
		ChatName   string
		AgentMode  string
		IntakeMode string
		Status     string
		PairedBy   sql.NullInt64
		UpdatedAt  time.Time
		Allowlist  string
	}
	rows, err := w.QueryContext(ctx, `SELECT id, channel_id, project_id, chat_ext_id, chat_name,
		agent_mode, intake_mode, status, paired_by, updated_at, allowlist
		FROM im_bot_chats
		WHERE status IN ('active','pending')
		ORDER BY id`)
	if err != nil {
		return fmt.Errorf("query legacy im_bot_chats: %w", err)
	}
	var chats []legacyChat
	for rows.Next() {
		var c legacyChat
		if err := rows.Scan(&c.ID, &c.ChannelID, &c.ProjectID, &c.ChatExtID, &c.ChatName,
			&c.AgentMode, &c.IntakeMode, &c.Status, &c.PairedBy, &c.UpdatedAt, &c.Allowlist); err != nil {
			rows.Close()
			return fmt.Errorf("scan legacy im_bot_chats: %w", err)
		}
		chats = append(chats, c)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	ownerBots := map[string][]int64{}
	for _, c := range chats {
		ownerType, ownerID, botIDs, ok, err := legacyChatOwnerAndBots(w, ctx, c.ChannelID, ownerBots)
		if err != nil {
			return fmt.Errorf("load owner for legacy chat %d: %w", c.ID, err)
		}
		if !ok {
			continue
		}
		purpose, triggerMode, proactive := legacyIMChatObserveMode(c.AgentMode, c.IntakeMode)
		allowlist := normalizeLegacyAllowlist(c.Allowlist)

		if len(botIDs) == 1 {
			botID := botIDs[0]
			var existing int64
			err := w.QueryRowContext(ctx, `SELECT id FROM bot_chat_bindings
				WHERE bot_id = ? AND channel_id = ? AND external_chat_id = ? AND external_thread_id = ''
				LIMIT 1`, botID, c.ChannelID, c.ChatExtID).Scan(&existing)
			if err == nil {
				if purpose == "observe" {
					if err := ensureLegacyObserveConfig(w, ctx, botID, existing, proactive); err != nil {
						return err
					}
				}
				continue // already migrated
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("check existing binding for legacy chat %d: %w", c.ID, err)
			}

			status := "pending"
			enabled := int64(0)
			if c.Status == "active" {
				status = "active"
				enabled = 1
			}
			var pairedAt sql.NullTime
			if c.Status == "active" && !c.UpdatedAt.IsZero() {
				pairedAt = sql.NullTime{Time: c.UpdatedAt, Valid: true}
			}
			res, err := w.ExecContext(ctx, `INSERT INTO bot_chat_bindings (
				bot_id, channel_id, external_chat_id, external_thread_id, purpose,
				default_project_id, allowlist, enabled, status, trigger_mode, reply_policy,
				external_chat_name, external_chat_type, paired_by, paired_at, owner_actor_id
			) VALUES (?, ?, ?, '', ?, ?, ?, ?, ?, ?, 'final_only', ?, 'group', ?, ?, '')`,
				botID, c.ChannelID, c.ChatExtID, purpose, c.ProjectID, allowlist, enabled, status, triggerMode,
				c.ChatName, c.PairedBy, pairedAt)
			if err != nil {
				return fmt.Errorf("insert binding for legacy chat %d: %w", c.ID, err)
			}
			if purpose == "observe" {
				var bindingID int64
				if id, lerr := res.LastInsertId(); lerr == nil && id > 0 {
					bindingID = id
				} else {
					_ = w.QueryRowContext(ctx, `SELECT id FROM bot_chat_bindings
						WHERE bot_id = ? AND channel_id = ? AND external_chat_id = ? AND external_thread_id = ''
						LIMIT 1`, botID, c.ChannelID, c.ChatExtID).Scan(&bindingID)
				}
				if bindingID > 0 {
					if err := ensureLegacyObserveConfig(w, ctx, botID, bindingID, proactive); err != nil {
						return err
					}
				}
			}
			continue
		}

		// Zero or multiple Bots: leave for manual assignment via pending request.
		var existing int64
		err = w.QueryRowContext(ctx, `SELECT id FROM bot_chat_requests
			WHERE channel_id = ? AND external_chat_id = ? AND external_thread_id = ''
			LIMIT 1`, c.ChannelID, c.ChatExtID).Scan(&existing)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check existing chat request for legacy chat %d: %w", c.ID, err)
		}
		note := "legacy im_bot_chats migration: multiple bots owned; manual assignment required"
		if len(botIDs) == 0 {
			note = "legacy im_bot_chats migration: no bot owned; manual assignment required"
		}
		if _, err := w.ExecContext(ctx, `INSERT INTO bot_chat_requests (
			owner_type, owner_id, channel_id, external_chat_id, external_thread_id,
			chat_name, chat_type, actor_ext_id, sample_message, status
		) VALUES (?, ?, ?, ?, '', ?, 'group', '', ?, 'pending')`,
			ownerType, ownerID, c.ChannelID, c.ChatExtID, c.ChatName, note); err != nil {
			return fmt.Errorf("insert pending request for legacy chat %d: %w", c.ID, err)
		}
	}

	hasThreads, err := tableExistsDB(db, "im_bot_threads")
	if err != nil {
		return fmt.Errorf("probe legacy im_bot_threads: %w", err)
	}
	if hasThreads {
		if err := migrateLegacyIMBotThreads(w, ctx, ownerBots); err != nil {
			return err
		}
	}
	hasMessages, err := tableExistsDB(db, "im_bot_chat_messages")
	if err != nil {
		return fmt.Errorf("probe legacy im_bot_chat_messages: %w", err)
	}
	if hasMessages {
		if err := migrateLegacyIMBotObserveHistory(w, ctx); err != nil {
			return err
		}
	}
	// Normalize onboarding token scope for rows that have no project.
	if _, err := w.ExecContext(ctx, `UPDATE im_bot_onboarding_tokens
		SET scope = 'bot' WHERE project_id IS NULL AND bot_id IS NOT NULL AND scope <> 'bot'`); err != nil {
		return fmt.Errorf("normalize onboarding bot token scope: %w", err)
	}
	if _, err := w.ExecContext(ctx, `UPDATE im_bot_onboarding_tokens
		SET scope = 'owner' WHERE project_id IS NULL AND bot_id IS NULL AND owner_type <> '' AND scope = 'project'`); err != nil {
		return fmt.Errorf("normalize onboarding owner token scope: %w", err)
	}

	if err := dropLegacyIMBotTables(w, ctx); err != nil {
		return err
	}

	if !migrationApplied(w, "im_bot_legacy_chats_migrated_v2") {
		markMigration(w, "im_bot_legacy_chats_migrated_v2")
	}
	return nil
}

// dropLegacyIMBotTables drops the retired project-level IM tables after their
// rows have been mapped into the Bot-first model (task #44). Child tables are
// dropped first so FK constraints never block the parent drop. Idempotent on
// fresh databases that never created them.
func dropLegacyIMBotTables(w *DB, ctx context.Context) error {
	tx, err := w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin legacy IM table drop: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	for _, table := range []string{"im_bot_chat_messages", "im_bot_threads", "im_bot_chats"} {
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			return fmt.Errorf("drop legacy table %s: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit legacy IM table drop: %w", err)
	}
	slog.Info("MigrateIMBotLegacyChats: dropped legacy project-level IM tables")
	return nil
}

// tableExistsDB reports whether a table exists in the current schema/search_path
// on either driver.
func tableExistsDB(db *sql.DB, table string) (bool, error) {
	var n int
	var err error
	if Driver == "postgres" {
		err = db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables
			WHERE table_schema = ANY(current_schemas(false)) AND table_name = $1`, table).Scan(&n)
	} else {
		err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n)
	}
	return n > 0, err
}

// legacyChatOwnerAndBots resolves the channel owner and the owner's non-archived
// Bot ids (capped at two: enough to distinguish single vs multiple).
func legacyChatOwnerAndBots(w *DB, ctx context.Context, channelID int64, cache map[string][]int64) (string, int64, []int64, bool, error) {
	var ownerType string
	var ownerID int64
	err := w.QueryRowContext(ctx, `SELECT owner_type, owner_id FROM im_bot_channels WHERE id = ?`, channelID).
		Scan(&ownerType, &ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil, false, nil
	}
	if err != nil {
		return "", 0, nil, false, err
	}
	key := fmt.Sprintf("%s:%d", ownerType, ownerID)
	if bots, ok := cache[key]; ok {
		return ownerType, ownerID, bots, true, nil
	}
	botRows, err := w.QueryContext(ctx, `SELECT id FROM bots
		WHERE owner_type = ? AND owner_id = ? AND status <> 'archived' ORDER BY id LIMIT 2`,
		ownerType, ownerID)
	if err != nil {
		return "", 0, nil, false, err
	}
	var botIDs []int64
	for botRows.Next() {
		var id int64
		if err := botRows.Scan(&id); err != nil {
			botRows.Close()
			return "", 0, nil, false, err
		}
		botIDs = append(botIDs, id)
	}
	botRows.Close()
	if err := botRows.Err(); err != nil {
		return "", 0, nil, false, err
	}
	cache[key] = botIDs
	return ownerType, ownerID, botIDs, true, nil
}

// ensureLegacyObserveConfig inserts the migrated observe config when the
// binding has none yet (never overwriting an Owner/Bot-edited config).
func ensureLegacyObserveConfig(w *DB, ctx context.Context, botID, bindingID int64, proactive bool) error {
	if botID <= 0 || bindingID <= 0 {
		return nil
	}
	_, err := w.ExecContext(ctx, `INSERT OR IGNORE INTO bot_observe_configs (binding_id, bot_id, config)
		VALUES (?, ?, ?)`, bindingID, botID, legacyIMObserveConfigJSON(proactive))
	if err != nil {
		return fmt.Errorf("insert observe config for binding %d: %w", bindingID, err)
	}
	return nil
}

// migrateLegacyIMBotThreads maps legacy thread↔issue bindings onto thread-scoped
// Bot bindings (single-Bot Owner) or pending thread requests (zero/multi-Bot).
func migrateLegacyIMBotThreads(w *DB, ctx context.Context, ownerBots map[string][]int64) error {
	rows, err := w.QueryContext(ctx, `SELECT t.id, t.chat_id, t.thread_ext_id, t.issue_id, t.workspace_id,
		c.channel_id, c.project_id, c.chat_ext_id, c.chat_name, c.agent_mode, c.intake_mode,
		c.status, c.paired_by, c.updated_at, c.allowlist
		FROM im_bot_threads t
		JOIN im_bot_chats c ON c.id = t.chat_id
		WHERE c.status IN ('active','pending')
		ORDER BY t.id`)
	if err != nil {
		return fmt.Errorf("query legacy im_bot_threads: %w", err)
	}
	type legacyThread struct {
		ThreadID   int64
		ChatID     int64
		ThreadExt  string
		IssueID    sql.NullInt64
		Workspace  sql.NullInt64
		ChannelID  int64
		ProjectID  sql.NullInt64
		ChatExtID  string
		ChatName   string
		AgentMode  string
		IntakeMode string
		Status     string
		PairedBy   sql.NullInt64
		UpdatedAt  time.Time
		Allowlist  string
	}
	var threads []legacyThread
	for rows.Next() {
		var t legacyThread
		if err := rows.Scan(&t.ThreadID, &t.ChatID, &t.ThreadExt, &t.IssueID, &t.Workspace,
			&t.ChannelID, &t.ProjectID, &t.ChatExtID, &t.ChatName, &t.AgentMode, &t.IntakeMode,
			&t.Status, &t.PairedBy, &t.UpdatedAt, &t.Allowlist); err != nil {
			rows.Close()
			return fmt.Errorf("scan legacy im_bot_threads: %w", err)
		}
		threads = append(threads, t)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, t := range threads {
		if strings.TrimSpace(t.ThreadExt) == "" || strings.TrimSpace(t.ChatExtID) == "" {
			continue
		}
		ownerType, ownerID, botIDs, ok, err := legacyChatOwnerAndBots(w, ctx, t.ChannelID, ownerBots)
		if err != nil {
			return fmt.Errorf("load owner for legacy thread %d: %w", t.ThreadID, err)
		}
		if !ok {
			continue
		}
		purpose, triggerMode, proactive := legacyIMChatObserveMode(t.AgentMode, t.IntakeMode)
		allowlist := normalizeLegacyAllowlist(t.Allowlist)
		if len(botIDs) == 1 {
			botID := botIDs[0]
			var existing int64
			err := w.QueryRowContext(ctx, `SELECT id FROM bot_chat_bindings
				WHERE bot_id = ? AND channel_id = ? AND external_chat_id = ? AND external_thread_id = ? AND purpose = ?
				LIMIT 1`, botID, t.ChannelID, t.ChatExtID, t.ThreadExt, purpose).Scan(&existing)
			if err == nil {
				if purpose == "observe" {
					if err := ensureLegacyObserveConfig(w, ctx, botID, existing, proactive); err != nil {
						return err
					}
				}
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("check existing thread binding %d: %w", t.ThreadID, err)
			}
			status := "pending"
			enabled := int64(0)
			if t.Status == "active" {
				status = "active"
				enabled = 1
			}
			var pairedAt sql.NullTime
			if !t.UpdatedAt.IsZero() {
				pairedAt = sql.NullTime{Time: t.UpdatedAt, Valid: true}
			}
			res, err := w.ExecContext(ctx, `INSERT INTO bot_chat_bindings (
				bot_id, channel_id, external_chat_id, external_thread_id, purpose,
				default_project_id, allowlist, enabled, status, trigger_mode, reply_policy,
				external_chat_name, external_chat_type, paired_by, paired_at, owner_actor_id
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'final_only', ?, 'group', ?, ?, '')`,
				botID, t.ChannelID, t.ChatExtID, t.ThreadExt, purpose, t.ProjectID, allowlist,
				enabled, status, triggerMode, t.ChatName, t.PairedBy, pairedAt)
			if err != nil {
				return fmt.Errorf("insert binding for legacy thread %d: %w", t.ThreadID, err)
			}
			if purpose == "observe" {
				bindingID, _ := res.LastInsertId()
				if bindingID <= 0 {
					_ = w.QueryRowContext(ctx, `SELECT id FROM bot_chat_bindings
						WHERE bot_id = ? AND channel_id = ? AND external_chat_id = ? AND external_thread_id = ? AND purpose = ?
						LIMIT 1`, botID, t.ChannelID, t.ChatExtID, t.ThreadExt, purpose).Scan(&bindingID)
				}
				if err := ensureLegacyObserveConfig(w, ctx, botID, bindingID, proactive); err != nil {
					return err
				}
			}
			continue
		}
		var existing int64
		err = w.QueryRowContext(ctx, `SELECT id FROM bot_chat_requests
			WHERE channel_id = ? AND external_chat_id = ? AND external_thread_id = ?
			LIMIT 1`, t.ChannelID, t.ChatExtID, t.ThreadExt).Scan(&existing)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check existing thread request %d: %w", t.ThreadID, err)
		}
		note := "legacy im_bot_threads migration: multiple bots owned; manual assignment required"
		if len(botIDs) == 0 {
			note = "legacy im_bot_threads migration: no bot owned; manual assignment required"
		}
		if t.IssueID.Valid {
			note += fmt.Sprintf(" (legacy issue #%d)", t.IssueID.Int64)
		}
		if _, err := w.ExecContext(ctx, `INSERT INTO bot_chat_requests (
			owner_type, owner_id, channel_id, external_chat_id, external_thread_id,
			chat_name, chat_type, actor_ext_id, sample_message, status
		) VALUES (?, ?, ?, ?, ?, ?, 'group', '', ?, 'pending')`,
			ownerType, ownerID, t.ChannelID, t.ChatExtID, t.ThreadExt, t.ChatName, note); err != nil {
			return fmt.Errorf("insert pending request for legacy thread %d: %w", t.ThreadID, err)
		}
	}
	return nil
}

// migrateLegacyIMBotObserveHistory copies the old Agent-employee observation log
// (im_bot_chat_messages) into the Bot-first bounded, untrusted
// bot_observe_messages table for every observe binding that maps to the chat.
func migrateLegacyIMBotObserveHistory(w *DB, ctx context.Context) error {
	type observeBinding struct {
		BindingID  int64
		BotID      int64
		ChannelID  int64
		ChatExtID  string
		LegacyChat int64
		OwnerType  string
		OwnerID    int64
	}
	rows, err := w.QueryContext(ctx, `SELECT b.id, b.bot_id, b.channel_id, b.external_chat_id, c.id,
		ch.owner_type, ch.owner_id
		FROM bot_chat_bindings b
		JOIN im_bot_chats c ON c.channel_id = b.channel_id AND c.chat_ext_id = b.external_chat_id
		JOIN im_bot_channels ch ON ch.id = b.channel_id
		WHERE b.purpose = 'observe' AND b.external_thread_id = ''
		ORDER BY b.id`)
	if err != nil {
		return fmt.Errorf("query observe bindings for legacy history: %w", err)
	}
	var targets []observeBinding
	for rows.Next() {
		var t observeBinding
		if err := rows.Scan(&t.BindingID, &t.BotID, &t.ChannelID, &t.ChatExtID, &t.LegacyChat,
			&t.OwnerType, &t.OwnerID); err != nil {
			rows.Close()
			return fmt.Errorf("scan observe binding target: %w", err)
		}
		targets = append(targets, t)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, t := range targets {
		mrows, err := w.QueryContext(ctx, `SELECT id, actor_ext_id, actor_name, text, attachments,
			addressed, created_at
			FROM im_bot_chat_messages WHERE chat_id = ? ORDER BY id ASC`, t.LegacyChat)
		if err != nil {
			return fmt.Errorf("query legacy observation messages for chat %d: %w", t.LegacyChat, err)
		}
		type legacyMsg struct {
			ID          int64
			ActorExtID  string
			ActorName   string
			Text        string
			Attachments string
			Addressed   int64
			CreatedAt   time.Time
		}
		var msgs []legacyMsg
		for mrows.Next() {
			var m legacyMsg
			if err := mrows.Scan(&m.ID, &m.ActorExtID, &m.ActorName, &m.Text, &m.Attachments,
				&m.Addressed, &m.CreatedAt); err != nil {
				mrows.Close()
				return fmt.Errorf("scan legacy observation message: %w", err)
			}
			msgs = append(msgs, m)
		}
		if err := mrows.Close(); err != nil {
			return err
		}
		if err := mrows.Err(); err != nil {
			return err
		}
		for _, m := range msgs {
			text := m.Text
			if rn := []rune(text); len(rn) > 4000 {
				text = string(rn[:4000])
			}
			attachments := strings.TrimSpace(m.Attachments)
			if attachments == "" {
				attachments = "[]"
			}
			addressed := int64(0)
			if m.Addressed != 0 {
				addressed = 1
			}
			observedAt := m.CreatedAt
			if observedAt.IsZero() {
				observedAt = time.Now().UTC()
			}
			if _, err := w.ExecContext(ctx, `INSERT OR IGNORE INTO bot_observe_messages (
				bot_id, binding_id, channel_id, owner_type, owner_id,
				external_chat_id, external_thread_id, event_key, message_ext_id,
				actor_ext_id, actor_name, text, attachments, mentioned, addressed,
				trust_level, source_type, origin, outcome, outcome_reason, observed_at, created_at
			) VALUES (?, ?, ?, ?, ?, ?, '', ?, '', ?, ?, ?, ?, 0, ?, 'untrusted', 'im', 'user', 'observed', '', ?, CURRENT_TIMESTAMP)`,
				t.BotID, t.BindingID, t.ChannelID, t.OwnerType, t.OwnerID,
				t.ChatExtID, fmt.Sprintf("legacy:%d", m.ID),
				m.ActorExtID, m.ActorName, text, attachments, addressed, observedAt); err != nil {
				return fmt.Errorf("insert migrated observe message %d: %w", m.ID, err)
			}
		}
	}
	return nil
}

// migrateBotMemorySourceType widens the bot_memories.source_type CHECK so
// legacy Claude auto-memory files can be imported with a traceable source.
func migrateBotMemorySourceType(db *sql.DB) {
	const (
		oldEnum = "('user_correction','task_result','automation_feedback','bot_reflection','manual','system')"
		newEnum = "('user_correction','task_result','automation_feedback','bot_reflection','claude_auto_memory','manual','system','external_web','external_im','external_email','tool_output')"
	)
	w := Wrap(db)
	if migrationApplied(w, "bot_memory_source_claude_auto_v1") {
		return
	}
	if Driver == "postgres" {
		stmts := []string{
			`ALTER TABLE bot_memories DROP CONSTRAINT IF EXISTS bot_memories_source_type_check`,
			`ALTER TABLE bot_memories ADD CONSTRAINT bot_memories_source_type_check
				CHECK (source_type IN ('user_correction','task_result','automation_feedback','bot_reflection','claude_auto_memory','manual','system','external_web','external_im','external_email','tool_output'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateBotMemorySourceType (pg): step failed", "error", err)
				return
			}
		}
	} else if err := rebuildSQLiteWidenCheck(db, "bot_memories", oldEnum, newEnum); err != nil {
		slog.Warn("migrateBotMemorySourceType (sqlite): rebuild failed", "error", err)
		return
	}
	markMigration(w, "bot_memory_source_claude_auto_v1")
	slog.Info("migrateBotMemorySourceType: bot_memories.source_type widened for 'claude_auto_memory'")
}

// migrateBotChatBindingObservePurpose widens bot_chat_bindings.purpose CHECK
// to admit 'observe' (Bot observe mode, IM convergence task #26). Postgres
// swaps the named CHECK in place; SQLite has no ALTER-CHECK so the table is
// rebuilt from its stored DDL. Idempotent on fresh and upgraded databases.
func migrateBotChatBindingObservePurpose(db *sql.DB) {
	const (
		oldEnum = "('main','task','notify')"
		newEnum = "('main','task','notify','observe')"
	)
	w := Wrap(db)
	if migrationApplied(w, "bot_chat_binding_observe_purpose_v1") {
		return
	}
	if Driver == "postgres" {
		stmts := []string{
			`ALTER TABLE bot_chat_bindings DROP CONSTRAINT IF EXISTS bot_chat_bindings_purpose_check`,
			`ALTER TABLE bot_chat_bindings ADD CONSTRAINT bot_chat_bindings_purpose_check
				CHECK (purpose IN ('main','task','notify','observe'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateBotChatBindingObservePurpose (pg): step failed", "error", err)
				return
			}
		}
	} else if err := rebuildSQLiteWidenCheck(db, "bot_chat_bindings", oldEnum, newEnum); err != nil {
		slog.Warn("migrateBotChatBindingObservePurpose (sqlite): rebuild failed", "error", err)
		return
	}
	markMigration(w, "bot_chat_binding_observe_purpose_v1")
	slog.Info("migrateBotChatBindingObservePurpose: bot_chat_bindings.purpose widened for 'observe'")
}

// migrateBotMemoryTrust retrofits the memory safety gate columns/constraints:
// a persisted trust_level marker and the widened source_type check admitting
// untrusted external origins (web / IM / email / tool output).
func migrateBotMemoryTrust(db *sql.DB) {
	addColumnIfNotExists(db, "bot_memories", "trust_level", "TEXT NOT NULL DEFAULT 'trusted'")
	const (
		oldEnum           = "('user_correction','task_result','automation_feedback','bot_reflection','manual','system')"
		oldEnumWithClaude = "('user_correction','task_result','automation_feedback','bot_reflection','claude_auto_memory','manual','system')"
		newEnum           = "('user_correction','task_result','automation_feedback','bot_reflection','claude_auto_memory','manual','system','external_web','external_im','external_email','tool_output')"
	)
	w := Wrap(db)
	if migrationApplied(w, "bot_memory_source_trust_v1") {
		return
	}
	if Driver == "postgres" {
		stmts := []string{
			`ALTER TABLE bot_memories DROP CONSTRAINT IF EXISTS bot_memories_source_type_check`,
			`ALTER TABLE bot_memories ADD CONSTRAINT bot_memories_source_type_check CHECK (source_type IN ('user_correction','task_result','automation_feedback','bot_reflection','claude_auto_memory','manual','system','external_web','external_im','external_email','tool_output'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateBotMemoryTrust (pg): step failed", "error", err)
				return
			}
		}
	} else {
		if err := rebuildSQLiteWidenCheck(db, "bot_memories", oldEnum, newEnum); err != nil {
			slog.Warn("migrateBotMemoryTrust (sqlite): rebuild failed", "error", err)
			return
		}
		if err := rebuildSQLiteWidenCheck(db, "bot_memories", oldEnumWithClaude, newEnum); err != nil {
			slog.Warn("migrateBotMemoryTrust (sqlite): rebuild failed", "error", err)
			return
		}
	}
	markMigration(w, "bot_memory_source_trust_v1")
}

// migrateBots ensures the Bot tables' indexes exist on upgraded databases. The
// bots / bot_projects / bot_tasks / bot_runs tables themselves are created by
// the schema files (CREATE TABLE IF NOT EXISTS) before Migrate runs, so this
// pass is idempotent on fresh installs and upgrades alike.
func migrateBots(db *sql.DB) {
	// Session unification collapsed bot_tasks into sessions and bot_runs into
	// session_runs. Only A-class Bot table retrofits remain here.
	addColumnIfNotExists(db, "bot_automation_runs", "approval_request_id", fkType()+" DEFAULT NULL")
	addColumnIfNotExists(db, "bot_automation_runs", "resume_context", "TEXT NOT NULL DEFAULT '{}'")
	addColumnIfNotExists(db, "bot_automation_runs", "input_tokens", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "bot_automation_runs", "output_tokens", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "bot_automation_runs", "cache_creation_tokens", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "bot_automation_runs", "cache_read_tokens", "INTEGER NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "bot_automation_runs", "attempts", "INTEGER NOT NULL DEFAULT 0")
	migrateBotAutomationRunWaitingHuman(db)
	migrateBotChatBindingObservePurpose(db)
	migrateBotMemoryTrust(db)

	indexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_bots_owner ON bots(owner_type, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_projects_project ON bot_projects(project_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_projects_one_default ON bot_projects(bot_id) WHERE is_default = 1`,
		`CREATE INDEX IF NOT EXISTS idx_bot_memories_scope ON bot_memories(bot_id, scope, scope_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_memories_dedup ON bot_memories(bot_id, scope, scope_id, dedup_key)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_memories_superseded ON bot_memories(superseded_by)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_memories_owner ON bot_memories(owner_type, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_memories_active_scope ON bot_memories(bot_id, owner_type, owner_id, scope, scope_id) WHERE deleted_at IS NULL AND superseded_by IS NULL AND expired_at IS NULL`,
		`CREATE INDEX IF NOT EXISTS idx_bot_assets_bot_kind ON bot_assets(bot_id, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_assets_owner ON bot_assets(owner_type, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_asset_versions_asset ON bot_asset_versions(asset_id, version DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_asset_versions_bot ON bot_asset_versions(bot_id, created_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_asset_versions_applied ON bot_asset_versions(asset_id, version) WHERE status = 'applied'`,
		`CREATE INDEX IF NOT EXISTS idx_bot_audit_events_bot ON bot_audit_events(bot_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_audit_events_owner ON bot_audit_events(owner_type, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_memory_versions_bot ON bot_memory_versions(bot_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_chat_bindings_bot ON bot_chat_bindings(bot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_chat_bindings_channel ON bot_chat_bindings(channel_id, external_chat_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_observe_configs_bot ON bot_observe_configs(bot_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_observe_messages_dedupe ON bot_observe_messages(bot_id, binding_id, event_key) WHERE event_key <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_bot_observe_messages_scope ON bot_observe_messages(bot_id, binding_id, external_chat_id, external_thread_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_observe_messages_owner ON bot_observe_messages(owner_type, owner_id, bot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_connectors_bot ON bot_connectors(bot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_automation_runs_approval ON bot_automation_runs(approval_request_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_automation ON bot_automation_dead_letters(automation_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_bot ON bot_automation_dead_letters(bot_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_owner ON bot_automation_dead_letters(owner_type, owner_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_idempotency ON bot_automation_dead_letters(automation_id, idempotency_key) WHERE idempotency_key <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_bot_groups_owner ON bot_groups(owner_type, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_group_members_bot ON bot_group_members(bot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_group_messages_group_id ON bot_group_messages(group_id, id DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_group_messages_idempotency ON bot_group_messages(group_id, idempotency_key) WHERE idempotency_key <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_bot_group_audit_events_owner ON bot_group_audit_events(owner_type, owner_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_group_audit_events_group ON bot_group_audit_events(group_id, created_at DESC)`,
	}
	for _, stmt := range indexes {
		if _, err := execMigration(db, stmt); err != nil {
			slog.Warn("bot table index creation failed", "error", err)
		}
	}
	// Existing Bot main/task sessions created before full-open permissions
	// defaulted to "default" (per-action approval prompts). Move them to
	// bypassPermissions once so Bot agents run without repeated authorization.
	w := Wrap(db)
	if !migrationApplied(w, "bot_workspace_bypass_permissions_v1") {
		if _, err := execMigration(db, `UPDATE session_env
			SET value = 'bypassPermissions'
			WHERE key = 'NIUNIU_PERMISSION_MODE'
			  AND value = 'default'
			  AND session_id IN (
				SELECT id FROM sessions WHERE kind = 'main'
				UNION
				SELECT id FROM sessions WHERE bot_id IS NOT NULL AND kind IN ('agent','terminal')
			  )`); err != nil {
			slog.Warn("bot workspace permission upgrade failed", "error", err)
		} else {
			markMigration(w, "bot_workspace_bypass_permissions_v1")
		}
	}
	// The append-only audit triggers also exist in the schema files for fresh
	// installs; create them here for databases created before this migration.
	if Driver == "postgres" {
		stmts := []string{
			`CREATE OR REPLACE FUNCTION bot_audit_events_append_only() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.asset_id IS NOT NULL AND NEW.asset_id IS NULL
           AND NEW.id = OLD.id AND NEW.bot_id = OLD.bot_id
           AND NEW.owner_type = OLD.owner_type AND NEW.owner_id = OLD.owner_id
           AND NEW.event_type = OLD.event_type AND NEW.actor = OLD.actor
           AND NEW.source_type = OLD.source_type AND NEW.source_ref = OLD.source_ref
           AND NEW.asset_kind = OLD.asset_kind AND NEW.asset_key = OLD.asset_key
           AND NEW.version = OLD.version AND NEW.outcome = OLD.outcome
           AND NEW.reason = OLD.reason AND NEW.details = OLD.details
           AND NEW.created_at = OLD.created_at THEN
            RETURN NEW;
        END IF;
        RAISE EXCEPTION 'bot_audit_events is append-only';
    END IF;
    IF TG_OP = 'DELETE' AND NOT EXISTS (SELECT 1 FROM bots WHERE id = OLD.bot_id) THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'bot_audit_events is append-only';
END;
$$ LANGUAGE plpgsql`,
			`DROP TRIGGER IF EXISTS trg_bot_audit_events_append_only ON bot_audit_events`,
			`CREATE TRIGGER trg_bot_audit_events_append_only
BEFORE UPDATE OR DELETE ON bot_audit_events
FOR EACH ROW EXECUTE FUNCTION bot_audit_events_append_only()`,
		}
		for _, stmt := range stmts {
			if _, err := execMigration(db, stmt); err != nil {
				slog.Warn("bot audit trigger creation failed", "error", err)
			}
		}
		return
	}
	triggers := []string{
		`CREATE TRIGGER IF NOT EXISTS trg_bot_audit_events_no_update
BEFORE UPDATE ON bot_audit_events
WHEN NOT (
    OLD.asset_id IS NOT NULL AND NEW.asset_id IS NULL
    AND OLD.id = NEW.id AND OLD.bot_id = NEW.bot_id
    AND OLD.owner_type = NEW.owner_type AND OLD.owner_id = NEW.owner_id
    AND OLD.event_type = NEW.event_type AND OLD.actor = NEW.actor
    AND OLD.source_type = NEW.source_type AND OLD.source_ref = NEW.source_ref
    AND OLD.asset_kind = NEW.asset_kind AND OLD.asset_key = NEW.asset_key
    AND OLD.version = NEW.version AND OLD.outcome = NEW.outcome
    AND OLD.reason = NEW.reason AND OLD.details = NEW.details
    AND OLD.created_at = NEW.created_at
)
BEGIN
    SELECT RAISE(ABORT, 'bot_audit_events is append-only');
END`,
		`CREATE TRIGGER IF NOT EXISTS trg_bot_audit_events_no_delete
BEFORE DELETE ON bot_audit_events
WHEN EXISTS (SELECT 1 FROM bots WHERE id = OLD.bot_id)
BEGIN
    SELECT RAISE(ABORT, 'bot_audit_events is append-only');
END`,
	}
	for _, stmt := range triggers {
		if _, err := execMigration(db, stmt); err != nil {
			slog.Warn("bot audit trigger creation failed", "error", err)
		}
	}
	migrateBotMemoryVersionKinds(db)
}

func migrateBotMemoryVersionKinds(db *sql.DB) {
	if Driver == "postgres" {
		w := Wrap(db)
		if migrationApplied(w, "bot_memory_version_kinds_v2") {
			return
		}
		stmts := []string{
			`ALTER TABLE bot_memory_versions DROP CONSTRAINT IF EXISTS bot_memory_versions_kind_check`,
			`ALTER TABLE bot_memory_versions ADD CONSTRAINT bot_memory_versions_kind_check
				CHECK (kind IN ('upkeep','undo','write','update','supersede','delete','restore','expire'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateBotMemoryVersionKinds (pg): step failed", "error", err)
				return
			}
		}
		markMigration(w, "bot_memory_version_kinds_v2")
		return
	}
	migrateBotMemoryVersionKindsSQLite(db, Wrap(db))
}

func migrateBotMemoryVersionKindsSQLite(db *sql.DB, w *DB) {
	if migrationApplied(w, "bot_memory_version_kinds_v2") {
		return
	}
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='bot_memory_versions'`).Scan(&ddl); err != nil {
		// Table is created by schema.sql; nothing to retrofit.
		markMigration(w, "bot_memory_version_kinds_v2")
		return
	}
	if strings.Contains(ddl, "'write'") {
		markMigration(w, "bot_memory_version_kinds_v2")
		return
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("migrateBotMemoryVersionKinds (sqlite): disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("migrateBotMemoryVersionKinds (sqlite): begin tx failed", "error", err)
		return
	}
	stmts := []string{
		`CREATE TABLE bot_memory_versions_v2_new (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			bot_id          INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id        INTEGER NOT NULL DEFAULT 0,
			version         INTEGER NOT NULL DEFAULT 1,
			kind            TEXT NOT NULL DEFAULT 'upkeep' CHECK (kind IN ('upkeep','undo','write','update','supersede','delete','restore','expire')),
			summary         TEXT NOT NULL DEFAULT '',
			diff            TEXT NOT NULL DEFAULT '',
			before_snapshot TEXT NOT NULL DEFAULT '[]',
			after_snapshot  TEXT NOT NULL DEFAULT '[]',
			author          TEXT NOT NULL DEFAULT 'system' CHECK (author IN ('bot','owner','system')),
			source_type     TEXT NOT NULL DEFAULT 'memory_upkeep',
			source_ref      TEXT NOT NULL DEFAULT '',
			base_version    INTEGER NOT NULL DEFAULT 0,
			status          TEXT NOT NULL DEFAULT 'applied' CHECK (status IN ('applied','failed')),
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(bot_id, version)
		)`,
		`INSERT INTO bot_memory_versions_v2_new
			(id, bot_id, owner_type, owner_id, version, kind, summary, diff,
			 before_snapshot, after_snapshot, author, source_type, source_ref,
			 base_version, status, created_at)
			SELECT id, bot_id, owner_type, owner_id, version, kind, summary, diff,
			       before_snapshot, after_snapshot, author, source_type, source_ref,
			       base_version, status, created_at
			FROM bot_memory_versions`,
		`DROP TABLE bot_memory_versions`,
		`ALTER TABLE bot_memory_versions_v2_new RENAME TO bot_memory_versions`,
		`CREATE INDEX IF NOT EXISTS idx_bot_memory_versions_bot ON bot_memory_versions(bot_id, created_at DESC)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			slog.Warn("migrateBotMemoryVersionKinds (sqlite): step failed", "error", err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("migrateBotMemoryVersionKinds (sqlite): commit failed", "error", err)
		return
	}
	markMigration(w, "bot_memory_version_kinds_v2")
	slog.Info("migrateBotMemoryVersionKinds: bot_memory_versions.kind CHECK widened")
}

// migrateBotAutomationRunWaitingHuman admits 'waiting_human' to
// bot_automation_runs.status so an automation run can suspend on an approval
// node and be resumed by the IM / ask-user callback. Fresh DBs get the widened
// CHECK from the schema files; SQLite rebuilds the table from its stored DDL
// and Postgres swaps the named constraint in place.
func migrateBotAutomationRunWaitingHuman(db *sql.DB) {
	const (
		oldEnum = "('queued','running','success','failed','blocked','skipped','rate_limited','concurrency_limited','budget_exceeded')"
		newEnum = "('queued','running','waiting_human','success','failed','blocked','skipped','rate_limited','concurrency_limited','budget_exceeded')"
	)
	w := Wrap(db)
	if migrationApplied(w, "allow_bot_automation_run_waiting_human_v1") {
		return
	}
	if Driver == "postgres" {
		stmts := []string{
			`ALTER TABLE bot_automation_runs DROP CONSTRAINT IF EXISTS bot_automation_runs_status_check`,
			`ALTER TABLE bot_automation_runs ADD CONSTRAINT bot_automation_runs_status_check
				CHECK (status IN ('queued','running','waiting_human','success','failed','blocked','skipped','rate_limited','concurrency_limited','budget_exceeded'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateBotAutomationRunWaitingHuman (pg): step failed", "error", err)
				return
			}
		}
	} else if err := rebuildSQLiteWidenCheck(db, "bot_automation_runs", oldEnum, newEnum); err != nil {
		slog.Warn("migrateBotAutomationRunWaitingHuman (sqlite): rebuild failed", "error", err)
		return
	}
	markMigration(w, "allow_bot_automation_run_waiting_human_v1")
	slog.Info("migrateBotAutomationRunWaitingHuman: bot_automation_runs.status widened for 'waiting_human'")
}

// migrateModels retrofits the DSH model-window columns onto existing models
// tables and creates the model-library indexes. The models /
// model_usage_hourly / model_budget_settings tables themselves are created by
// the schema files (CREATE TABLE IF NOT EXISTS) before Migrate runs, so the
// column adds are no-ops on fresh DBs and the pass is safe to repeat.
func migrateModels(db *sql.DB) {
	addColumnIfNotExists(db, "models", "context_window", "INTEGER")
	addColumnIfNotExists(db, "models", "max_output_tokens", "INTEGER")
	addColumnIfNotExists(db, "models", "api", "TEXT")

	indexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_models_owner ON models(owner_type, owner_id, enabled)`,
		`CREATE INDEX IF NOT EXISTS idx_model_usage_owner_time ON model_usage_hourly(owner_type, owner_id, bucket_hour)`,
		`CREATE INDEX IF NOT EXISTS idx_model_usage_project_time ON model_usage_hourly(project_id, bucket_hour)`,
	}
	for _, stmt := range indexes {
		if _, err := execMigration(db, stmt); err != nil {
			slog.Warn("model library index creation failed", "error", err)
		}
	}
}

// migrateAskUserRequestKind retrofits the ask-user kind/metadata columns onto
// existing databases. Defaults preserve current behavior: legacy ask-user rows
// read back as kind='agent_question' with an empty metadata object. No CHECK is
// added to these migration columns (SQLite cannot add one via ALTER TABLE), and
// fresh DBs get none either, so both paths stay equivalent.
func migrateAskUserRequestKind(db *sql.DB) error {
	addColumnIfNotExists(db, "agent_ask_user_requests", "kind", "TEXT NOT NULL DEFAULT 'agent_question'")
	addColumnIfNotExists(db, "agent_ask_user_requests", "metadata_json", "TEXT NOT NULL DEFAULT '{}'")

	// The index is created here, not in the schema files: it sits on a
	// migration-added column, and schema.sql runs before Migrate on existing
	// DBs, where the column does not exist yet.
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_aaur_kind_status ON agent_ask_user_requests(kind, status)`); err != nil {
		return err
	}
	return nil
}

// migrateIMBotAllowWechat relaxes the im_bot_channels.channel_type and
// im_bot_onboarding_tokens.platform CHECK enums to include 'wechat'. Both are
// marker-gated and dual-driver. On fresh installs the schema files already carry
// 'wechat', so the rebuild is a one-time no-op that reproduces the same table.
func migrateIMBotAllowWechat(db *sql.DB) {
	w := Wrap(db)
	if Driver == "postgres" {
		if migrationApplied(w, "im_bot_allow_wechat_v1") {
			return
		}
		// Inline column CHECKs get the default name <table>_<column>_check.
		stmts := []string{
			`ALTER TABLE im_bot_channels DROP CONSTRAINT IF EXISTS im_bot_channels_channel_type_check`,
			`ALTER TABLE im_bot_channels ADD CONSTRAINT im_bot_channels_channel_type_check
				CHECK (channel_type IN ('lark','dingtalk','telegram','wework','wechat'))`,
			`ALTER TABLE im_bot_onboarding_tokens DROP CONSTRAINT IF EXISTS im_bot_onboarding_tokens_platform_check`,
			`ALTER TABLE im_bot_onboarding_tokens ADD CONSTRAINT im_bot_onboarding_tokens_platform_check
				CHECK (platform IN ('lark','dingtalk','telegram','wework','wechat'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateIMBotAllowWechat (pg): step failed",
					"first_line", strings.SplitN(s, "\n", 2)[0], "error", err)
				return // leave marker unset; next start retries
			}
		}
		markMigration(w, "im_bot_allow_wechat_v1")
		return
	}
	migrateIMBotAllowWechatSQLite(db, w)
}

// migrateIMBotAllowWechatSQLite rebuilds both tables with the widened CHECK.
// im_bot_channels is FK-referenced by im_bot_inbox (and legacy tables before
// their cleanup migration) so it is rebuilt
// with foreign_keys OFF, preserving id and recreating its indexes — mirroring
// migrateIMBotChannelsDropProjectIDSQLite.
// tableCheckAllowsWechat reports whether a SQLite table's stored DDL already
// lists 'wechat' in its CHECK enum (true for fresh installs created from the
// current schema.sql). It reads sqlite_master.sql; a missing table or read error
// yields false so the migration proceeds cautiously.
func tableCheckAllowsWechat(db *sql.DB, table string) bool {
	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl)
	if err != nil {
		return false
	}
	return strings.Contains(ddl, "'wechat'")
}

func migrateIMBotAllowWechatSQLite(db *sql.DB, w *DB) {
	if migrationApplied(w, "im_bot_allow_wechat_v1") {
		return
	}
	// Fresh installs already carry 'wechat' in both CHECK enums (schema.sql), so
	// there is nothing to rebuild. Skip early — crucially BEFORE toggling
	// PRAGMA foreign_keys, because the rebuild's `foreign_keys = ON` would leak
	// onto a pooled connection and change enforcement for unrelated code (unit
	// tests open SQLite with foreign_keys OFF by default, so a leaked ON breaks
	// their intentionally-dangling FKs).
	if tableCheckAllowsWechat(db, "im_bot_channels") && tableCheckAllowsWechat(db, "im_bot_onboarding_tokens") {
		markMigration(w, "im_bot_allow_wechat_v1")
		return
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("migrateIMBotAllowWechat (sqlite): disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("migrateIMBotAllowWechat (sqlite): begin tx failed", "error", err)
		return
	}
	stmts := []string{
		`CREATE TABLE im_bot_channels_wechat_new (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id        INTEGER NOT NULL DEFAULT 0,
			credential_fingerprint TEXT NOT NULL DEFAULT '',
			channel_type    TEXT NOT NULL CHECK (channel_type IN ('lark','dingtalk','telegram','wework','wechat')),
			name            TEXT NOT NULL,
			connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
			credential_enc  TEXT NOT NULL DEFAULT '',
			webhook_secret  TEXT NOT NULL DEFAULT '',
			status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(owner_type, owner_id, channel_type, name)
		)`,
		`INSERT INTO im_bot_channels_wechat_new
			(id, owner_type, owner_id, credential_fingerprint, channel_type, name,
			 connection_mode, credential_enc, webhook_secret, status, created_at, updated_at)
			SELECT id, owner_type, owner_id, credential_fingerprint, channel_type, name,
			       connection_mode, credential_enc, webhook_secret, status, created_at, updated_at
			FROM im_bot_channels`,
		`DROP TABLE im_bot_channels`,
		`ALTER TABLE im_bot_channels_wechat_new RENAME TO im_bot_channels`,
		`CREATE INDEX IF NOT EXISTS idx_im_bot_channels_owner ON im_bot_channels(owner_type, owner_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_im_bot_channels_owner_type_name
			ON im_bot_channels(owner_type, owner_id, channel_type, name)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_im_bot_channels_owner_fingerprint
			ON im_bot_channels(owner_type, owner_id, channel_type, credential_fingerprint)
			WHERE credential_fingerprint != ''`,
		`CREATE INDEX IF NOT EXISTS idx_im_bot_channels_status_mode ON im_bot_channels(status, connection_mode)`,
		// im_bot_onboarding_tokens: not FK-referenced; straightforward rebuild.
		`CREATE TABLE im_bot_onboarding_tokens_wechat_new (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			token_hash      TEXT NOT NULL UNIQUE,
			project_id      INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			platform        TEXT NOT NULL CHECK (platform IN ('lark','dingtalk','telegram','wework','wechat')),
			channel_name    TEXT NOT NULL DEFAULT '',
			connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
			expires_at      TIMESTAMP NOT NULL,
			used_at         TIMESTAMP,
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO im_bot_onboarding_tokens_wechat_new
			(id, token_hash, project_id, platform, channel_name, connection_mode, expires_at, used_at, created_at)
			SELECT id, token_hash, project_id, platform, channel_name, connection_mode, expires_at, used_at, created_at
			FROM im_bot_onboarding_tokens`,
		`DROP TABLE im_bot_onboarding_tokens`,
		`ALTER TABLE im_bot_onboarding_tokens_wechat_new RENAME TO im_bot_onboarding_tokens`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			slog.Warn("migrateIMBotAllowWechat (sqlite): step failed",
				"error", err, "first_line", strings.SplitN(stmt, "\n", 2)[0])
			return // leave marker unset; next start retries
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("migrateIMBotAllowWechat (sqlite): commit failed", "error", err)
		return
	}
	markMigration(w, "im_bot_allow_wechat_v1")
	slog.Info("migrateIMBotAllowWechat: channel_type/platform CHECK widened for 'wechat'")
}

// migrateAllowOmpCLIType widens the closes cli_type enums on workspaces cli_type
// and projects default_cli_type to admit 'omp' (oh-my-pi), the general-purpose
// agent backend. Dual-driver: Postgres swaps the two named CHECK constraints in
// place; SQLite (no ALTER-CHECK) rebuilds both tables via their actual stored
// DDL with the enum widened, so the rebuild is robust to column drift.
func migrateAllowOmpCLIType(db *sql.DB) {
	oldEnum := "('claude','codex','qwen')"
	newEnum := "('claude','codex','qwen','omp')"
	if Driver == "postgres" {
		migrateAllowOmpCLITypePostgres(db)
		return
	}
	migrateAllowOmpCLITypeSQLite(db, Wrap(db), oldEnum, newEnum)
}

func migrateAllowOmpCLITypePostgres(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "allow_omp_cli_type_v1") {
		return
	}
	// Inline column CHECKs get the default name <table>_<column>_check.
	stmts := []string{
		`ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_cli_type_check`,
		`ALTER TABLE sessions ADD CONSTRAINT sessions_cli_type_check
			CHECK (cli_type IN ('claude','codex','qwen','omp'))`,
		`ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_default_cli_type_check`,
		`ALTER TABLE projects ADD CONSTRAINT projects_default_cli_type_check
			CHECK (default_cli_type IN ('claude','codex','qwen','omp'))`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("migrateAllowOmpCLIType (pg): step failed", "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_omp_cli_type_v1")
	slog.Info("migrateAllowOmpCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'omp'")
}

// migrateAllowOmpCLITypeSQLite rebuilds the workspaces and projects tables with
// the widened cli_type CHECK. Unlike the hand-authored rebuilds elsewhere, it
// derives the new table from the CURRENT stored DDL (sqlite_master.sql) and
// only widens the enum string, so any future column additions are preserved
// automatically. Indexes are recreated from sqlite_master.
func migrateAllowOmpCLITypeSQLite(db *sql.DB, w *DB, oldEnum, newEnum string) {
	if migrationApplied(w, "allow_omp_cli_type_v1") {
		return
	}
	for _, table := range []string{"sessions", "projects"} {
		if err := rebuildSQLiteWidenCheck(db, table, oldEnum, newEnum); err != nil {
			slog.Warn("migrateAllowOmpCLIType (sqlite): rebuild failed", "table", table, "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_omp_cli_type_v1")
	slog.Info("migrateAllowOmpCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'omp'")
}

// migrateAllowGooseCLIType widens the cli_type enums on workspaces.cli_type and
// projects.default_cli_type to admit 'goose' (Block's Goose), the
// general-purpose MCP-first agent backend. Same dual-driver strategy as the omp
// widening: it advances the enum from the 4-value set to the 5-value set.
func migrateAllowGooseCLIType(db *sql.DB) {
	oldEnum := "('claude','codex','qwen','omp')"
	newEnum := "('claude','codex','qwen','omp','goose')"
	if Driver == "postgres" {
		migrateAllowGooseCLITypePostgres(db)
		return
	}
	migrateAllowGooseCLITypeSQLite(db, Wrap(db), oldEnum, newEnum)
}

func migrateAllowGooseCLITypePostgres(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "allow_goose_cli_type_v1") {
		return
	}
	stmts := []string{
		`ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_cli_type_check`,
		`ALTER TABLE sessions ADD CONSTRAINT sessions_cli_type_check
			CHECK (cli_type IN ('claude','codex','qwen','omp','goose'))`,
		`ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_default_cli_type_check`,
		`ALTER TABLE projects ADD CONSTRAINT projects_default_cli_type_check
			CHECK (default_cli_type IN ('claude','codex','qwen','omp','goose'))`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("migrateAllowGooseCLIType (pg): step failed", "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_goose_cli_type_v1")
	slog.Info("migrateAllowGooseCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'goose'")
}

// migrateAllowGooseCLITypeSQLite rebuilds the workspaces and projects tables with
// the widened cli_type CHECK (reusing the omp widening's stored-DDL rebuild).
func migrateAllowGooseCLITypeSQLite(db *sql.DB, w *DB, oldEnum, newEnum string) {
	if migrationApplied(w, "allow_goose_cli_type_v1") {
		return
	}
	for _, table := range []string{"sessions", "projects"} {
		if err := rebuildSQLiteWidenCheck(db, table, oldEnum, newEnum); err != nil {
			slog.Warn("migrateAllowGooseCLIType (sqlite): rebuild failed", "table", table, "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_goose_cli_type_v1")
	slog.Info("migrateAllowGooseCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'goose'")
}

// migrateAllowCursorCLIType widens the cli_type enums on workspaces.cli_type and
// projects.default_cli_type to admit 'cursor' (Cursor's headless cursor-agent
// CLI). Same dual-driver strategy as the goose widening: it advances the enum
// from the 5-value set to the 6-value set.
func migrateAllowCursorCLIType(db *sql.DB) {
	oldEnum := "('claude','codex','qwen','omp','goose')"
	newEnum := "('claude','codex','qwen','omp','goose','cursor')"
	if Driver == "postgres" {
		migrateAllowCursorCLITypePostgres(db)
		return
	}
	migrateAllowCursorCLITypeSQLite(db, Wrap(db), oldEnum, newEnum)
}

func migrateAllowCursorCLITypePostgres(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "allow_cursor_cli_type_v1") {
		return
	}
	stmts := []string{
		`ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_cli_type_check`,
		`ALTER TABLE sessions ADD CONSTRAINT sessions_cli_type_check
			CHECK (cli_type IN ('claude','codex','qwen','omp','goose','cursor'))`,
		`ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_default_cli_type_check`,
		`ALTER TABLE projects ADD CONSTRAINT projects_default_cli_type_check
			CHECK (default_cli_type IN ('claude','codex','qwen','omp','goose','cursor'))`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("migrateAllowCursorCLIType (pg): step failed", "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_cursor_cli_type_v1")
	slog.Info("migrateAllowCursorCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'cursor'")
}

// migrateAllowCursorCLITypeSQLite rebuilds the workspaces and projects tables
// with the widened cli_type CHECK (reusing the stored-DDL rebuild helper).
func migrateAllowCursorCLITypeSQLite(db *sql.DB, w *DB, oldEnum, newEnum string) {
	if migrationApplied(w, "allow_cursor_cli_type_v1") {
		return
	}
	for _, table := range []string{"sessions", "projects"} {
		if err := rebuildSQLiteWidenCheck(db, table, oldEnum, newEnum); err != nil {
			slog.Warn("migrateAllowCursorCLIType (sqlite): rebuild failed", "table", table, "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_cursor_cli_type_v1")
	slog.Info("migrateAllowCursorCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'cursor'")
}

// migrateAllowNiuniuCLIType widens the cli_type enums on workspaces.cli_type
// and projects.default_cli_type to admit 'niuniu' (niuniu's own agent, the
// agent/ Go module). Same dual-driver strategy as the cursor widening: it
// advances the enum from the 6-value set to the 7-value set.
func migrateAllowNiuniuCLIType(db *sql.DB) {
	oldEnum := "('claude','codex','qwen','omp','goose','cursor')"
	newEnum := "('claude','codex','qwen','omp','goose','cursor','niuniu')"
	if Driver == "postgres" {
		migrateAllowNiuniuCLITypePostgres(db)
		return
	}
	migrateAllowNiuniuCLITypeSQLite(db, Wrap(db), oldEnum, newEnum)
}

func migrateAllowNiuniuCLITypePostgres(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "allow_niuniu_cli_type_v1") {
		return
	}
	stmts := []string{
		`ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_cli_type_check`,
		`ALTER TABLE sessions ADD CONSTRAINT sessions_cli_type_check
			CHECK (cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu'))`,
		`ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_default_cli_type_check`,
		`ALTER TABLE projects ADD CONSTRAINT projects_default_cli_type_check
			CHECK (default_cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu'))`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("migrateAllowNiuniuCLIType (pg): step failed", "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_niuniu_cli_type_v1")
	slog.Info("migrateAllowNiuniuCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'niuniu'")
}

// migrateAllowNiuniuCLITypeSQLite rebuilds the workspaces and projects tables
// with the widened cli_type CHECK (reusing the stored-DDL rebuild helper).
func migrateAllowNiuniuCLITypeSQLite(db *sql.DB, w *DB, oldEnum, newEnum string) {
	if migrationApplied(w, "allow_niuniu_cli_type_v1") {
		return
	}
	for _, table := range []string{"sessions", "projects"} {
		if err := rebuildSQLiteWidenCheck(db, table, oldEnum, newEnum); err != nil {
			slog.Warn("migrateAllowNiuniuCLIType (sqlite): rebuild failed", "table", table, "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_niuniu_cli_type_v1")
	slog.Info("migrateAllowNiuniuCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'niuniu'")
}

// migrateAllowDshCLIType widens the cli_type enums on workspaces.cli_type and
// projects.default_cli_type to admit 'dsh' (the DeepSeek Harness ACP backend).
// Same dual-driver strategy as the niuniu widening: it advances the enum from
// the 7-value set to the 8-value set.
func migrateAllowDshCLIType(db *sql.DB) {
	oldEnum := "('claude','codex','qwen','omp','goose','cursor','niuniu')"
	newEnum := "('claude','codex','qwen','omp','goose','cursor','niuniu','dsh')"
	if Driver == "postgres" {
		migrateAllowDshCLITypePostgres(db)
		return
	}
	migrateAllowDshCLITypeSQLite(db, Wrap(db), oldEnum, newEnum)
}

func migrateAllowDshCLITypePostgres(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "allow_dsh_cli_type_v1") {
		return
	}
	stmts := []string{
		`ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_cli_type_check`,
		`ALTER TABLE sessions ADD CONSTRAINT sessions_cli_type_check
			CHECK (cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu','dsh'))`,
		`ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_default_cli_type_check`,
		`ALTER TABLE projects ADD CONSTRAINT projects_default_cli_type_check
			CHECK (default_cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu','dsh'))`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("migrateAllowDshCLIType (pg): step failed", "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_dsh_cli_type_v1")
	slog.Info("migrateAllowDshCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'dsh'")
}

// migrateAllowDshCLITypeSQLite rebuilds the workspaces and projects tables
// with the widened cli_type CHECK (reusing the stored-DDL rebuild helper).
func migrateAllowDshCLITypeSQLite(db *sql.DB, w *DB, oldEnum, newEnum string) {
	if migrationApplied(w, "allow_dsh_cli_type_v1") {
		return
	}
	for _, table := range []string{"sessions", "projects"} {
		if err := rebuildSQLiteWidenCheck(db, table, oldEnum, newEnum); err != nil {
			slog.Warn("migrateAllowDshCLIType (sqlite): rebuild failed", "table", table, "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "allow_dsh_cli_type_v1")
	slog.Info("migrateAllowDshCLIType: workspaces.cli_type / projects.default_cli_type CHECK widened for 'dsh'")
}

// migrateAllowMcpKBSource widens knowledge_bases.source_kind to admit 'mcp'
// (an external knowledge-base MCP endpoint as a first-class KB source kind).
// Dual-driver, marker-gated. On fresh installs the schema files already carry
// 'mcp', so the rebuild is a one-time no-op that reproduces the same table.
//
// SQLite has no ALTER for CHECK, so the table is rebuilt from a HAND-AUTHORED
// full DDL (every current column, including the migrate-added ingest_* columns)
// and copied by explicit column list. rebuildSQLiteWidenCheck cannot be used
// here: it rebuilds from the stored sqlite_master DDL, which predates the
// ALTER-added columns and would drop them on the positional SELECT * copy.
func migrateAllowMcpKBSource(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "allow_mcp_kb_source_v1") {
		return
	}
	if Driver == "postgres" {
		stmts := []string{
			`ALTER TABLE knowledge_bases DROP CONSTRAINT IF EXISTS knowledge_bases_source_kind_check`,
			`ALTER TABLE knowledge_bases ADD CONSTRAINT knowledge_bases_source_kind_check
				CHECK (source_kind IN ('local','url','repo','mcp'))`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				slog.Warn("migrateAllowMcpKBSource (pg): step failed", "error", err)
				return // leave marker unset; next start retries
			}
		}
		markMigration(w, "allow_mcp_kb_source_v1")
		slog.Info("migrateAllowMcpKBSource: knowledge_bases.source_kind CHECK widened for 'mcp'")
		return
	}

	// SQLite: skip fresh installs whose stored DDL already admits 'mcp'.
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='knowledge_bases'`).Scan(&ddl); err != nil {
		slog.Warn("migrateAllowMcpKBSource (sqlite): lookup failed", "error", err)
		return
	}
	if strings.Contains(ddl, "'mcp'") {
		markMigration(w, "allow_mcp_kb_source_v1")
		return
	}

	cols := "id, owner_type, owner_id, name, description, source_kind, source_addr, source_config, status, ingest_status, ingest_progress, ingest_error, doc_count, chunk_count, last_indexed_at, created_at, updated_at"
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("migrateAllowMcpKBSource (sqlite): disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("migrateAllowMcpKBSource (sqlite): begin tx failed", "error", err)
		return
	}
	stmts := []string{
		`CREATE TABLE knowledge_bases_new (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id        INTEGER NOT NULL DEFAULT 0,
			name            TEXT NOT NULL,
			description     TEXT NOT NULL DEFAULT '',
			source_kind     TEXT NOT NULL DEFAULT 'local' CHECK (source_kind IN ('local','url','repo','mcp')),
			source_addr     TEXT NOT NULL DEFAULT '',
			source_config   TEXT NOT NULL DEFAULT '{}',
			status          TEXT NOT NULL DEFAULT 'enabled',
			ingest_status   TEXT NOT NULL DEFAULT 'ready',
			ingest_progress INTEGER NOT NULL DEFAULT 0,
			ingest_error    TEXT NOT NULL DEFAULT '',
			doc_count       INTEGER NOT NULL DEFAULT 0,
			chunk_count     INTEGER NOT NULL DEFAULT 0,
			last_indexed_at TIMESTAMP DEFAULT NULL,
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(owner_type, owner_id, name)
		)`,
		`INSERT INTO knowledge_bases_new (` + cols + `) SELECT ` + cols + ` FROM knowledge_bases`,
		`DROP TABLE knowledge_bases`,
		`ALTER TABLE knowledge_bases_new RENAME TO knowledge_bases`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			_ = tx.Rollback()
			slog.Warn("migrateAllowMcpKBSource (sqlite): step failed",
				"error", err, "first_line", strings.SplitN(s, "\n", 2)[0])
			return // leave marker unset; next start retries
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("migrateAllowMcpKBSource (sqlite): commit failed", "error", err)
		return
	}
	markMigration(w, "allow_mcp_kb_source_v1")
	slog.Info("migrateAllowMcpKBSource: knowledge_bases.source_kind CHECK widened for 'mcp'")
}

const allCliTypeEnum = "('claude','codex','qwen','omp','goose','cursor','niuniu','dsh')"

// rebuildSQLiteWidenCheck rebuilds a single SQLite table with oldEnum replaced
// by newEnum inside its stored CREATE TABLE DDL, preserving all columns and
// constraints (only the enum literal changes) and recreating its indexes.
// It is a marker-less step; the caller owns the migration marker. Returns nil
// when the table is missing or already widened.
//
// SQLite rewrites the stored DDL after ALTER TABLE ... RENAME TO with the
// table name quoted (CREATE TABLE "workspaces" ...), so the new-table rename
// below must match optional quotes; a naive "CREATE TABLE workspaces" replace
// silently leaves the old name and the CREATE then fails on every retry.
func rebuildSQLiteWidenCheck(db *sql.DB, table, oldEnum, newEnum string) error {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
		return nil // table missing
	}
	if strings.Contains(ddl, newEnum) {
		return nil // already widened
	}
	if !strings.Contains(ddl, oldEnum) {
		slog.Warn("rebuildSQLiteWidenCheck: unexpected DDL; skipping", "table", table)
		return nil
	}
	newDDL := strings.Replace(ddl, oldEnum, newEnum, 1)
	return rebuildSQLiteTableDDL(db, table, newDDL)
}

// rebuildSQLiteTableDDL replaces a SQLite table using the supplied CREATE
// TABLE statement (which must name the table exactly as `table`), copying all
// rows and recreating indexes. FK enforcement is disabled on the same pinned
// *sql.Conn that runs the transaction: PRAGMA foreign_keys is per connection,
// so issuing it on the *sql.DB pool can land on a different connection and
// make DROP TABLE fail with FK violations on populated DBs.
func rebuildSQLiteTableDDL(db *sql.DB, table, newDDL string) error {
	nameRe := regexp.MustCompile(`(?i)CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?["` + "`" + `]?` + regexp.QuoteMeta(table) + `["` + "`" + `]?`)
	if !nameRe.MatchString(newDDL) {
		return fmt.Errorf("rebuild %s: CREATE TABLE statement for %s not found", table, table)
	}
	newName := table + "_cli_widen_new"
	newDDL = nameRe.ReplaceAllString(newDDL, "CREATE TABLE "+newName)

	// Preserve indexes.
	type idx struct{ name, sql string }
	var indexes []idx
	rows, err := db.Query(`SELECT name, sql FROM sqlite_master WHERE type='index' AND tbl_name=? AND sql IS NOT NULL`, table)
	if err != nil {
		return err
	}
	for rows.Next() {
		var i idx
		if err := rows.Scan(&i.name, &i.sql); err != nil {
			rows.Close()
			return err
		}
		indexes = append(indexes, i)
	}
	rows.Close()

	// Preserve triggers that reference this table (SQLite validates trigger
	// bodies while dropping/renaming tables; e.g. projects' Q2 trigger
	// references sessions).
	var triggers []idx
	trows, err := db.Query(`SELECT name, sql FROM sqlite_master WHERE type='trigger' AND sql IS NOT NULL AND (tbl_name=? OR sql LIKE ?)`, table, "%"+table+"%")
	if err != nil {
		return err
	}
	for trows.Next() {
		var i idx
		if err := trows.Scan(&i.name, &i.sql); err != nil {
			trows.Close()
			return err
		}
		triggers = append(triggers, i)
	}
	trows.Close()

	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Drop any stale scratch table left by an interrupted manual attempt.
	stmts := []string{
		`DROP TABLE IF EXISTS ` + newName,
		newDDL,
		`INSERT INTO ` + newName + ` SELECT * FROM ` + table,
		`DROP TABLE ` + table,
		`ALTER TABLE ` + newName + ` RENAME TO ` + table,
	}
	for _, trg := range triggers {
		if _, err := tx.Exec(`DROP TRIGGER IF EXISTS ` + trg.name); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	for _, i := range indexes {
		if _, err := tx.Exec(i.sql); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	for _, trg := range triggers {
		if _, err := tx.Exec(trg.sql); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// migrateRepairCLITypeEnums checks the live cli_type / default_cli_type CHECK
// constraints and widens them to the full supported enum. Unlike the
// incremental chain above it does not depend on old→new enum literals or
// migration markers, so databases left on an older constraint (for example the
// 4-value omp-only CHECK) are healed on the next startup.
func migrateRepairCLITypeEnums(db *sql.DB) {
	if Driver == "postgres" {
		repairPostgresCLITypeConstraint(db, "sessions", "sessions_cli_type_check", "cli_type")
		repairPostgresCLITypeConstraint(db, "projects", "projects_default_cli_type_check", "default_cli_type")
		return
	}
	for _, table := range []string{"sessions", "projects"} {
		if err := widenSQLiteCLITypeCheck(db, table, allCliTypeEnum); err != nil {
			slog.Warn("migrateRepairCLITypeEnums (sqlite): repair failed", "table", table, "error", err)
		}
	}
}

func repairPostgresCLITypeConstraint(db *sql.DB, table, constraint, column string) {
	var def string
	err := db.QueryRow(`SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = $1::regclass AND conname = $2`, table, constraint).Scan(&def)
	if err == nil && strings.Contains(def, "'claude'") && strings.Contains(def, "'codex'") &&
		strings.Contains(def, "'qwen'") && strings.Contains(def, "'omp'") &&
		strings.Contains(def, "'goose'") && strings.Contains(def, "'cursor'") &&
		strings.Contains(def, "'niuniu'") && strings.Contains(def, "'dsh'") {
		return // already admits every engine
	}
	if err != nil && !strings.Contains(err.Error(), "no rows") {
		slog.Warn("migrateRepairCLITypeEnums (pg): read constraint failed", "table", table, "error", err)
		return
	}
	stmts := []string{
		fmt.Sprintf(`ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s`, table, constraint),
		fmt.Sprintf(`ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s IN %s)`, table, constraint, column, allCliTypeEnum),
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("migrateRepairCLITypeEnums (pg): step failed", "table", table, "error", err)
			return
		}
	}
	slog.Info("migrateRepairCLITypeEnums: widened cli_type CHECK", "table", table)
}

var cliTypeCheckRe = regexp.MustCompile(`(?i)\b((?:default_)?cli_type)\s+IN\s*\([^)]*\)`)

// widenSQLiteCLITypeCheck rewrites every cli_type-style enum CHECK in a table's
// stored DDL to fullEnum when it is narrower. Tables whose cli_type column was
// added via ALTER (no CHECK) are left untouched.
func widenSQLiteCLITypeCheck(db *sql.DB, table, fullEnum string) error {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
		return nil // table missing
	}
	matches := cliTypeCheckRe.FindAllStringSubmatch(ddl, -1)
	if len(matches) == 0 {
		return nil
	}
	changed := false
	newDDL := cliTypeCheckRe.ReplaceAllStringFunc(ddl, func(m string) string {
		sub := cliTypeCheckRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		repl := sub[1] + " IN " + fullEnum
		if repl != m {
			changed = true
		}
		return repl
	})
	if !changed {
		return nil
	}
	return rebuildSQLiteTableDDL(db, table, newDDL)
}

// migrateIMBotOnboardingTokens creates the im_bot_onboarding_tokens table on
// existing databases. The table is defined in schema.sql / schema_postgres.sql
// for fresh installs; this migration covers upgraded DBs. Uses EnsureMigration
// for idempotency. The DDL is driver-specific: INTEGER PRIMARY KEY
// AUTOINCREMENT is SQLite-only — Postgres needs BIGSERIAL (mirroring
// schema_postgres.sql), otherwise the statement fails at PARSE time even
// though CREATE TABLE IF NOT EXISTS would have been a no-op.
func migrateIMBotOnboardingTokens(db *sql.DB) {
	w := Wrap(db)
	ddl := `CREATE TABLE IF NOT EXISTS im_bot_onboarding_tokens (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash      TEXT NOT NULL UNIQUE,
		project_id      INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		platform        TEXT NOT NULL CHECK (platform IN ('lark','dingtalk','telegram','wework','wechat')),
		channel_name    TEXT NOT NULL DEFAULT '',
		connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
		expires_at      TIMESTAMP NOT NULL,
		used_at         TIMESTAMP,
		created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	if Driver == "postgres" {
		ddl = `CREATE TABLE IF NOT EXISTS im_bot_onboarding_tokens (
		id              BIGSERIAL PRIMARY KEY,
		token_hash      TEXT NOT NULL UNIQUE,
		project_id      BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		platform        TEXT NOT NULL CHECK (platform IN ('lark','dingtalk','telegram','wework','wechat')),
		channel_name    TEXT NOT NULL DEFAULT '',
		connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
		expires_at      TIMESTAMP NOT NULL,
		used_at         TIMESTAMP,
		created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	}
	if err := EnsureMigration(w, "im_bot_onboarding_tokens_v1", ddl); err != nil {
		slog.Error("migrateIMBotOnboardingTokens failed", "error", err)
	}
}

// migrateIMBotSharedBot implements the IM Bot shared-bot / multi-project routing
// data model (spec 2026-07-08-imbot-shared-bot-multi-project-routing-design.md):
//
//   - im_bot_channels becomes owner-level: owner_type/owner_id identify the bot's
//     owner (user|org), credential_fingerprint is a non-plaintext SHA-256 of the
//     app-identity fields used to forbid a second connection for the same app.
//
// All three columns are added via addColumnIfNotExists (driver-aware, retrofits
// existing DBs); the schema.sql / schema_postgres.sql CREATE blocks carry them
// for fresh installs. The indexes + partial UNIQUE go here (never in schema.sql
// for migration-added columns — see the DB red lines). A one-time marker-gated
// backfill copies each channel's home-project owner onto the channel. All
// backfill SQL is parameter-free and runs through Wrap(db) so it is dual-driver
// safe.
func migrateIMBotSharedBot(db *sql.DB) {
	fk := fkType()

	addColumnIfNotExists(db, "im_bot_channels", "owner_type",
		"TEXT NOT NULL DEFAULT 'user'")
	addColumnIfNotExists(db, "im_bot_channels", "owner_id", fk+" NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "im_bot_channels", "credential_fingerprint",
		"TEXT NOT NULL DEFAULT ''")

	w := Wrap(db)

	// Indexes + partial UNIQUE (dual-driver: both SQLite and PostgreSQL support
	// partial indexes). The partial WHERE keeps the UNIQUE from firing on the
	// many rows that still carry an empty fingerprint (default '').
	idxStmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_im_bot_channels_owner ON im_bot_channels(owner_type, owner_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_im_bot_channels_owner_fingerprint
			ON im_bot_channels(owner_type, owner_id, channel_type, credential_fingerprint)
			WHERE credential_fingerprint != ''`,
	}
	for _, s := range idxStmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("create im_bot shared-bot index failed",
				"first_line", strings.SplitN(s, "\n", 2)[0], "error", err)
		}
	}

	// One-time backfill: stamp each channel's owner from its home project.
	// Skipped entirely once im_bot_channels.project_id is gone (fresh installs
	// never had it; upgraded DBs have it dropped by a later migration) -- the
	// backfill query references project_id, so guard on its presence.
	if !migrationApplied(w, "im_bot_shared_bot_backfill_v1") {
		if hasProjectID, _ := columnExists(db, "im_bot_channels", "project_id"); !hasProjectID {
			markMigration(w, "im_bot_shared_bot_backfill_v1")
			return
		}
		ctx := context.Background()
		_, err1 := w.ExecContext(ctx,
			`UPDATE im_bot_channels
				SET owner_type = (SELECT p.owner_type FROM projects p WHERE p.id = im_bot_channels.project_id),
				    owner_id   = (SELECT p.owner_id   FROM projects p WHERE p.id = im_bot_channels.project_id)
				WHERE EXISTS (SELECT 1 FROM projects p WHERE p.id = im_bot_channels.project_id)`)
		if err1 != nil {
			slog.Warn("im_bot shared-bot backfill: channel owner failed", "err", err1)
		} else {
			markMigration(w, "im_bot_shared_bot_backfill_v1")
			slog.Info("im_bot shared-bot backfill: completed")
		}
	}
}

// migrateIMBotChannelsDropProjectID removes im_bot_channels.project_id (the old
// "home / default project"). A bot is owner-level and belongs to no project; all
// of the owner's projects are peers; routing lives on Bot chat bindings.
//
// Because sqlc generates `SELECT *` for this table, the column MUST be physically
// dropped on existing DBs or scans fail on the column-count mismatch. Marker-gated
// and dual-driver:
//   - SQLite: project_id is part of the old UNIQUE(project_id, channel_type, name)
//     and the table is FK-referenced by im_bot_inbox (and legacy tables before
//     cleanup), so a bare DROP
//     COLUMN is unreliable. Rebuild the table (preserving id so child FKs stay
//     valid) with the new UNIQUE(owner_type, owner_id, channel_type, name), wrapped
//     in a transaction with foreign_keys OFF, then recreate the indexes.
//   - PostgreSQL: DROP COLUMN + drop the old project index + create the new owner
//     UNIQUE index directly.
func migrateIMBotChannelsDropProjectID(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "im_bot_channels_drop_project_id_v1") {
		return
	}
	if Driver == "postgres" {
		migrateIMBotChannelsDropProjectIDPostgres(db, w)
		return
	}
	migrateIMBotChannelsDropProjectIDSQLite(db, w)
}

func migrateIMBotChannelsDropProjectIDPostgres(db *sql.DB, w *DB) {
	// Idempotent, parameter-free DDL; safe on fresh (already-dropped) DBs.
	stmts := []string{
		`ALTER TABLE im_bot_channels DROP COLUMN IF EXISTS project_id`,
		`DROP INDEX IF EXISTS idx_im_bot_channels_project`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_im_bot_channels_owner_type_name
			ON im_bot_channels(owner_type, owner_id, channel_type, name)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			slog.Warn("migrateIMBotChannelsDropProjectID (pg): step failed",
				"first_line", strings.SplitN(s, "\n", 2)[0], "error", err)
			return // leave marker unset; next start retries
		}
	}
	markMigration(w, "im_bot_channels_drop_project_id_v1")
}

func migrateIMBotChannelsDropProjectIDSQLite(db *sql.DB, w *DB) {
	// Already clean (fresh install created the table without project_id)?
	exists, err := columnExists(db, "im_bot_channels", "project_id")
	if err != nil {
		slog.Warn("migrateIMBotChannelsDropProjectID (sqlite): column check failed", "error", err)
		return
	}
	if !exists {
		markMigration(w, "im_bot_channels_drop_project_id_v1")
		return
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("migrateIMBotChannelsDropProjectID (sqlite): disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("migrateIMBotChannelsDropProjectID (sqlite): begin tx failed", "error", err)
		return
	}

	stmts := []string{
		`CREATE TABLE im_bot_channels_new (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id        INTEGER NOT NULL DEFAULT 0,
			credential_fingerprint TEXT NOT NULL DEFAULT '',
			channel_type    TEXT NOT NULL CHECK (channel_type IN ('lark','dingtalk','telegram','wework','wechat')),
			name            TEXT NOT NULL,
			connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
			credential_enc  TEXT NOT NULL DEFAULT '',
			webhook_secret  TEXT NOT NULL DEFAULT '',
			status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(owner_type, owner_id, channel_type, name)
		)`,
		// Preserve id so im_bot_inbox (and legacy table) FKs remain valid.
		// Explicit column lists (skip project_id).
		`INSERT INTO im_bot_channels_new
			(id, owner_type, owner_id, credential_fingerprint, channel_type, name,
			 connection_mode, credential_enc, webhook_secret, status, created_at, updated_at)
			SELECT id, owner_type, owner_id, credential_fingerprint, channel_type, name,
			       connection_mode, credential_enc, webhook_secret, status, created_at, updated_at
			FROM im_bot_channels`,
		`DROP TABLE im_bot_channels`,
		`ALTER TABLE im_bot_channels_new RENAME TO im_bot_channels`,
		`CREATE INDEX IF NOT EXISTS idx_im_bot_channels_owner ON im_bot_channels(owner_type, owner_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_im_bot_channels_owner_type_name
			ON im_bot_channels(owner_type, owner_id, channel_type, name)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_im_bot_channels_owner_fingerprint
			ON im_bot_channels(owner_type, owner_id, channel_type, credential_fingerprint)
			WHERE credential_fingerprint != ''`,
		`CREATE INDEX IF NOT EXISTS idx_im_bot_channels_status_mode ON im_bot_channels(status, connection_mode)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			slog.Warn("migrateIMBotChannelsDropProjectID (sqlite): step failed",
				"error", err, "first_line", strings.SplitN(stmt, "\n", 2)[0])
			return // leave marker unset; next start retries
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("migrateIMBotChannelsDropProjectID (sqlite): commit failed", "error", err)
		return
	}
	markMigration(w, "im_bot_channels_drop_project_id_v1")
	slog.Info("migrateIMBotChannelsDropProjectID: im_bot_channels rebuilt without project_id")
}

// migrateExternalProviderJiraSupport extends the CHECK (provider IN ...)
// constraint on external_provider_credentials and project_external_sources
// to include 'jira'. Idempotent.
//
// SQLite: rebuilds each table inside a single transaction (CREATE new →
// INSERT SELECT → DROP old → ALTER RENAME), preserving data and indexes.
// PostgreSQL: ALTER TABLE ... DROP CONSTRAINT ... ADD CONSTRAINT.
//
// The probe step tests-inserts a 'jira' row in a transaction and ROLLs
// back. If the insert succeeds the constraint already allows 'jira' and
// the migration short-circuits.
func migrateExternalProviderJiraSupport(db *sql.DB) {
	if Driver == "postgres" {
		migrateExternalProviderJiraSupportPostgres(db)
	} else {
		migrateExternalProviderJiraSupportSQLite(db)
	}
}

func migrateExternalProviderJiraSupportPostgres(db *sql.DB) {
	for _, tbl := range []string{"external_provider_credentials", "project_external_sources"} {
		// Find the existing check constraint name on the provider column.
		var constraintName string
		err := db.QueryRow(`
			SELECT cc.constraint_name
			FROM information_schema.check_constraints cc
			JOIN information_schema.constraint_column_usage ccu
			  ON cc.constraint_name = ccu.constraint_name
			WHERE ccu.table_name = $1 AND ccu.column_name = 'provider'
			LIMIT 1`, tbl).Scan(&constraintName)
		if err != nil {
			slog.Warn("jira-migration: find constraint failed", "table", tbl, "error", err)
			continue
		}
		var clause string
		_ = db.QueryRow(`
			SELECT check_clause FROM information_schema.check_constraints
			WHERE constraint_name = $1`, constraintName).Scan(&clause)
		if strings.Contains(clause, "'jira'") {
			continue // already migrated
		}
		if _, err := db.Exec(`ALTER TABLE ` + tbl + ` DROP CONSTRAINT ` + constraintName); err != nil {
			slog.Warn("jira-migration: drop old check failed", "table", tbl, "error", err)
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + tbl + ` ADD CONSTRAINT ` + constraintName +
			` CHECK (provider IN ('github','jira','tapd'))`); err != nil {
			slog.Warn("jira-migration: add new check failed", "table", tbl, "error", err)
		}
	}
}

func migrateExternalProviderJiraSupportSQLite(db *sql.DB) {
	rebuildIfNoJira := func(table, createNew, copyData string, indexes []string) {
		var ddl string
		if err := db.QueryRow(
			`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
			return // table absent
		}
		if strings.Contains(ddl, "'jira'") {
			return // already migrated
		}
		// Providers are now an open set: if the table no longer carries the
		// hardcoded provider enum CHECK at all, this (legacy) jira migration is
		// superseded by migrateExternalProviderDropProviderCheck and must NOT
		// rebuild the table -- its _new DDL is stale (missing alias /
		// credential_id) and would corrupt the current schema.
		if !strings.Contains(ddl, "CHECK (provider IN") {
			return
		}

		if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
			slog.Warn("jira-migration sqlite: disable FK failed", "table", table, "error", err)
			return
		}
		defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

		tx, err := db.Begin()
		if err != nil {
			slog.Warn("jira-migration sqlite: begin tx failed", "table", table, "error", err)
			return
		}
		stmts := []string{
			createNew,
			copyData,
			`DROP TABLE ` + table,
			`ALTER TABLE ` + table + `_new RENAME TO ` + table,
		}
		for _, s := range stmts {
			if _, err := tx.Exec(s); err != nil {
				_ = tx.Rollback()
				slog.Warn("jira-migration sqlite: step failed",
					"table", table, "error", err, "stmt_prefix", s[:min(60, len(s))])
				return
			}
		}
		for _, idx := range indexes {
			if _, err := tx.Exec(idx); err != nil {
				_ = tx.Rollback()
				slog.Warn("jira-migration sqlite: index failed", "table", table, "error", err)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			slog.Warn("jira-migration sqlite: commit failed", "table", table, "error", err)
			return
		}
	}

	rebuildIfNoJira(
		"external_provider_credentials",
		`CREATE TABLE external_provider_credentials_new (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type       TEXT NOT NULL CHECK (owner_type IN ('user','org')),
			owner_id         INTEGER NOT NULL,
			user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			provider         TEXT NOT NULL CHECK (provider IN ('github','jira','tapd')),
			config           TEXT NOT NULL DEFAULT '{}',
			last_verified_at TIMESTAMP DEFAULT NULL,
			created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(owner_type, owner_id, user_id, provider)
		)`,
		`INSERT INTO external_provider_credentials_new
			SELECT id, owner_type, owner_id, user_id, provider, config,
			       last_verified_at, created_at, updated_at
			FROM external_provider_credentials`,
		[]string{
			`CREATE INDEX IF NOT EXISTS idx_external_creds_owner
				ON external_provider_credentials(owner_type, owner_id, user_id)`,
		},
	)

	rebuildIfNoJira(
		"project_external_sources",
		`CREATE TABLE project_external_sources_new (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			provider    TEXT NOT NULL CHECK (provider IN ('github','jira','tapd')),
			source_key  TEXT NOT NULL,
			config      TEXT NOT NULL DEFAULT '{}',
			created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(project_id, provider, source_key)
		)`,
		`INSERT INTO project_external_sources_new
			SELECT id, project_id, provider, source_key, config, created_at
			FROM project_external_sources`,
		[]string{
			`CREATE INDEX IF NOT EXISTS idx_project_external_sources_project
				ON project_external_sources(project_id)`,
		},
	)
}

// migrateExternalProviderDropProviderCheck removes the hardcoded
// CHECK (provider IN ('github','jira','tapd')) constraint from every table
// that carries a `provider` column. Providers are now an open, user-creatable
// set validated at the app layer against the external_providers table, so the
// enum CHECK must not exist on existing databases either.
//
// SQLite: rebuilds each table inside a single transaction (CREATE new ->
// INSERT SELECT -> DROP old -> ALTER RENAME), mirroring the CURRENT schema.sql
// definition exactly (minus the provider CHECK), then recreates that table's
// indexes.
// PostgreSQL: looks up the provider check-constraint name and DROPs it (no
// replacement constraint added).
//
// Idempotent on both drivers: SQLite skips when the stored DDL no longer
// contains `CHECK (provider IN`; Postgres skips when the constraint lookup
// returns no rows.
func migrateExternalProviderDropProviderCheck(db *sql.DB) {
	if Driver == "postgres" {
		migrateExternalProviderDropProviderCheckPostgres(db)
	} else {
		migrateExternalProviderDropProviderCheckSQLite(db)
	}
}

func migrateExternalProviderDropProviderCheckPostgres(db *sql.DB) {
	for _, tbl := range []string{
		"external_provider_credentials",
		"project_external_sources",
		"external_user_identities",
		"external_write_prefs",
	} {
		// Find the provider check-constraint, if any. Skip when absent (the
		// constraint was never created, or a prior run already dropped it).
		var constraintName string
		err := db.QueryRow(`
			SELECT cc.constraint_name
			FROM information_schema.check_constraints cc
			JOIN information_schema.constraint_column_usage ccu
			  ON cc.constraint_name = ccu.constraint_name
			WHERE ccu.table_name = $1 AND ccu.column_name = 'provider'
			LIMIT 1`, tbl).Scan(&constraintName)
		if err == sql.ErrNoRows {
			continue // no provider check constraint -> nothing to drop
		}
		if err != nil {
			slog.Warn("drop-provider-check: find constraint failed", "table", tbl, "error", err)
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + tbl + ` DROP CONSTRAINT ` + constraintName); err != nil {
			slog.Warn("drop-provider-check: drop constraint failed", "table", tbl, "error", err)
		}
	}
}

func migrateExternalProviderDropProviderCheckSQLite(db *sql.DB) {
	rebuildWithoutProviderCheck := func(table, createNew, copyData string, indexes []string) {
		var ddl string
		if err := db.QueryRow(
			`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
			return // table absent
		}
		if !strings.Contains(ddl, "CHECK (provider IN") {
			return // already migrated (or never had the provider check)
		}

		if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
			slog.Warn("drop-provider-check sqlite: disable FK failed", "table", table, "error", err)
			return
		}
		defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

		tx, err := db.Begin()
		if err != nil {
			slog.Warn("drop-provider-check sqlite: begin tx failed", "table", table, "error", err)
			return
		}
		stmts := []string{
			createNew,
			copyData,
			`DROP TABLE ` + table,
			`ALTER TABLE ` + table + `_new RENAME TO ` + table,
		}
		for _, s := range stmts {
			if _, err := tx.Exec(s); err != nil {
				_ = tx.Rollback()
				slog.Warn("drop-provider-check sqlite: step failed",
					"table", table, "error", err, "stmt_prefix", s[:min(60, len(s))])
				return
			}
		}
		for _, idx := range indexes {
			if _, err := tx.Exec(idx); err != nil {
				_ = tx.Rollback()
				slog.Warn("drop-provider-check sqlite: index failed", "table", table, "error", err)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			slog.Warn("drop-provider-check sqlite: commit failed", "table", table, "error", err)
			return
		}
	}

	// Each _new definition mirrors the CURRENT schema.sql table EXACTLY
	// (columns, defaults, NOT NULL, FK ON DELETE, UNIQUE tuple), minus the
	// provider CHECK. INSERT...SELECT lists every column explicitly.

	rebuildWithoutProviderCheck(
		"external_provider_credentials",
		`CREATE TABLE external_provider_credentials_new (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type       TEXT NOT NULL CHECK (owner_type IN ('user','org')),
			owner_id         INTEGER NOT NULL,
			user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			provider         TEXT NOT NULL,
			alias            TEXT NOT NULL DEFAULT '',
			config           TEXT NOT NULL DEFAULT '{}',
			last_verified_at TIMESTAMP DEFAULT NULL,
			created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(owner_type, owner_id, user_id, provider, alias)
		)`,
		`INSERT INTO external_provider_credentials_new
			SELECT id, owner_type, owner_id, user_id, provider, alias, config,
			       last_verified_at, created_at, updated_at
			FROM external_provider_credentials`,
		[]string{
			`CREATE INDEX IF NOT EXISTS idx_external_creds_owner
				ON external_provider_credentials(owner_type, owner_id, user_id)`,
		},
	)

	rebuildWithoutProviderCheck(
		"project_external_sources",
		`CREATE TABLE project_external_sources_new (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id    INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			provider      TEXT NOT NULL,
			source_key    TEXT NOT NULL,
			credential_id INTEGER REFERENCES external_provider_credentials(id) ON DELETE RESTRICT,
			config        TEXT NOT NULL DEFAULT '{}',
			created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(project_id, provider, source_key)
		)`,
		`INSERT INTO project_external_sources_new
			SELECT id, project_id, provider, source_key, credential_id, config, created_at
			FROM project_external_sources`,
		[]string{
			`CREATE INDEX IF NOT EXISTS idx_project_external_sources_project
				ON project_external_sources(project_id)`,
		},
	)

}

// migrateAPIWritePrefsOwnerScope re-scopes external_api_write_prefs from
// per-user to per-OWNER ('user' personal space / 'org'). The MCP proxy reads
// the toggle as the WORKSPACE's owner (see resolveMCPIdentity consumers), so
// an org-row grant governs every member's agent running in that org's
// workspaces; legacy per-user rows migrate to ('user', user_id) grants.
//
// SQLite: rebuilds the table (owner_type column + new PK), copying legacy rows
// with owner_type='user'. PostgreSQL: ADD COLUMN + RENAME + PK swap.
// Idempotent on both drivers: skips when owner_type already exists.
func migrateAPIWritePrefsOwnerScope(db *sql.DB) {
	if Driver == "postgres" {
		migrateAPIWritePrefsOwnerScopePostgres(db)
		return
	}
	migrateAPIWritePrefsOwnerScopeSQLite(db)
}

func migrateAPIWritePrefsOwnerScopeSQLite(db *sql.DB) {
	var ddl string
	if err := db.QueryRow(
		`SELECT sql FROM sqlite_master WHERE type='table' AND name='external_api_write_prefs'`).Scan(&ddl); err != nil {
		return // table absent — fresh DBs get the new shape from schema.sql
	}
	if strings.Contains(ddl, "owner_type") {
		return // already migrated
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("api-write-prefs owner-scope sqlite: disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("api-write-prefs owner-scope sqlite: begin tx failed", "error", err)
		return
	}
	stmts := []string{
		`CREATE TABLE external_api_write_prefs_new (
			owner_type  TEXT NOT NULL DEFAULT 'user',
			owner_id    INTEGER NOT NULL,
			provider_id INTEGER NOT NULL REFERENCES external_providers(id) ON DELETE CASCADE,
			enabled     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (owner_type, owner_id, provider_id)
		)`,
		`INSERT INTO external_api_write_prefs_new (owner_type, owner_id, provider_id, enabled)
			SELECT 'user', user_id, provider_id, enabled FROM external_api_write_prefs`,
		`DROP TABLE external_api_write_prefs`,
		`ALTER TABLE external_api_write_prefs_new RENAME TO external_api_write_prefs`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			_ = tx.Rollback()
			slog.Warn("api-write-prefs owner-scope sqlite: step failed", "error", err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("api-write-prefs owner-scope sqlite: commit failed", "error", err)
	}
}

func migrateAPIWritePrefsOwnerScopePostgres(db *sql.DB) {
	var n int
	if err := db.QueryRow(`
		SELECT COUNT(*) FROM information_schema.columns
		WHERE table_name = 'external_api_write_prefs' AND column_name = 'owner_type'`).Scan(&n); err != nil {
		slog.Warn("api-write-prefs owner-scope pg: column probe failed", "error", err)
		return
	}
	if n > 0 {
		return // already migrated
	}
	tx, err := db.Begin()
	if err != nil {
		slog.Warn("api-write-prefs owner-scope pg: begin tx failed", "error", err)
		return
	}
	stmts := []string{
		`ALTER TABLE external_api_write_prefs ADD COLUMN owner_type TEXT NOT NULL DEFAULT 'user'`,
		`ALTER TABLE external_api_write_prefs RENAME COLUMN user_id TO owner_id`,
		`ALTER TABLE external_api_write_prefs DROP CONSTRAINT external_api_write_prefs_pkey`,
		`ALTER TABLE external_api_write_prefs ADD PRIMARY KEY (owner_type, owner_id, provider_id)`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			_ = tx.Rollback()
			slog.Warn("api-write-prefs owner-scope pg: step failed", "error", err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("api-write-prefs owner-scope pg: commit failed", "error", err)
	}
}

// migrateSavedQueriesSourceNullable drops the NOT NULL constraint on
// saved_queries.source_id so static / direct-result charts (which have no
// backing data source) can be pinned with source_id = NULL. Editing the
// CREATE TABLE in schema.sql only nullable-izes fresh DBs; existing DBs kept
// source_id NOT NULL and 500'd on a static pin. Idempotent + driver-aware:
// PG does a direct ALTER; SQLite needs the 12-step rebuild (can't drop NOT
// NULL in place). The `snapshot` column must already exist (added just above
// via addColumnIfNotExists) so the copy carries it.
func migrateSavedQueriesSourceNullable(db *sql.DB) error {
	if Driver == "postgres" {
		if _, err := db.Exec("ALTER TABLE saved_queries ALTER COLUMN source_id DROP NOT NULL"); err != nil {
			// Idempotent: ignore "already nullable" / missing-table errors.
			if !strings.Contains(err.Error(), "is not marked NOT NULL") &&
				!strings.Contains(err.Error(), "does not exist") {
				return fmt.Errorf("drop NOT NULL on saved_queries.source_id: %w", err)
			}
		}
		return nil
	}

	// SQLite: rebuild only if source_id is still NOT NULL.
	var notNull int
	err := db.QueryRow(
		`SELECT "notnull" FROM pragma_table_info('saved_queries') WHERE name='source_id'`,
	).Scan(&notNull)
	if err == sql.ErrNoRows {
		return nil // table/column not present yet (fresh DB already nullable via schema.sql)
	}
	if err != nil {
		return fmt.Errorf("sniff saved_queries.source_id NOT NULL: %w", err)
	}
	if notNull == 0 {
		return nil // already nullable
	}

	// Snapshot user-defined indexes to recreate after the rename.
	type idxRow struct{ name, sqlText string }
	rows, err := db.Query(
		`SELECT name, sql FROM sqlite_master WHERE type='index' AND tbl_name='saved_queries' AND sql IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("list saved_queries indexes: %w", err)
	}
	var indexes []idxRow
	for rows.Next() {
		var r idxRow
		if err := rows.Scan(&r.name, &r.sqlText); err != nil {
			rows.Close()
			return fmt.Errorf("scan saved_queries index: %w", err)
		}
		indexes = append(indexes, r)
	}
	rows.Close()

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("disable FK: %w", err)
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// Canonical CREATE TABLE matching schema.sql (source_id nullable + snapshot).
	// Kept in sync manually with schema.sql's saved_queries block. Column order
	// is irrelevant here because the copy uses an explicit column list.
	const canonicalCreate = `CREATE TABLE saved_queries_new (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		owner_type   TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
		owner_id     INTEGER NOT NULL DEFAULT 0,
		source_id    INTEGER REFERENCES data_sources(id) ON DELETE CASCADE,
		session_id INTEGER REFERENCES sessions(id) ON DELETE SET NULL,
		name         TEXT NOT NULL,
		operation    TEXT NOT NULL DEFAULT '{}',
		chart_spec   TEXT NOT NULL DEFAULT '{}',
		snapshot     TEXT NOT NULL DEFAULT '',
		created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	const copyData = `INSERT INTO saved_queries_new (
		id, owner_type, owner_id, source_id, session_id, name, operation, chart_spec, snapshot, created_at, updated_at
	) SELECT
		id, owner_type, owner_id, source_id, session_id, name, operation, chart_spec, snapshot, created_at, updated_at
	FROM saved_queries`

	for _, stmt := range []string{
		canonicalCreate,
		copyData,
		`DROP TABLE saved_queries`,
		`ALTER TABLE saved_queries_new RENAME TO saved_queries`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("rebuild saved_queries step (%.40s): %w", stmt, err)
		}
	}
	for _, idx := range indexes {
		if _, err := tx.Exec(idx.sqlText); err != nil {
			return fmt.Errorf("recreate saved_queries index %s: %w", idx.name, err)
		}
	}

	checkRows, err := tx.Query(`PRAGMA foreign_key_check(saved_queries)`)
	if err != nil {
		return fmt.Errorf("fk check saved_queries: %w", err)
	}
	var violations int
	for checkRows.Next() {
		violations++
	}
	checkRows.Close()
	if violations > 0 {
		return fmt.Errorf("saved_queries rebuild FK check found %d violations; aborting", violations)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit saved_queries rebuild: %w", err)
	}
	slog.Info("migrateSavedQueriesSourceNullable: rebuilt saved_queries with nullable source_id",
		"recreated_indexes", len(indexes))
	return nil
}

// dropLegacyUniqueConstraints removes the global column-level UNIQUE on
// projects.name and repositories.path that predate multi-tenant ownership.
// Per-owner composite indexes from addOwnerModel are the correct replacement.
// Idempotent: SQLite variant inspects the DDL before rebuilding; Postgres
// variant checks information_schema before dropping.
func dropLegacyUniqueConstraints(db *sql.DB) {
	if Driver == "postgres" {
		dropLegacyUniqueConstraintsPostgres(db)
	} else {
		dropProjectsNameUniqueSQLite(db)
		dropRepositoriesPathUniqueSQLite(db)
		dropEnvAccountsNameUniqueSQLite(db)
		dropEnvProvidersNameUniqueSQLite(db)
	}
}

func dropLegacyUniqueConstraintsPostgres(db *sql.DB) {
	// projects.name unique constraint
	var cnt int
	_ = db.QueryRow(`
		SELECT COUNT(*) FROM information_schema.table_constraints tc
		JOIN information_schema.constraint_column_usage ccu
		  ON tc.constraint_name = ccu.constraint_name
		WHERE tc.table_name = 'projects' AND ccu.column_name = 'name'
		  AND tc.constraint_type = 'UNIQUE'`).Scan(&cnt)
	if cnt > 0 {
		if _, err := db.Exec(`ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_name_key`); err != nil {
			slog.Warn("drop projects_name_key failed", "error", err)
		}
	}

	// repositories.path unique constraint
	_ = db.QueryRow(`
		SELECT COUNT(*) FROM information_schema.table_constraints tc
		JOIN information_schema.constraint_column_usage ccu
		  ON tc.constraint_name = ccu.constraint_name
		WHERE tc.table_name = 'repositories' AND ccu.column_name = 'path'
		  AND tc.constraint_type = 'UNIQUE'`).Scan(&cnt)
	if cnt > 0 {
		if _, err := db.Exec(`ALTER TABLE repositories DROP CONSTRAINT IF EXISTS repositories_path_key`); err != nil {
			slog.Warn("drop repositories_path_key failed", "error", err)
		}
	}

	// env_accounts.name / env_providers.name global unique (pre-owner-scope).
	// Dropped so each (owner_type, owner_id) can reuse a name; per-owner
	// uniqueness is enforced by idx_*_owner_name_unique (owner_schema.go).
	for _, tbl := range []string{"env_accounts", "env_providers"} {
		_ = db.QueryRow(`
			SELECT COUNT(*) FROM information_schema.table_constraints tc
			JOIN information_schema.constraint_column_usage ccu
			  ON tc.constraint_name = ccu.constraint_name
			WHERE tc.table_name = $1 AND ccu.column_name = 'name'
			  AND tc.constraint_type = 'UNIQUE'`, tbl).Scan(&cnt)
		if cnt > 0 {
			if _, err := db.Exec(`ALTER TABLE ` + tbl + ` DROP CONSTRAINT IF EXISTS ` + tbl + `_name_key`); err != nil {
				slog.Warn("drop global name unique failed", "table", tbl, "error", err)
			}
		}
	}
}

// stripSQLComments removes `-- line` and `/* block */` comments from SQL text.
// Used before substring-matching stored DDL, so a keyword appearing in a comment
// is not mistaken for the real constraint.
func stripSQLComments(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	for i := 0; i < len(sql); {
		if strings.HasPrefix(sql[i:], "--") {
			nl := strings.IndexByte(sql[i:], '\n')
			if nl < 0 {
				break
			}
			i += nl // keep the newline
			continue
		}
		if strings.HasPrefix(sql[i:], "/*") {
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		b.WriteByte(sql[i])
		i++
	}
	return b.String()
}

func dropProjectsNameUniqueSQLite(db *sql.DB) {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='projects'`).Scan(&ddl); err != nil {
		return
	}
	// Match on the DDL with comments stripped. sqlite_master.sql preserves comments
	// verbatim, so a bare strings.Contains(ddl, "UNIQUE") fires on the *word* in a
	// column comment and triggers the destructive rebuild below — which recreates
	// projects with only the original 8 columns and silently drops every column
	// added since (color, memory_sweep_cron, floor_command, ...).
	if !strings.Contains(stripSQLComments(ddl), "UNIQUE") {
		return // already clean
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("dropProjectsNameUniqueSQLite: disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("dropProjectsNameUniqueSQLite: begin tx failed", "error", err)
		return
	}

	stmts := []string{
		`CREATE TABLE projects_new (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL,
			description TEXT DEFAULT '',
			status      TEXT NOT NULL DEFAULT 'active',
			owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id    INTEGER NOT NULL DEFAULT 0,
			created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO projects_new SELECT id, name, description, status, owner_type, owner_id, created_at, updated_at FROM projects`,
		`DROP TABLE projects`,
		`ALTER TABLE projects_new RENAME TO projects`,
	}

	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			slog.Warn("dropProjectsNameUniqueSQLite: step failed", "error", err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		slog.Warn("dropProjectsNameUniqueSQLite: commit failed", "error", err)
		return
	}

	// Recreate per-owner indexes that were dropped with the old table.
	idxStmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_projects_owner ON projects(owner_type, owner_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_owner_name_unique ON projects(owner_type, owner_id, name)`,
	}
	for _, stmt := range idxStmts {
		if _, err := db.Exec(stmt); err != nil {
			slog.Warn("dropProjectsNameUniqueSQLite: recreate index failed", "error", err, "stmt", stmt)
		}
	}
}

func dropRepositoriesPathUniqueSQLite(db *sql.DB) {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='repositories'`).Scan(&ddl); err != nil {
		return
	}
	if !strings.Contains(ddl, "UNIQUE") {
		return // already clean
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("dropRepositoriesPathUniqueSQLite: disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("dropRepositoriesPathUniqueSQLite: begin tx failed", "error", err)
		return
	}

	stmts := []string{
		`CREATE TABLE repositories_new (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			name           TEXT NOT NULL,
			path           TEXT NOT NULL,
			git_remote     TEXT DEFAULT '',
			default_branch TEXT DEFAULT 'main',
			owner_type     TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id       INTEGER NOT NULL DEFAULT 0,
			created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO repositories_new SELECT id, name, path, git_remote, default_branch, owner_type, owner_id, created_at, updated_at FROM repositories`,
		`DROP TABLE repositories`,
		`ALTER TABLE repositories_new RENAME TO repositories`,
	}

	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			slog.Warn("dropRepositoriesPathUniqueSQLite: step failed", "error", err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		slog.Warn("dropRepositoriesPathUniqueSQLite: commit failed", "error", err)
		return
	}

	// Recreate per-owner indexes that were dropped with the old table.
	idxStmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_repositories_owner ON repositories(owner_type, owner_id)`,
		// Partial unique index: only enforce uniqueness when git_remote is non-empty.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_repositories_owner_remote_unique ON repositories(owner_type, owner_id, path) WHERE git_remote != ''`,
	}
	for _, stmt := range idxStmts {
		if _, err := db.Exec(stmt); err != nil {
			slog.Warn("dropRepositoriesPathUniqueSQLite: recreate index failed", "error", err, "stmt", stmt)
		}
	}
}

// dropEnvAccountsNameUniqueSQLite rebuilds env_accounts without the legacy
// global column-level UNIQUE on name, so each (owner_type, owner_id) can reuse
// a name. Per-owner uniqueness is enforced by idx_env_accounts_owner_name_unique.
func dropEnvAccountsNameUniqueSQLite(db *sql.DB) {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='env_accounts'`).Scan(&ddl); err != nil {
		return
	}
	if !strings.Contains(ddl, "UNIQUE") {
		return // already clean
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("dropEnvAccountsNameUniqueSQLite: disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("dropEnvAccountsNameUniqueSQLite: begin tx failed", "error", err)
		return
	}

	stmts := []string{
		`CREATE TABLE env_accounts_new (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL,
			platform    TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			api_key     TEXT NOT NULL DEFAULT '',
			owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id    INTEGER NOT NULL DEFAULT 0,
			slug        TEXT NOT NULL DEFAULT '',
			created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO env_accounts_new SELECT id, name, platform, description, api_key, owner_type, owner_id, slug, created_at, updated_at FROM env_accounts`,
		`DROP TABLE env_accounts`,
		`ALTER TABLE env_accounts_new RENAME TO env_accounts`,
	}

	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			slog.Warn("dropEnvAccountsNameUniqueSQLite: step failed", "error", err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		slog.Warn("dropEnvAccountsNameUniqueSQLite: commit failed", "error", err)
		return
	}

	idxStmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_env_accounts_owner_slug ON env_accounts(owner_type, owner_id, slug)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_env_accounts_owner_name_unique ON env_accounts(owner_type, owner_id, name)`,
	}
	for _, stmt := range idxStmts {
		if _, err := db.Exec(stmt); err != nil {
			slog.Warn("dropEnvAccountsNameUniqueSQLite: recreate index failed", "error", err, "stmt", stmt)
		}
	}
}

// dropEnvProvidersNameUniqueSQLite rebuilds env_providers without the legacy
// global column-level UNIQUE on name. The dead migration-added "protocol"
// column (migrate.go addColumnIfNotExists) is dropped here and re-added on the
// next boot; sqlc never reads it, so no data loss.
func dropEnvProvidersNameUniqueSQLite(db *sql.DB) {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='env_providers'`).Scan(&ddl); err != nil {
		return
	}
	if !strings.Contains(ddl, "UNIQUE") {
		return // already clean
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("dropEnvProvidersNameUniqueSQLite: disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("dropEnvProvidersNameUniqueSQLite: begin tx failed", "error", err)
		return
	}

	stmts := []string{
		`CREATE TABLE env_providers_new (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			name           TEXT NOT NULL,
			platform       TEXT NOT NULL DEFAULT '',
			description    TEXT NOT NULL DEFAULT '',
			base_urls      TEXT NOT NULL DEFAULT '{}',
			api_key        TEXT NOT NULL DEFAULT '',
			model          TEXT NOT NULL DEFAULT '',
			haiku_model    TEXT NOT NULL DEFAULT '',
			sonnet_model   TEXT NOT NULL DEFAULT '',
			opus_model     TEXT NOT NULL DEFAULT '',
			subagent_model TEXT NOT NULL DEFAULT '',
			extra_env      TEXT NOT NULL DEFAULT '{}',
			owner_type     TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id       INTEGER NOT NULL DEFAULT 0,
			slug           TEXT NOT NULL DEFAULT '',
			created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO env_providers_new (id, name, platform, description, base_urls, api_key, model, haiku_model, sonnet_model, opus_model, subagent_model, extra_env, owner_type, owner_id, slug, created_at, updated_at) SELECT id, name, platform, description, base_urls, api_key, model, haiku_model, sonnet_model, opus_model, subagent_model, extra_env, owner_type, owner_id, slug, created_at, updated_at FROM env_providers`,
		`DROP TABLE env_providers`,
		`ALTER TABLE env_providers_new RENAME TO env_providers`,
	}

	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			slog.Warn("dropEnvProvidersNameUniqueSQLite: step failed", "error", err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		slog.Warn("dropEnvProvidersNameUniqueSQLite: commit failed", "error", err)
		return
	}

	idxStmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_env_providers_owner_slug ON env_providers(owner_type, owner_id, slug)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_env_providers_owner_name_unique ON env_providers(owner_type, owner_id, name)`,
	}
	for _, stmt := range idxStmts {
		if _, err := db.Exec(stmt); err != nil {
			slog.Warn("dropEnvProvidersNameUniqueSQLite: recreate index failed", "error", err, "stmt", stmt)
		}
	}
}

// addMcpServersToWorkspaces adds the workspaces.mcp_servers column on
// existing databases. Driver-aware: SQLite stores the JSON array as TEXT,
// PostgreSQL as JSONB with a JSONB default cast. Idempotent via columnExists.
func addMcpServersToWorkspaces(ctx context.Context, db *sql.DB) {
	_ = ctx // ctx reserved for future use; columnExists / db.Exec don't take ctx today
	exists, err := columnExists(db, "workspaces", "mcp_servers")
	if err != nil {
		slog.Warn("check workspaces.mcp_servers existence failed", "error", err)
		return
	}
	if exists {
		return
	}
	var stmt string
	if Driver == "postgres" {
		stmt = `ALTER TABLE workspaces ADD COLUMN mcp_servers JSONB NOT NULL DEFAULT '[]'::jsonb`
	} else {
		stmt = `ALTER TABLE workspaces ADD COLUMN mcp_servers TEXT NOT NULL DEFAULT '[]'`
	}
	if _, err := db.Exec(stmt); err != nil {
		slog.Warn("add workspaces.mcp_servers failed", "error", err)
	}
}

func addColumnIfNotExists(db *sql.DB, table, column, colDef string) {
	exists, err := columnExists(db, table, column)
	if err != nil {
		slog.Warn("check column existence failed", "table", table, "column", column, "error", err)
		return
	}
	if exists {
		return
	}

	// Note: table/column/colDef are trusted internal literals, not user input.
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + colDef)
	if err != nil {
		slog.Warn("add column failed", "table", table, "column", column, "error", err)
	}
}

// dropColumnIfExists removes a column iff it exists. Idempotent and
// driver-aware: both SQLite 3.35+ and PostgreSQL accept
// `ALTER TABLE ... DROP COLUMN`, so we don't need driver branching for the
// DDL itself, but we do branch via columnExists (which already handles
// pragma_table_info vs information_schema). Errors only log — a failed
// DROP COLUMN must not crash-loop the server; the column stays around and
// the next code path that ignored it keeps working.
//
// CAVEAT: SQLite ALTER TABLE DROP COLUMN is a no-op when the column is
// part of any active CHECK / FOREIGN KEY / UNIQUE constraint or any
// non-PK index. The writeback columns we drop here have no such
// dependencies (the only writeback-related index is already dropped above),
// so the bare DROP COLUMN suffices. If you add a DROP for a constrained
// column, fall back to the SQLite recreate-table dance.
func dropColumnIfExists(db *sql.DB, table, column string) error {
	exists, err := columnExists(db, table, column)
	if err != nil {
		return fmt.Errorf("check column existence: %w", err)
	}
	if !exists {
		return nil
	}
	// Note: table/column are trusted internal literals, not user input.
	if _, err := db.Exec("ALTER TABLE " + table + " DROP COLUMN " + column); err != nil {
		return fmt.Errorf("drop %s.%s: %w", table, column, err)
	}
	return nil
}

// migrateLearningsToMemory copies existing project_learnings rows into the
// owner-scoped memories table (#256), deriving owner from the parent project,
// preserving timestamps, and creating a v1 version snapshot for each. category
// maps 1:1 to mem_type (pattern/gotcha/decision/error_fix are valid mem_type
// values) and source carries over (manual/mcp/extract). project_learnings is
// left intact during the transition — the .learnings.generated.md injection
// unions both stores until the legacy learning_* write paths are repointed and
// the table is retired.
//
// Idempotent two ways: a schema_migrations marker for the fast path, and a
// NOT EXISTS guard on the copy so an unmarked re-run still cannot duplicate.
// Uses INSERT...SELECT (no `?` params) so it is dual-driver safe via the wrapper.
func migrateLearningsToMemory(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "learnings_to_memory_v1") {
		return
	}
	ctx := context.Background()

	// Fresh DBs (post #256 table-drop) never create project_learnings, so there
	// is nothing to copy — mark done and return rather than erroring on a
	// missing table.
	if !projectLearningsTableExists(db) {
		markMigration(w, "learnings_to_memory_v1")
		return
	}

	if _, err := w.ExecContext(ctx, `
		INSERT INTO memories (owner_type, owner_id, project_id, session_id, mem_type, title, content, source, source_path, version, created_at, updated_at)
		SELECT p.owner_type, p.owner_id, pl.project_id, pl.workspace_id, pl.category, pl.title, pl.content, pl.source, '', 1, pl.created_at, pl.updated_at
		FROM project_learnings pl
		JOIN projects p ON p.id = pl.project_id
		WHERE NOT EXISTS (
			SELECT 1 FROM memories m
			WHERE m.project_id = pl.project_id AND m.mem_type = pl.category AND m.title = pl.title AND m.deleted_at IS NULL
		)`); err != nil {
		slog.Warn("migrateLearningsToMemory: copy failed", "error", err)
		return
	}

	// Backfill a v1 snapshot for any memory lacking one (covers the rows just
	// migrated; harmless for memories that already got a v1 from Create).
	if _, err := w.ExecContext(ctx, `
		INSERT INTO memory_versions (memory_id, version, mem_type, title, content, source, source_path, created_at)
		SELECT m.id, 1, m.mem_type, m.title, m.content, m.source, m.source_path, m.created_at
		FROM memories m
		WHERE NOT EXISTS (SELECT 1 FROM memory_versions v WHERE v.memory_id = m.id AND v.version = 1)`); err != nil {
		slog.Warn("migrateLearningsToMemory: version backfill failed", "error", err)
		return
	}

	markMigration(w, "learnings_to_memory_v1")
	slog.Info("migrateLearningsToMemory: project_learnings copied into memories")
}

// projectLearningsTableExists reports whether the legacy project_learnings table
// is still present (driver-aware). Used so the migration/drop steps are no-ops
// on databases that never had it.
func projectLearningsTableExists(db *sql.DB) bool {
	var n int
	if Driver == "postgres" {
		_ = db.QueryRow(
			`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = ANY(current_schemas(false)) AND table_name='project_learnings'`).Scan(&n)
	} else {
		_ = db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='project_learnings'`).Scan(&n)
	}
	return n > 0
}

// dropProjectLearningsTable physically removes the legacy project_learnings
// table (#256 final cleanup). Runs AFTER migrateLearningsToMemory, so all data
// has been copied into memories first. Idempotent via marker + DROP IF EXISTS;
// a no-op on databases that never had the table.
func dropProjectLearningsTable(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "drop_project_learnings_v1") {
		return
	}
	if _, err := w.ExecContext(context.Background(), `DROP TABLE IF EXISTS project_learnings`); err != nil {
		slog.Warn("dropProjectLearningsTable: drop failed", "error", err)
		return
	}
	markMigration(w, "drop_project_learnings_v1")
	slog.Info("dropProjectLearningsTable: legacy project_learnings table dropped")
}

func migrationApplied(w *DB, key string) bool {
	ctx := context.Background()
	if _, err := w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		key TEXT PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		slog.Error("ensure schema_migrations failed", "error", err)
		return false
	}
	var dummy string
	err := w.QueryRowContext(ctx, `SELECT key FROM schema_migrations WHERE key = ?`, key).Scan(&dummy)
	return err == nil
}

func markMigration(w *DB, key string) {
	if _, err := w.ExecContext(context.Background(),
		`INSERT OR IGNORE INTO schema_migrations (key) VALUES (?)`, key); err != nil {
		slog.Warn("mark schema_migration failed", "key", key, "error", err)
	}
}

// HasEnvSeedRun reports whether the one-time env defaults seeding has completed.
// Once true, SeedDefaults is never called again — user-deleted items stay deleted.
func HasEnvSeedRun(db *sql.DB) bool {
	return migrationApplied(Wrap(db), "env_seed_v1_done")
}

// MarkEnvSeedDone records that the one-time env defaults seeding has completed.
func MarkEnvSeedDone(db *sql.DB) {
	markMigration(Wrap(db), "env_seed_v1_done")
}

// widenTokenColumnsPostgres widens token/duration columns from int4 to BIGINT
// on Postgres. Fresh installs already create them as BIGINT (schema_postgres.sql);
// this only matters for a DB that created the tables from an earlier int4 build.
// No-op on SQLite (INTEGER is dynamically 64-bit). Idempotent: ALTER ... TYPE
// BIGINT on an already-BIGINT column is a cheap no-op. Each ALTER is guarded by
// the table existing (columnExists), so fresh installs without the tables yet
// (shouldn't happen — schema runs first) simply skip.
func widenTokenColumnsPostgres(db *sql.DB) {
	if Driver != "postgres" {
		return
	}
	cols := map[string][]string{
		"session_stats":        {"total_duration_ms", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens"},
		"session_token_hourly": {"input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens"},
	}
	for table, names := range cols {
		for _, col := range names {
			exists, err := columnExists(db, table, col)
			if err != nil || !exists {
				continue
			}
			// table/col are trusted internal literals, not user input.
			if _, err := db.Exec("ALTER TABLE " + table + " ALTER COLUMN " + col + " TYPE BIGINT"); err != nil {
				slog.Warn("widen token column to BIGINT failed", "table", table, "column", col, "error", err)
			}
		}
	}
}

// ============================================================
// Scene-based MCP/plugin management migrations (M1, 2026-05-18)
// ============================================================

// addScenesTables is a no-op placeholder. The 5 scene-family tables (scenes,
// workspace_scene_layers, workspace_scene_projection, scene_asset_imports,
// project_default_scenes) are created by schema.sql / schema_postgres.sql via
// CREATE TABLE IF NOT EXISTS, which both fresh installs and existing DBs run
// at boot. Reserved here for future ALTER TABLE / index-on-migration-added-
// column operations specific to the scene domain.
func addScenesTables(db *sql.DB) {
	// dismissed_plugins: per-workspace list of plugin sources the user has
	// explicitly chosen to ignore, so the projection banner stops surfacing
	// their pending/failed rows. Added 2026-06-14; idempotent on fresh DBs
	// (already in schema.sql) via columnExists.
	addColumnIfNotExists(db, "session_scene_projection", "dismissed_plugins", "TEXT NOT NULL DEFAULT '[]'")
}

// addAssetSlugColumns adds the `slug TEXT NOT NULL DEFAULT ”` column to
// env_presets / quick_actions on existing databases.
// On fresh installs the column is already in schema.sql; this is idempotent
// via columnExists.
func addAssetSlugColumns(db *sql.DB) {
	for _, tbl := range []string{"env_presets", "quick_actions"} {
		addColumnIfNotExists(db, tbl, "slug", "TEXT NOT NULL DEFAULT ''")
	}

	// Partial unique indexes — must live in Migrate (not schema.sql) for legacy
	// DBs whose columns were just ALTER'd above. Idempotent via IF NOT EXISTS.
	idxStmts := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_env_presets_owner_slug
			ON env_presets(owner_type, owner_id, slug) WHERE slug != ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_quick_actions_owner_slug
			ON quick_actions(owner_type, owner_id, slug) WHERE slug != ''`,
	}
	for _, stmt := range idxStmts {
		if _, err := db.Exec(stmt); err != nil {
			slog.Warn("create asset slug index failed", "stmt_prefix", stmt[:min(60, len(stmt))], "error", err)
		}
	}
}

// slugifyRe matches non-alphanumeric runs for the simple slugify routine used
// by backfillAssetSlugs. Slugify rule: lowercase, replace non-alnum runs with
// a single '-', trim leading/trailing '-'. Empty input → empty slug.
var slugifyRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugifyName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	s = slugifyRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	return s
}

// backfillAssetSlugs populates `slug` on env_presets / quick_actions /
// project_templates rows whose slug is still empty, deriving the value from
// the existing name / label / name column. Idempotent via
// `schema_migrations.key = 'asset_slugs_backfilled_v1'`.
//
// Conflict handling: if two rows in the same owner scope would slugify to the
// same value, the second's slug stays empty (UNIQUE … WHERE slug != ” allows
// any number of empty slugs). The user can rename + retry; scene imports look
// up by slug so the conflicting row simply remains "not yet importable".
func backfillAssetSlugs(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "asset_slugs_backfilled_v1") {
		return
	}
	ctx := context.Background()

	type spec struct {
		table     string
		sourceCol string
		scopeCols string // e.g. "owner_type, owner_id" or "project_id"
	}
	for _, s := range []spec{
		{"env_presets", "name", "owner_type, owner_id"},
		{"quick_actions", "label", "owner_type, owner_id"},
	} {
		// Fetch all rows with empty slug.
		q := fmt.Sprintf(`SELECT id, %s FROM %s WHERE slug = ''`, s.sourceCol, s.table)
		rows, err := w.QueryContext(ctx, q)
		if err != nil {
			slog.Warn("backfillAssetSlugs: query failed", "table", s.table, "error", err)
			continue
		}
		type row struct {
			id  int64
			src string
		}
		var todo []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.src); err != nil {
				slog.Warn("backfillAssetSlugs: scan failed", "table", s.table, "error", err)
				continue
			}
			todo = append(todo, r)
		}
		rows.Close()

		// Try each candidate slug. On unique-index conflict, leave slug empty.
		updateQ := fmt.Sprintf(`UPDATE %s SET slug = ? WHERE id = ? AND slug = ''`, s.table)
		for _, r := range todo {
			candidate := slugifyName(r.src)
			if candidate == "" {
				continue
			}
			if _, err := w.ExecContext(ctx, updateQ, candidate, r.id); err != nil {
				// Unique conflict (or other) — skip; row stays unslugged.
				slog.Debug("backfillAssetSlugs: update skipped (likely conflict)",
					"table", s.table, "id", r.id, "candidate", candidate, "error", err)
			}
		}
	}
	markMigration(w, "asset_slugs_backfilled_v1")
}

// migrateLegacyToBaseLayer promotes each pre-existing workspace's local
// configuration into an implicit base layer row in workspace_scene_layers
// (is_base=1, position=0, scene_id=NULL). Only the mcp_servers JSON column
// is extracted; per architecture review (2026-05-18) workspaces hold no
// direct env_preset or template references, so those fields are empty.
//
// Idempotent via `schema_migrations.key = 'scenes_base_promoted'`. Failures
// per workspace are logged but do not abort the loop — re-running the
// migration after the marker is set is a no-op, so the marker is only set
// once we've attempted every workspace successfully. On crash mid-loop the
// next boot retries from scratch; INSERT OR IGNORE on the per-workspace base
// partial unique index makes the retry idempotent.
func migrateLegacyToBaseLayer(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "scenes_base_promoted") {
		return
	}
	ctx := context.Background()

	rows, err := w.QueryContext(ctx,
		`SELECT id, mcp_servers FROM sessions WHERE status <> 'archived'`)
	if err != nil {
		slog.Warn("migrateLegacyToBaseLayer: query workspaces failed", "error", err)
		return
	}
	type wsRow struct {
		id         int64
		mcpServers sql.NullString
	}
	var list []wsRow
	for rows.Next() {
		var r wsRow
		if err := rows.Scan(&r.id, &r.mcpServers); err != nil {
			rows.Close()
			slog.Warn("migrateLegacyToBaseLayer: scan failed", "error", err)
			return
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		slog.Warn("migrateLegacyToBaseLayer: rows.Err", "error", err)
		return
	}

	for _, r := range list {
		baseDef := buildBaseDefinitionFromLegacy(r.mcpServers.String)
		defBytes, err := json.Marshal(baseDef)
		if err != nil {
			slog.Warn("migrateLegacyToBaseLayer: marshal base def failed",
				"workspace_id", r.id, "error", err)
			continue
		}
		// INSERT OR IGNORE → ON CONFLICT DO NOTHING on PG via wrapper. The
		// partial unique index idx_ws_scene_layers_base ensures one base layer
		// per workspace; conflicts here are normal under crash-restart retry.
		if _, err := w.ExecContext(ctx,
			`INSERT OR IGNORE INTO session_scene_layers
				(session_id, scene_id, position, is_base, base_definition)
			 VALUES (?, NULL, 0, 1, ?)`,
			r.id, string(defBytes),
		); err != nil {
			slog.Warn("migrateLegacyToBaseLayer: insert base layer failed",
				"workspace_id", r.id, "error", err)
			// keep going — best-effort; marker set only at end so partial runs retry
			continue
		}
	}
	markMigration(w, "scenes_base_promoted")
}

// buildBaseDefinitionFromLegacy converts a workspace's mcp_servers JSON
// (an array of MCP server names) into a base-layer definition shaped like a
// scene Definition with empty plugins/assets/prompts/required_credentials.
//
// Only the mcp[] field is populated. Per architecture review (2026-05-18)
// workspaces table has no direct env_preset or template foreign keys to
// extract, so the legacy extraction is mcp-only.
func buildBaseDefinitionFromLegacy(mcpJSON string) map[string]any {
	var names []string
	if mcpJSON != "" && mcpJSON != "null" {
		if err := json.Unmarshal([]byte(mcpJSON), &names); err != nil {
			// Tolerate corrupt JSON: fall back to empty list rather than fail
			// the entire migration.
			names = nil
		}
	}
	mcp := make([]map[string]string, 0, len(names))
	for _, n := range names {
		if n == "" {
			continue
		}
		mcp = append(mcp, map[string]string{"name": n})
	}
	return map[string]any{
		"mcp":                  mcp,
		"plugins":              []any{},
		"assets":               map[string]any{},
		"prompts":              []any{},
		"required_credentials": []any{},
	}
}

func addAuditIndexes(db *sql.DB) {
	for _, idx := range []string{
		`CREATE INDEX IF NOT EXISTS idx_audit_user ON external_api_audit(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_provider ON external_api_audit(provider_id)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_created ON external_api_audit(created_at)`,
		// The two audit feeds are read newest-first, filtered by owner + time.
		`CREATE INDEX IF NOT EXISTS idx_data_source_audit_created ON data_source_audit(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_data_source_audit_user ON data_source_audit(user_id)`,
	} {
		if _, err := db.Exec(idx); err != nil {
			slog.Warn("audit index creation failed", "index", idx, "error", err)
		}
	}
}

// MigrateExternalProviders creates the external_providers, external_api_audit,
// and external_api_write_prefs tables if they don't exist (added for the
// AI-adaptive external API proxy redesign).
//
// On fresh installs these tables already exist via schema.sql /
// schema_postgres.sql. This migration handles existing databases that were
// created before the proxy redesign.
//
// Uses idempotent markers in schema_migrations (external_providers_v1,
// external_api_audit_v1, external_api_write_prefs_v1) so each table
// creation runs at most once.
func MigrateExternalProviders(db *sql.DB) error {
	w := Wrap(db)
	ctx := context.Background()

	idCol, intCol, tsCol := "INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER", "DATETIME"
	if Driver == "postgres" {
		idCol, intCol, tsCol = "BIGSERIAL PRIMARY KEY", "BIGINT", "TIMESTAMPTZ"
	}

	// external_providers
	if !migrationApplied(w, "external_providers_v1") {
		if _, err := w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS external_providers (
			id `+idCol+`,
			name TEXT NOT NULL UNIQUE,
			label TEXT NOT NULL DEFAULT '',
			api_base_url TEXT NOT NULL,
			auth_type TEXT NOT NULL DEFAULT 'bearer',
			auth_header TEXT NOT NULL DEFAULT 'Authorization',
			auth_prefix TEXT NOT NULL DEFAULT 'Bearer',
			profile TEXT NOT NULL DEFAULT '',
			openapi_url TEXT NOT NULL DEFAULT '',
			whitelist TEXT NOT NULL DEFAULT '',
			enabled `+intCol+` NOT NULL DEFAULT 1,
			created_by TEXT NOT NULL DEFAULT 'user',
			created_at `+tsCol+` NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at `+tsCol+` NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`); err != nil {
			return fmt.Errorf("create external_providers: %w", err)
		}
		markMigration(w, "external_providers_v1")
	}

	// external_api_audit
	if !migrationApplied(w, "external_api_audit_v1") {
		if _, err := w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS external_api_audit (
			id `+idCol+`,
			user_id `+intCol+` NOT NULL,
			provider_id `+intCol+` NOT NULL,
			method TEXT NOT NULL,
			path TEXT NOT NULL,
			status_code `+intCol+` NOT NULL DEFAULT 0,
			created_at `+tsCol+` NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`); err != nil {
			return fmt.Errorf("create external_api_audit: %w", err)
		}
		markMigration(w, "external_api_audit_v1")
	}

	// external_api_write_prefs
	if !migrationApplied(w, "external_api_write_prefs_v1") {
		if _, err := w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS external_api_write_prefs (
			user_id `+intCol+` NOT NULL,
			provider_id `+intCol+` NOT NULL REFERENCES external_providers(id) ON DELETE CASCADE,
			enabled `+intCol+` NOT NULL DEFAULT 0,
			PRIMARY KEY (user_id, provider_id)
		)`); err != nil {
			return fmt.Errorf("create external_api_write_prefs: %w", err)
		}
		markMigration(w, "external_api_write_prefs_v1")
	}

	// Body fingerprint on the proxy audit (Epic #726 / #728): hash + byte size +
	// top-level field names of the outbound write body, never the values. Lives
	// here rather than only in schema.sql so pre-existing DBs pick up the
	// columns; the index for created_at lives in addAuditIndexes below, because
	// schema.sql cannot index a migration-added column.
	addColumnIfNotExists(db, "external_api_audit", "body_sha256", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "external_api_audit", "body_bytes", intCol+" NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "external_api_audit", "body_fields", "TEXT NOT NULL DEFAULT '[]'")

	// Credential attribution on the proxy audit (#743). Rows written before
	// this column existed keep credential_id = 0 and are reported as
	// "unattributed" by the team-edition audit view rather than being guessed
	// at. No index: the org feed joins this column to
	// external_provider_credentials by primary key, not by scan.
	addColumnIfNotExists(db, "external_api_audit", "credential_id", intCol+" NOT NULL DEFAULT 0")

	// Add audit indexes regardless — fresh installs need them, and
	// existing DBs that ran the migration before indexes were added
	// will pick them up here.
	addAuditIndexes(db)

	return nil
}

// MigrateIntegrationHealth adds the continuous-health columns (Epic #726 /
// #744) to external_providers and data_sources on pre-existing databases.
// Fresh databases get them from schema.sql; this only backfills upgrades.
// Idempotent via addColumnIfNotExists. The integration_probe_runs table and
// its index are NOT created here -- schema.sql's CREATE TABLE/INDEX IF NOT
// EXISTS handles both fresh and existing databases on every startup.
func MigrateIntegrationHealth(db *sql.DB) {
	intCol, tsCol := "INTEGER", "DATETIME"
	if Driver == "postgres" {
		intCol, tsCol = "BIGINT", "TIMESTAMPTZ"
	}

	// external_providers: health + contract-drift state.
	addColumnIfNotExists(db, "external_providers", "health_status", "TEXT NOT NULL DEFAULT 'unknown'")
	addColumnIfNotExists(db, "external_providers", "consecutive_failures", intCol+" NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "external_providers", "last_probe_at", tsCol+" DEFAULT NULL")
	addColumnIfNotExists(db, "external_providers", "last_probe_error", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "external_providers", "auto_disabled_at", tsCol+" DEFAULT NULL")
	addColumnIfNotExists(db, "external_providers", "probe_interval_seconds", intCol+" NOT NULL DEFAULT 86400")
	addColumnIfNotExists(db, "external_providers", "upstream_spec_digest", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "external_providers", "contract_drift", intCol+" NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "external_providers", "last_drift_at", tsCol+" DEFAULT NULL")

	// data_sources: health state. enabled defaults to 1 so pre-existing
	// sources keep working exactly as before the upgrade.
	addColumnIfNotExists(db, "data_sources", "enabled", intCol+" NOT NULL DEFAULT 1")
	addColumnIfNotExists(db, "data_sources", "health_status", "TEXT NOT NULL DEFAULT 'unknown'")
	addColumnIfNotExists(db, "data_sources", "consecutive_failures", intCol+" NOT NULL DEFAULT 0")
	addColumnIfNotExists(db, "data_sources", "last_probe_at", tsCol+" DEFAULT NULL")
	addColumnIfNotExists(db, "data_sources", "last_probe_error", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "data_sources", "auto_disabled_at", tsCol+" DEFAULT NULL")
	addColumnIfNotExists(db, "data_sources", "probe_interval_seconds", intCol+" NOT NULL DEFAULT 86400")
}

// MigrateIntegrationCapabilities creates the integration_capabilities table
// (Epic #726 / #738) on pre-existing databases. Fresh databases get it from
// schema.sql / schema_postgres.sql; this only backfills upgrades. Idempotent via
// a schema_migrations marker, matching MigrateExternalProviders.
func MigrateIntegrationCapabilities(db *sql.DB) error {
	w := Wrap(db)
	ctx := context.Background()

	idCol, intCol, tsCol := "INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER", "DATETIME"
	if Driver == "postgres" {
		idCol, intCol, tsCol = "BIGSERIAL PRIMARY KEY", "BIGINT", "TIMESTAMPTZ"
	}

	if migrationApplied(w, "integration_capabilities_v1") {
		return nil
	}
	if _, err := w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS integration_capabilities (
		id `+idCol+`,
		subject_kind TEXT NOT NULL CHECK (subject_kind IN ('provider','data_source')),
		subject_id `+intCol+` NOT NULL,
		source_digest TEXT NOT NULL DEFAULT '',
		doc TEXT NOT NULL DEFAULT '',
		created_at `+tsCol+` NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at `+tsCol+` NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE (subject_kind, subject_id)
	)`); err != nil {
		return fmt.Errorf("create integration_capabilities: %w", err)
	}
	markMigration(w, "integration_capabilities_v1")
	return nil
}

// migrateHarnessSpecsTypedColumns adds typed config columns to harness_specs
// and derives kind + typed field values from existing (category, name, config)
// triples on existing rows. The legacy `config` TEXT column is preserved.
// Idempotent via schema_migrations key.
func migrateHarnessSpecsTypedColumns(db *sql.DB) {
	addColumnIfNotExists(db, "harness_specs", "kind", "TEXT NOT NULL DEFAULT 'regex_match'")
	addColumnIfNotExists(db, "harness_specs", "target", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "harness_specs", "pattern", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "harness_specs", "pattern_flags", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "harness_specs", "command", "TEXT NOT NULL DEFAULT ''")
	if Driver == "postgres" {
		addColumnIfNotExists(db, "harness_specs", "timeout_sec", "BIGINT NOT NULL DEFAULT 120")
		addColumnIfNotExists(db, "harness_specs", "expected_exit_code", "BIGINT NOT NULL DEFAULT 0")
		addColumnIfNotExists(db, "harness_specs", "threshold_value", "DOUBLE PRECISION NOT NULL DEFAULT 0")
	} else {
		addColumnIfNotExists(db, "harness_specs", "timeout_sec", "INTEGER NOT NULL DEFAULT 120")
		addColumnIfNotExists(db, "harness_specs", "expected_exit_code", "INTEGER NOT NULL DEFAULT 0")
		addColumnIfNotExists(db, "harness_specs", "threshold_value", "REAL NOT NULL DEFAULT 0")
	}
	addColumnIfNotExists(db, "harness_specs", "extract_regex", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "harness_specs", "threshold_op", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "harness_specs", "file_paths", "TEXT NOT NULL DEFAULT '[]'")
	addColumnIfNotExists(db, "harness_specs", "trigger_on", "TEXT NOT NULL DEFAULT 'phase_exit'")

	// ai_judge kind: judge_prompt + judge_model columns
	addColumnIfNotExists(db, "harness_specs", "judge_prompt", "TEXT NOT NULL DEFAULT ''")
	addColumnIfNotExists(db, "harness_specs", "judge_model", "TEXT NOT NULL DEFAULT 'claude-haiku-4-5-20251001'")

	// cost_usd column on harness_checks (tracks per-check AI cost for ai_judge results)
	if Driver == "postgres" {
		addColumnIfNotExists(db, "harness_checks", "cost_usd", "DOUBLE PRECISION NOT NULL DEFAULT 0")
	} else {
		addColumnIfNotExists(db, "harness_checks", "cost_usd", "REAL NOT NULL DEFAULT 0")
	}

	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_harness_specs_kind ON harness_specs(kind)`); err != nil {
		slog.Warn("create idx_harness_specs_kind failed", "error", err)
	}

	w := Wrap(db)
	if migrationApplied(w, "harness_specs_typed_columns_backfill_v1") {
		return
	}

	type defaultRow struct {
		category, name, kind     string
		target, pattern, command string
		extractRegex             string
		thresholdValue           float64
		thresholdOp              string
	}
	defaults := []defaultRow{
		{
			category: "commit", name: "conventional-commits", kind: "regex_match",
			target:  "commit_message",
			pattern: `^(feat|fix|refactor|docs|test|chore|perf|ci)(\(.+\))?: .+`,
		},
		{
			category: "commit", name: "branch-name", kind: "regex_match",
			target:  "branch_name",
			pattern: `^(feat|fix|refactor|chore|docs|test|perf|ci|ws-\d+)/[a-z0-9][a-z0-9\-]*$`,
		},
		{
			category: "quality", name: "test-coverage", kind: "command_output_match",
			command:        "go test -cover ./...",
			extractRegex:   `coverage:\s+(\d+\.?\d*)%`,
			thresholdValue: 80,
			thresholdOp:    ">=",
		},
		{category: "quality", name: "linter", kind: "command_exit_code"},
		{
			category: "workflow", name: "output-pattern", kind: "regex_match",
			target: "agent_output",
		},
		{category: "workflow", name: "file-exists", kind: "file_exists"},
		{category: "workflow", name: "command-exit-code", kind: "command_exit_code"},
		{category: "workflow", name: "command-output", kind: "command_output_match"},
	}

	ctx := context.Background()
	for _, d := range defaults {
		// Restrict backfill to seeded global system rows (owner sentinel 'user'/0,
		// scope='global'). User-customised specs are never touched, even if they
		// happen to share (category, name) with a default. The kind='regex_match'
		// AND pattern='' gate additionally guards against re-running on a row
		// whose typed columns have already been hand-populated.
		if _, err := w.ExecContext(ctx, `
			UPDATE harness_specs
			SET kind = ?, target = ?, pattern = ?, command = ?,
			    extract_regex = ?, threshold_value = ?, threshold_op = ?
			WHERE category = ? AND name = ?
			  AND scope = 'global' AND owner_type = 'user' AND owner_id = 0
			  AND kind = 'regex_match' AND pattern = ''`,
			d.kind, d.target, d.pattern, d.command,
			d.extractRegex, d.thresholdValue, d.thresholdOp,
			d.category, d.name,
		); err != nil {
			slog.Warn("backfill harness_spec kind failed",
				"category", d.category, "name", d.name, "error", err)
		}
	}

	markMigration(w, "harness_specs_typed_columns_backfill_v1")
}

func migrateHarnessSpecsGlobalOnly(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "harness_specs_global_only_v1") {
		return
	}

	ctx := context.Background()
	if _, err := w.ExecContext(ctx, `
		DELETE FROM harness_checks
		WHERE spec_id IN (SELECT id FROM harness_specs WHERE scope <> 'global')
	`); err != nil {
		slog.Warn("delete project-scope harness checks failed", "error", err)
		return
	}
	if _, err := w.ExecContext(ctx, `DELETE FROM harness_specs WHERE scope <> 'global'`); err != nil {
		slog.Warn("delete project-scope harness specs failed", "error", err)
		return
	}

	if Driver == "postgres" {
		migrateHarnessSpecsGlobalOnlyPostgres(db)
	} else {
		migrateHarnessSpecsGlobalOnlySQLite(db)
	}

	markMigration(w, "harness_specs_global_only_v1")
}

func migrateHarnessSpecsGlobalUnique(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, "harness_specs_global_unique_v1") {
		return
	}

	ctx := context.Background()
	duplicateIDs := `
		WITH ranked AS (
			SELECT id,
			       ROW_NUMBER() OVER (
			           PARTITION BY category, name
			           ORDER BY CASE WHEN owner_type = 'user' AND owner_id = 0 THEN 0 ELSE 1 END, id
			       ) AS rn
			FROM harness_specs
			WHERE scope = 'global'
		)
		SELECT id FROM ranked WHERE rn > 1
	`
	for _, stmt := range []string{
		`DELETE FROM column_gate_specs WHERE spec_id IN (` + duplicateIDs + `)`,
		`DELETE FROM harness_checks WHERE spec_id IN (` + duplicateIDs + `)`,
		`DELETE FROM harness_specs WHERE id IN (` + duplicateIDs + `)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_harness_specs_global_name_unique
			ON harness_specs(category, name)
			WHERE scope = 'global'`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_harness_specs_owner_global_unique
			ON harness_specs(owner_type, owner_id, category, name)
			WHERE scope = 'global'`,
	} {
		if _, err := w.ExecContext(ctx, stmt); err != nil {
			slog.Warn("deduplicate global harness specs failed", "stmt", stmt, "error", err)
			return
		}
	}

	markMigration(w, "harness_specs_global_unique_v1")
}

func migrateHarnessSpecsGlobalOnlyPostgres(db *sql.DB) {
	if _, err := db.Exec(`ALTER TABLE harness_specs DROP CONSTRAINT IF EXISTS harness_specs_scope_check`); err != nil {
		slog.Warn("drop harness_specs old scope check failed", "error", err)
		return
	}
	if _, err := db.Exec(`ALTER TABLE harness_specs DROP CONSTRAINT IF EXISTS harness_specs_scope_global_check`); err != nil {
		slog.Warn("drop harness_specs global scope check failed", "error", err)
		return
	}
	if _, err := db.Exec(`ALTER TABLE harness_specs ADD CONSTRAINT harness_specs_scope_global_check CHECK (scope = 'global')`); err != nil {
		slog.Warn("add harness_specs global scope check failed", "error", err)
		return
	}
}

func migrateHarnessSpecsGlobalOnlySQLite(db *sql.DB) {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='harness_specs'`).Scan(&ddl); err != nil {
		slog.Warn("read harness_specs sqlite ddl failed", "error", err)
		return
	}
	if strings.Contains(ddl, "CHECK (scope = 'global')") {
		return
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("disable sqlite foreign keys for harness_specs rebuild failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("begin harness_specs rebuild failed", "error", err)
		return
	}
	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.Exec(`CREATE TABLE harness_specs_new (
		id                  INTEGER PRIMARY KEY AUTOINCREMENT,
		scope               TEXT NOT NULL DEFAULT 'global' CHECK (scope = 'global'),
		project_id          INTEGER REFERENCES projects(id) ON DELETE CASCADE,
		category            TEXT NOT NULL CHECK (category IN ('commit', 'quality', 'workflow', 'agent')),
		name                TEXT NOT NULL,
		enabled             INTEGER NOT NULL DEFAULT 1,
		severity            TEXT NOT NULL DEFAULT 'warning' CHECK (severity IN ('error', 'warning', 'info')),
		config              TEXT NOT NULL DEFAULT '{}',
		kind                TEXT    NOT NULL DEFAULT 'regex_match',
		target              TEXT    NOT NULL DEFAULT '',
		pattern             TEXT    NOT NULL DEFAULT '',
		pattern_flags       TEXT    NOT NULL DEFAULT '',
		command             TEXT    NOT NULL DEFAULT '',
		timeout_sec         INTEGER NOT NULL DEFAULT 120,
		expected_exit_code  INTEGER NOT NULL DEFAULT 0,
		extract_regex       TEXT    NOT NULL DEFAULT '',
		threshold_value     REAL    NOT NULL DEFAULT 0,
		threshold_op        TEXT    NOT NULL DEFAULT '',
		file_paths          TEXT    NOT NULL DEFAULT '[]',
		trigger_on          TEXT    NOT NULL DEFAULT 'phase_exit',
		judge_prompt        TEXT    NOT NULL DEFAULT '',
		judge_model         TEXT    NOT NULL DEFAULT 'claude-haiku-4-5-20251001',
		owner_type          TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
		owner_id            INTEGER NOT NULL DEFAULT 0,
		created_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(scope, project_id, category, name)
	)`); err != nil {
		slog.Warn("create harness_specs_new failed", "error", err)
		return
	}

	if _, err := tx.Exec(`INSERT INTO harness_specs_new (
		id, scope, project_id, category, name, enabled, severity, config,
		kind, target, pattern, pattern_flags, command, timeout_sec,
		expected_exit_code, extract_regex, threshold_value, threshold_op,
		file_paths, trigger_on, judge_prompt, judge_model,
		owner_type, owner_id, created_at, updated_at
	)
	SELECT
		id, scope, project_id, category, name, enabled, severity, config,
		kind, target, pattern, pattern_flags, command, timeout_sec,
		expected_exit_code, extract_regex, threshold_value, threshold_op,
		file_paths, trigger_on, judge_prompt, judge_model,
		owner_type, owner_id, created_at, updated_at
	FROM harness_specs
	WHERE scope = 'global'`); err != nil {
		slog.Warn("copy harness_specs global rows failed", "error", err)
		return
	}

	for _, stmt := range []string{
		`DROP TABLE harness_specs`,
		`ALTER TABLE harness_specs_new RENAME TO harness_specs`,
		`CREATE INDEX IF NOT EXISTS idx_harness_specs_scope ON harness_specs(scope, project_id)`,
		`CREATE INDEX IF NOT EXISTS idx_harness_specs_category ON harness_specs(category)`,
		`CREATE INDEX IF NOT EXISTS idx_harness_specs_kind ON harness_specs(kind)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_harness_specs_owner_scope_unique
			ON harness_specs(owner_type, owner_id, project_id, category, name)`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			slog.Warn("rebuild harness_specs statement failed", "stmt", stmt, "error", err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		slog.Warn("commit harness_specs rebuild failed", "error", err)
	}
}

// expandDataSourcesKindCheckSQLite rebuilds data_sources with the expanded kind
// CHECK list. Idempotent: skips if the current DDL already mentions 'http'
// (the marker of the latest expansion; a DB that only has an older list — e.g.
// the 'mssql'- or 'trino'-era list — is rebuilt again to pick up the new kind).
func expandDataSourcesKindCheckSQLite(db *sql.DB) {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='data_sources'`).Scan(&ddl); err != nil {
		return // table not yet created; schema.sql installs the expanded CHECK on first run
	}
	if strings.Contains(ddl, "'http'") {
		return // already migrated
	}

	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		slog.Warn("expandDataSourcesKindCheckSQLite: disable FK failed", "error", err)
		return
	}
	defer db.Exec(`PRAGMA foreign_keys = ON`) //nolint:errcheck

	tx, err := db.Begin()
	if err != nil {
		slog.Warn("expandDataSourcesKindCheckSQLite: begin tx failed", "error", err)
		return
	}

	stmts := []string{
		`CREATE TABLE data_sources_new (
			id                  INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type          TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id            INTEGER NOT NULL DEFAULT 0,
			user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			name                TEXT NOT NULL,
			kind                TEXT NOT NULL CHECK (kind IN (
				'mysql','postgres','clickhouse','mssql',
				'mariadb','tidb','oceanbase','starrocks','doris',
				'cockroachdb','greenplum','redshift','opengauss','polardbpg','yugabyte',
				'redis','mongo','trino','elasticsearch','http'
			)),
			config              TEXT NOT NULL DEFAULT '{}',
			scope_config        TEXT NOT NULL DEFAULT '{}',
			default_access_mode TEXT NOT NULL DEFAULT 'read' CHECK (default_access_mode IN ('read','readwrite')),
			require_confirm     TEXT NOT NULL DEFAULT 'writes_only' CHECK (require_confirm IN ('always','writes_only','never')),
			last_verified_at    TIMESTAMP DEFAULT NULL,
			created_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(owner_type, owner_id, name)
		)`,
		`INSERT INTO data_sources_new
			SELECT id, owner_type, owner_id, user_id, name, kind, config, scope_config,
			       default_access_mode, require_confirm, last_verified_at, created_at, updated_at
			FROM data_sources`,
		`DROP TABLE data_sources`,
		`ALTER TABLE data_sources_new RENAME TO data_sources`,
		`CREATE INDEX IF NOT EXISTS idx_data_sources_owner ON data_sources(owner_type, owner_id)`,
	}

	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			preview := stmt
			if len(preview) > 40 {
				preview = preview[:40]
			}
			slog.Warn("expandDataSourcesKindCheckSQLite: step failed", "error", err, "stmt", preview)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		slog.Warn("expandDataSourcesKindCheckSQLite: commit failed", "error", err)
	}
}

// expandDataSourcesKindCheckPostgres drops and re-adds the data_sources kind CHECK
// constraint. Idempotent: skips if the constraint already contains 'http'
// (the marker of the latest expansion; an older constraint — 'mssql'- or
// 'trino'-era — is re-expanded to pick up the new kind).
func expandDataSourcesKindCheckPostgres(db *sql.DB) {
	// Check table exists — scoped to the schemas on the search_path so a
	// data_sources in another schema (multi-schema deploys, test isolation)
	// can neither satisfy nor confuse this probe.
	var tableExists int
	if err := db.QueryRow(`SELECT 1 FROM information_schema.tables WHERE table_name = 'data_sources' AND table_schema = ANY (current_schemas(false))`).Scan(&tableExists); err != nil {
		return // table not yet created
	}

	// Find the kind constraint by matching 'clickhouse' — unique to the kind CHECK.
	var constraintName, clause string
	err := db.QueryRow(`
		SELECT cc.constraint_name, cc.check_clause
		FROM information_schema.check_constraints cc
		JOIN information_schema.constraint_column_usage ccu
		  ON cc.constraint_name = ccu.constraint_name
		 AND cc.constraint_schema = ccu.constraint_schema
		WHERE ccu.table_name = 'data_sources'
		  AND ccu.table_schema = ANY (current_schemas(false))
		  AND cc.check_clause LIKE '%clickhouse%'
		LIMIT 1`).Scan(&constraintName, &clause)
	if err != nil {
		slog.Warn("expandDataSourcesKindCheckPostgres: find constraint failed", "error", err)
		return
	}
	if strings.Contains(clause, "http") {
		return // already migrated
	}

	// Wrap DROP + ADD in a single transaction so a crash between the two
	// statements does not leave data_sources permanently without a kind CHECK.
	tx, err := db.Begin()
	if err != nil {
		slog.Warn("expandDataSourcesKindCheckPostgres: begin tx failed", "error", err)
		return
	}
	stmts := []string{
		fmt.Sprintf(`ALTER TABLE data_sources DROP CONSTRAINT IF EXISTS %q`, constraintName),
		`ALTER TABLE data_sources ADD CONSTRAINT data_sources_kind_check CHECK (kind IN (
			'mysql','postgres','clickhouse','mssql',
			'mariadb','tidb','oceanbase','starrocks','doris',
			'cockroachdb','greenplum','redshift','opengauss','polardbpg','yugabyte',
			'redis','mongo','trino','elasticsearch','http'
		))`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			preview := stmt
			if len(preview) > 40 {
				preview = preview[:40]
			}
			slog.Warn("expandDataSourcesKindCheckPostgres: step failed", "error", err, "stmt", preview)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("expandDataSourcesKindCheckPostgres: commit failed", "error", err)
	}
}
