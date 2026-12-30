package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotAutomationUsage is the real token and cost footprint attributed to one
// automation action / run. It replaces the static estimated_cost_usd field for
// budgets and statistics.
type BotAutomationUsage struct {
	CostUSD             float64 `json:"cost_usd,omitempty"`
	InputTokens         int64   `json:"input_tokens,omitempty"`
	OutputTokens        int64   `json:"output_tokens,omitempty"`
	CacheCreationTokens int64   `json:"cache_creation_tokens,omitempty"`
	CacheReadTokens     int64   `json:"cache_read_tokens,omitempty"`
}

func (u BotAutomationUsage) totalTokens() int64 {
	return u.InputTokens + u.OutputTokens + u.CacheCreationTokens + u.CacheReadTokens
}

func (u BotAutomationUsage) isZero() bool {
	return u.CostUSD == 0 && u.totalTokens() == 0
}

// usageFromMap extracts usage from a connector/tool result payload. Accepted
// shapes:
//
//	{"cost_usd":0.12,"input_tokens":10,"output_tokens":5}
//	{"usage":{"cost_usd":...,"input_tokens":...}}
//	{"tokens":{"input":10,"output":5,"cache_creation":2,"cache_read":7}}
//	{"cost":{"usd":0.12}}
//
// Numeric strings are accepted so connectors that serialize decimals as text
// still report real usage.
func usageFromMap(m map[string]any) BotAutomationUsage {
	var u BotAutomationUsage
	if len(m) == 0 {
		return u
	}
	if nested, ok := m["usage"].(map[string]any); ok {
		u = mergeUsage(u, usageFromMap(nested))
	}
	if nested, ok := m["tokens"].(map[string]any); ok {
		u = mergeUsage(u, usageFromTokensMap(nested))
	}
	if nested, ok := m["cost"].(map[string]any); ok {
		if v, ok := firstNumber(nested, "usd", "total", "amount", "cost_usd"); ok {
			if u.CostUSD == 0 {
				u.CostUSD = v
			}
		}
	}
	if v, ok := firstNumber(m, "cost_usd", "actual_cost_usd", "total_cost_usd", "cost"); ok {
		if u.CostUSD == 0 {
			u.CostUSD = v
		}
	}
	if v, ok := firstInt(m, "input_tokens", "prompt_tokens"); ok && u.InputTokens == 0 {
		u.InputTokens = v
	}
	if v, ok := firstInt(m, "output_tokens", "completion_tokens"); ok && u.OutputTokens == 0 {
		u.OutputTokens = v
	}
	if v, ok := firstInt(m, "cache_creation_tokens"); ok && u.CacheCreationTokens == 0 {
		u.CacheCreationTokens = v
	}
	if v, ok := firstInt(m, "cache_read_tokens"); ok && u.CacheReadTokens == 0 {
		u.CacheReadTokens = v
	}
	if v, ok := firstNumber(m, "tokens"); ok && u.totalTokens() == 0 {
		// A bare scalar token total is attributed to input tokens so budget /
		// statistics still reflect real consumption.
		u.InputTokens = int64(math.Round(v))
	}
	return u
}

func usageFromTokensMap(m map[string]any) BotAutomationUsage {
	var u BotAutomationUsage
	if v, ok := firstInt(m, "input", "input_tokens", "prompt"); ok {
		u.InputTokens = v
	}
	if v, ok := firstInt(m, "output", "output_tokens", "completion"); ok {
		u.OutputTokens = v
	}
	if v, ok := firstInt(m, "cache_creation", "cache_creation_tokens"); ok {
		u.CacheCreationTokens = v
	}
	if v, ok := firstInt(m, "cache_read", "cache_read_tokens"); ok {
		u.CacheReadTokens = v
	}
	if v, ok := firstNumber(m, "cost_usd", "cost"); ok {
		u.CostUSD = v
	}
	return u
}

func usageFromAny(v any) BotAutomationUsage {
	switch t := v.(type) {
	case nil:
		return BotAutomationUsage{}
	case map[string]any:
		return usageFromMap(t)
	case BotAutomationUsage:
		return t
	case *BotAutomationUsage:
		if t == nil {
			return BotAutomationUsage{}
		}
		return *t
	case json.RawMessage:
		return usageFromJSONBytes(t)
	case []byte:
		return usageFromJSONBytes(t)
	case string:
		return usageFromJSONBytes([]byte(t))
	default:
		if b, err := json.Marshal(t); err == nil {
			return usageFromJSONBytes(b)
		}
	}
	return BotAutomationUsage{}
}

func usageFromJSONBytes(b []byte) BotAutomationUsage {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return BotAutomationUsage{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
		return BotAutomationUsage{}
	}
	return usageFromMap(m)
}

func mergeUsage(a, b BotAutomationUsage) BotAutomationUsage {
	if b.CostUSD != 0 {
		a.CostUSD = b.CostUSD
	}
	if b.InputTokens != 0 {
		a.InputTokens = b.InputTokens
	}
	if b.OutputTokens != 0 {
		a.OutputTokens = b.OutputTokens
	}
	if b.CacheCreationTokens != 0 {
		a.CacheCreationTokens = b.CacheCreationTokens
	}
	if b.CacheReadTokens != 0 {
		a.CacheReadTokens = b.CacheReadTokens
	}
	return a
}

func firstNumber(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		if f, ok := toFloat64(v); ok {
			return f, true
		}
	}
	return 0, false
}

func firstInt(m map[string]any, keys ...string) (int64, bool) {
	f, ok := firstNumber(m, keys...)
	if !ok {
		return 0, false
	}
	return int64(math.Round(f)), true
}

func toFloat64(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case int32:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}

// usageForTask aggregates the real usage of a automation-created Bot task.
// Workspace costs and token hourly rows are written by the agent proxy for the
// task's dedicated workspace; bot_runs carries usage reported through the Bot
// Run API. Workspace data wins when present because it is recorded
// automatically at agent completion.
func (s *BotAutomationService) usageForTask(ctx context.Context, taskID int64) (BotAutomationUsage, string, error) {
	task, err := s.q.GetBotTask(ctx, taskID)
	if err != nil {
		return BotAutomationUsage{}, "", err
	}
	var wsUsage BotAutomationUsage
	if task.WorkspaceID.Valid {
		cost, cerr := s.q.SumWorkspaceCostsByWorkspace(ctx, task.WorkspaceID.Int64)
		if cerr != nil {
			return BotAutomationUsage{}, "", cerr
		}
		tokens, terr := s.q.SumWorkspaceTokensByWorkspace(ctx, task.WorkspaceID.Int64)
		if terr != nil {
			return BotAutomationUsage{}, "", terr
		}
		wsUsage = BotAutomationUsage{
			CostUSD:             cost,
			InputTokens:         tokens.InputTokens,
			OutputTokens:        tokens.OutputTokens,
			CacheCreationTokens: tokens.CacheCreationTokens,
			CacheReadTokens:     tokens.CacheReadTokens,
		}
	}
	runUsage, err := s.usageForBotRuns(ctx, task)
	if err != nil {
		return BotAutomationUsage{}, "", err
	}
	if !wsUsage.isZero() {
		if wsUsage.CostUSD == 0 && runUsage.CostUSD > 0 {
			wsUsage.CostUSD = runUsage.CostUSD
		}
		return wsUsage, "workspace", nil
	}
	if !runUsage.isZero() {
		return runUsage, "bot_run", nil
	}
	return BotAutomationUsage{}, "", nil
}

func (s *BotAutomationService) usageForBotRuns(ctx context.Context, task store.BotTask) (BotAutomationUsage, error) {
	runs, err := s.q.ListBotRunsByBotAndTask(ctx, store.ListBotRunsByBotAndTaskParams{
		BotID:  task.BotID,
		TaskID: sql.NullInt64{Int64: task.ID, Valid: true},
	})
	if err != nil {
		return BotAutomationUsage{}, err
	}
	var u BotAutomationUsage
	for _, r := range runs {
		u.CostUSD += r.CostUsd
		u.InputTokens += r.InputTokens
		u.OutputTokens += r.OutputTokens
		u.CacheCreationTokens += r.CacheCreationTokens
		u.CacheReadTokens += r.CacheReadTokens
	}
	return u, nil
}

// settleRunUsage refreshes a run's stored cost/token columns from its linked
// task (or bot run) and enforces a per-run max_cost_usd against the real value.
func (s *BotAutomationService) settleRunUsage(ctx context.Context, run store.BotAutomationRun) (store.BotAutomationRun, error) {
	if !run.SessionID.Valid {
		return run, nil
	}
	usage, source, err := s.usageForTask(ctx, run.SessionID.Int64)
	if err != nil {
		return run, err
	}
	// Never discard usage that was already recorded on the run (for example by
	// a connector or by a Bot Run update) when the linked task reports none.
	if usage.CostUSD == 0 && run.CostUsd > 0 {
		usage.CostUSD = run.CostUsd
	}
	if usage.totalTokens() == 0 && (run.InputTokens+run.OutputTokens+run.CacheCreationTokens+run.CacheReadTokens) > 0 {
		usage.InputTokens = run.InputTokens
		usage.OutputTokens = run.OutputTokens
		usage.CacheCreationTokens = run.CacheCreationTokens
		usage.CacheReadTokens = run.CacheReadTokens
	}
	details := decodeAutomationDetails(run.Details)
	if source != "" {
		details["usage_source"] = source
	}
	details["actual_cost_usd"] = usage.CostUSD
	details["input_tokens"] = usage.InputTokens
	details["output_tokens"] = usage.OutputTokens
	details["cache_creation_tokens"] = usage.CacheCreationTokens
	details["cache_read_tokens"] = usage.CacheReadTokens
	detailsJSON := encodeAutomationDetails(details)
	updated, err := s.q.UpdateBotAutomationRunUsage(ctx, store.UpdateBotAutomationRunUsageParams{
		CostUsd:             usage.CostUSD,
		InputTokens:         usage.InputTokens,
		OutputTokens:        usage.OutputTokens,
		CacheCreationTokens: usage.CacheCreationTokens,
		CacheReadTokens:     usage.CacheReadTokens,
		Details:             detailsJSON,
		ID:                  run.ID,
	})
	if err != nil {
		return run, err
	}
	return s.enforcePerRunCostCap(ctx, updated, details)
}

// enforcePerRunCostCap marks a successful run budget_exceeded when its real
// accrued cost crosses the automation's max_cost_usd limit.
func (s *BotAutomationService) enforcePerRunCostCap(ctx context.Context, run store.BotAutomationRun, details map[string]any) (store.BotAutomationRun, error) {
	if run.Status != BotAutomationRunSuccess {
		return run, nil
	}
	auto, err := s.q.GetBotAutomation(ctx, run.AutomationID)
	if err != nil {
		return run, nil
	}
	spec, err := ParseBotActionSpec(auto.ActionSpec)
	if err != nil || spec.Limits.MaxCostUSD <= 0 {
		return run, nil
	}
	if run.CostUsd <= spec.Limits.MaxCostUSD+1e-9 {
		return run, nil
	}
	hint := fmt.Sprintf("actual cost %.4f exceeds max_cost_usd %.4f", run.CostUsd, spec.Limits.MaxCostUSD)
	details["hint"] = hint
	details["reason"] = ErrBotAutomationBudgetExceeded.Error()
	details["max_cost_usd"] = spec.Limits.MaxCostUSD
	projectID := run.ProjectID
	taskID := run.SessionID
	updated, uerr := s.q.UpdateBotAutomationRun(ctx, store.UpdateBotAutomationRunParams{
		Status:              BotAutomationRunBudgetExceeded,
		ProjectID:           projectID,
		SessionID:           taskID,
		Error:               ErrBotAutomationBudgetExceeded.Error(),
		Hint:                hint,
		CostUsd:             run.CostUsd,
		InputTokens:         run.InputTokens,
		OutputTokens:        run.OutputTokens,
		CacheCreationTokens: run.CacheCreationTokens,
		CacheReadTokens:     run.CacheReadTokens,
		SourceRef:           run.SourceRef,
		Details:             encodeAutomationDetails(details),
		FinishedAt:          run.FinishedAt,
		ID:                  run.ID,
	})
	if uerr != nil {
		return run, uerr
	}
	s.publishBlockedEvent(auto, updated, hint)
	return updated, nil
}

// SyncRunUsage reconciles one automation run's stored usage with the real
// task/connector usage. Safe to call repeatedly; idempotent.
func (s *BotAutomationService) SyncRunUsage(ctx context.Context, runID int64) (store.BotAutomationRun, error) {
	run, err := s.q.GetBotAutomationRun(ctx, runID)
	if err != nil {
		return store.BotAutomationRun{}, err
	}
	return s.settleRunUsage(ctx, run)
}

// SyncTaskUsage reconciles every automation run linked to a Bot task. Wired
// into BotService so a bot run update immediately reflects on the automation.
func (s *BotAutomationService) SyncTaskUsage(ctx context.Context, taskID int64) error {
	runs, err := s.q.ListBotAutomationRunsByTaskID(ctx, sql.NullInt64{Int64: taskID, Valid: true})
	if err != nil {
		return err
	}
	for _, run := range runs {
		if _, serr := s.settleRunUsage(ctx, run); serr != nil {
			return serr
		}
	}
	return nil
}

// syncUsageForEvent settles automation runs whose task workspace reported
// completion. This is called on the event dispatch path so real usage lands on
// the automation run without waiting for a manual read.
func (s *BotAutomationService) syncUsageForEvent(ctx context.Context, ev event.OutputEvent) {
	wsID := ev.WorkspaceId
	if wsID == 0 && ev.Automation != nil {
		wsID = ev.Automation.WorkspaceID
	}
	if wsID == 0 && ev.Content != "" && ev.Type == event.EventWorkspaceCompleted {
		var payload event.WorkspaceCompletedEvent
		if json.Unmarshal([]byte(ev.Content), &payload) == nil {
			wsID = payload.WorkspaceID
		}
	}
	if wsID <= 0 {
		return
	}
	switch ev.Type {
	case event.EventAgentDone, event.EventAgentFailed, event.EventWorkspaceCompleted:
	default:
		return
	}
	if ev.SystemTurn {
		return
	}
	task, err := s.q.GetBotTaskByWorkspace(ctx, sql.NullInt64{Int64: wsID, Valid: true})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("bot automation: load task for usage sync failed", "workspace_id", wsID, "error", err)
		}
		return
	}
	if err := s.SyncTaskUsage(ctx, task.ID); err != nil {
		slog.Warn("bot automation: sync task usage failed", "task_id", task.ID, "error", err)
	}
}

// settledSpentSince reconciles every run created since `since` with its real
// usage and returns the summed actual cost. Failed/partial runs still
// contribute real spend.
func (s *BotAutomationService) settledSpentSince(ctx context.Context, automationID int64, since time.Time) (float64, error) {
	runs, err := s.q.ListBotAutomationRunsSince(ctx, store.ListBotAutomationRunsSinceParams{
		AutomationID: automationID,
		CreatedAt:    since,
	})
	if err != nil {
		return 0, err
	}
	var spent float64
	for _, r := range runs {
		if r.SessionID.Valid {
			if settled, serr := s.settleRunUsage(ctx, r); serr == nil {
				r = settled
			}
		}
		if r.CostUsd > 0 {
			spent += r.CostUsd
		}
	}
	return spent, nil
}

func decodeAutomationDetails(raw string) map[string]any {
	details := map[string]any{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return details
	}
	if err := json.Unmarshal([]byte(trimmed), &details); err != nil {
		return map[string]any{}
	}
	if details == nil {
		details = map[string]any{}
	}
	return details
}

func encodeAutomationDetails(details map[string]any) string {
	if len(details) == 0 {
		return "{}"
	}
	b, err := json.Marshal(details)
	if err != nil {
		return "{}"
	}
	return string(b)
}
