package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// StartTaskAutomation starts the Bot task lifecycle manager:
//   - subscribes to agent_done/agent_failed events and writes the real outcome
//     (task status, run finish state, output, error, tokens, cost) back to the
//     owning Bot task and active BotRun;
//   - periodically auto-starts queued Agent tasks created by Bot/automation
//     sources so tasks created from the main conversation run without manual
//     clicks. Manual UI tasks and Terminal tasks stay manual.
//
// Safe to call once per server; subsequent calls are no-ops.
func (s *BotService) StartTaskAutomation(ctx context.Context, bus *event.Bus) {
	s.taskAutoOnce.Do(func() {
		go func() {
			var ch chan event.OutputEvent
			if bus != nil {
				ch = bus.Subscribe()
			}
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					if ch != nil {
						bus.Unsubscribe(ch)
					}
					return
				case ev, ok := <-ch:
					if !ok {
						ch = nil
						continue
					}
					if ev.Type != event.EventAgentDone && ev.Type != event.EventAgentFailed {
						continue
					}
					c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					s.HandleTaskAgentOutcome(c, ev)
					cancel()
				case <-ticker.C:
					c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					if _, err := s.AutoStartQueuedAgentTasks(c); err != nil {
						slog.Warn("bot task manager: auto-start queued tasks failed", "error", err)
					}
					cancel()
				}
			}
		}()
	})
}

// AutoStartQueuedAgentTasks starts queued Agent tasks created by Bot or
// automation sources (workspace present, Bot active). It returns how many
// tasks were started.
func (s *BotService) AutoStartQueuedAgentTasks(ctx context.Context) (int, error) {
	if s.deliverer == nil || s.db == nil {
		return 0, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.bot_id, t.owner_type, t.owner_id
		FROM bot_tasks t
		JOIN bots b ON b.id = t.bot_id
		WHERE t.task_type = ?
		  AND t.status = ?
		  AND t.workspace_id IS NOT NULL
		  AND t.source IN (?, ?)
		  AND b.status = ?
		ORDER BY t.created_at ASC
		LIMIT 10`,
		BotTaskTypeAgent, BotTaskStatusQueued, BotTaskSourceBot, BotTaskSourceAutomation, BotStatusActive)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		taskID, botID int64
		ownerType     string
		ownerID       int64
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.taskID, &c.botID, &c.ownerType, &c.ownerID); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	started := 0
	for _, c := range candidates {
		_, _, serr := s.StartBotTask(ctx, OwnerRef{Type: c.ownerType, ID: c.ownerID}, c.botID, c.taskID)
		switch {
		case serr == nil:
			started++
		case errors.Is(serr, ErrBotTaskAlreadyRunning),
			errors.Is(serr, ErrBotKillSwitchEnabled),
			errors.Is(serr, ErrBotPolicyBotInactive),
			errors.Is(serr, ErrBotTaskArchived):
			// Expected races/policy blocks — not errors worth logging.
		default:
			slog.Warn("bot task manager: auto-start task failed",
				"task_id", c.taskID, "bot_id", c.botID, "error", serr)
		}
	}
	return started, nil
}

// HandleTaskAgentOutcome writes an agent turn completion/failure back to the
// Bot task + active BotRun owned by the event's workspace.
func (s *BotService) HandleTaskAgentOutcome(ctx context.Context, ev event.OutputEvent) {
	if ev.Type != event.EventAgentDone && ev.Type != event.EventAgentFailed {
		return
	}
	if ev.WorkspaceId <= 0 || s.q == nil {
		return
	}
	wsRef := sql.NullInt64{Int64: ev.WorkspaceId, Valid: true}
	task, err := s.q.GetBotTaskByWorkspace(ctx, wsRef)
	if err != nil || task.TaskType != BotTaskTypeAgent {
		return
	}
	// A stopped task must not be overwritten by a late agent outcome from the
	// cancelled session.
	if task.Status == BotTaskStatusCancelled {
		return
	}
	previousStatus := task.Status
	toolStatus, toolReported := taskResultReportedByTool(task)
	status := BotTaskStatusDone
	runStatus := BotRunStatusDone
	errMsg := ""
	if ev.Type == event.EventAgentFailed {
		status = BotTaskStatusFailed
		runStatus = BotRunStatusFailed
		errMsg = strings.TrimSpace(ev.Content)
		if errMsg == "" {
			errMsg = "agent task failed"
		}
	}
	output := strings.TrimSpace(ev.Content)
	if len(output) > 4000 {
		output = output[:4000]
	}
	alreadyReported := toolReported && toolStatus == status && previousStatus == status
	if task.Status != BotTaskStatusArchived {
		updated, uerr := s.q.UpdateBotTaskStatusIfActive(ctx, store.UpdateBotTaskStatusIfActiveParams{
			Status: status, ID: task.ID,
		})
		switch {
		case uerr == nil:
			task = updated
			_ = s.q.TouchBotTask(ctx, task.ID)
		case errors.Is(uerr, sql.ErrNoRows):
			// The task was cancelled/archived between the read and the write.
			if fresh, ferr := s.q.GetBotTask(ctx, task.ID); ferr == nil && fresh.Status == BotTaskStatusCancelled {
				return
			}
		default:
			slog.Warn("bot task manager: update task status failed", "task_id", task.ID, "error", uerr)
		}
	}

	// Find the active run for this task (linked run first, then newest non-terminal).
	var active *store.BotRun
	if task.BotRunID.Valid {
		if r, rerr := s.q.GetBotRun(ctx, task.BotRunID.Int64); rerr == nil && !IsTerminalBotRunStatus(r.Status) {
			active = &r
		}
	}
	if active == nil {
		runs, rerr := s.q.ListBotRunsByBotAndTask(ctx, store.ListBotRunsByBotAndTaskParams{
			BotID:  task.BotID,
			TaskID: sql.NullInt64{Int64: task.ID, Valid: true},
		})
		if rerr == nil {
			for i := range runs {
				if !IsTerminalBotRunStatus(runs[i].Status) {
					active = &runs[i]
					break
				}
			}
		}
	}
	var outcomeRunID sql.NullInt64
	if active != nil {
		outcomeRunID = sql.NullInt64{Int64: active.ID, Valid: true}
		if _, ferr := s.q.FinishActiveBotRun(ctx, store.FinishActiveBotRunParams{
			Status:              runStatus,
			OutputSummary:       output,
			Error:               errMsg,
			CostUsd:             ev.CostUsd,
			InputTokens:         int64(ev.InputTokens),
			OutputTokens:        int64(ev.OutputTokens),
			CacheCreationTokens: int64(ev.CacheCreationTokens),
			CacheReadTokens:     int64(ev.CacheReadTokens),
			ID:                  active.ID,
		}); ferr != nil && !errors.Is(ferr, sql.ErrNoRows) {
			slog.Warn("bot task manager: finish run failed", "run_id", active.ID, "error", ferr)
		}
	} else if task.BotRunID.Valid {
		outcomeRunID = task.BotRunID
	}
	if fresh, ferr := s.q.GetBotTask(ctx, task.ID); ferr == nil {
		if fresh.Status == BotTaskStatusCancelled {
			return
		}
		task = fresh
	}
	recordedOutcome := false
	if !alreadyReported {
		s.recordTaskStatusMessage(ctx, task, previousStatus, status, outcomeRunID.Int64)
		recordedOutcome = s.recordTaskOutcomeResult(ctx, task, outcomeRunID, status, output, errMsg, eventTurnRef(ev))
	}
	alreadyReported = alreadyReported || (previousStatus == status && !recordedOutcome)
	bot, berr := s.q.GetBot(ctx, task.BotID)
	if !alreadyReported && s.notifier != nil && berr == nil {
		owner := OwnerRef{Type: task.OwnerType, ID: task.OwnerID}
		eventKind := "result_done"
		if status == BotTaskStatusFailed {
			eventKind = "result_failed"
		}
		if outcomeNotifier, ok := s.notifier.(botTaskOutcomeNotifier); ok {
			outcomeNotifier.NotifyBotTaskOutcome(ctx, owner, bot, task, eventKind, ev.Content, eventTurnRef(ev))
		} else {
			s.notifier.NotifyBotTaskProgress(ctx, owner, bot, task, "status_changed")
		}
	}
	if !alreadyReported && berr == nil {
		// Non-IM tasks get the terminal result delivered into the main
		// conversation as well (IM-origin tasks keep their existing #46 path
		// through the notifier so the main conversation stays the only IM
		// speaker).
		if _, hasOrigin := taskIMOrigin(task); !hasOrigin {
			summary := output
			if strings.TrimSpace(summary) == "" && status == BotTaskStatusFailed {
				summary = errMsg
			}
			if derr := s.deliverTaskResultToMain(ctx, OwnerRef{Type: task.OwnerType, ID: task.OwnerID}, bot, task, status, summary); derr != nil {
				slog.Warn("bot task manager: deliver result to main failed", "task_id", task.ID, "error", derr)
			}
		}
	}
}
