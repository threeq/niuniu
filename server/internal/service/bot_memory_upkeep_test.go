package service_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rawBotMemory(t *testing.T, env *botTestEnv, botID int64, scope string, scopeID int64, kind, content, dedupKey string, conf float64, expiresAt *time.Time) store.BotMemory {
	t.Helper()
	var exp sql.NullTime
	if expiresAt != nil {
		exp = sql.NullTime{Time: *expiresAt, Valid: true}
	}
	m, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
		BotID:      botID,
		OwnerType:  env.owner1.Type,
		OwnerID:    env.owner1.ID,
		Scope:      scope,
		ScopeID:    scopeID,
		Kind:       kind,
		Content:    content,
		Confidence: conf,
		SourceType: service.BotMemorySourceManual,
		Version:    1,
		DedupKey:   dedupKey,
		ExpiresAt:  exp,
	})
	require.NoError(t, err)
	return m
}

func TestBotMemoryUpkeep_ExpireDedupDiffUndo(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "upkeep-bot")

	// Due memory -> marked expired by upkeep.
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	expiredRes, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "expired fact", ExpiresAt: &past,
	})
	require.NoError(t, err)

	// Duplicate active memories in bot and project scopes -> merged.
	botDupLow := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, "note", "duplicate bot fact", "dup-bot", 0.4, nil)
	botDupHigh := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, "note", "duplicate bot fact", "dup-bot", 0.9, nil)
	projDupLow := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeProject, env.p1.ID, "note", "duplicate project fact", "dup-proj", 0.6, nil)
	projDupHigh := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeProject, env.p1.ID, "note", "duplicate project fact", "dup-proj", 0.8, nil)

	// Owner core memory with a due expiry must never be touched by upkeep.
	core := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeBot, 0, service.BotMemoryKindCore, "owner core fact", "core", 1.0, &past)

	// User-scope duplicates require Owner confirmation and must not be auto-merged.
	userA := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeUser, env.owner1.ID, "note", "user duplicate fact", "dup-user", 0.6, nil)
	userB := rawBotMemory(t, env, bot.ID, service.BotMemoryScopeUser, env.owner1.ID, "note", "user duplicate fact", "dup-user", 0.5, nil)

	res, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.True(t, res.Changed)
	assert.Equal(t, 1, res.Expired)
	assert.Equal(t, 2, res.Merged)
	require.NotNil(t, res.Version)
	// v1 was the expired memory's write version; upkeep adds v2.
	assert.Equal(t, int64(2), res.Version.Version)
	assert.Equal(t, service.BotMemoryVersionKindUpkeep, res.Version.Kind)
	assert.Equal(t, service.BotAssetActorSystem, res.Version.Author)
	assert.Equal(t, service.BotMemoryUpkeepSource, res.Version.SourceType)
	assert.Equal(t, service.BotMemoryVersionStatusApplied, res.Version.Status)
	assert.NotEmpty(t, res.Version.Diff)
	assert.NotEmpty(t, res.Version.BeforeSnapshot)
	assert.NotEmpty(t, res.Version.AfterSnapshot)
	require.NotNil(t, res.AuditEvent)
	assert.Equal(t, service.BotAuditEventMemoryUpkeep, res.AuditEvent.EventType)
	assert.Equal(t, service.BotAssetActorSystem, res.AuditEvent.Actor)
	assert.Equal(t, service.BotAuditOutcomeAllowed, res.AuditEvent.Outcome)

	// Expired memory is marked, core memory is untouched.
	gotExpired, err := svc.Get(env.ctx, env.owner1, bot.ID, expiredRes.Memory.ID)
	require.NoError(t, err)
	assert.True(t, gotExpired.ExpiredAt.Valid)
	gotCore, err := svc.Get(env.ctx, env.owner1, bot.ID, core.ID)
	require.NoError(t, err)
	assert.False(t, gotCore.ExpiredAt.Valid, "core memory must never be modified by upkeep")
	assert.Equal(t, core.Content, gotCore.Content)

	// Duplicates were superseded to the higher-confidence survivor.
	gotLow, err := svc.Get(env.ctx, env.owner1, bot.ID, botDupLow.ID)
	require.NoError(t, err)
	require.True(t, gotLow.SupersededBy.Valid)
	assert.Equal(t, botDupHigh.ID, gotLow.SupersededBy.Int64)
	gotHigh, err := svc.Get(env.ctx, env.owner1, bot.ID, botDupHigh.ID)
	require.NoError(t, err)
	assert.False(t, gotHigh.SupersededBy.Valid)

	projLow, err := svc.Get(env.ctx, env.owner1, bot.ID, projDupLow.ID)
	require.NoError(t, err)
	require.True(t, projLow.SupersededBy.Valid)
	assert.Equal(t, projDupHigh.ID, projLow.SupersededBy.Int64)

	// User-scope memories were left alone.
	for _, id := range []int64{userA.ID, userB.ID} {
		m, gerr := svc.Get(env.ctx, env.owner1, bot.ID, id)
		require.NoError(t, gerr)
		assert.False(t, m.SupersededBy.Valid)
		assert.False(t, m.DeletedAt.Valid)
	}

	// Version list, get and diff (write version + upkeep version).
	versions, err := svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	diff, err := svc.DiffMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.NoError(t, err)
	assert.Equal(t, res.Version.Diff, diff.Diff)
	assert.Contains(t, diff.Diff, "status=expired")
	assert.Contains(t, diff.Diff, "status=superseded_by=")
	assert.NotEmpty(t, diff.BeforeSnapshot)
	assert.NotEmpty(t, diff.AfterSnapshot)

	// Cross-bot / cross-owner isolation.
	otherBot := env.newBot(t, env.owner1, "other-upkeep-bot")
	_, err = svc.GetMemoryVersion(env.ctx, env.owner1, otherBot.ID, res.Version.ID)
	require.ErrorIs(t, err, service.ErrBotMemoryVersionNotFound)
	_, err = svc.ListMemoryVersions(env.ctx, env.owner2, bot.ID)
	require.ErrorIs(t, err, service.ErrBotNotFound)

	// Undo restores the maintenance state by creating a NEW version.
	undo, err := svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.NoError(t, err)
	require.True(t, undo.Changed)
	assert.Equal(t, 3, undo.Restored)
	require.NotNil(t, undo.Version)
	assert.Equal(t, int64(3), undo.Version.Version)
	assert.Equal(t, service.BotMemoryVersionKindUndo, undo.Version.Kind)
	assert.Equal(t, service.BotAssetActorOwner, undo.Version.Author)
	assert.Equal(t, service.BotMemoryUpkeepUndoSource, undo.Version.SourceType)
	require.NotNil(t, undo.AuditEvent)
	assert.Equal(t, service.BotAuditEventMemoryUpkeepUndo, undo.AuditEvent.EventType)

	gotExpired, err = svc.Get(env.ctx, env.owner1, bot.ID, expiredRes.Memory.ID)
	require.NoError(t, err)
	assert.False(t, gotExpired.ExpiredAt.Valid)
	gotLow, err = svc.Get(env.ctx, env.owner1, bot.ID, botDupLow.ID)
	require.NoError(t, err)
	assert.False(t, gotLow.SupersededBy.Valid)
	projLow, err = svc.Get(env.ctx, env.owner1, bot.ID, projDupLow.ID)
	require.NoError(t, err)
	assert.False(t, projLow.SupersededBy.Valid)

	// History is preserved: write, upkeep and undo versions remain.
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.Len(t, versions, 3)

	// The older version can no longer be undone while a newer one exists.
	_, err = svc.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, res.Version.ID)
	require.ErrorIs(t, err, service.ErrBotMemoryVersionConflict)
}

func TestBotMemoryUpkeep_NoChangeCreatesNoVersion(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "clean-bot")
	_, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Content: "single active fact",
	})
	require.NoError(t, err)
	before, err := svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.Len(t, before, 1) // the write itself is versioned

	res, err := svc.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.False(t, res.Changed)
	assert.Nil(t, res.Version)
	assert.Nil(t, res.AuditEvent)
	versions, err := svc.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.Len(t, versions, len(before), "no-op upkeep must not create a version")
}

func TestBotMemoryDeleteProtection_ActorAware(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "delete-bot")

	core, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Kind: service.BotMemoryKindCore, Content: "owner core memory",
	})
	require.NoError(t, err)
	botMem, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Content: "bot fact",
	})
	require.NoError(t, err)
	userMem, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser, Content: "user preference",
	})
	require.NoError(t, err)

	// Neither Bot nor Owner can delete a core memory.
	require.ErrorIs(t, svc.DeleteByBot(env.ctx, env.owner1, bot.ID, core.Memory.ID), service.ErrBotMemoryProtected)
	require.ErrorIs(t, svc.DeleteWithConfirmation(env.ctx, env.owner1, bot.ID, core.Memory.ID, true), service.ErrBotMemoryProtected)

	// Bot cannot delete a user-scope memory; Owner confirmation is required.
	require.ErrorIs(t, svc.DeleteByBot(env.ctx, env.owner1, bot.ID, userMem.Memory.ID), service.ErrBotMemoryDeleteConfirm)
	require.ErrorIs(t, svc.DeleteWithConfirmation(env.ctx, env.owner1, bot.ID, userMem.Memory.ID, false), service.ErrBotMemoryDeleteConfirm)
	require.NoError(t, svc.DeleteWithConfirmation(env.ctx, env.owner1, bot.ID, userMem.Memory.ID, true))

	// Bot may delete its own non-core, non-user memory.
	require.NoError(t, svc.DeleteByBot(env.ctx, env.owner1, bot.ID, botMem.Memory.ID))
	_, err = svc.Get(env.ctx, env.owner1, bot.ID, core.Memory.ID)
	require.NoError(t, err)

	// Invalid actor is rejected.
	require.ErrorIs(t, svc.DeleteByActor(env.ctx, env.owner1, bot.ID, core.Memory.ID, "external", false), service.ErrBotMemoryActorInvalid)

	// Audit rows are append-only at the storage level: direct UPDATE/DELETE fail.
	rows, err := env.db.Query(`SELECT COUNT(*) FROM bot_audit_events`)
	require.NoError(t, err)
	require.True(t, rows.Next())
	rows.Close()
	if _, err := env.db.Exec(`UPDATE bot_audit_events SET outcome = 'allowed' WHERE event_type = 'memory_delete'`); err == nil {
		t.Fatal("expected direct audit UPDATE to be rejected")
	}
	if _, err := env.db.Exec(`DELETE FROM bot_audit_events`); err == nil {
		t.Fatal("expected direct audit DELETE to be rejected")
	}
}

func TestBotMemoryUpkeep_ScheduledPassSkipsInactiveAndKillSwitch(t *testing.T) {
	env, svc := newBotMemoryEnv(t)
	active := env.newBot(t, env.owner1, "scheduled-active")
	paused := env.newBot(t, env.owner1, "scheduled-paused")
	otherActive := env.newBot(t, env.owner2, "scheduled-other")

	pausedStatus := service.BotStatusPaused
	_, err := env.svc.UpdateBot(env.ctx, env.owner1, paused.ID, service.UpdateBotInput{Status: &pausedStatus})
	require.NoError(t, err)
	// Kill switch ON for owner2: its active Bot must be skipped.
	_, err = env.db.Exec(`INSERT INTO bot_safety_controls (owner_type, owner_id, kill_switch_enabled, reason, updated_by)
		VALUES (?, ?, 1, 'test', 'owner')`, env.owner2.Type, env.owner2.ID)
	require.NoError(t, err)

	past := time.Now().Add(-time.Hour).UTC()
	seedExpired := func(owner service.OwnerRef, botID int64, content string) store.BotMemory {
		t.Helper()
		m, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
			BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
			Scope: service.BotMemoryScopeBot, ScopeID: 0, Kind: "note",
			Content: content, Confidence: 0.5, SourceType: service.BotMemorySourceManual,
			Version: 1, DedupKey: content, ExpiresAt: sql.NullTime{Time: past, Valid: true},
		})
		require.NoError(t, err)
		return m
	}
	activeMem := seedExpired(env.owner1, active.ID, "active expired fact")
	pausedMem := seedExpired(env.owner1, paused.ID, "paused expired fact")
	otherMem := seedExpired(env.owner2, otherActive.ID, "owner2 expired fact")

	changed, err := svc.RunScheduledUpkeep(env.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, changed, "only the active, non-kill-switched Bot should change")

	versions, err := svc.ListMemoryVersions(env.ctx, env.owner1, active.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, int64(1), versions[0].Version)
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner1, paused.ID)
	require.NoError(t, err)
	assert.Empty(t, versions)
	versions, err = svc.ListMemoryVersions(env.ctx, env.owner2, otherActive.ID)
	require.NoError(t, err)
	assert.Empty(t, versions)

	checkExpired := func(memID int64, want bool) {
		t.Helper()
		var expiredAt sql.NullTime
		require.NoError(t, env.db.QueryRow(`SELECT expired_at FROM bot_memories WHERE id = ?`, memID).Scan(&expiredAt))
		assert.Equal(t, want, expiredAt.Valid, "memory %d expired_at", memID)
	}
	checkExpired(activeMem.ID, true)
	checkExpired(pausedMem.ID, false)
	checkExpired(otherMem.ID, false)
}
