package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type controlledDeliverer struct {
	mu          sync.Mutex
	calls       int
	inFlight    int
	maxInFlight int
	delay       time.Duration
	failFirst   int
	err         error
}

func (d *controlledDeliverer) Deliver(_ context.Context, _ int64, _, _, _ string) (bool, int64, error) {
	d.mu.Lock()
	d.calls++
	call := d.calls
	d.inFlight++
	if d.inFlight > d.maxInFlight {
		d.maxInFlight = d.inFlight
	}
	delay := d.delay
	fail := call <= d.failFirst
	err := d.err
	d.mu.Unlock()

	if delay > 0 {
		time.Sleep(delay)
	}

	d.mu.Lock()
	d.inFlight--
	d.mu.Unlock()

	if err != nil {
		return false, 0, err
	}
	if fail {
		return false, 0, errors.New("transient deliver failure")
	}
	return false, 0, nil
}

func (d *controlledDeliverer) snapshot() (calls, maxInFlight int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls, d.maxInFlight
}

func (d *controlledDeliverer) setErr(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

func makeAutomationEvent(owner service.OwnerRef, kind, sourceRef string, projectID int64) event.OutputEvent {
	return event.NewAutomationEvent(kind, &event.AutomationEventData{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		ProjectID: projectID,
		SourceRef: sourceRef,
	})
}

func TestBotAutomationService_HandleEventConcurrentAndIdempotent(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	deliverer := &controlledDeliverer{delay: 80 * time.Millisecond}
	e.autos.SetMainChatDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "concurrent-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	for i := 0; i < 2; i++ {
		e.createAuto(t, e.owner1, bot.ID, nil, fmt.Sprintf("Notify %d", i), "",
			`{"type":"event","events":["issue.created"]}`,
			`{"type":"send_main_message","message":"notify {{event.kind}}"}`, nil)
	}

	start := time.Now()
	e.autos.HandleEvent(e.ctx, makeAutomationEvent(e.owner1, event.EventIssueCreated, "conc-1", e.p1.ID))
	elapsed := time.Since(start)
	calls, maxInFlight := deliverer.snapshot()
	assert.Equal(t, 2, calls, "each matching automation must run")
	assert.GreaterOrEqual(t, maxInFlight, 2, "matching automations must run concurrently")
	assert.Less(t, elapsed, 150*time.Millisecond, "two 80ms actions must overlap instead of serialising")

	// Concurrent redelivery of the same event idempotency key must execute once
	// per automation and never duplicate runs.
	deliverer.delay = 0
	beforeCalls, _ := deliverer.snapshot()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.autos.HandleEvent(e.ctx, makeAutomationEvent(e.owner1, event.EventIssueCreated, "conc-1", e.p1.ID))
		}()
	}
	wg.Wait()
	afterCalls, _ := deliverer.snapshot()
	assert.Equal(t, beforeCalls, afterCalls, "redelivered event must not re-execute")
}

func TestBotAutomationService_BusLoopDispatchesEventsConcurrently(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	deliverer := &controlledDeliverer{delay: 100 * time.Millisecond}
	e.autos.SetMainChatDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "loop-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	for i := 0; i < 2; i++ {
		e.createAuto(t, e.owner1, bot.ID, nil, fmt.Sprintf("Loop %d", i), "",
			`{"type":"event","events":["issue.created"]}`,
			`{"type":"send_main_message","message":"loop {{event.kind}}","limits":{"max_concurrency":10}}`, nil)
	}
	require.NoError(t, e.autos.Start(e.ctx))
	t.Cleanup(e.autos.Stop)

	start := time.Now()
	require.NoError(t, e.autos.PublishEvent(e.ctx, service.PublishBotAutomationEventInput{
		Kind: event.EventIssueCreated, Owner: e.owner1, ProjectID: e.p1.ID, SourceRef: "loop-evt-1",
	}))
	require.NoError(t, e.autos.PublishEvent(e.ctx, service.PublishBotAutomationEventInput{
		Kind: event.EventIssueCreated, Owner: e.owner1, ProjectID: e.p1.ID, SourceRef: "loop-evt-2",
	}))
	require.Eventually(t, func() bool {
		calls, _ := deliverer.snapshot()
		return calls == 4
	}, 3*time.Second, 10*time.Millisecond)
	_, maxInFlight := deliverer.snapshot()
	assert.GreaterOrEqual(t, maxInFlight, 2, "bus loop must process events concurrently")
	assert.Less(t, time.Since(start), 350*time.Millisecond, "concurrent dispatch should take ~2 rounds, not 4")
}

func TestBotAutomationService_EventRetryBackoffAndDeadLetterReplay(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	e.autos.SetRetryPolicy(3, 5*time.Millisecond, 20*time.Millisecond)
	deliverer := &controlledDeliverer{failFirst: 2}
	e.autos.SetMainChatDeliverer(deliverer)
	bot := e.newBot(t, e.owner1, "retry-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Retryable", "",
		`{"type":"event","events":["issue.created"]}`,
		`{"type":"send_main_message","message":"retry {{event.kind}}"}`, nil)

	// Transient failures are retried with backoff; the same run row is reused.
	e.autos.HandleEvent(e.ctx, makeAutomationEvent(e.owner1, event.EventIssueCreated, "retry-ok-1", e.p1.ID))
	calls, _ := deliverer.snapshot()
	assert.Equal(t, 3, calls)
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1, "retries must reuse the failed run row")
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Equal(t, int64(3), runs[0].Attempts)
	letters, err := e.autos.ListDeadLetters(e.ctx, e.owner1, bot.ID, service.BotAutomationDeadLetterListFilter{})
	require.NoError(t, err)
	assert.Empty(t, letters)

	// Permanent failure exhausts retries and lands in the dead-letter queue.
	deliverer.failFirst = 0
	deliverer.setErr(errors.New("deliver boom"))
	e.autos.HandleEvent(e.ctx, makeAutomationEvent(e.owner1, event.EventIssueCreated, "dead-1", e.p1.ID))
	letters, err = e.autos.ListDeadLetters(e.ctx, e.owner1, bot.ID, service.BotAutomationDeadLetterListFilter{})
	require.NoError(t, err)
	require.Len(t, letters, 1)
	letter := letters[0]
	assert.Equal(t, service.BotAutomationDeadLetterStatusDead, letter.Status)
	assert.Equal(t, "issue.created", letter.EventKind)
	assert.Equal(t, "issue.created:dead-1", letter.TriggerRef)
	assert.Equal(t, "event:issue.created:dead-1", letter.IdempotencyKey)
	assert.Equal(t, int64(3), letter.Attempts)
	assert.Contains(t, letter.Error, "deliver boom")
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{Status: service.BotAutomationRunFailed})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, int64(3), runs[0].Attempts)

	// Owner isolation for dead letters.
	_, err = e.autos.ListDeadLetters(e.ctx, e.owner2, bot.ID, service.BotAutomationDeadLetterListFilter{})
	assert.Error(t, err)
	otherBot := e.newBot(t, e.owner2, "other-dead-bot")
	otherLetters, err := e.autos.ListDeadLetters(e.ctx, e.owner2, otherBot.ID, service.BotAutomationDeadLetterListFilter{})
	require.NoError(t, err)
	assert.Empty(t, otherLetters)
	err = e.autos.DiscardDeadLetter(e.ctx, e.owner2, otherBot.ID, letter.ID)
	assert.ErrorIs(t, err, service.ErrBotAutomationDeadLetterNotFound)

	// Replay after the underlying failure clears succeeds and marks the letter.
	deliverer.setErr(nil)
	replayed, err := e.autos.ReplayDeadLetter(e.ctx, e.owner1, bot.ID, letter.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, replayed.Run.Status)
	assert.Equal(t, runs[0].ID, replayed.Run.ID, "replay reuses the failed run")
	assert.Equal(t, int64(4), replayed.Run.Attempts)
	letters, err = e.autos.ListDeadLetters(e.ctx, e.owner1, bot.ID, service.BotAutomationDeadLetterListFilter{Status: service.BotAutomationDeadLetterStatusReplayed})
	require.NoError(t, err)
	require.Len(t, letters, 1)
	require.True(t, letters[0].ReplayedRunID.Valid)
	assert.Equal(t, replayed.Run.ID, letters[0].ReplayedRunID.Int64)
}

func TestBotAutomationService_RestartCatchUpMissedSchedulesIdempotent(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "catchup-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	e.setNow(time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC))
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Daily catch-up",
		`{"type":"daily","time":"09:00"}`, `{}`,
		`{"type":"create_task","task_type":"agent","title":"catch-up","limits":{"max_concurrency":10}}`, nil)
	require.True(t, auto.NextRunAt.Valid)
	assert.Equal(t, time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), auto.NextRunAt.Time.UTC())

	// Pre-seed the Jan 6 slot as already executed (as if the process crashed
	// after recording the run but before advancing next_run_at). Catch-up must
	// not duplicate it.
	preRun, err := e.q.CreateBotAutomationRun(e.ctx, store.CreateBotAutomationRunParams{
		AutomationID:   auto.ID,
		BotID:          bot.ID,
		OwnerType:      e.owner1.Type,
		OwnerID:        e.owner1.ID,
		ProjectID:      sql.NullInt64{Int64: e.p1.ID, Valid: true},
		TriggerType:    service.BotAutomationTriggerSchedule,
		TriggerRef:     "schedule:2026-01-06T09:00:00Z",
		IdempotencyKey: "schedule:2026-01-06T09:00:00Z",
		Status:         service.BotAutomationRunSuccess,
		Details:        "{}",
		StartedAt:      sql.NullTime{Time: time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), Valid: true},
	})
	require.NoError(t, err)

	// Downtime: service starts on Jan 8 10:00 and missed Jan 6, Jan 7, Jan 8.
	e.setNow(time.Date(2026, 1, 8, 10, 0, 0, 0, time.UTC))
	require.NoError(t, e.autos.Start(e.ctx))

	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	keys := map[string]int{}
	for _, r := range runs {
		keys[r.IdempotencyKey]++
	}
	assert.Equal(t, 1, keys["schedule:2026-01-06T09:00:00Z"], "pre-executed slot must not replay")
	assert.Equal(t, 1, keys["schedule:2026-01-07T09:00:00Z"])
	assert.Equal(t, 1, keys["schedule:2026-01-08T09:00:00Z"])
	assert.Len(t, runs, 3)
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Len(t, tasks, 2, "only the two missing slots create tasks")
	_ = preRun

	reloaded, err := e.autos.Get(e.ctx, e.owner1, bot.ID, auto.ID)
	require.NoError(t, err)
	require.True(t, reloaded.NextRunAt.Valid)
	assert.Equal(t, time.Date(2026, 1, 9, 9, 0, 0, 0, time.UTC), reloaded.NextRunAt.Time.UTC())

	// Restarting again at the same instant must not replay anything.
	e.autos.Stop()
	require.NoError(t, e.autos.Start(e.ctx))
	t.Cleanup(e.autos.Stop)
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	assert.Len(t, runs, 3)
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	assert.Len(t, tasks, 2)
}

func TestBotAutomationService_ConcurrencyCoversActiveTasksAndWorkflowSteps(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	bot := e.newBot(t, e.owner1, "conc-limit-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})

	t.Run("active_tasks", func(t *testing.T) {
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Active tasks", "", `{}`,
			`{"type":"create_task","task_type":"agent","title":"T","limits":{"max_concurrency":2}}`, nil)
		first, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "t1"})
		require.NoError(t, err)
		require.NotNil(t, first.Task)
		second, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "t2"})
		require.NoError(t, err)
		require.NotNil(t, second.Task)

		_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "t3"})
		assert.ErrorIs(t, err, service.ErrBotAutomationConcurrencyLimited)
		var execErr *service.BotAutomationExecutionError
		require.True(t, errors.As(err, &execErr))
		assert.Equal(t, service.BotAutomationRunConcurrencyLimited, execErr.Run.Status)

		// Finishing one real task frees a slot.
		_, err = e.q.UpdateBotTaskStatus(e.ctx, store.UpdateBotTaskStatusParams{Status: service.BotTaskStatusDone, ID: first.Task.ID})
		require.NoError(t, err)
		_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "t4"})
		require.NoError(t, err)
		tasks, _ := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
		assert.Len(t, tasks, 3)
	})

	t.Run("workflow_steps", func(t *testing.T) {
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Workflow steps", "", `{}`,
			`{"type":"create_task","task_type":"agent","title":"S","limits":{"max_concurrency":1}}`, nil)
		res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "s1"})
		require.NoError(t, err)
		require.NotNil(t, res.Task)
		require.True(t, res.Task.WorkspaceID.Valid)
		// Task itself is terminal, but a real workflow step is still running.
		_, err = e.q.UpdateBotTaskStatus(e.ctx, store.UpdateBotTaskStatusParams{Status: service.BotTaskStatusDone, ID: res.Task.ID})
		require.NoError(t, err)
		_, err = e.q.UpsertWorkspaceTask(e.ctx, store.UpsertWorkspaceTaskParams{
			WorkspaceID: res.Task.WorkspaceID.Int64,
			AgentTaskID: "step-1",
			Subject:     "running step",
			Status:      "in_progress",
		})
		require.NoError(t, err)

		_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "s2"})
		assert.ErrorIs(t, err, service.ErrBotAutomationConcurrencyLimited)

		// Completing the step releases the slot.
		_, err = e.q.UpdateWorkspaceTaskByAgent(e.ctx, store.UpdateWorkspaceTaskByAgentParams{
			NewSubject:    "",
			NewActiveForm: "",
			NewStatus:     "completed",
			WorkspaceID:   res.Task.WorkspaceID.Int64,
			AgentTaskID:   "step-1",
		})
		require.NoError(t, err)
		_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "s3"})
		require.NoError(t, err)
	})

	t.Run("burst_never_exceeds_max_concurrency", func(t *testing.T) {
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Burst", "", `{}`,
			`{"type":"create_task","task_type":"agent","title":"B","limits":{"max_concurrency":2}}`, nil)
		const total = 12
		var wg sync.WaitGroup
		errs := make([]error, total)
		start := make(chan struct{})
		for i := 0; i < total; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
					IdempotencyKey: fmt.Sprintf("burst-%d", i),
				})
				errs[i] = err
			}(i)
		}
		close(start)
		wg.Wait()
		succeeded, limited, other := 0, 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, service.ErrBotAutomationConcurrencyLimited):
				limited++
			default:
				other++
			}
		}
		assert.Equal(t, 2, succeeded)
		assert.Equal(t, total-2, limited)
		assert.Equal(t, 0, other)
		runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
		require.NoError(t, err)
		assert.Len(t, runs, total)
	})
}

func TestBotAutomationService_ConnectorRealUsageAndBudget(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	d.conn.res = service.BotAutomationConnectorResult{
		Details: map[string]any{
			"cost_usd":          2.5,
			"input_tokens":      40,
			"output_tokens":     10,
			"cache_read_tokens": 3,
		},
	}
	bot := e.newBot(t, e.owner1, "usage-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"allowed_connectors":["github:listIssues"]}`
	})
	// Static estimate (100) far above budget must NOT block or count as spend.
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Usage", "", `{}`,
		`{"type":"call_connector","connector":"github","operation":"listIssues","estimated_cost_usd":100,"limits":{"monthly_budget_usd":5}}`, nil)
	first, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "u1"})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, first.Run.Status)
	assert.InDelta(t, 2.5, first.Run.CostUsd, 1e-9)
	assert.Equal(t, int64(40), first.Run.InputTokens)
	assert.Equal(t, int64(10), first.Run.OutputTokens)
	assert.Equal(t, int64(3), first.Run.CacheReadTokens)

	second, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "u2"})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, second.Run.Status)
	assert.InDelta(t, 2.5, second.Run.CostUsd, 1e-9, "per-run cost is this invocation's real usage")

	// Real spend has reached the monthly budget: the next trigger is blocked.
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "u3"})
	assert.ErrorIs(t, err, service.ErrBotAutomationBudgetExceeded)
	var execErr *service.BotAutomationExecutionError
	require.True(t, errors.As(err, &execErr))
	assert.Equal(t, service.BotAutomationRunBudgetExceeded, execErr.Run.Status)
	assert.Len(t, d.conn.calls, 2, "blocked run must not invoke the connector")
}
