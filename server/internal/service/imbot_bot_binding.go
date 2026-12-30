package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotApprovalCreator creates a pending ask-user/approval request without
// blocking (used for approval cards pushed to IM chat bindings).
// *AskUserService satisfies it.
type BotApprovalCreator interface {
	CreatePendingRequest(
		ctx context.Context,
		workspaceID int64, ownerType string, ownerID int64,
		sessionID, kind string, metadata map[string]any, questions []event.AskUserQuestion,
	) (int64, error)
}

const (
	BotBindingKindApproval = "bot_binding_approval"
	botBindingDeniedText   = "你没有权限执行该操作（不在 Bot 绑定的允许名单中）。"
)

// selectBotChatBinding picks the binding that handles one inbound event. The
// query already orders exact thread/chat matches ahead of wildcards. For plain
// messages a main/task binding wins over a notify-only binding on the same
// chat; callbacks use the first matching binding (the card target).
func selectBotChatBinding(bindings []store.BotChatBinding, isCallback bool) store.BotChatBinding {
	if isCallback || len(bindings) <= 1 {
		return bindings[0]
	}
	for _, b := range bindings {
		if b.Purpose != BotChatBindingPurposeNotify {
			return b
		}
	}
	return bindings[0]
}

func (s *IMBotService) handleBotBindingMain(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, text, trigger, reason string) {
	origin := buildIMBotOrigin(channel, bot, binding, ev, ev.Mentioned)
	content := imOriginContentPrefix(origin) + text
	details := map[string]any{
		"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
		"trigger_mode": binding.TriggerMode, "trigger": trigger, "reason": reason,
		"mentioned": ev.Mentioned, "reply_policy": origin.ReplyPolicy,
		"allowlist_result": "allowed", "chat_type": origin.ChatType,
	}
	_, ws, err := s.bots.OpenMainWorkspace(ctx, owner, bot.ID)
	if err != nil {
		details["error"] = err.Error()
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "main workspace unavailable", details)
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "Bot 主对话暂时不可用，请稍后再试。")
		return
	}
	if err := s.deliverToWorkspace(ctx, channel, ev, ws.ID, content); err != nil {
		details["workspace_id"] = ws.ID
		details["error"] = err.Error()
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "main delivery failed", details)
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "消息投递到主对话失败，请稍后再试。")
		return
	}
	details["workspace_id"] = ws.ID
	s.reactProcessing(ctx, channel, ev, ws.ID)
	// Record where this main-conversation turn came from so its reply returns
	// only to this chat/thread/binding instead of broadcasting to every main
	// binding of the Bot.
	botOrigin := botIMOriginFromInbound(channel, &binding, ev, s.resolveBindingReplyPolicy(ctx, owner, bot, &binding))
	s.pushMainOrigin(ctx, ws.ID, botOrigin)
	if rerr := recordBotWorkspaceOriginBinding(ctx, s.db, ws.ID, binding.ID); rerr != nil {
		slog.Warn("imbot: record main origin binding failed", "workspace", ws.ID, "binding", binding.ID, "error", rerr)
	}
	slog.Info("imbot: route", "channel_id", channel.ID, "chat", ev.ChatExtID, "thread", ev.ThreadExtID,
		"bot_id", bot.ID, "binding_id", binding.ID, "purpose", binding.Purpose,
		"trigger", trigger, "allowlist_result", "allowed", "outcome", "main_delivered", "reason", reason)
	s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
		BotAuditOutcomeAllowed, "delivered to main conversation", details)
}

func (s *IMBotService) handleBotBindingTask(ctx context.Context, channel store.ImBotChannel, owner OwnerRef, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, text, trigger, reason string) {
	origin := buildIMBotOrigin(channel, bot, binding, ev, ev.Mentioned)
	details := map[string]any{
		"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
		"trigger_mode": binding.TriggerMode, "trigger": trigger, "reason": reason,
		"mentioned": ev.Mentioned, "reply_policy": origin.ReplyPolicy,
		"allowlist_result": "allowed", "chat_type": origin.ChatType,
	}
	explicitProjectID, body := extractExplicitBotProject(ev, text)
	if strings.TrimSpace(body) == "" {
		body = text
	}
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
		details["error"] = err.Error()
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "project resolution failed", details)
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "无法解析任务项目："+err.Error())
		return
	}
	if resolution.NeedsClarification || resolution.ProjectID == nil {
		details["candidate_project_ids"] = resolution.CandidateProjectIDs
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "project clarification required", details)
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, s.botProjectClarificationText(ctx, owner, resolution))
		return
	}
	policy := s.resolveBindingReplyPolicy(ctx, owner, bot, &binding)
	botOrigin := botIMOriginFromInbound(channel, &binding, ev, policy)
	meta := map[string]any{
		"binding_id":         binding.ID,
		"channel_id":         channel.ID,
		"chat_ext_id":        ev.ChatExtID,
		"thread_ext_id":      ev.ThreadExtID,
		"actor_ext_id":       ev.ActorExtID,
		"actor_name":         ev.ActorName,
		"message_id":         ev.MessageExtID,
		"chat_id":            ev.ChatExtID,
		"thread_id":          ev.ThreadExtID,
		"sender_id":          ev.ActorExtID,
		"sender_name":        ev.ActorName,
		"reply_policy":       botOrigin.ReplyPolicy,
		"resolution_source":  resolution.Source,
		"default_project_id": resolution.ProjectID,
		"im_origin":          botOrigin,
	}
	metaJSON, _ := json.Marshal(meta)
	title := botTaskTitleFromText(body)
	createIn := CreateBotTaskInput{
		Owner:                 owner,
		BotID:                 bot.ID,
		ProjectID:             resolution.ProjectID,
		BoundDefaultProjectID: boundDefault,
		TaskType:              BotTaskTypeAgent,
		Title:                 title,
		Source:                BotTaskSourceIM,
		SourceRef:             botOrigin.SourceRef,
		Metadata:              string(metaJSON),
	}
	task, err := s.bots.CreateBotTask(ctx, createIn)
	if err != nil {
		var clar *ProjectClarificationError
		if errors.As(err, &clar) {
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, s.botProjectClarificationText(ctx, owner, clar.Resolution))
			return
		}
		details["error"] = err.Error()
		s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "task creation failed", details)
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "创建任务失败："+err.Error())
		return
	}
	// Record an IM-triggered run so task/run metadata both preserve the origin
	// and cost/usage backflow has a run to settle against.
	if run, rerr := s.bots.CreateBotRun(ctx, CreateBotRunInput{
		Owner: owner, BotID: bot.ID, TaskID: &task.ID,
		TriggerType: BotTriggerIM, TriggerRef: botOrigin.SourceRef, InputSummary: title,
	}); rerr != nil {
		slog.Debug("imbot: bot binding task run not created", "task", task.ID, "error", rerr)
	} else if started, serr := s.q.StartBotRun(ctx, run.ID); serr == nil {
		run = started
		if refreshed, gerr := s.q.GetBotTask(ctx, task.ID); gerr == nil {
			task = refreshed
		}
	}
	// Creation receipt policy: progress_and_final acknowledges creation;
	// final_only stays silent until the final result; none never posts back.
	if policy == BotReplyPolicyProgressAndFinal {
		if rerr := s.sendOriginOutbound(ctx, owner, bot, botOrigin,
			fmt.Sprintf("已创建任务 #%d：%s", task.ID, task.Title), nil,
			"task_receipt", fmt.Sprintf("task-receipt:%d:%s", task.ID, botOrigin.targetKey()), true); rerr != nil {
			slog.Warn("imbot: bot binding receipt push failed", "task", task.ID, "error", rerr)
		}
	}
	if task.WorkspaceID.Valid && s.deliverer != nil {
		if derr := s.deliverToWorkspace(ctx, channel, ev, task.WorkspaceID.Int64, body); derr != nil {
			slog.Warn("imbot: bot binding task deliver failed", "task", task.ID, "workspace", task.WorkspaceID.Int64, "error", derr)
		} else {
			running := BotTaskStatusRunning
			if updated, uerr := s.bots.UpdateBotTask(ctx, owner, bot.ID, task.ID, UpdateBotTaskInput{Status: &running}); uerr == nil {
				task = updated
				// Mark after the creation receipt above: on WeChat a receipt Push
				// stops the typing heartbeat, so React must start it afterwards.
				s.reactProcessing(ctx, channel, ev, task.WorkspaceID.Int64)
			}
		}
	}
	details["task_id"] = task.ID
	details["project_id"] = *resolution.ProjectID
	details["resolution_source"] = resolution.Source
	if task.WorkspaceID.Valid {
		if rerr := recordBotWorkspaceOriginBinding(ctx, s.db, task.WorkspaceID.Int64, binding.ID); rerr != nil {
			slog.Warn("imbot: record task origin binding failed", "workspace", task.WorkspaceID.Int64, "binding", binding.ID, "error", rerr)
		}
	}
	slog.Info("imbot: route", "channel_id", channel.ID, "chat", ev.ChatExtID, "thread", ev.ThreadExtID,
		"bot_id", bot.ID, "binding_id", binding.ID, "purpose", binding.Purpose,
		"trigger", trigger, "allowlist_result", "allowed", "outcome", "task_created",
		"task_id", task.ID, "reason", reason)
	s.auditBotBinding(ctx, bot, BotAuditEventChatBindingInbound, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
		BotAuditOutcomeAllowed, "task created from im binding", details)
}

func (s *IMBotService) botProjectClarificationText(ctx context.Context, owner OwnerRef, res ProjectResolution) string {
	if len(res.CandidateProjectIDs) == 0 {
		return "无法确定要执行的项目。请先在 Bot 中关联项目，或为该 IM 绑定设置默认项目后重试。"
	}
	parts := make([]string, 0, len(res.CandidateProjectIDs))
	for _, id := range res.CandidateProjectIDs {
		name := ""
		if p, err := s.q.GetProject(ctx, id); err == nil && p.OwnerType == owner.Type && p.OwnerID == owner.ID {
			name = p.Name
		}
		if name != "" {
			parts = append(parts, fmt.Sprintf("#%d %s", id, name))
		} else {
			parts = append(parts, fmt.Sprintf("#%d", id))
		}
	}
	return "请先指定要执行的项目（可用 " + strings.Join(parts, "、") + "），例如发送：/project <项目编号> <任务内容>"
}

// extractExplicitBotProject reads an explicit project selector from event
// metadata (project_id / bot_project_id) or a leading /project <id> command.
func extractExplicitBotProject(ev imbot.InboundEvent, text string) (*int64, string) {
	if ev.Raw != nil {
		for _, key := range []string{"project_id", "bot_project_id"} {
			if v, ok := ev.Raw[key]; ok {
				if id, ok := anyToInt64(v); ok && id > 0 {
					return &id, text
				}
			}
		}
	}
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"/project ", "/project=", "/project:", "project:", "project="} {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		rest := strings.TrimSpace(trimmed[len(prefix):])
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return nil, text
		}
		token := strings.TrimLeft(fields[0], "#")
		if id, err := strconv.ParseInt(token, 10, 64); err == nil && id > 0 {
			body := strings.TrimSpace(strings.TrimPrefix(rest, fields[0]))
			return &id, body
		}
	}
	return nil, text
}

func anyToInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n == float64(int64(n)) {
			return int64(n), true
		}
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

func botTaskTitleFromText(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		r := []rune(line)
		if len(r) > 120 {
			return string(r[:120])
		}
		return line
	}
	return "IM 任务"
}

func botBindingSourceRef(channelID int64, ev imbot.InboundEvent) string {
	if ev.EventID != "" {
		return fmt.Sprintf("im:%d:%s", channelID, ev.EventID)
	}
	if ev.MessageExtID != "" {
		return fmt.Sprintf("im:%d:%s:%s", channelID, ev.ChatExtID, ev.MessageExtID)
	}
	return fmt.Sprintf("im:%d:%s:%d", channelID, ev.ChatExtID, time.Now().UnixNano())
}

func (s *IMBotService) auditBotBinding(ctx context.Context, bot store.Bot, eventType, actor, sourceType, sourceRef, outcome, reason string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	if _, err := appendBotAuditEvent(ctx, s.q, bot, eventType, actor, sourceType, sourceRef, nil, "", "", 0, outcome, reason, details); err != nil {
		slog.Warn("imbot: bot binding audit write failed", "bot", bot.ID, "type", eventType, "error", err)
	}
}

// --- approval / interaction callbacks ---------------------------------------

func (s *IMBotService) handleBotBindingCallback(ctx context.Context, channel store.ImBotChannel, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent, isOwner bool) {
	// Extra idempotency guard for platforms whose callback events carry no
	// EventID: dedupe on channel + callback payload + message/actor.
	if ev.EventID == "" {
		key := "cb:" + ev.CallbackData + ":" + ev.MessageExtID + ":" + ev.ActorExtID
		if _, err := s.q.GetIMBotInboxEvent(ctx, store.GetIMBotInboxEventParams{ChannelID: channel.ID, EventExtID: key}); err == nil {
			slog.Info("imbot: duplicate callback ignored", "channel_id", channel.ID, "binding_id", binding.ID, "callback_data", ev.CallbackData)
			return
		}
		if err := s.q.CreateIMBotInboxEvent(ctx, store.CreateIMBotInboxEventParams{ChannelID: channel.ID, EventExtID: key}); err != nil {
			slog.Warn("imbot: callback idempotency insert failed", "channel_id", channel.ID, "error", err)
		}
	}
	if !BotChatBindingAuthorizesActor(binding, ev.ActorExtID, isOwner) {
		s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "actor not in allowlist", map[string]any{
				"binding_id": binding.ID, "bot_id": bot.ID, "purpose": binding.Purpose,
				"trigger_mode": binding.TriggerMode, "callback_data": ev.CallbackData,
				"actor_ext_id": ev.ActorExtID, "owner_match": isOwner, "allowlist_result": "denied",
			})
		s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, botBindingDeniedText)
		return
	}
	slog.Info("imbot: callback route", "channel_id", channel.ID, "chat", ev.ChatExtID, "thread", ev.ThreadExtID,
		"bot_id", bot.ID, "binding_id", binding.ID, "purpose", binding.Purpose,
		"callback_data", truncInbound(ev.CallbackData), "owner_match", isOwner, "allowlist_result", "allowed")
	switch {
	case strings.HasPrefix(ev.CallbackData, "askuser:"):
		s.handleBotBindingAskUserCallback(ctx, channel, bot, binding, ev)
	case strings.HasPrefix(ev.CallbackData, "permission:"):
		s.handleBotBindingPermissionCallback(ctx, channel, bot, binding, ev)
	default:
		s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "unsupported callback payload", map[string]any{
				"binding_id": binding.ID, "bot_id": bot.ID, "callback_data": truncInbound(ev.CallbackData),
			})
	}
}

func (s *IMBotService) botOwnsWorkspace(ctx context.Context, bot store.Bot, workspaceID int64) bool {
	if bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 == workspaceID {
		return true
	}
	task, err := s.q.GetBotTaskByWorkspace(ctx, sql.NullInt64{Int64: workspaceID, Valid: true})
	return err == nil && task.BotID == bot.ID
}

func (s *IMBotService) handleBotBindingPermissionCallback(ctx context.Context, channel store.ImBotChannel, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent) {
	parts := strings.Split(ev.CallbackData, ":")
	if len(parts) != 3 || parts[0] != "permission" {
		return
	}
	reqID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return
	}
	always := parts[1] == "always"
	allow := parts[1] == "approve" || always
	if parts[1] != "approve" && parts[1] != "always" && parts[1] != "deny" {
		return
	}
	if s.perm == nil {
		return
	}
	req, err := s.q.GetPermissionRequest(ctx, reqID)
	if err != nil {
		return
	}
	if req.OwnerType != channel.OwnerType || req.OwnerID != channel.OwnerID || !s.botOwnsWorkspace(ctx, bot, req.SessionID) {
		s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "permission request source mismatch", map[string]any{
				"binding_id": binding.ID, "request_id": reqID, "workspace_id": req.SessionID,
			})
		return
	}
	d := Decision{Allow: allow, Always: always}
	if !allow {
		d.DenyMessage = "用户在 IM 中拒绝"
	}
	if always {
		if d.Matcher = imAlwaysMatcher(req); d.Matcher == nil {
			d.Always = false
		}
	}
	if derr := s.perm.Decide(ctx, reqID, d); derr != nil {
		if errors.Is(derr, ErrAlreadyDecided) {
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "这个操作刚刚已经处理过了。")
			return
		}
		slog.Warn("imbot: bot binding permission decide failed", "request", reqID, "error", derr)
		return
	}
	msg := "✅ 已允许该操作。"
	switch {
	case !allow:
		msg = "已拒绝该操作。"
	case d.Always:
		msg = "✅ 已允许，本会话内后续同类操作将自动放行。"
	}
	s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, msg)
	s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
		BotAuditOutcomeAllowed, "permission callback decided", map[string]any{
			"binding_id": binding.ID, "request_id": reqID, "action": parts[1], "allow": allow,
		})
}

func (s *IMBotService) handleBotBindingAskUserCallback(ctx context.Context, channel store.ImBotChannel, bot store.Bot, binding store.BotChatBinding, ev imbot.InboundEvent) {
	parts := strings.Split(ev.CallbackData, ":")
	if len(parts) != 3 || parts[0] != "askuser" {
		return
	}
	reqID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return
	}
	optIdx, err := strconv.Atoi(parts[2])
	if err != nil || optIdx < 0 {
		return
	}
	if s.askUser == nil {
		return
	}
	req, err := s.q.GetAskUserRequest(ctx, reqID)
	if err != nil {
		return
	}
	if req.OwnerType != channel.OwnerType || req.OwnerID != channel.OwnerID || !s.botOwnsWorkspace(ctx, bot, req.SessionID) {
		s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
			BotAuditOutcomeDenied, "approval request source mismatch", map[string]any{
				"binding_id": binding.ID, "request_id": reqID, "workspace_id": req.SessionID, "kind": req.Kind,
			})
		return
	}
	question, label, ok := askUserOption(req.QuestionsJson, optIdx)
	if !ok {
		return
	}
	d := AskUserDecision{Answers: []AskUserAnswer{{Question: question, Labels: []string{label}}}}
	if derr := s.askUser.Decide(ctx, reqID, d); derr != nil {
		if errors.Is(derr, ErrAskUserAlreadyDecided) {
			AuditDuplicateBotApprovalCallback(ctx, s.q, req, botBindingSourceRef(channel.ID, ev))
			s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "这个审批刚刚已经处理过了。")
			return
		}
		slog.Warn("imbot: bot binding ask-user decide failed", "request", reqID, "error", derr)
		return
	}
	s.pushText(ctx, channel, ev.ChatExtID, ev.ThreadExtID, "✅ 已记录审批结果："+label)
	s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorExternal, "im", botBindingSourceRef(channel.ID, ev),
		BotAuditOutcomeAllowed, "approval callback decided", map[string]any{
			"binding_id": binding.ID, "request_id": reqID, "kind": req.Kind, "option_index": optIdx, "label": label,
		})
}

// --- outbound: notifications and approval cards -----------------------------

func (s *IMBotService) botBindingsForPurpose(ctx context.Context, owner OwnerRef, botID int64, purpose string) ([]store.BotChatBinding, error) {
	if s.bots == nil {
		return nil, ErrBotChatBindingNoTarget
	}
	rows, err := s.bots.ListBotChatBindingsByPurpose(ctx, owner, botID, purpose)
	if err != nil {
		return nil, err
	}
	out := make([]store.BotChatBinding, 0, len(rows))
	for _, b := range rows {
		if b.Enabled == 0 || strings.TrimSpace(b.ExternalChatID) == "" {
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

func (s *IMBotService) botTaskNotificationBindings(ctx context.Context, owner OwnerRef, bot store.Bot, task *store.BotTask) []store.BotChatBinding {
	if s.bots == nil {
		return nil
	}
	var out []store.BotChatBinding
	seen := map[int64]bool{}
	add := func(b store.BotChatBinding) {
		if b.BotID != bot.ID || b.Enabled == 0 || strings.TrimSpace(b.ExternalChatID) == "" || seen[b.ID] {
			return
		}
		seen[b.ID] = true
		out = append(out, b)
	}
	if notify, err := s.botBindingsForPurpose(ctx, owner, bot.ID, BotChatBindingPurposeNotify); err == nil {
		for _, b := range notify {
			add(b)
		}
	}
	if task != nil {
		var meta struct {
			BindingID int64 `json:"binding_id"`
		}
		if err := json.Unmarshal([]byte(task.Metadata), &meta); err == nil && meta.BindingID > 0 {
			if b, err := s.bots.GetBotChatBinding(ctx, owner, bot.ID, meta.BindingID); err == nil {
				add(b)
			}
		}
	}
	return out
}

// sendToBotBindings pushes one message to concrete bindings through the
// unified outbound queue (idempotency, retry, audit and owner/bot/channel
// re-verification for every target).
func (s *IMBotService) sendToBotBindings(ctx context.Context, owner OwnerRef, bot store.Bot, bindings []store.BotChatBinding, text string, buttons []imbot.Button) (int, error) {
	return s.sendToBotBindingsWithKey(ctx, owner, bot, bindings, text, buttons, "")
}

func (s *IMBotService) sendToBotBindingsWithKey(ctx context.Context, owner OwnerRef, bot store.Bot, bindings []store.BotChatBinding, text string, buttons []imbot.Button, keyPrefix string) (int, error) {
	sent := 0
	var lastErr error
	queue := s.outboundQueue()
	for _, b := range bindings {
		if b.BotID != bot.ID || b.Enabled == 0 {
			continue
		}
		chatExtID := strings.TrimSpace(b.ExternalChatID)
		if chatExtID == "" {
			continue
		}
		key := ""
		if keyPrefix != "" {
			key = fmt.Sprintf("%s:%d", keyPrefix, b.ID)
		}
		err := queue.SendSync(ctx, IMOutboundRequest{
			Owner:          owner,
			Bot:            bot,
			BindingID:      b.ID,
			ChannelID:      b.ChannelID,
			ChatExtID:      chatExtID,
			ThreadExtID:    b.ExternalThreadID,
			Text:           text,
			Buttons:        buttons,
			EventType:      "binding_message",
			IdempotencyKey: key,
		})
		if err != nil {
			lastErr = err
			continue
		}
		sent++
	}
	if sent == 0 {
		if lastErr != nil {
			return 0, lastErr
		}
		return 0, ErrBotChatBindingNoTarget
	}
	return sent, nil
}

// sendOriginOutbound sends one message to the exact chat/thread/binding an IM
// origin came from. The target is re-verified against owner/bot/binding and
// the channel re-fetched; mismatches fail closed.
func (s *IMBotService) sendOriginOutbound(ctx context.Context, owner OwnerRef, bot store.Bot, origin BotIMOrigin, text string, buttons []imbot.Button, eventType, key string, preferReply bool) error {
	binding, ch, err := s.resolveOriginTarget(ctx, owner, bot, origin)
	if err != nil {
		s.auditOriginSendDenied(ctx, bot, origin, eventType, key, err)
		return err
	}
	chatExtID := strings.TrimSpace(origin.ChatID)
	if chatExtID == "" {
		chatExtID = strings.TrimSpace(binding.ExternalChatID)
	}
	threadExtID := strings.TrimSpace(origin.ThreadID)
	if threadExtID == "" && strings.TrimSpace(binding.ExternalThreadID) != "" {
		threadExtID = strings.TrimSpace(binding.ExternalThreadID)
	}
	req := IMOutboundRequest{
		Owner:          owner,
		Bot:            bot,
		BindingID:      firstNonZero(origin.BindingID, binding.ID),
		ChannelID:      ch.ID,
		ChatExtID:      chatExtID,
		ThreadExtID:    threadExtID,
		ReplyToMessage: origin.ExternalMessageID,
		PreferReply:    preferReply,
		Text:           text,
		Buttons:        buttons,
		EventType:      eventType,
		IdempotencyKey: key,
	}
	return s.outboundQueue().SendSync(ctx, req)
}

// enqueueOriginOutbound is the non-blocking variant used by the event
// dispatcher so a slow IM platform never stalls the bus loop.
func (s *IMBotService) enqueueOriginOutbound(ctx context.Context, owner OwnerRef, bot store.Bot, origin BotIMOrigin, text string, buttons []imbot.Button, eventType, key string, preferReply bool) error {
	binding, ch, err := s.resolveOriginTarget(ctx, owner, bot, origin)
	if err != nil {
		s.auditOriginSendDenied(ctx, bot, origin, eventType, key, err)
		return err
	}
	chatExtID := strings.TrimSpace(origin.ChatID)
	if chatExtID == "" {
		chatExtID = strings.TrimSpace(binding.ExternalChatID)
	}
	threadExtID := strings.TrimSpace(origin.ThreadID)
	if threadExtID == "" && strings.TrimSpace(binding.ExternalThreadID) != "" {
		threadExtID = strings.TrimSpace(binding.ExternalThreadID)
	}
	return s.outboundQueue().Enqueue(ctx, IMOutboundRequest{
		Owner:          owner,
		Bot:            bot,
		BindingID:      firstNonZero(origin.BindingID, binding.ID),
		ChannelID:      ch.ID,
		ChatExtID:      chatExtID,
		ThreadExtID:    threadExtID,
		ReplyToMessage: origin.ExternalMessageID,
		PreferReply:    preferReply,
		Text:           text,
		Buttons:        buttons,
		EventType:      eventType,
		IdempotencyKey: key,
	})
}

func firstNonZero(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

func (s *IMBotService) auditOriginSendDenied(ctx context.Context, bot store.Bot, origin BotIMOrigin, eventType, key string, cause error) {
	if s == nil || s.q == nil || bot.ID <= 0 {
		return
	}
	reason := "origin target rejected: " + cause.Error()
	if len(reason) > 300 {
		reason = reason[:300]
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventOutboundFailed, BotAssetActorSystem, "im",
		fmt.Sprintf("im:%d:%s", origin.ChannelID, origin.ChatID), nil, "", "", 0, BotAuditOutcomeDenied,
		sanitizeOutboundText(reason), map[string]any{
			"binding_id": origin.BindingID, "channel_id": origin.ChannelID,
			"chat_id": origin.ChatID, "thread_id": origin.ThreadID,
			"event_type": eventType, "idempotency_key": key,
		})
}

// botTaskChatKey identifies one concrete notification destination for
// idempotency keying.
func botTaskChatKey(bindingID, channelID int64, chatExtID, threadExtID string) string {
	return fmt.Sprintf("%d:%d:%s:%s", bindingID, channelID, chatExtID, threadExtID)
}

// sendBotTaskOriginResult renders and delivers a task final result/failure to
// the task's originating chat/thread according to reply_policy.
func (s *IMBotService) sendBotTaskOriginResult(ctx context.Context, owner OwnerRef, bot store.Bot, task store.BotTask, origin BotIMOrigin, eventKind, content, turnRef, eventType string, async bool) error {
	policy := s.resolveTaskReplyPolicy(ctx, owner, bot, task, origin)
	if policy == BotReplyPolicyNone {
		return nil
	}
	text, buttons := renderOutbound(event.OutputEvent{Type: resultEventType(eventKind), Content: content}, task.ID, task.Title)
	if text == "" {
		return nil
	}
	key := botTaskResultKey(task, eventKind, turnRef, content, origin)
	if async {
		return s.enqueueOriginOutbound(ctx, owner, bot, origin, text, buttons, eventType, key, true)
	}
	return s.sendOriginOutbound(ctx, owner, bot, origin, text, buttons, eventType, key, true)
}

func resultEventType(eventKind string) string {
	switch botTaskResultPhase(eventKind) {
	case "done":
		return event.EventAgentDone
	case "failed":
		return event.EventAgentFailed
	}
	return event.EventAgentDone
}

// botTaskResultKey builds the idempotency key shared by the event dispatcher
// and the task-outcome notifier so one terminal turn produces one IM message.
func botTaskResultKey(task store.BotTask, eventKind, turnRef, content string, origin BotIMOrigin) string {
	phase := botTaskResultPhase(eventKind)
	if phase == "" {
		phase = task.Status
	}
	if strings.TrimSpace(turnRef) == "" {
		turnRef = shortContentHash(content)
	}
	return fmt.Sprintf("task-result:%d:%s:%s:%s", task.ID, phase, turnRef, origin.targetKey())
}

const delegatedFeedbackMetadataKey = "im_delegated_feedback_key"

// routeDelegatedTaskResult hands a delegated subtask's terminal outcome back
// to the Bot main conversation that created it. The main conversation is the
// only IM speaker: no direct task_result/task_progress is sent to the origin.
// The origin is restored (FIFO) on the main workspace so the main turn's reply
// routes back to the originating chat/thread/binding, exactly once even when
// the dispatcher and the task-outcome notifier both report the same turn.
func (s *IMBotService) routeDelegatedTaskResult(ctx context.Context, owner OwnerRef, bot store.Bot, task store.BotTask, origin BotIMOrigin, eventKind, content, turnRef string) {
	if s == nil || s.bots == nil || s.q == nil {
		return
	}
	if !origin.Delegated {
		return
	}
	if bot.OwnerType != task.OwnerType || bot.OwnerID != task.OwnerID {
		return
	}
	if s.resolveTaskReplyPolicy(ctx, owner, bot, task, origin) == BotReplyPolicyNone {
		return
	}
	mainWSID := origin.MainWorkspaceID
	if bot.MainWorkspaceID.Valid {
		if mainWSID == 0 {
			mainWSID = bot.MainWorkspaceID.Int64
		}
		if mainWSID != bot.MainWorkspaceID.Int64 {
			return
		}
	}
	if mainWSID <= 0 {
		return
	}
	ws, err := s.q.GetWorkspace(ctx, mainWSID)
	if err != nil || ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return
	}
	key := "delegated-feedback:" + botTaskResultKey(task, eventKind, turnRef, content, origin)

	s.delegatedMu.Lock()
	defer s.delegatedMu.Unlock()
	if s.delegatedFeedback == nil {
		s.delegatedFeedback = map[string]time.Time{}
	}
	if at, ok := s.delegatedFeedback[key]; ok && time.Since(at) < outboundDedupTTL {
		return
	}
	if taskHasDelegatedFeedbackKey(task, key) {
		s.delegatedFeedback[key] = time.Now()
		return
	}

	text := delegatedTaskFeedbackText(task, eventKind, content)
	if text == "" {
		return
	}
	if s.deliverer == nil {
		slog.Warn("imbot: delegated task feedback skipped; no main-conversation deliverer wired",
			"bot", bot.ID, "task", task.ID, "workspace", mainWSID)
		return
	}
	// Restore the origin before delivery so the main turn's reply always has a
	// target; append preserves other pending origins (FIFO).
	s.pushMainOrigin(ctx, mainWSID, origin)
	if _, _, derr := s.deliverer.Deliver(ctx, mainWSID, ws.Path, text, ""); derr != nil {
		s.removePendingMainOriginEntry(ctx, mainWSID, origin)
		slog.Warn("imbot: delegated task feedback deliver failed",
			"bot", bot.ID, "task", task.ID, "workspace", mainWSID, "error", derr)
		return
	}
	s.delegatedFeedback[key] = time.Now()
	s.markDelegatedFeedbackKey(ctx, task, key)
}

func delegatedTaskFeedbackText(task store.BotTask, eventKind, content string) string {
	label := strings.TrimSpace(task.Title)
	if label == "" {
		label = "任务"
	}
	outcome := "已完成"
	if botTaskResultPhase(eventKind) == "failed" || task.Status == BotTaskStatusFailed {
		outcome = "执行失败"
	}
	body := strings.TrimSpace(content)
	if body == "" {
		if outcome == "执行失败" {
			body = "任务执行失败。"
		} else {
			body = "任务已完成。"
		}
	}
	if r := []rune(body); len(r) > 4000 {
		body = string(r[:4000]) + "\n…（内容较长，完整结果请到牛牛查看）"
	}
	return fmt.Sprintf("【子任务结果回传】\n任务 #%d「%s」%s。\n\n结果：\n%s\n\n请根据以上子任务结果，向用户发送一条简洁的最终回复。",
		task.ID, label, outcome, body)
}

func taskHasDelegatedFeedbackKey(task store.BotTask, key string) bool {
	raw := strings.TrimSpace(task.Metadata)
	if raw == "" {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return false
	}
	rawKey, ok := obj[delegatedFeedbackMetadataKey]
	if !ok || len(rawKey) == 0 {
		return false
	}
	var got string
	if err := json.Unmarshal(rawKey, &got); err != nil {
		return false
	}
	return got == key
}

func (s *IMBotService) markDelegatedFeedbackKey(ctx context.Context, task store.BotTask, key string) {
	if s == nil || s.db == nil || task.ID <= 0 {
		return
	}
	fresh := task
	if cur, err := s.q.GetBotTask(ctx, task.ID); err == nil {
		fresh = cur
	}
	obj := map[string]json.RawMessage{}
	if raw := strings.TrimSpace(fresh.Metadata); raw != "" {
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			obj = map[string]json.RawMessage{}
		}
	}
	encodedKey, err := json.Marshal(key)
	if err != nil {
		return
	}
	obj[delegatedFeedbackMetadataKey] = encodedKey
	b, err := json.Marshal(obj)
	if err != nil {
		return
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET metadata = ? WHERE id = ? AND bot_id IS NOT NULL`, string(b), task.ID); err != nil {
		slog.Warn("imbot: mark delegated feedback failed", "task", task.ID, "error", err)
	}
}

// SendBotBindingMessage pushes a plain notification to every enabled notify
// binding of the Bot. Returns the number of successful pushes.
func (s *IMBotService) SendBotBindingMessage(ctx context.Context, owner OwnerRef, botID int64, text string, buttons []imbot.Button) (int, error) {
	if s == nil || s.bots == nil {
		return 0, ErrBotChatBindingNoTarget
	}
	if err := normalizeOwner(owner); err != nil {
		return 0, err
	}
	bot, err := s.bots.GetBot(ctx, owner, botID)
	if err != nil {
		return 0, err
	}
	bindings, err := s.botBindingsForPurpose(ctx, owner, bot.ID, BotChatBindingPurposeNotify)
	if err != nil {
		return 0, err
	}
	if len(bindings) == 0 {
		return 0, ErrBotChatBindingNoTarget
	}
	return s.sendToBotBindings(ctx, owner, bot, bindings, text, buttons)
}

// SendBotBindingApprovalCard creates a pending ask-user approval request on the
// Bot main workspace and pushes an approval card to the Bot's notify bindings
// (or one explicit binding). The same askuser callback path answers it.
func (s *IMBotService) SendBotBindingApprovalCard(ctx context.Context, owner OwnerRef, botID int64, targetBindingID int64, header, message string) (int, int64, error) {
	if s == nil || s.bots == nil || s.approvals == nil {
		return 0, 0, ErrBotAutomationApprovalUnavailable
	}
	if err := normalizeOwner(owner); err != nil {
		return 0, 0, err
	}
	bot, err := s.bots.GetBot(ctx, owner, botID)
	if err != nil {
		return 0, 0, err
	}
	var bindings []store.BotChatBinding
	if targetBindingID > 0 {
		b, berr := s.bots.GetBotChatBinding(ctx, owner, bot.ID, targetBindingID)
		if berr != nil {
			return 0, 0, berr
		}
		if b.Enabled == 0 || strings.TrimSpace(b.ExternalChatID) == "" {
			return 0, 0, ErrBotChatBindingNoTarget
		}
		bindings = []store.BotChatBinding{b}
	} else {
		bindings, err = s.botBindingsForPurpose(ctx, owner, bot.ID, BotChatBindingPurposeNotify)
		if err != nil {
			return 0, 0, err
		}
		if len(bindings) == 0 {
			return 0, 0, ErrBotChatBindingNoTarget
		}
	}
	_, ws, err := s.bots.OpenMainWorkspace(ctx, owner, bot.ID)
	if err != nil {
		return 0, 0, err
	}
	if strings.TrimSpace(header) == "" {
		header = "审批"
	}
	questions := []event.AskUserQuestion{{
		Header:   header,
		Question: message,
		Options: []event.AskUserQuestionOption{
			{Label: "批准"},
			{Label: "拒绝"},
		},
	}}
	metadata := map[string]any{
		"bot_id":     bot.ID,
		"binding_id": targetBindingID,
	}
	reqID, err := s.approvals.CreatePendingRequest(ctx, ws.ID, owner.Type, owner.ID,
		fmt.Sprintf("bot_binding:%d", bot.ID), BotBindingKindApproval, metadata, questions)
	if err != nil {
		return 0, 0, err
	}
	buttons := []imbot.Button{
		{Label: "批准", Value: fmt.Sprintf("askuser:%d:0", reqID)},
		{Label: "拒绝", Value: fmt.Sprintf("askuser:%d:1", reqID)},
	}
	sent, sendErr := s.sendToBotBindings(ctx, owner, bot, bindings, message, buttons)
	if sendErr != nil || sent == 0 {
		_, _ = s.q.MarkAskUserRequestCancelled(ctx, store.MarkAskUserRequestCancelledParams{
			ID:             reqID,
			DecisionSource: sql.NullString{String: "binding_send_failed", Valid: true},
		})
		if sendErr != nil {
			return 0, 0, sendErr
		}
		return 0, 0, ErrBotChatBindingNoTarget
	}
	s.auditBotBinding(ctx, bot, BotAuditEventApprovalCallback, BotAssetActorSystem, "im", fmt.Sprintf("approval:%d", reqID),
		BotAuditOutcomePending, "approval card sent", map[string]any{
			"approval_request_id": reqID, "binding_id": targetBindingID, "sent": sent,
		})
	return sent, reqID, nil
}

// NotifyBotTaskProgress satisfies BotTaskNotifier: it pushes task progress and
// result updates. Tasks created from IM use their snapshotted reply_policy and
// originating chat/thread/binding; tasks without an IM origin keep the legacy
// notify-binding fan-out.
func (s *IMBotService) NotifyBotTaskProgress(ctx context.Context, owner OwnerRef, bot store.Bot, task store.BotTask, eventKind string) {
	if s == nil || s.bots == nil {
		return
	}
	if bot.OwnerType != task.OwnerType || bot.OwnerID != task.OwnerID {
		return
	}
	if origin, ok := taskIMOrigin(task); ok {
		policy := s.resolveTaskReplyPolicy(ctx, owner, bot, task, origin)
		if policy == BotReplyPolicyNone {
			return
		}
		if origin.Delegated {
			// Subtasks delegated by an IM-triggered main conversation never
			// report directly to IM (neither progress nor result): their result
			// is routed back into the main conversation so it can reply once.
			final := task.Status == BotTaskStatusDone || task.Status == BotTaskStatusFailed ||
				botTaskResultPhase(eventKind) != ""
			if !final {
				return
			}
			phaseKind := eventKind
			if botTaskResultPhase(phaseKind) == "" {
				if task.Status == BotTaskStatusFailed {
					phaseKind = "result_failed"
				} else {
					phaseKind = "result_done"
				}
			}
			content := s.latestTaskRunOutcome(ctx, task)
			turnRef := fmt.Sprintf("status:%s:%d", task.Status, task.UpdatedAt.UnixNano())
			s.routeDelegatedTaskResult(ctx, owner, bot, task, origin, phaseKind, content, turnRef)
			return
		}
		final := task.Status == BotTaskStatusDone || task.Status == BotTaskStatusFailed ||
			botTaskResultPhase(eventKind) != ""
		if !final {
			if policy != BotReplyPolicyProgressAndFinal {
				return
			}
			text := botTaskProgressText(task, eventKind)
			key := fmt.Sprintf("task-progress:%d:%s:%s:%s", task.ID, task.Status, shortContentHash(text), origin.targetKey())
			if err := s.sendOriginOutbound(ctx, owner, bot, origin, text, nil, "task_progress", key, true); err != nil {
				slog.Warn("imbot: bot task progress notification failed", "bot", bot.ID, "task", task.ID, "error", err)
			}
			return
		}
		phaseKind := eventKind
		if botTaskResultPhase(phaseKind) == "" {
			if task.Status == BotTaskStatusFailed {
				phaseKind = "result_failed"
			} else {
				phaseKind = "result_done"
			}
		}
		content := s.latestTaskRunOutcome(ctx, task)
		turnRef := fmt.Sprintf("status:%s:%d", task.Status, task.UpdatedAt.UnixNano())
		if err := s.sendBotTaskOriginResult(ctx, owner, bot, task, origin, phaseKind, content, turnRef, "task_result", false); err != nil {
			slog.Warn("imbot: bot task result notification failed", "bot", bot.ID, "task", task.ID, "error", err)
		}
		return
	}
	bindings := s.botTaskNotificationBindings(ctx, owner, bot, &task)
	if len(bindings) == 0 {
		return
	}
	text := botTaskProgressText(task, eventKind)
	if _, err := s.sendToBotBindings(ctx, owner, bot, bindings, text, nil); err != nil {
		slog.Warn("imbot: bot task progress notification failed", "bot", bot.ID, "task", task.ID, "error", err)
	}
}

// NotifyBotTaskOutcome is the content-aware terminal notification used by the
// task outcome manager (agent_done/agent_failed). It shares the idempotency
// key with the event dispatcher so both subscribers produce a single IM
// message carrying the real result summary or failure reason.
func (s *IMBotService) NotifyBotTaskOutcome(ctx context.Context, owner OwnerRef, bot store.Bot, task store.BotTask, eventKind, content, turnRef string) {
	if s == nil || s.bots == nil {
		return
	}
	if bot.OwnerType != task.OwnerType || bot.OwnerID != task.OwnerID {
		return
	}
	if origin, ok := taskIMOrigin(task); ok {
		if origin.Delegated {
			s.routeDelegatedTaskResult(ctx, owner, bot, task, origin, eventKind, content, turnRef)
			return
		}
		if err := s.sendBotTaskOriginResult(ctx, owner, bot, task, origin, eventKind, content, turnRef, "task_result", false); err != nil {
			slog.Warn("imbot: bot task outcome notification failed", "bot", bot.ID, "task", task.ID, "error", err)
		}
		return
	}
	s.NotifyBotTaskProgress(ctx, owner, bot, task, eventKind)
}

// latestTaskRunOutcome returns the latest finished run's output or error for a
// task, used when a status change is the only signal available (e.g. a manual
// status update) and no event content accompanies it.
func (s *IMBotService) latestTaskRunOutcome(ctx context.Context, task store.BotTask) string {
	if s == nil || s.q == nil {
		return ""
	}
	var run *store.BotRun
	if task.BotRunID.Valid {
		if r, err := s.q.GetBotRun(ctx, task.BotRunID.Int64); err == nil {
			run = &r
		}
	}
	if run == nil {
		runs, err := s.q.ListBotRunsByBotAndTask(ctx, store.ListBotRunsByBotAndTaskParams{
			BotID:  task.BotID,
			TaskID: sql.NullInt64{Int64: task.ID, Valid: true},
		})
		if err == nil && len(runs) > 0 {
			run = &runs[0]
		}
	}
	if run == nil {
		return ""
	}
	if task.Status == BotTaskStatusFailed {
		return strings.TrimSpace(run.Error)
	}
	return strings.TrimSpace(run.OutputSummary)
}

func botTaskProgressText(task store.BotTask, eventKind string) string {
	label := strings.TrimSpace(task.Title)
	if label == "" {
		label = "任务"
	}
	statusLabel := task.Status
	switch task.Status {
	case BotTaskStatusQueued:
		statusLabel = "已排队"
	case BotTaskStatusRunning:
		statusLabel = "执行中"
	case BotTaskStatusWaitingHuman:
		statusLabel = "等待人工处理"
	case BotTaskStatusDone:
		statusLabel = "已完成"
	case BotTaskStatusFailed:
		statusLabel = "执行失败"
	case BotTaskStatusCancelled:
		statusLabel = "已停止"
	case BotTaskStatusArchived:
		statusLabel = "已归档"
	}
	if eventKind == "result_done" {
		return fmt.Sprintf("任务 #%d「%s」结果：%s", task.ID, label, statusLabel)
	}
	if eventKind == "result_failed" {
		return fmt.Sprintf("任务 #%d「%s」结果：%s", task.ID, label, statusLabel)
	}
	return fmt.Sprintf("任务 #%d「%s」进展：%s", task.ID, label, statusLabel)
}

// SendBotAutomationIMForBot targets this Bot's enabled chat bindings. When no
// binding matches the requested target it fails closed with
// ErrBotAutomationNoIMTarget rather than broadcasting across other Bots.
func (s *IMBotService) SendBotAutomationIMForBot(ctx context.Context, owner OwnerRef, botID int64, target BotAutomationIMTarget, text string, buttons []imbot.Button) (int, error) {
	if s == nil || s.bots == nil {
		return s.SendBotAutomationIM(ctx, owner, target, text, buttons)
	}
	if err := normalizeOwner(owner); err != nil {
		return 0, err
	}
	bot, err := s.bots.GetBot(ctx, owner, botID)
	if err != nil {
		return 0, err
	}
	all, err := s.bots.ListBotChatBindings(ctx, owner, bot.ID)
	if err != nil {
		return 0, err
	}
	var targets []store.BotChatBinding
	for _, b := range all {
		if b.Enabled == 0 {
			continue
		}
		if target.ChatID > 0 && b.ID != target.ChatID {
			continue
		}
		if target.ChannelID > 0 && b.ChannelID != target.ChannelID {
			continue
		}
		targets = append(targets, b)
	}
	if len(targets) == 0 {
		return 0, ErrBotAutomationNoIMTarget
	}
	return s.sendToBotBindings(ctx, owner, bot, targets, text, buttons)
}
