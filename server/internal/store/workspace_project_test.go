package store_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestGetProjectIDForWorkspace covers the workspace -> project resolution on
// both SQLite and PostgreSQL: the issue -> column -> project chain wins when
// present, Bot task workspaces (issue_id NULL) fall back to bot_tasks.project_id,
// and workspaces with no linked project keep returning sql.ErrNoRows.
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
		colA := insert(`INSERT INTO columns (project_id, name, position) VALUES (?, 'Todo', 0) RETURNING id`, projectA)
		issueA := insert(`INSERT INTO issues (column_id, title) VALUES (?, 'issue-A') RETURNING id`, colA)

		newWorkspace := func(issueID any) int64 {
			t.Helper()
			return insert(`INSERT INTO workspaces (issue_id, name, path, owner_type, owner_id) VALUES (?, 'ws', '/tmp/ws', 'user', 1) RETURNING id`, issueID)
		}
		newBotTask := func(botID int64, projectID any, workspaceID int64) int64 {
			t.Helper()
			return insert(`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
				VALUES (?, 'user', 1, ?, ?, 'agent', 't', 'queued', 'user') RETURNING id`, botID, projectID, workspaceID)
		}

		bot := insert(`INSERT INTO bots (owner_type, owner_id, name) VALUES ('user', 1, 'b') RETURNING id`)

		issueWS := newWorkspace(issueA) // issue -> column -> project A
		botWS := newWorkspace(nil)      // Bot task workspace bound to project B
		newBotTask(bot, projectB, botWS)
		botNoProjectWS := newWorkspace(nil) // unbound terminal task workspace
		newBotTask(bot, nil, botNoProjectWS)
		plainWS := newWorkspace(nil)       // ordinary workspace with no project
		issueBotWS := newWorkspace(issueA) // issue wins over bot_tasks.project_id
		newBotTask(bot, projectB, issueBotWS)

		cases := []struct {
			name string
			wsID int64
			want int64
		}{
			{name: "issue workspace", wsID: issueWS, want: projectA},
			{name: "bot task workspace with project", wsID: botWS, want: projectB},
			{name: "issue workspace with conflicting bot task", wsID: issueBotWS, want: projectA},
		}
		for _, tc := range cases {
			got, err := q.GetProjectIDForWorkspace(ctx, tc.wsID)
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.name, err)
			}
			if got != tc.want {
				t.Fatalf("%s: project = %d, want %d", tc.name, got, tc.want)
			}
		}

		noProjectCases := []struct {
			name string
			wsID int64
		}{
			{name: "bot task workspace without project", wsID: botNoProjectWS},
			{name: "plain workspace", wsID: plainWS},
			{name: "missing workspace", wsID: 999999},
		}
		for _, tc := range noProjectCases {
			got, err := q.GetProjectIDForWorkspace(ctx, tc.wsID)
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("%s: err = %v (project=%d), want sql.ErrNoRows", tc.name, err, got)
			}
		}
	})
}
