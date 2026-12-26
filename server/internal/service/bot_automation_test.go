package service_test

import (
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeAutomationScheduler struct {
	mu    sync.Mutex
	crons map[int64]string
	once  map[int64]time.Time
	fires map[int64]func()
}

func newFakeAutomationScheduler() *fakeAutomationScheduler {
	return &fakeAutomationScheduler{
		crons: map[int64]string{},
		once:  map[int64]time.Time{},
		fires: map[int64]func(){},
	}
}

func (f *fakeAutomationScheduler) RegisterBotAutomationCron(id int64, expr string, fire func()) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.crons[id] = expr
	delete(f.once, id)
	f.fires[id] = fire
	return nil
}

func (f *fakeAutomationScheduler) ScheduleBotAutomationOnce(id int64, runAt time.Time, fire func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.once[id] = runAt
	delete(f.crons, id)
	f.fires[id] = fire
}

func (f *fakeAutomationScheduler) UnregisterBotAutomation(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.crons, id)
	delete(f.once, id)
	delete(f.fires, id)
}

func (f *fakeAutomationScheduler) fire(id int64) bool {
	f.mu.Lock()
	fn := f.fires[id]
	f.mu.Unlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

func (f *fakeAutomationScheduler) cronExpr(id int64) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.crons[id]
	return v, ok
}

func (f *fakeAutomationScheduler) onceAt(id int64) (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.once[id]
	return v, ok
}

type botAutomationTestEnv struct {
	*botTestEnv
	autos *service.BotAutomationService
	bus   *event.Bus
	sched *fakeAutomationScheduler

	clockMu sync.Mutex
	clock   time.Time
	fixed   bool
}

func newBotAutomationTestEnv(t *testing.T) *botAutomationTestEnv {
	t.Helper()
	env := newBotTestEnv(t)
	// The in-memory SQLite test DB is per-connection; the bus dispatch loop runs
	// in a goroutine, so pin the pool to a single connection.
	env.db.SetMaxOpenConns(1)
	bus := event.NewBus()
	sched := newFakeAutomationScheduler()
	autos := service.NewBotAutomationService(env.q, env.db, env.svc)
	autos.SetEventBus(bus)
	autos.SetScheduler(sched)
	autos.SetMainChatDeliverer(&fakeMainChatDeliverer{})
	e := &botAutomationTestEnv{botTestEnv: env, autos: autos, bus: bus, sched: sched}
	autos.SetClock(func() time.Time {
		e.clockMu.Lock()
		defer e.clockMu.Unlock()
		if e.fixed {
			return e.clock
		}
		return time.Now().UTC()
	})
	return e
}

func (e *botAutomationTestEnv) setNow(t time.Time) {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	e.fixed = true
	e.clock = t.UTC()
}

// agentTaskAction keeps a high concurrency cap so tests that are not about
// concurrency can trigger repeatedly while earlier tasks remain active.
const agentTaskAction = `{"type":"create_task","task_type":"agent","title":"Automation task","limits":{"max_concurrency":64}}`

func (e *botAutomationTestEnv) createAuto(t *testing.T, owner service.OwnerRef, botID int64, projectID *int64, name, schedule, trigger, action string, enabled *bool) store.BotAutomation {
	t.Helper()
	a, err := e.autos.Create(e.ctx, service.CreateBotAutomationInput{
		Owner:        owner,
		BotID:        botID,
		ProjectID:    projectID,
		Name:         name,
		ScheduleSpec: schedule,
		TriggerSpec:  trigger,
		ActionSpec:   action,
		Enabled:      enabled,
	})
	require.NoError(t, err)
	return a
}

func TestBotAutomationService_CRUDEnableDisableAndValidation(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "auto-bot")
	otherBot := e.newBot(t, e.owner2, "other-bot")

	auto := e.createAuto(t, e.owner1, bot.ID, &e.p1.ID, "Daily report",
		`{"type":"daily","time":"09:00"}`,
		`{"type":"event","events":["issue.created"]}`,
		agentTaskAction, nil)
	assert.True(t, auto.Enabled != 0)
	assert.Equal(t, int64(1), auto.Version)
	assert.True(t, auto.NextRunAt.Valid)
	assert.Equal(t, int64(e.p1.ID), auto.ProjectID.Int64)
	expr, ok := e.sched.cronExpr(auto.ID)
	require.True(t, ok)
	assert.Equal(t, "0 9 * * *", expr)

	listed, err := e.autos.List(e.ctx, e.owner1, bot.ID, service.BotAutomationListFilter{})
	require.NoError(t, err)
	require.Len(t, listed, 1)

	// Owner isolation: another owner cannot see or touch the automation.
	_, err = e.autos.Get(e.ctx, e.owner2, otherBot.ID, auto.ID)
	assert.ErrorIs(t, err, service.ErrBotAutomationNotFound)
	wrongOwnerBot := e.newBot(t, e.owner2, "wrong-owner")
	_, err = e.autos.Get(e.ctx, e.owner2, wrongOwnerBot.ID, auto.ID)
	assert.ErrorIs(t, err, service.ErrBotAutomationNotFound)
	_, err = e.autos.Update(e.ctx, e.owner2, otherBot.ID, auto.ID, service.UpdateBotAutomationInput{Name: strPtr("hack")})
	assert.Error(t, err)
	assert.Error(t, e.autos.Delete(e.ctx, e.owner2, otherBot.ID, auto.ID))

	// Update bumps version and re-registers the schedule.
	name := "Daily report v2"
	sched := `{"type":"weekdays","time":"08:30"}`
	updated, err := e.autos.Update(e.ctx, e.owner1, bot.ID, auto.ID, service.UpdateBotAutomationInput{Name: &name, ScheduleSpec: &sched})
	require.NoError(t, err)
	assert.Equal(t, "Daily report v2", updated.Name)
	assert.Equal(t, int64(2), updated.Version)
	expr, _ = e.sched.cronExpr(auto.ID)
	assert.Equal(t, "30 8 * * 1-5", expr)

	// Disable removes the schedule and clears next_run_at.
	disabled, err := e.autos.SetEnabled(e.ctx, e.owner1, bot.ID, auto.ID, false)
	require.NoError(t, err)
	assert.Equal(t, int64(0), disabled.Enabled)
	assert.False(t, disabled.NextRunAt.Valid)
	assert.Equal(t, int64(3), disabled.Version)
	_, ok = e.sched.cronExpr(auto.ID)
	assert.False(t, ok, "disabled automation must be unregistered")
	manualRes, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	assert.ErrorIs(t, err, service.ErrBotAutomationDisabled)
	assert.Zero(t, manualRes.Run.ID)

	// Re-enable recomputes next_run_at and re-registers.
	enabled, err := e.autos.SetEnabled(e.ctx, e.owner1, bot.ID, auto.ID, true)
	require.NoError(t, err)
	assert.Equal(t, int64(1), enabled.Enabled)
	assert.True(t, enabled.NextRunAt.Valid)
	_, ok = e.sched.cronExpr(auto.ID)
	assert.True(t, ok)

	// Validation failures.
	invalidCases := []struct {
		name     string
		schedule string
		trigger  string
		action   string
		want     error
	}{
		{"bad schedule", `{"type":"nope"}`, `{}`, agentTaskAction, service.ErrBotAutomationInvalidSchedule},
		{"bad cron", `{"type":"cron","cron":"bad"}`, `{}`, agentTaskAction, service.ErrBotAutomationInvalidSchedule},
		{"bad rrule", `{"type":"rrule","rrule":"FREQ=NOPE"}`, `{}`, agentTaskAction, service.ErrBotAutomationInvalidSchedule},
		{"bad trigger category", `{}`, `{"type":"event","categories":["nope"]}`, agentTaskAction, service.ErrBotAutomationInvalidTrigger},
		{"bad trigger event", `{}`, `{"type":"event","events":["notanevent"]}`, agentTaskAction, service.ErrBotAutomationInvalidTrigger},
		{"unsupported action", `{}`, `{}`, `{"type":"send_email"}`, service.ErrBotAutomationInvalidAction},
		{"missing action", `{}`, `{}`, `{}`, service.ErrBotAutomationInvalidAction},
		{"bad task type", `{}`, `{}`, `{"type":"create_task","task_type":"invalid"}`, service.ErrBotAutomationInvalidAction},
		{"negative limits", `{}`, `{}`, `{"type":"create_task","limits":{"max_runs_per_hour":-1}}`, service.ErrBotAutomationInvalidLimits},
	}
	for _, tc := range invalidCases {
		_, err := e.autos.Create(e.ctx, service.CreateBotAutomationInput{
			Owner: e.owner1, BotID: bot.ID, Name: tc.name,
			ScheduleSpec: tc.schedule, TriggerSpec: tc.trigger, ActionSpec: tc.action,
		})
		assert.ErrorIs(t, err, tc.want, tc.name)
	}
	_, err = e.autos.Create(e.ctx, service.CreateBotAutomationInput{
		Owner: e.owner1, BotID: bot.ID, Name: "  ", ActionSpec: agentTaskAction,
	})
	assert.ErrorIs(t, err, service.ErrBotAutomationNameRequired)
	_, err = e.autos.Create(e.ctx, service.CreateBotAutomationInput{
		Owner: e.owner1, BotID: bot.ID, Name: "foreign project", ProjectID: &e.other.ID, ActionSpec: agentTaskAction,
	})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// Delete removes the automation and its schedule.
	require.NoError(t, e.autos.Delete(e.ctx, e.owner1, bot.ID, auto.ID))
	_, err = e.autos.Get(e.ctx, e.owner1, bot.ID, auto.ID)
	assert.ErrorIs(t, err, service.ErrBotAutomationNotFound)
	_, ok = e.sched.cronExpr(auto.ID)
	assert.False(t, ok)
}

func TestBotAutomationService_ManualTriggerTaskListAndIdempotency(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "task-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Issue triage", "", `{}`,
		`{"type":"create_task","task_type":"agent","title":"Triage {{event.kind}}","limits":{"max_concurrency":10}}`, nil)

	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
		IdempotencyKey: "manual-key-1",
	})
	require.NoError(t, err)
	assert.False(t, res.Deduplicated)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	assert.Equal(t, service.BotAutomationTriggerManual, res.Run.TriggerType)
	assert.Equal(t, e.p1.ID, res.Run.ProjectID.Int64)
	require.NotNil(t, res.Task)
	assert.Equal(t, service.BotTaskSourceAutomation, res.Task.Source)
	assert.Equal(t, "automation_run:"+autoItoa(res.Run.ID), res.Task.SourceRef)
	assert.Equal(t, "Triage manual", res.Task.Title)
	require.True(t, res.Run.TaskID.Valid)
	assert.Equal(t, res.Task.ID, res.Run.TaskID.Int64)

	// Task appears in the Bot task list with its automation source reference.
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Equal(t, res.Task.ID, tasks[0].ID)
	assert.Equal(t, "automation_run:"+autoItoa(res.Run.ID), tasks[0].SourceRef)
	assert.Contains(t, tasks[0].Metadata, `"automation_id"`)

	// Automation last_run_at is updated.
	reloaded, err := e.autos.Get(e.ctx, e.owner1, bot.ID, auto.ID)
	require.NoError(t, err)
	assert.True(t, reloaded.LastRunAt.Valid)

	// Same idempotency key returns the original run and creates no new task.
	dup, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
		IdempotencyKey: "manual-key-1",
	})
	require.NoError(t, err)
	assert.True(t, dup.Deduplicated)
	assert.Equal(t, res.Run.ID, dup.Run.ID)
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Len(t, tasks, 1)
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	assert.Len(t, runs, 1)

	// A different key creates a new run and task.
	second, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
		IdempotencyKey: "manual-key-2",
	})
	require.NoError(t, err)
	assert.False(t, second.Deduplicated)
	assert.NotEqual(t, res.Run.ID, second.Run.ID)
	tasks, _ = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	assert.Len(t, tasks, 2)
	gotRun, err := e.autos.GetRun(e.ctx, e.owner1, bot.ID, auto.ID, second.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, second.Run.ID, gotRun.ID)
}

func TestBotAutomationService_NoProjectBlockedAndHint(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "noproject-bot")
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "No project", "", `{}`, agentTaskAction, nil)

	ch := e.bus.Subscribe()
	defer e.bus.Unsubscribe(ch)

	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	assert.ErrorIs(t, err, service.ErrBotAutomationNoProject)
	var execErr *service.BotAutomationExecutionError
	require.True(t, errors.As(err, &execErr))
	assert.Equal(t, service.BotAutomationRunBlocked, execErr.Run.Status)
	assert.NotEmpty(t, execErr.Hint)
	assert.Contains(t, execErr.Hint, "project")
	assert.Equal(t, service.BotAutomationRunBlocked, res.Run.Status)
	assert.False(t, execErr.Run.ProjectID.Valid)

	// No task was created.
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Empty(t, tasks)
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunBlocked, runs[0].Status)
	assert.NotEmpty(t, runs[0].Hint)

	// A blocked hint event is published for the UI.
	select {
	case ev := <-ch:
		assert.Equal(t, event.EventBotAutomationBlocked, ev.Type)
		assert.Contains(t, ev.Content, "project")
		if ev.Automation != nil {
			assert.Equal(t, "blocked", ev.Automation.Payload["status"])
		}
	case <-time.After(time.Second):
		t.Fatal("expected blocked automation event")
	}

	// Give the automation an explicit project: the next trigger succeeds.
	updated, err := e.autos.Update(e.ctx, e.owner1, bot.ID, auto.ID, service.UpdateBotAutomationInput{ProjectID: int64Ptr(e.p1.ID)})
	require.NoError(t, err)
	require.True(t, updated.ProjectID.Valid)
	okRes, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, okRes.Run.Status)
	require.NotNil(t, okRes.Task)

	// A paused bot does not execute; the attempt is recorded as skipped.
	paused := service.BotStatusPaused
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Status: &paused})
	require.NoError(t, err)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	assert.ErrorIs(t, err, service.ErrBotAutomationBotInactive)
	runs, _ = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{Status: service.BotAutomationRunSkipped})
	assert.Len(t, runs, 1)
}

func TestBotAutomationService_EventTriggersFiltersAndCategories(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "event-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "On issue created",
		"", `{"type":"event","events":["issue.created"],"project_id":`+autoItoa(e.p1.ID)+`}`, agentTaskAction, nil)

	makeEv := func(kind, src string, projectID int64) event.OutputEvent {
		return event.NewAutomationEvent(kind, &event.AutomationEventData{
			OwnerType: e.owner1.Type,
			OwnerID:   e.owner1.ID,
			ProjectID: projectID,
			SourceRef: src,
		})
	}

	// Non-matching event kind is ignored.
	e.autos.HandleEvent(e.ctx, makeEv(event.EventIssueUpdated, "upd-1", e.p1.ID))
	runs, _ := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	assert.Empty(t, runs)

	// Project filter excludes other projects.
	e.autos.HandleEvent(e.ctx, makeEv(event.EventIssueCreated, "created-p2", e.p2.ID))
	runs, _ = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	assert.Empty(t, runs)

	// Matching event creates one task; a redelivery with the same source ref is
	// idempotent.
	e.autos.HandleEvent(e.ctx, makeEv(event.EventIssueCreated, "created-1", e.p1.ID))
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Equal(t, service.BotAutomationTriggerEvent, runs[0].TriggerType)
	assert.Equal(t, "issue.created:created-1", runs[0].TriggerRef)
	tasks, _ := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.Len(t, tasks, 1)

	e.autos.HandleEvent(e.ctx, makeEv(event.EventIssueCreated, "created-1", e.p1.ID))
	tasks, _ = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	assert.Len(t, tasks, 1)

	// A new event source ref creates a second run.
	e.autos.HandleEvent(e.ctx, makeEv(event.EventIssueCreated, "created-2", e.p1.ID))
	runs, _ = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	assert.Len(t, runs, 2)

	// Category wildcard matching covers all six event families. Webhook events
	// record trigger_type=webhook.
	catAuto := e.createAuto(t, e.owner1, bot.ID, nil, "All categories", "",
		`{"type":"event","categories":["issue","workspace","git","webhook","im","integration"]}`,
		agentTaskAction, nil)
	e.autos.HandleEvent(e.ctx, makeEv(event.EventIssueCreated, "c-1", e.p1.ID))
	e.autos.HandleEvent(e.ctx, makeEv(event.EventWorkspaceCompletedDom, "c-2", e.p1.ID))
	e.autos.HandleEvent(e.ctx, makeEv(event.EventGitCommit, "c-3", e.p1.ID))
	e.autos.HandleEvent(e.ctx, makeEv(event.EventWebhookReceived, "c-4", e.p1.ID))
	e.autos.HandleEvent(e.ctx, makeEv(event.EventIMMessageReceived, "c-5", e.p1.ID))
	e.autos.HandleEvent(e.ctx, makeEv(event.EventIntegrationProbed, "c-6", e.p1.ID))
	catRuns, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, catAuto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, catRuns, 6)
	triggerTypes := map[string]bool{}
	for _, r := range catRuns {
		assert.Equal(t, service.BotAutomationRunSuccess, r.Status)
		triggerTypes[r.TriggerType] = true
	}
	assert.True(t, triggerTypes[service.BotAutomationTriggerWebhook])
	assert.True(t, triggerTypes[service.BotAutomationTriggerEvent])

	// Legacy workspace_completed events are normalized and routed by workspace.
	ws := e.newWorkspace(t, e.owner1, "legacy-ws")
	wsAuto := e.createAuto(t, e.owner1, bot.ID, nil, "Workspace done", "",
		`{"type":"event","events":["workspace.completed"]}`, agentTaskAction, nil)
	e.autos.HandleEvent(e.ctx, event.OutputEvent{
		Type:        event.EventWorkspaceCompleted,
		Content:     `{"workspace_id":` + autoItoa(ws.ID) + `,"issue_id":0,"success":true}`,
		Ts:          1700000000000,
		WorkspaceId: ws.ID,
	})
	wsRuns, _ := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, wsAuto.ID, service.BotAutomationRunListFilter{})
	require.Len(t, wsRuns, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, wsRuns[0].Status)
}

func TestBotAutomationService_Limits(t *testing.T) {
	t.Run("rate_limit_per_hour_and_day", func(t *testing.T) {
		e := newBotAutomationTestEnv(t)
		bot := e.newBot(t, e.owner1, "rate-bot", func(in *service.CreateBotInput) {
			in.DefaultProjectID = int64Ptr(e.p1.ID)
		})
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Rate limited", "", `{}`,
			`{"type":"create_task","task_type":"agent","title":"R","limits":{"max_runs_per_hour":2,"max_runs_per_day":2,"max_concurrency":10}}`, nil)
		for i := 0; i < 2; i++ {
			_, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
			require.NoError(t, err)
		}
		_, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		assert.ErrorIs(t, err, service.ErrBotAutomationRateLimited)
		var execErr *service.BotAutomationExecutionError
		require.True(t, errors.As(err, &execErr))
		assert.Equal(t, service.BotAutomationRunRateLimited, execErr.Run.Status)
		tasks, _ := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
		assert.Len(t, tasks, 2)
		runs, _ := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{Status: service.BotAutomationRunRateLimited})
		assert.Len(t, runs, 1)
	})

	t.Run("monthly_budget_and_per_run_cap_use_real_usage", func(t *testing.T) {
		e := newBotAutomationTestEnv(t)
		bot := e.newBot(t, e.owner1, "budget-bot", func(in *service.CreateBotInput) {
			in.DefaultProjectID = int64Ptr(e.p1.ID)
		})
		// estimated_cost_usd is informational only: it must not be counted as spend.
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Budgeted", "", `{}`,
			`{"type":"create_task","task_type":"agent","title":"B","estimated_cost_usd":3,"limits":{"monthly_budget_usd":5,"max_concurrency":10}}`, nil)
		res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		require.NoError(t, err)
		assert.InDelta(t, 0.0, res.Run.CostUsd, 1e-9, "static estimate must not replace real cost")
		require.NotNil(t, res.Task)
		require.True(t, res.Task.WorkspaceID.Valid)
		require.NoError(t, e.q.CreateWorkspaceCost(e.ctx, store.CreateWorkspaceCostParams{
			WorkspaceID: res.Task.WorkspaceID.Int64, CostUsd: 4.0, NumTurns: 1,
		}))
		require.NoError(t, e.q.UpsertWorkspaceTokenHourly(e.ctx, store.UpsertWorkspaceTokenHourlyParams{
			WorkspaceID: res.Task.WorkspaceID.Int64, BucketHour: time.Now().UTC().Truncate(time.Hour),
			InputTokens: 120, OutputTokens: 30, CacheCreationTokens: 5, CacheReadTokens: 7,
		}))
		settled, err := e.autos.SyncRunUsage(e.ctx, res.Run.ID)
		require.NoError(t, err)
		assert.InDelta(t, 4.0, settled.CostUsd, 1e-9)
		assert.Equal(t, int64(120), settled.InputTokens)
		assert.Equal(t, int64(30), settled.OutputTokens)
		assert.Equal(t, int64(5), settled.CacheCreationTokens)
		assert.Equal(t, int64(7), settled.CacheReadTokens)

		// Actual spend 4 < 5 still allows another run.
		second, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		require.NoError(t, err)
		assert.Equal(t, service.BotAutomationRunSuccess, second.Run.Status)
		require.NotNil(t, second.Task)
		require.NoError(t, e.q.CreateWorkspaceCost(e.ctx, store.CreateWorkspaceCostParams{
			WorkspaceID: second.Task.WorkspaceID.Int64, CostUsd: 2.0, NumTurns: 1,
		}))
		_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		assert.ErrorIs(t, err, service.ErrBotAutomationBudgetExceeded)
		var execErr *service.BotAutomationExecutionError
		require.True(t, errors.As(err, &execErr))
		assert.Equal(t, service.BotAutomationRunBudgetExceeded, execErr.Run.Status)
		tasks, _ := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
		assert.Len(t, tasks, 2)

		// Per-run cap is enforced against the real accrued cost, not the estimate.
		capAuto := e.createAuto(t, e.owner1, bot.ID, nil, "Per-run cap", "", `{}`,
			`{"type":"create_task","task_type":"agent","title":"C","estimated_cost_usd":2,"limits":{"max_cost_usd":1,"max_concurrency":10}}`, nil)
		capRes, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, capAuto.ID, service.TriggerBotAutomationInput{})
		require.NoError(t, err, "static estimate must not block before real usage is known")
		require.NotNil(t, capRes.Task)
		require.NoError(t, e.q.CreateWorkspaceCost(e.ctx, store.CreateWorkspaceCostParams{
			WorkspaceID: capRes.Task.WorkspaceID.Int64, CostUsd: 2.0, NumTurns: 1,
		}))
		over, err := e.autos.SyncRunUsage(e.ctx, capRes.Run.ID)
		require.NoError(t, err)
		assert.Equal(t, service.BotAutomationRunBudgetExceeded, over.Status)
		assert.Contains(t, over.Hint, "max_cost_usd")
	})

	t.Run("concurrency_limit", func(t *testing.T) {
		e := newBotAutomationTestEnv(t)
		bot := e.newBot(t, e.owner1, "concurrency-bot", func(in *service.CreateBotInput) {
			in.DefaultProjectID = int64Ptr(e.p1.ID)
		})
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Serial", "", `{}`,
			`{"type":"create_task","task_type":"agent","title":"S","limits":{"max_concurrency":1}}`, nil)
		now := time.Now().UTC()
		active, err := e.q.CreateBotAutomationRun(e.ctx, store.CreateBotAutomationRunParams{
			AutomationID:   auto.ID,
			BotID:          bot.ID,
			OwnerType:      e.owner1.Type,
			OwnerID:        e.owner1.ID,
			ProjectID:      sql.NullInt64{Int64: e.p1.ID, Valid: true},
			TriggerType:    service.BotAutomationTriggerManual,
			IdempotencyKey: "active-run",
			Status:         service.BotAutomationRunRunning,
			Details:        "{}",
			StartedAt:      sql.NullTime{Time: now, Valid: true},
		})
		require.NoError(t, err)
		_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		assert.ErrorIs(t, err, service.ErrBotAutomationConcurrencyLimited)
		var execErr *service.BotAutomationExecutionError
		require.True(t, errors.As(err, &execErr))
		assert.Equal(t, service.BotAutomationRunConcurrencyLimited, execErr.Run.Status)

		// Finishing the active run clears the limit.
		_, err = e.q.UpdateBotAutomationRun(e.ctx, store.UpdateBotAutomationRunParams{
			Status:     service.BotAutomationRunSuccess,
			ProjectID:  sql.NullInt64{Int64: e.p1.ID, Valid: true},
			Details:    "{}",
			FinishedAt: sql.NullTime{Time: now, Valid: true},
			ID:         active.ID,
		})
		require.NoError(t, err)
		okRes, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		require.NoError(t, err)
		assert.Equal(t, service.BotAutomationRunSuccess, okRes.Run.Status)
	})
}

func TestBotAutomationService_ScheduledFireAndRRuleRearm(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "sched-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	fixed := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	e.setNow(fixed)
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Daily", `{"type":"daily","time":"09:00"}`, `{}`, agentTaskAction, nil)
	expr, ok := e.sched.cronExpr(auto.ID)
	require.True(t, ok)
	assert.Equal(t, "0 9 * * *", expr)
	require.True(t, auto.NextRunAt.Valid)
	assert.Equal(t, time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), auto.NextRunAt.Time.UTC())

	// Simulated cron firing triggers the run and advances next_run_at.
	require.True(t, e.sched.fire(auto.ID))
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Equal(t, service.BotAutomationTriggerSchedule, runs[0].TriggerType)
	tasks, _ := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	assert.Len(t, tasks, 1)
	assert.Equal(t, service.BotTaskStatusRunning, tasks[0].Status, "scheduled automation must auto-start the agent task")
	reloaded, _ := e.autos.Get(e.ctx, e.owner1, bot.ID, auto.ID)
	assert.True(t, reloaded.LastRunAt.Valid)
	assert.True(t, reloaded.NextRunAt.Valid)
	assert.True(t, reloaded.NextRunAt.Time.After(fixed))

	// Same minute re-fire is idempotent (same schedule slot).
	require.True(t, e.sched.fire(auto.ID))
	tasks, _ = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	assert.Len(t, tasks, 1)
	runs, _ = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	assert.Len(t, runs, 1)

	// Next minute fires a new run.
	e.setNow(fixed.Add(time.Minute))
	require.True(t, e.sched.fire(auto.ID))
	tasks, _ = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	assert.Len(t, tasks, 2)

	// RRULE schedules use one-shot timers and re-arm after firing.
	rruleStart := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	e.setNow(rruleStart)
	rruleAuto := e.createAuto(t, e.owner1, bot.ID, nil, "RRULE", `{"type":"rrule","rrule":"FREQ=DAILY;BYHOUR=9;BYMINUTE=0"}`, `{}`, agentTaskAction, nil)
	at, ok := e.sched.onceAt(rruleAuto.ID)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC), at.UTC())
	e.setNow(time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC))
	require.True(t, e.sched.fire(rruleAuto.ID))
	runs, _ = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, rruleAuto.ID, service.BotAutomationRunListFilter{})
	require.Len(t, runs, 1)
	at, ok = e.sched.onceAt(rruleAuto.ID)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), at.UTC(), "RRULE timer must re-arm for the next occurrence")
	reloaded, _ = e.autos.Get(e.ctx, e.owner1, bot.ID, rruleAuto.ID)
	assert.Equal(t, time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), reloaded.NextRunAt.Time.UTC())
}

func TestBotAutomationService_BusDispatchAndRealIssueEvent(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	require.NoError(t, e.autos.Start(e.ctx))
	t.Cleanup(e.autos.Stop)

	bot := e.newBot(t, e.owner1, "bus-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "On issue created", "",
		`{"type":"event","events":["issue.created"]}`,
		`{"type":"create_task","task_type":"agent","title":"Automation task","limits":{"max_concurrency":2}}`, nil)

	// Publish through the shared bus and wait for the dispatch loop.
	require.NoError(t, e.autos.PublishEvent(e.ctx, service.PublishBotAutomationEventInput{
		Kind:      event.EventIssueCreated,
		Owner:     e.owner1,
		ProjectID: e.p1.ID,
		SourceRef: "bus-evt-1",
	}))
	require.Eventually(t, func() bool {
		runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
		return err == nil && len(runs) == 1 && runs[0].Status == service.BotAutomationRunSuccess
	}, 3*time.Second, 20*time.Millisecond)
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Equal(t, service.BotTaskSourceAutomation, tasks[0].Source)

	// Real KanbanService issue creation emits an issue.created event on the bus.
	col, err := e.q.CreateColumn(e.ctx, store.CreateColumnParams{
		ProjectID: e.p1.ID, Name: "Todo", Position: 0, LifecycleMapping: "created",
	})
	require.NoError(t, err)
	kanban := service.NewKanbanService(e.db, e.q, service.NewIssueActivityService(e.q), e.bus, nil)
	_, err = kanban.CreateIssue(e.ctx, col.ID, "Real issue", "", 0, 0, "", "", "", 0, nil, "", 0, nil, nil, e.owner1.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
		return err == nil && len(tasks) == 2
	}, 3*time.Second, 20*time.Millisecond)
}

func autoItoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestBotAutomationService_FailedRunRecorded(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "fail-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	big := make([]byte, 70*1024)
	for i := range big {
		big[i] = 'x'
	}
	action := `{"type":"create_task","task_type":"agent","title":"F","metadata":{"blob":"` + string(big) + `"}}`
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Failing action", "", `{}`, action, nil)
	_, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	assert.Error(t, err)
	var execErr *service.BotAutomationExecutionError
	require.True(t, errors.As(err, &execErr))
	assert.Equal(t, service.BotAutomationRunFailed, execErr.Run.Status)
	assert.NotEmpty(t, execErr.Run.Error)
	runs, _ := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{Status: service.BotAutomationRunFailed})
	assert.Len(t, runs, 1)
	tasks, _ := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	assert.Empty(t, tasks)
}
