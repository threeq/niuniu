package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	defaultEventWorkerLimit    = 8
	defaultEventRetryAttempts  = 3
	defaultEventRetryBaseDelay = 100 * time.Millisecond
	defaultEventRetryMaxDelay  = 5 * time.Second
	maxScheduleCatchUpSlots    = 100

	BotAutomationDeadLetterStatusDead      = "dead"
	BotAutomationDeadLetterStatusReplayed  = "replayed"
	BotAutomationDeadLetterStatusDiscarded = "discarded"
)

var ErrBotAutomationDeadLetterNotFound = errors.New("bot automation dead letter not found")

// SetEventWorkerLimit bounds how many events / matching automations are
// processed concurrently. Values <= 0 restore the default.
func (s *BotAutomationService) SetEventWorkerLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n <= 0 {
		n = defaultEventWorkerLimit
	}
	s.eventWorkers = n
}

// SetRetryPolicy configures event-dispatch retries. maxAttempts includes the
// initial attempt; base/max are the exponential backoff bounds.
func (s *BotAutomationService) SetRetryPolicy(maxAttempts int, baseDelay, maxDelay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if maxAttempts <= 0 {
		maxAttempts = defaultEventRetryAttempts
	}
	if baseDelay <= 0 {
		baseDelay = defaultEventRetryBaseDelay
	}
	if maxDelay < baseDelay {
		maxDelay = baseDelay
	}
	s.retryAttempts = maxAttempts
	s.retryBaseDelay = baseDelay
	s.retryMaxDelay = maxDelay
}

func (s *BotAutomationService) effectiveEventWorkers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.eventWorkers <= 0 {
		return defaultEventWorkerLimit
	}
	return s.eventWorkers
}

func (s *BotAutomationService) effectiveRetryAttempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retryAttempts <= 0 {
		return defaultEventRetryAttempts
	}
	return s.retryAttempts
}

func (s *BotAutomationService) retryBackoff(attempt int) time.Duration {
	s.mu.Lock()
	base, max := s.retryBaseDelay, s.retryMaxDelay
	s.mu.Unlock()
	if base <= 0 {
		base = defaultEventRetryBaseDelay
	}
	if max < base {
		max = defaultEventRetryMaxDelay
	}
	delay := base
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= max {
			return max
		}
	}
	if delay > max {
		return max
	}
	return delay
}

func (s *BotAutomationService) automationLock(automationID int64) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	if s.autoLocks == nil {
		s.autoLocks = map[int64]*sync.Mutex{}
	}
	l, ok := s.autoLocks[automationID]
	if !ok {
		l = &sync.Mutex{}
		s.autoLocks[automationID] = l
	}
	return l
}

func (s *BotAutomationService) sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// isRetryableAutomationError reports whether a failed event trigger should be
// retried. Only genuine execution failures are retried; deterministic limit /
// block outcomes (budget, concurrency, rate, no-project, capability) are
// recorded once and never retried.
func isRetryableAutomationError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var execErr *BotAutomationExecutionError
	if errors.As(err, &execErr) {
		return execErr.Run.Status == BotAutomationRunFailed
	}
	return true
}

// dispatchEventTrigger executes one automation trigger with retry/backoff and
// dead-letters the event when retries are exhausted.
func (s *BotAutomationService) dispatchEventTrigger(ctx context.Context, auto store.BotAutomation, in TriggerBotAutomationInput) {
	attempts := s.effectiveRetryAttempts()
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if ctx.Err() != nil {
			return
		}
		attemptIn := in
		// Re-attempts reuse the failed run row (and idempotency key) instead of
		// creating a duplicate run.
		attemptIn.RetryFailed = attempt > 1
		_, err := s.triggerBotAutomation(ctx, auto, attemptIn)
		if err == nil {
			if attempt > 1 {
				slog.Info("bot automation: event trigger succeeded after retry",
					"automation_id", auto.ID, "event", in.EventKind, "attempt", attempt)
			}
			return
		}
		lastErr = err
		if !isRetryableAutomationError(err) {
			slog.Warn("bot automation: event trigger did not succeed",
				"automation_id", auto.ID, "event", in.EventKind, "error", err)
			return
		}
		if attempt >= attempts {
			break
		}
		delay := s.retryBackoff(attempt)
		slog.Warn("bot automation: event trigger failed; retrying",
			"automation_id", auto.ID, "event", in.EventKind, "attempt", attempt, "delay", delay, "error", err)
		if !s.sleepWithContext(ctx, delay) {
			return
		}
	}
	dlCtx := context.Background()
	if err := s.recordDeadLetter(dlCtx, auto, in, lastErr, attempts); err != nil {
		slog.Error("bot automation: record dead letter failed", "automation_id", auto.ID, "error", err)
	}
	slog.Error("bot automation: event moved to dead letter",
		"automation_id", auto.ID, "event", in.EventKind, "attempts", attempts, "error", lastErr)
}

func (s *BotAutomationService) recordDeadLetter(ctx context.Context, auto store.BotAutomation, in TriggerBotAutomationInput, failure error, attempts int) error {
	if attempts <= 0 {
		attempts = 1
	}
	payloadJSON := "{}"
	if len(in.EventPayload) > 0 {
		if b, err := json.Marshal(in.EventPayload); err == nil {
			payloadJSON = string(b)
		}
	}
	triggerType := in.TriggerType
	if triggerType == "" {
		triggerType = BotAutomationTriggerEvent
	}
	errText := ""
	if failure != nil {
		errText = failure.Error()
	}
	now := sql.NullTime{Time: s.now(), Valid: true}

	if existing, gerr := s.q.GetBotAutomationDeadLetterByIdempotencyKey(ctx, store.GetBotAutomationDeadLetterByIdempotencyKeyParams{
		AutomationID:   auto.ID,
		IdempotencyKey: in.IdempotencyKey,
	}); gerr == nil && in.IdempotencyKey != "" {
		_, uerr := s.q.UpdateBotAutomationDeadLetterFailure(ctx, store.UpdateBotAutomationDeadLetterFailureParams{
			Error:         errText,
			Attempts:      existing.Attempts + int64(attempts),
			LastAttemptAt: now,
			ID:            existing.ID,
		})
		return uerr
	}
	_, cerr := s.q.CreateBotAutomationDeadLetter(ctx, store.CreateBotAutomationDeadLetterParams{
		AutomationID:   auto.ID,
		BotID:          auto.BotID,
		OwnerType:      auto.OwnerType,
		OwnerID:        auto.OwnerID,
		TriggerType:    triggerType,
		TriggerRef:     in.TriggerRef,
		EventKind:      in.EventKind,
		EventSourceRef: in.EventSourceRef,
		IdempotencyKey: in.IdempotencyKey,
		Payload:        payloadJSON,
		Error:          errText,
		Attempts:       int64(attempts),
		LastAttemptAt:  now,
	})
	if cerr != nil && in.IdempotencyKey != "" {
		// Concurrent redelivery raced the insert on the unique index.
		if existing, gerr := s.q.GetBotAutomationDeadLetterByIdempotencyKey(ctx, store.GetBotAutomationDeadLetterByIdempotencyKeyParams{
			AutomationID:   auto.ID,
			IdempotencyKey: in.IdempotencyKey,
		}); gerr == nil {
			_, uerr := s.q.UpdateBotAutomationDeadLetterFailure(ctx, store.UpdateBotAutomationDeadLetterFailureParams{
				Error:         errText,
				Attempts:      existing.Attempts + int64(attempts),
				LastAttemptAt: now,
				ID:            existing.ID,
			})
			return uerr
		}
	}
	return cerr
}

// BotAutomationDeadLetterListFilter narrows dead-letter listings.
type BotAutomationDeadLetterListFilter struct {
	AutomationID *int64
	Status       string
	Limit        int
}

func (s *BotAutomationService) ListDeadLetters(ctx context.Context, owner OwnerRef, botID int64, filter BotAutomationDeadLetterListFilter) ([]store.BotAutomationDeadLetter, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if _, err := s.bots.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	limit := int64(filter.Limit)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var rows []store.BotAutomationDeadLetter
	var err error
	if filter.AutomationID != nil {
		if _, gerr := s.getForOwner(ctx, owner, botID, *filter.AutomationID); gerr != nil {
			return nil, gerr
		}
		rows, err = s.q.ListBotAutomationDeadLettersByAutomation(ctx, store.ListBotAutomationDeadLettersByAutomationParams{
			AutomationID: *filter.AutomationID,
			Limit:        limit,
		})
	} else {
		rows, err = s.q.ListBotAutomationDeadLettersByBotForOwner(ctx, store.ListBotAutomationDeadLettersByBotForOwnerParams{
			BotID:     botID,
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
			Limit:     limit,
		})
	}
	if err != nil {
		return nil, err
	}
	if filter.Status == "" {
		return rows, nil
	}
	out := make([]store.BotAutomationDeadLetter, 0, len(rows))
	for _, r := range rows {
		if r.Status == filter.Status {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *BotAutomationService) deadLetterForOwner(ctx context.Context, owner OwnerRef, botID, letterID int64) (store.BotAutomationDeadLetter, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotAutomationDeadLetter{}, err
	}
	if _, err := s.bots.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotAutomationDeadLetter{}, err
	}
	letter, err := s.q.GetBotAutomationDeadLetter(ctx, letterID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAutomationDeadLetter{}, ErrBotAutomationDeadLetterNotFound
	}
	if err != nil {
		return store.BotAutomationDeadLetter{}, err
	}
	if letter.OwnerType != owner.Type || letter.OwnerID != owner.ID || letter.BotID != botID {
		return store.BotAutomationDeadLetter{}, ErrBotAutomationDeadLetterNotFound
	}
	return letter, nil
}

// ReplayDeadLetter retries a dead-lettered event delivery. It reuses the
// original idempotency key and resets the failed run (if any), so replay is
// safe even if the original attempt partially ran.
func (s *BotAutomationService) ReplayDeadLetter(ctx context.Context, owner OwnerRef, botID, letterID int64) (BotAutomationTriggerResult, error) {
	letter, err := s.deadLetterForOwner(ctx, owner, botID, letterID)
	if err != nil {
		return BotAutomationTriggerResult{}, err
	}
	auto, err := s.q.GetBotAutomation(ctx, letter.AutomationID)
	if errors.Is(err, sql.ErrNoRows) {
		return BotAutomationTriggerResult{}, ErrBotAutomationNotFound
	}
	if err != nil {
		return BotAutomationTriggerResult{}, err
	}
	payload := map[string]any{}
	if trimmed := letter.Payload; trimmed != "" && trimmed != "{}" {
		_ = json.Unmarshal([]byte(trimmed), &payload)
	}
	triggerType := letter.TriggerType
	if triggerType == "" {
		triggerType = BotAutomationTriggerEvent
	}
	in := TriggerBotAutomationInput{
		TriggerType:    triggerType,
		TriggerRef:     letter.TriggerRef,
		IdempotencyKey: letter.IdempotencyKey,
		EventKind:      letter.EventKind,
		EventPayload:   payload,
		EventSourceRef: letter.EventSourceRef,
		RetryFailed:    true,
	}
	res, terr := s.triggerBotAutomation(ctx, auto, in)
	if terr != nil {
		if _, uerr := s.q.UpdateBotAutomationDeadLetterFailure(ctx, store.UpdateBotAutomationDeadLetterFailureParams{
			Error:         terr.Error(),
			Attempts:      letter.Attempts + 1,
			LastAttemptAt: sql.NullTime{Time: s.now(), Valid: true},
			ID:            letter.ID,
		}); uerr != nil {
			slog.Warn("bot automation: update dead letter after failed replay failed", "id", letter.ID, "error", uerr)
		}
		return res, terr
	}
	runID := sql.NullInt64{}
	if res.Run.ID > 0 {
		runID = sql.NullInt64{Int64: res.Run.ID, Valid: true}
	}
	if _, uerr := s.q.MarkBotAutomationDeadLetterReplayed(ctx, store.MarkBotAutomationDeadLetterReplayedParams{
		ReplayedRunID: runID,
		ID:            letter.ID,
	}); uerr != nil {
		return res, uerr
	}
	return res, nil
}

// DiscardDeadLetter removes a dead letter from the active queue without
// replaying it.
func (s *BotAutomationService) DiscardDeadLetter(ctx context.Context, owner OwnerRef, botID, letterID int64) error {
	letter, err := s.deadLetterForOwner(ctx, owner, botID, letterID)
	if err != nil {
		return err
	}
	_, err = s.q.MarkBotAutomationDeadLetterDiscarded(ctx, letter.ID)
	return err
}

// activeConcurrency returns how many real execution units an automation
// currently has in flight: active run rows, linked Bot tasks that are still
// queued/running/waiting_human, and in-progress workflow steps whose task is
// no longer counted as an active task.
func (s *BotAutomationService) activeConcurrency(ctx context.Context, automationID int64) (int64, error) {
	activeRuns, err := s.q.CountActiveBotAutomationRunsWithoutTask(ctx, automationID)
	if err != nil {
		return 0, err
	}
	activeTasks, err := s.q.CountActiveBotAutomationTasks(ctx, automationID)
	if err != nil {
		return 0, err
	}
	activeSteps, err := s.q.CountActiveBotAutomationSteps(ctx, automationID)
	if err != nil {
		return 0, err
	}
	activeBotRuns, err := s.q.CountActiveBotAutomationBotRuns(ctx, automationID)
	if err != nil {
		return 0, err
	}
	return activeRuns + activeTasks + activeSteps + activeBotRuns, nil
}

// catchUpMissedSchedules replays schedule occurrences that fell in the
// downtime window (stored next_run_at .. now). Each occurrence uses its exact
// timestamp as idempotency key, so restarting repeatedly never duplicates a
// missed slot.
func (s *BotAutomationService) catchUpMissedSchedules(ctx context.Context, auto store.BotAutomation, spec BotScheduleSpec, now time.Time) {
	if !auto.NextRunAt.Valid || auto.NextRunAt.Time.After(now) {
		return
	}
	slots := make([]time.Time, 0, 4)
	cursor := auto.NextRunAt.Time
	for len(slots) < maxScheduleCatchUpSlots && !cursor.After(now) {
		slots = append(slots, cursor)
		next, ok, err := NextBotAutomationRun(spec, cursor)
		if err != nil || !ok || !next.After(cursor) {
			break
		}
		cursor = next
	}
	if len(slots) == 0 {
		return
	}
	if len(slots) == maxScheduleCatchUpSlots {
		slog.Warn("bot automation: catch-up truncated to bound",
			"automation_id", auto.ID, "slots", len(slots), "bound", maxScheduleCatchUpSlots)
	}
	slog.Info("bot automation: catching up missed schedule slots",
		"automation_id", auto.ID, "missed", len(slots), "first", slots[0].UTC(), "last", slots[len(slots)-1].UTC())
	for _, slot := range slots {
		slotKey := "schedule:" + slot.UTC().Format(time.RFC3339)
		in := TriggerBotAutomationInput{
			TriggerType:    BotAutomationTriggerSchedule,
			TriggerRef:     slotKey,
			IdempotencyKey: slotKey,
			EventKind:      "schedule",
			EventSourceRef: "catch_up",
		}
		if res, terr := s.triggerBotAutomation(ctx, auto, in); terr != nil {
			slog.Warn("bot automation: catch-up trigger did not succeed",
				"automation_id", auto.ID, "slot", slotKey, "error", terr)
		} else if res.Deduplicated {
			slog.Info("bot automation: catch-up slot already executed; skipped",
				"automation_id", auto.ID, "slot", slotKey)
		}
	}
	latest, err := s.q.GetBotAutomation(ctx, auto.ID)
	if err != nil {
		return
	}
	if latest.NextRunAt.Valid && latest.NextRunAt.Time.After(now) {
		return
	}
	if next, ok, nerr := NextBotAutomationRun(spec, now); nerr == nil && ok {
		if _, uerr := s.q.UpdateBotAutomationNextRun(ctx, store.UpdateBotAutomationNextRunParams{
			NextRunAt: sql.NullTime{Time: next, Valid: true},
			ID:        auto.ID,
		}); uerr != nil {
			slog.Warn("bot automation: advance next_run_at after catch-up failed",
				"automation_id", auto.ID, "error", uerr)
		}
	}
}
