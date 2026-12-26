package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotAssetEvalMode selects how a regression case is executed.
//
//   - auto (default): skill assets run as "skill", automation drafts run as
//     "workflow", every other operational asset runs as "template".
//   - template: render the candidate content with the case Input / InputVars /
//     Event and assert on the rendered output (deterministic, no I/O).
//   - skill: validate the candidate as a structured Skill document, then render
//     it with the case Input and assert on the result.
//   - workflow: render an automation/workflow draft with the case Event/Input;
//     if the rendered draft is an action spec JSON it is validated with
//     ParseBotActionSpec (never dispatched — evaluation has no side effects).
//   - model: run the candidate as instructions through the injected sandboxed
//     model runner and assert on the model output (budget/timeout bounded).
const (
	BotAssetEvalModeAuto     = "auto"
	BotAssetEvalModeTemplate = "template"
	BotAssetEvalModeStatic   = "static"
	BotAssetEvalModeSkill    = "skill"
	BotAssetEvalModeWorkflow = "workflow"
	BotAssetEvalModeModel    = "model"
)

const (
	botAssetEvalMaxCases         = 100
	botAssetEvalMaxInputBytes    = 16 * 1024
	botAssetEvalMaxAssertionLen  = 1024
	botAssetEvalMaxTimeoutSec    = 600
	botAssetEvalMaxReportOutput  = 2000
	botAssetEvalMaxInstructionKB = 64 * 1024
)

// BotAssetEvalCase is one regression example run against a Skill / SOP /
// prompt template / automation draft candidate.
//
// Input is no longer ignored: it supplies template variables for the rendered
// candidate and the user input for model-backed cases. InputVars and Event can
// be set explicitly (or supplied as a JSON object in Input) for structured
// templates such as {{input.date}} and {{event.kind}}.
type BotAssetEvalCase struct {
	Name            string         `json:"name,omitempty"`
	Mode            string         `json:"mode,omitempty"`
	Input           string         `json:"input,omitempty"`
	InputVars       map[string]any `json:"input_vars,omitempty"`
	Event           map[string]any `json:"event,omitempty"`
	ExpectContains  []string       `json:"expect_contains,omitempty"`
	MustNotContain  []string       `json:"must_not_contain,omitempty"`
	ExpectRegex     []string       `json:"expect_regex,omitempty"`
	MustNotMatch    []string       `json:"must_not_match,omitempty"`
	ExpectValidJSON bool           `json:"expect_valid_json,omitempty"`
	TimeoutSec      int            `json:"timeout_sec,omitempty"`
}

type BotAssetEvalRequest struct {
	Bot             store.Bot
	AssetKind       string
	AssetKey        string
	Content         string
	PreviousContent string
	Cases           []BotAssetEvalCase
}

// BotAssetEvalCaseResult is the per-case record embedded in an eval report.
type BotAssetEvalCaseResult struct {
	Index      int      `json:"index"`
	Name       string   `json:"name,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Passed     bool     `json:"passed"`
	Failures   []string `json:"failures,omitempty"`
	Output     string   `json:"output,omitempty"`
	DurationMs int64    `json:"duration_ms,omitempty"`
	ModelCalls int      `json:"model_calls,omitempty"`
	CostUSD    float64  `json:"cost_usd,omitempty"`
}

type BotAssetEvalResult struct {
	Passed      bool                     `json:"passed"`
	Detail      string                   `json:"detail"`
	CaseCount   int                      `json:"case_count"`
	PassedCount int                      `json:"passed_count,omitempty"`
	FailedCount int                      `json:"failed_count,omitempty"`
	Evaluator   string                   `json:"evaluator,omitempty"`
	DurationMs  int64                    `json:"duration_ms,omitempty"`
	ModelCalls  int                      `json:"model_calls,omitempty"`
	CostUSD     float64                  `json:"cost_usd,omitempty"`
	Cases       []BotAssetEvalCaseResult `json:"cases,omitempty"`
}

// BotAssetEvalReport binds an eval result to the asset version it was run for.
type BotAssetEvalReport struct {
	AssetID     int64  `json:"asset_id,omitempty"`
	AssetKind   string `json:"asset_kind,omitempty"`
	AssetKey    string `json:"asset_key,omitempty"`
	Version     int64  `json:"version,omitempty"`
	EvaluatedAt string `json:"evaluated_at,omitempty"`
	BotAssetEvalResult
}

func newBotAssetEvalReport(assetID, version int64, kind, key string, res BotAssetEvalResult, now time.Time) *BotAssetEvalReport {
	report := &BotAssetEvalReport{
		AssetID:            assetID,
		AssetKind:          kind,
		AssetKey:           key,
		Version:            version,
		EvaluatedAt:        now.UTC().Format(time.RFC3339),
		BotAssetEvalResult: res,
	}
	if report.CaseCount == 0 {
		report.CaseCount = len(res.Cases)
	}
	return report
}

// BotAssetEvaluator is the injectable eval hook (design 2026-12-23 section 7.2).
// Returning Passed=false (or an error) keeps the previous asset version.
type BotAssetEvaluator interface {
	EvaluateBotAsset(ctx context.Context, req BotAssetEvalRequest) (BotAssetEvalResult, error)
}

// BotAssetEvalModelRequest is one sandboxed, single-turn model call used by
// model-mode eval cases. Evaluation never exposes tools, connectors, skills or
// workspace credentials beyond the model endpoint env resolved by the runner.
type BotAssetEvalModelRequest struct {
	Bot            store.Bot
	AssetKind      string
	AssetKey       string
	Instructions   string
	Input          string
	InputVars      map[string]any
	Event          map[string]any
	Timeout        time.Duration
	MaxOutputBytes int
	Sandboxed      bool
}

// BotAssetEvalModelResponse is the text output (and optional usage) of one
// model eval call.
type BotAssetEvalModelResponse struct {
	Output  string
	Tokens  int64
	CostUSD float64
}

// BotAssetEvalModelRunner runs one candidate asset against a model inside the
// caller-enforced sandbox (timeout, no tools, isolated cwd).
type BotAssetEvalModelRunner interface {
	Generate(ctx context.Context, req BotAssetEvalModelRequest) (BotAssetEvalModelResponse, error)
}

// BotAssetEvalBudgetGate enforces the owner's model budget before any eval
// model call is made. A non-nil error fails the evaluation closed.
type BotAssetEvalBudgetGate interface {
	CheckBotAssetEvalBudget(ctx context.Context, bot store.Bot) error
}

// BotAssetEvalBudgetFunc adapts a function to BotAssetEvalBudgetGate.
type BotAssetEvalBudgetFunc func(ctx context.Context, bot store.Bot) error

func (f BotAssetEvalBudgetFunc) CheckBotAssetEvalBudget(ctx context.Context, bot store.Bot) error {
	if f == nil {
		return nil
	}
	return f(ctx, bot)
}

func normalizeBotAssetEvalMode(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "", BotAssetEvalModeAuto:
		return BotAssetEvalModeAuto, nil
	case BotAssetEvalModeTemplate, BotAssetEvalModeStatic, BotAssetEvalModeSkill,
		BotAssetEvalModeWorkflow, BotAssetEvalModeModel:
		return m, nil
	default:
		return "", fmt.Errorf("%w: unsupported mode %q", ErrBotAssetInvalidEvalCases, mode)
	}
}

// resolveBotAssetEvalMode resolves auto mode from the asset kind.
func resolveBotAssetEvalMode(kind, mode string) string {
	m, err := normalizeBotAssetEvalMode(mode)
	if err != nil || m != BotAssetEvalModeAuto {
		if err != nil {
			return BotAssetEvalModeTemplate
		}
		return m
	}
	switch kind {
	case BotAssetKindSkill:
		return BotAssetEvalModeSkill
	case BotAssetKindAutomationDraft:
		return BotAssetEvalModeWorkflow
	default:
		return BotAssetEvalModeTemplate
	}
}

// validateBotAssetEvalCases rejects malformed cases before they are persisted
// or evaluated. The limits bound eval cost and input size.
func validateBotAssetEvalCases(cases []BotAssetEvalCase) error {
	if len(cases) > botAssetEvalMaxCases {
		return fmt.Errorf("%w: at most %d eval cases are allowed", ErrBotAssetInvalidEvalCases, botAssetEvalMaxCases)
	}
	for i, tc := range cases {
		if _, err := normalizeBotAssetEvalMode(tc.Mode); err != nil {
			return fmt.Errorf("%w: case %d: %v", ErrBotAssetInvalidEvalCases, i, err)
		}
		if len(tc.Input) > botAssetEvalMaxInputBytes {
			return fmt.Errorf("%w: case %d: input exceeds %d bytes", ErrBotAssetInvalidEvalCases, i, botAssetEvalMaxInputBytes)
		}
		if len(tc.Name) > maxBotAssetNameLen {
			return fmt.Errorf("%w: case %d: name is too long", ErrBotAssetInvalidEvalCases, i)
		}
		if tc.TimeoutSec < 0 || tc.TimeoutSec > botAssetEvalMaxTimeoutSec {
			return fmt.Errorf("%w: case %d: timeout_sec must be between 0 and %d", ErrBotAssetInvalidEvalCases, i, botAssetEvalMaxTimeoutSec)
		}
		if err := validateBotAssetEvalVars(tc.InputVars); err != nil {
			return fmt.Errorf("%w: case %d: input_vars: %v", ErrBotAssetInvalidEvalCases, i, err)
		}
		if err := validateBotAssetEvalVars(tc.Event); err != nil {
			return fmt.Errorf("%w: case %d: event: %v", ErrBotAssetInvalidEvalCases, i, err)
		}
		for _, list := range [][]string{tc.ExpectContains, tc.MustNotContain} {
			for _, s := range list {
				if len(s) > botAssetEvalMaxAssertionLen {
					return fmt.Errorf("%w: case %d: assertion text exceeds %d bytes", ErrBotAssetInvalidEvalCases, i, botAssetEvalMaxAssertionLen)
				}
			}
		}
		for _, raw := range tc.ExpectRegex {
			if _, err := regexp.Compile(raw); err != nil {
				return fmt.Errorf("%w: case %d: invalid expect_regex %q: %v", ErrBotAssetInvalidEvalCases, i, raw, err)
			}
		}
		for _, raw := range tc.MustNotMatch {
			if _, err := regexp.Compile(raw); err != nil {
				return fmt.Errorf("%w: case %d: invalid must_not_match %q: %v", ErrBotAssetInvalidEvalCases, i, raw, err)
			}
		}
	}
	return nil
}

func validateBotAssetEvalVars(vars map[string]any) error {
	if len(vars) == 0 {
		return nil
	}
	b, err := json.Marshal(vars)
	if err != nil {
		return fmt.Errorf("must be JSON-encodable: %v", err)
	}
	if len(b) > botAssetEvalMaxInputBytes {
		return fmt.Errorf("exceeds %d bytes", botAssetEvalMaxInputBytes)
	}
	return nil
}

func parseBotAssetEvalCases(raw string) ([]BotAssetEvalCase, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return nil, nil
	}
	var cases []BotAssetEvalCase
	if err := json.Unmarshal([]byte(trimmed), &cases); err != nil {
		return nil, ErrBotAssetInvalidEvalCases
	}
	if err := validateBotAssetEvalCases(cases); err != nil {
		return nil, err
	}
	return cases, nil
}

func marshalBotAssetEvalCases(cases []BotAssetEvalCase) (string, error) {
	if len(cases) == 0 {
		return "[]", nil
	}
	if err := validateBotAssetEvalCases(cases); err != nil {
		return "", err
	}
	b, err := json.Marshal(cases)
	if err != nil {
		return "", ErrBotAssetInvalidEvalCases
	}
	return string(b), nil
}

func botAssetKindUsesEval(kind string) bool {
	switch kind {
	case BotAssetKindSkill, BotAssetKindSOP, BotAssetKindPromptTemplate,
		BotAssetKindWorkingPolicy, BotAssetKindAutomationDraft, BotAssetKindOpsConfig:
		return true
	}
	return false
}

// ParseBotAssetEvalCasesForAPI decodes the stored eval_cases JSON for API
// responses. Invalid/empty JSON yields an empty slice.
func ParseBotAssetEvalCasesForAPI(raw string) ([]BotAssetEvalCase, error) {
	cases, err := parseBotAssetEvalCases(raw)
	if err != nil {
		return []BotAssetEvalCase{}, nil
	}
	if cases == nil {
		return []BotAssetEvalCase{}, nil
	}
	return cases, nil
}

// botAssetEvalTemplateInput builds the template variable context for one case.
// A JSON object in Input is treated as variables; otherwise Input is exposed as
// {{input}} and {{input.text}}. Explicit InputVars win over parsed Input.
func botAssetEvalTemplateInput(tc BotAssetEvalCase) (vars map[string]any, rawInput string, event map[string]any) {
	vars = map[string]any{}
	rawInput = tc.Input
	if strings.TrimSpace(tc.Input) != "" {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(tc.Input), &parsed); err == nil && parsed != nil {
			for k, v := range parsed {
				vars[k] = v
			}
		} else {
			vars["text"] = tc.Input
		}
	}
	for k, v := range tc.InputVars {
		vars[k] = v
	}
	event = map[string]any{}
	for k, v := range tc.Event {
		event[k] = v
	}
	return vars, rawInput, event
}

// renderBotAssetEvalTemplate renders {{input}}, {{input.<k>}}, {{event}} and
// {{event.<k>}} placeholders in candidate content. Unknown placeholders are
// left untouched so cases can assert on them when they should be substituted.
func renderBotAssetEvalTemplate(content string, vars map[string]any, rawInput string, event map[string]any) string {
	out := content
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{input."+k+"}}", stringifyAutomationInputValue(v))
	}
	for k, v := range event {
		out = strings.ReplaceAll(out, "{{event."+k+"}}", stringifyAutomationInputValue(v))
	}
	if rawInput != "" {
		out = strings.ReplaceAll(out, "{{input}}", rawInput)
	} else if len(vars) > 0 {
		if b, err := json.Marshal(vars); err == nil {
			out = strings.ReplaceAll(out, "{{input}}", string(b))
		}
	}
	if len(event) > 0 {
		if b, err := json.Marshal(event); err == nil {
			out = strings.ReplaceAll(out, "{{event}}", string(b))
		}
	}
	return out
}
