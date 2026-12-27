package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type botAutomationIMDestination struct {
	channel     store.ImBotChannel
	chatExtID   string
	threadExtID string
	bindingID   int64
}

// ownerBotChatDestinations resolves the owner's enabled active Bot chat
// bindings into concrete push targets. Explicit ChatID/ChannelID filters match
// binding id / channel id; cross-owner or disabled channels are never included.
func (s *IMBotService) ownerBotChatDestinations(ctx context.Context, owner OwnerRef, target BotAutomationIMTarget) ([]botAutomationIMDestination, error) {
	if s == nil || s.q == nil {
		return nil, ErrBotAutomationIMUnavailable
	}
	bots, err := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	channels := map[int64]store.ImBotChannel{}
	seen := map[string]bool{}
	var out []botAutomationIMDestination
	for _, bot := range bots {
		if bot.Status == "archived" {
			continue
		}
		bindings, berr := s.q.ListEnabledBotChatBindingsByBotForOwner(ctx, store.ListEnabledBotChatBindingsByBotForOwnerParams{
			BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
		})
		if berr != nil {
			return nil, berr
		}
		for _, b := range bindings {
			if !BotChatBindingIsActive(b) || strings.TrimSpace(b.ExternalChatID) == "" {
				continue
			}
			if target.ChatID > 0 && b.ID != target.ChatID {
				continue
			}
			if target.ChannelID > 0 && b.ChannelID != target.ChannelID {
				continue
			}
			ch, ok := channels[b.ChannelID]
			if !ok {
				loaded, cerr := s.q.GetIMBotChannel(ctx, b.ChannelID)
				if cerr != nil || loaded.OwnerType != owner.Type || loaded.OwnerID != owner.ID || loaded.Status != "active" {
					continue
				}
				ch = loaded
				channels[b.ChannelID] = ch
			}
			key := fmt.Sprintf("%d|%s|%s", ch.ID, b.ExternalChatID, b.ExternalThreadID)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, botAutomationIMDestination{
				channel: ch, chatExtID: b.ExternalChatID, threadExtID: b.ExternalThreadID, bindingID: b.ID,
			})
		}
	}
	return out, nil
}

// SendBotAutomationIM pushes a Bot automation notification or approval card to
// the owner's enabled active Bot chat bindings using the existing channel
// adapters. An explicit binding or channel narrows delivery; otherwise all
// enabled bindings of the owner's non-archived Bots are targeted. Returns the
// number of successful pushes.
func (s *IMBotService) SendBotAutomationIM(ctx context.Context, owner OwnerRef, target BotAutomationIMTarget, text string, buttons []imbot.Button) (int, error) {
	if s == nil {
		return 0, ErrBotAutomationIMUnavailable
	}
	if err := normalizeOwner(owner); err != nil {
		return 0, err
	}
	dests, err := s.ownerBotChatDestinations(ctx, owner, target)
	if err != nil {
		return 0, err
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
			ChatExtID:   d.chatExtID,
			ThreadExtID: d.threadExtID,
			Text:        text,
			Buttons:     buttons,
		}); err != nil {
			lastErr = err
			slog.Warn("imbot: automation push failed", "channel", d.channel.ID, "chat", d.chatExtID, "binding", d.bindingID, "error", err)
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

// NotifyOwnerText pushes a plain-text alert to every enabled active Bot chat
// binding of the owner -- e.g. an integration-source health alert (#744: source
// auto-disabled or upstream contract drifted). Best-effort by design: a missing
// channel, an unpaired chat, or a push failure is logged and skipped, never
// returned, so a notification problem can never break the caller's probe sweep.
func (s *IMBotService) NotifyOwnerText(ctx context.Context, owner OwnerRef, text string) {
	dests, err := s.ownerBotChatDestinations(ctx, owner, BotAutomationIMTarget{})
	if err != nil {
		slog.Warn("imbot: list bot chat bindings for owner notify failed", "owner_type", owner.Type, "owner_id", owner.ID, "error", err)
		return
	}
	for _, d := range dests {
		s.pushText(ctx, d.channel, d.chatExtID, d.threadExtID, text)
	}
}
