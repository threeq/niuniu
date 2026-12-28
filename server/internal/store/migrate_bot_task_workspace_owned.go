package store

import (
	"context"
	"database/sql"
	"log/slog"
	"time"
)

const botTaskWorkspaceOwnedBackfillKey = "bot_task_workspace_owned_backfill_v1"

// migrateBotTaskWorkspaceOwned backfills workspace_owned=1 on historical tasks
// whose workspace was auto-provisioned by CreateBotTask (task #48). A workspace
// is only claimed when it is issue-less, not any Bot's main workspace, named
// exactly like the task, and created at the same moment as the task. Manually
// linked/shared workspaces keep workspace_owned=0 so deleting a task never
// destroys user-owned work. Runs once per database; idempotent on re-run.
func migrateBotTaskWorkspaceOwned(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, botTaskWorkspaceOwnedBackfillKey) {
		return
	}
	ctx := context.Background()

	type candidate struct {
		taskID    int64
		title     string
		wsName    string
		wsCreated time.Time
		taskAt    time.Time
	}
	rows, err := w.QueryContext(ctx, `
		SELECT t.id, t.title, w.name, w.created_at, t.created_at
		FROM bot_tasks t
		JOIN workspaces w ON w.id = t.workspace_id
		WHERE t.workspace_owned = 0
		  AND w.issue_id IS NULL
		  AND NOT EXISTS (SELECT 1 FROM bots b WHERE b.main_workspace_id = w.id)`)
	if err != nil {
		slog.Warn("migrateBotTaskWorkspaceOwned: load candidates failed", "error", err)
		return
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.taskID, &c.title, &c.wsName, &c.wsCreated, &c.taskAt); err != nil {
			slog.Warn("migrateBotTaskWorkspaceOwned: scan candidate failed", "error", err)
			continue
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		slog.Warn("migrateBotTaskWorkspaceOwned: iterate candidates failed", "error", err)
		return
	}
	_ = rows.Close()

	updated := 0
	failed := 0
	for _, c := range candidates {
		if c.title == "" || c.wsName != c.title {
			continue
		}
		delta := c.wsCreated.Sub(c.taskAt)
		if delta < 0 {
			delta = -delta
		}
		if delta > 5*time.Minute {
			continue
		}
		if _, err := w.ExecContext(ctx,
			`UPDATE bot_tasks SET workspace_owned = 1 WHERE id = ?`, c.taskID); err != nil {
			failed++
			slog.Warn("migrateBotTaskWorkspaceOwned: update task failed", "task", c.taskID, "error", err)
			continue
		}
		updated++
	}
	if failed > 0 {
		return
	}
	markMigration(w, botTaskWorkspaceOwnedBackfillKey)
	slog.Info("migrateBotTaskWorkspaceOwned: backfill complete",
		"scanned", len(candidates), "updated", updated)
}
