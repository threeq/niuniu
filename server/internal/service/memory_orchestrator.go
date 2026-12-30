package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// memory_orchestrator.go drives automatic project-memory maintenance through an
// AGENT SESSION rather than direct DB writes. Both the manual "run once" button
// and the per-project schedule funnel through the same flow:
//
//  1. create a maintenance Session under the project (title + goal condition);
//  2. start the session's agent (autohost) and deliver the prompt as kickoff;
//  3. leave the session in place (visible to the user — no auto cleanup), and a
//     lightweight background poll backfills the run log with the session's
//     token/cost consumption once it finishes.
//
// Projects without a repository are skipped (nothing to reconcile against); the
// per-project schedule defaults OFF (empty cron).

// MemoryMaintIssueTitle is the title of the auto-created maintenance session.
const MemoryMaintIssueTitle = "项目看板记忆库整理"

// memoryMaintPrompt is the goal/kickoff handed to the maintenance agent.
const memoryMaintPrompt = `你是本项目的记忆库维护代理。请整理本看板项目的记忆库，使其与项目当前代码保持一致。

工作空间已检出本项目的全部仓库，并已接入 niuniu-mcp，可直接读写项目记忆库。

请按以下步骤执行：
1. 用 memory_search 列出本项目的现有记忆条目。
2. 对照工作空间中的实际代码逐条核对：
   - 记忆与当前代码矛盾、或其引用的文件/符号已不存在 → 用 memory_update 修正，或用 memory_delete 归档（软删除，可逆）。
   - 仍然成立的条目保持不变。
   - 发现值得记录的新模式/坑/决策，可用 memory_generate 适度补充。
3. 全部改动都通过 niuniu-mcp 工具完成；不要直接改数据库，也不要改业务代码。
4. 完成后简要说明本次修正了哪些条目。

务必保守：仅当当前代码明确与记忆冲突时才修改或删除；无法确认时保持原样。`

// MaintBoard is the minimal surface the memory-maintenance orchestrator drives.
// Production wires it to SessionService / MessageDeliverer; tests inject a fake
// to exercise the full flow without a live agent.
type MaintBoard interface {
	// CreateMaintSession creates a maintenance session under projectID and
	// returns its id.
	CreateMaintSession(ctx context.Context, projectID int64, title, prompt string, callerUserID int64) (int64, error)
	// StartMaintSession starts the session's agent and delivers prompt.
	StartMaintSession(ctx context.Context, sessionID int64, prompt string) error
	// HasRepository reports whether the project has at least one attached repo.
	HasRepository(ctx context.Context, projectID int64) (bool, error)
	// SessionProgress reports a session's run state and accumulated
	// consumption: running (agent active), cost (USD), turns and the number of
	// recorded interactions (0 until the agent has actually run).
	SessionProgress(ctx context.Context, sessionID int64) (running bool, costUSD float64, turns, interactions int64, err error)
}

// ErrNoRepository means the project has no attached repository, so there is no
// code to reconcile the memory against.
var ErrNoRepository = errors.New("project has no repository")

// memoryMaintBoard is the production MaintBoard.
type memoryMaintBoard struct {
	ws        *SessionService
	q         *store.Queries
	deliverer MessageDeliverer
}

// NewMemoryMaintBoard builds the production MaintBoard.
func NewMemoryMaintBoard(ws *SessionService, q *store.Queries, deliverer MessageDeliverer) MaintBoard {
	return &memoryMaintBoard{ws: ws, q: q, deliverer: deliverer}
}

func (b *memoryMaintBoard) CreateMaintSession(ctx context.Context, projectID int64, title, prompt string, callerUserID int64) (int64, error) {
	proj, err := b.q.GetProject(ctx, projectID)
	if err != nil {
		return 0, err
	}
	repoRows, err := b.q.ListProjectRepositories(ctx, projectID)
	if err != nil {
		return 0, err
	}
	repos := make([]RepoBranch, 0, len(repoRows))
	for _, r := range repoRows {
		branch := strings.TrimSpace(r.ProjectDefaultBranch)
		if branch == "" {
			branch = strings.TrimSpace(r.RepoDefaultBranch.String)
		}
		repos = append(repos, RepoBranch{RepoID: r.RepositoryID, Branch: branch, Base: branch})
	}
	var createdBy *int64
	if callerUserID > 0 {
		createdBy = &callerUserID
	}
	pid := projectID
	result, err := b.ws.Create(ctx, CreateSessionInput{
		ProjectID:      &pid,
		Kind:           SessionKindAgent,
		Name:           title,
		GoalCondition:  prompt,
		Source:         "automation",
		SourceRef:      "memory-maintenance",
		Repos:          repos,
		OwnerType:      proj.OwnerType,
		OwnerID:        proj.OwnerID,
		CreatedBy:      createdBy,
		PermissionMode: "autohost",
	})
	if err != nil {
		return 0, err
	}
	return result.Workspace.ID, nil
}

func (b *memoryMaintBoard) StartMaintSession(ctx context.Context, sessionID int64, prompt string) error {
	if b.deliverer == nil {
		return errors.New("memory maintenance: agent deliverer not wired")
	}
	sess, err := b.q.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	_, _, err = b.deliverer.Deliver(ctx, sessionID, sess.Path, prompt, "")
	return err
}

func (b *memoryMaintBoard) HasRepository(ctx context.Context, projectID int64) (bool, error) {
	repos, err := b.q.ListProjectRepositories(ctx, projectID)
	if err != nil {
		return false, err
	}
	return len(repos) > 0, nil
}

func (b *memoryMaintBoard) SessionProgress(ctx context.Context, sessionID int64) (bool, float64, int64, int64, error) {
	w, err := b.q.GetSession(ctx, sessionID)
	if err != nil {
		return false, 0, 0, 0, err
	}
	running := w.AgentRuntimeStatus.Valid && w.AgentRuntimeStatus.String == "running"
	sum, err := b.q.GetSessionCostSummary(ctx, sessionID)
	if err != nil {
		return running, 0, 0, 0, err
	}
	return running, sum.TotalCostUsd, sum.TotalTurns, sum.TotalInteractions, nil
}

// MemoryMaintConfig tunes the background completion poll.
type MemoryMaintConfig struct {
	Poll    time.Duration
	Timeout time.Duration
}

// DefaultMemoryMaintConfig: check every 15s, give the agent up to 30 minutes.
func DefaultMemoryMaintConfig() MemoryMaintConfig {
	return MemoryMaintConfig{Poll: 15 * time.Second, Timeout: 30 * time.Minute}
}

// MemoryMaintResult summarizes one maintenance run; it is the JSON detail stored
// in the run log (and backfilled when the session finishes).
type MemoryMaintResult struct {
	SessionID int64   `json:"session_id"`
	Completed bool    `json:"completed"`
	TimedOut  bool    `json:"timed_out"`
	CostUSD   float64 `json:"cost_usd"`
	Turns     int64   `json:"turns"`
	Error     string  `json:"error,omitempty"`
}

// StartMemoryMaintenanceOnce is the manual "run once" trigger. trigger="manual".
func (s *MemoryService) StartMemoryMaintenanceOnce(ctx context.Context, board MaintBoard, projectID, callerUserID int64) (MemoryMaintResult, error) {
	return s.beginMaintenance(ctx, board, projectID, "manual", callerUserID)
}

// beginMaintenance runs the synchronous prelude — repo check, session creation,
// run log — then spawns the session start + completion poll in the background.
func (s *MemoryService) beginMaintenance(ctx context.Context, board MaintBoard, projectID int64, trigger string, callerUserID int64) (MemoryMaintResult, error) {
	var res MemoryMaintResult

	hasRepo, err := board.HasRepository(ctx, projectID)
	if err != nil {
		return res, err
	}
	if !hasRepo {
		return res, ErrNoRepository
	}

	sessionID, err := board.CreateMaintSession(ctx, projectID, MemoryMaintIssueTitle, memoryMaintPrompt, callerUserID)
	if err != nil {
		return res, err
	}
	res.SessionID = sessionID
	runID := s.recordMaintRun(ctx, projectID, trigger, res)

	go s.driveMaintenance(context.Background(), board, projectID, sessionID, runID, callerUserID, DefaultMemoryMaintConfig())
	return res, nil
}

// driveMaintenance starts the maintenance session, then polls until the agent
// finishes (or the timeout), backfilling the run log with the session id and its
// token/cost consumption.
func (s *MemoryService) driveMaintenance(ctx context.Context, board MaintBoard, projectID, sessionID, runID, callerUserID int64, cfg MemoryMaintConfig) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("memory maintenance drive panicked", "projectID", projectID, "sessionID", sessionID, "recover", r)
		}
	}()

	res := MemoryMaintResult{SessionID: sessionID}
	if err := board.StartMaintSession(ctx, sessionID, memoryMaintPrompt); err != nil {
		slog.Warn("memory maintenance: start session failed", "projectID", projectID, "sessionID", sessionID, "error", err)
		res.Error = err.Error()
		s.updateMaintRun(ctx, runID, res)
		return
	}
	s.updateMaintRun(ctx, runID, res)
	slog.Info("memory maintenance: started", "projectID", projectID, "sessionID", sessionID)

	completed, cost, turns := pollSessionDone(ctx, board, sessionID, cfg)
	res.Completed = completed
	res.TimedOut = !completed
	res.CostUSD = cost
	res.Turns = turns
	s.updateMaintRun(ctx, runID, res)
	slog.Info("memory maintenance: finished", "projectID", projectID, "sessionID", sessionID, "completed", completed, "costUSD", cost)
}

// pollSessionDone polls a session until its agent has run and gone idle
// (interactions>0 && !running) or the timeout elapses.
func pollSessionDone(ctx context.Context, board MaintBoard, sessionID int64, cfg MemoryMaintConfig) (bool, float64, int64) {
	if cfg.Poll <= 0 {
		cfg.Poll = DefaultMemoryMaintConfig().Poll
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultMemoryMaintConfig().Timeout
	}
	timeout := time.NewTimer(cfg.Timeout)
	defer timeout.Stop()
	ticker := time.NewTicker(cfg.Poll)
	defer ticker.Stop()
	var cost float64
	var turns int64
	for {
		running, c, t, interactions, err := board.SessionProgress(ctx, sessionID)
		if err == nil {
			cost, turns = c, t
			if !running && interactions > 0 {
				return true, cost, turns
			}
		}
		select {
		case <-ctx.Done():
			return false, cost, turns
		case <-timeout.C:
			return false, cost, turns
		case <-ticker.C:
		}
	}
}

func (s *MemoryService) recordMaintRun(ctx context.Context, projectID int64, trigger string, res MemoryMaintResult) int64 {
	detail := ""
	if b, err := json.Marshal(res); err == nil {
		detail = string(b)
	}
	row, err := s.q.CreateMemorySweepRun(ctx, store.CreateMemorySweepRunParams{
		ProjectID:   projectID,
		Trigger:     trigger,
		Scanned:     0,
		AutoDeleted: 0,
		Queued:      0,
		Detail:      detail,
	})
	if err != nil {
		slog.Warn("memory maintenance: record run failed", "projectID", projectID, "error", err)
		return 0
	}
	return row.ID
}

func (s *MemoryService) updateMaintRun(ctx context.Context, runID int64, res MemoryMaintResult) {
	if runID == 0 {
		return
	}
	detail := ""
	if b, err := json.Marshal(res); err == nil {
		detail = string(b)
	}
	if err := s.q.UpdateMemorySweepRunDetail(ctx, store.UpdateMemorySweepRunDetailParams{Detail: detail, ID: runID}); err != nil {
		slog.Warn("memory maintenance: update run failed", "runID", runID, "error", err)
	}
}

// MemoryMaintEnabled reports whether automatic maintenance is enabled for a project.
func (s *MemoryService) MemoryMaintEnabled(ctx context.Context, projectID int64) (bool, error) {
	p, err := s.q.GetProject(ctx, projectID)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(p.MemorySweepCron) != "", nil
}

// StartMemoryMaintenanceScheduler launches a background goroutine that, once an
// hour, runs maintenance for every active project whose own cron schedule is due.
func (s *MemoryService) StartMemoryMaintenanceScheduler(ctx context.Context, board MaintBoard) {
	if board == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			s.runDueMaintenance(ctx, board)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *MemoryService) runDueMaintenance(ctx context.Context, board MaintBoard) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("memory maintenance scheduler panicked", "recover", r)
		}
	}()
	projects, err := s.q.ListProjects(ctx, "active")
	if err != nil {
		slog.Warn("memory maintenance: list projects failed", "error", err)
		return
	}
	now := time.Now()
	for _, p := range projects {
		s.maybeRunProjectMaintenance(ctx, board, p, now)
	}
}

func (s *MemoryService) maybeRunProjectMaintenance(ctx context.Context, board MaintBoard, p store.Project, now time.Time) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("memory maintenance panicked for project", "projectID", p.ID, "recover", r)
		}
	}()

	expr := strings.TrimSpace(p.MemorySweepCron)
	if expr == "" {
		return
	}
	repos, err := s.q.ListProjectRepositories(ctx, p.ID)
	if err != nil || len(repos) == 0 {
		return
	}
	sched, perr := cron.ParseStandard(expr)
	if perr != nil {
		slog.Warn("memory maintenance: bad cron, skipping", "projectID", p.ID, "cron", expr, "error", perr)
		return
	}
	runs, rErr := s.q.ListMemorySweepRunsForProject(ctx, store.ListMemorySweepRunsForProjectParams{ProjectID: p.ID, Limit: 5})
	if rErr == nil && !cronDue(sched, runs, now) {
		return
	}
	if _, err := s.beginMaintenance(ctx, board, p.ID, "schedule", 0); err != nil {
		slog.Warn("scheduled memory maintenance failed", "projectID", p.ID, "error", err)
	}
}
