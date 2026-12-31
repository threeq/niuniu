package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const BotAuditEventTaskContinue = "task_continue"

// ContinueBotTask re-activates a finished Agent task (done/failed/cancelled)
// with a new instruction: it creates a fresh BotRun, moves the task to
// running, records the instruction as a main->task message and delivers a
// continuation prompt (new instruction + original task description/
// requirements/contract) to the task's existing workspace. History messages,
// the workspace and the task contract are preserved.
//
// It mirrors StartBotTask's validation: same Bot/Owner, Agent task, not
// archived, dependencies satisfied, no active run, valid non-main task
// workspace, and a configured deliverer. Delivery failure rolls the task back
// to failed (same error handling as StartBotTask).
func (s *BotService) ContinueBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64, instruction string) (store.Session, store.SessionRun, store.SessionEvent, error) {
	s.taskStartMu.Lock()
	defer s.taskStartMu.Unlock()

	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	if task.Kind != BotTaskTypeAgent {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, ErrBotTerminalAgentDisabled
	}
	content := strings.TrimSpace(instruction)
	if content == "" {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, ErrBotTaskInstructionRequired
	}
	if utf8.RuneCountInString(content) > botTaskMessageMaxContentRunes {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, ErrBotTaskMessageTooLong
	}
	if task.Status == BotTaskStatusArchived {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, ErrBotTaskArchived
	}
	switch task.Status {
	case BotTaskStatusDone, BotTaskStatusFailed, BotTaskStatusCancelled:
	default:
		return task, store.SessionRun{}, store.SessionEvent{}, fmt.Errorf("%w (status: %s)", ErrBotTaskNotContinuable, task.Status)
	}

	// DAG guard: a task whose dependencies are not satisfied cannot continue.
	deps, err := s.q.ListSessionDependenciesByTask(ctx, taskID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	if len(deps) > 0 {
		allTasks, terr := s.q.ListSessionsByBot(ctx, bot.ID)
		if terr != nil {
			return store.Session{}, store.SessionRun{}, store.SessionEvent{}, terr
		}
		if state := evaluateTaskDependencies(deps, taskStatusMap(allTasks)); !state.Satisfied {
			return task, store.SessionRun{}, store.SessionEvent{}, ErrBotTaskDependenciesUnsatisfied
		}
	}

	ws, err := s.getWorkspaceForOwner(ctx, owner, task.ID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	if bot.MainSessionID.Valid && bot.MainSessionID.Int64 == ws.ID {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, ErrBotMainWorkspaceUsed
	}
	if err := s.validateTaskWorkspace(ctx, owner, ws, task.ProjectID); err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	if s.deliverer == nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, ErrBotTaskStartUnavailable
	}

	runs, err := s.q.ListSessionRunsByBotAndSession(ctx, store.ListSessionRunsByBotAndSessionParams{
		BotID:     bot.ID,
		SessionID: taskID,
	})
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	for _, r := range runs {
		if !IsTerminalBotRunStatus(r.Status) {
			return store.Session{}, store.SessionRun{}, store.SessionEvent{}, ErrBotTaskAlreadyRunning
		}
	}

	triggerType := BotTriggerBot
	triggerRef := fmt.Sprintf("task:%d", taskID)
	if origin, ok := taskIMOrigin(task); ok {
		triggerType = BotTriggerIM
		if origin.SourceRef != "" {
			triggerRef = origin.SourceRef
		} else if task.SourceRef != "" {
			triggerRef = task.SourceRef
		}
	} else if task.Source == BotTaskSourceIM && task.SourceRef != "" {
		triggerType = BotTriggerIM
		triggerRef = task.SourceRef
	}
	run, err := s.CreateSessionRun(ctx, CreateBotRunInput{
		Owner:        owner,
		BotID:        bot.ID,
		TaskID:       &taskID,
		TriggerType:  triggerType,
		TriggerRef:   triggerRef,
		InputSummary: task.Title,
	})
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	run, err = s.q.StartSessionRun(ctx, run.ID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	previousStatus := task.Status
	task, err = s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
		Status: BotTaskStatusRunning,
		ID:     taskID,
	})
	if err != nil {
		return store.Session{}, store.SessionRun{}, store.SessionEvent{}, err
	}
	_ = s.q.TouchSessionActivity(ctx, taskID)

	msg, created, err := s.createTaskMessageRecord(ctx, task, sql.NullInt64{Int64: run.ID, Valid: true},
		BotTaskMessageKindInstruction, BotTaskMessageSenderMain, content, "{}", "")
	if err != nil {
		s.failContinuedTask(ctx, taskID, run, "continue instruction: "+err.Error())
		return task, run, store.SessionEvent{}, err
	}

	upstreamContext := s.buildTaskUpstreamContext(ctx, owner, task)
	prompt := botTaskContinuePrompt(task, content, upstreamContext)
	if _, _, derr := s.deliverer.Deliver(ctx, ws.ID, ws.Path, prompt, ""); derr != nil {
		if created {
			_ = s.q.DeleteSessionEvent(ctx, msg.ID)
		}
		errText := "continue agent: " + derr.Error()
		failedTask := s.failContinuedTask(ctx, taskID, run, errText)
		if failedTask.ID > 0 {
			task = failedTask
		}
		if refreshed, gerr := s.q.GetSessionRun(ctx, run.ID); gerr == nil {
			run = refreshed
		}
		return task, run, store.SessionEvent{}, fmt.Errorf("continue bot task agent: %w", derr)
	}
	_ = s.q.MarkSessionEventDelivered(ctx, msg.ID)
	if refreshed, gerr := s.q.GetSessionEvent(ctx, msg.ID); gerr == nil {
		msg = refreshed
	}
	s.recordTaskStatusMessage(ctx, task, previousStatus, BotTaskStatusRunning, run.ID)
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskContinue, BotAssetActorBot,
		"task", "", nil, "task", "", 0, BotAuditOutcomeAllowed, "", map[string]any{
			"task_id":         task.ID,
			"run_id":          run.ID,
			"previous_status": previousStatus,
			"status":          BotTaskStatusRunning,
			"message_id":      msg.MessageID.String,
		})
	return task, run, msg, nil
}

// failContinuedTask finishes the run as failed and moves the task to failed,
// used when continuation cannot be delivered. Returns the updated task when
// the status update succeeds.
func (s *BotService) failContinuedTask(ctx context.Context, taskID int64, run store.SessionRun, errText string) store.Session {
	_, _ = s.q.FinishSessionRun(ctx, store.FinishSessionRunParams{
		Status: BotRunStatusFailed, OutputSummary: run.OutputSummary, Error: errText,
		CostUsd: run.CostUsd, InputTokens: run.InputTokens, OutputTokens: run.OutputTokens,
		CacheCreationTokens: run.CacheCreationTokens, CacheReadTokens: run.CacheReadTokens,
		ID: run.ID,
	})
	failedTask, uerr := s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
		Status: BotTaskStatusFailed, ID: taskID,
	})
	if uerr != nil {
		slog.Warn("bot task continue: mark failed after delivery error failed", "task_id", taskID, "error", uerr)
		return store.Session{}
	}
	return failedTask
}

func botTaskContinuePrompt(task store.Session, instruction, upstreamContext string) string {
	var meta struct {
		Description  string `json:"description"`
		Instructions string `json:"instructions"`
		Prompt       string `json:"prompt"`
	}
	if raw := strings.TrimSpace(task.Metadata); raw != "" {
		_ = json.Unmarshal([]byte(raw), &meta)
	}
	var sb strings.Builder
	sb.WriteString("继续执行以下已完成/已结束的 Bot 任务（保留原任务 workspace、历史消息与任务契约），并按要求处理本次新指令：\n\n")
	fmt.Fprintf(&sb, "任务 #%d：%s\n", task.ID, task.Title)
	sb.WriteString("\n本次新指令：\n")
	sb.WriteString(instruction)
	sb.WriteString("\n")
	if d := strings.TrimSpace(meta.Description); d != "" {
		sb.WriteString("\n原任务描述：\n")
		sb.WriteString(d)
		sb.WriteString("\n")
	}
	if ins := strings.TrimSpace(meta.Instructions); ins != "" {
		sb.WriteString("\n原任务要求与说明：\n")
		sb.WriteString(ins)
		sb.WriteString("\n")
	}
	if p := strings.TrimSpace(meta.Prompt); p != "" {
		sb.WriteString("\n原额外提示：\n")
		sb.WriteString(p)
		sb.WriteString("\n")
	}
	if contract := TaskContractFromMetadata(task.Metadata); contract != nil {
		RenderBotTaskContract(&sb, contract)
	}
	if upstream := strings.TrimSpace(upstreamContext); upstream != "" {
		sb.WriteString("\n上游任务结果（depends_on）：\n")
		sb.WriteString(upstream)
		sb.WriteString("\n")
	}
	sb.WriteString("\n执行时可通过 bot_task_progress 汇报进度、通过 bot_task_ask_main 向主对话提问，并用 bot_task_report_result 上报结构化结果。")
	sb.WriteString("\n请在当前任务 workspace 中完成任务，必要时汇报进度与最终结果。")
	return sb.String()
}
