package service_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotMemoryEvaluation_HitRateUsesWindow(t *testing.T) {
	env := newBotTestEnv(t)
	bot := env.newBot(t, env.owner1, "window-hit-bot")
	memories := service.NewBotMemoryService(env.q, env.db)
	obs := service.NewBotObservabilityService(env.q, env.db)

	historical, err := memories.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "historical only memory",
	})
	require.NoError(t, err)
	_, err = memories.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "never used memory",
	})
	require.NoError(t, err)

	old := time.Now().UTC().AddDate(0, 0, -30).Format("2006-01-02 15:04:05")
	_, err = env.db.Exec(`UPDATE bot_memories SET last_used_at = ? WHERE id = ?`, old, historical.Memory.ID)
	require.NoError(t, err)

	evaluation, err := obs.GetEvaluation(env.ctx, env.owner1, bot.ID, 7)
	require.NoError(t, err)
	assert.Equal(t, 2, evaluation.Memory.TotalActive)
	assert.Equal(t, 1, evaluation.Memory.Used, "historical used stays visible for reference")
	assert.Equal(t, 0, evaluation.Memory.UsedInWindow)
	assert.InDelta(t, 0.0, evaluation.Memory.HitRate, 1e-9,
		"hit rate must reflect usage inside the window, not historical ever-used")

	_, err = env.db.Exec(`UPDATE bot_memories SET last_used_at = CURRENT_TIMESTAMP WHERE id = ?`, historical.Memory.ID)
	require.NoError(t, err)
	evaluation, err = obs.GetEvaluation(env.ctx, env.owner1, bot.ID, 7)
	require.NoError(t, err)
	assert.Equal(t, 1, evaluation.Memory.UsedInWindow)
	assert.InDelta(t, 0.5, evaluation.Memory.HitRate, 1e-9)
}

func TestBotMemoryEvaluation_RecallAndInjectionAuditMetrics(t *testing.T) {
	env := newBotTestEnv(t)
	bot := env.newBot(t, env.owner1, "recall-audit-bot")
	memories := service.NewBotMemoryService(env.q, env.db)
	ctxSvc := service.NewBotContextService(env.q, memories)
	obs := service.NewBotObservabilityService(env.q, env.db)

	for i := 0; i < 3; i++ {
		_, err := memories.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: fmt.Sprintf("release checklist step %d", i),
		})
		require.NoError(t, err)
	}

	assembled, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
		Query: "release checklist", BudgetTokens: 2000,
	})
	require.NoError(t, err)
	require.Len(t, assembled.Memories, 3)

	// A budget that omits the memory section recalls but does not inject.
	tight, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
		Query: "release checklist", BudgetTokens: 5,
	})
	require.NoError(t, err)
	require.Empty(t, tight.Memories)

	evaluation, err := obs.GetEvaluation(env.ctx, env.owner1, bot.ID, 7)
	require.NoError(t, err)
	assert.Equal(t, 2, evaluation.Memory.RecallEventsInWindow)
	assert.Equal(t, 6, evaluation.Memory.RecalledInWindow)
	assert.Equal(t, 2, evaluation.Memory.InjectionEventsInWindow)
	assert.Equal(t, 3, evaluation.Memory.InjectedInWindow)
	assert.InDelta(t, 0.5, evaluation.Memory.InjectionRate, 1e-9)
	assert.Greater(t, evaluation.Memory.AvgRecallLatencyMs, 0.0)
	assert.Equal(t, service.BotMemoryRecallLatencyBudgetMs, evaluation.Memory.RecallLatencyBudgetMs)

	events, err := env.q.ListBotAuditEvents(env.ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID, Limit: 100,
	})
	require.NoError(t, err)
	var recallEvents, injectEvents int
	for _, ev := range events {
		switch ev.EventType {
		case service.BotAuditEventMemoryRecall:
			recallEvents++
			assert.Contains(t, ev.Details, `"recalled"`)
			assert.Contains(t, ev.Details, `"duration_ms"`)
		case service.BotAuditEventMemoryInject:
			injectEvents++
			assert.Contains(t, ev.Details, `"injected"`)
		}
	}
	assert.Equal(t, 2, recallEvents)
	assert.Equal(t, 2, injectEvents)

	// Slow recalls are flagged by the audit details and surfaced as an alert.
	_, err = env.q.CreateBotAuditEvent(env.ctx, store.CreateBotAuditEventParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
		EventType: service.BotAuditEventMemoryRecall, Actor: service.BotAssetActorSystem,
		SourceType: service.BotMemoryRecallSource, Outcome: service.BotAuditOutcomeAllowed,
		Details: fmt.Sprintf(`{"recalled":1,"duration_ms":%d,"slow":true}`,
			service.BotMemoryRecallLatencyBudgetMs+50),
	})
	require.NoError(t, err)

	evaluation, err = obs.GetEvaluation(env.ctx, env.owner1, bot.ID, 7)
	require.NoError(t, err)
	assert.Equal(t, 1, evaluation.Memory.SlowRecallsInWindow)
	assert.GreaterOrEqual(t, evaluation.Memory.MaxRecallLatencyMs, float64(service.BotMemoryRecallLatencyBudgetMs+50))
	var slowAlert *service.BotAnomalyAlert
	for i := range evaluation.Alerts {
		if evaluation.Alerts[i].ID == "memory_recall_slow" {
			slowAlert = &evaluation.Alerts[i]
		}
	}
	require.NotNil(t, slowAlert, "slow recall must raise a monitoring alert")
	assert.Equal(t, "warning", slowAlert.Severity)
	assert.Equal(t, 1, slowAlert.Count)
}
