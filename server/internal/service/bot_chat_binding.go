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

	BotChatBindingStatusActive   = "active"
	BotChatBindingStatusDisabled = "disabled"

	BotChatBindingTriggerAlways  = "always"
	BotChatBindingTriggerMention = "mention"
	BotChatBindingTriggerObserve = "observe"

	BotChatBindingReplyPolicyReply  = "reply"
	BotChatBindingReplyPolicyThread = "thread"
	BotChatBindingReplyPolicySilent = "silent"

	BotChatRequestStatusPending  = "pending"
	BotChatRequestStatusApproved = "approved"
	BotChatRequestStatusDenied   = "denied"
	BotChatRequestStatusExpired  = "expired"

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
	ErrBotChatBindingStatusInvalid  = errors.New("invalid chat binding status")
	ErrBotChatBindingTriggerInvalid = errors.New("invalid chat binding trigger mode")
	ErrBotChatBindingPolicyInvalid  = errors.New("invalid chat binding reply policy")
	ErrBotChatBindingMultiBotAlways = errors.New("multi-bot group bindings must use mention or observe trigger mode")
	ErrBotChatRequestNotFound       = errors.New("bot chat request not found")
	ErrBotChatRequestStatusInvalid  = errors.New("invalid bot chat request status")
)

type CreateBotChatBindingInput struct {
	ChannelID        int64
	ExternalChatID   string
	ExternalThreadID string
	ExternalChatName string
	ExternalChatType string
	Purpose          string
	TriggerMode      string
	ReplyPolicy      string
	Status           string
	DefaultProjectID *int64
	Allowlist        json.RawMessage
	Enabled          *bool
}

type UpdateBotChatBindingInput struct {
	ExternalChatID      *string
	ExternalThreadID    *string
	ExternalChatName    *string
	ExternalChatType    *string
	Purpose             *string
	TriggerMode         *string
	ReplyPolicy         *string
	Status              *string
	DefaultProjectID    *int64
	ClearDefaultProject bool
	Allowlist           json.RawMessage
	Enabled             *bool
}

func IsValidBotChatBindingPurpose(s string) bool {
	switch s {
	case BotChatBindingPurposeMain, BotChatBindingPurposeTask, BotChatBindingPurposeObserve, BotChatBindingPurposeNotify:
		return true
	}
	return false
}

func normalizeBotChatBindingTriggerMode(s string) (string, bool) {
	switch strings.TrimSpace(s) {
	case "":
		return BotChatBindingTriggerAlways, true
	case BotChatBindingTriggerAlways:
		return BotChatBindingTriggerAlways, true
	case BotChatBindingTriggerMention:
		return BotChatBindingTriggerMention, true
	case BotChatBindingTriggerObserve:
		return BotChatBindingTriggerObserve, true
	}
	return "", false
}

func normalizeBotChatBindingReplyPolicy(s string) (string, bool) {
	switch strings.TrimSpace(s) {
	case "":
		return BotChatBindingReplyPolicyReply, true
	case BotChatBindingReplyPolicyReply:
		return BotChatBindingReplyPolicyReply, true
	case BotChatBindingReplyPolicyThread:
		return BotChatBindingReplyPolicyThread, true
	case BotChatBindingReplyPolicySilent:
		return BotChatBindingReplyPolicySilent, true
	}
	return "", false
}

func normalizeBotChatBindingStatus(s string) (string, bool) {
	switch strings.TrimSpace(s) {
	case "":
		return BotChatBindingStatusActive, true
	case BotChatBindingStatusActive:
		return BotChatBindingStatusActive, true
	case BotChatBindingStatusDisabled:
		return BotChatBindingStatusDisabled, true
	}
	return "", false
}

// normalizeBotChatBindingChatType maps platform chat-type spellings onto the
// canonical group/dm pair. Unknown values are kept trimmed.
func normalizeBotChatBindingChatType(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return ""
	case "group", "group_chat", "groupchat", "g":
		return "group"
	case "dm", "p2p", "private", "direct", "single":
		return "dm"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

// BotChatBindingIsActive reports whether the binding is enabled and not
// explicitly disabled via the status column.
func BotChatBindingIsActive(b store.BotChatBinding) bool {
	if b.Enabled == 0 {
		return false
	}
	return b.Status == "" || b.Status == BotChatBindingStatusActive
}

// ParseIMOwnerActorIDs splits an im_bot_channels.owner_actor_id value into the
// Owner's external actor ids. Accepts a JSON string array or a comma/whitespace
// separated list.
func ParseIMOwnerActorIDs(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") {
		var items []any
		if err := json.Unmarshal([]byte(s), &items); err == nil {
			out := make([]string, 0, len(items))
			for _, it := range items {
				if v, ok := it.(string); ok && strings.TrimSpace(v) != "" {
					out = append(out, strings.TrimSpace(v))
				}
			}
			return out
		}
	}
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// IMOwnerActorMatch reports whether actorExtID is one of the configured Owner
// actor identities for a channel.
func IMOwnerActorMatch(ownerActorRaw, actorExtID string) bool {
	actor := strings.TrimSpace(actorExtID)
	if actor == "" {
		return false
	}
	for _, id := range ParseIMOwnerActorIDs(ownerActorRaw) {
		if id == actor {
			return true
		}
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

// BotChatBindingAllowsActor reports whether actorExtID may trigger the binding
// as a non-Owner actor. Fail-closed: an empty allowlist admits nobody; once one
// or more actors are configured, only exact matches (or "*") are allowed.
func BotChatBindingAllowsActor(binding store.BotChatBinding, actorExtID string) bool {
	return BotChatBindingAuthorizesActor(binding, actorExtID, false)
}

// BotChatBindingAuthorizesActor applies the fail-closed allowlist policy: the
// Owner is always allowed; any other actor must be explicitly listed. An empty
// or malformed allowlist admits only the Owner.
func BotChatBindingAuthorizesActor(binding store.BotChatBinding, actorExtID string, isOwner bool) bool {
	if isOwner {
		return true
	}
	_, entries, err := NormalizeBotChatBindingAllowlist(json.RawMessage(binding.Allowlist))
	if err != nil {
		return false // malformed stored allowlist fails closed
	}
	if len(entries) == 0 {
		return false // empty allowlist = Owner only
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
	chatID := strings.TrimSpace(in.ExternalChatID)
	threadID := strings.TrimSpace(in.ExternalThreadID)
	if threadID != "" && chatID == "" {
		return store.BotChatBinding{}, ErrBotChatBindingInvalidTarget
	}
	chatName := strings.TrimSpace(in.ExternalChatName)
	chatType := normalizeBotChatBindingChatType(in.ExternalChatType)
	triggerMode, ok := normalizeBotChatBindingTriggerMode(in.TriggerMode)
	if !ok {
		return store.BotChatBinding{}, ErrBotChatBindingTriggerInvalid
	}
	if strings.TrimSpace(in.TriggerMode) == "" && purpose == BotChatBindingPurposeObserve {
		triggerMode = BotChatBindingTriggerObserve
	}
	replyPolicy, ok := normalizeBotChatBindingReplyPolicy(in.ReplyPolicy)
	if !ok {
		return store.BotChatBinding{}, ErrBotChatBindingPolicyInvalid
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
	status := BotChatBindingStatusActive
	if enabled == 0 {
		status = BotChatBindingStatusDisabled
	}
	if strings.TrimSpace(in.Status) != "" {
		st, ok := normalizeBotChatBindingStatus(in.Status)
		if !ok {
			return store.BotChatBinding{}, ErrBotChatBindingStatusInvalid
		}
		status = st
		if st == BotChatBindingStatusActive {
			enabled = 1
		} else {
			enabled = 0
		}
	}
	if purpose != BotChatBindingPurposeNotify && triggerMode == BotChatBindingTriggerAlways && chatID != "" {
		if err := s.validateBindingMultiBotGroup(ctx, owner, bot.ID, chatID, threadID); err != nil {
			return store.BotChatBinding{}, err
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
		Status:           status,
		TriggerMode:      triggerMode,
		ReplyPolicy:      replyPolicy,
		ExternalChatName: chatName,
		ExternalChatType: chatType,
	})
	if err != nil {
		return store.BotChatBinding{}, err
	}
	s.recordChatBindingAudit(ctx, bot, BotAuditEventChatBindingCreate, BotAssetActorOwner, "api", row, BotAuditOutcomeAllowed, "", map[string]any{
		"binding_id":         row.ID,
		"channel_id":         row.ChannelID,
		"external_chat_id":   row.ExternalChatID,
		"external_thread_id": row.ExternalThreadID,
		"purpose":            row.Purpose,
		"enabled":            row.Enabled != 0,
		"status":             row.Status,
		"trigger_mode":       row.TriggerMode,
		"reply_policy":       row.ReplyPolicy,
		"external_chat_type": row.ExternalChatType,
	})
	return row, nil
}

// validateBindingMultiBotGroup enforces the multi-Bot group rule: when another
// Bot is already bound to the same external chat, a non-notify binding may not
// use trigger_mode=always (only mention/observe).
func (s *BotService) validateBindingMultiBotGroup(ctx context.Context, owner OwnerRef, botID int64, chatExtID, threadExtID string) error {
	if strings.TrimSpace(chatExtID) == "" {
		return nil
	}
	others, err := s.q.CountOtherActiveBotsBoundToOwnerChat(ctx, owner.Type, owner.ID,
		strings.TrimSpace(chatExtID), strings.TrimSpace(threadExtID), botID)
	if err != nil {
		return err
	}
	if others > 0 {
		return ErrBotChatBindingMultiBotAlways
	}
	return nil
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
	chatName := cur.ExternalChatName
	chatType := normalizeBotChatBindingChatType(cur.ExternalChatType)
	purpose := cur.Purpose
	defaultProject := cur.DefaultProjectID
	allowlist := cur.Allowlist
	enabled := cur.Enabled
	status := cur.Status
	triggerMode := cur.TriggerMode
	replyPolicy := cur.ReplyPolicy
	if in.ExternalChatID != nil {
		chatID = strings.TrimSpace(*in.ExternalChatID)
	}
	if in.ExternalThreadID != nil {
		threadID = strings.TrimSpace(*in.ExternalThreadID)
	}
	if in.ExternalChatName != nil {
		chatName = strings.TrimSpace(*in.ExternalChatName)
	}
	if in.ExternalChatType != nil {
		chatType = normalizeBotChatBindingChatType(*in.ExternalChatType)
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
		tm, ok := normalizeBotChatBindingTriggerMode(*in.TriggerMode)
		if !ok {
			return store.BotChatBinding{}, ErrBotChatBindingTriggerInvalid
		}
		triggerMode = tm
	} else if tm, ok := normalizeBotChatBindingTriggerMode(triggerMode); ok {
		triggerMode = tm
	} else {
		triggerMode = BotChatBindingTriggerAlways
	}
	if in.ReplyPolicy != nil {
		rp, ok := normalizeBotChatBindingReplyPolicy(*in.ReplyPolicy)
		if !ok {
			return store.BotChatBinding{}, ErrBotChatBindingPolicyInvalid
		}
		replyPolicy = rp
	} else if rp, ok := normalizeBotChatBindingReplyPolicy(replyPolicy); ok {
		replyPolicy = rp
	} else {
		replyPolicy = BotChatBindingReplyPolicyReply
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
	if in.Status != nil {
		st, ok := normalizeBotChatBindingStatus(*in.Status)
		if !ok {
			return store.BotChatBinding{}, ErrBotChatBindingStatusInvalid
		}
		status = st
		if st == BotChatBindingStatusActive {
			enabled = 1
		} else {
			enabled = 0
		}
	}
	if in.Enabled != nil {
		if *in.Enabled {
			enabled = 1
			if status == "" || status == BotChatBindingStatusDisabled {
				status = BotChatBindingStatusActive
			}
		} else {
			enabled = 0
			status = BotChatBindingStatusDisabled
		}
	}
	if status == "" {
		if enabled == 0 {
			status = BotChatBindingStatusDisabled
		} else {
			status = BotChatBindingStatusActive
		}
	}
	if purpose != BotChatBindingPurposeNotify && triggerMode == BotChatBindingTriggerAlways && chatID != "" {
		if err := s.validateBindingMultiBotGroup(ctx, owner, bot.ID, chatID, threadID); err != nil {
			return store.BotChatBinding{}, err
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
		Status:           status,
		TriggerMode:      triggerMode,
		ReplyPolicy:      replyPolicy,
		ExternalChatName: chatName,
		ExternalChatType: chatType,
		ID:               cur.ID,
		BotID:            bot.ID,
	})
	if err != nil {
		return store.BotChatBinding{}, err
	}
	s.recordChatBindingAudit(ctx, bot, BotAuditEventChatBindingUpdate, BotAssetActorOwner, "api", row, BotAuditOutcomeAllowed, "", map[string]any{
		"binding_id":         row.ID,
		"channel_id":         row.ChannelID,
		"external_chat_id":   row.ExternalChatID,
		"external_thread_id": row.ExternalThreadID,
		"purpose":            row.Purpose,
		"enabled":            row.Enabled != 0,
		"status":             row.Status,
		"trigger_mode":       row.TriggerMode,
		"reply_policy":       row.ReplyPolicy,
		"external_chat_type": row.ExternalChatType,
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

// ListAllMatchingBotChatBindingsForInbound returns every binding (enabled or
// disabled) matching the channel/chat/thread for owner-qualified Bots.
func (s *BotService) ListAllMatchingBotChatBindingsForInbound(ctx context.Context, channelID int64, chatExtID, threadExtID string) ([]store.BotChatBinding, error) {
	if channelID <= 0 {
		return nil, nil
	}
	return s.q.ListAllMatchingBotChatBindingsForInbound(ctx, store.ListMatchingBotChatBindingsForInboundParams{
		ChannelID:   channelID,
		ChatExtID:   strings.TrimSpace(chatExtID),
		ThreadExtID: strings.TrimSpace(threadExtID),
	})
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

// CountBotsBoundToExternalChat returns the number of distinct Bots bound to the
// same external chat/thread across an owner's channels (multi-Bot group signal).
func (s *BotService) CountBotsBoundToExternalChat(ctx context.Context, owner OwnerRef, chatExtID, threadExtID string) (int64, error) {
	chatExtID = strings.TrimSpace(chatExtID)
	if chatExtID == "" {
		return 0, nil
	}
	return s.q.CountDistinctBotsBoundToOwnerChat(ctx, store.CountDistinctBotsBoundToOwnerChatParams{
		OwnerType:   owner.Type,
		OwnerID:     owner.ID,
		ChatExtID:   chatExtID,
		ThreadExtID: strings.TrimSpace(threadExtID),
	})
}

// --- Bot-first pending chat requests -----------------------------------------

type EnsureBotChatRequestInput struct {
	ChannelID     int64
	ChatExtID     string
	ThreadExtID   string
	ChatName      string
	ChatType      string
	SenderExtID   string
	SenderName    string
	SampleMessage string
}

// EnsureBotChatRequest creates or reuses the pending admission request for one
// chat/thread under a channel. The (channel, chat, thread) tuple is unique, so
// repeated inbound messages reuse the same pending row. Returns created=true
// only when a new row was inserted.
func (s *BotService) EnsureBotChatRequest(ctx context.Context, owner OwnerRef, in EnsureBotChatRequestInput) (store.BotChatRequest, bool, error) {
	if _, err := s.validateChatBindingChannel(ctx, owner, in.ChannelID); err != nil {
		return store.BotChatRequest{}, false, err
	}
	chatID := strings.TrimSpace(in.ChatExtID)
	threadID := strings.TrimSpace(in.ThreadExtID)
	existing, err := s.q.GetBotChatRequestByChat(ctx, store.GetBotChatRequestByChatParams{
		ChannelID: in.ChannelID, ExternalChatID: chatID, ExternalThreadID: threadID,
	})
	if err == nil {
		if existing.Status == BotChatRequestStatusPending && existing.SampleMessage == "" && strings.TrimSpace(in.SampleMessage) != "" {
			if updated, uerr := s.q.UpdateBotChatRequestSample(ctx, store.UpdateBotChatRequestSampleParams{
				SampleMessage: strings.TrimSpace(in.SampleMessage),
				SenderExtID:   strings.TrimSpace(in.SenderExtID),
				SenderName:    strings.TrimSpace(in.SenderName),
				ID:            existing.ID,
			}); uerr == nil {
				existing = updated
			}
		}
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return store.BotChatRequest{}, false, err
	}
	row, err := s.q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		ChannelID:        in.ChannelID,
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
		ExternalChatName: strings.TrimSpace(in.ChatName),
		ExternalChatType: normalizeBotChatBindingChatType(in.ChatType),
		SenderExtID:      strings.TrimSpace(in.SenderExtID),
		SenderName:       strings.TrimSpace(in.SenderName),
		SampleMessage:    strings.TrimSpace(in.SampleMessage),
		Status:           BotChatRequestStatusPending,
	})
	if err != nil {
		// A concurrent first message may have inserted the unique row.
		if again, gerr := s.q.GetBotChatRequestByChat(ctx, store.GetBotChatRequestByChatParams{
			ChannelID: in.ChannelID, ExternalChatID: chatID, ExternalThreadID: threadID,
		}); gerr == nil {
			return again, false, nil
		}
		return store.BotChatRequest{}, false, err
	}
	return row, true, nil
}

// ListBotChatRequests lists admission requests visible to owner. With a
// non-zero channelID it lists that channel's requests filtered by status
// (empty = all); otherwise it lists pending requests across the owner's channels.
func (s *BotService) ListBotChatRequests(ctx context.Context, owner OwnerRef, channelID int64, status string) ([]store.BotChatRequest, error) {
	status = strings.TrimSpace(status)
	if status != "" {
		switch status {
		case BotChatRequestStatusPending, BotChatRequestStatusApproved, BotChatRequestStatusDenied, BotChatRequestStatusExpired:
		default:
			return nil, ErrBotChatRequestStatusInvalid
		}
	}
	if channelID > 0 {
		if _, err := s.validateChatBindingChannel(ctx, owner, channelID); err != nil {
			return nil, err
		}
		rows, err := s.q.ListBotChatRequestsByChannel(ctx, channelID)
		if err != nil {
			return nil, err
		}
		if status == "" {
			return rows, nil
		}
		out := make([]store.BotChatRequest, 0, len(rows))
		for _, r := range rows {
			if r.Status == status {
				out = append(out, r)
			}
		}
		return out, nil
	}
	return s.q.ListPendingBotChatRequestsByOwner(ctx, store.ListPendingBotChatRequestsByOwnerParams{
		OwnerType: owner.Type, OwnerID: owner.ID,
	})
}

// SetBotChatRequestStatus transitions an admission request (pending ->
// approved/denied/expired) after verifying owner-scoped visibility.
func (s *BotService) SetBotChatRequestStatus(ctx context.Context, owner OwnerRef, id int64, status string) (store.BotChatRequest, error) {
	status = strings.TrimSpace(status)
	switch status {
	case BotChatRequestStatusPending, BotChatRequestStatusApproved, BotChatRequestStatusDenied, BotChatRequestStatusExpired:
	default:
		return store.BotChatRequest{}, ErrBotChatRequestStatusInvalid
	}
	if _, err := s.q.GetBotChatRequestForOwner(ctx, store.GetBotChatRequestForOwnerParams{
		ID: id, OwnerType: owner.Type, OwnerID: owner.ID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.BotChatRequest{}, ErrBotChatRequestNotFound
		}
		return store.BotChatRequest{}, err
	}
	return s.q.SetBotChatRequestStatus(ctx, store.SetBotChatRequestStatusParams{Status: status, ID: id})
}

func intToString(v int64) string {
	return strconv.FormatInt(v, 10)
}
