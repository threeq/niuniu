package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotOverview is a compact, one-call snapshot of a Bot and its linked projects.
// It exists so the main conversation can answer "what is this Bot / how is
// project X progressing / what are my tasks doing" with a single MCP call
// instead of enumerating projects, columns, issues, tasks, runs and automations
// through many separate tools.
type BotOverview struct {
	Bot         BotOverviewProfile     `json:"bot"`
	Projects    []BotProjectProgress   `json:"projects"`
	Tasks       BotOverviewTasks       `json:"tasks"`
	Runs        BotOverviewRuns        `json:"runs"`
	Automations BotOverviewAutomations `json:"automations"`
	Safety      BotOverviewSafety      `json:"safety"`
}

type BotOverviewProfile struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Status           string `json:"status"`
	CliType          string `json:"cli_type"`
	EnvProviderID    int64  `json:"env_provider_id,omitempty"`
	EnvProviderGroup string `json:"env_provider_group,omitempty"`
	DefaultProjectID *int64 `json:"default_project_id,omitempty"`
	MainWorkspaceID  *int64 `json:"main_workspace_id,omitempty"`
}

type BotProjectColumn struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
	Open  int    `json:"open"`
}

type BotIssueBrief struct {
	ID              int64     `json:"id"`
	Title           string    `json:"title"`
	ColumnID        int64     `json:"column_id"`
	ColumnName      string    `json:"column_name,omitempty"`
	IssueType       string    `json:"issue_type"`
	LifecycleStatus string    `json:"lifecycle_status"`
	ExecStatus      string    `json:"exec_status"`
	Priority        int64     `json:"priority,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type BotProjectProgress struct {
	ProjectID          int64              `json:"project_id"`
	ProjectName        string             `json:"project_name"`
	ProjectStatus      string             `json:"project_status"`
	IsDefault          bool               `json:"is_default"`
	Role               string             `json:"role"`
	TotalIssues        int                `json:"total_issues"`
	OpenIssues         int                `json:"open_issues"`
	CompletedIssues    int                `json:"completed_issues"`
	Columns            []BotProjectColumn `json:"columns"`
	IssuesByLifecycle  map[string]int     `json:"issues_by_lifecycle"`
	IssuesByExecStatus map[string]int     `json:"issues_by_exec_status"`
	IssuesByType       map[string]int     `json:"issues_by_type"`
	WorkspacesByStatus map[string]int     `json:"workspaces_by_status"`
	ActiveIssues       []BotIssueBrief    `json:"active_issues"`
	RecentIssues       []BotIssueBrief    `json:"recent_issues"`
}

type BotOverviewTask struct {
	ID             int64     `json:"id"`
	Title          string    `json:"title"`
	TaskType       string    `json:"task_type"`
	Status         string    `json:"status"`
	ProjectID      *int64    `json:"project_id,omitempty"`
	IssueID        *int64    `json:"issue_id,omitempty"`
	WorkspaceID    *int64    `json:"workspace_id,omitempty"`
	LastActivityAt time.Time `json:"last_activity_at"`
}

type BotOverviewTasks struct {
	Total    int               `json:"total"`
	Active   int               `json:"active"`
	ByStatus map[string]int    `json:"by_status"`
	ByType   map[string]int    `json:"by_type"`
	Recent   []BotOverviewTask `json:"recent"`
}

type BotOverviewRun struct {
	ID          int64      `json:"id"`
	TaskID      *int64     `json:"task_id,omitempty"`
	ProjectID   int64      `json:"project_id"`
	Status      string     `json:"status"`
	TriggerType string     `json:"trigger_type"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	CostUSD     float64    `json:"cost_usd,omitempty"`
	Error       string     `json:"error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type BotOverviewRuns struct {
	Total    int              `json:"total"`
	Active   int              `json:"active"`
	ByStatus map[string]int   `json:"by_status"`
	Recent   []BotOverviewRun `json:"recent"`
}

type BotOverviewAutomation struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Enabled   bool       `json:"enabled"`
	ProjectID *int64     `json:"project_id,omitempty"`
	NextRunAt *time.Time `json:"next_run_at,omitempty"`
	LastRunAt *time.Time `json:"last_run_at,omitempty"`
}

type BotOverviewAutomations struct {
	Total    int                     `json:"total"`
	Enabled  int                     `json:"enabled"`
	Upcoming []BotOverviewAutomation `json:"upcoming"`
}

type BotOverviewSafety struct {
	KillSwitchEnabled bool   `json:"kill_switch_enabled"`
	KillSwitchReason  string `json:"kill_switch_reason,omitempty"`
}

// GetBotOverview assembles the compact overview used by the Bot main chat.
func (s *BotService) GetBotOverview(ctx context.Context, owner OwnerRef, botID int64) (BotOverview, error) {
	if err := normalizeOwner(owner); err != nil {
		return BotOverview{}, err
	}
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotOverview{}, err
	}
	providerID, providerGroup := botEnvProviderBinding(bot.Settings)
	var cliType string
	var raw map[string]any
	if json.Unmarshal([]byte(bot.Settings), &raw) == nil {
		cliType, _ = raw["cli_type"].(string)
	}
	out := BotOverview{
		Bot: BotOverviewProfile{
			ID:               bot.ID,
			Name:             bot.Name,
			Description:      bot.Description,
			Status:           bot.Status,
			CliType:          strings.TrimSpace(cliType),
			EnvProviderID:    providerID,
			EnvProviderGroup: providerGroup,
			DefaultProjectID: overviewNullInt64(bot.DefaultProjectID),
			MainWorkspaceID:  overviewNullInt64(bot.MainWorkspaceID),
		},
	}

	links, err := s.q.ListBotProjects(ctx, bot.ID)
	if err != nil {
		return BotOverview{}, err
	}
	wsStats, _ := s.q.GetWorkspaceStatsByProject(ctx)
	wsByProject := map[int64]map[string]int{}
	for _, row := range wsStats {
		if wsByProject[row.ProjectID] == nil {
			wsByProject[row.ProjectID] = map[string]int{}
		}
		wsByProject[row.ProjectID][row.Status] = int(row.WsCount)
	}
	out.Projects = make([]BotProjectProgress, 0, len(links))
	for _, link := range links {
		progress, perr := s.buildBotProjectProgress(ctx, link, wsByProject[link.ProjectID], 5, 3)
		if perr != nil {
			return BotOverview{}, perr
		}
		out.Projects = append(out.Projects, progress)
	}

	tasks, err := s.q.ListBotTasksByBotForOwner(ctx, store.ListBotTasksByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotOverview{}, err
	}
	out.Tasks = buildBotTasksOverview(tasks, 8)

	runs, err := s.q.ListBotRunsByBot(ctx, bot.ID)
	if err != nil {
		return BotOverview{}, err
	}
	out.Runs = buildBotRunsOverview(runs, 5)

	autos, err := s.q.ListBotAutomationsByBotForOwner(ctx, store.ListBotAutomationsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotOverview{}, err
	}
	out.Automations = buildBotAutomationsOverview(autos, 5)

	if control, cerr := loadBotSafetyControl(ctx, s.db, owner); cerr == nil {
		out.Safety.KillSwitchEnabled = control.KillSwitchEnabled
		out.Safety.KillSwitchReason = control.Reason
	}
	return out, nil
}

// GetBotProjectProgress returns detailed progress for one project linked to the
// Bot. activeLimit and recentLimit bound the issue lists (0 uses defaults).
func (s *BotService) GetBotProjectProgress(ctx context.Context, owner OwnerRef, botID, projectID int64, activeLimit, recentLimit int) (BotProjectProgress, error) {
	if err := normalizeOwner(owner); err != nil {
		return BotProjectProgress{}, err
	}
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return BotProjectProgress{}, err
	}
	links, err := s.q.ListBotProjects(ctx, botID)
	if err != nil {
		return BotProjectProgress{}, err
	}
	var link *store.ListBotProjectsRow
	for i := range links {
		if links[i].ProjectID == projectID {
			link = &links[i]
			break
		}
	}
	if link == nil {
		return BotProjectProgress{}, ErrBotInvalidProject
	}
	if activeLimit <= 0 {
		activeLimit = 20
	}
	if activeLimit > 100 {
		activeLimit = 100
	}
	if recentLimit <= 0 {
		recentLimit = 10
	}
	if recentLimit > 50 {
		recentLimit = 50
	}
	wsRows, _ := s.q.GetWorkspaceStatsByProject(ctx)
	wsByStatus := map[string]int{}
	for _, row := range wsRows {
		if row.ProjectID == projectID {
			wsByStatus[row.Status] = int(row.WsCount)
		}
	}
	return s.buildBotProjectProgress(ctx, *link, wsByStatus, activeLimit, recentLimit)
}

func (s *BotService) buildBotProjectProgress(
	ctx context.Context,
	link store.ListBotProjectsRow,
	workspacesByStatus map[string]int,
	activeLimit, recentLimit int,
) (BotProjectProgress, error) {
	cols, err := s.q.ListColumnsByProject(ctx, link.ProjectID)
	if err != nil {
		return BotProjectProgress{}, err
	}
	issues, err := s.q.ListIssuesByProject(ctx, link.ProjectID)
	if err != nil {
		return BotProjectProgress{}, err
	}
	colNames := make(map[int64]string, len(cols))
	colCounts := make(map[int64]int, len(cols))
	for _, c := range cols {
		colNames[c.ID] = c.Name
		colCounts[c.ID] = 0
	}
	progress := BotProjectProgress{
		ProjectID:          link.ProjectID,
		ProjectName:        link.ProjectName,
		ProjectStatus:      link.ProjectStatus,
		IsDefault:          link.IsDefault == 1,
		Role:               link.Role,
		IssuesByLifecycle:  map[string]int{},
		IssuesByExecStatus: map[string]int{},
		IssuesByType:       map[string]int{},
		WorkspacesByStatus: workspacesByStatus,
		ActiveIssues:       []BotIssueBrief{},
		RecentIssues:       []BotIssueBrief{},
	}
	if progress.WorkspacesByStatus == nil {
		progress.WorkspacesByStatus = map[string]int{}
	}
	briefs := make([]BotIssueBrief, 0, len(issues))
	for _, iss := range issues {
		colCounts[iss.ColumnID]++
		progress.TotalIssues++
		progress.IssuesByLifecycle[iss.LifecycleStatus]++
		progress.IssuesByExecStatus[iss.ExecStatus]++
		progress.IssuesByType[iss.IssueType]++
		if iss.LifecycleStatus == "completed" {
			progress.CompletedIssues++
		} else {
			progress.OpenIssues++
		}
		briefs = append(briefs, BotIssueBrief{
			ID:              iss.ID,
			Title:           iss.Title,
			ColumnID:        iss.ColumnID,
			ColumnName:      colNames[iss.ColumnID],
			IssueType:       iss.IssueType,
			LifecycleStatus: iss.LifecycleStatus,
			ExecStatus:      iss.ExecStatus,
			Priority:        iss.Priority.Int64,
			UpdatedAt:       iss.UpdatedAt,
		})
	}
	progress.Columns = make([]BotProjectColumn, 0, len(cols))
	for _, c := range cols {
		progress.Columns = append(progress.Columns, BotProjectColumn{ID: c.ID, Name: c.Name, Count: colCounts[c.ID]})
	}
	// Recompute per-column open counts (lifecycle != completed).
	openByColumn := map[int64]int{}
	for _, iss := range issues {
		if iss.LifecycleStatus != "completed" {
			openByColumn[iss.ColumnID]++
		}
	}
	for i := range progress.Columns {
		progress.Columns[i].Open = openByColumn[progress.Columns[i].ID]
	}

	sortedByUpdated := append([]BotIssueBrief(nil), briefs...)
	sort.SliceStable(sortedByUpdated, func(i, j int) bool {
		if !sortedByUpdated[i].UpdatedAt.Equal(sortedByUpdated[j].UpdatedAt) {
			return sortedByUpdated[i].UpdatedAt.After(sortedByUpdated[j].UpdatedAt)
		}
		return sortedByUpdated[i].ID > sortedByUpdated[j].ID
	})
	for _, b := range sortedByUpdated {
		if b.LifecycleStatus == "completed" {
			continue
		}
		if len(progress.ActiveIssues) >= activeLimit {
			break
		}
		progress.ActiveIssues = append(progress.ActiveIssues, b)
	}
	for _, b := range sortedByUpdated {
		if len(progress.RecentIssues) >= recentLimit {
			break
		}
		progress.RecentIssues = append(progress.RecentIssues, b)
	}
	return progress, nil
}

func buildBotTasksOverview(tasks []store.BotTask, recentLimit int) BotOverviewTasks {
	out := BotOverviewTasks{
		ByStatus: map[string]int{},
		ByType:   map[string]int{},
		Recent:   []BotOverviewTask{},
	}
	for _, task := range tasks {
		out.Total++
		out.ByStatus[task.Status]++
		out.ByType[task.TaskType]++
		if task.Status != BotTaskStatusDone && task.Status != BotTaskStatusFailed && task.Status != BotTaskStatusArchived {
			out.Active++
		}
		if len(out.Recent) < recentLimit {
			out.Recent = append(out.Recent, BotOverviewTask{
				ID:             task.ID,
				Title:          task.Title,
				TaskType:       task.TaskType,
				Status:         task.Status,
				ProjectID:      overviewNullInt64(task.ProjectID),
				IssueID:        overviewNullInt64(task.IssueID),
				WorkspaceID:    overviewNullInt64(task.WorkspaceID),
				LastActivityAt: task.LastActivityAt,
			})
		}
	}
	return out
}

func buildBotRunsOverview(runs []store.BotRun, recentLimit int) BotOverviewRuns {
	out := BotOverviewRuns{
		ByStatus: map[string]int{},
		Recent:   []BotOverviewRun{},
	}
	for _, run := range runs {
		out.Total++
		out.ByStatus[run.Status]++
		if !IsTerminalBotRunStatus(run.Status) {
			out.Active++
		}
		if len(out.Recent) < recentLimit {
			out.Recent = append(out.Recent, BotOverviewRun{
				ID:          run.ID,
				TaskID:      overviewNullInt64(run.TaskID),
				ProjectID:   run.ProjectID,
				Status:      run.Status,
				TriggerType: run.TriggerType,
				StartedAt:   overviewNullTime(run.StartedAt),
				FinishedAt:  overviewNullTime(run.FinishedAt),
				CostUSD:     run.CostUsd,
				Error:       run.Error,
				CreatedAt:   run.CreatedAt,
			})
		}
	}
	return out
}

func buildBotAutomationsOverview(autos []store.BotAutomation, upcomingLimit int) BotOverviewAutomations {
	out := BotOverviewAutomations{Upcoming: []BotOverviewAutomation{}}
	type scheduled struct {
		auto store.BotAutomation
		next time.Time
	}
	var upcoming []scheduled
	for _, auto := range autos {
		out.Total++
		if auto.Enabled != 0 {
			out.Enabled++
		}
		if auto.Enabled != 0 && auto.NextRunAt.Valid {
			upcoming = append(upcoming, scheduled{auto: auto, next: auto.NextRunAt.Time})
		}
	}
	sort.Slice(upcoming, func(i, j int) bool { return upcoming[i].next.Before(upcoming[j].next) })
	for i, item := range upcoming {
		if i >= upcomingLimit {
			break
		}
		out.Upcoming = append(out.Upcoming, BotOverviewAutomation{
			ID:        item.auto.ID,
			Name:      item.auto.Name,
			Enabled:   item.auto.Enabled != 0,
			ProjectID: overviewNullInt64(item.auto.ProjectID),
			NextRunAt: overviewNullTime(item.auto.NextRunAt),
			LastRunAt: overviewNullTime(item.auto.LastRunAt),
		})
	}
	return out
}

func overviewNullInt64(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

func overviewNullTime(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}
