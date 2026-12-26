package service_test

import (
	"encoding/json"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type botIMAutomationEnv struct {
	*botBindingTestEnv
	autos  *service.BotAutomationService
	main   *fakeMainChatDeliverer
	policy *service.BotPolicyService
}

func newBotIMAutomationEnv(t *testing.T) *botIMAutomationEnv {
	t.Helper()
	e := newBotBindingTestEnv(t)
	policy := wireBotIMPolicy(e)
	main := &fakeMainChatDeliverer{}
	autos := service.NewBotAutomationService(e.q, e.db, e.svc)
	autos.SetIMDeliverer(e.imbot)
	autos.SetApprovalService(e.askUser)
	autos.SetPolicyService(policy)
	autos.SetAssetService(service.NewBotAssetService(e.q, e.db))
	autos.SetMainChatDeliverer(main)
	return &botIMAutomationEnv{botBindingTestEnv: e, autos: autos, main: main, policy: policy}
}

func (e *botIMAutomationEnv) createIMAuto(t *testing.T, owner service.OwnerRef, botID int64, name, action string) store.BotAutomation {
	t.Helper()
	auto, err := e.autos.Create(e.ctx, service.CreateBotAutomationInput{
		Owner: owner, BotID: botID, Name: name, TriggerSpec: `{}`, ActionSpec: action,
	})
	require.NoError(t, err)
	return auto
}

func (e *botIMAutomationEnv) botWithProject(t *testing.T, owner service.OwnerRef, name string, mut ...func(*service.CreateBotInput)) store.Bot {
	t.Helper()
	mut = append([]func(*service.CreateBotInput){func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	}}, mut...)
	return e.newBot(t, owner, name, mut...)
}

func TestBotAutomation_SendIMMessageBindingsTemplateAndBackflow(t *testing.T) {
	e := newBotIMAutomationEnv(t)
	bot := e.botWithProject(t, e.owner1, "auto-im-bot")
	ch := e.newChannel(t, e.owner1, "auto-im-ch")
	notify1 := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_n1", Purpose: service.BotChatBindingPurposeNotify,
	})
	notify2 := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_n2", Purpose: service.BotChatBindingPurposeNotify,
	})
	taskBinding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_task", ExternalThreadID: "th_task",
		Purpose: service.BotChatBindingPurposeTask,
	})
	mainBinding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_main", Purpose: service.BotChatBindingPurposeMain,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})

	// 1. target=notify renders the template and fans out to every notify binding;
	// the delivery result flows back into the automation run details and audit.
	auto := e.createIMAuto(t, e.owner1, bot.ID, "每日报告",
		`{"type":"send_im_message","target":"notify","message":"报告 {{automation.name}} {{event.kind}} {{payload.title}}"}`)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
		EventKind: "schedule.daily", EventPayload: map[string]any{"title": "成交量"},
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	assert.Contains(t, res.Run.Details, `"sent":2`)
	assert.Contains(t, res.Run.Details, `"target":"purpose:notify"`)
	pushes := e.adapter.snapshot()
	require.Len(t, pushes, 2)
	assert.ElementsMatch(t, []string{"oc_n1", "oc_n2"}, []string{pushes[0].ChatExtID, pushes[1].ChatExtID})
	assert.Equal(t, "报告 每日报告 schedule.daily 成交量", pushes[0].Text)
	assert.ElementsMatch(t, []int64{notify1.ID, notify2.ID}, resBindingIDsFromDetails(t, res.Run.Details))
	assert.True(t, hasAuditEvent(auditEventsForBot(t, e.botBindingTestEnv, bot), service.BotAuditEventIMSend, service.BotAuditOutcomeAllowed))

	// 2. Default target (no target/channel) also uses the notify bindings.
	defaultAuto := e.createIMAuto(t, e.owner1, bot.ID, "默认推送", `{"type":"send_im_message","message":"默认推送"}`)
	res, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, defaultAuto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	assert.Contains(t, res.Run.Details, `"sent":2`)
	assert.Len(t, e.adapter.snapshot(), 4)

	// 3. Explicit binding_id + thread override sends only to that binding.
	boundAuto := e.createIMAuto(t, e.owner1, bot.ID, "指定绑定",
		`{"type":"send_im_message","target":"binding","binding_id":`+bindingItoa(taskBinding.ID)+`,"thread_id":"th_override","message":"指定绑定消息"}`)
	res, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, boundAuto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	pushes = e.adapter.snapshot()
	require.Len(t, pushes, 5)
	last := pushes[len(pushes)-1]
	assert.Equal(t, "oc_task", last.ChatExtID)
	assert.Equal(t, "th_override", last.ThreadExtID)
	assert.Equal(t, "指定绑定消息", last.Text)
	assert.Contains(t, res.Run.Details, `"binding_ids":[`+bindingItoa(taskBinding.ID)+`]`)

	// 4. target=origin routes back to the chat/thread the workspace originated from.
	require.True(t, bot.MainWorkspaceID.Valid)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main", ActorExtID: "u_ok",
		Text: "来自主对话", Kind: "message", EventID: "auto-origin-1",
	})
	originAuto := e.createIMAuto(t, e.owner1, bot.ID, "回到来源",
		`{"type":"send_im_message","target":"origin","message":"回到来源 {{payload.kind}}"}`)
	res, err = e.autos.TriggerAutomation(e.ctx, originAuto.ID, service.TriggerBotAutomationInput{
		TriggerType: service.BotAutomationTriggerManual, TriggerRef: "manual",
		EventPayload: map[string]any{"kind": "reply"},
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	pushes = e.adapter.snapshot()
	require.Len(t, pushes, 6)
	assert.Equal(t, "oc_main", pushes[len(pushes)-1].ChatExtID)
	assert.Equal(t, "回到来源 reply", pushes[len(pushes)-1].Text)
	_ = mainBinding

	// 5. Binding belonging to another Bot is denied and blocked.
	otherBot := e.botWithProject(t, e.owner1, "other-auto-bot")
	otherBinding := e.createBinding(t, e.owner1, otherBot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_other", Purpose: service.BotChatBindingPurposeNotify,
	})
	badAuto := e.createIMAuto(t, e.owner1, bot.ID, "越权绑定",
		`{"type":"send_im_message","target":"binding","binding_id":`+bindingItoa(otherBinding.ID)+`,"message":"越权"}`)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, badAuto.ID, service.TriggerBotAutomationInput{})
	assert.ErrorIs(t, err, service.ErrBotAutomationCapabilityDenied)
	assert.Len(t, e.adapter.snapshot(), 6)
}

func resBindingIDsFromDetails(t *testing.T, raw string) []int64 {
	t.Helper()
	var details struct {
		BindingIDs []int64 `json:"binding_ids"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &details))
	return details.BindingIDs
}

func TestBotAutomation_SendIMMessageUntrustedApprovalGate(t *testing.T) {
	e := newBotIMAutomationEnv(t)
	bot := e.botWithProject(t, e.owner1, "untrusted-auto-bot")
	ch := e.newChannel(t, e.owner1, "untrusted-auto-ch")
	binding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify", Purpose: service.BotChatBindingPurposeNotify,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})
	require.True(t, bot.MainWorkspaceID.Valid)
	mainWS := bot.MainWorkspaceID.Int64

	auto := e.createIMAuto(t, e.owner1, bot.ID, "外部转发",
		`{"type":"send_im_message","target":"notify","message":"转发: {{payload.body}}"}`)

	res, err := e.autos.TriggerAutomation(e.ctx, auto.ID, service.TriggerBotAutomationInput{
		TriggerType: service.BotAutomationTriggerWebhook, TriggerRef: "webhook:1",
		EventKind: "webhook.received", EventSourceRef: "webhook:1:evt", IdempotencyKey: "wh-1",
		EventPayload: map[string]any{"body": "外部内容"},
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	assert.True(t, res.Run.ApprovalRequestID.Valid)
	assert.Contains(t, res.Run.Details, `"approval_kind":"im_send"`)
	assert.Contains(t, res.Run.Details, `"untrusted_data":true`)
	reqID := res.Run.ApprovalRequestID.Int64
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, service.BotApprovalKindIMSend, req.Kind)
	assert.Equal(t, "pending", req.Status)
	assert.Equal(t, mainWS, req.WorkspaceID)

	// Only the approval prompt card was sent to the notify binding; the
	// externally triggered content was not delivered.
	pushes := e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Equal(t, "oc_notify", pushes[0].ChatExtID)
	assert.Contains(t, pushes[0].Text, "需要你的批准")
	require.Len(t, pushes[0].Buttons, 2)
	assert.Equal(t, "askuser:"+bindingItoa(reqID)+":0", pushes[0].Buttons[0].Value)
	assert.NotEqual(t, "转发: 外部内容", pushes[0].Text)

	// Unauthorized IM callback actor cannot approve.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_evil",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
	})
	req, err = e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "pending", req.Status)

	// Allowed IM callback approves: the waiting run resumes and sends once.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
		EventID: "cb-1",
	})
	req, err = e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "answered", req.Status)
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Contains(t, runs[0].Details, `"approval_decision":"approved"`)
	pushes = e.adapter.snapshot()
	var forwarded []imbot.OutboundMessage
	for _, p := range pushes {
		if p.Text == "转发: 外部内容" {
			forwarded = append(forwarded, p)
		}
	}
	require.Len(t, forwarded, 1)
	assert.Equal(t, "oc_notify", forwarded[0].ChatExtID)
	assert.True(t, hasAuditEvent(auditEventsForBot(t, e.botBindingTestEnv, bot), service.BotAuditEventIMSend, service.BotAuditOutcomeAllowed))

	// Duplicate callbacks and sweeps never resend.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
		EventID: "cb-1-dup",
	})
	require.NoError(t, e.autos.SweepApprovals(e.ctx))
	pushes = e.adapter.snapshot()
	// The duplicate callback only produces the "already handled" reply.
	forwardedCount := 0
	for _, p := range pushes {
		if p.Text == "转发: 外部内容" {
			forwardedCount++
		}
	}
	assert.Equal(t, 1, forwardedCount)
	assert.Contains(t, pushes[len(pushes)-1].Text, "已经处理过")

	// Rejected approval terminates the run as blocked with context preserved.
	beforeReject := len(e.adapter.snapshot())
	res2, err := e.autos.TriggerAutomation(e.ctx, auto.ID, service.TriggerBotAutomationInput{
		TriggerType: service.BotAutomationTriggerWebhook, TriggerRef: "webhook:2",
		EventKind: "webhook.received", EventSourceRef: "webhook:2:evt", IdempotencyKey: "wh-2",
		EventPayload: map[string]any{"body": "被拒绝的内容"},
	})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, res2.Run.Status)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(res2.Run.ApprovalRequestID.Int64) + ":1",
		EventID: "cb-2",
	})
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	var rejected store.BotAutomationRun
	for _, r := range runs {
		if r.ID == res2.Run.ID {
			rejected = r
		}
	}
	assert.Equal(t, service.BotAutomationRunBlocked, rejected.Status)
	assert.Equal(t, "approval rejected", rejected.Hint)
	assert.Contains(t, rejected.Details, `"approval_decision":"rejected"`)
	assert.Contains(t, rejected.ResumeContext, `"EventPayload"`)
	// Only the approval card + callback acknowledgment were pushed; no content.
	for _, p := range e.adapter.snapshot()[beforeReject:] {
		assert.NotEqual(t, "转发: 被拒绝的内容", p.Text)
	}

	// Timeout terminates as blocked and preserves the resume context too.
	beforeTimeout := len(e.adapter.snapshot())
	res3, err := e.autos.TriggerAutomation(e.ctx, auto.ID, service.TriggerBotAutomationInput{
		TriggerType: service.BotAutomationTriggerWebhook, TriggerRef: "webhook:3",
		EventKind: "webhook.received", EventSourceRef: "webhook:3:evt", IdempotencyKey: "wh-3",
		EventPayload: map[string]any{"body": "超时内容"},
	})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, res3.Run.Status)
	_, err = e.db.ExecContext(e.ctx,
		`UPDATE agent_ask_user_requests SET expires_at = '2000-01-01 00:00:00' WHERE id = ?`,
		res3.Run.ApprovalRequestID.Int64)
	require.NoError(t, err)
	require.NoError(t, e.autos.SweepApprovals(e.ctx))
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	var timedOut store.BotAutomationRun
	for _, r := range runs {
		if r.ID == res3.Run.ID {
			timedOut = r
		}
	}
	assert.Equal(t, service.BotAutomationRunBlocked, timedOut.Status)
	assert.Equal(t, "approval timed out", timedOut.Hint)
	assert.Contains(t, timedOut.ResumeContext, `"EventPayload"`)
	for _, p := range e.adapter.snapshot()[beforeTimeout:] {
		assert.NotEqual(t, "转发: 超时内容", p.Text)
	}
	_ = binding
}

func TestBotAutomation_SendIMApprovalBindingRoutingAndCallback(t *testing.T) {
	e := newBotIMAutomationEnv(t)
	bot := e.botWithProject(t, e.owner1, "approval-route-bot")
	ch := e.newChannel(t, e.owner1, "approval-route-ch")
	notifyBinding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify", Purpose: service.BotChatBindingPurposeNotify,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})
	taskBinding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_task", Purpose: service.BotChatBindingPurposeTask,
		Allowlist: json.RawMessage(`["u_any"]`),
	})
	mainBinding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_main", Purpose: service.BotChatBindingPurposeMain,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})
	require.True(t, bot.MainWorkspaceID.Valid)

	// 1. target=notify routes the approval card to the notify binding; the IM
	// approve callback drives the waiting run to continue.
	auto := e.createIMAuto(t, e.owner1, bot.ID, "发布审批",
		`{"type":"send_im_approval","target":"notify","title":"发布审批","message":"是否发布 {{payload.version}}？",`+
			`"on_approve":{"type":"send_main_message","message":"已批准发布 {{payload.version}}"}}`)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
		EventPayload: map[string]any{"version": "1.2"},
	})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	assert.JSONEq(t, `[`+bindingItoa(notifyBinding.ID)+`]`, jsonArrayFromDetails(t, res.Run.Details, "binding_ids"))
	pushes := e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Equal(t, "oc_notify", pushes[0].ChatExtID)
	assert.Contains(t, pushes[0].Text, "是否发布 1.2？")
	require.Len(t, pushes[0].Buttons, 2)
	reqID := res.Run.ApprovalRequestID.Int64

	// Unauthorized actor cannot answer.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_evil",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
	})
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "pending", req.Status)

	// Allowed actor approves via IM callback.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
		EventID: "approve-1",
	})
	req, err = e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "answered", req.Status)
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Contains(t, runs[0].Details, `"approval_decision":"approved"`)
	require.Equal(t, 1, e.main.count())
	assert.Equal(t, "已批准发布 1.2", e.main.calls[0].Content)
	pushes = e.adapter.snapshot()
	assert.Contains(t, pushes[len(pushes)-1].Text, "已记录审批结果")

	// Duplicate callback is idempotent and does not re-run on_approve.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
		EventID: "approve-1-dup",
	})
	assert.Equal(t, 1, e.main.count())
	pushes = e.adapter.snapshot()
	assert.Contains(t, pushes[len(pushes)-1].Text, "已经处理过")
	assert.True(t, hasAuditEvent(auditEventsForBot(t, e.botBindingTestEnv, bot), service.BotAuditEventAutomationApprovalDuplicate, service.BotAuditOutcomeDenied))

	// 2. Explicit binding_id routes to that binding's chat only.
	boundAuto := e.createIMAuto(t, e.owner1, bot.ID, "指定绑定审批",
		`{"type":"send_im_approval","target":"binding","binding_id":`+bindingItoa(taskBinding.ID)+`,"message":"指定绑定审批",`+
			`"on_approve":{"type":"send_main_message","message":"指定绑定已批准"}}`)
	resBound, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, boundAuto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, resBound.Run.Status)
	pushes = e.adapter.snapshot()
	require.Equal(t, "oc_task", pushes[len(pushes)-1].ChatExtID)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ActorExtID: "u_any",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(resBound.Run.ApprovalRequestID.Int64) + ":0",
		EventID: "task-cb-1",
	})
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, boundAuto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Equal(t, 2, e.main.count())
	assert.Equal(t, "指定绑定已批准", e.main.calls[1].Content)

	// 3. target=origin routes to the chat that originated the main conversation.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main", ActorExtID: "u_ok",
		Text: "来源审批请求", Kind: "message", EventID: "origin-approval-1",
	})
	originAuto := e.createIMAuto(t, e.owner1, bot.ID, "来源审批",
		`{"type":"send_im_approval","target":"origin","message":"来源审批",`+
			`"on_approve":{"type":"send_main_message","message":"来源已批准"}}`)
	resOrigin, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, originAuto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, resOrigin.Run.Status)
	pushes = e.adapter.snapshot()
	require.Equal(t, "oc_main", pushes[len(pushes)-1].ChatExtID)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(resOrigin.Run.ApprovalRequestID.Int64) + ":0",
		EventID: "origin-cb-1",
	})
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, originAuto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Equal(t, 3, e.main.count())
	assert.Equal(t, "来源已批准", e.main.calls[2].Content)
	_ = mainBinding

	// 4. Reject callback terminates the run and does not run on_approve.
	rejectAuto := e.createIMAuto(t, e.owner1, bot.ID, "拒绝审批",
		`{"type":"send_im_approval","target":"notify","message":"是否拒绝我？",`+
			`"on_approve":{"type":"send_main_message","message":"不应执行"}}`)
	resReject, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, rejectAuto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, resReject.Run.Status)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(resReject.Run.ApprovalRequestID.Int64) + ":1",
		EventID: "reject-cb-1",
	})
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, rejectAuto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunBlocked, runs[0].Status)
	assert.Equal(t, "approval rejected", runs[0].Hint)
	assert.Contains(t, runs[0].Details, `"approval_decision":"rejected"`)
	assert.Equal(t, 3, e.main.count())

	// 5. Delivery failure keeps the run waiting_human with the pending request
	// intact; the owner can still approve via the UI decision path.
	noBindingBot := e.botWithProject(t, e.owner1, "no-binding-approval-bot")
	failAuto := e.createIMAuto(t, e.owner1, noBindingBot.ID, "失败审批",
		`{"type":"send_im_approval","target":"notify","message":"失败审批",`+
			`"on_approve":{"type":"send_main_message","message":"失败后恢复"}}`)
	failRes, err := e.autos.TriggerManual(e.ctx, e.owner1, noBindingBot.ID, failAuto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunWaitingHuman, failRes.Run.Status)
	assert.True(t, failRes.Run.ApprovalRequestID.Valid)
	assert.Contains(t, failRes.Run.Details, `"delivery_failed":true`)
	assert.NotEmpty(t, failRes.Run.ResumeContext)
	failReq, err := e.q.GetAskUserRequest(e.ctx, failRes.Run.ApprovalRequestID.Int64)
	require.NoError(t, err)
	assert.Equal(t, "pending", failReq.Status)
	require.NoError(t, e.askUser.Decide(e.ctx, failRes.Run.ApprovalRequestID.Int64, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Question: "失败审批", Labels: []string{"批准"}}},
	}))
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, noBindingBot.ID, failAuto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Equal(t, 4, e.main.count())
	assert.Equal(t, "失败后恢复", e.main.calls[3].Content)
}

func jsonArrayFromDetails(t *testing.T, raw, key string) string {
	t.Helper()
	var details map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &details))
	b, err := json.Marshal(details[key])
	require.NoError(t, err)
	return string(b)
}
