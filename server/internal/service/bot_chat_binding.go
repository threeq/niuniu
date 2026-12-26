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
	BotChatBindingPurposeNotify  = "notify"
	BotChatBindingPurposeObserve = "observe"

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
	ErrBotChatBindingNotFound       = errors.New("bot chat binding not found")
	ErrBotChatBindingPurposeInvalid = errors.New("invalid chat binding purpose")
	ErrBotChatBindingChannelMissing = errors.New("chat binding channel not found")
	ErrBotChatBindingInvalidTarget  = errors.New("chat binding thread requires an external chat id")
	ErrBotChatBindingAllowlist      = errors.New("invalid chat binding allowlist")
	ErrBotChatBindingNoTarget       = errors.New("no enabled chat binding target")
	ErrBotChatBindingDuplicate      = errors.New("chat binding already exists")
	ErrBotChatBindingUnauthorized   = errors.New("actor is not allowed by chat binding allowlist")
)

type CreateBotChatBindingInput struct {
	ChannelID        int64
	ExternalChatID   string
	ExternalThreadID string
	Purpose          string
	DefaultProjectID *int64
	Allowlist        json.RawMessage
	Enabled          *bool
	// ObserveConfig is the observe-mode configuration (only valid for
	// purpose=observe). Omitted means the safe default: silent observer.
	ObserveConfig json.RawMessage
}

type UpdateBotChatBindingInput struct {
	ExternalChatID      *string
	ExternalThreadID    *string
	Purpose             *string
	DefaultProjectID    *int64
	ClearDefaultProject bool
	Allowlist           json.RawMessage
	Enabled             *bool
	// ObserveConfig replaces the observe-mode configuration when provided.
	ObserveConfig json.RawMessage
}

func IsValidBotChatBindingPurpose(s string) bool {
	switch s {
	case BotChatBindingPurposeMain, BotChatBindingPurposeTask, BotChatBindingPurposeNotify, BotChatBindingPurposeObserve:
		return true
	}
	return false
}

// NormalizeBotChatBindingAllowlist validates an allowlist JSON value and
// returns its canonical compact form plus the decoded actor ids. Empty or null
// input yields an empty list. Each entry may be a string or an object carrying
// ext_id/id/user_id. Malformed values fail closed.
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
		if value == "" || len(value) > BotChatBindingMaxAllowlistValueLen {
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
// malformed column as an empty list (callers that need fail-closed behavior can
// use BotChatBindingAllowsActor with a non-empty check).
func DecodeBotChatBindingAllowlist(raw string) []string {
	_, list, err := NormalizeBotChatBindingAllowlist(json.RawMessage(raw))
	if err != nil {
		return []string{}
	}
	return list
}

// BotChatBindingAllowsActor reports whether actorExtID may trigger the binding.
// An empty allowlist means the binding imposes no actor restriction; once one
// or more actors are configured, only exact matches (or "*") are allowed.
func BotChatBindingAllowsActor(binding store.BotChatBinding, actorExtID string) bool {
	_, entries, err := NormalizeBotChatBindingAllowlist(json.RawMessage(binding.Allowlist))
	if err != nil {
		return false // malformed stored allowlist fails closed
	}
	if len(entries) == 0 {
		return true
	}
	actor := strings.TrimSpace(actorExtID)
	if actor == "" {
		return false
	}
	for _, e := range entries {
		if e == "*" || e == actor {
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
	if _, err := s.validateChatBindingChannel(ctx, owner, in.ChannelID); err != nil {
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
	enabled := int64(1)
	if in.Enabled != nil {
		if *in.Enabled {
			enabled = 1
		} else {
			enabled = 0
		}
	}
	if _, err := s.q.FindBotChatBindingDuplicate(ctx, store.FindBotChatBindingDuplicateParams{
		BotID: bot.ID, ChannelID: in.ChannelID, ExternalChatID: chatID,
		ExternalThreadID: threadID, Purpose: purpose,
	}); err == nil {
		return store.BotChatBinding{}, ErrBotChatBindingDuplicate
	} else if !errors.Is(err, sql.ErrNoRows) {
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
	defaultProject := cur.DefaultProjectID
	allowlist := cur.Allowlist
	enabled := cur.Enabled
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
	if in.Enabled != nil {
		if *in.Enabled {
			enabled = 1
		} else {
			enabled = 0
		}
	}
	if dup, derr := s.q.FindBotChatBindingDuplicate(ctx, store.FindBotChatBindingDuplicateParams{
		BotID: bot.ID, ChannelID: cur.ChannelID, ExternalChatID: chatID,
		ExternalThreadID: threadID, Purpose: purpose,
	}); derr == nil && dup.ID != cur.ID {
		return store.BotChatBinding{}, ErrBotChatBindingDuplicate
	} else if derr != nil && !errors.Is(derr, sql.ErrNoRows) {
		return store.BotChatBinding{}, derr
	}
	row, err := s.q.UpdateBotChatBinding(ctx, store.UpdateBotChatBindingParams{
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
		Purpose:          purpose,
		DefaultProjectID: defaultProject,
		Allowlist:        allowlist,
		Enabled:          enabled,
		ID:               cur.ID,
		BotID:            bot.ID,
	})
	if err != nil {
		return store.BotChatBinding{}, err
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
		"enabled":            row.Enabled != 0,
	})
	return row, nil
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
