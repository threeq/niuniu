package store_test

import (
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestBotGroupSchema_DualDriverConstraints exercises the bot group DDL on both
// SQLite and PostgreSQL: constraints fire, cascade cleanup works and Migrate is
// idempotent. The postgres subtest auto-skips when Docker / NIUNIU_TEST_PG_DSN
// is unavailable.
func TestBotGroupSchema_DualDriverConstraints(t *testing.T) {
	pgtest.ForEachDriver(t, func(t *testing.T, drv string) {
		db := openSchemaOnly(t, drv)
		if drv == pgtest.DriverSQLite {
			if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
				t.Fatalf("enable foreign_keys: %v", err)
			}
		}
		store.Migrate(db)
		store.Migrate(db) // idempotent

		mustExec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatalf("exec %q: %v", q, err)
			}
		}
		mustFail := func(label, q string) {
			t.Helper()
			if _, err := db.Exec(q); err == nil {
				t.Fatalf("expected failure: %s (%q)", label, q)
			}
		}

		mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`)
		mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (2, 'user', 1, 'b2')`)
		mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (3, 'user', 2, 'b3')`)

		mustExec(`INSERT INTO bot_groups (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'ops')`)
		mustFail("unique owner+name", `INSERT INTO bot_groups (owner_type, owner_id, name) VALUES ('user', 1, 'ops')`)
		mustExec(`INSERT INTO bot_groups (id, owner_type, owner_id, name) VALUES (2, 'user', 2, 'ops')`)
		mustFail("status check", `INSERT INTO bot_groups (owner_type, owner_id, name, status) VALUES ('user', 1, 'bad', 'weird')`)

		mustExec(`INSERT INTO bot_group_members (id, group_id, bot_id, role, enabled) VALUES (1, 1, 1, 'member', 1)`)
		mustFail("unique group+bot", `INSERT INTO bot_group_members (group_id, bot_id) VALUES (1, 1)`)
		mustFail("role check", `INSERT INTO bot_group_members (group_id, bot_id, role) VALUES (1, 2, 'admin')`)

		mustExec(`INSERT INTO bot_group_messages (id, group_id, sender_type, sender_bot_id, content, idempotency_key) VALUES (1, 1, 'bot', 1, 'hello', 'k1')`)
		mustFail("sender_type check", `INSERT INTO bot_group_messages (group_id, sender_type, content) VALUES (1, 'alien', 'x')`)
		mustFail("kind check", `INSERT INTO bot_group_messages (group_id, sender_type, content, kind) VALUES (1, 'bot', 'x', 'weird')`)
		mustFail("idempotency unique", `INSERT INTO bot_group_messages (group_id, sender_type, sender_bot_id, content, idempotency_key) VALUES (1, 'bot', 1, 'dup', 'k1')`)
		mustExec(`INSERT INTO bot_group_messages (group_id, sender_type, sender_bot_id, content, idempotency_key) VALUES (2, 'bot', 3, 'other group', 'k1')`)

		mustExec(`INSERT INTO bot_group_audit_events (owner_type, owner_id, group_id, event_type) VALUES ('user', 1, 1, 'bot_group.created')`)
		mustFail("audit outcome check", `INSERT INTO bot_group_audit_events (owner_type, owner_id, group_id, event_type, outcome) VALUES ('user', 1, 1, 'x', 'maybe')`)

		// Group delete cascades members and messages.
		mustExec(`DELETE FROM bot_groups WHERE id = 1`)
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM bot_group_members WHERE group_id = 1`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("members not cascaded: count=%d err=%v", count, err)
		}
		if err := db.QueryRow(`SELECT COUNT(*) FROM bot_group_messages WHERE group_id = 1`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("messages not cascaded: count=%d err=%v", count, err)
		}

		// Bot delete cascades membership and detaches message refs.
		mustExec(`DELETE FROM bots WHERE id = 3`)
		if err := db.QueryRow(`SELECT COUNT(*) FROM bot_group_messages WHERE group_id = 2 AND sender_bot_id IS NULL`).Scan(&count); err != nil || count != 1 {
			t.Fatalf("message sender_bot_id not detached on bot delete: count=%d err=%v", count, err)
		}
	})
}
