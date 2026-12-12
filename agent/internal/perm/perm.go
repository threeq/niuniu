// Package perm classifies tools by risk and decides whether the agent may
// run them. Read-only tools are always allowed; mutating tools (Write, Edit,
// Bash) depend on policy: auto-approved with -y, denied in bare headless
// mode, or escalated to the client via ACP request_permission.
package perm

import (
	"encoding/json"
	"strings"
)

// Decision is the outcome of a permission check.
type Decision int

const (
	// Allow runs the tool.
	Allow Decision = iota
	// Deny refuses it (reported to the model as an error tool_result).
	Deny
	// Ask escalates to the host (ACP request_permission); in headless mode
	// ask degrades to Deny.
	Ask
)

// Checker decides whether a tool may run. observationOnly reports that this
// particular invocation was classified as read-only (IsObservationOnly); a
// checker may use it to skip mutation approval. A Deny the checker returns is
// final — the caller never overrides it.
type Checker interface {
	Check(toolName string, observationOnly bool) Decision
}

// writeTools are the mutating tools — everything else is read-only/safe.
var writeTools = map[string]bool{
	"Write":    true,
	"Edit":     true,
	"Bash":     true,
	"Computer": true, // desktop input can destroy data; same gate as Bash
}

// IsWrite reports whether the named tool can mutate the system.
func IsWrite(toolName string) bool { return writeTools[toolName] }

// observationOnlyActions maps a mutating tool to the one action verified to
// only observe. Kept here next to writeTools so the risk classification has a
// single owner: a tool cannot widen its own read-only surface by self-reporting.
var observationOnlyActions = map[string]string{
	"Computer": "windows",
}

// IsObservationOnly reports whether this invocation is the verified
// observation action of a mutating tool. Anything else — unknown tool,
// unparsable input, absent or different action — is not observation-only.
func IsObservationOnly(toolName string, input json.RawMessage) bool {
	want, ok := observationOnlyActions[toolName]
	if !ok {
		return false
	}
	var in struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(in.Action), want)
}

// Policy is a static rule set. Headless mode uses it; ACP uses an
// interactive checker instead.
type Policy struct {
	// ApproveAll mirrors the -y flag: mutations run without asking.
	ApproveAll bool
}

// NewPolicy returns the headless policy for the given approve-all flag.
func NewPolicy(approveAll bool) *Policy { return &Policy{ApproveAll: approveAll} }

// Check implements Checker. Without ApproveAll, headless mode has nobody to
// ask, so Ask degrades to Deny with a clear message to the model.
func (p *Policy) Check(toolName string, observationOnly bool) Decision {
	if !IsWrite(toolName) {
		return Allow
	}
	if observationOnly || p.ApproveAll {
		return Allow
	}
	return Deny
}

// DenyMessage is the tool_result text when a headless mutation is refused.
const DenyMessage = "ERROR: permission denied — tool modifies the system and mutations require " +
	"approval (run with -y to auto-approve, or use the interactive/ACP mode)"

// AllowAll is the checker that approves everything (library default).
type allowAll struct{}

func (allowAll) Check(string, bool) Decision { return Allow }

// AllowAllChecker approves every tool.
func AllowAllChecker() Checker { return allowAll{} }
