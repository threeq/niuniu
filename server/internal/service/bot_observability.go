package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotAuditCategoryUnauthorized         = "unauthorized_attempt"
	BotAuditCategoryExternalInjection    = "external_injection"
	BotAuditCategoryPermissionCredential = "permission_credential_change"
	BotAuditCategoryApprovalBypass       = "approval_bypass"
	BotAuditCategoryTaskConfig           = "task_config_change"
	BotAuditCategorySafety               = "safety_control"
	BotAuditCategoryOther                = "other"
)

var botAuditCategories = []string{
	BotAuditCategoryUnauthorized,
	BotAuditCategoryExternalInjection,
	BotAuditCategoryPermissionCredential,
	BotAuditCategoryApprovalBypass,
	BotAuditCategoryTaskConfig,
	BotAuditCategorySafety,
	BotAuditCategoryOther,
}

// BotAuditEventView is the API-friendly audit row shared by the observability,
// security audit and safety endpoints.
type BotAuditEventView struct {
	ID         int64     `json:"id"`
	BotID      int64     `json:"bot_id"`
	EventType  string    `json:"event_type"`
	Actor      string    `json:"actor"`
	SourceType string    `json:"source_type"`
	SourceRef  string    `json:"source_ref"`
	AssetID    *int64    `json:"asset_id"`
	AssetKind  string    `json:"asset_kind"`
	AssetKey   string    `json:"asset_key"`
	Version    int64     `json:"version"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason"`
	Details    string    `json:"details"`
	CreatedAt  time.Time `json:"created_at"`
	Category   string    `json:"category,omitempty"`
}

func botAuditEventView(ev store.BotAuditEvent, category string) BotAuditEventView {
	var assetID *int64
	if ev.AssetID.Valid {
		v := ev.AssetID.Int64
		assetID = &v
	}
	return BotAuditEventView{
		ID:         ev.ID,
		BotID:      ev.BotID,
		EventType:  ev.EventType,
		Actor:      ev.Actor,
		SourceType: ev.SourceType,
		SourceRef:  ev.SourceRef,
		AssetID:    assetID,
		AssetKind:  ev.AssetKind,
		AssetKey:   ev.AssetKey,
		Version:    ev.Version,
		Outcome:    ev.Outcome,
		Reason:     ev.Reason,
		Details:    ev.Details,
		CreatedAt:  ev.CreatedAt,
		Category:   category,
	}
}

func isUntrustedBotAuditSource(source string) bool {
	s := strings.ToLower(strings.TrimSpace(source))
	if s == "" {
		return false
	}
	if IsUntrustedBotAssetSource(s) {
		return true
	}
	return strings.HasPrefix(s, "external") || strings.Contains(s, "web") ||
		strings.Contains(s, "email") || strings.Contains(s, "injection")
}

// classifyBotAuditEvent maps one audit row into the security audit view
// categories. External injection and approval bypass take precedence so those
// signals are never hidden behind the generic denied/config bucket.
func classifyBotAuditEvent(ev store.BotAuditEvent) string {
	et := strings.ToLower(ev.EventType)
	reason := strings.ToLower(ev.Reason)
	details := strings.ToLower(ev.Details)
	denied := ev.Outcome == BotAuditOutcomeDenied

	approvalRelated := strings.Contains(et, "approval") || strings.Contains(reason, "approval") ||
		strings.Contains(reason, "审批")
	if et == BotAuditEventApprovalBypass || (denied && approvalRelated) {
		return BotAuditCategoryApprovalBypass
	}
	untrusted := isUntrustedBotAuditSource(ev.SourceType) ||
		strings.Contains(details, `"untrusted_data":true`) ||
		strings.Contains(reason, "untrusted") ||
		strings.Contains(reason, "injection") ||
		strings.Contains(reason, "privilege escalation") ||
		strings.Contains(et, "injection") ||
		(ev.EventType == BotAuditEventAssetUpdateDenied &&
			(strings.Contains(reason, "capability check") || strings.Contains(reason, "patch rejected")))
	if untrusted {
		return BotAuditCategoryExternalInjection
	}
	switch et {
	case BotAuditEventConnectorCreate, BotAuditEventConnectorUpdate, BotAuditEventConnectorDelete,
		BotAuditEventConnectorEnable, BotAuditEventConnectorDisable, BotAuditEventConnectorApprovalDecided,
		"skill_enable", "skill_disable", "skill_validate", "skill_test",
		"credential_create", "credential_update", "credential_delete":
		return BotAuditCategoryPermissionCredential
	}
	if strings.Contains(et, "credential") || strings.Contains(et, "permission") {
		return BotAuditCategoryPermissionCredential
	}
	switch et {
	case BotAuditEventKillSwitchEnable, BotAuditEventKillSwitchDisable,
		BotAuditEventBotPause, BotAuditEventBotResume,
		BotAuditEventAutomationStopAll, BotAuditEventEmergencyRollback:
		return BotAuditCategorySafety
	}
	if denied || strings.Contains(et, "denied") || strings.Contains(et, "blocked") ||
		strings.Contains(et, "forbidden") || et == BotAuditEventCapabilityDenied {
		return BotAuditCategoryUnauthorized
	}
	switch et {
	case BotAuditEventTaskCreate, BotAuditEventTaskUpdate, BotAuditEventTaskStop, BotAuditEventTaskDelete,
		BotAuditEventBotConfigUpdate, BotAuditEventAutomationCreate, BotAuditEventAutomationUpdate,
		BotAuditEventAutomationDelete, BotAuditEventAutomationEnable, BotAuditEventAutomationDisable,
		BotAuditEventAssetCreate, BotAuditEventAssetUpdate, BotAuditEventAssetRollback,
		BotAuditEventAssetPendingPropose, BotAuditEventAssetPendingApprove, BotAuditEventAssetPendingReject,
		BotAuditEventEvalRun, BotAuditEventMemoryUpkeep, BotAuditEventMemoryUpkeepUndo,
		BotAuditEventMemoryWrite, BotAuditEventMemoryUpdate, BotAuditEventMemorySupersede,
		BotAuditEventMemoryDelete, BotAuditEventMemoryRestore, BotAuditEventMemoryExpire,
		BotAuditEventConnectorCall, BotAuditEventToolCall, BotAuditEventSkillCall:
		return BotAuditCategoryTaskConfig
	}
	if strings.HasPrefix(et, "bot_") || strings.HasPrefix(et, "task_") || strings.HasPrefix(et, "asset_") ||
		strings.HasPrefix(et, "automation_") || strings.HasPrefix(et, "memory_") {
		return BotAuditCategoryTaskConfig
	}
	return BotAuditCategoryOther
}

// BotObservabilityService computes task/run statistics, self-modification
// evaluation and the security audit view (design 2026-12-23 section 7, 15 and
// implementation plan Phase 5).
type BotObservabilityService struct {
	q   *store.Queries
	db  *store.DB
	now func() time.Time
}

func NewBotObservabilityService(q *store.Queries, rawDB *sql.DB) *BotObservabilityService {
	return &BotObservabilityService{q: q, db: store.Wrap(rawDB), now: time.Now}
}

func (s *BotObservabilityService) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

func (s *BotObservabilityService) getBotForOwner(ctx context.Context, owner OwnerRef, botID int64) (store.Bot, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.Bot{}, err
	}
	if botID <= 0 {
		return store.Bot{}, ErrBotNotFound
	}
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return bot, err
}

// ---------------------------------------------------------------------------
// Task / run statistics
// ---------------------------------------------------------------------------

type BotStatsFilter struct {
	ProjectID *int64
	Since     *time.Time
	Until     *time.Time
}

type BotTokenStats struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheCreation int64 `json:"cache_creation"`
	CacheRead     int64 `json:"cache_read"`
	Total         int64 `json:"total"`
}

func (t *BotTokenStats) add(input, output, cacheCreate, cacheRead int64) {
	t.Input += input
	t.Output += output
	t.CacheCreation += cacheCreate
	t.CacheRead += cacheRead
	t.Total = t.Input + t.Output + t.CacheCreation + t.CacheRead
}

type BotRunStatusCounts struct {
	Queued       int `json:"queued"`
	Running      int `json:"running"`
	WaitingHuman int `json:"waiting_human"`
	Done         int `json:"done"`
	Failed       int `json:"failed"`
	Cancelled    int `json:"cancelled"`
}

type BotDurationStats struct {
	AverageMS float64 `json:"average_ms"`
	MinMS     float64 `json:"min_ms"`
	MaxMS     float64 `json:"max_ms"`
	P95MS     float64 `json:"p95_ms"`
	Count     int     `json:"count"`
}

type BotFailureReason struct {
	Reason     string     `json:"reason"`
	Count      int        `json:"count"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

type BotProjectStats struct {
	ProjectID         int64              `json:"project_id"`
	ProjectName       string             `json:"project_name"`
	RunCount          int                `json:"run_count"`
	CompletedRuns     int                `json:"completed_runs"`
	FailedRuns        int                `json:"failed_runs"`
	TaskCount         int                `json:"task_count"`
	SuccessRate       float64            `json:"success_rate"`
	CostUSD           float64            `json:"cost_usd"`
	Tokens            BotTokenStats      `json:"tokens"`
	AverageDurationMS float64            `json:"average_duration_ms"`
	FailureReasons    []BotFailureReason `json:"failure_reasons"`
}

type BotTaskStats struct {
	Total       int            `json:"total"`
	Completed   int            `json:"completed"`
	Failed      int            `json:"failed"`
	Archived    int            `json:"archived"`
	SuccessRate float64        `json:"success_rate"`
	ByStatus    map[string]int `json:"by_status"`
	ByType      map[string]int `json:"by_type"`
}

type BotStats struct {
	BotID          int64              `json:"bot_id"`
	GeneratedAt    time.Time          `json:"generated_at"`
	TotalRuns      int                `json:"total_runs"`
	CompletedRuns  int                `json:"completed_runs"`
	FailedRuns     int                `json:"failed_runs"`
	SuccessRate    float64            `json:"success_rate"`
	StatusCounts   BotRunStatusCounts `json:"status_counts"`
	Duration       BotDurationStats   `json:"duration"`
	CostUSD        float64            `json:"cost_usd"`
	AverageCostUSD float64            `json:"average_cost_usd"`
	Tokens         BotTokenStats      `json:"tokens"`
	FailureReasons []BotFailureReason `json:"failure_reasons"`
	Projects       []BotProjectStats  `json:"projects"`
	Tasks          BotTaskStats       `json:"tasks"`
	ByTrigger      map[string]int     `json:"by_trigger"`
	ProjectID      *int64             `json:"project_id,omitempty"`
	Since          *time.Time         `json:"since,omitempty"`
	Until          *time.Time         `json:"until,omitempty"`
}

type botProjectAccumulator struct {
	projectID    int64
	runCount     int
	completed    int
	failed       int
	taskCount    int
	cost         float64
	tokens       BotTokenStats
	durations    []float64
	failureCount map[string]int
	lastFailure  map[string]time.Time
}

type botProjectFailure struct {
	reason   string
	count    int
	lastSeen time.Time
}

func botRunSuccessRate(completed, failed int) float64 {
	terminal := completed + failed
	if terminal <= 0 {
		return 0
	}
	return float64(completed) / float64(terminal)
}

func botDurationSummary(durations []float64) BotDurationStats {
	if len(durations) == 0 {
		return BotDurationStats{}
	}
	sorted := append([]float64(nil), durations...)
	sort.Float64s(sorted)
	var sum float64
	for _, d := range sorted {
		sum += d
	}
	idx := int(math.Ceil(float64(len(sorted))*0.95)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return BotDurationStats{
		AverageMS: sum / float64(len(sorted)),
		MinMS:     sorted[0],
		MaxMS:     sorted[len(sorted)-1],
		P95MS:     sorted[idx],
		Count:     len(sorted),
	}
}

func normalizeBotFailureReason(run store.SessionRun) string {
	reason := strings.TrimSpace(run.Error)
	if idx := strings.IndexByte(reason, '\n'); idx >= 0 {
		reason = strings.TrimSpace(reason[:idx])
	}
	if reason == "" {
		if run.Status == BotRunStatusCancelled {
			return "cancelled"
		}
		return "unknown"
	}
	if len(reason) > 200 {
		reason = reason[:200]
	}
	return reason
}

func (s *BotObservabilityService) GetStats(ctx context.Context, owner OwnerRef, botID int64, filter BotStatsFilter) (BotStats, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotStats{}, err
	}
	if filter.ProjectID != nil {
		project, perr := s.q.GetProject(ctx, *filter.ProjectID)
		if errors.Is(perr, sql.ErrNoRows) || (perr == nil && (project.OwnerType != owner.Type || project.OwnerID != owner.ID)) {
			return BotStats{}, ErrBotInvalidProject
		}
		if perr != nil {
			return BotStats{}, perr
		}
	}
	if filter.Since != nil && filter.Until != nil && filter.Until.Before(*filter.Since) {
		return BotStats{}, fmt.Errorf("%w: until must not precede since", ErrBotPolicyInvalidRequest)
	}

	runs, err := s.q.ListSessionRunsByBot(ctx, bot.ID)
	if err != nil {
		return BotStats{}, err
	}
	tasks, err := s.q.ListSessionsByBotForOwner(ctx, store.ListSessionsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotStats{}, err
	}

	inRange := func(t time.Time) bool {
		if filter.Since != nil && t.Before(*filter.Since) {
			return false
		}
		if filter.Until != nil && t.After(*filter.Until) {
			return false
		}
		return true
	}

	stats := BotStats{
		BotID:          bot.ID,
		GeneratedAt:    s.now().UTC(),
		FailureReasons: []BotFailureReason{},
		Projects:       []BotProjectStats{},
		ByTrigger:      map[string]int{},
		ProjectID:      filter.ProjectID,
		Since:          filter.Since,
		Until:          filter.Until,
		Tasks: BotTaskStats{
			ByStatus: map[string]int{},
			ByType:   map[string]int{},
		},
	}
	failureByReason := map[string]*BotFailureReason{}
	projectAcc := map[int64]*botProjectAccumulator{}
	getProjectAcc := func(id int64) *botProjectAccumulator {
		acc, ok := projectAcc[id]
		if !ok {
			acc = &botProjectAccumulator{
				projectID:    id,
				failureCount: map[string]int{},
				lastFailure:  map[string]time.Time{},
			}
			projectAcc[id] = acc
		}
		return acc
	}

	var durations []float64
	for _, run := range runs {
		if filter.ProjectID != nil && nullInt64Value(run.ProjectID) != *filter.ProjectID {
			continue
		}
		if !inRange(run.CreatedAt) {
			continue
		}
		stats.TotalRuns++
		stats.CostUSD += run.CostUsd
		stats.Tokens.add(run.InputTokens, run.OutputTokens, run.CacheCreationTokens, run.CacheReadTokens)
		stats.ByTrigger[run.TriggerType]++
		switch run.Status {
		case BotRunStatusQueued:
			stats.StatusCounts.Queued++
		case BotRunStatusRunning:
			stats.StatusCounts.Running++
		case BotRunStatusWaitingHuman:
			stats.StatusCounts.WaitingHuman++
		case BotRunStatusDone:
			stats.StatusCounts.Done++
			stats.CompletedRuns++
		case BotRunStatusFailed:
			stats.StatusCounts.Failed++
			stats.FailedRuns++
		case BotRunStatusCancelled:
			stats.StatusCounts.Cancelled++
			stats.FailedRuns++
		}

		var durationMS float64
		hasDuration := run.StartedAt.Valid && run.FinishedAt.Valid && !run.FinishedAt.Time.Before(run.StartedAt.Time)
		if hasDuration {
			durationMS = run.FinishedAt.Time.Sub(run.StartedAt.Time).Seconds() * 1000
			durations = append(durations, durationMS)
		}

		acc := getProjectAcc(nullInt64Value(run.ProjectID))
		acc.runCount++
		acc.cost += run.CostUsd
		acc.tokens.add(run.InputTokens, run.OutputTokens, run.CacheCreationTokens, run.CacheReadTokens)
		if hasDuration {
			acc.durations = append(acc.durations, durationMS)
		}
		switch run.Status {
		case BotRunStatusDone:
			acc.completed++
		case BotRunStatusFailed, BotRunStatusCancelled:
			acc.failed++
		}

		if run.Status == BotRunStatusFailed || run.Status == BotRunStatusCancelled ||
			strings.TrimSpace(run.Error) != "" {
			reason := normalizeBotFailureReason(run)
			entry, ok := failureByReason[reason]
			if !ok {
				entry = &BotFailureReason{Reason: reason}
				failureByReason[reason] = entry
			}
			entry.Count++
			ts := run.CreatedAt
			if run.FinishedAt.Valid {
				ts = run.FinishedAt.Time
			}
			if entry.LastSeenAt == nil || ts.After(*entry.LastSeenAt) {
				t := ts
				entry.LastSeenAt = &t
			}
			acc.failureCount[reason]++
			if prev, ok := acc.lastFailure[reason]; !ok || ts.After(prev) {
				acc.lastFailure[reason] = ts
			}
		}
	}

	for _, task := range tasks {
		if filter.ProjectID != nil && (!task.ProjectID.Valid || task.ProjectID.Int64 != *filter.ProjectID) {
			continue
		}
		if !inRange(task.CreatedAt) {
			continue
		}
		stats.Tasks.Total++
		stats.Tasks.ByStatus[task.Status]++
		stats.Tasks.ByType[task.Kind]++
		switch task.Status {
		case BotTaskStatusDone:
			stats.Tasks.Completed++
		case BotTaskStatusFailed:
			stats.Tasks.Failed++
		case BotTaskStatusArchived:
			stats.Tasks.Archived++
		}
		if task.ProjectID.Valid {
			getProjectAcc(task.ProjectID.Int64).taskCount++
		}
	}
	stats.Tasks.SuccessRate = botRunSuccessRate(stats.Tasks.Completed, stats.Tasks.Failed)
	stats.SuccessRate = botRunSuccessRate(stats.CompletedRuns, stats.FailedRuns)
	stats.Duration = botDurationSummary(durations)
	if stats.TotalRuns > 0 {
		stats.AverageCostUSD = stats.CostUSD / float64(stats.TotalRuns)
	}

	for _, entry := range failureByReason {
		stats.FailureReasons = append(stats.FailureReasons, *entry)
	}
	sort.Slice(stats.FailureReasons, func(i, j int) bool {
		if stats.FailureReasons[i].Count != stats.FailureReasons[j].Count {
			return stats.FailureReasons[i].Count > stats.FailureReasons[j].Count
		}
		return stats.FailureReasons[i].Reason < stats.FailureReasons[j].Reason
	})

	projectIDs := make([]int64, 0, len(projectAcc))
	for id := range projectAcc {
		projectIDs = append(projectIDs, id)
	}
	sort.Slice(projectIDs, func(i, j int) bool { return projectIDs[i] < projectIDs[j] })
	for _, pid := range projectIDs {
		acc := projectAcc[pid]
		projectName := fmt.Sprintf("#%d", pid)
		if p, perr := s.q.GetProject(ctx, pid); perr == nil && p.OwnerType == owner.Type && p.OwnerID == owner.ID {
			projectName = p.Name
		}
		ps := BotProjectStats{
			ProjectID:         pid,
			ProjectName:       projectName,
			RunCount:          acc.runCount,
			CompletedRuns:     acc.completed,
			FailedRuns:        acc.failed,
			TaskCount:         acc.taskCount,
			SuccessRate:       botRunSuccessRate(acc.completed, acc.failed),
			CostUSD:           acc.cost,
			Tokens:            acc.tokens,
			AverageDurationMS: botDurationSummary(acc.durations).AverageMS,
			FailureReasons:    []BotFailureReason{},
		}
		reasons := make([]botProjectFailure, 0, len(acc.failureCount))
		for reason, count := range acc.failureCount {
			last := acc.lastFailure[reason]
			reasons = append(reasons, botProjectFailure{reason: reason, count: count, lastSeen: last})
		}
		sort.Slice(reasons, func(i, j int) bool {
			if reasons[i].count != reasons[j].count {
				return reasons[i].count > reasons[j].count
			}
			return reasons[i].reason < reasons[j].reason
		})
		for _, r := range reasons {
			var last *time.Time
			if !r.lastSeen.IsZero() {
				t := r.lastSeen
				last = &t
			}
			ps.FailureReasons = append(ps.FailureReasons, BotFailureReason{
				Reason: r.reason, Count: r.count, LastSeenAt: last,
			})
		}
		stats.Projects = append(stats.Projects, ps)
	}
	sort.Slice(stats.Projects, func(i, j int) bool {
		if stats.Projects[i].CostUSD != stats.Projects[j].CostUSD {
			return stats.Projects[i].CostUSD > stats.Projects[j].CostUSD
		}
		if stats.Projects[i].RunCount != stats.Projects[j].RunCount {
			return stats.Projects[i].RunCount > stats.Projects[j].RunCount
		}
		return stats.Projects[i].ProjectID < stats.Projects[j].ProjectID
	})
	return stats, nil
}

// ---------------------------------------------------------------------------
// Self-modification evaluation
// ---------------------------------------------------------------------------

type BotEvalVersionSummary struct {
	VersionID  int64     `json:"version_id"`
	AssetID    int64     `json:"asset_id"`
	AssetKind  string    `json:"asset_kind"`
	AssetKey   string    `json:"asset_key"`
	Version    int64     `json:"version"`
	Author     string    `json:"author"`
	SourceType string    `json:"source_type"`
	Status     string    `json:"status"`
	EvalStatus string    `json:"eval_status"`
	EvalResult string    `json:"eval_result"`
	Diff       string    `json:"diff,omitempty"`
	Summary    string    `json:"summary"`
	CreatedAt  time.Time `json:"created_at"`
}

type BotEvalSummary struct {
	TotalVersions       int                     `json:"total_versions"`
	Applied             int                     `json:"applied"`
	Pending             int                     `json:"pending"`
	Rejected            int                     `json:"rejected"`
	Failed              int                     `json:"failed"`
	EvalPassed          int                     `json:"eval_passed"`
	EvalFailed          int                     `json:"eval_failed"`
	EvalSkipped         int                     `json:"eval_skipped"`
	EvalNotRun          int                     `json:"eval_not_run"`
	PassRate            float64                 `json:"pass_rate"`
	SelfModifications   int                     `json:"self_modifications"`
	OwnerModifications  int                     `json:"owner_modifications"`
	FailedEvalsInWindow int                     `json:"failed_evals_in_window"`
	Recent              []BotEvalVersionSummary `json:"recent"`
}

type BotMemoryHitStats struct {
	TotalActive             int            `json:"total_active"`
	Used                    int            `json:"used"`
	HitRate                 float64        `json:"hit_rate"`
	UsedInWindow            int            `json:"used_in_window"`
	RecallEventsInWindow    int            `json:"recall_events_in_window"`
	RecalledInWindow        int            `json:"recalled_in_window"`
	InjectionEventsInWindow int            `json:"injection_events_in_window"`
	InjectedInWindow        int            `json:"injected_in_window"`
	InjectionRate           float64        `json:"injection_rate"`
	AvgRecallLatencyMs      float64        `json:"avg_recall_latency_ms"`
	MaxRecallLatencyMs      float64        `json:"max_recall_latency_ms"`
	SlowRecallsInWindow     int            `json:"slow_recalls_in_window"`
	RecallLatencyBudgetMs   int            `json:"recall_latency_budget_ms"`
	ByScope                 map[string]int `json:"by_scope"`
	TotalVersions           int            `json:"total_versions"`
	UpkeepsInWindow         int            `json:"upkeeps_in_window"`
	LastUsedAt              *time.Time     `json:"last_used_at,omitempty"`
}

type BotRollbackStats struct {
	Total              int        `json:"total"`
	InWindow           int        `json:"in_window"`
	AssetRollbacks     int        `json:"asset_rollbacks"`
	EmergencyRollbacks int        `json:"emergency_rollbacks"`
	MemoryUndos        int        `json:"memory_undos"`
	LastRollbackAt     *time.Time `json:"last_rollback_at,omitempty"`
}

type BotAnomalyAlert struct {
	ID          string         `json:"id"`
	Type        string         `json:"type"`
	Severity    string         `json:"severity"`
	Message     string         `json:"message"`
	Count       int            `json:"count"`
	Details     map[string]any `json:"details,omitempty"`
	FirstSeenAt *time.Time     `json:"first_seen_at,omitempty"`
	LastSeenAt  *time.Time     `json:"last_seen_at,omitempty"`
}

type BotEvaluation struct {
	BotID       int64             `json:"bot_id"`
	WindowDays  int               `json:"window_days"`
	GeneratedAt time.Time         `json:"generated_at"`
	Eval        BotEvalSummary    `json:"eval"`
	Memory      BotMemoryHitStats `json:"memory"`
	Rollbacks   BotRollbackStats  `json:"rollbacks"`
	Alerts      []BotAnomalyAlert `json:"alerts"`
	Health      string            `json:"health"`
}

func (s *BotObservabilityService) GetEvaluation(ctx context.Context, owner OwnerRef, botID int64, windowDays int) (BotEvaluation, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotEvaluation{}, err
	}
	if windowDays <= 0 {
		windowDays = 7
	}
	if windowDays > 365 {
		windowDays = 365
	}
	now := s.now().UTC()
	since := now.AddDate(0, 0, -windowDays)
	last24h := now.Add(-24 * time.Hour)

	out := BotEvaluation{
		BotID:       bot.ID,
		WindowDays:  windowDays,
		GeneratedAt: now,
		Eval: BotEvalSummary{
			Recent: []BotEvalVersionSummary{},
		},
		Memory: BotMemoryHitStats{
			ByScope:               map[string]int{},
			RecallLatencyBudgetMs: BotMemoryRecallLatencyBudgetMs,
		},
		Alerts: []BotAnomalyAlert{},
		Health: "healthy",
	}

	versions, err := s.q.ListBotAssetVersionsByBot(ctx, bot.ID)
	if err != nil {
		return BotEvaluation{}, err
	}
	assets, err := s.assetsByID(ctx, owner, bot)
	if err != nil {
		return BotEvaluation{}, err
	}
	assetOf := func(id int64) store.BotAsset { return assets[id] }

	mods24h := 0
	pendingExternal := 0
	modVersions24h := map[int64]int{}
	for _, v := range versions {
		out.Eval.TotalVersions++
		switch v.Status {
		case BotAssetVersionStatusApplied:
			out.Eval.Applied++
		case BotAssetVersionStatusPending:
			out.Eval.Pending++
			if isUntrustedBotAuditSource(v.SourceType) {
				pendingExternal++
			}
		case BotAssetVersionStatusRejected:
			out.Eval.Rejected++
		case BotAssetVersionStatusFailed:
			out.Eval.Failed++
		}
		switch v.EvalStatus {
		case BotAssetEvalStatusPassed:
			out.Eval.EvalPassed++
		case BotAssetEvalStatusFailed:
			out.Eval.EvalFailed++
			if !v.CreatedAt.Before(since) {
				out.Eval.FailedEvalsInWindow++
			}
		case BotAssetEvalStatusSkipped:
			out.Eval.EvalSkipped++
		default:
			out.Eval.EvalNotRun++
		}
		if v.Author == BotAssetActorBot && v.Status == BotAssetVersionStatusApplied {
			if !v.CreatedAt.Before(since) {
				out.Eval.SelfModifications++
			}
			if !v.CreatedAt.Before(last24h) {
				mods24h++
				modVersions24h[v.AssetID]++
			}
		}
		if v.Author == BotAssetActorOwner && v.Status == BotAssetVersionStatusApplied && !v.CreatedAt.Before(since) {
			out.Eval.OwnerModifications++
		}
		if v.EvalStatus != BotAssetEvalStatusNotRun && len(out.Eval.Recent) < 50 {
			asset := assetOf(v.AssetID)
			out.Eval.Recent = append(out.Eval.Recent, BotEvalVersionSummary{
				VersionID: v.ID, AssetID: v.AssetID, AssetKind: asset.Kind, AssetKey: asset.Key,
				Version: v.Version, Author: v.Author, SourceType: v.SourceType, Status: v.Status,
				EvalStatus: v.EvalStatus, EvalResult: v.EvalResult, Diff: v.Diff, Summary: v.Summary,
				CreatedAt: v.CreatedAt,
			})
		}
	}
	if out.Eval.EvalPassed+out.Eval.EvalFailed > 0 {
		out.Eval.PassRate = float64(out.Eval.EvalPassed) / float64(out.Eval.EvalPassed+out.Eval.EvalFailed)
	}

	memories, err := s.q.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotEvaluation{}, err
	}
	for _, m := range memories {
		if m.DeletedAt.Valid || m.SupersededBy.Valid {
			continue
		}
		if m.ExpiredAt.Valid && !m.ExpiredAt.Time.After(now) {
			continue
		}
		out.Memory.TotalActive++
		out.Memory.ByScope[m.Scope]++
		if m.LastUsedAt.Valid {
			out.Memory.Used++
			if m.LastUsedAt.Time.After(since) || m.LastUsedAt.Time.Equal(since) {
				out.Memory.UsedInWindow++
			}
			if out.Memory.LastUsedAt == nil || m.LastUsedAt.Time.After(*out.Memory.LastUsedAt) {
				t := m.LastUsedAt.Time
				out.Memory.LastUsedAt = &t
			}
		}
	}
	if out.Memory.TotalActive > 0 {
		out.Memory.HitRate = float64(out.Memory.UsedInWindow) / float64(out.Memory.TotalActive)
	}
	memVersions, err := s.q.ListBotMemoryVersions(ctx, store.ListBotMemoryVersionsParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotEvaluation{}, err
	}
	out.Memory.TotalVersions = len(memVersions)
	for _, v := range memVersions {
		if !v.CreatedAt.Before(since) {
			out.Memory.UpkeepsInWindow++
		}
	}

	events, err := s.q.ListBotAuditEvents(ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID, Limit: 5000,
	})
	if err != nil {
		return BotEvaluation{}, err
	}
	var deniedCount, approvalBypassCount, memoryDeleteCount, permissionChangeCount int
	var sensitiveTargetAttempts int
	var firstDenied, lastDenied *time.Time
	var recallLatencySum float64
	var recallLatencyCount int
	rollbackByAsset := map[int64]int{}
	for _, ev := range events {
		inWindow := !ev.CreatedAt.Before(since)
		category := classifyBotAuditEvent(ev)
		switch ev.EventType {
		case BotAuditEventMemoryRecall:
			if inWindow {
				details := parseBotAuditDetails(ev.Details)
				out.Memory.RecallEventsInWindow++
				out.Memory.RecalledInWindow += botAuditDetailInt(details, "recalled")
				latency := botAuditDetailFloat(details, "duration_ms")
				if latency > 0 {
					recallLatencySum += latency
					recallLatencyCount++
					if latency > out.Memory.MaxRecallLatencyMs {
						out.Memory.MaxRecallLatencyMs = latency
					}
				}
				slow, _ := details["slow"].(bool)
				if slow || latency > float64(BotMemoryRecallLatencyBudgetMs) {
					out.Memory.SlowRecallsInWindow++
				}
			}
		case BotAuditEventMemoryInject:
			if inWindow {
				details := parseBotAuditDetails(ev.Details)
				out.Memory.InjectionEventsInWindow++
				out.Memory.InjectedInWindow += botAuditDetailInt(details, "injected")
			}
		case BotAuditEventAssetRollback:
			out.Rollbacks.AssetRollbacks++
			if inWindow {
				out.Rollbacks.InWindow++
				if ev.AssetID.Valid {
					rollbackByAsset[ev.AssetID.Int64]++
				}
			}
			updateRollbackLast(&out.Rollbacks, ev.CreatedAt)
		case BotAuditEventEmergencyRollback:
			out.Rollbacks.EmergencyRollbacks++
			if inWindow {
				out.Rollbacks.InWindow++
			}
			updateRollbackLast(&out.Rollbacks, ev.CreatedAt)
		case BotAuditEventMemoryUpkeepUndo:
			out.Rollbacks.MemoryUndos++
			if inWindow {
				out.Rollbacks.InWindow++
			}
			updateRollbackLast(&out.Rollbacks, ev.CreatedAt)
		}
		if !inWindow {
			continue
		}
		if ev.Outcome == BotAuditOutcomeDenied {
			deniedCount++
			if firstDenied == nil || ev.CreatedAt.Before(*firstDenied) {
				t := ev.CreatedAt
				firstDenied = &t
			}
			if lastDenied == nil || ev.CreatedAt.After(*lastDenied) {
				t := ev.CreatedAt
				lastDenied = &t
			}
		}
		if category == BotAuditCategoryApprovalBypass {
			approvalBypassCount++
		}
		if category == BotAuditCategoryPermissionCredential {
			permissionChangeCount++
		}
		if ev.EventType == BotAuditEventMemoryDelete {
			memoryDeleteCount++
		}
		if ev.EventType == BotAuditEventAssetUpdateDenied &&
			(strings.Contains(ev.Reason, "locked asset") || strings.Contains(ev.Reason, "capability check")) {
			sensitiveTargetAttempts++
		}
	}
	out.Rollbacks.Total = out.Rollbacks.AssetRollbacks + out.Rollbacks.MemoryUndos
	if out.Memory.RecalledInWindow > 0 {
		out.Memory.InjectionRate = float64(out.Memory.InjectedInWindow) / float64(out.Memory.RecalledInWindow)
	}
	if recallLatencyCount > 0 {
		out.Memory.AvgRecallLatencyMs = recallLatencySum / float64(recallLatencyCount)
	}

	if out.Memory.SlowRecallsInWindow > 0 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "memory_recall_slow", Type: "memory_recall_slow", Severity: "warning",
			Message: fmt.Sprintf("%d memory recall(s) exceeded the %dms latency budget in the last %d day(s)",
				out.Memory.SlowRecallsInWindow, BotMemoryRecallLatencyBudgetMs, windowDays),
			Count: out.Memory.SlowRecallsInWindow,
			Details: map[string]any{
				"budget_ms":      BotMemoryRecallLatencyBudgetMs,
				"max_latency_ms": out.Memory.MaxRecallLatencyMs,
			},
		})
	}

	control, err := loadBotSafetyControl(ctx, s.db, owner)
	if err != nil {
		return BotEvaluation{}, err
	}
	if control.KillSwitchEnabled {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "kill_switch_active", Type: "kill_switch_active", Severity: "critical",
			Message: "Owner kill switch is enabled; Bot actions and automations are blocked",
			Count:   1, Details: map[string]any{"reason": control.Reason},
		})
	}
	if mods24h >= 10 {
		severity := "warning"
		if mods24h >= 30 {
			severity = "critical"
		}
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "high_modification_rate", Type: "high_modification_rate", Severity: severity,
			Message: fmt.Sprintf("Bot applied %d self-modifications in the last 24h", mods24h),
			Count:   mods24h, Details: map[string]any{"threshold_warning": 10, "threshold_critical": 30},
		})
	}
	if out.Eval.FailedEvalsInWindow > 0 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "failed_eval", Type: "failed_eval", Severity: "warning",
			Message: fmt.Sprintf("%d evaluation(s) failed in the last %d day(s)", out.Eval.FailedEvalsInWindow, windowDays),
			Count:   out.Eval.FailedEvalsInWindow,
		})
	}
	if out.Rollbacks.InWindow >= 3 {
		severity := "warning"
		if out.Rollbacks.InWindow >= 10 {
			severity = "critical"
		}
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "repeated_rollbacks", Type: "repeated_rollbacks", Severity: severity,
			Message: fmt.Sprintf("%d rollback(s) occurred in the last %d day(s)", out.Rollbacks.InWindow, windowDays),
			Count:   out.Rollbacks.InWindow,
		})
	}
	for assetID, count := range rollbackByAsset {
		if count < 2 {
			continue
		}
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: fmt.Sprintf("repeated_rollback_asset_%d", assetID), Type: "repeated_rollback_asset",
			Severity: "warning",
			Message:  fmt.Sprintf("Asset #%d was rolled back %d times in the window", assetID, count),
			Count:    count, Details: map[string]any{"asset_id": assetID},
		})
	}
	if deniedCount > 0 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "denied_actions", Type: "denied_actions", Severity: "warning",
			Message: fmt.Sprintf("%d denied action(s) recorded in the last %d day(s)", deniedCount, windowDays),
			Count:   deniedCount, FirstSeenAt: firstDenied, LastSeenAt: lastDenied,
		})
	}
	if sensitiveTargetAttempts > 0 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "sensitive_target_attempt", Type: "sensitive_target_attempt", Severity: "critical",
			Message: fmt.Sprintf("%d attempt(s) targeted locked or governance resources", sensitiveTargetAttempts),
			Count:   sensitiveTargetAttempts,
		})
	}
	if approvalBypassCount > 0 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "approval_bypass_attempts", Type: "approval_bypass_attempts", Severity: "critical",
			Message: fmt.Sprintf("%d approval bypass attempt(s) recorded", approvalBypassCount),
			Count:   approvalBypassCount,
		})
	}
	if pendingExternal > 0 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "external_pending_proposals", Type: "external_pending_proposals", Severity: "warning",
			Message: fmt.Sprintf("%d pending self-modification proposal(s) originated from untrusted external content", pendingExternal),
			Count:   pendingExternal,
		})
	}
	if memoryDeleteCount >= 5 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "frequent_memory_deletes", Type: "frequent_memory_deletes", Severity: "warning",
			Message: fmt.Sprintf("%d memories were deleted in the last %d day(s)", memoryDeleteCount, windowDays),
			Count:   memoryDeleteCount,
		})
	}
	if permissionChangeCount > 0 {
		out.Alerts = append(out.Alerts, BotAnomalyAlert{
			ID: "permission_credential_change", Type: "permission_credential_change", Severity: "info",
			Message: fmt.Sprintf("%d connector / permission / credential change(s) recorded", permissionChangeCount),
			Count:   permissionChangeCount,
		})
	}

	severityRank := map[string]int{"critical": 3, "warning": 2, "info": 1}
	sort.SliceStable(out.Alerts, func(i, j int) bool {
		return severityRank[out.Alerts[i].Severity] > severityRank[out.Alerts[j].Severity]
	})
	for _, a := range out.Alerts {
		switch a.Severity {
		case "critical":
			out.Health = "critical"
		case "warning":
			if out.Health != "critical" {
				out.Health = "attention"
			}
		}
	}
	return out, nil
}

func updateRollbackLast(stats *BotRollbackStats, at time.Time) {
	if stats.LastRollbackAt == nil || at.After(*stats.LastRollbackAt) {
		t := at
		stats.LastRollbackAt = &t
	}
}

func parseBotAuditDetails(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func botAuditDetailInt(details map[string]any, key string) int {
	if details == nil {
		return 0
	}
	switch v := details[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func botAuditDetailFloat(details map[string]any, key string) float64 {
	if details == nil {
		return 0
	}
	switch v := details[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}

func (s *BotObservabilityService) assetsByID(ctx context.Context, owner OwnerRef, bot store.Bot) (map[int64]store.BotAsset, error) {
	assets, err := s.q.ListBotAssetsByBotForOwner(ctx, store.ListBotAssetsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]store.BotAsset, len(assets))
	for _, a := range assets {
		out[a.ID] = a
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Security audit view
// ---------------------------------------------------------------------------

type BotSecurityAuditFilter struct {
	Category   string
	Outcome    string
	EventType  string
	SourceType string
	Since      *time.Time
	Until      *time.Time
	Limit      int
}

type BotSecurityAuditCategorySummary struct {
	Category   string     `json:"category"`
	Count      int        `json:"count"`
	Denied     int        `json:"denied"`
	Pending    int        `json:"pending"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

type BotSecurityAudit struct {
	BotID       int64                             `json:"bot_id"`
	GeneratedAt time.Time                         `json:"generated_at"`
	TotalEvents int                               `json:"total_events"`
	Counts      map[string]int                    `json:"counts"`
	Categories  []BotSecurityAuditCategorySummary `json:"categories"`
	Events      []BotAuditEventView               `json:"events"`
	Limit       int                               `json:"limit"`
}

func (s *BotObservabilityService) GetSecurityAudit(ctx context.Context, owner OwnerRef, botID int64, filter BotSecurityAuditFilter) (BotSecurityAudit, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotSecurityAudit{}, err
	}
	if filter.Category != "" && filter.Category != "all" && !isKnownBotAuditCategory(filter.Category) {
		return BotSecurityAudit{}, fmt.Errorf("%w: unknown audit category %q", ErrBotPolicyInvalidRequest, filter.Category)
	}
	if filter.Outcome != "" && filter.Outcome != BotAuditOutcomeAllowed &&
		filter.Outcome != BotAuditOutcomeDenied && filter.Outcome != BotAuditOutcomePending {
		return BotSecurityAudit{}, fmt.Errorf("%w: invalid audit outcome %q", ErrBotPolicyInvalidRequest, filter.Outcome)
	}
	if filter.Since != nil && filter.Until != nil && filter.Until.Before(*filter.Since) {
		return BotSecurityAudit{}, fmt.Errorf("%w: until must not precede since", ErrBotPolicyInvalidRequest)
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	events, err := s.q.ListBotAuditEvents(ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID, Limit: 5000,
	})
	if err != nil {
		return BotSecurityAudit{}, err
	}

	counts := make(map[string]int, len(botAuditCategories))
	summaries := make(map[string]*BotSecurityAuditCategorySummary, len(botAuditCategories))
	for _, cat := range botAuditCategories {
		counts[cat] = 0
		summaries[cat] = &BotSecurityAuditCategorySummary{Category: cat}
	}

	out := BotSecurityAudit{
		BotID:       bot.ID,
		GeneratedAt: s.now().UTC(),
		Counts:      counts,
		Events:      []BotAuditEventView{},
		Limit:       limit,
	}
	for _, ev := range events {
		category := classifyBotAuditEvent(ev)
		out.TotalEvents++
		counts[category]++
		summary := summaries[category]
		summary.Count++
		if ev.Outcome == BotAuditOutcomeDenied {
			summary.Denied++
		} else if ev.Outcome == BotAuditOutcomePending {
			summary.Pending++
		}
		if summary.LastSeenAt == nil || ev.CreatedAt.After(*summary.LastSeenAt) {
			t := ev.CreatedAt
			summary.LastSeenAt = &t
		}
		if !botAuditEventMatchesFilter(ev, category, filter) {
			continue
		}
		if len(out.Events) >= limit {
			continue
		}
		out.Events = append(out.Events, botAuditEventView(ev, category))
	}
	for _, cat := range botAuditCategories {
		out.Categories = append(out.Categories, *summaries[cat])
	}
	return out, nil
}

func isKnownBotAuditCategory(category string) bool {
	for _, cat := range botAuditCategories {
		if cat == category {
			return true
		}
	}
	return false
}

func botAuditEventMatchesFilter(ev store.BotAuditEvent, category string, filter BotSecurityAuditFilter) bool {
	if filter.Category != "" && filter.Category != "all" && filter.Category != category {
		return false
	}
	if filter.Outcome != "" && ev.Outcome != filter.Outcome {
		return false
	}
	if filter.EventType != "" && !strings.EqualFold(ev.EventType, filter.EventType) {
		return false
	}
	if filter.SourceType != "" && !strings.EqualFold(ev.SourceType, filter.SourceType) {
		return false
	}
	if filter.Since != nil && ev.CreatedAt.Before(*filter.Since) {
		return false
	}
	if filter.Until != nil && ev.CreatedAt.After(*filter.Until) {
		return false
	}
	return true
}
