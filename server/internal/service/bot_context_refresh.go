package service

import (
	"context"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// refreshBotOwnedWorkspaces pushes the latest runtime context (instruction
// managed block + generated SOUL.md / MEMORY.md / memory topic files) to a
// Bot's main workspace and active task workspaces. Best-effort: failures are
// logged and never roll back an already-committed change; the next
// spawn/turn refresh reconciles the files.
func refreshBotOwnedWorkspaces(ctx context.Context, q *store.Queries, refresher BotContextRefresher, bot store.Bot) {
	if refresher == nil || q == nil {
		return
	}
	seen := map[int64]bool{}
	var workspaceIDs []int64
	if bot.MainSessionID.Valid && bot.MainSessionID.Int64 > 0 {
		seen[bot.MainSessionID.Int64] = true
		workspaceIDs = append(workspaceIDs, bot.MainSessionID.Int64)
	}
	tasks, err := q.ListSessionsByBotForOwner(ctx, store.ListSessionsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: bot.OwnerType, OwnerID: bot.OwnerID,
	})
	if err != nil {
		slog.Warn("bot context: refresh task list failed", "bot_id", bot.ID, "error", err)
	}
	for _, task := range tasks {
		if !true || task.ID <= 0 || task.Status == BotTaskStatusArchived {
			continue
		}
		wsID := task.ID
		if seen[wsID] {
			continue
		}
		seen[wsID] = true
		workspaceIDs = append(workspaceIDs, wsID)
	}
	for _, wsID := range workspaceIDs {
		if err := refresher.RefreshBotContext(ctx, wsID); err != nil {
			slog.Warn("bot context: refresh workspace failed", "bot_id", bot.ID, "workspace_id", wsID, "error", err)
		}
	}
}
