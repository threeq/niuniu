package store

import (
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestMigrateBotTaskCancelledStatus_ExistingDB(t *testing.T) {
	const (
		// Current schema enum (includes 'blocked' from task #54) downgraded to
		// a legacy enum that lacks 'cancelled' (and 'blocked').
		currentEnum = "('queued','running','waiting_human','blocked','done','failed','cancelled','archived')"
		oldEnum     = "('queued','running','waiting_human','done','failed','archived')"
	)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	Driver = "sqlite"

	// Simulate a legacy database whose bot_tasks.status CHECK lacks 'cancelled'.
	legacySchema := strings.Replace(Schema, currentEnum, oldEnum, 1)
	if legacySchema == Schema {
		t.Fatal("test setup: could not downgrade bot_tasks status CHECK in schema")
	}
	if _, err := db.Exec(legacySchema); err != nil {
		t.Fatalf("apply legacy schema: %v", err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatalf("disable FK: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, task_type, title, status, source)
		VALUES (1, 1, 'user', 1, 'agent', 'legacy', 'queued', 'bot')`); err != nil {
		t.Fatalf("seed legacy task: %v", err)
	}
	if _, err := db.Exec(`UPDATE bot_tasks SET status = 'cancelled' WHERE id = 1`); err == nil {
		t.Fatal("legacy CHECK should reject cancelled before migration")
	}

	migrateBotTaskCancelledStatus(db)

	if _, err := db.Exec(`UPDATE bot_tasks SET status = 'cancelled' WHERE id = 1`); err != nil {
		t.Fatalf("cancelled should be accepted after migration: %v", err)
	}
	if _, err := db.Exec(`UPDATE bot_tasks SET status = 'bogus' WHERE id = 1`); err == nil {
		t.Fatal("unknown status should still be rejected after migration")
	}
	// Idempotent: the migration marker makes a second run a no-op.
	migrateBotTaskCancelledStatus(db)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_tasks WHERE status = 'cancelled'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("cancelled row count = %d, want 1", count)
	}
}
