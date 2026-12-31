package migration

import (
	"context"
	"database/sql"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
	_ "modernc.org/sqlite"
)

const legacyHarnessFloorSQLiteDDL = `
CREATE TABLE projects (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    name               TEXT NOT NULL,
    floor_command      TEXT NOT NULL DEFAULT '',
    floor_timeout_sec  INTEGER NOT NULL DEFAULT 600
);
CREATE TABLE harness_specs (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    category TEXT NOT NULL,
    name     TEXT NOT NULL,
    UNIQUE(category, name)
);
CREATE TABLE harness_checks (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id INTEGER NOT NULL,
    spec_id    INTEGER NOT NULL REFERENCES harness_specs(id) ON DELETE CASCADE
);
CREATE TABLE column_gate_specs (
    column_id INTEGER NOT NULL,
    spec_id   INTEGER NOT NULL
);
CREATE TABLE scene_asset_imports (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    asset_kind TEXT NOT NULL
);
`

func TestDropHarnessAndFloor_SQLite(t *testing.T) {
	prev := store.Driver
	t.Cleanup(func() { store.Driver = prev })
	store.Driver = "sqlite"

	db, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	if _, err := db.Exec(legacyHarnessFloorSQLiteDDL); err != nil {
		t.Fatalf("seed legacy schema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (name, floor_command, floor_timeout_sec) VALUES ('p1', 'make test', 300)`); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO harness_specs (category, name) VALUES ('quality', 'build')`); err != nil {
		t.Fatalf("seed harness_spec: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO harness_checks (session_id, spec_id) VALUES (1, 1)`); err != nil {
		t.Fatalf("seed harness_check: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO scene_asset_imports (asset_kind) VALUES ('harness_spec'), ('agent')`); err != nil {
		t.Fatalf("seed scene_asset_imports: %v", err)
	}

	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := MigrateDropHarnessAndFloor(ctx, db); err != nil {
			t.Fatalf("migration iter %d: %v", i, err)
		}
	}

	for _, tbl := range []string{"harness_checks", "harness_specs", "column_gate_specs"} {
		ok, err := migrationTableExists(ctx, db, tbl)
		if err != nil {
			t.Fatalf("table exists %s: %v", tbl, err)
		}
		if ok {
			t.Errorf("table %s still exists after migration", tbl)
		}
	}
	for _, col := range []string{"floor_command", "floor_timeout_sec"} {
		ok, err := migrationColumnExists(ctx, db, "projects", col)
		if err != nil {
			t.Fatalf("column exists %s: %v", col, err)
		}
		if ok {
			t.Errorf("projects.%s still exists after migration", col)
		}
	}

	var name string
	if err := db.QueryRow(`SELECT name FROM projects WHERE id = 1`).Scan(&name); err != nil {
		t.Fatalf("project row lost: %v", err)
	}
	if name != "p1" {
		t.Errorf("project name = %q; want p1", name)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM scene_asset_imports`).Scan(&n); err != nil {
		t.Fatalf("count scene_asset_imports: %v", err)
	}
	if n != 1 {
		t.Errorf("scene_asset_imports rows = %d; want 1 (only non-harness row kept)", n)
	}

	var marker string
	if err := db.QueryRow(`SELECT key FROM schema_migrations WHERE key = 'drop_harness_floor_v1'`).Scan(&marker); err != nil {
		t.Fatalf("migration marker missing: %v", err)
	}
}

func TestDropHarnessAndFloor_FreshDatabaseIsNoop(t *testing.T) {
	prev := store.Driver
	t.Cleanup(func() { store.Driver = prev })
	store.Driver = "sqlite"

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("apply schema: %v", err)
	}
	if err := MigrateDropHarnessAndFloor(context.Background(), db); err != nil {
		t.Fatalf("fresh migration: %v", err)
	}
	// Current schema must not recreate any retired object.
	for _, tbl := range []string{"harness_checks", "harness_specs", "column_gate_specs"} {
		ok, err := migrationTableExists(context.Background(), db, tbl)
		if err != nil {
			t.Fatalf("table exists %s: %v", tbl, err)
		}
		if ok {
			t.Errorf("fresh schema unexpectedly has table %s", tbl)
		}
	}
	for _, col := range []string{"floor_command", "floor_timeout_sec"} {
		ok, err := migrationColumnExists(context.Background(), db, "projects", col)
		if err != nil {
			t.Fatalf("column exists %s: %v", col, err)
		}
		if ok {
			t.Errorf("fresh schema unexpectedly has projects.%s", col)
		}
	}
}

// TestDropHarnessAndFloor_Postgres exercises the PG path. Auto-skips when
// Docker / NIUNIU_TEST_PG_DSN is unavailable.
func TestDropHarnessAndFloor_Postgres(t *testing.T) {
	dsn := pgtest.NewSchemaDSN(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open pg: %v", err)
	}
	defer db.Close()

	prev := store.Driver
	t.Cleanup(func() { store.Driver = prev })
	store.Driver = "postgres"

	legacyPG := `
CREATE TABLE projects (
    id                 BIGSERIAL PRIMARY KEY,
    name               TEXT NOT NULL,
    floor_command      TEXT NOT NULL DEFAULT '',
    floor_timeout_sec  INTEGER NOT NULL DEFAULT 600
);
CREATE TABLE harness_specs (
    id       BIGSERIAL PRIMARY KEY,
    category TEXT NOT NULL,
    name     TEXT NOT NULL
);
CREATE TABLE harness_checks (
    id         BIGSERIAL PRIMARY KEY,
    session_id BIGINT NOT NULL,
    spec_id    BIGINT NOT NULL REFERENCES harness_specs(id) ON DELETE CASCADE
);
CREATE TABLE column_gate_specs (
    column_id BIGINT NOT NULL,
    spec_id   BIGINT NOT NULL
);
CREATE TABLE scene_asset_imports (
    id         BIGSERIAL PRIMARY KEY,
    asset_kind TEXT NOT NULL
);
`
	if _, err := db.Exec(legacyPG); err != nil {
		t.Fatalf("seed legacy PG schema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (name, floor_command) VALUES ('p1', 'make test')`); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO scene_asset_imports (asset_kind) VALUES ('harness_spec'), ('agent')`); err != nil {
		t.Fatalf("seed scene_asset_imports: %v", err)
	}

	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := MigrateDropHarnessAndFloor(ctx, db); err != nil {
			t.Fatalf("migration iter %d: %v", i, err)
		}
	}

	for _, tbl := range []string{"harness_checks", "harness_specs", "column_gate_specs"} {
		ok, err := migrationTableExists(ctx, db, tbl)
		if err != nil {
			t.Fatalf("table exists %s: %v", tbl, err)
		}
		if ok {
			t.Errorf("table %s still exists after PG migration", tbl)
		}
	}
	for _, col := range []string{"floor_command", "floor_timeout_sec"} {
		ok, err := migrationColumnExists(ctx, db, "projects", col)
		if err != nil {
			t.Fatalf("column exists %s: %v", col, err)
		}
		if ok {
			t.Errorf("projects.%s still exists after PG migration", col)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM scene_asset_imports`).Scan(&n); err != nil {
		t.Fatalf("count scene_asset_imports: %v", err)
	}
	if n != 1 {
		t.Errorf("scene_asset_imports rows = %d; want 1", n)
	}
}
