package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotChatBindingPurposeMain    = "main"
	BotChatBindingPurposeTask    = "task"
	BotChatBindingPurposeObserve = "observe"
	BotChatBindingPurposeNotify  = "notify"

	BotChatBindingStatusPending  = "pending"
	BotChatBindingStatusActive   = "active"
	BotChatBindingStatusDisabled = "disabled"

	BotChatBindingTriggerMention = "mention"
	BotChatBindingTriggerAlways  = "always"
	BotChatBindingTriggerObserve = "observe"

	BotChatBindingReplyFinalOnly        = "final_only"
	BotChatBindingReplyProgressAndFinal = "progress_and_final"
	BotChatBindingReplyNone             = "none"
	BotChatBindingChatTypeP2P           = "p2p"
	BotChatBindingChatTypeGroup         = "group"

	BotChatBindingMaxAllowlistEntries  = 1000
	BotChatBindingMaxAllowlistValueLen = 256
)

const (
	BotAuditEventChatBindingCreate  = "chat_binding_create"
	BotAuditEventChatBindingUpdate  = "chat_binding_update"
	BotAuditEventChatBindingDelete  = "chat_binding_delete"
	BotAuditEventChatBindingInbound = "im_inbound"
	BotAuditEventApprovalCallback   = "approval_callback"
	BotAuditEventTaskNotification   = "task_notification"
)

var (
	ErrBotChatBindingNotFound        = errors.New("bot chat binding not found")
	ErrBotChatBindingPurposeInvalid  = errors.New("invalid chat binding purpose")
	ErrBotChatBindingChannelMissing  = errors.New("chat binding channel not found")
	ErrBotChatBindingInvalidTarget   = errors.New("chat binding thread requires an external chat id")
	ErrBotChatBindingAllowlist       = errors.New("invalid chat binding allowlist")
	ErrBotChatBindingNoTarget        = errors.New("no enabled chat binding target")
	ErrBotChatBindingDuplicate       = errors.New("chat binding already exists")
	ErrBotChatBindingUnauthorized    = errors.New("actor is not allowed by chat binding allowlist")
	ErrBotChatBindingStatusInvalid   = errors.New("invalid chat binding status")
	ErrBotChatBindingTriggerInvalid  = errors.New("invalid chat binding trigger mode")
	ErrBotChatBindingReplyInvalid    = errors.New("invalid chat binding reply policy")
	ErrBotChatBindingChatTypeInvalid = errors.New("invalid chat binding chat type")
	ErrBotChatBindingMultiBotAlways  = errors.New("chat binding trigger_mode=always is not allowed when multiple bots share the chat")
)

type CreateBotChatBindingInput struct {
	ChannelID        int64
	ExternalChatID   string
	ExternalThreadID string
	Purpose          string
	TriggerMode      string
	ReplyPolicy      string
	DefaultProjectID *int64
	Allowlist        json.RawMessage
	Enabled          *bool
	Status           string
	ExternalChatName string
	ExternalChatType string
	OwnerActorID     string
	PairedBy         *int64
	// ObserveConfig is the observe-mode configuration (only valid for
	// purpose=observe). Omitted means the safe default: silent observer.
	ObserveConfig json.RawMessage
}

type UpdateBotChatBindingInput struct {
	ExternalChatID      *string
	ExternalThreadID    *string
	Purpose             *string
	TriggerMode         *string
	ReplyPolicy         *string
	DefaultProjectID    *int64
	ClearDefaultProject bool
	Allowlist           json.RawMessage
	Enabled             *bool
	Status              *string
	ExternalChatName    *string
	ExternalChatType    *string
	OwnerActorID        *string
	// ObserveConfig replaces the observe-mode configuration when provided.
	ObserveConfig json.RawMessage
}

func IsValidBotChatBindingPurpose(s string) bool {
	switch s {
	case BotChatBindingPurposeMain, BotChatBindingPurposeTask, BotChatBindingPurposeObserve, BotChatBindingPurposeNotify:
		return true
	}
	return false
}

func IsValidBotChatBindingStatus(s string) bool {
	switch s {
	case BotChatBindingStatusPending, BotChatBindingStatusActive, BotChatBindingStatusDisabled:
		return true
	}
	return false
}

func IsValidBotChatBindingTriggerMode(s string) bool {
	switch s {
	case BotChatBindingTriggerMention, BotChatBindingTriggerAlways, BotChatBindingTriggerObserve:
		return true
	}
	return false
}

func IsValidBotChatBindingReplyPolicy(s string) bool {
	switch s {
	case BotChatBindingReplyFinalOnly, BotChatBindingReplyProgressAndFinal, BotChatBindingReplyNone:
		return true
	}
	return false
}

func IsValidBotChatBindingChatType(s string) bool {
	switch s {
	case BotChatBindingChatTypeP2P, BotChatBindingChatTypeGroup:
		return true
	}
	return false
}

func normalizeBotChatBindingChatType(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return BotChatBindingChatTypeGroup, nil
	}
	if !IsValidBotChatBindingChatType(v) {
		return "", ErrBotChatBindingChatTypeInvalid
	}
	return v, nil
}

func normalizeBotChatBindingTriggerMode(v, purpose string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		if purpose == BotChatBindingPurposeObserve {
			return BotChatBindingTriggerObserve, nil
		}
		return BotChatBindingTriggerMention, nil
	}
	if !IsValidBotChatBindingTriggerMode(v) {
		return "", ErrBotChatBindingTriggerInvalid
	}
	return v, nil
}

func normalizeBotChatBindingReplyPolicy(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return BotChatBindingReplyFinalOnly, nil
	}
	if !IsValidBotChatBindingReplyPolicy(v) {
		return "", ErrBotChatBindingReplyInvalid
	}
	return v, nil
}

func normalizeBotChatBindingStatus(status string, enabled *bool, fallback string) (string, int64, error) {
	if strings.TrimSpace(status) != "" {
		s := strings.TrimSpace(status)
		if !IsValidBotChatBindingStatus(s) {
			return "", 0, ErrBotChatBindingStatusInvalid
		}
		if s == BotChatBindingStatusActive {
			return s, 1, nil
		}
		return s, 0, nil
	}
	if enabled != nil {
		if *enabled {
			return BotChatBindingStatusActive, 1, nil
		}
		if fallback == BotChatBindingStatusPending {
			return fallback, 0, nil
		}
		return BotChatBindingStatusDisabled, 0, nil
	}
	if fallback == "" {
		fallback = BotChatBindingStatusActive
	}
	enabledVal := int64(0)
	if fallback == BotChatBindingStatusActive {
		enabledVal = 1
	}
	return fallback, enabledVal, nil
}

// NormalizeBotChatBindingAllowlist validates an allowlist JSON value and
// returns its canonical compact form plus the decoded actor ids. Empty or null
// input yields an empty list (which is FAIL-CLOSED: Owner only). Each entry may
// be a string or an object carrying ext_id/id/user_id. Wildcard entries ("*")
// and malformed values are rejected.
func NormalizeBotChatBindingAllowlist(raw json.RawMessage) (string, []string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "[]", []string{}, nil
	}
	var items []any
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return "", nil, ErrBotChatBindingAllowlist
	}
	if len(items) > BotChatBindingMaxAllowlistEntries {
		return "", nil, ErrBotChatBindingAllowlist
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		var value string
		switch v := item.(type) {
		case string:
			value = v
		case map[string]any:
			for _, key := range []string{"ext_id", "external_id", "id", "user_id", "actor"} {
				if sv, ok := v[key].(string); ok && strings.TrimSpace(sv) != "" {
					value = sv
					break
				}
			}
		default:
			return "", nil, ErrBotChatBindingAllowlist
		}
		value = strings.TrimSpace(value)
		if value == "" || value == "*" || len(value) > BotChatBindingMaxAllowlistValueLen {
			return "", nil, ErrBotChatBindingAllowlist
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", nil, ErrBotChatBindingAllowlist
	}
	return string(encoded), out, nil
}

// DecodeBotChatBindingAllowlist returns the stored actor ids, treating a
// malformed column as an empty list.
func DecodeBotChatBindingAllowlist(raw string) []string {
	_, list, err := NormalizeBotChatBindingAllowlist(json.RawMessage(raw))
	if err != nil {
		return []string{}
	}
	return list
}

// BotChatBindingAllowsActor reports whether actorExtID may trigger the binding.
// Admission is FAIL-CLOSED: the Owner's own IM actor identity (owner_actor_id)
// is always allowed; any other actor must be an exact entry in the allowlist.
// An empty allowlist means Owner-only, and wildcard entries never match.
func BotChatBindingAllowsActor(binding store.BotChatBinding, actorExtID string) bool {
	actor := strings.TrimSpace(actorExtID)
	if actor == "" {
		return false
	}
	if ownerActor := strings.TrimSpace(binding.OwnerActorID); ownerActor != "" && actor == ownerActor {
		return true
	}
	_, entries, err := NormalizeBotChatBindingAllowlist(json.RawMessage(binding.Allowlist))
	if err != nil {
		return false // malformed stored allowlist fails closed
	}
	for _, e := range entries {
		if e == actor {
			return true
		}
	}
	return false
}

func (s *BotService) validateChatBindingChannel(ctx context.Context, owner OwnerRef, channelID int64) (store.ImBotChannel, error) {
	ch, err := s.q.GetIMBotChannel(ctx, channelID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ImBotChannel{}, ErrBotChatBindingChannelMissing
	}
	if err != nil {
		return store.ImBotChannel{}, err
	}
	if ch.OwnerType != owner.Type || ch.OwnerID != owner.ID {
		return store.ImBotChannel{}, ErrBotOwnerMismatch
	}
	return ch, nil
}

// validateActiveBindingRules enforces the service-level constraints:
//   - one active (non-notify) binding per bot+channel+chat+thread;
//   - when multiple Bots share the same channel+chat+thread, no non-notify
//     binding may use trigger_mode=always (mention/observe only).
//
// Notify bindings are excluded from both rules and may coexist freely.
func (s *BotService) validateActiveBindingRules(ctx context.Context, botID, channelID int64, chatID, threadID, purpose, triggerMode, status string, excludeID int64) error {
	if status != BotChatBindingStatusActive {
		return nil
	}
	active, err := s.q.ListActiveBotChatBindingsByChat(ctx, store.ListActiveBotChatBindingsByChatParams{
		ChannelID:        channelID,
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
	})
	if err != nil {
		return err
	}
	if purpose != BotChatBindingPurposeNotify {
		for _, b := range active {
			if b.ID == excludeID {
				continue
			}
			if b.BotID == botID && b.Purpose != BotChatBindingPurposeNotify {
				return ErrBotChatBindingDuplicate
			}
		}
	}
	if purpose != BotChatBindingPurposeNotify && chatID != "" {
		otherBots := map[int64]bool{}
		otherAlways := false
		for _, b := range active {
			if b.ID == excludeID || b.BotID == botID || b.Purpose == BotChatBindingPurposeNotify {
				continue
			}
			otherBots[b.BotID] = true
			if b.TriggerMode == BotChatBindingTriggerAlways {
				otherAlways = true
			}
		}
		if len(otherBots) > 0 && (triggerMode == BotChatBindingTriggerAlways || otherAlways) {
			return ErrBotChatBindingMultiBotAlways
		}
		// Multi-Bot group rule spans all of an owner's channels: another Bot may
		// be bound to the same external chat/thread via a different connection.
		if triggerMode == BotChatBindingTriggerAlways {
			if ch, cerr := s.q.GetIMBotChannel(ctx, channelID); cerr == nil {
				if n, cerr := s.q.CountOtherActiveBotsBoundToOwnerChat(ctx, ch.OwnerType, ch.OwnerID, chatID, threadID, botID); cerr == nil && n > 0 {
					return ErrBotChatBindingMultiBotAlways
				}
			}
		}
	}
	return nil
}

func (s *BotService) ListBotChatBindings(ctx context.Context, owner OwnerRef, botID int64) ([]store.BotChatBinding, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	return s.q.ListBotChatBindingsByBotForOwner(ctx, store.ListBotChatBindingsByBotForOwnerParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
}

func (s *BotService) GetBotChatBinding(ctx context.Context, owner OwnerRef, botID, bindingID int64) (store.BotChatBinding, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotChatBinding{}, err
	}
	row, err := s.q.GetBotChatBindingForOwner(ctx, store.GetBotChatBindingForOwnerParams{
		ID: bindingID, BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotChatBinding{}, ErrBotChatBindingNotFound
	}
	return row, err
}

func (s *BotService) ListBotChatBindingsByPurpose(ctx context.Context, owner OwnerRef, botID int64, purpose string) ([]store.BotChatBinding, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	if !IsValidBotChatBindingPurpose(purpose) {
		return nil, ErrBotChatBindingPurposeInvalid
	}
	return s.q.ListEnabledBotChatBindingsByBotAndPurposeForOwner(ctx, store.ListEnabledBotChatBindingsByBotAndPurposeForOwnerParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID, Purpose: purpose,
	})
}

func (s *BotService) CreateBotChatBinding(ctx context.Context, owner OwnerRef, botID int64, in CreateBotChatBindingInput) (store.BotChatBinding, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	ch, err := s.validateChatBindingChannel(ctx, owner, in.ChannelID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	purpose := strings.TrimSpace(in.Purpose)
	if purpose == "" {
		purpose = BotChatBindingPurposeMain
	}
	if !IsValidBotChatBindingPurpose(purpose) {
		return store.BotChatBinding{}, ErrBotChatBindingPurposeInvalid
	}
	observeConfig := ""
	if len(strings.TrimSpace(string(in.ObserveConfig))) > 0 {
		if purpose != BotChatBindingPurposeObserve {
			return store.BotChatBinding{}, ErrBotObserveConfigRequiresObserve
		}
		normalized, _, oerr := NormalizeBotObserveConfig(in.ObserveConfig)
		if oerr != nil {
			return store.BotChatBinding{}, oerr
		}
		observeConfig = normalized
	}
	chatID := strings.TrimSpace(in.ExternalChatID)
	threadID := strings.TrimSpace(in.ExternalThreadID)
	if threadID != "" && chatID == "" {
		return store.BotChatBinding{}, ErrBotChatBindingInvalidTarget
	}
	triggerMode, err := normalizeBotChatBindingTriggerMode(in.TriggerMode, purpose)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	replyPolicy, err := normalizeBotChatBindingReplyPolicy(in.ReplyPolicy)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	chatType, err := normalizeBotChatBindingChatType(in.ExternalChatType)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	status, enabled, err := normalizeBotChatBindingStatus(in.Status, in.Enabled, BotChatBindingStatusActive)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	var defaultProject sql.NullInt64
	if in.DefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.DefaultProjectID); err != nil {
			return store.BotChatBinding{}, err
		}
		defaultProject = sql.NullInt64{Int64: *in.DefaultProjectID, Valid: true}
	}
	allowlist, _, err := NormalizeBotChatBindingAllowlist(in.Allowlist)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	ownerActorID := strings.TrimSpace(in.OwnerActorID)
	if ownerActorID == "" {
		ownerActorID = strings.TrimSpace(ch.OwnerActorID)
	}
	var pairedBy sql.NullInt64
	if in.PairedBy != nil && *in.PairedBy > 0 {
		pairedBy = sql.NullInt64{Int64: *in.PairedBy, Valid: true}
	}
	if _, err := s.q.FindBotChatBindingDuplicate(ctx, store.FindBotChatBindingDuplicateParams{
		BotID: bot.ID, ChannelID: in.ChannelID, ExternalChatID: chatID,
		ExternalThreadID: threadID, Purpose: purpose,
	}); err == nil {
		return store.BotChatBinding{}, ErrBotChatBindingDuplicate
	} else if !errors.Is(err, sql.ErrNoRows) {
		return store.BotChatBinding{}, err
	}
	if err := s.validateActiveBindingRules(ctx, bot.ID, in.ChannelID, chatID, threadID, purpose, triggerMode, status, 0); err != nil {
		return store.BotChatBinding{}, err
	}
	row, err := s.q.CreateBotChatBinding(ctx, store.CreateBotChatBindingParams{
		BotID:            bot.ID,
		ChannelID:        in.ChannelID,
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
		Purpose:          purpose,
		DefaultProjectID: defaultProject,
		Allowlist:        allowlist,
		Enabled:          enabled,
		Status:           status,
		TriggerMode:      triggerMode,
		ReplyPolicy:      replyPolicy,
		ExternalChatName: strings.TrimSpace(in.ExternalChatName),
		ExternalChatType: chatType,
		PairedBy:         pairedBy,
		OwnerActorID:     ownerActorID,
	})
	if err != nil {
		return store.BotChatBinding{}, err
	}
	if purpose == BotChatBindingPurposeObserve {
		if observeConfig == "" {
			observeConfig, _, _ = NormalizeBotObserveConfig(nil)
		}
		if serr := s.saveBotObserveConfigRow(ctx, bot.ID, row.ID, observeConfig); serr != nil {
			return store.BotChatBinding{}, serr
		}
	}
	s.recordChatBindingAudit(ctx, bot, BotAuditEventChatBindingCreate, BotAssetActorOwner, "api", row, BotAuditOutcomeAllowed, "", map[string]any{
		"binding_id":         row.ID,
		"channel_id":         row.ChannelID,
		"external_chat_id":   row.ExternalChatID,
		"external_thread_id": row.ExternalThreadID,
		"purpose":            row.Purpose,
		"status":             row.Status,
		"trigger_mode":       row.TriggerMode,
		"reply_policy":       row.ReplyPolicy,
		"enabled":            row.Enabled != 0,
	})
	return row, nil
}

func (s *BotService) UpdateBotChatBinding(ctx context.Context, owner OwnerRef, botID, bindingID int64, in UpdateBotChatBindingInput) (store.BotChatBinding, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	cur, err := s.GetBotChatBinding(ctx, owner, botID, bindingID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	chatID := cur.ExternalChatID
	threadID := cur.ExternalThreadID
	purpose := cur.Purpose
	triggerMode := cur.TriggerMode
	replyPolicy := cur.ReplyPolicy
	defaultProject := cur.DefaultProjectID
	allowlist := cur.Allowlist
	enabled := cur.Enabled
	status := cur.Status
	chatName := cur.ExternalChatName
	chatType := cur.ExternalChatType
	ownerActorID := cur.OwnerActorID
	pairedBy := cur.PairedBy
	pairedAt := cur.PairedAt

	if in.ExternalChatID != nil {
		chatID = strings.TrimSpace(*in.ExternalChatID)
	}
	if in.ExternalThreadID != nil {
		threadID = strings.TrimSpace(*in.ExternalThreadID)
	}
	if threadID != "" && chatID == "" {
		return store.BotChatBinding{}, ErrBotChatBindingInvalidTarget
	}
	if in.Purpose != nil {
		purpose = strings.TrimSpace(*in.Purpose)
	}
	if !IsValidBotChatBindingPurpose(purpose) {
		return store.BotChatBinding{}, ErrBotChatBindingPurposeInvalid
	}
	if in.TriggerMode != nil {
		triggerMode = strings.TrimSpace(*in.TriggerMode)
	}
	if triggerMode == "" {
		triggerMode = BotChatBindingTriggerMention
		if purpose == BotChatBindingPurposeObserve {
			triggerMode = BotChatBindingTriggerObserve
		}
	}
	if !IsValidBotChatBindingTriggerMode(triggerMode) {
		return store.BotChatBinding{}, ErrBotChatBindingTriggerInvalid
	}
	if in.ReplyPolicy != nil {
		replyPolicy = strings.TrimSpace(*in.ReplyPolicy)
	}
	if replyPolicy == "" {
		replyPolicy = BotChatBindingReplyFinalOnly
	}
	if !IsValidBotChatBindingReplyPolicy(replyPolicy) {
		return store.BotChatBinding{}, ErrBotChatBindingReplyInvalid
	}
	if in.ExternalChatName != nil {
		chatName = strings.TrimSpace(*in.ExternalChatName)
	}
	if in.ExternalChatType != nil {
		chatType, err = normalizeBotChatBindingChatType(*in.ExternalChatType)
		if err != nil {
			return store.BotChatBinding{}, err
		}
	} else if !IsValidBotChatBindingChatType(chatType) {
		chatType = BotChatBindingChatTypeGroup
	}
	if in.OwnerActorID != nil {
		ownerActorID = strings.TrimSpace(*in.OwnerActorID)
	}
	if in.Status != nil {
		var e *bool
		status, enabled, err = normalizeBotChatBindingStatus(*in.Status, e, cur.Status)
		if err != nil {
			return store.BotChatBinding{}, err
		}
	} else if in.Enabled != nil {
		if *in.Enabled {
			if cur.Status == BotChatBindingStatusPending {
				status = BotChatBindingStatusActive
			} else {
				status = BotChatBindingStatusActive
			}
			enabled = 1
		} else {
			if cur.Status != BotChatBindingStatusPending {
				status = BotChatBindingStatusDisabled
			}
			enabled = 0
		}
	}
	observeConfig := ""
	if len(strings.TrimSpace(string(in.ObserveConfig))) > 0 {
		if purpose != BotChatBindingPurposeObserve {
			return store.BotChatBinding{}, ErrBotObserveConfigRequiresObserve
		}
		normalized, _, oerr := NormalizeBotObserveConfig(in.ObserveConfig)
		if oerr != nil {
			return store.BotChatBinding{}, oerr
		}
		observeConfig = normalized
	}
	if in.ClearDefaultProject {
		defaultProject = sql.NullInt64{}
	} else if in.DefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.DefaultProjectID); err != nil {
			return store.BotChatBinding{}, err
		}
		defaultProject = sql.NullInt64{Int64: *in.DefaultProjectID, Valid: true}
	}
	if len(in.Allowlist) > 0 {
		normalized, _, err := NormalizeBotChatBindingAllowlist(in.Allowlist)
		if err != nil {
			return store.BotChatBinding{}, err
		}
		allowlist = normalized
	}
	if dup, derr := s.q.FindBotChatBindingDuplicate(ctx, store.FindBotChatBindingDuplicateParams{
		BotID: bot.ID, ChannelID: cur.ChannelID, ExternalChatID: chatID,
		ExternalThreadID: threadID, Purpose: purpose,
	}); derr == nil && dup.ID != cur.ID {
		return store.BotChatBinding{}, ErrBotChatBindingDuplicate
	} else if derr != nil && !errors.Is(derr, sql.ErrNoRows) {
		return store.BotChatBinding{}, derr
	}
	if err := s.validateActiveBindingRules(ctx, bot.ID, cur.ChannelID, chatID, threadID, purpose, triggerMode, status, cur.ID); err != nil {
		return store.BotChatBinding{}, err
	}
	row, err := s.q.UpdateBotChatBinding(ctx, store.UpdateBotChatBindingParams{
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
		Purpose:          purpose,
		DefaultProjectID: defaultProject,
		Allowlist:        allowlist,
		Enabled:          enabled,
		Status:           status,
		TriggerMode:      triggerMode,
		ReplyPolicy:      replyPolicy,
		ExternalChatName: chatName,
		ExternalChatType: chatType,
		PairedBy:         pairedBy,
		PairedAt:         pairedAt,
		OwnerActorID:     ownerActorID,
		ID:               cur.ID,
		BotID:            bot.ID,
	})
	if err != nil {
		return store.BotChatBinding{}, err
	}
	if in.OwnerActorID != nil {
		if actor := strings.TrimSpace(*in.OwnerActorID); actor != "" {
			// Propagate an explicit Owner actor to the channel when unset so both
			// binding and channel scope agree on the Owner identity.
			_ = s.q.SetIMBotChannelOwnerActor(ctx, store.SetIMBotChannelOwnerActorParams{
				OwnerActorID: actor,
				ID:           cur.ChannelID,
			})
		}
	}
	if purpose == BotChatBindingPurposeObserve {
		if observeConfig != "" {
			if serr := s.saveBotObserveConfigRow(ctx, bot.ID, row.ID, observeConfig); serr != nil {
				return store.BotChatBinding{}, serr
			}
		}
	} else {
		s.deleteBotObserveConfigRow(ctx, bot.ID, row.ID)
	}
	s.recordChatBindingAudit(ctx, bot, BotAuditEventChatBindingUpdate, BotAssetActorOwner, "api", row, BotAuditOutcomeAllowed, "", map[string]any{
		"binding_id":         row.ID,
		"channel_id":         row.ChannelID,
		"external_chat_id":   row.ExternalChatID,
		"external_thread_id": row.ExternalThreadID,
		"purpose":            row.Purpose,
		"status":             row.Status,
		"trigger_mode":       row.TriggerMode,
		"reply_policy":       row.ReplyPolicy,
		"enabled":            row.Enabled != 0,
		"owner_actor_id":     row.OwnerActorID,
		"allowlist":          DecodeBotChatBindingAllowlist(row.Allowlist),
	})
	return row, nil
}

// SetBotChatBindingStatus updates the binding status (and keeps enabled in
// sync), enforcing the active-binding rules when activating.
func (s *BotService) SetBotChatBindingStatus(ctx context.Context, owner OwnerRef, botID, bindingID int64, status string) (store.BotChatBinding, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	cur, err := s.GetBotChatBinding(ctx, owner, botID, bindingID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	status, enabled, err := normalizeBotChatBindingStatus(status, nil, cur.Status)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	if err := s.validateActiveBindingRules(ctx, bot.ID, cur.ChannelID, cur.ExternalChatID, cur.ExternalThreadID, cur.Purpose, cur.TriggerMode, status, cur.ID); err != nil {
		return store.BotChatBinding{}, err
	}
	row, err := s.q.SetBotChatBindingStatus(ctx, store.SetBotChatBindingStatusParams{
		Status: status, Enabled: enabled, ID: cur.ID, BotID: bot.ID,
	})
	if err != nil {
		return store.BotChatBinding{}, err
	}
	s.recordChatBindingAudit(ctx, bot, BotAuditEventChatBindingUpdate, BotAssetActorOwner, "api", row, BotAuditOutcomeAllowed, "", map[string]any{
		"binding_id": row.ID, "status": row.Status, "enabled": row.Enabled != 0,
	})
	return row, nil
}

// TouchBotChatBindingLastMessage stamps last_message_at for a binding.
func (s *BotService) TouchBotChatBindingLastMessage(ctx context.Context, bindingID int64) error {
	if bindingID <= 0 {
		return ErrBotChatBindingNotFound
	}
	return s.q.TouchBotChatBindingLastMessage(ctx, bindingID)
}

func (s *BotService) DeleteBotChatBinding(ctx context.Context, owner OwnerRef, botID, bindingID int64) error {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return err
	}
	cur, err := s.GetBotChatBinding(ctx, owner, botID, bindingID)
	if err != nil {
		return err
	}
	if err := s.q.DeleteBotChatBinding(ctx, store.DeleteBotChatBindingParams{ID: cur.ID, BotID: bot.ID}); err != nil {
		return err
	}
	s.recordChatBindingAudit(ctx, bot, BotAuditEventChatBindingDelete, BotAssetActorOwner, "api", cur, BotAuditOutcomeAllowed, "", map[string]any{
		"binding_id": cur.ID,
		"channel_id": cur.ChannelID,
	})
	return nil
}

// ListMatchingBotChatBindingsForInbound returns enabled bindings for a channel
// and external chat/thread whose owning Bot shares the channel's owner. Exact
// thread/chat matches sort ahead of wildcard bindings.
func (s *BotService) ListMatchingBotChatBindingsForInbound(ctx context.Context, channelID int64, chatExtID, threadExtID string) ([]store.BotChatBinding, error) {
	if channelID <= 0 {
		return nil, nil
	}
	rows, err := s.q.ListMatchingBotChatBindingsForInbound(ctx, store.ListMatchingBotChatBindingsForInboundParams{
		ChannelID:   channelID,
		ChatExtID:   strings.TrimSpace(chatExtID),
		ThreadExtID: strings.TrimSpace(threadExtID),
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *BotService) recordChatBindingAudit(ctx context.Context, bot store.Bot, eventType, actor, sourceType string, binding store.BotChatBinding, outcome, reason string, details map[string]any) {
	sourceRef := "channel:" + intToString(binding.ChannelID)
	if binding.ExternalChatID != "" {
		sourceRef += ":" + binding.ExternalChatID
	}
	if binding.ExternalThreadID != "" {
		sourceRef += ":" + binding.ExternalThreadID
	}
	if details == nil {
		details = map[string]any{}
	}
	details["channel_id"] = binding.ChannelID
	if _, err := appendBotAuditEvent(ctx, s.q, bot, eventType, actor, sourceType, sourceRef, nil, "", "", 0, outcome, reason, details); err != nil {
		// Audit failures must not break the caller; the operation is already
		// persisted/decided and the error is not actionable here.
		_ = err
	}
}

func intToString(v int64) string {
	return strconv.FormatInt(v, 10)
}
