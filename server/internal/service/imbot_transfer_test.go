package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type transferReply struct {
	messageExtID string
	text         string
}

type transferAdapter struct {
	mu        sync.Mutex
	pushes    []imbot.OutboundMessage
	replies   []transferReply
	attempts  int
	failsLeft int
	failWith  error
	replyErr  error
}

func (a *transferAdapter) Type() imbot.ChannelType { return imbot.ChannelLark }
func (a *transferAdapter) Connect(ctx context.Context, _ imbot.Credential, _ imbot.InboundHandler) error {
	<-ctx.Done()
	return nil
}
func (a *transferAdapter) Push(_ context.Context, _ imbot.Credential, msg imbot.OutboundMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attempts++
	if a.failsLeft > 0 {
		a.failsLeft--
		return a.failWith
	}
	a.pushes = append(a.pushes, msg)
	return nil
}
func (a *transferAdapter) Reply(_ context.Context, _ imbot.Credential, messageExtID, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attempts++
	if a.replyErr != nil {
		return a.replyErr
	}
	a.replies = append(a.replies, transferReply{messageExtID: messageExtID, text: text})
	return nil
}
func (a *transferAdapter) VerifyWebhook(*http.Request, imbot.Credential) (imbot.InboundEvent, error) {
	return imbot.InboundEvent{}, nil
}
func (a *transferAdapter) Challenge(*http.Request) ([]byte, bool) { return nil, false }

func (a *transferAdapter) snapshot() ([]imbot.OutboundMessage, []transferReply, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]imbot.OutboundMessage(nil), a.pushes...),
		append([]transferReply(nil), a.replies...), a.attempts
}

func (a *transferAdapter) setReplyErr(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.replyErr = err
}

type transferEnv struct {
	*botTestEnv
	imbot     *service.IMBotService
	adapter   *transferAdapter
	deliverer *bindingDeliverer
	bus       *event.Bus
	replyCol  bool
}

func newTransferEnv(t *testing.T) *transferEnv {
	t.Helper()
	base := newBotTestEnv(t)
	base.db.SetMaxOpenConns(1)
	adapter := &transferAdapter{}
	adapters := map[imbot.ChannelType]imbot.ChannelAdapter{imbot.ChannelLark: adapter}
	im := service.NewIMBotService(base.q, base.db, nil, service.NewAuthz(base.q, base.db), adapters)
	deliverer := &bindingDeliverer{}
	bus := event.NewBus()
	im.SetInbound(deliverer, nil)
	im.SetBotService(base.svc)
	base.svc.SetTaskNotifier(im)
	base.svc.SetMessageDeliverer(deliverer)
	return &transferEnv{botTestEnv: base, imbot: im, adapter: adapter, deliverer: deliverer, bus: bus}
}

func (e *transferEnv) channel(t *testing.T, owner service.OwnerRef, name string) store.ImBotChannel {
	t.Helper()
	ch, err := e.q.CreateIMBotChannel(e.ctx, store.CreateIMBotChannelParams{
		OwnerType: owner.Type, OwnerID: owner.ID, ChannelType: "lark", Name: name,
		ConnectionMode: "stream", CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	require.NoError(t, err)
	// Bot-first admission is fail-closed: an empty allowlist admits only the
	// Owner's own IM identity. Mark the fixture actors as Owner identities so
	// these transfer tests keep exercising routing/reply behaviour.
	err = e.q.SetIMBotChannelOwnerActor(e.ctx, store.SetIMBotChannelOwnerActorParams{
		OwnerActorID: "u1,u_alice,u_a,u_b,u_inh", ID: ch.ID,
	})
	require.NoError(t, err)
	return ch
}

func (e *transferEnv) binding(t *testing.T, owner service.OwnerRef, botID int64, in service.CreateBotChatBindingInput) store.BotChatBinding {
	t.Helper()
	if in.Allowlist == nil {
		in.Allowlist = json.RawMessage(`[]`)
	}
	b, err := e.svc.CreateBotChatBinding(e.ctx, owner, botID, in)
	require.NoError(t, err)
	return b
}

// setReplyPolicy writes the binding's reply_policy column. The column is owned
// by task #22; pre-#22 test databases get it added locally so the forward
// compatible dynamic read can be exercised.
func (e *transferEnv) setReplyPolicy(t *testing.T, bindingID int64, policy string) {
	t.Helper()
	if !e.replyCol {
		_, _ = e.db.Exec(`ALTER TABLE bot_chat_bindings ADD COLUMN reply_policy TEXT NOT NULL DEFAULT 'final_only'`)
		e.replyCol = true
	}
	_, err := e.db.Exec(`UPDATE bot_chat_bindings SET reply_policy = ? WHERE id = ?`, policy, bindingID)
	require.NoError(t, err)
}

func (e *transferEnv) newDispatcher(t *testing.T, ad imbot.ChannelAdapter) *service.IMBotDispatcher {
	t.Helper()
	d := service.NewIMBotDispatcher(e.bus, e.q, e.imbot, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: ad,
	})
	d.Start()
	t.Cleanup(d.Stop)
	return d
}

func (e *transferEnv) auditTypes(botID int64) []store.BotAuditEvent {
	rows, err := e.q.ListBotAuditEvents(e.ctx, store.ListBotAuditEventsParams{
		BotID: botID, OwnerType: "user", OwnerID: 1, Limit: 200,
	})
	if err != nil {
		return nil
	}
	return rows
}

func deliverCallsTo(d *bindingDeliverer, wsID int64) []bindingDeliverCall {
	var out []bindingDeliverCall
	for _, c := range d.snapshot() {
		if c.WorkspaceID == wsID {
			out = append(out, c)
		}
	}
	return out
}

func waitDeliverCalls(t *testing.T, d *bindingDeliverer, wsID int64, n int, substr string) []bindingDeliverCall {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		calls := deliverCallsTo(d, wsID)
		if len(calls) >= n {
			if substr == "" {
				return calls
			}
			for _, c := range calls {
				if strings.Contains(c.Content, substr) {
					return calls
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	calls := deliverCallsTo(d, wsID)
	t.Fatalf("expected >=%d deliveries to workspace %d containing %q; calls=%+v", n, wsID, substr, calls)
	return nil
}

func waitTransferPush(t *testing.T, a *transferAdapter, n int, substr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pushes, replies, _ := a.snapshot()
		total := len(pushes) + len(replies)
		if total >= n {
			if substr == "" {
				return
			}
			for _, p := range pushes {
				if strings.Contains(p.Text, substr) {
					return
				}
			}
			for _, r := range replies {
				if strings.Contains(r.text, substr) {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	pushes, replies, attempts := a.snapshot()
	t.Fatalf("expected >=%d outbound containing %q; pushes=%+v replies=%+v attempts=%d",
		n, substr, pushes, replies, attempts)
}

func settle() { time.Sleep(150 * time.Millisecond) }

func waitTransferOutboundText(t *testing.T, a *transferAdapter, substr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pushes, replies, _ := a.snapshot()
		for _, p := range pushes {
			if strings.Contains(p.Text, substr) {
				return
			}
		}
		for _, r := range replies {
			if strings.Contains(r.text, substr) {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	pushes, replies, attempts := a.snapshot()
	t.Fatalf("expected outbound containing %q; pushes=%+v replies=%+v attempts=%d", substr, pushes, replies, attempts)
}

func TestIMTransfer_TaskOriginSnapshotFinalOnlyAndThreadRouting(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "transfer-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "ch")
	binding := e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_task", ExternalThreadID: "th_task",
		Purpose: service.BotChatBindingPurposeTask,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ThreadExtID: "th_task",
		ActorExtID: "u_alice", ActorName: "Alice", MessageExtID: "om_1", EventID: "evt-1",
		Text: "修复登录页", Kind: "message",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]
	assert.Equal(t, service.BotTaskSourceIM, task.Source)
	assert.Contains(t, task.Metadata, `"im_origin"`)
	for _, want := range []string{
		`"channel_id":` + bindingItoa(ch.ID),
		`"chat_id":"oc_task"`, `"thread_id":"th_task"`,
		`"external_message_id":"om_1"`, `"binding_id":` + bindingItoa(binding.ID),
		`"sender_id":"u_alice"`, `"sender_name":"Alice"`, `"reply_policy":"final_only"`,
	} {
		assert.Contains(t, task.Metadata, want)
	}
	// Run metadata also preserves the IM trigger.
	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotTriggerIM, runs[0].TriggerType)
	assert.Contains(t, runs[0].TriggerRef, "im:")

	// final_only: no creation receipt, no running progress.
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes)
	assert.Empty(t, replies)

	// Status updates persist the origin across restart.
	running := service.BotTaskStatusRunning
	_, err = e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, task.ID, service.UpdateBotTaskInput{Status: &running})
	require.NoError(t, err)
	reloaded, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Contains(t, reloaded.Metadata, `"im_origin"`)
	settle()
	pushes, _, _ = e.adapter.snapshot()
	assert.Empty(t, pushes, "final_only must not push progress")

	d := e.newDispatcher(t, e.adapter)
	ev := event.OutputEvent{Type: event.EventAgentDone, Content: "修复完成", WorkspaceId: task.WorkspaceID.Int64, Ts: 1000}
	e.bus.Publish(ev)
	waitTransferPush(t, e.adapter, 1, "修复完成")
	pushes, _, _ = e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Equal(t, "oc_task", pushes[0].ChatExtID)
	assert.Equal(t, "th_task", pushes[0].ThreadExtID)
	assert.Contains(t, pushes[0].Text, "修复完成")
	_ = d

	// Duplicate redelivery of the same turn is idempotent.
	e.bus.Publish(ev)
	settle()
	pushes, _, _ = e.adapter.snapshot()
	assert.Len(t, pushes, 1)

	updated, err := e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusDone, updated.Status)

	var outboundAudit int
	for _, a := range e.auditTypes(bot.ID) {
		if a.EventType == service.BotAuditEventOutboundSend && a.Outcome == service.BotAuditOutcomeAllowed {
			outboundAudit++
		}
	}
	assert.GreaterOrEqual(t, outboundAudit, 1)
}

func TestIMTransfer_FailedResultUsesReplyAnchorAndFallback(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "fail-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_dm",
		Purpose: service.BotChatBindingPurposeTask,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_dm", ActorExtID: "u1", MessageExtID: "om_fail", EventID: "evt-fail",
		Text: "跑测试", Kind: "message",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]

	d := e.newDispatcher(t, e.adapter)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentFailed, Content: "编译失败: missing symbol", WorkspaceId: task.WorkspaceID.Int64, Ts: 2000})
	waitTransferPush(t, e.adapter, 1, "编译失败")
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes, "no thread + reply-capable adapter should anchor to original message")
	require.Len(t, replies, 1)
	assert.Equal(t, "om_fail", replies[0].messageExtID)
	assert.Contains(t, replies[0].text, "执行失败")
	assert.Contains(t, replies[0].text, "missing symbol")
	updated, err := e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusFailed, updated.Status)
	_ = d

	// Reply-anchor failure falls back to posting in the original chat.
	e.adapter.setReplyErr(errors.New("reply unsupported"))
	second := e.newBot(t, e.owner1, "fallback-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	e.binding(t, e.owner1, second.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_dm2",
		Purpose: service.BotChatBindingPurposeTask,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_dm2", ActorExtID: "u1", MessageExtID: "om_fb", EventID: "evt-fb",
		Text: "回退测试", Kind: "message",
	})
	tasks2, err := e.svc.ListBotTasks(e.ctx, e.owner1, second.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks2, 1)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "回退成功", WorkspaceId: tasks2[0].WorkspaceID.Int64, Ts: 2001})
	waitTransferPush(t, e.adapter, 2, "回退成功")
	pushes, _, _ = e.adapter.snapshot()
	found := false
	for _, p := range pushes {
		if p.ChatExtID == "oc_dm2" && strings.Contains(p.Text, "回退成功") {
			found = true
		}
	}
	assert.True(t, found, "fallback chat push missing: %+v", pushes)
}

func TestIMTransfer_ReplyPolicyThreeModesAndSnapshot(t *testing.T) {
	e := newTransferEnv(t)
	ch := e.channel(t, e.owner1, "ch-policy")

	runCase := func(name, policy string, expectReceipt, expectProgress, expectFinal bool) store.BotTask {
		t.Helper()
		bot := e.newBot(t, e.owner1, name, func(in *service.CreateBotInput) {
			in.DefaultProjectID = int64Ptr(e.p1.ID)
			in.ProjectIDs = []int64{e.p1.ID}
		})
		b := e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
			ChannelID: ch.ID, ExternalChatID: "oc_" + name,
			Purpose: service.BotChatBindingPurposeTask,
		})
		e.setReplyPolicy(t, b.ID, policy)

		beforePushes, beforeReplies, _ := e.adapter.snapshot()
		e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
			ChannelID: ch.ID, ChatExtID: "oc_" + name, ActorExtID: "u1",
			MessageExtID: "om_" + name, EventID: "evt_" + name,
			Text: "策略任务 " + name, Kind: "message",
		})
		tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
		require.NoError(t, err)
		require.Len(t, tasks, 1)
		task := tasks[0]
		settle()
		pushes, replies, _ := e.adapter.snapshot()
		createdTexts := []string{}
		for _, p := range pushes[len(beforePushes):] {
			createdTexts = append(createdTexts, p.Text)
		}
		for _, r := range replies[len(beforeReplies):] {
			createdTexts = append(createdTexts, r.text)
		}
		hasReceipt := false
		hasProgress := false
		for _, txt := range createdTexts {
			if strings.Contains(txt, "已创建任务") {
				hasReceipt = true
			}
			if strings.Contains(txt, "进展") {
				hasProgress = true
			}
		}
		assert.Equal(t, expectReceipt, hasReceipt, "%s receipt", name)
		assert.Equal(t, expectProgress, hasProgress, "%s progress", name)

		d := e.newDispatcher(t, e.adapter)
		e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "结果 " + name, WorkspaceId: task.WorkspaceID.Int64, Ts: int64(len(name))})
		if expectFinal {
			waitTransferOutboundText(t, e.adapter, "结果 "+name)
		}
		settle()
		pushes, replies, _ = e.adapter.snapshot()
		hasFinal := false
		for _, p := range pushes[len(beforePushes):] {
			if strings.Contains(p.Text, "结果 "+name) {
				hasFinal = true
			}
		}
		for _, r := range replies[len(beforeReplies):] {
			if strings.Contains(r.text, "结果 "+name) {
				hasFinal = true
			}
		}
		assert.Equal(t, expectFinal, hasFinal, "%s final", name)
		d.Stop()
		return task
	}

	taskProgress := runCase("progress", service.BotReplyPolicyProgressAndFinal, true, true, true)
	runCase("finalonly", service.BotReplyPolicyFinalOnly, false, false, true)
	runCase("none", service.BotReplyPolicyNone, false, false, false)

	// Snapshot semantics: changing the binding after creation does not change
	// how the already-created task reports back.
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, taskProgress.BotID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	var bindingID int64
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`SELECT id FROM bot_chat_bindings WHERE bot_id = ? AND external_chat_id = ?`,
		taskProgress.BotID, "oc_progress").Scan(&bindingID))
	e.setReplyPolicy(t, bindingID, service.BotReplyPolicyNone)

	d := e.newDispatcher(t, e.adapter)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "快照后结果", WorkspaceId: taskProgress.WorkspaceID.Int64, Ts: 9999})
	waitTransferOutboundText(t, e.adapter, "快照后结果")
	d.Stop()
}

func TestIMTransfer_MainConversationMultiBindingNoCrosstalk(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "main-bot")
	ch := e.channel(t, e.owner1, "main-ch")
	// Two chats both bound to the same Bot's main conversation.
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_main_a", Purpose: service.BotChatBindingPurposeMain,
	})
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_main_b", Purpose: service.BotChatBindingPurposeMain,
	})
	// A third chat bound as notify-only must never receive conversation replies.
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify", Purpose: service.BotChatBindingPurposeNotify,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main_a", ActorExtID: "u_a", ActorName: "A",
		MessageExtID: "om_a", EventID: "main-a", Text: "你好 A", Kind: "message",
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main_b", ActorExtID: "u_b", ActorName: "B",
		MessageExtID: "om_b", EventID: "main-b", Text: "你好 B", Kind: "message",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 2)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[0].WorkspaceID)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[1].WorkspaceID)

	d := e.newDispatcher(t, e.adapter)
	// First turn answers the first sender; anchored reply must go only to om_a.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "回复 A", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 3001})
	waitTransferPush(t, e.adapter, 1, "回复 A")
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes, "main reply must not broadcast to chat bindings")
	require.Len(t, replies, 1)
	assert.Equal(t, "om_a", replies[0].messageExtID)

	// Second turn answers the second sender; no crosstalk to A.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "回复 B", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 3002})
	waitTransferPush(t, e.adapter, 2, "回复 B")
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	require.Len(t, replies, 2)
	assert.Equal(t, "om_b", replies[1].messageExtID)

	// A WebUI-initiated turn (no IM origin) must not broadcast to any binding.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "WebUI 回复", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 3003})
	settle()
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	assert.Len(t, replies, 2)
	d.Stop()
}

func TestIMTransfer_MainConversationThreadAndFallbackAndRestart(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "thread-main-bot")
	ch := e.channel(t, e.owner1, "main-th-ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_thread_main", ExternalThreadID: "th_main",
		Purpose: service.BotChatBindingPurposeMain,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_thread_main", ThreadExtID: "th_main",
		ActorExtID: "u1", MessageExtID: "om_th", EventID: "main-th", Text: "线程主对话", Kind: "message",
	})
	// Simulate a restart before the agent replies: build a fresh IMBotService
	// and dispatcher against the same DB; the pending origin must be persisted.
	adapter2 := &transferAdapter{}
	im2 := service.NewIMBotService(e.q, e.db, nil, service.NewAuthz(e.q, e.db), map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: adapter2,
	})
	im2.SetInbound(e.deliverer, nil)
	im2.SetBotService(e.svc)
	d2 := service.NewIMBotDispatcher(e.bus, e.q, im2, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: adapter2,
	})
	d2.Start()
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "重启后回复", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 4001})
	waitTransferPush(t, adapter2, 1, "重启后回复")
	pushes, replies, _ := adapter2.snapshot()
	assert.Empty(t, replies)
	require.Len(t, pushes, 1)
	assert.Equal(t, "oc_thread_main", pushes[0].ChatExtID)
	assert.Equal(t, "th_main", pushes[0].ThreadExtID)

	// Consumed origin is cleared: a later WebUI turn is not sent to IM.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "WebUI", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 4002})
	settle()
	pushes, _, _ = adapter2.snapshot()
	assert.Len(t, pushes, 1)
	d2.Stop()
}

func TestIMTransfer_OutboundRetryIdempotencyAndPermanentFailureAudit(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "retry-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "ch-retry")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_retry", ExternalThreadID: "th_retry",
		Purpose: service.BotChatBindingPurposeTask,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_retry", ThreadExtID: "th_retry",
		ActorExtID: "u1", MessageExtID: "om_r", EventID: "evt-r",
		Text: "重试任务", Kind: "message",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]

	// Transient failure on the first attempt, then success.
	e.adapter.mu.Lock()
	e.adapter.failsLeft = 1
	e.adapter.failWith = imbot.NewPushError(http.StatusTooManyRequests, errors.New("429"))
	e.adapter.mu.Unlock()

	d := e.newDispatcher(t, e.adapter)
	ev := event.OutputEvent{Type: event.EventAgentDone, Content: "重试成功", WorkspaceId: task.WorkspaceID.Int64, Ts: 5001}
	e.bus.Publish(ev)
	// 1s backoff on the first retry.
	waitTransferPush(t, e.adapter, 1, "重试成功")
	pushes, _, attempts := e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Equal(t, 2, attempts)

	// Redelivery of the identical event is deduped by idempotency key.
	e.bus.Publish(ev)
	settle()
	pushes, _, attempts = e.adapter.snapshot()
	assert.Len(t, pushes, 1)
	assert.Equal(t, 2, attempts)
	d.Stop()

	// Permanent failure is not retried and is recorded in the audit trail.
	bot2 := e.newBot(t, e.owner1, "perm-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	e.binding(t, e.owner1, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_perm", ExternalThreadID: "th_perm",
		Purpose: service.BotChatBindingPurposeTask,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_perm", ThreadExtID: "th_perm",
		ActorExtID: "u1", MessageExtID: "om_p", EventID: "evt-p",
		Text: "永久失败任务", Kind: "message",
	})
	tasks2, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot2.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks2, 1)

	permAdapter := &transferAdapter{failsLeft: 1, failWith: imbot.NewPushError(http.StatusUnauthorized, errors.New("401"))}
	// Replace adapters via a fresh service sharing the DB to isolate attempts.
	im3 := service.NewIMBotService(e.q, e.db, nil, service.NewAuthz(e.q, e.db), map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: permAdapter,
	})
	im3.SetInbound(e.deliverer, nil)
	im3.SetBotService(e.svc)
	d3 := service.NewIMBotDispatcher(e.bus, e.q, im3, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: permAdapter,
	})
	d3.Start()
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentFailed, Content: "权限失败", WorkspaceId: tasks2[0].WorkspaceID.Int64, Ts: 5002})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, att := permAdapter.snapshot()
		if att >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	settle()
	p, _, att := permAdapter.snapshot()
	assert.Empty(t, p)
	assert.Equal(t, 1, att, "401 must not be retried")
	var failedAudit bool
	for _, a := range e.auditTypes(bot2.ID) {
		if a.EventType == service.BotAuditEventOutboundFailed && a.Outcome == service.BotAuditOutcomeDenied {
			failedAudit = true
		}
	}
	assert.True(t, failedAudit, "permanent failure must be audited")
	d3.Stop()
}

func TestIMTransfer_CrossOwnerAndCrossBotOriginIsolation(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "iso-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	otherCh := e.channel(t, e.owner2, "other-ch")
	// Same owner but a different Bot's binding.
	bot2 := e.newBot(t, e.owner1, "iso-bot-2", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p2.ID)
		in.ProjectIDs = []int64{e.p2.ID}
	})
	ownCh := e.channel(t, e.owner1, "own-ch")
	foreignBinding := e.binding(t, e.owner1, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ownCh.ID, ExternalChatID: "oc_other_bot",
		Purpose: service.BotChatBindingPurposeTask,
	})

	// Task whose metadata claims an origin on another Owner's channel/chat.
	meta, _ := json.Marshal(map[string]any{
		"im_origin": map[string]any{
			"channel_id": otherCh.ID, "chat_id": "oc_victim",
			"binding_id": 0, "reply_policy": "final_only",
		},
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "跨 Owner", Source: service.BotTaskSourceIM,
		Metadata: string(meta),
	})
	require.NoError(t, err)

	// Task claiming another Bot's binding of the same owner.
	meta2, _ := json.Marshal(map[string]any{
		"im_origin": map[string]any{
			"channel_id": ownCh.ID, "chat_id": "oc_other_bot",
			"binding_id": foreignBinding.ID, "reply_policy": "final_only",
		},
	})
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "跨 Bot", Source: service.BotTaskSourceIM,
		Metadata: string(meta2),
	})
	require.NoError(t, err)

	d := e.newDispatcher(t, e.adapter)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "不应外泄1", WorkspaceId: task.WorkspaceID.Int64, Ts: 6001})
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "不应外泄2", WorkspaceId: task2.WorkspaceID.Int64, Ts: 6002})
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes)
	assert.Empty(t, replies)
	var denied int
	for _, a := range e.auditTypes(bot.ID) {
		if a.EventType == service.BotAuditEventOutboundFailed && a.Outcome == service.BotAuditOutcomeDenied {
			denied++
		}
	}
	assert.GreaterOrEqual(t, denied, 2)
	d.Stop()
}

func TestIMTransfer_OutboundRedactsSensitiveContent(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "redact-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "ch-redact")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_redact",
		Purpose: service.BotChatBindingPurposeTask,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_redact", ActorExtID: "u1", MessageExtID: "om_sec", EventID: "evt-sec",
		Text: "审计任务", Kind: "message",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)

	content := "done sk-ant-api03-abcdefghijklmnopqrstuvwxyz Bearer abcdefghijklmnop password=hunter2"
	d := e.newDispatcher(t, e.adapter)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: content, WorkspaceId: tasks[0].WorkspaceID.Int64, Ts: 7001})
	waitTransferPush(t, e.adapter, 1, "done")
	pushes, replies, _ := e.adapter.snapshot()
	text := ""
	if len(pushes) > 0 {
		text = pushes[0].Text
	} else if len(replies) > 0 {
		text = replies[0].text
	}
	assert.Contains(t, text, "[已脱敏]")
	for _, secret := range []string{"sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "Bearer abcdefghijklmnop", "hunter2"} {
		assert.NotContains(t, text, secret)
	}
	d.Stop()
}

func TestIMTransfer_OutcomeManagerAndDispatcherDeliverResultOnce(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "outcome-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "outcome-ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_outcome", ExternalThreadID: "th_outcome",
		Purpose: service.BotChatBindingPurposeTask,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_outcome", ThreadExtID: "th_outcome",
		ActorExtID: "u1", MessageExtID: "om_out", EventID: "evt-out",
		Text: "结果去重任务", Kind: "message",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]
	require.True(t, task.WorkspaceID.Valid)

	d := e.newDispatcher(t, e.adapter)
	ev := event.OutputEvent{
		Type: event.EventAgentDone, Content: "真实最终结果",
		WorkspaceId: task.WorkspaceID.Int64, Ts: 8001,
		CostUsd: 0.1, InputTokens: 10, OutputTokens: 5,
	}
	// Both subscribers receive the same bus event: the task outcome manager
	// (sync notifier) and the event dispatcher (async queue). Shared idempotency
	// keys must collapse them into one delivery.
	done := make(chan struct{})
	go func() {
		e.svc.HandleTaskAgentOutcome(e.ctx, ev)
		close(done)
	}()
	e.bus.Publish(ev)
	<-done
	waitTransferOutboundText(t, e.adapter, "真实最终结果")
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Equal(t, 1, len(pushes)+len(replies), "result must be delivered exactly once")

	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: &task.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotRunStatusDone, runs[0].Status)
	assert.Equal(t, "真实最终结果", runs[0].OutputSummary)
	assert.InDelta(t, 0.1, runs[0].CostUsd, 0.0001)
	d.Stop()
}

func TestIMTransfer_MainConversationCreatedTaskInheritsOriginAndPolicy(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "inherit-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "inherit-ch")
	b := e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_inherit",
		Purpose: service.BotChatBindingPurposeMain,
	})
	e.setReplyPolicy(t, b.ID, service.BotReplyPolicyFinalOnly)

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_inherit", ActorExtID: "u_inh", ActorName: "Inherit User",
		MessageExtID: "om_inherit", EventID: "evt-inh",
		Text: "帮我建个任务", Kind: "message",
	})
	require.Len(t, e.deliverer.snapshot(), 1)

	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "主对话转出的任务",
		Source:    service.BotTaskSourceBot,
		SourceRef: "workspace:" + bindingItoa(bot.MainWorkspaceID.Int64),
	})
	require.NoError(t, err)
	assert.Contains(t, task.Metadata, `"im_origin"`)
	assert.Contains(t, task.Metadata, `"chat_id":"oc_inherit"`)
	assert.Contains(t, task.Metadata, `"external_message_id":"om_inherit"`)
	assert.Contains(t, task.Metadata, `"binding_id":`+bindingItoa(b.ID))
	assert.Contains(t, task.Metadata, `"sender_name":"Inherit User"`)
	assert.Contains(t, task.Metadata, `"reply_policy":"final_only"`)
	// Task created from an IM-triggered main conversation is marked delegated:
	// the main conversation (not the subtask) is the only IM speaker.
	assert.Contains(t, task.Metadata, `"delegated":true`)
	assert.Contains(t, task.Metadata, `"main_workspace_id":`+bindingItoa(bot.MainWorkspaceID.Int64))

	d := e.newDispatcher(t, e.adapter)
	// Completing the subtask must NOT push a direct task_result to IM; it feeds
	// the result back into the main conversation and restores the origin.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "子任务完成内容", WorkspaceId: task.WorkspaceID.Int64, Ts: 8501})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(e.deliverer.snapshot()) < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 2, "delegated task result must be delivered back to the main conversation")
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[1].WorkspaceID)
	assert.Contains(t, calls[1].Content, "子任务完成内容")
	assert.Contains(t, calls[1].Content, "主对话转出的任务")
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes, "delegated subtask result must not be pushed directly to IM")
	assert.Empty(t, replies, "delegated subtask result must not be pushed directly to IM")

	// The main conversation's own reply is the single IM message, anchored to
	// the main-conversation source message.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "任务完成回传主对话来源", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 8502})
	waitTransferOutboundText(t, e.adapter, "任务完成回传主对话来源")
	settle()
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	require.Len(t, replies, 1)
	assert.Equal(t, "om_inherit", replies[0].messageExtID)
	assert.Contains(t, replies[0].text, "任务完成回传主对话来源")
	assert.NotContains(t, replies[0].text, "#"+bindingItoa(task.ID)+" ")

	// Duplicate redelivery of the subtask completion is idempotent (no second
	// feedback delivery and no direct IM push).
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "子任务完成内容", WorkspaceId: task.WorkspaceID.Int64, Ts: 8501})
	settle()
	assert.Len(t, e.deliverer.snapshot(), 2)
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	assert.Len(t, replies, 1)
	d.Stop()
}

func TestIMTransfer_MainDelegatedTaskAndMainReplySingleIM(t *testing.T) {
	for _, order := range []string{"task_first", "main_first"} {
		t.Run(order, func(t *testing.T) {
			e := newTransferEnv(t)
			bot := e.newBot(t, e.owner1, "牛夫人", func(in *service.CreateBotInput) {
				in.DefaultProjectID = int64Ptr(e.p1.ID)
				in.ProjectIDs = []int64{e.p1.ID}
			})
			ch := e.channel(t, e.owner1, "order-ch")
			e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
				ChannelID: ch.ID, ExternalChatID: "oc_" + order,
				Purpose: service.BotChatBindingPurposeMain,
			})
			e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
				ChannelID: ch.ID, ChatExtID: "oc_" + order, ActorExtID: "u1",
				MessageExtID: "om_" + order, EventID: "evt_" + order,
				Text: "帮我安排牛小牛做任务", Kind: "message",
			})
			task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
				Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
				TaskType: service.BotTaskTypeAgent, Title: "牛小牛",
				Source:    service.BotTaskSourceBot,
				SourceRef: "workspace:" + bindingItoa(bot.MainWorkspaceID.Int64),
			})
			require.NoError(t, err)
			_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
			require.NoError(t, err)

			d := e.newDispatcher(t, e.adapter)
			defer d.Stop()
			taskEv := event.OutputEvent{
				Type: event.EventAgentDone, Content: "子任务结果：修复完成",
				WorkspaceId: task.WorkspaceID.Int64, Ts: 9001,
			}
			mainEv := event.OutputEvent{
				Type: event.EventAgentDone, Content: "牛夫人的最终回复",
				WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 9002,
			}

			if order == "task_first" {
				e.bus.Publish(taskEv)
				waitDeliverCalls(t, e.deliverer, bot.MainWorkspaceID.Int64, 2, "子任务结果：修复完成")
				settle()
				pushes, replies, _ := e.adapter.snapshot()
				assert.Empty(t, pushes, "task-first: delegated task must not push directly")
				assert.Empty(t, replies, "task-first: delegated task must not push directly")
				e.bus.Publish(mainEv)
			} else {
				e.bus.Publish(mainEv)
				waitTransferOutboundText(t, e.adapter, "牛夫人的最终回复")
				e.bus.Publish(taskEv)
				waitDeliverCalls(t, e.deliverer, bot.MainWorkspaceID.Int64, 2, "子任务结果：修复完成")
			}
			settle()
			pushes, replies, _ := e.adapter.snapshot()
			require.Equal(t, 1, len(pushes)+len(replies), "exactly one IM message, got pushes=%+v replies=%+v", pushes, replies)
			texts := make([]string, 0, 1)
			for _, p := range pushes {
				texts = append(texts, p.Text)
			}
			for _, r := range replies {
				texts = append(texts, r.text)
			}
			assert.Contains(t, texts[0], "牛夫人的最终回复")
			assert.NotContains(t, texts[0], "#"+bindingItoa(task.ID)+" 牛小牛")
		})
	}
}

func TestIMTransfer_MainDelegatedFeedbackAfterMainEndsAndRestart(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "restart-feedback-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "restart-feedback-ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_restart_fb",
		Purpose: service.BotChatBindingPurposeMain,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_restart_fb", ActorExtID: "u1",
		MessageExtID: "om_restart_fb", EventID: "evt-restart-fb",
		Text: "建任务", Kind: "message",
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "牛小牛",
		Source:    service.BotTaskSourceBot,
		SourceRef: "workspace:" + bindingItoa(bot.MainWorkspaceID.Int64),
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)

	d := e.newDispatcher(t, e.adapter)
	mainWS := bot.MainWorkspaceID.Int64
	// Main turn ends right after starting the task.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "已创建任务", WorkspaceId: mainWS, Ts: 9101})
	waitTransferOutboundText(t, e.adapter, "已创建任务")
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	require.Equal(t, 1, len(pushes)+len(replies))

	// Task finishes later: no direct task_result; feedback delivered to main.
	taskEv := event.OutputEvent{Type: event.EventAgentDone, Content: "修复完成详情", WorkspaceId: task.WorkspaceID.Int64, Ts: 9102}
	e.bus.Publish(taskEv)
	calls := waitDeliverCalls(t, e.deliverer, mainWS, 2, "修复完成详情")
	last := calls[len(calls)-1]
	assert.Contains(t, last.Content, "牛小牛")
	assert.Contains(t, last.Content, "修复完成详情")
	settle()
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	require.Len(t, replies, 1, "no direct task_result before main replies")

	// Restart: a fresh service/dispatcher recovers the restored pending origin,
	// dedupes the replayed task event persistently, and sends the main reply.
	d.Stop()
	adapter2 := &transferAdapter{}
	im2 := service.NewIMBotService(e.q, e.db, nil, service.NewAuthz(e.q, e.db), map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: adapter2,
	})
	im2.SetInbound(e.deliverer, nil)
	im2.SetBotService(e.svc)
	d2 := service.NewIMBotDispatcher(e.bus, e.q, im2, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: adapter2,
	})
	d2.Start()
	defer d2.Stop()

	e.bus.Publish(taskEv)
	settle()
	assert.Len(t, deliverCallsTo(e.deliverer, mainWS), 2, "replayed task event must not re-deliver feedback after restart")
	pushes, replies, _ = adapter2.snapshot()
	assert.Empty(t, pushes)
	assert.Empty(t, replies)

	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "任务已完成：修复完成详情", WorkspaceId: mainWS, Ts: 9103})
	waitTransferPush(t, adapter2, 1, "任务已完成")
	settle()
	pushes, replies, _ = adapter2.snapshot()
	assert.Empty(t, pushes)
	require.Len(t, replies, 1)
	assert.Equal(t, "om_restart_fb", replies[0].messageExtID)
	assert.Contains(t, replies[0].text, "任务已完成")

	// Duplicate main completion after the origin was consumed is a no-op.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "任务已完成：修复完成详情", WorkspaceId: mainWS, Ts: 9103})
	settle()
	pushes, replies, _ = adapter2.snapshot()
	assert.Empty(t, pushes)
	assert.Len(t, replies, 1)
}

func TestIMTransfer_MainDelegatedOutcomeOnceProgressSuppressedAndInteractionsReachable(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "delegated-interaction-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "delegated-interaction-ch")
	b := e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_delegated_int",
		Purpose: service.BotChatBindingPurposeMain,
	})
	e.setReplyPolicy(t, b.ID, service.BotReplyPolicyProgressAndFinal)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_delegated_int", ActorExtID: "u1",
		MessageExtID: "om_delegated_int", EventID: "evt-delegated-int",
		Text: "建任务并执行", Kind: "message",
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "交互任务",
		Source:    service.BotTaskSourceBot,
		SourceRef: "workspace:" + bindingItoa(bot.MainWorkspaceID.Int64),
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	task, err = e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err)

	// Progress events for delegated subtasks are suppressed (never direct IM).
	e.imbot.NotifyBotTaskProgress(e.ctx, e.owner1, bot, task, "status_changed")
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes)
	assert.Empty(t, replies)

	d := e.newDispatcher(t, e.adapter)
	defer d.Stop()
	// Permission requests remain reachable so the task cannot deadlock.
	e.bus.Publish(event.OutputEvent{
		Type: event.EventPermissionRequest, WorkspaceId: task.WorkspaceID.Int64, Ts: 9201,
		PermissionRequest: &event.PermissionRequestData{RequestID: 4242, ToolName: "Bash"},
	})
	waitTransferPush(t, e.adapter, 1, "允许吗")
	pushes, replies, _ = e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Equal(t, "oc_delegated_int", pushes[0].ChatExtID)
	require.Len(t, pushes[0].Buttons, 3)

	// Dispatcher and task outcome manager both report the same terminal turn:
	// one feedback delivery to main, no direct task_result to IM.
	taskEv := event.OutputEvent{Type: event.EventAgentDone, Content: "交互后最终结果", WorkspaceId: task.WorkspaceID.Int64, Ts: 9202}
	e.bus.Publish(taskEv)
	done := make(chan struct{})
	go func() {
		e.svc.HandleTaskAgentOutcome(e.ctx, taskEv)
		close(done)
	}()
	<-done
	waitDeliverCalls(t, e.deliverer, bot.MainWorkspaceID.Int64, 2, "交互后最终结果")
	settle()
	calls := deliverCallsTo(e.deliverer, bot.MainWorkspaceID.Int64)
	assert.Len(t, calls, 2, "terminal outcome must be fed back exactly once")
	pushes, replies, _ = e.adapter.snapshot()
	assert.Equal(t, 1, len(pushes)+len(replies), "only the interaction card may reach IM; no task_result duplicate")
}

func TestIMTransfer_MainDelegatedFeedbackPreservesPendingOriginFIFO(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "fifo-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "fifo-ch")
	e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_fifo",
		Purpose: service.BotChatBindingPurposeMain,
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_fifo", ActorExtID: "u1",
		MessageExtID: "om_fifo_a", EventID: "evt-fifo-a", Text: "消息 A", Kind: "message",
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_fifo", ActorExtID: "u1",
		MessageExtID: "om_fifo_b", EventID: "evt-fifo-b", Text: "消息 B", Kind: "message",
	})
	require.Len(t, deliverCallsTo(e.deliverer, bot.MainWorkspaceID.Int64), 2)

	// The delegated task inherits the oldest pending origin (turn A).
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "FIFO 子任务",
		Source:    service.BotTaskSourceBot,
		SourceRef: "workspace:" + bindingItoa(bot.MainWorkspaceID.Int64),
	})
	require.NoError(t, err)
	assert.Contains(t, task.Metadata, `"external_message_id":"om_fifo_a"`)
	assert.Contains(t, task.Metadata, `"delegated":true`)

	d := e.newDispatcher(t, e.adapter)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "FIFO 子任务结果", WorkspaceId: task.WorkspaceID.Int64, Ts: 9301})
	waitDeliverCalls(t, e.deliverer, bot.MainWorkspaceID.Int64, 3, "FIFO 子任务结果")
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes)
	assert.Empty(t, replies)
	d.Stop()

	// Simulate a restart with three pending origins ([A, B, feedback-A]); the
	// persisted FIFO must recover in order without overwriting entries.
	adapter2 := &transferAdapter{}
	im2 := service.NewIMBotService(e.q, e.db, nil, service.NewAuthz(e.q, e.db), map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: adapter2,
	})
	im2.SetInbound(e.deliverer, nil)
	im2.SetBotService(e.svc)
	d2 := service.NewIMBotDispatcher(e.bus, e.q, im2, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: adapter2,
	})
	d2.Start()
	defer d2.Stop()

	// Turn A reply, turn B reply, then the feedback turn's reply are routed in
	// FIFO order without overwriting each other's origins.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "回复 A", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 9302})
	waitTransferPush(t, adapter2, 1, "回复 A")
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "回复 B", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 9303})
	waitTransferPush(t, adapter2, 2, "回复 B")
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "结果回复 A", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 9304})
	waitTransferPush(t, adapter2, 3, "结果回复 A")
	settle()
	_, replies, _ = adapter2.snapshot()
	require.Len(t, replies, 3)
	assert.Equal(t, "om_fifo_a", replies[0].messageExtID)
	assert.Contains(t, replies[0].text, "回复 A")
	assert.Equal(t, "om_fifo_b", replies[1].messageExtID)
	assert.Contains(t, replies[1].text, "回复 B")
	assert.Equal(t, "om_fifo_a", replies[2].messageExtID)
	assert.Contains(t, replies[2].text, "结果回复 A")
}

// TestIMTransfer_BackfilledLegacyDelegatedTaskRoutesToMainConversation covers
// task #47: after the startup backfill, historical tasks created by an
// IM-triggered main conversation (metadata.im_origin without delegated) route
// their terminal outcome through the main conversation, while historical
// direct IM task-binding tasks keep replying directly to IM and already
// terminal tasks emit nothing.
func TestIMTransfer_BackfilledLegacyDelegatedTaskRoutesToMainConversation(t *testing.T) {
	e := newTransferEnv(t)
	bot := e.newBot(t, e.owner1, "backfill-legacy-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, e.owner1, "backfill-legacy-ch")
	mainBinding := e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_backfill_main",
		Purpose: service.BotChatBindingPurposeMain,
	})
	directBinding := e.binding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_backfill_direct",
		Purpose: service.BotChatBindingPurposeTask,
	})
	mainWS := bot.MainWorkspaceID.Int64

	legacyOrigin := map[string]any{
		"channel_id": ch.ID, "channel_type": "lark", "chat_id": "oc_backfill_main",
		"external_message_id": "om_backfill_legacy", "binding_id": mainBinding.ID,
		"sender_id": "u1", "sender_name": "Legacy User", "reply_policy": "final_only",
	}
	legacyMeta, err := json.Marshal(map[string]any{
		"description": "historical delegated task",
		"im_origin":   legacyOrigin,
	})
	require.NoError(t, err)
	createLegacy := func(title, status string, sourceRef string, meta string) store.BotTask {
		t.Helper()
		task, cerr := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
			Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
			TaskType: service.BotTaskTypeAgent, Title: title,
			Source: service.BotTaskSourceBot, SourceRef: sourceRef, Metadata: meta,
		})
		require.NoError(t, cerr)
		require.NotContains(t, task.Metadata, `"delegated":true`)
		if status != service.BotTaskStatusQueued {
			_, uerr := e.q.UpdateBotTaskStatus(e.ctx, store.UpdateBotTaskStatusParams{Status: status, ID: task.ID})
			require.NoError(t, uerr)
		}
		return task
	}

	// Historical main-conversation delegated task still waiting_human at upgrade.
	legacyTask := createLegacy("历史委派任务", service.BotTaskStatusWaitingHuman,
		"workspace:"+bindingItoa(mainWS), string(legacyMeta))
	// Historical direct IM task-binding task.
	directMeta, err := json.Marshal(map[string]any{
		"im_origin": map[string]any{
			"channel_id": ch.ID, "channel_type": "lark", "chat_id": "oc_backfill_direct",
			"external_message_id": "om_backfill_direct", "binding_id": directBinding.ID,
			"sender_id": "u2", "sender_name": "Direct User", "reply_policy": "final_only",
		},
	})
	require.NoError(t, err)
	directTask := createLegacy("历史直接任务", service.BotTaskStatusRunning,
		"im:1:evt-direct", string(directMeta))
	// Historical already-terminal tasks (must be marked but emit no messages).
	doneTask := createLegacy("历史已完成委派", service.BotTaskStatusDone,
		"workspace:"+bindingItoa(mainWS), string(legacyMeta))
	cancelledTask := createLegacy("历史已取消委派", service.BotTaskStatusCancelled,
		"workspace:"+bindingItoa(mainWS), string(legacyMeta))

	// Simulate the upgrade startup migration: clear the marker and re-run
	// store.Migrate (the one-time backfill sees the pre-upgrade rows).
	_, err = e.db.Exec(`DELETE FROM schema_migrations WHERE key = 'bot_task_im_origin_delegated_backfill_v1'`)
	require.NoError(t, err)
	store.Migrate(e.db)

	reloaded, err := e.q.GetBotTask(e.ctx, legacyTask.ID)
	require.NoError(t, err)
	assert.Contains(t, reloaded.Metadata, `"delegated":true`)
	assert.Contains(t, reloaded.Metadata, `"main_workspace_id":`+bindingItoa(mainWS))
	assert.Contains(t, reloaded.Metadata, `"external_message_id":"om_backfill_legacy"`)
	assert.Contains(t, reloaded.Metadata, `"description":"historical delegated task"`)
	assert.Equal(t, service.BotTaskStatusWaitingHuman, reloaded.Status)

	directReloaded, err := e.q.GetBotTask(e.ctx, directTask.ID)
	require.NoError(t, err)
	assert.NotContains(t, directReloaded.Metadata, `"delegated"`)
	assert.NotContains(t, directReloaded.Metadata, `"main_workspace_id"`)

	doneReloaded, err := e.q.GetBotTask(e.ctx, doneTask.ID)
	require.NoError(t, err)
	assert.Contains(t, doneReloaded.Metadata, `"delegated":true`)
	assert.Equal(t, service.BotTaskStatusDone, doneReloaded.Status)
	cancelledReloaded, err := e.q.GetBotTask(e.ctx, cancelledTask.ID)
	require.NoError(t, err)
	assert.Contains(t, cancelledReloaded.Metadata, `"delegated":true`)
	assert.Equal(t, service.BotTaskStatusCancelled, cancelledReloaded.Status)

	d := e.newDispatcher(t, e.adapter)
	settle()
	pushes, replies, _ := e.adapter.snapshot()
	assert.Empty(t, pushes, "backfill of terminal tasks must not emit messages")
	assert.Empty(t, replies, "backfill of terminal tasks must not emit messages")
	assert.Empty(t, e.deliverer.snapshot(), "backfill must not deliver to the main conversation")

	// Direct IM task binding keeps the direct reply path.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "直接任务结果", WorkspaceId: directTask.WorkspaceID.Int64, Ts: 9501})
	waitTransferPush(t, e.adapter, 1, "直接任务结果")
	settle()
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	require.Len(t, replies, 1)
	assert.Equal(t, "om_backfill_direct", replies[0].messageExtID)
	assert.Empty(t, deliverCallsTo(e.deliverer, mainWS))

	// Backfilled legacy delegated task: result goes to the main conversation,
	// not directly to IM.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "历史委派任务结果", WorkspaceId: legacyTask.WorkspaceID.Int64, Ts: 9502})
	calls := waitDeliverCalls(t, e.deliverer, mainWS, 1, "历史委派任务结果")
	assert.Contains(t, calls[len(calls)-1].Content, "历史委派任务")
	assert.Len(t, deliverCallsTo(e.deliverer, mainWS), 1)
	settle()
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes, "legacy delegated task must not push directly to IM")
	require.Len(t, replies, 1, "legacy delegated task must not push directly to IM")

	// The main conversation's reply is the single new IM message, anchored to
	// the original legacy origin message.
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "主对话最终回复", WorkspaceId: mainWS, Ts: 9503})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, rs, _ := e.adapter.snapshot()
		if len(rs) >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	settle()
	pushes, replies, _ = e.adapter.snapshot()
	assert.Empty(t, pushes)
	require.Len(t, replies, 2)
	assert.Equal(t, "om_backfill_legacy", replies[1].messageExtID)
	assert.Contains(t, replies[1].text, "主对话最终回复")
	d.Stop()
}
