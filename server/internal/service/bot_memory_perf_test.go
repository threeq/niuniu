package service_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingDBTX records every SQL statement issued through the sqlc Queries
// wrapper so tests can assert the retrieval path does not regress into N+1
// writes or bypass the candidate cache.
type countingDBTX struct {
	mu      sync.Mutex
	base    *sql.DB
	execs   []string
	queries []string
}

func (c *countingDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	c.mu.Lock()
	c.execs = append(c.execs, query)
	c.mu.Unlock()
	return c.base.ExecContext(ctx, query, args...)
}

func (c *countingDBTX) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return c.base.PrepareContext(ctx, query)
}

func (c *countingDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
	return c.base.QueryContext(ctx, query, args...)
}

func (c *countingDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
	return c.base.QueryRowContext(ctx, query, args...)
}

func (c *countingDBTX) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.execs = nil
	c.queries = nil
}

func (c *countingDBTX) execMatching(substr string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, q := range c.execs {
		if strings.Contains(q, substr) {
			out = append(out, q)
		}
	}
	return out
}

func (c *countingDBTX) queryMatching(substr string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, q := range c.queries {
		if strings.Contains(q, substr) {
			out = append(out, q)
		}
	}
	return out
}

func newCountingBotMemoryService(t *testing.T, env *botTestEnv) (*service.BotMemoryService, *countingDBTX) {
	t.Helper()
	counter := &countingDBTX{base: env.db}
	return service.NewBotMemoryService(store.New(counter), env.db), counter
}

func TestBotMemoryService_TouchLastUsedIsBatched(t *testing.T) {
	env := newBotTestEnv(t)
	svc, counter := newCountingBotMemoryService(t, env)
	bot := env.newBot(t, env.owner1, "batch-touch-bot")

	ids := make([]int64, 0, 30)
	for i := 0; i < 30; i++ {
		res, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: fmt.Sprintf("batch memory %d", i),
		})
		require.NoError(t, err)
		ids = append(ids, res.Memory.ID)
	}

	counter.reset()
	require.NoError(t, svc.TouchLastUsed(env.ctx, append(ids, ids[0], 0, -5)))
	assert.Len(t, counter.execMatching("UPDATE bot_memories"), 1,
		"duplicate/invalid ids must still collapse into one batched UPDATE")
	for _, id := range ids {
		m, err := svc.Get(env.ctx, env.owner1, bot.ID, id)
		require.NoError(t, err)
		assert.True(t, m.LastUsedAt.Valid, "memory %d should be touched", id)
	}

	counter.reset()
	require.NoError(t, svc.TouchLastUsed(env.ctx, nil))
	require.NoError(t, svc.TouchLastUsed(env.ctx, []int64{0, -3}))
	assert.Empty(t, counter.execMatching("UPDATE bot_memories"), "empty/invalid id lists are no-ops")

	counter.reset()
	many := make([]int64, 900)
	for i := range many {
		many[i] = int64(i + 1)
	}
	require.NoError(t, svc.TouchLastUsed(env.ctx, many))
	assert.Len(t, counter.execMatching("UPDATE bot_memories"), 3, "900 ids chunk into 3 statements of 400")
}

func TestBotMemoryService_RetrieveBatchesTouchAndCachesCandidates(t *testing.T) {
	env := newBotTestEnv(t)
	svc, counter := newCountingBotMemoryService(t, env)
	bot := env.newBot(t, env.owner1, "cache-bot")

	for i := 0; i < 15; i++ {
		_, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
			Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
			Content: fmt.Sprintf("cached memory fact %d", i),
		})
		require.NoError(t, err)
	}

	in := service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "cached memory fact",
	}

	counter.reset()
	hits, err := svc.Retrieve(env.ctx, in)
	require.NoError(t, err)
	require.Len(t, hits, 15)
	assert.Len(t, counter.execMatching("UPDATE bot_memories"), 1,
		"retrieval must touch all selected memories in one batched UPDATE")
	assert.Len(t, counter.queryMatching("AND scope = ?"), 1,
		"first retrieval loads the scope slice once")

	counter.reset()
	hits2, err := svc.Retrieve(env.ctx, in)
	require.NoError(t, err)
	require.Len(t, hits2, 15)
	assert.Empty(t, counter.queryMatching("AND scope = ?"),
		"second retrieval should serve candidates from cache without a scope query")
	assert.Len(t, counter.execMatching("UPDATE bot_memories"), 1,
		"batched touch stays one write on the cached path")

	// Service-side writes invalidate the candidate cache immediately.
	created, err := svc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "newly written canary memory zeta",
	})
	require.NoError(t, err)
	counter.reset()
	updated, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "canary memory zeta",
		Limit:  1,
	})
	require.NoError(t, err)
	require.Len(t, updated, 1)
	assert.Equal(t, created.Memory.ID, updated[0].Memory.ID)
	assert.Len(t, counter.queryMatching("AND scope = ?"), 1,
		"write must invalidate the cache so the scope query runs again")
}

func seedRawBotMemories(tb testing.TB, db *sql.DB, bot store.Bot, n int) {
	tb.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(tb, err)
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO bot_memories
		(bot_id, owner_type, owner_id, scope, scope_id, kind, content, confidence, source_type, version, dedup_key)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	require.NoError(tb, err)
	defer func() { _ = stmt.Close() }()
	for i := 0; i < n; i++ {
		content := fmt.Sprintf("bulk synthetic memory %d deployment checklist", i)
		if i == n/2 {
			content = "canary-marker-7931 blue-green deploy runbook"
		}
		_, err := stmt.ExecContext(ctx,
			bot.ID, bot.OwnerType, bot.OwnerID, service.BotMemoryScopeBot, 0,
			"note", content, 0.5+float64(i%40)/100.0, service.BotMemorySourceManual,
			1, fmt.Sprintf("bulk-%d", i))
		require.NoError(tb, err)
	}
	require.NoError(tb, tx.Commit())
}

func TestBotMemoryLargeScaleRetrieveLatencyBaseline(t *testing.T) {
	env := newBotTestEnv(t)
	svc, counter := newCountingBotMemoryService(t, env)
	bot := env.newBot(t, env.owner1, "scale-bot")
	seedRawBotMemories(t, env.db, bot, service.BotMemoryScaleBaselineMemories)

	counter.reset()
	started := time.Now()
	hits, err := svc.Retrieve(env.ctx, service.RetrieveBotMemoriesInput{
		Owner: env.owner1, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "canary-marker-7931 deploy runbook",
		Limit:  10,
	})
	elapsed := time.Since(started)
	require.NoError(t, err)
	require.Len(t, hits, 10)
	assert.Contains(t, hits[0].Memory.Content, "canary-marker-7931", "relevant memory must rank first")
	assert.Len(t, counter.execMatching("UPDATE bot_memories"), 1,
		"large-scale retrieval must still emit one touch UPDATE")
	// The regression ceiling is deliberately looser than the monitoring budget
	// to stay stable under instrumentation while catching order-of-magnitude
	// regressions. The race detector slows SQLite's row scan by an order of
	// magnitude, so only its wall-clock assertion is relaxed.
	budget := 4 * service.BotMemoryRecallLatencyBudget
	if raceDetectorEnabled {
		budget = 40 * service.BotMemoryRecallLatencyBudget
	}
	t.Logf("retrieve over %d memories took %s (monitoring budget %s)",
		service.BotMemoryScaleBaselineMemories, elapsed, service.BotMemoryRecallLatencyBudget)
	assert.LessOrEqual(t, elapsed, budget,
		"retrieve over %d memories exceeded the regression ceiling", service.BotMemoryScaleBaselineMemories)
}

func BenchmarkBotMemoryRetrieveLargeScale(b *testing.B) {
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store.Driver = "sqlite"
	if err := store.ApplySchema(db); err != nil {
		b.Fatal(err)
	}
	store.Migrate(db)
	q := store.New(db)
	ctx := context.Background()
	bot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: 1, Name: "bench-bot", Status: "active", Settings: "{}",
	})
	if err != nil {
		b.Fatal(err)
	}
	seedRawBotMemories(b, db, bot, service.BotMemoryScaleBaselineMemories)
	svc := service.NewBotMemoryService(q, db)
	owner := service.OwnerRef{Type: "user", ID: 1}
	in := service.RetrieveBotMemoriesInput{
		Owner: owner, BotID: bot.ID,
		Scopes: []service.MemoryScopeRef{{Scope: service.BotMemoryScopeBot}},
		Query:  "deployment checklist",
		Limit:  20,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hits, err := svc.Retrieve(ctx, in)
		if err != nil {
			b.Fatal(err)
		}
		if len(hits) == 0 {
			b.Fatal("expected retrieval hits")
		}
	}
}
