package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotContextRuntime_SOPInjectionScopeAndOpsConfig(t *testing.T) {
	env, assets := newBotAssetEnv(t)
	memSvc := service.NewBotMemoryService(env.q, env.db)
	ctxSvc := service.NewBotContextService(env.q, memSvc)
	ctxSvc.SetAssetResolver(assets.ContextResolver())

	bot := env.newBot(t, env.owner1, "sop-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(env.p1.ID)
		in.ProjectIDs = []int64{env.p1.ID, env.p2.ID}
	})

	_, err := assets.CreateOwnerAsset(env.ctx, service.CreateBotAssetInput{
		Owner: env.owner1, BotID: bot.ID, Kind: service.BotAssetKindSOP, Key: "deploy",
		Name: "发布流程", Content: "SOP-DEPLOY: 发布前先跑 smoke tests", Scope: "bot",
	})
	require.NoError(t, err)
	_, err = assets.CreateOwnerAsset(env.ctx, service.CreateBotAssetInput{
		Owner: env.owner1, BotID: bot.ID, Kind: service.BotAssetKindSOP, Key: "p2-runbook",
		Name: "P2 手册", Content: "SOP-P2-ONLY: 仅 p2 使用", Scope: "project", ProjectID: int64Ptr(env.p2.ID),
	})
	require.NoError(t, err)

	// Main chat: bot-scoped SOP only.
	mainRes, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
	})
	require.NoError(t, err)
	assert.Contains(t, mainRes.Prompt, "SOP-DEPLOY")
	assert.NotContains(t, mainRes.Prompt, "SOP-P2-ONLY")
	assert.Contains(t, mainRes.Prompt, "## SOP（标准作业流程）")
	assert.NotEmpty(t, mainRes.Digest)

	// Task in p1: bot-scoped only.
	p1Res, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceTask,
		ProjectID: int64Ptr(env.p1.ID), TaskDescription: "发布 p1",
	})
	require.NoError(t, err)
	assert.Contains(t, p1Res.Prompt, "SOP-DEPLOY")
	assert.NotContains(t, p1Res.Prompt, "SOP-P2-ONLY")

	// Task in p2: bot + p2 SOP.
	p2Res, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceTask,
		ProjectID: int64Ptr(env.p2.ID), TaskDescription: "发布 p2",
	})
	require.NoError(t, err)
	assert.Contains(t, p2Res.Prompt, "SOP-DEPLOY")
	assert.Contains(t, p2Res.Prompt, "SOP-P2-ONLY")

	// ops_config takes effect at runtime: disable SOP injection + set budget/memory.
	_, err = assets.CreateOwnerAsset(env.ctx, service.CreateBotAssetInput{
		Owner: env.owner1, BotID: bot.ID, Kind: service.BotAssetKindOpsConfig, Key: "default",
		Content: `{"context_include_sops":false,"context_budget_tokens":640,"context_max_memories":2}`,
	})
	require.NoError(t, err)
	for i := 0; i < 4; i++ {
		_, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: strings.Repeat("memory detail ", 6) + string(rune('a'+i)),
		})
		require.NoError(t, err)
	}
	opCfgRes, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
	})
	require.NoError(t, err)
	assert.Equal(t, 640, opCfgRes.BudgetTokens)
	assert.LessOrEqual(t, opCfgRes.UsedTokens, 640)
	assert.NotContains(t, opCfgRes.Prompt, "SOP-DEPLOY")
	assert.LessOrEqual(t, len(opCfgRes.Memories), 2)

	// Explicit per-call budget overrides ops_config.
	overrideRes, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat, BudgetTokens: 900,
	})
	require.NoError(t, err)
	assert.Equal(t, 900, overrideRes.BudgetTokens)
}

func TestBotTaskPromptTemplateRenderingAndScope(t *testing.T) {
	env, assets := newBotAssetEnv(t)
	bot := env.newBot(t, env.owner1, "tpl-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(env.p1.ID)
		in.ProjectIDs = []int64{env.p1.ID, env.p2.ID}
	})
	_, err := assets.CreateOwnerAsset(env.ctx, service.CreateBotAssetInput{
		Owner: env.owner1, BotID: bot.ID, Kind: service.BotAssetKindPromptTemplate, Key: "task-tpl",
		Content: "项目 {{project.name}} 任务 {{task.title}}: {{input.goal}}", Scope: "bot",
	})
	require.NoError(t, err)
	_, err = assets.CreateOwnerAsset(env.ctx, service.CreateBotAssetInput{
		Owner: env.owner1, BotID: bot.ID, Kind: service.BotAssetKindPromptTemplate, Key: "p2-tpl",
		Content: "P2模板 {{task.title}}", Scope: "project", ProjectID: int64Ptr(env.p2.ID),
	})
	require.NoError(t, err)

	// Explicit prompt_template_key renders task metadata.
	task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "修复登录",
		PromptTemplateKey: "task-tpl", TemplateInput: map[string]any{"goal": "测试全绿"},
	})
	require.NoError(t, err)
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(task.Metadata), &meta))
	want := "项目 p1 任务 修复登录: 测试全绿"
	assert.Equal(t, want, meta["description"])
	assert.Equal(t, want, meta["rendered_prompt"])
	assert.Equal(t, "task-tpl", meta["prompt_template_key"])
	assert.Equal(t, float64(1), meta["prompt_template_version"])

	// ops_config task_default_prompt_template_key applies when no key is given.
	_, err = assets.CreateOwnerAsset(env.ctx, service.CreateBotAssetInput{
		Owner: env.owner1, BotID: bot.ID, Kind: service.BotAssetKindOpsConfig, Key: "default",
		Content: `{"task_default_prompt_template_key":"task-tpl"}`,
	})
	require.NoError(t, err)
	defaultTask, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "默认模板任务",
		Metadata: `{"template_input":{"goal":"默认渲染"}}`,
	})
	require.NoError(t, err)
	var defaultMeta map[string]any
	require.NoError(t, json.Unmarshal([]byte(defaultTask.Metadata), &defaultMeta))
	assert.Equal(t, "项目 p1 任务 默认模板任务: 默认渲染", defaultMeta["description"])

	// Project-scoped template cannot be used for another project.
	_, err = env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "越界模板", PromptTemplateKey: "p2-tpl",
	})
	require.ErrorIs(t, err, service.ErrBotPromptTemplateScopeDenied)

	// Matching project succeeds.
	p2Task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p2.ID),
		TaskType: service.BotTaskTypeAgent, Title: "P2任务", PromptTemplateKey: "p2-tpl",
	})
	require.NoError(t, err)
	assert.Contains(t, p2Task.Metadata, "P2模板 P2任务")

	// Missing template fails closed.
	_, err = env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "缺模板", PromptTemplateKey: "missing",
	})
	require.ErrorIs(t, err, service.ErrBotPromptTemplateNotFound)
}

func TestBotAutomationRuntime_TemplateSOPAndOpsConfig(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	bot := e.newBot(t, e.owner1, "runtime-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	seed := func(kind, key, content string) {
		t.Helper()
		existing, gerr := e.q.GetBotAssetByKindKey(e.ctx, store.GetBotAssetByKindKeyParams{
			BotID: bot.ID, Kind: kind, Key: key,
		})
		if gerr == nil {
			_, err := d.assets.UpdateOwnerAsset(e.ctx, service.UpdateBotAssetInput{
				Owner: e.owner1, BotID: bot.ID, AssetID: existing.ID, Content: content,
				BaseVersion: &existing.CurrentVersion,
			})
			require.NoError(t, err)
			return
		}
		_, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
			Owner: e.owner1, BotID: bot.ID, Kind: kind, Key: key, Content: content,
		})
		require.NoError(t, err)
	}
	seed(service.BotAssetKindPromptTemplate, "weekly-tpl",
		"周报 {{automation.name}} {{event.kind}} {{input.region}}")
	seed(service.BotAssetKindSOP, "runbook", "执行步骤: {{input.step}}")

	// send_main_message renders a prompt_template (empty message falls back to it).
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Weekly", "", `{}`,
		`{"type":"send_main_message","prompt_template_key":"weekly-tpl","input":{"region":"华东"}}`, nil)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
		EventKind: "issue.created",
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	require.Equal(t, 1, d.main.count())
	assert.Equal(t, "周报 Weekly issue.created 华东", d.main.calls[0].Content)
	assert.Contains(t, res.Run.Details, `"prompt_template_key":"weekly-tpl"`)
	assert.Contains(t, res.Run.Details, `"prompt_template_version":1`)

	// create_task renders template into task metadata.
	taskAuto := e.createAuto(t, e.owner1, bot.ID, nil, "TaskTpl", "", `{}`,
		`{"type":"create_task","task_type":"agent","title":"模板任务","prompt_template_key":"weekly-tpl","input":{"region":"华北"}}`, nil)
	res, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, taskAuto.ID, service.TriggerBotAutomationInput{
		EventKind: "manual",
	})
	require.NoError(t, err)
	require.NotNil(t, res.Task)
	assert.Contains(t, res.Task.Metadata, `"description":"周报 TaskTpl manual 华北"`)
	// Agent task auto-start delivers the rendered task brief to the workspace.
	require.Equal(t, 2, d.main.count())
	assert.Contains(t, d.main.calls[1].Content, "模板任务")
	assert.Contains(t, d.main.calls[1].Content, "周报 TaskTpl manual 华北")

	// update_ops_draft uses prompt_template for draft content.
	seed(service.BotAssetKindAutomationDraft, "seed", `{"action_spec":{"type":"send_main_message","message":"seed"}}`)
	seed(service.BotAssetKindPromptTemplate, "ops-tpl", "草稿 {{event.kind}} {{input.topic}}")
	draftAuto := e.createAuto(t, e.owner1, bot.ID, nil, "OpsDraft", "", `{}`,
		`{"type":"update_ops_draft","asset_kind":"automation_draft","asset_key":"generated","prompt_template_key":"ops-tpl","input":{"topic":"周报"}}`, nil)
	res, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, draftAuto.ID, service.TriggerBotAutomationInput{
		EventKind: "issue.created",
	})
	require.NoError(t, err)
	asset, err := e.q.GetBotAssetByKindKey(e.ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: service.BotAssetKindAutomationDraft, Key: "generated",
	})
	require.NoError(t, err)
	assert.Equal(t, "草稿 issue.created 周报", asset.Content)

	// call_sop renders and delivers the SOP to the main conversation.
	sopAuto := e.createAuto(t, e.owner1, bot.ID, nil, "Runbook", "", `{}`,
		`{"type":"call_sop","sop_key":"runbook","input":{"step":"备份数据库"}}`, nil)
	res, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, sopAuto.ID, service.TriggerBotAutomationInput{
		EventKind: "manual",
	})
	require.NoError(t, err)
	require.Equal(t, 3, d.main.count())
	assert.Equal(t, "执行步骤: 备份数据库", d.main.calls[2].Content)
	assert.Contains(t, res.Run.Details, `"sop_key":"runbook"`)

	// Missing SOP is a failed run with a clear error.
	badSOP := e.createAuto(t, e.owner1, bot.ID, nil, "BadSOP", "", `{}`,
		`{"type":"call_sop","sop_key":"missing"}`, nil)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, badSOP.ID, service.TriggerBotAutomationInput{})
	require.ErrorIs(t, err, service.ErrBotAutomationSOPNotFound)

	// ops_config automation limits are read at runtime: max_runs_per_hour=1
	// caps an automation that declares no limits.
	seed(service.BotAssetKindOpsConfig, "default", `{"automation_max_runs_per_hour":1}`)
	limited := e.createAuto(t, e.owner1, bot.ID, nil, "Limited", "", `{}`,
		`{"type":"send_main_message","message":"ping"}`, nil)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, limited.ID, service.TriggerBotAutomationInput{IdempotencyKey: "lim-1"})
	require.NoError(t, err)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, limited.ID, service.TriggerBotAutomationInput{IdempotencyKey: "lim-2"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, service.ErrBotAutomationRateLimited), "err=%v", err)

	// ops_config automation_default_prompt_template_key applies to create_task.
	seed(service.BotAssetKindOpsConfig, "default", `{"automation_default_prompt_template_key":"weekly-tpl"}`)
	defaultAuto := e.createAuto(t, e.owner1, bot.ID, nil, "DefaultTpl", "", `{}`,
		`{"type":"create_task","task_type":"agent","title":"默认模板自动化任务"}`, nil)
	res, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, defaultAuto.ID, service.TriggerBotAutomationInput{
		EventKind: "manual",
	})
	require.NoError(t, err)
	require.NotNil(t, res.Task)
	assert.Contains(t, res.Task.Metadata, `"automation_prompt_template_key":"weekly-tpl"`)
}

func TestBotAutomationDraftPromotion(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	bot := e.newBot(t, e.owner1, "draft-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	draft := `{"name":"每周周报","project_id":` + itoaStore(e.p1.ID) + `,` +
		`"schedule_spec":{"type":"cron","cron":"0 9 * * 1"},` +
		`"action_spec":{"type":"send_main_message","message":"周报 {{event.kind}}"},"enabled":true}`
	createRes, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
		Owner: e.owner1, BotID: bot.ID, Kind: service.BotAssetKindAutomationDraft, Key: "weekly",
		Name: "weekly", Content: draft,
	})
	require.NoError(t, err)
	assetID := createRes.Asset.ID

	promoted, err := e.autos.PromoteAutomationDraft(e.ctx, e.owner1, bot.ID, assetID)
	require.NoError(t, err)
	assert.True(t, promoted.Created)
	assert.Equal(t, "每周周报", promoted.Automation.Name)
	assert.True(t, promoted.Automation.ProjectID.Valid)
	assert.Equal(t, e.p1.ID, promoted.Automation.ProjectID.Int64)
	assert.Equal(t, int64(1), promoted.DraftVersion)
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(promoted.Draft.Metadata), &meta))
	assert.Equal(t, float64(promoted.Automation.ID), meta["promoted_automation_id"])
	assert.Equal(t, float64(1), meta["promoted_asset_version"])
	_, registered := e.sched.cronExpr(promoted.Automation.ID)
	assert.True(t, registered, "promoted automation schedule must be registered")

	// Same draft version is idempotent.
	again, err := e.autos.PromoteAutomationDraft(e.ctx, e.owner1, bot.ID, assetID)
	require.NoError(t, err)
	assert.False(t, again.Created)
	assert.Equal(t, promoted.Automation.ID, again.Automation.ID)
	list, err := e.autos.List(e.ctx, e.owner1, bot.ID, service.BotAutomationListFilter{})
	require.NoError(t, err)
	assert.Len(t, list, 1)

	// Editing the draft and promoting again updates the same formal automation.
	updatedDraft := `{"name":"每周周报 v2","project_id":` + itoaStore(e.p1.ID) + `,` +
		`"schedule_spec":{"type":"cron","cron":"0 10 * * 1"},` +
		`"action_spec":{"type":"send_main_message","message":"周报 v2"},"enabled":true}`
	_, err = d.assets.UpdateOwnerAsset(e.ctx, service.UpdateBotAssetInput{
		Owner: e.owner1, BotID: bot.ID, AssetID: assetID, Content: updatedDraft,
	})
	require.NoError(t, err)
	updated, err := e.autos.PromoteAutomationDraft(e.ctx, e.owner1, bot.ID, assetID)
	require.NoError(t, err)
	assert.False(t, updated.Created)
	assert.Equal(t, promoted.Automation.ID, updated.Automation.ID)
	assert.Equal(t, "每周周报 v2", updated.Automation.Name)
	assert.Equal(t, int64(2), updated.DraftVersion)

	// Non-draft kind is rejected.
	otherRes, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
		Owner: e.owner1, BotID: bot.ID, Kind: service.BotAssetKindSOP, Key: "not-a-draft", Content: "x",
	})
	require.NoError(t, err)
	_, err = e.autos.PromoteAutomationDraft(e.ctx, e.owner1, bot.ID, otherRes.Asset.ID)
	require.ErrorIs(t, err, service.ErrBotAutomationDraftKind)

	// Invalid JSON draft is rejected without creating an automation.
	badRes, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
		Owner: e.owner1, BotID: bot.ID, Kind: service.BotAssetKindAutomationDraft, Key: "broken",
		Content: "not json",
	})
	require.NoError(t, err)
	_, err = e.autos.PromoteAutomationDraft(e.ctx, e.owner1, bot.ID, badRes.Asset.ID)
	require.ErrorIs(t, err, service.ErrBotAutomationDraftInvalid)

	// Cross-owner promotion is invisible.
	_, err = e.autos.PromoteAutomationDraft(e.ctx, e.owner2, bot.ID, assetID)
	require.Error(t, err)
}

func itoaStore(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

type fakeBotContextRefresher struct {
	mu           sync.Mutex
	workspaceIDs []int64
	err          error
}

func (f *fakeBotContextRefresher) RefreshBotContext(_ context.Context, workspaceID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceIDs = append(f.workspaceIDs, workspaceID)
	return f.err
}

func (f *fakeBotContextRefresher) snapshot() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]int64, len(f.workspaceIDs))
	copy(out, f.workspaceIDs)
	return out
}

func TestBotAssetChange_RefreshesMainAndTaskWorkspaces(t *testing.T) {
	env, assets := newBotAssetEnv(t)
	refresher := &fakeBotContextRefresher{}
	assets.SetContextRefresher(refresher)
	bot := env.newBot(t, env.owner1, "refresh-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(env.p1.ID)
	})
	require.True(t, bot.MainWorkspaceID.Valid)
	task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "刷新任务",
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)

	res, err := assets.SelfModify(env.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(env.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:    service.BotAssetKindSOP,
		Patch:   map[string]any{"content": "SOP v1"},
	})
	require.NoError(t, err)
	got := refresher.snapshot()
	assert.Contains(t, got, bot.MainWorkspaceID.Int64)
	assert.Contains(t, got, task.WorkspaceID.Int64)
	countAfterApply := len(got)

	// Untrusted pending proposal is not applied and must not trigger a refresh.
	ext := verifiedCtx(env.owner1, bot.ID, service.BotAssetSourceExternalWeb)
	ext.TriggerRef = "web:https://untrusted.example"
	pending, err := assets.SelfModify(env.ctx, service.SelfModifyBotAssetInput{
		Context: ext, Kind: service.BotAssetKindSOP, Key: "deploy",
		Patch: map[string]any{"content": "from web"},
	})
	require.NoError(t, err)
	require.True(t, pending.Pending)
	assert.Len(t, refresher.snapshot(), countAfterApply)

	// Rollback triggers another refresh.
	_, err = assets.RollbackAsset(env.ctx, env.owner1, bot.ID, res.Asset.ID, 1, "rollback")
	require.NoError(t, err)
	assert.Greater(t, len(refresher.snapshot()), countAfterApply)
}
