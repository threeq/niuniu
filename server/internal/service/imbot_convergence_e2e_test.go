package service_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func convergenceTaskCount(t *testing.T, e *botBindingTestEnv, owner service.OwnerRef, botID int64) int {
	t.Helper()
	tasks, err := e.svc.ListBotTasks(e.ctx, owner, botID, service.BotTaskListFilter{})
	require.NoError(t, err)
	return len(tasks)
}

// TestIMConvergence_ScenarioA_SharedConnectionMultiChatRouting verifies that a
// single Owner-level channel connection can route different chats to different
// Bots (engineering group → Bot A, support group → Bot B), each task carrying
// its own default project and IM origin.
func TestIMConvergence_ScenarioA_SharedConnectionMultiChatRouting(t *testing.T) {
	e := newBotBindingTestEnv(t)
	botA := e.newBot(t, e.owner1, "研发 Bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	botB := e.newBot(t, e.owner1, "客服 Bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p2.ID)
		in.ProjectIDs = []int64{e.p2.ID}
	})
	ch := e.newChannel(t, e.owner1, "shared-owner-connection")
	e.ownerActor(t, ch.ID, "u_owner")

	e.createBinding(t, e.owner1, botA.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_engineering", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
		DefaultProjectID: int64Ptr(e.p1.ID),
	})
	e.createBinding(t, e.owner1, botB.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_support", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
		DefaultProjectID: int64Ptr(e.p2.ID),
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_engineering", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, Text: "修复构建", MessageExtID: "om_dev_1",
		EventID: "scenA-1", Kind: "message",
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_support", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, Text: "客户退款问题", MessageExtID: "om_sup_1",
		EventID: "scenA-2", Kind: "message",
	})

	require.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, botA.ID))
	require.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, botB.ID))

	tasksA, err := e.svc.ListBotTasks(e.ctx, e.owner1, botA.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Contains(t, tasksA[0].Title, "修复构建")
	assert.Equal(t, e.p1.ID, tasksA[0].ProjectID.Int64)
	assert.Contains(t, tasksA[0].Metadata, `"chat_id":"oc_engineering"`)
	assert.Contains(t, tasksA[0].Metadata, `"sender_id":"u_owner"`)

	tasksB, err := e.svc.ListBotTasks(e.ctx, e.owner1, botB.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Contains(t, tasksB[0].Title, "客户退款问题")
	assert.Equal(t, e.p2.ID, tasksB[0].ProjectID.Int64)
	assert.Contains(t, tasksB[0].Metadata, `"chat_id":"oc_support"`)

	// Redelivery of the same event id is idempotent (no duplicate task).
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_engineering", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, Text: "修复构建", MessageExtID: "om_dev_1",
		EventID: "scenA-1", Kind: "message",
	})
	assert.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, botA.ID))
}

// TestIMConvergence_ScenarioB_MultiAppMultiBotGroup verifies the multi-Bot
// group rules: one external group with two connections/apps bound to different
// Bots; @mention of a connection's Bot triggers only that Bot; unmentioned
// messages are never immediate triggers (observe-only/silent); always is
// rejected when multiple Bots share the group; platforms without ambient group
// message support degrade to mention-only; and Bot-authored messages never
// trigger another Bot.
func TestIMConvergence_ScenarioB_MultiAppMultiBotGroup(t *testing.T) {
	e := newBotBindingTestEnv(t)
	botA := e.newBot(t, e.owner1, "群 Bot A", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	botB := e.newBot(t, e.owner1, "群 Bot B", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p2.ID)
		in.ProjectIDs = []int64{e.p2.ID}
	})
	chA := e.newChannel(t, e.owner1, "app-a")
	chB := e.newChannel(t, e.owner1, "app-b")
	e.ownerActor(t, chA.ID, "u_owner")
	e.ownerActor(t, chB.ID, "u_owner")

	// Bot A on connection A handles mentions and replies via main conversation;
	// Bot B on connection B is an observe binding.
	e.createBinding(t, e.owner1, botA.ID, service.CreateBotChatBindingInput{
		ChannelID: chA.ID, ExternalChatID: "oc_group_x", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerMention,
		DefaultProjectID: int64Ptr(e.p1.ID),
	})
	observeCfg := service.DefaultBotObserveConfig()
	e.observeBinding(t, e.owner1, botB.ID, service.CreateBotChatBindingInput{
		ChannelID: chB.ID, ExternalChatID: "oc_group_x", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeObserve, TriggerMode: service.BotChatBindingTriggerObserve,
		DefaultProjectID: int64Ptr(e.p2.ID), ObserveConfig: observeConfigJSON(t, observeCfg),
	})

	// Multi-Bot group forbids trigger_mode=always for non-notify bindings.
	_, err := e.svc.CreateBotChatBinding(e.ctx, e.owner1, botB.ID, service.CreateBotChatBindingInput{
		ChannelID: chB.ID, ExternalChatID: "oc_group_x", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, service.ErrBotChatBindingMultiBotAlways) ||
		errors.Is(err, service.ErrBotChatBindingDuplicate), "unexpected error: %v", err)

	// @mention on connection A → only Bot A responds (main conversation).
	beforeDeliver := len(e.deliverer.snapshot())
	e.imbot.HandleInbound(e.ctx, observeGroupEvent(chA.ID, "oc_group_x", "scenB-1", "u_owner", "Bot A 帮我看看", true))
	calls := e.deliverer.snapshot()
	require.Len(t, calls, beforeDeliver+1)
	assert.Equal(t, botA.MainWorkspaceID.Int64, calls[len(calls)-1].WorkspaceID)
	assert.Equal(t, 0, convergenceTaskCount(t, e, e.owner1, botB.ID))

	// @mention on connection B → only Bot B responds (observe respond mode task).
	e.imbot.HandleInbound(e.ctx, observeGroupEvent(chB.ID, "oc_group_x", "scenB-2", "u_owner", "Bot B 帮我处理", true))
	require.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, botB.ID))
	afterB := e.deliverer.snapshot()
	require.Len(t, afterB, beforeDeliver+2)
	assert.Equal(t, botA.MainWorkspaceID.Int64, afterB[beforeDeliver].WorkspaceID)
	assert.NotEqual(t, botA.MainWorkspaceID.Int64, afterB[len(afterB)-1].WorkspaceID,
		"Bot B must not deliver to Bot A's main conversation")
	// The addressed message is recorded as untrusted observation context.
	msgs, err := e.svc.ListBotObserveMessages(e.ctx, e.owner1, botB.ID, service.BotObserveMessageFilter{ExternalChatID: "oc_group_x"})
	require.NoError(t, err)
	require.NotEmpty(t, msgs)
	assert.Equal(t, service.BotObserveTrustUntrusted, msgs[0].TrustLevel)
	assert.True(t, msgs[0].Addressed)

	// Unmentioned message on connection A → Bot A (mention-only main binding)
	// stays silent (no new delivery, no task); no stray Bot B processing.
	e.imbot.HandleInbound(e.ctx, observeGroupEvent(chA.ID, "oc_group_x", "scenB-3", "u_owner", "大家随便聊聊", false))
	assert.Len(t, e.deliverer.snapshot(), len(afterB))
	assert.Equal(t, 0, convergenceTaskCount(t, e, e.owner1, botA.ID))

	// Unmentioned message on connection B: Lark ambient delivery is not opted in
	// yet → platform capability degrades to mention-only (no observation row).
	beforeMsgs, err := e.svc.ListBotObserveMessages(e.ctx, e.owner1, botB.ID, service.BotObserveMessageFilter{Limit: 500})
	require.NoError(t, err)
	e.imbot.HandleInbound(e.ctx, observeGroupEvent(chB.ID, "oc_group_x", "scenB-4", "u_owner", "群里的背景讨论", false))
	afterMsgs, err := e.svc.ListBotObserveMessages(e.ctx, e.owner1, botB.ID, service.BotObserveMessageFilter{Limit: 500})
	require.NoError(t, err)
	assert.Len(t, afterMsgs, len(beforeMsgs), "degraded channel must not record ambient chatter")
	assert.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, botB.ID), "proactive speech is off by default")

	// Opting the channel into all-group-message delivery enables ambient
	// observation as untrusted data, still without proactive speech.
	require.NoError(t, e.imbot.SetChannelReceiveAllGroupMessages(e.ctx, e.owner1, chB.ID, true))
	e.imbot.HandleInbound(e.ctx, observeGroupEvent(chB.ID, "oc_group_x", "scenB-5", "u_owner", "背景讨论：接口超时", false))
	afterMsgs, err = e.svc.ListBotObserveMessages(e.ctx, e.owner1, botB.ID, service.BotObserveMessageFilter{Limit: 500})
	require.NoError(t, err)
	require.Len(t, afterMsgs, len(beforeMsgs)+1)
	assert.Equal(t, service.BotObserveTrustUntrusted, afterMsgs[0].TrustLevel)
	assert.False(t, afterMsgs[0].Addressed)
	assert.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, botB.ID))

	// WeChat cannot deliver all group messages: enabling the capability is
	// rejected instead of faking support.
	wx := e.newChannelOfType(t, e.owner1, "wechat-app", "wechat")
	err = e.imbot.SetChannelReceiveAllGroupMessages(e.ctx, e.owner1, wx.ID, true)
	assert.ErrorIs(t, err, service.ErrChannelCapabilityUnsupported)

	// Bot-authored messages never trigger any Bot (loop prevention).
	botEvent := observeGroupEvent(chB.ID, "oc_group_x", "scenB-6", "bot:some-other-bot", "@Bot B 自动回复", true)
	botEvent.ActorIsBot = true
	e.imbot.HandleInbound(e.ctx, botEvent)
	assert.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, botB.ID))
	assert.Len(t, e.deliverer.snapshot(), len(afterB))
}

// TestIMConvergence_AllowlistPendingAndOwnerIsolation covers the fail-closed
// allowlist (Owner always allowed, empty allowlist = Owner only), pending chat
// request dedupe/approve/reject, and cross-owner isolation.
func TestIMConvergence_AllowlistPendingAndOwnerIsolation(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "准入 Bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.newChannel(t, e.owner1, "acl-ch")
	e.ownerActor(t, ch.ID, "u_owner")

	// Allowlist binding: listed non-owner allowed, unlisted denied, owner always allowed.
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_acl", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
		Allowlist: json.RawMessage(`["u_listed"]`),
	})
	send := func(chat, actor, eventID, text string) {
		e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
			ChannelID: ch.ID, ChatExtID: chat, ActorExtID: actor, Text: text,
			MessageExtID: "om_" + eventID, EventID: eventID, Kind: "message", IsGroup: true,
		})
	}
	send("oc_acl", "u_listed", "acl-1", "listed request")
	require.Equal(t, 1, convergenceTaskCount(t, e, e.owner1, bot.ID))
	send("oc_acl", "u_owner", "acl-2", "owner request")
	require.Equal(t, 2, convergenceTaskCount(t, e, e.owner1, bot.ID))
	send("oc_acl", "u_stranger", "acl-3", "stranger request")
	assert.Equal(t, 2, convergenceTaskCount(t, e, e.owner1, bot.ID), "non-allowlisted actor must not trigger")
	// Attempt with wildcard-like value is rejected (no wildcard support).
	send("oc_acl", "*", "acl-4", "wildcard attempt")
	assert.Equal(t, 2, convergenceTaskCount(t, e, e.owner1, bot.ID))

	// Empty allowlist = Owner only.
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_owner_only", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
		Allowlist: json.RawMessage(`[]`),
	})
	send("oc_owner_only", "u_other", "acl-5", "not owner")
	assert.Equal(t, 2, convergenceTaskCount(t, e, e.owner1, bot.ID))
	send("oc_owner_only", "u_owner", "acl-6", "owner only")
	assert.Equal(t, 3, convergenceTaskCount(t, e, e.owner1, bot.ID))

	// Denied attempts are audited.
	deniedAudited := false
	for _, ev := range e.auditEvents(t, bot.ID) {
		if ev.EventType == service.BotAuditEventChatBindingInbound && ev.Outcome == service.BotAuditOutcomeDenied &&
			strings.Contains(ev.Reason, "allowlist") {
			deniedAudited = true
		}
	}
	assert.True(t, deniedAudited)

	// Unknown chat → pending request (deduped on repeated messages), no Bot logic.
	send("oc_unpaired", "u_new", "pend-1", "hello there")
	send("oc_unpaired", "u_new", "pend-2", "still waiting")
	reqs, err := e.svc.ListBotChatRequests(e.ctx, e.owner1, service.BotChatRequestStatusPending)
	require.NoError(t, err)
	require.Len(t, reqs, 1)
	assert.Equal(t, "oc_unpaired", reqs[0].ExternalChatID)
	assert.Equal(t, "u_new", reqs[0].ActorExtID)

	// Cross-owner cannot see or approve the request.
	_, err = e.svc.GetBotChatRequest(e.ctx, e.owner2, reqs[0].ID)
	assert.ErrorIs(t, err, service.ErrBotChatRequestNotFound)
	_, err = e.svc.ApproveBotChatRequest(e.ctx, e.owner2, reqs[0].ID, 2, service.ApproveBotChatRequestInput{
		BotID: bot.ID, Purpose: service.BotChatBindingPurposeTask,
	})
	assert.Error(t, err)

	// Owner approves → binding created; next message routes to the Bot. The
	// requester becomes the recorded Owner actor for this binding (allowed).
	approved, err := e.svc.ApproveBotChatRequest(e.ctx, e.owner1, reqs[0].ID, 1, service.ApproveBotChatRequestInput{
		BotID: bot.ID, Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
		DefaultProjectID: int64Ptr(e.p1.ID), ReplyPolicy: service.BotReplyPolicyFinalOnly,
	})
	require.NoError(t, err)
	assert.Equal(t, "u_new", approved.OwnerActorID)
	beforeTasks := convergenceTaskCount(t, e, e.owner1, bot.ID)
	send("oc_unpaired", "u_new", "pend-3", "approved now")
	assert.Equal(t, beforeTasks+1, convergenceTaskCount(t, e, e.owner1, bot.ID))

	// Reject flow: rejected request creates no binding and the chat stays silent.
	send("oc_rejected", "u_x", "rej-1", "spam")
	reqs, err = e.svc.ListBotChatRequests(e.ctx, e.owner1, service.BotChatRequestStatusPending)
	require.NoError(t, err)
	require.Len(t, reqs, 1)
	rejected, err := e.svc.RejectBotChatRequest(e.ctx, e.owner1, reqs[0].ID, 1)
	require.NoError(t, err)
	assert.Equal(t, service.BotChatRequestStatusDenied, rejected.Status)
	// Double decision conflicts.
	_, err = e.svc.ApproveBotChatRequest(e.ctx, e.owner1, reqs[0].ID, 1, service.ApproveBotChatRequestInput{BotID: bot.ID})
	assert.ErrorIs(t, err, service.ErrBotChatRequestAlreadyDecided)

	// Cross-owner binding attempt / chat isolation.
	chOther := e.newChannel(t, e.owner2, "other-owner-ch")
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: chOther.ID, ExternalChatID: "oc_x", Purpose: service.BotChatBindingPurposeTask,
	})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// Legacy fallback must not bypass the fail-closed allowlist.
	legacyChat, err := e.q.CreateIMBotChat(e.ctx, store.CreateIMBotChatParams{
		ChannelID: ch.ID, ChatExtID: "oc_legacy_gate", ChatName: "Legacy Gate", Status: "active",
	})
	require.NoError(t, err)
	_, err = e.q.ApproveIMBotChatToProject(e.ctx, store.ApproveIMBotChatToProjectParams{
		ProjectID: sql.NullInt64{Int64: e.p1.ID, Valid: true}, PairedBy: sql.NullInt64{Int64: 1, Valid: true}, ID: legacyChat.ID,
	})
	require.NoError(t, err)
	// No legacy allowlist and actor not owner → denied.
	beforeLegacy := len(e.deliverer.snapshot())
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_legacy_gate", ActorExtID: "u_stranger", Text: "legacy bypass?",
		MessageExtID: "om_leg", EventID: "leg-1", Kind: "message",
	})
	assert.Len(t, e.deliverer.snapshot(), beforeLegacy, "legacy path must not bypass allowlist admission")
}
