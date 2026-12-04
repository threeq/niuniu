// Package dsh implements niuniu's agentbackend contract on top of DeepSeek
// Harness (DSH) ACP mode (`dsh --profile acp`).
//
// This file owns the permission policy: mapping niuniu's five permission modes
// onto DSH's two independent knobs (sandbox preset + approval policy) and
// translating a host decision into the only two options DSH ACP offers
// (`allow-once` / `reject-once`).
//
// Two invariants matter and are load-bearing:
//
//   - `never` is fail-closed. It means "do not ask", and a request that still
//     arrives under it is rejected rather than treated as a blanket allow.
//   - A timeout (or any non-allow result) becomes `reject-once`. Approval is
//     never inferred from the absence of an answer.
package dsh

import (
	"strings"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
)

// SandboxMode is a DSH launch-time sandbox preset. It is a plain string alias
// so configuration and tests can compare it against string literals directly.
type SandboxMode = string

// ApprovalPolicy is DSH's approval knob: "ask" surfaces a permission request,
// "never" means the runtime never asks (and therefore never waits for a host
// decision).
type ApprovalPolicy = string

const (
	// SandboxReadOnly lets the agent read but not mutate the workspace.
	SandboxReadOnly SandboxMode = "read-only"
	// SandboxWorkspaceWrite lets the agent mutate only the session workspace.
	SandboxWorkspaceWrite SandboxMode = "workspace-write"
	// SandboxDangerFullAccess disables DSH's filesystem sandbox. Only used for
	// niuniu-isolated workspaces (bypassPermissions / autohost).
	SandboxDangerFullAccess SandboxMode = "danger-full-access"
)

const (
	// ApprovalAsk makes DSH ask the host before each tool call.
	ApprovalAsk ApprovalPolicy = "ask"
	// ApprovalNever makes DSH run without asking. It is NOT an auto-allow for
	// host-side requests; see MapPermissionDecision.
	ApprovalNever ApprovalPolicy = "never"
)

// The only two option ids DSH ACP exposes. niuniu's "always allow" is a
// host-side allowlist, answered as `allow-once` because DSH has no persistent
// grant.
const (
	OptionAllowOnce  = "allow-once"
	OptionRejectOnce = "reject-once"
)

// Host-side permission outcomes. These are plain strings so call sites may pass
// either these constants or a value read from the permission gate/service.
const (
	DecisionAllow   = "allow"
	DecisionDeny    = "deny"
	DecisionReject  = "reject"
	DecisionTimeout = "timeout"
	DecisionCancel  = "cancel"
	// DecisionNever is the explicit "never approve" outcome. It is deliberately
	// not overridable by an allowlist match.
	DecisionNever = "never"
)

// Profile is the resolved DSH permission combination for one niuniu mode.
type Profile struct {
	Sandbox  SandboxMode
	Approval ApprovalPolicy
}

// PermissionProfile maps a niuniu permission mode onto DSH's sandbox +
// approval combination (design §8).
//
//	plan               read-only           + ask
//	default            workspace-write     + ask
//	acceptEdits        workspace-write     + ask  (host auto-allows edits)
//	bypassPermissions  danger-full-access  + never
//	autohost           danger-full-access  + never
//
// Unknown / empty modes fall back to the safest interactive combination
// (workspace-write + ask) rather than silently granting full access.
func PermissionProfile(mode string) Profile {
	switch strings.TrimSpace(mode) {
	case "plan":
		return Profile{Sandbox: SandboxReadOnly, Approval: ApprovalAsk}
	case "acceptEdits":
		return Profile{Sandbox: SandboxWorkspaceWrite, Approval: ApprovalAsk}
	case "bypassPermissions", "autohost":
		return Profile{Sandbox: SandboxDangerFullAccess, Approval: ApprovalNever}
	default:
		return Profile{Sandbox: SandboxWorkspaceWrite, Approval: ApprovalAsk}
	}
}

// PermissionProfileKey returns a stable key for the resolved combination. Used
// to detect a permission-mode change (which requires restarting the DSH
// process because the sandbox preset is launch-time configuration). Modes that
// resolve to the same sandbox+approval pair do not need a restart.
func PermissionProfileKey(mode string) string {
	p := PermissionProfile(mode)
	return p.Sandbox + "+" + p.Approval
}

// PermissionProfileChanged reports whether moving from oldMode to newMode
// requires a DSH restart.
func PermissionProfileChanged(oldMode, newMode string) bool {
	return PermissionProfileKey(oldMode) != PermissionProfileKey(newMode)
}

// MapPermissionDecision converts a host decision into the DSH ACP option id.
//
// allowlistMatch means niuniu's "always allow" table matched the request; DSH
// cannot persist that grant, so it is answered as allow-once. The explicit
// never decision wins over the allowlist: never must not turn into an allow.
// Timeouts, cancellations, denies and unknown values all fail closed.
func MapPermissionDecision(d string, allowlistMatch bool) string {
	if d == DecisionNever {
		return OptionRejectOnce
	}
	if allowlistMatch {
		return OptionAllowOnce
	}
	if d == DecisionAllow {
		return OptionAllowOnce
	}
	return OptionRejectOnce
}

// MapPermissionBehavior converts a permission-gate result (the PermissionGate
// interface returns "allow", "deny", "timeout", ...) into a DSH option id.
// Errors and every non-allow value become reject-once.
func MapPermissionBehavior(behavior string, err error) string {
	if err != nil {
		return OptionRejectOnce
	}
	switch strings.ToLower(strings.TrimSpace(behavior)) {
	case "allow", "allowed", "approved":
		return OptionAllowOnce
	default:
		return OptionRejectOnce
	}
}

// ResolvePermission applies the host-side policy for a permission request
// without consulting the user. auto is false when the request must still be
// shown as an approval card.
//
// The caller supplies the tool name/kind (DSH's toolCall.Kind or Title).
func ResolvePermission(mode, toolName string, allowlistMatch bool) (optionID string, auto bool) {
	profile := PermissionProfile(mode)

	// Fail closed: under `never` the agent is not supposed to ask. If a request
	// nevertheless arrives, it is rejected instead of being read as an allow.
	if profile.Approval == ApprovalNever {
		return OptionRejectOnce, true
	}

	switch strings.TrimSpace(mode) {
	case "plan":
		// The read-only sandbox already blocks writes; the host additionally
		// rejects any write-class tool so a sandbox escape surfaces as a denial
		// rather than a prompt. This check precedes the allowlist: a grant made
		// in another mode must not punch through plan's read-only boundary.
		if IsWriteTool(toolName) {
			return OptionRejectOnce, true
		}
		if allowlistMatch {
			return OptionAllowOnce, true
		}
		if IsReadOnlyTool(toolName) {
			return OptionAllowOnce, true
		}
		return "", false
	case "acceptEdits":
		// acceptEdits auto-allows edit-class tools only; everything else still
		// goes to the user.
		if allowlistMatch {
			return OptionAllowOnce, true
		}
		if IsEditTool(toolName) {
			return OptionAllowOnce, true
		}
		return "", false
	default:
		if allowlistMatch {
			return OptionAllowOnce, true
		}
		// default (and unknown) mode prompts for every tool.
		return "", false
	}
}

// IsEditTool reports whether toolName is an edit-class tool that acceptEdits
// may auto-approve. Matching is intentionally conservative: an unknown tool
// falls through to the approval card instead of being auto-allowed.
func IsEditTool(toolName string) bool {
	n := normalizeTool(toolName)
	switch n {
	case "edit", "multiedit", "multi_edit", "write", "write_file", "notebookedit",
		"notebook_edit", "applypatch", "apply_patch", "patch", "str_replace_editor":
		return true
	}
	// ACP tool kinds/titles are free-form. Match the documented edit/delete/move
	// verbs only when they appear as a word or a "… file" phrase.
	if strings.Contains(n, "edit") || strings.Contains(n, "write file") ||
		strings.Contains(n, "apply patch") || strings.Contains(n, "create file") {
		return true
	}
	return false
}

// IsWriteTool reports whether toolName can mutate the filesystem or run an
// arbitrary command. Plan mode rejects these outright.
func IsWriteTool(toolName string) bool {
	if IsEditTool(toolName) {
		return true
	}
	n := normalizeTool(toolName)
	switch n {
	case "bash", "shell", "sh", "zsh", "powershell", "cmd", "terminal",
		"execute", "exec", "run", "run_command", "run_shell_command",
		"delete", "remove", "rm", "move", "mv", "create", "mkdir", "touch",
		"write", "patch":
		return true
	}
	if strings.Contains(n, "command") || strings.Contains(n, "delete") ||
		strings.Contains(n, "remove") || strings.Contains(n, "move") {
		return true
	}
	return false
}

// IsReadOnlyTool reports whether toolName is a benign read/search operation
// that plan mode can answer without a card.
func IsReadOnlyTool(toolName string) bool {
	n := normalizeTool(toolName)
	switch n {
	case "read", "read_file", "read_text_file", "glob", "list", "ls", "grep",
		"search", "find", "notebookread", "notebook_read", "todoread",
		"todo_read", "websearch":
		return true
	}
	return false
}

func normalizeTool(toolName string) string {
	n := strings.ToLower(strings.TrimSpace(toolName))
	n = strings.Trim(n, "\"'`")
	return n
}

// PermissionRequestToolName returns the tool name/kind carried by a host
// permission request. The DSH backend puts toolCall.Kind (falling back to the
// human title) into Title; both are treated alike for policy decisions.
func PermissionRequestToolName(req agentbackend.PermissionRequest) string {
	if strings.TrimSpace(req.Title) != "" {
		return req.Title
	}
	return req.Method
}
