package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	cron "github.com/robfig/cron/v3"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Unified schedule overview.
//
// The sidebar "定时任务" panel aggregates every scheduling source in one read
// model: Bot automations, workspace_schedules (including managed tasks),
// Agent-engine-native schedules (e.g. Claude Code's
// .claude/scheduled_tasks.json) and project/system maintenance schedules.
// Owners are always isolated by the caller (owner-scoped queries); native
// files are only read from validated workspace directories.

const (
	ScheduleSourceBotAutomation = "bot_automation"
	ScheduleSourceWorkspace     = "workspace_schedule"
	ScheduleSourceManagedTask   = "managed_task"
	ScheduleSourceAgentNative   = "agent_native"
	ScheduleSourceProjectSystem = "project_system"

	// ManagedTaskProjectName mirrors api.managedTaskProjectName: the per-owner
	// backing project that collects managed-task workspaces. A schedule bound to
	// a repo-less workspace in that project is classified as a managed task.
	ManagedTaskProjectName = "定时任务"

	ScheduleStatusActive    = "active"
	ScheduleStatusPaused    = "paused"
	ScheduleStatusRunning   = "running"
	ScheduleStatusCompleted = "completed"
	ScheduleStatusFailed    = "failed"

	scheduleManageableBot       = "bot"
	scheduleManageableWorkspace = "workspace"
	scheduleManageableProject   = "project"
	scheduleManageableEngine    = "engine"
	scheduleManageableSystem    = "system"

	scheduleReadOnlyEngineManaged   = "engine_managed"
	scheduleReadOnlyProjectSettings = "managed_in_project_settings"
	scheduleReadOnlySystemConfig    = "configured_in_settings"
)

var ErrScheduleOverviewWorkspaceNotFound = errors.New("schedule overview: workspace not found")

var scheduleSourceOrder = []string{
	ScheduleSourceBotAutomation,
	ScheduleSourceWorkspace,
	ScheduleSourceManagedTask,
	ScheduleSourceAgentNative,
	ScheduleSourceProjectSystem,
}

// ScheduleOverviewRuntime is the live scheduler view used to drop "zombie"
// rows (DB says enabled, scheduler has no live registration). *scheduler.Scheduler
// satisfies it.
type ScheduleOverviewRuntime interface {
	IsWorkspaceScheduleRegistered(scheduleID int64) bool
	IsBotAutomationRegistered(automationID int64) bool
	IsSystemJobRegistered(kind string) bool
}

// ScheduleOverviewSystemConfig carries the global system job configuration the
// overview reports under the project/system group.
type ScheduleOverviewSystemConfig struct {
	IntegrationHealthEnabled   bool
	IntegrationHealthSweepCron string
	BotMemoryUpkeepInterval    time.Duration
}

type ScheduleOverviewCapabilities struct {
	CanToggle      bool   `json:"can_toggle"`
	CanEdit        bool   `json:"can_edit"`
	CanTrigger     bool   `json:"can_trigger"`
	CanDelete      bool   `json:"can_delete"`
	CanViewHistory bool   `json:"can_view_history"`
	CanPause       bool   `json:"can_pause"`
	CanResume      bool   `json:"can_resume"`
	ReadOnly       bool   `json:"read_only"`
	ManageableBy   string `json:"manageable_by,omitempty"`
	ReadOnlyReason string `json:"read_only_reason,omitempty"`
}

type ScheduleOverviewItem struct {
	Key           string                       `json:"key"`
	Source        string                       `json:"source"`
	SourceID      string                       `json:"source_id"`
	Kind          string                       `json:"kind,omitempty"`
	Name          string                       `json:"name"`
	Description   string                       `json:"description,omitempty"`
	ScheduleKind  string                       `json:"schedule_kind"`
	Expression    string                       `json:"expression,omitempty"`
	Timezone      string                       `json:"timezone,omitempty"`
	Enabled       bool                         `json:"enabled"`
	Status        string                       `json:"status"`
	NextRunAt     *time.Time                   `json:"next_run_at"`
	LastRunAt     *time.Time                   `json:"last_run_at"`
	LastRunStatus string                       `json:"last_run_status,omitempty"`
	LastError     string                       `json:"last_error,omitempty"`
	TriggerKind   string                       `json:"trigger_kind"`
	ActionType    string                       `json:"action_type,omitempty"`
	ActionSummary string                       `json:"action_summary,omitempty"`
	ActionKind    string                       `json:"action_kind,omitempty"`
	WorkspaceID   *int64                       `json:"session_id,omitempty"`
	WorkspaceName string                       `json:"workspace_name,omitempty"`
	ProjectID     *int64                       `json:"project_id,omitempty"`
	ProjectName   string                       `json:"project_name,omitempty"`
	BotID         *int64                       `json:"bot_id,omitempty"`
	BotName       string                       `json:"bot_name,omitempty"`
	Scope         string                       `json:"scope,omitempty"`
	SessionID     string                       `json:"agent_session_id,omitempty"`
	Engine        string                       `json:"engine,omitempty"`
	StoragePath   string                       `json:"storage_path,omitempty"`
	Capabilities  ScheduleOverviewCapabilities `json:"capabilities"`
	CreatedAt     *time.Time                   `json:"created_at,omitempty"`
	UpdatedAt     *time.Time                   `json:"updated_at,omitempty"`
}

type ScheduleOverviewGroup struct {
	Source string                 `json:"source"`
	Count  int                    `json:"count"`
	Items  []ScheduleOverviewItem `json:"items"`
}

type ScheduleOverviewStats struct {
	Total    int `json:"total"`
	Enabled  int `json:"enabled"`
	Upcoming int `json:"upcoming"`
	Failed   int `json:"failed"`
}

type ScheduleOverview struct {
	GeneratedAt time.Time               `json:"generated_at"`
	Scope       string                  `json:"scope"`
	BotID       *int64                  `json:"bot_id,omitempty"`
	WorkspaceID *int64                  `json:"session_id,omitempty"`
	Stats       ScheduleOverviewStats   `json:"stats"`
	Groups      []ScheduleOverviewGroup `json:"groups"`
	Items       []ScheduleOverviewItem  `json:"items"`
}

// ScheduleOverviewService builds the unified overview read model.
type ScheduleOverviewService struct {
	q       *store.Queries
	db      *store.DB
	dataDir string
	runtime ScheduleOverviewRuntime
	system  ScheduleOverviewSystemConfig
	now     func() time.Time
}

func NewScheduleOverviewService(q *store.Queries, db *sql.DB, dataDir string) *ScheduleOverviewService {
	return &ScheduleOverviewService{
		q:       q,
		db:      store.Wrap(db),
		dataDir: dataDir,
		now:     time.Now,
	}
}

func (s *ScheduleOverviewService) SetRuntime(rt ScheduleOverviewRuntime) { s.runtime = rt }

func (s *ScheduleOverviewService) SetSystemConfig(cfg ScheduleOverviewSystemConfig) {
	s.system = cfg
}

func (s *ScheduleOverviewService) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

// OverviewForBot aggregates every schedule source reachable from one Bot:
// the Bot's automations, its workspaces' schedules and native engine files,
// owner-scoped managed tasks, and related project/system maintenance schedules.
func (s *ScheduleOverviewService) OverviewForBot(ctx context.Context, owner OwnerRef, botID int64) (ScheduleOverview, error) {
	if err := normalizeOwner(owner); err != nil {
		return ScheduleOverview{}, err
	}
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID:        botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ScheduleOverview{}, ErrBotNotFound
	}
	if err != nil {
		return ScheduleOverview{}, err
	}

	now := s.now()
	collector := newOverviewCollector()
	seenScheduleIDs := map[int64]bool{}

	// 1. Bot automations.
	autos, err := s.collectBotAutomations(ctx, owner, bot, now)
	if err != nil {
		return ScheduleOverview{}, err
	}
	for _, item := range autos {
		collector.add(item)
	}

	projectIDs := map[int64]bool{}
	addProject := func(id int64) {
		if id <= 0 {
			return
		}
		p, perr := s.q.GetProject(ctx, id)
		if perr != nil || p.OwnerType != owner.Type || p.OwnerID != owner.ID {
			return
		}
		projectIDs[p.ID] = true
	}

	// Bot-linked projects (for the project/system group).
	if links, lerr := s.q.ListBotProjects(ctx, bot.ID); lerr == nil {
		for _, l := range links {
			addProject(l.ProjectID)
		}
	}
	if bot.DefaultProjectID.Valid {
		addProject(bot.DefaultProjectID.Int64)
	}

	// 2. Workspaces owned by this Bot: main workspace + task workspaces.
	for _, wsID := range s.botWorkspaceIDs(ctx, owner, bot) {
		ws, werr := s.q.GetSession(ctx, wsID)
		if werr != nil {
			continue
		}
		if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID || ws.Status == SessionStatusArchived {
			continue
		}
		meta := s.loadWorkspaceMeta(ctx, owner, ws)
		if meta.hasProject {
			projectIDs[meta.projectID] = true
		}

		schedules, serr := s.q.ListSessionSessionSchedules(ctx, ws.ID)
		if serr != nil {
			slog.Warn("schedule overview: list schedules failed", "workspace_id", ws.ID, "err", serr)
			continue
		}
		for _, sched := range schedules {
			item, ok := s.workspaceScheduleItem(ctx, owner, meta, sched, now)
			if !ok {
				continue
			}
			seenScheduleIDs[sched.ID] = true
			collector.add(item)
		}

		for _, item := range s.collectAgentNative(owner, meta, now) {
			collector.add(item)
		}
	}

	// 3. Owner-scoped managed tasks (schedules bound to repo-less workspaces in
	// the per-owner 定时任务 project) — included even when the task workspace is
	// not one of this Bot's task workspaces.
	managedProjectIDs := s.managedProjectIDs(ctx, owner)
	for _, projectID := range managedProjectIDs {
		projectIDs[projectID] = true
		for _, wsID := range s.workspaceIDsForProject(ctx, owner, projectID) {
			ws, werr := s.q.GetSession(ctx, wsID)
			if werr != nil {
				continue
			}
			meta := s.loadWorkspaceMeta(ctx, owner, ws)
			meta.isManaged = true
			schedules, serr := s.q.ListSessionSessionSchedules(ctx, ws.ID)
			if serr != nil {
				continue
			}
			for _, sched := range schedules {
				if seenScheduleIDs[sched.ID] {
					continue
				}
				item, ok := s.workspaceScheduleItem(ctx, owner, meta, sched, now)
				if !ok {
					continue
				}
				seenScheduleIDs[sched.ID] = true
				collector.add(item)
			}
		}
	}

	// 4. Project/system maintenance schedules.
	ids := make([]int64, 0, len(projectIDs))
	for id := range projectIDs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, item := range s.collectProjectSystemItems(ctx, owner, ids, true, now) {
		collector.add(item)
	}

	return buildScheduleOverview("bot", &bot.ID, nil, collector.items, now), nil
}

// OverviewForWorkspace aggregates the sources visible from one workspace:
// its own schedules (classified as workspace schedule or managed task), its
// local Agent-native schedule files, and the linked project/system schedules.
func (s *ScheduleOverviewService) OverviewForWorkspace(ctx context.Context, owner OwnerRef, workspaceID int64) (ScheduleOverview, error) {
	if err := normalizeOwner(owner); err != nil {
		return ScheduleOverview{}, err
	}
	ws, err := s.q.GetSession(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ScheduleOverview{}, ErrScheduleOverviewWorkspaceNotFound
	}
	if err != nil {
		return ScheduleOverview{}, err
	}
	if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return ScheduleOverview{}, ErrScheduleOverviewWorkspaceNotFound
	}

	now := s.now()
	collector := newOverviewCollector()
	meta := s.loadWorkspaceMeta(ctx, owner, ws)

	// Bot automations belonging to the Bot that owns this workspace, plus any
	// owner automation explicitly targeting this workspace.
	relatedBots := s.botIDsForWorkspace(ctx, owner, ws.ID)
	if allBots, berr := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	}); berr == nil {
		for _, bot := range allBots {
			autos, aerr := s.collectBotAutomations(ctx, owner, bot, now)
			if aerr != nil {
				continue
			}
			related := relatedBots[bot.ID]
			for _, item := range autos {
				if !related && (item.WorkspaceID == nil || *item.WorkspaceID != ws.ID) {
					continue
				}
				collector.add(item)
			}
		}
	}

	schedules, err := s.q.ListSessionSessionSchedules(ctx, ws.ID)
	if err != nil {
		return ScheduleOverview{}, err
	}
	for _, sched := range schedules {
		item, ok := s.workspaceScheduleItem(ctx, owner, meta, sched, now)
		if !ok {
			continue
		}
		collector.add(item)
	}

	for _, item := range s.collectAgentNative(owner, meta, now) {
		collector.add(item)
	}

	var projectIDs []int64
	if meta.hasProject && meta.ownerMatches(owner) {
		projectIDs = append(projectIDs, meta.projectID)
	}
	for _, item := range s.collectProjectSystemItems(ctx, owner, projectIDs, false, now) {
		collector.add(item)
	}

	return buildScheduleOverview("workspace", nil, &ws.ID, collector.items, now), nil
}

// OverviewForOwner aggregates every scheduling source owned by one owner
// across all of its Bots, workspaces, managed tasks, Agent-native files and
// project/system jobs.
func (s *ScheduleOverviewService) OverviewForOwner(ctx context.Context, owner OwnerRef) (ScheduleOverview, error) {
	return s.OverviewForOwners(ctx, []OwnerRef{owner})
}

// OverviewForOwners aggregates several owners (e.g. personal + orgs the caller
// belongs to). Items are deduplicated by key so shared system jobs appear once.
func (s *ScheduleOverviewService) OverviewForOwners(ctx context.Context, owners []OwnerRef) (ScheduleOverview, error) {
	now := s.now()
	collector := newOverviewCollector()
	for _, owner := range owners {
		items, err := s.collectOwnerItems(ctx, owner, now)
		if err != nil {
			return ScheduleOverview{}, err
		}
		for _, item := range items {
			collector.add(item)
		}
	}
	scope := "global"
	if len(owners) == 1 {
		scope = "owner"
	}
	return buildScheduleOverview(scope, nil, nil, collector.items, now), nil
}

func (s *ScheduleOverviewService) collectOwnerItems(ctx context.Context, owner OwnerRef, now time.Time) ([]ScheduleOverviewItem, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	collector := newOverviewCollector()
	seenWorkspaces := map[int64]bool{}
	seenSchedules := map[int64]bool{}
	projectIDs := map[int64]bool{}

	handleWorkspace := func(wsID int64) {
		if wsID <= 0 || seenWorkspaces[wsID] {
			return
		}
		seenWorkspaces[wsID] = true
		ws, werr := s.q.GetSession(ctx, wsID)
		if werr != nil {
			return
		}
		if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID || ws.Status == SessionStatusArchived {
			return
		}
		meta := s.loadWorkspaceMeta(ctx, owner, ws)
		if meta.hasProject {
			projectIDs[meta.projectID] = true
		}
		schedules, serr := s.q.ListSessionSessionSchedules(ctx, ws.ID)
		if serr != nil {
			slog.Warn("schedule overview: list schedules failed", "workspace_id", ws.ID, "err", serr)
			return
		}
		for _, sched := range schedules {
			if seenSchedules[sched.ID] {
				continue
			}
			item, ok := s.workspaceScheduleItem(ctx, owner, meta, sched, now)
			if !ok {
				continue
			}
			seenSchedules[sched.ID] = true
			collector.add(item)
		}
		for _, item := range s.collectAgentNative(owner, meta, now) {
			collector.add(item)
		}
	}

	bots, err := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	for _, bot := range bots {
		autos, aerr := s.collectBotAutomations(ctx, owner, bot, now)
		if aerr != nil {
			return nil, aerr
		}
		for _, item := range autos {
			collector.add(item)
		}
		for _, wsID := range s.botWorkspaceIDs(ctx, owner, bot) {
			handleWorkspace(wsID)
		}
	}

	ownerSessions, err := s.q.ListSessionsByOwner(ctx, store.ListSessionsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	for _, ws := range ownerSessions {
		handleWorkspace(ws.ID)
	}

	for _, projectID := range s.managedProjectIDs(ctx, owner) {
		projectIDs[projectID] = true
	}
	if projects, perr := s.q.ListProjectsByOwner(ctx, store.ListProjectsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	}); perr == nil {
		for _, p := range projects {
			projectIDs[p.ID] = true
		}
	} else {
		slog.Warn("schedule overview: list owner projects failed", "err", perr)
	}

	ids := make([]int64, 0, len(projectIDs))
	for id := range projectIDs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, item := range s.collectProjectSystemItems(ctx, owner, ids, len(bots) > 0, now) {
		collector.add(item)
	}
	return collector.items, nil
}

// ---------------------------------------------------------------------------
// Bot automations
// ---------------------------------------------------------------------------

func (s *ScheduleOverviewService) collectBotAutomations(ctx context.Context, owner OwnerRef, bot store.Bot, now time.Time) ([]ScheduleOverviewItem, error) {
	rows, err := s.q.ListBotAutomationsByBotForOwner(ctx, store.ListBotAutomationsByBotForOwnerParams{
		BotID:     bot.ID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	items := make([]ScheduleOverviewItem, 0, len(rows))
	botID := bot.ID
	for _, auto := range rows {
		enabled := auto.Enabled != 0
		spec, _ := ParseBotScheduleSpec(auto.ScheduleSpec)
		trig, _ := ParseBotTriggerSpec(auto.TriggerSpec)
		act, actErr := ParseBotActionSpec(auto.ActionSpec)

		// Zombie guard: an enabled time-based automation must have a live
		// scheduler registration. Event/manual automations are driven by the
		// event bus instead, so they are not checked here.
		if enabled && spec.Type != "" && s.runtime != nil && !s.runtime.IsBotAutomationRegistered(auto.ID) {
			continue
		}

		item := ScheduleOverviewItem{
			Key:          fmt.Sprintf("%s:%d", ScheduleSourceBotAutomation, auto.ID),
			Source:       ScheduleSourceBotAutomation,
			SourceID:     strconv.FormatInt(auto.ID, 10),
			BotID:        &botID,
			BotName:      bot.Name,
			Name:         auto.Name,
			Enabled:      enabled,
			NextRunAt:    nil,
			Capabilities: manageableCapabilities(scheduleManageableBot),
			CreatedAt:    scheduleTimePtr(auto.CreatedAt),
			UpdatedAt:    scheduleTimePtr(auto.UpdatedAt),
		}

		switch {
		case spec.Type != "":
			item.ScheduleKind = spec.Type
			item.TriggerKind = "schedule"
			item.Timezone = spec.Timezone
			if spec.Type == BotScheduleRRule {
				item.Expression = spec.RRule
			} else if expr, ok := spec.CronExpression(); ok {
				item.Expression = stripCronTZPrefix(expr)
			}
		case trig.HasEventTrigger():
			item.ScheduleKind = "event"
			item.TriggerKind = trig.Type
			if item.TriggerKind == "" || item.TriggerKind == "all" {
				item.TriggerKind = "event"
			}
			evs := append(append([]string{}, trig.Events...), trig.Categories...)
			item.Expression = strings.Join(evs, ", ")
			if item.Expression == "" && trig.Type == "webhook" {
				item.Expression = "webhook"
			}
		default:
			item.ScheduleKind = "manual"
			item.TriggerKind = "manual"
		}

		if enabled && spec.Type != "" {
			if next, ok, nerr := NextBotAutomationRun(spec, now); nerr == nil && ok {
				item.NextRunAt = &next
			} else if auto.NextRunAt.Valid {
				item.NextRunAt = scheduleTimePtr(auto.NextRunAt.Time)
			}
		}

		if auto.LastRunAt.Valid {
			item.LastRunAt = scheduleTimePtr(auto.LastRunAt.Time)
		}
		if runs, rerr := s.q.ListBotAutomationRunsByAutomationForOwner(ctx, store.ListBotAutomationRunsByAutomationForOwnerParams{
			AutomationID: auto.ID,
			BotID:        bot.ID,
			OwnerType:    owner.Type,
			OwnerID:      owner.ID,
			Limit:        1,
		}); rerr == nil && len(runs) > 0 {
			latest := runs[0]
			item.LastRunStatus = latest.Status
			if latest.Error != "" {
				item.LastError = truncateScheduleText(latest.Error, 300)
			} else if latest.Hint != "" {
				item.LastError = truncateScheduleText(latest.Hint, 300)
			}
			if item.LastRunAt == nil && !latest.CreatedAt.IsZero() {
				item.LastRunAt = scheduleTimePtr(latest.CreatedAt)
			}
		}

		switch {
		case !enabled:
			item.Status = ScheduleStatusPaused
		case isFailedAutomationRunStatus(item.LastRunStatus):
			item.Status = ScheduleStatusFailed
		case item.LastRunStatus == BotAutomationRunRunning || item.LastRunStatus == BotAutomationRunQueued:
			item.Status = ScheduleStatusRunning
		default:
			item.Status = ScheduleStatusActive
		}

		if actErr == nil {
			item.ActionType = act.Type
			item.ActionSummary = summarizeBotAutomationAction(act, auto.Name)
			item.Description = truncateScheduleText(firstNonEmptyString(act.Description, act.Prompt, act.Message, act.Summary), 240)
		}

		if auto.ProjectID.Valid {
			if p, perr := s.q.GetProject(ctx, auto.ProjectID.Int64); perr == nil && p.OwnerType == owner.Type && p.OwnerID == owner.ID {
				item.ProjectID = scheduleInt64Ptr(p.ID)
				item.ProjectName = p.Name
			}
		}
		if trig.SessionID > 0 {
			if ws, werr := s.q.GetSession(ctx, trig.SessionID); werr == nil && ws.OwnerType == owner.Type && ws.OwnerID == owner.ID {
				item.WorkspaceID = scheduleInt64Ptr(ws.ID)
				item.WorkspaceName = ws.Title
			}
		}

		items = append(items, item)
	}
	return items, nil
}

func summarizeBotAutomationAction(act BotActionSpec, automationName string) string {
	summary := act.Type
	switch act.Type {
	case BotAutomationActionCreateTask:
		title := firstNonEmptyString(act.Title, automationName)
		kind := act.TaskType
		if kind == "" {
			kind = BotTaskTypeAgent
		}
		if title != "" {
			summary = fmt.Sprintf("%s · %s (%s)", act.Type, truncateScheduleText(title, 60), kind)
		}
	case BotAutomationActionSendMainMessage,
		BotAutomationActionSendIMMessage,
		BotAutomationActionSendIMNotification,
		BotAutomationActionSendIMApproval:
		if act.Message != "" {
			summary = fmt.Sprintf("%s · %s", act.Type, truncateScheduleText(act.Message, 80))
		}
	case BotAutomationActionCallSkill:
		if act.SkillKey != "" {
			summary = fmt.Sprintf("%s · %s", act.Type, act.SkillKey)
		}
	case BotAutomationActionCallConnector:
		conn := firstNonEmptyString(act.Connector, act.Operation)
		if conn != "" {
			summary = fmt.Sprintf("%s · %s", act.Type, conn)
		}
	case BotAutomationActionUpdateOpsDraft:
		key := firstNonEmptyString(act.AssetKey, act.AssetKind)
		if key != "" {
			summary = fmt.Sprintf("%s · %s", act.Type, key)
		}
	}
	return truncateScheduleText(summary, 180)
}

func isFailedAutomationRunStatus(status string) bool {
	switch status {
	case BotAutomationRunFailed,
		BotAutomationRunBlocked,
		BotAutomationRunRateLimited,
		BotAutomationRunConcurrencyLimited,
		BotAutomationRunBudgetExceeded:
		return true
	default:
		return false
	}
}

func stripCronTZPrefix(expr string) string {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "CRON_TZ=") {
		if idx := strings.Index(expr, " "); idx > 0 {
			return strings.TrimSpace(expr[idx+1:])
		}
	}
	if strings.HasPrefix(expr, "TZ=") {
		if idx := strings.Index(expr, " "); idx > 0 {
			return strings.TrimSpace(expr[idx+1:])
		}
	}
	return expr
}

// ---------------------------------------------------------------------------
// Workspace schedules / managed tasks
// ---------------------------------------------------------------------------

type workspaceMeta struct {
	ws           store.Session
	projectID    int64
	projectName  string
	projectOwner OwnerRef
	hasProject   bool
	botID        int64
	botName      string
	hasBot       bool
	hasWorktrees bool
	isManaged    bool
}

func (m workspaceMeta) ownerMatches(owner OwnerRef) bool {
	return m.hasProject && m.projectOwner.Type == owner.Type && m.projectOwner.ID == owner.ID
}

func (s *ScheduleOverviewService) loadWorkspaceMeta(ctx context.Context, owner OwnerRef, ws store.Session) workspaceMeta {
	meta := workspaceMeta{ws: ws}
	if s.db == nil {
		return meta
	}
	if botID, botName, ok := s.workspaceBotAttribution(ctx, owner, ws); ok {
		meta.botID = botID
		meta.botName = botName
		meta.hasBot = true
	}
	var projectID int64
	var name, ownerType string
	var ownerID int64
	err := s.db.QueryRowContext(ctx, `
		SELECT s.project_id, p.name, p.owner_type, p.owner_id
		FROM sessions s
		JOIN projects p ON p.id = s.project_id
		WHERE s.id = ?`, ws.ID).Scan(&projectID, &name, &ownerType, &ownerID)
	if err == nil {
		meta.projectID = projectID
		meta.projectName = name
		meta.projectOwner = OwnerRef{Type: ownerType, ID: ownerID}
		meta.hasProject = true
		if ownerType == owner.Type && ownerID == owner.ID && name == ManagedTaskProjectName {
			var worktrees int
			if werr := s.db.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM session_worktrees WHERE session_id = ?`, ws.ID).Scan(&worktrees); werr == nil {
				meta.hasWorktrees = worktrees > 0
			}
			meta.isManaged = !meta.hasWorktrees
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("schedule overview: load workspace project failed", "workspace_id", ws.ID, "err", err)
	}
	return meta
}

// workspaceBotAttribution resolves the Bot a workspace belongs to, always
// scoped to owner. It prefers the direct sessions.bot_id binding, falls back
// to the unique Bot owning the session, and finally walks parent sessions so
// managed tasks spawned from a Bot conversation inherit that Bot.
func (s *ScheduleOverviewService) workspaceBotAttribution(ctx context.Context, owner OwnerRef, ws store.Session) (int64, string, bool) {
	if s.db == nil {
		return 0, "", false
	}
	lookup := func(botID int64) (int64, string, bool) {
		if botID <= 0 {
			return 0, "", false
		}
		var id int64
		var name string
		err := s.db.QueryRowContext(ctx, `
			SELECT id, name FROM bots
			WHERE id = ? AND owner_type = ? AND owner_id = ?`,
			botID, owner.Type, owner.ID).Scan(&id, &name)
		if err != nil {
			return 0, "", false
		}
		return id, name, true
	}
	if ws.BotID.Valid {
		if id, name, ok := lookup(ws.BotID.Int64); ok {
			return id, name, true
		}
	}
	if ws.OwnerType == owner.Type && ws.OwnerID == owner.ID {
		rows, err := s.db.QueryContext(ctx, `
			SELECT b.id, b.name FROM bots b
			WHERE b.owner_type = ? AND b.owner_id = ?
			  AND EXISTS (
			    SELECT 1 FROM sessions t WHERE t.bot_id = b.id AND t.id = ?
			  )`, owner.Type, owner.ID, ws.ID)
		if err == nil {
			var matchedID int64
			var matchedName string
			count := 0
			for rows.Next() {
				var id int64
				var name string
				if scanErr := rows.Scan(&id, &name); scanErr == nil {
					matchedID, matchedName = id, name
					count++
				}
			}
			rows.Close()
			if count == 1 {
				return matchedID, matchedName, true
			}
		}
		// Walk ancestors to inherit Bot ownership (e.g. managed tasks created
		// from a Bot conversation).
		if s.q == nil {
			return 0, "", false
		}
		parentID := ws.ParentSessionID
		seen := map[int64]bool{ws.ID: true}
		for depth := 0; depth < 5 && parentID.Valid && parentID.Int64 > 0; depth++ {
			pid := parentID.Int64
			if seen[pid] {
				break
			}
			seen[pid] = true
			parent, perr := s.q.GetSession(ctx, pid)
			if perr != nil {
				break
			}
			if parent.OwnerType != owner.Type || parent.OwnerID != owner.ID {
				break
			}
			if parent.BotID.Valid {
				if id, name, ok := lookup(parent.BotID.Int64); ok {
					return id, name, true
				}
			}
			parentID = parent.ParentSessionID
		}
	}
	return 0, "", false
}

func (s *ScheduleOverviewService) botWorkspaceIDs(ctx context.Context, owner OwnerRef, bot store.Bot) []int64 {
	seen := map[int64]bool{}
	ids := make([]int64, 0, 4)
	add := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if bot.MainSessionID.Valid {
		add(bot.MainSessionID.Int64)
	}
	tasks, err := s.q.ListSessionsByBotForOwner(ctx, store.ListSessionsByBotForOwnerParams{
		BotID:     bot.ID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err == nil {
		for _, t := range tasks {
			if true {
				add(t.ID)
			}
		}
	}
	return ids
}

func (s *ScheduleOverviewService) botIDsForWorkspace(ctx context.Context, owner OwnerRef, workspaceID int64) map[int64]bool {
	out := map[int64]bool{}
	if s.db == nil {
		return out
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT b.id FROM bots b
		WHERE b.owner_type = ? AND b.owner_id = ?
		  AND EXISTS (
		    SELECT 1 FROM sessions t WHERE t.bot_id = b.id AND t.id = ?
		  )`, owner.Type, owner.ID, workspaceID, workspaceID)
	if err != nil {
		slog.Warn("schedule overview: list workspace bots failed", "workspace_id", workspaceID, "err", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			out[id] = true
		}
	}
	return out
}

func (s *ScheduleOverviewService) managedProjectIDs(ctx context.Context, owner OwnerRef) []int64 {
	if s.db == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id FROM projects
		WHERE owner_type = ? AND owner_id = ? AND name = ?
		ORDER BY id ASC`, owner.Type, owner.ID, ManagedTaskProjectName)
	if err != nil {
		slog.Warn("schedule overview: list managed projects failed", "err", err)
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *ScheduleOverviewService) workspaceIDsForProject(ctx context.Context, owner OwnerRef, projectID int64) []int64 {
	if s.db == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT w.id
		FROM sessions w
		WHERE w.project_id = ?
		  AND w.owner_type = ? AND w.owner_id = ?
		  AND w.status <> 'archived' AND w.kind <> 'main'
		ORDER BY w.id ASC`, projectID, owner.Type, owner.ID)
	if err != nil {
		slog.Warn("schedule overview: list project workspaces failed", "project_id", projectID, "err", err)
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *ScheduleOverviewService) workspaceScheduleItem(ctx context.Context, owner OwnerRef, meta workspaceMeta, sched store.SessionSchedule, now time.Time) (ScheduleOverviewItem, bool) {
	enabled := sched.Enabled != 0

	// Zombie guards: enabled rows whose workspace is archived (archive clears
	// the path and disables schedules) or whose registration the scheduler lost
	// must not appear as live tasks.
	if enabled && meta.ws.Status == SessionStatusArchived {
		return ScheduleOverviewItem{}, false
	}
	if enabled && s.runtime != nil && !s.runtime.IsWorkspaceScheduleRegistered(sched.ID) {
		return ScheduleOverviewItem{}, false
	}

	source := ScheduleSourceWorkspace
	if meta.isManaged {
		source = ScheduleSourceManagedTask
	}

	wsID := meta.ws.ID
	item := ScheduleOverviewItem{
		Key:           fmt.Sprintf("%s:%d", source, sched.ID),
		Source:        source,
		SourceID:      strconv.FormatInt(sched.ID, 10),
		Name:          sched.Name,
		Description:   truncateScheduleText(sched.DefaultMessage, 240),
		ScheduleKind:  sched.ScheduleType,
		Enabled:       enabled,
		TriggerKind:   "schedule",
		ActionKind:    sched.ActionKind,
		WorkspaceID:   &wsID,
		WorkspaceName: meta.ws.Title,
		Capabilities:  manageableCapabilities(scheduleManageableWorkspace),
		CreatedAt:     scheduleTimePtr(sched.CreatedAt),
		UpdatedAt:     scheduleTimePtr(sched.UpdatedAt),
	}
	if meta.hasProject && meta.ownerMatches(owner) {
		pid := meta.projectID
		item.ProjectID = &pid
		item.ProjectName = meta.projectName
	}
	if meta.hasBot {
		bid := meta.botID
		item.BotID = &bid
		item.BotName = meta.botName
	}

	if sched.ScheduleType == "cron" {
		item.Expression = sched.CronExpr
	} else if sched.RunAt.Valid {
		item.Expression = sched.RunAt.Time.UTC().Format(time.RFC3339)
	}

	item.NextRunAt = computeScheduleNextRun(sched, now)

	if sched.LastRunAt.Valid {
		item.LastRunAt = scheduleTimePtr(sched.LastRunAt.Time)
	}
	if s.db != nil {
		var status, message string
		var createdAt time.Time
		err := s.db.QueryRowContext(ctx, `
			SELECT status, message, created_at FROM session_schedule_runs
			WHERE schedule_id = ?
			ORDER BY created_at DESC, id DESC
			LIMIT 1`, sched.ID).Scan(&status, &message, &createdAt)
		if err == nil {
			item.LastRunStatus = mapScheduleRunStatus(status)
			if status == "failed" && message != "" {
				item.LastError = truncateScheduleText(message, 300)
			} else if status == "skipped" && message != "" {
				item.LastError = truncateScheduleText(message, 300)
			}
			if item.LastRunAt == nil && !createdAt.IsZero() {
				item.LastRunAt = scheduleTimePtr(createdAt)
			}
		}
	}

	switch {
	case !enabled:
		if sched.ScheduleType == "once" && sched.FiredAt.Valid {
			item.Status = ScheduleStatusCompleted
		} else {
			item.Status = ScheduleStatusPaused
		}
	case item.LastRunStatus == "failed":
		item.Status = ScheduleStatusFailed
	default:
		item.Status = ScheduleStatusActive
	}
	return item, true
}

func computeScheduleNextRun(sched store.SessionSchedule, now time.Time) *time.Time {
	if sched.Enabled == 0 {
		return nil
	}
	if sched.ScheduleType == "cron" {
		schedule, err := cron.ParseStandard(sched.CronExpr)
		if err != nil {
			return nil
		}
		next := schedule.Next(now)
		if next.IsZero() {
			return nil
		}
		return &next
	}
	if sched.FiredAt.Valid {
		return nil
	}
	if sched.RunAt.Valid {
		t := sched.RunAt.Time
		return &t
	}
	return nil
}

func mapScheduleRunStatus(status string) string {
	switch status {
	case "triggered":
		return BotAutomationRunSuccess
	case "failed":
		return "failed"
	case "skipped":
		return "skipped"
	default:
		return status
	}
}

// ---------------------------------------------------------------------------
// Agent-native scheduled tasks (.claude/scheduled_tasks.json etc.)
// ---------------------------------------------------------------------------

var nativeEngineDirs = []struct {
	dir    string
	engine string
}{
	{".claude", "claude"},
	{".qwen", "qwen"},
	{".codex", "codex"},
	{".niuniu", "niuniu-agent"},
}

const (
	nativeTasksFileName        = "scheduled_tasks.json"
	maxNativeTasksFileBytes    = 1 << 20
	maxNativeTasksPerWorkspace = 200
)

type nativeFileRef struct {
	absPath string
	relPath string // slash-separated, relative to the workspace root
	engine  string
}

func (s *ScheduleOverviewService) collectAgentNative(owner OwnerRef, meta workspaceMeta, now time.Time) []ScheduleOverviewItem {
	var items []ScheduleOverviewItem
	for _, ref := range s.nativeFilesForWorkspace(owner, meta.ws) {
		root, ok := s.validatedWorkspaceRoot(owner, meta.ws)
		if !ok {
			continue
		}
		data, ok := readNativeTasksFile(root, ref.absPath)
		if !ok {
			continue
		}
		entries := parseNativeTaskEntries(data)
		for idx, entry := range entries {
			if idx >= maxNativeTasksPerWorkspace {
				break
			}
			task := decodeNativeTask(entry, idx, now)
			item := nativeTaskItem(owner, meta, ref, task, idx)
			items = append(items, item)
		}
	}
	return items
}

// validatedWorkspaceRoot returns the canonical workspace directory only when it
// is exactly the owner-scoped workspace path and cannot escape through
// symlinks. Returns ok=false for archived / missing / foreign workspaces.
func (s *ScheduleOverviewService) validatedWorkspaceRoot(owner OwnerRef, ws store.Session) (string, bool) {
	if s.dataDir == "" || ws.Status == SessionStatusArchived || strings.TrimSpace(ws.Path) == "" {
		return "", false
	}
	if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return "", false
	}
	rootDir, err := filepath.Abs(owner.WorkspacesDir(s.dataDir))
	if err != nil {
		return "", false
	}
	expected, err := filepath.Abs(owner.WorkspacePath(s.dataDir, ws.ID))
	if err != nil || !schedulePathWithin(expected, rootDir) {
		return "", false
	}
	got, err := filepath.Abs(ws.Path)
	if err != nil {
		return "", false
	}
	if filepath.Clean(got) != filepath.Clean(expected) {
		return "", false
	}
	info, err := os.Lstat(got)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", false
	}
	resolvedRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(got)
	if err != nil || !schedulePathWithin(resolved, resolvedRoot) {
		return "", false
	}
	return resolved, true
}

func (s *ScheduleOverviewService) nativeFilesForWorkspace(owner OwnerRef, ws store.Session) []nativeFileRef {
	root, ok := s.validatedWorkspaceRoot(owner, ws)
	if !ok {
		return nil
	}
	type scanDir struct {
		abs string
		rel string
	}
	dirs := []scanDir{{abs: root, rel: ""}}
	worktreesRoot := filepath.Join(root, ".worktrees")
	wtInfo, wtErr := os.Lstat(worktreesRoot)
	if entries, err := os.ReadDir(worktreesRoot); wtErr == nil && wtInfo.Mode()&os.ModeSymlink == 0 && wtInfo.IsDir() && err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			child := filepath.Join(worktreesRoot, entry.Name())
			resolvedChild, rerr := filepath.EvalSymlinks(child)
			if rerr != nil || !schedulePathWithin(resolvedChild, root) {
				continue
			}
			dirs = append(dirs, scanDir{abs: resolvedChild, rel: filepath.ToSlash(filepath.Join(".worktrees", entry.Name()))})
		}
	}
	var refs []nativeFileRef
	for _, d := range dirs {
		for _, eng := range nativeEngineDirs {
			engineDir := filepath.Join(d.abs, eng.dir)
			info, err := os.Lstat(engineDir)
			if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				continue
			}
			filePath := filepath.Join(engineDir, nativeTasksFileName)
			fileInfo, err := os.Lstat(filePath)
			if err != nil || fileInfo.Mode()&os.ModeSymlink != 0 || !fileInfo.Mode().IsRegular() {
				continue
			}
			rel := filepath.ToSlash(filepath.Join(eng.dir, nativeTasksFileName))
			if d.rel != "" {
				rel = d.rel + "/" + rel
			}
			refs = append(refs, nativeFileRef{absPath: filePath, relPath: rel, engine: eng.engine})
		}
	}
	return refs
}

func readNativeTasksFile(root, path string) ([]byte, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !schedulePathWithin(resolved, root) {
		return nil, false
	}
	info, err := os.Lstat(resolved)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > maxNativeTasksFileBytes {
		return nil, false
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxNativeTasksFileBytes+1))
	if err != nil || len(data) > maxNativeTasksFileBytes {
		return nil, false
	}
	return data, true
}

func schedulePathWithin(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

type nativeTask struct {
	ID            string
	Name          string
	Description   string
	ScheduleKind  string
	Expression    string
	Enabled       bool
	NextRunAt     *time.Time
	LastRunAt     *time.Time
	LastRunStatus string
	LastError     string
	SessionID     string
	CreatedAt     *time.Time
	UpdatedAt     *time.Time
}

func parseNativeTaskEntries(data []byte) []map[string]any {
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil
	}
	toMaps := func(arr []any) []map[string]any {
		out := make([]map[string]any, 0, len(arr))
		for _, v := range arr {
			if m, ok := v.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	switch v := root.(type) {
	case []any:
		return toMaps(v)
	case map[string]any:
		for _, key := range []string{
			"tasks", "scheduled_tasks", "scheduledTasks", "jobs", "entries",
			"items", "schedules", "cron_tasks", "cronTasks", "task_list", "taskList",
		} {
			switch holder := v[key].(type) {
			case []any:
				return toMaps(holder)
			case map[string]any:
				if looksLikeNativeTask(holder) {
					return []map[string]any{holder}
				}
				keys := make([]string, 0, len(holder))
				for k := range holder {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				var out []map[string]any
				for _, k := range keys {
					m, ok := holder[k].(map[string]any)
					if !ok || !looksLikeNativeTask(m) {
						continue
					}
					if nativeString(m, "id", "task_id", "taskId", "uuid") == "" {
						m["id"] = k
					}
					out = append(out, m)
				}
				if len(out) > 0 {
					return out
				}
			}
		}
		if looksLikeNativeTask(v) {
			return []map[string]any{v}
		}
		// Fallback: object map keyed by task id.
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []map[string]any
		for _, k := range keys {
			m, ok := v[k].(map[string]any)
			if !ok || !looksLikeNativeTask(m) {
				continue
			}
			if nativeString(m, "id", "task_id", "taskId", "uuid") == "" {
				m["id"] = k
			}
			out = append(out, m)
		}
		return out
	default:
		return nil
	}
}

func looksLikeNativeTask(m map[string]any) bool {
	for _, key := range []string{
		"cron", "cron_expr", "cronExpr", "cron_expression", "cronExpression",
		"schedule", "expression", "rrule", "rrule_expr", "run_at", "runAt",
		"next_run_at", "nextRunAt", "prompt", "command", "task",
	} {
		if _, ok := m[key]; ok {
			return true
		}
	}
	return false
}

func decodeNativeTask(m map[string]any, index int, now time.Time) nativeTask {
	id := nativeString(m, "id", "task_id", "taskId", "uuid")
	if id == "" {
		id = fmt.Sprintf("#%d", index+1)
	}
	kind, expr := nativeScheduleInfo(m)
	task := nativeTask{
		ID:            id,
		Description:   truncateScheduleText(nativeString(m, "description", "prompt", "message", "command", "instruction", "task"), 240),
		ScheduleKind:  kind,
		Expression:    expr,
		Enabled:       nativeTaskEnabled(m),
		NextRunAt:     nativeTimeValue(m, "next_run_at", "nextRunAt", "next_run", "nextRun", "next_run_time", "nextRunTime", "next"),
		LastRunAt:     nativeTimeValue(m, "last_run_at", "lastRunAt", "last_run", "lastRun", "last_run_time", "lastRunTime", "last_executed_at", "lastExecutedAt"),
		LastRunStatus: strings.ToLower(nativeString(m, "last_status", "lastStatus", "last_result", "lastResult", "lastRunStatus")),
		LastError:     truncateScheduleText(nativeString(m, "last_error", "lastError", "error", "last_error_message", "lastErrorMessage"), 300),
		SessionID:     firstNonEmptyString(nativeString(m, "session_id", "sessionId", "session"), nativeString(m, "thread_id", "threadId")),
		CreatedAt:     nativeTimeValue(m, "created_at", "createdAt", "created"),
		UpdatedAt:     nativeTimeValue(m, "updated_at", "updatedAt", "updated"),
	}
	name := nativeString(m, "name", "title", "label")
	if name == "" {
		name = scheduleFirstLine(nativeString(m, "prompt", "description", "command", "message", "task"))
	}
	if name == "" {
		name = id
	}
	task.Name = truncateScheduleText(name, 100)

	// Infer a status string like "failed" from a generic status field.
	if task.LastRunStatus == "" {
		if s := strings.ToLower(nativeString(m, "status", "last_status", "lastStatus")); s != "" {
			switch s {
			case "failed", "error", "success", "succeeded", "running", "completed", "queued", "paused", "active":
				task.LastRunStatus = s
			}
		}
	}

	if task.NextRunAt == nil && task.Enabled {
		switch task.ScheduleKind {
		case "cron":
			if sched, err := cron.ParseStandard(task.Expression); err == nil {
				if next := sched.Next(now); !next.IsZero() {
					task.NextRunAt = &next
				}
			}
		case "once":
			if t := nativeTimeValue(m, "run_at", "runAt", "at", "execute_at", "executeAt", "scheduled_for", "scheduledFor", "time"); t != nil {
				task.NextRunAt = t
			}
		}
	}
	if !task.Enabled {
		task.NextRunAt = nil
	}
	return task
}

func nativeTaskEnabled(m map[string]any) bool {
	if v, ok := nativeBoolValue(m, "enabled", "active", "isEnabled", "is_enabled"); ok {
		return v
	}
	if v, ok := nativeBoolValue(m, "paused", "disabled", "isPaused", "isDisabled"); ok {
		return !v
	}
	if s := strings.ToLower(nativeString(m, "status", "state")); s != "" {
		switch s {
		case "paused", "disabled", "cancelled", "canceled", "stopped", "deleted", "archived", "done", "completed":
			return false
		}
	}
	return true
}

func nativeScheduleInfo(m map[string]any) (kind, expr string) {
	explicitType := strings.ToLower(strings.TrimSpace(nativeString(m, "type", "schedule_type", "scheduleType", "kind")))

	if sch, ok := m["schedule"]; ok {
		switch v := sch.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return classifyNativeExpression(explicitType, strings.TrimSpace(v)), strings.TrimSpace(v)
			}
		case map[string]any:
			subType := firstNonEmptyString(strings.ToLower(nativeString(v, "type")), explicitType)
			for _, key := range []string{"cron", "cron_expr", "cronExpr", "cron_expression", "cronExpression", "expression", "expr"} {
				if s := strings.TrimSpace(nativeString(v, key)); s != "" {
					k := subType
					if k == "" || k == "scheduled" || k == "recurring" {
						k = "cron"
					}
					return k, s
				}
			}
			if s := strings.TrimSpace(nativeString(v, "rrule", "rrule_expr", "rruleExpr")); s != "" {
				return "rrule", s
			}
			if s := strings.TrimSpace(nativeString(v, "time")); s != "" {
				return firstNonEmptyString(subType, "daily"), s
			}
			if t := nativeTimeValue(v, "at", "run_at", "runAt", "date", "scheduled_for", "scheduledFor"); t != nil {
				return "once", t.UTC().Format(time.RFC3339)
			}
		}
	}

	if s := strings.TrimSpace(nativeString(m, "rrule", "rrule_expr", "rruleExpr")); s != "" {
		return "rrule", s
	}
	for _, key := range []string{"cron", "cron_expr", "cronExpr", "cron_expression", "cronExpression", "expression", "expr"} {
		if s := strings.TrimSpace(nativeString(m, key)); s != "" {
			return classifyNativeExpression(explicitType, s), s
		}
	}
	if t := nativeTimeValue(m, "run_at", "runAt", "at", "scheduled_for", "scheduledFor"); t != nil {
		return "once", t.UTC().Format(time.RFC3339)
	}
	if n, ok := nativeNumberValue(m, "interval_seconds", "intervalSeconds"); ok && n > 0 {
		return "interval", formatDurationInterval(time.Duration(n) * time.Second)
	}
	if s := strings.TrimSpace(nativeString(m, "interval", "every")); s != "" {
		if _, err := strconv.ParseFloat(s, 64); err == nil {
			return "interval", s + "s"
		}
		return "interval", s
	}
	if s := strings.TrimSpace(nativeString(m, "time")); s != "" {
		return firstNonEmptyString(explicitType, "daily"), s
	}
	if explicitType != "" {
		return explicitType, ""
	}
	return "native", ""
}

func classifyNativeExpression(explicitType, expr string) string {
	switch explicitType {
	case "hourly", "daily", "weekdays", "weekly", "monthly", "cron", "rrule", "once", "interval", "native", "manual", "event":
		if explicitType == "once" || explicitType == "cron" || explicitType == "rrule" || explicitType == "interval" ||
			explicitType == "hourly" || explicitType == "daily" || explicitType == "weekdays" || explicitType == "weekly" || explicitType == "monthly" {
			return explicitType
		}
	}
	lower := strings.ToLower(strings.TrimSpace(expr))
	if strings.HasPrefix(lower, "rrule:") || strings.Contains(lower, "freq=") {
		return "rrule"
	}
	if _, err := cron.ParseStandard(expr); err == nil {
		return "cron"
	}
	return firstNonEmptyString(explicitType, "native")
}

func nativeTaskItem(owner OwnerRef, meta workspaceMeta, ref nativeFileRef, task nativeTask, index int) ScheduleOverviewItem {
	wsID := meta.ws.ID
	item := ScheduleOverviewItem{
		Key:           fmt.Sprintf("%s:%s:%d:%s:%s:%d", ScheduleSourceAgentNative, ref.engine, wsID, ref.relPath, task.ID, index),
		Source:        ScheduleSourceAgentNative,
		SourceID:      task.ID,
		Kind:          "agent_native_task",
		Name:          task.Name,
		Description:   task.Description,
		ScheduleKind:  task.ScheduleKind,
		Expression:    task.Expression,
		Enabled:       task.Enabled,
		Status:        ScheduleStatusActive,
		NextRunAt:     task.NextRunAt,
		LastRunAt:     task.LastRunAt,
		LastRunStatus: task.LastRunStatus,
		LastError:     task.LastError,
		TriggerKind:   "native",
		WorkspaceID:   &wsID,
		WorkspaceName: meta.ws.Title,
		SessionID:     firstNonEmptyString(task.SessionID, nsString(meta.ws.AgentSessionID)),
		Engine:        ref.engine,
		StoragePath:   ref.relPath,
		Capabilities: ScheduleOverviewCapabilities{
			ReadOnly:       true,
			ManageableBy:   scheduleManageableEngine,
			ReadOnlyReason: scheduleReadOnlyEngineManaged,
		},
		CreatedAt: task.CreatedAt,
		UpdatedAt: task.UpdatedAt,
	}
	if meta.hasProject && meta.ownerMatches(owner) {
		pid := meta.projectID
		item.ProjectID = &pid
		item.ProjectName = meta.projectName
	}
	if meta.hasBot {
		bid := meta.botID
		item.BotID = &bid
		item.BotName = meta.botName
	}
	if !task.Enabled {
		item.Status = ScheduleStatusPaused
	} else if isFailedNativeStatus(task.LastRunStatus) {
		item.Status = ScheduleStatusFailed
	} else if task.LastRunStatus == "running" || task.LastRunStatus == BotAutomationRunRunning {
		item.Status = ScheduleStatusRunning
	} else if task.LastRunStatus == "completed" || task.LastRunStatus == "succeeded" {
		// Completed one-shot native tasks stay visible as active unless paused.
		item.Status = ScheduleStatusActive
	}
	return item
}

func isFailedNativeStatus(status string) bool {
	switch status {
	case "failed", "error", "blocked", "timeout":
		return true
	default:
		return false
	}
}

func nativeString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch t := v.(type) {
		case string:
			if s := strings.TrimSpace(t); s != "" {
				return s
			}
		case json.Number:
			if s := strings.TrimSpace(t.String()); s != "" {
				return s
			}
		case float64:
			if t != float64(int64(t)) || t >= 1e9 {
				if s := strconv.FormatFloat(t, 'f', -1, 64); s != "" {
					return s
				}
			} else {
				return strconv.FormatInt(int64(t), 10)
			}
		case bool:
			return strconv.FormatBool(t)
		}
	}
	return ""
}

func nativeNumberValue(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch t := v.(type) {
		case float64:
			return t, true
		case json.Number:
			if f, err := t.Float64(); err == nil {
				return f, true
			}
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func nativeBoolValue(m map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch t := v.(type) {
		case bool:
			return t, true
		case float64:
			return t != 0, true
		case string:
			lower := strings.ToLower(strings.TrimSpace(t))
			if lower == "true" || lower == "1" || lower == "yes" {
				return true, true
			}
			if lower == "false" || lower == "0" || lower == "no" {
				return false, true
			}
		}
	}
	return false, false
}

func nativeTimeValue(m map[string]any, keys ...string) *time.Time {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		if t := parseScheduleTimeValue(v); t != nil {
			return t
		}
	}
	return nil
}

func parseScheduleTimeValue(v any) *time.Time {
	switch t := v.(type) {
	case string:
		raw := strings.TrimSpace(t)
		if raw == "" {
			return nil
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02T15:04:05",
			"2006-01-02 15:04:05",
			"2006-01-02 15:04",
			time.RFC1123,
			time.RFC1123Z,
		} {
			if parsed, err := time.Parse(layout, raw); err == nil {
				return &parsed
			}
		}
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			return unixSecondsOrMillisToTime(f)
		}
	case float64:
		return unixSecondsOrMillisToTime(t)
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return unixSecondsOrMillisToTime(f)
		}
	}
	return nil
}

func unixSecondsOrMillisToTime(n float64) *time.Time {
	if n <= 0 {
		return nil
	}
	sec := int64(n)
	if n > 1e12 {
		sec = int64(n / 1000)
	}
	t := time.Unix(sec, 0)
	return &t
}

// ---------------------------------------------------------------------------
// Project / system maintenance schedules
// ---------------------------------------------------------------------------

func (s *ScheduleOverviewService) collectProjectSystemItems(ctx context.Context, owner OwnerRef, projectIDs []int64, includeBotUpkeep bool, now time.Time) []ScheduleOverviewItem {
	var items []ScheduleOverviewItem
	seen := map[int64]bool{}
	for _, projectID := range projectIDs {
		if projectID <= 0 || seen[projectID] {
			continue
		}
		seen[projectID] = true
		p, err := s.q.GetProject(ctx, projectID)
		if err != nil || p.OwnerType != owner.Type || p.OwnerID != owner.ID {
			continue
		}

		// Project memory maintenance schedule.
		if expr := strings.TrimSpace(p.MemorySweepCron); expr != "" {
			item := ScheduleOverviewItem{
				Key:          fmt.Sprintf("%s:memory_maintenance:%d", ScheduleSourceProjectSystem, p.ID),
				Source:       ScheduleSourceProjectSystem,
				SourceID:     fmt.Sprintf("project:%d:memory_maintenance", p.ID),
				Kind:         "memory_maintenance",
				Name:         "Memory maintenance",
				ScheduleKind: "cron",
				Expression:   expr,
				Enabled:      true,
				Status:       ScheduleStatusActive,
				TriggerKind:  "schedule",
				Scope:        "project",
				ProjectID:    scheduleInt64Ptr(p.ID),
				ProjectName:  p.Name,
				Capabilities: ScheduleOverviewCapabilities{
					ReadOnly:       true,
					ManageableBy:   scheduleManageableProject,
					ReadOnlyReason: scheduleReadOnlyProjectSettings,
				},
			}
			if schedule, perr := cron.ParseStandard(expr); perr == nil {
				if next := schedule.Next(now); !next.IsZero() {
					item.NextRunAt = &next
				}
			} else {
				item.Status = ScheduleStatusFailed
				item.LastError = "invalid cron expression"
			}
			if runs, rerr := s.q.ListMemorySweepRunsForProject(ctx, store.ListMemorySweepRunsForProjectParams{
				ProjectID: p.ID,
				Limit:     1,
			}); rerr == nil && len(runs) > 0 {
				latest := runs[0]
				item.LastRunAt = scheduleTimePtr(latest.CreatedAt)
				item.LastRunStatus = BotAutomationRunSuccess
			}
			items = append(items, item)
		}

		// Per-project workspace auto-cleanup policy (hourly sweeper).
		if p.CleanupEnabled != 0 && p.CleanupInactiveDays > 0 {
			items = append(items, ScheduleOverviewItem{
				Key:          fmt.Sprintf("%s:workspace_cleanup:%d", ScheduleSourceProjectSystem, p.ID),
				Source:       ScheduleSourceProjectSystem,
				SourceID:     fmt.Sprintf("project:%d:workspace_cleanup", p.ID),
				Kind:         "workspace_cleanup",
				Name:         "Workspace auto-cleanup",
				Description:  fmt.Sprintf("inactive > %d days", p.CleanupInactiveDays),
				ScheduleKind: "interval",
				Expression:   "1h",
				Enabled:      true,
				Status:       ScheduleStatusActive,
				TriggerKind:  "schedule",
				Scope:        "project",
				ProjectID:    scheduleInt64Ptr(p.ID),
				ProjectName:  p.Name,
				Capabilities: ScheduleOverviewCapabilities{
					ReadOnly:       true,
					ManageableBy:   scheduleManageableProject,
					ReadOnlyReason: scheduleReadOnlyProjectSettings,
				},
			})
		}
	}

	// Global system jobs.
	type systemJob struct {
		kind    string
		name    string
		cron    string
		enabled bool
		runtime string
	}
	jobs := []systemJob{
		{
			kind:    "integration_health_sweep",
			name:    "Integration health sweep",
			cron:    strings.TrimSpace(s.system.IntegrationHealthSweepCron),
			enabled: s.system.IntegrationHealthEnabled,
			runtime: "health_sweep",
		},
	}
	for _, job := range jobs {
		if !job.enabled || job.cron == "" {
			continue
		}
		if s.runtime != nil && !s.runtime.IsSystemJobRegistered(job.runtime) {
			continue
		}
		item := ScheduleOverviewItem{
			Key:          fmt.Sprintf("%s:system:%s", ScheduleSourceProjectSystem, job.kind),
			Source:       ScheduleSourceProjectSystem,
			SourceID:     "system:" + job.kind,
			Kind:         job.kind,
			Name:         job.name,
			ScheduleKind: "cron",
			Expression:   job.cron,
			Enabled:      true,
			Status:       ScheduleStatusActive,
			TriggerKind:  "schedule",
			Scope:        "system",
			Capabilities: ScheduleOverviewCapabilities{
				ReadOnly:       true,
				ManageableBy:   scheduleManageableSystem,
				ReadOnlyReason: scheduleReadOnlySystemConfig,
			},
		}
		if schedule, err := cron.ParseStandard(job.cron); err == nil {
			if next := schedule.Next(now); !next.IsZero() {
				item.NextRunAt = &next
			}
		} else {
			item.Status = ScheduleStatusFailed
			item.LastError = "invalid cron expression"
		}
		items = append(items, item)
	}

	if includeBotUpkeep {
		interval := s.system.BotMemoryUpkeepInterval
		if interval <= 0 {
			interval = DefaultBotMemoryUpkeepInterval
		}
		items = append(items, ScheduleOverviewItem{
			Key:          fmt.Sprintf("%s:system:bot_memory_upkeep", ScheduleSourceProjectSystem),
			Source:       ScheduleSourceProjectSystem,
			SourceID:     "system:bot_memory_upkeep",
			Kind:         "bot_memory_upkeep",
			Name:         "Bot memory upkeep",
			ScheduleKind: "interval",
			Expression:   formatDurationInterval(interval),
			Enabled:      true,
			Status:       ScheduleStatusActive,
			TriggerKind:  "schedule",
			Scope:        "system",
			Capabilities: ScheduleOverviewCapabilities{
				ReadOnly:       true,
				ManageableBy:   scheduleManageableSystem,
				ReadOnlyReason: scheduleReadOnlySystemConfig,
			},
		})
	}
	return items
}

func formatDurationInterval(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%dh", int64(d/time.Hour))
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%dm", int64(d/time.Minute))
	case d >= time.Second && d%time.Second == 0:
		return fmt.Sprintf("%ds", int64(d/time.Second))
	default:
		return d.String()
	}
}

// ---------------------------------------------------------------------------
// Assembly helpers
// ---------------------------------------------------------------------------

func manageableCapabilities(manageableBy string) ScheduleOverviewCapabilities {
	return ScheduleOverviewCapabilities{
		CanToggle:      true,
		CanEdit:        true,
		CanTrigger:     true,
		CanDelete:      true,
		CanViewHistory: true,
		ReadOnly:       false,
		ManageableBy:   manageableBy,
	}
}

type overviewCollector struct {
	seen  map[string]bool
	items []ScheduleOverviewItem
}

func newOverviewCollector() *overviewCollector {
	return &overviewCollector{seen: map[string]bool{}}
}

func (c *overviewCollector) add(item ScheduleOverviewItem) {
	if item.Key == "" {
		item.Key = item.Source + ":" + item.SourceID
	}
	if c.seen[item.Key] {
		return
	}
	c.seen[item.Key] = true
	c.items = append(c.items, item)
}

func buildScheduleOverview(scope string, botID, workspaceID *int64, items []ScheduleOverviewItem, now time.Time) ScheduleOverview {
	if items == nil {
		items = []ScheduleOverviewItem{}
	}
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := scheduleSourceRank(items[i].Source), scheduleSourceRank(items[j].Source)
		if ri != rj {
			return ri < rj
		}
		if items[i].NextRunAt != nil && items[j].NextRunAt != nil {
			return items[i].NextRunAt.Before(*items[j].NextRunAt)
		}
		if (items[i].NextRunAt != nil) != (items[j].NextRunAt != nil) {
			return items[i].NextRunAt != nil
		}
		return items[i].Key < items[j].Key
	})

	groups := make([]ScheduleOverviewGroup, 0, len(scheduleSourceOrder))
	stats := ScheduleOverviewStats{Total: len(items)}
	for _, src := range scheduleSourceOrder {
		groupItems := make([]ScheduleOverviewItem, 0)
		for _, item := range items {
			if item.Source != src {
				continue
			}
			groupItems = append(groupItems, item)
		}
		if len(groupItems) == 0 {
			continue
		}
		groups = append(groups, ScheduleOverviewGroup{Source: src, Count: len(groupItems), Items: groupItems})
	}

	for _, item := range items {
		if item.Enabled {
			stats.Enabled++
		}
		if item.Enabled && item.NextRunAt != nil {
			stats.Upcoming++
		}
		if item.Status == ScheduleStatusFailed || isFailedRunStatusText(item.LastRunStatus) {
			stats.Failed++
		}
	}

	return ScheduleOverview{
		GeneratedAt: now,
		Scope:       scope,
		BotID:       botID,
		WorkspaceID: workspaceID,
		Stats:       stats,
		Groups:      groups,
		Items:       items,
	}
}

func scheduleSourceRank(source string) int {
	for i, s := range scheduleSourceOrder {
		if s == source {
			return i
		}
	}
	return len(scheduleSourceOrder)
}

func isFailedRunStatusText(status string) bool {
	switch status {
	case "failed", "error", "blocked", "rate_limited", "concurrency_limited", "budget_exceeded":
		return true
	default:
		return false
	}
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func scheduleFirstLine(raw string) string {
	raw = strings.TrimSpace(raw)
	if idx := strings.IndexAny(raw, "\r\n"); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.TrimSpace(raw)
}

func truncateScheduleText(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func nsString(v sql.NullString) string {
	if v.Valid {
		return v.String
	}
	return ""
}

func scheduleInt64Ptr(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	return &v
}

func scheduleTimePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
