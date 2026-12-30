package service_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newUnifiedEnv(t *testing.T) (*botTestEnv, *service.BotMemoryService, *service.UnifiedMemoryService) {
	t.Helper()
	env := newBotTestEnv(t)
	botMem := service.NewBotMemoryService(env.q, env.db)
	memSvc := service.NewMemoryService(env.q, env.db, "claude")
	unified := service.NewUnifiedMemoryService(env.q, env.db, botMem, memSvc)
	return env, botMem, unified
}

func TestUnifiedMemory_SingleWriteEntryAndScopeRetrieval(t *testing.T) {
	env, _, unified := newUnifiedEnv(t)
	bot := env.newBot(t, env.owner1, "unified-bot", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{env.p1.ID}
	})
	ws := env.newWorkspace(t, env.owner1, "ws-unified")
	wsID := ws.ID
	pid := env.p1.ID

	// Task-generated project memory routes to the shared project store.
	res, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, Origin: service.UnifiedOriginTask, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, ProjectID: &pid, WorkspaceID: &wsID,
		MemType: "decision", Title: "task-convention", Content: "Task produced convention: run lint",
		SourcePath: "server/internal/module.go",
	})
	require.NoError(t, err)
	assert.Equal(t, service.MemorySourceProjectStore, res.Source)
	require.NotNil(t, res.ProjectMemory)
	assert.Equal(t, "decision", res.ProjectMemory.MemType)

	// Bot long-term memory routes to bot_memories.
	conf := 0.9
	bRes, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Origin: service.UnifiedOriginBot, Scope: service.BotMemoryScopeBot,
		Content: "BOT-LONG-TERM: always smoke test before release", Confidence: &conf,
		SourceType: service.BotMemorySourceUserCorrection,
	})
	require.NoError(t, err)
	assert.Equal(t, service.MemorySourceBotStore, bRes.Source)
	require.NotNil(t, bRes.BotMemory)
	assert.Equal(t, int64(0), bRes.BotMemory.ScopeID)

	// Bot-authored project note routes to bot_memories project scope.
	pRes, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Origin: service.UnifiedOriginBot, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, Title: "shared-fact", Content: "Shared fact across systems",
	})
	require.NoError(t, err)
	assert.Equal(t, service.MemorySourceBotStore, pRes.Source)
	assert.Equal(t, service.BotMemoryScopeProject, pRes.Scope)

	// Same content also produced by a task: stored in project_store, deduped at retrieval.
	_, err = unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, Origin: service.UnifiedOriginTask, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, ProjectID: &pid, MemType: "note", Title: "shared-fact-task", Content: "Shared fact across systems",
	})
	require.NoError(t, err)

	// Same title, divergent content across stores -> conflict, both returned.
	_, err = unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, Origin: service.UnifiedOriginTask, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, ProjectID: &pid, MemType: "note", Title: "conflict-topic", Content: "Version A of topic",
	})
	require.NoError(t, err)
	_, err = unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Origin: service.UnifiedOriginBot, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, Title: "conflict-topic", Content: "Version B of topic",
	})
	require.NoError(t, err)

	// Secrets are rejected on the unified entry for every origin.
	_, err = unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, Origin: service.UnifiedOriginTask, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, ProjectID: &pid, Title: "leak", Content: "api key sk-ant-api03-abcdefghijklmnopqrstuvwxyz",
	})
	assert.ErrorIs(t, err, service.ErrBotMemorySensitive)
	_, err = unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "token ghp_abcdefghijklmnopqrstuvwxyz012345",
	})
	assert.ErrorIs(t, err, service.ErrBotMemorySensitive)

	// Project scope search merges BOTH stores, dedups identical content and
	// surfaces the title conflict.
	out, err := unified.Search(env.ctx, service.UnifiedSearchInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: pid}},
		Query:  "shared fact", Limit: 20,
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, out.Deduplicated, 1, "identical content across stores must collapse")
	assert.GreaterOrEqual(t, out.SourceCounts[service.MemorySourceBotStore], 1, "bot project note present")
	assert.GreaterOrEqual(t, out.SourceCounts[service.MemorySourceProjectStore], 1, "project store task memory present")
	var shared []service.ScoredUnifiedMemory
	for _, h := range out.Hits {
		if h.Memory.Title == "shared-fact" || h.Memory.Content == "Shared fact across systems" {
			shared = append(shared, h)
		}
	}
	require.Len(t, shared, 1, "duplicate content must appear once")
	assert.NotEmpty(t, shared[0].Memory.AlsoIn, "alternate source ref is traceable")

	conflictOut, err := unified.Search(env.ctx, service.UnifiedSearchInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: pid}},
		Query:  "topic", Limit: 20,
	})
	require.NoError(t, err)
	require.Len(t, conflictOut.Conflicts, 1)
	assert.Equal(t, "conflict-topic", conflictOut.Conflicts[0].Title)
	assert.Len(t, conflictOut.Conflicts[0].Refs, 2)
	conflicting := 0
	for _, h := range conflictOut.Hits {
		if h.Memory.Title == "conflict-topic" {
			conflicting++
			assert.True(t, h.Memory.Conflict)
		}
	}
	assert.Equal(t, 2, conflicting, "both sides of a conflict are returned")

	// Bot scope search returns long-term memory.
	botOut, err := unified.Search(env.ctx, service.UnifiedSearchInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "smoke test", Limit: 10,
	})
	require.NoError(t, err)
	require.NotEmpty(t, botOut.Hits)
	assert.Contains(t, botOut.Hits[0].Memory.Content, "BOT-LONG-TERM")

	// Observability: writes, hits, dedup and conflict events exist per source.
	stats, err := unified.EventStats(env.ctx, env.owner1)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, stats.Writes, 5)
	assert.GreaterOrEqual(t, stats.Hits, 2)
	assert.GreaterOrEqual(t, stats.Dedups, 1)
	assert.GreaterOrEqual(t, stats.Conflicts, 1)
	assert.Greater(t, stats.BySource[service.MemorySourceBotStore], 0)
	assert.Greater(t, stats.BySource[service.MemorySourceProjectStore], 0)

	conflicts, err := unified.ListEvents(env.ctx, env.owner1, service.MemoryEventFilter{EventType: service.MemoryEventConflict, Limit: 10})
	require.NoError(t, err)
	assert.NotEmpty(t, conflicts)
}

func TestUnifiedMemory_PromoteAndDemoteRules(t *testing.T) {
	env, botMem, unified := newUnifiedEnv(t)
	bot := env.newBot(t, env.owner1, "promote-bot", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{env.p1.ID}
	})
	pid := env.p1.ID
	run, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, ExplicitProjectID: &pid,
	})
	require.NoError(t, err)

	high := 0.9
	runWrite, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeRun, ScopeID: run.ID,
		Content: "Run lesson worth promoting", Confidence: &high, SourceType: service.BotMemorySourceTaskResult,
	})
	require.NoError(t, err)

	// run -> project promotion
	promoted, err := unified.Promote(env.ctx, service.PromoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceBotStore,
		MemoryID: runWrite.MemoryID, TargetScope: service.BotMemoryScopeProject,
		TargetScopeID: pid, MinConfidence: 0.6, Reason: "recurring lesson",
	})
	require.NoError(t, err)
	assert.True(t, promoted.Promoted)
	assert.Contains(t, promoted.SourceRef, "promoted_from:bot_store:")
	projectMems, err := unified.Search(env.ctx, service.UnifiedSearchInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: pid}},
		Query:  "Run lesson worth promoting", Limit: 10,
	})
	require.NoError(t, err)
	require.NotEmpty(t, projectMems.Hits)

	// Re-promoting deduplicates instead of creating a second row.
	again, err := unified.Promote(env.ctx, service.PromoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceBotStore,
		MemoryID: runWrite.MemoryID, TargetScope: service.BotMemoryScopeProject, TargetScopeID: pid,
	})
	require.NoError(t, err)
	assert.True(t, again.Deduplicated)
	assert.False(t, again.Promoted)

	// Low-confidence run memory cannot be promoted.
	low := 0.3
	lowWrite, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeRun, ScopeID: run.ID,
		Content: "Low confidence run note", Confidence: &low,
	})
	require.NoError(t, err)
	_, err = unified.Promote(env.ctx, service.PromoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceBotStore,
		MemoryID: lowWrite.MemoryID, TargetScope: service.BotMemoryScopeBot,
	})
	assert.ErrorIs(t, err, service.ErrUnifiedLowConfidence)

	// project -> bot promotion (long-term Bot memory usable in tasks).
	pm, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, Origin: service.UnifiedOriginTask, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, ProjectID: &pid, MemType: "decision", Title: "build rule",
		Content: "Always run make schema-diff after DDL",
	})
	require.NoError(t, err)
	toBot, err := unified.Promote(env.ctx, service.PromoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceProjectStore,
		MemoryID: pm.MemoryID, TargetScope: service.BotMemoryScopeBot, Reason: "applies to every project",
	})
	require.NoError(t, err)
	assert.True(t, toBot.Promoted)
	assert.Equal(t, service.MemorySourceBotStore, toBot.TargetSource)
	assert.NotZero(t, toBot.TargetMemoryID)

	// Demote bot -> project narrows the scope and archives the broad copy.
	broad, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "Project-specific bot fact", Confidence: &high,
	})
	require.NoError(t, err)
	dem, err := unified.Demote(env.ctx, service.DemoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceBotStore,
		MemoryID: broad.MemoryID, TargetScope: service.BotMemoryScopeProject,
		TargetScopeID: pid, Reason: "only true for p1",
	})
	require.NoError(t, err)
	assert.True(t, dem.Demoted)
	assert.False(t, dem.Archived)
	assert.Equal(t, service.MemorySourceProjectStore, dem.TargetSource)
	// Broad copy was soft-deleted.
	got, err := botMem.Get(env.ctx, env.owner1, bot.ID, broad.MemoryID)
	require.NoError(t, err)
	assert.True(t, got.DeletedAt.Valid)

	// Project memory demote archives (soft-delete) the row.
	arch, err := unified.Demote(env.ctx, service.DemoteMemoryInput{
		Owner: env.owner1, Source: service.MemorySourceProjectStore,
		MemoryID: pm.MemoryID, TargetScope: "archive", Reason: "stale",
	})
	require.NoError(t, err)
	assert.True(t, arch.Demoted)
	assert.True(t, arch.Archived)

	// Core Bot memory is protected from demotion.
	coreKind := "core"
	core, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Kind: coreKind, Content: "CORE IMMUTABLE",
	})
	require.NoError(t, err)
	_, err = unified.Demote(env.ctx, service.DemoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceBotStore,
		MemoryID: core.MemoryID, TargetScope: "archive",
	})
	assert.ErrorIs(t, err, service.ErrBotMemoryProtected)

	// User-scope memory requires explicit owner confirmation to archive.
	userMem, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser,
		Content: "Owner preference",
	})
	require.NoError(t, err)
	_, err = unified.Demote(env.ctx, service.DemoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceBotStore,
		MemoryID: userMem.MemoryID, TargetScope: "archive",
	})
	assert.ErrorIs(t, err, service.ErrBotMemoryDeleteConfirm)
	ok, err := unified.Demote(env.ctx, service.DemoteMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Source: service.MemorySourceBotStore,
		MemoryID: userMem.MemoryID, TargetScope: "archive", OwnerConfirmed: true,
	})
	require.NoError(t, err)
	assert.True(t, ok.Archived)

	stats, err := unified.EventStats(env.ctx, env.owner1)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, stats.Promotions, 3)
	assert.GreaterOrEqual(t, stats.Demotions, 3)
}

func TestUnifiedMemory_SyncNativeAgentMemory(t *testing.T) {
	env, _, unified := newUnifiedEnv(t)
	bot := env.newBot(t, env.owner1, "native-bot", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{env.p1.ID}
	})
	pid := env.p1.ID
	dir := t.TempDir()
	writeEntry := func(id, title, typ, lifecycle, content string) {
		t.Helper()
		data := "---\ntitle: " + title + "\ntype: " + typ + "\ndomain: decision\ntags: sync\nlifecycle: " + lifecycle +
			"\ncreated: 2026-12-01T00:00:00Z\nupdated: 2026-12-02T00:00:00Z\n---\n\n" + content + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, id+".md"), []byte(data), 0o644))
	}
	writeEntry("tx-queries", "use tx.Queries()", "gotcha", "open", "never use WithTx on pgx path")
	writeEntry("retired", "retired lesson", "pattern", "deprecated", "old content")

	sync := service.SyncNativeMemoryInput{Owner: env.owner1, ProjectID: pid, NativeDir: dir}
	res, err := unified.SyncNative(env.ctx, sync)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Scanned, "closed native entries are not imported")
	assert.Equal(t, 1, res.Created)
	assert.Equal(t, 0, res.Updated)
	assert.Equal(t, 0, res.Archived)

	// Traceable source_path anchor into the unified project store.
	out, err := unified.Search(env.ctx, service.UnifiedSearchInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: pid}},
		Query:  "tx.Queries", Limit: 10,
	})
	require.NoError(t, err)
	require.NotEmpty(t, out.Hits)
	assert.Equal(t, service.MemorySourceProjectStore, out.Hits[0].Memory.Source)
	assert.Equal(t, ".niuniu-agent/memory/tx-queries.md", out.Hits[0].Memory.SourceRef)

	// Idempotent second sync.
	res, err = unified.SyncNative(env.ctx, sync)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Unchanged)
	assert.Equal(t, 0, res.Created)
	assert.Equal(t, 0, res.Updated)

	// Content change updates in place.
	writeEntry("tx-queries", "use tx.Queries()", "gotcha", "open", "updated native guidance")
	res, err = unified.SyncNative(env.ctx, sync)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Updated)

	// Closing the native entry archives its synced mirror.
	writeEntry("tx-queries", "use tx.Queries()", "gotcha", "deprecated", "updated native guidance")
	res, err = unified.SyncNative(env.ctx, sync)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Archived)
	out, err = unified.Search(env.ctx, service.UnifiedSearchInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: pid}},
		Query:  "tx.Queries", Limit: 10,
	})
	require.NoError(t, err)
	assert.Empty(t, out.Hits, "archived mirror is no longer retrieved")

	stats, err := unified.EventStats(env.ctx, env.owner1)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, stats.Syncs, 3)
	assert.Greater(t, stats.BySource[service.MemorySourceAgentNative], 0)
}

func TestUnifiedMemory_MainChatScopeRetrievalAndTaskSharing(t *testing.T) {
	env, botMem, unified := newUnifiedEnv(t)
	bot := env.newBot(t, env.owner1, "context-bot", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{env.p1.ID}
	})
	ctxSvc := service.NewBotContextService(env.q, botMem)
	ctxSvc.SetUnifiedMemoryService(unified)

	pid := env.p1.ID
	// Task-produced project memory.
	_, err := unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, Origin: service.UnifiedOriginTask, Scope: service.BotMemoryScopeProject,
		ScopeID: pid, ProjectID: &pid, MemType: "decision", Title: "task-memory",
		Content: "TASK-PROJECT-MEMORY: use transaction wrapper",
	})
	require.NoError(t, err)
	// A memory in an unrelated project the Bot is not linked to.
	_, err = unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, Origin: service.UnifiedOriginTask, Scope: service.BotMemoryScopeProject,
		ScopeID: env.p2.ID, ProjectID: &env.p2.ID, MemType: "note", Title: "other",
		Content: "UNLINKED-PROJECT-MEMORY",
	})
	require.NoError(t, err)
	// Bot long-term memory.
	conf := 0.9
	_, err = unified.Write(env.ctx, service.UnifiedWriteInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "BOT-LONG-TERM-MEMORY: always run tests", Confidence: &conf,
	})
	require.NoError(t, err)

	// Default main chat: bot + user only (no project pollution).
	mainDefault, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
		TaskDescription: "how to work", BudgetTokens: 2000,
	})
	require.NoError(t, err)
	assert.Contains(t, mainDefault.Prompt, "BOT-LONG-TERM-MEMORY")
	assert.NotContains(t, mainDefault.Prompt, "TASK-PROJECT-MEMORY")

	// Explicit project scope on main chat retrieves task-produced project memory.
	mainScoped, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
		ExtraScopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: pid}},
		Query:       "transaction", TaskDescription: "how to work", BudgetTokens: 2000,
	})
	require.NoError(t, err)
	assert.Contains(t, mainScoped.Prompt, "TASK-PROJECT-MEMORY")
	assert.NotContains(t, mainScoped.Prompt, "UNLINKED-PROJECT-MEMORY")
	assert.Contains(t, mainScoped.Scopes, service.MemoryScopeRef{Scope: service.BotMemoryScopeProject, ScopeID: pid})

	// Unlinked project scope is rejected on main chat.
	_, err = ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceMainChat,
		ExtraScopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeProject, ScopeID: env.p2.ID}},
		BudgetTokens: 2000,
	})
	assert.ErrorIs(t, err, service.ErrBotContextScopeNotLinked)

	// Task surface: sees both Bot long-term memory and the project memory store.
	taskCtx, err := ctxSvc.Assemble(env.ctx, service.AssembleBotContextInput{
		Owner: env.owner1, BotID: bot.ID, Surface: service.BotContextSurfaceTask,
		ProjectID: &pid, TaskDescription: "fix transaction code", BudgetTokens: 2000,
	})
	require.NoError(t, err)
	assert.Contains(t, taskCtx.Prompt, "BOT-LONG-TERM-MEMORY")
	assert.Contains(t, taskCtx.Prompt, "TASK-PROJECT-MEMORY")
	assert.NotContains(t, taskCtx.Prompt, "UNLINKED-PROJECT-MEMORY")
	assert.NotEmpty(t, taskCtx.UnifiedMemories)

	// Main chat hits are recorded in observability.
	events, err := unified.ListEvents(env.ctx, env.owner1, service.MemoryEventFilter{
		EventType: service.MemoryEventHit, Source: service.MemorySourceProjectStore, Limit: 20,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, events, "project-store hits must be observable")
}
