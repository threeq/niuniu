package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type observeSpy struct {
	mu    sync.Mutex
	calls []service.ObserveInbound
}

func (o *observeSpy) HandleInbound(_ context.Context, in service.ObserveInbound) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, in)
	return nil
}

func (o *observeSpy) snapshot() []service.ObserveInbound {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]service.ObserveInbound, len(o.calls))
	copy(out, o.calls)
	return out
}

func (e *botBindingTestEnv) newChannelOfType(t *testing.T, owner service.OwnerRef, name, channelType string) store.ImBotChannel {
	t.Helper()
	ch, err := e.q.CreateIMBotChannel(e.ctx, store.CreateIMBotChannelParams{
		OwnerType: owner.Type, OwnerID: owner.ID, ChannelType: channelType, Name: name,
		ConnectionMode: "stream", CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	require.NoError(t, err)
	return ch
}

func (e *botBindingTestEnv) ownerActor(t *testing.T, channelID int64, actor string) {
	t.Helper()
	require.NoError(t, e.imbot.SetChannelOwnerActorID(e.ctx, e.owner1, channelID, actor))
}

func parseIMOrigin(t *testing.T, content string) map[string]any {
	t.Helper()
	const prefix = "[im_origin:"
	start := strings.Index(content, prefix)
	require.GreaterOrEqual(t, start, 0, "content missing im_origin prefix: %q", content)
	rest := content[start+len(prefix):]
	end := strings.IndexByte(rest, ']')
	require.Greater(t, end, 0, "content missing im_origin terminator: %q", content)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(rest[:end]), &out))
	return out
}

func TestBotFirst_MainTaskObserveNotifyDispatch(t *testing.T) {
	e := newBotBindingTestEnv(t)
	observe := &observeSpy{}
	e.imbot.SetObserveService(observe)
	bot := e.newBot(t, e.owner1, "dispatch-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	ch := e.newChannel(t, e.owner1, "dispatch-ch")
	e.ownerActor(t, ch.ID, "u_owner")

	mainB := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_main",
		Purpose:          service.BotChatBindingPurposeMain,
		ReplyPolicy:      service.BotChatBindingReplyPolicyThread,
		ExternalChatType: "dm",
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main", ActorExtID: "u_owner", ActorName: "Owner",
		MessageExtID: "m_main_1", Text: "你好主对话", Kind: "message", EventID: "bf-main-1",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[0].WorkspaceID)
	assert.Contains(t, calls[0].Content, "你好主对话")
	origin := parseIMOrigin(t, calls[0].Content)
	assert.Equal(t, float64(ch.ID), origin["channel_id"])
	assert.Equal(t, "oc_main", origin["chat_id"])
	assert.Equal(t, "", origin["thread_id"])
	assert.Equal(t, "m_main_1", origin["message_id"])
	assert.Equal(t, float64(mainB.ID), origin["binding_id"])
	assert.Equal(t, "u_owner", origin["sender_id"])
	assert.Equal(t, "Owner", origin["sender_name"])
	assert.Equal(t, service.BotChatBindingReplyPolicyThread, origin["reply_policy"])

	// Task binding with non-owner allowlist entry.
	taskB := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_task",
		ExternalThreadID: "th_task_1",
		Purpose:          service.BotChatBindingPurposeTask,
		DefaultProjectID: int64Ptr(e.p2.ID),
		Allowlist:        []byte(`["u_dev"]`),
		ReplyPolicy:      service.BotChatBindingReplyPolicySilent,
		ExternalChatType: "group",
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ThreadExtID: "th_task_1",
		ActorExtID: "u_dev", ActorName: "Dev", MessageExtID: "m_task_1",
		Text: "修复构建", Kind: "message", EventID: "bf-task-1",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]
	assert.Equal(t, service.BotTaskSourceIM, task.Source)
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(task.Metadata), &meta))
	imOrigin, ok := meta["im_origin"].(map[string]any)
	require.True(t, ok, "task metadata.im_origin missing: %s", task.Metadata)
	assert.Equal(t, float64(ch.ID), imOrigin["channel_id"])
	assert.Equal(t, "oc_task", imOrigin["chat_id"])
	assert.Equal(t, "th_task_1", imOrigin["thread_id"])
	assert.Equal(t, "m_task_1", imOrigin["message_id"])
	assert.Equal(t, float64(taskB.ID), imOrigin["binding_id"])
	assert.Equal(t, "u_dev", imOrigin["sender_id"])
	assert.Equal(t, "Dev", imOrigin["sender_name"])
	assert.Equal(t, service.BotChatBindingReplyPolicySilent, imOrigin["reply_policy"])
	assert.Equal(t, service.BotChatBindingReplyPolicySilent, meta["reply_policy"])

	// Observe binding receives the normalized ObserveInbound payload.
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_observe",
		Purpose:     service.BotChatBindingPurposeObserve,
		TriggerMode: service.BotChatBindingTriggerObserve,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_observe", ActorExtID: "u_owner", ActorName: "Owner",
		MessageExtID: "m_obs_1", Text: "观察一下", Kind: "message", EventID: "bf-obs-1",
	})
	ocalls := observe.snapshot()
	require.Len(t, ocalls, 1)
	assert.Equal(t, bot.ID, ocalls[0].BotID)
	assert.Equal(t, "oc_observe", ocalls[0].ChatID)
	assert.Equal(t, "m_obs_1", ocalls[0].MessageID)
	assert.Equal(t, "u_owner", ocalls[0].SenderID)
	assert.Equal(t, "观察一下", ocalls[0].Text)
	assert.Equal(t, service.BotChatBindingPurposeObserve, ocalls[0].Purpose)

	// Notify binding ignores ordinary inbound messages.
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify",
		Purpose: service.BotChatBindingPurposeNotify,
	})
	beforeDeliver := len(e.deliverer.snapshot())
	beforeObserve := len(observe.snapshot())
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_owner",
		Text: "只收通知", Kind: "message", EventID: "bf-notify-1",
	})
	assert.Len(t, e.deliverer.snapshot(), beforeDeliver)
	assert.Len(t, observe.snapshot(), beforeObserve)
	pushes := e.adapter.snapshot()
	require.NotEmpty(t, pushes)
	assert.Contains(t, pushes[len(pushes)-1].Text, "仅用于接收")
}

func TestBotFirst_PendingRequestCreateReuseAndIsolation(t *testing.T) {
	e := newBotBindingTestEnv(t)
	observe := &observeSpy{}
	e.imbot.SetObserveService(observe)
	ch := e.newChannel(t, e.owner1, "pending-ch")

	ev := imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_unknown", ActorExtID: "u_1", ActorName: "Alice",
		ChatName: "研发群", ChatType: "group", Text: "帮我看看这个报错",
		Kind: "message", EventID: "pend-1",
	}
	e.imbot.HandleInbound(e.ctx, ev)
	req, err := e.q.GetBotChatRequestByChat(e.ctx, store.GetBotChatRequestByChatParams{
		ChannelID: ch.ID, ExternalChatID: "oc_unknown", ExternalThreadID: "",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotChatRequestStatusPending, req.Status)
	assert.Equal(t, "研发群", req.ExternalChatName)
	assert.Equal(t, "group", req.ExternalChatType)
	assert.Equal(t, "u_1", req.SenderExtID)
	assert.Equal(t, "Alice", req.SenderName)
	assert.Contains(t, req.SampleMessage, "帮我看看")
	assert.Empty(t, e.deliverer.snapshot())
	assert.Empty(t, observe.snapshot())
	_, legacyErr := e.q.GetIMBotChatByExt(e.ctx, store.GetIMBotChatByExtParams{ChannelID: ch.ID, ChatExtID: "oc_unknown"})
	assert.Error(t, legacyErr, "Bot-first pending must not seed a legacy pending chat row")

	// Second message in the same chat reuses the same pending request and runs no Bot logic.
	ev2 := ev
	ev2.EventID = "pend-2"
	ev2.Text = "补充一句"
	e.imbot.HandleInbound(e.ctx, ev2)
	req2, err := e.q.GetBotChatRequestByChat(e.ctx, store.GetBotChatRequestByChatParams{
		ChannelID: ch.ID, ExternalChatID: "oc_unknown", ExternalThreadID: "",
	})
	require.NoError(t, err)
	assert.Equal(t, req.ID, req2.ID)
	list, err := e.svc.ListBotChatRequests(e.ctx, e.owner1, ch.ID, service.BotChatRequestStatusPending)
	require.NoError(t, err)
	require.Len(t, list, 1)

	// A different thread is a distinct request; the first message still dedupes by EventID.
	ev3 := ev
	ev3.EventID = "pend-3"
	ev3.ThreadExtID = "th_2"
	e.imbot.HandleInbound(e.ctx, ev3)
	req3, err := e.q.GetBotChatRequestByChat(e.ctx, store.GetBotChatRequestByChatParams{
		ChannelID: ch.ID, ExternalChatID: "oc_unknown", ExternalThreadID: "th_2",
	})
	require.NoError(t, err)
	assert.NotEqual(t, req.ID, req3.ID)
	list, err = e.svc.ListBotChatRequests(e.ctx, e.owner1, ch.ID, "")
	require.NoError(t, err)
	assert.Len(t, list, 2)

	// Duplicate event id is idempotent (no new request, no logic).
	e.imbot.HandleInbound(e.ctx, ev)
	list, err = e.svc.ListBotChatRequests(e.ctx, e.owner1, ch.ID, "")
	require.NoError(t, err)
	assert.Len(t, list, 2)

	// Owner isolation: another owner cannot list or resolve this owner's requests.
	_, err = e.svc.ListBotChatRequests(e.ctx, e.owner2, ch.ID, "")
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)
	_, err = e.svc.SetBotChatRequestStatus(e.ctx, e.owner2, req.ID, service.BotChatRequestStatusApproved)
	assert.ErrorIs(t, err, service.ErrBotChatRequestNotFound)
	resolved, err := e.svc.SetBotChatRequestStatus(e.ctx, e.owner1, req.ID, service.BotChatRequestStatusApproved)
	require.NoError(t, err)
	assert.Equal(t, service.BotChatRequestStatusApproved, resolved.Status)
}

func TestBotFirst_WhitelistFailClosed(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "allowlist-bot")
	ch := e.newChannel(t, e.owner1, "allowlist-ch")
	e.ownerActor(t, ch.ID, "u_owner")

	// Empty allowlist = Owner only.
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_empty",
		Purpose: service.BotChatBindingPurposeMain,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_empty", ActorExtID: "u_owner",
		Text: "owner ok", Kind: "message", EventID: "wl-1",
	})
	require.Len(t, e.deliverer.snapshot(), 1)

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_empty", ActorExtID: "u_stranger",
		Text: "stranger", Kind: "message", EventID: "wl-2",
	})
	assert.Len(t, e.deliverer.snapshot(), 1)
	var deniedAudit bool
	for _, ev := range e.auditEvents(t, bot.ID) {
		if ev.EventType == service.BotAuditEventChatBindingInbound && ev.Outcome == service.BotAuditOutcomeDenied &&
			strings.Contains(ev.Reason, "allowlist") {
			deniedAudit = true
			assert.Contains(t, ev.Details, `"allowlist_result":"denied"`)
			assert.Contains(t, ev.Details, `"purpose":"main"`)
		}
	}
	assert.True(t, deniedAudit, "denied allowlist attempt must be audited")

	// Non-empty allowlist: listed non-owner allowed, unlisted denied, Owner always allowed.
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_list",
		Purpose:   service.BotChatBindingPurposeMain,
		Allowlist: []byte(`["u_ok"]`),
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_list", ActorExtID: "u_ok",
		Text: "listed", Kind: "message", EventID: "wl-3",
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_list", ActorExtID: "u_owner",
		Text: "owner bypasses list", Kind: "message", EventID: "wl-4",
	})
	require.Len(t, e.deliverer.snapshot(), 3)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_list", ActorExtID: "u_bad",
		Text: "not listed", Kind: "message", EventID: "wl-5",
	})
	assert.Len(t, e.deliverer.snapshot(), 3)
}

func TestBotFirst_SingleBotGroupTriggerModes(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "trigger-bot")
	ch := e.newChannel(t, e.owner1, "trigger-ch")
	e.ownerActor(t, ch.ID, "u_owner")

	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_group_always", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerAlways,
	})
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_group_mention", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerMention,
	})
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_dm_mention", ExternalChatType: "dm",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerMention,
	})

	// Single-Bot group, always: unmentioned message triggers.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_group_always", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, Text: "always group", Kind: "message", EventID: "tg-1",
	})
	require.Len(t, e.deliverer.snapshot(), 1)

	// Single-Bot group, mention: unmentioned ignores, @-mentioned triggers.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_group_mention", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, Text: "chatter", Kind: "message", EventID: "tg-2",
	})
	assert.Len(t, e.deliverer.snapshot(), 1)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_group_mention", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: true, Text: "mentioned", Kind: "message", EventID: "tg-3",
	})
	require.Len(t, e.deliverer.snapshot(), 2)

	// DM with mention trigger: DMs are addressed by definition (no @ syntax).
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_dm_mention", ActorExtID: "u_owner",
		IsGroup: false, Mentioned: false, Text: "dm message", Kind: "message", EventID: "tg-4",
	})
	require.Len(t, e.deliverer.snapshot(), 3)
}

func TestBotFirst_MultiBotGroupRules(t *testing.T) {
	e := newBotBindingTestEnv(t)
	observe := &observeSpy{}
	e.imbot.SetObserveService(observe)
	bot1 := e.newBot(t, e.owner1, "multi-bot-1")
	bot2 := e.newBot(t, e.owner1, "multi-bot-2")
	ch1 := e.newChannel(t, e.owner1, "multi-ch-1")
	ch2 := e.newChannel(t, e.owner1, "multi-ch-2")
	e.ownerActor(t, ch1.ID, "u_owner")
	e.ownerActor(t, ch2.ID, "u_owner")

	b1, err := e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot1.ID, service.CreateBotChatBindingInput{
		ChannelID: ch1.ID, ExternalChatID: "oc_multi", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerMention,
		Allowlist: []byte(`[]`),
	})
	require.NoError(t, err)

	// Second Bot in the same group cannot use trigger_mode=always (non-notify).
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ch2.ID, ExternalChatID: "oc_multi", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerAlways,
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingMultiBotAlways)
	// Notify bindings are exempt from the mention/observe-only rule.
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ch2.ID, ExternalChatID: "oc_multi", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeNotify, TriggerMode: service.BotChatBindingTriggerAlways,
	})
	require.NoError(t, err)
	// Bot2 has a mention binding for the same group.
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ch2.ID, ExternalChatID: "oc_multi", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerMention,
	})
	require.NoError(t, err)
	n, err := e.svc.CountBotsBoundToExternalChat(e.ctx, e.owner1, "oc_multi", "")
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	// @ mentions this channel's Bot -> immediate response from bot1.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch1.ID, ChatExtID: "oc_multi", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: true, Text: "帮我看看", Kind: "message", EventID: "mb-1",
	})
	require.Len(t, e.deliverer.snapshot(), 1)
	assert.Equal(t, bot1.MainWorkspaceID.Int64, e.deliverer.snapshot()[0].WorkspaceID)
	assert.Empty(t, observe.snapshot())

	// Not @-mentioned -> observe only (no main delivery) for bot1's binding.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch1.ID, ChatExtID: "oc_multi", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, Text: "大家讨论一下", Kind: "message", EventID: "mb-2",
	})
	assert.Len(t, e.deliverer.snapshot(), 1)
	ocalls := observe.snapshot()
	require.Len(t, ocalls, 1)
	assert.Equal(t, bot1.ID, ocalls[0].BotID)
	assert.Equal(t, b1.ID, ocalls[0].BindingID)
	assert.False(t, ocalls[0].Mentioned)

	// @-ing another Bot (bot2) does not trigger bot1: observe only.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch1.ID, ChatExtID: "oc_multi", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, MentionedBotIDs: []string{strconv.FormatInt(bot2.ID, 10)},
		Text: "@另一个Bot 你好", Kind: "message", EventID: "mb-3",
	})
	assert.Len(t, e.deliverer.snapshot(), 1)
	ocalls = observe.snapshot()
	require.Len(t, ocalls, 2)
	assert.Equal(t, bot1.ID, ocalls[1].BotID)
	assert.False(t, ocalls[1].Mentioned)

	// Even if the adapter falsely reports Mentioned, an explicit target naming
	// another Bot must not trigger this channel's Bot.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch1.ID, ChatExtID: "oc_multi", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: true, Raw: map[string]any{"mentioned_bot_id": float64(bot2.ID)},
		Text: "@other", Kind: "message", EventID: "mb-4",
	})
	assert.Len(t, e.deliverer.snapshot(), 1)
	require.Len(t, observe.snapshot(), 3)

	// The mention event delivered on bot2's own channel triggers bot2.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch2.ID, ChatExtID: "oc_multi", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: true, Text: "bot2 帮我", Kind: "message", EventID: "mb-5",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 2)
	assert.Equal(t, bot2.MainWorkspaceID.Int64, calls[1].WorkspaceID)

	// Mention back on channel 1 still triggers bot1.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch1.ID, ChatExtID: "oc_multi", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: true, Text: "bot1 继续", Kind: "message", EventID: "mb-6",
	})
	calls = e.deliverer.snapshot()
	require.Len(t, calls, 3)
	assert.Equal(t, bot1.MainWorkspaceID.Int64, calls[2].WorkspaceID)
}

func TestBotFirst_BotAuthoredIgnoredAndIdempotent(t *testing.T) {
	e := newBotBindingTestEnv(t)
	observe := &observeSpy{}
	e.imbot.SetObserveService(observe)
	bot := e.newBot(t, e.owner1, "loop-bot")
	ch := e.newChannel(t, e.owner1, "loop-ch")
	e.ownerActor(t, ch.ID, "u_owner")
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_loop",
		Purpose: service.BotChatBindingPurposeMain,
	})

	// Platform-reported bot sender never triggers.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_loop", ActorExtID: "u_owner",
		ActorIsBot: true, Text: "from bot", Kind: "message", EventID: "bot-1",
	})
	assert.Empty(t, e.deliverer.snapshot())
	// Raw bot marker never triggers.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_loop", ActorExtID: "u_owner",
		Raw: map[string]any{"is_bot": true}, Text: "raw bot", Kind: "message", EventID: "bot-2",
	})
	assert.Empty(t, e.deliverer.snapshot())
	// Internal employee actor never triggers.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_loop", ActorExtID: "niuniu:employee",
		Text: "employee", Kind: "message", EventID: "bot-3",
	})
	assert.Empty(t, e.deliverer.snapshot())
	// Bot-authored event on an unknown chat must not create a pending request.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_bot_unknown", ActorExtID: "u_owner",
		ActorIsBot: true, Text: "bot hello", Kind: "message", EventID: "bot-4",
	})
	_, err := e.q.GetBotChatRequestByChat(e.ctx, store.GetBotChatRequestByChatParams{
		ChannelID: ch.ID, ExternalChatID: "oc_bot_unknown", ExternalThreadID: "",
	})
	assert.Error(t, err)
	assert.Empty(t, observe.snapshot())

	// Duplicate event id delivers exactly once.
	ev := imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_loop", ActorExtID: "u_owner",
		Text: "hello", Kind: "message", EventID: "dup-1",
	}
	e.imbot.HandleInbound(e.ctx, ev)
	e.imbot.HandleInbound(e.ctx, ev)
	require.Len(t, e.deliverer.snapshot(), 1)
}

func TestBotFirst_WechatMentionFallback(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "wx-bot")
	ch := e.newChannelOfType(t, e.owner1, "wx-ch", "wechat")
	e.ownerActor(t, ch.ID, "u_owner")
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "wx_group", ExternalChatType: "group",
		Purpose: service.BotChatBindingPurposeMain, TriggerMode: service.BotChatBindingTriggerMention,
	})

	// WeChat has no structured mention; leading "@<bot name>" is the text fallback.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "wx_group", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, ChatType: "group",
		Text: "@wx-bot 帮我看下", Kind: "message", EventID: "wx-1",
	})
	require.Len(t, e.deliverer.snapshot(), 1)

	// Leading @ uses the channel name too.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "wx_group", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, ChatType: "group",
		Text: "@wx-ch 在吗", Kind: "message", EventID: "wx-2",
	})
	require.Len(t, e.deliverer.snapshot(), 2)

	// Unmatched/absent @ degrades to "not mentioned" (no immediate trigger).
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "wx_group", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, ChatType: "group",
		Text: "大家好", Kind: "message", EventID: "wx-3",
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "wx_group", ActorExtID: "u_owner",
		IsGroup: true, Mentioned: false, ChatType: "group",
		Text: "@someone 你好", Kind: "message", EventID: "wx-4",
	})
	assert.Len(t, e.deliverer.snapshot(), 2)
	var degradedAudit bool
	for _, ev := range e.auditEvents(t, bot.ID) {
		if ev.EventType == service.BotAuditEventChatBindingInbound && ev.Outcome == service.BotAuditOutcomeDenied &&
			strings.Contains(ev.Details, `"degraded":true`) {
			degradedAudit = true
		}
	}
	assert.True(t, degradedAudit, "wechat mention fallback degradation should be audited")
}

type failingObserve struct{}

func (failingObserve) HandleInbound(context.Context, service.ObserveInbound) error {
	return errors.New("observer unavailable")
}

func TestBotFirst_ObserveHandlerFailureDegrades(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "obs-fail-bot")
	ch := e.newChannel(t, e.owner1, "obs-fail-ch")
	e.ownerActor(t, ch.ID, "u_owner")
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_obs_fail",
		Purpose: service.BotChatBindingPurposeObserve, TriggerMode: service.BotChatBindingTriggerObserve,
	})
	e.imbot.SetObserveService(failingObserve{})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_obs_fail", ActorExtID: "u_owner",
		Text: "observe", Kind: "message", EventID: "of-1",
	})
	var denied bool
	for _, ev := range e.auditEvents(t, bot.ID) {
		if ev.EventType == service.BotAuditEventChatBindingInbound && ev.Outcome == service.BotAuditOutcomeDenied &&
			strings.Contains(ev.Reason, "observe handler failed") {
			denied = true
		}
	}
	assert.True(t, denied)
}

func TestBotFirst_CallbackIdempotentAndOwnerActor(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "cb-bot")
	ch := e.newChannel(t, e.owner1, "cb-ch")
	e.ownerActor(t, ch.ID, "u_owner")
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_cb",
		Purpose:   service.BotChatBindingPurposeNotify,
		Allowlist: []byte(`["u_ok"]`),
	})

	sent, reqID, err := e.imbot.SendBotBindingApprovalCard(e.ctx, e.owner1, bot.ID, 0, "审批", "是否通过？")
	require.NoError(t, err)
	require.Equal(t, 1, sent)
	cb := "askuser:" + strconv.FormatInt(reqID, 10) + ":0"

	// Owner actor is always allowed even though not in the binding allowlist,
	// and duplicate callbacks (no EventID) are processed only once.
	ev := imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_cb", ActorExtID: "u_owner",
		Kind: "action_callback", CallbackData: cb,
	}
	before := len(e.adapter.snapshot())
	e.imbot.HandleInbound(e.ctx, ev)
	pushesAfterFirst := e.adapter.snapshot()
	assert.Greater(t, len(pushesAfterFirst), before)
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "answered", req.Status)

	e.imbot.HandleInbound(e.ctx, ev)
	assert.Len(t, e.adapter.snapshot(), len(pushesAfterFirst), "duplicate callback must be ignored idempotently")
	req, err = e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "answered", req.Status)
}
