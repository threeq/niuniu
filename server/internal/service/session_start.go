package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	botTaskUpstreamMaxTasks         = 20
	botTaskUpstreamMaxArtifacts     = 10
	botTaskUpstreamMaxResultRunes   = 1200
	botTaskUpstreamMaxProgressRunes = 400
	botTaskUpstreamMaxTotalRunes    = 6000
	botTaskUpstreamMaxArtifactRunes = 200
)

// StartBotTask launches the Agent execution chain for a formal Agent task:
// creates a BotRun, moves both run and task to running, and delivers the task
// title/description/instructions to the task's own workspace agent session.
// Terminal tasks are manual-only and are rejected by design.
func (s *BotService) StartBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) (store.Session, store.SessionRun, error) {
	s.taskStartMu.Lock()
	defer s.taskStartMu.Unlock()
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, err
	}
	if task.Kind != BotTaskTypeAgent {
		return store.Session{}, store.SessionRun{}, ErrBotTerminalAgentDisabled
	}
	if task.Status == BotTaskStatusArchived {
		return store.Session{}, store.SessionRun{}, ErrBotTaskArchived
	}
	// DAG guard (task #54): never start a task whose dependencies are not yet
	// satisfied. A queued task is parked in blocked until the scheduler (or a
	// dependency update/retry) makes it ready.
	if task.Kind == BotTaskTypeAgent {
		deps, derr := s.q.ListSessionDependenciesByTask(ctx, taskID)
		if derr != nil {
			return store.Session{}, store.SessionRun{}, derr
		}
		if len(deps) > 0 {
			allTasks, terr := s.q.ListSessionsByBot(ctx, bot.ID)
			if terr != nil {
				return store.Session{}, store.SessionRun{}, terr
			}
			state := evaluateTaskDependencies(deps, taskStatusMap(allTasks))
			if !state.Satisfied {
				if task.Status == BotTaskStatusQueued {
					if updated, changed, uerr := s.transitionTaskStatusIfIn(ctx, task, []string{BotTaskStatusQueued, BotTaskStatusBlocked}, BotTaskStatusBlocked); uerr == nil && changed {
						s.recordTaskStatusMessage(ctx, updated, BotTaskStatusQueued, BotTaskStatusBlocked, 0)
						task = updated
					}
				}
				return task, store.SessionRun{}, ErrBotTaskDependenciesUnsatisfied
			}
		}
	}
	if !true {
		return store.Session{}, store.SessionRun{}, ErrBotInvalidWorkspace
	}
	ws, err := s.getWorkspaceForOwner(ctx, owner, task.ID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, err
	}
	if bot.MainSessionID.Valid && bot.MainSessionID.Int64 == ws.ID {
		return store.Session{}, store.SessionRun{}, ErrBotMainWorkspaceUsed
	}
	if err := s.validateTaskWorkspace(ctx, owner, ws, task.ProjectID); err != nil {
		return store.Session{}, store.SessionRun{}, err
	}
	if s.deliverer == nil {
		return store.Session{}, store.SessionRun{}, ErrBotTaskStartUnavailable
	}
	// Remote execution node gate: an offline node parks the queued task (no
	// silent local fallback / no auto-migration); the scheduler retries when the
	// node reconnects.
	if nodeID, nerr := s.q.GetSessionNodeID(ctx, taskID); nerr == nil && nodeID > 0 {
		if s.nodeExec == nil || s.nodeExec.nodes == nil {
			return store.Session{}, store.SessionRun{}, ErrRemoteExecutionUnavailable
		}
		if oerr := s.nodeExec.requireNodeOnline(ctx, owner, nodeID); oerr != nil {
			if errors.Is(oerr, ErrNodeOfflineDispatch) {
				_ = s.nodeExec.updateSessionExecutionState(ctx, taskID, "waiting_node_offline", "waiting_node_offline")
				return task, store.SessionRun{}, ErrNodeOfflineDispatch
			}
			return store.Session{}, store.SessionRun{}, oerr
		}
	}

	runs, err := s.q.ListSessionRunsByBotAndSession(ctx, store.ListSessionRunsByBotAndSessionParams{
		BotID:  bot.ID,
		SessionID: taskID,
	})
	if err != nil {
		return store.Session{}, store.SessionRun{}, err
	}
	for _, r := range runs {
		if !IsTerminalBotRunStatus(r.Status) {
			return store.Session{}, store.SessionRun{}, ErrBotTaskAlreadyRunning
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
		return store.Session{}, store.SessionRun{}, err
	}
	run, err = s.q.StartSessionRun(ctx, run.ID)
	if err != nil {
		return store.Session{}, store.SessionRun{}, err
	}
	previousStatus := task.Status
	task, err = s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
		Status: BotTaskStatusRunning,
		ID:     taskID,
	})
	if err != nil {
		return store.Session{}, store.SessionRun{}, err
	}
	_ = s.q.TouchSessionActivity(ctx, taskID)

	upstreamContext := s.buildTaskUpstreamContext(ctx, owner, task)
	prompt := botTaskStartPrompt(task, upstreamContext)
	if _, _, derr := s.deliverer.Deliver(ctx, ws.ID, ws.Path, prompt, ""); derr != nil {
		// A node going offline between the availability check and dispatch waits
		// for reconnect (task returns to queued; never silently fails/migrates).
		if errors.Is(derr, ErrNodeOffline) || errors.Is(derr, ErrNodeOfflineDispatch) {
			_, _ = s.q.FinishSessionRun(ctx, store.FinishSessionRunParams{
				Status: BotRunStatusFailed, OutputSummary: run.OutputSummary, Error: "execution node offline",
				CostUsd: run.CostUsd, InputTokens: run.InputTokens, OutputTokens: run.OutputTokens,
				CacheCreationTokens: run.CacheCreationTokens, CacheReadTokens: run.CacheReadTokens,
				ID: run.ID,
			})
			queuedTask, uerr := s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
				Status: BotTaskStatusQueued, ID: taskID,
			})
			if uerr == nil {
				task = queuedTask
			}
			if s.nodeExec != nil {
				_ = s.nodeExec.updateSessionExecutionState(ctx, taskID, "waiting_node_offline", "waiting_node_offline")
			}
			return task, run, ErrNodeOfflineDispatch
		}
		errText := "start agent: " + derr.Error()
		_, _ = s.q.FinishSessionRun(ctx, store.FinishSessionRunParams{
			Status: BotRunStatusFailed, OutputSummary: run.OutputSummary, Error: errText,
			CostUsd: run.CostUsd, InputTokens: run.InputTokens, OutputTokens: run.OutputTokens,
			CacheCreationTokens: run.CacheCreationTokens, CacheReadTokens: run.CacheReadTokens,
			ID: run.ID,
		})
		failedTask, uerr := s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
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

func botTaskStartPrompt(task store.Session, upstreamContext string) string {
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

// buildTaskUpstreamContext renders a bounded summary of every upstream task's
// state, result/error and artifacts for injection into the downstream startup
// prompt. It is best-effort: query failures are logged and degrade to an empty
// section so the task can still start.
func (s *BotService) buildTaskUpstreamContext(ctx context.Context, owner OwnerRef, task store.Session) string {
	if s == nil || s.q == nil || task.ID <= 0 {
		return ""
	}
	deps, err := s.q.ListSessionDependenciesByTask(ctx, task.ID)
	if err != nil {
		slog.Warn("bot task start: load dependencies for upstream context failed", "task_id", task.ID, "error", err)
		return ""
	}
	if len(deps) == 0 {
		return ""
	}
	ids := make([]int64, 0, len(deps))
	seen := make(map[int64]struct{}, len(deps))
	for _, d := range deps {
		if d.SessionID != task.ID || nullInt64Value(d.BotID) != nullInt64Value(task.BotID) || d.OwnerType != task.OwnerType || d.OwnerID != task.OwnerID {
			continue
		}
		if d.DependsOnSessionID <= 0 {
			continue
		}
		if _, dup := seen[d.DependsOnSessionID]; dup {
			continue
		}
		seen[d.DependsOnSessionID] = struct{}{}
		ids = append(ids, d.DependsOnSessionID)
	}
	if len(ids) == 0 {
		return ""
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	truncated := false
	if len(ids) > botTaskUpstreamMaxTasks {
		ids = ids[:botTaskUpstreamMaxTasks]
		truncated = true
	}
	var sb strings.Builder
	used := 0
	for _, depID := range ids {
		upstream, uerr := s.q.GetSessionForOwner(ctx, store.GetSessionForOwnerParams{
			ID: depID, OwnerType: task.OwnerType, OwnerID: task.OwnerID,
		})
		if uerr != nil {
			slog.Warn("bot task start: load upstream task failed", "task_id", task.ID, "upstream_task_id", depID, "error", uerr)
			continue
		}
		if nullInt64Value(upstream.BotID) != nullInt64Value(task.BotID) {
			continue
		}
		resultMsg, progressMsg := s.latestUpstreamTaskMessages(ctx, task, upstream)
		block := renderUpstreamTaskContext(upstream, resultMsg, progressMsg)
		remaining := botTaskUpstreamMaxTotalRunes - used
		if remaining <= 0 {
			truncated = true
			break
		}
		block = truncateTaskContextRunes(block, remaining)
		sb.WriteString(block)
		sb.WriteString("\n")
		used += utf8.RuneCountInString(block) + 1
	}
	if truncated {
		sb.WriteString("- （其余上游任务结果已省略）\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (s *BotService) latestUpstreamTaskMessages(ctx context.Context, task, upstream store.Session) (*store.SessionEvent, *store.SessionEvent) {
	var resultMsg, progressMsg *store.SessionEvent
	if msg, err := s.q.GetLatestSessionEventByKind(ctx, store.GetLatestSessionEventByKindParams{
		SessionID: upstream.ID, Kind: BotTaskMessageKindResult,
	}); err == nil && botTaskMessageInScope(msg, task) {
		resultMsg = &msg
	}
	if msg, err := s.q.GetLatestSessionProgressMessage(ctx, upstream.ID); err == nil && botTaskMessageInScope(msg, task) {
		switch msg.Kind {
		case BotTaskMessageKindResult:
			if resultMsg == nil {
				resultMsg = &msg
			}
		case BotTaskMessageKindProgress, BotTaskMessageKindQuestion:
			progressMsg = &msg
		}
	}
	if resultMsg != nil && progressMsg != nil && resultMsg.ID == progressMsg.ID {
		progressMsg = nil
	}
	return resultMsg, progressMsg
}

func botTaskMessageInScope(msg store.SessionEvent, task store.Session) bool {
	return nullInt64Value(msg.BotID) == nullInt64Value(task.BotID) && msg.OwnerType == task.OwnerType && msg.OwnerID == task.OwnerID
}

type upstreamTaskResultSummary struct {
	Summary   string
	Error     string
	Artifacts []string
}

func renderUpstreamTaskContext(upstream store.Session, resultMsg, progressMsg *store.SessionEvent) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "- 任务 #%d %s\n", upstream.ID, strings.TrimSpace(upstream.Title))
	statusLine := fmt.Sprintf("  状态：%s", upstream.Status)
	if upstream.Status == BotTaskStatusFailed || upstream.Status == BotTaskStatusCancelled {
		statusLine += "（上游失败/取消）"
	}
	sb.WriteString(statusLine + "\n")

	res := extractUpstreamTaskResult(upstream.Metadata)
	summary := res.Summary
	if summary == "" && resultMsg != nil {
		summary = strings.TrimSpace(resultMsg.Content)
	}
	if summary == "" && progressMsg != nil {
		summary = strings.TrimSpace(progressMsg.Content)
	}
	if summary != "" {
		label := "  结果摘要："
		if upstream.Status != BotTaskStatusDone {
			label = "  结果/错误摘要："
		}
		fmt.Fprintf(&sb, "%s%s\n", label, truncateTaskContextRunes(summary, botTaskUpstreamMaxResultRunes))
	}
	if errText := strings.TrimSpace(res.Error); errText != "" && !strings.Contains(summary, errText) {
		fmt.Fprintf(&sb, "  错误：%s\n", truncateTaskContextRunes(errText, botTaskUpstreamMaxResultRunes))
	}
	if len(res.Artifacts) > 0 {
		arts := res.Artifacts
		more := false
		if len(arts) > botTaskUpstreamMaxArtifacts {
			arts = arts[:botTaskUpstreamMaxArtifacts]
			more = true
		}
		parts := make([]string, 0, len(arts))
		for _, a := range arts {
			parts = append(parts, truncateTaskContextRunes(a, botTaskUpstreamMaxArtifactRunes))
		}
		line := "  产物/变更文件：" + strings.Join(parts, "；")
		if more {
			line += "；…"
		}
		sb.WriteString(line + "\n")
	}
	if progressMsg != nil && summary != strings.TrimSpace(progressMsg.Content) {
		fmt.Fprintf(&sb, "  最新进度：%s\n", truncateTaskContextRunes(progressMsg.Content, botTaskUpstreamMaxProgressRunes))
	}
	return sb.String()
}

func extractUpstreamTaskResult(metadata string) upstreamTaskResultSummary {
	trimmed := strings.TrimSpace(metadata)
	if trimmed == "" {
		return upstreamTaskResultSummary{}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return upstreamTaskResultSummary{}
	}
	var out upstreamTaskResultSummary
	apply := func(raw json.RawMessage) {
		t := strings.TrimSpace(string(raw))
		if t == "" || t == "null" {
			return
		}
		var asStr string
		if json.Unmarshal(raw, &asStr) == nil {
			if out.Summary == "" {
				out.Summary = strings.TrimSpace(asStr)
			}
			return
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			if out.Summary == "" {
				out.Summary = rawJSONText(raw)
			}
			return
		}
		if out.Summary == "" {
			for _, k := range []string{"summary", "output", "result"} {
				if v, ok := m[k]; ok {
					if s := rawJSONText(v); s != "" {
						out.Summary = s
						break
					}
				}
			}
		}
		if out.Error == "" {
			for _, k := range []string{"error", "error_summary"} {
				if v, ok := m[k]; ok {
					if s := rawJSONText(v); s != "" {
						out.Error = s
						break
					}
				}
			}
		}
		for _, k := range []string{"artifacts", "changed_files", "test_evidence"} {
			if v, ok := m[k]; ok {
				out.Artifacts = append(out.Artifacts, jsonStringList(v)...)
			}
		}
	}
	if raw, ok := obj["task_result"]; ok {
		apply(raw)
	}
	if raw, ok := obj["result"]; ok {
		apply(raw)
	}
	if out.Summary == "" {
		if raw, ok := obj["summary"]; ok {
			out.Summary = rawJSONText(raw)
		}
	}
	out.Artifacts = dedupeStrings(out.Artifacts)
	return out
}

func rawJSONText(raw json.RawMessage) string {
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) == nil {
		return b.String()
	}
	return t
}

func jsonStringList(raw json.RawMessage) []string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if t := strings.TrimSpace(s); t != "" {
			return []string{t}
		}
		return nil
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if t := rawJSONText(item); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func truncateTaskContextRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}
