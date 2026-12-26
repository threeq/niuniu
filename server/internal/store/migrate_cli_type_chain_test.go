package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func openLegacyCLITypeDB(t *testing.T, enum string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// Deliberately keep the default pool (>1 connections) to catch per-conn
	// PRAGMA foreign_keys mistakes during table rebuilds.
	_, err = db.Exec(`
		CREATE TABLE schema_migrations (key TEXT PRIMARY KEY, applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE workspaces (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL,
			cli_type TEXT NOT NULL DEFAULT 'claude' CHECK (cli_type IN ` + enum + `)
		);
		CREATE TABLE projects (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			default_cli_type TEXT NOT NULL DEFAULT 'claude' CHECK (default_cli_type IN ` + enum + `)
		);
		CREATE TABLE child_ws (id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id));
		CREATE INDEX idx_workspaces_legacy ON workspaces(cli_type);
		CREATE INDEX idx_projects_legacy ON projects(default_cli_type);
		INSERT INTO workspaces(id, name, path, cli_type) VALUES (1, 'ws', '/p', 'claude');
		INSERT INTO projects(id, name) VALUES (1, 'proj');
		INSERT INTO child_ws(id, workspace_id) VALUES (1, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// TestCLITypeWidenChainFromOmp verifies the incremental widening chain works
// after the first rebuild quotes the table name in sqlite_master:
// 4-value omp enum -> goose -> cursor -> niuniu -> dsh.
func TestCLITypeWidenChainFromOmp(t *testing.T) {
	original := Driver
	defer func() { Driver = original }()
	Driver = "sqlite"

	db := openLegacyCLITypeDB(t, "('claude','codex','qwen','omp')")

	migrateAllowGooseCLIType(db)
	migrateAllowCursorCLIType(db)
	migrateAllowNiuniuCLIType(db)
	migrateAllowDshCLIType(db)

	for _, val := range []string{"claude", "codex", "qwen", "omp", "goose", "cursor", "niuniu", "dsh"} {
		if _, err := db.Exec(`INSERT INTO workspaces(name, path, cli_type) VALUES (?, ?, ?)`, val, "/"+val, val); err != nil {
			t.Fatalf("insert workspace cli_type=%q: %v", val, err)
		}
		if _, err := db.Exec(`UPDATE projects SET default_cli_type=? WHERE id=1`, val); err != nil {
			t.Fatalf("update project default_cli_type=%q: %v", val, err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM workspaces WHERE id=1 AND name='ws'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("legacy row lost: n=%d err=%v", n, err)
	}
	for _, idx := range []string{"idx_workspaces_legacy", "idx_projects_legacy"} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&n); err != nil || n != 1 {
			t.Fatalf("index %s not recreated: n=%d err=%v", idx, n, err)
		}
	}
	// Second pass must be a no-op.
	migrateAllowDshCLIType(db)
}

// TestMigrateRepairCLITypeEnumsHealsStaleMarkers reproduces the production
// state where all widening markers are recorded but the live CHECK is still
// the 4-value omp enum. The repair pass must widen directly to all engines.
func TestMigrateRepairCLITypeEnumsHealsStaleMarkers(t *testing.T) {
	original := Driver
	defer func() { Driver = original }()
	Driver = "sqlite"

	db := openLegacyCLITypeDB(t, "('claude','codex','qwen','omp')")
	for _, key := range []string{
		"allow_omp_cli_type_v1", "allow_goose_cli_type_v1", "allow_cursor_cli_type_v1",
		"allow_niuniu_cli_type_v1", "allow_dsh_cli_type_v1",
	} {
		if _, err := db.Exec(`INSERT INTO schema_migrations(key) VALUES (?)`, key); err != nil {
			t.Fatal(err)
		}
	}

	migrateRepairCLITypeEnums(db)

	for _, val := range []string{"goose", "cursor", "niuniu", "dsh"} {
		if _, err := db.Exec(`INSERT INTO workspaces(name, path, cli_type) VALUES (?, ?, ?)`, val, "/"+val, val); err != nil {
			t.Fatalf("workspace cli_type=%q rejected after repair: %v", val, err)
		}
		if _, err := db.Exec(`UPDATE projects SET default_cli_type=? WHERE id=1`, val); err != nil {
			t.Fatalf("project default_cli_type=%q rejected after repair: %v", val, err)
		}
	}
	// Running the repair again must be a no-op.
	migrateRepairCLITypeEnums(db)
}
