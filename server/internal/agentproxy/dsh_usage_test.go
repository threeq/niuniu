package agentproxy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func writeJSONL(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := ""
	for _, line := range lines {
		body += line + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIngestUsageDedupesTurns(t *testing.T) {
	dir := t.TempDir()
	writeJSONL(t, filepath.Join(dir, "usage.jsonl"),
		`{"type":"usage","sessionId":"s1","turn":3,"provider":"niuniu-p13","model":"glm-5.1","inputTokens":1200,"outputTokens":300,"cacheReadTokens":800}`)

	evs, err := IngestUsage(dir, 3)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	require.Equal(t, 1200, evs[0].InputTokens)
	require.Equal(t, 300, evs[0].OutputTokens)
	require.Equal(t, 800, evs[0].CacheReadTokens)

	// Re-reading the same file must not re-account the turn.
	again, err := IngestUsage(dir, 3)
	require.NoError(t, err)
	require.Empty(t, again, "turn reprocessed")
}

func TestIngestUsageAppliesOnlyTheDelta(t *testing.T) {
	dir := t.TempDir()
	writeJSONL(t, filepath.Join(dir, "usage.jsonl"),
		`{"type":"usage","sessionId":"s1","turn":3,"provider":"niuniu-p13","model":"glm-5.1","inputTokens":1200,"outputTokens":300,"cacheReadTokens":800}`)

	first, err := IngestUsage(dir, 3)
	require.NoError(t, err)
	require.Len(t, first, 1)

	// A second model call in the same turn appends the cumulative total.
	writeJSONL(t, filepath.Join(dir, "usage.jsonl"),
		`{"type":"usage","sessionId":"s1","turn":3,"provider":"niuniu-p13","model":"glm-5.1","inputTokens":1200,"outputTokens":300,"cacheReadTokens":800}`,
		`{"type":"usage","sessionId":"s1","turn":3,"provider":"niuniu-p13","model":"glm-5.1","inputTokens":1500,"outputTokens":450,"cacheReadTokens":900}`)

	delta, err := IngestUsage(dir, 3)
	require.NoError(t, err)
	require.Len(t, delta, 1)
	require.Equal(t, 300, delta[0].InputTokens)
	require.Equal(t, 150, delta[0].OutputTokens)
	require.Equal(t, 100, delta[0].CacheReadTokens)

	// A different turn is not ingested when the caller filters by turn.
	other, err := IngestUsage(dir, 4)
	require.NoError(t, err)
	require.Empty(t, other)
}

func TestApplyProviderSwitchMarksCooldown(t *testing.T) {
	ctx := context.Background()
	s := newDispatchTestSession(t)
	s.ownerType, s.ownerID = "user", 7

	from := newUsageTestProvider(t, s, "智谱-主")
	to := newUsageTestProvider(t, s, "智谱-备")
	at := time.Now().UTC().Truncate(time.Second)

	switches, err := ingestSwitchEvents(t, s, DSHEvent{
		Type:         "provider_switch",
		SessionID:    "s1",
		Turn:         3,
		From:         sceneenv.DSHProviderName(from.ID),
		To:           sceneenv.DSHProviderName(to.ID),
		Reason:       "RATE_LIMIT",
		RetryAfterMs: 30_000,
		At:           at.Format(time.RFC3339Nano),
	})
	require.NoError(t, err)
	require.Len(t, switches, 1)

	s.applyDSHEvents(ctx, switches, nil)

	got, err := s.q.GetEnvProvider(ctx, from.ID)
	require.NoError(t, err)
	require.True(t, got.CooldownUntil.Valid, "cooldown_until not set")
	require.WithinDuration(t, at.Add(30*time.Second), got.CooldownUntil.Time, 2*time.Second)

	// The provider now in service is tracked for the next turn's attribution.
	s.mu.Lock()
	active := s.activeProviderID
	s.mu.Unlock()
	require.EqualValues(t, to.ID, active)
}

// ingestSwitchEvents exercises the real file path + dedupe, then returns the
// switch events the host would apply.
func ingestSwitchEvents(t *testing.T, s *WorkspaceSession, events ...DSHEvent) ([]DSHEvent, error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	lines := make([]string, 0, len(events))
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		require.NoError(t, err)
		lines = append(lines, string(raw))
	}
	writeJSONL(t, filepath.Join(dir, "provider-events.jsonl"), lines...)
	return IngestProviderEvents(dir, 3)
}

func TestApplyDSHUsageRecords(t *testing.T) {
	ctx := context.Background()
	s := newDispatchTestSession(t)
	s.ownerType, s.ownerID = "user", 7

	p := newUsageTestProvider(t, s, "智谱")
	at := time.Now().UTC().Truncate(time.Second)
	usage, err := ingestUsageEvents(t, DSHEvent{
		Type:             "usage",
		SessionID:        "s1",
		Turn:             3,
		Provider:         sceneenv.DSHProviderName(p.ID),
		Model:            "glm-5.1",
		InputTokens:      1200,
		OutputTokens:     300,
		CacheReadTokens:  800,
		CacheWriteTokens: 40,
		At:               at.Format(time.RFC3339Nano),
	})
	require.NoError(t, err)
	require.Len(t, usage, 1)

	s.applyDSHEvents(ctx, nil, usage)

	rows, err := s.q.ListSessionSessionTokenHourly(ctx, store.ListSessionSessionTokenHourlyParams{
		SessionID:  s.workspaceID,
		BucketHour:   at.Add(-time.Hour),
		BucketHour_2: at.Add(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1200, rows[0].InputTokens)
	require.EqualValues(t, 300, rows[0].OutputTokens)
	require.EqualValues(t, 40, rows[0].CacheCreationTokens)
	require.EqualValues(t, 800, rows[0].CacheReadTokens)
	require.EqualValues(t, 1, rows[0].InteractionCount)

	byCLI, err := s.q.ListModelUsageByCLI(ctx, store.ListModelUsageByCLIParams{
		OwnerType:    "user",
		OwnerID:      7,
		BucketHour:   at.Add(-time.Hour),
		BucketHour_2: at.Add(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, byCLI, 1)
	require.Equal(t, "dsh", byCLI[0].AgentCli)
	require.EqualValues(t, 1, byCLI[0].Requests)
	require.EqualValues(t, 2340, byCLI[0].TotalTokens)

	providers, err := s.q.ListProviderTokenHourly(ctx, store.ListProviderTokenHourlyParams{
		ProviderID:   p.ID,
		OwnerType:    "user",
		OwnerID:      7,
		BucketHour:   at.Add(-time.Hour),
		BucketHour_2: at.Add(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, providers, 1)
	require.EqualValues(t, 1200, providers[0].InputTokens)
}

func ingestUsageEvents(t *testing.T, events ...DSHEvent) ([]DSHEvent, error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	lines := make([]string, 0, len(events))
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		require.NoError(t, err)
		lines = append(lines, string(raw))
	}
	writeJSONL(t, filepath.Join(dir, "usage.jsonl"), lines...)
	return IngestUsage(dir, 3)
}

func TestDSHBudget(t *testing.T) {
	s := newDSHTestSession(t)
	s.cfg = &config.Config{DataDir: t.TempDir()}
	s.budgetChecker = stubBudgetChecker{decision: BudgetDecision{
		Allowed:     false,
		UsedTokens:  900,
		LimitTokens: 500,
	}}

	started := 0
	s.dshSignatureFn = func(context.Context) (string, error) { return "sig", nil }
	s.dshBackendFactory = func(context.Context, string) (agentbackend.Backend, error) {
		started++
		return &fakeDSHBackend{}, nil
	}

	err := s.runDSHBackendTurn(context.Background(), s.workDir, "hi", "msg-1")
	require.ErrorIs(t, err, ErrModelBudgetExceeded)
	require.Zero(t, started, "DSH must not be spawned once the owner budget is exhausted")
}

// A missing bridge (no usage.jsonl) must leave the turn runnable and record an
// estimated row so the dashboard can present the window as a floor.
func TestDSHMissingBridgeMarksEstimated(t *testing.T) {
	s := newDSHTestSession(t)
	s.cfg = &config.Config{DataDir: t.TempDir()}
	s.dshSignatureFn = func(context.Context) (string, error) { return "sig", nil }
	s.dshBackendFactory = func(context.Context, string) (agentbackend.Backend, error) {
		return &fakeDSHBackend{}, nil
	}

	require.NoError(t, s.runDSHBackendTurn(context.Background(), s.workDir, "hi", "msg-1"))

	var estimated, interactions int64
	err := s.db.QueryRowContext(context.Background(),
		`SELECT estimated, interaction_count FROM model_usage_hourly WHERE session_id = ? AND agent_cli = 'dsh'`,
		s.workspaceID).Scan(&estimated, &interactions)
	require.NoError(t, err)
	require.EqualValues(t, 1, estimated)
	require.EqualValues(t, 1, interactions)
}

type stubBudgetChecker struct {
	decision BudgetDecision
	err      error
}

func (s stubBudgetChecker) Check(context.Context, string, int64, int64) (BudgetDecision, error) {
	return s.decision, s.err
}

// Native DeepSeek route names carry no provider id, so attribution and
// cooldown depend on the route→provider map recorded at backend start.
func TestDSHProviderIDFromNameNativeRoute(t *testing.T) {
	s := &WorkspaceSession{dshProviderIDs: map[string]int64{
		sceneenv.DSHDeepSeekOfficialRoute: 23,
		sceneenv.DSHDeepSeekAccountRoute:  23,
		"niuniu-p12":                      12,
	}}
	for name, want := range map[string]int64{
		sceneenv.DSHDeepSeekOfficialRoute: 23,
		sceneenv.DSHDeepSeekAccountRoute:  23,
		"niuniu-p12":                      12,
		"unknown":                         0,
	} {
		if got := s.dshProviderIDFromName(name); got != want {
			t.Errorf("dshProviderIDFromName(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestDSHSettingsRead(t *testing.T) {
	s := newDSHTestSession(t)
	ctx := context.Background()
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvReasoningEffort, "max")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvThinking, "disabled")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvThinkingFormat, "qwen")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvMaxOutputTokens, "32768")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvMaxSwitches, "0")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvCapVision, "off")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvCapReasoning, "bogus")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvCompactPercent, "65")

	got := s.dshSettings(ctx)
	if got.ReasoningEffort != "max" || got.Thinking != "disabled" ||
		got.ThinkingFormat != "qwen" || got.MaxOutputTokens != 32768 {
		t.Fatalf("settings = %+v", got)
	}
	if got.MaxSwitches == nil || *got.MaxSwitches != 0 {
		t.Fatalf("max switches = %v, want explicit 0", got.MaxSwitches)
	}
	if got.VisionOverride != "off" || got.ReasoningOverride != "" {
		t.Fatalf("overrides = vision:%q reasoning:%q", got.VisionOverride, got.ReasoningOverride)
	}
	if got.CompactThreshold != 0.65 {
		t.Fatalf("compact threshold = %v, want 0.65", got.CompactThreshold)
	}

	// Invalid persisted values degrade to auto/default instead of failing.
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvReasoningEffort, "bogus")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvMaxOutputTokens, "-1")
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvCompactPercent, "100")
	if got := s.dshSettings(ctx); got.ReasoningEffort != "" || got.MaxOutputTokens != 0 || got.CompactThreshold != 0 {
		t.Fatalf("invalid settings were not ignored: %+v", got)
	}
}
