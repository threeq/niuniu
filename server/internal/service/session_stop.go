package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// botTaskStopReason is written to the active run's error field when a task is
// stopped by the user or the Bot main conversation.
const botTaskStopReason = "stopped by user"

// BotTaskStopResult reports the outcome of stopping a task. Stopped is true
// when the call transitioned the task/run to a stopped state; cancelled runs
// counts active BotRuns finished as cancelled.
type BotTaskStopResult struct {
	Task          store.Session
	Stopped       bool
	CancelledRuns int
}

// StopBotTask stops the current execution of a task owned by the Bot.
//
// Behaviour:
//   - running / waiting_human (or any task with non-terminal runs): marks the
//     task cancelled, finishes active runs as cancelled, and stops the task
//     workspace's live agent/terminal session;
//   - queued: marks the task cancelled so the task manager will not auto-start
//     it; no session is stopped because none is running;
//   - done / failed / archived / cancelled with no active run: idempotent
//     no-op returning the unchanged task with Stopped=false.
//
// The task's workspace is never the Bot main conversation. Late agent events
// cannot overwrite the cancelled state because outcome handlers use
// conditional updates that exclude cancelled tasks and terminal runs.
func (s *BotService) StopBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) (BotTaskStopResult, error) {
	s.taskStartMu.Lock()
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		s.taskStartMu.Unlock()
		return BotTaskStopResult{}, err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		s.taskStartMu.Unlock()
		return BotTaskStopResult{}, err
	}
	res, serr := s.stopBotTaskLocked(ctx, owner, bot, task)
	s.taskStartMu.Unlock()
	if serr == nil && res.Stopped {
		// Cancelling an upstream task may unblock (continue) or block (block)
		// downstream DAG tasks.
		s.reconcileTaskDependentsBestEffort(ctx, owner, bot, res.Task.ID)
	}
	return res, serr
}

// stopBotTaskLocked implements StopBotTask; the caller holds taskStartMu so it
// is serialized with StartBotTask and DeleteBotTask.
func (s *BotService) stopBotTaskLocked(ctx context.Context, owner OwnerRef, bot store.Bot, task store.Session) (BotTaskStopResult, error) {
	if true {
		if bot.MainSessionID.Valid && bot.MainSessionID.Int64 == task.ID {
			return BotTaskStopResult{Task: task}, ErrBotMainWorkspaceUsed
		}
		if err := s.ensureWorkspaceNotMain(ctx, task.ID); err != nil {
			return BotTaskStopResult{Task: task}, err
		}
	}

	runs, err := s.q.ListSessionRunsByBotAndSession(ctx, store.ListSessionRunsByBotAndSessionParams{
		BotID:  bot.ID,
		SessionID: task.ID,
	})
	if err != nil {
		return BotTaskStopResult{Task: task}, err
	}
	activeRuns := make([]store.SessionRun, 0, len(runs))
	for _, r := range runs {
		if !IsTerminalBotRunStatus(r.Status) {
			activeRuns = append(activeRuns, r)
		}
	}

	previousStatus := task.Status
	activeStatus := previousStatus == BotTaskStatusQueued ||
		previousStatus == BotTaskStatusRunning ||
		previousStatus == BotTaskStatusWaitingHuman ||
		previousStatus == BotTaskStatusBlocked
	if len(activeRuns) == 0 && !activeStatus {
		return BotTaskStopResult{Task: task}, nil
	}

	updated := task
	if previousStatus != BotTaskStatusArchived {
		updated, err = s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
			Status: BotTaskStatusCancelled,
			ID:     task.ID,
		})
		if err != nil {
			return BotTaskStopResult{Task: task}, err
		}
	}

	cancelledRuns := 0
	for _, r := range activeRuns {
		if _, ferr := s.q.FinishActiveSessionRun(ctx, store.FinishActiveSessionRunParams{
			Status:              BotRunStatusCancelled,
			OutputSummary:       r.OutputSummary,
			Error:               botTaskStopReason,
			CostUsd:             r.CostUsd,
			InputTokens:         r.InputTokens,
			OutputTokens:        r.OutputTokens,
			CacheCreationTokens: r.CacheCreationTokens,
			CacheReadTokens:     r.CacheReadTokens,
			ID:                  r.ID,
		}); ferr != nil {
			if errors.Is(ferr, sql.ErrNoRows) {
				continue
			}
			return BotTaskStopResult{Task: updated}, ferr
		}
		cancelledRuns++
	}

	if len(activeRuns) > 0 || previousStatus == BotTaskStatusRunning || previousStatus == BotTaskStatusWaitingHuman {
		if true {
			if s.sessionStopper == nil {
				slog.Warn("bot task stop: no workspace session stopper wired",
					"task_id", task.ID, "workspace_id", task.ID)
			} else if serr := s.sessionStopper(ctx, task.ID); serr != nil {
				slog.Warn("bot task stop: stop workspace session failed",
					"task_id", task.ID, "workspace_id", task.ID, "error", serr)
			}
		}
	}

	if previousStatus != updated.Status || cancelledRuns > 0 {
		if true {
			s.clearProcessingReactionsForWorkspace(ctx, task.ID)
		}
		_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskStop, BotAssetActorOwner,
			"task", "", nil, "task", "", 0, BotAuditOutcomeAllowed, "", map[string]any{
				"task_id": updated.ID, "previous_status": previousStatus, "status": updated.Status,
				"workspace_id": nullableBotInt64(sql.NullInt64{Int64: task.ID, Valid: task.ID > 0}), "cancelled_runs": cancelledRuns,
			})
		if previousStatus != updated.Status {
			s.recordTaskStatusMessage(ctx, updated, previousStatus, updated.Status, 0)
			if s.notifier != nil {
				s.notifier.NotifyBotTaskProgress(ctx, owner, bot, updated, "status_changed")
			}
			s.notifyTaskUsage(ctx, updated.ID)
		}
	}

	return BotTaskStopResult{
		Task:          updated,
		Stopped:       previousStatus != updated.Status || cancelledRuns > 0,
		CancelledRuns: cancelledRuns,
	}, nil
}
