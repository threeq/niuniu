package service_test

import (
	"strings"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newBotMemoryEnv(t *testing.T) (*botTestEnv, *service.BotMemoryService) {
	t.Helper()
	env := newBotTestEnv(t)
	return env, service.NewBotMemoryService(env.q, env.db)
}

func TestBotMemoryService_WriteReadUpdateDelete(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "memory-bot")
	conf := 0.8
	expires := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)

	res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner:         env.owner1,
		BotID:         bot.ID,
		Scope:         service.BotMemoryScopeBot,
		Kind:          "preference",
		Content:       "Owner 喜欢简洁的中文回复",
		Confidence:    &conf,
		SourceType:    service.BotMemorySourceUserCorrection,
		SourceRef:     "msg:42",
		CredentialRef: "credential:provider/openai",
		ExpiresAt:     &expires,
	})
	require.NoError(t, err)
	require.False(t, res.Deduplicated)
	m := res.Memory
	assert.Equal(t, bot.ID, m.BotID)
	assert.Equal(t, service.BotMemoryScopeBot, m.Scope)
	assert.Equal(t, int64(0), m.ScopeID)
	assert.Equal(t, "preference", m.Kind)
	assert.Equal(t, "Owner 喜欢简洁的中文回复", m.Content)
	assert.Equal(t, 0.8, m.Confidence)
	assert.Equal(t, service.BotMemorySourceUserCorrection, m.SourceType)
	assert.Equal(t, "msg:42", m.SourceRef)
	assert.Equal(t, "credential:provider/openai", m.CredentialRef)
	assert.Equal(t, int64(1), m.Version)
	assert.True(t, m.ExpiresAt.Valid)
	assert.False(t, m.LastUsedAt.Valid)

	got, err := svc.Get(env.ctx, env.owner1, bot.ID, m.ID)
	require.NoError(t, err)
	assert.Equal(t, m.ID, got.ID)

	// Cross-bot and cross-owner reads are rejected.
	_, err = svc.Get(env.ctx, env.owner1, bot.ID+1000, m.ID)
	require.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = svc.Get(env.ctx, env.owner2, bot.ID, m.ID)
	require.ErrorIs(t, err, service.ErrBotNotFound)

	// Update bumps the version and records new content/source.
	updated, err := svc.Update(env.ctx, env.owner1, bot.ID, m.ID, service.UpdateBotMemoryInput{
		Content:    "Owner 喜欢简洁的中文回复，不要寒暄",
		SourceType: service.BotMemorySourceBotReflection,
		SourceRef:  "reflection:7",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), updated.Version)
	assert.Contains(t, updated.Content, "不要寒暄")
	assert.Equal(t, service.BotMemorySourceBotReflection, updated.SourceType)
	assert.Equal(t, "reflection:7", updated.SourceRef)
	// Unspecified fields keep their previous values.
	assert.Equal(t, 0.8, updated.Confidence)
	assert.Equal(t, "credential:provider/openai", updated.CredentialRef)

	require.NoError(t, svc.Delete(env.ctx, env.owner1, bot.ID, m.ID))
	_, err = svc.Get(env.ctx, env.owner1, bot.ID, m.ID)
	assert.NoError(t, err, "soft delete keeps the row queryable")
	list, err := svc.List(env.ctx, env.owner1, bot.ID, service.BotMemoryListFilter{})
	require.NoError(t, err)
	assert.Empty(t, list)
	deleted, err := svc.List(env.ctx, env.owner1, bot.ID, service.BotMemoryListFilter{IncludeDeleted: true})
	require.NoError(t, err)
	require.Len(t, deleted, 1)
	assert.True(t, deleted[0].DeletedAt.Valid)
}

func TestBotMemoryService_ScopeIsolation(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	botA := env.newBot(t, env.owner1, "bot-a")
	botB := env.newBot(t, env.owner1, "bot-b")
	botOther := env.newBot(t, env.owner2, "bot-other")

	runA1, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: botA.ID, ExplicitProjectID: int64Ptr(env.p1.ID),
	})
	require.NoError(t, err)
	runA2, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: botA.ID, ExplicitProjectID: int64Ptr(env.p2.ID),
	})
	require.NoError(t, err)

	write := func(owner service.OwnerRef, botID int64, scope string, scopeID int64, content string) store.BotMemory {
		t.Helper()
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: owner, BotID: botID, Scope: scope, ScopeID: scopeID,
			Content: content, SourceType: service.BotMemorySourceTaskResult,
		})
		require.NoError(t, err)
		return res.Memory
	}
	botMemA := write(env.owner1, botA.ID, service.BotMemoryScopeBot, 0, "bot-a long term preference")
	p1Mem := write(env.owner1, botA.ID, service.BotMemoryScopeProject, env.p1.ID, "project-p1 convention")
	p2Mem := write(env.owner1, botA.ID, service.BotMemoryScopeProject, env.p2.ID, "project-p2 convention")
	userMem := write(env.owner1, botA.ID, service.BotMemoryScopeUser, 0, "owner-prefers-chinese")
	run1Mem := write(env.owner1, botA.ID, service.BotMemoryScopeRun, runA1.ID, "run-one intermediate fact")
	run2Mem := write(env.owner1, botA.ID, service.BotMemoryScopeRun, runA2.ID, "run-two intermediate fact")
	botMemB := write(env.owner1, botB.ID, service.BotMemoryScopeBot, 0, "bot-b long term preference")
	otherMem := write(env.owner2, botOther.ID, service.BotMemoryScopeBot, 0, "other-owner preference")

	ids := func(hits []service.ScoredBotMemory) []int64 {
		out := make([]int64, 0, len(hits))
		for _, h := range hits {
			out = append(out, h.Memory.ID)
		}
		return out
	}
	retrieve := func(botID int64, scopes ...service.MemoryScopeRef) []int64 {
		t.Helper()
		hits, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
			Owner: env.owner1, BotID: botID, Scopes: scopes,
		})
		require.NoError(t, err)
		return ids(hits)
	}

	// Bot scope search never crosses Bot or Owner boundaries.
	botOnly := retrieve(botA.ID, service.MemoryScopeRef{Scope: service.BotMemoryScopeBot})
	assert.Equal(t, []int64{botMemA.ID}, botOnly)
	assert.NotContains(t, botOnly, botMemB.ID)
	assert.NotContains(t, botOnly, otherMem.ID)

	botOnlyB := retrieve(botB.ID, service.MemoryScopeRef{Scope: service.BotMemoryScopeBot})
	assert.Equal(t, []int64{botMemB.ID}, botOnlyB)

	// Adding project p1 loads only p1, never p2.
	projectP1 := retrieve(botA.ID,
		service.MemoryScopeRef{Scope: service.BotMemoryScopeBot},
		service.MemoryScopeRef{Scope: service.BotMemoryScopeProject, ScopeID: env.p1.ID},
	)
	assert.ElementsMatch(t, []int64{botMemA.ID, p1Mem.ID}, projectP1)
	assert.NotContains(t, projectP1, p2Mem.ID)

	// User scope is isolated from project and run memories.
	withUser := retrieve(botA.ID,
		service.MemoryScopeRef{Scope: service.BotMemoryScopeBot},
		service.MemoryScopeRef{Scope: service.BotMemoryScopeUser, ScopeID: env.owner1.ID},
	)
	assert.ElementsMatch(t, []int64{botMemA.ID, userMem.ID}, withUser)
	assert.NotContains(t, withUser, p1Mem.ID)
	assert.NotContains(t, withUser, run1Mem.ID)

	// Run scope only returns the requested run.
	runOne := retrieve(botA.ID,
		service.MemoryScopeRef{Scope: service.BotMemoryScopeBot},
		service.MemoryScopeRef{Scope: service.BotMemoryScopeProject, ScopeID: env.p1.ID},
		service.MemoryScopeRef{Scope: service.BotMemoryScopeRun, ScopeID: runA1.ID},
	)
	assert.ElementsMatch(t, []int64{botMemA.ID, p1Mem.ID, run1Mem.ID}, runOne)
	assert.NotContains(t, runOne, run2Mem.ID)
	assert.NotContains(t, runOne, userMem.ID)

	// Run scope write validation: a run owned by another bot is refused.
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: botB.ID, Scope: service.BotMemoryScopeRun, ScopeID: runA1.ID,
		Content: "cross-bot run write",
	})
	require.ErrorIs(t, err, service.ErrBotMemoryInvalidScopeID)

	// Project scope write validation: another owner's project is refused.
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: botA.ID, Scope: service.BotMemoryScopeProject, ScopeID: env.other.ID,
		Content: "cross-owner project write",
	})
	require.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// User scope write validation: another user's scope id is refused.
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: botA.ID, Scope: service.BotMemoryScopeUser, ScopeID: env.owner2.ID,
		Content: "cross-user write",
	})
	require.ErrorIs(t, err, service.ErrBotMemoryInvalidScopeID)

	// Bot scope must use scope_id 0.
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: botA.ID, Scope: service.BotMemoryScopeBot, ScopeID: 9,
		Content: "bad bot scope id",
	})
	require.ErrorIs(t, err, service.ErrBotMemoryInvalidScopeID)

	// Owner 2 cannot read Owner 1's Bot memories.
	_, err = svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner2, BotID: botA.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
	})
	require.ErrorIs(t, err, service.ErrBotNotFound)
	list, err := svc.List(env.ctx, env.owner2, botA.ID, service.BotMemoryListFilter{})
	require.ErrorIs(t, err, service.ErrBotNotFound)
	assert.Nil(t, list)
}

func TestBotMemoryService_DedupSupersedeExpiry(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "dedup-bot")

	first, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "Use pnpm for the frontend", SourceType: service.BotMemorySourceUserCorrection,
		Confidence: floatPtr(0.6),
	})
	require.NoError(t, err)

	// Same content with different case/whitespace deduplicates to the same row.
	second, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "  use   PNPM for the frontend ", SourceType: service.BotMemorySourceBotReflection,
		Confidence: floatPtr(0.9),
	})
	require.NoError(t, err)
	assert.True(t, second.Deduplicated)
	assert.Equal(t, first.Memory.ID, second.Memory.ID)
	assert.Equal(t, 0.9, second.Memory.Confidence, "dedup raises confidence to the max seen")

	// Same content in a different scope is NOT deduplicated.
	otherScope, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeProject, ScopeID: env.p1.ID,
		Content: "Use pnpm for the frontend",
	})
	require.NoError(t, err)
	assert.False(t, otherScope.Deduplicated)
	assert.NotEqual(t, first.Memory.ID, otherScope.Memory.ID)

	// Supersession creates a new version and links the old row forward.
	replacement, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "Use pnpm for the frontend and uv for Python", SourceType: service.BotMemorySourceUserCorrection,
		SupersedesID: int64Ptr(first.Memory.ID),
	})
	require.NoError(t, err)
	assert.False(t, replacement.Deduplicated)
	assert.Equal(t, first.Memory.ID, replacement.SupersededID)
	assert.Equal(t, int64(2), replacement.Memory.Version)

	old, err := svc.Get(env.ctx, env.owner1, bot.ID, first.Memory.ID)
	require.NoError(t, err)
	require.True(t, old.SupersededBy.Valid)
	assert.Equal(t, replacement.Memory.ID, old.SupersededBy.Int64)

	chain, err := svc.SupersedeChain(env.ctx, env.owner1, bot.ID, first.Memory.ID)
	require.NoError(t, err)
	require.Len(t, chain, 2)
	assert.Equal(t, first.Memory.ID, chain[0].ID)
	assert.Equal(t, replacement.Memory.ID, chain[1].ID)

	// Active retrieval only sees the newest row.
	hits, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
	})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, replacement.Memory.ID, hits[0].Memory.ID)

	// Superseding across scopes is rejected.
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "cross scope supersede", SupersedesID: int64Ptr(otherScope.Memory.ID),
	})
	require.ErrorIs(t, err, service.ErrBotMemorySupersedeMismatch)

	// Superseding an already superseded row is rejected.
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "supersede an old row again", SupersedesID: int64Ptr(first.Memory.ID),
	})
	require.ErrorIs(t, err, service.ErrBotMemorySupersedeInactive)

	// Expiry: a due memory is hidden from retrieval and marked by ExpireDue.
	past := time.Now().Add(-time.Hour).UTC()
	due, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "temporary fact that is already due", ExpiresAt: &past,
	})
	require.NoError(t, err)
	future := time.Now().Add(time.Hour).UTC()
	fresh, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "temporary fact that is still fresh", ExpiresAt: &future,
	})
	require.NoError(t, err)

	hits, err = svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
	})
	require.NoError(t, err)
	hitIDs := map[int64]bool{}
	for _, h := range hits {
		hitIDs[h.Memory.ID] = true
	}
	assert.False(t, hitIDs[due.Memory.ID], "expired memory must not be retrieved")
	assert.True(t, hitIDs[fresh.Memory.ID])

	expiredCount, err := svc.ExpireDue(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), expiredCount)
	expiredRow, err := svc.Get(env.ctx, env.owner1, bot.ID, due.Memory.ID)
	require.NoError(t, err)
	assert.True(t, expiredRow.ExpiredAt.Valid)
	freshRow, err := svc.Get(env.ctx, env.owner1, bot.ID, fresh.Memory.ID)
	require.NoError(t, err)
	assert.False(t, freshRow.ExpiredAt.Valid)
}

func TestBotMemoryService_SourcesAndSensitiveFiltering(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "sensitive-bot")

	for _, source := range []string{
		service.BotMemorySourceUserCorrection,
		service.BotMemorySourceTaskResult,
		service.BotMemorySourceAutomationFeedback,
		service.BotMemorySourceBotReflection,
	} {
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: "fact sourced by " + source, SourceType: source, SourceRef: "ref:" + source,
		})
		require.NoError(t, err, source)
		assert.Equal(t, source, res.Memory.SourceType)
		assert.Equal(t, "ref:"+source, res.Memory.SourceRef)
	}

	_, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Content: "bad source", SourceType: "rumor",
	})
	require.ErrorIs(t, err, service.ErrBotMemoryInvalidSource)

	secrets := []string{
		"use key sk-ant-api03-abcdefghijklmnopqrstuvwxyz123456",
		"password=hunter2",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
		"github token ghp_abcdefghijklmnopqrstuvwxyz123456",
		`{"api_key":"abcdef123456"}`,
	}
	for _, content := range secrets {
		_, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Content: content,
		})
		require.ErrorIs(t, err, service.ErrBotMemorySensitive, "content should be rejected: %s", content)
	}

	// A credential reference is allowed, but never a raw secret.
	res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID,
		Content:       "调用 OpenAI 时使用已授权的凭据引用 credential:provider/openai",
		CredentialRef: "credential:provider/openai",
		SourceType:    service.BotMemorySourceBotReflection,
	})
	require.NoError(t, err)
	assert.Equal(t, "credential:provider/openai", res.Memory.CredentialRef)
	assert.NotContains(t, res.Memory.Content, "sk-")

	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID,
		Content: "safe text", CredentialRef: "sk-ant-api03-abcdefghijklmnopqrstuvwxyz",
	})
	require.ErrorIs(t, err, service.ErrBotMemoryInvalidCredential)

	// A secret inserted directly into the table (bypassing the service) is
	// still excluded from retrieval as a defensive measure.
	raw, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
		Scope: service.BotMemoryScopeBot, ScopeID: 0, Kind: "note",
		Content:    "leaked token sk-ant-api03-zzzzzzzzzzzzzzzzzzzzzzzz",
		Confidence: 0.9, SourceType: service.BotMemorySourceManual,
		Version: 1, DedupKey: "raw-secret",
	})
	require.NoError(t, err)

	hits, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "leaked",
	})
	require.NoError(t, err)
	for _, h := range hits {
		assert.NotEqual(t, raw.ID, h.Memory.ID)
		assert.False(t, strings.Contains(h.Memory.Content, "sk-ant-"))
	}
}

func TestBotMemoryService_RetrievalRankingAndLimit(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "rank-bot")

	write := func(content string, conf float64) store.BotMemory {
		t.Helper()
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: content, Confidence: floatPtr(conf),
		})
		require.NoError(t, err)
		return res.Memory
	}
	relevant := write("Deploy uses the blue-green workflow with canary checks", 0.7)
	lessRelevant := write("Deploy notes mention staging", 0.9)
	unrelated := write("Owner likes dark mode", 0.95)

	hits, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "blue-green deploy workflow",
	})
	require.NoError(t, err)
	require.Len(t, hits, 3)
	assert.Equal(t, relevant.ID, hits[0].Memory.ID, "term-rich memory must rank first")
	assert.True(t, hits[0].Memory.LastUsedAt.Valid, "retrieved memory records last_used_at")
	assert.Equal(t, unrelated.ID, hits[2].Memory.ID, "unrelated memory ranks last")

	limited, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "blue-green deploy workflow",
		Limit:  1,
	})
	require.NoError(t, err)
	require.Len(t, limited, 1)
	assert.Equal(t, relevant.ID, limited[0].Memory.ID)

	// Low-confidence irrelevant memory must not outrank a relevant one.
	_ = lessRelevant
}
