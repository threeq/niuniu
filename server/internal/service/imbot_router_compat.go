package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotChatRequestStatusPending  = "pending"
	BotChatRequestStatusApproved = "approved"
	BotChatRequestStatusDenied   = "rejected"
	BotChatRequestStatusExpired  = "expired"
)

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

// BotChatBindingAuthorizesActor applies the fail-closed allowlist policy: the
// Owner is always allowed; any other actor must be explicitly listed. An empty
// or malformed allowlist admits only the Owner.
func BotChatBindingAuthorizesActor(binding store.BotChatBinding, actorExtID string, isOwner bool) bool {
	if isOwner {
		return true
	}
	if ownerActor := strings.TrimSpace(binding.OwnerActorID); ownerActor != "" && strings.TrimSpace(actorExtID) == ownerActor {
		return true
	}
	_, entries, err := NormalizeBotChatBindingAllowlist(json.RawMessage(binding.Allowlist))
	if err != nil {
		return false
	}
	if len(entries) == 0 {
		return false
	}
	actor := strings.TrimSpace(actorExtID)
	if actor == "" {
		return false
	}
	for _, e := range entries {
		if e == actor {
			return true
		}
	}
	return false
}

func mustNormalizeTrigger(raw, purpose string) string {
	t, err := normalizeBotChatBindingTriggerMode(raw, purpose)
	if err != nil {
		return BotChatBindingTriggerMention
	}
	return t
}

// ListAllMatchingBotChatBindingsForInbound returns every binding (enabled or
// disabled) matching the channel/chat/thread for owner-qualified Bots.
func (s *BotService) ListAllMatchingBotChatBindingsForInbound(ctx context.Context, channelID int64, chatExtID, threadExtID string) ([]store.BotChatBinding, error) {
	if channelID <= 0 {
		return nil, nil
	}
	return s.q.ListAllMatchingBotChatBindingsForInbound(ctx, store.ListAllMatchingBotChatBindingsForInboundParams{
		ChannelID:   channelID,
		ChatExtID:   strings.TrimSpace(chatExtID),
		ThreadExtID: strings.TrimSpace(threadExtID),
	})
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

// EnsureBotChatRequestInput carries the fields used to create/reuse a pending
// admission request from inbound routing.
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
// chat/thread under a channel. Repeated inbound messages reuse the same pending
// row. Returns created=true only when a new row was inserted.
func (s *BotService) EnsureBotChatRequest(ctx context.Context, owner OwnerRef, in EnsureBotChatRequestInput) (store.BotChatRequest, bool, error) {
	if _, err := s.validateChatBindingChannel(ctx, owner, in.ChannelID); err != nil {
		return store.BotChatRequest{}, false, err
	}
	chatID := strings.TrimSpace(in.ChatExtID)
	threadID := strings.TrimSpace(in.ThreadExtID)
	existing, err := s.q.GetBotChatRequestByChat(ctx, store.GetBotChatRequestByChatParams{
		ChannelID:        in.ChannelID,
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
	})
	created := false
	if err == nil {
		if existing.OwnerType != owner.Type || existing.OwnerID != owner.ID {
			return store.BotChatRequest{}, false, ErrBotOwnerMismatch
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		created = true
	} else {
		return store.BotChatRequest{}, false, err
	}
	row, rerr := s.RecordBotChatRequest(ctx, owner, CreateBotChatRequestInput{
		ChannelID:        in.ChannelID,
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
		ChatName:         strings.TrimSpace(in.ChatName),
		ChatType:         in.ChatType,
		ActorExtID:       strings.TrimSpace(in.SenderExtID),
		SampleMessage:    strings.TrimSpace(in.SampleMessage),
	})
	if rerr != nil {
		return store.BotChatRequest{}, false, rerr
	}
	return row, created, nil
}

// SetBotChatRequestStatus transitions an admission request after verifying
// owner-scoped visibility.
func (s *BotService) SetBotChatRequestStatus(ctx context.Context, owner OwnerRef, id int64, status string) (store.BotChatRequest, error) {
	status = strings.TrimSpace(status)
	switch status {
	case BotChatRequestStatusPending, BotChatRequestStatusApproved, "rejected", BotChatRequestStatusExpired:
	default:
		return store.BotChatRequest{}, ErrBotChatRequestStatusInvalid
	}
	if _, err := s.GetBotChatRequest(ctx, owner, id); err != nil {
		return store.BotChatRequest{}, err
	}
	row, err := s.q.UpdateBotChatRequestStatus(ctx, store.UpdateBotChatRequestStatusParams{
		Status: status,
		ID:     id,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotChatRequest{}, ErrBotChatRequestNotFound
	}
	return row, err
}
