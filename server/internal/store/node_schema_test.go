package store

import "testing"

func TestNodeSchema_SQLiteConstraintsAndIndexes(t *testing.T) {
	db := openSchemaSeededDB(t)
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("enable foreign_keys: %v", err)
	}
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

	// Nodes: valid insert, closed enums, active fingerprint uniqueness.
	mustExec(`INSERT INTO nodes (id, owner_type, owner_id, name, kind, status, fingerprint) VALUES (1, 'user', 1, 'n1', 'paired', 'pending', 'fp-1')`)
	mustFail("node kind check", `INSERT INTO nodes (owner_type, owner_id, name, kind, fingerprint) VALUES ('user', 1, 'bad', 'weird', 'fp-x')`)
	mustFail("node status check", `INSERT INTO nodes (owner_type, owner_id, name, status, fingerprint) VALUES ('user', 1, 'bad', 'connected', 'fp-y')`)
	mustFail("node owner_type check", `INSERT INTO nodes (owner_type, owner_id, name) VALUES ('team', 1, 'bad')`)
	mustFail("node active fingerprint unique", `INSERT INTO nodes (owner_type, owner_id, name, fingerprint) VALUES ('user', 1, 'dup', 'fp-1')`)
	// Empty fingerprints do not conflict.
	mustExec(`INSERT INTO nodes (id, owner_type, owner_id, name, fingerprint) VALUES (2, 'user', 1, 'n2', '')`)
	mustExec(`INSERT INTO nodes (id, owner_type, owner_id, name, fingerprint) VALUES (3, 'user', 1, 'n3', '')`)
	// Removed node frees the fingerprint for a new active row.
	mustExec(`UPDATE nodes SET status = 'removed', revoked_at = CURRENT_TIMESTAMP WHERE id = 1`)
	mustExec(`INSERT INTO nodes (id, owner_type, owner_id, name, fingerprint) VALUES (4, 'user', 1, 'n4', 'fp-1')`)

	// Pairing sessions: FK, closed status, defaults, cascade.
	mustExec(`INSERT INTO node_pairing_sessions (id, node_id, code_hash, pair_secret_hash, expires_at) VALUES ('p1', 4, 'ch', 'sh', CURRENT_TIMESTAMP)`)
	var status string
	var attempts, maxAttempts int
	if err := db.QueryRow(`SELECT status, attempts, max_attempts FROM node_pairing_sessions WHERE id = 'p1'`).Scan(&status, &attempts, &maxAttempts); err != nil {
		t.Fatalf("scan pairing session: %v", err)
	}
	if status != "pending" || attempts != 0 || maxAttempts != 5 {
		t.Fatalf("defaults = status:%s attempts:%d max:%d", status, attempts, maxAttempts)
	}
	mustFail("pairing status check", `INSERT INTO node_pairing_sessions (id, node_id, code_hash, pair_secret_hash, status, expires_at) VALUES ('p2', 4, 'c', 's', 'weird', CURRENT_TIMESTAMP)`)
	mustFail("pairing node FK", `INSERT INTO node_pairing_sessions (id, node_id, code_hash, pair_secret_hash, expires_at) VALUES ('p3', 999, 'c', 's', CURRENT_TIMESTAMP)`)
	mustExec(`DELETE FROM nodes WHERE id = 4`)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_pairing_sessions WHERE node_id = 4`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("pairing sessions not cascaded on node delete: count=%d err=%v", count, err)
	}
}

func TestNodeSchema_MigrateCreatesIndexes(t *testing.T) {
	db := openSchemaSeededDB(t)
	indexes := []string{
		"idx_nodes_owner",
		"idx_nodes_fingerprint_active",
		"idx_nodes_status",
		"idx_node_pairing_node",
		"idx_node_pairing_code",
		"idx_node_pairing_status",
	}
	for _, idx := range indexes {
		if _, err := db.Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
			t.Fatalf("drop index %s: %v", idx, err)
		}
	}
	Migrate(db)
	Migrate(db) // idempotent
	for _, idx := range indexes {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("expected index %s after Migrate: %v", idx, err)
		}
	}
}
