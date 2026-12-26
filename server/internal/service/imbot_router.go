package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot-first inbound routing (task #23): every inbound IM event resolves through
// the channel's Bot chat bindings first (main/task/observe/notify), with the
// legacy project-level im_bot_chats path kept only as a guarded fallback.

const (
	BotRouteReasonMain                = "main_delivered"
	BotRouteReasonTask                = "task_created"
	BotRouteReasonObserve             = "observe_routed"
	BotRouteReasonObservePlaceholder  = "observe_placeholder"
	BotRouteReasonObserveNoHandler    = "observe_no_handler"
	BotRouteReasonMultiBotUnmentioned = "multi_bot_unmentioned"
	BotRouteReasonMultiBotMention     = "multi_bot_mention"
	BotRouteReasonNotifyIgnored       = "notify_ignored"
	BotRouteReasonPendingRequest      = "pending_request"
)

// IMBotInboundOrigin is the source metadata attached to Bot-first inbound
// deliveries. For main-conversation delivery it is encoded as a leading
// `[im_origin:<json>]` line in the content; for task creation it is persisted
// under `metadata.im_origin`. Task #24 uses it to anchor replies.
type IMBotInboundOrigin struct {
	ChannelID   int64  `json:"channel_id"`
	ChannelType string `json:"channel_type,omitempty"`
	BotID       int64  `json:"bot_id,omitempty"`
	BindingID   int64  `json:"binding_id"`
	ChatID      string `json:"chat_id"`
	ThreadID    string `json:"thread_id"`
	MessageID   string `json:"message_id"`
	SenderID    string `json:"sender_id"`
	SenderName  string `json:"sender_name"`
	ReplyPolicy string `json:"reply_policy"`
	Purpose     string `json:"purpose,omitempty"`
	ChatType    string `json:"chat_type,omitempty"`
	IsGroup     bool   `json:"is_group,omitempty"`
	Mentioned   bool   `json:"mentioned,omitempty"`
}

// ObserveInbound is the normalized hand-off from inbound routing to the
// observation pipeline (implemented/attached by task #26).
type ObserveInbound struct {
	Owner       OwnerRef
	BotID       int64
	BindingID   int64
	Purpose     string
	TriggerMode string
	ChannelID   int64
	ChannelType string
	ChatID      string
	ThreadID    string
	MessageID   string
	EventID     string
	ChatName    string
	ChatType    string
	SenderID    string
	SenderName  string
	Text        string
	IsGroup     bool
	Mentioned   bool
	ReplyPolicy string
	Reason      string
	Attachments []imbot.InboundAttachment
}

// ObserveService handles inbound messages routed to the observe pipeline.
// Task #26 wires the concrete implementation via SetObserveService; a nil
// service degrades to a logged/audited placeholder without blocking routing.
type ObserveService interface {
	HandleInbound(ctx context.Context, in ObserveInbound) error
}

func (s *IMBotService) SetObserveService(o ObserveService) { s.observeSvc = o }

// SetChannelOwnerActorID configures the Owner's IM actor identity for a channel
// (comma/whitespace-separated or JSON array). Owner actors are always allowed
// by the fail-closed allowlist.
func (s *IMBotService) SetChannelOwnerActorID(ctx context.Context, owner OwnerRef, channelID int64, ownerActorID string) error {
	if _, err := s.getOwnedChannelByOwner(ctx, owner, channelID); err != nil {
		return err
	}
	return s.q.SetIMBotChannelOwnerActor(ctx, store.SetIMBotChannelOwnerActorParams{
		OwnerActorID: strings.TrimSpace(ownerActorID),
		ID:           channelID,
	})
}

// isBotAuthoredEvent reports whether an inbound event was authored by a Bot /
// app identity. Such events never trigger any Bot (loop prevention).
func isBotAuthoredEvent(ev imbot.InboundEvent) bool {
	if ev.ActorIsBot {
		return true
	}
	actor := strings.TrimSpace(ev.ActorExtID)
	if actor != "" {
		if actor == employeeActorExtID {
			return true
		}
		lower := strings.ToLower(actor)
		if strings.HasPrefix(lower, "bot:") || strings.HasPrefix(lower, "niuniu:") {
			return true
		}
	}
	if ev.Raw != nil {
		for _, k := range []string{"is_bot", "actor_is_bot", "from_bot"} {
			if v, ok := ev.Raw[k]; ok {
				switch b := v.(type) {
				case bool:
					if b {
						return true
					}
				case string:
					if strings.EqualFold(strings.TrimSpace(b), "true") || strings.EqualFold(strings.TrimSpace(b), "1") {
						return true
					}
				case float64:
					if b != 0 {
						return true
					}
				}
			}
		}
		for _, k := range []string{"sender_type", "actor_type"} {
			if v, ok := ev.Raw[k].(string); ok {
				if strings.EqualFold(strings.TrimSpace(v), "bot") || strings.EqualFold(strings.TrimSpace(v), "app") {
					return true
				}
			}
		}
		if v, ok := ev.Raw["message_type"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "bot") {
			return true
		}
	}
	return false
}

func normalizedEventChatType(ev imbot.InboundEvent) string {
	raw := strings.TrimSpace(ev.ChatType)
	if raw != "" {
		switch strings.ToLower(raw) {
		case "group", "group_chat", "groupchat", "g":
			return BotChatBindingChatTypeGroup
		case "dm", "p2p", "private", "direct", "single":
			return BotChatBindingChatTypeP2P
		}
	}
	if ev.IsGroup {
		return BotChatBindingChatTypeGroup
	}
	return BotChatBindingChatTypeP2P
}

func eventIsGroup(ev imbot.InboundEvent) bool {
	return normalizedEventChatType(ev) == BotChatBindingChatTypeGroup
}

func eventChatName(ev imbot.InboundEvent) string {
	if name := strings.TrimSpace(ev.ChatName); name != "" {
		return name
	}
	if ev.Raw != nil {
		for _, k := range []string{"chat_name", "conversation_title", "group_name"} {
			if s, ok := ev.Raw[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func eventSampleMessage(ev imbot.InboundEvent) string {
	text := strings.TrimSpace(ev.Text)
	if text == "" && len(ev.Attachments) > 0 {
		text = attachmentPlaceholder(ev.Attachments)
	}
	if text == "" {
		return ""
	}
	return clipDetail(text, 500)
}

// routeBotFirstInbound runs the Bot-first path. It returns true when the event
// was handled (including denied/ignored/pending) and the caller must not run
// the legacy project-level path. It returns false only when no Bot binding or
// pending request exists and the legacy path is authorized to continue.
func (s *IMBotService) routeBotFirstInbound(ctx context.Context, channel store.ImBotChannel, ev imbot.InboundEvent) bool {
	if s.bots == nil {
		return false // legacy-only wiring (older tests / unconfigured server)
	}
	owner := OwnerRef{Type: channel.OwnerType, ID: channel.OwnerID}

	bindings, err := s.bots.ListAllMatchingBotChatBindingsForInbound(ctx, channel.ID, ev.ChatExtID, ev.ThreadExtID)
	if err != nil {
		slog.Warn("imbot: list bot chat bindings failed", "channel", channel.ID, "error", err)
		return true // fail closed: never fall back to legacy on a lookup error
	}
	if len(bindings) > 0 {
		s.handleBotBindingsInbound(ctx, channel, owner, bindings, ev)
		return true
	}

	isCallback := ev.Kind == "action_callback"
	ownerActorRaw, _ := s.q.GetIMBotChannelOwnerActor(ctx, channel.ID)

	// Pending admission request: no Bot logic until approved.
	if req, rerr := s.q.GetBotChatRequestByChat(ctx, store.GetBotChatRequestByChatParams{
		ChannelID: channel.ID, ExternalChatID: strings.TrimSpace(ev.ChatExtID), ExternalThreadID: strings.TrimSpace(ev.ThreadExtID),
	}); rerr == nil {
		if req.Status == BotChatRequestStatusPending {
			slog.Info("imbot: bot-first pending request awaiting approval",
				"channel_id", channel.ID, "chat", ev.ChatExtID, "thread", ev.ThreadExtID, "request_id", req.ID)
			return true
		}
	} else if !errors.Is(rerr, sql.ErrNoRows) {
		slog.Warn("imbot: load bot chat request failed", "channel", channel.ID, "error", rerr)
		return true
	}

	// Legacy fallback: active project-routed chat, still subject to Owner /
	// allowlist admission. Pending/disabled legacy chats keep legacy handling.
	if chat, cerr := s.q.GetIMBotChatByExt(ctx, store.GetIMBotChatByExtParams{ChannelID: channel.ID, ChatExtID: ev.ChatExtID}); cerr == nil {
		if chat.Status == "active" && chat.ProjectID.Valid {
			isOwner := IMOwnerActorMatch(ownerActorRaw, ev.ActorExtID)
			allowRaw := "[]"
			if raw, aerr := s.q.GetIMBotChatAllowlist(ctx, store.GetIMBotChatAllowlistParams{ChannelID: channel.ID, ChatExtID: ev.ChatExtID}); aerr == nil {
				allowRaw = raw
			}
			if !legacyChatAuthorizesActor(allowRaw, ev.ActorExtID, isOwner) {
				slog.Info("imbot: legacy chat inbound denied by allowlist",
					"channel_id", channel.ID, "chat", ev.ChatExtID, "actor", ev.ActorExtID,
					"owner_match", isOwner, "allowlist_result", "denied")
				s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, botBindingDeniedText)
				return true
			}
			slog.Info("imbot: legacy chat inbound allowed",
				"channel_id", channel.ID, "chat", ev.ChatExtID, "chat_id", chat.ID,
				"owner_match", isOwner, "allowlist_result", "allowed")
			return false
		}
		return false
	} else if !errors.Is(cerr, sql.ErrNoRows) {
		slog.Warn("imbot: load legacy imbot chat failed", "channel", channel.ID, "error", cerr)
		return true
	}

	if isCallback {
		slog.Info("imbot: unbound callback ignored", "channel_id", channel.ID, "chat", ev.ChatExtID)
		return true
	}

	// Unknown chat: create/reuse a pending Bot chat admission request. No Bot
	// logic executes until a human approves it.
	req, created, rerr := s.bots.EnsureBotChatRequest(ctx, owner, EnsureBotChatRequestInput{
		ChannelID:     channel.ID,
		ChatExtID:     ev.ChatExtID,
		ThreadExtID:   ev.ThreadExtID,
		ChatName:      eventChatName(ev),
		ChatType:      normalizedEventChatType(ev),
		SenderExtID:   ev.ActorExtID,
		SenderName:    ev.ActorName,
		SampleMessage: eventSampleMessage(ev),
	})
	if rerr != nil {
		slog.Warn("imbot: create pending chat request failed", "channel", channel.ID, "chat", ev.ChatExtID, "error", rerr)
		return true
	}
	slog.Info("imbot: bot-first pending chat request",
		"channel_id", channel.ID, "chat", ev.ChatExtID, "thread", ev.ThreadExtID,
		"request_id", req.ID, "created", created)
	return true
}

func legacyChatAuthorizesActor(allowlistRaw, actorExtID string, isOwner bool) bool {
	if isOwner {
		return true
	}
	_, entries, err := NormalizeBotChatBindingAllowlist(json.RawMessage(allowlistRaw))
	if err != nil || len(entries) == 0 {
		return false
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

// handleBotBindingsInbound dispatches one inbound event across the bindings
// matched for its channel/chat/thread.
func (s *IMBotService) handleBotBindingsInbound(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bindings []store.BotChatBinding, ev imbot.InboundEvent) {
	ownerActorRaw, _ := s.q.GetIMBotChannelOwnerActor(ctx, channel.ID)
	isOwner := IMOwnerActorMatch(ownerActorRaw, ev.ActorExtID)
	isCallback := ev.Kind == "action_callback"

	if isCallback {
		active := make([]store.BotChatBinding, 0, len(bindings))
		for _, b := range bindings {
			if BotChatBindingIsActive(b) {
				active = append(active, b)
			}
		}
		if len(active) == 0 {
			if bot, err := s.bots.GetBot(ctx, owner, bindings[0].BotID); err == nil {
				s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
					BotAuditOutcomeDenied, "binding disabled", map[string]any{
						"binding_id": bindings[0].ID, "purpose": bindings[0].Purpose, "bot_id": bot.ID,
						"callback_data": truncInbound(ev.CallbackData),
					})
			}
			return
		}
		binding := selectBotChatBinding(active, true)
		bot, err := s.bots.GetBot(ctx, owner, binding.BotID)
		if err != nil {
			return
		}
		s.handleBotBindingCallback(ctx, channel, bot, binding, ev, isOwner)
		return
	}

	active := make([]store.BotChatBinding, 0, len(bindings))
	for _, b := range bindings {
		if BotChatBindingIsActive(b) {
			active = append(active, b)
		}
	}
	if len(active) == 0 {
		slog.Info("imbot: all matching bindings disabled", "channel_id", channel.ID, "chat", ev.ChatExtID, "bindings", len(bindings))
		if bot, err := s.bots.GetBot(ctx, owner, bindings[0].BotID); err == nil {
			s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
				BotAuditOutcomeDenied, "matching binding disabled", map[string]any{
					"binding_id": bindings[0].ID, "purpose": bindings[0].Purpose, "trigger_mode": bindings[0].TriggerMode,
				})
		}
		return
	}

	isGroup := eventIsGroup(ev)
	multiBot := false
	if isGroup && strings.TrimSpace(ev.ChatExtID) != "" {
		if n, cerr := s.bots.CountBotsBoundToExternalChat(ctx, owner, ev.ChatExtID, ev.ThreadExtID); cerr == nil && n > 1 {
			multiBot = true
		}
	}
	if multiBot {
		s.handleMultiBotGroupInbound(ctx, channel, owner, active, ev, isOwner)
		return
	}

	binding := selectBotChatBinding(active, false)
	bot, err := s.bots.GetBot(ctx, owner, binding.BotID)
	if err != nil {
		return
	}
	if !BotChatBindingAuthorizesActor(binding, ev.ActorExtID, isOwner) {
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "actor not in allowlist", map[string]any{
				"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
				"trigger_mode": binding.TriggerMode, "actor_ext_id": ev.ActorExtID,
				"owner_match": isOwner, "allowlist_result": "denied",
			})
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, botBindingDeniedText)
		return
	}

	trigger := mustNormalizeTrigger(binding.TriggerMode, binding.Purpose)
	if binding.Purpose == BotChatBindingPurposeNotify {
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeAllowed, "notify binding ignores inbound", map[string]any{
				"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
				"trigger_mode": binding.TriggerMode, "actor_ext_id": ev.ActorExtID,
				"owner_match": isOwner, "allowlist_result": "allowed",
			})
		slog.Info("imbot: route", "channel_id", channel.ID, "chat", ev.ChatExtID, "bot_id", bot.ID,
			"binding_id", binding.ID, "purpose", binding.Purpose, "trigger", "notify", "outcome", "ignored")
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "该绑定仅用于接收任务通知，不支持对话。")
		return
	}
	if binding.Purpose == BotChatBindingPurposeObserve || trigger == BotChatBindingTriggerObserve {
		s.routeBindingObserve(ctx, channel, owner, bot, binding, ev, ev.Mentioned, BotRouteReasonObserve)
		return
	}
	if trigger == BotChatBindingTriggerMention && !s.bindingMentionSatisfied(channel, bot, binding, ev) {
		// A dedicated observe binding on the same chat still receives the
		// unmentioned chatter even when the primary binding is mention-only.
		routedObserve := false
		for _, ob := range active {
			if ob.Purpose != BotChatBindingPurposeObserve && mustNormalizeTrigger(ob.TriggerMode, ob.Purpose) != BotChatBindingTriggerObserve {
				continue
			}
			obBot, berr := s.bots.GetBot(ctx, owner, ob.BotID)
			if berr != nil {
				continue
			}
			if !BotChatBindingAuthorizesActor(ob, ev.ActorExtID, isOwner) {
				continue
			}
			s.routeBindingObserve(ctx, channel, owner, obBot, ob, ev, false, BotRouteReasonObserve)
			routedObserve = true
		}
		if routedObserve {
			return
		}
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "trigger_mode mention not satisfied", map[string]any{
				"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
				"trigger_mode": binding.TriggerMode, "actor_ext_id": ev.ActorExtID,
				"owner_match": isOwner, "allowlist_result": "allowed", "mentioned": ev.Mentioned,
				"structured_mention": channelSupportsStructuredMention(channel.ChannelType),
				"degraded":           !channelSupportsStructuredMention(channel.ChannelType),
			})
		slog.Info("imbot: route", "channel_id", channel.ID, "chat", ev.ChatExtID, "bot_id", bot.ID,
			"binding_id", binding.ID, "purpose", binding.Purpose, "trigger", trigger, "outcome", "ignored_not_mentioned")
		return
	}
	s.dispatchBotBinding(ctx, channel, owner, bot, binding, ev, trigger, "single_bot")
}

// handleMultiBotGroupInbound enforces multi-Bot group rules: only an explicit
// @mention of this channel's Bot triggers immediate handling; unmentioned
// messages (including messages @-ing another Bot) go to the observe pipeline
// for every participating non-notify Bot instead of triggering main/task.

func (s *IMBotService) handleMultiBotGroupInbound(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, active []store.BotChatBinding, ev imbot.InboundEvent, isOwner bool) {
	// Resolve per-Bot primary bindings (exact thread/chat order preserved,
	// preferring a non-notify binding over a notify-only one on the same chat).
	byBot := make(map[int64]store.BotChatBinding, len(active))
	botOrder := make([]int64, 0, len(active))
	for _, b := range active {
		cur, ok := byBot[b.BotID]
		if !ok {
			byBot[b.BotID] = b
			botOrder = append(botOrder, b.BotID)
			continue
		}
		if cur.Purpose == BotChatBindingPurposeNotify && b.Purpose != BotChatBindingPurposeNotify {
			byBot[b.BotID] = b
		}
	}
	perBot := make([]store.BotChatBinding, 0, len(botOrder))
	for _, id := range botOrder {
		perBot = append(perBot, byBot[id])
	}

	mentionedBinding, mentionedBot := s.multiBotMentionTarget(ctx, channel, owner, perBot, ev)
	if mentionedBinding != nil {
		binding := *mentionedBinding
		bot := mentionedBot
		if !BotChatBindingAuthorizesActor(binding, ev.ActorExtID, isOwner) {
			s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
				BotAuditOutcomeDenied, "actor not in allowlist", map[string]any{
					"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
					"trigger_mode": binding.TriggerMode, "actor_ext_id": ev.ActorExtID,
					"owner_match": isOwner, "allowlist_result": "denied", "multi_bot": true,
				})
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, botBindingDeniedText)
			return
		}
		if binding.Purpose == BotChatBindingPurposeNotify {
			s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
				BotAuditOutcomeAllowed, "notify binding ignores inbound", map[string]any{
					"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
					"multi_bot": true,
				})
			return
		}
		trigger := mustNormalizeTrigger(binding.TriggerMode, binding.Purpose)
		if binding.Purpose == BotChatBindingPurposeObserve || trigger == BotChatBindingTriggerObserve {
			s.routeBindingObserve(ctx, channel, owner, bot, binding, ev, true, BotRouteReasonMultiBotMention)
			return
		}
		// Multi-Bot group always behaves as mention-triggered, even if an old
		// always binding slipped through migration.
		s.dispatchBotBinding(ctx, channel, owner, bot, binding, ev, BotChatBindingTriggerMention, BotRouteReasonMultiBotMention)
		return
	}

	// Not mentioned (or @-ing another Bot): observe only, never immediate.
	if len(perBot) == 0 {
		return
	}
	for _, binding := range perBot {
		if binding.Purpose == BotChatBindingPurposeNotify {
			continue
		}
		bot, err := s.bots.GetBot(ctx, owner, binding.BotID)
		if err != nil {
			continue
		}
		if !BotChatBindingAuthorizesActor(binding, ev.ActorExtID, isOwner) {
			s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
				BotAuditOutcomeDenied, "actor not in allowlist", map[string]any{
					"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
					"trigger_mode": binding.TriggerMode, "actor_ext_id": ev.ActorExtID,
					"owner_match": isOwner, "allowlist_result": "denied", "multi_bot": true,
				})
			continue
		}
		s.routeBindingObserve(ctx, channel, owner, bot, binding, ev, false, BotRouteReasonMultiBotUnmentioned)
	}
}

// multiBotMentionTarget resolves whether this event's @mention targets one of
// the candidate Bots in a multi-Bot group.
func (s *IMBotService) multiBotMentionTarget(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bindings []store.BotChatBinding, ev imbot.InboundEvent) (*store.BotChatBinding, store.Bot) {
	targets := explicitMentionTargets(ev)
	for i := range bindings {
		b := &bindings[i]
		bot, err := s.bots.GetBot(ctx, owner, b.BotID)
		if err != nil {
			continue
		}
		if len(targets) > 0 {
			if mentionTargetsMatchBinding(targets, channel, bot, *b) {
				return b, bot
			}
			continue
		}
		if ev.Mentioned {
			// Adaptor's Mentioned refers to this channel's connected Bot.
			if b.ChannelID == channel.ID {
				return b, bot
			}
			continue
		}
		if bindingTextMentionFallback(channel, bot, ev) {
			return b, bot
		}
	}
	return nil, store.Bot{}
}

func explicitMentionTargets(ev imbot.InboundEvent) []string {
	out := make([]string, 0, len(ev.MentionedBotIDs))
	appendValue := func(v any) {
		switch x := v.(type) {
		case string:
			for _, part := range strings.Split(x, ",") {
				if p := strings.TrimSpace(part); p != "" {
					out = append(out, p)
				}
			}
		case []string:
			for _, s := range x {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		case []any:
			for _, it := range x {
				switch s := it.(type) {
				case string:
					if s = strings.TrimSpace(s); s != "" {
						out = append(out, s)
					}
				case float64:
					out = append(out, strconv.FormatInt(int64(s), 10))
				}
			}
		case float64:
			out = append(out, strconv.FormatInt(int64(x), 10))
		}
	}
	for _, id := range ev.MentionedBotIDs {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	if ev.Raw != nil {
		for _, k := range []string{"mentioned_bot_ids", "mentioned_bots", "mention_bot_ids", "mentioned_bot_id", "mention_bot_id", "mentioned_channel_id"} {
			if v, ok := ev.Raw[k]; ok {
				appendValue(v)
			}
		}
	}
	return out
}

func mentionTargetsMatchBinding(targets []string, channel store.ImBotChannel, bot store.Bot, binding store.BotChatBinding) bool {
	for _, t := range targets {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		lower := strings.ToLower(t)
		if lower == "*" || lower == "all" || lower == "@all" {
			return true
		}
		if t == strconv.FormatInt(binding.BotID, 10) || t == strconv.FormatInt(binding.ChannelID, 10) ||
			t == strconv.FormatInt(channel.ID, 10) {
			return true
		}
		if strings.EqualFold(t, "bot:"+strconv.FormatInt(binding.BotID, 10)) ||
			strings.EqualFold(t, "channel:"+strconv.FormatInt(binding.ChannelID, 10)) ||
			strings.EqualFold(t, "channel:"+strconv.FormatInt(channel.ID, 10)) {
			return true
		}
		if strings.EqualFold(t, bot.Name) || strings.EqualFold(t, channel.Name) {
			return true
		}
	}
	return false
}

// channelSupportsStructuredMention reports whether the channel carries a
// platform-provided mention flag. WeChat has no structured mention; other
// channels degrade to text matching.
func channelSupportsStructuredMention(channelType string) bool {
	switch imbot.ChannelType(channelType) {
	case imbot.ChannelLark, imbot.ChannelTelegram, imbot.ChannelDingTalk, imbot.ChannelWework:
		return true
	default:
		return false
	}
}

// bindingMentionSatisfied applies trigger_mode=mention: DMs are always
// addressed; structured channels require ev.Mentioned (or explicit target ids);
// non-structured channels (WeChat) use a text-match fallback and otherwise
// degrade to "not mentioned" (no immediate trigger; observe still applies).
func (s *IMBotService) bindingMentionSatisfied(channel store.ImBotChannel, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent) bool {
	if !eventIsGroup(ev) {
		return true // DM has no @ syntax; addressed by definition
	}
	if targets := explicitMentionTargets(ev); len(targets) > 0 {
		return mentionTargetsMatchBinding(targets, channel, bot, binding)
	}
	if ev.Mentioned {
		return true
	}
	if !channelSupportsStructuredMention(channel.ChannelType) {
		return bindingTextMentionFallback(channel, bot, ev)
	}
	return false
}

func bindingTextMentionFallback(channel store.ImBotChannel, bot store.Bot, ev imbot.InboundEvent) bool {
	if !eventIsGroup(ev) {
		return true
	}
	if channelSupportsStructuredMention(channel.ChannelType) {
		return false
	}
	return textMentionsBot(ev.Text, bot.Name, channel.Name)
}

// textMentionsBot matches a leading "@name" token against the Bot or channel
// display name (case-insensitive) for channels without structured mentions.
func textMentionsBot(text string, names ...string) bool {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "@") {
		return false
	}
	body := t[1:]
	token := body
	if i := strings.IndexAny(body, " \t\r\n,，:：;；!！?？"); i >= 0 {
		token = body[:i]
	}
	token = strings.ToLower(strings.TrimSpace(token))
	if token == "" {
		return false
	}
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(n), "@")))
		if n == "" {
			continue
		}
		if token == n || strings.HasPrefix(n, token) || strings.HasPrefix(token, n) {
			return true
		}
	}
	return false
}

func buildIMBotOrigin(channel store.ImBotChannel, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, mentioned bool) IMBotInboundOrigin {
	replyPolicy := binding.ReplyPolicy
	if rp, err := normalizeBotChatBindingReplyPolicy(replyPolicy); err == nil {
		replyPolicy = rp
	} else {
		replyPolicy = BotChatBindingReplyFinalOnly
	}
	return IMBotInboundOrigin{
		ChannelID:   channel.ID,
		ChannelType: channel.ChannelType,
		BotID:       bot.ID,
		BindingID:   binding.ID,
		ChatID:      ev.ChatExtID,
		ThreadID:    ev.ThreadExtID,
		MessageID:   ev.MessageExtID,
		SenderID:    ev.ActorExtID,
		SenderName:  ev.ActorName,
		ReplyPolicy: replyPolicy,
		Purpose:     binding.Purpose,
		ChatType:    normalizedEventChatType(ev),
		IsGroup:     eventIsGroup(ev),
		Mentioned:   mentioned,
	}
}

func imOriginContentPrefix(origin IMBotInboundOrigin) string {
	payload := map[string]any{
		"channel_id":   origin.ChannelID,
		"bot_id":       origin.BotID,
		"binding_id":   origin.BindingID,
		"chat_id":      origin.ChatID,
		"thread_id":    origin.ThreadID,
		"message_id":   origin.MessageID,
		"sender_id":    origin.SenderID,
		"sender_name":  origin.SenderName,
		"reply_policy": origin.ReplyPolicy,
		"purpose":      origin.Purpose,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return "[im_origin:" + string(b) + "]\n"
}

func (s *IMBotService) dispatchBotBinding(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, trigger, reason string) {
	text := strings.TrimSpace(ev.Text)
	if text == "" && len(ev.Attachments) == 0 {
		return
	}
	if text == "" {
		text = attachmentPlaceholder(ev.Attachments)
	}
	switch binding.Purpose {
	case BotChatBindingPurposeMain:
		s.handleBotBindingMain(ctx, channel, owner, bot, binding, ev, text, trigger, reason)
	case BotChatBindingPurposeTask:
		s.handleBotBindingTask(ctx, channel, owner, bot, binding, ev, text, trigger, reason)
	case BotChatBindingPurposeObserve:
		s.routeBindingObserve(ctx, channel, owner, bot, binding, ev, ev.Mentioned, BotRouteReasonObserve)
	case BotChatBindingPurposeNotify:
		slog.Info("imbot: route", "channel_id", channel.ID, "chat", ev.ChatExtID, "bot_id", bot.ID,
			"binding_id", binding.ID, "purpose", binding.Purpose, "trigger", trigger, "outcome", "ignored")
	}
}

// routeBindingObserve hands an inbound message to the observation pipeline
// (task #26). When no ObserveService is wired it degrades to a logged/audited
// placeholder so routing stays non-blocking.
func (s *IMBotService) routeBindingObserve(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, mentioned bool, reason string) {
	text := strings.TrimSpace(ev.Text)
	if text == "" && len(ev.Attachments) == 0 {
		return
	}
	if text == "" {
		text = attachmentPlaceholder(ev.Attachments)
	}
	trigger := mustNormalizeTrigger(binding.TriggerMode, binding.Purpose)
	origin := buildIMBotOrigin(channel, bot, binding, ev, mentioned)
	in := ObserveInbound{
		Owner:       owner,
		BotID:       bot.ID,
		BindingID:   binding.ID,
		Purpose:     binding.Purpose,
		TriggerMode: trigger,
		ChannelID:   channel.ID,
		ChannelType: channel.ChannelType,
		ChatID:      ev.ChatExtID,
		ThreadID:    ev.ThreadExtID,
		MessageID:   ev.MessageExtID,
		EventID:     ev.EventID,
		ChatName:    eventChatName(ev),
		ChatType:    normalizedEventChatType(ev),
		SenderID:    ev.ActorExtID,
		SenderName:  ev.ActorName,
		Text:        text,
		IsGroup:     eventIsGroup(ev),
		Mentioned:   mentioned,
		ReplyPolicy: origin.ReplyPolicy,
		Reason:      reason,
		Attachments: ev.Attachments,
	}
	status := "routed"
	auditReason := "routed to observe pipeline"
	if s.observeSvc == nil {
		// Production path: use the Bot observe pipeline (task #26).
		s.handleBotObserveBindingInbound(ctx, channel, owner, ev, binding, text)
		status = "handled"
		auditReason = "routed to bot observe pipeline"
	} else if err := s.observeSvc.HandleInbound(ctx, in); err != nil {
		slog.Warn("imbot: observe handler failed", "channel_id", channel.ID, "bot_id", bot.ID, "binding_id", binding.ID, "error", err)
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "observe handler failed", map[string]any{
				"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
				"trigger_mode": trigger, "reason": reason, "error": err.Error(),
			})
		return
	}
	slog.Info("imbot: observe route",
		"channel_id", channel.ID, "channel_type", channel.ChannelType, "chat", ev.ChatExtID,
		"thread", ev.ThreadExtID, "bot_id", bot.ID, "binding_id", binding.ID,
		"purpose", binding.Purpose, "trigger", trigger, "mentioned", mentioned,
		"structured_mention", channelSupportsStructuredMention(channel.ChannelType),
		"handler", s.observeSvc != nil, "reason", reason)
	s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
		BotAuditOutcomeAllowed, auditReason, map[string]any{
			"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
			"trigger_mode": trigger, "mentioned": mentioned, "reply_policy": origin.ReplyPolicy,
			"reason": reason, "observe_status": status,
			"structured_mention": channelSupportsStructuredMention(channel.ChannelType),
		})
}
