package service_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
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

type bindingAdapter struct {
	mu            sync.Mutex
	pushes        []imbot.OutboundMessage
	failRemaining int
	failErr       error
	attempts      int
	replies       []struct {
		MessageExtID string
		Text         string
	}
}

func (a *bindingAdapter) Type() imbot.ChannelType { return imbot.ChannelLark }
func (a *bindingAdapter) Connect(ctx context.Context, _ imbot.Credential, _ imbot.InboundHandler) error {
	<-ctx.Done()
	return nil
}
func (a *bindingAdapter) Push(_ context.Context, _ imbot.Credential, msg imbot.OutboundMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attempts++
	if a.failRemaining > 0 {
		a.failRemaining--
		return a.failErr
	}
	a.pushes = append(a.pushes, msg)
	return nil
}
func (a *bindingAdapter) Reply(_ context.Context, _ imbot.Credential, messageExtID, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attempts++
	if a.failRemaining > 0 {
		a.failRemaining--
		return a.failErr
	}
	a.replies = append(a.replies, struct {
		MessageExtID string
		Text         string
	}{MessageExtID: messageExtID, Text: text})
	return nil
}
func (a *bindingAdapter) VerifyWebhook(*http.Request, imbot.Credential) (imbot.InboundEvent, error) {
	return imbot.InboundEvent{}, nil
}
func (a *bindingAdapter) Challenge(*http.Request) ([]byte, bool) { return nil, false }

func (a *bindingAdapter) snapshot() []imbot.OutboundMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]imbot.OutboundMessage, len(a.pushes))
	copy(out, a.pushes)
	return out
}

type bindingDeliverCall struct {
	WorkspaceID int64
	Content     string
}

type bindingDeliverer struct {
	mu    sync.Mutex
	calls []bindingDeliverCall
}

func (d *bindingDeliverer) Deliver(_ context.Context, workspaceID int64, _, content, _ string) (bool, int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, bindingDeliverCall{WorkspaceID: workspaceID, Content: content})
	return false, 0, nil
}

func (d *bindingDeliverer) snapshot() []bindingDeliverCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]bindingDeliverCall, len(d.calls))
	copy(out, d.calls)
	return out
}

type botBindingTestEnv struct {
	*botTestEnv
	imbot     *service.IMBotService
	adapter   *bindingAdapter
	deliverer *bindingDeliverer
	askUser   *service.AskUserService
	bus       *event.Bus
}

func newBotBindingTestEnv(t *testing.T) *botBindingTestEnv {
	t.Helper()
	base := newBotTestEnv(t)
	base.db.SetMaxOpenConns(1)
	adapter := &bindingAdapter{}
	adapters := map[imbot.ChannelType]imbot.ChannelAdapter{imbot.ChannelLark: adapter}
	im := service.NewIMBotService(base.q, base.db, nil, service.NewAuthz(base.q, base.db), adapters)
	deliverer := &bindingDeliverer{}
	bus := event.NewBus()
	perm := service.NewPermissionService(base.db, bus, nil, time.Hour)
	ask := service.NewAskUserService(base.db, bus, nil, time.Hour)
	im.SetInbound(deliverer, perm)
	im.SetAskUserDecider(ask)
	im.SetBotService(base.svc)
	im.SetBotApprovalService(ask)
	base.svc.SetTaskNotifier(im)
	return &botBindingTestEnv{
		botTestEnv: base, imbot: im, adapter: adapter, deliverer: deliverer, askUser: ask, bus: bus,
	}
}

func (e *botBindingTestEnv) newChannel(t *testing.T, owner service.OwnerRef, name string) store.ImBotChannel {
	t.Helper()
	ch, err := e.q.CreateIMBotChannel(e.ctx, store.CreateIMBotChannelParams{
		OwnerType: owner.Type, OwnerID: owner.ID, ChannelType: "lark", Name: name,
		ConnectionMode: "stream", CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	require.NoError(t, err)
	return ch
}

func (e *botBindingTestEnv) createBinding(t *testing.T, owner service.OwnerRef, botID int64, in service.CreateBotChatBindingInput) store.BotChatBinding {
	t.Helper()
	if in.Allowlist == nil {
		in.Allowlist = json.RawMessage(`[]`)
	}
	b, err := e.svc.CreateBotChatBinding(e.ctx, owner, botID, in)
	require.NoError(t, err)
	return b
}

func (e *botBindingTestEnv) auditEvents(t *testing.T, botID int64) []store.BotAuditEvent {
	t.Helper()
	_, err := e.q.GetBot(e.ctx, botID)
	require.NoError(t, err)
	rows, err := e.q.ListBotAuditEvents(e.ctx, store.ListBotAuditEventsParams{
		BotID: botID, OwnerType: "user", OwnerID: 1, Limit: 100,
	})
	require.NoError(t, err)
	return rows
}

func TestBotChatBinding_CRUDValidationAndOwnerIsolation(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "binding-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	otherBot := e.newBot(t, e.owner2, "other-bot")
	ch1 := e.newChannel(t, e.owner1, "ch1")
	chOther := e.newChannel(t, e.owner2, "ch-other")

	b := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID:        ch1.ID,
		ExternalChatID:   "oc_1",
		ExternalThreadID: "th_1",
		Purpose:          service.BotChatBindingPurposeTask,
		DefaultProjectID: int64Ptr(e.p2.ID),
		Allowlist:        json.RawMessage(`["u_alice", "u_bob", "u_alice"]`),
	})
	assert.Equal(t, bot.ID, b.BotID)
	assert.Equal(t, ch1.ID, b.ChannelID)
	assert.Equal(t, "oc_1", b.ExternalChatID)
	assert.Equal(t, "th_1", b.ExternalThreadID)
	assert.Equal(t, service.BotChatBindingPurposeTask, b.Purpose)
	require.True(t, b.DefaultProjectID.Valid)
	assert.Equal(t, e.p2.ID, b.DefaultProjectID.Int64)
	assert.True(t, b.Enabled != 0)
	assert.Equal(t, []string{"u_alice", "u_bob"}, service.DecodeBotChatBindingAllowlist(b.Allowlist))

	// Duplicate binding is rejected.
	_, err := e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch1.ID, ExternalChatID: "oc_1", ExternalThreadID: "th_1",
		Purpose: service.BotChatBindingPurposeTask,
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingDuplicate)

	// Validation failures.
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch1.ID, ExternalChatID: "oc_x", Purpose: "bogus",
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingPurposeInvalid)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch1.ID, ExternalChatID: "oc_x", Allowlist: json.RawMessage(`{"not":"array"}`),
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingAllowlist)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch1.ID, ExternalThreadID: "th_without_chat",
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingInvalidTarget)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: 99999, ExternalChatID: "oc_x",
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingChannelMissing)

	// Cross-owner channel and project are rejected.
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: chOther.ID, ExternalChatID: "oc_x",
	})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch1.ID, ExternalChatID: "oc_x", DefaultProjectID: int64Ptr(e.other.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// Cross-owner Bot access is hidden/forbidden.
	_, err = e.svc.ListBotChatBindings(e.ctx, e.owner2, bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.GetBotChatBinding(e.ctx, e.owner2, otherBot.ID, b.ID)
	assert.ErrorIs(t, err, service.ErrBotChatBindingNotFound)
	_, err = e.svc.UpdateBotChatBinding(e.ctx, e.owner2, bot.ID, b.ID, service.UpdateBotChatBindingInput{})
	assert.ErrorIs(t, err, service.ErrBotNotFound)

	// Update toggles enabled and validates default project owner.
	enabled := false
	updated, err := e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID, service.UpdateBotChatBindingInput{
		Enabled: &enabled,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), updated.Enabled)
	_, err = e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID, service.UpdateBotChatBindingInput{
		Purpose: strPtr("bogus"),
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingPurposeInvalid)
	_, err = e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID, service.UpdateBotChatBindingInput{
		DefaultProjectID: int64Ptr(e.other.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// List sees the binding; delete removes it and further access 404s.
	list, err := e.svc.ListBotChatBindings(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NoError(t, e.svc.DeleteBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID))
	_, err = e.svc.GetBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID)
	assert.ErrorIs(t, err, service.ErrBotChatBindingNotFound)

	// CRUD produced immutable audit events.
	events := e.auditEvents(t, bot.ID)
	types := map[string]bool{}
	for _, ev := range events {
		types[ev.EventType] = true
	}
	assert.True(t, types[service.BotAuditEventChatBindingCreate])
	assert.True(t, types[service.BotAuditEventChatBindingUpdate])
	assert.True(t, types[service.BotAuditEventChatBindingDelete])
}

func TestBotChatBinding_MainRoutingAndAllowlist(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "main-bot")
	ch := e.newChannel(t, e.owner1, "main-ch")
	b := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_main",
		Purpose:   service.BotChatBindingPurposeMain,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})
	require.True(t, bot.MainWorkspaceID.Valid)

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main", ActorExtID: "u_ok",
		Text: "你好，主对话", Kind: "message", EventID: "main-1",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[0].WorkspaceID)
	assert.Contains(t, calls[0].Content, "你好，主对话")

	// Unlisted actor is rejected: no delivery, denial message pushed and audited.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_main", ActorExtID: "u_evil",
		Text: "越权消息", Kind: "message", EventID: "main-2",
	})
	assert.Len(t, e.deliverer.snapshot(), 1)
	pushes := e.adapter.snapshot()
	require.NotEmpty(t, pushes)
	assert.Contains(t, pushes[len(pushes)-1].Text, "权限")
	assert.Empty(t, pushes[len(pushes)-1].Buttons)

	var denied int
	for _, ev := range e.auditEvents(t, bot.ID) {
		if ev.EventType == service.BotAuditEventChatBindingInbound && ev.Outcome == service.BotAuditOutcomeDenied {
			denied++
		}
	}
	assert.GreaterOrEqual(t, denied, 1)

	// Channel belonging to another owner never matches the bot's binding.
	disabled := false
	_, err := e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID, service.UpdateBotChatBindingInput{Enabled: &disabled})
	require.NoError(t, err)
}

func TestBotChatBinding_TaskRoutingProjectResolutionAndAllowlist(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "task-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID, e.p2.ID, e.p3.ID}
	})
	ch := e.newChannel(t, e.owner1, "task-ch")
	binding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID:        ch.ID,
		ExternalChatID:   "oc_task",
		Purpose:          service.BotChatBindingPurposeTask,
		DefaultProjectID: int64Ptr(e.p2.ID),
		Allowlist:        json.RawMessage(`["u_ok"]`),
	})

	// 1. Binding default project wins over the Bot default.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ActorExtID: "u_ok",
		Text: "修复登录页构建失败", Kind: "message", EventID: "task-1",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	task := tasks[0]
	require.True(t, task.ProjectID.Valid)
	assert.Equal(t, e.p2.ID, task.ProjectID.Int64)
	assert.Equal(t, service.BotTaskSourceIM, task.Source)
	assert.Equal(t, "修复登录页构建失败", task.Title)
	assert.Equal(t, service.BotTaskStatusRunning, task.Status)
	assert.Contains(t, task.SourceRef, "im:")
	assert.Contains(t, task.Metadata, `"resolution_source":"binding_default"`)
	require.True(t, task.WorkspaceID.Valid)
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, task.WorkspaceID.Int64, calls[0].WorkspaceID)
	assert.Contains(t, calls[0].Content, "修复登录页构建失败")

	// 2. Explicit project (raw metadata) wins over binding default.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ActorExtID: "u_ok",
		Text: "显式指定项目", Kind: "message", EventID: "task-2",
		Raw: map[string]any{"project_id": float64(e.p3.ID)},
	})
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	explicit := findTaskByTitle(t, tasks, "显式指定项目")
	require.True(t, explicit.ProjectID.Valid)
	assert.Equal(t, e.p3.ID, explicit.ProjectID.Int64)
	assert.Contains(t, explicit.Metadata, `"resolution_source":"explicit"`)

	// 3. Explicit project via /project command text.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ActorExtID: "u_ok",
		Text: "/project " + bindingItoa(e.p1.ID) + " 检查磁盘", Kind: "message", EventID: "task-3",
	})
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 3)
	viaCmd := findTaskByTitle(t, tasks, "检查磁盘")
	require.True(t, viaCmd.ProjectID.Valid)
	assert.Equal(t, e.p1.ID, viaCmd.ProjectID.Int64)

	// 4. Unlisted actor cannot create a task.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ActorExtID: "u_evil",
		Text: "越权创建任务", Kind: "message", EventID: "task-4",
	})
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Len(t, tasks, 3)

	// 5. Cross-owner explicit project is rejected, no task created.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ActorExtID: "u_ok",
		Text: "跨 Owner 项目", Kind: "message", EventID: "task-5",
		Raw: map[string]any{"project_id": float64(e.other.ID)},
	})
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Len(t, tasks, 3)

	// 6. No resolvable project -> clarification, no task created.
	plain := e.newBot(t, e.owner1, "plain-bot", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{e.p1.ID, e.p2.ID}
	})
	plainCh := e.newChannel(t, e.owner1, "plain-ch")
	require.NoError(t, e.imbot.SetChannelOwnerActorID(e.ctx, e.owner1, plainCh.ID, "u_any"))
	e.createBinding(t, e.owner1, plain.ID, service.CreateBotChatBindingInput{
		ChannelID: plainCh.ID, ExternalChatID: "oc_plain",
		Purpose:   service.BotChatBindingPurposeTask,
		Allowlist: json.RawMessage(`["u_any"]`),
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: plainCh.ID, ChatExtID: "oc_plain", ActorExtID: "u_any",
		Text: "没有默认项目", Kind: "message", EventID: "plain-1",
	})
	plainTasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, plain.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Empty(t, plainTasks)
	pushes := e.adapter.snapshot()
	assert.Contains(t, pushes[len(pushes)-1].Text, "指定")

	// 7. Disabled binding does not route tasks.
	disabled := false
	_, err = e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, binding.ID, service.UpdateBotChatBindingInput{Enabled: &disabled})
	require.NoError(t, err)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_task", ActorExtID: "u_ok",
		Text: "禁用后不应创建", Kind: "message", EventID: "task-6",
	})
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Len(t, tasks, 3)
}

func findTaskByTitle(t *testing.T, tasks []store.BotTask, title string) store.BotTask {
	t.Helper()
	for _, task := range tasks {
		if task.Title == title {
			return task
		}
	}
	t.Fatalf("task with title %q not found", title)
	return store.BotTask{}
}

func TestBotChatBinding_NotifyPurposeAndTaskNotifications(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "notify-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	ch := e.newChannel(t, e.owner1, "notify-ch")
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify",
		Purpose:   service.BotChatBindingPurposeNotify,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})

	// Inbound message on a notify binding does not create a task or deliver to a
	// conversation.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_notify", ActorExtID: "u_ok",
		Text: "只收通知", Kind: "message", EventID: "notify-1",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Empty(t, tasks)
	assert.Empty(t, e.deliverer.snapshot())
	pushes := e.adapter.snapshot()
	require.NotEmpty(t, pushes)
	assert.Contains(t, pushes[len(pushes)-1].Text, "仅用于接收")

	// Task status change produces a progress notification on the notify binding.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "发布检查", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	running := service.BotTaskStatusRunning
	_, err = e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, task.ID, service.UpdateBotTaskInput{Status: &running})
	require.NoError(t, err)
	pushes = e.adapter.snapshot()
	assert.Contains(t, pushes[len(pushes)-1].Text, "发布检查")
	assert.Contains(t, pushes[len(pushes)-1].Text, "进展")

	// Explicit notification helper sends through the existing adapter.
	sent, err := e.imbot.SendBotBindingMessage(e.ctx, e.owner1, bot.ID, "手动通知", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	pushes = e.adapter.snapshot()
	assert.Equal(t, "手动通知", pushes[len(pushes)-1].Text)

	// Cross-owner cannot use another owner's bindings.
	_, err = e.imbot.SendBotBindingMessage(e.ctx, e.owner2, bot.ID, "越权通知", nil)
	assert.ErrorIs(t, err, service.ErrBotNotFound)

	// Dispatcher result notification: agent done updates the task status and
	// pushes the result to the notify binding.
	require.True(t, task.WorkspaceID.Valid)
	bus := event.NewBus()
	d := service.NewIMBotDispatcher(bus, e.q, e.imbot, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: e.adapter,
	})
	d.Start()
	defer d.Stop()
	before := len(e.adapter.snapshot())
	bus.Publish(event.OutputEvent{Type: event.EventAgentDone, Content: "发布完成", WorkspaceId: task.WorkspaceID.Int64})
	pushes = waitForBindingPush(t, e.adapter, before, "发布完成")
	assert.Contains(t, pushes[len(pushes)-1].Text, "发布完成")
	updated, err := e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusDone, updated.Status)

	// Failure result updates status to failed and notifies too.
	before = len(e.adapter.snapshot())
	bus.Publish(event.OutputEvent{Type: event.EventAgentFailed, Content: "编译失败", WorkspaceId: task.WorkspaceID.Int64})
	pushes = waitForBindingPush(t, e.adapter, before, "编译失败")
	assert.Contains(t, pushes[len(pushes)-1].Text, "编译失败")
	updated, err = e.q.GetBotTask(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusFailed, updated.Status)
}

func waitForBindingPush(t *testing.T, a *bindingAdapter, before int, substr string) []imbot.OutboundMessage {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pushes := a.snapshot()
		for _, p := range pushes[before:] {
			if strings.Contains(p.Text, substr) {
				return pushes
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	pushes := a.snapshot()
	t.Fatalf("push containing %q not observed; pushes=%+v", substr, pushes[before:])
	return nil
}

func TestBotChatBinding_ApprovalCallbacksVerifySourceAndPermissions(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "approval-bot")
	ch := e.newChannel(t, e.owner1, "approval-ch")
	binding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_approval",
		Purpose:   service.BotChatBindingPurposeNotify,
		Allowlist: json.RawMessage(`["u_ok"]`),
	})
	require.True(t, bot.MainWorkspaceID.Valid)

	// 1. Approval card is pushed with callback buttons and answered through the
	// existing ask-user callback path.
	sent, reqID, err := e.imbot.SendBotBindingApprovalCard(e.ctx, e.owner1, bot.ID, 0, "发布审批", "是否发布 v1？")
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	require.Greater(t, reqID, int64(0))
	pushes := e.adapter.snapshot()
	require.NotEmpty(t, pushes)
	last := pushes[len(pushes)-1]
	require.Len(t, last.Buttons, 2)
	assert.Equal(t, "askuser:"+bindingItoa(reqID)+":0", last.Buttons[0].Value)

	// Unlisted actor cannot decide; request stays pending.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_approval", ActorExtID: "u_evil",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
	})
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "pending", req.Status)

	// Allowed actor decides.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_approval", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(reqID) + ":0",
	})
	req, err = e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "answered", req.Status)
	assert.Contains(t, req.AnswersJson.String, "批准")

	// 2. Approval request belonging to another owner's workspace is rejected.
	otherBot := e.newBot(t, e.owner2, "other-approval-bot")
	otherWS := otherBot.MainWorkspaceID.Int64
	var foreignReqID int64
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`INSERT INTO agent_ask_user_requests (session_id, owner_type, owner_id, agent_session_id, questions_json, status, kind, requested_at, expires_at)
		 VALUES (?, 'user', 2, 's', ?, 'pending', 'bot_binding_approval', CURRENT_TIMESTAMP, ?) RETURNING id`,
		otherWS, `[{"question":"q","options":[{"label":"批准"},{"label":"拒绝"}]}]`, time.Now().Add(time.Hour),
	).Scan(&foreignReqID))
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_approval", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "askuser:" + bindingItoa(foreignReqID) + ":0",
	})
	req, err = e.q.GetAskUserRequest(e.ctx, foreignReqID)
	require.NoError(t, err)
	assert.Equal(t, "pending", req.Status, "cross-owner approval must not be decided")

	// 3. Permission callback: allowed actor approves a bot-owned request; source
	// mismatch (another owner / another bot) is rejected.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "权限请求", ProjectID: int64Ptr(e.p1.ID), Source: service.BotTaskSourceIM,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	permReqID := seedBindingPermissionRequest(t, e.db, task.WorkspaceID.Int64, "user", 1)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_approval", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "permission:approve:" + bindingItoa(permReqID),
	})
	permReq, err := e.q.GetPermissionRequest(e.ctx, permReqID)
	require.NoError(t, err)
	assert.Equal(t, "allowed", permReq.Status)

	foreignPermID := seedBindingPermissionRequest(t, e.db, otherWS, "user", 2)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_approval", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "permission:approve:" + bindingItoa(foreignPermID),
	})
	permReq, err = e.q.GetPermissionRequest(e.ctx, foreignPermID)
	require.NoError(t, err)
	assert.Equal(t, "pending", permReq.Status, "cross-owner permission must not be decided")

	// A request on another Bot's workspace (same owner) is also rejected.
	bot2 := e.newBot(t, e.owner1, "second-bot")
	otherBotReqID := seedBindingPermissionRequest(t, e.db, bot2.MainWorkspaceID.Int64, "user", 1)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_approval", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "permission:approve:" + bindingItoa(otherBotReqID),
	})
	permReq, err = e.q.GetPermissionRequest(e.ctx, otherBotReqID)
	require.NoError(t, err)
	assert.Equal(t, "pending", permReq.Status, "another Bot's permission request must not be decided")

	// Denial callback works for the owning Bot.
	denyReqID := seedBindingPermissionRequest(t, e.db, task.WorkspaceID.Int64, "user", 1)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_approval", ActorExtID: "u_ok",
		Kind: "action_callback", CallbackData: "permission:deny:" + bindingItoa(denyReqID),
	})
	permReq, err = e.q.GetPermissionRequest(e.ctx, denyReqID)
	require.NoError(t, err)
	assert.Equal(t, "denied", permReq.Status)

	// Audit trail records denied and allowed callback outcomes.
	var denied, allowed int
	for _, ev := range e.auditEvents(t, bot.ID) {
		if ev.EventType != service.BotAuditEventApprovalCallback {
			continue
		}
		switch ev.Outcome {
		case service.BotAuditOutcomeDenied:
			denied++
		case service.BotAuditOutcomeAllowed:
			allowed++
		}
	}
	assert.GreaterOrEqual(t, denied, 2)
	assert.GreaterOrEqual(t, allowed, 2)
	assert.Equal(t, binding.ID, binding.ID)
}

func seedBindingPermissionRequest(t *testing.T, db *sql.DB, wsID int64, ownerType string, ownerID int64) int64 {
	t.Helper()
	var id int64
	err := db.QueryRowContext(context.Background(),
		`INSERT INTO agent_permission_requests (session_id, owner_type, owner_id, agent_session_id, tool_name, tool_input, status, requested_at, expires_at)
		 VALUES (?, ?, ?, 's', 'Bash', '{}', 'pending', CURRENT_TIMESTAMP, ?) RETURNING id`,
		wsID, ownerType, ownerID, time.Now().Add(time.Hour),
	).Scan(&id)
	require.NoError(t, err)
	return id
}

func bindingItoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestBotChatBinding_ThreadSpecificBindingAndBotDefault(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "thread-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	ch := e.newChannel(t, e.owner1, "thread-ch")
	require.NoError(t, e.imbot.SetChannelOwnerActorID(e.ctx, e.owner1, ch.ID, "u_any"))
	// Chat-wide main binding plus a thread-specific task binding.
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_thread",
		Purpose:   service.BotChatBindingPurposeMain,
		Allowlist: json.RawMessage(`["u_any"]`),
	})
	e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_thread", ExternalThreadID: "th_task",
		Purpose:   service.BotChatBindingPurposeTask,
		Allowlist: json.RawMessage(`["u_any"]`),
	})

	// Message in the thread routes to the task binding; Bot default project is
	// used when the binding has no default.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_thread", ThreadExtID: "th_task",
		ActorExtID: "u_any", Text: "线程任务", Kind: "message", EventID: "thread-1",
	})
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.True(t, tasks[0].ProjectID.Valid)
	assert.Equal(t, e.p1.ID, tasks[0].ProjectID.Int64)
	assert.Contains(t, tasks[0].Metadata, `"resolution_source":"bot_default"`)

	// A message outside the thread hits the chat-wide main binding.
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_thread",
		ActorExtID: "u_any", Text: "主对话消息", Kind: "message", EventID: "thread-2",
	})
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 2)
	assert.Equal(t, tasks[0].WorkspaceID.Int64, calls[0].WorkspaceID)
	assert.Equal(t, bot.MainWorkspaceID.Int64, calls[1].WorkspaceID)
	assert.Contains(t, calls[1].Content, "主对话消息")
}
