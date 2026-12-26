package store

import "testing"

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
