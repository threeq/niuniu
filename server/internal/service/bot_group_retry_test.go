package service_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func storedDeliveries(t *testing.T, e *botTestEnv, msgID int64) []service.BotGroupMessageDelivery {
	t.Helper()
	var metaRaw string
	require.NoError(t, e.db.QueryRow(`SELECT metadata FROM bot_group_messages WHERE id = ?`, msgID).Scan(&metaRaw))
	var meta struct {
		Deliveries []service.BotGroupMessageDelivery `json:"deliveries"`
	}
	require.NoError(t, json.Unmarshal([]byte(metaRaw), &meta))
	return meta.Deliveries
}

func deliveryForBot(deliveries []service.BotGroupMessageDelivery, botID int64) *service.BotGroupMessageDelivery {
	for i := range deliveries {
		if deliveries[i].BotID == botID {
			return &deliveries[i]
		}
	}
	return nil
}

func TestBotGroupRetry_DeliveryFailureVisibleAndRetrySucceeds(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "retry-a")
	botB := e.newBot(t, e.owner1, "retry-b")
	wsB := requireMainWorkspace(t, botB)
	group := e.newCommGroup(t, svc, e.owner1, "retry-group", `{"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)

	secretBody := "RETRY_SECRET_BODY_98765"
	deliverer.err = errors.New("deliver boom")
	failed, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: secretBody, ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	require.Len(t, failed.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, failed.Deliveries[0].Status)
	assert.Equal(t, "delivery_failed", failed.Deliveries[0].Reason)

	// Failure is visible in persisted metadata and audited.
	deliveries := storedDeliveries(t, e, failed.MessageID)
	require.Len(t, deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, deliveries[0].Status)
	assert.Equal(t, "delivery_failed", deliveries[0].Reason)
	events := auditEventsFor(t, e, svc, e.owner1, group.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDeliveryFailed, "delivery_failed"))

	// Retry succeeds and re-delivers exactly once with the original content.
	deliverer.err = nil
	callsBefore := len(deliverer.calls)
	res, err := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: failed.MessageID, ActorUserID: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, failed.MessageID, res.MessageID)
	require.Len(t, res.Retried, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, res.Retried[0].Status)
	assert.Equal(t, wsB, res.Retried[0].WorkspaceID)
	assert.Equal(t, 1, res.Retried[0].RetryCount)
	assert.NotEmpty(t, res.Retried[0].LastRetryAt)
	require.Len(t, deliverer.calls, callsBefore+1)
	assert.Equal(t, wsB, deliverer.calls[len(deliverer.calls)-1].workspaceID)
	assert.Contains(t, deliverer.calls[len(deliverer.calls)-1].content, secretBody)

	// Persisted metadata reflects the successful retry.
	deliveries = storedDeliveries(t, e, failed.MessageID)
	require.Len(t, deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, deliveries[0].Status)
	assert.Equal(t, 1, deliveries[0].RetryCount)
	assert.NotEmpty(t, deliveries[0].LastRetryAt)
	assert.Empty(t, deliveries[0].Reason)

	// Audit records the retry without leaking the message body.
	events = auditEventsFor(t, e, svc, e.owner1, group.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDeliveryRetried, ""))
	for _, ev := range events {
		assert.NotContains(t, ev.Details, secretBody)
	}

	// Idempotent repeat: already delivered target is never re-delivered.
	callsBefore = len(deliverer.calls)
	again, err := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: failed.MessageID, ActorUserID: 1,
	})
	require.NoError(t, err)
	assert.Empty(t, again.Retried)
	assert.Len(t, deliverer.calls, callsBefore)

	targeted, err := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: failed.MessageID, TargetBotID: &botB.ID, ActorUserID: 1,
	})
	require.NoError(t, err)
	assert.Empty(t, targeted.Retried)
	assert.Equal(t, []int64{botB.ID}, targeted.SkippedBotIDs)
	assert.Len(t, deliverer.calls, callsBefore, "delivered target must not be re-delivered")
}

func TestBotGroupRetry_OnlyRetriesFailedTargets(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "multi-a")
	botB := e.newBot(t, e.owner1, "multi-b")
	botC := e.newBot(t, e.owner1, "multi-c")
	wsB := requireMainWorkspace(t, botB)
	wsC := requireMainWorkspace(t, botC)
	group := e.newCommGroup(t, svc, e.owner1, "multi-group", `{"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botC.ID)

	// Both targets fail on the initial send.
	deliverer.err = errors.New("boom")
	sent, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "please both handle", ToBotIDs: []int64{botB.ID, botC.ID},
	})
	require.NoError(t, err)
	require.Len(t, sent.Deliveries, 2)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, sent.Deliveries[0].Status)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, sent.Deliveries[1].Status)

	// Retry only Bot B: only B is called, C stays failed.
	deliverer.err = nil
	callsBefore := len(deliverer.calls)
	res, err := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sent.MessageID, TargetBotID: &botB.ID, ActorUserID: 1,
	})
	require.NoError(t, err)
	require.Len(t, res.Retried, 1)
	assert.Equal(t, botB.ID, res.Retried[0].BotID)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, res.Retried[0].Status)
	require.Len(t, deliverer.calls, callsBefore+1)
	assert.Equal(t, wsB, deliverer.calls[len(deliverer.calls)-1].workspaceID)

	deliveries := storedDeliveries(t, e, sent.MessageID)
	bDelivery := deliveryForBot(deliveries, botB.ID)
	cDelivery := deliveryForBot(deliveries, botC.ID)
	require.NotNil(t, bDelivery)
	require.NotNil(t, cDelivery)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, bDelivery.Status)
	assert.Equal(t, 1, bDelivery.RetryCount)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, cDelivery.Status)
	assert.Equal(t, 0, cDelivery.RetryCount)

	// Retry-all now only retries C; B is untouched.
	callsBefore = len(deliverer.calls)
	all, err := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sent.MessageID, ActorUserID: 1,
	})
	require.NoError(t, err)
	require.Len(t, all.Retried, 1)
	assert.Equal(t, botC.ID, all.Retried[0].BotID)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, all.Retried[0].Status)
	require.Len(t, deliverer.calls, callsBefore+1)
	assert.Equal(t, wsC, deliverer.calls[len(deliverer.calls)-1].workspaceID)

	deliveries = storedDeliveries(t, e, sent.MessageID)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, deliveryForBot(deliveries, botB.ID).Status)
	assert.Equal(t, 1, deliveryForBot(deliveries, botB.ID).RetryCount)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, deliveryForBot(deliveries, botC.ID).Status)
	assert.Equal(t, 1, deliveryForBot(deliveries, botC.ID).RetryCount)

	// Second retry-all is a no-op.
	callsBefore = len(deliverer.calls)
	noop, err := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sent.MessageID, ActorUserID: 1,
	})
	require.NoError(t, err)
	assert.Empty(t, noop.Retried)
	assert.Len(t, deliverer.calls, callsBefore)
}

func TestBotGroupRetry_TargetStateAndPermissionValidation(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "val-a")
	botB := e.newBot(t, e.owner1, "val-b")
	botC := e.newBot(t, e.owner1, "val-c")
	outsider := e.newBot(t, e.owner1, "val-out")
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, botB)
	requireMainWorkspace(t, botC)
	requireMainWorkspace(t, outsider)
	group := e.newCommGroup(t, svc, e.owner1, "val-group", `{"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botC.ID)

	// Paused target: persisted as skipped; retry returns explicit error.
	paused := service.BotStatusPaused
	_, err := e.svc.UpdateBot(e.ctx, e.owner1, botC.ID, service.UpdateBotInput{Status: &paused})
	require.NoError(t, err)
	sentPaused, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "paused msg", ToBotID: &botC.ID,
	})
	require.NoError(t, err)
	require.Len(t, sentPaused.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusSkipped, sentPaused.Deliveries[0].Status)
	assert.Equal(t, "target_paused", sentPaused.Deliveries[0].Reason)

	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sentPaused.MessageID, TargetBotID: &botC.ID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupBotPaused)
	assert.Empty(t, deliverer.calls)
	events := auditEventsFor(t, e, svc, e.owner1, group.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "target_paused"))

	// After resuming, the skipped delivery can be retried successfully.
	active := service.BotStatusActive
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botC.ID, service.UpdateBotInput{Status: &active})
	require.NoError(t, err)
	resumed, err := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sentPaused.MessageID, TargetBotID: &botC.ID, ActorUserID: 1,
	})
	require.NoError(t, err)
	require.Len(t, resumed.Retried, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, resumed.Retried[0].Status)
	assert.Equal(t, 1, resumed.Retried[0].RetryCount)

	// Failed delivery then target archived -> explicit archived error.
	deliverer.err = errors.New("boom")
	sentFailed, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "archived later", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	archived := service.BotStatusArchived
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botB.ID, service.UpdateBotInput{Status: &archived})
	require.NoError(t, err)
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sentFailed.MessageID, TargetBotID: &botB.ID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupBotArchived)
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botB.ID, service.UpdateBotInput{Status: &active})
	require.NoError(t, err)

	// Non-member target: removing the target from the group blocks retry.
	require.NoError(t, svc.RemoveBotGroupMember(e.ctx, e.owner1, group.ID, botB.ID, nil))
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sentFailed.MessageID, TargetBotID: &botB.ID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupTargetNotMember)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)

	// Target not addressed by the message is rejected.
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sentFailed.MessageID, TargetBotID: &botA.ID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageInvalidTarget)

	// Cross-owner access is concealed as not found.
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner2, GroupID: group.ID, MessageID: sentFailed.MessageID, ActorUserID: 2,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// Broadcast message has no deliveries to retry.
	broadcast, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "broadcast only",
	})
	require.NoError(t, err)
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: broadcast.MessageID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupNothingToRetry)

	// Cross-group message id is not found under another group.
	otherGroup := e.newCommGroup(t, svc, e.owner1, "other-val-group", `{"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, otherGroup.ID, botA.ID)
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: otherGroup.ID, MessageID: sentFailed.MessageID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageNotFound)
}

func TestBotGroupRetry_RetryLimitAndAudit(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "limit-a")
	botB := e.newBot(t, e.owner1, "limit-b")
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, botB)
	group := e.newCommGroup(t, svc, e.owner1, "limit-group", `{"sender_target_cooldown_seconds":0,"delivery_max_retries":2}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)

	deliverer.err = errors.New("always fail")
	sent, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "will keep failing", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	require.Len(t, sent.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, sent.Deliveries[0].Status)

	callsAfterSend := len(deliverer.calls)
	for i := 1; i <= 2; i++ {
		res, rerr := svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
			Owner: e.owner1, GroupID: group.ID, MessageID: sent.MessageID, TargetBotID: &botB.ID, ActorUserID: 1,
		})
		require.NoError(t, rerr)
		require.Len(t, res.Retried, 1)
		assert.Equal(t, service.BotGroupDeliveryStatusFailed, res.Retried[0].Status)
		assert.Equal(t, i, res.Retried[0].RetryCount)
	}
	assert.Len(t, deliverer.calls, callsAfterSend+2)

	// Third retry exceeds the configured cap and does not call the deliverer.
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sent.MessageID, TargetBotID: &botB.ID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupDeliveryRetryLimit)
	assert.Len(t, deliverer.calls, callsAfterSend+2)

	// Retry-all with only an exhausted target also fails the cap.
	_, err = svc.RetryBotGroupDelivery(e.ctx, service.BotGroupRetryDeliveryInput{
		Owner: e.owner1, GroupID: group.ID, MessageID: sent.MessageID, ActorUserID: 1,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupDeliveryRetryLimit)
	assert.Len(t, deliverer.calls, callsAfterSend+2)

	deliveries := storedDeliveries(t, e, sent.MessageID)
	require.Len(t, deliveries, 1)
	assert.Equal(t, 2, deliveries[0].RetryCount)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, deliveries[0].Status)

	events := auditEventsFor(t, e, svc, e.owner1, group.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDeliveryRetryFailed, "delivery_failed"))
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "retry_limit_reached"))
	for _, ev := range events {
		assert.NotContains(t, ev.Details, "will keep failing")
	}
}

func TestBotGroupRetry_WorkspaceScopedMemberCheck(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "ws-a")
	botB := e.newBot(t, e.owner1, "ws-b")
	outsider := e.newBot(t, e.owner1, "ws-out")
	foreign := e.newBot(t, e.owner2, "ws-foreign")
	requireMainWorkspace(t, botB)
	requireMainWorkspace(t, outsider)
	requireMainWorkspace(t, foreign)
	group := e.newCommGroup(t, svc, e.owner1, "ws-group", `{"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)

	deliverer.err = errors.New("boom")
	sent, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "workspace retry", ToBotID: &botB.ID,
	})
	require.NoError(t, err)

	deliverer.err = nil
	_, actor, res, err := svc.RetryBotGroupDeliveryForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, group.ID, sent.MessageID, nil)
	require.NoError(t, err)
	assert.Equal(t, botA.ID, actor.ID)
	require.Len(t, res.Retried, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, res.Retried[0].Status)

	// Non-member bot workspace is rejected and audited.
	_, _, _, err = svc.RetryBotGroupDeliveryForWorkspace(e.ctx, outsider.MainWorkspaceID.Int64, group.ID, sent.MessageID, nil)
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)

	// Cross-owner bot workspace is concealed as not found.
	_, _, _, err = svc.RetryBotGroupDeliveryForWorkspace(e.ctx, foreign.MainWorkspaceID.Int64, group.ID, sent.MessageID, nil)
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// Audit uses the calling Bot as actor.
	events := auditEventsFor(t, e, svc, e.owner1, group.ID)
	foundRetriedByBot := false
	for _, ev := range events {
		if ev.EventType == service.BotGroupAuditMessageDeliveryRetried && ev.ActorBotID.Valid && ev.ActorBotID.Int64 == botA.ID {
			foundRetriedByBot = true
		}
	}
	assert.True(t, foundRetriedByBot)
}
