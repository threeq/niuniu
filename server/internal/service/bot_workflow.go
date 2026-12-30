package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotAuditEventWorkflowStart    = "workflow_run"
	BotAuditEventWorkflowStep     = "workflow_step"
	BotAuditEventWorkflowWait     = "workflow_wait"
	BotAuditEventWorkflowRetry    = "workflow_retry"
	BotAuditEventWorkflowResume   = "workflow_resume"
	BotAuditEventWorkflowComplete = "workflow_complete"
	BotAuditEventWorkflowFailed   = "workflow_failed"
)

// BotWorkflowToolInvocation is one policy-authorized tool call from a workflow
// or structured Skill step.
type BotWorkflowToolInvocation struct {
	Owner          OwnerRef
	BotID          int64
	ProjectID      int64
	Tool           string
	Operation      string
	Input          map[string]any
	IdempotencyKey string
	TriggerRef     string
	RunID          int64
}

type BotWorkflowToolResult struct {
	Output  any
	Details map[string]any
}

// BotWorkflowToolInvoker executes an already-authorized tool call.
type BotWorkflowToolInvoker interface {
	InvokeBotWorkflowTool(ctx context.Context, in BotWorkflowToolInvocation) (BotWorkflowToolResult, error)
}

// SetToolInvoker wires the executor for tool-call steps in workflows/Skills.
func (s *BotAutomationService) SetToolInvoker(i BotWorkflowToolInvoker) {
	s.toolInvoker = i
}

// BotWorkflowResumeInput controls an explicit resume of a waiting workflow.
type BotWorkflowResumeInput struct {
	Force       bool
	Event       string
	ResumeToken string
	Payload     map[string]any
}

type BotWorkflowRunFilter struct {
	AutomationID    *int64
	AutomationRunID *int64
	Status          string
	Limit           int
}

// BotWorkflowRunView is a workflow run together with its step checkpoints.
type BotWorkflowRunView struct {
	Run   store.BotWorkflowRun
	Steps []BotWorkflowStepState
}

type wfStepRuntime struct {
	record  store.BotWorkflowStep
	output  any
	outputs map[string]any
	details map[string]any
}

type wfStepOutputPayload struct {
	Output  any            `json:"output,omitempty"`
	Outputs map[string]any `json:"outputs,omitempty"`
}

type wfStepExecResult struct {
	output  any
	outputs map[string]any
	details map[string]any
	waiting bool
}

type wfExec struct {
	s           *BotAutomationService
	ctx         context.Context
	owner       OwnerRef
	bot         store.Bot
	auto        store.BotAutomation
	run         store.BotAutomationRun
	projectID   int64
	trigger     TriggerBotAutomationInput
	wfRun       *store.BotWorkflowRun
	rootSpec    *BotWorkflowSpec
	input       map[string]any
	nsInputs    map[string]map[string]any
	resume      BotWorkflowResumeInput
	skillStack  []string
	fromTrigger bool
}

func newBotWorkflowResumeToken() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func maxAttemptsForStep(step *BotWorkflowStep) int64 {
	if step != nil && step.Retry != nil && step.Retry.MaxAttempts > 0 {
		return int64(step.Retry.MaxAttempts)
	}
	return 1
}

func decodeWfMap(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func decodeWfAny(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return raw
	}
	return v
}

func boolDetail(details map[string]any, key string) bool {
	if details == nil {
		return false
	}
	v, ok := details[key]
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

func stringDetail(details map[string]any, key string) string {
	if details == nil {
		return ""
	}
	v, ok := details[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

func stepStateFromRecord(rec store.BotWorkflowStep) *wfStepRuntime {
	st := &wfStepRuntime{record: rec}
	var payload wfStepOutputPayload
	if strings.TrimSpace(rec.Output) != "" {
		if err := json.Unmarshal([]byte(rec.Output), &payload); err != nil {
			st.output = rec.Output
		} else {
			st.output = payload.Output
			st.outputs = payload.Outputs
		}
	}
	st.details = decodeWfMap(rec.Details)
	return st
}

func stepStateToView(st *wfStepRuntime) BotWorkflowStepState {
	view := BotWorkflowStepState{
		StepID:         st.record.StepID,
		Name:           st.record.Name,
		Status:         st.record.Status,
		Attempt:        st.record.Attempt,
		MaxAttempts:    st.record.MaxAttempts,
		ResumeToken:    st.record.ResumeToken,
		Output:         st.output,
		Outputs:        st.outputs,
		Error:          st.record.Error,
		Hint:           st.record.Hint,
		Details:        st.details,
		IdempotencyKey: st.record.IdempotencyKey,
	}
	if st.record.NextAttemptAt.Valid {
		t := st.record.NextAttemptAt.Time
		view.NextAttemptAt = &t
	}
	if st.record.WakeAt.Valid {
		t := st.record.WakeAt.Time
		view.WakeAt = &t
	}
	if st.record.StartedAt.Valid {
		t := st.record.StartedAt.Time
		view.StartedAt = &t
	}
	if st.record.FinishedAt.Valid {
		t := st.record.FinishedAt.Time
		view.FinishedAt = &t
	}
	return view
}

func (e *wfExec) now() time.Time { return e.s.now() }

func (e *wfExec) persistRun() error {
	updated, err := e.s.q.UpdateBotWorkflowRun(e.ctx, *e.wfRun)
	if err != nil {
		return err
	}
	e.wfRun = &updated
	return nil
}

func (e *wfExec) saveStep(st *wfStepRuntime) error {
	payload := wfStepOutputPayload{Output: st.output, Outputs: st.outputs}
	outputJSON, err := json.Marshal(payload)
	if err != nil {
		outputJSON = []byte("{}")
	}
	detailsJSON, err := json.Marshal(st.details)
	if err != nil || st.details == nil {
		detailsJSON = []byte("{}")
	}
	st.record.Output = string(outputJSON)
	st.record.Details = string(detailsJSON)
	rec, err := e.s.q.SaveBotWorkflowStep(e.ctx, st.record)
	if err != nil {
		return err
	}
	st.record = rec
	return nil
}

func (e *wfExec) loadStates() (map[string]*wfStepRuntime, error) {
	rows, err := e.s.q.ListBotWorkflowSteps(e.ctx, e.wfRun.ID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*wfStepRuntime, len(rows))
	for _, row := range rows {
		out[row.StepID] = stepStateFromRecord(row)
	}
	return out, nil
}

func (e *wfExec) ensureStepRow(step *BotWorkflowStep, key string, input map[string]any) *wfStepRuntime {
	idem := strings.TrimSpace(step.IdempotencyKey)
	if idem == "" {
		idem = fmt.Sprintf("workflow:%d:%s", e.wfRun.ID, key)
	}
	st := &wfStepRuntime{
		record: store.BotWorkflowStep{
			WorkflowRunID:  e.wfRun.ID,
			StepID:         key,
			Name:           step.Name,
			Status:         BotWorkflowStepStatusPending,
			MaxAttempts:    maxAttemptsForStep(step),
			Details:        "{}",
			Output:         "{}",
			IdempotencyKey: idem,
		},
		details: map[string]any{},
	}
	if len(input) > 0 {
		if b, err := json.Marshal(input); err == nil {
			st.record.Input = string(b)
		}
	}
	_ = e.saveStep(st)
	return st
}

func (e *wfExec) markWaiting(status, stepKey string, wakeAt time.Time, token string) error {
	e.wfRun.Status = status
	e.wfRun.CurrentStepID = stepKey
	if wakeAt.IsZero() {
		e.wfRun.WakeAt = sql.NullTime{}
	} else {
		e.wfRun.WakeAt = sql.NullTime{Time: wakeAt, Valid: true}
	}
	e.wfRun.ResumeToken = token
	return e.persistRun()
}

func (e *wfExec) markRootTerminal(status, stepKey, errMsg, hint string) error {
	now := e.now()
	e.wfRun.Status = status
	e.wfRun.CurrentStepID = stepKey
	e.wfRun.WakeAt = sql.NullTime{}
	e.wfRun.ResumeToken = ""
	e.wfRun.Error = errMsg
	e.wfRun.Hint = hint
	e.wfRun.FinishedAt = sql.NullTime{Time: now, Valid: true}
	return e.persistRun()
}

// resetNestedFailedSteps clears unhandled failed checkpoints inside a nested
// sub-workflow/Skill namespace so a parent step retry can re-run from the
// failed child step while completed child steps stay persisted.
func (e *wfExec) resetNestedFailedSteps(prefix string) {
	if prefix == "" {
		return
	}
	rows, err := e.s.q.ListBotWorkflowSteps(e.ctx, e.wfRun.ID)
	if err != nil {
		return
	}
	for _, row := range rows {
		if !strings.HasPrefix(row.StepID, prefix) || row.Status != BotWorkflowStepStatusFailed {
			continue
		}
		st := stepStateFromRecord(row)
		st.record.Status = BotWorkflowStepStatusPending
		st.record.Attempt = 0
		st.record.Error = ""
		st.record.Hint = ""
		st.record.StartedAt = sql.NullTime{}
		st.record.FinishedAt = sql.NullTime{}
		st.record.NextAttemptAt = sql.NullTime{}
		st.record.WakeAt = sql.NullTime{}
		st.record.ResumeToken = ""
		st.details = map[string]any{}
		st.output = nil
		st.outputs = nil
		_ = e.saveStep(st)
	}
}

func (e *wfExec) renderCtx(prefix string, input map[string]any, states map[string]*wfStepRuntime, result any) *botWorkflowRenderContext {
	steps := make(map[string]map[string]any, len(states))
	for key, st := range states {
		steps[key] = map[string]any{
			"status":  st.record.Status,
			"attempt": st.record.Attempt,
			"output":  st.output,
			"outputs": st.outputs,
			"error":   st.record.Error,
			"hint":    st.record.Hint,
		}
	}
	return &botWorkflowRenderContext{
		auto:        e.auto,
		in:          e.trigger,
		input:       input,
		steps:       steps,
		outputs:     decodeWfMap(e.wfRun.Outputs),
		result:      result,
		prefix:      prefix,
		workflowID:  e.wfRun.ID,
		workflowKey: e.wfRun.WorkflowKey,
	}
}

func (e *wfExec) depsSatisfied(step *BotWorkflowStep, prefix string, states map[string]*wfStepRuntime) (ready bool, depFailed bool) {
	if step.Needs == nil {
		return true, false
	}
	for _, dep := range *step.Needs {
		st := states[prefix+dep]
		if st == nil {
			return false, false
		}
		switch st.record.Status {
		case BotWorkflowStepStatusSuccess, BotWorkflowStepStatusSkipped:
			continue
		case BotWorkflowStepStatusFailed:
			if boolDetail(st.details, "handled") || boolDetail(st.details, "continue_on_error") {
				continue
			}
			depFailed = true
		case BotWorkflowStepStatusBlocked:
			depFailed = true
		default:
			return false, false
		}
	}
	return !depFailed, depFailed
}

func (e *wfExec) canWake(st *wfStepRuntime) bool {
	if e.resume.Force {
		return true
	}
	if e.resume.ResumeToken != "" && st.record.ResumeToken != "" && e.resume.ResumeToken != st.record.ResumeToken {
		return false
	}
	phase := stringDetail(st.details, "phase")
	if phase == "wait" || phase == "pre_wait" {
		if stringDetail(st.details, "wait_event") != "" {
			want := stringDetail(st.details, "wait_event")
			if e.resume.Event != "" && (e.resume.Event == want || e.resume.Event == "*") {
				return true
			}
			if boolDetail(st.details, "wait_require_token") && e.resume.ResumeToken != st.record.ResumeToken {
				return false
			}
			if st.record.WakeAt.Valid {
				return !e.now().Before(st.record.WakeAt.Time)
			}
			return false
		}
		if boolDetail(st.details, "wait_require_token") && e.resume.ResumeToken != st.record.ResumeToken {
			return false
		}
		if st.record.WakeAt.Valid {
			return !e.now().Before(st.record.WakeAt.Time)
		}
		return true
	}
	if st.record.WakeAt.Valid {
		return !e.now().Before(st.record.WakeAt.Time)
	}
	return true
}

func (e *wfExec) canRetry(st *wfStepRuntime) bool {
	if e.resume.Force {
		return true
	}
	var at time.Time
	if st.record.NextAttemptAt.Valid {
		at = st.record.NextAttemptAt.Time
	} else if st.record.WakeAt.Valid {
		at = st.record.WakeAt.Time
	} else {
		return true
	}
	return !e.now().Before(at)
}

func (e *wfExec) audit(eventType, outcome, reason, key string, details map[string]any) {
	if e.s == nil || e.s.q == nil || e.bot.ID == 0 {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	details["workflow_run_id"] = e.wfRun.ID
	if e.run.ID != 0 {
		details["automation_run_id"] = e.run.ID
	}
	if details["workflow_key"] == nil {
		details["workflow_key"] = e.wfRun.WorkflowKey
	}
	_, _ = appendBotAuditEvent(e.ctx, e.s.q, e.bot, eventType, BotAssetActorBot,
		BotAssetSourceAutomationFeedback, fmt.Sprintf("workflow_run:%d", e.wfRun.ID), nil,
		"workflow", key, 0, outcome, reason, details)
}

// runSpec executes one workflow namespace until it succeeds, fails or pauses.
func (e *wfExec) runSpec(spec *BotWorkflowSpec, prefix string, input map[string]any) (string, error) {
	if e.nsInputs == nil {
		e.nsInputs = map[string]map[string]any{}
	}
	e.nsInputs[prefix] = input
	// Materialize pending checkpoints for every step up front so run queries
	// expose the full workflow shape before execution reaches later steps.
	if existing, err := e.loadStates(); err == nil {
		for i := range spec.Steps {
			step := &spec.Steps[i]
			key := prefix + step.ID
			if _, ok := existing[key]; !ok {
				_ = e.ensureStepRow(step, key, input)
			}
		}
	}
	maxIter := spec.MaxSteps
	if maxIter <= 0 {
		maxIter = 1000
	}
	if min := len(spec.Steps)*8 + 32; maxIter < min {
		maxIter = min
	}
	waitingStatus := BotWorkflowStatusWaiting
	for iter := 0; iter < maxIter; iter++ {
		states, err := e.loadStates()
		if err != nil {
			return BotWorkflowStatusFailed, err
		}
		progressed := false
		hasWaiting := false
		for i := range spec.Steps {
			step := &spec.Steps[i]
			key := prefix + step.ID
			st, exists := states[key]
			if !exists {
				st = e.ensureStepRow(step, key, input)
				states[key] = st
			}
			switch st.record.Status {
			case BotWorkflowStepStatusSuccess, BotWorkflowStepStatusSkipped:
				continue
			case BotWorkflowStepStatusFailed:
				if boolDetail(st.details, "handled") || boolDetail(st.details, "continue_on_error") {
					continue
				}
				return BotWorkflowStatusFailed, fmt.Errorf("%w: step %q failed: %s", ErrBotWorkflowStepFailed, key, st.record.Error)
			case BotWorkflowStepStatusBlocked:
				return BotWorkflowStatusBlocked, fmt.Errorf("%w: step %q blocked: %s", ErrBotAutomationCapabilityDenied, key, st.record.Error)
			}
			ready, depFailed := e.depsSatisfied(step, prefix, states)
			if depFailed {
				return BotWorkflowStatusFailed, fmt.Errorf("%w: step %q depends on a failed step", ErrBotWorkflowStepFailed, key)
			}
			if !ready {
				continue
			}
			// Evaluate `when` once before the first attempt.
			if st.record.Status == BotWorkflowStepStatusPending && st.record.Attempt == 0 && strings.TrimSpace(step.When) != "" {
				ok, cerr := renderBotWorkflowCondition(step.When, e.renderCtx(prefix, input, states, nil))
				if cerr != nil {
					st.record.Status = BotWorkflowStepStatusFailed
					st.record.Error = cerr.Error()
					st.record.Hint = "invalid step condition"
					st.record.FinishedAt = sql.NullTime{Time: e.now(), Valid: true}
					_ = e.saveStep(st)
					e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeDenied, cerr.Error(), key, map[string]any{"status": "failed", "error": cerr.Error()})
					return BotWorkflowStatusFailed, fmt.Errorf("%w: step %q when: %v", ErrBotWorkflowStepFailed, key, cerr)
				}
				if !ok {
					st.record.Status = BotWorkflowStepStatusSkipped
					st.record.FinishedAt = sql.NullTime{Time: e.now(), Valid: true}
					st.details["reason"] = "condition_false"
					_ = e.saveStep(st)
					e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeAllowed, "condition_false", key, map[string]any{"status": "skipped"})
					progressed = true
					break
				}
			}
			phase := stringDetail(st.details, "phase")
			nestedWait := st.record.Status == BotWorkflowStepStatusWaiting &&
				(phase == "sub_workflow" || phase == "skill_wait")
			if st.record.Status == BotWorkflowStepStatusWaiting && !nestedWait {
				if !e.canWake(st) {
					hasWaiting = true
					continue
				}
			}
			if st.record.Status == BotWorkflowStepStatusWaitRetry {
				if !e.canRetry(st) {
					hasWaiting = true
					waitingStatus = BotWorkflowStatusWaitingRetry
					continue
				}
			}
			now := e.now()
			// Wait steps pause before doing any work.
			if step.Type == BotWorkflowStepTypeWait {
				if st.record.Status == BotWorkflowStepStatusPending {
					w := step.Wait
					if w == nil {
						w = &BotWorkflowWait{Seconds: 0}
					}
					wakeAt := w.wakeTime(now)
					token := newBotWorkflowResumeToken()
					st.record.Status = BotWorkflowStepStatusWaiting
					st.record.WakeAt = sql.NullTime{}
					if !wakeAt.IsZero() {
						st.record.WakeAt = sql.NullTime{Time: wakeAt, Valid: true}
					}
					st.record.ResumeToken = token
					st.record.StartedAt = sql.NullTime{Time: now, Valid: true}
					st.details["phase"] = "wait"
					if w.Event != "" {
						st.details["wait_event"] = w.Event
					}
					if w.RequireToken {
						st.details["wait_require_token"] = true
					}
					if err := e.saveStep(st); err != nil {
						return BotWorkflowStatusFailed, err
					}
					if err := e.markWaiting(BotWorkflowStatusWaiting, key, wakeAt, token); err != nil {
						return BotWorkflowStatusFailed, err
					}
					waitDetails := map[string]any{"event": w.Event}
					if !wakeAt.IsZero() {
						waitDetails["wake_at"] = wakeAt.UTC().Format(time.RFC3339Nano)
					}
					e.audit(BotAuditEventWorkflowWait, BotAuditOutcomePending, "waiting", key, waitDetails)
					return BotWorkflowStatusWaiting, nil
				}
				// Resuming the wait step: complete it.
				payload := any(map[string]any{"event": e.resume.Event})
				if len(e.resume.Payload) > 0 {
					payload = e.resume.Payload
				}
				st.record.Status = BotWorkflowStepStatusSuccess
				st.record.WakeAt = sql.NullTime{}
				st.record.ResumeToken = ""
				st.record.FinishedAt = sql.NullTime{Time: now, Valid: true}
				st.details["phase"] = "waited"
				st.output = payload
				wctx := e.renderCtx(prefix, input, states, payload)
				if strings.TrimSpace(step.Output) != "" {
					st.output = renderBotWorkflowTemplateValue(step.Output, wctx)
					wctx = e.renderCtx(prefix, input, states, st.output)
				}
				if len(step.Outputs) > 0 {
					if st.outputs == nil {
						st.outputs = map[string]any{}
					}
					for k, v := range step.Outputs {
						st.outputs[k] = renderBotWorkflowTemplateValue(v, wctx)
					}
				}
				if err := e.saveStep(st); err != nil {
					return BotWorkflowStatusFailed, err
				}
				e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeAllowed, "", key, map[string]any{"status": "success", "waited": true})
				if err := e.handleSuccessRouting(step, prefix, spec, states); err != nil {
					return BotWorkflowStatusFailed, err
				}
				progressed = true
				break
			}

			// Pre-action wait (a wait attached to an action step).
			if st.record.Status == BotWorkflowStepStatusPending && st.record.Attempt == 0 &&
				step.Wait != nil && !step.Wait.IsZero() && !boolDetail(st.details, "pre_wait_done") {
				wakeAt := step.Wait.wakeTime(now)
				token := newBotWorkflowResumeToken()
				st.record.Status = BotWorkflowStepStatusWaiting
				st.record.WakeAt = sql.NullTime{}
				if !wakeAt.IsZero() {
					st.record.WakeAt = sql.NullTime{Time: wakeAt, Valid: true}
				}
				st.record.ResumeToken = token
				st.record.StartedAt = sql.NullTime{Time: now, Valid: true}
				st.details["phase"] = "pre_wait"
				if step.Wait.Event != "" {
					st.details["wait_event"] = step.Wait.Event
				}
				if step.Wait.RequireToken {
					st.details["wait_require_token"] = true
				}
				if err := e.saveStep(st); err != nil {
					return BotWorkflowStatusFailed, err
				}
				if err := e.markWaiting(BotWorkflowStatusWaiting, key, wakeAt, token); err != nil {
					return BotWorkflowStatusFailed, err
				}
				preDetails := map[string]any{}
				if !wakeAt.IsZero() {
					preDetails["wake_at"] = wakeAt.UTC().Format(time.RFC3339Nano)
				}
				e.audit(BotAuditEventWorkflowWait, BotAuditOutcomePending, "pre_wait", key, preDetails)
				return BotWorkflowStatusWaiting, nil
			}
			if st.record.Status == BotWorkflowStepStatusWaiting && phase == "pre_wait" {
				st.details["pre_wait_done"] = true
				st.details["phase"] = ""
				st.record.WakeAt = sql.NullTime{}
				st.record.ResumeToken = ""
			}

			attempt := st.record.Attempt
			switch st.record.Status {
			case BotWorkflowStepStatusWaitRetry:
				attempt++
			case BotWorkflowStepStatusPending:
				attempt = 1
			case BotWorkflowStepStatusRunning:
				if attempt == 0 {
					attempt = 1
				}
			case BotWorkflowStepStatusWaiting:
				if nestedWait {
					if attempt == 0 {
						attempt = 1
					}
				} else if attempt == 0 {
					attempt = 1
				}
			}
			st.record.Status = BotWorkflowStepStatusRunning
			st.record.Attempt = attempt
			st.record.MaxAttempts = maxAttemptsForStep(step)
			st.record.Error = ""
			st.record.Hint = ""
			st.record.NextAttemptAt = sql.NullTime{}
			st.record.WakeAt = sql.NullTime{}
			st.record.ResumeToken = ""
			if !st.record.StartedAt.Valid {
				st.record.StartedAt = sql.NullTime{Time: now, Valid: true}
			}
			st.details["attempt"] = attempt
			delete(st.details, "handled")
			if err := e.saveStep(st); err != nil {
				return BotWorkflowStatusFailed, err
			}

			res, execErr := e.executeStepBody(step, key, prefix, spec, input, states)
			if execErr == nil && res.waiting {
				st.record.Status = BotWorkflowStepStatusWaiting
				if res.details != nil {
					for k, v := range res.details {
						st.details[k] = v
					}
				}
				if st.details["phase"] == "" {
					st.details["phase"] = "sub_workflow"
				}
				st.record.WakeAt = e.wfRun.WakeAt
				st.record.ResumeToken = e.wfRun.ResumeToken
				if err := e.saveStep(st); err != nil {
					return BotWorkflowStatusFailed, err
				}
				return BotWorkflowStatusWaiting, nil
			}
			if execErr != nil {
				blocked := errors.Is(execErr, ErrBotAutomationCapabilityDenied) || errors.Is(execErr, ErrBotWorkflowStepBlocked)
				hint := hintForWorkflowError(execErr)
				if blocked {
					st.record.Status = BotWorkflowStepStatusBlocked
					st.record.Error = execErr.Error()
					st.record.Hint = hint
					st.record.FinishedAt = sql.NullTime{Time: now, Valid: true}
					st.details["attempt"] = attempt
					if err := e.saveStep(st); err != nil {
						return BotWorkflowStatusFailed, err
					}
					e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeDenied, execErr.Error(), key, map[string]any{
						"status": "blocked", "attempt": attempt, "error": execErr.Error(),
					})
					return BotWorkflowStatusBlocked, errors.Join(ErrBotAutomationCapabilityDenied, execErr)
				}
				if attempt < maxAttemptsForStep(step) && !errors.Is(execErr, ErrBotAutomationApprovalPending) {
					var delay time.Duration
					if step.Retry != nil {
						delay = step.Retry.delay(int(attempt))
					}
					next := now.Add(delay)
					token := newBotWorkflowResumeToken()
					st.record.Status = BotWorkflowStepStatusWaitRetry
					st.record.Error = execErr.Error()
					st.record.Hint = hint
					st.record.NextAttemptAt = sql.NullTime{Time: next, Valid: true}
					st.record.WakeAt = sql.NullTime{Time: next, Valid: true}
					st.record.ResumeToken = token
					st.details["attempt"] = attempt
					st.details["max_attempts"] = maxAttemptsForStep(step)
					st.details["retry_delay_ms"] = delay.Milliseconds()
					if err := e.saveStep(st); err != nil {
						return BotWorkflowStatusFailed, err
					}
					if err := e.markWaiting(BotWorkflowStatusWaitingRetry, key, next, token); err != nil {
						return BotWorkflowStatusFailed, err
					}
					e.audit(BotAuditEventWorkflowRetry, BotAuditOutcomePending, execErr.Error(), key, map[string]any{
						"attempt": attempt, "max_attempts": maxAttemptsForStep(step),
						"next_attempt_at": next.UTC().Format(time.RFC3339Nano), "retry_delay_ms": delay.Milliseconds(),
					})
					return BotWorkflowStatusWaiting, nil
				}
				if step.OnFailure != "" {
					st.record.Status = BotWorkflowStepStatusFailed
					st.record.Error = execErr.Error()
					st.record.Hint = hint
					st.record.FinishedAt = sql.NullTime{Time: now, Valid: true}
					st.details["attempt"] = attempt
					st.details["handled"] = true
					if err := e.saveStep(st); err != nil {
						return BotWorkflowStatusFailed, err
					}
					e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeDenied, execErr.Error(), key, map[string]any{
						"status": "failed", "routed_to": step.OnFailure, "attempt": attempt,
					})
					if err := e.routeBranch(step.OnFailure, prefix, spec, states); err != nil {
						return BotWorkflowStatusFailed, err
					}
					progressed = true
					break
				}
				if step.ContinueOnError {
					st.record.Status = BotWorkflowStepStatusFailed
					st.record.Error = execErr.Error()
					st.record.Hint = hint
					st.record.FinishedAt = sql.NullTime{Time: now, Valid: true}
					st.details["attempt"] = attempt
					st.details["continue_on_error"] = true
					if err := e.saveStep(st); err != nil {
						return BotWorkflowStatusFailed, err
					}
					e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeDenied, execErr.Error(), key, map[string]any{
						"status": "failed", "continue_on_error": true, "attempt": attempt,
					})
					progressed = true
					break
				}
				st.record.Status = BotWorkflowStepStatusFailed
				st.record.Error = execErr.Error()
				st.record.Hint = hint
				st.record.FinishedAt = sql.NullTime{Time: now, Valid: true}
				st.details["attempt"] = attempt
				if err := e.saveStep(st); err != nil {
					return BotWorkflowStatusFailed, err
				}
				e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeDenied, execErr.Error(), key, map[string]any{
					"status": "failed", "attempt": attempt, "error": execErr.Error(),
				})
				wrap := fmt.Errorf("%w: step %q failed after %d attempt(s): %v", ErrBotWorkflowStepFailed, key, attempt, execErr)
				return BotWorkflowStatusFailed, wrap
			}

			// Success.
			st.record.Status = BotWorkflowStepStatusSuccess
			st.record.Attempt = attempt
			st.record.Error = ""
			st.record.Hint = ""
			st.record.NextAttemptAt = sql.NullTime{}
			st.record.WakeAt = sql.NullTime{}
			st.record.ResumeToken = ""
			st.record.FinishedAt = sql.NullTime{Time: now, Valid: true}
			st.output = res.output
			st.outputs = res.outputs
			if res.details != nil {
				for k, v := range res.details {
					st.details[k] = v
				}
			}
			st.details["phase"] = "completed"
			if err := e.saveStep(st); err != nil {
				return BotWorkflowStatusFailed, err
			}
			e.audit(BotAuditEventWorkflowStep, BotAuditOutcomeAllowed, "", key, map[string]any{
				"status": "success", "attempt": attempt, "step_type": step.Type,
			})
			if err := e.handleSuccessRouting(step, prefix, spec, states); err != nil {
				return BotWorkflowStatusFailed, err
			}
			progressed = true
			break
		}
		if progressed {
			continue
		}
		if hasWaiting {
			return waitingStatus, nil
		}
		// No runnable steps: check whether every step is terminal.
		allTerminal := true
		for i := range spec.Steps {
			key := prefix + spec.Steps[i].ID
			st := states[key]
			if st == nil {
				allTerminal = false
				break
			}
			switch st.record.Status {
			case BotWorkflowStepStatusSuccess, BotWorkflowStepStatusSkipped:
			case BotWorkflowStepStatusFailed:
				if boolDetail(st.details, "handled") || boolDetail(st.details, "continue_on_error") {
					continue
				}
				allTerminal = false
			default:
				allTerminal = false
			}
		}
		if allTerminal {
			return BotWorkflowStatusSuccess, nil
		}
		return BotWorkflowStatusFailed, fmt.Errorf("%w: workflow made no progress (possible unsatisfied dependency)", ErrBotWorkflowStepFailed)
	}
	return BotWorkflowStatusFailed, fmt.Errorf("%w: workflow exceeded max step iterations", ErrBotWorkflowStepFailed)
}

func (e *wfExec) handleSuccessRouting(step *BotWorkflowStep, prefix string, spec *BotWorkflowSpec, states map[string]*wfStepRuntime) error {
	target := ""
	ctx := e.renderCtx(prefix, e.namespaceInput(prefix), states, nil)
	for _, br := range step.Branches {
		ok, err := renderBotWorkflowCondition(br.When, ctx)
		if err != nil {
			return fmt.Errorf("%w: step %q branch condition: %v", ErrBotWorkflowStepFailed, step.ID, err)
		}
		if ok {
			target = br.Next
			break
		}
	}
	if target == "" && step.OnSuccess != "" {
		target = step.OnSuccess
	}
	if target == "" {
		return nil
	}
	return e.routeBranch(target, prefix, spec, states)
}

func (e *wfExec) routeBranch(target, prefix string, spec *BotWorkflowSpec, states map[string]*wfStepRuntime) error {
	reachable := map[string]bool{}
	var mark func(id string)
	mark = func(id string) {
		if reachable[id] {
			return
		}
		reachable[id] = true
		for i := range spec.Steps {
			st := &spec.Steps[i]
			if st.Needs == nil {
				continue
			}
			for _, dep := range *st.Needs {
				if dep == id {
					mark(st.ID)
				}
			}
		}
	}
	mark(target)
	now := e.now()
	for i := range spec.Steps {
		stStep := &spec.Steps[i]
		if reachable[stStep.ID] {
			continue
		}
		key := prefix + stStep.ID
		st := states[key]
		if st == nil {
			continue
		}
		switch st.record.Status {
		case BotWorkflowStepStatusPending, BotWorkflowStepStatusWaiting, BotWorkflowStepStatusWaitRetry:
			st.record.Status = BotWorkflowStepStatusSkipped
			st.record.FinishedAt = sql.NullTime{Time: now, Valid: true}
			st.record.WakeAt = sql.NullTime{}
			st.record.NextAttemptAt = sql.NullTime{}
			st.details["reason"] = "branch_not_taken"
			st.details["branched_to"] = target
			if err := e.saveStep(st); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *wfExec) namespaceInput(prefix string) map[string]any {
	if e.nsInputs != nil {
		if in, ok := e.nsInputs[prefix]; ok {
			return in
		}
	}
	return e.input
}

// executeStepBody runs the actual work for one step attempt.
func (e *wfExec) executeStepBody(step *BotWorkflowStep, key, prefix string, spec *BotWorkflowSpec, input map[string]any, states map[string]*wfStepRuntime) (wfStepExecResult, error) {
	ctx := e.renderCtx(prefix, input, states, nil)
	var res wfStepExecResult
	var err error
	switch step.Type {
	case BotWorkflowStepTypeInstruction:
		tmpl := step.Instruction
		if tmpl == "" {
			tmpl = step.Prompt
		}
		rendered := renderBotWorkflowTemplateString(tmpl, ctx)
		res.output = rendered
		res.details = map[string]any{"instruction_bytes": len(rendered)}
	case BotWorkflowStepTypeTool:
		tool := renderBotWorkflowTemplateString(step.Tool, ctx)
		op := renderBotWorkflowTemplateString(step.Operation, ctx)
		stepInput := renderBotWorkflowTemplateMap(step.Input, ctx)
		out, details, terr := e.invokeTool(key, tool, op, stepInput, step)
		if terr != nil {
			return res, terr
		}
		res.output = out
		res.details = details
	case BotWorkflowStepTypeSubWorkflow:
		childSpec := step.SubWorkflow
		if childSpec == nil {
			return res, fmt.Errorf("%w: step %q has no sub_workflow", ErrBotWorkflowStepFailed, key)
		}
		renderedInput := renderBotWorkflowTemplateMap(step.Input, ctx)
		childInputRaw := make(map[string]any, len(input)+len(renderedInput))
		for k, v := range input {
			childInputRaw[k] = v
		}
		for k, v := range renderedInput {
			childInputRaw[k] = v
		}
		childInput, mergeErr := mergeBotWorkflowInputs(childSpec.Inputs, childInputRaw)
		if mergeErr != nil {
			return res, mergeErr
		}
		childPrefix := key + "."
		e.resetNestedFailedSteps(childPrefix)
		status, runErr := e.runSpec(childSpec, childPrefix, childInput)
		if runErr == nil && (status == BotWorkflowStatusWaiting || status == BotWorkflowStatusWaitingRetry) {
			res.waiting = true
			res.details = map[string]any{"phase": "sub_workflow"}
			return res, nil
		}
		if runErr != nil {
			return res, runErr
		}
		childStates, lerr := e.loadStates()
		if lerr != nil {
			return res, lerr
		}
		outs, output, _ := e.collectOutputs(childSpec, childPrefix, childInput, childStates)
		res.output = output
		res.outputs = outs
		res.details = map[string]any{"sub_workflow_steps": len(childSpec.Steps)}
	case BotWorkflowStepTypeAction:
		if step.Action == nil {
			return res, fmt.Errorf("%w: step %q has no action", ErrBotWorkflowStepFailed, key)
		}
		if step.Action.Type == BotAutomationActionCallSkill {
			return e.executeNestedSkillStep(ctx, step, key, prefix, input, states)
		}
		renderedSpec := renderBotActionSpecForWorkflow(*step.Action, ctx)
		stepIn := e.trigger
		idem := strings.TrimSpace(step.IdempotencyKey)
		if idem == "" {
			idem = fmt.Sprintf("workflow:%d:%s", e.wfRun.ID, key)
		}
		stepIn.IdempotencyKey = idem
		actionRes, aerr := e.s.executeAutomationAction(e.ctx, e.auto, e.owner, e.bot, e.projectID, e.run, renderedSpec, stepIn, 0)
		if aerr != nil {
			return res, aerr
		}
		if actionRes.Task != nil {
			e.wfRun.SessionID = sql.NullInt64{Int64: actionRes.Task.ID, Valid: true}
		}
		res.output = actionRes.Details
		res.details = actionRes.Details
	default:
		return res, fmt.Errorf("%w: unsupported step type %q", ErrBotWorkflowStepFailed, step.Type)
	}
	if err == nil {
		res = e.finalizeStepOutputs(step, prefix, input, states, res)
	}
	return res, err
}

func (e *wfExec) finalizeStepOutputs(step *BotWorkflowStep, prefix string, input map[string]any, states map[string]*wfStepRuntime, res wfStepExecResult) wfStepExecResult {
	if res.waiting {
		return res
	}
	ctx := e.renderCtx(prefix, input, states, res.output)
	if strings.TrimSpace(step.Output) != "" {
		res.output = renderBotWorkflowTemplateValue(step.Output, ctx)
		ctx = e.renderCtx(prefix, input, states, res.output)
	}
	if len(step.Outputs) > 0 {
		if res.outputs == nil {
			res.outputs = map[string]any{}
		}
		for k, v := range step.Outputs {
			res.outputs[k] = renderBotWorkflowTemplateValue(v, ctx)
		}
	}
	return res
}

func renderBotActionSpecForWorkflow(spec BotActionSpec, ctx *botWorkflowRenderContext) BotActionSpec {
	out := spec
	out.Title = renderBotWorkflowTemplateString(spec.Title, ctx)
	out.Description = renderBotWorkflowTemplateString(spec.Description, ctx)
	out.Prompt = renderBotWorkflowTemplateString(spec.Prompt, ctx)
	out.Message = renderBotWorkflowTemplateString(spec.Message, ctx)
	out.Content = renderBotWorkflowTemplateString(spec.Content, ctx)
	out.Summary = renderBotWorkflowTemplateString(spec.Summary, ctx)
	out.SkillKey = renderBotWorkflowTemplateString(spec.SkillKey, ctx)
	out.Connector = renderBotWorkflowTemplateString(spec.Connector, ctx)
	out.Operation = renderBotWorkflowTemplateString(spec.Operation, ctx)
	out.AssetKey = renderBotWorkflowTemplateString(spec.AssetKey, ctx)
	if spec.Input != nil {
		out.Input = renderBotWorkflowTemplateMap(spec.Input, ctx)
	}
	if spec.Metadata != nil {
		out.Metadata = renderBotWorkflowTemplateMap(spec.Metadata, ctx)
	}
	return out
}

func (e *wfExec) executeNestedSkillStep(ctx *botWorkflowRenderContext, step *BotWorkflowStep, key, prefix string, input map[string]any, states map[string]*wfStepRuntime) (wfStepExecResult, error) {
	var res wfStepExecResult
	skillKey := strings.TrimSpace(renderBotWorkflowTemplateString(step.Action.SkillKey, ctx))
	if skillKey == "" {
		skillKey = strings.TrimSpace(step.SkillKey)
	}
	stepInput := renderBotWorkflowTemplateMap(step.Action.Input, ctx)
	if stepInput == nil && len(step.Input) > 0 {
		stepInput = renderBotWorkflowTemplateMap(step.Input, ctx)
	}
	sourceType, _ := e.provenance()
	asset, version, auditID, err := e.s.authorizeAutomationSkillForRun(e.ctx, e.auto, e.owner, e.bot, e.projectID, e.run,
		skillKey, stepInput, fmt.Sprintf("automation_run:%d:step:%s", e.run.ID, key), sourceType)
	if err != nil {
		return res, err
	}
	skillSpec, structured, perr := parseBotSkillWorkflow(asset.Content)
	if perr != nil {
		return res, fmt.Errorf("%w: skill %q: %v", ErrBotWorkflowStepFailed, skillKey, perr)
	}
	mergedInput, merr := mergeBotWorkflowInputs(skillSpec.Inputs, stepInput)
	if merr != nil {
		return res, fmt.Errorf("%w: skill %q: %v", ErrBotWorkflowStepFailed, skillKey, merr)
	}
	if err := e.pushSkill(skillKey); err != nil {
		return res, err
	}
	defer e.popSkill()
	childPrefix := key + "."
	e.resetNestedFailedSteps(childPrefix)
	status, runErr := e.runSpec(&skillSpec, childPrefix, mergedInput)
	if runErr == nil && (status == BotWorkflowStatusWaiting || status == BotWorkflowStatusWaitingRetry) {
		res.waiting = true
		res.details = map[string]any{"phase": "skill_wait", "skill_key": skillKey}
		return res, nil
	}
	if runErr != nil {
		return res, runErr
	}
	childStates, lerr := e.loadStates()
	if lerr != nil {
		return res, lerr
	}
	outs, output, rendered := e.collectOutputs(&skillSpec, childPrefix, mergedInput, childStates)
	res.output = output
	res.outputs = outs
	res.details = map[string]any{
		"skill_key": skillKey, "skill_version": version, "skill_asset_id": asset.ID,
		"structured_skill": structured, "audit_event_id": auditID,
		"rendered_preview": truncateAutomationText(rendered, 2000),
		"child_steps":      len(skillSpec.Steps),
	}
	return res, nil
}

func (e *wfExec) pushSkill(key string) error {
	if len(e.skillStack) >= 5 {
		return fmt.Errorf("%w: skill call nesting exceeds 5", ErrBotWorkflowStepFailed)
	}
	for _, existing := range e.skillStack {
		if existing == key {
			return fmt.Errorf("%w: skill call cycle detected at %q", ErrBotWorkflowStepFailed, key)
		}
	}
	e.skillStack = append(e.skillStack, key)
	return nil
}

func (e *wfExec) popSkill() {
	if len(e.skillStack) > 0 {
		e.skillStack = e.skillStack[:len(e.skillStack)-1]
	}
}

func (e *wfExec) invokeTool(key, tool, operation string, input map[string]any, step *BotWorkflowStep) (any, map[string]any, error) {
	if tool == "" {
		return nil, nil, fmt.Errorf("%w: step %q tool is required", ErrBotWorkflowStepFailed, key)
	}
	var auditID int64
	if e.s.policy != nil {
		sourceType, _ := e.provenance()
		dec, err := e.s.policy.EvaluateToolCall(e.ctx, BotToolCallRequest{
			Owner: e.owner, BotID: e.bot.ID, ProjectID: e.projectID,
			Tool: tool, Operation: operation, Input: input,
			SourceType: sourceType,
			TriggerRef: fmt.Sprintf("automation_run:%d:step:%s", e.run.ID, key),
			RunID:      e.run.ID, Actor: BotAssetActorBot,
		})
		if err != nil {
			switch {
			case errors.Is(err, ErrBotToolNotGranted), errors.Is(err, ErrBotToolDenied), errors.Is(err, ErrBotToolUntrustedDenied):
				e.s.recordAutomationCapabilityDenied(e.ctx, e.bot, e.run, "tool", tool, err.Error())
				return nil, nil, fmt.Errorf("%w: %v", ErrBotAutomationCapabilityDenied, err)
			default:
				return nil, nil, err
			}
		}
		if dec.RequiresApproval || dec.Status == BotPolicyStatusPendingApproval {
			return nil, nil, fmt.Errorf("%w: approval request %d", ErrBotAutomationApprovalPending, dec.ApprovalRequestID)
		}
		if !dec.Allowed {
			e.s.recordAutomationCapabilityDenied(e.ctx, e.bot, e.run, "tool", tool, dec.Reason)
			return nil, nil, fmt.Errorf("%w: %s", ErrBotAutomationCapabilityDenied, dec.Reason)
		}
		auditID = dec.AuditEventID
	} else if !botToolAllowed(e.bot.Settings, tool, operation) {
		err := fmt.Errorf("%w: tool %q operation %q is not allowed for this bot", ErrBotAutomationCapabilityDenied, tool, operation)
		e.s.recordAutomationCapabilityDenied(e.ctx, e.bot, e.run, "tool", tool, err.Error())
		return nil, nil, err
	}
	idem := strings.TrimSpace(step.IdempotencyKey)
	if idem == "" {
		idem = fmt.Sprintf("workflow:%d:%s", e.wfRun.ID, key)
	}
	details := map[string]any{
		"tool": tool, "operation": operation, "idempotency_key": idem,
	}
	if auditID > 0 {
		details["audit_event_id"] = auditID
	}
	if e.s.toolInvoker != nil {
		res, err := e.s.toolInvoker.InvokeBotWorkflowTool(e.ctx, BotWorkflowToolInvocation{
			Owner: e.owner, BotID: e.bot.ID, ProjectID: e.projectID,
			Tool: tool, Operation: operation, Input: input,
			IdempotencyKey: idem,
			TriggerRef:     fmt.Sprintf("automation_run:%d:step:%s", e.run.ID, key),
			RunID:          e.run.ID,
		})
		if err != nil {
			return nil, details, err
		}
		for k, v := range res.Details {
			if _, exists := details[k]; !exists {
				details[k] = v
			}
		}
		details["result_trust"] = "untrusted"
		return res.Output, details, nil
	}
	// No external tool executor wired: return a deterministic, policy-authorized
	// result envelope so the workflow step remains observable and resumable.
	output := map[string]any{
		"tool": tool, "operation": operation, "input": input, "status": "allowed",
	}
	details["result_trust"] = "untrusted"
	return output, details, nil
}

// collectOutputs computes workflow/skill outputs from persisted step states.
func (e *wfExec) collectOutputs(spec *BotWorkflowSpec, prefix string, input map[string]any, states map[string]*wfStepRuntime) (map[string]any, any, string) {
	ctx := e.renderCtx(prefix, input, states, nil)
	outputs := map[string]any{}
	if len(spec.Outputs) > 0 {
		for k, v := range spec.Outputs {
			outputs[k] = renderBotWorkflowTemplateValue(v, ctx)
		}
	}
	if len(outputs) == 0 {
		var last *wfStepRuntime
		for i := len(spec.Steps) - 1; i >= 0; i-- {
			st := states[prefix+spec.Steps[i].ID]
			if st == nil {
				continue
			}
			if st.record.Status == BotWorkflowStepStatusSuccess || st.record.Status == BotWorkflowStepStatusSkipped {
				last = st
				break
			}
		}
		if last != nil {
			for k, v := range last.outputs {
				outputs[k] = v
			}
			if _, ok := outputs["output"]; !ok {
				outputs["output"] = last.output
			}
		}
	}
	var output any
	if v, ok := outputs["output"]; ok {
		output = v
	} else if len(outputs) == 1 {
		for _, v := range outputs {
			output = v
		}
	} else {
		output = outputs
	}
	rendered := ""
	switch t := output.(type) {
	case string:
		rendered = t
	default:
		if s, ok := outputs["text"].(string); ok {
			rendered = s
		} else if s, ok := outputs["report"].(string); ok {
			rendered = s
		} else if len(outputs) > 0 {
			if b, err := json.Marshal(outputs); err == nil {
				rendered = string(b)
			}
		} else if output != nil {
			rendered = stringifyAutomationInputValue(output)
		}
	}
	return outputs, output, rendered
}

func hintForWorkflowError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrBotAutomationCapabilityDenied):
		return "capability denied by bot policy"
	case errors.Is(err, ErrBotAutomationSkillNotFound):
		return "skill not found or inactive"
	case errors.Is(err, ErrBotAutomationApprovalPending):
		return "pending owner approval"
	case errors.Is(err, ErrBotWorkflowInvalid):
		return "invalid workflow input or definition"
	default:
		return ""
	}
}

// authorizeAutomationSkillForRun applies the existing capability policy for a
// Skill call (or the explicit allowlist fallback when no policy service is wired).
func (s *BotAutomationService) authorizeAutomationSkillForRun(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	skillKey string,
	input map[string]any,
	triggerRef string,
	sourceType string,
) (*store.BotAsset, int64, int64, error) {
	if triggerRef == "" {
		triggerRef = fmt.Sprintf("automation_run:%d", run.ID)
	}
	if s.policy != nil {
		decision, perr := s.policy.EvaluateSkillCall(ctx, BotSkillCallRequest{
			Owner: owner, BotID: bot.ID, ProjectID: projectID, SkillKey: skillKey,
			Input: input, SourceType: sourceType,
			TriggerRef: triggerRef, RunID: run.ID, Actor: BotAssetActorBot,
		})
		if perr != nil {
			switch {
			case errors.Is(perr, ErrBotSkillNotGranted), errors.Is(perr, ErrBotSkillScopeDenied):
				s.recordAutomationCapabilityDenied(ctx, bot, run, "skill", skillKey, perr.Error())
				return nil, 0, 0, fmt.Errorf("%w: %s", ErrBotAutomationCapabilityDenied, perr.Error())
			case errors.Is(perr, ErrBotSkillNotFound), errors.Is(perr, ErrBotSkillDisabled):
				return nil, 0, 0, fmt.Errorf("%w: %s", ErrBotAutomationSkillNotFound, perr.Error())
			default:
				return nil, 0, 0, perr
			}
		}
		if !decision.Allowed {
			return nil, 0, 0, fmt.Errorf("%w: %s", ErrBotAutomationCapabilityDenied, decision.Reason)
		}
		return decision.Skill, decision.SkillVersion, decision.AuditEventID, nil
	}
	if !botCapabilityAllowed(botAllowedCapabilities(bot.Settings, "allowed_tools"), "skill", skillKey, "") {
		err := fmt.Errorf("%w: skill %q is not allowed for this bot (add skill:%s to allowed_tools)",
			ErrBotAutomationCapabilityDenied, skillKey, skillKey)
		s.recordAutomationCapabilityDenied(ctx, bot, run, "skill", skillKey, err.Error())
		return nil, 0, 0, err
	}
	asset, err := s.q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: BotAssetKindSkill, Key: skillKey,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, 0, fmt.Errorf("%w: %s", ErrBotAutomationSkillNotFound, skillKey)
		}
		return nil, 0, 0, err
	}
	if asset.OwnerType != owner.Type || asset.OwnerID != owner.ID {
		return nil, 0, 0, fmt.Errorf("%w: %s", ErrBotAutomationSkillNotFound, skillKey)
	}
	if asset.Status != "active" {
		return nil, 0, 0, fmt.Errorf("%w: %s is %s", ErrBotAutomationSkillNotFound, skillKey, asset.Status)
	}
	cp := asset
	return &cp, asset.CurrentVersion, 0, nil
}

// createWorkflowRun inserts a workflow run and its initial audit event.
func (s *BotAutomationService) createWorkflowRun(
	ctx context.Context,
	bot store.Bot,
	owner OwnerRef,
	auto store.BotAutomation,
	run store.BotAutomationRun,
	projectID int64,
	spec BotWorkflowSpec,
	input map[string]any,
	workflowKey string,
	state map[string]any,
) (*store.BotWorkflowRun, *wfExec, error) {
	specJSON, err := marshalBotWorkflowSpec(spec)
	if err != nil {
		return nil, nil, err
	}
	inputJSON := "{}"
	if len(input) > 0 {
		if b, err := json.Marshal(input); err == nil {
			inputJSON = string(b)
		}
	}
	stateJSON := "{}"
	if len(state) > 0 {
		if b, err := json.Marshal(state); err == nil {
			stateJSON = string(b)
		}
	}
	var autoID sql.NullInt64
	if auto.ID > 0 {
		autoID = sql.NullInt64{Int64: auto.ID, Valid: true}
	}
	var autoRunID sql.NullInt64
	if run.ID > 0 {
		autoRunID = sql.NullInt64{Int64: run.ID, Valid: true}
	}
	projectNull := sql.NullInt64{}
	if projectID > 0 {
		projectNull = sql.NullInt64{Int64: projectID, Valid: true}
	}
	now := s.now()
	created, err := s.q.CreateBotWorkflowRun(ctx, store.CreateBotWorkflowRunParams{
		AutomationID:    autoID,
		AutomationRunID: autoRunID,
		BotID:           bot.ID,
		OwnerType:       owner.Type,
		OwnerID:         owner.ID,
		ProjectID:       projectNull,
		WorkflowKey:     workflowKey,
		TriggerType:     triggerTypeOrManual(run.TriggerType),
		TriggerRef:      firstNonEmptyWorkflowValue(run.TriggerRef, "workflow"),
		IdempotencyKey:  fmt.Sprintf("automation_run:%d:%s", run.ID, workflowKey),
		Status:          BotWorkflowStatusRunning,
		Input:           inputJSON,
		Outputs:         "{}",
		Spec:            specJSON,
		State:           stateJSON,
		StartedAt:       sql.NullTime{Time: now, Valid: true},
	})
	if err != nil {
		if existing, gerr := s.q.GetBotWorkflowRunByAutomationRun(ctx, run.ID); gerr == nil && existing.WorkflowKey == workflowKey {
			created = existing
		} else {
			return nil, nil, err
		}
	}
	wfRun := &created
	exec := &wfExec{
		s: s, ctx: ctx, owner: owner, bot: bot, auto: auto, run: run,
		projectID: projectID, wfRun: wfRun, rootSpec: &spec, input: input,
		trigger: TriggerBotAutomationInput{
			TriggerType: run.TriggerType, TriggerRef: run.TriggerRef,
			IdempotencyKey: run.IdempotencyKey, EventKind: "workflow",
		},
	}
	exec.audit(BotAuditEventWorkflowStart, BotAuditOutcomeAllowed, "", workflowKey, map[string]any{
		"status": BotWorkflowStatusRunning, "steps": len(spec.Steps), "skill": state["skill_key"],
	})
	return wfRun, exec, nil
}

func triggerTypeOrManual(t string) string {
	if strings.TrimSpace(t) == "" {
		return "manual"
	}
	return t
}

// runWorkflowRoot executes exec.runSpec and finalizes the root run.
func (e *wfExec) runWorkflowRoot() (BotWorkflowRunView, error) {
	if e.trigger.TriggerType == "" {
		e.trigger.TriggerType = triggerTypeOrManual(e.wfRun.TriggerType)
	}
	if e.trigger.TriggerRef == "" {
		e.trigger.TriggerRef = e.wfRun.TriggerRef
	}
	if e.trigger.IdempotencyKey == "" {
		e.trigger.IdempotencyKey = e.wfRun.IdempotencyKey
	}
	if e.trigger.EventKind == "" {
		e.trigger.EventKind = "workflow"
	}
	status, runErr := e.runSpec(e.rootSpec, "", e.input)
	states, _ := e.loadStates()
	switch status {
	case BotWorkflowStatusWaiting, BotWorkflowStatusWaitingRetry:
		if e.wfRun.Status != BotWorkflowStatusWaiting && e.wfRun.Status != BotWorkflowStatusWaitingRetry {
			// A nested wait already marked the run; be defensive.
			_ = e.markWaiting(status, e.wfRun.CurrentStepID, zeroOr(e.wfRun.WakeAt), e.wfRun.ResumeToken)
		}
		_ = e.attachAutomationRunDetails(BotAutomationRunRunning, "", "")
		return buildWorkflowView(*e.wfRun, states), nil
	}
	if runErr != nil {
		wfStatus := BotWorkflowStatusFailed
		finishStatus := BotAutomationRunFailed
		if errors.Is(runErr, ErrBotAutomationCapabilityDenied) || status == BotWorkflowStatusBlocked {
			wfStatus = BotWorkflowStatusBlocked
			finishStatus = BotAutomationRunBlocked
		}
		hint := hintForWorkflowError(runErr)
		_ = e.markRootTerminal(wfStatus, e.wfRun.CurrentStepID, runErr.Error(), hint)
		e.audit(BotAuditEventWorkflowFailed, BotAuditOutcomeDenied, runErr.Error(), e.wfRun.WorkflowKey, map[string]any{
			"status": wfStatus, "error": runErr.Error(), "hint": hint,
		})
		_ = e.attachAutomationRunDetails(finishStatus, runErr.Error(), hint)
		if finishStatus == BotAutomationRunFailed {
			return buildWorkflowView(*e.wfRun, states), fmt.Errorf("workflow %d failed: %w", e.wfRun.ID, runErr)
		}
		return buildWorkflowView(*e.wfRun, states), fmt.Errorf("%w: workflow %d blocked: %v", ErrBotAutomationCapabilityDenied, e.wfRun.ID, runErr)
	}

	// Success: compute outputs and, for Skill workflows, outputs/legacy delivery.
	outs, _, rendered := e.collectOutputs(e.rootSpec, "", e.input, states)
	if len(outs) == 0 {
		outs = map[string]any{}
	}
	if b, err := json.Marshal(outs); err == nil {
		e.wfRun.Outputs = string(b)
	}
	state := decodeWfMap(e.wfRun.State)
	var skillDetails map[string]any
	if isSkillWorkflow(e.wfRun) {
		skillDetails = map[string]any{
			"skill_key":        state["skill_key"],
			"skill_version":    state["skill_version"],
			"structured_skill": state["structured"],
			"rendered":         rendered,
			"outputs":          outs,
		}
		if state["skill_asset_id"] != nil {
			skillDetails["skill_asset_id"] = state["skill_asset_id"]
		}
		state["rendered"] = rendered
		state["outputs"] = outs
		if state["legacy_deliver"] == true && state["legacy_delivered"] != true {
			if strings.TrimSpace(rendered) == "" {
				runErr = fmt.Errorf("%w: skill %q has empty content", ErrBotAutomationInvalidAction, state["skill_key"])
			} else if delivered, derr := e.deliverLegacySkill(rendered); derr != nil {
				runErr = derr
			} else {
				for k, v := range delivered {
					state[k] = v
					skillDetails[k] = v
				}
				state["legacy_delivered"] = true
			}
		}
		if b, err := json.Marshal(state); err == nil {
			e.wfRun.State = string(b)
		}
		if runErr != nil {
			hint := hintForWorkflowError(runErr)
			_ = e.markRootTerminal(BotWorkflowStatusFailed, e.wfRun.CurrentStepID, runErr.Error(), hint)
			e.audit(BotAuditEventWorkflowFailed, BotAuditOutcomeDenied, runErr.Error(), e.wfRun.WorkflowKey, map[string]any{
				"status": BotWorkflowStatusFailed, "error": runErr.Error(),
			})
			_ = e.attachAutomationRunDetails(BotAutomationRunFailed, runErr.Error(), hint)
			return buildWorkflowView(*e.wfRun, states), fmt.Errorf("workflow %d failed: %w", e.wfRun.ID, runErr)
		}
	}
	lastStep := lastSuccessfulStepKey(e.rootSpec, "", states)
	_ = e.markRootTerminal(BotWorkflowStatusSuccess, lastStep, "", "")
	e.audit(BotAuditEventWorkflowComplete, BotAuditOutcomeAllowed, "", e.wfRun.WorkflowKey, map[string]any{
		"status": BotWorkflowStatusSuccess, "outputs": outs,
	})
	_ = e.attachAutomationRunDetails(BotAutomationRunSuccess, "", "", skillDetails)
	return buildWorkflowView(*e.wfRun, states), nil
}

func zeroOr(n sql.NullTime) time.Time {
	if n.Valid {
		return n.Time
	}
	return time.Time{}
}

func isSkillWorkflow(r *store.BotWorkflowRun) bool {
	return strings.HasPrefix(r.WorkflowKey, "skill:") || stringDetail(decodeWfMap(r.State), "kind") == "skill"
}

func lastSuccessfulStepKey(spec *BotWorkflowSpec, prefix string, states map[string]*wfStepRuntime) string {
	for i := len(spec.Steps) - 1; i >= 0; i-- {
		key := prefix + spec.Steps[i].ID
		if st := states[key]; st != nil && st.record.Status == BotWorkflowStepStatusSuccess {
			return key
		}
	}
	return ""
}

func (e *wfExec) provenance() (string, string) {
	return automationTriggerProvenance(e.run, e.trigger)
}

func (e *wfExec) deliverLegacySkill(rendered string) (map[string]any, error) {
	sourceType, sourceRef := e.provenance()
	wsID, queued, queueID, err := e.s.deliverToMainConversation(e.ctx, e.owner, e.bot.ID, rendered, sourceType, sourceRef)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"main_workspace_id": wsID,
		"queued":            queued,
		"message_bytes":     len(rendered),
	}
	if queueID > 0 {
		out["queue_id"] = queueID
	}
	return out, nil
}

// attachAutomationRunDetails persists workflow progress/details on the linked
// automation run, finishing it when status is terminal.
func (e *wfExec) attachAutomationRunDetails(runStatus, errMsg, hint string, extra ...map[string]any) error {
	if e.fromTrigger {
		return nil
	}
	if e.s == nil || e.s.q == nil || !e.wfRun.AutomationRunID.Valid {
		return nil
	}
	ar, err := e.s.q.GetBotAutomationRun(e.ctx, e.wfRun.AutomationRunID.Int64)
	if err != nil {
		return nil
	}
	details := decodeWfMap(ar.Details)
	prevActionType, _ := details["action_type"].(string)
	details["action_type"] = firstNonEmptyWorkflowValue(prevActionType, BotAutomationActionWorkflow)
	details["project_id"] = e.projectID
	states, _ := e.loadStepsSafe()
	details["workflow_run_id"] = e.wfRun.ID
	details["workflow_key"] = e.wfRun.WorkflowKey
	details["workflow_status"] = e.wfRun.Status
	details["workflow_current_step"] = e.wfRun.CurrentStepID
	if e.wfRun.WakeAt.Valid {
		details["workflow_wake_at"] = e.wfRun.WakeAt.Time.UTC().Format(time.RFC3339Nano)
	}
	details["workflow_steps"] = workflowStepSummaries(states)
	if outs := decodeWfMap(e.wfRun.Outputs); len(outs) > 0 {
		details["workflow_outputs"] = outs
	}
	state := decodeWfMap(e.wfRun.State)
	if isSkillWorkflow(e.wfRun) {
		details["skill_key"] = state["skill_key"]
		details["skill_version"] = state["skill_version"]
		details["structured_skill"] = state["structured"]
		if state["skill_asset_id"] != nil {
			details["skill_asset_id"] = state["skill_asset_id"]
		}
		if state["audit_event_id"] != nil {
			details["audit_event_id"] = state["audit_event_id"]
		}
		if v, ok := state["rendered"].(string); ok && v != "" {
			details["message_preview"] = truncateAutomationText(v, 2000)
		}
		if v, ok := state["main_workspace_id"]; ok {
			details["main_workspace_id"] = v
		}
		if v, ok := state["queued"]; ok {
			details["queued"] = v
		}
		if v, ok := state["message_bytes"]; ok {
			details["message_bytes"] = v
		}
		if v, ok := state["queue_id"]; ok {
			details["queue_id"] = v
		}
		if outs := decodeWfMap(e.wfRun.Outputs); len(outs) > 0 {
			details["outputs"] = outs
		}
	} else {
		for i := len(states) - 1; i >= 0; i-- {
			st := states[i]
			if st == nil || st.details == nil {
				continue
			}
			if key, ok := st.details["skill_key"].(string); ok && key != "" {
				details["skill_key"] = key
				if v, ok := st.details["skill_version"]; ok {
					details["skill_version"] = v
				}
				if v, ok := st.details["audit_event_id"]; ok {
					details["skill_audit_event_id"] = v
				}
				if len(st.outputs) > 0 {
					details["skill_outputs"] = st.outputs
				}
				break
			}
		}
	}
	for _, m := range extra {
		for k, v := range m {
			details[k] = v
		}
	}
	detailsJSON, err := json.Marshal(details)
	if err != nil {
		detailsJSON = []byte(ar.Details)
	}
	if runStatus == BotAutomationRunRunning {
		details["workflow_status"] = e.wfRun.Status
		if b, err := json.Marshal(details); err == nil {
			detailsJSON = b
		}
		_, _ = e.s.q.UpdateBotAutomationRun(e.ctx, store.UpdateBotAutomationRunParams{
			Status:     BotAutomationRunRunning,
			ProjectID:  ar.ProjectID,
			SessionID:  ar.SessionID,
			Error:      ar.Error,
			Hint:       ar.Hint,
			CostUsd:    ar.CostUsd,
			SourceRef:  ar.SourceRef,
			Details:    string(detailsJSON),
			FinishedAt: sql.NullTime{},
			ID:         ar.ID,
		})
		return nil
	}
	taskID := ar.SessionID
	if e.wfRun.SessionID.Valid {
		taskID = e.wfRun.SessionID
	}
	updated, ferr := e.s.finishAutomationRun(e.ctx, ar, runStatus, ar.ProjectID, taskID,
		errMsg, hint, automationUsageFromRun(ar), ar.SourceRef, details)
	if ferr != nil {
		return ferr
	}
	if auto, aerr := e.s.q.GetBotAutomation(e.ctx, ar.AutomationID); aerr == nil {
		e.s.recordRunTimes(e.ctx, auto, ar.TriggerType, e.s.now())
		if runStatus == BotAutomationRunBlocked {
			e.s.publishBlockedEvent(auto, updated, hint)
		}
	}
	return nil
}

func (e *wfExec) loadStepsSafe() ([]*wfStepRuntime, error) {
	rows, err := e.s.q.ListBotWorkflowSteps(e.ctx, e.wfRun.ID)
	if err != nil {
		return nil, err
	}
	out := make([]*wfStepRuntime, 0, len(rows))
	for _, row := range rows {
		out = append(out, stepStateFromRecord(row))
	}
	return out, nil
}

func workflowStepSummaries(states []*wfStepRuntime) []map[string]any {
	out := make([]map[string]any, 0, len(states))
	for _, st := range states {
		item := map[string]any{
			"step_id": st.record.StepID,
			"name":    st.record.Name,
			"status":  st.record.Status,
			"attempt": st.record.Attempt,
		}
		if st.record.Error != "" {
			item["error"] = st.record.Error
		}
		if st.output != nil {
			item["output"] = st.output
		}
		if len(st.outputs) > 0 {
			item["outputs"] = st.outputs
		}
		if st.record.Hint != "" {
			item["hint"] = st.record.Hint
		}
		if st.record.WakeAt.Valid {
			item["wake_at"] = st.record.WakeAt.Time.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, item)
	}
	return out
}

func buildWorkflowView(run store.BotWorkflowRun, states map[string]*wfStepRuntime) BotWorkflowRunView {
	keys := make([]string, 0, len(states))
	for k := range states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	steps := make([]BotWorkflowStepState, 0, len(keys))
	for _, k := range keys {
		steps = append(steps, stepStateToView(states[k]))
	}
	return BotWorkflowRunView{Run: run, Steps: steps}
}

// ---------------------------------------------------------------------------
// Top-level automation actions: workflow and call_skill
// ---------------------------------------------------------------------------

func (s *BotAutomationService) executeWorkflowAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (botAutomationActionResult, error) {
	wfSpec := BotWorkflowSpec{
		Key:      spec.Key,
		Name:     firstNonEmptyWorkflowValue(spec.Title, auto.Name),
		Steps:    spec.Steps,
		Inputs:   spec.Inputs,
		Outputs:  spec.Outputs,
		Retry:    spec.Retry,
		MaxSteps: spec.MaxSteps,
	}
	if err := normalizeBotWorkflowSpec(&wfSpec, 0); err != nil {
		return botAutomationActionResult{}, fmt.Errorf("%w: %v", ErrBotAutomationInvalidAction, err)
	}
	baseCtx := &botWorkflowRenderContext{auto: auto, in: in, input: spec.Input}
	input := renderBotWorkflowTemplateMap(spec.Input, baseCtx)
	if input == nil {
		input = map[string]any{}
	}
	if len(wfSpec.Inputs) > 0 {
		merged, err := mergeBotWorkflowInputs(wfSpec.Inputs, input)
		if err != nil {
			return botAutomationActionResult{}, fmt.Errorf("%w: %v", ErrBotAutomationInvalidAction, err)
		}
		input = merged
	}
	workflowKey := firstNonEmptyWorkflowValue(wfSpec.Key, fmt.Sprintf("automation:%d", auto.ID))
	state := map[string]any{"kind": "workflow"}
	_, exec, err := s.createWorkflowRun(ctx, bot, owner, auto, run, projectID, wfSpec, input, workflowKey, state)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	exec.trigger = in
	exec.fromTrigger = true
	view, err := exec.runWorkflowRoot()
	details := workflowDetailsFromView(view)
	if err != nil {
		return botAutomationActionResult{Details: details}, err
	}
	waiting := view.Run.Status == BotWorkflowStatusWaiting || view.Run.Status == BotWorkflowStatusWaitingRetry
	viewRun := view.Run
	res := botAutomationActionResult{Details: details, Waiting: waiting, WorkflowRun: &viewRun}
	if view.Run.SessionID.Valid {
		if task, terr := s.q.GetSession(ctx, view.Run.SessionID.Int64); terr == nil {
			cp := task
			res.Task = &cp
		}
	}
	return res, nil
}

func workflowDetailsFromView(view BotWorkflowRunView) map[string]any {
	details := map[string]any{
		"action_type":           "workflow",
		"workflow_run_id":       view.Run.ID,
		"workflow_key":          view.Run.WorkflowKey,
		"workflow_status":       view.Run.Status,
		"workflow_current_step": view.Run.CurrentStepID,
		"workflow_steps":        view.Steps,
	}
	if view.Run.WakeAt.Valid {
		details["workflow_wake_at"] = view.Run.WakeAt.Time.UTC().Format(time.RFC3339Nano)
	}
	if view.Run.ResumeToken != "" {
		details["workflow_resume_token"] = view.Run.ResumeToken
	}
	if outs := decodeWfMap(view.Run.Outputs); len(outs) > 0 {
		details["workflow_outputs"] = outs
	}
	if view.Run.Error != "" {
		details["workflow_error"] = view.Run.Error
	}
	if view.Run.Hint != "" {
		details["workflow_hint"] = view.Run.Hint
	}
	return details
}

// executeCallSkillAction authorizes a Skill and executes its structured steps
// (or its rendered instruction for legacy plain-text skills) in a persisted
// workflow context instead of only delivering rendered text to main chat.
func (s *BotAutomationService) executeCallSkillAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (botAutomationActionResult, error) {
	baseCtx := &botWorkflowRenderContext{auto: auto, in: in, input: spec.Input}
	input := renderBotWorkflowTemplateMap(spec.Input, baseCtx)
	if input == nil {
		input = map[string]any{}
	}
	sourceType, _ := automationTriggerProvenance(run, in)
	asset, version, auditID, err := s.authorizeAutomationSkillForRun(ctx, auto, owner, bot, run.ProjectID.Int64, run,
		spec.SkillKey, input, fmt.Sprintf("automation_run:%d", run.ID), sourceType)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	if asset == nil {
		return botAutomationActionResult{}, fmt.Errorf("%w: %s", ErrBotAutomationSkillNotFound, spec.SkillKey)
	}
	skillSpec, structured, perr := parseBotSkillWorkflow(asset.Content)
	if perr != nil {
		return botAutomationActionResult{}, fmt.Errorf("%w: skill %q: %v", ErrBotAutomationInvalidAction, spec.SkillKey, perr)
	}
	mergedInput, merr := mergeBotWorkflowInputs(skillSpec.Inputs, input)
	if merr != nil {
		return botAutomationActionResult{}, fmt.Errorf("%w: skill %q: %v", ErrBotAutomationInvalidAction, spec.SkillKey, merr)
	}
	state := map[string]any{
		"kind":             "skill",
		"skill_key":        spec.SkillKey,
		"skill_version":    version,
		"skill_asset_id":   asset.ID,
		"structured":       structured,
		"legacy_deliver":   !structured,
		"legacy_delivered": false,
		"audit_event_id":   auditID,
	}
	workflowKey := "skill:" + spec.SkillKey
	_, exec, err := s.createWorkflowRun(ctx, bot, owner, auto, run, run.ProjectID.Int64, skillSpec, mergedInput, workflowKey, state)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	exec.trigger = in
	exec.fromTrigger = true
	_ = exec.pushSkill(spec.SkillKey)
	view, err := exec.runWorkflowRoot()
	exec.popSkill()
	details := workflowDetailsFromView(view)
	details["skill_key"] = spec.SkillKey
	details["skill_version"] = version
	details["skill_asset_id"] = asset.ID
	details["audit_event_id"] = auditID
	details["structured_skill"] = structured
	details["outputs"] = decodeWfMap(view.Run.Outputs)
	stateAfter := decodeWfMap(view.Run.State)
	if v, ok := stateAfter["rendered"].(string); ok && v != "" {
		details["rendered"] = truncateAutomationText(v, 4000)
		details["message_preview"] = truncateAutomationText(v, 2000)
	}
	for _, k := range []string{"main_workspace_id", "queued", "message_bytes", "queue_id"} {
		if v, ok := stateAfter[k]; ok {
			details[k] = v
		}
	}
	if err != nil {
		return botAutomationActionResult{Details: details}, err
	}
	waiting := view.Run.Status == BotWorkflowStatusWaiting || view.Run.Status == BotWorkflowStatusWaitingRetry
	viewRun := view.Run
	res := botAutomationActionResult{Details: details, Waiting: waiting, WorkflowRun: &viewRun}
	if view.Run.SessionID.Valid {
		if task, terr := s.q.GetSession(ctx, view.Run.SessionID.Int64); terr == nil {
			cp := task
			res.Task = &cp
		}
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Workflow run queries and resume
// ---------------------------------------------------------------------------

func (s *BotAutomationService) ListWorkflowRuns(ctx context.Context, owner OwnerRef, botID int64, filter BotWorkflowRunFilter) ([]BotWorkflowRunView, error) {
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
	params := store.ListBotWorkflowRunsParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
		Status: strings.TrimSpace(filter.Status), Limit: limit,
	}
	if filter.AutomationID != nil {
		params.AutomationID = sql.NullInt64{Int64: *filter.AutomationID, Valid: true}
	}
	if filter.AutomationRunID != nil {
		params.AutomationRunID = sql.NullInt64{Int64: *filter.AutomationRunID, Valid: true}
	}
	rows, err := s.q.ListBotWorkflowRuns(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]BotWorkflowRunView, 0, len(rows))
	for _, row := range rows {
		steps, _ := s.q.ListBotWorkflowSteps(ctx, row.ID)
		stepMap := make(map[string]*wfStepRuntime, len(steps))
		for _, st := range steps {
			stepMap[st.StepID] = stepStateFromRecord(st)
		}
		out = append(out, buildWorkflowView(row, stepMap))
	}
	return out, nil
}

func (s *BotAutomationService) GetWorkflowRun(ctx context.Context, owner OwnerRef, botID, workflowRunID int64) (BotWorkflowRunView, error) {
	run, err := s.getWorkflowRunForOwner(ctx, owner, botID, workflowRunID)
	if err != nil {
		return BotWorkflowRunView{}, err
	}
	return s.workflowRunView(ctx, run)
}

func (s *BotAutomationService) getWorkflowRunForOwner(ctx context.Context, owner OwnerRef, botID, workflowRunID int64) (store.BotWorkflowRun, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotWorkflowRun{}, err
	}
	if _, err := s.bots.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotWorkflowRun{}, err
	}
	run, err := s.q.GetBotWorkflowRunForOwner(ctx, workflowRunID, owner.Type, owner.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotWorkflowRun{}, ErrBotWorkflowNotFound
	}
	if err != nil {
		return store.BotWorkflowRun{}, err
	}
	if run.BotID != botID {
		return store.BotWorkflowRun{}, ErrBotWorkflowNotFound
	}
	return run, nil
}

func (s *BotAutomationService) workflowRunView(ctx context.Context, run store.BotWorkflowRun) (BotWorkflowRunView, error) {
	steps, err := s.q.ListBotWorkflowSteps(ctx, run.ID)
	if err != nil {
		return BotWorkflowRunView{}, err
	}
	stepMap := make(map[string]*wfStepRuntime, len(steps))
	for _, st := range steps {
		stepMap[st.StepID] = stepStateFromRecord(st)
	}
	return buildWorkflowView(run, stepMap), nil
}

// ResumeWorkflowRun continues a waiting/retrying (or interrupted) workflow.
// It is idempotent: completed steps are never re-executed and terminal runs
// are returned unchanged.
func (s *BotAutomationService) ResumeWorkflowRun(ctx context.Context, owner OwnerRef, botID, workflowRunID int64, in BotWorkflowResumeInput) (BotWorkflowRunView, error) {
	run, err := s.getWorkflowRunForOwner(ctx, owner, botID, workflowRunID)
	if err != nil {
		return BotWorkflowRunView{}, err
	}
	return s.resumeWorkflow(ctx, owner, botID, run, in)
}

func (s *BotAutomationService) resumeWorkflow(ctx context.Context, owner OwnerRef, botID int64, run store.BotWorkflowRun, in BotWorkflowResumeInput) (BotWorkflowRunView, error) {
	s.wfMu.Lock()
	defer s.wfMu.Unlock()
	switch run.Status {
	case BotWorkflowStatusSuccess, BotWorkflowStatusFailed, BotWorkflowStatusBlocked, BotWorkflowStatusCancelled:
		return s.workflowRunView(ctx, run)
	}
	spec, err := ParseBotWorkflowSpec(run.Spec)
	if err != nil {
		return BotWorkflowRunView{}, fmt.Errorf("workflow %d stored spec is invalid: %w", run.ID, err)
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return BotWorkflowRunView{}, err
	}
	// Safety boundary: a workflow paused across time must not resume after the
	// Bot was paused/archived or the Owner kill switch was enabled.
	if bot.Status != BotStatusActive {
		reason := fmt.Sprintf("bot is %s; workflow did not resume", bot.Status)
		hint := "bot is not active"
		blockExec := &wfExec{s: s, ctx: ctx, bot: bot, wfRun: &run}
		_ = blockExec.markRootTerminal(BotWorkflowStatusBlocked, run.CurrentStepID, ErrBotAutomationBotInactive.Error(), hint)
		run = *blockExec.wfRun
		_ = s.finishResumedWorkflowWithoutExec(ctx, &run, bot, BotAutomationRunBlocked, reason, hint)
		view, _ := s.workflowRunView(ctx, run)
		return view, fmt.Errorf("%w: %s", ErrBotAutomationBotInactive, reason)
	}
	if enabled, kerr := isBotKillSwitchEnabled(ctx, s.db, OwnerRef{Type: run.OwnerType, ID: run.OwnerID}); kerr != nil {
		return BotWorkflowRunView{}, kerr
	} else if enabled {
		hint := "bot kill switch is enabled; workflow did not resume"
		blockExec := &wfExec{s: s, ctx: ctx, bot: bot, wfRun: &run}
		_ = blockExec.markRootTerminal(BotWorkflowStatusBlocked, run.CurrentStepID, ErrBotKillSwitchEnabled.Error(), hint)
		run = *blockExec.wfRun
		_ = s.finishResumedWorkflowWithoutExec(ctx, &run, bot, BotAutomationRunBlocked, ErrBotKillSwitchEnabled.Error(), hint)
		view, _ := s.workflowRunView(ctx, run)
		return view, fmt.Errorf("%w: %s", ErrBotKillSwitchEnabled, hint)
	}
	var auto store.BotAutomation
	if run.AutomationID.Valid {
		auto, _ = s.q.GetBotAutomation(ctx, run.AutomationID.Int64)
	}
	var autoRun store.BotAutomationRun
	if run.AutomationRunID.Valid {
		autoRun, _ = s.q.GetBotAutomationRun(ctx, run.AutomationRunID.Int64)
	}
	projectID := run.ProjectID.Int64
	input := decodeWfMap(run.Input)
	exec := &wfExec{
		s: s, ctx: ctx, owner: owner, bot: bot, auto: auto, run: autoRun,
		projectID: projectID, wfRun: &run, rootSpec: &spec, input: input,
		resume: in,
		trigger: TriggerBotAutomationInput{
			TriggerType: triggerTypeOrManual(run.TriggerType), TriggerRef: run.TriggerRef,
			IdempotencyKey: run.IdempotencyKey, EventKind: "workflow",
		},
	}
	if isSkillWorkflow(&run) {
		if key := stringDetail(decodeWfMap(run.State), "skill_key"); key != "" {
			_ = exec.pushSkill(key + ":resume")
		}
	}
	exec.audit(BotAuditEventWorkflowResume, BotAuditOutcomeAllowed, "", run.WorkflowKey, map[string]any{
		"force": in.Force, "event": in.Event, "resume_token": in.ResumeToken,
		"from_status": run.Status,
	})
	view, rerr := exec.runWorkflowRoot()
	return view, rerr
}

// ResumeAutomationRunWorkflow resumes the workflow attached to an automation run.
func (s *BotAutomationService) ResumeAutomationRunWorkflow(ctx context.Context, owner OwnerRef, botID, automationID, runID int64, in BotWorkflowResumeInput) (BotWorkflowRunView, error) {
	if _, err := s.getForOwner(ctx, owner, botID, automationID); err != nil {
		return BotWorkflowRunView{}, err
	}
	run, err := s.GetRun(ctx, owner, botID, automationID, runID)
	if err != nil {
		return BotWorkflowRunView{}, err
	}
	wfRun, gerr := s.q.GetBotWorkflowRunByAutomationRun(ctx, run.ID)
	if errors.Is(gerr, sql.ErrNoRows) {
		return BotWorkflowRunView{}, ErrBotWorkflowNotFound
	}
	if gerr != nil {
		return BotWorkflowRunView{}, gerr
	}
	return s.resumeWorkflow(ctx, owner, botID, wfRun, in)
}

// GetAutomationRunWorkflow returns the workflow attached to an automation run.
func (s *BotAutomationService) GetAutomationRunWorkflow(ctx context.Context, owner OwnerRef, botID, automationID, runID int64) (BotWorkflowRunView, error) {
	if _, err := s.getForOwner(ctx, owner, botID, automationID); err != nil {
		return BotWorkflowRunView{}, err
	}
	run, err := s.GetRun(ctx, owner, botID, automationID, runID)
	if err != nil {
		return BotWorkflowRunView{}, err
	}
	wfRun, gerr := s.q.GetBotWorkflowRunByAutomationRun(ctx, run.ID)
	if errors.Is(gerr, sql.ErrNoRows) {
		return BotWorkflowRunView{}, ErrBotWorkflowNotFound
	}
	if gerr != nil {
		return BotWorkflowRunView{}, gerr
	}
	return s.workflowRunView(ctx, wfRun)
}

// ResumeDueWorkflows resumes every waiting/retrying workflow whose wake time is
// due. It returns the number of runs that reached a terminal state.
func (s *BotAutomationService) ResumeDueWorkflows(ctx context.Context) (int, error) {
	due, err := s.q.ListDueBotWorkflowRuns(ctx, s.now())
	if err != nil {
		return 0, err
	}
	succeeded := 0
	for _, run := range due {
		owner := OwnerRef{Type: run.OwnerType, ID: run.OwnerID}
		view, rerr := s.resumeWorkflow(ctx, owner, run.BotID, run, BotWorkflowResumeInput{})
		if rerr != nil && view.Run.Status == "" {
			continue
		}
		if view.Run.Status == BotWorkflowStatusSuccess || view.Run.Status == BotWorkflowStatusFailed || view.Run.Status == BotWorkflowStatusBlocked {
			succeeded++
		}
	}
	return succeeded, nil
}

// finishResumedWorkflowWithoutExec marks a workflow blocked before execution
// (e.g. bot inactive / kill switch) and updates its linked automation run.
func (s *BotAutomationService) finishResumedWorkflowWithoutExec(ctx context.Context, run *store.BotWorkflowRun, bot store.Bot, runStatus, errMsg, hint string) error {
	if !run.AutomationRunID.Valid || s.q == nil {
		return nil
	}
	ar, err := s.q.GetBotAutomationRun(ctx, run.AutomationRunID.Int64)
	if err != nil {
		return nil
	}
	details := decodeWfMap(ar.Details)
	details["workflow_run_id"] = run.ID
	details["workflow_key"] = run.WorkflowKey
	details["workflow_status"] = run.Status
	details["workflow_error"] = errMsg
	details["error"] = errMsg
	details["hint"] = hint
	updated, ferr := s.finishAutomationRun(ctx, ar, runStatus, ar.ProjectID, ar.SessionID, errMsg, hint, automationUsageFromRun(ar), ar.SourceRef, details)
	if ferr != nil {
		return ferr
	}
	if auto, aerr := s.q.GetBotAutomation(ctx, ar.AutomationID); aerr == nil {
		s.recordRunTimes(ctx, auto, ar.TriggerType, s.now())
		if runStatus == BotAutomationRunBlocked {
			s.publishBlockedEvent(auto, updated, hint)
		}
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventWorkflowFailed, BotAssetActorBot,
		BotAssetSourceAutomationFeedback, fmt.Sprintf("workflow_run:%d", run.ID), nil,
		"workflow", run.WorkflowKey, 0, BotAuditOutcomeDenied, errMsg, map[string]any{
			"workflow_run_id": run.ID, "automation_run_id": ar.ID, "status": run.Status,
		})
	return nil
}

func automationUsageFromRun(ar store.BotAutomationRun) BotAutomationUsage {
	return BotAutomationUsage{
		CostUSD:             ar.CostUsd,
		InputTokens:         ar.InputTokens,
		OutputTokens:        ar.OutputTokens,
		CacheCreationTokens: ar.CacheCreationTokens,
		CacheReadTokens:     ar.CacheReadTokens,
	}
}
