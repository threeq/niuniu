package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotAuditEventKillSwitchEnable  = "kill_switch_enabled"
	BotAuditEventKillSwitchDisable = "kill_switch_disabled"
	BotAuditEventKillSwitchBlocked = "kill_switch_blocked"
	BotAuditEventBotPause          = "bot_pause"
	BotAuditEventBotResume         = "bot_resume"
	BotAuditEventAutomationStopAll = "automation_stop_all"
	BotAuditEventEmergencyRollback = "emergency_rollback"
	BotAuditEventBotConfigUpdate   = "bot_config_update"
	BotAuditEventTaskCreate        = "task_create"
	BotAuditEventTaskUpdate        = "task_update"
	BotAuditEventTaskStop          = "task_stop"
	BotAuditEventTaskDelete        = "task_delete"
	BotAuditEventAutomationCreate  = "automation_create"
	BotAuditEventAutomationUpdate  = "automation_update"
	BotAuditEventAutomationPromote = "automation_promote_draft"
	BotAuditEventAutomationDelete  = "automation_delete"
	BotAuditEventAutomationEnable  = "automation_enable"
	BotAuditEventAutomationDisable = "automation_disable"
	BotAuditEventApprovalBypass    = "approval_bypass_attempt"
	BotSafetySourceOwnerControl    = "owner_safety_control"
	maxBotSafetyReasonLen          = 500
	botSafetyUpdatedBy             = "owner"
)

var (
	ErrBotKillSwitchEnabled        = errors.New("bot kill switch is enabled")
	ErrBotEmergencyNothingToRevert = errors.New("no self-modifications available to roll back")
)

// BotSafetyControl is the owner-level kill switch state. A single switch
// governs every Bot and automation belonging to the owner.
type BotSafetyControl struct {
	OwnerType         string    `json:"owner_type"`
	OwnerID           int64     `json:"owner_id"`
	KillSwitchEnabled bool      `json:"kill_switch_enabled"`
	Reason            string    `json:"reason"`
	UpdatedBy         string    `json:"updated_by"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// loadBotSafetyControl reads the owner control row. A missing row means the
// kill switch is off.
func loadBotSafetyControl(ctx context.Context, db *store.DB, owner OwnerRef) (BotSafetyControl, error) {
	control := BotSafetyControl{OwnerType: owner.Type, OwnerID: owner.ID}
	if db == nil {
		return control, nil
	}
	var enabled int64
	err := db.QueryRowContext(ctx,
		`SELECT kill_switch_enabled, reason, updated_by, updated_at
		 FROM bot_safety_controls WHERE owner_type = ? AND owner_id = ?`,
		owner.Type, owner.ID).Scan(&enabled, &control.Reason, &control.UpdatedBy, &control.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return control, nil
	}
	if err != nil {
		return control, err
	}
	control.KillSwitchEnabled = enabled != 0
	return control, nil
}

// isBotKillSwitchEnabled is the shared enforcement hook used by every Bot
// action path (policy, automation, task/run creation, self-modification).
func isBotKillSwitchEnabled(ctx context.Context, db *store.DB, owner OwnerRef) (bool, error) {
	if db == nil {
		return false, nil
	}
	var enabled int64
	err := db.QueryRowContext(ctx,
		`SELECT kill_switch_enabled FROM bot_safety_controls WHERE owner_type = ? AND owner_id = ?`,
		owner.Type, owner.ID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return enabled != 0, nil
}

func upsertBotSafetyControl(ctx context.Context, db *store.DB, owner OwnerRef, enabled bool, reason string) error {
	var enabledInt int64
	if enabled {
		enabledInt = 1
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO bot_safety_controls (owner_type, owner_id, kill_switch_enabled, reason, updated_by, updated_at)
		 VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(owner_type, owner_id) DO UPDATE SET
		   kill_switch_enabled = excluded.kill_switch_enabled,
		   reason = excluded.reason,
		   updated_by = excluded.updated_by,
		   updated_at = CURRENT_TIMESTAMP`,
		owner.Type, owner.ID, enabledInt, reason, botSafetyUpdatedBy)
	return err
}

func appendBotSafetyAudit(ctx context.Context, q *store.Queries, bot store.Bot, eventType, actor string, outcome, reason string, details map[string]any) (store.BotAuditEvent, error) {
	return appendBotAuditEvent(ctx, q, bot, eventType, actor, BotSafetySourceOwnerControl, "",
		nil, "safety", "", 0, outcome, reason, details)
}

// BotSafetyService owns the emergency controls: owner-wide Kill switch, pause
// and resume a Bot, stop all automations and emergency rollback of
// self-modified assets. Every operation is recorded on the append-only audit
// trail.
type BotSafetyService struct {
	q           *store.Queries
	db          *store.DB
	bots        *BotService
	assets      *BotAssetService
	automations *BotAutomationService
	now         func() time.Time
}

func NewBotSafetyService(q *store.Queries, rawDB *sql.DB, bots *BotService, assets *BotAssetService, automations *BotAutomationService) *BotSafetyService {
	return &BotSafetyService{
		q:           q,
		db:          store.Wrap(rawDB),
		bots:        bots,
		assets:      assets,
		automations: automations,
		now:         time.Now,
	}
}

func (s *BotSafetyService) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

// BotSafetyState is the per-Bot view of the owner kill switch and local
// safety controls, returned by GET /api/bots/:id/safety.
type BotSafetyState struct {
	BotID               int64               `json:"bot_id"`
	BotStatus           string              `json:"bot_status"`
	KillSwitchEnabled   bool                `json:"kill_switch_enabled"`
	KillSwitchReason    string              `json:"kill_switch_reason"`
	KillSwitchUpdatedAt *time.Time          `json:"kill_switch_updated_at,omitempty"`
	KillSwitchUpdatedBy string              `json:"kill_switch_updated_by"`
	TotalAutomations    int                 `json:"total_automations"`
	EnabledAutomations  int                 `json:"enabled_automations"`
	ActiveTasks         int                 `json:"active_tasks"`
	RecentSafetyEvents  []BotAuditEventView `json:"recent_safety_events"`
}

func (s *BotSafetyService) GetState(ctx context.Context, owner OwnerRef, botID int64) (BotSafetyState, error) {
	if err := normalizeOwner(owner); err != nil {
		return BotSafetyState{}, err
	}
	bot, err := s.bots.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotSafetyState{}, err
	}
	control, err := loadBotSafetyControl(ctx, s.db, owner)
	if err != nil {
		return BotSafetyState{}, err
	}
	state := BotSafetyState{
		BotID:               bot.ID,
		BotStatus:           bot.Status,
		KillSwitchEnabled:   control.KillSwitchEnabled,
		KillSwitchReason:    control.Reason,
		KillSwitchUpdatedBy: control.UpdatedBy,
		RecentSafetyEvents:  []BotAuditEventView{},
	}
	if !control.UpdatedAt.IsZero() {
		t := control.UpdatedAt
		state.KillSwitchUpdatedAt = &t
	}
	autos, err := s.q.ListBotAutomationsByBotForOwner(ctx, store.ListBotAutomationsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotSafetyState{}, err
	}
	state.TotalAutomations = len(autos)
	for _, a := range autos {
		if a.Enabled != 0 {
			state.EnabledAutomations++
		}
	}
	tasks, err := s.q.ListSessionsByBotForOwner(ctx, store.ListSessionsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return BotSafetyState{}, err
	}
	for _, t := range tasks {
		switch t.Status {
		case BotTaskStatusQueued, BotTaskStatusRunning, BotTaskStatusWaitingHuman:
			state.ActiveTasks++
		}
	}
	events, err := s.q.ListBotAuditEvents(ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID, Limit: 200,
	})
	if err != nil {
		return BotSafetyState{}, err
	}
	for _, ev := range events {
		if !isBotSafetyEventType(ev.EventType) {
			continue
		}
		state.RecentSafetyEvents = append(state.RecentSafetyEvents, botAuditEventView(ev, BotAuditCategorySafety))
		if len(state.RecentSafetyEvents) >= 20 {
			break
		}
	}
	return state, nil
}

func isBotSafetyEventType(eventType string) bool {
	switch eventType {
	case BotAuditEventKillSwitchEnable, BotAuditEventKillSwitchDisable,
		BotAuditEventKillSwitchBlocked, BotAuditEventBotPause, BotAuditEventBotResume,
		BotAuditEventAutomationStopAll, BotAuditEventEmergencyRollback:
		return true
	}
	return false
}

// SetKillSwitch flips the owner-level kill switch. Every Bot owned by the
// owner gets an audit event so the lock is visible in each Bot's trail.
func (s *BotSafetyService) SetKillSwitch(ctx context.Context, owner OwnerRef, enabled bool, reason string) (BotSafetyControl, []store.BotAuditEvent, error) {
	if err := normalizeOwner(owner); err != nil {
		return BotSafetyControl{}, nil, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > maxBotSafetyReasonLen {
		reason = reason[:maxBotSafetyReasonLen]
	}
	if s.db == nil {
		return BotSafetyControl{}, nil, ErrBotMainWorkspaceUnavailable
	}
	if err := upsertBotSafetyControl(ctx, s.db, owner, enabled, reason); err != nil {
		return BotSafetyControl{}, nil, err
	}
	control, err := loadBotSafetyControl(ctx, s.db, owner)
	if err != nil {
		return BotSafetyControl{}, nil, err
	}
	bots, err := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{OwnerType: owner.Type, OwnerID: owner.ID})
	if err != nil {
		return BotSafetyControl{}, nil, err
	}
	eventType := BotAuditEventKillSwitchDisable
	if enabled {
		eventType = BotAuditEventKillSwitchEnable
	}
	events := make([]store.BotAuditEvent, 0, len(bots))
	for _, bot := range bots {
		ev, aerr := appendBotSafetyAudit(ctx, s.q, bot, eventType, BotAssetActorOwner,
			BotAuditOutcomeAllowed, reason, map[string]any{
				"kill_switch_enabled": enabled,
				"reason":              reason,
			})
		if aerr != nil {
			return control, events, aerr
		}
		events = append(events, ev)
	}
	return control, events, nil
}

// PauseBot stops a Bot from being invoked by policy, automation or
// self-modification while preserving its data and conversation state.
func (s *BotSafetyService) PauseBot(ctx context.Context, owner OwnerRef, botID int64, reason string) (store.Bot, store.BotAuditEvent, error) {
	return s.setBotPaused(ctx, owner, botID, true, reason)
}

// ResumeBot returns a paused Bot to active status.
func (s *BotSafetyService) ResumeBot(ctx context.Context, owner OwnerRef, botID int64, reason string) (store.Bot, store.BotAuditEvent, error) {
	return s.setBotPaused(ctx, owner, botID, false, reason)
}

func (s *BotSafetyService) setBotPaused(ctx context.Context, owner OwnerRef, botID int64, paused bool, reason string) (store.Bot, store.BotAuditEvent, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.Bot{}, store.BotAuditEvent{}, err
	}
	bot, err := s.bots.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.Bot{}, store.BotAuditEvent{}, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > maxBotSafetyReasonLen {
		reason = reason[:maxBotSafetyReasonLen]
	}
	targetStatus := BotStatusActive
	eventType := BotAuditEventBotResume
	if paused {
		targetStatus = BotStatusPaused
		eventType = BotAuditEventBotPause
	}
	updated := bot
	if bot.Status != targetStatus {
		updated, err = s.q.UpdateBotStatus(ctx, store.UpdateBotStatusParams{Status: targetStatus, ID: bot.ID})
		if err != nil {
			return store.Bot{}, store.BotAuditEvent{}, err
		}
	}
	ev, err := appendBotSafetyAudit(ctx, s.q, updated, eventType, BotAssetActorOwner,
		BotAuditOutcomeAllowed, reason, map[string]any{
			"previous_status": bot.Status,
			"status":          updated.Status,
			"reason":          reason,
		})
	if err != nil {
		return store.Bot{}, store.BotAuditEvent{}, err
	}
	return updated, ev, nil
}

// StopAllAutomations disables every automation belonging to the Bot and
// unregisters it from the scheduler.
func (s *BotSafetyService) StopAllAutomations(ctx context.Context, owner OwnerRef, botID int64, reason string) ([]store.BotAutomation, store.BotAuditEvent, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, store.BotAuditEvent{}, err
	}
	if s.automations == nil {
		return nil, store.BotAuditEvent{}, ErrBotAutomationNotFound
	}
	return s.automations.StopAllForBot(ctx, owner, botID, reason)
}

// BotEmergencyRollbackInput selects an explicit target or, when AssetID is
// nil, rolls back every Bot-authored self-modification of the Bot.
type BotEmergencyRollbackInput struct {
	AssetID *int64
	Version *int64
	Reason  string
}

type BotEmergencyRollbackItem struct {
	AssetID     int64  `json:"asset_id"`
	AssetKind   string `json:"asset_kind"`
	AssetKey    string `json:"asset_key"`
	FromVersion int64  `json:"from_version"`
	ToVersion   int64  `json:"to_version"`
	NewVersion  int64  `json:"new_version"`
	Summary     string `json:"summary"`
}

type BotEmergencyRollbackSkip struct {
	AssetID   int64  `json:"asset_id"`
	AssetKind string `json:"asset_kind"`
	AssetKey  string `json:"asset_key"`
	Reason    string `json:"reason"`
}

type BotEmergencyRollbackResult struct {
	BotID              int64                      `json:"bot_id"`
	RolledBack         []BotEmergencyRollbackItem `json:"rolled_back"`
	Skipped            []BotEmergencyRollbackSkip `json:"skipped"`
	AutomationsStopped int                        `json:"automations_stopped"`
	BotPaused          bool                       `json:"bot_paused"`
	AuditEventIDs      []int64                    `json:"audit_event_ids"`
	Reason             string                     `json:"reason"`
}

func (s *BotSafetyService) EmergencyRollback(ctx context.Context, owner OwnerRef, botID int64, in BotEmergencyRollbackInput) (BotEmergencyRollbackResult, error) {
	if err := normalizeOwner(owner); err != nil {
		return BotEmergencyRollbackResult{}, err
	}
	if s.assets == nil {
		return BotEmergencyRollbackResult{}, ErrBotAssetInvalidContext
	}
	bot, err := s.bots.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotEmergencyRollbackResult{}, err
	}
	reason := strings.TrimSpace(in.Reason)
	if len(reason) > maxBotSafetyReasonLen {
		reason = reason[:maxBotSafetyReasonLen]
	}
	result := BotEmergencyRollbackResult{
		BotID:         bot.ID,
		RolledBack:    []BotEmergencyRollbackItem{},
		Skipped:       []BotEmergencyRollbackSkip{},
		AuditEventIDs: []int64{},
		Reason:        reason,
	}

	if in.AssetID != nil {
		asset, err := s.assets.getAssetForOwner(ctx, owner, bot.ID, *in.AssetID)
		if err != nil {
			return BotEmergencyRollbackResult{}, err
		}
		target := asset.CurrentVersion - 1
		if in.Version != nil {
			target = *in.Version
		}
		if target < 1 {
			return BotEmergencyRollbackResult{}, ErrBotEmergencyNothingToRevert
		}
		item, res, rerr := s.rollbackAsset(ctx, owner, bot, asset, target, reason)
		if rerr != nil {
			return BotEmergencyRollbackResult{}, rerr
		}
		result.RolledBack = append(result.RolledBack, item)
		result.AuditEventIDs = append(result.AuditEventIDs, res.AuditEvent.ID)
	} else {
		assets, err := s.assets.ListAssets(ctx, owner, bot.ID)
		if err != nil {
			return BotEmergencyRollbackResult{}, err
		}
		for _, asset := range assets {
			if asset.Status != "active" {
				continue
			}
			versions, verr := s.q.ListBotAssetVersions(ctx, asset.ID)
			if verr != nil {
				return BotEmergencyRollbackResult{}, verr
			}
			var latest *store.BotAssetVersion
			for i := range versions {
				if versions[i].Status == BotAssetVersionStatusApplied && versions[i].Version == asset.CurrentVersion {
					latest = &versions[i]
					break
				}
			}
			if latest == nil || latest.Author != BotAssetActorBot {
				result.Skipped = append(result.Skipped, BotEmergencyRollbackSkip{
					AssetID: asset.ID, AssetKind: asset.Kind, AssetKey: asset.Key,
					Reason: "latest version was not authored by the bot",
				})
				continue
			}
			target := int64(0)
			for _, v := range versions {
				if v.Status == BotAssetVersionStatusApplied && v.Version < asset.CurrentVersion && v.Author != BotAssetActorBot {
					if v.Version > target {
						target = v.Version
					}
				}
			}
			if target == 0 && asset.CurrentVersion > 1 {
				target = asset.CurrentVersion - 1
			}
			if target < 1 {
				result.Skipped = append(result.Skipped, BotEmergencyRollbackSkip{
					AssetID: asset.ID, AssetKind: asset.Kind, AssetKey: asset.Key,
					Reason: "no earlier version available",
				})
				continue
			}
			item, res, rerr := s.rollbackAsset(ctx, owner, bot, asset, target, reason)
			if rerr != nil {
				return BotEmergencyRollbackResult{}, rerr
			}
			result.RolledBack = append(result.RolledBack, item)
			result.AuditEventIDs = append(result.AuditEventIDs, res.AuditEvent.ID)
		}
	}

	if s.automations != nil {
		stopped, ev, serr := s.automations.StopAllForBot(ctx, owner, bot.ID, "emergency rollback")
		if serr != nil {
			return BotEmergencyRollbackResult{}, serr
		}
		result.AutomationsStopped = len(stopped)
		result.AuditEventIDs = append(result.AuditEventIDs, ev.ID)
	}
	pausedBot, pauseEv, perr := s.setBotPaused(ctx, owner, bot.ID, true, "emergency rollback")
	if perr != nil {
		return BotEmergencyRollbackResult{}, perr
	}
	result.BotPaused = pausedBot.Status == BotStatusPaused
	result.AuditEventIDs = append(result.AuditEventIDs, pauseEv.ID)

	details := map[string]any{
		"rolled_back_count":    len(result.RolledBack),
		"skipped_count":        len(result.Skipped),
		"automations_stopped":  result.AutomationsStopped,
		"bot_paused":           result.BotPaused,
		"requested_asset_id":   in.AssetID,
		"requested_target_ver": in.Version,
	}
	ev, err := appendBotSafetyAudit(ctx, s.q, bot, BotAuditEventEmergencyRollback, BotAssetActorOwner,
		BotAuditOutcomeAllowed, reason, details)
	if err != nil {
		return BotEmergencyRollbackResult{}, err
	}
	result.AuditEventIDs = append(result.AuditEventIDs, ev.ID)
	return result, nil
}

func (s *BotSafetyService) rollbackAsset(ctx context.Context, owner OwnerRef, bot store.Bot, asset store.BotAsset, targetVersion int64, reason string) (BotEmergencyRollbackItem, BotAssetModifyResult, error) {
	summary := fmt.Sprintf("emergency rollback: %s", reason)
	res, err := s.assets.RollbackAsset(ctx, owner, bot.ID, asset.ID, targetVersion, summary)
	if err != nil {
		return BotEmergencyRollbackItem{}, BotAssetModifyResult{}, err
	}
	return BotEmergencyRollbackItem{
		AssetID:     asset.ID,
		AssetKind:   asset.Kind,
		AssetKey:    asset.Key,
		FromVersion: asset.CurrentVersion,
		ToVersion:   targetVersion,
		NewVersion:  res.Version.Version,
		Summary:     summary,
	}, res, nil
}
