package service

import (
	"context"
	"database/sql"
	"errors"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// LegacyIMBotChatBinding is the Bot-first view of a legacy project-level
// im_bot_chats row, for compatible routing while the legacy table is drained.
type LegacyIMBotChatBinding struct {
	ChatID           int64    `json:"chat_id"`
	ChannelID        int64    `json:"channel_id"`
	ProjectID        *int64   `json:"project_id"`
	ChatExtID        string   `json:"chat_ext_id"`
	ChatName         string   `json:"chat_name"`
	LegacyStatus     string   `json:"legacy_status"`
	Purpose          string   `json:"purpose"`
	TriggerMode      string   `json:"trigger_mode"`
	ReplyPolicy      string   `json:"reply_policy"`
	DefaultProjectID *int64   `json:"default_project_id"`
	Allowlist        []string `json:"allowlist"`
	ExternalChatType string   `json:"external_chat_type"`
}

// MapLegacyIMBotChatToBinding maps a legacy im_bot_chats row to its Bot-first
// binding equivalent: observe agent_mode or an observe/auto legacy intake_mode
// becomes purpose/trigger_mode observe, otherwise task/mention; the legacy
// project becomes default_project_id.
func MapLegacyIMBotChatToBinding(chat store.ImBotChat) LegacyIMBotChatBinding {
	purpose := BotChatBindingPurposeTask
	triggerMode := BotChatBindingTriggerMention
	intakeMode := normalizeIntakeMode(chat.IntakeMode)
	if normalizeAgentMode(chat.AgentMode) == "observe" || intakeMode == IntakeModeObserve || intakeMode == IntakeModeAuto {
		purpose = BotChatBindingPurposeObserve
		triggerMode = BotChatBindingTriggerObserve
	}
	return LegacyIMBotChatBinding{
		ChatID:           chat.ID,
		ChannelID:        chat.ChannelID,
		ProjectID:        nullInt64Ptr(chat.ProjectID),
		ChatExtID:        chat.ChatExtID,
		ChatName:         chat.ChatName,
		LegacyStatus:     chat.Status,
		Purpose:          purpose,
		TriggerMode:      triggerMode,
		ReplyPolicy:      BotChatBindingReplyFinalOnly,
		DefaultProjectID: nullInt64Ptr(chat.ProjectID),
		Allowlist:        []string{},
		ExternalChatType: BotChatBindingChatTypeGroup,
	}
}

// GetLegacyIMBotChatBindingMapping reads a legacy im_bot_chats row by
// channel + external chat id and returns its Bot-first mapping. Returns
// ErrIMBotNotFound when absent.
func (s *IMBotService) GetLegacyIMBotChatBindingMapping(ctx context.Context, channelID int64, chatExtID string) (*LegacyIMBotChatBinding, error) {
	if channelID <= 0 || chatExtID == "" {
		return nil, ErrIMBotNotFound
	}
	chat, err := s.q.GetIMBotChatByExt(ctx, store.GetIMBotChatByExtParams{
		ChannelID: channelID, ChatExtID: chatExtID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrIMBotNotFound
		}
		return nil, err
	}
	m := MapLegacyIMBotChatToBinding(chat)
	return &m, nil
}

// ListLegacyIMBotChatBindingMappings returns the Bot-first mappings of every
// legacy im_bot_chats row under a channel.
func (s *IMBotService) ListLegacyIMBotChatBindingMappings(ctx context.Context, channelID int64) ([]LegacyIMBotChatBinding, error) {
	if channelID <= 0 {
		return nil, nil
	}
	rows, err := s.q.ListIMBotChatsByChannel(ctx, channelID)
	if err != nil {
		return nil, err
	}
	out := make([]LegacyIMBotChatBinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, MapLegacyIMBotChatToBinding(r))
	}
	return out, nil
}
