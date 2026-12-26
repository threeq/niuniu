package service_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func wireBotIMPolicy(e *botBindingTestEnv) *service.BotPolicyService {
	policy := service.NewBotPolicyService(e.q, e.db, nil, nil, nil)
	policy.SetApprovalService(e.askUser)
	e.imbot.SetPolicyService(policy)
	return policy
}

func auditEventsForBot(t *testing.T, e *botBindingTestEnv, bot store.Bot) []store.BotAuditEvent {
	t.Helper()
	rows, err := e.q.ListBotAuditEvents(e.ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: bot.OwnerType, OwnerID: bot.OwnerID, Limit: 200,
	})
	require.NoError(t, err)
	return rows
}

func hasAuditEvent(events []store.BotAuditEvent, eventType, outcome string) bool {
	for _, ev := range events {
		if ev.EventType == eventType && ev.Outcome == outcome {
			return true
		}
	}
	return false
}

func TestBotIMSend_PermissionsAndTargets(t *testing.T) {
	e := newBotBindingTestEnv(t)
	wireBotIMPolicy(e)
	bot := e.newBot(t, e.owner1, "sender-bot")
	otherBotSameOwner := e.newBot(t, e.owner1, "other-sender-bot")
	otherOwnerBot := e.newBot(t, e.owner2, "foreign-sender-bot")
	ch := e.newChannel(t, e.owner1, "send-ch")
	otherOwnerCh := e.newChannel(t, e.owner2, "foreign-ch")

	notify1 := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify_1", Purpose: service.BotChatBindingPurposeNotify,
	})
	notify2 := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify_2", ExternalThreadID: "th_notify_2",
		Purpose: service.BotChatBindingPurposeNotify,
	})
	disabledBinding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_disabled", Purpose: service.BotChatBindingPurposeNotify,
	})
	disabled := false
	_, err := e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, disabledBinding.ID, service.UpdateBotChatBindingInput{Enabled: &disabled})
	require.NoError(t, err)
	otherBotBinding := e.createBinding(t, e.owner1, otherBotSameOwner.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_other_bot", Purpose: service.BotChatBindingPurposeNotify,
	})
	foreignBinding := e.createBinding(t, e.owner2, otherOwnerBot.ID, service.CreateBotChatBindingInput{
		ChannelID: otherOwnerCh.ID, ExternalChatID: "oc_foreign", Purpose: service.BotChatBindingPurposeNotify,
	})

	// Purpose=notify reaches every enabled notify binding of this Bot.
	res, err := e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
		Target: "notify", Content: "每日报告",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotIMSendStatusSent, res.Status)
	assert.Equal(t, 2, res.Sent)
	assert.ElementsMatch(t, []int64{notify1.ID, notify2.ID}, res.BindingIDs)
	pushes := e.adapter.snapshot()
	require.Len(t, pushes, 2)
	assert.Equal(t, "每日报告", pushes[0].Text)
	assert.Equal(t, "oc_notify_1", pushes[0].ChatExtID)
	assert.Equal(t, "th_notify_2", pushes[1].ThreadExtID)
	assert.True(t, hasAuditEvent(auditEventsForBot(t, e, bot), service.BotAuditEventIMSend, service.BotAuditOutcomeAllowed))

	// Explicit binding_id + thread override + reply-to original message.
	res, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
		BindingID: notify1.ID, ThreadID: "th_override", ReplyToMessageID: "om_123", Content: "线程回复",
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Sent)
	require.Len(t, e.adapter.replies, 1)
	assert.Equal(t, "om_123", e.adapter.replies[0].MessageExtID)
	assert.Equal(t, "线程回复", e.adapter.replies[0].Text)

	// Cross-Bot, cross-owner and disabled targets are denied and audited.
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
		BindingID: otherBotBinding.ID, Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendBindingNotFound)
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
		BindingID: foreignBinding.ID, Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendBindingNotFound)
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
		BindingID: disabledBinding.ID, Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendBindingDisabled)
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner2, bot.ID, service.BotIMSendInput{
		BindingID: notify1.ID, Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, otherBotSameOwner.ID, service.BotIMSendInput{
		BindingID: notify1.ID, Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendBindingNotFound)

	events := auditEventsForBot(t, e, bot)
	denied := 0
	for _, ev := range events {
		if ev.EventType == service.BotAuditEventIMSendDenied && ev.Outcome == service.BotAuditOutcomeDenied {
			denied++
		}
	}
	assert.GreaterOrEqual(t, denied, 3)

	// No enabled binding for purpose -> clear no-target error.
	noTargetBot := e.newBot(t, e.owner1, "no-target-bot")
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, noTargetBot.ID, service.BotIMSendInput{
		Target: "notify", Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendNoTarget)

	// Content validation.
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
		Target: "notify", Content: "   ",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendEmptyContent)
	_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
		Target: "notify", Content: strings.Repeat("长", service.BotIMSendMaxContentRunes+1),
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendContentTooLong)
}

func TestBotIMSend_OriginTargetFromWorkspace(t *testing.T) {
	e := newBotBindingTestEnv(t)
	wireBotIMPolicy(e)
	bot := e.newBot(t, e.owner1, "origin-bot")
	ch := e.newChannel(t, e.owner1, "origin-ch")
	mainBinding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_origin_main", Purpose: service.BotChatBindingPurposeMain,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})
	require.True(t, bot.MainWorkspaceID.Valid)
	mainWS := bot.MainWorkspaceID.Int64

	// An inbound IM message via the main binding records the server-side origin.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_origin_main", ActorExtID: "u_ok",
		Text: "帮我发一条进度", Kind: "message", EventID: "origin-1",
	})

	// Main workspace provenance is external_im: an agent send must go through
	// owner approval, and a forged trusted source_type cannot downgrade it.
	res, err := e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Content: "外部内容触发", SourceType: service.BotAssetSourceUserMessage,
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotIMSendStatusPendingApproval, res.Status)
	assert.True(t, res.UntrustedData)
	require.Greater(t, res.ApprovalRequestID, int64(0))
	assert.Equal(t, mainBinding.ExternalChatID, "oc_origin_main")

	// Origin resolution itself works on a trusted user task carrying server
	// recorded binding metadata.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		Title: "用户任务", Source: service.BotTaskSourceUser,
		Metadata: `{"binding_id":` + bindingItoa(mainBinding.ID) + `}`,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	// The task metadata references the main binding as its origin chat.
	res, err = e.imbot.SendBotIMMessageForWorkspace(e.ctx, task.WorkspaceID.Int64, service.BotIMSendInput{
		Content: "任务完成，回执如下",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotIMSendStatusSent, res.Status)
	assert.Equal(t, 1, res.Sent)
	pushes := e.adapter.snapshot()
	require.NotEmpty(t, pushes)
	found := false
	for _, p := range pushes {
		if p.Text == "任务完成，回执如下" && p.ChatExtID == "oc_origin_main" {
			found = true
		}
	}
	assert.True(t, found)

	// Disabling the origin binding makes origin sends fail closed.
	disabled := false
	_, err = e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, mainBinding.ID, service.UpdateBotChatBindingInput{Enabled: &disabled})
	require.NoError(t, err)
	_, err = e.imbot.SendBotIMMessageForWorkspace(e.ctx, task.WorkspaceID.Int64, service.BotIMSendInput{
		Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendBindingDisabled)

	// A workspace with no recorded origin binding reports origin unavailable.
	plainBot := e.newBot(t, e.owner1, "plain-origin-bot")
	plainTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: plainBot.ID, ProjectID: int64Ptr(e.p1.ID),
		Title: "无来源", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	require.True(t, plainTask.WorkspaceID.Valid)
	_, err = e.imbot.SendBotIMMessageForWorkspace(e.ctx, plainTask.WorkspaceID.Int64, service.BotIMSendInput{
		Content: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendOriginUnavailable)
}

func TestBotIMSend_RateLimitIdempotencyRetryAndAudit(t *testing.T) {
	t.Run("rate limit", func(t *testing.T) {
		e := newBotBindingTestEnv(t)
		wireBotIMPolicy(e)
		e.imbot.SetIMSendRateLimit(2, time.Hour)
		bot := e.newBot(t, e.owner1, "rate-bot")
		ch := e.newChannel(t, e.owner1, "rate-ch")
		e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
			ChannelID: ch.ID, ExternalChatID: "oc_rate", Purpose: service.BotChatBindingPurposeNotify,
		})
		for i := 0; i < 2; i++ {
			res, err := e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{Target: "notify", Content: "msg"})
			require.NoError(t, err)
			assert.Equal(t, 1, res.Sent)
		}
		_, err := e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{Target: "notify", Content: "msg"})
		assert.ErrorIs(t, err, service.ErrBotIMSendRateLimited)
		assert.Len(t, e.adapter.snapshot(), 2)
		events := auditEventsForBot(t, e, bot)
		assert.True(t, hasAuditEvent(events, service.BotAuditEventIMSendRateLimited, service.BotAuditOutcomeDenied))
	})

	t.Run("idempotency", func(t *testing.T) {
		e := newBotBindingTestEnv(t)
		wireBotIMPolicy(e)
		bot := e.newBot(t, e.owner1, "idem-bot")
		ch := e.newChannel(t, e.owner1, "idem-ch")
		e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
			ChannelID: ch.ID, ExternalChatID: "oc_idem", Purpose: service.BotChatBindingPurposeNotify,
		})
		res1, err := e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
			Target: "notify", Content: "只发一次", IdempotencyKey: "idem-1",
		})
		require.NoError(t, err)
		assert.Equal(t, 1, res1.Sent)
		assert.False(t, res1.Deduplicated)
		res2, err := e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
			Target: "notify", Content: "只发一次", IdempotencyKey: "idem-1",
		})
		require.NoError(t, err)
		assert.True(t, res2.Deduplicated)
		assert.Equal(t, res1.Sent, res2.Sent)
		assert.Len(t, e.adapter.snapshot(), 1)

		_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
			Target: "notify", Content: "不同内容", IdempotencyKey: "idem-1",
		})
		assert.ErrorIs(t, err, service.ErrBotIMSendIdempotencyConflict)
		assert.True(t, hasAuditEvent(auditEventsForBot(t, e, bot), service.BotAuditEventIMSendDuplicate, service.BotAuditOutcomeAllowed))
	})

	t.Run("failure retry and permanent failure audit", func(t *testing.T) {
		e := newBotBindingTestEnv(t)
		wireBotIMPolicy(e)
		e.imbot.SetIMSendRetrySleep(func(time.Duration) {})
		bot := e.newBot(t, e.owner1, "retry-bot")
		ch := e.newChannel(t, e.owner1, "retry-ch")
		e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
			ChannelID: ch.ID, ExternalChatID: "oc_retry", Purpose: service.BotChatBindingPurposeNotify,
		})

		// Transient 500 retries once and succeeds.
		e.adapter.failRemaining = 1
		e.adapter.failErr = imbot.NewPushError(500, errors.New("platform trouble"))
		res, err := e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
			Target: "notify", Content: "重试成功", IdempotencyKey: "retry-1",
		})
		require.NoError(t, err)
		assert.Equal(t, 1, res.Sent)
		require.Len(t, res.Targets, 1)
		assert.Equal(t, 2, res.Targets[0].Attempts)
		assert.Len(t, e.adapter.snapshot(), 1)

		// Permanent 401 does not retry and audits the failure.
		e.adapter.attempts = 0
		e.adapter.failRemaining = 1
		e.adapter.failErr = imbot.NewPushError(401, errors.New("bad credentials"))
		_, err = e.imbot.SendBotIMMessage(e.ctx, e.owner1, bot.ID, service.BotIMSendInput{
			Target: "notify", Content: "永久失败",
		})
		assert.Error(t, err)
		assert.Equal(t, 1, e.adapter.attempts)
		assert.True(t, hasAuditEvent(auditEventsForBot(t, e, bot), service.BotAuditEventIMSendFailed, service.BotAuditOutcomeDenied))
	})
}

func TestBotIMSend_UntrustedApprovalGateAndForgedSource(t *testing.T) {
	e := newBotBindingTestEnv(t)
	wireBotIMPolicy(e)
	bot := e.newBot(t, e.owner1, "gate-bot")
	ch := e.newChannel(t, e.owner1, "gate-ch")
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify", Purpose: service.BotChatBindingPurposeNotify,
	})
	require.True(t, bot.MainWorkspaceID.Valid)
	mainWS := bot.MainWorkspaceID.Int64

	// Server-observed IM provenance taints the workspace.
	_, err := e.db.ExecContext(e.ctx,
		`INSERT INTO bot_workspace_provenance (workspace_id, source_type, source_ref, updated_at)
		 VALUES (?, 'external_im', 'im:1:evt', CURRENT_TIMESTAMP)
		 ON CONFLICT(workspace_id) DO UPDATE SET source_type='external_im', source_ref='im:1:evt'`, mainWS)
	require.NoError(t, err)

	// Unknown/invalid reported source is rejected; a forged trusted source is
	// ignored in favor of the server-derived untrusted provenance.
	_, err = e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Target: "notify", Content: "x", SourceType: "totally-made-up",
	})
	assert.ErrorIs(t, err, service.ErrBotAssetInvalidSource)

	res, err := e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Target: "notify", Content: "外发内容", SourceType: service.BotAssetSourceUserMessage, IdempotencyKey: "gate-1",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotIMSendStatusPendingApproval, res.Status)
	assert.True(t, res.UntrustedData)
	assert.Equal(t, service.BotAssetSourceExternalIM, res.SourceType)
	require.Greater(t, res.ApprovalRequestID, int64(0))
	reqID := res.ApprovalRequestID

	// Only the approval prompt card was pushed; the requested content was not.
	pushes := e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Contains(t, pushes[0].Text, "需要你的批准")
	assert.NotEqual(t, "外发内容", pushes[0].Text)
	require.Len(t, pushes[0].Buttons, 2)
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, service.BotApprovalKindIMSend, req.Kind)
	assert.Equal(t, "pending", req.Status)
	assert.True(t, hasAuditEvent(auditEventsForBot(t, e, bot), service.BotAuditEventIMSendPending, service.BotAuditOutcomePending))

	// Same idempotency key without approval returns the same pending request.
	again, err := e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Target: "notify", Content: "外发内容", SourceType: service.BotAssetSourceUserMessage, IdempotencyKey: "gate-1",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotIMSendStatusPendingApproval, again.Status)
	assert.Equal(t, reqID, again.ApprovalRequestID)
	assert.Len(t, e.adapter.snapshot(), 1)

	// Owner approves; retrying with approval_request_id sends exactly once.
	require.NoError(t, e.askUser.Decide(e.ctx, reqID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Labels: []string{"批准"}}},
	}))
	sent, err := e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Target: "notify", Content: "外发内容", SourceType: service.BotAssetSourceUserMessage,
		IdempotencyKey: "gate-1", ApprovalRequestID: reqID,
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotIMSendStatusSent, sent.Status)
	assert.Equal(t, 1, sent.Sent)
	pushes = e.adapter.snapshot()
	require.Len(t, pushes, 2)
	assert.Equal(t, "外发内容", pushes[1].Text)

	// The approval is single-use: reusing it is denied and audited.
	_, err = e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Target: "notify", Content: "外发内容2", ApprovalRequestID: reqID,
	})
	assert.ErrorIs(t, err, service.ErrBotPolicyApprovalInvalid)
	assert.Len(t, e.adapter.snapshot(), 2)

	// Rejected approval denies the send.
	res2, err := e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Target: "notify", Content: "第二封外发", IdempotencyKey: "gate-2",
	})
	require.NoError(t, err)
	require.Equal(t, service.BotIMSendStatusPendingApproval, res2.Status)
	require.NoError(t, e.askUser.Decide(e.ctx, res2.ApprovalRequestID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Labels: []string{"拒绝"}}},
	}))
	_, err = e.imbot.SendBotIMMessageForWorkspace(e.ctx, mainWS, service.BotIMSendInput{
		Target: "notify", Content: "第二封外发", IdempotencyKey: "gate-2",
		ApprovalRequestID: res2.ApprovalRequestID,
	})
	assert.ErrorIs(t, err, service.ErrBotIMSendApprovalDenied)
	pushes = e.adapter.snapshot()
	for _, p := range pushes {
		assert.NotEqual(t, "第二封外发", p.Text)
	}
}
