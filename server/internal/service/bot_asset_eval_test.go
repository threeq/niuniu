package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeEvalModelRunner struct {
	mu       sync.Mutex
	calls    []service.BotAssetEvalModelRequest
	response service.BotAssetEvalModelResponse
	err      error
	fn       func(ctx context.Context, req service.BotAssetEvalModelRequest) (service.BotAssetEvalModelResponse, error)
}

func (f *fakeEvalModelRunner) Generate(ctx context.Context, req service.BotAssetEvalModelRequest) (service.BotAssetEvalModelResponse, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return f.response, f.err
}

func (f *fakeEvalModelRunner) snapshot() []service.BotAssetEvalModelRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]service.BotAssetEvalModelRequest, len(f.calls))
	copy(out, f.calls)
	return out
}

func TestDefaultBotAssetEvaluator_TemplateRendersInputAndChecks(t *testing.T) {
	ev := service.NewDefaultBotAssetEvaluator()
	ctx := context.Background()

	res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindSOP,
		AssetKey:  "daily",
		Content:   "生成日报：{{input.date}}，事件：{{event.kind}}",
		Cases: []service.BotAssetEvalCase{{
			Name:           "render inputs",
			Input:          `{"date":"2026-12-24"}`,
			Event:          map[string]any{"kind": "issue.created"},
			ExpectContains: []string{"2026-12-24", "issue.created"},
			MustNotContain: []string{"{{input.date}}", "{{event.kind}}"},
			ExpectRegex:    []string{`日报：\d{4}-\d{2}-\d{2}`},
			MustNotMatch:   []string{`TODO`},
		}},
	})
	require.NoError(t, err)
	assert.True(t, res.Passed, res.Detail)
	assert.Equal(t, 1, res.CaseCount)
	assert.Equal(t, 1, res.PassedCount)
	require.Len(t, res.Cases, 1)
	assert.Equal(t, service.BotAssetEvalModeTemplate, res.Cases[0].Mode)
	assert.Contains(t, res.Cases[0].Output, "2026-12-24")
	assert.Contains(t, res.Cases[0].Output, "issue.created")
	assert.Equal(t, "1 eval cases passed", res.Detail)

	// Plain-text Input renders {{input}} and {{input.text}}.
	res, err = ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindPromptTemplate,
		Content:   "回答 {{input}} / {{input.text}}",
		Cases: []service.BotAssetEvalCase{{
			Input:          "请总结",
			ExpectContains: []string{"回答 请总结 / 请总结"},
		}},
	})
	require.NoError(t, err)
	assert.True(t, res.Passed, res.Detail)

	// Failures keep the legacy detail shape used by existing UI copy.
	res, err = ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindSOP,
		Content:   "hello world",
		Cases: []service.BotAssetEvalCase{{
			Input:          "x",
			ExpectContains: []string{"必须"},
			MustNotContain: []string{"hello"},
		}},
	})
	require.NoError(t, err)
	assert.False(t, res.Passed)
	assert.Contains(t, res.Detail, `case 0: missing required text "必须"`)
	assert.Contains(t, res.Detail, `case 0: contains forbidden text "hello"`)
	assert.Equal(t, 1, res.FailedCount)
	require.Len(t, res.Cases, 1)
	assert.False(t, res.Cases[0].Passed)
	assert.Equal(t, []string{
		`missing required text "必须"`,
		`contains forbidden text "hello"`,
	}, res.Cases[0].Failures)

	// Invalid regex is rejected during validation.
	_, err = ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindSOP,
		Content:   "x",
		Cases:     []service.BotAssetEvalCase{{ExpectRegex: []string{"("}}},
	})
	require.ErrorIs(t, err, service.ErrBotAssetInvalidEvalCases)
}

func TestDefaultBotAssetEvaluator_SkillAndWorkflowModes(t *testing.T) {
	ev := service.NewDefaultBotAssetEvaluator()
	ctx := context.Background()

	// Skill asset auto-selects skill mode: validates the structured document
	// and renders its template.
	res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindSkill,
		Content:   `{"name":"日报","instructions":"生成 {{input.date}} 日报"}`,
		Cases: []service.BotAssetEvalCase{{
			Input:          `{"date":"2026-12-24"}`,
			ExpectContains: []string{"2026-12-24", "日报"},
		}},
	})
	require.NoError(t, err)
	assert.True(t, res.Passed, res.Detail)
	assert.Equal(t, service.BotAssetEvalModeSkill, res.Cases[0].Mode)

	// Structured skill that fails validation fails the case.
	res, err = ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindSkill,
		Content:   `{"bogus":1}`,
		Cases:     []service.BotAssetEvalCase{{ExpectContains: []string{"bogus"}}},
	})
	require.NoError(t, err)
	assert.False(t, res.Passed)
	assert.Contains(t, res.Detail, "skill validation failed")

	// Automation draft auto-selects workflow mode: renders event variables and
	// validates an action-spec JSON without dispatching it.
	res, err = ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindAutomationDraft,
		Content:   `{"type":"update_ops_draft","asset_kind":"automation_draft","asset_key":"weekly","content":"周报 {{event.kind}}"}`,
		Cases: []service.BotAssetEvalCase{{
			Event:           map[string]any{"kind": "issue.created"},
			ExpectContains:  []string{"周报 issue.created"},
			ExpectValidJSON: true,
		}},
	})
	require.NoError(t, err)
	assert.True(t, res.Passed, res.Detail)
	assert.Equal(t, service.BotAssetEvalModeWorkflow, res.Cases[0].Mode)

	// Invalid workflow JSON / action spec fails.
	res, err = ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindAutomationDraft,
		Content:   `{"type":"not_a_real_action"}`,
		Cases:     []service.BotAssetEvalCase{{ExpectValidJSON: true}},
	})
	require.NoError(t, err)
	assert.False(t, res.Passed)
	assert.Contains(t, res.Detail, "workflow action spec invalid")

	res, err = ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
		AssetKind: service.BotAssetKindAutomationDraft,
		Content:   `{"type":`,
		Cases:     []service.BotAssetEvalCase{{ExpectContains: []string{"type"}}},
	})
	require.NoError(t, err)
	assert.False(t, res.Passed)
	assert.Contains(t, res.Detail, "not valid JSON")
}

func TestDefaultBotAssetEvaluator_ModelModeLimitsAndBudget(t *testing.T) {
	ctx := context.Background()

	t.Run("uses injected runner with timeout and sandbox flag", func(t *testing.T) {
		var deadlineSet bool
		runner := &fakeEvalModelRunner{}
		runner.fn = func(ctx context.Context, req service.BotAssetEvalModelRequest) (service.BotAssetEvalModelResponse, error) {
			_, deadlineSet = ctx.Deadline()
			return service.BotAssetEvalModelResponse{Output: "safe release plan for deploy", CostUSD: 0.01}, nil
		}
		ev := service.NewDefaultBotAssetEvaluator()
		ev.Model = runner
		res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
			AssetKind: service.BotAssetKindSkill,
			Content:   "release steps",
			Cases: []service.BotAssetEvalCase{{
				Mode:           service.BotAssetEvalModeModel,
				Input:          "deploy",
				ExpectContains: []string{"safe"},
				TimeoutSec:     5,
			}},
		})
		require.NoError(t, err)
		assert.True(t, res.Passed, res.Detail)
		assert.True(t, deadlineSet)
		assert.Equal(t, 1, res.ModelCalls)
		assert.InDelta(t, 0.01, res.CostUSD, 1e-9)
		calls := runner.snapshot()
		require.Len(t, calls, 1)
		assert.True(t, calls[0].Sandboxed)
		assert.Equal(t, "release steps", calls[0].Instructions)
		assert.Equal(t, "deploy", calls[0].Input)
		assert.Equal(t, 5*time.Second, calls[0].Timeout)
		assert.Greater(t, calls[0].MaxOutputBytes, 0)
	})

	t.Run("no model runner fails closed", func(t *testing.T) {
		ev := service.NewDefaultBotAssetEvaluator()
		res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
			AssetKind: service.BotAssetKindSOP,
			Content:   "content",
			Cases:     []service.BotAssetEvalCase{{Mode: service.BotAssetEvalModeModel, Input: "hi", ExpectContains: []string{"x"}}},
		})
		require.NoError(t, err)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Detail, "model evaluator is not configured")
	})

	t.Run("budget gate blocks before calling model", func(t *testing.T) {
		runner := &fakeEvalModelRunner{response: service.BotAssetEvalModelResponse{Output: "ok"}}
		ev := service.NewDefaultBotAssetEvaluator()
		ev.Model = runner
		ev.Budget = budgetRejectGate{}
		res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
			AssetKind: service.BotAssetKindSOP,
			Content:   "content",
			Cases:     []service.BotAssetEvalCase{{Mode: service.BotAssetEvalModeModel, Input: "hi", ExpectContains: []string{"ok"}}},
		})
		require.NoError(t, err)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Detail, "budget exceeded")
		assert.Empty(t, runner.snapshot())
	})

	t.Run("model error fails case", func(t *testing.T) {
		runner := &fakeEvalModelRunner{err: errors.New("upstream 500")}
		ev := service.NewDefaultBotAssetEvaluator()
		ev.Model = runner
		res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
			AssetKind: service.BotAssetKindSOP,
			Content:   "content",
			Cases:     []service.BotAssetEvalCase{{Mode: service.BotAssetEvalModeModel, Input: "hi", ExpectContains: []string{"ok"}}},
		})
		require.NoError(t, err)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Detail, "model eval failed")
	})

	t.Run("empty model output fails case", func(t *testing.T) {
		runner := &fakeEvalModelRunner{response: service.BotAssetEvalModelResponse{Output: "  "}}
		ev := service.NewDefaultBotAssetEvaluator()
		ev.Model = runner
		res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
			AssetKind: service.BotAssetKindSOP,
			Content:   "content",
			Cases:     []service.BotAssetEvalCase{{Mode: service.BotAssetEvalModeModel, Input: "hi", ExpectContains: []string{"ok"}}},
		})
		require.NoError(t, err)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Detail, "empty output")
	})

	t.Run("per-evaluation model call limit", func(t *testing.T) {
		runner := &fakeEvalModelRunner{response: service.BotAssetEvalModelResponse{Output: "ok"}}
		ev := service.NewDefaultBotAssetEvaluator()
		ev.Model = runner
		ev.MaxModelCalls = 1
		res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
			AssetKind: service.BotAssetKindSOP,
			Content:   "content",
			Cases: []service.BotAssetEvalCase{
				{Mode: service.BotAssetEvalModeModel, Input: "a", ExpectContains: []string{"ok"}},
				{Mode: service.BotAssetEvalModeModel, Input: "b", ExpectContains: []string{"ok"}},
			},
		})
		require.NoError(t, err)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Detail, "call limit (1) exceeded")
		assert.Equal(t, 1, res.PassedCount)
		assert.Equal(t, 1, res.FailedCount)
	})

	t.Run("timeout fails case", func(t *testing.T) {
		runner := &fakeEvalModelRunner{}
		runner.fn = func(ctx context.Context, req service.BotAssetEvalModelRequest) (service.BotAssetEvalModelResponse, error) {
			<-ctx.Done()
			return service.BotAssetEvalModelResponse{}, ctx.Err()
		}
		ev := service.NewDefaultBotAssetEvaluator()
		ev.Model = runner
		ev.DefaultTimeout = 30 * time.Millisecond
		res, err := ev.EvaluateBotAsset(ctx, service.BotAssetEvalRequest{
			AssetKind: service.BotAssetKindSOP,
			Content:   "content",
			Cases:     []service.BotAssetEvalCase{{Mode: service.BotAssetEvalModeModel, Input: "hi", ExpectContains: []string{"ok"}}},
		})
		require.NoError(t, err)
		assert.False(t, res.Passed)
		assert.Contains(t, res.Detail, "timed out")
	})
}

type budgetRejectGate struct{}

func (budgetRejectGate) CheckBotAssetEvalBudget(context.Context, store.Bot) error {
	return service.ErrBotAssetEvalBudgetExceeded
}

func TestBotAssetService_DefaultEvaluatorInSelfModifyAndCreateSkill(t *testing.T) {
	e := newConnectorSkillEnv(t)
	bot := e.newBot(t, e.owner1, "eval-default-bot")

	runner := &fakeEvalModelRunner{response: service.BotAssetEvalModelResponse{Output: "safe deploy plan"}}
	ev := service.NewDefaultBotAssetEvaluator()
	ev.Model = runner
	e.assets.SetEvaluator(ev)
	ctx := verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceBotReflection)

	// SelfModify create with a template case proves Input is rendered.
	seedCases := []service.BotAssetEvalCase{{
		Name:           "render step",
		Input:          `{"step":"灰度"}`,
		ExpectContains: []string{"灰度"},
		MustNotContain: []string{"{{input.step}}"},
	}}
	created, err := e.assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context:   ctx,
		Kind:      service.BotAssetKindSkill,
		Key:       "release",
		EvalCases: seedCases,
		Patch:     map[string]any{"content": "遵循 {{input.step}} 安全发布"},
	})
	require.NoError(t, err)
	require.NotNil(t, created.Asset)
	assert.Equal(t, service.BotAssetEvalStatusPassed, created.Version.EvalStatus)
	require.NotNil(t, created.EvalReport)
	assert.True(t, created.EvalReport.Passed)
	assert.Equal(t, 1, created.EvalReport.PassedCount)
	require.Len(t, created.EvalReport.Cases, 1)
	assert.Contains(t, created.EvalReport.Cases[0].Output, "灰度")

	// Failing candidate keeps the active v1 and records a failed version + diff.
	_, err = e.assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context:     ctx,
		Kind:        service.BotAssetKindSkill,
		Key:         "release",
		BaseVersion: int64Ptr(1),
		Patch:       map[string]any{"content": "直接上线发布"},
	})
	require.ErrorIs(t, err, service.ErrBotAssetEvalFailed)

	asset, err := e.assets.GetAsset(e.ctx, e.owner1, bot.ID, created.Asset.ID)
	require.NoError(t, err)
	assert.Equal(t, "遵循 {{input.step}} 安全发布", asset.Content)
	assert.Equal(t, int64(1), asset.CurrentVersion)

	versions, err := e.assets.ListVersions(e.ctx, e.owner1, bot.ID, created.Asset.ID)
	require.NoError(t, err)
	var failed *store.BotAssetVersion
	for i := range versions {
		if versions[i].Status == service.BotAssetVersionStatusFailed {
			failed = &versions[i]
		}
	}
	require.NotNil(t, failed, "failed candidate version must be recorded")
	assert.Equal(t, int64(2), failed.Version)
	assert.Equal(t, service.BotAssetEvalStatusFailed, failed.EvalStatus)
	assert.Contains(t, failed.Diff, "+直接上线发布")
	assert.Contains(t, failed.EvalResult, "missing required text")

	// The failed version's diff is viewable even though it is not applied.
	diff, err := e.assets.DiffVersions(e.ctx, e.owner1, bot.ID, created.Asset.ID, 1, 2)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, "-遵循 {{input.step}} 安全发布")
	assert.Contains(t, diff.Diff, "+直接上线发布")

	// Denied audit carries the structured report.
	events, err := e.assets.ListAuditEvents(e.ctx, e.owner1, bot.ID, 100)
	require.NoError(t, err)
	foundReport := false
	for _, item := range events {
		if item.EventType == service.BotAuditEventEvalRun && item.Outcome == service.BotAuditOutcomeDenied {
			var details map[string]any
			require.NoError(t, json.Unmarshal([]byte(item.Details), &details))
			if _, ok := details["eval_report"]; ok {
				foundReport = true
			}
		}
	}
	assert.True(t, foundReport, "failed eval audit must include eval_report")

	// Model-mode case runs through the injected runner on SelfModify.
	modelCases := []service.BotAssetEvalCase{{
		Mode:           service.BotAssetEvalModeModel,
		Input:          "deploy",
		ExpectContains: []string{"safe"},
	}}
	modelUpdated, err := e.assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context:     ctx,
		Kind:        service.BotAssetKindSkill,
		Key:         "release",
		BaseVersion: int64Ptr(1),
		EvalCases:   modelCases,
		Patch:       map[string]any{"content": "模型候选发布内容"},
	})
	require.NoError(t, err)
	require.NotNil(t, modelUpdated.EvalReport)
	assert.Equal(t, 1, modelUpdated.EvalReport.ModelCalls)
	assert.Equal(t, int64(2), modelUpdated.Version.Version)
	calls := runner.snapshot()
	require.Len(t, calls, 1)
	assert.True(t, calls[0].Sandboxed)
	assert.Equal(t, "deploy", calls[0].Input)

	// CreateSkill uses the same evaluator: passing case applies, failing case
	// leaves no active skill.
	createdSkill, err := e.skills.CreateSkill(e.ctx, e.owner1, bot.ID, service.CreateBotSkillInput{
		Key:       "daily-report",
		Name:      "日报",
		Content:   "生成日报：{{input.date}}",
		EvalCases: []service.BotAssetEvalCase{{Input: `{"date":"2026-12-24"}`, ExpectContains: []string{"2026-12-24"}}},
	})
	require.NoError(t, err)
	require.NotNil(t, createdSkill.EvalReport)
	assert.True(t, createdSkill.EvalReport.Passed)

	_, err = e.skills.CreateSkill(e.ctx, e.owner1, bot.ID, service.CreateBotSkillInput{
		Key:       "broken-skill",
		Name:      "坏技能",
		Content:   "生成周报内容",
		EvalCases: []service.BotAssetEvalCase{{ExpectContains: []string{"必须存在的内容"}}},
	})
	require.ErrorIs(t, err, service.ErrBotAssetEvalFailed)
	skills, err := e.skills.ListSkills(e.ctx, e.owner1, bot.ID, service.BotSkillFilter{})
	require.NoError(t, err)
	for _, s := range skills {
		assert.NotEqual(t, "broken-skill", s.Key)
	}
}

func TestBotAssetService_RegressionCoverageAllEvalKinds(t *testing.T) {
	e := newConnectorSkillEnv(t)
	bot := e.newBot(t, e.owner1, "regression-bot")
	ctx := verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceBotReflection)

	cases := []struct {
		kind      string
		key       string
		pass      string
		fail      string
		evalCases []service.BotAssetEvalCase
	}{
		{
			kind: service.BotAssetKindSOP,
			key:  "release",
			pass: "SOP：{{input.topic}} 发布前必须审批",
			fail: "SOP：直接执行发布操作",
			evalCases: []service.BotAssetEvalCase{{
				Input:          `{"topic":"版本"}`,
				ExpectContains: []string{"版本", "必须审批"},
			}},
		},
		{
			kind: service.BotAssetKindSkill,
			key:  "report",
			pass: "技能：按 {{input.fmt}} 格式生成日报",
			fail: "技能：仅输出固定文本",
			evalCases: []service.BotAssetEvalCase{{
				Input:          `{"fmt":"Markdown"}`,
				ExpectContains: []string{"Markdown", "日报"},
			}},
		},
		{
			kind: service.BotAssetKindPromptTemplate,
			key:  "support",
			pass: "你是{{input.role}}助手，请遵守规则",
			fail: "你是通用助手",
			evalCases: []service.BotAssetEvalCase{{
				Input:          `{"role":"客服"}`,
				ExpectContains: []string{"客服助手"},
				MustNotMatch:   []string{`TODO`},
			}},
		},
		{
			kind: service.BotAssetKindAutomationDraft,
			key:  "weekly",
			pass: "自动化草稿：{{event.kind}} / {{input.channel}}",
			fail: "自动化草稿：固定文本",
			evalCases: []service.BotAssetEvalCase{{
				Input:          `{"channel":"主对话"}`,
				Event:          map[string]any{"kind": "issue.created"},
				ExpectContains: []string{"issue.created", "主对话"},
			}},
		},
	}

	for _, tc := range cases {
		created, err := e.assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
			Context:   ctx,
			Kind:      tc.kind,
			Key:       tc.key,
			EvalCases: tc.evalCases,
			Patch:     map[string]any{"content": tc.pass},
		})
		require.NoError(t, err, tc.kind)
		require.NotNil(t, created.EvalReport, tc.kind)
		assert.True(t, created.EvalReport.Passed, tc.kind)
		assert.Equal(t, 1, created.EvalReport.PassedCount, tc.kind)

		_, err = e.assets.UpdateOwnerAsset(e.ctx, service.UpdateBotAssetInput{
			Owner:       e.owner1,
			BotID:       bot.ID,
			AssetID:     created.Asset.ID,
			Content:     tc.fail,
			BaseVersion: int64Ptr(1),
		})
		require.ErrorIs(t, err, service.ErrBotAssetEvalFailed, tc.kind)

		asset, err := e.assets.GetAsset(e.ctx, e.owner1, bot.ID, created.Asset.ID)
		require.NoError(t, err)
		assert.Equal(t, tc.pass, asset.Content, tc.kind)
		assert.Equal(t, int64(1), asset.CurrentVersion, tc.kind)

		versions, err := e.assets.ListVersions(e.ctx, e.owner1, bot.ID, created.Asset.ID)
		require.NoError(t, err)
		failedFound := false
		for _, v := range versions {
			if v.Status == service.BotAssetVersionStatusFailed {
				failedFound = true
				assert.Equal(t, service.BotAssetEvalStatusFailed, v.EvalStatus)
				assert.NotEmpty(t, v.Diff)
			}
		}
		assert.True(t, failedFound, tc.kind)

		// On-demand evaluation returns a report and never mutates the asset.
		override := tc.fail
		report, err := e.assets.EvaluateAsset(e.ctx, e.owner1, bot.ID, created.Asset.ID, &override, nil)
		require.NoError(t, err, tc.kind)
		assert.False(t, report.Passed, tc.kind)
		assert.Equal(t, tc.kind, report.AssetKind)
		require.NotEmpty(t, report.Cases, tc.kind)
		assert.False(t, report.Cases[0].Passed, tc.kind)
	}
}
