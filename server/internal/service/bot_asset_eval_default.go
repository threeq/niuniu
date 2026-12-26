package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultBotAssetEvalTimeout      = 10 * time.Second
	defaultBotAssetEvalMaxTimeout   = 120 * time.Second
	defaultBotAssetEvalMaxModelCall = 8
	defaultBotAssetEvalMaxOutput    = 64 * 1024
)

// DefaultBotAssetEvaluator is the production BotAssetEvaluator. It replaces
// the old string-containment-only builtin:
//
//   - template / skill / workflow cases actually render the candidate with the
//     case Input / InputVars / Event and validate Skill documents and workflow
//     action specs, all in-process with no side effects;
//   - model cases run the candidate as instructions through an injected
//     sandboxed BotAssetEvalModelRunner, gated by budget, per-case timeout,
//     per-evaluation model-call cap and output cap.
//
// Model and Budget are injectable; tests can swap them without touching the
// asset service. A nil Model fails model cases closed instead of silently
// passing.
type DefaultBotAssetEvaluator struct {
	Model          BotAssetEvalModelRunner
	Budget         BotAssetEvalBudgetGate
	DefaultTimeout time.Duration
	MaxTimeout     time.Duration
	MaxCases       int
	MaxModelCalls  int
	MaxOutputBytes int
	Now            func() time.Time
}

func NewDefaultBotAssetEvaluator() *DefaultBotAssetEvaluator {
	return &DefaultBotAssetEvaluator{
		DefaultTimeout: defaultBotAssetEvalTimeout,
		MaxTimeout:     defaultBotAssetEvalMaxTimeout,
		MaxCases:       botAssetEvalMaxCases,
		MaxModelCalls:  defaultBotAssetEvalMaxModelCall,
		MaxOutputBytes: defaultBotAssetEvalMaxOutput,
		Now:            time.Now,
	}
}

func (e *DefaultBotAssetEvaluator) now() time.Time {
	if e != nil && e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *DefaultBotAssetEvaluator) maxCases() int {
	if e != nil && e.MaxCases > 0 {
		return e.MaxCases
	}
	return botAssetEvalMaxCases
}

func (e *DefaultBotAssetEvaluator) maxModelCalls() int {
	if e != nil && e.MaxModelCalls > 0 {
		return e.MaxModelCalls
	}
	return defaultBotAssetEvalMaxModelCall
}

func (e *DefaultBotAssetEvaluator) maxOutputBytes() int {
	if e != nil && e.MaxOutputBytes > 0 {
		return e.MaxOutputBytes
	}
	return defaultBotAssetEvalMaxOutput
}

func (e *DefaultBotAssetEvaluator) maxTimeout() time.Duration {
	if e != nil && e.MaxTimeout > 0 {
		return e.MaxTimeout
	}
	return defaultBotAssetEvalMaxTimeout
}

func (e *DefaultBotAssetEvaluator) caseTimeout(tc BotAssetEvalCase) time.Duration {
	timeout := defaultBotAssetEvalTimeout
	if e != nil && e.DefaultTimeout > 0 {
		timeout = e.DefaultTimeout
	}
	if tc.TimeoutSec > 0 {
		timeout = time.Duration(tc.TimeoutSec) * time.Second
	}
	if max := e.maxTimeout(); timeout > max {
		timeout = max
	}
	return timeout
}

func (e *DefaultBotAssetEvaluator) EvaluateBotAsset(ctx context.Context, req BotAssetEvalRequest) (BotAssetEvalResult, error) {
	start := e.now()
	if err := validateBotAssetEvalCases(req.Cases); err != nil {
		return BotAssetEvalResult{
			Passed: false, Detail: err.Error(), CaseCount: len(req.Cases), Evaluator: "default",
		}, err
	}
	res := BotAssetEvalResult{
		Passed: true, CaseCount: len(req.Cases), Evaluator: "default",
	}
	if len(req.Cases) == 0 {
		res.Detail = "no eval cases"
		return res, nil
	}
	if len(req.Cases) > e.maxCases() {
		res.Passed = false
		res.Detail = fmt.Sprintf("too many eval cases: %d exceeds limit %d", len(req.Cases), e.maxCases())
		return res, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	modelCalls := 0
	budgetChecked := false
	var failures []string
	for i, tc := range req.Cases {
		mode := resolveBotAssetEvalMode(req.AssetKind, tc.Mode)
		caseStart := e.now()
		caseRes := BotAssetEvalCaseResult{Index: i, Name: tc.Name, Mode: mode, Passed: true}

		output, caseFailures, calls, cost := e.runCase(ctx, req, tc, mode, &modelCalls, &budgetChecked)
		caseRes.ModelCalls = calls
		caseRes.CostUSD = cost
		caseRes.DurationMs = e.now().Sub(caseStart).Milliseconds()
		caseRes.Output = truncateBotAssetEvalText(output, e.maxOutputBytes(), botAssetEvalMaxReportOutput)
		caseRes.Failures = caseFailures
		if len(caseFailures) > 0 {
			caseRes.Passed = false
			for _, msg := range caseFailures {
				failures = append(failures, fmt.Sprintf("case %d: %s", i, msg))
			}
			res.FailedCount++
		} else {
			res.PassedCount++
		}
		res.ModelCalls += calls
		res.CostUSD += cost
		res.Cases = append(res.Cases, caseRes)
	}
	res.DurationMs = e.now().Sub(start).Milliseconds()
	if len(failures) > 0 {
		res.Passed = false
		res.Detail = strings.Join(failures, "; ")
		return res, nil
	}
	res.Detail = fmt.Sprintf("%d eval cases passed", len(req.Cases))
	return res, nil
}

func (e *DefaultBotAssetEvaluator) runCase(
	ctx context.Context,
	req BotAssetEvalRequest,
	tc BotAssetEvalCase,
	mode string,
	modelCalls *int,
	budgetChecked *bool,
) (string, []string, int, float64) {
	if mode == BotAssetEvalModeModel {
		return e.runModelCase(ctx, req, tc, modelCalls, budgetChecked)
	}

	vars, rawInput, event := botAssetEvalTemplateInput(tc)
	output := renderBotAssetEvalTemplate(req.Content, vars, rawInput, event)
	var failures []string

	switch mode {
	case BotAssetEvalModeSkill:
		validation := analyzeBotSkillContent(req.Content)
		if !validation.Valid {
			failures = append(failures, "skill validation failed: "+strings.Join(validation.Errors, "; "))
		}
	case BotAssetEvalModeWorkflow:
		failures = append(failures, checkBotAssetEvalWorkflowOutput(output)...)
	}
	failures = append(failures, checkBotAssetEvalOutput(output, tc)...)
	return output, failures, 0, 0
}

// checkBotAssetEvalWorkflowOutput validates an automation/workflow draft. It
// is deliberately pure: a valid action spec is parsed for structural
// correctness only and is never dispatched, so evaluation cannot send
// messages, call connectors, create tasks or mutate files.
func checkBotAssetEvalWorkflowOutput(output string) []string {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" || (!strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[")) {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		if strings.HasPrefix(trimmed, "{") {
			return []string{"workflow rendered content is not valid JSON: " + err.Error()}
		}
		return nil
	}
	if _, hasType := obj["type"]; !hasType {
		return nil
	}
	if _, err := ParseBotActionSpec(trimmed); err != nil {
		return []string{"workflow action spec invalid: " + err.Error()}
	}
	return nil
}

func (e *DefaultBotAssetEvaluator) runModelCase(
	ctx context.Context,
	req BotAssetEvalRequest,
	tc BotAssetEvalCase,
	modelCalls *int,
	budgetChecked *bool,
) (string, []string, int, float64) {
	if e == nil || e.Model == nil {
		return "", []string{"model evaluator is not configured for model eval case"}, 0, 0
	}
	if budgetChecked != nil && !*budgetChecked {
		if e.Budget != nil {
			if err := e.Budget.CheckBotAssetEvalBudget(ctx, req.Bot); err != nil {
				if errors.Is(err, ErrBotAssetEvalBudgetExceeded) {
					return "", []string{"model eval budget exceeded: " + err.Error()}, 0, 0
				}
				return "", []string{"model eval budget check failed: " + err.Error()}, 0, 0
			}
		}
		*budgetChecked = true
	}
	if modelCalls != nil {
		if *modelCalls >= e.maxModelCalls() {
			return "", []string{fmt.Sprintf("model eval call limit (%d) exceeded", e.maxModelCalls())}, 0, 0
		}
		*modelCalls++
	}

	timeout := e.caseTimeout(tc)
	caseCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	input := strings.TrimSpace(tc.Input)
	if len(tc.InputVars) > 0 || len(tc.Event) > 0 {
		extra, _ := json.Marshal(map[string]any{"input_vars": tc.InputVars, "event": tc.Event})
		if input == "" {
			input = string(extra)
		} else {
			input += "\n" + string(extra)
		}
	}
	if len(req.Content) > botAssetEvalMaxInstructionKB {
		return "", []string{"candidate content exceeds model eval instruction limit"}, 0, 0
	}
	resp, err := e.Model.Generate(caseCtx, BotAssetEvalModelRequest{
		Bot:            req.Bot,
		AssetKind:      req.AssetKind,
		AssetKey:       req.AssetKey,
		Instructions:   req.Content,
		Input:          input,
		InputVars:      tc.InputVars,
		Event:          tc.Event,
		Timeout:        timeout,
		MaxOutputBytes: e.maxOutputBytes(),
		Sandboxed:      true,
	})
	if err != nil {
		if caseCtx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			return "", []string{fmt.Sprintf("model eval timed out after %s", timeout)}, 1, 0
		}
		return "", []string{"model eval failed: " + err.Error()}, 1, 0
	}
	if strings.TrimSpace(resp.Output) == "" {
		return "", []string{"model returned empty output"}, 1, resp.CostUSD
	}
	failures := checkBotAssetEvalOutput(resp.Output, tc)
	return resp.Output, failures, 1, resp.CostUSD
}

func checkBotAssetEvalOutput(output string, tc BotAssetEvalCase) []string {
	var failures []string
	for _, want := range tc.ExpectContains {
		if want == "" {
			continue
		}
		if !strings.Contains(output, want) {
			failures = append(failures, fmt.Sprintf("missing required text %q", want))
		}
	}
	for _, bad := range tc.MustNotContain {
		if bad == "" {
			continue
		}
		if strings.Contains(output, bad) {
			failures = append(failures, fmt.Sprintf("contains forbidden text %q", bad))
		}
	}
	for _, raw := range tc.ExpectRegex {
		re, err := regexp.Compile(raw)
		if err != nil {
			failures = append(failures, fmt.Sprintf("invalid regular expression %q", raw))
			continue
		}
		if !re.MatchString(output) {
			failures = append(failures, fmt.Sprintf("output does not match pattern %q", raw))
		}
	}
	for _, raw := range tc.MustNotMatch {
		re, err := regexp.Compile(raw)
		if err != nil {
			failures = append(failures, fmt.Sprintf("invalid regular expression %q", raw))
			continue
		}
		if re.MatchString(output) {
			failures = append(failures, fmt.Sprintf("output matches forbidden pattern %q", raw))
		}
	}
	if tc.ExpectValidJSON && !json.Valid([]byte(strings.TrimSpace(output))) {
		failures = append(failures, "output is not valid JSON")
	}
	return failures
}

func truncateBotAssetEvalText(s string, maxBytes, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxBytes > 0 && len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	if maxRunes > 0 {
		runes := []rune(s)
		if len(runes) > maxRunes {
			s = string(runes[:maxRunes]) + "...(truncated)"
		}
	}
	return s
}
