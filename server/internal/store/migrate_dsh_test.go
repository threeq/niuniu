package store

import (
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// TestMigrateAllowDshCLIType covers the 'dsh' widening on both paths:
//   - the SQLite stored-DDL rebuild against a DB whose enums stop at 'niuniu';
//   - the Migrate wiring, by applying a schema with 'dsh' stripped back out.
func TestMigrateAllowDshCLIType(t *testing.T) {
	original := Driver
	defer func() { Driver = original }()
	Driver = "sqlite"

	t.Run("sqlite rebuild", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)

		// Post-niuniu schema: enums admit through 'niuniu', not yet 'dsh'.
		_, err = db.Exec(`
			CREATE TABLE sessions (
				id             INTEGER PRIMARY KEY AUTOINCREMENT,
				name           TEXT NOT NULL DEFAULT '',
				path           TEXT NOT NULL,
				status         TEXT NOT NULL DEFAULT 'created',
				cli_type       TEXT NOT NULL DEFAULT 'claude' CHECK (cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu')),
				created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);
			CREATE INDEX idx_sessions_cli_type ON sessions(cli_type);
			CREATE TABLE projects (
				id               INTEGER PRIMARY KEY AUTOINCREMENT,
				name             TEXT NOT NULL,
				default_cli_type TEXT NOT NULL DEFAULT 'claude' CHECK (default_cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu'))
			);
			CREATE INDEX idx_projects_default_cli_type ON projects(default_cli_type);
			INSERT INTO sessions(id, name, path, cli_type) VALUES (1, 'ws', '/p', 'niuniu');
			INSERT INTO projects(id, name) VALUES (1, 'proj');
		`)
		if err != nil {
			t.Fatal(err)
		}

		// Precondition: the legacy CHECK rejects 'dsh' on both tables.
		if _, err := db.Exec(`INSERT INTO sessions(name, path, cli_type) VALUES ('d', '/d', 'dsh')`); err == nil {
			t.Fatal("expected CHECK constraint to reject 'dsh' before migration")
		}
		if _, err := db.Exec(`UPDATE projects SET default_cli_type='dsh' WHERE id=1`); err == nil {
			t.Fatal("expected projects CHECK to reject 'dsh' before migration")
		}

		migrateAllowDshCLIType(db)

		if _, err := db.Exec(`INSERT INTO sessions(name, path, cli_type) VALUES ('d', '/d', 'dsh')`); err != nil {
			t.Fatalf("dsh workspace insert should succeed after migration: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO projects(name, default_cli_type) VALUES ('p', 'dsh')`); err != nil {
			t.Fatalf("dsh default_cli_type insert should succeed after migration: %v", err)
		}

		// The previously-added enum values must survive the rebuild.
		if _, err := db.Exec(`INSERT INTO sessions(name, path, cli_type) VALUES ('n2', '/n2', 'niuniu')`); err != nil {
			t.Fatalf("'niuniu' should still be admitted after the dsh widening: %v", err)
		}

		// Existing rows preserved.
		var cliType string
		if err := db.QueryRow(`SELECT cli_type FROM sessions WHERE id=1`).Scan(&cliType); err != nil {
			t.Fatal(err)
		}
		if cliType != "niuniu" {
			t.Fatalf("existing workspace row not preserved: cli_type=%q", cliType)
		}

		// Indexes recreated.
		for _, idx := range []string{"idx_sessions_cli_type", "idx_projects_default_cli_type"} {
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Fatalf("index %s not recreated after rebuild", idx)
			}
		}

		// Marker set → a second run is a no-op.
		migrateAllowDshCLIType(db)
		if _, err := db.Exec(`INSERT INTO sessions(name, path, cli_type) VALUES ('d2', '/d2', 'dsh')`); err != nil {
			t.Fatalf("second run should be a no-op and still admit 'dsh': %v", err)
		}
	})

	t.Run("migrate wiring", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)

		// Start from the shipped schema with 'dsh' stripped back out, i.e. an
		// existing DB created before this migration.
		legacy := strings.ReplaceAll(Schema, ",'dsh'", "")
		if _, err := db.Exec(legacy); err != nil {
			t.Fatalf("apply legacy schema: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO projects (id, name, default_cli_type) VALUES (1, 'seed', 'claude')`); err != nil {
			t.Fatal(err)
		}
		insertSession := `INSERT INTO sessions(title, path, cli_type, project_id, owner_type, owner_id) VALUES ('x', '/x', 'dsh', 1, 'user', 1)`
		if _, err := db.Exec(insertSession); err == nil {
			t.Fatal("expected legacy schema to reject 'dsh' before Migrate")
		}

		Migrate(db)

		if _, err := db.Exec(insertSession); err != nil {
			t.Fatalf("Migrate should widen sessions.cli_type for 'dsh': %v", err)
		}
		if _, err := db.Exec(`INSERT INTO projects(name, default_cli_type) VALUES ('p', 'dsh')`); err != nil {
			t.Fatalf("Migrate should widen projects.default_cli_type for 'dsh': %v", err)
		}
	})
}

// TestModelsDSHColumns verifies migrateModels retrofits the DSH model-window
// columns onto an existing models table and that they round-trip.
func TestModelsDSHColumns(t *testing.T) {
	original := Driver
	defer func() { Driver = original }()
	Driver = "sqlite"

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// Pre-DSH models table, with one legacy row.
	_, err = db.Exec(`
		CREATE TABLE models (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type   TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
			owner_id     INTEGER NOT NULL DEFAULT 0,
			name         TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			enabled      INTEGER NOT NULL DEFAULT 1,
			source       TEXT NOT NULL DEFAULT 'manual',
			created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(owner_type, owner_id, name)
		);
		INSERT INTO models (owner_type, owner_id, name) VALUES ('user', 0, 'legacy');
	`)
	if err != nil {
		t.Fatal(err)
	}

	migrateModels(db)

	for _, col := range []string{"context_window", "max_output_tokens", "api"} {
		ok, err := columnExists(db, "models", col)
		if err != nil {
			t.Fatalf("check models.%s: %v", col, err)
		}
		if !ok {
			t.Fatalf("models.%s missing after migrateModels", col)
		}
	}

	_, err = db.Exec(`INSERT INTO models (owner_type, owner_id, name, context_window, max_output_tokens, api)
		VALUES ('user',1,'glm-5.1',128000,8192,'anthropic-messages')`)
	if err != nil {
		t.Fatalf("model fields rejected: %v", err)
	}

	var (
		contextWindow sql.NullInt64
		maxOutput     sql.NullInt64
		api           sql.NullString
	)
	if err := db.QueryRow(`SELECT context_window, max_output_tokens, api FROM models WHERE name='glm-5.1'`).
		Scan(&contextWindow, &maxOutput, &api); err != nil {
		t.Fatal(err)
	}
	if !contextWindow.Valid || contextWindow.Int64 != 128000 {
		t.Fatalf("context_window = %+v", contextWindow)
	}
	if !maxOutput.Valid || maxOutput.Int64 != 8192 {
		t.Fatalf("max_output_tokens = %+v", maxOutput)
	}
	if !api.Valid || api.String != "anthropic-messages" {
		t.Fatalf("api = %+v", api)
	}

	// The legacy row's new columns are NULL, not a fabricated default.
	if err := db.QueryRow(`SELECT context_window, max_output_tokens, api FROM models WHERE name='legacy'`).
		Scan(&contextWindow, &maxOutput, &api); err != nil {
		t.Fatal(err)
	}
	if contextWindow.Valid || maxOutput.Valid || api.Valid {
		t.Fatalf("legacy row should have NULL DSH fields, got %+v %+v %+v", contextWindow, maxOutput, api)
	}
}
