package service_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotContextAssembler_TaskQueryUsesFullTaskContext(t *testing.T) {
	env, memSvc, ctxSvc := newBotContextEnv(t)
	bot := env.newBot(t, env.owner1, "task-query-bot")

	write := func(content string, conf float64) store.BotMemory {
		t.Helper()
		res, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeProject,
			ScopeID: env.p1.ID, Content: content, Confidence: floatPtr(conf),
		})
		require.NoError(t, err)
		return res.Memory
	}
	instructionMem := write("修复登录页时必须使用 OAuth2 回调并校验 state", 0.6)
	descMem := write("登录页构建失败先检查 pnpm 依赖锁文件", 0.6)
	unrelated := write("发布公告使用蓝色主题", 0.95)

	task, err := env.q.CreateSession(env.ctx, store.CreateSessionParams{
		BotID: sql.NullInt64{Int64: bot.ID, Valid: true}, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
		ProjectID: sql.NullInt64{Int64: env.p1.ID, Valid: true},
		Kind:      "agent",
		Title:     "处理登录问题",
		Status:    service.BotTaskStatusQueued,
		Source:    service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	require.NoError(t, env.q.UpdateSessionMetadata(env.ctx, store.UpdateSessionMetadataParams{
		Metadata: `{"description":"登录页构建失败","instructions":"必须检查 OAuth2 回调"}`, ID: task.ID,
	}))
	taskWS := task

	res, err := ctxSvc.WorkspaceBotContext(env.ctx, taskWS.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, service.BotContextSurfaceTask, res.Surface)
	assert.Contains(t, res.Prompt, "处理登录问题")
	assert.Contains(t, res.Prompt, "登录页构建失败")
	assert.Contains(t, res.Prompt, "必须检查 OAuth2 回调")
	// Both the description and instructions (not just the title) drive ranking.
	assert.Contains(t, res.Prompt, "OAuth2 回调")
	assert.Contains(t, res.Prompt, "pnpm 依赖锁文件")
	require.NotEmpty(t, res.Memories)
	assert.NotEqual(t, unrelated.ID, res.Memories[0].ID)
	assert.True(t, res.Memories[0].ID == instructionMem.ID || res.Memories[0].ID == descMem.ID)

	// A follow-up query on a task is combined with the task context instead of
	// replacing it with just the title.
	followUpMem := write("state 校验失败需记录审计日志", 0.7)
	followUp, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceTask,
		TaskID: &task.ID, Query: "审计日志怎么记",
	})
	require.NoError(t, err)
	require.NotEmpty(t, followUp.Memories)
	foundFollowUp := false
	for _, m := range followUp.Memories {
		if m.ID == followUpMem.ID {
			foundFollowUp = true
		}
	}
	assert.True(t, foundFollowUp, "follow-up query must participate in task retrieval")
	assert.Contains(t, followUp.Prompt, "处理登录问题")
	assert.Contains(t, followUp.Prompt, "审计日志")
}

func TestBotContextAssembler_TurnQueryAndFreshMemoryWithinSession(t *testing.T) {
	env, memSvc, ctxSvc := newBotContextEnv(t)
	bot := env.newBot(t, env.owner1, "turn-query-bot")
	write := func(content string) store.BotMemory {
		t.Helper()
		res, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Content: content,
		})
		require.NoError(t, err)
		return res.Memory
	}
	deploy := write("部署前必须运行 smoke tests")
	write("配色偏好是深色模式")

	// Turn 1: current user message drives retrieval for main chat.
	turn1, err := ctxSvc.WorkspaceBotContextForQuery(env.ctx, bot.MainSessionID.Int64, "部署前要做什么")
	require.NoError(t, err)
	require.NotEmpty(t, turn1.Memories)
	assert.Equal(t, deploy.ID, turn1.Memories[0].ID)
	assert.Contains(t, turn1.Prompt, "smoke tests")
	assert.Contains(t, turn1.TurnContext, "smoke tests")

	// A memory written mid-session is visible on the very next turn without
	// any restart or cache invalidation.
	fresh := write("回滚生产必须先通知值班群并关闭流量")
	turn2, err := ctxSvc.WorkspaceBotContextForQuery(env.ctx, bot.MainSessionID.Int64, "生产回滚要做什么")
	require.NoError(t, err)
	require.NotEmpty(t, turn2.Memories)
	assert.Equal(t, fresh.ID, turn2.Memories[0].ID)
	assert.Contains(t, turn2.Prompt, "值班群")
	assert.Contains(t, turn2.TurnContext, "值班群")
	assert.LessOrEqual(t, turn2.UsedTokens, service.DefaultBotContextBudgetTokens)

	// With no explicit query at spawn, the latest user message in the workspace
	// is used as the retrieval query.
	require.NoError(t, env.q.CreateSessionMessage(env.ctx, store.CreateSessionMessageParams{
		ID: "msg-latest-1", SessionID: bot.MainSessionID.Int64,
		Role: "user", Content: "生产回滚要做什么", MessageID: "m1", EventType: "text",
	}))
	fallback, err := ctxSvc.WorkspaceBotContext(env.ctx, bot.MainSessionID.Int64)
	require.NoError(t, err)
	require.NotEmpty(t, fallback.Memories)
	assert.Equal(t, fresh.ID, fallback.Memories[0].ID)
}

func TestBotContextAssembler_BudgetProtectsCoreAndRelevantMemory(t *testing.T) {
	env, memSvc, ctxSvc := newBotContextEnv(t)
	huge := strings.Repeat("无关背景材料 ", 800)
	bot := env.newBot(t, env.owner1, "budget-bot", func(in *service.CreateBotInput) {
		in.Settings = `{"soul_core":"CORE-IDENTITY: 保持身份与安全边界。","soul_learned":"` + huge + `","working_policy":"` + huge + `"}`
	})
	for i := 0; i < 30; i++ {
		_, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content:    "无关记忆条目 " + strings.Repeat("背景 ", 20) + string(rune('a'+i)),
			Confidence: floatPtr(0.99),
		})
		require.NoError(t, err)
	}
	relevant, err := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "支付回调必须幂等并校验签名", Confidence: floatPtr(0.5),
	})
	require.NoError(t, err)

	res, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
		Query: "支付回调签名怎么校验", TaskDescription: huge, BudgetTokens: 600,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, res.UsedTokens, 600)
	assert.Contains(t, res.Prompt, "CORE-IDENTITY")
	assert.Contains(t, res.Prompt, "支付回调")
	require.NotEmpty(t, res.Memories)
	assert.Equal(t, relevant.Memory.ID, res.Memories[0].ID)
}

type staticRelevanceProvider struct {
	scores map[int64]float64
	calls  int
}

func (p *staticRelevanceProvider) ScoreBotMemories(_ context.Context, _ string, _ []store.BotMemory) (map[int64]float64, error) {
	p.calls++
	return p.scores, nil
}

func TestBotMemoryService_CustomRelevanceProvider(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "provider-bot")
	write := func(content string) store.BotMemory {
		t.Helper()
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Content: content,
		})
		require.NoError(t, err)
		return res.Memory
	}
	low := write("普通记忆 A")
	high := write("普通记忆 B")

	provider := &staticRelevanceProvider{scores: map[int64]float64{high.ID: 1, low.ID: 0}}
	svc.SetRelevanceProvider(provider)
	hits, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "anything",
	})
	require.NoError(t, err)
	require.Len(t, hits, 2)
	assert.Equal(t, high.ID, hits[0].Memory.ID)
	assert.Equal(t, 1, provider.calls)

	// A failing provider degrades to neutral relevance instead of failing retrieval.
	svc.SetRelevanceProvider(failingRelevanceProvider{})
	hits, err = svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "anything",
	})
	require.NoError(t, err)
	assert.Len(t, hits, 2)

	// MinRelevance filters out candidates below the threshold.
	svc.SetRelevanceProvider(provider)
	hits, err = svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "anything", MinRelevance: 0.5,
	})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, high.ID, hits[0].Memory.ID)
}

type failingRelevanceProvider struct{}

func (failingRelevanceProvider) ScoreBotMemories(context.Context, string, []store.BotMemory) (map[int64]float64, error) {
	return nil, errors.New("boom")
}

type fixedEmbeddingProvider struct{}

func (fixedEmbeddingProvider) EmbedBotMemoryTexts(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, text := range texts {
		if strings.Contains(text, "语义目标") {
			out[i] = []float32{1, 0}
		} else if strings.Contains(text, "语义邻居") {
			out[i] = []float32{0.99, 0.01}
		} else {
			out[i] = []float32{0, 1}
		}
	}
	return out, nil
}

func TestBotMemoryService_EmbeddingFusion(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "embed-bot")
	write := func(content string) store.BotMemory {
		t.Helper()
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Content: content,
		})
		require.NoError(t, err)
		return res.Memory
	}
	write("完全无关的条目")
	semantic := write("语义邻居条目")
	svc.SetEmbeddingProvider(fixedEmbeddingProvider{})

	hits, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "语义目标",
	})
	require.NoError(t, err)
	require.NotEmpty(t, hits)
	assert.Equal(t, semantic.ID, hits[0].Memory.ID, "semantic neighbor must outrank unrelated memory")
	assert.Greater(t, hits[0].Relevance, 0.5)
}

func TestBotMemoryService_ChineseBigramAndLongCandidateRanking(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "cjk-bot")
	write := func(content string, conf float64) store.BotMemory {
		t.Helper()
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: content, Confidence: floatPtr(conf),
		})
		require.NoError(t, err)
		return res.Memory
	}
	for i := 0; i < 60; i++ {
		write("日常记录 "+strings.Repeat("杂项", 10)+string(rune('a'+i%26)), 0.95)
	}
	target := write("发布流程要求先完成回归测试并生成变更记录", 0.4)

	res, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "发布流程的回归测试", Limit: 5,
	})
	require.NoError(t, err)
	require.NotEmpty(t, res)
	assert.Equal(t, target.ID, res[0].Memory.ID)
	assert.Greater(t, res[0].Relevance, 0.8)
}
