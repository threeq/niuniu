package migration

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// MigrateDropHarnessAndFloor removes the retired engineering-standards (harness)
// and project floor-gate schema from existing databases in one idempotent step:
//
//   - tables: harness_checks, harness_specs, and the legacy column_gate_specs
//   - columns: projects.floor_command, projects.floor_timeout_sec
//   - scene_asset_imports rows recorded for the removed harness_spec asset kind
//
// Fresh installs no longer create any of these objects, so every statement is
// guarded and a fresh DB is a no-op.
//
// Idempotent: the schema_migrations key 'drop_harness_floor_v1' prevents
// re-execution. Driver-aware (SQLite / PostgreSQL).
func MigrateDropHarnessAndFloor(ctx context.Context, raw *sql.DB) error {
	db := store.Wrap(raw)

	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		key TEXT PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}
	var dummy string
	err := db.QueryRowContext(ctx, `SELECT key FROM schema_migrations WHERE key = ?`,
		"drop_harness_floor_v1").Scan(&dummy)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return fmt.Errorf("check migration marker: %w", err)
	}

	// Drop child tables before the parent (FK order). IF EXISTS keeps this safe
	// on fresh installs, whose schema no longer creates them.
	drops := []string{"harness_checks", "harness_specs", "column_gate_specs"}
	if store.Driver == "postgres" {
		for _, tbl := range drops {
			if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+tbl+" CASCADE"); err != nil {
				return fmt.Errorf("drop table %s: %w", tbl, err)
			}
		}
		for _, col := range []string{"floor_command", "floor_timeout_sec"} {
			if _, err := db.ExecContext(ctx,
				`ALTER TABLE projects DROP COLUMN IF EXISTS `+col); err != nil {
				return fmt.Errorf("drop projects.%s: %w", col, err)
			}
		}
	} else {
		for _, tbl := range drops {
			if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+tbl); err != nil {
				return fmt.Errorf("drop table %s: %w", tbl, err)
			}
		}
		for _, col := range []string{"floor_command", "floor_timeout_sec"} {
			ok, err := migrationColumnExists(ctx, raw, "projects", col)
			if err != nil {
				return fmt.Errorf("check projects.%s: %w", col, err)
			}
			if !ok {
				continue
			}
			if _, err := db.ExecContext(ctx,
				`ALTER TABLE projects DROP COLUMN `+col); err != nil {
				return fmt.Errorf("drop projects.%s: %w", col, err)
			}
		}
	}

	if ok, err := migrationTableExists(ctx, raw, "scene_asset_imports"); err != nil {
		return fmt.Errorf("check scene_asset_imports: %w", err)
	} else if ok {
		if _, err := db.ExecContext(ctx,
			`DELETE FROM scene_asset_imports WHERE asset_kind = ?`, "harness_spec"); err != nil {
			return fmt.Errorf("delete harness_spec scene asset imports: %w", err)
		}
	}

	if _, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations (key) VALUES (?)`,
		"drop_harness_floor_v1"); err != nil {
		return fmt.Errorf("mark migration: %w", err)
	}

	slog.Info("drop_harness_floor_v1 migration applied", "driver", store.Driver)
	return nil
}

func migrationColumnExists(ctx context.Context, db *sql.DB, table, col string) (bool, error) {
	var n int
	var err error
	if store.Driver == "postgres" {
		err = db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema = ANY(current_schemas(false)) AND table_name = $1 AND column_name = $2`,
			table, col).Scan(&n)
	} else {
		err = db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('`+table+`') WHERE name = ?`, col).Scan(&n)
	}
	return n > 0, err
}

func migrationTableExists(ctx context.Context, db *sql.DB, table string) (bool, error) {
	var n int
	var err error
	if store.Driver == "postgres" {
		err = db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM information_schema.tables
			WHERE table_schema = ANY(current_schemas(false)) AND table_name = $1`, table).Scan(&n)
	} else {
		err = db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n)
	}
	return n > 0, err
}
