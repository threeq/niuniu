package service

import (
	"context"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type botAutomationIMDestination struct {
	channel store.ImBotChannel
	chat    store.ImBotChat
}

// SendBotAutomationIM pushes a Bot automation notification or approval card to
// the owner's IM chats using the existing channel adapters. An explicit chat or
// channel must belong to the owner and be active; otherwise all active chats of
// the owner are targeted. Returns the number of successful pushes.
func (s *IMBotService) SendBotAutomationIM(ctx context.Context, owner OwnerRef, target BotAutomationIMTarget, text string, buttons []imbot.Button) (int, error) {
	if s == nil {
		return 0, ErrBotAutomationIMUnavailable
	}
	if err := normalizeOwner(owner); err != nil {
		return 0, err
	}
	var dests []botAutomationIMDestination
	switch {
	case target.ChatID > 0:
		chat, err := s.q.GetIMBotChat(ctx, target.ChatID)
		if err != nil {
			return 0, ErrBotAutomationNoIMTarget
		}
		if target.ChannelID > 0 && chat.ChannelID != target.ChannelID {
			return 0, ErrBotAutomationNoIMTarget
		}
		ch, err := s.q.GetIMBotChannel(ctx, chat.ChannelID)
		if err != nil {
			return 0, ErrBotAutomationNoIMTarget
		}
		if ch.OwnerType != owner.Type || ch.OwnerID != owner.ID || ch.Status != "active" || chat.Status != "active" {
			return 0, ErrBotAutomationNoIMTarget
		}
		dests = append(dests, botAutomationIMDestination{channel: ch, chat: chat})
	case target.ChannelID > 0:
		ch, err := s.q.GetIMBotChannel(ctx, target.ChannelID)
		if err != nil || ch.OwnerType != owner.Type || ch.OwnerID != owner.ID || ch.Status != "active" {
			return 0, ErrBotAutomationNoIMTarget
		}
		chats, err := s.q.ListIMBotChatsByChannel(ctx, ch.ID)
		if err != nil {
			return 0, err
		}
		for _, chat := range chats {
			if chat.Status == "active" {
				dests = append(dests, botAutomationIMDestination{channel: ch, chat: chat})
			}
		}
	default:
		chats, err := s.q.ListActiveIMBotChatsByOwner(ctx, store.ListActiveIMBotChatsByOwnerParams{
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
		if err != nil {
			return 0, err
		}
		channels := map[int64]store.ImBotChannel{}
		for _, chat := range chats {
			ch, ok := channels[chat.ChannelID]
			if !ok {
				loaded, cerr := s.q.GetIMBotChannel(ctx, chat.ChannelID)
				if cerr != nil || loaded.Status != "active" || loaded.OwnerType != owner.Type || loaded.OwnerID != owner.ID {
					continue
				}
				ch = loaded
				channels[chat.ChannelID] = ch
			}
			dests = append(dests, botAutomationIMDestination{channel: ch, chat: chat})
		}
	}
	if len(dests) == 0 {
		return 0, ErrBotAutomationNoIMTarget
	}
	sent := 0
	var lastErr error
	for _, d := range dests {
		adapter, ok := s.adapters[imbot.ChannelType(d.channel.ChannelType)]
		if !ok {
			lastErr = ErrBotAutomationIMUnavailable
			continue
		}
		cred, err := s.decryptCred(d.channel.ChannelType, d.channel.CredentialEnc)
		if err != nil {
			lastErr = err
			slog.Warn("imbot: automation decrypt failed", "channel", d.channel.ID, "error", err)
			continue
		}
		if err := adapter.Push(ctx, cred, imbot.OutboundMessage{
			ChatExtID: d.chat.ChatExtID,
			Text:      text,
			Buttons:   buttons,
		}); err != nil {
			lastErr = err
			slog.Warn("imbot: automation push failed", "channel", d.channel.ID, "chat", d.chat.ID, "error", err)
			continue
		}
		sent++
	}
	if sent == 0 {
		if lastErr != nil {
			return 0, lastErr
		}
		return 0, ErrBotAutomationNoIMTarget
	}
	return sent, nil
}
