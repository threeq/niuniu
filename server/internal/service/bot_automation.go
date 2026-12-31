package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotAutomationRunQueued             = "queued"
	BotAutomationRunRunning            = "running"
	BotAutomationRunWaitingHuman       = "waiting_human"
	BotAutomationRunSuccess            = "success"
	BotAutomationRunFailed             = "failed"
	BotAutomationRunBlocked            = "blocked"
	BotAutomationRunSkipped            = "skipped"
	BotAutomationRunRateLimited        = "rate_limited"
	BotAutomationRunConcurrencyLimited = "concurrency_limited"
	BotAutomationRunBudgetExceeded     = "budget_exceeded"
)

const (
	BotAuditEventAutomationApprovalRequested      = "automation_approval_requested"
	BotAuditEventAutomationApprovalDecided        = "automation_approval_decided"
	BotAuditEventAutomationApprovalTimeout        = "automation_approval_timeout"
	BotAuditEventAutomationApprovalCancelled      = "automation_approval_cancelled"
	BotAuditEventAutomationApprovalDuplicate      = "automation_approval_duplicate"
	BotAuditEventAutomationApprovalDeliveryFailed = "automation_approval_delivery_failed"
)

var (
	ErrBotAutomationNotFound           = errors.New("bot automation not found")
	ErrBotAutomationRunNotFound        = errors.New("bot automation run not found")
	ErrBotAutomationNameRequired       = errors.New("bot automation name is required")
	ErrBotAutomationDisabled           = errors.New("bot automation is disabled")
	ErrBotAutomationBotInactive        = errors.New("bot is not active")
	ErrBotAutomationNoProject          = errors.New("no target project resolved for bot automation")
	ErrBotAutomationRateLimited        = errors.New("bot automation rate limit exceeded")
	ErrBotAutomationConcurrencyLimited = errors.New("bot automation concurrency limit exceeded")
	ErrBotAutomationBudgetExceeded     = errors.New("bot automation budget exceeded")
)

// BotAutomationScheduler is the subset of the existing Scheduler the
// automation service drives. *scheduler.Scheduler satisfies it.
type BotAutomationScheduler interface {
	RegisterBotAutomationCron(automationID int64, expr string, fire func()) error
	ScheduleBotAutomationOnce(automationID int64, runAt time.Time, fire func())
	UnregisterBotAutomation(automationID int64)
}

// BotAutomationExecutionError is returned when a trigger created a run that
// did not execute to success (blocked, rate limited, failed, ...). The Run and
// Hint let callers surface the reason without re-querying.
type BotAutomationExecutionError struct {
	Run  store.BotAutomationRun
	Hint string
	Err  error
}

func (e *BotAutomationExecutionError) Error() string {
	if e == nil || e.Err == nil {
		return "bot automation execution failed"
	}
	if e.Hint != "" {
		return e.Err.Error() + ": " + e.Hint
	}
	return e.Err.Error()
}

func (e *BotAutomationExecutionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// BotAutomationService owns Bot automation CRUD, schedule registration on the
// shared Scheduler, event-bus dispatch, project resolution, idempotency,
// frequency/concurrency/budget limits and execution records.
type BotAutomationService struct {
	q         *store.Queries
	db        *store.DB
	bots      *BotService
	bus       *event.Bus
	scheduler BotAutomationScheduler
	now       func() time.Time

	assets      *BotAssetService
	mainChat    MessageDeliverer
	im          BotAutomationIMDeliverer
	approvals   *AskUserService
	connectors  BotAutomationConnectorInvoker
	policy      *BotPolicyService
	memoryAuto  *BotMemoryAutoCapture
	toolInvoker BotWorkflowToolInvoker

	mu      sync.Mutex
	ch      chan event.OutputEvent
	stop    chan struct{}
	done    chan struct{}
	wfStop  chan struct{}
	wfDone  chan struct{}
	wfMu    sync.Mutex
	started bool

	sweepInterval time.Duration

	runCtx    context.Context
	runCancel context.CancelFunc
	wg        sync.WaitGroup
	workerSem chan struct{}

	locksMu   sync.Mutex
	autoLocks map[int64]*sync.Mutex

	eventWorkers   int
	retryAttempts  int
	retryBaseDelay time.Duration
	retryMaxDelay  time.Duration
}

func NewBotAutomationService(q *store.Queries, db *sql.DB, bots *BotService) *BotAutomationService {
	return &BotAutomationService{
		q:              q,
		db:             store.Wrap(db),
		bots:           bots,
		now:            time.Now,
		eventWorkers:   defaultEventWorkerLimit,
		retryAttempts:  defaultEventRetryAttempts,
		retryBaseDelay: defaultEventRetryBaseDelay,
		retryMaxDelay:  defaultEventRetryMaxDelay,
		autoLocks:      map[int64]*sync.Mutex{},
	}
}

func (s *BotAutomationService) SetEventBus(bus *event.Bus) {
	s.bus = bus
}

// SetMemoryAuto wires the Bot automatic memory extraction pipeline so finished
// automation runs feed automation_feedback memories.
func (s *BotAutomationService) SetMemoryAuto(m *BotMemoryAutoCapture) { s.memoryAuto = m }

func (s *BotAutomationService) SetScheduler(sched BotAutomationScheduler) {
	s.scheduler = sched
}

func (s *BotAutomationService) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

// SetAssetService wires the operational-asset policy gate used by the
// update_ops_draft action.
func (s *BotAutomationService) SetAssetService(a *BotAssetService) { s.assets = a }

// SetMainChatDeliverer wires the agent proxy delivery path used by the
// send_main_message and call_skill actions.
func (s *BotAutomationService) SetMainChatDeliverer(d MessageDeliverer) { s.mainChat = d }

// SetIMDeliverer wires the IM outbound path used by IM notification and
// approval-card actions.
func (s *BotAutomationService) SetIMDeliverer(d BotAutomationIMDeliverer) { s.im = d }

// SetApprovalService wires the ask-user service used to persist IM approval
// cards and their callback decisions, and subscribes to its terminal
// transitions so suspended runs resume or terminate exactly once.
func (s *BotAutomationService) SetApprovalService(a *AskUserService) {
	s.approvals = a
	if a != nil {
		a.AddResolvedListener(s.handleAskUserResolution)
	}
}

// SetApprovalSweepInterval overrides how often waiting runs are reconciled
// with expired approvals. Primarily for tests; non-positive restores default.
func (s *BotAutomationService) SetApprovalSweepInterval(d time.Duration) {
	if d <= 0 {
		d = 5 * time.Second
	}
	s.sweepInterval = d
}

func (s *BotAutomationService) approvalSweepInterval() time.Duration {
	if s.sweepInterval > 0 {
		return s.sweepInterval
	}
	return 5 * time.Second
}

// SetConnectorInvoker wires the executor for call_connector actions.
func (s *BotAutomationService) SetConnectorInvoker(i BotAutomationConnectorInvoker) { s.connectors = i }

// SetPolicyService wires the server-side policy engine for skill and connector
// actions. When set, automation calls are authorized by the policy engine.
func (s *BotAutomationService) SetPolicyService(p *BotPolicyService) { s.policy = p }

// Start subscribes to the event bus and registers every enabled scheduled
// automation on the shared Scheduler. Idempotent.
func (s *BotAutomationService) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return nil
	}
	s.started = true
	s.stop = make(chan struct{})
	s.done = make(chan struct{})
	s.runCtx, s.runCancel = context.WithCancel(context.Background())
	workers := s.eventWorkers
	if workers <= 0 {
		workers = defaultEventWorkerLimit
	}
	s.workerSem = make(chan struct{}, workers)
	if s.bus != nil {
		s.ch = s.bus.Subscribe()
	}
	s.wfStop = make(chan struct{})
	s.wfDone = make(chan struct{})
	go s.workflowResumeLoop(s.wfStop, s.wfDone)
	ch, stop, done, runCtx := s.ch, s.stop, s.done, s.runCtx
	s.mu.Unlock()
	go s.loop(runCtx, ch, stop, done)
	if err := s.RegisterAll(ctx); err != nil {
		return err
	}
	// Reconcile runs suspended before a restart (answered / expired / cancelled).
	if err := s.SweepApprovals(ctx); err != nil {
		slog.Warn("bot automation: startup approval sweep failed", "error", err)
	}
	slog.Info("bot automation: service started")
	return nil
}

// Stop unsubscribes from the event bus. Scheduler entries are removed by the
// Scheduler.Stop path.
func (s *BotAutomationService) Stop() {
	s.mu.Lock()
	ch, stop, done := s.ch, s.stop, s.done
	wfStop, wfDone := s.wfStop, s.wfDone
	cancel := s.runCancel
	s.ch, s.stop, s.done = nil, nil, nil
	s.wfStop, s.wfDone = nil, nil
	s.runCtx, s.runCancel = nil, nil
	s.started = false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if stop != nil {
		close(stop)
		if ch != nil && s.bus != nil {
			s.bus.Unsubscribe(ch)
		}
		<-done
	}
	if wfStop != nil {
		close(wfStop)
		<-wfDone
	}
	s.wg.Wait()
}

func (s *BotAutomationService) workflowResumeLoop(stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if _, err := s.ResumeDueWorkflows(context.Background()); err != nil {
				slog.Warn("bot workflow: auto resume failed", "error", err)
			}
		}
	}
}

func (s *BotAutomationService) loop(ctx context.Context, ch chan event.OutputEvent, stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.approvalSweepInterval())
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			// Each event is handled in its own goroutine bounded by the worker
			// semaphore: a slow action no longer blocks unrelated events.
			sem := s.workerSem
			if sem == nil {
				s.HandleEvent(ctx, ev)
				continue
			}
			select {
			case sem <- struct{}{}:
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
			s.wg.Add(1)
			go func(ev event.OutputEvent) {
				defer s.wg.Done()
				defer func() { <-sem }()
				s.HandleEvent(ctx, ev)
			}(ev)
		case <-ticker.C:
			if err := s.SweepApprovals(context.Background()); err != nil {
				slog.Warn("bot automation: approval sweep failed", "error", err)
			}
		}
	}
}

// RegisterAll loads every enabled automation and arms its schedule on the
// shared Scheduler. Any schedule occurrence missed while the service was down
// (stored next_run_at <= now) is caught up before re-arming future slots.
func (s *BotAutomationService) RegisterAll(ctx context.Context) error {
	autos, err := s.q.ListEnabledBotAutomations(ctx)
	if err != nil {
		return fmt.Errorf("bot automation: list enabled automations: %w", err)
	}
	now := s.now()
	for _, auto := range autos {
		spec, perr := ParseBotScheduleSpec(auto.ScheduleSpec)
		if perr != nil {
			slog.Warn("bot automation: invalid stored schedule", "automation_id", auto.ID, "error", perr)
			continue
		}
		if spec.Type != "" && auto.NextRunAt.Valid && !auto.NextRunAt.Time.After(now) {
			s.catchUpMissedSchedules(ctx, auto, spec, now)
			if latest, lerr := s.q.GetBotAutomation(ctx, auto.ID); lerr == nil {
				auto = latest
			}
		}
		if spec.IsRRule() && (!auto.NextRunAt.Valid || !auto.NextRunAt.Time.After(now)) {
			if next, ok, nerr := NextBotAutomationRun(spec, now); nerr == nil && ok {
				if updated, uerr := s.q.UpdateBotAutomationNextRun(ctx, store.UpdateBotAutomationNextRunParams{
					NextRunAt: sql.NullTime{Time: next, Valid: true},
					ID:        auto.ID,
				}); uerr == nil {
					auto = updated
				}
			}
		}
		s.syncSchedule(auto)
	}
	return nil
}

// syncSchedule replaces the scheduler registration for one automation.
func (s *BotAutomationService) syncSchedule(auto store.BotAutomation) {
	if s.scheduler == nil {
		return
	}
	s.scheduler.UnregisterBotAutomation(auto.ID)
	if auto.Enabled == 0 {
		return
	}
	spec, err := ParseBotScheduleSpec(auto.ScheduleSpec)
	if err != nil || spec.Type == "" {
		return
	}
	id := auto.ID
	fire := func() { s.handleSchedulerFire(id) }
	if expr, ok := spec.CronExpression(); ok {
		if err := s.scheduler.RegisterBotAutomationCron(id, expr, fire); err != nil {
			slog.Error("bot automation: register cron failed", "automation_id", id, "error", err)
		}
		return
	}
	now := s.now()
	next := now
	if auto.NextRunAt.Valid && auto.NextRunAt.Time.After(now) {
		next = auto.NextRunAt.Time
	} else if computed, ok, nerr := NextBotAutomationRun(spec, now); nerr == nil && ok {
		next = computed
		if updated, uerr := s.q.UpdateBotAutomationNextRun(context.Background(), store.UpdateBotAutomationNextRunParams{
			NextRunAt: sql.NullTime{Time: computed, Valid: true},
			ID:        auto.ID,
		}); uerr == nil {
			auto = updated
		}
	}
	if !next.After(now) {
		return
	}
	s.scheduler.ScheduleBotAutomationOnce(id, next, fire)
}

func (s *BotAutomationService) handleSchedulerFire(automationID int64) {
	ctx := context.Background()
	auto, err := s.q.GetBotAutomation(ctx, automationID)
	if err != nil {
		s.scheduler.UnregisterBotAutomation(automationID)
		return
	}
	if auto.Enabled == 0 {
		s.scheduler.UnregisterBotAutomation(automationID)
		return
	}
	slot := s.now().UTC().Truncate(time.Minute).Format(time.RFC3339)
	in := TriggerBotAutomationInput{
		TriggerType:    BotAutomationTriggerSchedule,
		TriggerRef:     "schedule:" + slot,
		IdempotencyKey: "schedule:" + slot,
	}
	if _, terr := s.triggerBotAutomation(ctx, auto, in); terr != nil {
		slog.Warn("bot automation: scheduled run did not succeed",
			"automation_id", automationID, "error", terr)
	}
	latest, err := s.q.GetBotAutomation(ctx, automationID)
	if err != nil {
		return
	}
	if spec, perr := ParseBotScheduleSpec(latest.ScheduleSpec); perr == nil && spec.IsRRule() {
		s.syncSchedule(latest)
	}
}

// ---------------------------------------------------------------------------
// CRUD
// ---------------------------------------------------------------------------

type CreateBotAutomationInput struct {
	Owner        OwnerRef
	BotID        int64
	ProjectID    *int64
	Name         string
	ScheduleSpec string
	TriggerSpec  string
	ActionSpec   string
	Enabled      *bool
	Meta         BotManagementMeta
}

type UpdateBotAutomationInput struct {
	ProjectID    *int64
	ClearProject bool
	Name         *string
	ScheduleSpec *string
	TriggerSpec  *string
	ActionSpec   *string
	Enabled      *bool
	Meta         BotManagementMeta
}

type BotAutomationListFilter struct {
	Enabled *bool
}

func (s *BotAutomationService) getForOwner(ctx context.Context, owner OwnerRef, botID, automationID int64) (store.BotAutomation, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotAutomation{}, err
	}
	if _, err := s.bots.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotAutomation{}, err
	}
	auto, err := s.q.GetBotAutomationForOwner(ctx, store.GetBotAutomationForOwnerParams{
		ID:        automationID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAutomation{}, ErrBotAutomationNotFound
	}
	if err != nil {
		return store.BotAutomation{}, err
	}
	if auto.BotID != botID {
		return store.BotAutomation{}, ErrBotAutomationNotFound
	}
	return auto, nil
}

func normalizeBotAutomationName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrBotAutomationNameRequired
	}
	if len(name) > 256 {
		return "", fmt.Errorf("%w: name is too long", ErrBotAutomationNameRequired)
	}
	return name, nil
}

type botAutomationSpecs struct {
	schedule BotScheduleSpec
	trigger  BotTriggerSpec
	action   BotActionSpec
	schedJS  string
	trigJS   string
	actJS    string
}

func parseAndMarshalBotAutomationSpecs(scheduleRaw, triggerRaw, actionRaw string) (botAutomationSpecs, error) {
	var out botAutomationSpecs
	sched, err := ParseBotScheduleSpec(scheduleRaw)
	if err != nil {
		return out, err
	}
	trig, err := ParseBotTriggerSpec(triggerRaw)
	if err != nil {
		return out, err
	}
	act, err := ParseBotActionSpec(actionRaw)
	if err != nil {
		return out, err
	}
	schedB, err := sched.MarshalJSON()
	if err != nil {
		return out, err
	}
	trigB, err := trig.MarshalJSON()
	if err != nil {
		return out, err
	}
	actB, err := act.MarshalJSON()
	if err != nil {
		return out, err
	}
	out.schedule = sched
	out.trigger = trig
	out.action = act
	out.schedJS = string(schedB)
	out.trigJS = string(trigB)
	out.actJS = string(actB)
	return out, nil
}

func (s *BotAutomationService) nextRunAtFor(spec BotScheduleSpec, enabled bool, now time.Time) (sql.NullTime, error) {
	if !enabled || spec.Type == "" {
		return sql.NullTime{}, nil
	}
	t, ok, err := NextBotAutomationRun(spec, now)
	if err != nil {
		return sql.NullTime{}, err
	}
	if !ok {
		return sql.NullTime{}, nil
	}
	return sql.NullTime{Time: t, Valid: true}, nil
}

func (s *BotAutomationService) Create(ctx context.Context, in CreateBotAutomationInput) (store.BotAutomation, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return store.BotAutomation{}, err
	}
	bot, err := s.bots.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return store.BotAutomation{}, err
	}
	name, err := normalizeBotAutomationName(in.Name)
	if err != nil {
		return store.BotAutomation{}, err
	}
	specs, err := parseAndMarshalBotAutomationSpecs(in.ScheduleSpec, in.TriggerSpec, in.ActionSpec)
	if err != nil {
		return store.BotAutomation{}, err
	}
	var projectID sql.NullInt64
	if in.ProjectID != nil {
		if _, err := s.bots.getProjectForOwner(ctx, in.Owner, *in.ProjectID); err != nil {
			return store.BotAutomation{}, err
		}
		projectID = sql.NullInt64{Int64: *in.ProjectID, Valid: true}
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	nextRunAt, err := s.nextRunAtFor(specs.schedule, enabled, s.now())
	if err != nil {
		return store.BotAutomation{}, err
	}
	var enabledInt int64
	if enabled {
		enabledInt = 1
	}
	auto, err := s.q.CreateBotAutomation(ctx, store.CreateBotAutomationParams{
		BotID:        bot.ID,
		OwnerType:    bot.OwnerType,
		OwnerID:      bot.OwnerID,
		ProjectID:    projectID,
		Name:         name,
		ScheduleSpec: specs.schedJS,
		TriggerSpec:  specs.trigJS,
		ActionSpec:   specs.actJS,
		Enabled:      enabledInt,
		NextRunAt:    nextRunAt,
		Version:      1,
	})
	if err != nil {
		return store.BotAutomation{}, err
	}
	s.syncSchedule(auto)
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventAutomationCreate,
		in.Meta.actor(BotAssetActorOwner), in.Meta.sourceType(BotAssetSourceOwnerEdit),
		in.Meta.sourceRef(fmt.Sprintf("automation:%d", auto.ID)), nil, "", "", auto.Version,
		BotAuditOutcomeAllowed, "", map[string]any{
			"automation_id": auto.ID, "name": auto.Name, "enabled": auto.Enabled != 0,
			"project_id": nullableBotInt64(auto.ProjectID),
		})
	return auto, nil
}

func nullableBotInt64(v sql.NullInt64) any {
	if !v.Valid {
		return nil
	}
	return v.Int64
}

func (s *BotAutomationService) List(ctx context.Context, owner OwnerRef, botID int64, filter BotAutomationListFilter) ([]store.BotAutomation, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if _, err := s.bots.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	params := store.ListBotAutomationsByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	}
	if filter.Enabled != nil {
		var enabled int64
		if *filter.Enabled {
			enabled = 1
		}
		return s.q.ListBotAutomationsByBotForOwnerAndEnabled(ctx, store.ListBotAutomationsByBotForOwnerAndEnabledParams{
			BotID:     botID,
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
			Enabled:   enabled,
		})
	}
	return s.q.ListBotAutomationsByBotForOwner(ctx, params)
}

// BotAutomationWithBot pairs an automation with the Bot it belongs to so the
// global automation center can display cross-Bot rows without per-Bot queries.
type BotAutomationWithBot struct {
	Automation store.BotAutomation
	BotName    string
	BotStatus  string
}

// ListByOwner lists every automation owned by owner across all of its Bots.
func (s *BotAutomationService) ListByOwner(ctx context.Context, owner OwnerRef, filter BotAutomationListFilter) ([]BotAutomationWithBot, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	bots, err := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	var rows []store.BotAutomation
	if filter.Enabled != nil {
		var enabled int64
		if *filter.Enabled {
			enabled = 1
		}
		rows, err = s.q.ListBotAutomationsByOwnerAndEnabled(ctx, store.ListBotAutomationsByOwnerAndEnabledParams{
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
			Enabled:   enabled,
		})
	} else {
		rows, err = s.q.ListBotAutomationsByOwner(ctx, store.ListBotAutomationsByOwnerParams{
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
	}
	if err != nil {
		return nil, err
	}
	botByID := make(map[int64]store.Bot, len(bots))
	for _, b := range bots {
		botByID[b.ID] = b
	}
	out := make([]BotAutomationWithBot, 0, len(rows))
	for _, row := range rows {
		bot, ok := botByID[row.BotID]
		if !ok {
			continue
		}
		out = append(out, BotAutomationWithBot{
			Automation: row,
			BotName:    bot.Name,
			BotStatus:  bot.Status,
		})
	}
	return out, nil
}

// ListAccessibleForUser lists automations across the caller's personal space
// and every organization they belong to. The owner set is derived solely from
// the caller's own membership rows, preserving cross-owner isolation.
func (s *BotAutomationService) ListAccessibleForUser(ctx context.Context, userID int64, filter BotAutomationListFilter) ([]BotAutomationWithBot, error) {
	if userID <= 0 {
		return s.ListByOwner(ctx, OwnerRef{Type: "user", ID: 0}, filter)
	}
	orgIDs, err := s.q.ListOrgIDsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	sort.Slice(orgIDs, func(i, j int) bool { return orgIDs[i] < orgIDs[j] })
	owners := make([]OwnerRef, 0, len(orgIDs)+1)
	owners = append(owners, OwnerRef{Type: "user", ID: userID})
	for _, id := range orgIDs {
		owners = append(owners, OwnerRef{Type: "org", ID: id})
	}
	out := make([]BotAutomationWithBot, 0)
	for _, owner := range owners {
		items, lerr := s.ListByOwner(ctx, owner, filter)
		if lerr != nil {
			return nil, lerr
		}
		out = append(out, items...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Automation.CreatedAt.Equal(out[j].Automation.CreatedAt) {
			return out[i].Automation.CreatedAt.After(out[j].Automation.CreatedAt)
		}
		return out[i].Automation.ID > out[j].Automation.ID
	})
	return out, nil
}

func (s *BotAutomationService) Get(ctx context.Context, owner OwnerRef, botID, automationID int64) (store.BotAutomation, error) {
	return s.getForOwner(ctx, owner, botID, automationID)
}

func (s *BotAutomationService) Update(ctx context.Context, owner OwnerRef, botID, automationID int64, in UpdateBotAutomationInput) (store.BotAutomation, error) {
	cur, err := s.getForOwner(ctx, owner, botID, automationID)
	if err != nil {
		return store.BotAutomation{}, err
	}
	name := cur.Name
	if in.Name != nil {
		name, err = normalizeBotAutomationName(*in.Name)
		if err != nil {
			return store.BotAutomation{}, err
		}
	}
	scheduleRaw := cur.ScheduleSpec
	triggerRaw := cur.TriggerSpec
	actionRaw := cur.ActionSpec
	if in.ScheduleSpec != nil {
		scheduleRaw = *in.ScheduleSpec
	}
	if in.TriggerSpec != nil {
		triggerRaw = *in.TriggerSpec
	}
	if in.ActionSpec != nil {
		actionRaw = *in.ActionSpec
	}
	specs, err := parseAndMarshalBotAutomationSpecs(scheduleRaw, triggerRaw, actionRaw)
	if err != nil {
		return store.BotAutomation{}, err
	}
	projectID := cur.ProjectID
	if in.ClearProject {
		projectID = sql.NullInt64{}
	} else if in.ProjectID != nil {
		if _, err := s.bots.getProjectForOwner(ctx, owner, *in.ProjectID); err != nil {
			return store.BotAutomation{}, err
		}
		projectID = sql.NullInt64{Int64: *in.ProjectID, Valid: true}
	}
	enabled := cur.Enabled != 0
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	nextRunAt, err := s.nextRunAtFor(specs.schedule, enabled, s.now())
	if err != nil {
		return store.BotAutomation{}, err
	}
	var enabledInt int64
	if enabled {
		enabledInt = 1
	}
	updated, err := s.q.UpdateBotAutomation(ctx, store.UpdateBotAutomationParams{
		ProjectID:    projectID,
		Name:         name,
		ScheduleSpec: specs.schedJS,
		TriggerSpec:  specs.trigJS,
		ActionSpec:   specs.actJS,
		Enabled:      enabledInt,
		NextRunAt:    nextRunAt,
		ID:           cur.ID,
	})
	if err != nil {
		return store.BotAutomation{}, err
	}
	s.syncSchedule(updated)
	if bot, berr := s.bots.getBotForOwner(ctx, owner, botID); berr == nil {
		_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventAutomationUpdate,
			in.Meta.actor(BotAssetActorOwner), in.Meta.sourceType(BotAssetSourceOwnerEdit),
			in.Meta.sourceRef(fmt.Sprintf("automation:%d", updated.ID)), nil, "", "", updated.Version,
			BotAuditOutcomeAllowed, "", map[string]any{
				"automation_id": updated.ID, "name": updated.Name, "enabled": updated.Enabled != 0,
			})
	}
	return updated, nil
}

// BotAutomationDraftPromotion is the result of promoting an automation_draft
// asset into a formal Bot automation.
type BotAutomationDraftPromotion struct {
	Automation   store.BotAutomation
	Draft        store.BotAsset
	Created      bool
	DraftVersion int64
}

// PromoteAutomationDraft turns an active automation_draft asset (JSON containing
// name / project_id / schedule_spec / trigger_spec / action_spec / enabled)
// into a formal Bot automation. The draft version is recorded in the asset
// metadata so re-promoting the same draft is idempotent and an edited draft
// updates the previously promoted automation.
func (s *BotAutomationService) PromoteAutomationDraft(ctx context.Context, owner OwnerRef, botID, assetID int64) (BotAutomationDraftPromotion, error) {
	if err := normalizeOwner(owner); err != nil {
		return BotAutomationDraftPromotion{}, err
	}
	bot, err := s.bots.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotAutomationDraftPromotion{}, err
	}
	asset, err := s.q.GetBotAssetForOwner(ctx, store.GetBotAssetForOwnerParams{
		ID: assetID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return BotAutomationDraftPromotion{}, ErrBotAssetNotFound
	}
	if err != nil {
		return BotAutomationDraftPromotion{}, err
	}
	if asset.BotID != bot.ID {
		return BotAutomationDraftPromotion{}, ErrBotAssetNotFound
	}
	if asset.Kind != BotAssetKindAutomationDraft {
		return BotAutomationDraftPromotion{}, ErrBotAutomationDraftKind
	}
	if asset.Status != "active" {
		return BotAutomationDraftPromotion{}, ErrBotAutomationDraftInactive
	}
	draft, err := parseBotAutomationDraft(asset.Content)
	if err != nil {
		return BotAutomationDraftPromotion{}, err
	}
	name := draft.Name
	if name == "" {
		name = strings.TrimSpace(asset.Name)
	}
	if name == "" {
		name = asset.Key
	}
	scheduleRaw := rawJSONSpecString(draft.ScheduleSpec)
	triggerRaw := rawJSONSpecString(draft.TriggerSpec)
	actionRaw := rawJSONSpecString(draft.ActionSpec)
	if _, err := parseAndMarshalBotAutomationSpecs(scheduleRaw, triggerRaw, actionRaw); err != nil {
		return BotAutomationDraftPromotion{}, err
	}
	meta := map[string]any{}
	if strings.TrimSpace(asset.Metadata) != "" {
		_ = json.Unmarshal([]byte(asset.Metadata), &meta)
		if meta == nil {
			meta = map[string]any{}
		}
	}
	var existingID int64
	if v, ok := meta["promoted_automation_id"].(float64); ok && v > 0 {
		existingID = int64(v)
	}
	var promotedVersion int64
	if v, ok := meta["promoted_asset_version"].(float64); ok {
		promotedVersion = int64(v)
	}
	var auto store.BotAutomation
	created := false
	if existingID > 0 {
		cur, gerr := s.getForOwner(ctx, owner, botID, existingID)
		if gerr == nil {
			if promotedVersion == asset.CurrentVersion {
				return BotAutomationDraftPromotion{
					Automation: cur, Draft: asset, Created: false, DraftVersion: asset.CurrentVersion,
				}, nil
			}
			namePtr := name
			upd := UpdateBotAutomationInput{
				Name:         &namePtr,
				ScheduleSpec: &scheduleRaw,
				TriggerSpec:  &triggerRaw,
				ActionSpec:   &actionRaw,
				Enabled:      draft.Enabled,
			}
			if draft.ProjectID != nil {
				upd.ProjectID = draft.ProjectID
			} else {
				upd.ClearProject = true
			}
			auto, err = s.Update(ctx, owner, botID, existingID, upd)
			if err != nil {
				return BotAutomationDraftPromotion{}, err
			}
		}
	}
	if auto.ID == 0 {
		auto, err = s.Create(ctx, CreateBotAutomationInput{
			Owner:        owner,
			BotID:        botID,
			ProjectID:    draft.ProjectID,
			Name:         name,
			ScheduleSpec: scheduleRaw,
			TriggerSpec:  triggerRaw,
			ActionSpec:   actionRaw,
			Enabled:      draft.Enabled,
		})
		if err != nil {
			return BotAutomationDraftPromotion{}, err
		}
		created = true
	}
	meta["promoted_automation_id"] = auto.ID
	meta["promoted_asset_version"] = asset.CurrentVersion
	meta["promoted_at"] = s.now().UTC().Format(time.RFC3339)
	metaBytes, merr := json.Marshal(meta)
	if merr != nil {
		return BotAutomationDraftPromotion{}, merr
	}
	updatedAsset, err := s.q.UpdateBotAssetMetadata(ctx, store.UpdateBotAssetMetadataParams{
		Metadata: string(metaBytes), ID: asset.ID,
	})
	if err != nil {
		return BotAutomationDraftPromotion{}, err
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventAutomationPromote, BotAssetActorOwner,
		BotAssetSourceOwnerEdit, fmt.Sprintf("asset:%d@v%d", asset.ID, asset.CurrentVersion),
		&asset.ID, BotAssetKindAutomationDraft, asset.Key, asset.CurrentVersion, BotAuditOutcomeAllowed, "",
		map[string]any{
			"automation_id": auto.ID, "created": created, "draft_version": asset.CurrentVersion,
			"automation_name": auto.Name, "enabled": auto.Enabled != 0,
		})
	return BotAutomationDraftPromotion{
		Automation: auto, Draft: updatedAsset, Created: created, DraftVersion: asset.CurrentVersion,
	}, nil
}

func (s *BotAutomationService) SetEnabled(ctx context.Context, owner OwnerRef, botID, automationID int64, enabled bool) (store.BotAutomation, error) {
	return s.SetEnabledWithMeta(ctx, owner, botID, automationID, enabled, BotManagementMeta{})
}

// SetEnabledWithMeta toggles an automation and records the supplied actor and
// source on the audit trail (used by MCP management actions).
func (s *BotAutomationService) SetEnabledWithMeta(ctx context.Context, owner OwnerRef, botID, automationID int64, enabled bool, meta BotManagementMeta) (store.BotAutomation, error) {
	cur, err := s.getForOwner(ctx, owner, botID, automationID)
	if err != nil {
		return store.BotAutomation{}, err
	}
	spec, err := ParseBotScheduleSpec(cur.ScheduleSpec)
	if err != nil {
		return store.BotAutomation{}, err
	}
	nextRunAt, err := s.nextRunAtFor(spec, enabled, s.now())
	if err != nil {
		return store.BotAutomation{}, err
	}
	var enabledInt int64
	if enabled {
		enabledInt = 1
	}
	updated, err := s.q.SetBotAutomationEnabled(ctx, store.SetBotAutomationEnabledParams{
		Enabled:   enabledInt,
		NextRunAt: nextRunAt,
		ID:        cur.ID,
	})
	if err != nil {
		return store.BotAutomation{}, err
	}
	s.syncSchedule(updated)
	if bot, berr := s.bots.getBotForOwner(ctx, owner, botID); berr == nil {
		eventType := BotAuditEventAutomationDisable
		if enabled {
			eventType = BotAuditEventAutomationEnable
		}
		_, _ = appendBotAuditEvent(ctx, s.q, bot, eventType,
			meta.actor(BotAssetActorOwner), meta.sourceType(BotAssetSourceOwnerEdit),
			meta.sourceRef(fmt.Sprintf("automation:%d", updated.ID)), nil, "", "", updated.Version,
			BotAuditOutcomeAllowed, "", map[string]any{"automation_id": updated.ID, "enabled": enabled})
	}
	return updated, nil
}

func (s *BotAutomationService) Delete(ctx context.Context, owner OwnerRef, botID, automationID int64) error {
	return s.DeleteWithMeta(ctx, owner, botID, automationID, BotManagementMeta{})
}

// DeleteWithMeta removes an automation and records the supplied actor/source.
func (s *BotAutomationService) DeleteWithMeta(ctx context.Context, owner OwnerRef, botID, automationID int64, meta BotManagementMeta) error {
	cur, err := s.getForOwner(ctx, owner, botID, automationID)
	if err != nil {
		return err
	}
	if err := s.q.DeleteBotAutomation(ctx, cur.ID); err != nil {
		return err
	}
	if s.scheduler != nil {
		s.scheduler.UnregisterBotAutomation(cur.ID)
	}
	if bot, berr := s.bots.getBotForOwner(ctx, owner, botID); berr == nil {
		_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventAutomationDelete,
			meta.actor(BotAssetActorOwner), meta.sourceType(BotAssetSourceOwnerEdit),
			meta.sourceRef(fmt.Sprintf("automation:%d", cur.ID)), nil, "", "", cur.Version,
			BotAuditOutcomeAllowed, "", map[string]any{"automation_id": cur.ID, "name": cur.Name})
	}
	return nil
}

// StopAllForBot disables every enabled automation of a Bot, unregisters it
// from the scheduler and records an audit event. It is the "stop automation"
// panic button used by the safety controls and emergency rollback.
func (s *BotAutomationService) StopAllForBot(ctx context.Context, owner OwnerRef, botID int64, reason string) ([]store.BotAutomation, store.BotAuditEvent, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, store.BotAuditEvent{}, err
	}
	bot, err := s.bots.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return nil, store.BotAuditEvent{}, err
	}
	autos, err := s.q.ListBotAutomationsByBotForOwner(ctx, store.ListBotAutomationsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return nil, store.BotAuditEvent{}, err
	}
	disabled := make([]store.BotAutomation, 0, len(autos))
	disabledIDs := make([]int64, 0, len(autos))
	for _, auto := range autos {
		if auto.Enabled == 0 {
			continue
		}
		updated, uerr := s.q.SetBotAutomationEnabled(ctx, store.SetBotAutomationEnabledParams{
			Enabled: 0, NextRunAt: sql.NullTime{}, ID: auto.ID,
		})
		if uerr != nil {
			return nil, store.BotAuditEvent{}, uerr
		}
		s.syncSchedule(updated)
		disabled = append(disabled, updated)
		disabledIDs = append(disabledIDs, updated.ID)
	}
	ev, err := appendBotAuditEvent(ctx, s.q, bot, BotAuditEventAutomationStopAll, BotAssetActorOwner,
		BotSafetySourceOwnerControl, "", nil, "automation", "", 0, BotAuditOutcomeAllowed, reason,
		map[string]any{
			"disabled_count": len(disabled),
			"disabled_ids":   disabledIDs,
			"reason":         reason,
		})
	if err != nil {
		return nil, store.BotAuditEvent{}, err
	}
	return disabled, ev, nil
}

// ---------------------------------------------------------------------------
// Trigger execution
// ---------------------------------------------------------------------------

type TriggerBotAutomationInput struct {
	TriggerType    string
	TriggerRef     string
	IdempotencyKey string
	EventKind      string
	EventPayload   map[string]any
	EventSourceRef string
	// RetryFailed lets an event retry reuse and re-execute an existing failed
	// run for the same idempotency key instead of deduplicating against it.
	RetryFailed bool
}

type BotAutomationTriggerResult struct {
	Run          store.BotAutomationRun
	Deduplicated bool
	Task         *store.Session
}

type BotAutomationRunListFilter struct {
	Status string
	Limit  int
}

func (s *BotAutomationService) TriggerManual(ctx context.Context, owner OwnerRef, botID, automationID int64, in TriggerBotAutomationInput) (BotAutomationTriggerResult, error) {
	auto, err := s.getForOwner(ctx, owner, botID, automationID)
	if err != nil {
		return BotAutomationTriggerResult{}, err
	}
	in.TriggerType = BotAutomationTriggerManual
	if strings.TrimSpace(in.TriggerRef) == "" {
		in.TriggerRef = "manual"
	}
	if in.EventKind == "" {
		in.EventKind = "manual"
	}
	return s.triggerBotAutomation(ctx, auto, in)
}

// TriggerAutomation fires an automation by ID for the scheduler (no owner
// scope check; the automation row already carries its owner).
func (s *BotAutomationService) TriggerAutomation(ctx context.Context, automationID int64, in TriggerBotAutomationInput) (BotAutomationTriggerResult, error) {
	auto, err := s.q.GetBotAutomation(ctx, automationID)
	if errors.Is(err, sql.ErrNoRows) {
		return BotAutomationTriggerResult{}, ErrBotAutomationNotFound
	}
	if err != nil {
		return BotAutomationTriggerResult{}, err
	}
	if in.TriggerType == "" {
		in.TriggerType = BotAutomationTriggerSchedule
	}
	return s.triggerBotAutomation(ctx, auto, in)
}

func (s *BotAutomationService) triggerBotAutomation(ctx context.Context, auto store.BotAutomation, in TriggerBotAutomationInput) (BotAutomationTriggerResult, error) {
	switch in.TriggerType {
	case BotAutomationTriggerManual, BotAutomationTriggerSchedule, BotAutomationTriggerEvent, BotAutomationTriggerWebhook:
	default:
		return BotAutomationTriggerResult{}, ErrBotAutomationInvalidTrigger
	}
	if auto.Enabled == 0 {
		return BotAutomationTriggerResult{}, ErrBotAutomationDisabled
	}
	// Serialise triggers for the same automation so the concurrency/idempotency
	// checks and run creation are atomic under bursts. The lock is released
	// before executing the action so distinct runs can proceed concurrently up
	// to max_concurrency.
	lock := s.automationLock(auto.ID)
	lock.Lock()
	locked := true
	unlock := func() {
		if locked {
			locked = false
			lock.Unlock()
		}
	}
	defer unlock()

	now := s.now()
	owner := OwnerRef{Type: auto.OwnerType, ID: auto.OwnerID}
	bot, err := s.q.GetBot(ctx, auto.BotID)
	if err != nil {
		return BotAutomationTriggerResult{}, ErrBotAutomationNotFound
	}
	var retryTarget *store.BotAutomationRun
	if in.IdempotencyKey != "" {
		existing, gerr := s.q.GetBotAutomationRunByIdempotencyKey(ctx, store.GetBotAutomationRunByIdempotencyKeyParams{
			AutomationID:   auto.ID,
			IdempotencyKey: in.IdempotencyKey,
		})
		if gerr == nil {
			if in.RetryFailed && existing.Status == BotAutomationRunFailed {
				retry := existing
				retryTarget = &retry
			} else {
				res := BotAutomationTriggerResult{Run: existing, Deduplicated: true}
				if existing.SessionID.Valid {
					if task, terr := s.q.GetSession(ctx, existing.SessionID.Int64); terr == nil {
						res.Task = &task
					}
				}
				if res.Run.Status == BotAutomationRunSuccess {
					if settled, serr := s.settleRunUsage(ctx, res.Run); serr == nil {
						res.Run = settled
					}
				}
				return res, nil
			}
		} else if !errors.Is(gerr, sql.ErrNoRows) {
			return BotAutomationTriggerResult{}, gerr
		}
	}
	actionSpec, err := ParseBotActionSpec(auto.ActionSpec)
	if err != nil {
		return BotAutomationTriggerResult{}, err
	}
	opsConfig := loadBotOpsConfig(ctx, s.q, bot)
	if actionSpec.PromptTemplateKey == "" && opsConfig.AutomationDefaultPromptTemplateKey != "" {
		actionSpec.PromptTemplateKey = opsConfig.AutomationDefaultPromptTemplateKey
	}

	if bot.Status != BotStatusActive {
		hint := fmt.Sprintf("bot is %s; automation did not execute", bot.Status)
		return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, sql.NullInt64{},
			BotAutomationRunSkipped, ErrBotAutomationBotInactive, hint,
			map[string]any{"bot_status": bot.Status}, retryTarget)
	}
	if enabled, kerr := isBotKillSwitchEnabled(ctx, s.db, owner); kerr != nil {
		return BotAutomationTriggerResult{}, kerr
	} else if enabled {
		hint := "bot kill switch is enabled; automation did not execute"
		res, berr := s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, sql.NullInt64{},
			BotAutomationRunBlocked, ErrBotKillSwitchEnabled, hint,
			map[string]any{"kill_switch_enabled": true}, retryTarget)
		if berr == nil {
			_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventKillSwitchBlocked, BotAssetActorSystem,
				in.TriggerType, in.TriggerRef, nil, "automation", "", 0, BotAuditOutcomeDenied, hint,
				map[string]any{"automation_id": auto.ID, "run_id": res.Run.ID})
		}
		return res, berr
	}

	var explicit *int64
	if auto.ProjectID.Valid {
		pid := auto.ProjectID.Int64
		explicit = &pid
	}
	resolution, rerr := s.bots.ResolveProject(ctx, owner, auto.BotID, ResolveProjectInput{ExplicitProjectID: explicit})
	if rerr != nil {
		hint := "target project could not be resolved; bind a project to this automation or bot"
		details := map[string]any{"resolution_error": rerr.Error()}
		return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, sql.NullInt64{},
			BotAutomationRunBlocked, ErrBotAutomationNoProject, hint, details, retryTarget)
	}
	if resolution.NeedsClarification || resolution.ProjectID == nil {
		hint := "bind a project to this automation or to the bot before it can run"
		if len(resolution.CandidateProjectIDs) > 0 {
			hint = fmt.Sprintf("%s (candidate projects: %v)", hint, resolution.CandidateProjectIDs)
		}
		details := map[string]any{"resolution": resolution}
		return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, sql.NullInt64{},
			BotAutomationRunBlocked, ErrBotAutomationNoProject, hint, details, retryTarget)
	}
	projectID := *resolution.ProjectID
	projectNull := sql.NullInt64{Int64: projectID, Valid: true}

	// Frequency / concurrency / budget constraints, tightened by ops_config.
	limits := mergeBotAutomationLimits(actionSpec.Limits, opsConfig)
	if active, cerr := s.activeConcurrency(ctx, auto.ID); cerr != nil {
		return BotAutomationTriggerResult{}, cerr
	} else if active >= int64(limits.EffectiveMaxConcurrency()) {
		hint := fmt.Sprintf("max_concurrency %d reached", limits.EffectiveMaxConcurrency())
		return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, projectNull,
			BotAutomationRunConcurrencyLimited, ErrBotAutomationConcurrencyLimited, hint,
			map[string]any{"active_concurrency": active}, retryTarget)
	}
	if limits.MaxRunsPerHour > 0 {
		since := now.UTC().Add(-time.Hour)
		count, cerr := s.q.CountBotAutomationRunsSince(ctx, store.CountBotAutomationRunsSinceParams{
			AutomationID: auto.ID,
			CreatedAt:    since,
		})
		if cerr != nil {
			return BotAutomationTriggerResult{}, cerr
		}
		if count >= int64(limits.MaxRunsPerHour) {
			hint := fmt.Sprintf("max_runs_per_hour %d reached", limits.MaxRunsPerHour)
			return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, projectNull,
				BotAutomationRunRateLimited, ErrBotAutomationRateLimited, hint,
				map[string]any{"runs_in_last_hour": count}, retryTarget)
		}
	}
	if limits.MaxRunsPerDay > 0 {
		utcNow := now.UTC()
		dayStart := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), 0, 0, 0, 0, time.UTC)
		count, cerr := s.q.CountBotAutomationRunsSince(ctx, store.CountBotAutomationRunsSinceParams{
			AutomationID: auto.ID,
			CreatedAt:    dayStart,
		})
		if cerr != nil {
			return BotAutomationTriggerResult{}, cerr
		}
		if count >= int64(limits.MaxRunsPerDay) {
			hint := fmt.Sprintf("max_runs_per_day %d reached", limits.MaxRunsPerDay)
			return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, projectNull,
				BotAutomationRunRateLimited, ErrBotAutomationRateLimited, hint,
				map[string]any{"runs_today": count}, retryTarget)
		}
	}
	if limits.MonthlyBudgetUSD > 0 {
		utcNow := now.UTC()
		monthStart := time.Date(utcNow.Year(), utcNow.Month(), 1, 0, 0, 0, 0, time.UTC)
		spent, lerr := s.settledSpentSince(ctx, auto.ID, monthStart)
		if lerr != nil {
			return BotAutomationTriggerResult{}, lerr
		}
		if spent >= limits.MonthlyBudgetUSD-1e-9 {
			hint := fmt.Sprintf("monthly budget %.4f exceeded (actual spent %.4f)", limits.MonthlyBudgetUSD, spent)
			return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, projectNull,
				BotAutomationRunBudgetExceeded, ErrBotAutomationBudgetExceeded, hint,
				map[string]any{"spent_usd": spent, "monthly_budget_usd": limits.MonthlyBudgetUSD}, retryTarget)
		}
	}

	details := map[string]any{
		"action_type":      actionSpec.Type,
		"task_type":        actionSpec.TaskType,
		"project_id":       projectID,
		"resolution":       resolution.Source,
		"event_kind":       in.EventKind,
		"event_source_ref": in.EventSourceRef,
	}
	if actionSpec.EstimatedCostUSD > 0 {
		// Informational only: budgets use real usage, never this static estimate.
		details["estimated_cost_usd"] = actionSpec.EstimatedCostUSD
	}
	var run store.BotAutomationRun
	var dedup bool
	if retryTarget != nil {
		run, err = s.q.RetryBotAutomationRun(ctx, retryTarget.ID)
		if err != nil {
			return BotAutomationTriggerResult{}, err
		}
		details["attempts"] = run.Attempts
	} else {
		run, dedup, err = s.createAutomationRun(ctx, auto, owner, in, projectNull, details)
		if err != nil {
			return BotAutomationTriggerResult{}, err
		}
		if dedup {
			res := BotAutomationTriggerResult{Run: run, Deduplicated: true}
			if run.SessionID.Valid {
				if task, terr := s.q.GetSession(ctx, run.SessionID.Int64); terr == nil {
					res.Task = &task
				}
			}
			return res, nil
		}
	}
	unlock()

	actionResult, execErr := s.executeActionWithChain(ctx, auto, owner, bot, projectID, run, actionSpec, in, 0)
	if execErr != nil {
		status := BotAutomationRunFailed
		hint := ""
		if errors.Is(execErr, ErrBotAutomationCapabilityDenied) {
			status = BotAutomationRunBlocked
			hint = execErr.Error()
			details["hint"] = hint
		}
		for k, v := range actionResult.Details {
			details[k] = v
		}
		taskID := sql.NullInt64{}
		if actionResult.Task != nil {
			taskID = sql.NullInt64{Int64: actionResult.Task.ID, Valid: true}
			details["task_id"] = actionResult.Task.ID
			details["task_type"] = actionResult.Task.Kind
			details["title"] = actionResult.Task.Title
			details["source_ref"] = actionResult.Task.SourceRef
		}
		details["error"] = execErr.Error()
		// Surface workflow checkpoint details when the failure came from a workflow.
		if wfRun, gerr := s.q.GetBotWorkflowRunByAutomationRun(ctx, run.ID); gerr == nil {
			if steps, serr := s.q.ListBotWorkflowSteps(ctx, wfRun.ID); serr == nil {
				stepMap := make(map[string]*wfStepRuntime, len(steps))
				for _, st := range steps {
					stepMap[st.StepID] = stepStateFromRecord(st)
				}
				for k, v := range workflowDetailsFromView(buildWorkflowView(wfRun, stepMap)) {
					details[k] = v
				}
			}
		}
		finished, ferr := s.finishAutomationRun(ctx, run, status, projectNull,
			taskID, execErr.Error(), hint, actionResult.Usage, fmt.Sprintf("automation_run:%d", run.ID), details)
		if ferr != nil {
			return BotAutomationTriggerResult{}, ferr
		}
		s.recordRunTimes(ctx, auto, in.TriggerType, s.now())
		if status == BotAutomationRunBlocked {
			s.publishBlockedEvent(auto, finished, hint)
		}
		return BotAutomationTriggerResult{Run: finished}, &BotAutomationExecutionError{
			Run: finished, Hint: hint, Err: execErr,
		}
	}
	if actionResult.Suspension != nil {
		merged := mergeAutomationDetails(details, actionResult.Details)
		waiting, werr := s.saveAutomationRunWaiting(ctx, auto, bot, run, actionResult, in, merged)
		if werr != nil {
			return BotAutomationTriggerResult{}, werr
		}
		s.recordRunTimes(ctx, auto, in.TriggerType, s.now())
		return BotAutomationTriggerResult{Run: waiting}, nil
	}
	for k, v := range actionResult.Details {
		details[k] = v
	}
	task := actionResult.Task
	taskID := sql.NullInt64{}
	sourceRef := fmt.Sprintf("automation_run:%d", run.ID)
	if task != nil {
		taskID = sql.NullInt64{Int64: task.ID, Valid: true}
		details["task_id"] = task.ID
		details["task_type"] = task.Kind
		details["title"] = task.Title
		details["source_ref"] = task.SourceRef
	}
	if actionResult.Waiting {
		// The workflow is paused for a wait/retry: keep the automation run
		// active (running) with a durable checkpoint until resumed.
		if actionResult.WorkflowRun != nil && actionResult.WorkflowRun.SessionID.Valid {
			taskID = actionResult.WorkflowRun.SessionID
		}
		updated, uerr := s.updateRunningAutomationRun(ctx, run, projectNull, taskID, sourceRef, details)
		if uerr != nil {
			return BotAutomationTriggerResult{}, uerr
		}
		return BotAutomationTriggerResult{Run: updated, Task: task}, nil
	}
	usage := actionResult.Usage
	details["actual_cost_usd"] = usage.CostUSD
	if usage.totalTokens() > 0 {
		details["input_tokens"] = usage.InputTokens
		details["output_tokens"] = usage.OutputTokens
		details["cache_creation_tokens"] = usage.CacheCreationTokens
		details["cache_read_tokens"] = usage.CacheReadTokens
	}
	status := BotAutomationRunSuccess
	hint := ""
	if limits.MaxCostUSD > 0 && usage.CostUSD > limits.MaxCostUSD+1e-9 {
		status = BotAutomationRunBudgetExceeded
		hint = fmt.Sprintf("actual cost %.4f exceeds max_cost_usd %.4f", usage.CostUSD, limits.MaxCostUSD)
		details["hint"] = hint
		details["reason"] = ErrBotAutomationBudgetExceeded.Error()
		details["max_cost_usd"] = limits.MaxCostUSD
	}
	errMsg := ""
	if status == BotAutomationRunBudgetExceeded {
		errMsg = ErrBotAutomationBudgetExceeded.Error()
	}
	finished, ferr := s.finishAutomationRun(ctx, run, status, projectNull,
		taskID, errMsg, hint, usage, sourceRef, details)
	if ferr != nil {
		return BotAutomationTriggerResult{}, ferr
	}
	s.recordRunTimes(ctx, auto, in.TriggerType, s.now())
	if status == BotAutomationRunBudgetExceeded {
		s.publishBlockedEvent(auto, finished, hint)
		return BotAutomationTriggerResult{Run: finished, Task: task}, &BotAutomationExecutionError{
			Run: finished, Hint: hint, Err: ErrBotAutomationBudgetExceeded,
		}
	}
	return BotAutomationTriggerResult{Run: finished, Task: task}, nil
}

func (s *BotAutomationService) updateRunningAutomationRun(
	ctx context.Context,
	run store.BotAutomationRun,
	projectID, taskID sql.NullInt64,
	sourceRef string,
	details map[string]any,
) (store.BotAutomationRun, error) {
	detailsJSON := run.Details
	if detailsJSON == "" {
		detailsJSON = "{}"
	}
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			detailsJSON = string(b)
		}
	}
	if sourceRef == "" {
		sourceRef = run.SourceRef
	}
	return s.q.UpdateBotAutomationRun(ctx, store.UpdateBotAutomationRunParams{
		Status:     BotAutomationRunRunning,
		ProjectID:  projectID,
		SessionID:  taskID,
		Error:      "",
		Hint:       "",
		CostUsd:    run.CostUsd,
		SourceRef:  sourceRef,
		Details:    detailsJSON,
		FinishedAt: sql.NullTime{},
		ID:         run.ID,
	})
}

func (s *BotAutomationService) blockAutomationRun(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	in TriggerBotAutomationInput,
	actionSpec BotActionSpec,
	projectID sql.NullInt64,
	status string,
	sentinel error,
	hint string,
	details map[string]any,
) (BotAutomationTriggerResult, error) {
	return s.blockAutomationRunWithRetry(ctx, auto, owner, in, actionSpec, projectID, status, sentinel, hint, details, nil)
}

func (s *BotAutomationService) blockAutomationRunWithRetry(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	in TriggerBotAutomationInput,
	actionSpec BotActionSpec,
	projectID sql.NullInt64,
	status string,
	sentinel error,
	hint string,
	details map[string]any,
	retryTarget *store.BotAutomationRun,
) (BotAutomationTriggerResult, error) {
	if details == nil {
		details = map[string]any{}
	}
	details["action_type"] = actionSpec.Type
	details["task_type"] = actionSpec.TaskType
	details["hint"] = hint
	details["reason"] = sentinel.Error()
	details["event_kind"] = in.EventKind
	details["event_source_ref"] = in.EventSourceRef
	var run store.BotAutomationRun
	var dedup bool
	var err error
	if retryTarget != nil {
		run, err = s.q.RetryBotAutomationRun(ctx, retryTarget.ID)
		details["attempts"] = run.Attempts
	} else {
		run, dedup, err = s.createAutomationRun(ctx, auto, owner, in, projectID, details)
	}
	if err != nil {
		return BotAutomationTriggerResult{}, err
	}
	if dedup {
		return BotAutomationTriggerResult{Run: run, Deduplicated: true}, nil
	}
	finished, ferr := s.finishAutomationRun(ctx, run, status, projectID, sql.NullInt64{},
		sentinel.Error(), hint, BotAutomationUsage{}, in.EventSourceRef, details)
	if ferr != nil {
		return BotAutomationTriggerResult{}, ferr
	}
	s.recordRunTimes(ctx, auto, in.TriggerType, s.now())
	if sentinel == ErrBotAutomationNoProject || sentinel == ErrBotAutomationBotInactive {
		s.publishBlockedEvent(auto, finished, hint)
	}
	return BotAutomationTriggerResult{Run: finished}, &BotAutomationExecutionError{
		Run: finished, Hint: hint, Err: sentinel,
	}
}

func (s *BotAutomationService) createAutomationRun(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	in TriggerBotAutomationInput,
	projectID sql.NullInt64,
	details map[string]any,
) (store.BotAutomationRun, bool, error) {
	detailsJSON := "{}"
	if len(details) > 0 {
		if b, err := json.Marshal(details); err == nil {
			detailsJSON = string(b)
		}
	}
	run, err := s.q.CreateBotAutomationRun(ctx, store.CreateBotAutomationRunParams{
		AutomationID:   auto.ID,
		BotID:          auto.BotID,
		OwnerType:      owner.Type,
		OwnerID:        owner.ID,
		ProjectID:      projectID,
		TriggerType:    in.TriggerType,
		TriggerRef:     in.TriggerRef,
		IdempotencyKey: in.IdempotencyKey,
		Status:         BotAutomationRunRunning,
		SourceRef:      in.EventSourceRef,
		Details:        detailsJSON,
		StartedAt:      sql.NullTime{Time: s.now(), Valid: true},
	})
	if err != nil && in.IdempotencyKey != "" {
		if existing, gerr := s.q.GetBotAutomationRunByIdempotencyKey(ctx, store.GetBotAutomationRunByIdempotencyKeyParams{
			AutomationID:   auto.ID,
			IdempotencyKey: in.IdempotencyKey,
		}); gerr == nil {
			return existing, true, nil
		}
	}
	if err != nil {
		return store.BotAutomationRun{}, false, err
	}
	return run, false, nil
}

func (s *BotAutomationService) finishAutomationRun(
	ctx context.Context,
	run store.BotAutomationRun,
	status string,
	projectID, taskID sql.NullInt64,
	errMsg, hint string,
	usage BotAutomationUsage,
	sourceRef string,
	details map[string]any,
) (store.BotAutomationRun, error) {
	if sourceRef == "" {
		sourceRef = run.SourceRef
	}
	detailsJSON := run.Details
	if detailsJSON == "" {
		detailsJSON = "{}"
	}
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			detailsJSON = string(b)
		}
	}
	updated, err := s.q.UpdateBotAutomationRun(ctx, store.UpdateBotAutomationRunParams{
		Status:              status,
		ProjectID:           projectID,
		SessionID:           taskID,
		Error:               errMsg,
		Hint:                hint,
		CostUsd:             usage.CostUSD,
		InputTokens:         usage.InputTokens,
		OutputTokens:        usage.OutputTokens,
		CacheCreationTokens: usage.CacheCreationTokens,
		CacheReadTokens:     usage.CacheReadTokens,
		SourceRef:           sourceRef,
		Details:             detailsJSON,
		FinishedAt:          sql.NullTime{Time: s.now(), Valid: true},
		ID:                  run.ID,
	})
	if err != nil {
		return store.BotAutomationRun{}, err
	}
	if s.memoryAuto != nil {
		if _, merr := s.memoryAuto.CaptureAutomationRunOutcome(ctx, updated); merr != nil {
			slog.Warn("bot memory auto: automation feedback capture failed",
				"automation_id", updated.AutomationID, "run_id", updated.ID, "error", merr)
		}
	}
	return updated, nil
}

func (s *BotAutomationService) recordRunTimes(ctx context.Context, auto store.BotAutomation, triggerType string, now time.Time) {
	last := sql.NullTime{Time: now, Valid: true}
	if triggerType == BotAutomationTriggerSchedule {
		next := sql.NullTime{}
		if spec, err := ParseBotScheduleSpec(auto.ScheduleSpec); err == nil && spec.Type != "" {
			if t, ok, nerr := NextBotAutomationRun(spec, now); nerr == nil && ok {
				next = sql.NullTime{Time: t, Valid: true}
			}
		}
		if _, err := s.q.UpdateBotAutomationRunTimes(ctx, store.UpdateBotAutomationRunTimesParams{
			LastRunAt: last,
			NextRunAt: next,
			ID:        auto.ID,
		}); err != nil {
			slog.Warn("bot automation: update run times failed", "automation_id", auto.ID, "error", err)
		}
		return
	}
	if _, err := s.q.UpdateBotAutomationLastRun(ctx, store.UpdateBotAutomationLastRunParams{
		LastRunAt: last,
		ID:        auto.ID,
	}); err != nil {
		slog.Warn("bot automation: update last run failed", "automation_id", auto.ID, "error", err)
	}
}

func (s *BotAutomationService) executeCreateTaskAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (*store.Session, map[string]any, error) {
	if s.bots == nil {
		return nil, nil, errors.New("bot service unavailable for automation task creation")
	}
	title := spec.Title
	if title == "" {
		title = auto.Name
	}
	title = renderBotAutomationTemplate(title, auto, in, spec.Input)
	templateText, tmplAsset, terr := s.renderAutomationPromptTemplate(ctx, auto, bot, projectID, spec, in, map[string]string{
		"task.title": title,
	})
	if terr != nil {
		return nil, nil, terr
	}
	title = applyAutomationTemplateField(title, templateText)
	meta := map[string]any{}
	for k, v := range spec.Metadata {
		if str, ok := v.(string); ok && isAutomationTaskTextKey(k) {
			meta[k] = renderBotAutomationTemplate(str, auto, in, spec.Input)
			continue
		}
		meta[k] = v
	}
	meta["automation_id"] = auto.ID
	meta["automation_run_id"] = run.ID
	meta["trigger_type"] = in.TriggerType
	if in.TriggerRef != "" {
		meta["trigger_ref"] = in.TriggerRef
	}
	if in.EventKind != "" {
		meta["event_kind"] = in.EventKind
	}
	if in.EventSourceRef != "" {
		meta["event_source_ref"] = in.EventSourceRef
	}
	if in.IdempotencyKey != "" {
		meta["idempotency_key"] = in.IdempotencyKey
	}
	descVars := s.renderAutomationVars(ctx, auto, bot, projectID, in, spec.Input, map[string]string{"task.title": title})
	renderTaskField := func(raw string) string {
		rendered := renderBotAutomationTemplate(raw, auto, in, spec.Input)
		rendered = renderBotRuntimeTemplate(rendered, descVars)
		return applyAutomationTemplateField(rendered, templateText)
	}
	description := renderTaskField(spec.Description)
	prompt := renderTaskField(spec.Prompt)
	instructions := renderTaskField(spec.Instructions)
	if description == "" {
		if v, ok := meta["description"].(string); ok {
			description = v
		}
	}
	if prompt == "" {
		if v, ok := meta["prompt"].(string); ok {
			prompt = v
		}
	}
	if instructions == "" {
		if v, ok := meta["instructions"].(string); ok {
			instructions = v
		}
	}
	if description != "" {
		meta["description"] = description
	}
	if prompt != "" {
		meta["prompt"] = prompt
	}
	if instructions != "" {
		meta["instructions"] = instructions
	}
	if tmplAsset != nil {
		// Keep automation-level template keys distinct from a task's own
		// prompt_template_key so CreateBotTask does not re-render it.
		meta["automation_prompt_template_key"] = tmplAsset.Key
		meta["automation_prompt_template_version"] = tmplAsset.CurrentVersion
		meta["automation_prompt_template_rendered"] = templateText
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, nil, err
	}
	pid := projectID
	task, err := s.bots.CreateBotTask(ctx, CreateBotTaskInput{
		Owner:     owner,
		BotID:     auto.BotID,
		ProjectID: &pid,
		TaskType:  spec.TaskType,
		Title:     title,
		Source:    BotTaskSourceAutomation,
		SourceRef: fmt.Sprintf("automation_run:%d", run.ID),
		Metadata:  string(metaJSON),
	})
	if err != nil {
		return nil, nil, err
	}
	details := map[string]any{
		"task_id":     task.ID,
		"task_type":   task.Kind,
		"title":       task.Title,
		"task_status": task.Status,
	}
	if true {
		details["workspace_id"] = task.ID
	}
	// Terminal tasks are manually driven and must never start an agent session.
	if task.Kind != BotTaskTypeAgent {
		details["agent_started"] = false
		return &task, details, nil
	}
	if !true {
		s.markAutomationTaskFailed(ctx, &task)
		details["task_status"] = task.Status
		details["agent_started"] = false
		return &task, details, fmt.Errorf("agent task %d has no workspace to start", task.ID)
	}
	ws, err := s.q.GetSession(ctx, task.ID)
	if err != nil {
		s.markAutomationTaskFailed(ctx, &task)
		details["task_status"] = task.Status
		details["agent_started"] = false
		return &task, details, fmt.Errorf("load agent task workspace: %w", err)
	}
	if s.mainChat == nil {
		s.markAutomationTaskFailed(ctx, &task)
		details["task_status"] = task.Status
		details["agent_started"] = false
		return &task, details, ErrBotAutomationDelivererUnavailable
	}
	message := buildAutomationAgentTaskMessage(task.Title, description, prompt, instructions)
	queued, queueID, derr := s.mainChat.Deliver(ctx, ws.ID, ws.Path, message, "")
	if derr != nil {
		s.markAutomationTaskFailed(ctx, &task)
		details["task_status"] = task.Status
		details["agent_started"] = false
		return &task, details, fmt.Errorf("start agent task: %w", derr)
	}
	running := BotTaskStatusRunning
	if updated, uerr := s.bots.UpdateBotTask(ctx, owner, auto.BotID, task.ID, UpdateBotTaskInput{Status: &running}); uerr != nil {
		slog.Warn("bot automation: update task status after start failed", "task_id", task.ID, "error", uerr)
	} else {
		task = updated
	}
	details["task_status"] = task.Status
	details["agent_started"] = true
	details["workspace_id"] = ws.ID
	details["queued"] = queued
	details["message_bytes"] = len(message)
	if queueID > 0 {
		details["queue_id"] = queueID
	}
	return &task, details, nil
}

func (s *BotAutomationService) markAutomationTaskFailed(ctx context.Context, task *store.Session) {
	if task == nil {
		return
	}
	if updated, err := s.q.UpdateSessionStatusIfActive(ctx, task.ID, BotTaskStatusFailed); err == nil {
		*task = updated
	} else if !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("bot automation: mark task failed failed", "task_id", task.ID, "error", err)
	}
}

func isAutomationTaskTextKey(key string) bool {
	switch key {
	case "description", "prompt", "instructions", "task_description":
		return true
	}
	return false
}

func buildAutomationAgentTaskMessage(title, description, prompt, instructions string) string {
	parts := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, part := range []string{title, description, prompt, instructions} {
		part = strings.TrimSpace(part)
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		parts = append(parts, part)
	}
	return strings.Join(parts, "\n\n")
}

func renderBotAutomationTitle(title string, auto store.BotAutomation, in TriggerBotAutomationInput) string {
	return renderBotAutomationTemplate(title, auto, in, nil)
}

// ---------------------------------------------------------------------------
// Run history
// ---------------------------------------------------------------------------

func (s *BotAutomationService) ListRuns(ctx context.Context, owner OwnerRef, botID, automationID int64, filter BotAutomationRunListFilter) ([]store.BotAutomationRun, error) {
	if _, err := s.getForOwner(ctx, owner, botID, automationID); err != nil {
		return nil, err
	}
	limit := int64(filter.Limit)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.q.ListBotAutomationRunsByAutomationForOwner(ctx, store.ListBotAutomationRunsByAutomationForOwnerParams{
		AutomationID: automationID,
		BotID:        botID,
		OwnerType:    owner.Type,
		OwnerID:      owner.ID,
		Limit:        limit,
	})
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].SessionID.Valid {
			if settled, serr := s.settleRunUsage(ctx, rows[i]); serr == nil {
				rows[i] = settled
			} else {
				slog.Warn("bot automation: settle run usage failed", "run_id", rows[i].ID, "error", serr)
			}
		}
	}
	if filter.Status == "" {
		return rows, nil
	}
	out := make([]store.BotAutomationRun, 0, len(rows))
	for _, r := range rows {
		if r.Status == filter.Status {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *BotAutomationService) GetRun(ctx context.Context, owner OwnerRef, botID, automationID, runID int64) (store.BotAutomationRun, error) {
	if _, err := s.getForOwner(ctx, owner, botID, automationID); err != nil {
		return store.BotAutomationRun{}, err
	}
	run, err := s.q.GetBotAutomationRunForOwner(ctx, store.GetBotAutomationRunForOwnerParams{
		ID:        runID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAutomationRun{}, ErrBotAutomationRunNotFound
	}
	if err != nil {
		return store.BotAutomationRun{}, err
	}
	if run.AutomationID != automationID || run.BotID != botID {
		return store.BotAutomationRun{}, ErrBotAutomationRunNotFound
	}
	if run.SessionID.Valid {
		if settled, serr := s.settleRunUsage(ctx, run); serr == nil {
			run = settled
		} else {
			slog.Warn("bot automation: settle run usage failed", "run_id", run.ID, "error", serr)
		}
	}
	return run, nil
}

// ---------------------------------------------------------------------------
// Event bus dispatch
// ---------------------------------------------------------------------------

// PublishBotAutomationEventInput is the payload for publishing a domain event
// onto the shared event bus for automation dispatch.
type PublishBotAutomationEventInput struct {
	Kind        string
	Owner       OwnerRef
	ProjectID   int64
	WorkspaceID int64
	IssueID     int64
	SourceRef   string
	Payload     map[string]any
}

// PublishEvent publishes a structured automation domain event on the bus.
func (s *BotAutomationService) PublishEvent(_ context.Context, in PublishBotAutomationEventInput) error {
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" || !strings.Contains(kind, ".") {
		return ErrBotAutomationInvalidTrigger
	}
	if s.bus == nil {
		return nil
	}
	s.bus.Publish(event.NewAutomationEvent(kind, &event.AutomationEventData{
		OwnerType:   in.Owner.Type,
		OwnerID:     in.Owner.ID,
		ProjectID:   in.ProjectID,
		WorkspaceID: in.WorkspaceID,
		IssueID:     in.IssueID,
		SourceRef:   in.SourceRef,
		Payload:     in.Payload,
	}))
	return nil
}

// HandleEvent dispatches one bus event to matching enabled automations.
// Matching automations are processed concurrently (bounded by the event worker
// limit); each trigger retries with exponential backoff and falls into the
// dead-letter queue when retries are exhausted.
func (s *BotAutomationService) HandleEvent(ctx context.Context, ev event.OutputEvent) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.syncUsageForEvent(ctx, ev)
	meta := s.automationEventMeta(ev)
	if meta == nil || meta.Kind == "" {
		return
	}
	s.syncAutomationRunFromTaskEvent(ctx, ev)
	if strings.HasPrefix(meta.Kind, "bot_automation.") {
		return
	}
	owner, projectID, workspaceID, ok := s.resolveEventRouting(ctx, meta)
	if !ok {
		return
	}
	autos, err := s.q.ListEnabledBotAutomationsByOwner(ctx, store.ListEnabledBotAutomationsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		slog.Warn("bot automation: list event automations failed", "owner", owner, "error", err)
		return
	}
	type eventJob struct {
		auto store.BotAutomation
		in   TriggerBotAutomationInput
	}
	jobs := make([]eventJob, 0, len(autos))
	for _, auto := range autos {
		spec, perr := ParseBotTriggerSpec(auto.TriggerSpec)
		if perr != nil || !spec.HasEventTrigger() {
			continue
		}
		if !spec.Matches(meta.Kind, projectID, workspaceID) {
			continue
		}
		sourceRef := meta.SourceRef
		if sourceRef == "" {
			sourceRef = fmt.Sprintf("%d", ev.Ts)
		}
		triggerType := BotAutomationTriggerEvent
		if botAutomationEventCategory(meta.Kind) == BotAutomationEventCategoryWebhook || spec.Type == "webhook" {
			triggerType = BotAutomationTriggerWebhook
		}
		jobs = append(jobs, eventJob{
			auto: auto,
			in: TriggerBotAutomationInput{
				TriggerType:    triggerType,
				TriggerRef:     meta.Kind + ":" + sourceRef,
				IdempotencyKey: fmt.Sprintf("event:%s:%s", meta.Kind, sourceRef),
				EventKind:      meta.Kind,
				EventPayload:   meta.Payload,
				EventSourceRef: sourceRef,
			},
		})
	}
	if len(jobs) == 0 {
		return
	}
	workers := s.effectiveEventWorkers()
	if workers > len(jobs) {
		workers = len(jobs)
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Add(1)
		go func(job eventJob) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			s.dispatchEventTrigger(ctx, job.auto, job.in)
		}(job)
	}
	wg.Wait()
}

func (s *BotAutomationService) automationEventMeta(ev event.OutputEvent) *event.AutomationEventData {
	if ev.Automation != nil {
		meta := *ev.Automation
		if meta.Kind == "" {
			meta.Kind = ev.Type
		}
		if meta.WorkspaceID == 0 {
			meta.WorkspaceID = ev.WorkspaceId
		}
		return &meta
	}
	switch ev.Type {
	case event.EventWorkspaceCompleted:
		var payload event.WorkspaceCompletedEvent
		if json.Unmarshal([]byte(ev.Content), &payload) == nil && payload.SessionID != 0 {
			kind := event.EventWorkspaceCompletedDom
			if !payload.Success {
				kind = event.EventWorkspaceFailedDom
			}
			wsID := payload.SessionID
			if wsID == 0 {
				wsID = ev.WorkspaceId
			}
			return &event.AutomationEventData{
				Kind:        kind,
				WorkspaceID: wsID,
				SourceRef:   fmt.Sprintf("workspace_completed:%d:%d", wsID, ev.Ts),
			}
		}
	case event.EventScheduleTrigger:
		return &event.AutomationEventData{
			Kind:        event.EventScheduleTriggered,
			WorkspaceID: ev.WorkspaceId,
			SourceRef:   fmt.Sprintf("schedule_trigger:%d:%d", ev.WorkspaceId, ev.Ts),
		}
	case event.EventAgentDone:
		if ev.SystemTurn {
			return nil
		}
		return &event.AutomationEventData{
			Kind:        event.EventWorkspaceAgentDone,
			WorkspaceID: ev.WorkspaceId,
			SourceRef:   fmt.Sprintf("agent_done:%d:%d", ev.WorkspaceId, ev.Ts),
		}
	case event.EventAgentFailed:
		if ev.SystemTurn {
			return nil
		}
		return &event.AutomationEventData{
			Kind:        event.EventWorkspaceAgentFailed,
			WorkspaceID: ev.WorkspaceId,
			SourceRef:   fmt.Sprintf("agent_failed:%d:%d", ev.WorkspaceId, ev.Ts),
		}
	}
	return nil
}

func (s *BotAutomationService) resolveEventRouting(ctx context.Context, meta *event.AutomationEventData) (OwnerRef, int64, int64, bool) {
	owner := OwnerRef{Type: meta.OwnerType, ID: meta.OwnerID}
	projectID := meta.ProjectID
	workspaceID := meta.WorkspaceID
	_ = meta.IssueID
	if workspaceID > 0 {
		if ws, err := s.q.GetSession(ctx, workspaceID); err == nil {
			if owner.Type == "" {
				owner = OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}
			}
			if projectID == 0 && ws.ProjectID.Valid {
				projectID = ws.ProjectID.Int64
			}
		}
	}
	if projectID > 0 && owner.Type == "" {
		if p, err := s.q.GetProject(ctx, projectID); err == nil {
			owner = OwnerRef{Type: p.OwnerType, ID: p.OwnerID}
		}
	}
	if owner.Type != "user" && owner.Type != "org" {
		return OwnerRef{}, 0, 0, false
	}
	return owner, projectID, workspaceID, true
}

// syncAutomationRunFromTaskEvent feeds the real outcome of an automation-created
// Agent task (completion/failure, error reason, tokens and actual cost) back
// into its automation run.
func (s *BotAutomationService) syncAutomationRunFromTaskEvent(ctx context.Context, ev event.OutputEvent) {
	if ev.Type != event.EventAgentDone && ev.Type != event.EventAgentFailed {
		return
	}
	if ev.SystemTurn {
		return
	}
	if ev.WorkspaceId <= 0 || s.q == nil {
		return
	}
	task, err := s.q.GetSession(ctx, ev.WorkspaceId)
	if err != nil || task.Kind != BotTaskTypeAgent {
		return
	}
	// A stopped task ignores late agent outcomes so the cancelled state and
	// automation usage are not overwritten by a stale result.
	if task.Status == BotTaskStatusCancelled {
		return
	}
	runID := botTaskAutomationRunID(task)
	if runID <= 0 {
		return
	}
	run, err := s.q.GetBotAutomationRun(ctx, runID)
	if err != nil {
		return
	}
	if run.BotID != nullInt64Value(task.BotID) || run.OwnerType != task.OwnerType || run.OwnerID != task.OwnerID {
		return
	}
	status := BotAutomationRunSuccess
	taskStatus := BotTaskStatusDone
	errMsg := ""
	if ev.Type == event.EventAgentFailed {
		status = BotAutomationRunFailed
		taskStatus = BotTaskStatusFailed
		errMsg = strings.TrimSpace(ev.Content)
		if errMsg == "" {
			errMsg = "agent task failed"
		}
	}
	if task.Status != BotTaskStatusArchived {
		if _, uerr := s.q.UpdateSessionStatusIfActive(ctx, task.ID, taskStatus); uerr != nil {
			if errors.Is(uerr, sql.ErrNoRows) {
				if fresh, ferr := s.q.GetSession(ctx, task.ID); ferr == nil && fresh.Status == BotTaskStatusCancelled {
					return
				}
			} else {
				slog.Warn("bot automation: update task status from agent event failed",
					"task_id", task.ID, "status", taskStatus, "error", uerr)
			}
		}
	}
	details := map[string]any{}
	if strings.TrimSpace(run.Details) != "" {
		_ = json.Unmarshal([]byte(run.Details), &details)
	}
	details["task_id"] = task.ID
	details["task_status"] = taskStatus
	details["task_error"] = errMsg
	details["token_usage"] = map[string]int{
		"input_tokens":          ev.InputTokens,
		"output_tokens":         ev.OutputTokens,
		"cache_creation_tokens": ev.CacheCreationTokens,
		"cache_read_tokens":     ev.CacheReadTokens,
	}
	if preview := strings.TrimSpace(ev.Content); preview != "" {
		details["task_result_preview"] = truncateAutomationText(preview, 2000)
	}
	detailsJSON, jerr := json.Marshal(details)
	if jerr != nil {
		detailsJSON = []byte(run.Details)
	}
	taskID := run.SessionID
	if !taskID.Valid {
		taskID = sql.NullInt64{Int64: task.ID, Valid: true}
	}
	if _, uerr := s.q.UpdateBotAutomationRun(ctx, store.UpdateBotAutomationRunParams{
		Status:     status,
		ProjectID:  run.ProjectID,
		SessionID:  taskID,
		Error:      errMsg,
		Hint:       run.Hint,
		CostUsd:    ev.CostUsd,
		SourceRef:  run.SourceRef,
		Details:    string(detailsJSON),
		FinishedAt: sql.NullTime{Time: s.now(), Valid: true},
		ID:         run.ID,
	}); uerr != nil {
		slog.Warn("bot automation: backflow task result failed", "run_id", run.ID, "task_id", task.ID, "error", uerr)
	}
}

func botTaskAutomationRunID(task store.Session) int64 {
	if strings.TrimSpace(task.Metadata) != "" {
		var meta map[string]any
		if json.Unmarshal([]byte(task.Metadata), &meta) == nil {
			switch v := meta["automation_run_id"].(type) {
			case float64:
				if v > 0 {
					return int64(v)
				}
			case string:
				if id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && id > 0 {
					return id
				}
			}
		}
	}
	if ref := strings.TrimSpace(task.SourceRef); strings.HasPrefix(ref, "automation_run:") {
		if id, err := strconv.ParseInt(strings.TrimPrefix(ref, "automation_run:"), 10, 64); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func (s *BotAutomationService) publishBlockedEvent(auto store.BotAutomation, run store.BotAutomationRun, hint string) {
	if s.bus == nil {
		return
	}
	ev := event.NewAutomationEvent(event.EventBotAutomationBlocked, &event.AutomationEventData{
		OwnerType: auto.OwnerType,
		OwnerID:   auto.OwnerID,
		SourceRef: fmt.Sprintf("automation_run:%d", run.ID),
		Payload: map[string]any{
			"automation_id":   auto.ID,
			"automation_name": auto.Name,
			"run_id":          run.ID,
			"status":          run.Status,
			"hint":            hint,
		},
	})
	ev.Content = hint
	s.bus.Publish(ev)
}
