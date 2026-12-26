package store_test

import (
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestBotFirstIMSchemaParity checks SQLite/PostgreSQL parity for the Bot-first
// IM tables touched by task #22 (and overall schema parity).
func TestBotFirstIMSchemaParity(t *testing.T) {
	sqliteOnly, pgOnly, differing := store.SchemaDiff(store.Schema, store.SchemaPostgres)
	if len(sqliteOnly) > 0 || len(pgOnly) > 0 {
		t.Errorf("table presence drift: sqliteOnly=%v pgOnly=%v", sqliteOnly, pgOnly)
	}
	for _, table := range []string{
		"im_bot_channels",
		"im_bot_onboarding_tokens",
		"bot_chat_bindings",
		"bot_chat_requests",
	} {
		if diff, ok := differing[table]; ok {
			t.Errorf("table %s differs between SQLite and PostgreSQL schemas:\nSQLite:\n%s\nPG:\n%s", table, diff[0], diff[1])
		}
	}
	for table, diff := range differing {
		if table == "im_bot_channels" || table == "im_bot_onboarding_tokens" || table == "bot_chat_bindings" || table == "bot_chat_requests" {
			continue
		}
		t.Errorf("unexpected table drift for %s:\nSQLite:\n%s\nPG:\n%s", table, diff[0], diff[1])
	}
	for _, schema := range []struct{ name, ddl string }{
		{"sqlite", store.Schema},
		{"postgres", store.SchemaPostgres},
	} {
		for _, col := range []string{
			"owner_actor_id",
			"status", "trigger_mode", "reply_policy",
			"external_chat_name", "external_chat_type",
			"last_message_at", "paired_by", "paired_at",
		} {
			if !strings.Contains(schema.ddl, "    "+col) {
				t.Errorf("%s schema missing column %s", schema.name, col)
			}
		}
		for _, token := range []string{
			"CREATE TABLE IF NOT EXISTS bot_chat_requests",
			"'main','task','observe','notify'",
			"approved_bot_id",
			"scope           TEXT NOT NULL DEFAULT 'project'",
			"bot_id          ",
		} {
			if !strings.Contains(schema.ddl, token) {
				t.Errorf("%s schema missing expected token %q", schema.name, token)
			}
		}
	}
}
