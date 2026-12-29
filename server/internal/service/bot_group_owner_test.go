package service_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotGroupOwnerSend_BroadcastAndTargetedDelivery(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	_, err := e.db.Exec(`INSERT INTO users (id, username, password_hash, display_name, role) VALUES (1,'owner-one','x','Owner One','member')`)
	require.NoError(t, err)

	botA := e.newBot(t, e.owner1, "owner-a")
	botB := e.newBot(t, e.owner1, "owner-b")
	botC := e.newBot(t, e.owner1, "owner-c")
	wsB := requireMainWorkspace(t, botB)
	wsC := requireMainWorkspace(t, botC)
	group := e.newCommGroup(t, svc, e.owner1, "owner-group", `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botC.ID)

	// Untargeted owner message: broadcast persists as sender_type=user and
	// wakes nobody.
	broadcast, err := svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "Owner 群公告：今天同步进度",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotGroupSenderTypeUser, broadcast.Message.SenderType)
	assert.True(t, broadcast.Message.SenderUserID.Valid)
	assert.Equal(t, int64(1), broadcast.Message.SenderUserID.Int64)
	assert.False(t, broadcast.Message.SenderBotID.Valid)
	assert.False(t, broadcast.Message.ToBotID.Valid)
	assert.True(t, broadcast.Broadcast)
	assert.Empty(t, broadcast.ToBotIDs)
	assert.Empty(t, broadcast.Deliveries)
	assert.Empty(t, deliverer.calls, "owner broadcast must not wake any Bot")

	// Explicit to_bot_id wakes the target and persists delivery summary.
	targeted, err := svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "请 owner-b 检查发布清单", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotGroupSenderTypeUser, targeted.Message.SenderType)
	assert.False(t, targeted.Broadcast)
	assert.Equal(t, []int64{botB.ID}, targeted.ToBotIDs)
	require.True(t, targeted.Message.ToBotID.Valid)
	assert.Equal(t, botB.ID, targeted.Message.ToBotID.Int64)
	require.Len(t, targeted.Deliveries, 1)
	assert.Equal(t, botB.ID, targeted.Deliveries[0].BotID)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, targeted.Deliveries[0].Status)
	assert.Equal(t, wsB, targeted.Deliveries[0].WorkspaceID)
	require.Len(t, deliverer.calls, 1)
	assert.Equal(t, wsB, deliverer.calls[0].workspaceID)
	assert.Contains(t, deliverer.calls[0].content, "Owner One")
	assert.Contains(t, deliverer.calls[0].content, "请 owner-b 检查发布清单")
	assert.Contains(t, deliverer.calls[0].content, "bot_group_send")
	assert.Contains(t, deliverer.calls[0].content, "不要调用 bot_send_im_message")

	// Mentions wake each mentioned member Bot, deduplicated.
	mentions, err := svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "请一起看下",
		ToBotID: &botB.ID, Mentions: []int64{botC.ID, botB.ID, botC.ID},
	})
	require.NoError(t, err)
	assert.Equal(t, []int64{botB.ID, botC.ID}, mentions.ToBotIDs)
	require.Len(t, mentions.Deliveries, 2)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, mentions.Deliveries[0].Status)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, mentions.Deliveries[1].Status)
	assert.Equal(t, wsB, mentions.Deliveries[0].WorkspaceID)
	assert.Equal(t, wsC, mentions.Deliveries[1].WorkspaceID)
	assert.Len(t, deliverer.calls, 3)

	// Persisted metadata carries thread/broadcast/to_bot_ids/deliveries.
	var metaRaw string
	require.NoError(t, e.db.QueryRow(`SELECT metadata FROM bot_group_messages WHERE id = ?`, mentions.Message.ID).Scan(&metaRaw))
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(metaRaw), &meta))
	assert.NotEmpty(t, meta["thread_id"])
	assert.Equal(t, float64(0), meta["hop"])
	assert.Equal(t, false, meta["broadcast"])
	assert.NotEmpty(t, meta["to_bot_ids"])
	assert.NotEmpty(t, meta["deliveries"])

	// Audit never contains message bodies.
	events := auditEventsFor(t, e, svc, e.owner1, group.ID)
	require.NotEmpty(t, events)
	for _, ev := range events {
		assert.NotContains(t, ev.Details, "Owner 群公告：今天同步进度")
		assert.NotContains(t, ev.Details, "请 owner-b 检查发布清单")
	}
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageSent, ""))
	assert.True(t, hasGroupAuditEvent(events, service.BotGroupAuditMessageDelivered, ""))
}

func TestBotGroupOwnerSend_ValidationAndGuards(t *testing.T) {
	e, svc, deliverer := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "val-a")
	botB := e.newBot(t, e.owner1, "val-b")
	outsider := e.newBot(t, e.owner1, "val-out")
	foreignBot := e.newBot(t, e.owner2, "val-foreign")
	requireMainWorkspace(t, botA)
	requireMainWorkspace(t, botB)
	requireMainWorkspace(t, outsider)
	requireMainWorkspace(t, foreignBot)
	group := e.newCommGroup(t, svc, e.owner1, "val-group", `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)
	addCommMember(t, e, svc, e.owner1, group.ID, botB.ID)

	// Empty and over-length content rejected.
	_, err := svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{GroupID: group.ID, Content: "   "})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageEmpty)
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: strings.Repeat("a", 32*1024+1),
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageTooLong)

	// Target must be an active member and same owner.
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "non-member", ToBotID: &outsider.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupTargetNotMember)
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "cross owner", ToBotID: &foreignBot.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupTargetNotMember)
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "bad mention", Mentions: []int64{0},
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageInvalidTarget)

	// Cross-owner group concealed as not found.
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner2, 2, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "cross owner group",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// Paused target: message persisted, delivery skipped.
	paused := service.BotStatusPaused
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botB.ID, service.UpdateBotInput{Status: &paused})
	require.NoError(t, err)
	pausedRes, err := svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "paused target", ToBotID: &botB.ID,
	})
	require.NoError(t, err)
	require.Len(t, pausedRes.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusSkipped, pausedRes.Deliveries[0].Status)
	assert.Equal(t, "target_paused", pausedRes.Deliveries[0].Reason)
	assert.Empty(t, deliverer.calls)
	active := service.BotStatusActive
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botB.ID, service.UpdateBotInput{Status: &active})
	require.NoError(t, err)

	// Archived target rejected.
	archived := service.BotStatusArchived
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botA.ID, service.UpdateBotInput{Status: &archived})
	require.NoError(t, err)
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "archived target", ToBotID: &botA.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupBotArchived)
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, botA.ID, service.UpdateBotInput{Status: &active})
	require.NoError(t, err)

	// Archived group rejects new messages.
	archivedGroup := e.newCommGroup(t, svc, e.owner1, "archived-group", `{}`)
	archStatus := service.BotGroupStatusArchived
	_, err = svc.UpdateBotGroup(e.ctx, e.owner1, archivedGroup.ID, service.UpdateBotGroupInput{Status: &archStatus})
	require.NoError(t, err)
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: archivedGroup.ID, Content: "into archived",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)
}

func TestBotGroupOwnerSend_ResetsBotRoundLimit(t *testing.T) {
	e, svc, _ := newBotGroupCommEnv(t)
	botA := e.newBot(t, e.owner1, "round-a")
	requireMainWorkspace(t, botA)
	group := e.newCommGroup(t, svc, e.owner1, "round-owner", `{"max_bot_messages_per_round":1,"sender_target_cooldown_seconds":0}`)
	addCommMember(t, e, svc, e.owner1, group.ID, botA.ID)

	_, err := svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "bot first",
	})
	require.NoError(t, err)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "bot second",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupRoundLimit)

	// An owner message starts a new round.
	_, err = svc.SendOwnerBotGroupMessage(e.ctx, e.owner1, 1, service.BotGroupOwnerSendInput{
		GroupID: group.ID, Content: "Owner 继续",
	})
	require.NoError(t, err)
	_, err = svc.SendBotGroupMessage(e.ctx, botA.MainWorkspaceID.Int64, service.BotGroupSendInput{
		GroupID: group.ID, Text: "bot after owner",
	})
	require.NoError(t, err)
}
