package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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

type reactionCall struct {
	messageExtID string
	reaction     string
}

type reactorAdapter struct {
	*transferAdapter
	rmu        sync.Mutex
	reacts     []reactionCall
	removes    []reactionCall
	order      []string
	reactErr   error
	removeErr  error
	reactionID string
}

func (a *reactorAdapter) Push(ctx context.Context, cred imbot.Credential, msg imbot.OutboundMessage) error {
	a.rmu.Lock()
	a.order = append(a.order, "push")
	a.rmu.Unlock()
	return a.transferAdapter.Push(ctx, cred, msg)
}

func (a *reactorAdapter) Reply(ctx context.Context, cred imbot.Credential, messageExtID, text string) error {
	a.rmu.Lock()
	a.order = append(a.order, "reply")
	a.rmu.Unlock()
	return a.transferAdapter.Reply(ctx, cred, messageExtID, text)
}

func (a *reactorAdapter) React(_ context.Context, _ imbot.Credential, messageExtID string, reaction imbot.Reaction) (string, error) {
	a.rmu.Lock()
	defer a.rmu.Unlock()
	a.reacts = append(a.reacts, reactionCall{messageExtID: messageExtID, reaction: string(reaction)})
	if a.reactErr != nil {
		return "", a.reactErr
	}
	a.order = append(a.order, "react")
	if a.reactionID != "" {
		return a.reactionID, nil
	}
	return string(imbot.ReactionProcessing), nil
}

func (a *reactorAdapter) RemoveReaction(_ context.Context, _ imbot.Credential, messageExtID, reactionID string) error {
	a.rmu.Lock()
	defer a.rmu.Unlock()
	a.removes = append(a.removes, reactionCall{messageExtID: messageExtID, reaction: reactionID})
	a.order = append(a.order, "remove")
	return a.removeErr
}

func (a *reactorAdapter) setReactErr(err error) {
	a.rmu.Lock()
	defer a.rmu.Unlock()
	a.reactErr = err
}

func (a *reactorAdapter) setRemoveErr(err error) {
	a.rmu.Lock()
	defer a.rmu.Unlock()
	a.removeErr = err
}

func (a *reactorAdapter) snapshotReacts() []reactionCall {
	a.rmu.Lock()
	defer a.rmu.Unlock()
	return append([]reactionCall(nil), a.reacts...)
}

func (a *reactorAdapter) snapshotRemoves() []reactionCall {
	a.rmu.Lock()
	defer a.rmu.Unlock()
	return append([]reactionCall(nil), a.removes...)
}

func (a *reactorAdapter) snapshotOrder() []string {
	a.rmu.Lock()
	defer a.rmu.Unlock()
	return append([]string(nil), a.order...)
}

type reactionEnv struct {
	*botTestEnv
	imbot     *service.IMBotService
	adapter   *reactorAdapter
	deliverer *bindingDeliverer
	bus       *event.Bus
}

func newReactionEnv(t *testing.T) *reactionEnv {
	t.Helper()
	base := newBotTestEnv(t)
	base.db.SetMaxOpenConns(1)
	adapter := &reactorAdapter{transferAdapter: &transferAdapter{}}
	adapters := map[imbot.ChannelType]imbot.ChannelAdapter{imbot.ChannelLark: adapter}
	im := service.NewIMBotService(base.q, base.db, nil, service.NewAuthz(base.q, base.db), adapters)
	deliverer := &bindingDeliverer{}
	bus := event.NewBus()
	im.SetInbound(deliverer, nil)
	im.SetBotService(base.svc)
	base.svc.SetTaskNotifier(im)
	base.svc.SetMessageDeliverer(deliverer)
	return &reactionEnv{botTestEnv: base, imbot: im, adapter: adapter, deliverer: deliverer, bus: bus}
}

func (e *reactionEnv) channel(t *testing.T, name string) store.ImBotChannel {
	t.Helper()
	ch, err := e.q.CreateIMBotChannel(e.ctx, store.CreateIMBotChannelParams{
		OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, ChannelType: "lark", Name: name,
		ConnectionMode: "stream", CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	require.NoError(t, err)
	require.NoError(t, e.q.SetIMBotChannelOwnerActor(e.ctx, store.SetIMBotChannelOwnerActorParams{
		OwnerActorID: "u_owner", ID: ch.ID,
	}))
	return ch
}

func (e *reactionEnv) binding(t *testing.T, botID int64, in service.CreateBotChatBindingInput) store.BotChatBinding {
	t.Helper()
	if in.Allowlist == nil {
		in.Allowlist = json.RawMessage(`[]`)
	}
	b, err := e.svc.CreateBotChatBinding(e.ctx, e.owner1, botID, in)
	require.NoError(t, err)
	return b
}

func (e *reactionEnv) newDispatcher(t *testing.T) *service.IMBotDispatcher {
	t.Helper()
	d := service.NewIMBotDispatcher(e.bus, e.q, e.imbot, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: e.adapter,
	})
	d.Start()
	t.Cleanup(d.Stop)
	return d
}

func waitForCondition(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met: %s", msg)
}

func TestIMProcessing_MainBindingMarksAndClearsOnDoneAndFailed(t *testing.T) {
	e := newReactionEnv(t)
	bot := e.newBot(t, e.owner1, "proc-main-bot")
	ch := e.channel(t, "proc-main-ch")
	e.binding(t, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_proc_main",
		Purpose: service.BotChatBindingPurposeMain,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_main", ActorExtID: "u_owner",
		MessageExtID: "om_proc_1", EventID: "proc-main-1", Text: "你好", Kind: "message",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[0].WorkspaceID)

	reacts := e.adapter.snapshotReacts()
	require.Len(t, reacts, 1)
	assert.Equal(t, "om_proc_1", reacts[0].messageExtID)
	assert.Equal(t, string(imbot.ReactionProcessing), reacts[0].reaction)

	d := e.newDispatcher(t)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "主对话回复", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 1001})
	waitTransferOutboundText(t, e.adapter.transferAdapter, "主对话回复")
	removes := e.adapter.snapshotRemoves()
	require.Len(t, removes, 1)
	assert.Equal(t, "om_proc_1", removes[0].messageExtID)
	assert.Equal(t, string(imbot.ReactionProcessing), removes[0].reaction)

	// Agent failure clears the marker as well.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_main", ActorExtID: "u_owner",
		MessageExtID: "om_proc_2", EventID: "proc-main-2", Text: "再来", Kind: "message",
	})
	require.Len(t, e.adapter.snapshotReacts(), 2)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentFailed, Content: "失败了", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 1002})
	waitTransferOutboundText(t, e.adapter.transferAdapter, "失败了")
	removes = e.adapter.snapshotRemoves()
	require.Len(t, removes, 2)
	assert.Equal(t, "om_proc_2", removes[1].messageExtID)

	// Clearing again is idempotent: no extra RemoveReaction, no panic.
	e.imbot.ClearProcessingReactions(e.ctx, bot.MainWorkspaceID.Int64)
	settle()
	assert.Len(t, e.adapter.snapshotRemoves(), 2)
	_ = d
}

func TestIMProcessing_TaskBindingMarksAfterReceiptAndClearsOnDoneStopDelete(t *testing.T) {
	e := newReactionEnv(t)
	bot := e.newBot(t, e.owner1, "proc-task-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})
	ch := e.channel(t, "proc-task-ch")
	e.binding(t, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_proc_task",
		Purpose:          service.BotChatBindingPurposeTask,
		DefaultProjectID: int64Ptr(e.p1.ID),
		ReplyPolicy:      service.BotChatBindingReplyProgressAndFinal,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_task", ActorExtID: "u_owner",
		MessageExtID: "om_task_1", EventID: "proc-task-1", Text: "做任务", Kind: "message",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]
	require.True(t, task.WorkspaceID.Valid)

	reacts := e.adapter.snapshotReacts()
	require.Len(t, reacts, 1)
	assert.Equal(t, "om_task_1", reacts[0].messageExtID)
	assert.Equal(t, string(imbot.ReactionProcessing), reacts[0].reaction)
	// The creation receipt Push stops WeChat's heartbeat, so React must come after it.
	order := e.adapter.snapshotOrder()
	replyIdx := slices.Index(order, "reply")
	reactIdx := slices.Index(order, "react")
	require.GreaterOrEqual(t, replyIdx, 0, "expected creation receipt reply, order=%v", order)
	require.GreaterOrEqual(t, reactIdx, 0, "expected React call, order=%v", order)
	assert.Less(t, replyIdx, reactIdx, "React must run after the creation receipt, order=%v", order)

	d := e.newDispatcher(t)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "任务完成", WorkspaceId: task.WorkspaceID.Int64, Ts: 2001})
	waitTransferOutboundText(t, e.adapter.transferAdapter, "任务完成")
	removes := e.adapter.snapshotRemoves()
	require.Len(t, removes, 1)
	assert.Equal(t, "om_task_1", removes[0].messageExtID)
	_ = d

	// Stopping a task without a terminal agent event also clears its marker.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_task", ActorExtID: "u_owner",
		MessageExtID: "om_task_2", EventID: "proc-task-2", Text: "第二个任务", Kind: "message",
	})
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	var task2 store.BotTask
	for _, tk := range tasks {
		if tk.ID != task.ID {
			task2 = tk
		}
	}
	require.NotZero(t, task2.ID)
	require.Len(t, e.adapter.snapshotReacts(), 2)
	_, err = e.svc.StopBotTask(e.ctx, e.owner1, bot.ID, task2.ID)
	require.NoError(t, err)
	waitForCondition(t, func() bool { return len(e.adapter.snapshotRemoves()) == 2 }, "task stop should clear marker")
	removes = e.adapter.snapshotRemoves()
	assert.Equal(t, "om_task_2", removes[1].messageExtID)

	// Deleting a task without a terminal agent event clears its marker too.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_task", ActorExtID: "u_owner",
		MessageExtID: "om_task_3", EventID: "proc-task-3", Text: "第三个任务", Kind: "message",
	})
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 3)
	var task3 store.BotTask
	for _, tk := range tasks {
		if tk.ID != task.ID && tk.ID != task2.ID {
			task3 = tk
		}
	}
	require.NotZero(t, task3.ID)
	require.Len(t, e.adapter.snapshotReacts(), 3)
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task3.ID))
	waitForCondition(t, func() bool { return len(e.adapter.snapshotRemoves()) == 3 }, "task delete should clear marker")
	removes = e.adapter.snapshotRemoves()
	assert.Equal(t, "om_task_3", removes[2].messageExtID)
}

func TestIMProcessing_UnsupportedAdapterIsNoop(t *testing.T) {
	e := newBotBindingTestEnv(t) // bindingAdapter does not implement imbot.MessageReactor
	bot := e.newBot(t, e.owner1, "proc-unsupported-bot")
	ch := e.newChannel(t, e.owner1, "proc-unsupported-ch")
	e.ownerActor(t, ch.ID, "u_owner")
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_proc_unsup",
		Purpose: service.BotChatBindingPurposeMain,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_unsup", ActorExtID: "u_owner",
		MessageExtID: "om_unsup", EventID: "proc-unsup-1", Text: "你好", Kind: "message",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[0].WorkspaceID)

	// Clearing with an adapter that cannot react must not panic or error out.
	e.imbot.ClearProcessingReactions(e.ctx, calls[0].WorkspaceID)
}

func TestIMProcessing_ReactErrorDoesNotBlockDelivery(t *testing.T) {
	e := newReactionEnv(t)
	e.adapter.setReactErr(errors.New("react failed"))
	bot := e.newBot(t, e.owner1, "proc-err-bot")
	ch := e.channel(t, "proc-err-ch")
	e.binding(t, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_proc_err",
		Purpose: service.BotChatBindingPurposeMain,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_err", ActorExtID: "u_owner",
		MessageExtID: "om_err", EventID: "proc-err-1", Text: "错误不影响投递", Kind: "message",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[0].WorkspaceID)
	require.Len(t, e.adapter.snapshotReacts(), 1, "React was attempted")

	d := e.newDispatcher(t)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "仍然回复", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 3001})
	waitTransferOutboundText(t, e.adapter.transferAdapter, "仍然回复")
	assert.Empty(t, e.adapter.snapshotRemoves(), "a failed React records no marker")
	_ = d
}

func TestIMProcessing_RemoveErrorDoesNotBreakResultReply(t *testing.T) {
	e := newReactionEnv(t)
	bot := e.newBot(t, e.owner1, "proc-rm-err-bot")
	ch := e.channel(t, "proc-rm-err-ch")
	e.binding(t, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_proc_rm_err",
		Purpose: service.BotChatBindingPurposeMain,
	})

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_proc_rm_err", ActorExtID: "u_owner",
		MessageExtID: "om_rm_err", EventID: "proc-rm-err-1", Text: "清理失败", Kind: "message",
	})
	require.Len(t, e.adapter.snapshotReacts(), 1)
	e.adapter.setRemoveErr(errors.New("remove failed"))

	d := e.newDispatcher(t)
	e.bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "结果照常", WorkspaceId: bot.MainWorkspaceID.Int64, Ts: 4001})
	waitTransferOutboundText(t, e.adapter.transferAdapter, "结果照常")
	waitForCondition(t, func() bool { return len(e.adapter.snapshotRemoves()) == 1 }, "RemoveReaction should be attempted")

	// Marker is still cleared on failure: a repeated clear does not retry or panic.
	e.imbot.ClearProcessingReactions(e.ctx, bot.MainWorkspaceID.Int64)
	settle()
	assert.Len(t, e.adapter.snapshotRemoves(), 1)
	_ = d
}
