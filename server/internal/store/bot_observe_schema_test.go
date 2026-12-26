package store

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// TestBotObserveSchema_ObservePurposeAndTables verifies the task #26 schema
// additions: purpose=observe is accepted on bot_chat_bindings, the three new
// observe tables exist on both schemas, and the observe message dedupe index
// is enforced.
func TestBotObserveSchema_ObservePurposeAndTables(t *testing.T) {
	db := openBotSchemaDB(t)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p1', 'user', 1)`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`)
	mustExec(`INSERT INTO im_bot_channels (id, owner_type, owner_id, channel_type, name) VALUES (1, 'user', 1, 'lark', 'ch')`)
	mustExec(`INSERT INTO bot_chat_bindings (id, bot_id, channel_id, external_chat_id, purpose) VALUES (1, 1, 1, 'oc_1', 'observe')`)
	if _, err := db.Exec(`INSERT INTO bot_chat_bindings (bot_id, channel_id, external_chat_id, purpose) VALUES (1, 1, 'oc_2', 'bogus')`); err == nil {
		t.Fatal("expected check violation on bot_chat_bindings.purpose")
	}
	mustExec(`INSERT INTO bot_observe_configs (binding_id, bot_id, config) VALUES (1, 1, '{}')`)
	mustExec(`INSERT INTO bot_observe_messages (bot_id, binding_id, channel_id, owner_type, owner_id, event_key, text) VALUES (1, 1, 1, 'user', 1, 'ev-1', 'hello')`)
	if _, err := db.Exec(`INSERT INTO bot_observe_messages (bot_id, binding_id, channel_id, owner_type, owner_id, event_key, text) VALUES (1, 1, 1, 'user', 1, 'ev-1', 'dup')`); err == nil {
		t.Fatal("expected unique violation on bot_observe_messages dedupe index")
	}
	mustExec(`INSERT INTO im_bot_channel_capabilities (channel_id, receive_all_group_messages) VALUES (1, 1)`)
}

// TestMigrateBotChatBindingObservePurpose_RebuildsOldSQLiteTable simulates an
// upgraded database whose bot_chat_bindings was created with the old
// main/task/notify CHECK and has a bot_observe_configs child row, and verifies
// the migration widens the CHECK without losing data.
func TestMigrateBotChatBindingObservePurpose_RebuildsOldSQLiteTable(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mustExec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`CREATE TABLE bots (id INTEGER PRIMARY KEY, owner_type TEXT NOT NULL DEFAULT 'user', owner_id INTEGER NOT NULL DEFAULT 0)`)
	mustExec(`CREATE TABLE im_bot_channels (id INTEGER PRIMARY KEY)`)
	mustExec(`CREATE TABLE projects (id INTEGER PRIMARY KEY)`)
	mustExec(`CREATE TABLE bot_chat_bindings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bot_id INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
		channel_id INTEGER NOT NULL REFERENCES im_bot_channels(id) ON DELETE CASCADE,
		external_chat_id TEXT NOT NULL DEFAULT '',
		external_thread_id TEXT NOT NULL DEFAULT '',
		purpose TEXT NOT NULL DEFAULT 'main' CHECK (purpose IN ('main','task','notify')),
		default_project_id INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
		allowlist TEXT NOT NULL DEFAULT '[]',
		enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(bot_id, channel_id, external_chat_id, external_thread_id, purpose)
	)`)
	mustExec(`CREATE INDEX idx_bot_chat_bindings_bot ON bot_chat_bindings(bot_id)`)
	mustExec(`CREATE TABLE bot_observe_configs (
		binding_id INTEGER PRIMARY KEY REFERENCES bot_chat_bindings(id) ON DELETE CASCADE,
		bot_id INTEGER NOT NULL,
		config TEXT NOT NULL DEFAULT '{}',
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	mustExec(`INSERT INTO bots (id) VALUES (1)`)
	mustExec(`INSERT INTO im_bot_channels (id) VALUES (1)`)
	mustExec(`INSERT INTO bot_chat_bindings (id, bot_id, channel_id, external_chat_id, purpose) VALUES (1, 1, 1, 'oc_old', 'main')`)
	mustExec(`INSERT INTO bot_observe_configs (binding_id, bot_id, config) VALUES (1, 1, '{"proactive_enabled":true}')`)

	migrateBotChatBindingObservePurpose(db)

	mustExec(`INSERT INTO bot_chat_bindings (bot_id, channel_id, external_chat_id, purpose) VALUES (1, 1, 'oc_observe', 'observe')`)
	var cfg string
	if err := db.QueryRow(`SELECT config FROM bot_observe_configs WHERE binding_id = 1`).Scan(&cfg); err != nil {
		t.Fatalf("child row lost after rebuild: %v", err)
	}
	if cfg != `{"proactive_enabled":true}` {
		t.Fatalf("child config changed: %q", cfg)
	}
}
