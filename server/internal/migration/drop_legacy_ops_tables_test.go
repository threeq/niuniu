package migration

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// TestDropLegacyOpsTables_RemovesTablesAndColumn verifies the one-time cleanup drops the
// five retired tables and the im_bot_chats.ops_bot_id column, and is idempotent.
func TestDropLegacyOpsTables_RemovesTablesAndColumn(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	for _, ddl := range []string{
		`CREATE TABLE ops_bots (id INTEGER PRIMARY KEY AUTOINCREMENT)`,
		`CREATE TABLE ops_publish_records (id INTEGER PRIMARY KEY AUTOINCREMENT)`,
		`CREATE TABLE ops_metrics_daily (id INTEGER PRIMARY KEY AUTOINCREMENT)`,
		`CREATE TABLE ops_engagements (id INTEGER PRIMARY KEY AUTOINCREMENT)`,
		`CREATE TABLE ops_browser_sessions (id INTEGER PRIMARY KEY AUTOINCREMENT)`,
		`CREATE TABLE im_bot_chats (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			chat_name   TEXT NOT NULL DEFAULT '',
			ops_bot_id  INTEGER
		)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("seed schema: %v", err)
		}
	}

	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := MigrateDropLegacyOpsTables(ctx, db); err != nil {
			t.Fatalf("migration iter %d: %v", i, err)
		}
	}

	for _, table := range []string{
		"ops_bots", "ops_publish_records", "ops_metrics_daily",
		"ops_engagements", "ops_browser_sessions",
	} {
		exists, err := tableExistsP7(db, table)
		if err != nil {
			t.Fatalf("tableExistsP7(%s): %v", table, err)
		}
		if exists {
			t.Fatalf("table %s still exists after migration", table)
		}
	}

	exists, err := columnExistsP7(db, "im_bot_chats", "ops_bot_id")
	if err != nil {
		t.Fatalf("columnExistsP7: %v", err)
	}
	if exists {
		t.Fatal("im_bot_chats.ops_bot_id still exists after migration")
	}

	// The rest of the chat table survives untouched.
	if _, err := db.Exec(`INSERT INTO im_bot_chats (chat_name) VALUES ('kept')`); err != nil {
		t.Fatalf("im_bot_chats should remain writable: %v", err)
	}

	var marker string
	if err := db.QueryRow(`SELECT key FROM schema_migrations WHERE key = 'drop_legacy_ops_tables_v1'`).Scan(&marker); err != nil {
		t.Fatalf("migration marker missing: %v", err)
	}
}

// TestDropLegacyOpsTables_FreshDatabaseIsNoop verifies a database created from the
// current schema (none of the retired objects exist) passes the migration.
func TestDropLegacyOpsTables_FreshDatabaseIsNoop(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE TABLE im_bot_chats (id INTEGER PRIMARY KEY AUTOINCREMENT)`); err != nil {
		t.Fatalf("seed im_bot_chats: %v", err)
	}

	if err := MigrateDropLegacyOpsTables(context.Background(), db); err != nil {
		t.Fatalf("fresh migration: %v", err)
	}
}
