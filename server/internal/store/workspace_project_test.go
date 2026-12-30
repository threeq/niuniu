package store_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestGetProjectIDForWorkspace covers the legacy staging workspace->project
// lookup backed by sessions.project_id on both SQLite and PostgreSQL.
func TestGetProjectIDForWorkspace(t *testing.T) {
	pgtest.ForEachDriver(t, func(t *testing.T, drv string) {
		raw, q := pgtest.SetupDBForDriver(t, drv)
		w := store.Wrap(raw)
		ctx := context.Background()

		insert := func(query string, args ...any) int64 {
			t.Helper()
			var id int64
			if err := w.QueryRowContext(ctx, query, args...).Scan(&id); err != nil {
				t.Fatalf("seed %q: %v", query, err)
			}
			return id
		}

		projectA := insert(`INSERT INTO projects (name, owner_type, owner_id) VALUES ('pA', 'user', 1) RETURNING id`)
		projectB := insert(`INSERT INTO projects (name, owner_type, owner_id) VALUES ('pB', 'user', 1) RETURNING id`)
		bot := insert(`INSERT INTO bots (owner_type, owner_id, name) VALUES ('user', 1, 'b') RETURNING id`)

		plainProject := insert(`INSERT INTO sessions (title, path, kind, project_id, owner_type, owner_id) VALUES ('plain', '/tmp/ws', 'agent', ?, 'user', 1) RETURNING id`, projectA)
		botProject := insert(`INSERT INTO sessions (title, path, kind, project_id, bot_id, owner_type, owner_id) VALUES ('bot', '/tmp/ws', 'agent', ?, ?, 'user', 1) RETURNING id`, projectB, bot)
		botNoProject := insert(`INSERT INTO sessions (title, path, kind, bot_id, owner_type, owner_id, status) VALUES ('term', '', 'terminal', ?, 'user', 1, 'queued') RETURNING id`, bot)

		cases := []struct {
			name string
			id   int64
			want int64
		}{
			{name: "project session", id: plainProject, want: projectA},
			{name: "bot task session with project", id: botProject, want: projectB},
		}
		for _, tc := range cases {
			got, err := q.GetSessionProjectIDValue(ctx, tc.id)
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.name, err)
			}
			if got != tc.want {
				t.Fatalf("%s: project = %d, want %d", tc.name, got, tc.want)
			}
		}

		for _, tc := range []struct {
			name string
			id   int64
		}{
			{name: "bot session without project", id: botNoProject},
			{name: "missing session", id: 999999},
		} {
			got, err := q.GetSessionProjectIDValue(ctx, tc.id)
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("%s: err = %v (project=%d), want sql.ErrNoRows", tc.name, err, got)
			}
		}
	})
}
