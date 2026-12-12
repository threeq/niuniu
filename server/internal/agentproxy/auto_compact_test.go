package agentproxy

import (
	"context"
	"strings"
	"testing"
)

// --- pure decision logic -----------------------------------------------------

func TestOccupancyOverThreshold(t *testing.T) {
	cases := []struct {
		name                 string
		occ, budget, percent int
		want                 bool
	}{
		{"well under", 100000, 200000, 70, false},
		{"just under", 139999, 200000, 70, false},
		{"exactly at threshold", 140000, 200000, 70, true},
		{"over", 180000, 200000, 70, true},
		{"zero occupancy", 0, 200000, 70, false},
		{"zero budget disables", 150000, 0, 70, false},
		{"zero percent disables", 150000, 200000, 0, false},
		{"custom 50pct under", 90000, 200000, 50, false},
		{"custom 50pct at", 100000, 200000, 50, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := occupancyOverThreshold(tc.occ, tc.budget, tc.percent); got != tc.want {
				t.Fatalf("occupancyOverThreshold(%d,%d,%d) = %v, want %v",
					tc.occ, tc.budget, tc.percent, got, tc.want)
			}
		})
	}
}

func TestShouldAutoCompact_SuppressedNeverFires(t *testing.T) {
	// Over threshold but suppressed (a compaction already injected) must not fire.
	if shouldAutoCompact(180000, 200000, 70, true) {
		t.Fatal("suppressed episode must not re-trigger")
	}
	// Same occupancy, not suppressed, fires.
	if !shouldAutoCompact(180000, 200000, 70, false) {
		t.Fatal("over-threshold un-suppressed must fire")
	}
}

// --- maybeAutoCompact integration --------------------------------------------

// setContext is a tiny helper to set the live occupancy the way a result event would.
func setContext(s *WorkspaceSession, tokens int) {
	s.mu.Lock()
	s.lastContextTokens = tokens
	s.mu.Unlock()
}

func TestMaybeAutoCompact_FiresAtThreshold(t *testing.T) {
	s, q := newCondTestSession(t)
	ctx := context.Background()

	// Budget 200000, percent 70 -> threshold 140000.
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_BUDGET", "200000")
	setContext(s, 120000)
	if ok, _ := s.maybeAutoCompact(ctx); ok {
		t.Fatal("must not fire below threshold")
	}

	setContext(s, 150000) // 75% > 70%
	ok, cmd := s.maybeAutoCompact(ctx)
	if !ok {
		t.Fatal("must fire at/over threshold")
	}
	if !strings.HasPrefix(cmd, "/compact") {
		t.Fatalf("injected command must start with /compact, got %q", cmd)
	}
	// Firing arms the guards.
	s.mu.Lock()
	suppressed, compactActive := s.autoCompactSuppressed, s.compactTurnActive
	s.mu.Unlock()
	if !suppressed || !compactActive {
		t.Fatalf("after firing want suppressed && compactTurnActive, got %v %v", suppressed, compactActive)
	}
}

func TestMaybeAutoCompact_SuppressedUntilReductionThenReArms(t *testing.T) {
	s, q := newCondTestSession(t)
	ctx := context.Background()

	// Budget 200000, percent 70 -> threshold 140000.
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_BUDGET", "200000")
	setContext(s, 150000) // 75% -> fire
	if ok, _ := s.maybeAutoCompact(ctx); !ok {
		t.Fatal("first crossing must fire")
	}

	// The /compact turn's own result still reports a large prompt (it read the
	// whole history to summarize). Still over threshold + suppressed -> no re-fire.
	setContext(s, 148000)
	if ok, _ := s.maybeAutoCompact(ctx); ok {
		t.Fatal("must stay suppressed while occupancy remains over threshold")
	}

	// Next real turn runs on the compacted context: occupancy drops by >=30%
	// (150000 -> 100000 = 33% reduction). That re-arms the heuristic.
	setContext(s, 100000) // 50% < 70%
	if ok, _ := s.maybeAutoCompact(ctx); ok {
		t.Fatal("below threshold must not fire")
	}
	s.mu.Lock()
	suppressed := s.autoCompactSuppressed
	s.mu.Unlock()
	if suppressed {
		t.Fatal("dropping below threshold must re-arm (clear suppressed)")
	}

	// Conversation grows past the threshold again -> fires a second time.
	setContext(s, 145000)
	if ok, _ := s.maybeAutoCompact(ctx); !ok {
		t.Fatal("re-armed heuristic must fire on the next crossing")
	}
}

// The goal condition requires post-compaction token reduction >= 30%. This
// asserts the heuristic's contract around that number: a pre-compact occupancy
// over the 70% threshold, and a post-compact occupancy that is >=30% smaller,
// is recognized as a successful compaction (re-armed, ready for the next cycle).
func TestMaybeAutoCompact_ReductionContract(t *testing.T) {
	s, q := newCondTestSession(t)
	ctx := context.Background()

	const budget = 200000
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_BUDGET", "200000")
	preCompact := 150000 // 75% of budget -> over the 70% threshold
	postCompact := 100000

	setContext(s, preCompact)
	if ok, _ := s.maybeAutoCompact(ctx); !ok {
		t.Fatalf("pre-compact occupancy %d should trigger at budget %d", preCompact, budget)
	}

	reduction := float64(preCompact-postCompact) / float64(preCompact)
	if reduction < 0.30 {
		t.Fatalf("test fixture invalid: reduction %.0f%% < 30%%", reduction*100)
	}

	// Post-compaction occupancy re-arms (below threshold).
	setContext(s, postCompact)
	s.maybeAutoCompact(ctx)
	s.mu.Lock()
	suppressed := s.autoCompactSuppressed
	s.mu.Unlock()
	if suppressed {
		t.Fatalf(">=30%% reduction (%.0f%%) should re-arm the heuristic", reduction*100)
	}
}

func TestMaybeAutoCompact_CodexSkipped(t *testing.T) {
	s, _ := newCondTestSession(t)
	s.cliType = "codex"
	setContext(s, 190000)
	if ok, _ := s.maybeAutoCompact(context.Background()); ok {
		t.Fatal("codex has no /compact; must never fire")
	}
}

func TestMaybeAutoCompact_DisabledByEnv(t *testing.T) {
	s, q := newCondTestSession(t)
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT", "0")
	setContext(s, 190000)
	if ok, _ := s.maybeAutoCompact(context.Background()); ok {
		t.Fatal("NIUNIU_AUTO_COMPACT=0 must disable auto-compaction")
	}
}

func TestMaybeAutoCompact_CustomThresholdEnv(t *testing.T) {
	s, q := newCondTestSession(t)
	ctx := context.Background()
	// Lower the budget and threshold so a small context triggers.
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_BUDGET", "10000")
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_PERCENT", "50")

	setContext(s, 4000) // 40% < 50%
	if ok, _ := s.maybeAutoCompact(ctx); ok {
		t.Fatal("must not fire below custom threshold")
	}
	setContext(s, 6000) // 60% >= 50%
	if ok, _ := s.maybeAutoCompact(ctx); !ok {
		t.Fatal("must fire over custom threshold")
	}
}

func TestAutoCompactPercent_OutOfRangeFallsBack(t *testing.T) {
	s, q := newCondTestSession(t)
	ctx := context.Background()
	for _, v := range []string{"0", "100", "150"} {
		setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_PERCENT", v)
		if got := s.autoCompactPercent(ctx); got != autoCompactDefaultPercent {
			t.Fatalf("percent=%q should fall back to %d, got %d", v, autoCompactDefaultPercent, got)
		}
	}
}

// --- integration: real message_start event drives the trigger end-to-end -----

// messageStartEvent builds a Claude "message_start" stream ParsedEvent carrying
// ONE API request's usage — the per-request prompt size the heuristic reads as
// live context occupancy, exactly as adapter/claude.go produces it.
func messageStartEvent(input, cacheRead, cacheCreate, output int) ParsedEvent {
	return ParsedEvent{
		Type:                "stream_event",
		StreamEventType:     "message_start",
		InputTokens:         input,
		CacheReadTokens:     cacheRead,
		CacheCreationTokens: cacheCreate,
		OutputTokens:        output,
	}
}

// resultEvent builds a non-error Claude "result" ParsedEvent. Its usage is the
// turn-CUMULATIVE total (sums every tool round-trip), so it must NOT move the
// occupancy gauge — only feed cost/token accounting.
func resultEvent(input, cacheRead, cacheCreate, output int) ParsedEvent {
	return ParsedEvent{
		Type:                "result",
		Result:              "ok",
		InputTokens:         input,
		CacheReadTokens:     cacheRead,
		CacheCreationTokens: cacheCreate,
		OutputTokens:        output,
	}
}

// assistantUsageEvent builds an "assistant" ParsedEvent whose usage mirrors the
// per-request values the CLI attaches to message.usage on assistant lines (the
// only per-request signal when a gateway omits stream usage — e.g. 火山方舟).
func assistantUsageEvent(input, cacheRead, cacheCreate int) ParsedEvent {
	return ParsedEvent{
		Type:                "assistant",
		InputTokens:         input,
		CacheReadTokens:     cacheRead,
		CacheCreationTokens: cacheCreate,
	}
}

// TestHandleEvent_MessageStartDrivesAutoCompaction is the integration test: it
// pushes real message_start stream events through the actual event handler, then
// asserts the heuristic reads occupancy correctly. The wire the goal cares about:
//   - occupancy = one request's input + cache_read + cache_creation (message_start)
//   - the turn-cumulative result event must NOT overwrite the live occupancy
//     (regression: a single multi-tool question used to trip compaction)
//   - trigger fires once occupancy >= 70% of the budget
//   - a post-compaction prompt with >=30% fewer tokens re-arms the heuristic
func TestHandleEvent_MessageStartDrivesAutoCompaction(t *testing.T) {
	s, q := newCondTestSession(t)
	s.hub = NewSessionHub()
	t.Cleanup(s.hub.Stop)
	s.cliType = "claude"
	ctx := context.Background()

	// Budget 10000, default 70% -> threshold 7000.
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_BUDGET", "10000")

	// One request's prompt: occupancy = 3000 + 4000 + 500 = 7500 (75% > 70%).
	s.handleEvent(ctx, messageStartEvent(3000, 4000, 500, 1), "msg-1")
	s.mu.Lock()
	occ := s.lastContextTokens
	s.mu.Unlock()
	if occ != 7500 {
		t.Fatalf("occupancy must sum input+cache_read+cache_creation = 7500, got %d", occ)
	}

	// Regression: the turn's result event carries a huge cumulative cache_read
	// (every tool round-trip summed) and must NOT overwrite the live occupancy.
	s.handleEvent(ctx, resultEvent(9000, 900000, 5000, 4000), "msg-1")
	s.mu.Lock()
	occAfterResult := s.lastContextTokens
	s.mu.Unlock()
	if occAfterResult != 7500 {
		t.Fatalf("turn-cumulative result must not drive occupancy: got %d, want 7500", occAfterResult)
	}

	ok, cmd := s.maybeAutoCompact(ctx)
	if !ok {
		t.Fatal("75%% occupancy must trigger auto-compaction at the 70%% threshold")
	}
	if !strings.HasPrefix(cmd, "/compact") {
		t.Fatalf("must inject a /compact command, got %q", cmd)
	}

	// Post-compaction the next request's prompt shrinks: occupancy drops to
	// 2000 + 2000 + 0 = 4000, a (7500-4000)/7500 = 46.7% reduction (>=30%).
	s.handleEvent(ctx, messageStartEvent(2000, 2000, 0, 1), "msg-2")
	s.mu.Lock()
	occ2 := s.lastContextTokens
	s.mu.Unlock()
	if occ2 != 4000 {
		t.Fatalf("post-compaction occupancy = %d, want 4000", occ2)
	}
	reduction := float64(occ-occ2) / float64(occ)
	if reduction < 0.30 {
		t.Fatalf("reduction %.1f%% < 30%% — fixture invalid", reduction*100)
	}

	// The >=30% reduction (now under threshold) must re-arm, not re-fire.
	if ok, _ := s.maybeAutoCompact(ctx); ok {
		t.Fatal("post-compaction occupancy is under threshold; must not re-fire")
	}
	s.mu.Lock()
	suppressed := s.autoCompactSuppressed
	s.mu.Unlock()
	if suppressed {
		t.Fatal(">=30%% reduction below threshold must clear the suppressed flag (re-arm)")
	}
}

// TestHandleEvent_AssistantUsageDrivesOccupancy pins the 火山方舟 fix: when the
// gateway omits stream usage entirely (no message_start), the CLI still attaches
// per-request usage to each assistant line's message.usage. That value is one
// request's true prompt size and must drive the occupancy gauge — the
// turn-cumulative result event must not override it with its summed total
// (the 3.4M-in-a-200k-window bug).
func TestHandleEvent_AssistantUsageDrivesOccupancy(t *testing.T) {
	s, _ := newCondTestSession(t)
	s.hub = NewSessionHub()
	t.Cleanup(s.hub.Stop)
	s.cliType = "claude"
	ctx := context.Background()

	// Gateway omits stream usage: assistant lines are the only per-request
	// signal. 2581 + 80128 = 82709 — the real last-request occupancy observed
	// from a 火山+glm session.
	s.handleEvent(ctx, assistantUsageEvent(2581, 80128, 0), "msg-1")
	s.mu.Lock()
	occ := s.lastContextTokens
	s.mu.Unlock()
	if occ != 82709 {
		t.Fatalf("assistant usage must drive occupancy = 82709, got %d", occ)
	}

	// The turn's result (cumulative sum over ~40 tool round-trips) must not
	// replace the live per-request value.
	s.handleEvent(ctx, resultEvent(90000, 3312000, 0, 4000), "msg-1")
	s.mu.Lock()
	occ = s.lastContextTokens
	s.mu.Unlock()
	if occ != 82709 {
		t.Fatalf("turn-cumulative result must not override assistant occupancy: got %d, want 82709", occ)
	}

	// A subsequent assistant line updates occupancy to the new request's size.
	s.handleEvent(ctx, assistantUsageEvent(966, 79168, 0), "msg-2")
	s.mu.Lock()
	occ = s.lastContextTokens
	s.mu.Unlock()
	if occ != 80134 {
		t.Fatalf("next assistant usage must update occupancy = 80134, got %d", occ)
	}
}

// --- autohost guard: a compaction summary must not be read as task completion -

func TestAutohostMaybeContinue_CompactTurnForcesContinue(t *testing.T) {
	s, q := newCondTestSession(t)
	ctx := context.Background()
	// Enable autohost so autohostMaybeContinue is active.
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_PERMISSION_MODE", AutohostMode)

	// The just-finished turn was an auto /compact whose summary text contains a
	// completion phrase that would normally stop autohost.
	s.mu.Lock()
	s.compactTurnActive = true
	s.assistantTextBlocks = []string{"对话已压缩。任务完成的部分包括 …"}
	s.mu.Unlock()

	ok, prompt := s.autohostMaybeContinue(ctx)
	if !ok {
		t.Fatal("after a compact turn autohost must continue, not stop on the summary text")
	}
	if prompt == "" {
		t.Fatal("continue prompt must be non-empty")
	}
	s.mu.Lock()
	stillActive := s.compactTurnActive
	s.mu.Unlock()
	if stillActive {
		t.Fatal("compactTurnActive must be consumed (cleared) after the guard fires")
	}
}

// --- /claude-status: displayed window % must match the compaction occupancy ---

// TestGetClaudeStatus_UsesFullOccupancy pins that the window percentage shown in
// the chat-input pill (the heartbeat icon) reflects the live occupancy
// (input + cache_read + cache_creation) — the SAME signal that drives
// auto-compaction — not the uncached input_tokens alone. Before the fix it
// divided input_tokens by the window, so a cached conversation (whose replayed
// history lives in cache_read) read a few percent in the pill while compaction
// fired at 70%; the two disagreed visibly.
func TestGetClaudeStatus_UsesFullOccupancy(t *testing.T) {
	s, _ := newCondTestSession(t)
	ctx := context.Background()

	// Fresh session: no occupancy yet -> 0% used, only the window size reported.
	st := s.GetClaudeStatus(ctx)
	if st.ContextWindow == nil || st.ContextWindow.UsedPercentage != 0 {
		t.Fatalf("fresh session must report 0%% used, got %+v", st.ContextWindow)
	}

	// A heavily cached request: tiny uncached input, huge cache_read.
	const input, cacheRead, cacheCreate = 10000, 600000, 40000
	occupancy := input + cacheRead + cacheCreate // 650000
	setContext(s, occupancy)

	st = s.GetClaudeStatus(ctx)
	if st.ContextWindow == nil {
		t.Fatal("context_window must be present once occupancy is known")
	}
	// The denominator is the workspace-configured budget (autoCompactBudget) — the
	// same value auto-compaction divides by — NOT contextWindowSize(model).
	maxTokens := s.autoCompactBudget(ctx)
	wantPct := float64(occupancy) / float64(maxTokens) * 100
	if diff := st.ContextWindow.UsedPercentage - wantPct; diff > 0.01 || diff < -0.01 {
		t.Fatalf("used_percentage = %.4f, want %.4f (full occupancy)", st.ContextWindow.UsedPercentage, wantPct)
	}
	if st.ContextWindow.MaxTokens != maxTokens {
		t.Fatalf("max_tokens = %d, want configured budget %d", st.ContextWindow.MaxTokens, maxTokens)
	}
	// Guard against regressing to input-only, which would read ~65x lower here.
	inputOnlyPct := float64(input) / float64(maxTokens) * 100
	if st.ContextWindow.UsedPercentage <= inputOnlyPct*2 {
		t.Fatalf("percentage %.2f looks input-only (input-only=%.2f); it must include cache tokens",
			st.ContextWindow.UsedPercentage, inputOnlyPct)
	}
	if st.ContextWindow.InputTokens != occupancy {
		t.Fatalf("reported tokens = %d, want full occupancy %d", st.ContextWindow.InputTokens, occupancy)
	}
}

// TestGetClaudeStatus_DenominatorTracksConfiguredBudget pins that the displayed
// window denominator follows the workspace's configured budget. A user who sets
// NIUNIU_AUTO_COMPACT_BUDGET=200000 sees the pill measure occupancy against
// 200k — the same budget auto-compaction triggers on — so the pill reads the
// trigger percent exactly when compaction fires, instead of against the model's
// physical 1M window.
func TestGetClaudeStatus_DenominatorTracksConfiguredBudget(t *testing.T) {
	s, q := newCondTestSession(t)
	ctx := context.Background()

	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_BUDGET", "200000")

	const occupancy = 140000 // 70% of the configured 200k budget
	setContext(s, occupancy)

	st := s.GetClaudeStatus(ctx)
	if st.ContextWindow == nil {
		t.Fatal("context_window must be present once occupancy is known")
	}
	if st.ContextWindow.MaxTokens != 200000 {
		t.Fatalf("max_tokens = %d, want configured 200000", st.ContextWindow.MaxTokens)
	}
	if diff := st.ContextWindow.UsedPercentage - 70.0; diff > 0.01 || diff < -0.01 {
		t.Fatalf("used_percentage = %.4f, want 70.0 against the 200k budget", st.ContextWindow.UsedPercentage)
	}
}

func TestCompactionWarningLevel(t *testing.T) {
	cases := []struct {
		pct  float64
		want string
	}{
		{0, ""}, {69.9, ""}, {70, "warning"}, {84.9, "warning"}, {85, "critical"}, {100, "critical"},
	}
	for _, tc := range cases {
		if got := compactionWarningLevel(tc.pct); got != tc.want {
			t.Fatalf("compactionWarningLevel(%.1f) = %q, want %q", tc.pct, got, tc.want)
		}
	}
}

// The capability matrix: Claude compacts automatically; engines without the
// native command report "manual" and surface 70/85% warnings instead of being
// silently left to overflow.
func TestCompactionMode_EngineMatrix(t *testing.T) {
	ctx := context.Background()

	claude, _ := newCondTestSession(t)
	claude.cliType = "claude"
	if got := claude.compactionMode(ctx); got != "auto" {
		t.Fatalf("claude mode = %q, want auto", got)
	}

	codex, q := newCondTestSession(t)
	codex.cliType = "codex"
	if got := codex.compactionMode(ctx); got != "manual" {
		t.Fatalf("codex mode = %q, want manual", got)
	}
	// Opting an engine into the native command flips it to auto.
	setWorkspaceEnv(t, q, codex.workspaceID, "NIUNIU_AUTO_COMPACT_ENGINES", "claude,codex")
	if got := codex.compactionMode(ctx); got != "auto" {
		t.Fatalf("opted-in codex mode = %q, want auto", got)
	}

	// Disabling the global switch forces manual even for Claude.
	off, q2 := newCondTestSession(t)
	off.cliType = "claude"
	setWorkspaceEnv(t, q2, off.workspaceID, "NIUNIU_AUTO_COMPACT", "0")
	if got := off.compactionMode(ctx); got != "manual" {
		t.Fatalf("claude with auto off mode = %q, want manual", got)
	}
}

func TestGetClaudeStatus_ManualEngineWarns(t *testing.T) {
	s, q := newCondTestSession(t)
	s.cliType = "codex"
	ctx := context.Background()
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTO_COMPACT_BUDGET", "100000")

	setContext(s, 70000)
	st := s.GetClaudeStatus(ctx)
	if st.ContextWindow == nil || st.ContextWindow.CompactionMode != "manual" || st.ContextWindow.WarningLevel != "warning" {
		t.Fatalf("70%% manual engine should warn, got %+v", st.ContextWindow)
	}

	setContext(s, 85000)
	st = s.GetClaudeStatus(ctx)
	if st.ContextWindow.WarningLevel != "critical" {
		t.Fatalf("85%% manual engine should be critical, got %+v", st.ContextWindow)
	}

	// Claude (auto engine) is not nagged by the manual warning tier.
	claude, _ := newCondTestSession(t)
	claude.cliType = "claude"
	setContext(claude, 850000)
	st = claude.GetClaudeStatus(ctx)
	if st.ContextWindow.CompactionMode != "auto" || st.ContextWindow.WarningLevel != "" {
		t.Fatalf("auto engine should not emit manual warnings, got %+v", st.ContextWindow)
	}
}

func TestContextWindowSize(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		{"claude-sonnet-4-5-20250929", 200_000},
		{"claude-haiku-4-5", 200_000},
		{"deepseek-v4-pro[1m]", 1_000_000},
		{"deepseek-v4-pro", 128_000},
		{"deepseek-v4-flash", 128_000},
		{"qwen3.6-plus", 262_144},
		{"kimi-k2.6", 262_144},
		// GLM-5.x ships a 1M window (user-verified on 火山方舟 glm-5.2); GLM-4.x
		// stays 200K.
		{"glm-5.2", 1_000_000},
		{"glm-5.1", 1_000_000},
		{"chatglm-4.9", 200_000},
		{"MiniMax-M2.7", 1_000_000},
		{"totally-unknown-model", 0},
		{"", 0},
	}
	for _, c := range cases {
		if got := contextWindowSize(c.model); got != c.want {
			t.Errorf("contextWindowSize(%q) = %d, want %d", c.model, got, c.want)
		}
	}
}

// TestAutoCompactBudget_FallbackChain pins the denominator resolution order:
// explicit env override > provider-injected (resolved env) > model lookup > 1M.
func TestAutoCompactBudget_FallbackChain(t *testing.T) {
	s, _ := newCondTestSession(t)
	// No env anywhere + unknown model → 1M default.
	s.modelName = "totally-unknown"
	if got := s.autoCompactBudget(context.Background()); got != autoCompactDefaultBudget {
		t.Fatalf("default budget = %d, want %d", got, autoCompactDefaultBudget)
	}
	// No env + a known model → model lookup (no DB rows needed).
	s.modelName = "deepseek-v4-pro"
	if got := s.autoCompactBudget(context.Background()); got != 128_000 {
		t.Fatalf("model-lookup budget = %d, want 128000", got)
	}
}

// TestHandleEvent_ResultFallbackFillsZeroOccupancy pins the provider-gap
// fallback: when the endpoint never emits a usable message_start (火山方舟/
// 百炼 gateways omit stream usage), the result event's input+cache_read is the
// only signal — it must fill a ZERO occupancy (but still never overwrite a
// live message_start value).
func TestHandleEvent_ResultFallbackFillsZeroOccupancy(t *testing.T) {
	s, _ := newCondTestSession(t)
	s.hub = NewSessionHub()
	t.Cleanup(s.hub.Stop)
	s.cliType = "claude"
	ctx := context.Background()

	// No message_start at all — occupancy starts at 0.
	s.handleEvent(ctx, resultEvent(3000, 4000, 0, 500), "msg-1")
	s.mu.Lock()
	occ := s.lastContextTokens
	s.mu.Unlock()
	if occ != 7000 {
		t.Fatalf("result fallback must fill zero occupancy with input+cache_read = 7000, got %d", occ)
	}

	// Once a real message_start arrives it takes over again (authoritative).
	s.handleEvent(ctx, messageStartEvent(1000, 1000, 0, 1), "msg-2")
	s.handleEvent(ctx, resultEvent(9999, 9999, 0, 1), "msg-2")
	s.mu.Lock()
	occ = s.lastContextTokens
	s.mu.Unlock()
	if occ != 2000 {
		t.Fatalf("message_start must win over later result: got %d, want 2000", occ)
	}
}

// TestHandleEvent_ResultFallbackDividesByRequestCount pins the amortized
// provider-gap fallback (the 42.8M-in-a-1M-window bug, workspace 904). When the
// gateway omits ALL per-request usage (stream message_start carries zeros and
// assistant lines carry none — 火山方舟 glm), the result event's usage is the
// turn-CUMULATIVE sum over every tool round-trip in the turn. Writing it raw
// made a 71-minute agentic turn (329 requests × ~130k) read as 42,849,074
// tokens of occupancy, tripped auto-compaction on a 21%-full context, and
// showed "42849k / 1000k" in the usage pill. The fix: count the turn's
// message_start events (they still fire per API request even without usage)
// and divide the cumulative total by that count — each request re-reads the
// whole cached prefix, so the average IS the live occupancy estimate.
func TestHandleEvent_ResultFallbackDividesByRequestCount(t *testing.T) {
	s, _ := newCondTestSession(t)
	s.hub = NewSessionHub()
	t.Cleanup(s.hub.Stop)
	s.cliType = "claude"
	ctx := context.Background()

	// The 885 turn observed on 2026-08-25: 5 requests, real occupancy 218,625,
	// result usage in=353+... — reconstructed with round numbers: 5 requests,
	// cumulative input+cache_read = 1,075,454 → per-request estimate 215,090
	// (real last-request occupancy 218,625, error -1.6%).
	for i := 0; i < 5; i++ {
		s.handleEvent(ctx, messageStartEvent(0, 0, 0, 0), "msg-1") // usage-less
	}
	s.handleEvent(ctx, resultEvent(1075454, 0, 0, 5000), "msg-1")
	s.mu.Lock()
	occ := s.lastContextTokens
	s.mu.Unlock()
	if occ != 215090 {
		t.Fatalf("result fallback must amortize cumulative usage by request count: got %d, want 215090 (within the request's real size, not 1075454)", occ)
	}
	// The estimate must not trip compaction against a 1M budget at 21% real fill.
	if occupancyOverThreshold(occ, 1000000, 70) {
		t.Fatalf("amortized occupancy %d must not read as over 70%% of 1M", occ)
	}

	// A second observation (workspace 904, 329 requests): raw cumulative
	// 42,849,074 must amortize to ~130k, not 42.8M.
	s.mu.Lock()
	s.lastContextTokens = 0
	s.turnRequestCount = 0
	s.mu.Unlock()
	for i := 0; i < 329; i++ {
		s.handleEvent(ctx, messageStartEvent(0, 0, 0, 0), "msg-2")
	}
	s.handleEvent(ctx, resultEvent(42849074, 0, 0, 126889), "msg-2")
	s.mu.Lock()
	occ = s.lastContextTokens
	s.mu.Unlock()
	if occ != 130240 {
		// 42849074 / 329 = 130,240 (integer division)
		t.Fatalf("amortized occupancy = %d, want 130240 (42,849,074 / 329), not the raw 42849074", occ)
	}
}

// TestHandleEvent_ResultFallbackSingleRequest keeps the single-request case
// exact: one message_start, result in+cr = 7000 → occupancy 7000 (÷1).
func TestHandleEvent_ResultFallbackSingleRequest(t *testing.T) {
	s, _ := newCondTestSession(t)
	s.hub = NewSessionHub()
	t.Cleanup(s.hub.Stop)
	s.cliType = "claude"
	ctx := context.Background()

	s.handleEvent(ctx, messageStartEvent(0, 0, 0, 0), "msg-1")
	s.handleEvent(ctx, resultEvent(3000, 4000, 0, 500), "msg-1")
	s.mu.Lock()
	occ := s.lastContextTokens
	s.mu.Unlock()
	if occ != 7000 {
		t.Fatalf("single-request turn: occupancy = %d, want 7000", occ)
	}
}
