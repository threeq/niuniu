package store

import (
	"database/sql"
	"testing"
)

func TestBotSchema_UpgradeWidensAutomationRunWaitingHuman(t *testing.T) {
	db := openSchemaSeededDB(t)

	// Simulate an upgraded DB whose bot_automation_runs predates waiting_human
	// and the approval-context columns.
	if _, err := db.Exec(`DROP TABLE bot_automation_runs`); err != nil {
		t.Fatalf("drop current table: %v", err)
	}
	oldDDL := `CREATE TABLE bot_automation_runs (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		automation_id   INTEGER NOT NULL,
		bot_id          INTEGER NOT NULL,
		owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
		owner_id        INTEGER NOT NULL DEFAULT 0,
		project_id      INTEGER DEFAULT NULL,
		task_id         INTEGER DEFAULT NULL,
		trigger_type    TEXT NOT NULL DEFAULT 'manual' CHECK (trigger_type IN ('manual','schedule','event','webhook')),
		trigger_ref     TEXT NOT NULL DEFAULT '',
		idempotency_key TEXT NOT NULL DEFAULT '',
		status          TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('queued','running','success','failed','blocked','skipped','rate_limited','concurrency_limited','budget_exceeded')),
		error           TEXT NOT NULL DEFAULT '',
		hint            TEXT NOT NULL DEFAULT '',
		cost_usd        REAL NOT NULL DEFAULT 0,
		source_ref      TEXT NOT NULL DEFAULT '',
		details         TEXT NOT NULL DEFAULT '{}',
		started_at      TIMESTAMP DEFAULT NULL,
		finished_at     TIMESTAMP DEFAULT NULL,
		created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	if _, err := db.Exec(oldDDL); err != nil {
		t.Fatalf("create old table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bot_automation_runs
		(automation_id, bot_id, owner_type, owner_id, trigger_type, status, details)
		VALUES (1, 1, 'user', 1, 'manual', 'success', '{"kept":true}')`); err != nil {
		t.Fatalf("seed old row: %v", err)
	}

	Migrate(db)
	Migrate(db) // idempotent

	var status, details, resumeCtx string
	var approval sql.NullInt64
	if err := db.QueryRow(`SELECT status, details, approval_request_id, resume_context FROM bot_automation_runs WHERE id = 1`).
		Scan(&status, &details, &approval, &resumeCtx); err != nil {
		t.Fatalf("read migrated row: %v", err)
	}
	if status != "success" || details != `{"kept":true}` {
		t.Fatalf("migrated row changed: status=%q details=%q", status, details)
	}
	if approval.Valid || resumeCtx != "{}" {
		t.Fatalf("new column defaults = (%v, %q), want (NULL, {})", approval, resumeCtx)
	}
	if _, err := db.Exec(`UPDATE bot_automation_runs SET status = 'waiting_human', approval_request_id = 7 WHERE id = 1`); err != nil {
		t.Fatalf("waiting_human must be accepted after migration: %v", err)
	}
	var idx string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='idx_bot_automation_runs_approval'`).Scan(&idx); err != nil {
		t.Fatalf("approval request index missing after migration: %v", err)
	}
}
