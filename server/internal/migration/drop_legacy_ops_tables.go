package migration

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// MigrateDropLegacyOpsTables removes the retired publishing-ops schema from
// existing databases in one idempotent step: the five legacy ops_* tables and
// the im_bot_chats.ops_bot_id binding column. No data is migrated (hard delete).
//
// Fresh installs no longer create any of these objects, so every statement is
// guarded (DROP TABLE IF EXISTS / existence probe) and a fresh DB is a no-op.
// Driver-aware: SQLite and PostgreSQL both support ALTER TABLE DROP COLUMN;
// SQLite uses a probe first, PostgreSQL uses DROP COLUMN IF EXISTS.
//
// Idempotent: the schema_migrations key 'drop_legacy_ops_tables_v1' prevents re-execution.
func MigrateDropLegacyOpsTables(ctx context.Context, raw *sql.DB) error {
	db := store.Wrap(raw)

	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		key TEXT PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}
	var dummy string
	err := db.QueryRowContext(ctx, `SELECT key FROM schema_migrations WHERE key = ?`,
		"drop_legacy_ops_tables_v1").Scan(&dummy)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return fmt.Errorf("check migration marker: %w", err)
	}

	// Child tables before the parent (FK order). IF EXISTS keeps this safe on
	// fresh installs, whose schema no longer creates them.
	for _, table := range []string{
		"ops_publish_records",
		"ops_metrics_daily",
		"ops_engagements",
		"ops_browser_sessions",
		"ops_bots",
	} {
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			return fmt.Errorf("drop table %s: %w", table, err)
		}
	}

	if store.Driver == "postgres" {
		if _, err := raw.ExecContext(ctx,
			`ALTER TABLE im_bot_chats DROP COLUMN IF EXISTS ops_bot_id`); err != nil {
			return fmt.Errorf("drop im_bot_chats.ops_bot_id (pg): %w", err)
		}
	} else {
		exists, err := columnExistsP7(raw, "im_bot_chats", "ops_bot_id")
		if err != nil {
			return fmt.Errorf("check im_bot_chats.ops_bot_id: %w", err)
		}
		if exists {
			if _, err := raw.ExecContext(ctx,
				`ALTER TABLE im_bot_chats DROP COLUMN ops_bot_id`); err != nil {
				return fmt.Errorf("drop im_bot_chats.ops_bot_id (sqlite): %w", err)
			}
		}
	}

	if _, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations (key) VALUES (?)`,
		"drop_legacy_ops_tables_v1"); err != nil {
		return fmt.Errorf("mark migration: %w", err)
	}

	slog.Info("drop_legacy_ops_tables_v1 migration applied", "driver", store.Driver)
	return nil
}
