package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotAssetSourceFromAutomationTrigger maps a server-observed automation
// trigger/event to the provenance source used by the asset policy gate.
// External event categories (webhook, IM, integration output) are untrusted
// even when the automation action itself was authored by the owner.
func BotAssetSourceFromAutomationTrigger(triggerType, eventKind string) string {
	t := strings.ToLower(strings.TrimSpace(triggerType))
	kind := strings.ToLower(strings.TrimSpace(eventKind))
	category := botAutomationEventCategory(kind)
	switch category {
	case BotAutomationEventCategoryWebhook:
		return BotAssetSourceExternalWeb
	case BotAutomationEventCategoryIM:
		return BotAssetSourceExternalIM
	case "email":
		return BotAssetSourceExternalEmail
	case BotAutomationEventCategoryIntegration:
		return BotAssetSourceToolOutput
	}
	switch t {
	case "webhook":
		return BotAssetSourceExternalWeb
	case "im":
		return BotAssetSourceExternalIM
	}
	if strings.HasPrefix(kind, "tool.") || strings.HasPrefix(kind, "connector.") {
		return BotAssetSourceToolOutput
	}
	return BotAssetSourceAutomationFeedback
}

// BotAssetSourceFromTaskSource maps a server-recorded Bot task source to an
// asset provenance source. Only server-written fields (Source, Metadata from
// automation triggers, BotRunID, issue external provenance) are consulted.
func BotAssetSourceFromTaskSource(source, sourceRef, metadata string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case BotTaskSourceIM:
		return BotAssetSourceExternalIM
	case BotTaskSourceAutomation:
		var meta struct {
			TriggerType    string `json:"trigger_type"`
			EventKind      string `json:"event_kind"`
			EventSourceRef string `json:"event_source_ref"`
		}
		if strings.TrimSpace(metadata) != "" {
			_ = json.Unmarshal([]byte(metadata), &meta)
		}
		return BotAssetSourceFromAutomationTrigger(meta.TriggerType, meta.EventKind)
	case BotTaskSourceBot:
		return BotAssetSourceBotReflection
	case BotTaskSourceUser:
		return BotAssetSourceUserMessage
	case "":
		return BotAssetSourceUserMessage
	default:
		return BotAssetSourceToolOutput
	}
}

func parseAutomationRunRef(ref string) int64 {
	ref = strings.TrimSpace(ref)
	const prefix = "automation_run:"
	if !strings.HasPrefix(ref, prefix) {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(ref, prefix), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func botAssetSourceFromIssueExternal(externalSource string) string {
	s := strings.ToLower(strings.TrimSpace(externalSource))
	if s == "" {
		return ""
	}
	switch {
	case strings.Contains(s, "im"):
		return BotAssetSourceExternalIM
	case strings.Contains(s, "email") || strings.Contains(s, "mail"):
		return BotAssetSourceExternalEmail
	case strings.Contains(s, "github"), strings.Contains(s, "webhook"),
		strings.Contains(s, "ci"), strings.Contains(s, "web"):
		return BotAssetSourceExternalWeb
	default:
		return BotAssetSourceToolOutput
	}
}

// recordBotWorkspaceProvenance persists the server-observed trigger source for
// a workspace. Only server-derived values may reach this function.
func recordBotWorkspaceProvenance(ctx context.Context, db *store.DB, workspaceID int64, sourceType, sourceRef string) error {
	if db == nil || workspaceID <= 0 {
		return nil
	}
	sourceType = strings.TrimSpace(sourceType)
	if sourceType == "" {
		return nil
	}
	if !IsValidBotAssetSource(sourceType) {
		sourceType = BotAssetSourceToolOutput
	}
	if len(sourceRef) > maxBotAssetSourceRefLen {
		sourceRef = sourceRef[:maxBotAssetSourceRefLen]
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO session_provenance (session_id, source_type, source_ref, updated_at)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(session_id) DO UPDATE SET
			source_type = excluded.source_type,
			source_ref = excluded.source_ref,
			updated_at = CURRENT_TIMESTAMP`,
		workspaceID, sourceType, sourceRef)
	return err
}

func getBotWorkspaceProvenance(ctx context.Context, db *store.DB, workspaceID int64) (sourceType, sourceRef string, found bool, err error) {
	if db == nil || workspaceID <= 0 {
		return "", "", false, nil
	}
	err = db.QueryRowContext(ctx,
		`SELECT source_type, source_ref FROM session_provenance WHERE session_id = ?`,
		workspaceID).Scan(&sourceType, &sourceRef)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return sourceType, sourceRef, true, nil
}

// deriveBotWorkspaceSource resolves provenance from server-side state only:
// the recorded delivery source, the Bot task/automation run that owns the
// workspace, the linked issue's external provenance, and finally the safe
// default (a main-conversation workspace with no external trigger is a user
// message). Errors fail closed to an untrusted source.
func deriveBotWorkspaceSource(ctx context.Context, q *store.Queries, db *store.DB, workspaceID int64) (sourceType, sourceRef string) {
	if workspaceID <= 0 {
		return BotAssetSourceToolOutput, ""
	}
	ws, err := q.GetSession(ctx, workspaceID)
	if err != nil {
		return BotAssetSourceToolOutput, ""
	}

	if recorded, ref, found, perr := getBotWorkspaceProvenance(ctx, db, workspaceID); perr != nil {
		return BotAssetSourceToolOutput, ""
	} else if found && strings.TrimSpace(recorded) != "" {
		if !IsValidBotAssetSource(recorded) {
			return BotAssetSourceToolOutput, ref
		}
		return recorded, ref
	}

	if task, terr := q.GetSession(ctx, workspaceID); terr == nil {
		source := BotAssetSourceFromTaskSource(task.Source, task.SourceRef, task.Metadata)
		ref := task.SourceRef
		// Automation tasks occasionally predate metadata propagation; resolve
		// the referenced run for its server-recorded trigger/event.
		if strings.EqualFold(task.Source, BotTaskSourceAutomation) && !IsUntrustedBotAssetSource(source) {
			if runID := parseAutomationRunRef(task.SourceRef); runID > 0 {
				if run, rerr := q.GetBotAutomationRun(ctx, runID); rerr == nil {
					var details struct {
						EventKind      string `json:"event_kind"`
						EventSourceRef string `json:"event_source_ref"`
					}
					_ = json.Unmarshal([]byte(run.Details), &details)
					source = BotAssetSourceFromAutomationTrigger(run.TriggerType, details.EventKind)
					if details.EventSourceRef != "" {
						ref = details.EventSourceRef
					}
				}
			}
			if latestSessionRunID(ctx, q, task.ID).Valid {
				if run, rerr := q.GetSessionRun(ctx, latestSessionRunID(ctx, q, task.ID).Int64); rerr == nil {
					if run.TriggerType == BotTriggerIM || run.TriggerType == BotTriggerWebhook {
						source = BotAssetSourceFromAutomationTrigger(run.TriggerType, "")
					}
				}
			}
		} else if latestSessionRunID(ctx, q, task.ID).Valid {
			if run, rerr := q.GetSessionRun(ctx, latestSessionRunID(ctx, q, task.ID).Int64); rerr == nil {
				if run.TriggerType == BotTriggerIM || run.TriggerType == BotTriggerWebhook {
					source = BotAssetSourceFromAutomationTrigger(run.TriggerType, "")
				}
			}
		}
		return source, ref
	} else if !errors.Is(terr, sql.ErrNoRows) {
		return BotAssetSourceToolOutput, ""
	}

	if ws.ProjectID.Valid {
		if issue, ierr := q.GetIssue(ctx, ws.ProjectID.Int64); ierr == nil && issue.ExternalSource.Valid {
			if source := botAssetSourceFromIssueExternal(issue.ExternalSource.String); source != "" {
				return source, issue.ExternalID.String
			}
		}
	}

	return BotAssetSourceUserMessage, fmt.Sprintf("workspace:%d", workspaceID)
}

// RecordWorkspaceProvenance records a server-observed trigger source for a
// workspace. Callers must derive the source from server-side context.
func (s *BotAssetService) RecordWorkspaceProvenance(ctx context.Context, workspaceID int64, sourceType, sourceRef string) error {
	return recordBotWorkspaceProvenance(ctx, s.db, workspaceID, sourceType, sourceRef)
}

// DeriveWorkspaceSource returns the server-derived provenance source for a
// workspace. It never reads caller-supplied source fields.
func (s *BotAssetService) DeriveWorkspaceSource(ctx context.Context, workspaceID int64) (sourceType, sourceRef string) {
	return deriveBotWorkspaceSource(ctx, s.q, s.db, workspaceID)
}

// resolveSelfModifySource combines server-derived workspace provenance with a
// caller-reported source. Trust is decided by the server: a self-reported
// trusted source can never downgrade an untrusted workspace, while reporting an
// untrusted source is still honoured as a restrictive escalation.
func resolveSelfModifySource(derived, reported string) (string, error) {
	derived = strings.TrimSpace(derived)
	if derived == "" || !IsValidBotAssetSource(derived) {
		derived = BotAssetSourceToolOutput
	}
	reported = strings.TrimSpace(reported)
	if reported == "" {
		return derived, nil
	}
	if !IsValidBotAssetSource(reported) {
		return "", ErrBotAssetInvalidSource
	}
	if IsUntrustedBotAssetSource(reported) {
		return reported, nil
	}
	return derived, nil
}
