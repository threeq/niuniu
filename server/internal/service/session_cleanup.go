package service

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// KeyWorkspaceExpireDays is the server-settings key holding the global workspace
// expiry window in days. Every workspace whose last activity is older than this
// is removed (together with its linked issue) by the hourly sweeper. 0 (the
// default) disables the global pass; per-project policies remain independent.
const KeySessionExpireDays = "workspace.expire_days"

// KeyWorkspaceExpireDays is kept as an alias for the persisted server setting key.
const KeyWorkspaceExpireDays = KeySessionExpireDays

// sweepExpiredConcurrency bounds how many workspaces the expiry pass tears down
// at once. Teardown involves git worktree removal and recursive directory
// deletion, both disk-heavy; a small cap keeps the hourly sweep from saturating
// the machine while still draining a large backlog faster than one at a time.
const sweepExpiredConcurrency = 2

// workspace_cleanup.go implements workspace auto-cleanup in two independent
// forms, both driven by the same hourly background sweeper:
//
//  1. A global expiry window (server setting workspace.expire_days): every
//     workspace whose last activity is older than N days is removed together
//     with its linked issue. Disabled when N = 0 (default).
//  2. A per-project policy: a project can opt in (default OFF) to have
//     workspaces removed only when their issue is已完成 (completed) or未开始
//     (not started) AND they have had no activity for at least N days.
//
// This is a GC-style maintenance pass that operates ON workspaces from the
// outside; it never runs anything inside a workspace, so it does not conflict
// with the "no global workspace-executed sweep" rule in
// docs/architecture/workspace-model.md.
//
// The design mirrors the per-project memory-maintenance scheduler
// (memory_orchestrator.go): the sweeper re-reads its configuration fresh every
// cycle (the global window from server settings, each project's policy from the
// projects table).

// Cleanup status categories. These are the closed set stored (comma-separated) in
// projects.cleanup_statuses.
const (
	// CleanupCategoryCompleted covers issues that reached a terminal done state:
	// lifecycle_status == 'completed', or exec_status in {'done','abandoned'}.
	CleanupCategoryCompleted = "completed"
	// CleanupCategoryNotStarted covers issues that were never picked up:
	// lifecycle_status == 'created' AND exec_status == 'idle'.
	CleanupCategoryNotStarted = "not_started"
)

// DefaultCleanupStatuses is the policy applied to new projects at the schema
// level (projects.cleanup_statuses default). Both categories are targeted.
var DefaultCleanupStatuses = []string{CleanupCategoryCompleted, CleanupCategoryNotStarted}

// CleanupPolicy is a project's workspace auto-cleanup configuration.
type CleanupPolicy struct {
	// Enabled is the master switch. When false the sweeper skips the project.
	Enabled bool `json:"enabled"`
	// InactiveDays is the N in "no activity for the last N days". Must be > 0 for
	// the policy to do anything.
	InactiveDays int `json:"inactive_days"`
	// Statuses is the subset of {completed, not_started} the policy targets.
	Statuses []string `json:"statuses"`
}

// Active reports whether the policy will actually clean anything. A policy with a
// non-positive InactiveDays or no target statuses is inert even if Enabled.
func (p CleanupPolicy) Active() bool {
	return p.Enabled && p.InactiveDays > 0 && len(p.Statuses) > 0
}

// Targets reports whether the policy targets the given cleanup category.
func (p CleanupPolicy) Targets(category string) bool {
	for _, s := range p.Statuses {
		if s == category {
			return true
		}
	}
	return false
}

// SessionCleanupService owns the per-project auto-cleanup policy and the
// background sweeper. Destructive actions (workspace teardown, issue deletion)
// are injected so the service is unit-testable without git/filesystem side
// effects; NewSessionCleanupService wires them to the real services.
type SessionCleanupService struct {
	q  *store.Queries
	db *sql.DB

	// deleteSession tears down a session (git worktree + on-disk dir + row).
	deleteSession func(ctx context.Context, sessionID int64) error
	// hasChanges reports whether a session has uncommitted git changes; such
	// sessions are skipped so auto-cleanup never destroys unsaved work.
	hasChanges func(ctx context.Context, sessionID int64) (bool, error)

	// expireDays reads the global expiry window (server setting). nil disables
	// the global pass entirely.
	expireDays func(ctx context.Context) int

	// now is overridable in tests.
	now func() time.Time
}

// NewSessionCleanupService wires the cleanup service against the real
// workspace and kanban services. Either may be nil in tests, in which case the
// corresponding destructive step is skipped. settings is optional and only
// feeds the global expiry window; nil keeps the global pass off.
func NewSessionCleanupService(q *store.Queries, db *sql.DB, ws *SessionService, settings *ServerSettingsService) *SessionCleanupService {
	s := &SessionCleanupService{q: q, db: db, now: time.Now}
	if settings != nil {
		s.expireDays = func(ctx context.Context) int {
			return settings.GetInt(ctx, KeySessionExpireDays, 0)
		}
	}
	if ws != nil {
		s.deleteSession = ws.Delete
		s.hasChanges = func(ctx context.Context, id int64) (bool, error) {
			changes, err := ws.CheckWorkspaceChanges(ctx, id)
			if err != nil {
				return false, err
			}
			return len(changes) > 0, nil
		}
	}
	return s
}

// GetPolicy returns a project's workspace auto-cleanup policy.
func (s *SessionCleanupService) GetPolicy(ctx context.Context, projectID int64) (CleanupPolicy, error) {
	p, err := s.q.GetProject(ctx, projectID)
	if err != nil {
		return CleanupPolicy{}, err
	}
	return CleanupPolicy{
		Enabled:      p.CleanupEnabled != 0,
		InactiveDays: int(p.CleanupInactiveDays),
		Statuses:     parseCleanupStatuses(p.CleanupStatuses),
	}, nil
}

// SetPolicy stores a project's workspace auto-cleanup policy. Invalid or unknown
// status tokens are dropped; a negative InactiveDays is clamped to 0.
func (s *SessionCleanupService) SetPolicy(ctx context.Context, projectID int64, pol CleanupPolicy) error {
	days := pol.InactiveDays
	if days < 0 {
		days = 0
	}
	enabled := int64(0)
	if pol.Enabled {
		enabled = 1
	}
	return s.q.UpdateProjectCleanupPolicy(ctx, store.UpdateProjectCleanupPolicyParams{
		CleanupEnabled:      enabled,
		CleanupInactiveDays: int64(days),
		CleanupStatuses:     strings.Join(normalizeCleanupStatuses(pol.Statuses), ","),
		ID:                  projectID,
	})
}

// parseCleanupStatuses parses the stored comma-separated column into a validated
// slice (unknown tokens dropped, order preserved, duplicates removed).
func parseCleanupStatuses(raw string) []string {
	return normalizeCleanupStatuses(strings.Split(raw, ","))
}

// normalizeCleanupStatuses keeps only known categories, trims whitespace, and
// de-duplicates while preserving first-seen order.
func normalizeCleanupStatuses(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != CleanupCategoryCompleted && s != CleanupCategoryNotStarted {
			continue
		}
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// classifySession maps a session status to a cleanup category, or "" when the
// session must never be auto-cleaned (design section 2.8 / D9):
//   - done -> completed
//   - queued (never started; ListSessionsForCleanup already filters out sessions
//     with runs/messages or a status_reason) -> not_started
//   - everything else -> "" (excluded)
func classifySession(status string) string {
	switch status {
	case SessionStatusDone:
		return CleanupCategoryCompleted
	case SessionStatusQueued:
		return CleanupCategoryNotStarted
	default:
		return ""
	}
}

// cleanupCandidate is a workspace that qualified for deletion under a policy.
type cleanupCandidate struct {
	SessionID    int64
	Category     string
	LastActivity time.Time
}

// evaluateCandidate applies a policy to one workspace row. The bool is false when
// the workspace must be kept (actively running, wrong status, or still recent).
func evaluateCandidate(row store.ListSessionsForCleanupRow, pol CleanupPolicy, now time.Time) (cleanupCandidate, bool) {
	// Never touch a session whose agent/session is currently running.
	if isRunning(row.AgentStatus) || isRunning(row.AgentRuntimeStatus) {
		return cleanupCandidate{}, false
	}
	category := classifySession(row.Status)
	if category == "" || !pol.Targets(category) {
		return cleanupCandidate{}, false
	}
	last := lastActivity(row)
	cutoff := now.Add(-time.Duration(pol.InactiveDays) * 24 * time.Hour)
	if last.After(cutoff) {
		return cleanupCandidate{}, false
	}
	return cleanupCandidate{
		SessionID:    row.SessionID,
		Category:     category,
		LastActivity: last,
	}, true
}

// lastActivity resolves the best "last active" timestamp for a session: the
// stats row's last_activity_at when present, else updated_at.
func lastActivity(row store.ListSessionsForCleanupRow) time.Time {
	if row.LastActivityAt.Valid {
		return row.LastActivityAt.Time
	}
	return row.UpdatedAt
}

func isRunning(s sql.NullString) bool {
	return s.Valid && strings.EqualFold(strings.TrimSpace(s.String), "running")
}

// CleanupResult summarizes one project sweep.
type CleanupResult struct {
	ProjectID      int64   `json:"project_id"`
	Scanned        int     `json:"scanned"`
	Deleted        []int64 `json:"deleted"`
	SkippedChanges int     `json:"skipped_changes"`
	Errors         int     `json:"errors"`
}

// SweepProject scans a single project's live workspaces and deletes the ones that
// qualify under its cleanup policy (workspace teardown followed by issue removal).
// It is a no-op when the policy is inert. Errors on individual workspaces are
// counted and logged; the sweep continues.
func (s *SessionCleanupService) SweepProject(ctx context.Context, projectID int64) (CleanupResult, error) {
	res := CleanupResult{ProjectID: projectID, Deleted: []int64{}}
	pol, err := s.GetPolicy(ctx, projectID)
	if err != nil {
		return res, err
	}
	if !pol.Active() {
		return res, nil
	}
	rows, err := s.q.ListSessionsForCleanup(ctx, projectID)
	if err != nil {
		return res, err
	}
	now := s.now()
	for _, row := range rows {
		res.Scanned++
		cand, ok := evaluateCandidate(row, pol, now)
		if !ok {
			continue
		}
		// Safety net: never destroy a workspace with uncommitted changes.
		if s.hasChanges != nil {
			changed, err := s.hasChanges(ctx, cand.SessionID)
			if err != nil {
				res.Errors++
				slog.Warn("session cleanup: change check failed", "sessionID", cand.SessionID, "error", err)
				continue
			}
			if changed {
				res.SkippedChanges++
				continue
			}
		}
		if err := s.cleanupOne(ctx, cand); err != nil {
			res.Errors++
			slog.Warn("session cleanup: delete failed", "sessionID", cand.SessionID, "error", err)
			continue
		}
		res.Deleted = append(res.Deleted, cand.SessionID)
	}
	if len(res.Deleted) > 0 {
		slog.Info("workspace cleanup: swept project", "projectID", projectID, "deleted", len(res.Deleted), "scanned", res.Scanned)
	}
	return res, nil
}

// cleanupOne deletes a candidate session (git/dir teardown + row).
func (s *SessionCleanupService) cleanupOne(ctx context.Context, cand cleanupCandidate) error {
	if s.deleteSession != nil {
		if err := s.deleteSession(ctx, cand.SessionID); err != nil {
			return err
		}
	}
	return nil
}

// CleanupCategoryExpired labels workspaces removed by the global expiry pass so
// logs distinguish them from per-project policy categories.
const CleanupCategoryExpired = "expired"

// ExpireResult summarizes one global expiry pass.
type ExpireResult struct {
	Scanned        int     `json:"scanned"`
	Deleted        []int64 `json:"deleted"`
	SkippedChanges int     `json:"skipped_changes"`
	Errors         int     `json:"errors"`
}

// SweepExpired removes every live workspace whose last activity is older than
// expireDays, together with its linked issue. Unlike the per-project policy it
// has no issue-status filter: the expiry window alone decides. Two safety nets
// still apply — a workspace whose agent/session is running is kept, and so is
// one with uncommitted changes.
//
// Teardown runs on a bounded worker pool (sweepExpiredConcurrency) so a large
// backlog cannot saturate disk/CPU in one burst.
func (s *SessionCleanupService) SweepExpired(ctx context.Context, expireDays int) (ExpireResult, error) {
	res := ExpireResult{Deleted: []int64{}}
	if expireDays <= 0 {
		return res, nil
	}
	rows, err := s.q.ListSessionsForExpiry(ctx)
	if err != nil {
		return res, err
	}
	res.Scanned = len(rows)

	cutoff := s.now().AddDate(0, 0, -expireDays)
	candidates := make([]cleanupCandidate, 0, len(rows))
	for _, row := range rows {
		if isRunning(row.AgentStatus) || isRunning(row.AgentRuntimeStatus) {
			continue
		}
		last := row.UpdatedAt
		if row.LastActivityAt.Valid {
			last = row.LastActivityAt.Time
		}
		if !last.Before(cutoff) {
			continue
		}
		candidates = append(candidates, cleanupCandidate{
			SessionID:    row.SessionID,
			Category:     CleanupCategoryExpired,
			LastActivity: last,
		})
	}
	if len(candidates) == 0 {
		return res, nil
	}

	var (
		mu       sync.Mutex
		deleted  = make([]int64, 0, len(candidates))
		skipped  int
		errorsCt int
	)
	process := func(cand cleanupCandidate) {
		if s.hasChanges != nil {
			changed, err := s.hasChanges(ctx, cand.SessionID)
			if err != nil {
				mu.Lock()
				errorsCt++
				mu.Unlock()
				slog.Warn("session expiry: change check failed", "sessionID", cand.SessionID, "error", err)
				return
			}
			if changed {
				mu.Lock()
				skipped++
				mu.Unlock()
				return
			}
		}
		if s.deleteSession != nil {
			if err := s.deleteSession(ctx, cand.SessionID); err != nil {
				mu.Lock()
				errorsCt++
				mu.Unlock()
				slog.Warn("session expiry: delete failed", "sessionID", cand.SessionID, "error", err)
				return
			}
		}
		mu.Lock()
		deleted = append(deleted, cand.SessionID)
		mu.Unlock()
	}

	workers := sweepExpiredConcurrency
	if workers > len(candidates) {
		workers = len(candidates)
	}
	jobs := make(chan cleanupCandidate)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for cand := range jobs {
				process(cand)
			}
		}()
	}
feed:
	for _, cand := range candidates {
		select {
		case <-ctx.Done():
			break feed
		case jobs <- cand:
		}
	}
	close(jobs)
	wg.Wait()

	res.Deleted = deleted
	res.SkippedChanges = skipped
	res.Errors = errorsCt
	if len(res.Deleted) > 0 {
		slog.Info("workspace expiry: swept expired workspaces",
			"deleted", len(res.Deleted), "scanned", res.Scanned, "expireDays", expireDays)
	}
	return res, nil
}

// StartCleanupScheduler launches a background goroutine that, once an hour, sweeps
// every active project whose cleanup policy is enabled (policy re-read fresh each
// cycle). Returns immediately; stops when ctx is done.
func (s *SessionCleanupService) StartCleanupScheduler(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			s.runDueCleanup(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// runDueCleanup runs one sweep cycle over all active projects. Each project is
// isolated by its own panic recovery inside SweepProject's caller loop.
func (s *SessionCleanupService) runDueCleanup(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("workspace cleanup scheduler panicked", "recover", r)
		}
	}()
	// Global expiry pass, independent of per-project policies: delete every
	// workspace idle past the server-configured window (0 = disabled).
	if s.expireDays != nil {
		if days := s.expireDays(ctx); days > 0 {
			if _, err := s.SweepExpired(ctx, days); err != nil {
				slog.Warn("workspace expiry: sweep failed", "error", err)
			}
		}
	}
	projects, err := s.q.ListProjects(ctx, "active")
	if err != nil {
		slog.Warn("workspace cleanup: list projects failed", "error", err)
		return
	}
	for _, p := range projects {
		if p.CleanupEnabled == 0 || p.CleanupInactiveDays <= 0 {
			continue // disabled or inert (default OFF)
		}
		if _, err := s.SweepProject(ctx, p.ID); err != nil {
			slog.Warn("workspace cleanup: sweep failed", "projectID", p.ID, "error", err)
		}
	}
}
