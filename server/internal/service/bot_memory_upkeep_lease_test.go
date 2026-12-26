package service_test

import (
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedDueBotMemories(t *testing.T, env *botTestEnv, botID int64, n int) []int64 {
	t.Helper()
	past := time.Now().Add(-time.Hour).UTC()
	ids := make([]int64, 0, n)
	for i := 0; i < n; i++ {
		m, err := env.q.CreateBotMemory(env.ctx, store.CreateBotMemoryParams{
			BotID: botID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
			Scope: service.BotMemoryScopeBot, ScopeID: 0, Kind: "note",
			Content: "lease-due-fact", Confidence: 0.5,
			SourceType: service.BotMemorySourceManual, Version: 1,
			DedupKey:  "lease-due-" + time.Now().Format("150405.000000000") + "-" + itoaInt(i),
			ExpiresAt: sql.NullTime{Time: past, Valid: true},
		})
		require.NoError(t, err)
		ids = append(ids, m.ID)
	}
	return ids
}

func itoaInt(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestBotMemoryUpkeep_LeaseSkipsOtherInstanceAndReclaimsExpired(t *testing.T) {
	env := newBotTestEnv(t)
	svcA := service.NewBotMemoryService(env.q, env.db)
	svcB := service.NewBotMemoryService(env.q, env.db)
	bot := env.newBot(t, env.owner1, "lease-bot")
	ids := seedDueBotMemories(t, env, bot.ID, 1)

	nowMs := time.Now().UnixMilli()
	_, err := env.db.Exec(`INSERT INTO bot_memory_upkeep_leases
		(bot_id, owner_type, owner_id, holder, lease_expires_at_ms, acquired_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		bot.ID, env.owner1.Type, env.owner1.ID, "other-instance", nowMs+60_000, nowMs, nowMs)
	require.NoError(t, err)

	res, err := svcA.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.True(t, res.LeaseSkipped, "a held lease must skip instead of running concurrently")
	assert.False(t, res.Changed)
	versions, err := svcA.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.Empty(t, versions, "skipped run must not create a version or audit event")
	m, err := svcA.Get(env.ctx, env.owner1, bot.ID, ids[0])
	require.NoError(t, err)
	assert.False(t, m.ExpiredAt.Valid, "skipped run must not mutate memories")

	// Undo is also serialized and reports a conflict rather than skipping.
	_, err = svcB.UndoMemoryVersion(env.ctx, env.owner1, bot.ID, 1)
	assert.ErrorIs(t, err, service.ErrBotMemoryUpkeepLocked)

	// An expired lease is reclaimed by another instance.
	_, err = env.db.Exec(`UPDATE bot_memory_upkeep_leases SET lease_expires_at_ms = ? WHERE bot_id = ?`,
		nowMs-1000, bot.ID)
	require.NoError(t, err)
	res, err = svcB.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.False(t, res.LeaseSkipped)
	assert.True(t, res.Changed)
	assert.Equal(t, 1, res.Expired)
	require.NotNil(t, res.Version)
	assert.Equal(t, int64(1), res.Version.Version)

	var leaseRows int
	require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM bot_memory_upkeep_leases WHERE bot_id = ?`, bot.ID).Scan(&leaseRows))
	assert.Equal(t, 0, leaseRows, "lease must be released when the pass finishes")

	// A later pass from another instance is a no-op and records no duplicate version.
	res, err = svcA.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	assert.False(t, res.LeaseSkipped)
	assert.False(t, res.Changed)
	versions, err = svcA.ListMemoryVersions(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
}

func TestBotMemoryUpkeep_ConcurrentInstancesDoNotDuplicateWork(t *testing.T) {
	env := newBotTestEnv(t)
	env.db.SetMaxOpenConns(1)
	bot := env.newBot(t, env.owner1, "concurrent-upkeep-bot")
	ids := seedDueBotMemories(t, env, bot.ID, 25)

	const instances = 4
	results := make([]service.BotMemoryUpkeepResult, instances)
	errs := make([]error, instances)
	var wg sync.WaitGroup
	for i := 0; i < instances; i++ {
		svc := service.NewBotMemoryService(env.q, env.db)
		wg.Add(1)
		go func(idx int, s *service.BotMemoryService) {
			defer wg.Done()
			results[idx], errs[idx] = s.RunMemoryUpkeep(env.ctx, env.owner1, bot.ID)
		}(i, svc)
	}
	wg.Wait()

	changed := 0
	expired := 0
	for i := 0; i < instances; i++ {
		require.NoError(t, errs[i])
		if results[i].Changed {
			changed++
			expired += results[i].Expired
		}
	}
	assert.Equal(t, 1, changed, "exactly one instance may perform the upkeep changes")
	assert.Equal(t, len(ids), expired, "each due memory is expired once")

	versions, err := env.q.ListBotMemoryVersions(env.ctx, store.ListBotMemoryVersionsParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID,
	})
	require.NoError(t, err)
	assert.Len(t, versions, 1, "concurrent instances must not create duplicate versions")

	var leaseRows int
	require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM bot_memory_upkeep_leases WHERE bot_id = ?`, bot.ID).Scan(&leaseRows))
	assert.Equal(t, 0, leaseRows)
}
