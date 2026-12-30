package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot observe mode inbound integration (IM convergence task #26).

var ErrChannelCapabilityUnsupported = errors.New("channel platform does not support receiving all group messages")

const (
	botObserveOutboundEchoTTL    = 10 * time.Minute
	botObserveOutboundEchoMax    = 4096
	botObserveProactivePrefixFmt = "🐂 %s（主动）：\n\n"
)

type botObserveRateState struct {
	hourStart     time.Time
	hourCount     int
	hourTokens    int
	dayStart      time.Time
	dayCost       float64
	lastResponded time.Time
}

type botObserveBotHopState struct {
	windowStart time.Time
	count       int
}

func observeStateKey(botID, bindingID int64) string {
	return fmt.Sprintf("%d:%d", botID, bindingID)
}

func (s *IMBotService) observeNow() time.Time {
	if s.observeNowFn != nil {
		return s.observeNowFn()
	}
	return time.Now()
}

// --- channel capability -------------------------------------------------------

// GetChannelGroupMessageCapability returns the effective capability for an
// owner-qualified channel.
func (s *IMBotService) GetChannelGroupMessageCapability(ctx context.Context, owner OwnerRef, channelID int64) (imbot.GroupMessageCapability, error) {
	if err := normalizeOwner(owner); err != nil {
		return imbot.GroupMessageCapability{}, err
	}
	ch, err := s.getOwnedChannelByOwner(ctx, owner, channelID)
	if err != nil {
		return imbot.GroupMessageCapability{}, err
	}
	return s.ChannelGroupMessageCapability(ctx, ch), nil
}

func (s *IMBotService) channelReceiveAllGroupMessages(ctx context.Context, channelID int64) bool {
	if s.db == nil {
		return false
	}
	var flag int64
	err := s.db.QueryRowContext(ctx,
		`SELECT receive_all_group_messages FROM im_bot_channel_capabilities WHERE channel_id = ?`, channelID).Scan(&flag)
	return err == nil && flag != 0
}

// ChannelGroupMessageCapability resolves the effective group-message delivery
// capability for a channel: static platform capability (optionally refined by
// an adapter probe) combined with the explicit per-channel operator override.
// A platform that cannot deliver non-mention group messages never reports
// support, even if an override row exists.
func (s *IMBotService) ChannelGroupMessageCapability(ctx context.Context, channel store.ImBotChannel) imbot.GroupMessageCapability {
	base := imbot.DefaultGroupMessageCapability(imbot.ChannelType(channel.ChannelType))
	if adapter, ok := s.adapters[imbot.ChannelType(channel.ChannelType)]; ok {
		if provider, ok := adapter.(imbot.GroupMessageCapabilityProvider); ok {
			if cred, err := s.decryptCred(channel.ChannelType, channel.CredentialEnc); err == nil {
				probed := provider.GroupMessageCapability(ctx, cred)
				if !probed.PlatformSupported {
					base.PlatformSupported = false
					if probed.Reason != "" {
						base.Reason = probed.Reason
					}
				} else {
					if probed.RequiresPermission != "" {
						base.RequiresPermission = probed.RequiresPermission
					}
					base.PlatformSupported = true
				}
			}
		}
	}
	if !base.PlatformSupported {
		base.ReceiveAllGroupMessages = false
		if base.Reason == "" {
			base.Reason = "platform_unsupported"
		}
		return base
	}
	if s.channelReceiveAllGroupMessages(ctx, channel.ID) {
		base.ReceiveAllGroupMessages = true
		base.Reason = ""
		return base
	}
	base.ReceiveAllGroupMessages = false
	if base.Reason == "" {
		base.Reason = "channel_not_configured_for_all_group_messages"
	}
	return base
}

// SetChannelReceiveAllGroupMessages sets the per-channel operator override for
// receiving non-mention group messages. Owner-qualified. Enabling it on a
// platform that cannot support full group delivery is rejected (no fake
// support).
func (s *IMBotService) SetChannelReceiveAllGroupMessages(ctx context.Context, owner OwnerRef, channelID int64, receive bool) error {
	if err := normalizeOwner(owner); err != nil {
		return err
	}
	if s.db == nil {
		return errors.New("imbot: database unavailable")
	}
	ch, err := s.q.GetIMBotChannel(ctx, channelID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIMBotNotFound
	}
	if err != nil {
		return err
	}
	if ch.OwnerType != owner.Type || ch.OwnerID != owner.ID {
		return ErrBotOwnerMismatch
	}
	if receive && !imbot.DefaultGroupMessageCapability(imbot.ChannelType(ch.ChannelType)).PlatformSupported {
		return ErrChannelCapabilityUnsupported
	}
	if receive {
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO im_bot_channel_capabilities (channel_id, receive_all_group_messages) VALUES (?, 1)
			 ON CONFLICT(channel_id) DO UPDATE SET receive_all_group_messages = 1, updated_at = CURRENT_TIMESTAMP`,
			channelID)
	} else {
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO im_bot_channel_capabilities (channel_id, receive_all_group_messages) VALUES (?, 0)
			 ON CONFLICT(channel_id) DO UPDATE SET receive_all_group_messages = 0, updated_at = CURRENT_TIMESTAMP`,
			channelID)
	}
	return err
}

// --- inbound observe handling -------------------------------------------------

func (s *IMBotService) handleBotObserveBindingInbound(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, ev imbot.InboundEvent, binding store.BotChatBinding, text string) {
	if s.bots == nil {
		return
	}
	bot, err := s.bots.GetBot(ctx, owner, binding.BotID)
	if err != nil {
		return
	}
	sourceRef := botBindingSourceRef(channel.ID, ev)
	details := map[string]any{
		"binding_id":   binding.ID,
		"purpose":      binding.Purpose,
		"channel_id":   channel.ID,
		"actor_ext_id": ev.ActorExtID,
		"is_group":     ev.IsGroup,
		"mentioned":    ev.Mentioned,
	}
	ownerActorRaw, _ := s.q.GetIMBotChannelOwnerActor(ctx, channel.ID)
	isOwner := IMOwnerActorMatch(ownerActorRaw, ev.ActorExtID)
	if !BotChatBindingAuthorizesActor(binding, ev.ActorExtID, isOwner) {
		s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeDenied, "actor_not_allowed", details)
		return
	}
	cfg, cerr := s.bots.GetBotObserveConfig(ctx, owner, bot.ID, binding.ID)
	if cerr != nil {
		slog.Warn("imbot: load bot observe config failed", "bot", bot.ID, "binding", binding.ID, "error", cerr)
		cfg = DefaultBotObserveConfig()
	}
	cfg = EffectiveBotObserveConfig(cfg)

	origin := BotObserveOriginUser
	if s.isBotOriginatedInbound(channel.ID, ev, text) {
		origin = BotObserveOriginBot
		if !cfg.AllowBotMessages || cfg.MaxBotHops <= 0 {
			details["origin"] = origin
			s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
				BotAuditOutcomeDenied, "bot_message_blocked", details)
			return
		}
		if !s.claimBotObserveHop(bot.ID, binding.ID, cfg) {
			details["origin"] = origin
			s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
				BotAuditOutcomeDenied, "bot_hop_or_cooldown_exceeded", details)
			return
		}
	}

	addressed := s.observeAddressed(bot, ev, text)
	if addressed {
		s.handleBotObserveAddressed(ctx, channel, owner, bot, binding, cfg, ev, text, sourceRef, origin, details)
		return
	}

	// Ambient group message: only observe when the platform + channel actually
	// deliver non-mention group messages. Otherwise degrade to mention-only.
	capability := s.ChannelGroupMessageCapability(ctx, channel)
	if !ev.IsGroup {
		// Defensive: a non-group chat is always addressed (handled above).
		return
	}
	if !capability.ReceiveAllGroupMessages {
		details["capability_reason"] = capability.Reason
		details["platform_supported"] = capability.PlatformSupported
		s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeDenied, "channel_cannot_receive_all_group_messages", details)
		return
	}

	observedText := text
	if observedText == "" {
		observedText = attachmentPlaceholder(ev.Attachments)
	}
	msg, duplicate, rerr := s.bots.RecordBotObserveMessage(ctx, RecordBotObserveMessageInput{
		Owner:            owner,
		BotID:            bot.ID,
		BindingID:        binding.ID,
		ChannelID:        channel.ID,
		ExternalChatID:   ev.ChatExtID,
		ExternalThreadID: ev.ThreadExtID,
		EventKey:         observeEventKey(ev),
		MessageExtID:     ev.MessageExtID,
		ActorExtID:       ev.ActorExtID,
		ActorName:        ev.ActorName,
		Text:             observedText,
		Attachments:      encodeObservedAttachments(ev.Attachments),
		Mentioned:        ev.Mentioned,
		Addressed:        false,
		Origin:           origin,
		ObservedAt:       triggerTime(ev),
		MaxMessages:      cfg.MaxMessages,
		RetentionHours:   cfg.RetentionHours,
	})
	if rerr != nil {
		slog.Warn("imbot: record bot observe message failed", "bot", bot.ID, "binding", binding.ID, "error", rerr)
		return
	}
	if duplicate {
		details["duplicate"] = true
		s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeAllowed, "duplicate_observation", details)
		return
	}
	details["message_id"] = msg.ID
	details["origin"] = origin
	s.auditBotBinding(ctx, bot, BotAuditEventObserveObserved, BotAssetActorExternal, "im", sourceRef,
		BotAuditOutcomeAllowed, "observed", details)

	// Automations are an explicit opt-in path: publish the IM message event so
	// the Bot automation engine evaluates its own triggers/limits/audit.
	if s.eventBus != nil {
		payload := map[string]any{
			"channel_id":     channel.ID,
			"channel_type":   channel.ChannelType,
			"chat_ext_id":    ev.ChatExtID,
			"thread_ext_id":  ev.ThreadExtID,
			"kind":           ev.Kind,
			"observe":        true,
			"bot_id":         bot.ID,
			"binding_id":     binding.ID,
			"observe_msg_id": msg.ID,
		}
		projectID := int64(0)
		if binding.DefaultProjectID.Valid {
			projectID = binding.DefaultProjectID.Int64
		} else if bot.DefaultProjectID.Valid {
			projectID = bot.DefaultProjectID.Int64
		}
		s.eventBus.Publish(event.NewAutomationEvent(event.EventIMMessageReceived, &event.AutomationEventData{
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
			ProjectID: projectID,
			SourceRef: fmt.Sprintf("im:observe:%d:%d:%s", bot.ID, channel.ID, observeEventKey(ev)),
			Payload:   payload,
		}))
	}

	s.evaluateBotObserveProactive(ctx, channel, owner, bot, binding, cfg, ev, msg, sourceRef, details)
}

func observeEventKey(ev imbot.InboundEvent) string {
	if k := strings.TrimSpace(ev.EventID); k != "" {
		return k
	}
	if k := strings.TrimSpace(ev.MessageExtID); k != "" {
		return k
	}
	return ""
}

// observeAddressed reports whether an inbound message is aimed at this Bot:
// a DM, a platform @-mention, an explicit leading command (#/), or a leading
// "@BotName" fallback for platforms without mention metadata.
func (s *IMBotService) observeAddressed(bot store.Bot, ev imbot.InboundEvent, text string) bool {
	if !ev.IsGroup {
		return true
	}
	if ev.Mentioned {
		return true
	}
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "/") || strings.HasPrefix(t, "#") {
		return true
	}
	name := strings.TrimSpace(bot.Name)
	if name != "" {
		lower := strings.ToLower(t)
		lowerName := strings.ToLower(strings.TrimPrefix(name, "@"))
		if strings.HasPrefix(lower, "@"+lowerName) || strings.HasPrefix(lower, lowerName+" ") || strings.HasPrefix(lower, lowerName+"：") || strings.HasPrefix(lower, lowerName+":") {
			return true
		}
	}
	return false
}

func (s *IMBotService) handleBotObserveAddressed(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, cfg BotObserveConfig, ev imbot.InboundEvent, text, sourceRef, origin string, details map[string]any) {
	msg, duplicate, rerr := s.bots.RecordBotObserveMessage(ctx, RecordBotObserveMessageInput{
		Owner:            owner,
		BotID:            bot.ID,
		BindingID:        binding.ID,
		ChannelID:        channel.ID,
		ExternalChatID:   ev.ChatExtID,
		ExternalThreadID: ev.ThreadExtID,
		EventKey:         observeEventKey(ev),
		MessageExtID:     ev.MessageExtID,
		ActorExtID:       ev.ActorExtID,
		ActorName:        ev.ActorName,
		Text:             text,
		Attachments:      encodeObservedAttachments(ev.Attachments),
		Mentioned:        ev.Mentioned,
		Addressed:        true,
		Origin:           origin,
		ObservedAt:       triggerTime(ev),
		MaxMessages:      cfg.MaxMessages,
		RetentionHours:   cfg.RetentionHours,
	})
	if rerr != nil {
		slog.Warn("imbot: record addressed observe message failed", "bot", bot.ID, "binding", binding.ID, "error", rerr)
	} else if duplicate {
		// A redelivered addressed message was already handled; don't respond twice.
		details["duplicate"] = true
		s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeAllowed, "duplicate_observation", details)
		return
	} else {
		details["message_id"] = msg.ID
	}
	s.auditBotBinding(ctx, bot, BotAuditEventObserveObserved, BotAssetActorExternal, "im", sourceRef,
		BotAuditOutcomeAllowed, "addressed", details)

	fail := func(reason string) {
		if msg.ID > 0 {
			_ = s.bots.UpdateBotObserveMessageOutcome(ctx, owner, bot.ID, msg.ID, BotObserveOutcomeIgnored, reason)
		}
		s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeDenied, reason, details)
	}

	if cfg.RespondMode == BotObserveRespondModeReply {
		_, ws, err := s.bots.OpenMainWorkspace(ctx, owner, bot.ID)
		if err != nil {
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "Bot 主对话暂时不可用，请稍后再试。")
			fail("main_workspace_unavailable")
			return
		}
		if err := s.deliverToWorkspace(ctx, channel, ev, ws.ID, text); err != nil {
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "消息投递到主对话失败，请稍后再试。")
			fail("main_delivery_failed")
			return
		}
		details["respond_mode"] = BotObserveRespondModeReply
		details["workspace_id"] = ws.ID
		if msg.ID > 0 {
			_ = s.bots.UpdateBotObserveMessageOutcome(ctx, owner, bot.ID, msg.ID, BotObserveOutcomeResponded, "reply")
		}
		s.auditBotBinding(ctx, bot, BotAuditEventObserveResponded, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeAllowed, "reply_main_conversation", details)
		return
	}

	// Default: create a Bot task from the mention (source=im, observe metadata).
	projectID, task, errReason := s.createBotObserveTask(ctx, channel, owner, bot, binding, ev, text, "", text, "mention", sourceRef)
	if errReason != "" {
		switch errReason {
		case "project_clarification_required":
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "无法确定要执行的项目。请先在 Bot 中关联项目，或为该 IM 绑定设置默认项目后重试。")
		case "project_resolution_failed":
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "无法解析任务项目，请稍后重试。")
		default:
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "创建任务失败，请稍后再试。")
		}
		fail(errReason)
		return
	}
	details["respond_mode"] = BotObserveRespondModeTask
	details["task_id"] = task.ID
	if projectID > 0 {
		details["project_id"] = projectID
	}
	if msg.ID > 0 {
		_ = s.bots.UpdateBotObserveMessageOutcome(ctx, owner, bot.ID, msg.ID, BotObserveOutcomeResponded, "task")
	}
	s.auditBotBinding(ctx, bot, BotAuditEventObserveResponded, BotAssetActorExternal, "im", sourceRef,
		BotAuditOutcomeAllowed, "task_created", details)
	s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID,
		fmt.Sprintf("已创建任务 #%d：%s", task.ID, task.Title))
}

// createBotObserveTask creates a Bot task from an observe mention/proactive
// trigger, resolving the project via binding default -> Bot default and
// delivering the body to the task workspace. Returns a non-empty reason string
// on failure (after optionally pushing a clarification/error to the chat when
// notifyChat is true).
func (s *IMBotService) createBotObserveTask(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, body, title, taskBody, trigger, sourceRef string) (int64, store.Session, string) {
	explicitProjectID, _ := extractExplicitBotProject(ev, body)
	var boundDefault *int64
	if binding.DefaultProjectID.Valid {
		v := binding.DefaultProjectID.Int64
		boundDefault = &v
	}
	resolution, err := s.bots.ResolveProject(ctx, owner, bot.ID, ResolveProjectInput{
		ExplicitProjectID:     explicitProjectID,
		BoundDefaultProjectID: boundDefault,
	})
	if err != nil {
		return 0, store.Session{}, "project_resolution_failed"
	}
	if resolution.NeedsClarification || resolution.ProjectID == nil {
		return 0, store.Session{}, "project_clarification_required"
	}
	if strings.TrimSpace(title) == "" {
		title = botTaskTitleFromText(taskBody)
	}
	meta := map[string]any{
		"binding_id":         binding.ID,
		"channel_id":         channel.ID,
		"chat_ext_id":        ev.ChatExtID,
		"thread_ext_id":      ev.ThreadExtID,
		"actor_ext_id":       ev.ActorExtID,
		"resolution_source":  resolution.Source,
		"default_project_id": resolution.ProjectID,
		"observe":            true,
		"observe_source":     "im",
		"observe_trigger":    trigger,
	}
	metaJSON, _ := json.Marshal(meta)
	in := CreateBotTaskInput{
		Owner:                 owner,
		BotID:                 bot.ID,
		ProjectID:             resolution.ProjectID,
		BoundDefaultProjectID: boundDefault,
		TaskType:              BotTaskTypeAgent,
		Title:                 title,
		Source:                BotTaskSourceIM,
		SourceRef:             sourceRef,
		Metadata:              string(metaJSON),
	}
	task, err := s.bots.CreateBotTask(ctx, in)
	if err != nil {
		var clar *ProjectClarificationError
		if errors.As(err, &clar) {
			return 0, store.Session{}, "project_clarification_required"
		}
		slog.Warn("imbot: observe task create failed", "bot", bot.ID, "error", err)
		return 0, store.Session{}, "task_create_failed"
	}
	if true && s.deliverer != nil {
		if derr := s.deliverToWorkspace(ctx, channel, ev, task.ID, taskBody); derr != nil {
			slog.Warn("imbot: observe task deliver failed", "task", task.ID, "error", derr)
		} else {
			running := BotTaskStatusRunning
			if updated, uerr := s.bots.UpdateBotTask(ctx, owner, bot.ID, task.ID, UpdateBotTaskInput{Status: &running}); uerr == nil {
				task = updated
			}
		}
	}
	return *resolution.ProjectID, task, ""
}

// evaluateBotObserveProactive decides whether to speak proactively about an
// observed ambient message. It is silent unless ProactiveEnabled AND the Bot's
// own rules/SOP explicitly configure a trigger.
func (s *IMBotService) evaluateBotObserveProactive(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, cfg BotObserveConfig, ev imbot.InboundEvent, msg BotObserveMessage, sourceRef string, auditDetails map[string]any) {
	details := map[string]any{}
	for k, v := range auditDetails {
		details[k] = v
	}
	ignore := func(reason string) {
		if msg.ID > 0 {
			_ = s.bots.UpdateBotObserveMessageOutcome(ctx, owner, bot.ID, msg.ID, BotObserveOutcomeIgnored, reason)
		}
		details["reason"] = reason
		s.auditBotBinding(ctx, bot, BotAuditEventObserveIgnored, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeDenied, reason, details)
	}
	if !cfg.ProactiveEnabled {
		ignore("proactive_disabled")
		return
	}
	sopAssets, configured, terr := s.bots.observeTriggerConfigured(ctx, owner, bot, cfg)
	if terr != nil {
		slog.Warn("imbot: load bot observe SOP assets failed", "bot", bot.ID, "error", terr)
		ignore("sop_load_failed")
		return
	}
	if !configured {
		// A custom injected evaluator is an explicit deployment opt-in; the
		// built-in rules evaluator still requires the Bot's own rules/SOP.
		if s.observeEvaluator == nil {
			// Automations receive the im.message_received event published by the
			// inbound handler and enforce their own rate/budget/audit. Without a
			// rule source the built-in evaluator stays silent.
			if s.bots.hasEnabledObserveAutomation(ctx, bot) {
				ignore("automation_dispatched")
				return
			}
			ignore("no_rule_source")
			return
		}
	}
	if reason := s.observeBudgetDecision(bot.ID, binding.ID, cfg, 0, 0, false); reason != "" {
		ignore(reason)
		return
	}
	evaluator := s.observeEvaluator
	if evaluator == nil {
		evaluator = RuleBotObserveEvaluator{}
	}
	transcript, _ := s.bots.ListBotObserveTranscript(ctx, owner, bot.ID, BotObserveMessageFilter{
		BindingID:        binding.ID,
		ExternalChatID:   ev.ChatExtID,
		ExternalThreadID: ev.ThreadExtID,
		Limit:            20,
	})
	verdict, err := evaluator.EvaluateBotObserve(ctx, BotObserveEvaluationInput{
		Owner:      owner,
		Bot:        bot,
		Binding:    binding,
		Config:     cfg,
		Message:    msg,
		Transcript: transcript,
		SOPAssets:  sopAssets,
	})
	if err != nil {
		slog.Warn("imbot: observe evaluator failed", "bot", bot.ID, "binding", binding.ID, "error", err)
		ignore("evaluator_error")
		return
	}
	action := normalizeObserveVerdictAction(verdict.Action)
	if action == BotObserveActionIgnore {
		reason := strings.TrimSpace(verdict.Reason)
		if reason == "" {
			reason = "evaluator_ignore"
		}
		ignore(reason)
		return
	}
	replyText := strings.TrimSpace(verdict.Message)
	if action == BotObserveActionReply && replyText == "" {
		ignore("empty_reply")
		return
	}
	estTokens := EstimateBotContextTokens(replyText + " " + msg.Text)
	if reason := s.observeBudgetDecision(bot.ID, binding.ID, cfg, estTokens, verdict.CostUSD, true); reason != "" {
		ignore(reason)
		return
	}
	details["evaluator_reason"] = verdict.Reason
	switch action {
	case BotObserveActionReply:
		if err := s.sendBotObserveMessage(ctx, channel, owner, bot, binding, ev, replyText, true); err != nil {
			slog.Warn("imbot: observe proactive reply failed", "bot", bot.ID, "binding", binding.ID, "error", err)
			ignore("send_failed")
			return
		}
		if msg.ID > 0 {
			_ = s.bots.UpdateBotObserveMessageOutcome(ctx, owner, bot.ID, msg.ID, BotObserveOutcomeResponded, "proactive_reply")
		}
		details["action"] = BotObserveActionReply
		s.auditBotBinding(ctx, bot, BotAuditEventObserveResponded, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeAllowed, "proactive_reply", details)
		s.recordObserveMemory(ctx, owner, bot, binding, msg, "proactive_reply", replyText)
	case BotObserveActionTask:
		title := strings.TrimSpace(verdict.TaskTitle)
		if title == "" {
			title = botTaskTitleFromText(verdict.TaskDescription)
		}
		taskBody := strings.TrimSpace(verdict.TaskDescription)
		if taskBody == "" {
			taskBody = msg.Text
		}
		if strings.TrimSpace(title) == "" {
			title = "IM 观察任务"
		}
		projectID, task, reason := s.createBotObserveTask(ctx, channel, owner, bot, binding, ev, taskBody, title, taskBody, "proactive", sourceRef)
		if reason != "" {
			ignore(reason)
			return
		}
		if replyText != "" {
			if err := s.sendBotObserveMessage(ctx, channel, owner, bot, binding, ev, replyText, true); err != nil {
				slog.Warn("imbot: observe proactive task notice failed", "bot", bot.ID, "error", err)
			}
		}
		if msg.ID > 0 {
			_ = s.bots.UpdateBotObserveMessageOutcome(ctx, owner, bot.ID, msg.ID, BotObserveOutcomeResponded, "proactive_task")
		}
		details["action"] = BotObserveActionTask
		details["task_id"] = task.ID
		if projectID > 0 {
			details["project_id"] = projectID
		}
		s.auditBotBinding(ctx, bot, BotAuditEventObserveResponded, BotAssetActorExternal, "im", sourceRef,
			BotAuditOutcomeAllowed, "proactive_task", details)
		s.recordObserveMemory(ctx, owner, bot, binding, msg, "proactive_task", taskBody)
	}
}

func normalizeObserveVerdictAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case BotObserveActionReply:
		return BotObserveActionReply
	case BotObserveActionTask:
		return BotObserveActionTask
	default:
		return BotObserveActionIgnore
	}
}

// sendBotObserveMessage sends a Bot-originated message to the observe chat
// through the existing Bot binding outbound path (channel adapter + credential
// + owner re-verification), and records an anti-loop fingerprint.
func (s *IMBotService) sendBotObserveMessage(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, text string, proactive bool) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if proactive {
		prefix := fmt.Sprintf(botObserveProactivePrefixFmt, strings.TrimSpace(bot.Name))
		text = prefix + truncateOutbound(text)
	} else {
		text = truncateOutbound(text)
	}
	target := binding
	target.ExternalChatID = ev.ChatExtID
	target.ExternalThreadID = ev.ThreadExtID
	_, err := s.sendToBotBindings(ctx, owner, bot, []store.BotChatBinding{target}, text, nil)
	return err
}

func (s *IMBotService) recordObserveMemory(ctx context.Context, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, msg BotObserveMessage, trigger, content string) {
	if s.observeBotMemory == nil {
		return
	}
	cfg, err := s.bots.GetBotObserveConfig(ctx, owner, bot.ID, binding.ID)
	if err != nil || !cfg.RecordMemory {
		return
	}
	note := strings.TrimSpace(trigger + ": " + content)
	if note == "" {
		return
	}
	scope := BotMemoryScopeBot
	scopeID := int64(0)
	if binding.DefaultProjectID.Valid {
		scope = BotMemoryScopeProject
		scopeID = binding.DefaultProjectID.Int64
	}
	_, werr := s.observeBotMemory.Write(ctx, WriteBotMemoryInput{
		Owner:      owner,
		BotID:      bot.ID,
		Scope:      scope,
		ScopeID:    scopeID,
		Kind:       "observe_context",
		Content:    note,
		SourceType: BotMemorySourceExternalIM,
		SourceRef:  fmt.Sprintf("im:observe:%d:%d:%d", bot.ID, binding.ChannelID, msg.ID),
		Actor:      BotAssetActorBot,
		Auto:       true,
	})
	if werr != nil {
		slog.Debug("imbot: observe memory write skipped", "bot", bot.ID, "error", werr)
	}
}

// --- rate limit / cooldown / budget ------------------------------------------

// observeBudgetDecision checks (and optionally claims) the per-binding
// proactive budget. It returns "" when allowed, otherwise a stable reason code.
func (s *IMBotService) observeBudgetDecision(botID, bindingID int64, cfg BotObserveConfig, tokens int, cost float64, claim bool) string {
	now := s.observeNow()
	key := observeStateKey(botID, bindingID)
	s.observeMu.Lock()
	defer s.observeMu.Unlock()
	if s.observeRate == nil {
		s.observeRate = map[string]*botObserveRateState{}
	}
	st := s.observeRate[key]
	if st == nil {
		st = &botObserveRateState{}
		if claim {
			s.observeRate[key] = st
		}
	}
	hourCount := st.hourCount
	hourTokens := st.hourTokens
	if !st.hourStart.IsZero() && now.Sub(st.hourStart) >= time.Hour {
		hourCount, hourTokens = 0, 0
	}
	dayCost := st.dayCost
	if !st.dayStart.IsZero() && now.Sub(st.dayStart) >= 24*time.Hour {
		dayCost = 0
	}
	if !st.lastResponded.IsZero() && now.Sub(st.lastResponded) < time.Duration(cfg.CooldownSeconds)*time.Second {
		return "cooldown"
	}
	if hourCount >= cfg.RateLimitPerHour {
		return "rate_limited"
	}
	if cfg.MaxTokensPerHour > 0 && hourTokens+tokens > cfg.MaxTokensPerHour {
		return "token_budget_exceeded"
	}
	if cfg.DailyBudgetUSD > 0 && dayCost+cost > cfg.DailyBudgetUSD {
		return "budget_exceeded"
	}
	if claim {
		if st.hourStart.IsZero() || now.Sub(st.hourStart) >= time.Hour {
			st.hourStart = now
			st.hourCount = 0
			st.hourTokens = 0
		}
		if st.dayStart.IsZero() || now.Sub(st.dayStart) >= 24*time.Hour {
			st.dayStart = now
			st.dayCost = 0
		}
		st.hourCount++
		st.hourTokens += tokens
		st.dayCost += cost
		st.lastResponded = now
		if s.observeRate[key] == nil {
			s.observeRate[key] = st
		}
	}
	return ""
}

// claimBotObserveHop allows a bounded number of Bot-originated messages per
// BotCooldownSeconds window when AllowBotMessages is explicitly enabled.
func (s *IMBotService) claimBotObserveHop(botID, bindingID int64, cfg BotObserveConfig) bool {
	now := s.observeNow()
	key := observeStateKey(botID, bindingID)
	s.observeMu.Lock()
	defer s.observeMu.Unlock()
	if s.observeBotHops == nil {
		s.observeBotHops = map[string]*botObserveBotHopState{}
	}
	st := s.observeBotHops[key]
	window := time.Duration(cfg.BotCooldownSeconds) * time.Second
	if st == nil || now.Sub(st.windowStart) >= window {
		st = &botObserveBotHopState{windowStart: now}
		s.observeBotHops[key] = st
	}
	if st.count >= cfg.MaxBotHops {
		return false
	}
	st.count++
	return true
}

// --- anti-loop: bot-origin detection + outbound fingerprints -----------------

func (s *IMBotService) isBotOriginatedInbound(channelID int64, ev imbot.InboundEvent, text string) bool {
	if ev.SenderIsBot {
		return true
	}
	if ev.Raw != nil {
		for _, key := range []string{"sender_is_bot", "is_bot"} {
			if b, ok := ev.Raw[key].(bool); ok && b {
				return true
			}
		}
		if origin, ok := ev.Raw["origin"].(string); ok && strings.EqualFold(strings.TrimSpace(origin), BotObserveOriginBot) {
			return true
		}
	}
	return s.isRecentBotOutbound(channelID, ev.ChatExtID, ev.ThreadExtID, text)
}

func botOutboundFingerprint(channelID int64, chatExtID, threadExtID, text string) string {
	norm := strings.ToLower(oneLine(text))
	h := sha256.Sum256([]byte(norm))
	return fmt.Sprintf("%d|%s|%s|%s", channelID, strings.TrimSpace(chatExtID), strings.TrimSpace(threadExtID), hex.EncodeToString(h[:16]))
}

func (s *IMBotService) recordBotOutboundFingerprint(channelID int64, chatExtID, threadExtID, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	now := s.observeNow()
	s.observeMu.Lock()
	defer s.observeMu.Unlock()
	if s.botOutboundRecent == nil {
		s.botOutboundRecent = map[string]time.Time{}
	}
	s.botOutboundRecent[botOutboundFingerprint(channelID, chatExtID, threadExtID, text)] = now
	// Also index without the thread so a reply echoed as a top-level message is
	// still recognised.
	if strings.TrimSpace(threadExtID) != "" {
		s.botOutboundRecent[botOutboundFingerprint(channelID, chatExtID, "", text)] = now
	}
	if len(s.botOutboundRecent) > botObserveOutboundEchoMax {
		for k, ts := range s.botOutboundRecent {
			if now.Sub(ts) > botObserveOutboundEchoTTL {
				delete(s.botOutboundRecent, k)
			}
		}
		if len(s.botOutboundRecent) > botObserveOutboundEchoMax {
			// Still oversized (burst): drop the map and start fresh rather than
			// growing unbounded.
			s.botOutboundRecent = map[string]time.Time{
				botOutboundFingerprint(channelID, chatExtID, threadExtID, text): now,
			}
		}
	}
}

func (s *IMBotService) isRecentBotOutbound(channelID int64, chatExtID, threadExtID, text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	now := s.observeNow()
	keys := []string{botOutboundFingerprint(channelID, chatExtID, threadExtID, text)}
	if strings.TrimSpace(threadExtID) != "" {
		keys = append(keys, botOutboundFingerprint(channelID, chatExtID, "", text))
	}
	s.observeMu.Lock()
	defer s.observeMu.Unlock()
	for _, k := range keys {
		if ts, ok := s.botOutboundRecent[k]; ok && now.Sub(ts) <= botObserveOutboundEchoTTL {
			return true
		}
	}
	return false
}

func triggerTime(ev imbot.InboundEvent) time.Time {
	if !ev.SentAt.IsZero() {
		return ev.SentAt
	}
	return time.Now()
}
