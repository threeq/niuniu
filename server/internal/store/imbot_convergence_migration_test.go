package store_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestMigrateIMBotLegacyConvergence covers the full legacy → Bot-first IM data
// migration (task #28): legacy chats, threads, Agent-employee observe config +
// observation log, legacy intake flags, allowlist copy, and onboarding token
// scope normalization. It is idempotent across re-runs and keeps legacy rows.
func TestMigrateIMBotLegacyConvergence(t *testing.T) {
	pgtest.ForEachDriver(t, func(t *testing.T, drv string) {
		db := openSchemaOnly(t, drv)
		w := store.Wrap(db)
		ctx := context.Background()
		store.Migrate(db)

		mustExec(t, w, ctx, `INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 42)`)
		mustExec(t, w, ctx, `INSERT INTO projects (id, name, owner_type, owner_id) VALUES (2, 'p2', 'user', 43)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_channels (id, owner_type, owner_id, channel_type, name) VALUES (1, 'user', 42, 'lark', 'single-ch')`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_channels (id, owner_type, owner_id, channel_type, name) VALUES (2, 'user', 43, 'lark', 'multi-ch')`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 42, 'only-bot')`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (10, 'user', 43, 'bot-a')`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name) VALUES (11, 'user', 43, 'bot-b')`)

		// Legacy employee observe + intake auto chat with allowlist and history.
		mustExec(t, w, ctx, `INSERT INTO im_bot_chats
		(id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, intake_mode, status, paired_by, allowlist)
		VALUES (1, 1, 1, 'oc_emp', 'Agent Employee Group', 'observe', 'auto', 'active', 7, '["u2"]')`)
		// Legacy intake observe with command agent mode (must map to observe, no
		// proactive because the old employee wasn't proactively analyzing).
		mustExec(t, w, ctx, `INSERT INTO im_bot_chats
		(id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, intake_mode, status)
		VALUES (2, 1, 1, 'oc_intake', 'Intake Group', 'command', 'observe', 'active')`)
		// Multi-bot owner chat (must stay pending for manual Bot assignment).
		mustExec(t, w, ctx, `INSERT INTO im_bot_chats
		(id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, intake_mode, status)
		VALUES (3, 2, 2, 'oc_multi', 'Multi Group', 'command', 'respond', 'active')`)

		// Legacy thread mappings.
		mustExec(t, w, ctx, `INSERT INTO im_bot_threads (id, chat_id, thread_ext_id, issue_id, workspace_id) VALUES (1, 1, 'th_child', 100, 200)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_threads (id, chat_id, thread_ext_id, issue_id, workspace_id) VALUES (2, 3, 'th_multi', 101, 201)`)

		// Legacy Agent-employee observation log.
		mustExec(t, w, ctx, `INSERT INTO im_bot_chat_messages (id, chat_id, actor_ext_id, actor_name, text, addressed)
		VALUES (1, 1, 'u1', 'Alice', '帮我看下构建', 0)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_chat_messages (id, chat_id, actor_ext_id, actor_name, text, addressed)
		VALUES (2, 1, 'u2', 'Bob', '已经修好了', 1)`)

		// Legacy project-scoped onboarding tokens with a missing project must
		// normalize to owner/bot scope.
		mustExec(t, w, ctx, `INSERT INTO im_bot_onboarding_tokens
		(id, token_hash, project_id, platform, channel_name, expires_at, scope, owner_type, owner_id, bot_id)
		VALUES (1, 'hash-owner', NULL, 'lark', 'owner-token', '2030-01-01 00:00:00', 'project', 'user', 42, NULL)`)
		mustExec(t, w, ctx, `INSERT INTO im_bot_onboarding_tokens
		(id, token_hash, project_id, platform, channel_name, expires_at, scope, owner_type, owner_id, bot_id)
		VALUES (2, 'hash-bot', NULL, 'telegram', 'bot-token', '2030-01-01 00:00:00', 'project', 'user', 42, 1)`)

		store.Migrate(db)
		store.Migrate(db) // idempotent re-run

		// 1. Legacy observe/employee chat → observe binding + proactive config +
		// copied allowlist.
		var purpose, trigger, status, allowlist string
		var enabled int64
		var defaultProject sql.NullInt64
		mustScan(t, w, ctx, `SELECT purpose, trigger_mode, status, enabled, default_project_id, allowlist
		FROM bot_chat_bindings WHERE bot_id = 1 AND external_chat_id = 'oc_emp'`, nil,
			&purpose, &trigger, &status, &enabled, &defaultProject, &allowlist)
		if purpose != "observe" || trigger != "observe" || status != "active" || enabled != 1 {
			t.Fatalf("oc_emp binding wrong: %s/%s/%s/%d", purpose, trigger, status, enabled)
		}
		if !defaultProject.Valid || defaultProject.Int64 != 1 {
			t.Fatalf("oc_emp default_project_id = %v, want 1", defaultProject)
		}
		if allowlist != `["u2"]` {
			t.Fatalf("oc_emp allowlist = %q, want copied [\"u2\"]", allowlist)
		}
		var config string
		mustScan(t, w, ctx, `SELECT c.config FROM bot_observe_configs c
		JOIN bot_chat_bindings b ON b.id = c.binding_id
		WHERE b.bot_id = 1 AND b.external_chat_id = 'oc_emp'`, nil, &config)
		if config == "" || config == "{}" {
			t.Fatalf("oc_emp observe config missing: %q", config)
		}
		if !containsAll(config, `"proactive_enabled":true`, `"respond_mode":"task"`, `"record_memory":true`) {
			t.Fatalf("oc_emp observe config unexpected: %s", config)
		}

		// 2. Legacy intake-only observe chat → observe binding, proactive off.
		mustScan(t, w, ctx, `SELECT purpose, trigger_mode FROM bot_chat_bindings
		WHERE bot_id = 1 AND external_chat_id = 'oc_intake'`, nil, &purpose, &trigger)
		if purpose != "observe" || trigger != "observe" {
			t.Fatalf("oc_intake = %s/%s, want observe/observe", purpose, trigger)
		}
		var intakeConfig string
		mustScan(t, w, ctx, `SELECT c.config FROM bot_observe_configs c
		JOIN bot_chat_bindings b ON b.id = c.binding_id
		WHERE b.bot_id = 1 AND b.external_chat_id = 'oc_intake'`, nil, &intakeConfig)
		if containsAll(intakeConfig, `"proactive_enabled":true`) {
			t.Fatalf("oc_intake must not enable proactive from intake alone: %s", intakeConfig)
		}

		// 3. Legacy thread → thread-scoped observe binding with the chat project.
		var threadPurpose, threadStatus, threadAllowlist string
		mustScan(t, w, ctx, `SELECT purpose, status, allowlist FROM bot_chat_bindings
		WHERE bot_id = 1 AND external_chat_id = 'oc_emp' AND external_thread_id = 'th_child'`, nil,
			&threadPurpose, &threadStatus, &threadAllowlist)
		if threadPurpose != "observe" || threadStatus != "active" || threadAllowlist != `["u2"]` {
			t.Fatalf("th_child binding wrong: %s/%s/%s", threadPurpose, threadStatus, threadAllowlist)
		}

		// 4. Legacy observation log copied into untrusted Bot observe context,
		// bounded/deduped on re-run.
		var n int
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bot_observe_messages WHERE event_key LIKE 'legacy:%'`, nil, &n)
		if n != 2 {
			t.Fatalf("migrated observe messages = %d, want 2 (idempotent)", n)
		}
		var trust, outcome, text string
		var addressed int64
		mustScan(t, w, ctx, `SELECT trust_level, outcome, addressed, text FROM bot_observe_messages
		WHERE event_key = 'legacy:2'`, nil, &trust, &outcome, &addressed, &text)
		if trust != "untrusted" || outcome != "observed" || addressed != 1 || text != "已经修好了" {
			t.Fatalf("migrated observe message wrong: trust=%s outcome=%s addressed=%d text=%q",
				trust, outcome, addressed, text)
		}

		// 5. Multi-bot owner chat and thread stay pending requests for manual
		// assignment (no auto binding).
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bot_chat_bindings WHERE external_chat_id = 'oc_multi'`, nil, &n)
		if n != 0 {
			t.Fatalf("multi-bot chat mapped to %d bindings, want 0", n)
		}
		var reqThread, reqNote string
		mustScan(t, w, ctx, `SELECT external_thread_id, sample_message FROM bot_chat_requests
		WHERE channel_id = 2 AND external_chat_id = 'oc_multi' AND external_thread_id = 'th_multi'`, nil,
			&reqThread, &reqNote)
		if reqThread != "th_multi" || !containsAll(reqNote, "manual assignment", "issue #101") {
			t.Fatalf("multi-bot thread request wrong: thread=%q note=%q", reqThread, reqNote)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bot_chat_requests`, nil, &n)
		if n != 2 {
			t.Fatalf("pending requests = %d, want 2 (chat + thread, no duplicates)", n)
		}

		// 6. Onboarding token scopes normalized.
		var scope1, scope2 string
		mustScan(t, w, ctx, `SELECT scope FROM im_bot_onboarding_tokens WHERE id = 1`, nil, &scope1)
		mustScan(t, w, ctx, `SELECT scope FROM im_bot_onboarding_tokens WHERE id = 2`, nil, &scope2)
		if scope1 != "owner" || scope2 != "bot" {
			t.Fatalf("token scopes = %q/%q, want owner/bot", scope1, scope2)
		}

		// 7. Migrated legacy rows and their children are cleaned up; Bot-first
		// data and reused Owner-level channels/bots survive.
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_chats`, nil, &n)
		if n != 0 {
			t.Fatalf("im_bot_chats rows = %d, want 0 (migrated chats cleaned)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_threads`, nil, &n)
		if n != 0 {
			t.Fatalf("im_bot_threads rows = %d, want 0 (migrated threads cleaned)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_chat_messages`, nil, &n)
		if n != 0 {
			t.Fatalf("im_bot_chat_messages rows = %d, want 0 (migrated messages cleaned)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_channels`, nil, &n)
		if n != 2 {
			t.Fatalf("im_bot_channels rows = %d, want 2 (reused channels preserved)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM bots`, nil, &n)
		if n != 3 {
			t.Fatalf("bots rows = %d, want 3 (bots preserved)", n)
		}
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM im_bot_onboarding_tokens`, nil, &n)
		if n != 2 {
			t.Fatalf("im_bot_onboarding_tokens rows = %d, want 2 (tokens preserved)", n)
		}
	})
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
