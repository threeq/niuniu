package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/git"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Session-native floor gate. The floor gate ("底线闸") checks a project's
// floor_command (projects.floor_command) against every repo worktree of a
// session before it may be finalized as 'done'. It runs at the single
// completion choke point (RequestWorkspaceCompletion) and is async — the
// terminal outcome lands via the gate callback and is observable on the
// session's status / status_reason plus the gate_done event.

// CompletionTrigger identifies who asked to complete a session. It selects how a
// failed floor gate is handled: a human mark-done leaves the failure for the
// user to act on; an automatic completion re-engages the agent to self-fix,
// bounded by floor_retry_count.
type CompletionTrigger string

const (
	TriggerHuman CompletionTrigger = "human"
	TriggerAuto  CompletionTrigger = "auto"
)

// CompletionStatus is the synchronous outcome of RequestWorkspaceCompletion. The
// gate itself is async, so a session with a non-empty floor gate returns
// CompletionGateChecking immediately and resolves later via the gate callback.
type CompletionStatus string

const (
	CompletionFinalized    CompletionStatus = "finalized"
	CompletionGateChecking CompletionStatus = "gate_checking"
)

// RequestCompletionResult is the synchronous result of RequestWorkspaceCompletion.
type RequestCompletionResult struct {
	Status CompletionStatus `json:"status"`
	// Warnings is carried from finalize only when the session finalized
	// synchronously (no floor gate).
	Warnings []string `json:"warnings,omitempty"`
}

// FloorRetryKicker re-engages a session's autohost agent to self-fix a failed
// floor gate. Optional; nil-safe — with no kicker wired an auto failure escalates
// straight to attention instead of self-fixing.
type FloorRetryKicker interface {
	KickFloorRetry(ctx context.Context, sessionID int64, failures []GateFailure)
}

const (
	defaultFloorRetryLimit = 3
	floorSpecJobTimeout    = 10 * time.Minute
	floorRetryMetaKey      = "floor_retry_count"
)

// floorSpec is one resolved floor check. specID == 0 identifies the project's
// floor command (projects.floor_command), which carries its command inline and
// is always blocking.
type floorSpec struct {
	specID        int64
	severity      string
	codeProbeOnly bool
	command       string
	timeoutSec    int
}

func (f floorSpec) isProjectFloorCommand() bool { return f.specID == 0 }

func runFloorCheck(ctx context.Context, exec GateSpecExecutor, sp floorSpec, repoPath string) (bool, string, error) {
	if sp.isProjectFloorCommand() {
		return exec.ExecuteCommand(ctx, sp.command, sp.timeoutSec, repoPath)
	}
	return true, "", nil
}

// SetFloorGateDeps wires the dependencies the floor gate needs. Called once at
// boot (server.New). All are optional/nil-safe:
//   - db: raw *store.DB for the project floor_command read that is not modelled
//     in sqlc.
//   - gateExec: the command executor (harness CheckRunner adapter). nil => no
//     floor gate ever runs (every completion finalizes directly).
//   - kicker: autohost re-engage on auto failure. nil => escalate to attention.
//   - retryLimit: max auto self-fix rounds before escalating (<=0 => default 3).
func (s *SessionOpsService) SetFloorGateDeps(db *sql.DB, gateExec GateSpecExecutor, kicker FloorRetryKicker, retryLimit int) {
	s.db = store.Wrap(db)
	s.gateExec = gateExec
	s.floorKicker = kicker
	s.floorRetryLimit = retryLimit
}

func (s *SessionOpsService) retryLimit() int {
	if s.floorRetryLimit <= 0 {
		return defaultFloorRetryLimit
	}
	return s.floorRetryLimit
}

// RequestWorkspaceCompletion is the single entry point for completing a
// session. It runs the project's floor gate and only finalizes (flips
// status='done') when the floor is green; on a blocking failure it routes by
// trigger and never deadlocks.
func (s *SessionOpsService) RequestWorkspaceCompletion(ctx context.Context, workspaceID int64, trigger CompletionTrigger) (RequestCompletionResult, error) {
	ws, err := s.q.GetSession(ctx, workspaceID)
	if err != nil {
		return RequestCompletionResult{}, fmt.Errorf("session not found: %w", err)
	}
	if ws.Status == SessionStatusRunning {
		return RequestCompletionResult{}, ErrSessionRunning
	}
	if ws.Status == SessionStatusDone {
		return RequestCompletionResult{Status: CompletionFinalized}, nil // idempotent
	}

	specs := s.listFloorSpecs(ctx, ws)
	if len(specs) == 0 || s.gateExec == nil {
		res, ferr := s.finalizeSessionDone(ctx, ws)
		if ferr != nil {
			return RequestCompletionResult{}, ferr
		}
		return RequestCompletionResult{Status: CompletionFinalized, Warnings: res.Warnings}, nil
	}

	if !s.beginFloorGate(workspaceID) {
		return RequestCompletionResult{Status: CompletionGateChecking}, nil
	}
	go s.runFloorGate(context.WithoutCancel(ctx), ws, specs, trigger)
	return RequestCompletionResult{Status: CompletionGateChecking}, nil
}

// listFloorSpecs resolves a session's project floor command. Returns nil when
// the session has no project or the project has no floor configured.
func (s *SessionOpsService) listFloorSpecs(ctx context.Context, ws store.Session) []floorSpec {
	if s.db == nil || !ws.ProjectID.Valid {
		return nil
	}
	var floorCmd string
	var floorTimeout int
	if err := s.db.QueryRowContext(ctx,
		`SELECT floor_command, floor_timeout_sec FROM projects WHERE id = ?`,
		ws.ProjectID.Int64).Scan(&floorCmd, &floorTimeout); err != nil {
		slog.Warn("floor gate: read project floor_command", "projectID", ws.ProjectID.Int64, "error", err)
		return nil
	}
	if strings.TrimSpace(floorCmd) == "" {
		return nil
	}
	return []floorSpec{{
		specID:        0,
		severity:      "error",
		codeProbeOnly: true,
		command:       floorCmd,
		timeoutSec:    floorTimeout,
	}}
}

// runFloorGate executes the floor specs across every repo worktree of the
// session and aggregates the result. It then dispatches the outcome via
// onFloorGateDone. Runs in its own goroutine; a panic here must not take down
// the server.
func (s *SessionOpsService) runFloorGate(ctx context.Context, ws store.Session, specs []floorSpec, trigger CompletionTrigger) {
	defer s.endFloorGate(ws.ID)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("floor gate: panic recovered", "sessionID", ws.ID, "panic", r, "stack", string(debug.Stack()))
			s.onFloorGateDone(context.Background(), ws, false, []GateFailure{{Reason: "executor_error", Output: fmt.Sprintf("floor gate panicked: %v", r)}}, trigger)
		}
	}()

	paths := s.worktreePaths(ctx, ws)
	codeDiff, anyOutput := s.probeOutput(ctx, ws)
	var runSpecs []floorSpec
	naCount := 0
	ranNonCodeFloor := false
	for _, sp := range specs {
		if sp.codeProbeOnly && !codeDiff {
			naCount++
			slog.Info("floor gate: code-class spec N/A (no code diff)", "sessionID", ws.ID, "specID", sp.specID)
			continue
		}
		if !sp.codeProbeOnly {
			ranNonCodeFloor = true
		}
		runSpecs = append(runSpecs, sp)
	}

	total := len(runSpecs) * len(paths)
	idx := 0
	passed := true
	var failures []GateFailure

specLoop:
	for _, sp := range runSpecs {
		for _, p := range paths {
			jobCtx, cancel := context.WithTimeout(ctx, floorSpecJobTimeout)
			ok, output, execErr := runFloorCheck(jobCtx, s.gateExec, sp, p)
			cancel()
			idx++
			s.publishFloorProgress(ws, sp.specID, idx, total, ok && execErr == nil)

			if ok && execErr == nil {
				continue
			}
			if sp.severity != "error" {
				slog.Info("floor gate: advisory spec failed (non-blocking)",
					"sessionID", ws.ID, "specID", sp.specID, "repo", p, "severity", sp.severity)
				continue
			}
			passed = false
			failures = append(failures, GateFailure{
				SpecID: sp.specID,
				Output: truncateStr(floorFailureOutput(p, output, execErr), 4096),
				Reason: floorFailureReason(execErr),
			})
			break specLoop
		}
	}

	if passed && !codeDiff && naCount > 0 && !ranNonCodeFloor && !anyOutput {
		passed = false
		failures = append(failures, GateFailure{
			Reason: "no_output",
			Output: "底线(产出非空): 无代码 diff 且会话未产出任何文件",
		})
		slog.Info("floor gate: non-code产出非空兜底 blocked (empty session)", "sessionID", ws.ID)
	}

	s.publishFloorDone(ws, passed, failures)
	s.onFloorGateDone(ctx, ws, passed, failures, trigger)
}

func summarizeGateFailures(failures []GateFailure) string {
	if len(failures) == 0 {
		return "底线未通过"
	}
	parts := make([]string, 0, len(failures))
	for _, f := range failures {
		if f.SpecID == 0 && f.Reason != "no_output" {
			parts = append(parts, fmt.Sprintf("底线命令(%s)", f.Reason))
			continue
		}
		if f.SpecID == 0 {
			parts = append(parts, f.Reason)
			continue
		}
		parts = append(parts, fmt.Sprintf("spec#%d(%s)", f.SpecID, f.Reason))
	}
	return strings.Join(parts, ", ")
}

func (s *SessionOpsService) probeOutput(ctx context.Context, ws store.Session) (codeDiff, anyOutput bool) {
	for _, p := range s.worktreePaths(ctx, ws) {
		diffs, err := git.Diff(p, "")
		if err != nil {
			return true, true
		}
		if len(diffs) > 0 {
			return true, true
		}
		if !anyOutput {
			entries, serr := git.Status(p)
			if serr != nil {
				return true, true
			}
			if len(entries) > 0 {
				anyOutput = true
			}
		}
	}
	return false, anyOutput
}

// onFloorGateDone collects the gate result. Green -> finalize. Blocked ->
// set the session to attention with the blocking reason and route by trigger.
func (s *SessionOpsService) onFloorGateDone(ctx context.Context, ws store.Session, passed bool, failures []GateFailure, trigger CompletionTrigger) {
	if passed {
		if s.checkpoints != nil {
			if _, err := s.checkpoints.Snapshot(ctx, 0, ws.ID,
				CheckpointKindGatePass, "底线闸通过", CheckpointGateStatusPass); err != nil {
				slog.Warn("floor gate: checkpoint-on-pass failed", "sessionID", ws.ID, "error", err)
			}
		}
		if _, err := s.finalizeSessionDone(ctx, ws); err != nil {
			slog.Error("floor gate: finalize after pass", "sessionID", ws.ID, "error", err)
		}
		return
	}

	blockReason := summarizeGateFailures(failures)
	if _, err := s.q.UpdateSessionStatusAndReason(ctx, store.UpdateSessionStatusAndReasonParams{
		Status:       SessionStatusAttention,
		StatusReason: blockReason,
		ID:           ws.ID,
	}); err != nil {
		slog.Warn("floor gate: set session attention", "sessionID", ws.ID, "error", err)
	}
	slog.Info("floor gate: blocked", "sessionID", ws.ID, "trigger", trigger, "failures", len(failures))

	switch trigger {
	case TriggerAuto:
		n := s.incrFloorRetry(ctx, ws.ID)
		if n <= s.retryLimit() && s.floorKicker != nil {
			slog.Info("floor gate: auto self-fix kick", "sessionID", ws.ID, "attempt", n, "limit", s.retryLimit())
			if s.checkpoints != nil {
				if step, ok, rerr := s.checkpoints.RevertToLastPassing(ctx, ws.ID); rerr != nil {
					slog.Warn("floor gate: revert-to-last-passing failed", "sessionID", ws.ID, "error", rerr)
				} else if ok {
					slog.Info("floor gate: reverted to last passing checkpoint before self-fix", "sessionID", ws.ID, "step", step)
				}
			}
			s.floorKicker.KickFloorRetry(ctx, ws.ID, failures)
			return
		}
		slog.Warn("floor gate: auto self-fix exhausted, escalating to attention",
			"sessionID", ws.ID, "attempts", n, "limit", s.retryLimit())
	case TriggerHuman:
		// Human path: the session now carries attention + status_reason and the
		// gate_done(failures) event; no auto retry.
	}
}

func (s *SessionOpsService) worktreePaths(ctx context.Context, ws store.Session) []string {
	if s.ws != nil {
		if groups, err := s.ws.ListWorktreeGroups(ctx, ws.ID); err == nil && len(groups) > 0 {
			paths := make([]string, 0, len(groups))
			for _, g := range groups {
				paths = append(paths, g.Path)
			}
			return paths
		}
	}
	return []string{ws.Path}
}

// incrFloorRetry atomically increments and returns the session's floor retry
// counter stored in metadata.
func (s *SessionOpsService) incrFloorRetry(ctx context.Context, sessionID int64) int {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return 0
	}
	obj := map[string]any{}
	if strings.TrimSpace(sess.Metadata) != "" {
		_ = json.Unmarshal([]byte(sess.Metadata), &obj)
	}
	n := 0
	if v, ok := obj[floorRetryMetaKey].(float64); ok {
		n = int(v)
	}
	n++
	obj[floorRetryMetaKey] = n
	b, err := json.Marshal(obj)
	if err != nil {
		return 0
	}
	if err := s.q.UpdateSessionMetadata(ctx, store.UpdateSessionMetadataParams{
		Metadata: string(b),
		ID:       sessionID,
	}); err != nil {
		slog.Warn("floor gate: write floor_retry_count", "sessionID", sessionID, "error", err)
		return 0
	}
	return n
}

func (s *SessionOpsService) beginFloorGate(sessionID int64) bool {
	s.floorMu.Lock()
	defer s.floorMu.Unlock()
	if s.floorInFlight == nil {
		s.floorInFlight = make(map[int64]struct{})
	}
	if _, ok := s.floorInFlight[sessionID]; ok {
		return false
	}
	s.floorInFlight[sessionID] = struct{}{}
	return true
}

func (s *SessionOpsService) endFloorGate(sessionID int64) {
	s.floorMu.Lock()
	defer s.floorMu.Unlock()
	delete(s.floorInFlight, sessionID)
}

// RecoverFloorGates收口 sessions left mid-gate by a crash. The legacy persisted
// gate state lived on issues (removed in the unified Session model); there is
// no persisted gate state to recover.
func (s *SessionOpsService) RecoverFloorGates(ctx context.Context) {}

func (s *SessionOpsService) publishFloorProgress(ws store.Session, specID int64, index, total int, passed bool) {
	if s.bus == nil {
		return
	}
	s.bus.Publish(event.OutputEvent{
		Type:        event.EventGateProgress,
		Role:        "system",
		Ts:          time.Now().UnixMilli(),
		WorkspaceId: ws.ID,
		GateProgress: &event.GateProgressPayload{
			SpecID: specID, Index: index, Total: total, Passed: passed,
		},
	})
}

func (s *SessionOpsService) publishFloorDone(ws store.Session, passed bool, failures []GateFailure) {
	if s.bus == nil {
		return
	}
	details := make([]event.GateFailureDetail, 0, len(failures))
	for _, f := range failures {
		details = append(details, event.GateFailureDetail{
			SpecID: f.SpecID,
			Name:   gateFailureName(f),
			Reason: f.Reason,
			Output: f.Output,
		})
	}
	s.bus.Publish(event.OutputEvent{
		Type:        event.EventGateDone,
		Role:        "system",
		Ts:          time.Now().UnixMilli(),
		WorkspaceId: ws.ID,
		GateDone: &event.GateDonePayload{
			Passed: passed, FailureCount: len(failures), Failures: details,
		},
	})
}

func gateFailureName(f GateFailure) string {
	if f.SpecID != 0 {
		return fmt.Sprintf("spec#%d", f.SpecID)
	}
	if f.Reason == "no_output" {
		return "底线(产出非空)"
	}
	return "底线命令"
}

func floorFailureOutput(repoPath, output string, execErr error) string {
	prefix := "[repo " + repoPath + "] "
	if execErr != nil && errors.Is(execErr, context.DeadlineExceeded) {
		return prefix + "timed out\n" + output
	}
	if execErr != nil {
		return prefix + execErr.Error() + "\n" + output
	}
	return prefix + output
}

func floorFailureReason(execErr error) string {
	if execErr == nil {
		return "exit_nonzero"
	}
	if errors.Is(execErr, context.DeadlineExceeded) {
		return "timeout"
	}
	return "executor_error"
}
