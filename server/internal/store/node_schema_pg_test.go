package store_test

import (
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func TestNodeSchema_DualDriverConstraints(t *testing.T) {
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

		mustExec(`INSERT INTO nodes (id, owner_type, owner_id, name, kind, status, fingerprint) VALUES (1, 'user', 1, 'n1', 'paired', 'pending', 'fp-1')`)
		mustFail("kind check", `INSERT INTO nodes (owner_type, owner_id, name, kind, fingerprint) VALUES ('user', 1, 'bad', 'weird', 'fp-x')`)
		mustFail("status check", `INSERT INTO nodes (owner_type, owner_id, name, status, fingerprint) VALUES ('user', 1, 'bad', 'connected', 'fp-y')`)
		mustFail("owner_type check", `INSERT INTO nodes (owner_type, owner_id, name) VALUES ('team', 1, 'bad')`)
		mustFail("active fingerprint unique", `INSERT INTO nodes (owner_type, owner_id, name, fingerprint) VALUES ('user', 1, 'dup', 'fp-1')`)
		mustExec(`UPDATE nodes SET status = 'removed' WHERE id = 1`)
		mustExec(`INSERT INTO nodes (id, owner_type, owner_id, name, fingerprint) VALUES (2, 'user', 1, 'n2', 'fp-1')`)

		mustExec(`INSERT INTO node_pairing_sessions (id, node_id, code_hash, pair_secret_hash, expires_at) VALUES ('p1', 2, 'ch', 'sh', CURRENT_TIMESTAMP)`)
		mustFail("pairing status check", `INSERT INTO node_pairing_sessions (id, node_id, code_hash, pair_secret_hash, status, expires_at) VALUES ('p2', 2, 'c', 's', 'weird', CURRENT_TIMESTAMP)`)
		mustFail("pairing node FK", `INSERT INTO node_pairing_sessions (id, node_id, code_hash, pair_secret_hash, expires_at) VALUES ('p3', 999, 'c', 's', CURRENT_TIMESTAMP)`)
		mustExec(`DELETE FROM nodes WHERE id = 2`)
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM node_pairing_sessions WHERE node_id = 2`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("pairing sessions not cascaded on node delete: count=%d err=%v", count, err)
		}
	})
}
