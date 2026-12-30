package agentproxy

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// newPolicyTestSession builds a session with autohost enabled as the workspace
// permission mode. Completion policy resolves from sessions.metadata.autohost
// over the built-in defaults (design section 2.3 / D6).
func newPolicyTestSession(t *testing.T) (s *WorkspaceSession, q *store.Queries, db *store.DB) {
	t.Helper()
	db, q = setupDispatchDBRaw(t)
	ctx := context.Background()

	ws, err := createTestSession(ctx, q, store.CreateSessionParams{
		Title:      "policy-test",
		Path:       t.TempDir(),
		Status:     "running",
		OwnerType:  "user",
		OwnerID:    1,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := q.SetSessionEnv(ctx, store.SetSessionEnvParams{
		SessionID: ws.ID,
		Key:       "NIUNIU_PERMISSION_MODE",
		Value:     AutohostMode,
	}); err != nil {
		t.Fatalf("SetSessionEnv permission mode: %v", err)
	}
	return &WorkspaceSession{workspaceID: ws.ID, workDir: ws.Path, q: q}, q, db
}

type completionSettingsRow struct {
	autohostEnabled int64
	maxRounds       int64
	tokenBudget     int64
	stopOnDecision  int64
	requireReview   int64
}

func setCompletionSettings(t *testing.T, q *store.Queries, sessionID int64, p completionSettingsRow) {
	t.Helper()
	meta := fmt.Sprintf(
		`{"autohost":{"autohost_enabled":%t,"max_rounds":%d,"token_budget":%d,"stop_on_decision":%t,"require_review":%t}}`,
		p.autohostEnabled != 0, p.maxRounds, p.tokenBudget, p.stopOnDecision != 0, p.requireReview != 0)
	if err := q.UpdateSessionMetadata(context.Background(), store.UpdateSessionMetadataParams{
		Metadata: meta, ID: sessionID,
	}); err != nil {
		t.Fatalf("UpdateSessionMetadata: %v", err)
	}
}

func setLastText(s *WorkspaceSession, text string) {
	s.mu.Lock()
	s.assistantTextBlocks = []string{text}
	s.mu.Unlock()
}

func setConsec(s *WorkspaceSession, n int) {
	s.mu.Lock()
	s.autohostConsec = n
	s.mu.Unlock()
}

func setChainTokens(s *WorkspaceSession, n int64) {
	s.mu.Lock()
	s.autohostChainTokens = n
	s.mu.Unlock()
}

func TestAutohostPolicyDisabledStopsContinue(t *testing.T) {
	s, q, _ := newPolicyTestSession(t)
	setCompletionSettings(t, q, s.workspaceID, completionSettingsRow{autohostEnabled: 0, maxRounds: 5, stopOnDecision: 1})
	setLastText(s, "still working")

	ok, prompt := s.autohostMaybeContinue(context.Background())
	if ok || prompt != "" {
		t.Fatalf("disabled policy must stop the watchdog, got ok=%v prompt=%q", ok, prompt)
	}
	if got := s.peekAutohostAttention(); got != "" {
		t.Fatalf("disabled policy is not an attention stop, got %q", got)
	}
}

func TestAutohostPolicyMaxRoundsStopsIntoAttention(t *testing.T) {
	s, q, _ := newPolicyTestSession(t)
	setCompletionSettings(t, q, s.workspaceID, completionSettingsRow{autohostEnabled: 1, maxRounds: 2, stopOnDecision: 1})
	setLastText(s, "still working")
	setConsec(s, 2)

	ok, _ := s.autohostMaybeContinue(context.Background())
	if ok {
		t.Fatal("max rounds must not continue")
	}
	attention := s.peekAutohostAttention()
	if !strings.Contains(attention, "最大轮数") || !strings.Contains(attention, "请回答") {
		t.Fatalf("max rounds stop must carry one structured question, got %q", attention)
	}
}

func TestAutohostPolicySessionMetadataOverridesDefault(t *testing.T) {
	s, q, _ := newPolicyTestSession(t)
	// Default allows 20 rounds; the session's metadata caps at one.
	setCompletionSettings(t, q, s.workspaceID, completionSettingsRow{autohostEnabled: 1, maxRounds: 1, stopOnDecision: 1})
	setLastText(s, "still working")
	setConsec(s, 1)
	ok, _ := s.autohostMaybeContinue(context.Background())
	if ok {
		t.Fatal("the session metadata cap (1 round) must apply")
	}
	if got := s.peekAutohostAttention(); !strings.Contains(got, "最大轮数") {
		t.Fatalf("expected a rounds-cap question, got %q", got)
	}
}

func TestAutohostPolicyTokenBudgetStopsIntoAttention(t *testing.T) {
	s, q, _ := newPolicyTestSession(t)
	setCompletionSettings(t, q, s.workspaceID, completionSettingsRow{autohostEnabled: 1, maxRounds: 20, tokenBudget: 1000, stopOnDecision: 1})
	setLastText(s, "still working")
	setChainTokens(s, 1000)

	ok, _ := s.autohostMaybeContinue(context.Background())
	if ok {
		t.Fatal("token budget must not continue")
	}
	attention := s.peekAutohostAttention()
	if !strings.Contains(attention, "token 预算") || !strings.Contains(attention, "请回答") {
		t.Fatalf("token budget stop must carry one structured question, got %q", attention)
	}
}

func TestAutohostHumanActionStopsWithQuestion(t *testing.T) {
	s, q, _ := newPolicyTestSession(t)
	setCompletionSettings(t, q, s.workspaceID, completionSettingsRow{autohostEnabled: 1, maxRounds: 5, stopOnDecision: 1})
	setLastText(s, "分析完成。\n"+autohostHumanActionSentinel+" 用 SQLite 还是 PostgreSQL？")

	ok, _ := s.autohostMaybeContinue(context.Background())
	if ok {
		t.Fatal("a human-action marker must stop the loop")
	}
	attention := s.peekAutohostAttention()
	if !strings.Contains(attention, "用 SQLite 还是 PostgreSQL？") {
		t.Fatalf("attention must carry the worker's question, got %q", attention)
	}
}

// A policy edit must take effect on the very next turn against the SAME live
// session — no agent restart.
func TestAutohostPolicyChangeAppliesOnNextTurn(t *testing.T) {
	s, q, _ := newPolicyTestSession(t)
	setCompletionSettings(t, q, s.workspaceID, completionSettingsRow{autohostEnabled: 1, maxRounds: 5, stopOnDecision: 1})
	setLastText(s, "still working")

	ok, _ := s.autohostMaybeContinue(context.Background())
	if !ok {
		t.Fatal("precondition: 5-round budget must allow a continue")
	}

	// Tighten the policy to one round; the same session is reused.
	setCompletionSettings(t, q, s.workspaceID, completionSettingsRow{autohostEnabled: 1, maxRounds: 1, stopOnDecision: 1})
	s.autohostReset()
	setLastText(s, "still working")
	setConsec(s, 1)

	ok, _ = s.autohostMaybeContinue(context.Background())
	if ok {
		t.Fatal("the tightened max_rounds must apply on the next turn without a restart")
	}
	if got := s.peekAutohostAttention(); !strings.Contains(got, "最大轮数") {
		t.Fatalf("expected the rounds-cap question after the policy change, got %q", got)
	}
}

// finalizeSendLoopTurn must treat a deliberate watchdog stop as attention
// without the error/rollback path.
func TestFinalizeAttentionStopSetsAttentionStatus(t *testing.T) {
	hook := &fakeStatusHook{}
	s := newDispatchTestSession(t)
	s.statusHook = hook
	s.mu.Lock()
	s.autohostAttention = "需要你决定"
	s.mu.Unlock()

	s.finalizeSendLoopTurn(context.Background(), false, "需要你决定", true)

	if got := hook.last(); got != "attention" {
		t.Fatalf("final status hook event = %q, want attention", got)
	}
	if got := s.peekAutohostAttention(); got != "" {
		t.Fatalf("attention must be consumed by finalize, got %q", got)
	}
}

func TestAutohostHumanActionQuestionParsing(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
		ok   bool
	}{
		{"inline", "x\n" + autohostHumanActionSentinel + " A 还是 B？", "A 还是 B？", true},
		{"only-marker", autohostHumanActionSentinel, "", true},
		{"none", "just working", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := autohostHumanActionQuestion(tc.text)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("autohostHumanActionQuestion(%q) = (%q, %v), want (%q, %v)", tc.text, got, ok, tc.want, tc.ok)
			}
		})
	}
}
