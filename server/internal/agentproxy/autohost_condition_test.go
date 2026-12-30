package agentproxy

import (
	"context"
	"math/rand"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// newCondTestSession builds a minimal WorkspaceSession wired enough for
// readGoalCondition unit tests. Reuses setupDispatchDB (defined in
// proxy_dispatch_test.go) which applies the full schema and migrations against
// an in-memory SQLite DB.
func newCondTestSession(t *testing.T) (*WorkspaceSession, *store.Queries) {
	t.Helper()
	q := setupDispatchDB(t)
	// Create a workspace row so readAutohostStringEnv can scope its
	// workspace_env lookup.
	ws, err := createTestSession(context.Background(), q, store.CreateSessionParams{
		Title:      "cond-test",
		Path:      t.TempDir(),
		Status:    "running",
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return &WorkspaceSession{
		workspaceID: ws.ID,
		workDir:     ws.Path,
		q:           q,
		rand:        rand.New(rand.NewSource(1)), // deterministic for ratio tests
	}, q
}

func setWorkspaceEnv(t *testing.T, q *store.Queries, wsID int64, key, value string) {
	t.Helper()
	if err := q.SetSessionEnv(context.Background(), store.SetSessionEnvParams{
		SessionID: wsID,
		Key:         key,
		Value:       value,
	}); err != nil {
		t.Fatalf("SetSessionEnv %q: %v", key, err)
	}
}

// --- readGoalCondition ---

func TestReadGoalCondition_WorkspaceFallback(t *testing.T) {
	s, q := newCondTestSession(t)
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTOHOST_GOAL_CONDITION", "ws-cond")
	c, src := s.readGoalCondition(context.Background())
	if c != "ws-cond" || src != "workspace" {
		t.Fatalf("got cond=%q source=%q, want ws-cond/workspace", c, src)
	}
}

func TestReadGoalCondition_SessionGoalOverrides(t *testing.T) {
	s, q := newCondTestSession(t)
	if err := q.UpdateSessionGoalCondition(context.Background(), store.UpdateSessionGoalConditionParams{
		GoalCondition: "session-cond", ID: s.workspaceID,
	}); err != nil {
		t.Fatalf("UpdateSessionGoalCondition: %v", err)
	}
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTOHOST_GOAL_CONDITION", "ws-cond")
	c, src := s.readGoalCondition(context.Background())
	if c != "session-cond" || src != "session" {
		t.Fatalf("got cond=%q source=%q, want session-cond/session", c, src)
	}
}

func TestReadGoalCondition_WhitespaceFallthrough(t *testing.T) {
	s, q := newCondTestSession(t)
	if err := q.UpdateSessionGoalCondition(context.Background(), store.UpdateSessionGoalConditionParams{
		GoalCondition: "   ", ID: s.workspaceID,
	}); err != nil {
		t.Fatalf("UpdateSessionGoalCondition: %v", err)
	}
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTOHOST_GOAL_CONDITION", "ws-cond")
	c, src := s.readGoalCondition(context.Background())
	if c != "ws-cond" || src != "workspace" {
		t.Fatalf("got cond=%q source=%q, want ws-cond/workspace (whitespace goal should fall through)", c, src)
	}
}

func TestReadGoalCondition_BothEmpty(t *testing.T) {
	s, _ := newCondTestSession(t)
	c, src := s.readGoalCondition(context.Background())
	if c != "" || src != "" {
		t.Fatalf("got cond=%q source=%q, want empty/empty", c, src)
	}
}

// No initial-prompt fallback: when neither issue nor workspace configures a
// condition, readGoalCondition returns empty even if an initial prompt exists,
// so the LLM judge is skipped (explicit opt-in only).
func TestReadGoalCondition_NoInitialPromptFallback(t *testing.T) {
	s, _ := newCondTestSession(t)
	s.autohostGoalHint = "commit this and merge no-ff"
	c, src := s.readGoalCondition(context.Background())
	if c != "" || src != "" {
		t.Fatalf("got cond=%q source=%q, want empty/empty (no initial-prompt fallback)", c, src)
	}
}

func TestReadGoalCondition_WorkspaceConditionWins(t *testing.T) {
	s, q := newCondTestSession(t)
	s.autohostGoalHint = "prompt-cond"
	setWorkspaceEnv(t, q, s.workspaceID, "NIUNIU_AUTOHOST_GOAL_CONDITION", "ws-cond")
	c, src := s.readGoalCondition(context.Background())
	if c != "ws-cond" || src != "workspace" {
		t.Fatalf("got cond=%q source=%q, want workspace condition", c, src)
	}
}
