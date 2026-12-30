package store_test

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
	_ "modernc.org/sqlite"
)

func openSchemaOnly(t *testing.T, drv string) *sql.DB {
	t.Helper()
	var db *sql.DB
	var schema string
	switch drv {
	case pgtest.DriverSQLite:
		var err error
		db, err = sql.Open("sqlite", ":memory:?_journal_mode=WAL&_busy_timeout=5000")
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		store.Driver = "sqlite"
		schema = store.Schema
	case pgtest.DriverPostgres:
		dsn := pgtest.NewSchemaDSN(t)
		var err error
		db, err = sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("open pgx: %v", err)
		}
		store.Driver = "postgres"
		schema = store.SchemaPostgres
	default:
		t.Fatalf("unknown driver %q", drv)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("apply %s schema: %v", drv, err)
	}
	return db
}

func mustExec(t *testing.T, w *store.DB, ctx context.Context, q string, args ...any) {
	t.Helper()
	if _, err := w.ExecContext(ctx, q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func mustScan(t *testing.T, w *store.DB, ctx context.Context, q string, args []any, dest ...any) {
	t.Helper()
	if err := w.QueryRowContext(ctx, q, args...).Scan(dest...); err != nil {
		t.Fatalf("scan %q: %v", q, err)
	}
}
