package store

import "testing"

func TestBotAssetSchema_Constraints(t *testing.T) {
	db := openBotSchemaDB(t)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`)

	mustExec(`INSERT INTO bot_assets (id, bot_id, owner_type, owner_id, kind, key, content, current_version) VALUES (1, 1, 'user', 1, 'soul_learned', 'default', 'hello', 1)`)
	// UNIQUE(bot_id, kind, key).
	if _, err := db.Exec(`INSERT INTO bot_assets (bot_id, owner_type, owner_id, kind, key, content) VALUES (1, 'user', 1, 'soul_learned', 'default', 'dup')`); err == nil {
		t.Fatal("expected unique violation on bot_assets(bot_id, kind, key)")
	}
	// Invalid kind and status are rejected.
	if _, err := db.Exec(`INSERT INTO bot_assets (bot_id, owner_type, owner_id, kind, key, content) VALUES (1, 'user', 1, 'governance_policy', 'default', 'x')`); err == nil {
		t.Fatal("expected check violation on bot_assets.kind")
	}
	if _, err := db.Exec(`INSERT INTO bot_assets (bot_id, owner_type, owner_id, kind, key, status) VALUES (1, 'user', 1, 'sop', 'bad', 'weird')`); err == nil {
		t.Fatal("expected check violation on bot_assets.status")
	}

	// Versions: one applied per (asset, version), non-applied proposals may share.
	mustExec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 1, 'hello', 'applied')`)
	if _, err := db.Exec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 1, 'dup', 'applied')`); err == nil {
		t.Fatal("expected unique violation on applied version")
	}
	mustExec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 2, 'p1', 'pending')`)
	mustExec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 2, 'p2', 'pending')`)
	if _, err := db.Exec(`INSERT INTO bot_asset_versions (asset_id, bot_id, version, content, status) VALUES (1, 1, 3, 'bad', 'nope')`); err == nil {
		t.Fatal("expected check violation on version status")
	}

	// Audit events accept allowed/denied/pending outcomes and reject others.
	mustExec(`INSERT INTO bot_audit_events (bot_id, owner_type, owner_id, event_type, actor, outcome) VALUES (1, 'user', 1, 'asset_update', 'bot', 'allowed')`)
	mustExec(`INSERT INTO bot_audit_events (bot_id, owner_type, owner_id, event_type, actor, outcome) VALUES (1, 'user', 1, 'asset_update_denied', 'bot', 'denied')`)
	if _, err := db.Exec(`INSERT INTO bot_audit_events (bot_id, owner_type, owner_id, event_type, actor, outcome) VALUES (1, 'user', 1, 'x', 'bot', 'maybe')`); err == nil {
		t.Fatal("expected check violation on audit outcome")
	}

	// Audit events are append-only: direct UPDATE and DELETE are rejected while
	// the owning Bot exists.
	if _, err := db.Exec(`UPDATE bot_audit_events SET outcome = 'denied' WHERE actor = 'bot'`); err == nil {
		t.Fatal("expected audit UPDATE to be rejected by append-only trigger")
	}
	if _, err := db.Exec(`DELETE FROM bot_audit_events`); err == nil {
		t.Fatal("expected audit DELETE to be rejected by append-only trigger")
	}

	// Deleting a Bot cascades to assets/versions/audit.
	mustExec(`DELETE FROM bots WHERE id = 1`)
	for _, table := range []string{"bot_assets", "bot_asset_versions", "bot_audit_events"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("expected cascade delete of %s, got %d rows", table, n)
		}
	}
}
