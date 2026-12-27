package store_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestMigrateIMBotLegacyChats_SQLite verifies the legacy im_bot_chats →
// Bot binding/request migration:
//   - single-Bot Owner chats auto-map to bindings (task/observe, legacy project
//     as default_project_id, active/pending preserved);
//   - multi-Bot Owner chats become pending bot_chat_requests;
//   - migrated legacy chat rows (and their threads/messages) are cleaned up,
//     while unmigrated disabled rows remain; re-running is idempotent.
func TestMigrateIMBotLegacyChats(t *testing.T) {
	pgtest.ForEachDriver(t, func(t *testing.T, drv string) {
		db := openSchemaOnly(t, drv)
		w := store.Wrap(db)
		ctx := context.Background()
		store.Migrate(db) // establish baseline markers/indexes

		mustExec(t, w, ctx, `INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 42)`)
		mustExec(t, w, ctx, `INSERT INTO projects (id, name, owner_type, owner_id) VALUES (2, 'p2', 'user', 43)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_channels (id, owner_type, owner_id, channel_type, name) VALUES (1, 'user', 42, 'lark', 'single-ch')`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_channels (id, owner_type, owner_id, channel_type, name) VALUES (2, 'user', 43, 'lark', 'multi-ch')`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 42, 'only-bot')`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (10, 'user', 43, 'bot-a')`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (11, 'user', 43, 'bot-b')`)

		mustExec(t, w, ctx, `INSERT INTO im_bot_chats (id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, status, paired_by)
		VALUES (1, 1, 1, 'oc_a', 'Group A', 'command', 'active', 7)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_threads (id, chat_id, thread_ext_id, issue_id, workspace_id)
		VALUES (1, 1, 'th_a', 1, 1)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_chat_messages (id, chat_id, actor_ext_id, actor_name, text, addressed)
		VALUES (1, 1, 'u1', 'Alice', 'old chatter', 0)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_chats (id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, status)
		VALUES (2, 1, 1, 'oc_b', 'Observe B', 'observe', 'active')`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_chats (id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, status)
		VALUES (3, 1, 1, 'oc_c', 'Pending C', 'command', 'pending')`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_chats (id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, status)
		VALUES (4, 2, 2, 'oc_d', 'Multi D', 'command', 'active')`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_chats (id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, status)
		VALUES (5, 1, 1, 'oc_disabled', 'Disabled', 'command', 'disabled')`)

		store.Migrate(db)
		store.Migrate(db) // idempotent

		// Single-Bot active command chat -> task/mention active binding.
		var purpose, trigger, status, chatName, chatType, replyPolicy string
		var enabled int64
		var defaultProject, pairedBy sql.NullInt64
		var pairedAt sql.NullTime
		mustScan(t, w, ctx, `SELECT purpose, trigger_mode, status, enabled, default_project_id,
		external_chat_name, external_chat_type, reply_policy, paired_by, paired_at
		FROM bot_chat_bindings WHERE bot_id = 1 AND channel_id = 1 AND external_chat_id = 'oc_a'`,
			nil, &purpose, &trigger, &status, &enabled, &defaultProject, &chatName, &chatType, &replyPolicy, &pairedBy, &pairedAt)
		if purpose != "task" || trigger != "mention" || status != "active" || enabled != 1 {
			t.Fatalf("oc_a mapped wrong: purpose=%s trigger=%s status=%s enabled=%d", purpose, trigger, status, enabled)
		}
		if !defaultProject.Valid || defaultProject.Int64 != 1 {
			t.Fatalf("oc_a default_project_id = %v, want 1", defaultProject)
		}
		if chatName != "Group A" || chatType != "group" || replyPolicy != "final_only" {
			t.Fatalf("oc_a metadata wrong: name=%q type=%q reply=%q", chatName, chatType, replyPolicy)
		}
		if !pairedBy.Valid || pairedBy.Int64 != 7 || !pairedAt.Valid {
			t.Fatalf("oc_a pairing wrong: pairedBy=%v pairedAt=%v", pairedBy, pairedAt)
		}

		// Observe agent_mode -> observe/observe.
		mustScan(t, w, ctx, `SELECT purpose, trigger_mode FROM bot_chat_bindings
		WHERE bot_id = 1 AND external_chat_id = 'oc_b'`, nil, &purpose, &trigger)
		if purpose != "observe" || trigger != "observe" {
			t.Fatalf("oc_b = %s/%s, want observe/observe", purpose, trigger)
		}

		// Pending chat -> pending binding (enabled=0).
		mustScan(t, w, ctx, `SELECT status, enabled FROM bot_chat_bindings
		WHERE bot_id = 1 AND external_chat_id = 'oc_c'`, nil, &status, &enabled)
		if status != "pending" || enabled != 0 {
			t.Fatalf("oc_c = %s/%d, want pending/0", status, enabled)
		}

		// Disabled legacy chat is not migrated.
		var n int
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bot_chat_bindings WHERE external_chat_id = 'oc_disabled'`, nil, &n)
		if n != 0 {
			t.Fatalf("disabled legacy chat mapped to %d bindings, want 0", n)
		}

		// Multi-Bot Owner chat becomes a pending request, not a binding.
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bot_chat_bindings WHERE external_chat_id = 'oc_d'`, nil, &n)
		if n != 0 {
			t.Fatalf("multi-bot chat mapped to %d bindings, want 0", n)
		}
		var ownerType, reqStatus, reqName string
		var ownerID int64
		mustScan(t, w, ctx, `SELECT owner_type, owner_id, status, chat_name FROM bot_chat_requests
		WHERE channel_id = 2 AND external_chat_id = 'oc_d'`, nil, &ownerType, &ownerID, &reqStatus, &reqName)
		if ownerType != "user" || ownerID != 43 || reqStatus != "pending" || reqName != "Multi D" {
			t.Fatalf("multi-bot request wrong: owner=%s:%d status=%s name=%s", ownerType, ownerID, reqStatus, reqName)
		}

		// Idempotent: re-running the migration function creates no duplicates.
		if err := store.MigrateIMBotLegacyChats(db); err != nil {
			t.Fatalf("MigrateIMBotLegacyChats rerun: %v", err)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bot_chat_bindings`, nil, &n)
		if n != 4 {
			t.Fatalf("bindings after rerun = %d, want 4 (3 chats + 1 thread)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bot_chat_requests`, nil, &n)
		if n != 1 {
			t.Fatalf("requests after rerun = %d, want 1", n)
		}

		// Migrated active/pending chats and their child rows are cleaned up;
		// the unmigrated disabled chat row is retained.
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_chats`, nil, &n)
		if n != 1 {
			t.Fatalf("im_bot_chats rows = %d, want 1 (only disabled retained)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_chats WHERE id = 5 AND chat_ext_id = 'oc_disabled'`, nil, &n)
		if n != 1 {
			t.Fatalf("disabled legacy chat must be retained, got %d", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_threads`, nil, &n)
		if n != 0 {
			t.Fatalf("im_bot_threads rows = %d, want 0 (migrated chat children cleaned)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_chat_messages`, nil, &n)
		if n != 0 {
			t.Fatalf("im_bot_chat_messages rows = %d, want 0 (migrated chat children cleaned)", n)
		}
	})
}

// TestMigrateIMBotBotFirst_OldSchemaUpgrade reproduces an upgraded DB that
// carries the pre-task-#22 bot_chat_bindings and im_bot_onboarding_tokens
// shapes and verifies the migration widens/extends them.
func TestMigrateIMBotBotFirst_OldSchemaUpgrade(t *testing.T) {
	pgtest.ForEachDriver(t, func(t *testing.T, drv string) {
		db := openSchemaOnly(t, drv)
		w := store.Wrap(db)
		ctx := context.Background()

		intPK := "INTEGER PRIMARY KEY AUTOINCREMENT"
		intType := "INTEGER"
		if drv == pgtest.DriverPostgres {
			intPK = "BIGSERIAL PRIMARY KEY"
			intType = "BIGINT"
		}

		mustExec(t, w, ctx, `DROP TABLE IF EXISTS bot_observe_messages`)
		mustExec(t, w, ctx, `DROP TABLE IF EXISTS bot_observe_configs`)
		mustExec(t, w, ctx, `DROP TABLE IF EXISTS bot_chat_requests`)
		mustExec(t, w, ctx, `DROP TABLE bot_chat_bindings`)
		mustExec(t, w, ctx, `CREATE TABLE bot_chat_bindings (
		id                 `+intPK+`,
		bot_id             `+intType+` NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
		channel_id         `+intType+` NOT NULL REFERENCES im_bot_channels(id) ON DELETE CASCADE,
		external_chat_id   TEXT NOT NULL DEFAULT '',
		external_thread_id TEXT NOT NULL DEFAULT '',
		purpose            TEXT NOT NULL DEFAULT 'main' CHECK (purpose IN ('main','task','notify')),
		default_project_id `+intType+` DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
		allowlist          TEXT NOT NULL DEFAULT '[]',
		enabled            `+intType+` NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
		created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(bot_id, channel_id, external_chat_id, external_thread_id, purpose)
	)`)
		mustExec(t, w, ctx, `DROP TABLE im_bot_onboarding_tokens`)
		mustExec(t, w, ctx, `CREATE TABLE im_bot_onboarding_tokens (
		id              `+intPK+`,
		token_hash      TEXT NOT NULL UNIQUE,
		project_id      `+intType+` NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		platform        TEXT NOT NULL CHECK (platform IN ('lark','dingtalk','telegram','wework','wechat')),
		channel_name    TEXT NOT NULL DEFAULT '',
		connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
		issued_by_user_id `+intType+` REFERENCES users(id) ON DELETE CASCADE,
		expires_at      TIMESTAMP NOT NULL,
		used_at         TIMESTAMP,
		created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)

		mustExec(t, w, ctx, `INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 42)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_channels (id, owner_type, owner_id, channel_type, name) VALUES (1, 'user', 42, 'lark', 'ch')`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 42, 'bot')`)
		mustExec(t, w, ctx, `INSERT INTO bot_chat_bindings (id, bot_id, channel_id, external_chat_id, purpose, enabled)
		VALUES (1, 1, 1, 'oc_old', 'task', 0)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_onboarding_tokens (id, token_hash, project_id, platform, channel_name, expires_at)
		VALUES (1, 'hash-old', 1, 'lark', 'legacy-bot', '2030-01-01 00:00:00')`)

		// Startup order: schema files first (creates new tables / indexes), then Migrate.
		if err := store.ApplySchema(db); err != nil {
			t.Fatalf("ApplySchema: %v", err)
		}
		store.Migrate(db)
		store.Migrate(db) // idempotent

		// Old binding gained the new columns and status synced from enabled=0.
		var status, trigger, reply, chatType string
		mustScan(t, w, ctx, `SELECT status, trigger_mode, reply_policy, external_chat_type
		FROM bot_chat_bindings WHERE id = 1`, nil, &status, &trigger, &reply, &chatType)
		if status != "disabled" || trigger != "mention" || reply != "final_only" || chatType != "group" {
			t.Fatalf("legacy binding defaults wrong: %s/%s/%s/%s", status, trigger, reply, chatType)
		}
		// purpose CHECK now admits 'observe'.
		mustExec(t, w, ctx, `INSERT INTO bot_chat_bindings (id, bot_id, channel_id, external_chat_id, purpose, status)
		VALUES (2, 1, 1, 'oc_obs', 'observe', 'active')`)

		// Legacy onboarding token survived and was backfilled with its project owner.
		var projectID sql.NullInt64
		var scope, ownerType string
		var ownerID int64
		mustScan(t, w, ctx, `SELECT project_id, scope, owner_type, owner_id FROM im_bot_onboarding_tokens WHERE id = 1`,
			nil, &projectID, &scope, &ownerType, &ownerID)
		if !projectID.Valid || projectID.Int64 != 1 {
			t.Fatalf("legacy token project_id = %v, want 1", projectID)
		}
		if scope != "project" || ownerType != "user" || ownerID != 42 {
			t.Fatalf("legacy token backfill = %s/%s/%d, want project/user/42", scope, ownerType, ownerID)
		}
		// project_id is now nullable for owner/bot-scoped tokens.
		mustExec(t, w, ctx, `INSERT INTO im_bot_onboarding_tokens (id, token_hash, project_id, platform, scope, owner_type, owner_id, bot_id, expires_at)
		VALUES (2, 'hash-owner', NULL, 'lark', 'owner', 'user', 42, NULL, '2030-01-01 00:00:00')`)
	})
}
