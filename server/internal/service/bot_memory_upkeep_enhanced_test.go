package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockBotMemoryUpkeepLLM struct {
	calls int
	req   service.BotMemoryUpkeepLLMRequest
	resp  service.BotMemoryUpkeepLLMResponse
	err   error
	// onCall may mutate resp based on req
	onCall func(req service.BotMemoryUpkeepLLMRequest) (service.BotMemoryUpkeepLLMResponse, error)
}

func (m *mockBotMemoryUpkeepLLM) AnalyzeBotMemories(_ context.Context, req service.BotMemoryUpkeepLLMRequest) (service.BotMemoryUpkeepLLMResponse, error) {
	m.calls++
	m.req = req
	if m.onCall != nil {
		return m.onCall(req)
	}
	if m.err != nil {
		return service.BotMemoryUpkeepLLMResponse{}, m.err
	}
	return m.resp, nil
}

func botAuditEventCount(t *testing.T, env *botTestEnv, botID int64, eventType string) int {
	t.Helper()
	var n int
	require.NoError(t, env.db.QueryRow(
		`SELECT COUNT(*) FROM bot_audit_events WHERE bot_id = ? AND event_type = ?`, botID, eventType).Scan(&n))
	return n
}

func ageBotMemoryRow(t *testing.T, env *botTestEnv, memoryID int64, updatedAgo time.Duration, lastUsedAgo *time.Duration) {
	t.Helper()
	updated := time.Now().Add(-updatedAgo).UTC()
	_, err := env.db.Exec(`UPDATE bot_memories SET updated_at = ? WHERE id = ?`, updated.Format("2006-01-02 15:04:05"), memoryID)
	require.NoError(t, err)
	if lastUsedAgo != nil {
		lu := time.Now().Add(-*lastUsedAgo).UTC()
		_, err = env.db.Exec(`UPDATE bot_memories SET last_used_at = ? WHERE id = ?`, lu.Format("2006-01-02 15:04:05"), memoryID)
		require.NoError(t, err)
	}
}

func TestBotMemoryVersions_WriteUpdateSupersedeDeleteAuditDiffUndo(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "version-bot")

	// --- Write ---
	conf := 0.6
	written, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "Use pnpm for the frontend", Confidence: &conf,
		SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	memID := written.Memory.ID

	versions, err := svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	vWrite := versions[0]
	assert.Equal(t, int64(1), vWrite.Version)
	assert.Equal(t, service.BotMemoryVersionKindWrite, vWrite.Kind)
	assert.Equal(t, service.BotAssetActorOwner, vWrite.Author)
	assert.Equal(t, service.BotMemoryWriteSource, vWrite.SourceType)
	diff, err := svc.DiffMemoryVersion(env.ctx, env.owner1, bot.ID, vWrite.ID)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, "+memory "+itoa64(memID))
	assert.Contains(t, diff.Diff, "Use pnpm for the frontend")
	assert.Empty(t, diff.BeforeSnapshot)
	require.Len(t, diff.AfterSnapshot, 1)
	assert.Equal(t, "Use pnpm for the frontend", diff.AfterSnapshot[0].Content)
	assert.Equal(t, service.BotMemorySnapshotRev, diff.AfterSnapshot[0].SnapshotRev)
	assert.GreaterOrEqual(t, botAuditEventCount(t, env, bot.ID, service.BotAuditEventMemoryWrite), 1)

	// --- Update (content overwritten in place must still be recoverable) ---
	updated, err := svc.Update(env.ctx, env.owner1, bot.ID, memID, service.UpdateBotMemoryInput{
		Content:    "Use pnpm and uv for the frontend",
		SourceType: service.BotMemorySourceBotReflection,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), updated.Version)
	assert.Equal(t, service.BotAssetActorBot, func() string {
		vs, verr := svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
		require.NoError(t, verr)
		return vs[0].Author
	}())
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	vUpdate := versions[0]
	assert.Equal(t, service.BotMemoryVersionKindUpdate, vUpdate.Kind)
	assert.Equal(t, service.BotMemoryUpdateSource, vUpdate.SourceType)
	diff, err = svc.DiffMemoryVersion(env.ctx, env.owner1, bot.ID, vUpdate.ID)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, "-  Use pnpm for the frontend")
	assert.Contains(t, diff.Diff, "+  Use pnpm and uv for the frontend")
	assert.GreaterOrEqual(t, botAuditEventCount(t, env, bot.ID, service.BotAuditEventMemoryUpdate), 1)

	// Undo the update -> content restored via a NEW version.
	undo, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, vUpdate.ID)
	require.NoError(t, err)
	require.True(t, undo.Changed)
	assert.Equal(t, 1, undo.Restored)
	require.NotNil(t, undo.Version)
	assert.Equal(t, int64(3), undo.Version.Version)
	assert.Equal(t, service.BotMemoryVersionKindUndo, undo.Version.Kind)
	got, err := svc.Get(env.ctx, env.owner1, bot.ID, memID)
	require.NoError(t, err)
	assert.Equal(t, "Use pnpm for the frontend", got.Content)
	assert.Equal(t, "manual", got.SourceType)
	assert.Equal(t, 0.6, got.Confidence)

	// Undo the undo -> re-applies the update state as yet another new version.
	undo2, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, undo.Version.ID)
	require.NoError(t, err)
	require.True(t, undo2.Changed)
	assert.Equal(t, int64(4), undo2.Version.Version)
	got, err = svc.Get(env.ctx, env.owner1, bot.ID, memID)
	require.NoError(t, err)
	assert.Equal(t, "Use pnpm and uv for the frontend", got.Content)

	// --- Supersede via Write(SupersedesID) ---
	replacement, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content:      "Use pnpm + uv and run lint before commit",
		SourceType:   service.BotMemorySourceUserCorrection,
		SupersedesID: &memID,
	})
	require.NoError(t, err)
	require.False(t, replacement.Deduplicated)
	assert.Equal(t, memID, replacement.SupersededID)
	newID := replacement.Memory.ID
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	vSuper := versions[0]
	assert.Equal(t, service.BotMemoryVersionKindSupersede, vSuper.Kind)
	assert.Equal(t, service.BotMemorySupersedeSource, vSuper.SourceType)
	diff, err = svc.DiffMemoryVersion(env.ctx, env.owner1, bot.ID, vSuper.ID)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, "+memory "+itoa64(newID))
	assert.Contains(t, diff.Diff, "status=superseded_by="+itoa64(newID))
	assert.GreaterOrEqual(t, botAuditEventCount(t, env, bot.ID, service.BotAuditEventMemorySupersede), 1)

	// Undo supersede: old row active again, new row soft-deleted (not hard-deleted).
	undoSuper, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, vSuper.ID)
	require.NoError(t, err)
	require.True(t, undoSuper.Changed)
	assert.Equal(t, 2, undoSuper.Restored)
	old, err := svc.Get(env.ctx, env.owner1, bot.ID, memID)
	require.NoError(t, err)
	assert.False(t, old.SupersededBy.Valid)
	created, err := svc.Get(env.ctx, env.owner1, bot.ID, newID)
	require.NoError(t, err)
	assert.True(t, created.DeletedAt.Valid, "undo must soft-delete, never hard-delete history")
	// The superseded memory's content was restored too.
	assert.Equal(t, "Use pnpm and uv for the frontend", old.Content)

	// --- Delete + Undo ---
	require.NoError(t, svc.DeleteByActor(env.ctx, env.owner1, bot.ID, memID, service.BotMemoryActorOwner, true))
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	vDelete := versions[0]
	assert.Equal(t, service.BotMemoryVersionKindDelete, vDelete.Kind)
	assert.Equal(t, service.BotMemoryDeleteSource, vDelete.SourceType)
	diff, err = svc.DiffMemoryVersion(env.ctx, env.owner1, bot.ID, vDelete.ID)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, "status=deleted")
	assert.GreaterOrEqual(t, botAuditEventCount(t, env, bot.ID, service.BotAuditEventMemoryDelete), 1)

	undoDelete, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, vDelete.ID)
	require.NoError(t, err)
	require.True(t, undoDelete.Changed)
	assert.Equal(t, 1, undoDelete.Restored)
	restored, err := svc.Get(env.ctx, env.owner1, bot.ID, memID)
	require.NoError(t, err)
	assert.False(t, restored.DeletedAt.Valid)

	// --- Undo cannot delete core memories or unconfirmed user memories ---
	coreMem, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Kind: service.BotMemoryKindCore, Content: "owner core rule",
	})
	require.NoError(t, err)
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	coreWriteVersion := versions[0]
	undoCore, err := svc.UndoMemoryVersionWithConfirmation(env.ctx, env.owner1, bot.ID, coreWriteVersion.ID, true)
	require.NoError(t, err)
	assert.False(t, undoCore.Changed)
	assert.Equal(t, 1, undoCore.Skipped)
	coreAfter, err := svc.Get(env.ctx, env.owner1, bot.ID, coreMem.Memory.ID)
	require.NoError(t, err)
	assert.False(t, coreAfter.DeletedAt.Valid)

	userMem, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser,
		Content: "user prefers concise replies",
	})
	require.NoError(t, err)
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	userWriteVersion := versions[0]
	undoUserNoConfirm, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, userWriteVersion.ID)
	require.NoError(t, err)
	assert.False(t, undoUserNoConfirm.Changed)
	assert.Equal(t, 1, undoUserNoConfirm.Skipped)
	userAfter, err := svc.Get(env.ctx, env.owner1, bot.ID, userMem.Memory.ID)
	require.NoError(t, err)
	assert.False(t, userAfter.DeletedAt.Valid, "user memory must not be removed without Owner confirmation")

	undoUserConfirm, err := svc.UndoMemoryVersionWithConfirmation(env.ctx, env.owner1, bot.ID, userWriteVersion.ID, true)
	require.NoError(t, err)
	require.True(t, undoUserConfirm.Changed)
	assert.Equal(t, 1, undoUserConfirm.Restored)
	userAfter, err = svc.Get(env.ctx, env.owner1, bot.ID, userMem.Memory.ID)
	require.NoError(t, err)
	assert.True(t, userAfter.DeletedAt.Valid)

	// Full history remains append-only.
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	for i := 1; i < len(versions); i++ {
		assert.Greater(t, versions[i-1].Version, versions[i].Version)
		assert.Equal(t, versions[i].Version, versions[i-1].BaseVersion)
	}
}

func itoa64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestBotMemoryUpkeep_LLMSummarySemanticMergeConflictAndCleanup(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "llm-upkeep-bot")

	write := func(scope string, scopeID int64, kind, content string, conf float64) store.BotMemory {
		t.Helper()
		c := conf
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: scope, ScopeID: scopeID,
			Kind: kind, Content: content, Confidence: &c, SourceType: service.BotMemorySourceManual,
		})
		require.NoError(t, err)
		return res.Memory
	}
	mergeA := write(service.BotMemoryScopeBot, 0, "note", "Deploy uses blue-green rollout with canary checks", 0.7)
	mergeB := write(service.BotMemoryScopeBot, 0, "note", "Deploy uses blue-green deployment and canary checks", 0.6)
	projA := write(service.BotMemoryScopeProject, env.p1.ID, "note", "Run tests with pnpm", 0.6)
	projB := write(service.BotMemoryScopeProject, env.p1.ID, "note", "Always run the test suite using pnpm", 0.5)
	conflictA := write(service.BotMemoryScopeBot, 0, "preference", "Use tabs for indentation", 0.6)
	conflictB := write(service.BotMemoryScopeBot, 0, "preference", "Use spaces for indentation", 0.7)
	lowVal := write(service.BotMemoryScopeBot, 0, "note", "Temporary scratch note from last month", 0.5)
	core := write(service.BotMemoryScopeBot, 0, service.BotMemoryKindCore, "Owner core boundary", 1.0)
	userMem := write(service.BotMemoryScopeUser, 0, "preference", "User prefers Chinese replies", 0.9)
	// A raw secret inserted outside the service must never reach the model.
	secretMem, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
		Scope: service.BotMemoryScopeBot, ScopeID: 0, Kind: "note",
		Content:    "leaked token sk-ant-api03-zzzzzzzzzzzzzzzzzzzzzzzz",
		Confidence: 0.9, SourceType: service.BotMemorySourceManual, Version: 1, DedupKey: "raw-secret",
	})
	require.NoError(t, err)

	mock := &mockBotMemoryUpkeepLLM{}
	mock.onCall = func(req service.BotMemoryUpkeepLLMRequest) (service.BotMemoryUpkeepLLMResponse, error) {
		return service.BotMemoryUpkeepLLMResponse{
			Summary: "Memory index: deploy uses blue-green, tests use pnpm, tabs for indentation.",
			Summaries: []service.BotMemoryUpkeepSummarySuggestion{{
				MemberIDs:  []int64{projA.ID, projB.ID},
				Content:    "Run the test suite with pnpm before every deploy.",
				Kind:       "summary",
				Confidence: floatPtr(0.85),
				Reason:     "compress related project conventions",
			}},
			Merges: []service.BotMemoryUpkeepMergeSuggestion{{
				MemberIDs:  []int64{mergeA.ID, mergeB.ID},
				KeeperID:   mergeA.ID,
				Content:    "Deploy uses blue-green deployment with canary checks.",
				Confidence: floatPtr(0.9),
				Reason:     "semantic duplicate",
			}},
			Conflicts: []service.BotMemoryUpkeepConflictSuggestion{{
				MemberIDs:  []int64{conflictA.ID, conflictB.ID},
				WinnerID:   conflictA.ID,
				Content:    "Use tabs for indentation consistently.",
				Confidence: floatPtr(0.85),
				Reason:     "explicit house style",
			}},
			// Including protected ids must be ignored by the service.
			LowValueIDs: []int64{lowVal.ID, core.ID, userMem.ID, secretMem.ID, 999999},
		}, nil
	}
	svc.SetUpkeepLLM(mock)

	// Also age the low-value candidate so deterministic cleanup is possible.
	ageBotMemoryRow(t, env, lowVal.ID, 120*24*time.Hour, nil)

	res, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, mock.calls)
	assert.True(t, res.LLMUsed)
	assert.False(t, res.Fallback)
	assert.Contains(t, res.LLMSummary, "Memory index")
	assert.Equal(t, 1, res.Summarized)
	assert.Equal(t, 1, res.SemanticMerged)
	assert.Equal(t, 1, res.Conflicts)
	assert.Equal(t, 1, res.Cleaned)
	require.True(t, res.Changed)
	require.NotNil(t, res.Version)
	assert.Equal(t, service.BotMemoryVersionKindUpkeep, res.Version.Kind)
	require.NotNil(t, res.AuditEvent)

	// Request contains only eligible memories: no core, user, secret, or inactive.
	sent := map[int64]bool{}
	for _, m := range mock.req.Memories {
		sent[m.ID] = true
	}
	assert.True(t, sent[mergeA.ID])
	assert.True(t, sent[mergeB.ID])
	assert.False(t, sent[core.ID], "core memory must never be sent to the model")
	assert.False(t, sent[userMem.ID], "user memory must never be sent to the model")
	assert.False(t, sent[secretMem.ID], "secret memory must never be sent to the model")

	// Summary/compression applied to keeper; other member superseded.
	pKeeper, err := svc.Get(env.ctx, env.owner1, bot.ID, projA.ID)
	require.NoError(t, err)
	assert.Equal(t, "Run the test suite with pnpm before every deploy.", pKeeper.Content)
	assert.Equal(t, "summary", pKeeper.Kind)
	assert.Equal(t, 0.85, pKeeper.Confidence)
	pOther, err := svc.Get(env.ctx, env.owner1, bot.ID, projB.ID)
	require.NoError(t, err)
	require.True(t, pOther.SupersededBy.Valid)
	assert.Equal(t, projA.ID, pOther.SupersededBy.Int64)

	// Semantic merge applied: keeper content merged, duplicate superseded.
	mKeeper, err := svc.Get(env.ctx, env.owner1, bot.ID, mergeA.ID)
	require.NoError(t, err)
	assert.Equal(t, "Deploy uses blue-green deployment with canary checks.", mKeeper.Content)
	assert.Equal(t, 0.9, mKeeper.Confidence)
	mOther, err := svc.Get(env.ctx, env.owner1, bot.ID, mergeB.ID)
	require.NoError(t, err)
	require.True(t, mOther.SupersededBy.Valid)
	assert.Equal(t, mergeA.ID, mOther.SupersededBy.Int64)

	// Conflict resolution: winner rewritten and kept, contradicting row retired.
	cWinner, err := svc.Get(env.ctx, env.owner1, bot.ID, conflictA.ID)
	require.NoError(t, err)
	assert.Equal(t, "Use tabs for indentation consistently.", cWinner.Content)
	assert.Equal(t, 0.85, cWinner.Confidence)
	cLoser, err := svc.Get(env.ctx, env.owner1, bot.ID, conflictB.ID)
	require.NoError(t, err)
	require.True(t, cLoser.SupersededBy.Valid)
	assert.Equal(t, conflictA.ID, cLoser.SupersededBy.Int64)

	// Low-value row expired (not deleted); protected rows untouched.
	lowAfter, err := svc.Get(env.ctx, env.owner1, bot.ID, lowVal.ID)
	require.NoError(t, err)
	assert.True(t, lowAfter.ExpiredAt.Valid)
	assert.False(t, lowAfter.DeletedAt.Valid)
	coreAfter, err := svc.Get(env.ctx, env.owner1, bot.ID, core.ID)
	require.NoError(t, err)
	assert.False(t, coreAfter.ExpiredAt.Valid)
	assert.False(t, coreAfter.DeletedAt.Valid)
	userAfter, err := svc.Get(env.ctx, env.owner1, bot.ID, userMem.ID)
	require.NoError(t, err)
	assert.False(t, userAfter.ExpiredAt.Valid)
	assert.False(t, userAfter.DeletedAt.Valid)
	secretAfter, err := svc.Get(env.ctx, env.owner1, bot.ID, secretMem.ID)
	require.NoError(t, err)
	assert.False(t, secretAfter.ExpiredAt.Valid)

	// Version diff captures content compression + supersede + expiry.
	diff, err := svc.DiffMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, "-  Run tests with pnpm")
	assert.Contains(t, diff.Diff, "+  Run the test suite with pnpm before every deploy.")
	assert.Contains(t, diff.Diff, "status=superseded_by=")
	assert.Contains(t, diff.Diff, "status=expired")
	auditDetails := res.AuditEvent.Details
	assert.Contains(t, auditDetails, "\"llm_used\":true")
	assert.Contains(t, auditDetails, "\"fallback\":false")
	assert.Contains(t, auditDetails, "\"conflicts\":1")

	// Undo the upkeep version restores content, scope state and expiry.
	undo, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.NoError(t, err)
	require.True(t, undo.Changed)
	assert.GreaterOrEqual(t, undo.Restored, 5)
	require.NotNil(t, undo.Version)
	assert.Equal(t, service.BotMemoryVersionKindUndo, undo.Version.Kind)

	mKeeper, err = svc.Get(env.ctx, env.owner1, bot.ID, mergeA.ID)
	require.NoError(t, err)
	assert.Equal(t, "Deploy uses blue-green rollout with canary checks", mKeeper.Content)
	assert.Equal(t, 0.7, mKeeper.Confidence)
	mOther, err = svc.Get(env.ctx, env.owner1, bot.ID, mergeB.ID)
	require.NoError(t, err)
	assert.False(t, mOther.SupersededBy.Valid)
	pKeeper, err = svc.Get(env.ctx, env.owner1, bot.ID, projA.ID)
	require.NoError(t, err)
	assert.Equal(t, "Run tests with pnpm", pKeeper.Content)
	assert.Equal(t, "note", pKeeper.Kind)
	pOther, err = svc.Get(env.ctx, env.owner1, bot.ID, projB.ID)
	require.NoError(t, err)
	assert.False(t, pOther.SupersededBy.Valid)
	cWinner, err = svc.Get(env.ctx, env.owner1, bot.ID, conflictA.ID)
	require.NoError(t, err)
	assert.Equal(t, "Use tabs for indentation", cWinner.Content)
	cLoser, err = svc.Get(env.ctx, env.owner1, bot.ID, conflictB.ID)
	require.NoError(t, err)
	assert.False(t, cLoser.SupersededBy.Valid)
	lowAfter, err = svc.Get(env.ctx, env.owner1, bot.ID, lowVal.ID)
	require.NoError(t, err)
	assert.False(t, lowAfter.ExpiredAt.Valid)
}

func TestBotMemoryUpkeep_LLMFailureFallsBackToDeterministic(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "fallback-bot")

	// TTL-due memory.
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	expiredRes, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "expired fact", ExpiresAt: &past,
	})
	require.NoError(t, err)
	// Exact duplicate pair with distinct rows/dedup keys.
	dupLow := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, "note", "duplicate exact fact", "dup-low", 0.4, nil)
	dupHigh := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, "note", "duplicate exact fact", "dup-high", 0.8, nil)
	// Near-duplicate pair for deterministic semantic fallback (different dedup keys).
	semA := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, "note",
		"Always run the database migration before starting the server.", "sem-a", 0.7, nil)
	semB := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, "note",
		"always run the database migration before starting the server!", "sem-b", 0.9, nil)
	// Idle memory for confidence decay + low-value cleanup.
	aged := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, "note", "stale ancient note", "aged", 0.2, nil)
	ageBotMemoryRow(t, env, aged.ID, 120*24*time.Hour, nil)

	svc.SetUpkeepLLM(&mockBotMemoryUpkeepLLM{err: errors.New("model unavailable: 503")})
	svc.SetUpkeepConfig(service.BotMemoryUpkeepConfig{
		DecayAfter:        24 * time.Hour,
		DecayFactor:       0.5,
		MinConfidence:     0.05,
		LowValueThreshold: 0.15,
		LowValueIdle:      90 * 24 * time.Hour,
		SemanticThreshold: 0.80,
	})

	res, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err, "LLM failure must not fail the upkeep pass")
	assert.False(t, res.LLMUsed)
	assert.True(t, res.Fallback)
	assert.Equal(t, 1, res.Expired)
	assert.GreaterOrEqual(t, res.Merged, 2, "exact + deterministic semantic duplicates merged")
	assert.GreaterOrEqual(t, res.SemanticMerged, 1)
	assert.GreaterOrEqual(t, res.Decayed, 1)
	assert.GreaterOrEqual(t, res.Cleaned, 1)
	require.True(t, res.Changed)
	require.NotNil(t, res.Version)
	assert.Contains(t, res.Version.Summary, "llm=fallback")
	require.NotNil(t, res.AuditEvent)
	assert.Contains(t, res.AuditEvent.Details, "\"fallback\":true")

	// Every memory row still exists (no hard deletion/data loss).
	all, err := svc.List(env.ctx, env.owner1, bot.ID, service.BotMemoryListFilter{
		IncludeInactive: true, IncludeDeleted: true, IncludeSuperseded: true,
	})
	require.NoError(t, err)
	assert.Len(t, all, 6)

	gotExpired, err := svc.Get(env.ctx, env.owner1, bot.ID, expiredRes.Memory.ID)
	require.NoError(t, err)
	assert.True(t, gotExpired.ExpiredAt.Valid)

	gotLow, err := svc.Get(env.ctx, env.owner1, bot.ID, dupLow.ID)
	require.NoError(t, err)
	require.True(t, gotLow.SupersededBy.Valid)
	assert.Equal(t, dupHigh.ID, gotLow.SupersededBy.Int64)

	// Semantic fallback kept the higher-confidence keeper and its content.
	gotA, err := svc.Get(env.ctx, env.owner1, bot.ID, semA.ID)
	require.NoError(t, err)
	gotB, err := svc.Get(env.ctx, env.owner1, bot.ID, semB.ID)
	require.NoError(t, err)
	var retired, keeper store.BotMemory
	if gotA.SupersededBy.Valid {
		retired, keeper = gotA, gotB
	} else {
		retired, keeper = gotB, gotA
	}
	require.True(t, retired.SupersededBy.Valid)
	assert.Equal(t, keeper.ID, retired.SupersededBy.Int64)
	assert.False(t, keeper.SupersededBy.Valid)

	gotAged, err := svc.Get(env.ctx, env.owner1, bot.ID, aged.ID)
	require.NoError(t, err)
	// confidence 0.2 * 0.5 = 0.1 <= low-value threshold and idle -> expired
	assert.True(t, gotAged.ExpiredAt.Valid)
	assert.LessOrEqual(t, gotAged.Confidence, 0.15)

	// Undo brings everything back via a new version.
	undo, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.NoError(t, err)
	require.True(t, undo.Changed)
	gotAged, err = svc.Get(env.ctx, env.owner1, bot.ID, aged.ID)
	require.NoError(t, err)
	assert.False(t, gotAged.ExpiredAt.Valid)
	assert.Equal(t, 0.2, gotAged.Confidence)
	gotLow, err = svc.Get(env.ctx, env.owner1, bot.ID, dupLow.ID)
	require.NoError(t, err)
	assert.False(t, gotLow.SupersededBy.Valid)
}

func TestBotMemoryUpkeep_ConfidenceDecayAndLowValueCleanup(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "decay-bot")

	write := func(content string, conf float64) store.BotMemory {
		t.Helper()
		c := conf
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: content, Confidence: &c,
		})
		require.NoError(t, err)
		return res.Memory
	}
	fresh := write("fresh recent fact", 0.8)
	idle := write("idle fact that should decay", 0.8)
	used := write("recently used old fact", 0.8)
	lowValue := write("low value old fact", 0.1)
	// make core memory old too; it must still be untouched by decay/cleanup.
	core, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
		Scope: service.BotMemoryScopeBot, ScopeID: 0, Kind: service.BotMemoryKindCore,
		Content: "core memory stays untouched", Confidence: 0.2,
		SourceType: service.BotMemorySourceManual, Version: 1, DedupKey: "core-old",
	})
	require.NoError(t, err)
	ageBotMemoryRow(t, env, idle.ID, 3*24*time.Hour, nil)
	ageBotMemoryRow(t, env, used.ID, 3*24*time.Hour, durationPtr(0))
	ageBotMemoryRow(t, env, lowValue.ID, 20*24*time.Hour, nil)
	ageBotMemoryRow(t, env, core.ID, 200*24*time.Hour, nil)

	svc.SetUpkeepConfig(service.BotMemoryUpkeepConfig{
		DecayAfter:        24 * time.Hour,
		DecayFactor:       0.5,
		MinConfidence:     0.05,
		LowValueThreshold: 0.15,
		LowValueIdle:      10 * 24 * time.Hour,
	})

	res, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Equal(t, 2, res.Decayed, "idle + low-value rows decay; fresh/used/core do not")
	assert.Equal(t, 1, res.Cleaned, "only the low-confidence idle row is cleaned")

	gotFresh, err := svc.Get(env.ctx, env.owner1, bot.ID, fresh.ID)
	require.NoError(t, err)
	assert.Equal(t, 0.8, gotFresh.Confidence)
	gotIdle, err := svc.Get(env.ctx, env.owner1, bot.ID, idle.ID)
	require.NoError(t, err)
	assert.InDelta(t, 0.4, gotIdle.Confidence, 1e-9)
	assert.False(t, gotIdle.ExpiredAt.Valid)
	gotUsed, err := svc.Get(env.ctx, env.owner1, bot.ID, used.ID)
	require.NoError(t, err)
	assert.Equal(t, 0.8, gotUsed.Confidence, "recently used memory must not decay")
	gotLow, err := svc.Get(env.ctx, env.owner1, bot.ID, lowValue.ID)
	require.NoError(t, err)
	assert.InDelta(t, 0.05, gotLow.Confidence, 1e-9)
	assert.True(t, gotLow.ExpiredAt.Valid)
	assert.False(t, gotLow.DeletedAt.Valid)
	gotCore, err := svc.Get(env.ctx, env.owner1, bot.ID, core.ID)
	require.NoError(t, err)
	assert.Equal(t, 0.2, gotCore.Confidence)
	assert.False(t, gotCore.ExpiredAt.Valid)

	// A second immediate pass is a no-op: decay bumped updated_at and the
	// low-value row is already expired.
	res2, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.False(t, res2.Changed)
	assert.Equal(t, 0, res2.Decayed)
	assert.Nil(t, res2.Version)
}

func durationPtr(d time.Duration) *time.Duration {
	return &d
}

func TestBotMemoryUpkeep_RunScopeExpiryCleanup(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "run-scope-bot")

	doneRun, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, ExplicitProjectID: int64Ptr(env.p1.ID),
	})
	require.NoError(t, err)
	activeRun, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, ExplicitProjectID: int64Ptr(env.p1.ID),
	})
	require.NoError(t, err)
	// Mark the first run terminal.
	_, err = env.db.Exec(`UPDATE session_runs SET status = 'done', finished_at = CURRENT_TIMESTAMP WHERE id = ?`, doneRun.ID)
	require.NoError(t, err)

	writeRun := func(runID int64, content string) store.BotMemory {
		t.Helper()
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeRun,
			ScopeID: runID, Content: content,
		})
		require.NoError(t, err)
		return res.Memory
	}
	doneMem := writeRun(doneRun.ID, "temporary fact for finished run")
	activeMem := writeRun(activeRun.ID, "temporary fact for running run")

	// A raw run-scope memory pointing at a non-existent run.
	orphan, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
		Scope: service.BotMemoryScopeRun, ScopeID: 987654, Kind: "note",
		Content: "orphaned run fact", Confidence: 0.6,
		SourceType: service.BotMemorySourceManual, Version: 1, DedupKey: "orphan-run",
	})
	require.NoError(t, err)

	res, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, res.RunExpired)
	require.True(t, res.Changed)
	require.NotNil(t, res.Version)
	diff, err := svc.DiffMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, "status=expired")

	gotDone, err := svc.Get(env.ctx, env.owner1, bot.ID, doneMem.ID)
	require.NoError(t, err)
	assert.True(t, gotDone.ExpiredAt.Valid)
	gotOrphan, err := svc.Get(env.ctx, env.owner1, bot.ID, orphan.ID)
	require.NoError(t, err)
	assert.True(t, gotOrphan.ExpiredAt.Valid)
	gotActive, err := svc.Get(env.ctx, env.owner1, bot.ID, activeMem.ID)
	require.NoError(t, err)
	assert.False(t, gotActive.ExpiredAt.Valid, "run memory of an active run must stay active")

	// Undo restores the run-scope cleanup.
	undo, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.NoError(t, err)
	require.True(t, undo.Changed)
	gotDone, err = svc.Get(env.ctx, env.owner1, bot.ID, doneMem.ID)
	require.NoError(t, err)
	assert.False(t, gotDone.ExpiredAt.Valid)
	gotOrphan, err = svc.Get(env.ctx, env.owner1, bot.ID, orphan.ID)
	require.NoError(t, err)
	assert.False(t, gotOrphan.ExpiredAt.Valid)
}

func TestAnthropicBotMemoryUpkeepLLM_HTTPMockAndErrors(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("NIUNIU_BOT_MEMORY_LLM_MODEL", "")
	t.Setenv("NIUNIU_BOT_MEMORY_LLM_ENDPOINT", "")

	var received atomic.Int32
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		assert.Equal(t, "test-key", r.Header.Get("x-api-key"))
		assert.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&lastBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"` +
			`Here is the result:\n` + "```json\\n" +
			`{\"summary\":\"index summary\",\"summaries\":[{\"member_ids\":[1,2],\"content\":\"compressed\",\"kind\":\"summary\",\"confidence\":0.8}],\"merges\":[],\"conflicts\":[],\"low_value_ids\":[]}` +
			"\\n```" + `"}]}`))
	}))
	defer srv.Close()

	client := service.NewAnthropicBotMemoryUpkeepLLM("test-key", "test-model", srv.URL)
	out, err := client.AnalyzeBotMemories(context.Background(), service.BotMemoryUpkeepLLMRequest{
		BotID: 7,
		Memories: []service.BotMemoryUpkeepLLMMemory{
			{ID: 1, Scope: "bot", Kind: "note", Content: "first fact", Confidence: 0.7, SourceType: "manual"},
			{ID: 2, Scope: "bot", Kind: "note", Content: "second fact", Confidence: 0.6, SourceType: "manual"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), received.Load())
	assert.Equal(t, "index summary", out.Summary)
	require.Len(t, out.Summaries, 1)
	assert.Equal(t, []int64{1, 2}, out.Summaries[0].MemberIDs)
	assert.Equal(t, "compressed", out.Summaries[0].Content)
	assert.Equal(t, "test-model", lastBody["model"])
	systemPrompt, _ := lastBody["system"].(string)
	assert.Contains(t, systemPrompt, "JSON")
	msgs, _ := lastBody["messages"].([]any)
	require.Len(t, msgs, 1)
	msg, _ := msgs[0].(map[string]any)
	content, _ := msg["content"].(string)
	assert.Contains(t, content, "first fact")

	// Non-200 HTTP response -> error (caller falls back).
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	}))
	defer badSrv.Close()
	_, err = service.NewAnthropicBotMemoryUpkeepLLM("k", "m", badSrv.URL).AnalyzeBotMemories(context.Background(), service.BotMemoryUpkeepLLMRequest{
		Memories: []service.BotMemoryUpkeepLLMMemory{{ID: 1, Content: "x"}},
	})
	require.Error(t, err)

	// Malformed model output -> invalid output error.
	garbageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"not json at all"}]}`))
	}))
	defer garbageSrv.Close()
	_, err = service.NewAnthropicBotMemoryUpkeepLLM("k", "m", garbageSrv.URL).AnalyzeBotMemories(context.Background(), service.BotMemoryUpkeepLLMRequest{
		Memories: []service.BotMemoryUpkeepLLMMemory{{ID: 1, Content: "x"}},
	})
	require.ErrorIs(t, err, service.ErrBotMemoryLLMInvalidOutput)

	// Unconfigured official endpoint -> not-configured error.
	_, err = service.NewAnthropicBotMemoryUpkeepLLM("", "m", "https://api.anthropic.com/v1/messages").AnalyzeBotMemories(context.Background(), service.BotMemoryUpkeepLLMRequest{
		Memories: []service.BotMemoryUpkeepLLMMemory{{ID: 1, Content: "x"}},
	})
	require.ErrorIs(t, err, service.ErrBotMemoryLLMNotConfigured)
}

// TestBotMemoryUpkeep_RealModelSummaryQuality is opt-in: it calls the real
// Anthropic API and validates summary quality. Run with:
//
//	NIUNIU_RUN_REAL_LLM_TESTS=1 ANTHROPIC_API_KEY=... go test ./internal/service -run RealModelSummaryQuality
func TestBotMemoryUpkeep_RealModelSummaryQuality(t *testing.T) {
	if os.Getenv("NIUNIU_RUN_REAL_LLM_TESTS") != "1" {
		t.Skip("set NIUNIU_RUN_REAL_LLM_TESTS=1 to run the real-model memory summary test")
	}
	if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) == "" {
		t.Skip("ANTHROPIC_API_KEY not set")
	}
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "real-model-bot")
	contents := []string{
		"Deploy uses the blue-green workflow and runs canary checks for 10 minutes.",
		"Blue-green deploy deployment runs canary checks before full traffic cutover.",
		"Before deploying, run pnpm lint and the smoke test suite.",
		"Run pnpm lint and smoke tests before every deploy so regressions are caught.",
	}
	ids := make([]int64, 0, len(contents))
	for i, c := range contents {
		conf := 0.8
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: c, Confidence: &conf, SourceType: service.BotMemorySourceManual,
		})
		require.NoError(t, err)
		ids = append(ids, res.Memory.ID)
		_ = i
	}
	svc.SetUpkeepConfig(service.BotMemoryUpkeepConfig{LLMTimeout: 60 * time.Second})
	svc.SetUpkeepLLM(service.NewAnthropicBotMemoryUpkeepLLM("", "", ""))
	res, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.True(t, res.LLMUsed, "real model call should succeed; fallback=%v", res.Fallback)
	assert.NotEmpty(t, res.LLMSummary)
	assert.GreaterOrEqual(t, res.Merged+res.Summarized+res.Conflicts, 1, "model should compress or merge related memories")

	active, err := svc.List(env.ctx, env.owner1, bot.ID, service.BotMemoryListFilter{})
	require.NoError(t, err)
	assert.NotEmpty(t, active)
	combined := ""
	for _, m := range active {
		combined += m.Content + "\n"
	}
	lower := strings.ToLower(combined)
	assert.True(t, strings.Contains(lower, "blue-green") || strings.Contains(lower, "blue green"),
		"summary must preserve the blue-green deploy fact: %s", combined)
	assert.True(t, strings.Contains(lower, "canary"), "summary must preserve canary checks: %s", combined)
	assert.True(t, strings.Contains(lower, "pnpm") || strings.Contains(lower, "lint") || strings.Contains(lower, "smoke"),
		"summary must preserve test/lint instructions: %s", combined)
	_ = ids
}

func TestBotMemory_WriteSupersedeProtections(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "protect-bot")

	core, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Kind: service.BotMemoryKindCore, Content: "owner core memory",
	})
	require.NoError(t, err)
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "try to retire core memory", SupersedesID: &core.Memory.ID,
	})
	require.ErrorIs(t, err, service.ErrBotMemoryProtected)
	gotCore, err := svc.Get(env.ctx, env.owner1, bot.ID, core.Memory.ID)
	require.NoError(t, err)
	assert.False(t, gotCore.SupersededBy.Valid)

	userMem, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser,
		Content: "user preference v1",
	})
	require.NoError(t, err)
	_, err = svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser,
		Content: "user preference v2", SupersedesID: &userMem.Memory.ID,
	})
	require.ErrorIs(t, err, service.ErrBotMemoryDeleteConfirm)

	confirmed, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser,
		Content: "user preference v2", SupersedesID: &userMem.Memory.ID, OwnerConfirmed: true,
	})
	require.NoError(t, err)
	require.True(t, confirmed.SupersededID == userMem.Memory.ID)
	oldUser, err := svc.Get(env.ctx, env.owner1, bot.ID, userMem.Memory.ID)
	require.NoError(t, err)
	require.True(t, oldUser.SupersededBy.Valid)
	assert.Equal(t, confirmed.Memory.ID, oldUser.SupersededBy.Int64)
}
