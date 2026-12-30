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
// project X progressing / what are my sessions doing" with a single MCP call.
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
	MainSessionID    *int64 `json:"main_session_id,omitempty"`
}

type BotSessionBrief struct {
	ID              int64     `json:"id"`
	Title           string    `json:"title"`
	Kind            string    `json:"kind"`
	Status          string    `json:"status"`
	StatusReason    string    `json:"status_reason,omitempty"`
	GoalCondition   string    `json:"goal_condition,omitempty"`
	ParentSessionID *int64    `json:"parent_session_id,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type BotProjectProgress struct {
	ProjectID         int64             `json:"project_id"`
	ProjectName       string            `json:"project_name"`
	ProjectStatus     string            `json:"project_status"`
	IsDefault         bool              `json:"is_default"`
	Role              string            `json:"role"`
	TotalSessions     int               `json:"total_sessions"`
	OpenSessions      int               `json:"open_sessions"`
	CompletedSessions int               `json:"completed_sessions"`
	SessionsByStatus  map[string]int    `json:"sessions_by_status"`
	SessionsByKind    map[string]int    `json:"sessions_by_kind"`
	ActiveSessions    []BotSessionBrief `json:"active_sessions"`
	RecentSessions    []BotSessionBrief `json:"recent_sessions"`
}

type BotOverviewTask struct {
	ID              int64     `json:"id"`
	Title           string    `json:"title"`
	TaskType        string    `json:"task_type"`
	Status          string    `json:"status"`
	ProjectID       *int64    `json:"project_id,omitempty"`
	ParentSessionID *int64    `json:"parent_session_id,omitempty"`
	LastActivityAt  time.Time `json:"last_activity_at"`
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
	SessionID   *int64     `json:"session_id,omitempty"`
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
			MainSessionID:    overviewNullInt64(bot.MainSessionID),
		},
	}

	links, err := s.q.ListBotProjects(ctx, bot.ID)
	if err != nil {
		return BotOverview{}, err
	}
	out.Projects = make([]BotProjectProgress, 0, len(links))
	for _, link := range links {
		progress, perr := s.buildBotProjectProgress(ctx, link, 5, 3)
		if perr != nil {
			return BotOverview{}, perr
		}
		out.Projects = append(out.Projects, progress)
	}

	tasks, err := s.q.ListSessionsByBotForOwner(ctx, store.ListSessionsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotOverview{}, err
	}
	out.Tasks = buildBotTasksOverview(tasks, 8)

	runs, err := s.q.ListSessionRunsByBot(ctx, bot.ID)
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
	return s.buildBotProjectProgress(ctx, *link, activeLimit, recentLimit)
}

func (s *BotService) buildBotProjectProgress(
	ctx context.Context,
	link store.ListBotProjectsRow,
	activeLimit, recentLimit int,
) (BotProjectProgress, error) {
	sessions, err := s.q.ListSessionsByProject(ctx, link.ProjectID)
	if err != nil {
		return BotProjectProgress{}, err
	}
	progress := BotProjectProgress{
		ProjectID:        link.ProjectID,
		ProjectName:      link.ProjectName,
		ProjectStatus:    link.ProjectStatus,
		IsDefault:        link.IsDefault == 1,
		Role:             link.Role,
		SessionsByStatus: map[string]int{},
		SessionsByKind:   map[string]int{},
		ActiveSessions:   []BotSessionBrief{},
		RecentSessions:   []BotSessionBrief{},
	}
	briefs := make([]BotSessionBrief, 0, len(sessions))
	for _, sess := range sessions {
		progress.TotalSessions++
		progress.SessionsByKind[sess.Kind]++
		progress.SessionsByStatus[sess.Status]++
		switch sess.Status {
		case SessionStatusDone:
			progress.CompletedSessions++
		case SessionStatusArchived, SessionStatusCancelled:
			// not counted as open
		default:
			progress.OpenSessions++
		}
		briefs = append(briefs, BotSessionBrief{
			ID:              sess.ID,
			Title:           sess.Title,
			Kind:            sess.Kind,
			Status:          sess.Status,
			StatusReason:    sess.StatusReason,
			GoalCondition:   sess.GoalCondition,
			ParentSessionID: overviewNullInt64(sess.ParentSessionID),
			UpdatedAt:       sess.UpdatedAt,
		})
	}

	sortedByUpdated := append([]BotSessionBrief(nil), briefs...)
	sort.SliceStable(sortedByUpdated, func(i, j int) bool {
		if !sortedByUpdated[i].UpdatedAt.Equal(sortedByUpdated[j].UpdatedAt) {
			return sortedByUpdated[i].UpdatedAt.After(sortedByUpdated[j].UpdatedAt)
		}
		return sortedByUpdated[i].ID > sortedByUpdated[j].ID
	})
	for _, b := range sortedByUpdated {
		if b.Status == SessionStatusDone || b.Status == SessionStatusArchived || b.Status == SessionStatusCancelled {
			continue
		}
		if len(progress.ActiveSessions) >= activeLimit {
			break
		}
		progress.ActiveSessions = append(progress.ActiveSessions, b)
	}
	for _, b := range sortedByUpdated {
		if len(progress.RecentSessions) >= recentLimit {
			break
		}
		progress.RecentSessions = append(progress.RecentSessions, b)
	}
	return progress, nil
}

func buildBotTasksOverview(tasks []store.Session, recentLimit int) BotOverviewTasks {
	out := BotOverviewTasks{
		ByStatus: map[string]int{},
		ByType:   map[string]int{},
		Recent:   []BotOverviewTask{},
	}
	for _, task := range tasks {
		out.Total++
		out.ByStatus[task.Status]++
		out.ByType[task.Kind]++
		if task.Status != BotTaskStatusDone && task.Status != BotTaskStatusFailed && task.Status != BotTaskStatusArchived {
			out.Active++
		}
		if len(out.Recent) < recentLimit {
			out.Recent = append(out.Recent, BotOverviewTask{
				ID:              task.ID,
				Title:           task.Title,
				TaskType:        task.Kind,
				Status:          task.Status,
				ProjectID:       overviewNullInt64(task.ProjectID),
				ParentSessionID: overviewNullInt64(task.ParentSessionID),
				LastActivityAt:  task.LastActivityAt,
			})
		}
	}
	return out
}

func buildBotRunsOverview(runs []store.SessionRun, recentLimit int) BotOverviewRuns {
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
				SessionID:   overviewNullInt64(run.SessionID),
				ProjectID:   nullInt64Value(run.ProjectID),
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
