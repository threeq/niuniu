package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// StartBotTask launches the Agent execution chain for a formal Agent task:
// creates a BotRun, moves both run and task to running, and delivers the task
// title/description/instructions to the task's own workspace agent session.
// Terminal tasks are manual-only and are rejected by design.
func (s *BotService) StartBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) (store.BotTask, store.BotRun, error) {
	s.taskStartMu.Lock()
	defer s.taskStartMu.Unlock()
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	if task.TaskType != BotTaskTypeAgent {
		return store.BotTask{}, store.BotRun{}, ErrBotTerminalAgentDisabled
	}
	if task.Status == BotTaskStatusArchived {
		return store.BotTask{}, store.BotRun{}, ErrBotTaskArchived
	}
	// DAG guard (task #54): never start a task whose dependencies are not yet
	// satisfied. A queued task is parked in blocked until the scheduler (or a
	// dependency update/retry) makes it ready.
	if task.TaskType == BotTaskTypeAgent {
		deps, derr := s.q.ListBotTaskDependenciesByTask(ctx, taskID)
		if derr != nil {
			return store.BotTask{}, store.BotRun{}, derr
		}
		if len(deps) > 0 {
			allTasks, terr := s.q.ListBotTasksByBot(ctx, bot.ID)
			if terr != nil {
				return store.BotTask{}, store.BotRun{}, terr
			}
			state := evaluateTaskDependencies(deps, taskStatusMap(allTasks))
			if !state.Satisfied {
				if task.Status == BotTaskStatusQueued {
					if updated, changed, uerr := s.transitionTaskStatusIfIn(ctx, task, []string{BotTaskStatusQueued, BotTaskStatusBlocked}, BotTaskStatusBlocked); uerr == nil && changed {
						s.recordTaskStatusMessage(ctx, updated, BotTaskStatusQueued, BotTaskStatusBlocked, 0)
						task = updated
					}
				}
				return task, store.BotRun{}, ErrBotTaskDependenciesUnsatisfied
			}
		}
	}
	if !task.WorkspaceID.Valid {
		return store.BotTask{}, store.BotRun{}, ErrBotInvalidWorkspace
	}
	ws, err := s.getWorkspaceForOwner(ctx, owner, task.WorkspaceID.Int64)
	if err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	if bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 == ws.ID {
		return store.BotTask{}, store.BotRun{}, ErrBotMainWorkspaceUsed
	}
	if err := s.validateTaskWorkspace(ctx, owner, ws, task.ProjectID); err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	if s.deliverer == nil {
		return store.BotTask{}, store.BotRun{}, ErrBotTaskStartUnavailable
	}

	runs, err := s.q.ListBotRunsByBotAndTask(ctx, store.ListBotRunsByBotAndTaskParams{
		BotID:  bot.ID,
		TaskID: sql.NullInt64{Int64: taskID, Valid: true},
	})
	if err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	for _, r := range runs {
		if !IsTerminalBotRunStatus(r.Status) {
			return store.BotTask{}, store.BotRun{}, ErrBotTaskAlreadyRunning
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
	run, err := s.CreateBotRun(ctx, CreateBotRunInput{
		Owner:        owner,
		BotID:        bot.ID,
		TaskID:       &taskID,
		TriggerType:  triggerType,
		TriggerRef:   triggerRef,
		InputSummary: task.Title,
	})
	if err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	run, err = s.q.StartBotRun(ctx, run.ID)
	if err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	previousStatus := task.Status
	task, err = s.q.UpdateBotTaskStatus(ctx, store.UpdateBotTaskStatusParams{
		Status: BotTaskStatusRunning,
		ID:     taskID,
	})
	if err != nil {
		return store.BotTask{}, store.BotRun{}, err
	}
	_ = s.q.TouchBotTask(ctx, taskID)

	prompt := botTaskStartPrompt(task)
	if _, _, derr := s.deliverer.Deliver(ctx, ws.ID, ws.Path, prompt, ""); derr != nil {
		errText := "start agent: " + derr.Error()
		_, _ = s.q.FinishBotRun(ctx, store.FinishBotRunParams{
			Status: BotRunStatusFailed, OutputSummary: run.OutputSummary, Error: errText,
			CostUsd: run.CostUsd, InputTokens: run.InputTokens, OutputTokens: run.OutputTokens,
			CacheCreationTokens: run.CacheCreationTokens, CacheReadTokens: run.CacheReadTokens,
			ID: run.ID,
		})
		failedTask, uerr := s.q.UpdateBotTaskStatus(ctx, store.UpdateBotTaskStatusParams{
			Status: BotTaskStatusFailed, ID: taskID,
		})
		if uerr == nil {
			task = failedTask
		}
		return task, run, fmt.Errorf("start bot task agent: %w", derr)
	}
	s.recordTaskStatusMessage(ctx, task, previousStatus, BotTaskStatusRunning, run.ID)
	return task, run, nil
}

func botTaskStartPrompt(task store.BotTask) string {
	var meta struct {
		Description  string `json:"description"`
		Instructions string `json:"instructions"`
		Prompt       string `json:"prompt"`
	}
	if raw := strings.TrimSpace(task.Metadata); raw != "" {
		_ = json.Unmarshal([]byte(raw), &meta)
	}
	var sb strings.Builder
	sb.WriteString("开始执行以下 Bot 任务，并持续工作到给出明确结果：\n\n")
	fmt.Fprintf(&sb, "任务 #%d：%s\n", task.ID, task.Title)
	if d := strings.TrimSpace(meta.Description); d != "" {
		sb.WriteString("\n描述：\n")
		sb.WriteString(d)
		sb.WriteString("\n")
	}
	if ins := strings.TrimSpace(meta.Instructions); ins != "" {
		sb.WriteString("\n要求与说明：\n")
		sb.WriteString(ins)
		sb.WriteString("\n")
	}
	if p := strings.TrimSpace(meta.Prompt); p != "" {
		sb.WriteString("\n额外提示：\n")
		sb.WriteString(p)
		sb.WriteString("\n")
	}
	if contract := TaskContractFromMetadata(task.Metadata); contract != nil {
		RenderBotTaskContract(&sb, contract)
		sb.WriteString("\n执行时可通过 bot_task_progress 汇报进度、通过 bot_task_ask_main 向主对话提问，并用 bot_task_report_result 上报结构化结果。")
	}
	sb.WriteString("\n请在当前任务 workspace 中完成任务，必要时汇报进度与最终结果。")
	return sb.String()
}
