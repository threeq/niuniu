package store

import (
	"testing"
)

func TestBotGroupSchema_SQLiteConstraints(t *testing.T) {
	db := openBotSchemaDB(t)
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

	// Seed two owners and bots.
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (2, 'user', 1, 'b2')`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (3, 'user', 2, 'b3')`)

	// Group name unique per owner, same name allowed across owners.
	mustExec(`INSERT INTO bot_groups (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'ops')`)
	mustFail("bot_groups unique owner+name",
		`INSERT INTO bot_groups (owner_type, owner_id, name) VALUES ('user', 1, 'ops')`)
	mustExec(`INSERT INTO bot_groups (id, owner_type, owner_id, name) VALUES (2, 'user', 2, 'ops')`)
	mustFail("bot_groups status check",
		`INSERT INTO bot_groups (owner_type, owner_id, name, status) VALUES ('user', 1, 'bad', 'weird')`)
	mustFail("bot_groups owner type check",
		`INSERT INTO bot_groups (owner_type, owner_id, name) VALUES ('team', 1, 'bad')`)

	// Members: unique (group_id, bot_id), closed role set.
	mustExec(`INSERT INTO bot_group_members (id, group_id, bot_id, role, enabled) VALUES (1, 1, 1, 'member', 1)`)
	mustFail("bot_group_members unique group+bot",
		`INSERT INTO bot_group_members (group_id, bot_id) VALUES (1, 1)`)
	mustFail("bot_group_members role check",
		`INSERT INTO bot_group_members (group_id, bot_id, role) VALUES (1, 2, 'admin')`)
	mustFail("bot_group_members enabled check",
		`INSERT INTO bot_group_members (group_id, bot_id, enabled) VALUES (1, 2, 2)`)
	mustFail("bot_group_members group FK",
		`INSERT INTO bot_group_members (group_id, bot_id) VALUES (999, 2)`)

	// Messages: sender_type/kind closed sets, idempotency unique per group.
	mustExec(`INSERT INTO bot_group_messages (id, group_id, sender_type, sender_bot_id, content) VALUES (1, 1, 'bot', 1, 'hello')`)
	mustFail("bot_group_messages sender_type check",
		`INSERT INTO bot_group_messages (group_id, sender_type, content) VALUES (1, 'alien', 'x')`)
	mustFail("bot_group_messages kind check",
		`INSERT INTO bot_group_messages (group_id, sender_type, content, kind) VALUES (1, 'bot', 'x', 'weird')`)
	mustExec(`INSERT INTO bot_group_messages (group_id, sender_type, sender_bot_id, content, idempotency_key) VALUES (1, 'bot', 1, 'a', 'k1')`)
	mustFail("bot_group_messages idempotency unique per group",
		`INSERT INTO bot_group_messages (group_id, sender_type, sender_bot_id, content, idempotency_key) VALUES (1, 'bot', 1, 'b', 'k1')`)
	// Empty idempotency keys do not conflict.
	mustExec(`INSERT INTO bot_group_messages (group_id, sender_type, sender_bot_id, content) VALUES (1, 'bot', 1, 'c')`)
	mustExec(`INSERT INTO bot_group_messages (group_id, sender_type, sender_bot_id, content) VALUES (1, 'bot', 1, 'd')`)
	// Same idempotency key allowed in another group.
	mustExec(`INSERT INTO bot_group_messages (group_id, sender_type, sender_bot_id, content, idempotency_key) VALUES (2, 'bot', 3, 'e', 'k1')`)
	mustFail("bot_group_messages parent FK",
		`INSERT INTO bot_group_messages (group_id, sender_type, content, parent_message_id) VALUES (1, 'bot', 'x', 999)`)

	// Audit event outcome check.
	mustExec(`INSERT INTO bot_group_audit_events (owner_type, owner_id, group_id, event_type) VALUES ('user', 1, 1, 'bot_group.created')`)
	mustFail("bot_group_audit_events outcome check",
		`INSERT INTO bot_group_audit_events (owner_type, owner_id, group_id, event_type, outcome) VALUES ('user', 1, 1, 'x', 'maybe')`)

	// Deleting a group cascades members and messages.
	mustExec(`DELETE FROM bot_groups WHERE id = 1`)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_group_members WHERE group_id = 1`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("members not cascaded: count=%d err=%v", count, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_group_messages WHERE group_id = 1`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("messages not cascaded: count=%d err=%v", count, err)
	}

	// Deleting a bot cascades membership and nulls message references.
	mustExec(`DELETE FROM bot_group_messages WHERE group_id = 2`)
	mustExec(`INSERT INTO bot_group_messages (id, group_id, sender_type, sender_bot_id, to_bot_id, content) VALUES (10, 2, 'bot', 3, 3, 'x')`)
	mustExec(`DELETE FROM bots WHERE id = 3`)
	var sender, target *int64
	if err := db.QueryRow(`SELECT sender_bot_id, to_bot_id FROM bot_group_messages WHERE id = 10`).Scan(&sender, &target); err != nil {
		t.Fatalf("read detached message: %v", err)
	}
	if sender != nil || target != nil {
		t.Fatalf("message bot refs not detached: sender=%v target=%v", sender, target)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_group_members WHERE bot_id = 3`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("membership not cascaded on bot delete: count=%d err=%v", count, err)
	}
}

func TestBotGroupSchema_MigrationIndexes(t *testing.T) {
	db := openSchemaSeededDB(t)
	for _, idx := range []string{
		"idx_bot_groups_owner",
		"idx_bot_group_members_bot",
		"idx_bot_group_messages_group_id",
		"idx_bot_group_messages_idempotency",
		"idx_bot_group_audit_events_owner",
		"idx_bot_group_audit_events_group",
	} {
		if _, err := db.Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
			t.Fatalf("drop index %s: %v", idx, err)
		}
	}
	Migrate(db)
	for _, idx := range []string{
		"idx_bot_groups_owner",
		"idx_bot_group_members_bot",
		"idx_bot_group_messages_group_id",
		"idx_bot_group_messages_idempotency",
		"idx_bot_group_audit_events_owner",
		"idx_bot_group_audit_events_group",
	} {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("index %s missing after Migrate: %v", idx, err)
		}
	}
}
