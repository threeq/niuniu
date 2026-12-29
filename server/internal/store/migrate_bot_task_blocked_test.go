package store

import (
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// TestMigrateBotTaskBlockedStatusAndAutoStart_ExistingDB simulates a legacy
// database (no blocked status, no auto_start/parent_task_id columns) and
// verifies migrateBots widens the status CHECK, adds the new columns, and
// backfills auto_start for existing Bot/automation Agent tasks.
func TestMigrateBotTaskBlockedStatusAndAutoStart_ExistingDB(t *testing.T) {
	const (
		oldEnum = "('queued','running','waiting_human','done','failed','cancelled','archived')"
		newEnum = "('queued','running','waiting_human','blocked','done','failed','cancelled','archived')"
	)
	db, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	Driver = "sqlite"

	legacy := strings.Replace(Schema, newEnum, oldEnum, 1)
	if legacy == Schema {
		t.Fatal("test setup: could not downgrade status CHECK")
	}
	for _, line := range []string{
		"\n    auto_start       INTEGER NOT NULL DEFAULT 0 CHECK (auto_start IN (0,1)),",
		"\n    parent_task_id   INTEGER DEFAULT NULL REFERENCES bot_tasks(id) ON DELETE SET NULL,",
	} {
		if !strings.Contains(legacy, line) {
			t.Fatalf("test setup: missing legacy-to-remove line %q", line)
		}
		legacy = strings.Replace(legacy, line, "", 1)
	}
	if _, err := db.Exec(legacy); err != nil {
		t.Fatalf("apply legacy schema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`); err != nil {
		t.Fatal(err)
	}
	seed := `INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, task_type, title, status, source)
		VALUES (?, 1, 'user', 1, ?, ?, 'queued', ?)`
	for _, row := range []struct {
		id            int
		taskType      string
		title         string
		source        string
	}{
		{1, "agent", "bot task", "bot"},
		{2, "agent", "automation task", "automation"},
		{3, "agent", "manual task", "user"},
		{4, "terminal", "terminal bot task", "bot"},
	} {
		if _, err := db.Exec(seed, row.id, row.taskType, row.title, row.source); err != nil {
			t.Fatalf("seed task %d: %v", row.id, err)
		}
	}
	if _, err := db.Exec(`UPDATE bot_tasks SET status = 'blocked' WHERE id = 1`); err == nil {
		t.Fatal("legacy CHECK should reject blocked before migration")
	}

	migrateBots(db)

	if _, err := db.Exec(`UPDATE bot_tasks SET status = 'blocked' WHERE id = 1`); err != nil {
		t.Fatalf("blocked should be accepted after migration: %v", err)
	}
	checkAuto := func(id int64, want int) {
		t.Helper()
		var got int
		if err := db.QueryRow(`SELECT auto_start FROM bot_tasks WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("auto_start column missing: %v", err)
		}
		if got != want {
			t.Fatalf("task %d auto_start = %d, want %d", id, got, want)
		}
	}
	checkAuto(1, 1)
	checkAuto(2, 1)
	checkAuto(3, 0)
	checkAuto(4, 0)
	// parent_task_id column exists and accepts NULL / values.
	if _, err := db.Exec(`UPDATE bot_tasks SET parent_task_id = 1 WHERE id = 2`); err != nil {
		t.Fatalf("parent_task_id update failed: %v", err)
	}
	// Idempotent second run.
	migrateBots(db)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_tasks WHERE status = 'blocked'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("blocked row count = %d, want 1", count)
	}
}
