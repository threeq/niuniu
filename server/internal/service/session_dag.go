package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot-driven multi-task DAG scheduling (task #54).
//
// A dependency edge (task_id depends on depends_on_task_id) means task_id may
// only start after depends_on_task_id reaches a terminal state. When the
// upstream finishes as failed/cancelled, on_failure decides what happens to
// the dependent:
//   - block (default): the dependent enters status "blocked" and the main
//     conversation is notified so the Bot can re-plan (update dependencies,
//     retry the upstream, or cancel the subtree);
//   - continue: the dependent becomes eligible to run as if the upstream had
//     completed.
//
// All graph mutations are validated server-side: dependencies must belong to
// the same Bot and Owner, self-dependencies and cycles are rejected, and the
// service caps graph size to bound DFS cost.

const (
	BotTaskDepOnFailureBlock    = "block"
	BotTaskDepOnFailureContinue = "continue"

	BotAuditEventTaskDependency    = "task_dependency_update"
	BotAuditEventTaskRetry         = "task_retry"
	BotAuditEventTaskCancelSubtree = "task_cancel_subtree"

	botTaskDAGMaxNodes            = 5000
	botTaskMaxDependenciesPerTask = 200

	botTaskBlockedMetaSignalKey = "dag_blocked_signal"

	defaultTaskMaxConcurrentPerBot   = 4
	defaultTaskMaxConcurrentPerOwner = 16
)

var (
	ErrBotTaskDependencySelf          = errors.New("task cannot depend on itself")
	ErrBotTaskDependencyNotFound      = errors.New("dependency task not found")
	ErrBotTaskDependencyCrossBot      = errors.New("task dependency must belong to the same bot and owner")
	ErrBotTaskDependencyCycle         = errors.New("task dependency cycle detected")
	ErrBotTaskDependencyTooMany       = errors.New("too many task dependencies")
	ErrBotTaskDependencyLocked        = errors.New("task dependencies cannot be modified in current status")
	ErrBotTaskInvalidOnFailure        = errors.New("invalid dependency on_failure policy")
	ErrBotTaskDependenciesUnsatisfied = errors.New("task dependencies are not satisfied")
	ErrBotTaskNotRetryable            = errors.New("only failed or cancelled tasks can be retried")
)

// IsValidBotTaskDependencyOnFailure reports whether s is a supported on_failure
// policy for a dependency edge.
func IsValidBotTaskDependencyOnFailure(s string) bool {
	return s == BotTaskDepOnFailureBlock || s == BotTaskDepOnFailureContinue
}

func normalizeOnFailurePolicy(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case BotTaskDepOnFailureContinue:
		return BotTaskDepOnFailureContinue
	default:
		return BotTaskDepOnFailureBlock
	}
}

// normalizeDependencyIDs deduplicates and bounds a caller-provided dependency
// list while preserving order.
func normalizeDependencyIDs(ids []int64) ([]int64, error) {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrBotTaskDependencyNotFound
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) > botTaskMaxDependenciesPerTask {
		return nil, ErrBotTaskDependencyTooMany
	}
	return out, nil
}

// normalizeAndValidateNewDependencies validates dependencies for a task that
// does not exist yet (creation path): no self-reference possible, no cycle
// possible, only same Bot/Owner targets.
func (s *BotService) normalizeAndValidateNewDependencies(ctx context.Context, owner OwnerRef, botID int64, ids []int64) ([]int64, error) {
	deps, err := normalizeDependencyIDs(ids)
	if err != nil {
		return nil, err
	}
	for _, depID := range deps {
		if err := s.validateDependencyTarget(ctx, owner, botID, depID); err != nil {
			return nil, err
		}
	}
	return deps, nil
}

func (s *BotService) validateDependencyTarget(ctx context.Context, owner OwnerRef, botID, depID int64) error {
	task, err := s.q.GetSessionForOwner(ctx, store.GetSessionForOwnerParams{
		ID: depID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBotTaskDependencyNotFound
	}
	if err != nil {
		return err
	}
	if nullInt64Value(task.BotID) != botID {
		return ErrBotTaskDependencyCrossBot
	}
	return nil
}

// checkDependencyCycle rejects a proposed dependency set for taskID when any
// target transitively depends on taskID. Existing outgoing edges of taskID are
// excluded because the proposed set replaces them.
func checkDependencyCycle(existing []store.SessionDependency, taskID int64, newDeps []int64) error {
	if len(newDeps) == 0 {
		return nil
	}
	prereqs := make(map[int64][]int64, len(existing))
	for _, e := range existing {
		if e.SessionID == taskID {
			continue
		}
		prereqs[e.SessionID] = append(prereqs[e.SessionID], e.DependsOnSessionID)
	}
	visited := make(map[int64]struct{}, 64)
	var reaches func(cur int64, depth int) bool
	reaches = func(cur int64, depth int) bool {
		if cur == taskID {
			return true
		}
		if depth > botTaskDAGMaxNodes {
			return true
		}
		if _, ok := visited[cur]; ok {
			return false
		}
		visited[cur] = struct{}{}
		for _, next := range prereqs[cur] {
			if reaches(next, depth+1) {
				return true
			}
		}
		return false
	}
	for _, depID := range newDeps {
		if depID == taskID {
			return ErrBotTaskDependencySelf
		}
		// Fresh visited per root so a shared sub-graph is re-checked correctly.
		visited = make(map[int64]struct{}, 64)
		if reaches(depID, 0) {
			return ErrBotTaskDependencyCycle
		}
	}
	return nil
}

func (s *BotService) insertTaskDependencies(ctx context.Context, task store.Session, deps []int64, onFailure, createdBy string) error {
	onFailure = normalizeOnFailurePolicy(onFailure)
	for _, depID := range deps {
		if _, err := s.q.CreateSessionDependency(ctx, store.CreateSessionDependencyParams{
			BotID:              task.BotID,
			OwnerType:          task.OwnerType,
			OwnerID:            task.OwnerID,
			SessionID:          task.ID,
			DependsOnSessionID: depID,
			OnFailure:          onFailure,
			CreatedBy:          createdBy,
		}); err != nil {
			return err
		}
	}
	return nil
}

// --- dependency evaluation --------------------------------------------------

type taskDependencyState struct {
	Satisfied          bool
	WaitingOn          []int64
	BlockedByFailed    []int64
	BlockedByCancelled []int64
	BlockedByArchived  []int64
}

func (st taskDependencyState) blockedReason() string {
	if st.Satisfied {
		return ""
	}
	if len(st.BlockedByFailed) > 0 {
		return "upstream_failed"
	}
	if len(st.BlockedByCancelled) > 0 {
		return "upstream_cancelled"
	}
	if len(st.BlockedByArchived) > 0 {
		return "upstream_archived"
	}
	return "waiting_dependencies"
}

func (st taskDependencyState) blockers() []int64 {
	out := make([]int64, 0, len(st.BlockedByFailed)+len(st.BlockedByCancelled)+len(st.BlockedByArchived))
	out = append(out, st.BlockedByFailed...)
	out = append(out, st.BlockedByCancelled...)
	out = append(out, st.BlockedByArchived...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// evaluateTaskDependencies computes whether all prerequisites of a task are
// satisfied given the current statuses of every task in the Bot.
func evaluateTaskDependencies(deps []store.SessionDependency, statusByTask map[int64]string) taskDependencyState {
	st := taskDependencyState{Satisfied: true}
	for _, dep := range deps {
		status := statusByTask[dep.DependsOnSessionID]
		switch status {
		case BotTaskStatusDone:
			// satisfied
		case BotTaskStatusFailed:
			if dep.OnFailure == BotTaskDepOnFailureContinue {
				continue
			}
			st.Satisfied = false
			st.BlockedByFailed = append(st.BlockedByFailed, dep.DependsOnSessionID)
		case BotTaskStatusCancelled:
			if dep.OnFailure == BotTaskDepOnFailureContinue {
				continue
			}
			st.Satisfied = false
			st.BlockedByCancelled = append(st.BlockedByCancelled, dep.DependsOnSessionID)
		case BotTaskStatusArchived:
			st.Satisfied = false
			st.BlockedByArchived = append(st.BlockedByArchived, dep.DependsOnSessionID)
		default:
			// queued/running/waiting_human/blocked or unknown: still pending.
			st.Satisfied = false
			st.WaitingOn = append(st.WaitingOn, dep.DependsOnSessionID)
		}
	}
	return st
}

func depsForTask(all []store.SessionDependency, taskID int64) []store.SessionDependency {
	out := make([]store.SessionDependency, 0, 4)
	for _, d := range all {
		if d.SessionID == taskID {
			out = append(out, d)
		}
	}
	return out
}

func taskStatusMap(tasks []store.Session) map[int64]string {
	out := make(map[int64]string, len(tasks))
	for _, t := range tasks {
		out[t.ID] = t.Status
	}
	return out
}

// --- dependency views / plan status ----------------------------------------

// BotTaskDependencyView is the API/MCP representation of one dependency edge.
type BotTaskDependencyView struct {
	ID              int64  `json:"id,omitempty"`
	TaskID          int64  `json:"session_id"`
	DependsOnTaskID int64  `json:"depends_on_session_id"`
	OnFailure       string `json:"on_failure"`
	Status          string `json:"status,omitempty"`
	Title           string `json:"title,omitempty"`
}

// BotTaskPlanNode is one task in the DAG plan status returned to the Bot.
type BotTaskPlanNode struct {
	TaskID                int64                   `json:"session_id"`
	ID                    int64                   `json:"id"`
	Title                 string                  `json:"title"`
	TaskType              string                  `json:"task_type"`
	Status                string                  `json:"status"`
	AutoStart             bool                    `json:"auto_start"`
	ParentTaskID          *int64                  `json:"parent_session_id,omitempty"`
	DependsOn             []BotTaskDependencyView `json:"depends_on"`
	DependsOnIDs          []int64                 `json:"depends_on_session_ids"`
	Dependents            []int64                 `json:"dependents"`
	DependenciesSatisfied bool                    `json:"dependencies_satisfied"`
	Ready                 bool                    `json:"ready"`
	Blocked               bool                    `json:"blocked"`
	BlockedReason         string                  `json:"blocked_reason,omitempty"`
	WaitingOn             []int64                 `json:"waiting_on,omitempty"`
	BlockedBy             []int64                 `json:"blocked_by,omitempty"`
	Result                json.RawMessage         `json:"result,omitempty"`
	LatestProgress        *store.SessionEvent     `json:"latest_progress,omitempty"`
	RunID                 *int64                  `json:"bot_run_id,omitempty"`
	WorkspaceID           *int64                  `json:"-"`
	LastActivityAt        time.Time               `json:"last_activity_at"`
}

// BotTaskPlanStatus is the per-Bot DAG view for bot_task_plan_status.
type BotTaskPlanStatus struct {
	BotID          int64                   `json:"bot_id"`
	FocusTaskID    *int64                  `json:"focus_session_id,omitempty"`
	Tasks          []BotTaskPlanNode       `json:"tasks"`
	Edges          []BotTaskDependencyView `json:"edges"`
	ReadyTaskIDs   []int64                 `json:"ready_session_ids"`
	BlockedTaskIDs []int64                 `json:"blocked_session_ids"`
	RunningTaskIDs []int64                 `json:"running_session_ids"`
	StatusCounts   map[string]int          `json:"status_counts"`
}

// GetBotTaskPlanStatus returns the Bot's task DAG with per-node dependency,
// blocking reason, readiness and latest result/progress summaries.
func (s *BotService) GetBotTaskPlanStatus(ctx context.Context, owner OwnerRef, botID int64, focusTaskID *int64) (BotTaskPlanStatus, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return BotTaskPlanStatus{}, err
	}
	if focusTaskID != nil && *focusTaskID > 0 {
		if _, err := s.getTaskForBot(ctx, owner, botID, *focusTaskID); err != nil {
			return BotTaskPlanStatus{}, err
		}
	}
	tasks, err := s.q.ListSessionsByBot(ctx, botID)
	if err != nil {
		return BotTaskPlanStatus{}, err
	}
	allDeps, err := s.q.ListSessionDependenciesByBot(ctx, botID)
	if err != nil {
		return BotTaskPlanStatus{}, err
	}
	statusByTask := taskStatusMap(tasks)
	taskByID := make(map[int64]store.Session, len(tasks))
	for _, t := range tasks {
		if t.OwnerType != owner.Type || t.OwnerID != owner.ID {
			continue
		}
		taskByID[t.ID] = t
	}
	dependentsOf := make(map[int64][]int64)
	for _, d := range allDeps {
		dependentsOf[d.DependsOnSessionID] = append(dependentsOf[d.DependsOnSessionID], d.SessionID)
	}
	plan := BotTaskPlanStatus{
		BotID:          botID,
		FocusTaskID:    focusTaskID,
		Tasks:          make([]BotTaskPlanNode, 0, len(taskByID)),
		Edges:          make([]BotTaskDependencyView, 0, len(allDeps)),
		ReadyTaskIDs:   []int64{},
		BlockedTaskIDs: []int64{},
		RunningTaskIDs: []int64{},
		StatusCounts:   map[string]int{},
	}
	for _, d := range allDeps {
		if _, ok := taskByID[d.SessionID]; !ok {
			continue
		}
		depTask := taskByID[d.DependsOnSessionID]
		plan.Edges = append(plan.Edges, BotTaskDependencyView{
			ID: d.ID, TaskID: d.SessionID, DependsOnTaskID: d.DependsOnSessionID,
			OnFailure: d.OnFailure, Status: statusByTask[d.DependsOnSessionID], Title: depTask.Title,
		})
	}
	sorted := make([]store.Session, 0, len(taskByID))
	for _, t := range taskByID {
		sorted = append(sorted, t)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, t := range sorted {
		plan.StatusCounts[t.Status]++
		if t.Status == BotTaskStatusRunning || t.Status == BotTaskStatusWaitingHuman {
			plan.RunningTaskIDs = append(plan.RunningTaskIDs, t.ID)
		}
		deps := depsForTask(allDeps, t.ID)
		views := make([]BotTaskDependencyView, 0, len(deps))
		depIDs := make([]int64, 0, len(deps))
		for _, d := range deps {
			depTask := taskByID[d.DependsOnSessionID]
			views = append(views, BotTaskDependencyView{
				ID: d.ID, TaskID: d.SessionID, DependsOnTaskID: d.DependsOnSessionID,
				OnFailure: d.OnFailure, Status: statusByTask[d.DependsOnSessionID], Title: depTask.Title,
			})
			depIDs = append(depIDs, d.DependsOnSessionID)
		}
		state := evaluateTaskDependencies(deps, statusByTask)
		node := BotTaskPlanNode{
			TaskID:                t.ID,
			ID:                    t.ID,
			Title:                 t.Title,
			TaskType:              t.Kind,
			Status:                t.Status,
			AutoStart:             t.AutoStart != 0,
			DependsOn:             views,
			DependsOnIDs:          depIDs,
			Dependents:            nonNilIDs(dependentsOf[t.ID]),
			DependenciesSatisfied: state.Satisfied,
			Result:                TaskResultFromMetadata(t.Metadata),
			RunID:                 nullableInt64Ptr(latestSessionRunID(ctx, s.q, t.ID)),
			WorkspaceID:           nullableInt64Ptr(sql.NullInt64{Int64: t.ID, Valid: t.ID > 0}),
			LastActivityAt:        t.LastActivityAt,
		}
		if t.ParentSessionID.Valid {
			pid := t.ParentSessionID.Int64
			node.ParentTaskID = &pid
		}
		if t.Status == BotTaskStatusBlocked || (t.Status == BotTaskStatusQueued && len(deps) > 0 && !state.Satisfied) {
			node.Blocked = true
			if !state.Satisfied {
				node.BlockedReason = state.blockedReason()
				node.WaitingOn = nonNilIDs(state.WaitingOn)
				node.BlockedBy = state.blockers()
			} else {
				node.BlockedReason = "pending_schedule"
			}
		}
		if t.Kind == BotTaskTypeAgent && t.Status == BotTaskStatusQueued && state.Satisfied && t.AutoStart != 0 {
			node.Ready = true
			plan.ReadyTaskIDs = append(plan.ReadyTaskIDs, t.ID)
		}
		if node.Blocked {
			plan.BlockedTaskIDs = append(plan.BlockedTaskIDs, t.ID)
		}
		if msg := s.LatestTaskProgress(ctx, t); msg != nil {
			node.LatestProgress = msg
		}
		plan.Tasks = append(plan.Tasks, node)
	}
	return plan, nil
}

func nonNilIDs(in []int64) []int64 {
	if len(in) == 0 {
		return []int64{}
	}
	out := append([]int64(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func nullableInt64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// --- update dependencies ----------------------------------------------------

// UpdateBotTaskDependenciesInput replaces or updates the dependency edges of a
// task. SetDependsOn=false updates only on_failure on existing edges.
// CreatedBy records the actor in bot_task_dependencies.created_by.
type UpdateBotTaskDependenciesInput struct {
	DependsOn    []int64
	SetDependsOn bool
	OnFailure    *string
	CreatedBy    string
}

// UpdateBotTaskDependencies dynamically re-wires a task's prerequisites with
// cycle detection. Tasks that are already running/waiting_human/done/archived
// cannot be modified (only not-yet-started / failed / cancelled tasks may be
// re-planned).
func (s *BotService) UpdateBotTaskDependencies(ctx context.Context, owner OwnerRef, botID, taskID int64, in UpdateBotTaskDependenciesInput) (store.Session, []store.SessionDependency, error) {
	s.taskStartMu.Lock()
	bot, updated, deps, previousStatus, err := s.updateBotTaskDependenciesLocked(ctx, owner, botID, taskID, in)
	s.taskStartMu.Unlock()
	if err != nil {
		return store.Session{}, nil, err
	}
	onFailure := ""
	if in.OnFailure != nil {
		onFailure = strings.ToLower(strings.TrimSpace(*in.OnFailure))
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskDependency, BotAssetActorBot,
		"task", "", nil, "task", "", 0, BotAuditOutcomeAllowed, "", map[string]any{
			"task_id": taskID, "depends_on": in.DependsOn, "on_failure": onFailure,
			"previous_status": previousStatus, "status": updated.Status,
		})
	// Re-planning a ready task may make it startable right away.
	if updated.Status == BotTaskStatusQueued {
		if _, rerr := s.ReconcileBotTaskDAGForBot(ctx, owner, botID); rerr != nil {
			slog.Warn("bot task dag: reconcile after dependency update failed", "bot_id", botID, "task_id", taskID, "error", rerr)
		}
		if fresh, ferr := s.getTaskForBot(ctx, owner, botID, taskID); ferr == nil {
			updated = fresh
		}
	}
	return updated, deps, nil
}

// updateBotTaskDependenciesLocked validates and applies a dependency edit while
// holding taskStartMu so it is serialized with Start/Stop/Delete/Retry.
func (s *BotService) updateBotTaskDependenciesLocked(ctx context.Context, owner OwnerRef, botID, taskID int64, in UpdateBotTaskDependenciesInput) (store.Bot, store.Session, []store.SessionDependency, string, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.Bot{}, store.Session{}, nil, "", err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return bot, store.Session{}, nil, "", err
	}
	previousStatus := task.Status
	switch task.Status {
	case BotTaskStatusRunning, BotTaskStatusWaitingHuman, BotTaskStatusDone, BotTaskStatusArchived:
		return bot, store.Session{}, nil, previousStatus, ErrBotTaskDependencyLocked
	}
	onFailure := ""
	if in.OnFailure != nil {
		onFailure = strings.ToLower(strings.TrimSpace(*in.OnFailure))
		if !IsValidBotTaskDependencyOnFailure(onFailure) {
			return bot, store.Session{}, nil, previousStatus, ErrBotTaskInvalidOnFailure
		}
	}
	if in.SetDependsOn {
		deps, err := normalizeDependencyIDs(in.DependsOn)
		if err != nil {
			return bot, store.Session{}, nil, previousStatus, err
		}
		existing, err := s.q.ListSessionDependenciesByBot(ctx, botID)
		if err != nil {
			return bot, store.Session{}, nil, previousStatus, err
		}
		if err := checkDependencyCycle(existing, taskID, deps); err != nil {
			return bot, store.Session{}, nil, previousStatus, err
		}
		for _, depID := range deps {
			if err := s.validateDependencyTarget(ctx, owner, botID, depID); err != nil {
				return bot, store.Session{}, nil, previousStatus, err
			}
		}
		policy := onFailure
		if policy == "" {
			policy = BotTaskDepOnFailureBlock
		}
		if err := s.q.DeleteSessionDependenciesByTask(ctx, taskID); err != nil {
			return bot, store.Session{}, nil, previousStatus, err
		}
		if len(deps) > 0 {
			if err := s.insertTaskDependencies(ctx, task, deps, policy, in.CreatedBy); err != nil {
				return bot, store.Session{}, nil, previousStatus, err
			}
		}
	} else if onFailure != "" {
		if err := s.q.UpdateSessionDependenciesOnFailure(ctx, store.UpdateSessionDependenciesOnFailureParams{
			OnFailure: onFailure, SessionID: taskID,
		}); err != nil {
			return bot, store.Session{}, nil, previousStatus, err
		}
	}

	updated, err := s.recomputeTaskDependencyStatus(ctx, owner, bot, task)
	if err != nil {
		return bot, store.Session{}, nil, previousStatus, err
	}
	updatedDeps, err := s.q.ListSessionDependenciesByTask(ctx, taskID)
	if err != nil {
		return bot, store.Session{}, nil, previousStatus, err
	}
	return bot, updated, updatedDeps, previousStatus, nil
}

// recomputeTaskDependencyStatus promotes/demotes a queued/blocked task based on
// its current dependency state. Other statuses (failed/cancelled/etc.) are left
// untouched until retry.
func (s *BotService) recomputeTaskDependencyStatus(ctx context.Context, owner OwnerRef, bot store.Bot, task store.Session) (store.Session, error) {
	if task.Status != BotTaskStatusQueued && task.Status != BotTaskStatusBlocked {
		return task, nil
	}
	deps, err := s.q.ListSessionDependenciesByTask(ctx, task.ID)
	if err != nil {
		return task, err
	}
	tasks, err := s.q.ListSessionsByBot(ctx, bot.ID)
	if err != nil {
		return task, err
	}
	state := evaluateTaskDependencies(deps, taskStatusMap(tasks))
	desired := BotTaskStatusQueued
	if !state.Satisfied {
		desired = BotTaskStatusBlocked
	}
	if desired == task.Status {
		return task, nil
	}
	updated, changed, err := s.transitionTaskStatusIfIn(ctx, task, []string{BotTaskStatusQueued, BotTaskStatusBlocked}, desired)
	if err != nil || !changed {
		return task, err
	}
	if desired == BotTaskStatusQueued {
		_ = s.mergeTaskMetadata(ctx, task.ID, map[string]any{botTaskBlockedMetaSignalKey: ""})
	}
	s.recordTaskStatusMessage(ctx, updated, task.Status, desired, 0)
	return updated, nil
}

// transitionTaskStatusIfIn performs a conditional status transition limited to
// the queued/blocked pair so concurrent starts/stops cannot be overwritten.
func (s *BotService) transitionTaskStatusIfIn(ctx context.Context, task store.Session, from []string, to string) (store.Session, bool, error) {
	if len(from) < 2 {
		from = append(from, BotTaskStatusQueued, BotTaskStatusBlocked)
	}
	var updated store.Session
	var changed bool
	for _, fromStatus := range []string{from[len(from)-2], from[len(from)-1]} {
		rows, err := s.q.UpdateSessionStatusIfIn(ctx, store.UpdateSessionStatusIfInParams{
			Status: to, StatusReason: "", ID: task.ID, Status_2: fromStatus,
		})
		if err != nil {
			return task, false, err
		}
		if rows > 0 {
			sess, gerr := s.q.GetSession(ctx, task.ID)
			if gerr != nil {
				return task, false, gerr
			}
			updated = sess
			changed = true
			break
		}
	}
	if !changed {
		return task, false, nil
	}
	_ = s.q.TouchSessionActivity(ctx, task.ID)
	return updated, true, nil
}

// --- cancel subtree ---------------------------------------------------------

// BotTaskCancelSubtreeResult reports what cancel_subtree changed.
type BotTaskCancelSubtreeResult struct {
	RootTaskID    int64              `json:"root_session_id"`
	Cancelled     []int64            `json:"cancelled_session_ids"`
	Skipped       []int64            `json:"skipped_session_ids"`
	CancelledRuns int                `json:"cancelled_runs"`
	AffectedTasks []int64            `json:"affected_session_ids"`
	Tasks         []BotTaskStatusRef `json:"tasks"`
}

// BotTaskStatusRef is a compact task id/status pair.
type BotTaskStatusRef struct {
	TaskID int64  `json:"session_id"`
	Status string `json:"status"`
	Title  string `json:"title,omitempty"`
}

// CancelBotTaskSubtree cancels a task and every transitive downstream task,
// stopping running sessions and active runs with the same semantics as
// StopBotTask. Already terminal tasks are left unchanged (idempotent).
func (s *BotService) CancelBotTaskSubtree(ctx context.Context, owner OwnerRef, botID, taskID int64) (BotTaskCancelSubtreeResult, error) {
	s.taskStartMu.Lock()
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		s.taskStartMu.Unlock()
		return BotTaskCancelSubtreeResult{}, err
	}
	root, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		s.taskStartMu.Unlock()
		return BotTaskCancelSubtreeResult{}, err
	}
	allDeps, err := s.q.ListSessionDependenciesByBot(ctx, botID)
	if err != nil {
		s.taskStartMu.Unlock()
		return BotTaskCancelSubtreeResult{}, err
	}
	dependentsOf := map[int64][]int64{}
	for _, d := range allDeps {
		dependentsOf[d.DependsOnSessionID] = append(dependentsOf[d.DependsOnSessionID], d.SessionID)
	}
	// BFS from root downstream.
	order := []int64{root.ID}
	seen := map[int64]bool{root.ID: true}
	for i := 0; i < len(order); i++ {
		children := append([]int64(nil), dependentsOf[order[i]]...)
		sort.Slice(children, func(a, b int) bool { return children[a] < children[b] })
		for _, child := range children {
			if seen[child] {
				continue
			}
			seen[child] = true
			order = append(order, child)
		}
	}
	result := BotTaskCancelSubtreeResult{
		RootTaskID:    root.ID,
		Cancelled:     []int64{},
		Skipped:       []int64{},
		AffectedTasks: order,
		Tasks:         make([]BotTaskStatusRef, 0, len(order)),
	}
	for _, id := range order {
		task := root
		if id != root.ID {
			task, err = s.getTaskForBot(ctx, owner, botID, id)
			if err != nil {
				// Task vanished (deleted/archived); skip.
				result.Skipped = append(result.Skipped, id)
				continue
			}
		}
		res, serr := s.stopBotTaskLocked(ctx, owner, bot, task)
		if serr != nil {
			s.taskStartMu.Unlock()
			return result, serr
		}
		result.CancelledRuns += res.CancelledRuns
		if res.Stopped {
			result.Cancelled = append(result.Cancelled, id)
		} else {
			result.Skipped = append(result.Skipped, id)
		}
		result.Tasks = append(result.Tasks, BotTaskStatusRef{TaskID: id, Status: res.Task.Status, Title: task.Title})
	}
	s.taskStartMu.Unlock()

	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskCancelSubtree, BotAssetActorBot,
		"task", "", nil, "task", "", 0, BotAuditOutcomeAllowed, "", map[string]any{
			"root_task_id": root.ID, "cancelled": result.Cancelled, "skipped": result.Skipped,
			"cancelled_runs": result.CancelledRuns,
		})
	if len(result.Cancelled) > 0 {
		s.reconcileTaskDependentsBestEffort(ctx, owner, bot, root.ID)
	}
	return result, nil
}

// --- retry ------------------------------------------------------------------

// RetryBotTask retries a failed or cancelled task. When its dependencies are
// satisfied it resets the task to queued and starts a new run (subject to
// kill-switch / bot-active / concurrency limits); otherwise the task is reset
// to blocked and will be scheduled once its prerequisites resolve. The
// returned run is nil when the retry remains blocked or deferred by limits.
func (s *BotService) RetryBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) (store.Session, *store.SessionRun, error) {
	s.taskStartMu.Lock()
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, err
	}
	if task.Status != BotTaskStatusFailed && task.Status != BotTaskStatusCancelled {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, ErrBotTaskNotRetryable
	}
	if s.nodeExec != nil && s.nodeExec.nodes != nil {
		var rerr error
		task, rerr = s.reassignTaskNodeForRetry(ctx, owner, bot, task)
		if rerr != nil {
			s.taskStartMu.Unlock()
			return task, nil, rerr
		}
	}
	runs, err := s.q.ListSessionRunsByBotAndSession(ctx, store.ListSessionRunsByBotAndSessionParams{
		BotID:     bot.ID,
		SessionID: task.ID,
	})
	if err != nil {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, err
	}
	for _, r := range runs {
		if !IsTerminalBotRunStatus(r.Status) {
			s.taskStartMu.Unlock()
			return store.Session{}, nil, ErrBotTaskAlreadyRunning
		}
	}
	if blocked, kerr := isBotKillSwitchEnabled(ctx, s.db, owner); kerr != nil {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, kerr
	} else if blocked {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, ErrBotKillSwitchEnabled
	}
	if bot.Status != BotStatusActive {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, ErrBotPolicyBotInactive
	}
	deps, err := s.q.ListSessionDependenciesByTask(ctx, taskID)
	if err != nil {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, err
	}
	allTasks, err := s.q.ListSessionsByBot(ctx, bot.ID)
	if err != nil {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, err
	}
	state := evaluateTaskDependencies(deps, taskStatusMap(allTasks))
	nextStatus := BotTaskStatusQueued
	if !state.Satisfied {
		nextStatus = BotTaskStatusBlocked
	}
	updated, err := s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{Status: nextStatus, ID: task.ID})
	if err != nil {
		s.taskStartMu.Unlock()
		return store.Session{}, nil, err
	}
	_ = s.q.TouchSessionActivity(ctx, task.ID)
	_ = s.mergeTaskMetadata(ctx, task.ID, map[string]any{botTaskBlockedMetaSignalKey: ""})
	previousStatus := task.Status
	s.recordTaskStatusMessage(ctx, updated, previousStatus, nextStatus, 0)
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskRetry, BotAssetActorBot,
		"task", "", nil, "task", "", 0, BotAuditOutcomeAllowed, "", map[string]any{
			"task_id": task.ID, "previous_status": previousStatus, "status": nextStatus,
		})
	s.taskStartMu.Unlock()

	if nextStatus == BotTaskStatusBlocked {
		s.reconcileTaskDependentsBestEffort(ctx, owner, bot, task.ID)
		return updated, nil, nil
	}
	// Respect concurrency before starting. If blocked by limits the task stays
	// queued and the scheduler will pick it up later.
	if !s.taskStartWithinLimits(ctx, owner, bot, 0, 0) {
		return updated, nil, nil
	}
	startedTask, run, serr := s.StartBotTask(ctx, owner, botID, taskID)
	if serr != nil {
		return startedTask, nil, serr
	}
	return startedTask, &run, nil
}

// --- scheduler --------------------------------------------------------------

// BotTaskDAGReconcileResult summarizes one scheduler sweep.
type BotTaskDAGReconcileResult struct {
	Started  int `json:"started"`
	Promoted int `json:"promoted"`
	Blocked  int `json:"blocked"`
	Notified int `json:"notified"`
}

// taskConcurrencyLimits returns the configured max parallel tasks per Bot and
// per Owner (reasonable defaults 4 / 16 when unset).
func (s *BotService) taskConcurrencyLimits() (int, int) {
	perBot, perOwner := s.taskMaxConcurrentPerBot, s.taskMaxConcurrentPerOwner
	if perBot <= 0 {
		perBot = defaultTaskMaxConcurrentPerBot
	}
	if perOwner <= 0 {
		perOwner = defaultTaskMaxConcurrentPerOwner
	}
	return perBot, perOwner
}

// SetTaskConcurrencyLimits configures the scheduler parallelism caps. Values
// <= 0 restore the defaults.
func (s *BotService) SetTaskConcurrencyLimits(perBot, perOwner int) {
	s.taskMaxConcurrentPerBot = perBot
	s.taskMaxConcurrentPerOwner = perOwner
}

// taskStartWithinLimits reports whether another task may start for the bot and
// owner given the current running/waiting_human counts plus local increments.
func (s *BotService) taskStartWithinLimits(ctx context.Context, owner OwnerRef, bot store.Bot, botInc, ownerInc int) bool {
	perBot, perOwner := s.taskConcurrencyLimits()
	var runningBot, runningOwner int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE bot_id = ? AND kind IN ('agent','terminal') AND status IN ('running','waiting_human')`,
		bot.ID).Scan(&runningBot); err != nil {
		slog.Warn("bot task dag: count bot running failed", "bot_id", bot.ID, "error", err)
		return false
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE owner_type = ? AND owner_id = ? AND bot_id IS NOT NULL AND kind IN ('agent','terminal') AND status IN ('running','waiting_human')`,
		owner.Type, owner.ID).Scan(&runningOwner); err != nil {
		slog.Warn("bot task dag: count owner running failed", "error", err)
		return false
	}
	return int(runningBot)+botInc < perBot && int(runningOwner)+ownerInc < perOwner
}

// ReconcileBotTaskDAG scans every Bot's queued/blocked Agent tasks, promotes
// tasks whose dependencies are satisfied, blocks tasks whose upstream failed
// or was cancelled (notifying the main conversation), and auto-starts ready
// tasks with auto_start enabled within concurrency limits. It is idempotent and
// safe to call from the periodic ticker and on server startup (restart
// recovery is purely DB-driven; no in-memory scheduling state is required).
func (s *BotService) ReconcileBotTaskDAG(ctx context.Context) (BotTaskDAGReconcileResult, error) {
	result := BotTaskDAGReconcileResult{}
	if s.db == nil || s.q == nil {
		return result, nil
	}
	type botKey struct {
		ownerType string
		ownerID   int64
		botID     int64
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT t.owner_type, t.owner_id, t.bot_id
		FROM sessions t
		JOIN bots b ON b.id = t.bot_id
		WHERE t.kind = ? AND t.bot_id IS NOT NULL AND t.status IN (?, ?) AND b.status = ?
		ORDER BY t.bot_id ASC`,
		BotTaskTypeAgent, BotTaskStatusQueued, BotTaskStatusBlocked, BotStatusActive)
	if err != nil {
		return result, err
	}
	var keys []botKey
	for rows.Next() {
		var k botKey
		if err := rows.Scan(&k.ownerType, &k.ownerID, &k.botID); err != nil {
			rows.Close()
			return result, err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()

	killSwitchCache := map[OwnerRef]bool{}
	for _, k := range keys {
		if ctx.Err() != nil {
			break
		}
		owner := OwnerRef{Type: k.ownerType, ID: k.ownerID}
		bot, berr := s.q.GetBot(ctx, k.botID)
		if berr != nil || bot.Status != BotStatusActive {
			continue
		}
		blocked, ok := killSwitchCache[owner]
		if !ok {
			blocked, _ = isBotKillSwitchEnabled(ctx, s.db, owner)
			killSwitchCache[owner] = blocked
		}
		if blocked {
			continue
		}
		part, rerr := s.reconcileBotTasks(ctx, owner, bot, nil, true, killSwitchCache)
		if rerr != nil {
			slog.Warn("bot task dag: reconcile bot failed", "bot_id", bot.ID, "error", rerr)
			continue
		}
		result.Started += part.Started
		result.Promoted += part.Promoted
		result.Blocked += part.Blocked
		result.Notified += part.Notified
	}
	return result, nil
}

// ReconcileBotTaskDAGForBot reconciles queued/blocked tasks of a single Bot.
func (s *BotService) ReconcileBotTaskDAGForBot(ctx context.Context, owner OwnerRef, botID int64) (BotTaskDAGReconcileResult, error) {
	result := BotTaskDAGReconcileResult{}
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return result, err
	}
	if bot.Status != BotStatusActive {
		return result, nil
	}
	blocked, kerr := isBotKillSwitchEnabled(ctx, s.db, owner)
	if kerr != nil {
		return result, kerr
	}
	if blocked {
		return result, nil
	}
	return s.reconcileBotTasks(ctx, owner, bot, nil, true, map[OwnerRef]bool{owner: false})
}

// reconcileTaskDependentsBestEffort re-evaluates only the direct dependents of
// changedTaskID (plus auto-starting newly ready dependents). Used after an
// upstream task reaches a terminal state so blocked notifications and ready
// promotion happen without sweeping unrelated queued tasks.
func (s *BotService) reconcileTaskDependentsBestEffort(ctx context.Context, owner OwnerRef, bot store.Bot, changedTaskID int64) {
	if s == nil || s.db == nil || s.q == nil || bot.ID <= 0 {
		return
	}
	allDeps, err := s.q.ListSessionDependenciesByBot(ctx, bot.ID)
	if err != nil {
		slog.Warn("bot task dag: load deps failed", "bot_id", bot.ID, "error", err)
		return
	}
	var ids []int64
	seen := map[int64]bool{}
	for _, d := range allDeps {
		if d.DependsOnSessionID == changedTaskID && !seen[d.SessionID] {
			seen[d.SessionID] = true
			ids = append(ids, d.SessionID)
		}
	}
	if len(ids) == 0 {
		return
	}
	killSwitchCache := map[OwnerRef]bool{}
	if blocked, _ := isBotKillSwitchEnabled(ctx, s.db, owner); blocked {
		killSwitchCache[owner] = true
	}
	if _, err := s.reconcileBotTasks(ctx, owner, bot, ids, true, killSwitchCache); err != nil {
		slog.Warn("bot task dag: reconcile dependents failed", "bot_id", bot.ID, "changed_task_id", changedTaskID, "error", err)
	}
}

// reconcileBotTasks is the shared engine for the full sweep and targeted
// dependent reconciliation. When candidateIDs is nil, every queued/blocked
// Agent task of the Bot is evaluated; otherwise only the given tasks are.
func (s *BotService) reconcileBotTasks(
	ctx context.Context,
	owner OwnerRef,
	bot store.Bot,
	candidateIDs []int64,
	allowStart bool,
	killSwitchCache map[OwnerRef]bool,
) (BotTaskDAGReconcileResult, error) {
	result := BotTaskDAGReconcileResult{}
	if s.deliverer == nil || s.db == nil {
		// Without a deliverer we can still update states/notifications, but
		// starting would fail; keep status transitions working regardless.
	}
	tasks, err := s.q.ListSessionsByBot(ctx, bot.ID)
	if err != nil {
		return result, err
	}
	allDeps, err := s.q.ListSessionDependenciesByBot(ctx, bot.ID)
	if err != nil {
		return result, err
	}
	statusByTask := taskStatusMap(tasks)
	taskByID := make(map[int64]store.Session, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}
	candidateSet := map[int64]bool{}
	if candidateIDs != nil {
		for _, id := range candidateIDs {
			candidateSet[id] = true
		}
	}
	var candidates []store.Session
	for _, t := range tasks {
		if t.Kind != BotTaskTypeAgent {
			continue
		}
		if t.Status != BotTaskStatusQueued && t.Status != BotTaskStatusBlocked {
			continue
		}
		if candidateIDs != nil && !candidateSet[t.ID] {
			continue
		}
		candidates = append(candidates, t)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})

	killBlocked, hasKS := killSwitchCache[owner]
	if !hasKS && s.db != nil {
		killBlocked, _ = isBotKillSwitchEnabled(ctx, s.db, owner)
		killSwitchCache[owner] = killBlocked
	}

	var toStart []store.Session
	for _, task := range candidates {
		deps := depsForTask(allDeps, task.ID)
		state := evaluateTaskDependencies(deps, statusByTask)
		switch task.Status {
		case BotTaskStatusBlocked:
			if state.Satisfied {
				updated, changed, uerr := s.transitionTaskStatusIfIn(ctx, task, []string{BotTaskStatusQueued, BotTaskStatusBlocked}, BotTaskStatusQueued)
				if uerr != nil || !changed {
					continue
				}
				result.Promoted++
				statusByTask[task.ID] = BotTaskStatusQueued
				_ = s.mergeTaskMetadata(ctx, task.ID, map[string]any{botTaskBlockedMetaSignalKey: ""})
				s.recordTaskStatusMessage(ctx, updated, BotTaskStatusBlocked, BotTaskStatusQueued, 0)
				task = updated
				taskByID[task.ID] = updated
			} else {
				if s.maybeNotifyTaskBlocked(ctx, owner, bot, task, deps, state, statusByTask) {
					result.Notified++
				}
				continue
			}
		case BotTaskStatusQueued:
			if len(deps) > 0 && !state.Satisfied {
				updated, changed, uerr := s.transitionTaskStatusIfIn(ctx, task, []string{BotTaskStatusQueued, BotTaskStatusBlocked}, BotTaskStatusBlocked)
				if uerr == nil && changed {
					result.Blocked++
					statusByTask[task.ID] = BotTaskStatusBlocked
					task = updated
					taskByID[task.ID] = updated
					s.recordTaskStatusMessage(ctx, updated, BotTaskStatusQueued, BotTaskStatusBlocked, 0)
				}
				if s.maybeNotifyTaskBlocked(ctx, owner, bot, task, deps, state, statusByTask) {
					result.Notified++
				}
				continue
			}
		}
		if !state.Satisfied {
			continue
		}
		if task.AutoStart == 0 {
			continue
		}
		if !allowStart || killBlocked || bot.Status != BotStatusActive || s.deliverer == nil {
			continue
		}
		toStart = append(toStart, task)
	}

	if len(toStart) == 0 {
		return result, nil
	}
	perBot, perOwner := s.taskConcurrencyLimits()
	var runningBot, runningOwner int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE bot_id = ? AND kind IN ('agent','terminal') AND status IN ('running','waiting_human')`,
		bot.ID).Scan(&runningBot); err != nil {
		return result, err
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE owner_type = ? AND owner_id = ? AND bot_id IS NOT NULL AND kind IN ('agent','terminal') AND status IN ('running','waiting_human')`,
		owner.Type, owner.ID).Scan(&runningOwner); err != nil {
		return result, err
	}
	botInc, ownerInc := 0, 0
	for _, task := range toStart {
		if int(runningBot)+botInc >= perBot || int(runningOwner)+ownerInc >= perOwner {
			break
		}
		_, _, serr := s.StartBotTask(ctx, owner, bot.ID, task.ID)
		switch {
		case serr == nil:
			result.Started++
			botInc++
			ownerInc++
		case errors.Is(serr, ErrBotTaskAlreadyRunning),
			errors.Is(serr, ErrBotTaskDependenciesUnsatisfied),
			errors.Is(serr, ErrBotKillSwitchEnabled),
			errors.Is(serr, ErrBotPolicyBotInactive),
			errors.Is(serr, ErrBotTaskArchived),
			errors.Is(serr, ErrNodeOfflineDispatch),
			errors.Is(serr, ErrNoEligibleExecutionNode):
			// Expected races/policy/node-wait blocks.
		default:
			slog.Warn("bot task dag: auto-start failed", "task_id", task.ID, "bot_id", bot.ID, "error", serr)
		}
	}
	return result, nil
}

// maybeNotifyTaskBlocked notifies the main conversation once per distinct
// blocking signature so repeated sweeps do not spam the Bot.
func (s *BotService) maybeNotifyTaskBlocked(
	ctx context.Context,
	owner OwnerRef,
	bot store.Bot,
	task store.Session,
	deps []store.SessionDependency,
	state taskDependencyState,
	statusByTask map[int64]string,
) bool {
	if state.Satisfied || len(deps) == 0 {
		return false
	}
	reason := state.blockedReason()
	if reason == "waiting_dependencies" {
		return false // normal wait; only upstream failure/cancel/archive notifies the Bot
	}
	blockers := state.blockers()
	if len(blockers) == 0 {
		return false
	}
	sig := fmt.Sprintf("%s:%v", reason, blockers)
	if taskBlockedSignal(task.Metadata) == sig {
		return false
	}
	if err := s.mergeTaskMetadata(ctx, task.ID, map[string]any{botTaskBlockedMetaSignalKey: sig}); err != nil {
		slog.Debug("bot task dag: persist blocked signal failed", "task_id", task.ID, "error", err)
	}
	s.recordTaskStatusMessage(ctx, task, BotTaskStatusQueued, BotTaskStatusBlocked, 0)
	if s.deliverer == nil {
		return false
	}
	blockerDesc := make([]string, 0, len(blockers))
	for _, id := range blockers {
		status := statusByTask[id]
		blockerDesc = append(blockerDesc, fmt.Sprintf("#%d(%s)", id, status))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "【任务阻塞】任务 #%d「%s」因上游任务 %s %s 而进入 blocked 状态（on_failure=block）。\n\n",
		task.ID, task.Title, strings.Join(blockerDesc, "、"), reason)
	fmt.Fprintf(&sb, "请调用 bot_task_plan_status 查看 DAG 状态，并按需调用 bot_task_update_dependencies(session_id=%d, ...) 重连依赖、bot_task_retry 重试上游任务，或 bot_task_cancel_subtree 取消子树。", task.ID)
	if err := s.deliverTaskMessageToMain(ctx, owner, bot, task, sb.String(), false); err != nil {
		slog.Warn("bot task dag: deliver blocked notification failed", "task_id", task.ID, "error", err)
		return false
	}
	return true
}

func taskBlockedSignal(metadata string) string {
	if strings.TrimSpace(metadata) == "" {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(metadata), &obj); err != nil {
		return ""
	}
	if v, ok := obj[botTaskBlockedMetaSignalKey].(string); ok {
		return v
	}
	return ""
}
