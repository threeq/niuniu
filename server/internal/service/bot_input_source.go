package service

import (
	"strings"
	"sync"
	"time"
)

// Workspace input origins tracked server-side so the Bot policy gate can
// classify whether a management action originated from the owner's own chat
// input or from external content (IM, email, webhook, shared page, peer agent,
// automation delivery). Callers must never rely on a model-supplied source_type
// to decide trust.
const (
	WorkspaceInputSourceUser          = BotAssetSourceUserMessage
	WorkspaceInputSourceExternalIM    = BotAssetSourceExternalIM
	WorkspaceInputSourceExternalEmail = BotAssetSourceExternalEmail
	WorkspaceInputSourceWebhook       = "external_webhook"
	WorkspaceInputSourceGitHub        = "external_github"
	WorkspaceInputSourceShare         = "external_share"
	WorkspaceInputSourceAgentMessage  = "external_agent_message"
	WorkspaceInputSourceAutomation    = "external_automation"
)

const workspaceInputSourceTTL = 24 * time.Hour

type workspaceInputSourceEntry struct {
	sourceType string
	at         time.Time
}

var workspaceInputSources sync.Map // int64 -> workspaceInputSourceEntry

// MarkWorkspaceInputSource records the server-classified origin of the latest
// input delivered to a workspace.
func MarkWorkspaceInputSource(workspaceID int64, sourceType string) {
	if workspaceID <= 0 {
		return
	}
	sourceType = strings.TrimSpace(sourceType)
	if sourceType == "" {
		return
	}
	workspaceInputSources.Store(workspaceID, workspaceInputSourceEntry{sourceType: sourceType, at: time.Now()})
}

// WorkspaceInputSource returns the most recently recorded input origin for a
// workspace when it is still fresh. The bool is false when unknown/stale.
func WorkspaceInputSource(workspaceID int64) (string, bool) {
	if workspaceID <= 0 {
		return "", false
	}
	v, ok := workspaceInputSources.Load(workspaceID)
	if !ok {
		return "", false
	}
	entry := v.(workspaceInputSourceEntry)
	if time.Since(entry.at) > workspaceInputSourceTTL {
		return "", false
	}
	return entry.sourceType, true
}

// ClearWorkspaceInputSource drops the tracked origin (used when a main
// conversation context is reset).
func ClearWorkspaceInputSource(workspaceID int64) {
	if workspaceID <= 0 {
		return
	}
	workspaceInputSources.Delete(workspaceID)
}
