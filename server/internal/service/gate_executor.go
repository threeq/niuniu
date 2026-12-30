package service

import (
	"context"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/harness"
)

// defaultFloorCommandTimeoutSec bounds a project floor command that was stored
// without an explicit timeout. Generous because a floor is typically a full
// build+test run.
const defaultFloorCommandTimeoutSec = 600

// GateSpecExecutor runs a gate check against a session workspace and returns
// pass/fail + log. Implemented by an adapter over harness.CheckRunner.
type GateSpecExecutor interface {
	// ExecuteCommand runs a bare shell command as a gate check, for the project's
	// floor command (projects.floor_command) which is a plain column rather than
	// a harness_specs row. It reuses the same checker so timeout / exit-code /
	// output capture semantics are identical to a command_exit_code spec.
	ExecuteCommand(ctx context.Context, command string, timeoutSec int, workspacePath string) (passed bool, output string, err error)
}

// GateFailure records one failed gate execution.
type GateFailure struct {
	SpecID int64  `json:"specId"`
	Output string `json:"output"` // truncated to 4KB
	Reason string `json:"reason"` // "exit_nonzero" | "timeout" | "executor_error"
}

// checkRunnerExec adapts harness.CheckRunner to the GateSpecExecutor interface.
type checkRunnerExec struct {
	cr *harness.CheckRunner
}

// NewCheckRunnerExec creates a GateSpecExecutor backed by the existing harness
// CheckRunner infrastructure.
func NewCheckRunnerExec(cr *harness.CheckRunner) GateSpecExecutor {
	return &checkRunnerExec{cr: cr}
}

// ExecuteCommand runs command as a synthetic command_exit_code spec (ID 0, not
// persisted). A blank command passes: an unconfigured floor must never block.
func (e *checkRunnerExec) ExecuteCommand(ctx context.Context, command string, timeoutSec int, workspacePath string) (bool, string, error) {
	if strings.TrimSpace(command) == "" {
		return true, "", nil
	}
	if e.cr == nil {
		return true, "", nil
	}
	if timeoutSec <= 0 {
		timeoutSec = defaultFloorCommandTimeoutSec
	}
	res := e.cr.RunSingle(ctx, harness.Spec{
		Category:   "quality",
		Name:       "floor-command",
		Enabled:    true,
		Severity:   "error",
		Kind:       harness.KindCommandExitCode,
		Command:    command,
		TimeoutSec: timeoutSec,
	}, harness.CheckEnv{WorkspacePath: workspacePath})

	output := res.Message
	if res.Details != "" {
		output += "\n" + res.Details
	}
	return res.Status != "fail" && res.Status != "error", output, nil
}

// truncateStr returns s truncated to maxLen bytes.
func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
