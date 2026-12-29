package service_test

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newBotGroupCommEnv(t *testing.T) (*botTestEnv, *service.BotGroupService, *recordingDeliverer) {
	t.Helper()
	e := newBotTestEnv(t)
	authz := service.NewAuthz(e.q, e.db)
	svc := service.NewBotGroupService(e.q, e.db, authz)
	svc.SetBotService(e.svc)
	deliverer := &recordingDeliverer{}
	svc.SetMessageDeliverer(deliverer)
	return e, svc, deliverer
}

func (e *botTestEnv) newCommGroup(t *testing.T, svc *service.BotGroupService, owner service.OwnerRef, name, settings string) store.BotGroup {
	t.Helper()
	g, err := svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{
		Owner: owner, Name: name, Settings: settings,
	})
	require.NoError(t, err)
	return g
}

func addCommMember(t *testing.T, e *botTestEnv, svc *service.BotGroupService, owner service.OwnerRef, groupID, botID int64) {
	t.Helper()
	_, err := svc.AddBotGroupMember(e.ctx, owner, groupID, service.AddBotGroupMemberInput{BotID: botID})
	require.NoError(t, err)
}

func auditEventsFor(t *testing.T, e *botTestEnv, svc *service.BotGroupService, owner service.OwnerRef, groupID int64) []store.BotGroupAuditEvent {
	t.Helper()
	events, err := svc.ListBotGroupAuditEvents(e.ctx, owner, groupID, 200)
	require.NoError(t, err)
	return events
}

func hasGroupAuditEvent(events []store.BotGroupAuditEvent, eventType, reason string) bool {
	for _, ev := range events {
		if ev.EventType == eventType && (reason == "" || ev.Reason == reason) {
			return true
		}
	}
	return false
}

func requireMainWorkspace(t *testing.T, bot store.Bot) int64 {
	t.Helper()
	require.True(t, bot.MainWorkspaceID.Valid, "bot %s must have a main workspace", bot.Name)
	return bot.MainWorkspaceID.Int64
}

func TestBotGroupComm_DiscoveryAndIsolation(t *testing.T) {
	e, svc, _ := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "comm-a")
	botB := e.newBot(t, e.owner1, "comm-b")
	botC := e.newBot(t, e.owner1, "comm-c")
	foreignBot := e.newBot(t, e.owner2, "comm-foreign")
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, botB)
	requireMainWorkspace(t, botC)
	requireMainWorkspace(t, foreignBot)

	group1 := e.newCommGroup(t, svc, e.owner1, "g1", `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`)
	group2 := e.newCommGroup(t, svc, e.owner1, "g2", `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`)
	foreignGroup := e.newCommGroup(t, svc, e.owner2, "foreign", `{}`)
	addCommMember(t, e, svc, e.owner1, group1.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group1.ID, botB.ID)
	addCommMember(t, e, svc, e.owner1, group1.ID, botC.ID)
	addCommMember(t, e, svc, e.owner1, group2.ID, botB.ID)
	addCommMember(t, e, svc, e.owner2, foreignGroup.ID, foreignBot.ID)

	// Bot A lists only its own group with role/member count.
	_, listBot, groups, err := svc.ListBotGroupsForWorkspace(e.ctx, botA.MainWorkspaceID.Int64)
	require.NoError(t, err)
	assert.Equal(t, botA.ID, listBot.ID)
	require.Len(t, groups, 1)
	assert.Equal(t, group1.ID, groups[0].ID)
	assert.Equal(t, "g1", groups[0].Name)
	assert.Equal(t, service.BotGroupMemberRoleMember, groups[0].Role)
	assert.Equal(t, int64(3), groups[0].MemberCount)

	// Members roster excludes self and never leaks foreign owners.
	_, _, _, members, err := svc.ListBotGroupMembersForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, group1.ID)
	require.NoError(t, err)
	require.Len(t, members, 2)
	ids := []int64{members[0].BotID, members[1].BotID}
	assert.ElementsMatch(t, []int64{botB.ID, botC.ID}, ids)
	for _, m := range members {
		assert.False(t, m.IsSelf)
		assert.True(t, m.CanReceiveMessages)
		assert.True(t, m.CanSendMessages)
		assert.Contains(t, m.Capabilities, "group_messaging")
		assert.NotEmpty(t, m.Name)
	}

	// Non-member Bot in the same owner is denied group reads (403) and audited.
	_, _, _, _, err = svc.ListBotGroupMembersForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, group2.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)
	_, _, _, err = svc.ListBotGroupMessagesForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, group2.ID, service.BotGroupMessageQuery{})
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)

	// Cross-owner group is concealed as not found (404) for all operations.
	_, _, _, _, err = svc.ListBotGroupMembersForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, foreignGroup.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)
	_, _, _, err = svc.ListBotGroupMessagesForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, foreignGroup.ID, service.BotGroupMessageQuery{})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: foreignGroup.ID, Text: "cross owner",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// Removing B from group1 revokes all member-side access and is audited.
	require.NoError(t, svc.RemoveBotGroupMember(e.ctx, e.owner1, group1.ID, botB.ID, nil))
	_, _, _, _, err = svc.ListBotGroupMembersForWorkspace(e.ctx, botB.MainWorkspaceID.Int64, group1.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)
	_, err = svc.SendBotGroupMessage(e.ctx, botB.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group1.ID, Text: "removed member",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)
	_, _, _, err = svc.ListBotGroupMessagesForWorkspace(e.ctx, botB.MainWorkspaceID.Int64, group1.ID, service.BotGroupMessageQuery{})
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)
	_, _, _, members, err = svc.ListBotGroupMembersForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, group1.ID)
	require.NoError(t, err)
	require.Len(t, members, 1)
	assert.Equal(t, botC.ID, members[0].BotID)

	events := auditEventsFor(t, e, svc, e.owner1, group1.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "sender_not_member"))
	eventsForeign := auditEventsFor(t, e, svc, e.owner1, foreignGroup.ID)
	assert.True(t, hasGroupAuditEvent(eventsForeign, service.BotGroupAuditMessageDenied, "group_not_found"))
}

func TestBotGroupComm_BroadcastVsTargetedDelivery(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "alpha")
	botB := e.newBot(t, e.owner1, "beta")
	botC := e.newBot(t, e.owner1, "gamma")
	wsB := requireMainWorkspace(t, botB)
	wsC := requireMainWorkspace(t, botC)
	group := e.newCommGroup(t, svc, e.owner1, "ops-group", `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botC.ID)

	// Broadcast: persists history, wakes nobody.
	broadcast, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "群公告：明天发布",
	})
	require.NoError(t, err)
	assert.True(t, broadcast.Broadcast)
	assert.Empty(t, broadcast.Deliveries)
	assert.Empty(t, broadcast.ToBotIDs)
	assert.NotEmpty(t, broadcast.ThreadID)
	assert.Empty(t, deliverer.calls, "broadcast must not wake any Bot")

	// Targeted single send delivers a structured envelope to B's main workspace.
	targeted, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "请 beta 检查发布清单", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	assert.False(t, targeted.Broadcast)
	assert.Equal(t, []int64{botB.ID}, targeted.ToBotIDs)
	require.Len(t, targeted.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, targeted.Deliveries[0].Status)
	assert.Equal(t, wsB, targeted.Deliveries[0].WorkspaceID)
	require.Len(t, deliverer.calls, 1)
	assert.Equal(t, wsB, deliverer.calls[0].workspaceID)
	envelope := deliverer.calls[0].content
	assert.Contains(t, envelope, "ops-group")
	assert.Contains(t, envelope, "alpha")
	assert.Contains(t, envelope, "beta")
	assert.Contains(t, envelope, "bot_group_send")
	assert.Contains(t, envelope, "thread_id")
	assert.Contains(t, envelope, "不要调用 bot_send_im_message")
	assert.Contains(t, envelope, "请 beta 检查发布清单")

	// Internal delivery must never create a pending IM origin for the target.
	var sourceRef string
	err = e.db.QueryRow(`SELECT source_ref FROM bot_workspace_provenance WHERE workspace_id = ?`, wsB).Scan(&sourceRef)
	if err == nil {
		assert.False(t, strings.HasPrefix(sourceRef, "im:origin:"), "bot group delivery must not set IM origin: %q", sourceRef)
	}

	// Multi-target + mentions: deduplicated, one message, two deliveries.
	multi, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "请一起看下",
		ToBotIDs: []int64{botB.ID, botB.ID},
		Mentions: []int64{botC.ID, botB.ID},
	})
	require.NoError(t, err)
	assert.Equal(t, []int64{botB.ID, botC.ID}, multi.ToBotIDs)
	require.Len(t, multi.Deliveries, 2)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, multi.Deliveries[0].Status)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, multi.Deliveries[1].Status)
	assert.Equal(t, wsB, multi.Deliveries[0].WorkspaceID)
	assert.Equal(t, wsC, multi.Deliveries[1].WorkspaceID)
	assert.Len(t, deliverer.calls, 3)

	// Reply inherits thread and increments hop.
	reply, err := svc.SendBotGroupMessage(e.ctx, botB.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "收到，正在检查", ReplyTo: &targeted.MessageID,
	})
	require.NoError(t, err)
	require.NotNil(t, reply.ParentMessageID)
	assert.Equal(t, targeted.MessageID, *reply.ParentMessageID)
	assert.Equal(t, targeted.ThreadID, reply.ThreadID)
	assert.Equal(t, 1, reply.Hop)
	assert.True(t, reply.Broadcast)

	reply2, err := svc.SendBotGroupMessage(e.ctx, botC.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "我也补充一点", ReplyTo: &reply.MessageID, ThreadID: reply.ThreadID,
	})
	require.NoError(t, err)
	assert.Equal(t, reply.ThreadID, reply2.ThreadID)
	assert.Equal(t, 2, reply2.Hop)

	// Idempotency: repeated key returns existing message without re-delivery.
	callsBefore := len(deliverer.calls)
	idem1, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "幂等消息", ToBotID: &botB.ID, IdempotencyKey: "idem-comm-1",
	})
	require.NoError(t, err)
	assert.False(t, idem1.Duplicated)
	assert.Len(t, deliverer.calls, callsBefore+1)
	idem2, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "幂等消息（重复）", ToBotID: &botB.ID, IdempotencyKey: "idem-comm-1",
	})
	require.NoError(t, err)
	assert.True(t, idem2.Duplicated)
	assert.Equal(t, idem1.MessageID, idem2.MessageID)
	assert.Len(t, deliverer.calls, callsBefore+1, "idempotent replay must not re-deliver")
	require.Len(t, idem2.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, idem2.Deliveries[0].Status)

	// Member history read: chronological, paginated, since_id cursor.
	_, _, messages, err := svc.ListBotGroupMessagesForWorkspace(e.ctx, botB.MainWorkspaceID.Int64, group.ID, service.BotGroupMessageQuery{})
	require.NoError(t, err)
	require.Len(t, messages, 6)
	for i := 1; i < len(messages); i++ {
		assert.Greater(t, messages[i].ID, messages[i-1].ID, "history must be chronological")
	}
	assert.Equal(t, targeted.MessageID, messages[1].ID)
	assert.Equal(t, targeted.ThreadID, messages[1].ThreadID)
	assert.Equal(t, 1, messages[3].Hop)

	_, _, limited, err := svc.ListBotGroupMessagesForWorkspace(e.ctx, botB.MainWorkspaceID.Int64, group.ID, service.BotGroupMessageQuery{Limit: 2})
	require.NoError(t, err)
	require.Len(t, limited, 2)
	assert.Equal(t, reply2.MessageID, limited[0].ID)
	assert.Equal(t, idem1.MessageID, limited[1].ID)

	_, _, older, err := svc.ListBotGroupMessagesForWorkspace(e.ctx, botB.MainWorkspaceID.Int64, group.ID, service.BotGroupMessageQuery{BeforeID: multi.MessageID})
	require.NoError(t, err)
	require.NotEmpty(t, older)
	for _, m := range older {
		assert.Less(t, m.ID, multi.MessageID)
	}

	_, _, since, err := svc.ListBotGroupMessagesForWorkspace(e.ctx, botB.MainWorkspaceID.Int64, group.ID, service.BotGroupMessageQuery{SinceID: reply.MessageID})
	require.NoError(t, err)
	require.NotEmpty(t, since)
	for _, m := range since {
		assert.Greater(t, m.ID, reply.MessageID)
	}
}

func TestBotGroupComm_GuardsAndAudit(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "guard-a")
	botB := e.newBot(t, e.owner1, "guard-b")
	botC := e.newBot(t, e.owner1, "guard-c")
	outsider := e.newBot(t, e.owner1, "guard-out")
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, botB)
	requireMainWorkspace(t, botC)
	requireMainWorkspace(t, outsider)
	group := e.newCommGroup(t, svc, e.owner1, "guard-group", `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botC.ID)

	// Self target rejected + audited.
	_, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "self", ToBotID: &botA.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageSelfTarget)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "self mention", Mentions: []int64{botA.ID},
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageSelfTarget)

	// Target not a member rejected + audited.
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "non-member target", ToBotID: &outsider.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupTargetNotMember)

	// Cross-owner target (membership row injected out-of-band) rejected.
	foreignBot := e.newBot(t, e.owner2, "foreign-target")
	_, err = e.db.Exec(`INSERT INTO bot_group_members (group_id, bot_id, role, enabled) VALUES (?, ?, 'member', 1)`, group.ID, foreignBot.ID)
	require.NoError(t, err)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "cross owner target", ToBotID: &foreignBot.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupOwnerMismatch)
	_, err = e.db.Exec(`DELETE FROM bot_group_members WHERE group_id = ? AND bot_id = ?`, group.ID, foreignBot.ID)
	require.NoError(t, err)

	// Paused target: message persisted, delivery skipped, no wakeup.
	paused := service.BotStatusPaused
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botC.ID, service.UpdateBotInput{Status: &paused})
	require.NoError(t, err)
	pausedRes, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "暂停目标", ToBotID: &botC.ID,
	})
	require.NoError(t, err)
	require.Len(t, pausedRes.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusSkipped, pausedRes.Deliveries[0].Status)
	assert.Equal(t, "target_paused", pausedRes.Deliveries[0].Reason)
	assert.Empty(t, deliverer.calls)
	_, _, history, err := svc.ListBotGroupMessagesForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, group.ID, service.BotGroupMessageQuery{})
	require.NoError(t, err)
	assert.NotEmpty(t, history, "message must stay persisted when target is paused")

	// Archived target: write rejected with a clear error.
	archived := service.BotStatusArchived
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botB.ID, service.UpdateBotInput{Status: &archived})
	require.NoError(t, err)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "归档目标", ToBotID: &botB.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupBotArchived)
	// Restore B to active for later checks.
	active := service.BotStatusActive
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botB.ID, service.UpdateBotInput{Status: &active})
	require.NoError(t, err)

	// Deliverer failure: persisted message, failed delivery recorded.
	deliverer.err = errors.New("deliver boom")
	failedRes, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "投递失败", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	require.Len(t, failedRes.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, failedRes.Deliveries[0].Status)
	assert.Equal(t, "delivery_failed", failedRes.Deliveries[0].Reason)
	_, _, history, err = svc.ListBotGroupMessagesForWorkspace(e.ctx, botA.MainWorkspaceID.Int64, group.ID, service.BotGroupMessageQuery{})
	require.NoError(t, err)
	assert.NotEmpty(t, history)
	deliverer.err = nil

	// Audit must never contain message bodies.
	secretBody := "SECRET_BODY_SHOULD_NOT_BE_AUDITED_12345"
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: secretBody,
	})
	require.NoError(t, err)
	events := auditEventsFor(t, e, svc, e.owner1, group.ID)
	require.NotEmpty(t, events)
	for _, ev := range events {
		assert.NotContains(t, ev.Details, secretBody)
	}
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageSent, ""))
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "self_target"))
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "target_not_member"))
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "target_owner_mismatch"))
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDeliveryFailed, "target_paused"))
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDeliveryFailed, "delivery_failed"))
}

func TestBotGroupComm_RateCooldownRoundHopLimits(t *testing.T) {
	e, svc, _ := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "limit-a")
	botB := e.newBot(t, e.owner1, "limit-b")
	botC := e.newBot(t, e.owner1, "limit-c")
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, botB)
	requireMainWorkspace(t, botC)

	// Per-group message rate limit.
	rateGroup := e.newCommGroup(t, svc, e.owner1, "rate-group", `{"messages_per_minute":2,"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, rateGroup.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, rateGroup.ID, botB.ID)
	for i := 0; i < 2; i++ {
		_, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
			GroupID: rateGroup.ID, Text: "msg " + msgItoa(int64(i)),
		})
		require.NoError(t, err)
	}
	_, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: rateGroup.ID, Text: "one too many",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupRateLimited)
	events := auditEventsFor(t, e, svc, e.owner1, rateGroup.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "rate_limited"))

	// Round limit: bot messages after the last user message.
	roundGroup := e.newCommGroup(t, svc, e.owner1, "round-group", `{"max_bot_messages_per_round":2,"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, roundGroup.ID, botA.ID)
	for i := 0; i < 2; i++ {
		_, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
			GroupID: roundGroup.ID, Text: "round " + msgItoa(int64(i)),
		})
		require.NoError(t, err)
	}
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: roundGroup.ID, Text: "round overflow",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupRoundLimit)
	events = auditEventsFor(t, e, svc, e.owner1, roundGroup.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "round_limit"))
	// A user message resets the round.
	_, _, err = svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: roundGroup.ID, SenderType: service.BotGroupSenderTypeUser, Content: "user reset",
	})
	require.NoError(t, err)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: roundGroup.ID, Text: "after user reset",
	})
	require.NoError(t, err)

	// Sender -> target cooldown.
	coolGroup := e.newCommGroup(t, svc, e.owner1, "cool-group", `{"sender_target_cooldown_seconds":60}`)
	addCommMember(t, e, svc, e.owner1, coolGroup.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, coolGroup.ID, botB.ID)
	addCommMember(t, e, svc, e.owner1, coolGroup.ID, botC.ID)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: coolGroup.ID, Text: "first to B", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: coolGroup.ID, Text: "second to B", ToBotID: &botB.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupTargetCooldown)
	// Different target is not throttled by A->B cooldown.
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: coolGroup.ID, Text: "first to C", ToBotID: &botC.ID,
	})
	require.NoError(t, err)
	events = auditEventsFor(t, e, svc, e.owner1, coolGroup.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "target_cooldown"))

	// Hop depth limit across a reply chain (broadcasts avoid cooldown).
	hopGroup := e.newCommGroup(t, svc, e.owner1, "hop-group", `{"max_hops":2,"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, hopGroup.ID, botA.ID)
	root, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: hopGroup.ID, Text: "root",
	})
	require.NoError(t, err)
	assert.Equal(t, 0, root.Hop)
	reply1, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: hopGroup.ID, Text: "hop1", ReplyTo: &root.MessageID,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, reply1.Hop)
	reply2, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: hopGroup.ID, Text: "hop2", ReplyTo: &reply1.MessageID,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, reply2.Hop)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: hopGroup.ID, Text: "hop3", ReplyTo: &reply2.MessageID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupHopLimit)
	events = auditEventsFor(t, e, svc, e.owner1, hopGroup.ID)
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDenied, "hop_limit"))
}

func TestBotGroupComm_OrgOwnerAndEnvelopeShape(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	for _, stmt := range []string{
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (10,'org-a','Org A',1)`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,1,'owner')`,
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (11,'org-b','Org B',3)`,
	} {
		_, err := e.db.Exec(stmt)
		require.NoError(t, err)
	}
	orgA := service.OwnerRef{Type: "org", ID: 10}
	orgB := service.OwnerRef{Type: "org", ID: 11}
	botA := e.newBot(t, orgA, "org-bot-a")
	botB := e.newBot(t, orgA, "org-bot-b")
	otherOrgBot := e.newBot(t, orgB, "org-b-bot")
	wsB := requireMainWorkspace(t, botB)
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, otherOrgBot)

	group := e.newCommGroup(t, svc, orgA, "org-group", `{"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, orgA, group.ID, botA.ID)
	addCommMember(t, e, svc, orgA, group.ID, botB.ID)
	// Cross-org bot cannot join the group.
	_, err := svc.AddBotGroupMember(e.ctx, orgA, group.ID, service.AddBotGroupMemberInput{BotID: otherOrgBot.ID})
	assert.ErrorIs(t, err, service.ErrBotGroupOwnerMismatch)

	_, _, groups, err := svc.ListBotGroupsForWorkspace(e.ctx, botA.MainWorkspaceID.Int64)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, group.ID, groups[0].ID)

	res, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "org collaboration", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	require.Len(t, res.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, res.Deliveries[0].Status)
	assert.Equal(t, wsB, res.Deliveries[0].WorkspaceID)
	require.Len(t, deliverer.calls, 1)
	assert.Contains(t, deliverer.calls[0].content, "org-group")

	// Org B bot cannot access Org A's group (concealed 404).
	_, _, _, _, err = svc.ListBotGroupMembersForWorkspace(e.ctx, otherOrgBot.MainWorkspaceID.Int64, group.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// Verify structured metadata persisted on the group message.
	var metaRaw string
	require.NoError(t, e.db.QueryRow(`SELECT metadata FROM bot_group_messages WHERE id = ?`, res.MessageID).Scan(&metaRaw))
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(metaRaw), &meta))
	assert.Equal(t, res.ThreadID, meta["thread_id"])
	assert.Equal(t, float64(0), meta["hop"])
	assert.Equal(t, false, meta["broadcast"])
	assert.NotEmpty(t, meta["deliveries"])
}

func TestBotGroupComm_ConcurrentIdempotentSendDeliversOnce(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	e.db.SetMaxOpenConns(1)
	botA := e.newBot(t, e.owner1, "conc-a")
	botB := e.newBot(t, e.owner1, "conc-b")
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, botB)
	group := e.newCommGroup(t, svc, e.owner1, "conc-group", `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)

	const workers = 4
	results := make([]service.BotGroupSendResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
				GroupID: group.ID, Text: "concurrent idempotent", ToBotID: &botB.ID,
				IdempotencyKey: "conc-idem-1",
			})
		}(i)
	}
	wg.Wait()
	dups := 0
	for i := 0; i < workers; i++ {
		require.NoError(t, errs[i])
		assert.Equal(t, results[0].MessageID, results[i].MessageID)
		if results[i].Duplicated {
			dups++
		}
	}
	assert.Equal(t, workers-1, dups, "exactly one call should create the message")
	assert.Len(t, deliverer.calls, 1, "idempotent concurrent send must deliver once")
}
