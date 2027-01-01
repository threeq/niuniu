package service_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSceneSelectionEnv(t *testing.T, wireLayers bool) (*botTestEnv, store.Bot) {
	t.Helper()
	e := newBotTestEnv(t)
	if wireLayers {
		projector := service.NewSceneProjector(e.db, e.dataDir, nil, nil, nil, nil)
		layers := service.NewSceneLayerService(e.db, projector)
		e.wsSvc.SetSceneLayerService(layers)
		e.svc.SetSceneLayerService(layers)
	}
	bot := e.newBot(t, e.owner1, "scene-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID, e.p2.ID}
		in.Settings = `{"cli_type":"claude","env_provider_mode":"none"}`
	})
	return e, bot
}

func createSelectableScene(t *testing.T, e *botTestEnv, owner service.OwnerRef, slug, name, desc string, tags []string, def service.SceneDefinition) store.Scene {
	t.Helper()
	defJSON, err := json.Marshal(def)
	require.NoError(t, err)
	tagsJSON, err := json.Marshal(tags)
	require.NoError(t, err)
	sc, err := e.q.CreateScene(e.ctx, store.CreateSceneParams{
		OwnerType: owner.Type, OwnerID: owner.ID,
		Slug: slug, DisplayName: name, Description: desc, Tags: string(tagsJSON),
		Source: "user", SourceSlug: slug, Definition: string(defJSON), ContentHash: "hash-" + slug, Enabled: 1,
	})
	require.NoError(t, err)
	return sc
}

func attachDefaultScene(t *testing.T, e *botTestEnv, projectID, sceneID int64, position int64) {
	t.Helper()
	_, err := e.q.AttachProjectDefault(e.ctx, store.AttachProjectDefaultParams{
		ProjectID: projectID, SceneID: sceneID, Position: position,
	})
	require.NoError(t, err)
}

func taskSceneSelectionFromMetadata(t *testing.T, raw string) service.TaskSceneSelection {
	t.Helper()
	var wrapper struct {
		SceneSelection service.TaskSceneSelection `json:"scene_selection"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &wrapper))
	return wrapper.SceneSelection
}

func selectionItemsBySceneID(sel service.TaskSceneSelection) map[int64]service.TaskSceneSelectionItem {
	out := map[int64]service.TaskSceneSelectionItem{}
	for _, it := range sel.Items {
		out[it.SceneID] = it
	}
	return out
}

func attachedSceneSet(t *testing.T, e *botTestEnv, wsID int64) map[int64]bool {
	t.Helper()
	rows, err := e.q.ListAttachedSceneIDs(e.ctx, wsID)
	require.NoError(t, err)
	out := map[int64]bool{}
	for _, r := range rows {
		if r.Valid {
			out[r.Int64] = true
		}
	}
	return out
}

func keywordSceneDef(keyword string, weight int) service.SceneDefinition {
	return service.SceneDefinition{
		Match: service.MatchRules{
			Rules: []service.MatchRule{{
				Signal: "task.has_keyword",
				Args:   map[string]any{"keywords": []any{keyword}},
				Weight: weight,
			}},
		},
	}
}

type mockTaskSceneSelector struct {
	mu   sync.Mutex
	reqs []service.TaskSceneSemanticRequest
	res  service.TaskSceneSemanticResult
	err  error
	fn   func(ctx context.Context, req service.TaskSceneSemanticRequest) (service.TaskSceneSemanticResult, error)
}

func (m *mockTaskSceneSelector) SelectTaskScenes(ctx context.Context, req service.TaskSceneSemanticRequest) (service.TaskSceneSemanticResult, error) {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	m.mu.Unlock()
	if m.fn != nil {
		return m.fn(ctx, req)
	}
	return m.res, m.err
}

func (m *mockTaskSceneSelector) requests() []service.TaskSceneSemanticRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]service.TaskSceneSemanticRequest, len(m.reqs))
	copy(out, m.reqs)
	return out
}

func createTaskEnvProvider(t *testing.T, e *botTestEnv, owner service.OwnerRef, name, group, baseURL string) store.EnvProvider {
	t.Helper()
	p, err := e.q.CreateEnvProvider(e.ctx, store.CreateEnvProviderParams{
		Name: name, Platform: "custom", BaseUrls: `{"anthropic":"` + baseURL + `"}`,
		ApiKey: "sk-" + name, Model: "model-" + name, GroupName: group, Enabled: 1,
		OwnerType: owner.Type, OwnerID: owner.ID, Slug: name,
	})
	require.NoError(t, err)
	return p
}

func TestTaskSceneSelection_RuleOnlyFallbackIsStableAndAttaches(t *testing.T) {
	e, bot := newSceneSelectionEnv(t, true)
	weekly := createSelectableScene(t, e, e.owner1, "weekly-report", "运营周报助手",
		"撰写运营周报与复盘总结", []string{"report", "writing"}, keywordSceneDef("周报", 30))
	unrelated := createSelectableScene(t, e, e.owner1, "pipeline", "流水线搭建",
		"构建持续集成流水线脚本", []string{"ci"}, service.SceneDefinition{})
	terminalScene := createSelectableScene(t, e, e.owner1, "terminal-helper", "终端助手",
		"交互式终端辅助", []string{"shell"}, service.SceneDefinition{
			Match: service.MatchRules{Rules: []service.MatchRule{{Signal: "task.type_is", Args: map[string]any{"type": "terminal"}, Weight: 20}}},
		})

	// No provider configured anywhere -> semantic phase skipped, rule fallback.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "帮我写一篇运营周报",
		Metadata: `{"description":"总结本周运营数据与下周计划"}`,
	})
	require.NoError(t, err)

	sel := taskSceneSelectionFromMetadata(t, task.Metadata)
	assert.Equal(t, service.TaskSceneSelectionModeAuto, sel.Mode)
	assert.True(t, sel.FallbackUsed)
	assert.Equal(t, "provider_binding_none", sel.FallbackReason)
	items := selectionItemsBySceneID(sel)
	weeklyItem, ok := items[weekly.ID]
	require.True(t, ok, "expected weekly report scene selected by rules: %+v", sel.Items)
	assert.Equal(t, service.TaskSceneSourceRule, weeklyItem.Source)
	assert.NotEmpty(t, weeklyItem.Reason)
	require.NotNil(t, weeklyItem.Confidence)
	assert.Greater(t, *weeklyItem.Confidence, 0.0)
	require.NotNil(t, weeklyItem.Attached)
	assert.True(t, *weeklyItem.Attached)
	assert.NotContains(t, items, unrelated.ID)
	assert.NotContains(t, items, terminalScene.ID)

	// The selected scene was attached to the task workspace via scene layers.
	attached := attachedSceneSet(t, e, task.ID)
	assert.True(t, attached[weekly.ID])
	assert.False(t, attached[unrelated.ID])

	// Deterministic: a second identical task produces the same selection.
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "帮我写一篇运营周报",
		Metadata: `{"description":"总结本周运营数据与下周计划"}`,
	})
	require.NoError(t, err)
	sel2 := taskSceneSelectionFromMetadata(t, task2.Metadata)
	require.Len(t, sel2.Items, len(sel.Items))
	for i := range sel.Items {
		assert.Equal(t, sel.Items[i].SceneID, sel2.Items[i].SceneID)
		assert.Equal(t, sel.Items[i].Source, sel2.Items[i].Source)
	}

	// task.type_is signal: terminal preview picks the terminal scene.
	preview, err := e.svc.PreviewTaskSceneSelection(e.ctx, e.owner1, bot.ID, service.TaskSceneSelectionInput{
		Title: "打开本地终端排查环境", TaskType: service.BotTaskTypeTerminal, ProjectID: int64Ptr(e.p1.ID),
	})
	require.NoError(t, err)
	pItems := selectionItemsBySceneID(preview)
	termItem, ok := pItems[terminalScene.ID]
	require.True(t, ok, "expected terminal scene candidate: %+v", preview.Items)
	assert.Equal(t, service.TaskSceneSourceRule, termItem.Source)
}

func TestTaskSceneSelection_ExplicitSceneIDsAndAutoToggle(t *testing.T) {
	e, _ := newSceneSelectionEnv(t, true)
	bot := e.newBot(t, e.owner1, "explicit-scene-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"cli_type":"claude","env_provider_mode":"none"}`
	})
	defaultScene := createSelectableScene(t, e, e.owner1, "default-doc", "默认文档", "默认文档场景", []string{"doc"}, service.SceneDefinition{})
	explicitScene := createSelectableScene(t, e, e.owner1, "explicit-mail", "邮件助手", "处理往来邮件", []string{"mail"}, service.SceneDefinition{})
	otherOwnerScene := createSelectableScene(t, e, e.owner2, "other-secret", "他人场景", "不应被跨 Owner 使用", []string{"secret"}, service.SceneDefinition{})
	attachDefaultScene(t, e, e.p1.ID, defaultScene.ID, 0)

	// Explicit scene + auto enabled (default): default baseline stays, explicit
	// is added once, and a duplicate default in scene_ids is not repeated.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "处理一下资料 zzz",
		SceneIDs: []int64{explicitScene.ID, defaultScene.ID},
	})
	require.NoError(t, err)
	sel := taskSceneSelectionFromMetadata(t, task.Metadata)
	assert.Equal(t, service.TaskSceneSelectionModeExplicit, sel.Mode)
	assert.Len(t, sel.Items, 2)
	items := selectionItemsBySceneID(sel)
	assert.Equal(t, service.TaskSceneSourceDefault, items[defaultScene.ID].Source)
	assert.Equal(t, service.TaskSceneSourceExplicit, items[explicitScene.ID].Source)
	attached := attachedSceneSet(t, e, task.ID)
	assert.True(t, attached[defaultScene.ID])
	assert.True(t, attached[explicitScene.ID])
	assert.False(t, attached[otherOwnerScene.ID])

	// Explicit scene + auto disabled: mode disabled, explicit + default only.
	disabled := false
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "周报任务",
		Metadata: `{"description":"写周报"}`, SceneIDs: []int64{explicitScene.ID},
		AutoSceneSelection: &disabled,
	})
	require.NoError(t, err)
	sel2 := taskSceneSelectionFromMetadata(t, task2.Metadata)
	assert.Equal(t, service.TaskSceneSelectionModeDisabled, sel2.Mode)
	assert.False(t, sel2.FallbackUsed)
	assert.Len(t, sel2.Items, 2)
	items2 := selectionItemsBySceneID(sel2)
	assert.Equal(t, service.TaskSceneSourceDefault, items2[defaultScene.ID].Source)
	assert.Equal(t, service.TaskSceneSourceExplicit, items2[explicitScene.ID].Source)

	// Auto disabled without explicit scenes: only the project default baseline.
	noExplicit, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "普通任务",
		AutoSceneSelection: &disabled,
	})
	require.NoError(t, err)
	sel3 := taskSceneSelectionFromMetadata(t, noExplicit.Metadata)
	assert.Equal(t, service.TaskSceneSelectionModeDisabled, sel3.Mode)
	require.Len(t, sel3.Items, 1)
	assert.Equal(t, defaultScene.ID, sel3.Items[0].SceneID)
	assert.Equal(t, service.TaskSceneSourceDefault, sel3.Items[0].Source)

	// Cross-owner / unknown explicit scene ids are rejected.
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "越权场景",
		SceneIDs: []int64{otherOwnerScene.ID},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, service.ErrTaskSceneNotAccessible))

	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "不存在场景",
		SceneIDs: []int64{999999},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, service.ErrTaskSceneNotAccessible))
}

func TestTaskSceneSelection_SemanticMockFiltersCandidatesLimitsAndConfidence(t *testing.T) {
	e, _ := newSceneSelectionEnv(t, true)
	provider := createTaskEnvProvider(t, e, e.owner1, "proj-prov", "", "https://proj.example.test")
	require.NoError(t, e.q.SetProjectEnvProvider(e.ctx, store.SetProjectEnvProviderParams{
		ID: e.p1.ID, EnvProviderID: sql.NullInt64{Int64: provider.ID, Valid: true},
	}))
	// Inherit mode (legacy settings without mode) uses the project default provider.
	inheritBot := e.newBot(t, e.owner1, "inherit-scene-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"cli_type":"claude"}`
	})

	s1 := createSelectableScene(t, e, e.owner1, "report-a", "周报助手A", "撰写周报", []string{"report"}, keywordSceneDef("周报", 20))
	s2 := createSelectableScene(t, e, e.owner1, "report-b", "周报助手B", "撰写周报", []string{"report"}, keywordSceneDef("周报", 25))
	s3 := createSelectableScene(t, e, e.owner1, "report-c", "周报助手C", "撰写周报", []string{"report"}, keywordSceneDef("周报", 15))
	s4 := createSelectableScene(t, e, e.owner1, "unrelated-d", "无关场景D", "别的东西", []string{"misc"}, service.SceneDefinition{})

	mock := &mockTaskSceneSelector{
		res: service.TaskSceneSemanticResult{
			SceneIDs: []int64{999999, s2.ID, s1.ID, s3.ID, s4.ID},
			Items: []service.TaskSceneSemanticItem{
				{SceneID: s2.ID, Reason: "最贴合周报写作", Confidence: 0.92},
				{SceneID: s1.ID, Reason: "也可用于周报", Confidence: 0.81},
				{SceneID: s3.ID, Reason: "置信度很高但超过数量上限", Confidence: 0.99},
				{SceneID: 999999, Reason: "不存在", Confidence: 0.99},
				{SceneID: s4.ID, Reason: "不在候选内", Confidence: 0.99},
			},
			Summary: "选择最贴合的两个周报场景",
		},
	}
	e.svc.SetTaskSceneSemanticSelector(mock)

	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: inheritBot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "帮我写一篇运营周报",
	})
	require.NoError(t, err)
	sel := taskSceneSelectionFromMetadata(t, task.Metadata)
	assert.Equal(t, service.TaskSceneSelectionModeAuto, sel.Mode)
	assert.False(t, sel.FallbackUsed)
	assert.Equal(t, "选择最贴合的两个周报场景", sel.Summary)

	items := selectionItemsBySceneID(sel)
	require.Contains(t, items, s2.ID)
	require.Contains(t, items, s1.ID)
	assert.NotContains(t, items, s3.ID, "auto scenes must be capped")
	assert.NotContains(t, items, s4.ID)
	assert.NotContains(t, items, int64(999999))
	assert.Equal(t, service.TaskSceneSourceLLM, items[s2.ID].Source)
	assert.Equal(t, "最贴合周报写作", items[s2.ID].Reason)
	require.NotNil(t, items[s2.ID].Confidence)
	assert.InDelta(t, 0.92, *items[s2.ID].Confidence, 0.001)
	// LLM-selected scenes are attached too.
	attached := attachedSceneSet(t, e, task.ID)
	assert.True(t, attached[s2.ID])
	assert.True(t, attached[s1.ID])

	reqs := mock.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "claude", reqs[0].CLIType)
	assert.Contains(t, reqs[0].Env, "ANTHROPIC_BASE_URL=https://proj.example.test")
	assert.Contains(t, reqs[0].Env, "ANTHROPIC_AUTH_TOKEN=sk-proj-prov")
	candIDs := map[int64]bool{}
	for _, c := range reqs[0].Candidates {
		candIDs[c.SceneID] = true
	}
	assert.True(t, candIDs[s1.ID])
	assert.True(t, candIDs[s2.ID])
	assert.False(t, candIDs[s4.ID], "unrelated scene should not be a rule candidate")

	// Explicit scene_ids with auto enabled still combine the explicit scene
	// with the semantic pick.
	e.svc.SetTaskSceneSemanticSelector(&mockTaskSceneSelector{
		res: service.TaskSceneSemanticResult{
			SceneIDs: []int64{s2.ID},
			Items:    []service.TaskSceneSemanticItem{{SceneID: s2.ID, Reason: "贴合任务", Confidence: 0.9}},
		},
	})
	comboTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: inheritBot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "帮我写一篇运营周报",
		SceneIDs: []int64{s4.ID},
	})
	require.NoError(t, err)
	comboSel := taskSceneSelectionFromMetadata(t, comboTask.Metadata)
	assert.Equal(t, service.TaskSceneSelectionModeExplicit, comboSel.Mode)
	assert.False(t, comboSel.FallbackUsed)
	comboItems := selectionItemsBySceneID(comboSel)
	assert.Equal(t, service.TaskSceneSourceExplicit, comboItems[s4.ID].Source)
	assert.Equal(t, service.TaskSceneSourceLLM, comboItems[s2.ID].Source)

	// Restore the first mock for the remaining sub-cases.
	e.svc.SetTaskSceneSemanticSelector(mock)

	// Low-confidence model output falls back to rules.
	mockLow := &mockTaskSceneSelector{
		res: service.TaskSceneSemanticResult{
			SceneIDs: []int64{s2.ID},
			Items:    []service.TaskSceneSemanticItem{{SceneID: s2.ID, Reason: "不确定", Confidence: 0.2}},
		},
	}
	e.svc.SetTaskSceneSemanticSelector(mockLow)
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: inheritBot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "帮我写一篇运营周报",
	})
	require.NoError(t, err)
	sel2 := taskSceneSelectionFromMetadata(t, task2.Metadata)
	assert.True(t, sel2.FallbackUsed)
	assert.Equal(t, "invalid_model_output", sel2.FallbackReason)
	require.NotEmpty(t, sel2.Items)
	for _, it := range sel2.Items {
		assert.Equal(t, service.TaskSceneSourceRule, it.Source)
	}

	// Model error falls back to rules too.
	e.svc.SetTaskSceneSemanticSelector(&mockTaskSceneSelector{err: errors.New("cli timeout")})
	task3, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: inheritBot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "帮我写一篇运营周报",
	})
	require.NoError(t, err)
	sel3 := taskSceneSelectionFromMetadata(t, task3.Metadata)
	assert.True(t, sel3.FallbackUsed)
	assert.Equal(t, "model_error", sel3.FallbackReason)
	require.Len(t, sel3.Items, 2)
	for _, it := range sel3.Items {
		assert.Equal(t, service.TaskSceneSourceRule, it.Source)
	}

	// Empty-but-valid model result means "no extra scene needed" (no fallback).
	e.svc.SetTaskSceneSemanticSelector(&mockTaskSceneSelector{res: service.TaskSceneSemanticResult{Summary: "无需额外场景"}})
	task4, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: inheritBot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "帮我写一篇运营周报",
	})
	require.NoError(t, err)
	sel4 := taskSceneSelectionFromMetadata(t, task4.Metadata)
	assert.False(t, sel4.FallbackUsed)
	assert.Empty(t, sel4.Items)
	assert.Equal(t, "无需额外场景", sel4.Summary)
}

func TestTaskSceneSelection_ProviderBindingThreeStateAndGroup(t *testing.T) {
	e, _ := newSceneSelectionEnv(t, true)
	projProvider := createTaskEnvProvider(t, e, e.owner1, "proj-prov", "", "https://proj.example.test")
	explicitProvider := createTaskEnvProvider(t, e, e.owner1, "explicit-prov", "", "https://explicit.example.test")
	groupProvider := createTaskEnvProvider(t, e, e.owner1, "group-prov", "team-a", "https://group.example.test")
	require.NoError(t, e.q.SetProjectEnvProvider(e.ctx, store.SetProjectEnvProviderParams{
		ID: e.p1.ID, EnvProviderID: sql.NullInt64{Int64: projProvider.ID, Valid: true},
	}))
	scene := createSelectableScene(t, e, e.owner1, "weekly-report", "运营周报助手", "撰写周报", []string{"report"}, keywordSceneDef("周报", 30))

	newBot := func(name, settings string) store.Bot {
		return e.newBot(t, e.owner1, name, func(in *service.CreateBotInput) {
			in.DefaultProjectID = int64Ptr(e.p1.ID)
			in.ProjectIDs = []int64{e.p1.ID}
			in.Settings = settings
		})
	}
	runTask := func(botID int64) (service.TaskSceneSelection, service.TaskSceneSemanticRequest, bool) {
		mock := &mockTaskSceneSelector{
			res: service.TaskSceneSemanticResult{
				SceneIDs: []int64{scene.ID},
				Items:    []service.TaskSceneSemanticItem{{SceneID: scene.ID, Reason: "周报场景", Confidence: 0.9}},
			},
		}
		e.svc.SetTaskSceneSemanticSelector(mock)
		task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
			Owner: e.owner1, BotID: botID, ProjectID: int64Ptr(e.p1.ID),
			TaskType: service.BotTaskTypeAgent, Title: "写周报",
		})
		require.NoError(t, err)
		sel := taskSceneSelectionFromMetadata(t, task.Metadata)
		reqs := mock.requests()
		if len(reqs) == 0 {
			return sel, service.TaskSceneSemanticRequest{}, false
		}
		return sel, reqs[0], true
	}

	t.Run("inherit uses project default provider", func(t *testing.T) {
		bot := newBot("inherit-bot", `{"cli_type":"claude","env_provider_mode":"inherit"}`)
		sel, req, called := runTask(bot.ID)
		require.True(t, called)
		assert.False(t, sel.FallbackUsed)
		assert.Contains(t, req.Env, "ANTHROPIC_BASE_URL=https://proj.example.test")
	})

	t.Run("explicit provider overrides project default", func(t *testing.T) {
		bot := newBot("explicit-bot", `{"cli_type":"claude","env_provider_mode":"provider","env_provider_id":`+fmt.Sprintf("%d", explicitProvider.ID)+`}`)
		sel, req, called := runTask(bot.ID)
		require.True(t, called)
		assert.False(t, sel.FallbackUsed)
		assert.Contains(t, req.Env, "ANTHROPIC_BASE_URL=https://explicit.example.test")
	})

	t.Run("group picks group member", func(t *testing.T) {
		bot := newBot("group-bot", `{"cli_type":"claude","env_provider_mode":"group","env_provider_group":"team-a"}`)
		sel, req, called := runTask(bot.ID)
		require.True(t, called)
		assert.False(t, sel.FallbackUsed)
		assert.Contains(t, req.Env, "ANTHROPIC_BASE_URL=https://group.example.test")
	})

	t.Run("none opts out of semantic selection", func(t *testing.T) {
		bot := newBot("none-bot", `{"cli_type":"claude","env_provider_mode":"none"}`)
		sel, _, called := runTask(bot.ID)
		assert.False(t, called, "semantic selector must not run when provider binding is none")
		assert.True(t, sel.FallbackUsed)
		assert.Equal(t, "provider_binding_none", sel.FallbackReason)
		for _, it := range sel.Items {
			assert.Equal(t, service.TaskSceneSourceRule, it.Source)
		}
		_ = groupProvider
	})
}

func TestTaskSceneSelection_PreviewIsReadOnlyAndRespectsOwner(t *testing.T) {
	e, bot := newSceneSelectionEnv(t, true)
	defaultScene := createSelectableScene(t, e, e.owner1, "default-doc", "默认文档", "默认文档场景", []string{"doc"}, service.SceneDefinition{})
	weekly := createSelectableScene(t, e, e.owner1, "weekly-report", "运营周报助手", "撰写周报", []string{"report"}, keywordSceneDef("周报", 30))
	explicit := createSelectableScene(t, e, e.owner1, "explicit-mail", "邮件助手", "处理往来邮件", []string{"mail"}, service.SceneDefinition{})
	attachDefaultScene(t, e, e.p1.ID, defaultScene.ID, 0)

	sessionsBefore := countSessions(t, e)
	layersBefore := countSceneLayers(t, e)

	in := service.TaskSceneSelectionInput{
		Title:       "帮我写一篇运营周报",
		Description: "总结本周数据",
		TaskType:    service.BotTaskTypeAgent,
		ProjectID:   int64Ptr(e.p1.ID),
	}
	first, err := e.svc.PreviewTaskSceneSelection(e.ctx, e.owner1, bot.ID, in)
	require.NoError(t, err)
	second, err := e.svc.PreviewTaskSceneSelection(e.ctx, e.owner1, bot.ID, in)
	require.NoError(t, err)
	assert.Equal(t, first.Mode, second.Mode)
	assert.Equal(t, len(first.Items), len(second.Items))
	for i := range first.Items {
		assert.Equal(t, first.Items[i].SceneID, second.Items[i].SceneID)
		assert.Equal(t, first.Items[i].Source, second.Items[i].Source)
		assert.Nil(t, first.Items[i].Attached, "preview must not attach scenes")
	}
	items := selectionItemsBySceneID(first)
	assert.Equal(t, service.TaskSceneSourceDefault, items[defaultScene.ID].Source)
	assert.Equal(t, service.TaskSceneSourceRule, items[weekly.ID].Source)
	assert.NotEmpty(t, first.Candidates)

	assert.Equal(t, sessionsBefore, countSessions(t, e), "preview must not create tasks/workspaces")
	assert.Equal(t, layersBefore, countSceneLayers(t, e), "preview must not write scene layers")

	// Explicit preview.
	explicitSel, err := e.svc.PreviewTaskSceneSelection(e.ctx, e.owner1, bot.ID, service.TaskSceneSelectionInput{
		Title: "准备会议材料", TaskType: service.BotTaskTypeAgent, ProjectID: int64Ptr(e.p1.ID),
		SceneIDs: []int64{explicit.ID},
	})
	require.NoError(t, err)
	assert.Equal(t, service.TaskSceneSelectionModeExplicit, explicitSel.Mode)
	assert.Contains(t, selectionItemsBySceneID(explicitSel), explicit.ID)

	// Disabled preview.
	disabled := false
	disabledSel, err := e.svc.PreviewTaskSceneSelection(e.ctx, e.owner1, bot.ID, service.TaskSceneSelectionInput{
		Title: "帮我写一篇运营周报", TaskType: service.BotTaskTypeAgent, ProjectID: int64Ptr(e.p1.ID),
		AutoSceneSelection: &disabled,
	})
	require.NoError(t, err)
	assert.Equal(t, service.TaskSceneSelectionModeDisabled, disabledSel.Mode)
	assert.Len(t, disabledSel.Items, 1)
	assert.Equal(t, defaultScene.ID, disabledSel.Items[0].SceneID)

	// Invalid explicit scene id is rejected.
	_, err = e.svc.PreviewTaskSceneSelection(e.ctx, e.owner1, bot.ID, service.TaskSceneSelectionInput{
		Title: "x", TaskType: service.BotTaskTypeAgent, ProjectID: int64Ptr(e.p1.ID),
		SceneIDs: []int64{999999},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, service.ErrTaskSceneNotAccessible))

	// Another owner cannot preview this Bot.
	_, err = e.svc.PreviewTaskSceneSelection(e.ctx, e.owner2, bot.ID, in)
	require.Error(t, err)
	assert.True(t, errors.Is(err, service.ErrBotNotFound))
	assert.Equal(t, sessionsBefore, countSessions(t, e))
}

func TestTaskSceneSelection_AttachUnavailableStillCreatesTask(t *testing.T) {
	e, bot := newSceneSelectionEnv(t, false) // no scene layer service wired
	weekly := createSelectableScene(t, e, e.owner1, "weekly-report", "运营周报助手", "撰写周报", []string{"report"}, keywordSceneDef("周报", 30))

	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "写周报",
	})
	require.NoError(t, err, "scene attach failure must not fail task creation")
	sel := taskSceneSelectionFromMetadata(t, task.Metadata)
	items := selectionItemsBySceneID(sel)
	it, ok := items[weekly.ID]
	require.True(t, ok)
	require.NotNil(t, it.Attached)
	assert.False(t, *it.Attached)
	assert.NotEmpty(t, it.AttachError)
}

func countSessions(t *testing.T, e *botTestEnv) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n))
	return n
}

func countSceneLayers(t *testing.T, e *botTestEnv) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM session_scene_layers`).Scan(&n))
	return n
}
