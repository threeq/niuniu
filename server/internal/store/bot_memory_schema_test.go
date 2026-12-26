package store

import (
	"database/sql"
	"testing"
)

// TestBotMemorySchema_UpgradeMigration verifies the retrofit onto an existing
// database that predates trust_level and the external source types: the column
// is added, existing rows default to trusted, and the widened CHECK admits
// external origins while still rejecting unknown labels.
func TestBotMemorySchema_UpgradeMigration(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prev := Driver
	defer func() { Driver = prev }()
	Driver = "sqlite"

	if _, err := db.Exec(`CREATE TABLE bots (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		owner_type TEXT NOT NULL DEFAULT 'user',
		owner_id INTEGER NOT NULL DEFAULT 0,
		name TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE bot_memories (
		id             INTEGER PRIMARY KEY AUTOINCREMENT,
		bot_id         INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
		owner_type     TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
		owner_id       INTEGER NOT NULL DEFAULT 0,
		scope          TEXT NOT NULL CHECK (scope IN ('bot','project','user','run')),
		scope_id       INTEGER NOT NULL DEFAULT 0,
		kind           TEXT NOT NULL DEFAULT 'note',
		content        TEXT NOT NULL,
		confidence     REAL NOT NULL DEFAULT 0.5 CHECK (confidence >= 0 AND confidence <= 1),
		source_type    TEXT NOT NULL DEFAULT 'manual' CHECK (source_type IN ('user_correction','task_result','automation_feedback','bot_reflection','manual','system')),
		source_ref     TEXT NOT NULL DEFAULT '',
		credential_ref TEXT NOT NULL DEFAULT '',
		version        INTEGER NOT NULL DEFAULT 1,
		dedup_key      TEXT NOT NULL DEFAULT '',
		superseded_by  INTEGER DEFAULT NULL REFERENCES bot_memories(id) ON DELETE SET NULL,
		expires_at     TIMESTAMP DEFAULT NULL,
		expired_at     TIMESTAMP DEFAULT NULL,
		last_used_at   TIMESTAMP DEFAULT NULL,
		deleted_at     TIMESTAMP DEFAULT NULL,
		created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bots (id, owner_type, owner_id, name) VALUES (1, 'user', 1, 'b1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content) VALUES (1, 1, 'user', 1, 'bot', 0, 'legacy fact')`); err != nil {
		t.Fatal(err)
	}

	migrateBotMemoryTrust(db)

	var trust string
	if err := db.QueryRow(`SELECT trust_level FROM bot_memories WHERE id = 1`).Scan(&trust); err != nil || trust != "trusted" {
		t.Fatalf("existing row trust_level = %q (%v), want trusted", trust, err)
	}
	if _, err := db.Exec(`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content, source_type) VALUES (1, 'user', 1, 'bot', 0, 'web fact', 'external_web')`); err != nil {
		t.Fatalf("external_web should be admitted after migration: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bot_memories (bot_id, owner_type, owner_id, scope, scope_id, content, source_type) VALUES (1, 'user', 1, 'bot', 0, 'bad', 'rumor')`); err == nil {
		t.Fatal("expected source_type CHECK to still reject unknown labels")
	}
}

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
	// External untrusted source types are admitted by the source_type CHECK and
	// the trust_level column defaults to trusted for legacy/raw inserts.
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content, source_type) VALUES (5, 1, 'user', 1, 'bot', 0, 'web fact', 'external_web')`)
	mustExec(`INSERT INTO bot_memories (id, bot_id, owner_type, owner_id, scope, scope_id, content, source_type, trust_level) VALUES (6, 1, 'user', 1, 'bot', 0, 'im fact', 'external_im', 'untrusted')`)
	var defaultTrust, explicitTrust string
	if err := db.QueryRow(`SELECT trust_level FROM bot_memories WHERE id = 5`).Scan(&defaultTrust); err != nil || defaultTrust != "trusted" {
		t.Fatalf("expected default trust_level=trusted, got %q (%v)", defaultTrust, err)
	}
	if err := db.QueryRow(`SELECT trust_level FROM bot_memories WHERE id = 6`).Scan(&explicitTrust); err != nil || explicitTrust != "untrusted" {
		t.Fatalf("expected trust_level=untrusted, got %q (%v)", explicitTrust, err)
	}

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

	// Upkeep leases: one row per bot, owner_type check, cascade on bot delete.
	mustExec(`INSERT INTO bot_memory_upkeep_leases (bot_id, owner_type, owner_id, holder, lease_expires_at_ms) VALUES (2, 'user', 1, 'instance-a', 123456)`)
	if _, err := db.Exec(`INSERT INTO bot_memory_upkeep_leases (bot_id, owner_type, owner_id, holder) VALUES (2, 'user', 1, 'dup')`); err == nil {
		t.Fatal("expected unique violation on bot_memory_upkeep_leases(bot_id)")
	}
	if _, err := db.Exec(`INSERT INTO bot_memory_upkeep_leases (bot_id, owner_type, owner_id, holder) VALUES (1, 'bogus', 1, 'x')`); err == nil {
		t.Fatal("expected check violation on bot_memory_upkeep_leases.owner_type")
	}

	// Deleting a Bot cascades to its memories, memory versions and lease.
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
	if err := db.QueryRow(`SELECT COUNT(*) FROM bot_memory_upkeep_leases`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected cascade delete of bot_memory_upkeep_leases, got %d rows", count)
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
