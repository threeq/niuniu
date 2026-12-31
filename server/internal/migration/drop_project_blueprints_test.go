package migration

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestDropProjectBlueprints_RemovesTablesAndKeepsDefaultScenes(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	for _, ddl := range []string{
		`CREATE TABLE project_blueprints (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT)`,
		`CREATE TABLE default_project_blueprints (owner_type TEXT NOT NULL, owner_id INTEGER NOT NULL, blueprint_id INTEGER NOT NULL, PRIMARY KEY (owner_type, owner_id))`,
		`CREATE TABLE project_default_scenes (id INTEGER PRIMARY KEY AUTOINCREMENT, project_id INTEGER NOT NULL, scene_id INTEGER NOT NULL, position INTEGER NOT NULL DEFAULT 0)`,
		`INSERT INTO project_blueprints (id, name) VALUES (1, 'standard-dev')`,
		`INSERT INTO default_project_blueprints (owner_type, owner_id, blueprint_id) VALUES ('user', 1, 1)`,
		`INSERT INTO project_default_scenes (project_id, scene_id, position) VALUES (7, 3, 0)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("seed schema: %v", err)
		}
	}

	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := MigrateDropProjectBlueprints(ctx, db); err != nil {
			t.Fatalf("migration iter %d: %v", i, err)
		}
	}

	for _, table := range []string{"default_project_blueprints", "project_blueprints"} {
		exists, err := tableExistsP7(db, table)
		if err != nil {
			t.Fatalf("tableExistsP7(%s): %v", table, err)
		}
		if exists {
			t.Fatalf("table %s still exists after migration", table)
		}
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM project_default_scenes WHERE project_id = 7 AND scene_id = 3`).Scan(&n); err != nil {
		t.Fatalf("query project_default_scenes: %v", err)
	}
	if n != 1 {
		t.Fatalf("project_default_scenes rows = %d, want 1", n)
	}

	var marker string
	if err := db.QueryRow(`SELECT key FROM schema_migrations WHERE key = 'drop_project_blueprints_v1'`).Scan(&marker); err != nil {
		t.Fatalf("migration marker missing: %v", err)
	}
}

func TestDropProjectBlueprints_FreshDatabaseIsNoop(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := MigrateDropProjectBlueprints(context.Background(), db); err != nil {
		t.Fatalf("fresh migration: %v", err)
	}
}
