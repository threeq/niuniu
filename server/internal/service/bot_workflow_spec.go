package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	BotWorkflowStepTypeAction      = "action"
	BotWorkflowStepTypeInstruction = "instruction"
	BotWorkflowStepTypeTool        = "tool"
	BotWorkflowStepTypeWait        = "wait"
	BotWorkflowStepTypeSubWorkflow = "sub_workflow"

	BotWorkflowStatusPending      = "pending"
	BotWorkflowStatusRunning      = "running"
	BotWorkflowStatusWaiting      = "waiting"
	BotWorkflowStatusWaitingRetry = "waiting_retry"
	BotWorkflowStatusSuccess      = "success"
	BotWorkflowStatusFailed       = "failed"
	BotWorkflowStatusBlocked      = "blocked"
	BotWorkflowStatusCancelled    = "cancelled"

	BotWorkflowStepStatusPending   = "pending"
	BotWorkflowStepStatusRunning   = "running"
	BotWorkflowStepStatusWaiting   = "waiting"
	BotWorkflowStepStatusWaitRetry = "waiting_retry"
	BotWorkflowStepStatusSuccess   = "success"
	BotWorkflowStepStatusFailed    = "failed"
	BotWorkflowStepStatusSkipped   = "skipped"
	BotWorkflowStepStatusBlocked   = "blocked"
)

const maxBotWorkflowSubDepth = 8

var (
	ErrBotWorkflowInvalid     = errors.New("invalid bot workflow spec")
	ErrBotWorkflowNotFound    = errors.New("bot workflow run not found")
	ErrBotWorkflowNotReady    = errors.New("bot workflow is not ready to resume")
	ErrBotWorkflowStepFailed  = errors.New("bot workflow step failed")
	ErrBotWorkflowStepBlocked = errors.New("bot workflow step blocked")
	botWorkflowIDPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
)

// BotWorkflowSpec is a normalized multi-step workflow definition. Steps with
// nil Needs depend on the previous step (sequential by default); an explicit
// empty needs list makes a step a root. Branches, waits, retries and nested
// sub-workflows are all persisted with the run so execution is resumable.
type BotWorkflowSpec struct {
	Key      string            `json:"key,omitempty"`
	Name     string            `json:"name,omitempty"`
	Steps    []BotWorkflowStep `json:"steps"`
	Inputs   BotWorkflowInputs `json:"inputs,omitempty"`
	Outputs  map[string]any    `json:"outputs,omitempty"`
	Retry    *BotWorkflowRetry `json:"retry,omitempty"`
	MaxSteps int               `json:"max_steps,omitempty"`
}

// BotWorkflowInputSpec declares one workflow/skill input. Inputs may be
// written as a scalar default, a string description, an object with
// required/default/type/enum, or an array entry.
type BotWorkflowInputSpec struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     any    `json:"default,omitempty"`
	HasDefault  bool   `json:"-"`
	Type        string `json:"type,omitempty"`
	Enum        []any  `json:"enum,omitempty"`
}

type BotWorkflowInputs map[string]BotWorkflowInputSpec

func (in *BotWorkflowInputs) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" || trimmed == "null" {
		*in = BotWorkflowInputs{}
		return nil
	}
	out := BotWorkflowInputs{}
	if strings.HasPrefix(trimmed, "[") {
		var items []json.RawMessage
		if err := json.Unmarshal(b, &items); err != nil {
			return err
		}
		for i, raw := range items {
			s := strings.TrimSpace(string(raw))
			if strings.HasPrefix(s, "\"") {
				var name string
				if err := json.Unmarshal(raw, &name); err != nil {
					return err
				}
				name = strings.TrimSpace(name)
				if name == "" {
					return fmt.Errorf("%w: inputs[%d] has empty name", ErrBotWorkflowInvalid, i)
				}
				out[name] = BotWorkflowInputSpec{Name: name}
				continue
			}
			var spec BotWorkflowInputSpec
			if err := json.Unmarshal(raw, &spec); err != nil {
				return err
			}
			spec.HasDefault = spec.Default != nil
			name := strings.TrimSpace(spec.Name)
			if name == "" {
				return fmt.Errorf("%w: inputs[%d] requires a name", ErrBotWorkflowInvalid, i)
			}
			out[name] = spec
		}
		*in = out
		return nil
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(b, &rawMap); err != nil {
		return err
	}
	for name, raw := range rawMap {
		name = strings.TrimSpace(name)
		if name == "" {
			return fmt.Errorf("%w: input name is required", ErrBotWorkflowInvalid)
		}
		s := strings.TrimSpace(string(raw))
		spec := BotWorkflowInputSpec{Name: name}
		if strings.HasPrefix(s, "{") {
			if err := json.Unmarshal(raw, &spec); err != nil {
				return err
			}
			spec.Name = name
			spec.HasDefault = spec.Default != nil
		} else {
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			spec.Default = v
			spec.HasDefault = true
		}
		out[name] = spec
	}
	*in = out
	return nil
}

// BotWorkflowStep is one step in a workflow or structured Skill. Decoding is
// intentionally permissive: action specs may be nested under "action" or
// written flat, and Skill steps may be plain instruction strings.
type BotWorkflowStep struct {
	ID              string              `json:"id,omitempty"`
	Name            string              `json:"name,omitempty"`
	Needs           *[]string           `json:"needs,omitempty"`
	When            string              `json:"when,omitempty"`
	Type            string              `json:"type,omitempty"`
	Action          *BotActionSpec      `json:"action,omitempty"`
	Instruction     string              `json:"instruction,omitempty"`
	Prompt          string              `json:"prompt,omitempty"`
	Tool            string              `json:"tool,omitempty"`
	Operation       string              `json:"operation,omitempty"`
	SkillKey        string              `json:"skill_key,omitempty"`
	Input           map[string]any      `json:"input,omitempty"`
	Wait            *BotWorkflowWait    `json:"wait,omitempty"`
	Retry           *BotWorkflowRetry   `json:"retry,omitempty"`
	Timeout         string              `json:"timeout,omitempty"`
	OnSuccess       string              `json:"on_success,omitempty"`
	OnFailure       string              `json:"on_failure,omitempty"`
	Branches        []BotWorkflowBranch `json:"branches,omitempty"`
	SubWorkflow     *BotWorkflowSpec    `json:"sub_workflow,omitempty"`
	Outputs         map[string]any      `json:"outputs,omitempty"`
	Output          string              `json:"output,omitempty"`
	ContinueOnError bool                `json:"continue_on_error,omitempty"`
	IdempotencyKey  string              `json:"idempotency_key,omitempty"`

	hasNeeds bool
}

type BotWorkflowBranch struct {
	When string `json:"when"`
	Next string `json:"next"`
}

func (b *BotWorkflowBranch) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	b.When = decodeJSONStringOrBool(firstRaw(raw, "when", "condition", "if"))
	b.Next = decodeJSONString(firstRaw(raw, "next", "target", "goto", "step", "to"))
	return nil
}

func firstRaw(raw map[string]json.RawMessage, keys ...string) json.RawMessage {
	for _, k := range keys {
		if v, ok := raw[k]; ok && len(v) > 0 && string(v) != "null" {
			return v
		}
	}
	return nil
}

// BotWorkflowWait pauses a workflow until a duration elapses, a timestamp is
// reached, or a matching resume event arrives.
type BotWorkflowWait struct {
	Duration     string `json:"duration,omitempty"`
	Seconds      int64  `json:"seconds,omitempty"`
	Milliseconds int64  `json:"milliseconds,omitempty"`
	Until        string `json:"until,omitempty"`
	Event        string `json:"event,omitempty"`
	RequireToken bool   `json:"require_token,omitempty"`

	untilTime *time.Time
}

func (w *BotWorkflowWait) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		w.Duration = strings.TrimSpace(s)
		return nil
	}
	if strings.HasPrefix(trimmed, "{") {
		type alias BotWorkflowWait
		var a alias
		if err := json.Unmarshal(b, &a); err != nil {
			return err
		}
		*w = BotWorkflowWait(a)
		return nil
	}
	var seconds int64
	if err := json.Unmarshal(b, &seconds); err == nil {
		w.Seconds = seconds
		return nil
	}
	return fmt.Errorf("%w: wait must be a duration string, number of seconds, or object", ErrBotWorkflowInvalid)
}

func (w *BotWorkflowWait) IsZero() bool {
	if w == nil {
		return true
	}
	return strings.TrimSpace(w.Duration) == "" && w.Seconds <= 0 && w.Milliseconds <= 0 &&
		strings.TrimSpace(w.Until) == "" && strings.TrimSpace(w.Event) == ""
}

func (w *BotWorkflowWait) normalize() error {
	if w == nil {
		return nil
	}
	w.Duration = strings.TrimSpace(w.Duration)
	w.Until = strings.TrimSpace(w.Until)
	w.Event = strings.TrimSpace(w.Event)
	if w.Duration != "" {
		if _, err := parseBotWorkflowDuration(w.Duration); err != nil {
			return err
		}
	}
	if w.Seconds < 0 || w.Milliseconds < 0 {
		return fmt.Errorf("%w: wait duration must not be negative", ErrBotWorkflowInvalid)
	}
	if w.Until != "" {
		t, err := time.Parse(time.RFC3339, w.Until)
		if err != nil {
			return fmt.Errorf("%w: wait.until must be RFC3339: %v", ErrBotWorkflowInvalid, err)
		}
		w.untilTime = &t
	}
	if w.IsZero() {
		return fmt.Errorf("%w: wait requires duration, seconds, until or event", ErrBotWorkflowInvalid)
	}
	return nil
}

func (w *BotWorkflowWait) delayDuration() time.Duration {
	if w == nil {
		return 0
	}
	if w.Duration != "" {
		if d, err := parseBotWorkflowDuration(w.Duration); err == nil {
			return d
		}
	}
	if w.Seconds > 0 {
		return time.Duration(w.Seconds) * time.Second
	}
	if w.Milliseconds > 0 {
		return time.Duration(w.Milliseconds) * time.Millisecond
	}
	return 0
}

func (w *BotWorkflowWait) hasTimeLimit() bool {
	if w == nil {
		return false
	}
	return strings.TrimSpace(w.Duration) != "" || w.Seconds > 0 || w.Milliseconds > 0 || w.untilTime != nil
}

func (w *BotWorkflowWait) wakeTime(now time.Time) time.Time {
	if w == nil || !w.hasTimeLimit() {
		return time.Time{}
	}
	if w.untilTime != nil {
		return *w.untilTime
	}
	return now.Add(w.delayDuration())
}

func parseBotWorkflowDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	// Bare numbers are seconds.
	var secs float64
	if _, err := fmt.Sscanf(s, "%f", &secs); err == nil && secs >= 0 {
		onlyNum := true
		for _, r := range s {
			if (r < '0' || r > '9') && r != '.' {
				onlyNum = false
				break
			}
		}
		if onlyNum {
			return time.Duration(secs * float64(time.Second)), nil
		}
	}
	return 0, fmt.Errorf("%w: invalid duration %q", ErrBotWorkflowInvalid, s)
}

// BotWorkflowRetry configures retry attempts and backoff for a step.
type BotWorkflowRetry struct {
	MaxAttempts    int    `json:"max_attempts,omitempty"`
	Backoff        string `json:"backoff,omitempty"`
	InitialDelayMs int64  `json:"initial_delay_ms,omitempty"`
	MaxDelayMs     int64  `json:"max_delay_ms,omitempty"`
}

func (r *BotWorkflowRetry) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			return err
		}
		*r = BotWorkflowRetry{}
		getInt := func(keys ...string) int64 {
			for _, k := range keys {
				if v, ok := raw[k]; ok {
					var n int64
					if json.Unmarshal(v, &n) == nil {
						return n
					}
					var f float64
					if json.Unmarshal(v, &f) == nil {
						return int64(f)
					}
				}
			}
			return 0
		}
		if v, ok := raw["max_attempts"]; ok {
			_ = json.Unmarshal(v, &r.MaxAttempts)
		}
		maxRetries := getInt("max_retries", "retries")
		if r.MaxAttempts == 0 && maxRetries > 0 {
			r.MaxAttempts = int(maxRetries) + 1
		}
		if v, ok := raw["backoff"]; ok {
			vs := strings.TrimSpace(string(v))
			if strings.HasPrefix(vs, "{") {
				var bo map[string]json.RawMessage
				if json.Unmarshal(v, &bo) == nil {
					if t, ok := bo["type"]; ok {
						_ = json.Unmarshal(t, &r.Backoff)
					}
					if t, ok := bo["strategy"]; ok && r.Backoff == "" {
						_ = json.Unmarshal(t, &r.Backoff)
					}
					if d := getIntRaw(bo, "initial_delay_ms", "delay_ms", "base_delay_ms"); d != 0 {
						r.InitialDelayMs = d
					}
					if d := getIntRaw(bo, "max_delay_ms", "max_backoff_ms"); d != 0 {
						r.MaxDelayMs = d
					}
				}
			} else {
				_ = json.Unmarshal(v, &r.Backoff)
			}
		}
		r.InitialDelayMs = firstNonZeroInt64(r.InitialDelayMs, getInt("initial_delay_ms", "delay_ms", "backoff_ms", "base_delay_ms"))
		r.MaxDelayMs = firstNonZeroInt64(r.MaxDelayMs, getInt("max_delay_ms", "max_backoff_ms"))
		return nil
	}
	var n int64
	if err := json.Unmarshal(b, &n); err == nil {
		if n > 0 {
			*r = BotWorkflowRetry{MaxAttempts: int(n)}
		}
		return nil
	}
	return fmt.Errorf("%w: retry must be an object or max attempt number", ErrBotWorkflowInvalid)
}

func (r *BotWorkflowRetry) normalize() error {
	if r == nil {
		return nil
	}
	if r.MaxAttempts <= 0 {
		r.MaxAttempts = 1
	}
	if r.MaxAttempts > 20 {
		return fmt.Errorf("%w: retry.max_attempts must be <= 20", ErrBotWorkflowInvalid)
	}
	r.Backoff = strings.ToLower(strings.TrimSpace(r.Backoff))
	switch r.Backoff {
	case "", "fixed", "constant":
		if r.Backoff == "" {
			r.Backoff = "fixed"
		}
	case "linear", "exponential":
	default:
		return fmt.Errorf("%w: unsupported retry backoff %q", ErrBotWorkflowInvalid, r.Backoff)
	}
	if r.InitialDelayMs < 0 || r.MaxDelayMs < 0 {
		return fmt.Errorf("%w: retry delay must not be negative", ErrBotWorkflowInvalid)
	}
	if r.InitialDelayMs == 0 {
		r.InitialDelayMs = 1000
	}
	if r.MaxDelayMs == 0 {
		r.MaxDelayMs = 60_000
	}
	if r.MaxDelayMs < r.InitialDelayMs {
		r.MaxDelayMs = r.InitialDelayMs
	}
	return nil
}

func (r *BotWorkflowRetry) delay(attempt int) time.Duration {
	if r == nil {
		return 0
	}
	base := time.Duration(r.InitialDelayMs) * time.Millisecond
	if base <= 0 {
		base = time.Second
	}
	var d time.Duration
	switch r.Backoff {
	case "linear":
		if attempt < 1 {
			attempt = 1
		}
		d = base * time.Duration(attempt)
	case "exponential":
		shift := attempt - 1
		if shift < 0 {
			shift = 0
		}
		if shift > 20 {
			shift = 20
		}
		d = base << uint(shift)
	default:
		d = base
	}
	max := time.Duration(r.MaxDelayMs) * time.Millisecond
	if max > 0 && d > max {
		d = max
	}
	return d
}

func getIntRaw(raw map[string]json.RawMessage, keys ...string) int64 {
	for _, k := range keys {
		v, ok := raw[k]
		if !ok {
			continue
		}
		var n int64
		if json.Unmarshal(v, &n) == nil {
			return n
		}
		var f float64
		if json.Unmarshal(v, &f) == nil {
			return int64(f)
		}
	}
	return 0
}

func firstNonZeroInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

var botWorkflowStepWorkflowKeys = map[string]bool{
	"id": true, "step_id": true, "name": true, "needs": true, "depends_on": true,
	"depends": true, "after": true, "requires": true, "when": true, "type": true,
	"kind": true, "action": true, "wait": true, "duration": true, "delay": true,
	"seconds": true, "milliseconds": true, "until": true, "wait_for": true,
	"event": true, "require_token": true, "retry": true, "timeout": true,
	"on_success": true, "on_failure": true, "branches": true, "sub_workflow": true,
	"condition": true, "if": true, "next": true, "on_complete": true, "on_error": true,
	"fallback": true, "wait_for_event": true,
	"subworkflow": true, "workflow": true, "outputs": true, "output": true,
	"continue_on_error": true, "idempotency_key": true, "tool": true, "skill": true,
	"skill_key": true, "instruction": true, "description": true, "with": true,
	"args": true, "params": true,
}

func decodeJSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	return ""
}

func decodeJSONStringOrBool(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		if b {
			return "true"
		}
		return "false"
	}
	return decodeJSONString(raw)
}

func decodeJSONStringSlice(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		out := make([]string, 0, len(arr))
		for _, s := range arr {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out, true
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		if one = strings.TrimSpace(one); one != "" {
			return []string{one}, true
		}
		return []string{}, true
	}
	return nil, false
}

// UnmarshalJSON accepts both a plain instruction string and a rich step object.
func (st *BotWorkflowStep) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		st.Type = BotWorkflowStepTypeInstruction
		st.Instruction = s
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("%w: step must be a string or object", ErrBotWorkflowInvalid)
	}
	*st = BotWorkflowStep{}
	get := func(keys ...string) json.RawMessage {
		for _, k := range keys {
			if v, ok := raw[k]; ok && len(v) > 0 && string(v) != "null" {
				return v
			}
		}
		return nil
	}
	st.ID = decodeJSONString(get("id", "step_id"))
	st.Name = decodeJSONString(get("name"))
	if rawNeeds := get("needs", "depends_on", "depends", "after", "requires"); rawNeeds != nil {
		if needs, ok := decodeJSONStringSlice(rawNeeds); ok {
			st.Needs = &needs
			st.hasNeeds = true
		}
	}
	st.When = decodeJSONStringOrBool(get("when", "condition", "if"))
	if rawInput := get("input"); rawInput != nil {
		_ = json.Unmarshal(rawInput, &st.Input)
	}
	for _, key := range []string{"with", "args", "params", "parameters", "inputs"} {
		if rawExtra, ok := raw[key]; ok {
			var extra map[string]any
			if json.Unmarshal(rawExtra, &extra) == nil {
				if st.Input == nil {
					st.Input = map[string]any{}
				}
				for k, v := range extra {
					if _, exists := st.Input[k]; !exists {
						st.Input[k] = v
					}
				}
			}
		}
	}
	for _, key := range []string{"outputs"} {
		if v := get(key); v != nil {
			var outs map[string]any
			if err := json.Unmarshal(v, &outs); err != nil {
				return fmt.Errorf("%w: step %s outputs must be an object", ErrBotWorkflowInvalid, st.ID)
			}
			st.Outputs = outs
		}
	}
	if v := get("output"); v != nil {
		st.Output = decodeJSONString(v)
		if st.Output == "" && !strings.HasPrefix(strings.TrimSpace(string(v)), "\"") {
			st.Output = strings.TrimSpace(string(v))
		}
	}
	st.OnSuccess = decodeJSONString(get("on_success", "next", "on_complete"))
	st.OnFailure = decodeJSONString(get("on_failure", "on_error", "fallback"))
	if v := get("branches"); v != nil {
		if err := json.Unmarshal(v, &st.Branches); err != nil {
			return fmt.Errorf("%w: step %s branches must be an array", ErrBotWorkflowInvalid, st.ID)
		}
	}
	st.ContinueOnError = strings.EqualFold(decodeJSONStringOrBool(get("continue_on_error")), "true")
	st.IdempotencyKey = decodeJSONString(get("idempotency_key"))
	st.Timeout = decodeJSONString(get("timeout"))

	// Retry.
	if v := get("retry"); v != nil {
		var retry BotWorkflowRetry
		if err := json.Unmarshal(v, &retry); err != nil {
			return err
		}
		if retry.MaxAttempts != 0 || retry.InitialDelayMs != 0 || retry.Backoff != "" {
			st.Retry = &retry
		}
	}

	// Wait configuration: explicit wait object/string, or wait fields on the step.
	if v := get("wait"); v != nil {
		var w BotWorkflowWait
		if err := json.Unmarshal(v, &w); err != nil {
			return err
		}
		st.Wait = &w
	}
	if v := get("duration", "delay"); v != nil {
		if st.Wait == nil {
			st.Wait = &BotWorkflowWait{}
		}
		if st.Wait.Duration == "" {
			st.Wait.Duration = decodeJSONString(v)
			if st.Wait.Duration == "" {
				st.Wait.Duration = strings.TrimSpace(string(v))
			}
		}
	}
	if v := get("seconds"); v != nil {
		if st.Wait == nil {
			st.Wait = &BotWorkflowWait{}
		}
		_ = json.Unmarshal(v, &st.Wait.Seconds)
	}
	if v := get("milliseconds"); v != nil {
		if st.Wait == nil {
			st.Wait = &BotWorkflowWait{}
		}
		_ = json.Unmarshal(v, &st.Wait.Milliseconds)
	}
	if v := get("until"); v != nil {
		if st.Wait == nil {
			st.Wait = &BotWorkflowWait{}
		}
		st.Wait.Until = decodeJSONString(v)
	}
	if v := get("wait_for", "wait_for_event", "event"); v != nil {
		if st.Wait == nil {
			st.Wait = &BotWorkflowWait{}
		}
		if st.Wait.Event == "" {
			st.Wait.Event = decodeJSONString(v)
		}
	}
	if v := get("require_token"); v != nil {
		if st.Wait == nil {
			st.Wait = &BotWorkflowWait{}
		}
		st.Wait.RequireToken = strings.EqualFold(decodeJSONStringOrBool(v), "true")
	}

	// Sub-workflow.
	if v := get("sub_workflow", "subworkflow", "workflow"); v != nil {
		var sub BotWorkflowSpec
		if err := json.Unmarshal(v, &sub); err != nil {
			return fmt.Errorf("%w: invalid sub_workflow: %v", ErrBotWorkflowInvalid, err)
		}
		st.SubWorkflow = &sub
	} else if v, ok := raw["steps"]; ok {
		var sub BotWorkflowSpec
		if err := json.Unmarshal(v, &sub.Steps); err == nil && len(sub.Steps) > 0 {
			if rawInputs, exists := raw["inputs"]; exists {
				_ = json.Unmarshal(rawInputs, &sub.Inputs)
			}
			if rawOutputs, exists := raw["outputs"]; exists {
				_ = json.Unmarshal(rawOutputs, &sub.Outputs)
			}
			st.SubWorkflow = &sub
		}
	}

	// Determine explicit kind/type hints.
	explicitType := strings.ToLower(strings.TrimSpace(decodeJSONString(get("type", "kind"))))
	actionStr := ""
	var actionObj json.RawMessage
	if v := get("action"); v != nil {
		vt := strings.TrimSpace(string(v))
		if strings.HasPrefix(vt, "{") {
			actionObj = v
		} else if strings.HasPrefix(vt, "\"") {
			actionStr = strings.ToLower(strings.TrimSpace(decodeJSONString(v)))
		} else {
			// e.g. "action": true / false or array; treat as instruction marker
			actionStr = strings.TrimSpace(vt)
		}
	}
	st.Tool = decodeJSONString(get("tool"))
	st.Operation = decodeJSONString(get("operation"))
	st.SkillKey = decodeJSONString(get("skill_key", "skill"))
	st.Instruction = decodeJSONString(get("instruction", "task", "run", "do"))
	prompt := decodeJSONString(get("prompt"))
	if prompt != "" {
		if st.Instruction == "" {
			st.Instruction = prompt
		}
		st.Prompt = prompt
	}
	description := decodeJSONString(get("description"))
	content := decodeJSONString(get("content"))
	connector := decodeJSONString(get("connector"))

	stepKind := ""
	switch explicitType {
	case "wait", "delay", "sleep", "pause":
		stepKind = BotWorkflowStepTypeWait
	case "sub_workflow", "subworkflow", "workflow":
		stepKind = BotWorkflowStepTypeSubWorkflow
	case "instruction", "prompt", "render", "noop", "note":
		stepKind = BotWorkflowStepTypeInstruction
	case "tool", "tool_call", "call_tool":
		stepKind = BotWorkflowStepTypeTool
	case "skill", "call_skill", "invoke_skill":
		stepKind = BotWorkflowStepTypeAction
		if st.SkillKey == "" {
			st.SkillKey = decodeJSONString(get("skill"))
		}
	case "connector", "call_connector", "invoke_connector":
		stepKind = BotWorkflowStepTypeAction
	default:
		if explicitType != "" {
			stepKind = BotWorkflowStepTypeAction
		}
	}
	if stepKind == "" && actionStr != "" {
		switch actionStr {
		case "wait", "delay", "sleep", "pause":
			stepKind = BotWorkflowStepTypeWait
		case "sub_workflow", "subworkflow", "workflow":
			stepKind = BotWorkflowStepTypeSubWorkflow
		case "instruction", "prompt", "render", "noop", "note":
			stepKind = BotWorkflowStepTypeInstruction
		case "tool", "tool_call", "call_tool":
			stepKind = BotWorkflowStepTypeTool
		default:
			stepKind = BotWorkflowStepTypeAction
		}
	}
	if stepKind == "" {
		// Infer from fields.
		switch {
		case st.SubWorkflow != nil:
			stepKind = BotWorkflowStepTypeSubWorkflow
		case st.Wait != nil && st.Instruction == "" && st.SkillKey == "" && connector == "" && st.Tool == "" && actionObj == nil:
			stepKind = BotWorkflowStepTypeWait
		case st.Tool != "" && st.SkillKey == "" && connector == "":
			stepKind = BotWorkflowStepTypeTool
		case connector != "" || st.SkillKey != "" || actionStr != "":
			stepKind = BotWorkflowStepTypeAction
		case st.Instruction != "" || prompt != "" || description != "" || content != "":
			stepKind = BotWorkflowStepTypeInstruction
		case actionObj != nil:
			stepKind = BotWorkflowStepTypeAction
		default:
			stepKind = BotWorkflowStepTypeAction
		}
	}

	// Build action spec for action-kind steps.
	if stepKind == BotWorkflowStepTypeAction {
		var actionJSON []byte
		if len(actionObj) > 0 {
			actionJSON = actionObj
		} else {
			explicitAction := actionStr != "" || explicitType != "" || connector != "" || st.SkillKey != ""
			rest := map[string]any{}
			for k, v := range raw {
				if botWorkflowStepWorkflowKeys[k] {
					if explicitAction && (k == "description" || k == "instruction" || k == "prompt" || k == "tool" || k == "skill" || k == "skill_key") {
						// Action specs use description/prompt; keep them for action steps.
						if k == "description" || k == "prompt" {
							var val any
							if err := json.Unmarshal(v, &val); err == nil {
								rest[k] = val
							}
						}
					}
					continue
				}
				var val any
				if err := json.Unmarshal(v, &val); err == nil {
					rest[k] = val
				}
			}
			if explicitAction {
				if description != "" && rest["description"] == nil {
					rest["description"] = description
				}
				if prompt != "" && rest["prompt"] == nil {
					rest["prompt"] = prompt
				}
				if content != "" && rest["content"] == nil {
					rest["content"] = content
				}
			}
			// Action inputs are collected under input/with/args.
			if len(st.Input) > 0 {
				rest["input"] = st.Input
			}
			if actionStr != "" {
				rest["type"] = actionStr
			} else if explicitType != "" {
				rest["type"] = explicitType
			}
			if connector != "" {
				rest["connector"] = connector
				if st.Operation == "" {
					rest["operation"] = decodeJSONString(get("operation"))
				}
				if rest["type"] == nil {
					rest["type"] = BotAutomationActionCallConnector
				}
			}
			if st.SkillKey != "" && rest["skill_key"] == nil {
				rest["skill_key"] = st.SkillKey
				if rest["type"] == nil {
					rest["type"] = BotAutomationActionCallSkill
				}
			}
			var err error
			actionJSON, err = json.Marshal(rest)
			if err != nil {
				return err
			}
		}
		spec, err := ParseBotActionSpec(string(actionJSON))
		if err != nil {
			return fmt.Errorf("%w: step %s action: %v", ErrBotWorkflowInvalid, st.ID, err)
		}
		st.Action = &spec
		st.Type = BotWorkflowStepTypeAction
		// Mirror common fields for convenience.
		if st.SkillKey == "" {
			st.SkillKey = spec.SkillKey
		}
		if st.Input == nil && len(spec.Input) > 0 {
			st.Input = spec.Input
		}
		return nil
	}

	st.Type = stepKind
	if stepKind == BotWorkflowStepTypeInstruction {
		if st.Instruction == "" {
			st.Instruction = firstNonEmptyWorkflowValue(prompt, description, content, actionStr)
		}
	}
	if stepKind == BotWorkflowStepTypeWait && st.Wait == nil && strings.TrimSpace(actionStr) != "" && actionStr != "wait" {
		st.Wait = &BotWorkflowWait{Duration: actionStr}
	}
	return nil
}

func firstNonEmptyWorkflowValue(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// normalizeBotWorkflowSpec validates and canonicalizes a workflow definition.
func normalizeBotWorkflowSpec(spec *BotWorkflowSpec, depth int) error {
	if spec == nil {
		return fmt.Errorf("%w: workflow spec is required", ErrBotWorkflowInvalid)
	}
	if depth > maxBotWorkflowSubDepth {
		return fmt.Errorf("%w: sub_workflow nesting exceeds %d", ErrBotWorkflowInvalid, maxBotWorkflowSubDepth)
	}
	spec.Key = strings.TrimSpace(spec.Key)
	spec.Name = strings.TrimSpace(spec.Name)
	if len(spec.Steps) == 0 {
		return fmt.Errorf("%w: workflow requires at least one step", ErrBotWorkflowInvalid)
	}
	if len(spec.Steps) > 200 {
		return fmt.Errorf("%w: workflow has too many steps", ErrBotWorkflowInvalid)
	}
	if spec.Retry != nil {
		if err := spec.Retry.normalize(); err != nil {
			return err
		}
	}
	if spec.MaxSteps < 0 {
		return fmt.Errorf("%w: max_steps must not be negative", ErrBotWorkflowInvalid)
	}
	ids := make(map[string]int, len(spec.Steps))
	for i := range spec.Steps {
		st := &spec.Steps[i]
		st.ID = strings.TrimSpace(st.ID)
		if st.ID == "" {
			st.ID = fmt.Sprintf("step_%d", i+1)
		}
		if !botWorkflowIDPattern.MatchString(st.ID) {
			return fmt.Errorf("%w: invalid step id %q", ErrBotWorkflowInvalid, st.ID)
		}
		if _, dup := ids[st.ID]; dup {
			return fmt.Errorf("%w: duplicate step id %q", ErrBotWorkflowInvalid, st.ID)
		}
		ids[st.ID] = i
		if st.Name == "" {
			st.Name = st.ID
		}
		st.Type = strings.ToLower(strings.TrimSpace(st.Type))
		if st.Type == "" {
			st.Type = BotWorkflowStepTypeAction
		}
		switch st.Type {
		case BotWorkflowStepTypeAction, BotWorkflowStepTypeInstruction, BotWorkflowStepTypeTool, BotWorkflowStepTypeWait, BotWorkflowStepTypeSubWorkflow:
		default:
			return fmt.Errorf("%w: step %s has unsupported type %q", ErrBotWorkflowInvalid, st.ID, st.Type)
		}
		if st.Retry == nil && spec.Retry != nil {
			cp := *spec.Retry
			st.Retry = &cp
		}
		if st.Retry != nil {
			if err := st.Retry.normalize(); err != nil {
				return err
			}
		}
		if st.Timeout != "" {
			if _, err := parseBotWorkflowDuration(st.Timeout); err != nil {
				return fmt.Errorf("%w: step %s timeout: %v", ErrBotWorkflowInvalid, st.ID, err)
			}
		}
		if st.Wait != nil {
			if err := st.Wait.normalize(); err != nil {
				return err
			}
		}
		switch st.Type {
		case BotWorkflowStepTypeAction:
			if st.Action == nil {
				return fmt.Errorf("%w: step %s requires an action", ErrBotWorkflowInvalid, st.ID)
			}
			if err := st.Action.normalize(); err != nil {
				return fmt.Errorf("%w: step %s action: %v", ErrBotWorkflowInvalid, st.ID, err)
			}
			if st.Action.Type == BotAutomationActionWorkflow {
				return fmt.Errorf("%w: step %s cannot nest a workflow action; use sub_workflow", ErrBotWorkflowInvalid, st.ID)
			}
		case BotWorkflowStepTypeInstruction:
			if strings.TrimSpace(st.Instruction) == "" && strings.TrimSpace(st.Output) == "" {
				return fmt.Errorf("%w: step %s instruction is required", ErrBotWorkflowInvalid, st.ID)
			}
		case BotWorkflowStepTypeTool:
			if strings.TrimSpace(st.Tool) == "" {
				return fmt.Errorf("%w: step %s tool is required", ErrBotWorkflowInvalid, st.ID)
			}
		case BotWorkflowStepTypeWait:
			if st.Wait == nil || st.Wait.IsZero() {
				return fmt.Errorf("%w: step %s wait requires duration, until or event", ErrBotWorkflowInvalid, st.ID)
			}
		case BotWorkflowStepTypeSubWorkflow:
			if st.SubWorkflow == nil {
				return fmt.Errorf("%w: step %s requires sub_workflow", ErrBotWorkflowInvalid, st.ID)
			}
			if err := normalizeBotWorkflowSpec(st.SubWorkflow, depth+1); err != nil {
				return fmt.Errorf("%w: step %s sub_workflow: %v", ErrBotWorkflowInvalid, st.ID, err)
			}
		}
	}
	// Resolve default sequential dependencies.
	for i := range spec.Steps {
		st := &spec.Steps[i]
		needs := []string{}
		if st.Needs != nil {
			needs = append(needs, (*st.Needs)...)
		}
		if !st.hasNeeds && st.Needs == nil {
			if i > 0 {
				needs = append(needs, spec.Steps[i-1].ID)
			}
		}
		seen := map[string]bool{}
		clean := make([]string, 0, len(needs))
		for _, dep := range needs {
			dep = strings.TrimSpace(dep)
			if dep == "" || seen[dep] {
				continue
			}
			if dep == st.ID {
				return fmt.Errorf("%w: step %s cannot depend on itself", ErrBotWorkflowInvalid, st.ID)
			}
			if _, ok := ids[dep]; !ok {
				return fmt.Errorf("%w: step %s depends on unknown step %q", ErrBotWorkflowInvalid, st.ID, dep)
			}
			seen[dep] = true
			clean = append(clean, dep)
		}
		cp := clean
		st.Needs = &cp
	}
	// Cycle detection.
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make(map[string]int, len(spec.Steps))
	var visit func(id string) error
	visit = func(id string) error {
		color[id] = gray
		st := &spec.Steps[ids[id]]
		if st.Needs != nil {
			for _, dep := range *st.Needs {
				switch color[dep] {
				case gray:
					return fmt.Errorf("%w: dependency cycle detected at step %s -> %s", ErrBotWorkflowInvalid, id, dep)
				case white:
					if err := visit(dep); err != nil {
						return err
					}
				}
			}
		}
		color[id] = black
		return nil
	}
	for i := range spec.Steps {
		if color[spec.Steps[i].ID] == white {
			if err := visit(spec.Steps[i].ID); err != nil {
				return err
			}
		}
	}
	// Validate branch / goto targets.
	for i := range spec.Steps {
		st := &spec.Steps[i]
		if st.OnSuccess != "" {
			if _, ok := ids[st.OnSuccess]; !ok {
				return fmt.Errorf("%w: step %s on_success target %q not found", ErrBotWorkflowInvalid, st.ID, st.OnSuccess)
			}
		}
		if st.OnFailure != "" {
			if _, ok := ids[st.OnFailure]; !ok {
				return fmt.Errorf("%w: step %s on_failure target %q not found", ErrBotWorkflowInvalid, st.ID, st.OnFailure)
			}
		}
		for j, br := range st.Branches {
			if strings.TrimSpace(br.Next) == "" {
				return fmt.Errorf("%w: step %s branches[%d] requires next", ErrBotWorkflowInvalid, st.ID, j)
			}
			if _, ok := ids[br.Next]; !ok {
				return fmt.Errorf("%w: step %s branches[%d] target %q not found", ErrBotWorkflowInvalid, st.ID, j, br.Next)
			}
		}
	}
	for name, in := range spec.Inputs {
		if in.Name == "" {
			in.Name = name
			spec.Inputs[name] = in
		}
	}
	return nil
}

// mergeBotWorkflowInputs applies defaults and validates required / typed skill
// inputs without mutating the caller's map.
func mergeBotWorkflowInputs(inputs BotWorkflowInputs, provided map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(provided)+len(inputs))
	for k, v := range provided {
		out[k] = v
	}
	for name, spec := range inputs {
		if v, ok := out[name]; ok && v != nil {
			if err := validateBotWorkflowInputValue(name, spec, v); err != nil {
				return nil, err
			}
			continue
		}
		if spec.HasDefault || spec.Default != nil {
			out[name] = spec.Default
			continue
		}
		if spec.Required {
			return nil, fmt.Errorf("%w: input %q is required", ErrBotWorkflowInvalid, name)
		}
	}
	return out, nil
}

func validateBotWorkflowInputValue(name string, spec BotWorkflowInputSpec, v any) error {
	switch strings.ToLower(strings.TrimSpace(spec.Type)) {
	case "", "any":
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("%w: input %q must be a string", ErrBotWorkflowInvalid, name)
		}
	case "number":
		switch v.(type) {
		case float64, float32, int, int64, int32, json.Number:
		default:
			return fmt.Errorf("%w: input %q must be a number", ErrBotWorkflowInvalid, name)
		}
	case "integer", "int":
		switch t := v.(type) {
		case float64:
			if t != float64(int64(t)) {
				return fmt.Errorf("%w: input %q must be an integer", ErrBotWorkflowInvalid, name)
			}
		case int, int64, int32:
		default:
			return fmt.Errorf("%w: input %q must be an integer", ErrBotWorkflowInvalid, name)
		}
	case "boolean", "bool":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%w: input %q must be a boolean", ErrBotWorkflowInvalid, name)
		}
	case "array":
		if _, ok := v.([]any); !ok {
			return fmt.Errorf("%w: input %q must be an array", ErrBotWorkflowInvalid, name)
		}
	case "object":
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("%w: input %q must be an object", ErrBotWorkflowInvalid, name)
		}
	}
	if len(spec.Enum) > 0 {
		matched := false
		for _, allowed := range spec.Enum {
			if fmt.Sprint(allowed) == fmt.Sprint(v) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%w: input %q must be one of %v", ErrBotWorkflowInvalid, name, spec.Enum)
		}
	}
	return nil
}

// ParseBotWorkflowSpec parses and validates a standalone workflow JSON value.
func ParseBotWorkflowSpec(raw string) (BotWorkflowSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return BotWorkflowSpec{}, fmt.Errorf("%w: workflow spec is required", ErrBotWorkflowInvalid)
	}
	var spec BotWorkflowSpec
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return BotWorkflowSpec{}, fmt.Errorf("%w: %v", ErrBotWorkflowInvalid, err)
	}
	if err := normalizeBotWorkflowSpec(&spec, 0); err != nil {
		return BotWorkflowSpec{}, err
	}
	return spec, nil
}

// parseBotSkillWorkflow converts a structured Skill document into a workflow.
// It returns structured=false for legacy plain-text instruction skills.
func parseBotSkillWorkflow(content string) (spec BotWorkflowSpec, structured bool, err error) {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "{") {
		step := BotWorkflowStep{ID: "step_1", Name: "instruction", Type: BotWorkflowStepTypeInstruction, Instruction: content}
		spec = BotWorkflowSpec{Steps: []BotWorkflowStep{step}}
		if err := normalizeBotWorkflowSpec(&spec, 0); err != nil {
			return BotWorkflowSpec{}, false, err
		}
		return spec, false, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return BotWorkflowSpec{}, false, fmt.Errorf("%w: skill JSON is malformed: %v", ErrBotWorkflowInvalid, err)
	}
	spec = BotWorkflowSpec{}
	if v, ok := raw["name"]; ok {
		spec.Name = decodeJSONString(v)
	}
	if v, ok := raw["key"]; ok {
		spec.Key = decodeJSONString(v)
	}
	if v := firstRaw(raw, "inputs", "parameters"); v != nil {
		if err := json.Unmarshal(v, &spec.Inputs); err != nil {
			return BotWorkflowSpec{}, false, fmt.Errorf("%w: skill inputs: %v", ErrBotWorkflowInvalid, err)
		}
	}
	if v, ok := raw["outputs"]; ok {
		outs := map[string]any{}
		if err := json.Unmarshal(v, &outs); err != nil {
			return BotWorkflowSpec{}, false, fmt.Errorf("%w: skill outputs must be an object", ErrBotWorkflowInvalid)
		}
		spec.Outputs = outs
	}
	if v, ok := raw["output"]; ok && spec.Outputs == nil {
		spec.Outputs = map[string]any{"output": decodeJSONString(v)}
	}
	if v, ok := raw["retry"]; ok {
		var retry BotWorkflowRetry
		if err := json.Unmarshal(v, &retry); err == nil && (retry.MaxAttempts != 0 || retry.InitialDelayMs != 0 || retry.Backoff != "") {
			spec.Retry = &retry
		}
	}
	if v, ok := raw["steps"]; ok {
		var steps []BotWorkflowStep
		if err := json.Unmarshal(v, &steps); err != nil {
			return BotWorkflowSpec{}, false, fmt.Errorf("%w: skill steps: %v", ErrBotWorkflowInvalid, err)
		}
		spec.Steps = steps
	}
	instructions := firstNonEmptyWorkflowValue(decodeJSONString(raw["instructions"]), decodeJSONString(raw["prompt"]), decodeJSONString(raw["content"]))
	if len(spec.Steps) == 0 {
		if instructions == "" {
			return BotWorkflowSpec{}, false, fmt.Errorf("%w: skill has no steps or instructions", ErrBotWorkflowInvalid)
		}
		stepType := BotWorkflowStepTypeInstruction
		spec.Steps = []BotWorkflowStep{{
			ID: "step_1", Name: "instruction", Type: stepType, Instruction: instructions,
		}}
	} else if instructions != "" {
		// Carry the top-level instructions as data available to templates
		// without overriding the explicit step list.
		_ = instructions
	}
	if err := normalizeBotWorkflowSpec(&spec, 0); err != nil {
		return BotWorkflowSpec{}, false, err
	}
	return spec, true, nil
}

func marshalBotWorkflowSpec(spec BotWorkflowSpec) (string, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// BotWorkflowStepState is the API/service view of a persisted step checkpoint.
type BotWorkflowStepState struct {
	StepID         string         `json:"step_id"`
	Name           string         `json:"name"`
	Status         string         `json:"status"`
	Attempt        int64          `json:"attempt"`
	MaxAttempts    int64          `json:"max_attempts"`
	NextAttemptAt  *time.Time     `json:"next_attempt_at,omitempty"`
	WakeAt         *time.Time     `json:"wake_at,omitempty"`
	ResumeToken    string         `json:"resume_token,omitempty"`
	Output         any            `json:"output,omitempty"`
	Outputs        map[string]any `json:"outputs,omitempty"`
	Error          string         `json:"error,omitempty"`
	Hint           string         `json:"hint,omitempty"`
	Details        map[string]any `json:"details,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	StartedAt      *time.Time     `json:"started_at,omitempty"`
	FinishedAt     *time.Time     `json:"finished_at,omitempty"`
}
