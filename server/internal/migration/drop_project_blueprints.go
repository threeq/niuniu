package migration

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// MigrateDropProjectBlueprints removes the retired project-template tables.
// Project creation now attaches scenes directly via project_default_scenes,
// which is intentionally left untouched.
//
// Fresh installs no longer create these tables, so every statement is guarded
// (DROP TABLE IF EXISTS) and a fresh DB is a no-op.
//
// Idempotent: the schema_migrations key 'drop_project_blueprints_v1' prevents
// re-execution.
func MigrateDropProjectBlueprints(ctx context.Context, raw *sql.DB) error {
	db := store.Wrap(raw)

	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		key TEXT PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}
	var dummy string
	err := db.QueryRowContext(ctx, `SELECT key FROM schema_migrations WHERE key = ?`,
		"drop_project_blueprints_v1").Scan(&dummy)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return fmt.Errorf("check migration marker: %w", err)
	}

	// Child table before its parent (FK order).
	for _, table := range []string{"default_project_blueprints", "project_blueprints"} {
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			return fmt.Errorf("drop table %s: %w", table, err)
		}
	}

	if _, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations (key) VALUES (?)`,
		"drop_project_blueprints_v1"); err != nil {
		return fmt.Errorf("mark migration: %w", err)
	}

	slog.Info("drop_project_blueprints_v1 migration applied", "driver", store.Driver)
	return nil
}
