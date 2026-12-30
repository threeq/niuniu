package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/git"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// ErrSessionRunning is returned by MarkSessionDone when the session is
// currently running and cannot be flipped without first stopping the agent.
var ErrSessionRunning = errors.New("session is currently running")

// ErrSessionNotDone is returned by UnmarkSessionDone when the session is not in
// the 'done' state; undo is only meaningful right after a mark-done.
var ErrSessionNotDone = errors.New("session is not done; cannot unmark")

// ErrInvalidPreviousStatus is returned when the caller asks UnmarkSessionDone
// to restore the session to a status outside the allow-list.
var ErrInvalidPreviousStatus = errors.New("invalid previous status")

// unmarkAllowedPreviousStatuses is the closed set of statuses that
// UnmarkSessionDone will restore to. running is excluded because mark-done
// refuses to flip from running; done is excluded because restoring to done is
// a no-op that would mask a malformed call.
var unmarkAllowedPreviousStatuses = map[string]struct{}{
	SessionStatusQueued:       {},
	SessionStatusNeedsReview:  {},
	SessionStatusAttention:    {},
	SessionStatusWaitingHuman: {},
}

type SessionOpsService struct {
	q  *store.Queries
	ws *SessionService
	// kanbanSvc is retained for issue-domain wiring but session completion no
	// longer writes issue lifecycle (Issue domain removed).
	kanbanSvc *KanbanService
	// bus is optional (nil in tests). When set, MarkSessionDone publishes a
	// session_completed event so downstream automation can advance.
	bus *event.Bus

	// Floor gate deps (wired via SetFloorGateDeps, all nil-safe). See floor_gate.go.
	db              *store.DB
	gateExec        GateSpecExecutor
	floorKicker     FloorRetryKicker
	floorRetryLimit int
	floorMu         sync.Mutex
	floorInFlight   map[int64]struct{}

	// execEvents is optional (nil in tests). Legacy issue execution timeline.
	execEvents *ExecEventService

	// gitIdentity resolves per-(user, repository) commit signatures.
	gitIdentity *GitIdentityService

	// checkpoints is optional (nil in tests). Wired via SetCheckpointService.
	checkpoints *CheckpointService
}

// SetExecEventService wires the legacy execution-timeline recorder. Optional.
func (s *SessionOpsService) SetExecEventService(e *ExecEventService) { s.execEvents = e }

// SetCheckpointService wires the hidden-ref checkpoint recorder used by the
// floor gate. Optional / nil-safe.
func (s *SessionOpsService) SetCheckpointService(c *CheckpointService) { s.checkpoints = c }

func NewSessionOpsService(q *store.Queries, ws *SessionService, kanbanSvc *KanbanService, bus *event.Bus) *SessionOpsService {
	return &SessionOpsService{q: q, ws: ws, kanbanSvc: kanbanSvc, bus: bus}
}

// publishSessionCompleted emits a session_completed event (legacy payload shape
// kept for automation subscribers).
func (s *SessionOpsService) publishSessionCompleted(sessionID int64, success bool) {
	if s.bus == nil {
		return
	}
	payload, err := json.Marshal(event.WorkspaceCompletedEvent{
		WorkspaceID: sessionID,
		IssueID:     0,
		Success:     success,
	})
	if err != nil {
		slog.Error("marshal session_completed event", "error", err, "sessionID", sessionID)
		return
	}
	s.bus.Publish(event.OutputEvent{
		Type:        event.EventWorkspaceCompleted,
		Content:     string(payload),
		Role:        "system",
		Ts:          time.Now().UnixMilli(),
		WorkspaceId: sessionID,
	})
}

// SetGitIdentityService wires the per-user/per-repo commit signature resolver.
func (s *SessionOpsService) SetGitIdentityService(gi *GitIdentityService) { s.gitIdentity = gi }

func (s *SessionOpsService) CommitWorktree(ctx context.Context, sessionID int64, worktreeName, message string, userID int64) error {
	path, err := s.resolveWorktreePath(ctx, sessionID, worktreeName)
	if err != nil {
		return err
	}
	if err := git.CommitAs(ctx, path, s.identityFor(ctx, sessionID, userID, path), message, true); err != nil {
		return err
	}
	s.publishGitAutomationEvent(event.EventGitCommit, sessionID, map[string]any{"worktree": worktreeName})
	return nil
}

func (s *SessionOpsService) MergeWorktree(ctx context.Context, sessionID int64, worktreeName, targetBranch string, userID int64) error {
	path, err := s.resolveWorktreePath(ctx, sessionID, worktreeName)
	if err != nil {
		return err
	}
	sourceBranch, err := git.CurrentBranch(path)
	if err != nil {
		return fmt.Errorf("get current branch: %w", err)
	}
	if err := git.MergeAs(path, sourceBranch, targetBranch, s.identityFor(ctx, sessionID, userID, path)); err != nil {
		return err
	}
	s.publishGitAutomationEvent(event.EventGitMerge, sessionID, map[string]any{"worktree": worktreeName, "target_branch": targetBranch})
	return nil
}

func (s *SessionOpsService) publishGitAutomationEvent(kind string, sessionID int64, payload map[string]any) {
	if s.bus == nil || sessionID <= 0 {
		return
	}
	s.bus.Publish(event.NewAutomationEvent(kind, &event.AutomationEventData{
		Kind:        kind,
		WorkspaceID: sessionID,
		SourceRef:   fmt.Sprintf("%s:%d:%d", kind, sessionID, time.Now().UnixNano()),
		Payload:     payload,
	}))
}

// SyncBranchIntoWorktree fast-forwards the named worktree's branch to
// sourceBranch when possible.
func (s *SessionOpsService) SyncBranchIntoWorktree(ctx context.Context, sessionID int64, worktreeName, sourceBranch string) error {
	path, err := s.resolveWorktreePath(ctx, sessionID, worktreeName)
	if err != nil {
		return err
	}
	return git.MergeFastForwardOnly(path, sourceBranch)
}

func (s *SessionOpsService) PushWorktree(ctx context.Context, sessionID int64, worktreeName string) error {
	path, err := s.resolveWorktreePath(ctx, sessionID, worktreeName)
	if err != nil {
		return err
	}
	if err := git.PushSetUpstream(path); err != nil {
		return err
	}
	s.publishGitAutomationEvent(event.EventGitPush, sessionID, map[string]any{"worktree": worktreeName})
	return nil
}

func (s *SessionOpsService) GenerateCommitMessage(ctx context.Context, sessionID int64, worktreeName string) (string, error) {
	path, err := s.resolveWorktreePath(ctx, sessionID, worktreeName)
	if err != nil {
		return "", err
	}
	return git.GenerateCommitMessage(path)
}

type WorktreeCompletionStep struct {
	Name          string `json:"name"`
	CommitMessage string `json:"commit_message"`
	TargetBranch  string `json:"target_branch,omitempty"`
}

type WorktreeCompletionResult struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "success" | "skipped" | "error"
	Error  string `json:"error,omitempty"`
}

func (s *SessionOpsService) CompleteSession(ctx context.Context, sessionID int64, mode string, steps []WorktreeCompletionStep, userID int64) ([]WorktreeCompletionResult, error) {
	results := make([]WorktreeCompletionResult, 0, len(steps))

	for _, step := range steps {
		path, err := s.resolveWorktreePath(ctx, sessionID, step.Name)
		if err != nil {
			results = append(results, WorktreeCompletionResult{Name: step.Name, Status: "error", Error: err.Error()})
			return results, fmt.Errorf("resolve worktree %s: %w", step.Name, err)
		}

		statuses, err := git.Status(path)
		if err != nil {
			results = append(results, WorktreeCompletionResult{Name: step.Name, Status: "error", Error: err.Error()})
			return results, fmt.Errorf("git status %s: %w", step.Name, err)
		}

		if len(statuses) > 0 && step.CommitMessage != "" {
			if err := git.CommitAs(ctx, path, s.identityFor(ctx, sessionID, userID, path), step.CommitMessage, true); err != nil {
				results = append(results, WorktreeCompletionResult{Name: step.Name, Status: "error", Error: err.Error()})
				return results, fmt.Errorf("commit %s: %w", step.Name, err)
			}
		}

		if mode == "merge" && step.TargetBranch != "" {
			sourceBranch, err := git.CurrentBranch(path)
			if err != nil {
				results = append(results, WorktreeCompletionResult{Name: step.Name, Status: "error", Error: err.Error()})
				return results, fmt.Errorf("get branch %s: %w", step.Name, err)
			}
			if err := git.MergeAs(path, sourceBranch, step.TargetBranch, s.identityFor(ctx, sessionID, userID, path)); err != nil {
				results = append(results, WorktreeCompletionResult{Name: step.Name, Status: "error", Error: err.Error()})
				return results, fmt.Errorf("merge %s: %w", step.Name, err)
			}
		} else if mode == "push" {
			if err := git.PushSetUpstream(path); err != nil {
				results = append(results, WorktreeCompletionResult{Name: step.Name, Status: "error", Error: err.Error()})
				return results, fmt.Errorf("push %s: %w", step.Name, err)
			}
		}

		results = append(results, WorktreeCompletionResult{Name: step.Name, Status: "success"})
	}

	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return results, fmt.Errorf("session not found: %w", err)
	}
	if _, err := s.finalizeSessionDone(ctx, sess); err != nil {
		return results, err
	}
	return results, nil
}

func (s *SessionOpsService) resolveWorktreePath(ctx context.Context, sessionID int64, worktreeName string) (string, error) {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return "", fmt.Errorf("session not found: %w", err)
	}
	groups, err := s.ws.ListWorktreeGroups(ctx, sessionID)
	if err != nil {
		return "", fmt.Errorf("list worktree groups: %w", err)
	}
	for _, g := range groups {
		if g.Name == worktreeName {
			return g.Path, nil
		}
	}
	return "", fmt.Errorf("worktree %q not found in session %d (path: %s)", worktreeName, sessionID, sess.Path)
}

func (s *SessionOpsService) repositoryIDForWorktreePath(ctx context.Context, sessionID int64, path string) int64 {
	rows, err := s.q.ListSessionSessionWorktrees(ctx, sessionID)
	if err != nil {
		return 0
	}
	clean := filepath.Clean(path)
	for _, wt := range rows {
		if filepath.Clean(wt.WorktreePath) == clean {
			return wt.RepositoryID
		}
	}
	return 0
}

func (s *SessionOpsService) identityFor(ctx context.Context, sessionID, userID int64, path string) git.Identity {
	if s.gitIdentity == nil {
		return git.Identity{}
	}
	if userID <= 0 {
		userID = s.sessionActingUserID(ctx, sessionID)
	}
	if userID <= 0 {
		return git.Identity{}
	}
	repoID := s.repositoryIDForWorktreePath(ctx, sessionID, path)
	id, err := s.gitIdentity.ResolveConfigured(ctx, userID, repoID)
	if err != nil {
		slog.Warn("resolve git identity for worktree; committing with ambient git config",
			"sessionID", sessionID, "userID", userID, "repoID", repoID, "err", err)
		return git.Identity{}
	}
	return id
}

func (s *SessionOpsService) sessionActingUserID(ctx context.Context, sessionID int64) int64 {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return 0
	}
	if sess.CurrentSessionUserID.Valid && sess.CurrentSessionUserID.Int64 > 0 {
		return sess.CurrentSessionUserID.Int64
	}
	if sess.OwnerType == "user" && sess.OwnerID > 0 {
		return sess.OwnerID
	}
	return 0
}

// MarkSessionDoneResult is the outcome of a successful MarkSessionDone call.
type MarkSessionDoneResult struct {
	Warnings []string
}

// MarkSessionDone flips session.status to 'done' (the unified replacement for
// workspace 'completed'). Refuses if the session is running. Idempotent.
func (s *SessionOpsService) MarkSessionDone(ctx context.Context, sessionID int64) (MarkSessionDoneResult, error) {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return MarkSessionDoneResult{}, fmt.Errorf("session not found: %w", err)
	}
	if sess.Status == SessionStatusRunning {
		return MarkSessionDoneResult{}, ErrSessionRunning
	}
	if sess.Status == SessionStatusDone {
		return MarkSessionDoneResult{}, nil // idempotent
	}
	return s.finalizeSessionDone(ctx, sess)
}

// finalizeSessionDone is the SINGLE write point for session.status='done'
// (design 2.4.3). Do NOT write 'done' anywhere else; route through here so the
// floor gate and completion invariants hold.
func (s *SessionOpsService) finalizeSessionDone(ctx context.Context, sess store.Session) (MarkSessionDoneResult, error) {
	if s.checkpoints != nil {
		if _, err := s.checkpoints.Snapshot(ctx, 0, sess.ID,
			CheckpointKindAutohostFinal, "收尾", ""); err != nil {
			slog.Warn("finalize: autohost-final checkpoint failed", "sessionID", sess.ID, "error", err)
		}
	}
	if _, err := s.q.UpdateSessionStatusAndReason(ctx, store.UpdateSessionStatusAndReasonParams{
		Status:       SessionStatusDone,
		StatusReason: "",
		ID:           sess.ID,
	}); err != nil {
		return MarkSessionDoneResult{}, fmt.Errorf("update session status: %w", err)
	}
	s.publishSessionCompleted(sess.ID, true)
	return MarkSessionDoneResult{}, nil
}

// UnmarkSessionDone reverts a session that was just flipped to 'done' back to a
// caller-supplied previous status from the allow-list.
func (s *SessionOpsService) UnmarkSessionDone(ctx context.Context, sessionID int64, previousStatus string) error {
	if _, ok := unmarkAllowedPreviousStatuses[previousStatus]; !ok {
		return ErrInvalidPreviousStatus
	}
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}
	if sess.Status != SessionStatusDone {
		return ErrSessionNotDone
	}
	if err := validateKindStatus(sess.Kind, previousStatus); err != nil {
		return err
	}
	if _, err := s.q.UpdateSessionStatusAndReason(ctx, store.UpdateSessionStatusAndReasonParams{
		Status:       previousStatus,
		StatusReason: "",
		ID:           sessionID,
	}); err != nil {
		return fmt.Errorf("update session status: %w", err)
	}
	return nil
}

// ReopenForMessage returns a 'done' session to the active state so a message
// from a peer session re-engages the SAME session's agent. Idempotent for
// non-done sessions. Archived sessions are never reopened.
func (s *SessionOpsService) ReopenForMessage(ctx context.Context, sessionID int64) error {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}
	if sess.Status == SessionStatusArchived {
		return ErrSessionArchived
	}
	if sess.Status != SessionStatusDone {
		return nil
	}
	if _, err := s.q.UpdateSessionStatusAndReason(ctx, store.UpdateSessionStatusAndReasonParams{
		Status:       SessionStatusQueued,
		StatusReason: "",
		ID:           sessionID,
	}); err != nil {
		return fmt.Errorf("update session status: %w", err)
	}
	return nil
}
