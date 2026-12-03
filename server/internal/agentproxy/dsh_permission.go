package agentproxy

import (
	"context"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
)

// T7 (#861) integration contract — dsh_backend_exec.go must wire this file as:
//
//	opts := dshbackend.Options{
//		// ...
//		ResolvePermission: s.dshPermissionResolver(),
//	}
//
// and inside getOrStartDSHBackend, remember the permission mode used to spawn
// the process and compare it whenever an existing backend is reused:
//
//	if dshPermissionRestartNeeded(startedMode, currentMode) {
//		_ = old.Close(ctx)
//		old = nil // then spawn a fresh backend
//	}
//
// DSH's sandbox preset is launch-time configuration, so default <-> acceptEdits
// (both workspace-write + ask) does not need a restart; any other mode change
// does.

// dshPermissionResolver returns the callback a DSH backend uses to bridge ACP
// `session/request_permission` to niuniu.
//
// The flow mirrors design §8:
//
//  1. Host-side policy that needs no user input is applied first: plan rejects
//     write-class tools, acceptEdits auto-allows edit-class tools, and `never`
//     fails closed.
//  2. Everything else goes through the shared permission gate. That gate is
//     also where niuniu's "always allow" allowlist is matched; a hit returns
//     "allow" without a card. DSH has no persistent grant, so the host answers
//     the matching ACP request with `allow-once`.
//  3. A deny, gate error, timeout or cancellation is answered with
//     `reject-once`. Approval is never inferred from a missing answer.
//
// The returned Confirmed flag is what the DSH backend converts into the
// allow-once / reject-once option id.
func (s *WorkspaceSession) dshPermissionResolver() func(context.Context, agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
	return func(ctx context.Context, req agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
		mode := s.readPermissionMode(ctx)
		toolName := dshbackend.PermissionRequestToolName(req)

		if option, auto := dshbackend.ResolvePermission(mode, toolName, false); auto {
			return dshPermissionDecision(option), nil
		}

		if s.permissionGate == nil {
			// No gate wired: fail closed instead of wedging the turn on a card
			// that can never be answered.
			slog.Warn("dsh: no permission gate wired; rejecting", "tool", toolName)
			return dshPermissionDecision(dshbackend.OptionRejectOnce), nil
		}

		input := dshPermissionToolInput(req)
		behavior, err := s.permissionGate.Request(
			ctx, s.workspaceID, s.ownerType, s.ownerID, s.sessionId,
			dshPermissionGateToolName(toolName), input,
		)
		if err != nil {
			slog.Warn("dsh: permission gate failed; rejecting",
				"tool", toolName, "err", err)
			return dshPermissionDecision(dshbackend.OptionRejectOnce), nil
		}
		return dshPermissionDecision(dshbackend.MapPermissionBehavior(behavior, nil)), nil
	}
}

// dshPermissionDecision converts an ACP option id into the neutral backend
// decision. A rejection is deliberately not marked Cancelled: the backend must
// answer with `reject-once`, not an ACP "cancelled" outcome.
func dshPermissionDecision(option string) agentbackend.PermissionDecision {
	return agentbackend.PermissionDecision{Confirmed: option == dshbackend.OptionAllowOnce}
}

// dshPermissionToolInput builds the tool-input map consumed by the permission
// allowlist matcher. Structured input from the ACP toolCall.rawInput is carried
// through so `Bash(command)`, `Edit(file_path)` and `WebFetch(url)` entries can
// match prefix/glob/domain rules, not just "any".
func dshPermissionToolInput(req agentbackend.PermissionRequest) map[string]any {
	input := make(map[string]any, len(req.ToolInput)+4)
	for k, v := range req.ToolInput {
		input[k] = v
	}
	input["method"] = req.Method
	input["title"] = req.Title
	input["message"] = req.Message
	input["options"] = req.Options
	return input
}

// dshPermissionGateToolName normalizes an ACP tool kind/title to the tool names
// the permission allowlist stores (mirroring the Claude/Codex vocabulary).
func dshPermissionGateToolName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	switch {
	case n == "bash", n == "shell", n == "execute", n == "exec",
		n == "run", n == "run_command", n == "run_shell_command",
		strings.Contains(n, "bash"), strings.Contains(n, "command"),
		strings.Contains(n, "terminal"):
		return "Bash"
	case strings.Contains(n, "write"), strings.Contains(n, "create file"):
		return "Write"
	case dshbackend.IsEditTool(name):
		return "Edit"
	case n == "read", n == "read_file", n == "read_text_file", n == "glob",
		n == "grep", n == "search", n == "ls", n == "list":
		return "Read"
	case strings.Contains(n, "web"), strings.Contains(n, "fetch"),
		strings.Contains(n, "http"):
		return "WebFetch"
	default:
		return strings.TrimSpace(name)
	}
}

// dshPermissionRestartNeeded reports whether a permission-mode change requires
// restarting the DSH process. DSH's sandbox preset is launch-time
// configuration, so only a change in the resolved sandbox+approval pair forces
// a restart (default ↔ acceptEdits share workspace-write + ask).
func dshPermissionRestartNeeded(startedMode, currentMode string) bool {
	return dshbackend.PermissionProfileChanged(startedMode, currentMode)
}
