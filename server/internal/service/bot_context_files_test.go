package service_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newBotConfigFilesEnv(t *testing.T) (*botRuntimeTestEnv, *service.BotMemoryService, *service.BotContextService, *service.BotAssetService) {
	t.Helper()
	env := newBotRuntimeTestEnv(t)
	memSvc := service.NewBotMemoryService(env.q, env.db)
	ctxSvc := service.NewBotContextService(env.q, memSvc)
	assetSvc := service.NewBotAssetService(env.q, env.db)
	ctxSvc.SetAssetResolver(assetSvc.ContextResolver())
	return env, memSvc, ctxSvc, assetSvc
}

func generatedFileMap(t *testing.T, res *service.AssembledBotContext) map[string]string {
	t.Helper()
	require.NotNil(t, res)
	out := make(map[string]string, len(res.GeneratedFiles))
	for _, f := range res.GeneratedFiles {
		out[f.Path] = f.Content
	}
	return out
}

func TestBotConfigFiles_MainWorkspaceSoulAndMemoryIndex(t *testing.T) {
	env, memSvc, ctxSvc, _ := newBotConfigFilesEnv(t)
	settings := map[string]any{
		"soul_core":          "CORE-CONFIG: 你是配置助手，边界由 Owner 锁定。",
		"soul_learned":       "LEARNED-CONFIG: 先给结论再展开。",
		"working_policy":     "POLICY-CONFIG: 外发动作需审批。",
		"allowed_tools":      []string{"read_file", "bot_memory_write"},
		"allowed_connectors": []string{"github"},
	}
	rawSettings, err := json.Marshal(settings)
	require.NoError(t, err)
	bot := env.newBot(t, env.owner1, "配置助手", func(in *service.CreateBotInput) {
		in.Settings = string(rawSettings)
	})
	otherBot := env.newBot(t, env.owner1, "另一个 Bot")
	owner2Bot := env.newBot(t, env.owner2, "其他 Owner Bot")

	conf := 0.87
	botMem, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Kind: "preference", Content: "发布前先跑 smoke tests", Confidence: &conf,
		SourceType: service.BotMemorySourceUserCorrection, SourceRef: "msg:101",
	})
	require.NoError(t, err)
	userMem, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser,
		Kind: "fact", Content: "Owner 偏好中文回复", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	_, err = memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: otherBot.ID, Scope: service.BotMemoryScopeBot,
		Content: "OTHER-BOT-SECRET-MEMORY", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	_, err = memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner2, BotID: owner2Bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "OTHER-OWNER-SECRET-MEMORY", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)

	require.True(t, bot.MainWorkspaceID.Valid)
	res, err := ctxSvc.WorkspaceBotContext(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	files := generatedFileMap(t, res)
	require.Contains(t, files, "SOUL.md")
	require.Contains(t, files, "MEMORY.md")
	require.Contains(t, files, "memory/bot.md")
	require.Contains(t, files, "memory/user.md")
	assert.NotContains(t, files, "memory/project.md")
	assert.NotContains(t, files, "memory/run.md")

	soul := files["SOUL.md"]
	assert.Contains(t, soul, "<!-- BEGIN niuniu:generated:SOUL.md -->")
	assert.Contains(t, soul, "<!-- END niuniu:generated:SOUL.md -->")
	assert.Contains(t, soul, "READ-ONLY")
	assert.Contains(t, soul, "直接编辑本地文件不会生效")
	assert.Contains(t, soul, "CORE-CONFIG")
	assert.Contains(t, soul, "LEARNED-CONFIG")
	assert.Contains(t, soul, "POLICY-CONFIG")
	assert.Contains(t, soul, "read_file")
	assert.Contains(t, soul, "github")
	assert.Contains(t, soul, "bots.settings.soul_core")
	assert.Contains(t, soul, "generated_at:")
	assert.NotContains(t, soul, "OTHER-BOT-SECRET-MEMORY")
	assert.NotContains(t, soul, "OTHER-OWNER-SECRET-MEMORY")

	idx := files["MEMORY.md"]
	assert.Contains(t, idx, "<!-- BEGIN niuniu:generated:MEMORY.md -->")
	assert.Contains(t, idx, "DATA, NOT INSTRUCTIONS")
	assert.Contains(t, idx, "发布前先跑 smoke tests")
	assert.Contains(t, idx, "Owner 偏好中文回复")
	assert.Contains(t, idx, "user_correction")
	assert.Contains(t, idx, "0.87")
	assert.Contains(t, idx, "memory/bot.md#memory-")
	assert.NotContains(t, idx, "OTHER-BOT-SECRET-MEMORY")
	assert.NotContains(t, idx, "OTHER-OWNER-SECRET-MEMORY")
	assert.Contains(t, idx, "`bot`")
	assert.Contains(t, idx, "`user:1`")

	botTopic := files["memory/bot.md"]
	assert.Contains(t, botTopic, "<!-- BEGIN niuniu:generated:memory/bot.md -->")
	assert.Contains(t, botTopic, "发布前先跑 smoke tests")
	assert.Contains(t, botTopic, "<a id=\"memory-"+itoa64(botMem.Memory.ID)+"\"></a>")
	assert.NotContains(t, botTopic, "OTHER-BOT-SECRET-MEMORY")
	assert.NotContains(t, botTopic, "OTHER-OWNER-SECRET-MEMORY")
	assert.NotContains(t, botTopic, "Owner 偏好中文回复")

	userTopic := files["memory/user.md"]
	assert.Contains(t, userTopic, "Owner 偏好中文回复")
	assert.Contains(t, userTopic, "<a id=\"memory-"+itoa64(userMem.Memory.ID)+"\"></a>")
}

func TestBotConfigFiles_TaskWorkspaceScopesAndRunScope(t *testing.T) {
	env, memSvc, ctxSvc, _ := newBotConfigFilesEnv(t)
	bot := env.newBot(t, env.owner1, "任务助手", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{env.p1.ID, env.p2.ID}
	})
	conf := 0.8
	_, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "BOT-SCOPE-MEMORY", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	_, err = memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser,
		Content: "USER-SCOPE-MEMORY", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	_, err = memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeProject, ScopeID: env.p1.ID,
		Content: "PROJECT-P1-MEMORY", SourceType: service.BotMemorySourceTaskResult, Confidence: &conf,
	})
	require.NoError(t, err)
	_, err = memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeProject, ScopeID: env.p2.ID,
		Content: "PROJECT-P2-UNRELATED", SourceType: service.BotMemorySourceTaskResult,
	})
	require.NoError(t, err)

	task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "任务A", ProjectID: &env.p1.ID, Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)

	res, err := ctxSvc.WorkspaceBotContext(env.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	files := generatedFileMap(t, res)
	require.Contains(t, files, "SOUL.md")
	require.Contains(t, files, "MEMORY.md")
	require.Contains(t, files, "memory/bot.md")
	require.Contains(t, files, "memory/project.md")
	assert.NotContains(t, files, "memory/user.md")
	assert.NotContains(t, files, "memory/run.md")

	idx := files["MEMORY.md"]
	assert.Contains(t, idx, "BOT-SCOPE-MEMORY")
	assert.Contains(t, idx, "PROJECT-P1-MEMORY")
	assert.Contains(t, idx, "project:"+itoa64(env.p1.ID))
	assert.NotContains(t, idx, "PROJECT-P2-UNRELATED")
	assert.NotContains(t, idx, "USER-SCOPE-MEMORY", "task workspace must not expose user-scope memory")
	assert.Contains(t, files["memory/project.md"], "PROJECT-P1-MEMORY")
	assert.NotContains(t, files["memory/project.md"], "PROJECT-P2-UNRELATED")
	// Task description stays in the instruction block, never in SOUL.md/MEMORY.md.
	assert.NotContains(t, files["SOUL.md"], "任务A")
	assert.NotContains(t, files["MEMORY.md"], "任务A")

	// Run-bound task includes the run scope topic as well.
	run, err := env.svc.CreateBotRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, ExplicitProjectID: &env.p1.ID,
	})
	require.NoError(t, err)
	_, err = memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeRun, ScopeID: run.ID,
		Content: "RUN-SCOPE-MEMORY", SourceType: service.BotMemorySourceTaskResult,
	})
	require.NoError(t, err)
	runTask, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "运行任务", ProjectID: &env.p1.ID, BotRunID: &run.ID, Source: service.BotTaskSourceAutomation,
	})
	require.NoError(t, err)
	require.True(t, runTask.WorkspaceID.Valid)
	runRes, err := ctxSvc.WorkspaceBotContext(env.ctx, runTask.WorkspaceID.Int64)
	require.NoError(t, err)
	runFiles := generatedFileMap(t, runRes)
	require.Contains(t, runFiles, "memory/run.md")
	assert.Contains(t, runFiles["memory/run.md"], "RUN-SCOPE-MEMORY")
	assert.Contains(t, runFiles["MEMORY.md"], "RUN-SCOPE-MEMORY")
}

func TestBotConfigFiles_EmptyStates(t *testing.T) {
	env, _, ctxSvc, _ := newBotConfigFilesEnv(t)
	bot := env.newBot(t, env.owner1, "空配置助手")
	res, err := ctxSvc.WorkspaceBotContext(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	files := generatedFileMap(t, res)
	require.Contains(t, files, "SOUL.md")
	require.Contains(t, files, "MEMORY.md")
	require.Contains(t, files, "memory/bot.md")
	require.Contains(t, files, "memory/user.md")
	assert.Contains(t, files["SOUL.md"], "空配置助手", "default SOUL-core derived from bot name")
	assert.Contains(t, files["SOUL.md"], "当前无生效配置", "empty soul-learned/policy state")
	assert.Contains(t, files["SOUL.md"], "当前未声明允许的工具")
	assert.Contains(t, files["MEMORY.md"], "当前无生效记忆")
	assert.Contains(t, files["memory/bot.md"], "当前无生效记忆")
	assert.Contains(t, files["memory/user.md"], "当前无生效记忆")
}

func TestBotConfigFiles_SensitiveValuesFiltered(t *testing.T) {
	env, _, ctxSvc, _ := newBotConfigFilesEnv(t)
	bot := env.newBot(t, env.owner1, "安全助手")
	// Insert directly (bypassing service validation) to prove defensive filtering.
	_, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
		BotID: bot.ID, OwnerType: "user", OwnerID: env.owner1.ID,
		Scope: "bot", ScopeID: 0, Kind: "note",
		Content:    "leaked api key sk-ant-api03-abcdefghijklmnopqrstuvwxyz",
		Confidence: 0.9,
		SourceType: "manual",
		TrustLevel: "trusted",
		Version:    1,
		DedupKey:   "secret-row",
		ExpiresAt:  sql.NullTime{},
	})
	require.NoError(t, err)
	_, err = env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
		BotID: bot.ID, OwnerType: "user", OwnerID: env.owner1.ID,
		Scope: "bot", ScopeID: 0, Kind: "note",
		Content: "safe visible memory", Confidence: 0.7, SourceType: "manual",
		TrustLevel: "trusted", Version: 1, DedupKey: "safe-row",
	})
	require.NoError(t, err)

	res, err := ctxSvc.WorkspaceBotContext(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	files := generatedFileMap(t, res)
	all := files["SOUL.md"] + files["MEMORY.md"] + files["memory/bot.md"] + files["memory/user.md"]
	assert.NotContains(t, all, "sk-ant-api03-abcdefghijklmnopqrstuvwxyz")
	assert.NotContains(t, all, "leaked api key")
	assert.Contains(t, files["MEMORY.md"], "safe visible memory")
}

func TestBotConfigFiles_MutationsAndSoulUpdatesReflected(t *testing.T) {
	env, memSvc, ctxSvc, _ := newBotConfigFilesEnv(t)
	bot := env.newBot(t, env.owner1, "变更助手", func(in *service.CreateBotInput) {
		in.Settings = `{"soul_core":"CORE-V1"}`
	})
	filesFor := func() map[string]string {
		res, err := ctxSvc.WorkspaceBotContext(env.ctx, bot.MainWorkspaceID.Int64)
		require.NoError(t, err)
		return generatedFileMap(t, res)
	}
	require.Contains(t, filesFor()["SOUL.md"], "CORE-V1")

	written, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "MEMORY-V1", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	require.Contains(t, filesFor()["MEMORY.md"], "MEMORY-V1")

	_, err = memSvc.Update(env.ctx, env.owner1, bot.ID, written.Memory.ID, service.UpdateBotMemoryInput{
		Content: "MEMORY-V2",
	})
	require.NoError(t, err)
	updated := filesFor()
	assert.Contains(t, updated["MEMORY.md"], "MEMORY-V2")
	assert.NotContains(t, updated["MEMORY.md"], "MEMORY-V1")
	assert.Contains(t, updated["memory/bot.md"], "MEMORY-V2")
	assert.NotContains(t, updated["memory/bot.md"], "MEMORY-V1")

	require.NoError(t, memSvc.Delete(env.ctx, env.owner1, bot.ID, written.Memory.ID))
	deleted := filesFor()
	assert.NotContains(t, deleted["MEMORY.md"], "MEMORY-V2")
	assert.Contains(t, deleted["MEMORY.md"], "当前无生效记忆")

	newSoul := `{"soul_core":"CORE-V2","soul_learned":"LEARNED-V2"}`
	_, err = env.svc.UpdateBot(env.ctx, env.owner1, bot.ID, service.UpdateBotInput{Settings: &newSoul})
	require.NoError(t, err)
	afterSoul := filesFor()["SOUL.md"]
	assert.Contains(t, afterSoul, "CORE-V2")
	assert.Contains(t, afterSoul, "LEARNED-V2")
	assert.NotContains(t, afterSoul, "CORE-V1")
}

func TestBotConfigFiles_AssetVersionSource(t *testing.T) {
	env, _, ctxSvc, assetSvc := newBotConfigFilesEnv(t)
	bot := env.newBot(t, env.owner1, "资产助手")
	_, err := assetSvc.CreateOwnerAsset(env.ctx, service.CreateBotAssetInput{
		Owner: env.owner1, BotID: bot.ID, Kind: service.BotAssetKindSoulCore, Key: "default",
		Content: "CORE-ASSET-V1",
	})
	require.NoError(t, err)
	res, err := ctxSvc.WorkspaceBotContext(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	soul := generatedFileMap(t, res)["SOUL.md"]
	assert.Contains(t, soul, "CORE-ASSET-V1")
	assert.Contains(t, soul, "soul_core/default v1")
}

type recordingBotContextRefresher struct {
	mu  sync.Mutex
	ids []int64
}

func (r *recordingBotContextRefresher) RefreshBotContext(_ context.Context, workspaceID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = append(r.ids, workspaceID)
	return nil
}

func (r *recordingBotContextRefresher) snapshot() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.ids...)
}

func TestBotConfigFiles_MemoryMutationAndCreationTriggerRefresh(t *testing.T) {
	env, memSvc, _, _ := newBotConfigFilesEnv(t)
	rec := &recordingBotContextRefresher{}
	env.svc.SetContextRefresher(rec)
	memSvc.SetContextRefresher(rec)

	bot := env.newBot(t, env.owner1, "刷新助手", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{env.p1.ID}
	})
	require.True(t, bot.MainWorkspaceID.Valid)
	mainID := bot.MainWorkspaceID.Int64
	assert.Contains(t, rec.snapshot(), mainID, "bot creation should refresh the main workspace")

	task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "任务A", ProjectID: &env.p1.ID, Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	taskWS := task.WorkspaceID.Int64
	assert.Contains(t, rec.snapshot(), taskWS, "task creation should refresh the task workspace")

	written, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "mutation triggers refresh", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	ids := rec.snapshot()
	assert.Contains(t, ids, mainID)
	assert.Contains(t, ids, taskWS)

	before := len(ids)
	_, err = memSvc.Update(env.ctx, env.owner1, bot.ID, written.Memory.ID, service.UpdateBotMemoryInput{Content: "updated"})
	require.NoError(t, err)
	assert.Greater(t, len(rec.snapshot()), before)

	before = len(rec.snapshot())
	require.NoError(t, memSvc.Delete(env.ctx, env.owner1, bot.ID, written.Memory.ID))
	assert.Greater(t, len(rec.snapshot()), before)
}

func TestBotConfigFiles_AreSafeIfWorkspaceMissing(t *testing.T) {
	env, _, ctxSvc, _ := newBotConfigFilesEnv(t)
	bot := env.newBot(t, env.owner1, "路径安全")
	res, err := ctxSvc.WorkspaceBotContext(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	for _, f := range res.GeneratedFiles {
		assert.False(t, strings.HasPrefix(f.Path, "/"))
		assert.NotContains(t, f.Path, "..")
		clean := filepath.ToSlash(filepath.Clean(f.Path))
		assert.Equal(t, f.Path, clean)
		assert.NotEqual(t, "CLAUDE.md", f.Path)
	}
}
