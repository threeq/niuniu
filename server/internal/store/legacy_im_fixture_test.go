package store_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// createLegacyIMTables recreates the retired project-level IM tables with their
// pre-task-#44 shape so upgrade tests can seed legacy rows before store.Migrate
// maps and drops them.
func createLegacyIMTables(t *testing.T, w *store.DB, drv string) {
	t.Helper()
	intPK := "INTEGER PRIMARY KEY AUTOINCREMENT"
	intType := "INTEGER"
	if drv == pgtest.DriverPostgres {
		intPK = "BIGSERIAL PRIMARY KEY"
		intType = "BIGINT"
	}
	ctx := context.Background()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS im_bot_chats (
			id              ` + intPK + `,
			channel_id      ` + intType + ` NOT NULL,
			project_id      ` + intType + `,
			chat_ext_id     TEXT NOT NULL,
			chat_name       TEXT NOT NULL DEFAULT '',
			bind_mode       TEXT NOT NULL DEFAULT 'project',
			agent_mode      TEXT NOT NULL DEFAULT 'command',
			intake_mode     TEXT NOT NULL DEFAULT 'respond',
			pinned_issue_id ` + intType + `,
			active_issue_id ` + intType + `,
			status          TEXT NOT NULL DEFAULT 'pending',
			paired_by       ` + intType + `,
			allowlist       TEXT NOT NULL DEFAULT '[]',
			created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(channel_id, chat_ext_id)
		)`,
		`CREATE TABLE IF NOT EXISTS im_bot_threads (
			id            ` + intPK + `,
			chat_id       ` + intType + ` NOT NULL,
			thread_ext_id TEXT NOT NULL,
			issue_id      ` + intType + ` NOT NULL,
			workspace_id  ` + intType + ` NOT NULL,
			created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(chat_id, thread_ext_id)
		)`,
		`CREATE TABLE IF NOT EXISTS im_bot_chat_messages (
			id            ` + intPK + `,
			chat_id       ` + intType + ` NOT NULL,
			actor_ext_id  TEXT NOT NULL DEFAULT '',
			actor_name    TEXT NOT NULL DEFAULT '',
			text          TEXT NOT NULL DEFAULT '',
			addressed     INTEGER NOT NULL DEFAULT 0,
			attachments   TEXT NOT NULL DEFAULT '[]',
			analyzed_at   TIMESTAMP,
			created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
	} {
		mustExec(t, w, ctx, ddl)
	}
}

func legacyTableExists(t *testing.T, db *sql.DB, drv, table string) bool {
	t.Helper()
	var n int
	var err error
	if drv == pgtest.DriverPostgres {
		err = db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables
			WHERE table_schema = ANY(current_schemas(false)) AND table_name = $1`, table).Scan(&n)
	} else {
		err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n)
	}
	if err != nil {
		t.Fatalf("probe table %s: %v", table, err)
	}
	return n > 0
}
