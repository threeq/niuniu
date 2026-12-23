package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotAssetEvalCase is one regression example run against a Skill / SOP /
// prompt template candidate. ExpectContains and MustNotContain are checked
// against the candidate content by the built-in evaluator; a custom evaluator
// may interpret Input as needed (for example by invoking a model).
type BotAssetEvalCase struct {
	Input          string   `json:"input,omitempty"`
	ExpectContains []string `json:"expect_contains,omitempty"`
	MustNotContain []string `json:"must_not_contain,omitempty"`
}

type BotAssetEvalRequest struct {
	Bot             store.Bot
	AssetKind       string
	AssetKey        string
	Content         string
	PreviousContent string
	Cases           []BotAssetEvalCase
}

type BotAssetEvalResult struct {
	Passed    bool   `json:"passed"`
	Detail    string `json:"detail"`
	CaseCount int    `json:"case_count"`
}

// BotAssetEvaluator is the optional eval hook (design 2026-12-23 section 7.2).
// Returning Passed=false (or an error) keeps the previous asset version.
type BotAssetEvaluator interface {
	EvaluateBotAsset(ctx context.Context, req BotAssetEvalRequest) (BotAssetEvalResult, error)
}

type builtinBotAssetEvaluator struct{}

func (builtinBotAssetEvaluator) EvaluateBotAsset(_ context.Context, req BotAssetEvalRequest) (BotAssetEvalResult, error) {
	res := BotAssetEvalResult{Passed: true, CaseCount: len(req.Cases)}
	if len(req.Cases) == 0 {
		res.Detail = "no eval cases"
		return res, nil
	}
	var failures []string
	for i, tc := range req.Cases {
		for _, want := range tc.ExpectContains {
			if want == "" {
				continue
			}
			if !strings.Contains(req.Content, want) {
				failures = append(failures, fmt.Sprintf("case %d: missing required text %q", i, want))
			}
		}
		for _, bad := range tc.MustNotContain {
			if bad == "" {
				continue
			}
			if strings.Contains(req.Content, bad) {
				failures = append(failures, fmt.Sprintf("case %d: contains forbidden text %q", i, bad))
			}
		}
	}
	if len(failures) > 0 {
		res.Passed = false
		res.Detail = strings.Join(failures, "; ")
		return res, nil
	}
	res.Detail = fmt.Sprintf("%d eval cases passed", len(req.Cases))
	return res, nil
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
	return cases, nil
}

func marshalBotAssetEvalCases(cases []BotAssetEvalCase) (string, error) {
	if len(cases) == 0 {
		return "[]", nil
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
