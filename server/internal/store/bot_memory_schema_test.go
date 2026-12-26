package store

import (
	"database/sql"
	"testing"
)

func TestBotMemorySchema_Constraints(t *testing.T) {
	db := openBotSchemaDB(t)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`)
	mustExec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (2, 'user', 1, 'b2')`)

	// All four scopes are accepted.
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (1, 1, 'user', 1, 'bot', 0, 'bot pref')`)
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (2, 1, 'user', 1, 'project', 5, 'project convention')`)
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (3, 1, 'user', 1, 'user', 1, 'user pref')`)
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (4, 1, 'user', 1, 'run', 9, 'run fact')`)

	// Invalid scope, confidence and source type are rejected by CHECKs.
	if _, err := db.Exec(`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (1, 'user', 1, 'global', 0, 'bad')`); err == nil {
		t.Fatal("expected check violation on bot_memories.scope")
	}
	if _, err := db.Exec(`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content, confidence) VALUES (1, 'user', 1, 'bot', 0, 'bad', 1.5)`); err == nil {
		t.Fatal("expected check violation on bot_memories.confidence high")
	}
	if _, err := db.Exec(`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content, confidence) VALUES (1, 'user', 1, 'bot', 0, 'bad', -0.1)`); err == nil {
		t.Fatal("expected check violation on bot_memories.confidence low")
	}
	if _, err := db.Exec(`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content, source_type) VALUES (1, 'user', 1, 'bot', 0, 'bad', 'rumor')`); err == nil {
		t.Fatal("expected check violation on bot_memories.source_type")
	}

	// FK to bots and self-referential supersede chain.
	if _, err := db.Exec(`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (999, 'user', 1, 'bot', 0, 'orphan')`); err == nil {
		t.Fatal("expected FK violation on bot_memories.bot_id")
	}
	if _, err := db.Exec(`UPDATE bot_memories SET superseded_by = 999 WHERE id = 1`); err == nil {
		t.Fatal("expected FK violation on bot_memories.superseded_by")
	}
	mustExec(`UPDATE bot_memories SET superseded_by = 2 WHERE id = 1`)

	// Memory upkeep versions: unique per (bot, version), closed kind/author sets.
	mustExec(`INSERT INTO bot_memory_versions (id, bot_id, owner_type, owner_id, version, kind, summary, diff, author, source_type) VALUES (1, 2, 'user', 1, 1, 'upkeep', 's', 'd', 'system', 'memory_upkeep')`)
	if _, err := db.Exec(`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version) VALUES (2, 'user', 1, 1)`); err == nil {
		t.Fatal("expected unique violation on bot_memory_versions(bot_id, version)")
	}
	if _, err := db.Exec(`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, kind) VALUES (2, 'user', 1, 2, 'bogus')`); err == nil {
		t.Fatal("expected check violation on bot_memory_versions.kind")
	}
	if _, err := db.Exec(`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, author) VALUES (2, 'user', 1, 2, 'external')`); err == nil {
		t.Fatal("expected check violation on bot_memory_versions.author")
	}
	// Every per-operation version kind is admitted.
	for i, kind := range []string{"write", "update", "supersede", "delete", "restore", "expire", "upkeep", "undo"} {
		mustExec(`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, kind) VALUES (2, 'user', 1, ?, ?)`,
			10+i, kind)
	}

	// Deleting a Bot cascades to its memories and memory versions.
	mustExec(`DELETE FROM bots WHERE id = 2`)
	mustExec(`DELETE FROM bots WHERE id = 1`)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_memories`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected cascade delete of bot_memories, got %d rows", count)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_memory_versions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected cascade delete of bot_memory_versions, got %d rows", count)
	}
}

func TestBotMemoryVersionKindsMigrationSQLite(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// Simulate a pre-upgrade database with the old two-value CHECK.
	stmts := []string{
		`CREATE TABLE bots (id INTEGER PRIMARY KEY AUTOINCREMENT, owner_type TEXT NOT NULL DEFAULT 'user', owner_id INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL)`,
		`CREATE TABLE bot_memory_versions (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			bot_id          INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id        INTEGER NOT NULL DEFAULT 0,
			version         INTEGER NOT NULL DEFAULT 1,
			kind            TEXT NOT NULL DEFAULT 'upkeep' CHECK (kind IN ('upkeep','undo')),
			summary         TEXT NOT NULL DEFAULT '',
			diff            TEXT NOT NULL DEFAULT '',
			before_snapshot TEXT NOT NULL DEFAULT '[]',
			after_snapshot  TEXT NOT NULL DEFAULT '[]',
			author          TEXT NOT NULL DEFAULT 'system' CHECK (author IN ('bot','owner','system')),
			source_type     TEXT NOT NULL DEFAULT 'memory_upkeep',
			source_ref      TEXT NOT NULL DEFAULT '',
			base_version    INTEGER NOT NULL DEFAULT 0,
			status          TEXT NOT NULL DEFAULT 'applied' CHECK (status IN ('applied','failed')),
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(bot_id, version)
		)`,
		`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`,
		`INSERT INTO bot_memory_versions (id, bot_id, owner_type, owner_id, version, kind, summary) VALUES (1, 1, 'user', 1, 1, 'upkeep', 'old row')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	// Old CHECK rejects the new kind before migration.
	if _, err := db.Exec(`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, kind) VALUES (1, 'user', 1, 2, 'write')`); err == nil {
		t.Fatal("expected old CHECK to reject 'write' before migration")
	}
	prev := Driver
	Driver = "sqlite"
	t.Cleanup(func() { Driver = prev })
	migrateBotMemoryVersionKindsSQLite(db, Wrap(db))
	// Existing row is preserved and new kinds are accepted.
	var summary string
	if err := db.QueryRow(`SELECT summary FROM bot_memory_versions WHERE id = 1`).Scan(&summary); err != nil {
		t.Fatalf("read preserved row: %v", err)
	}
	if summary != "old row" {
		t.Fatalf("summary = %q, want old row", summary)
	}
	if _, err := db.Exec(`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, kind) VALUES (1, 'user', 1, 2, 'write')`); err != nil {
		t.Fatalf("insert new kind after migration: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bot_memory_versions (bot_id, owner_type, owner_id, version, kind) VALUES (1, 'user', 1, 3, 'bogus')`); err == nil {
		t.Fatal("expected CHECK to still reject bogus kind after migration")
	}
}
