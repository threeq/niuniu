package agentproxy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
	"github.com/niuniu-dev/niuniu/internal/agentproxy/adapter"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// newDSHTestSession builds a WorkspaceSession backed by a real in-memory store
// and workspace row, wired enough that Send (message persistence, status,
// broadcaster) and getOrStartDSHBackend (permission-mode lookup) run.
func newDSHTestSession(t *testing.T) *WorkspaceSession {
	t.Helper()
	db, q := setupDispatchDBRaw(t)
	ws, err := q.CreateWorkspace(context.Background(), store.CreateWorkspaceParams{
		Name:      "dsh-runtime-test",
		Path:      t.TempDir(),
		Status:    "created",
		OwnerType: "user",
		OwnerID:   1,
		CliType:   "dsh",
	})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	hub := NewSessionHub()
	t.Cleanup(hub.Stop)
	return &WorkspaceSession{
		workspaceID: ws.ID,
		workDir:     ws.Path,
		cliType:     "dsh",
		cliAdapter:  adapter.For(adapter.TypeDSH),
		status:      StatusIdle,
		hub:         hub,
		q:           q,
		db:          db,
		ownerType:   "user",
		ownerID:     1,
	}
}

// TestSendRoutesDSH is the routing contract: a cli_type=dsh turn must go
// through runDSHBackendTurn (ACP), never the stdout parse path.
func TestSendRoutesDSH(t *testing.T) {
	s := newDSHTestSession(t)
	called := false
	s.dshTurnHook = func(context.Context, string, string, string) error {
		called = true
		return nil
	}

	if err := s.Send(context.Background(), s.workDir, "hi", "", false); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !called {
		t.Fatal("dsh turn not routed to runDSHBackendTurn")
	}
}

// fakeDSHBackend satisfies agentbackend.Backend + DeadChecker for the lifecycle
// tests without spawning a real DSH process.
type fakeDSHBackend struct {
	mu         sync.Mutex
	closeCalls int
	dead       bool
	modelCalls int
	modelRoute string
	modelID    string
	modelErr   error
	routeErrs  map[string]error
}

func (f *fakeDSHBackend) Start(context.Context) error { return nil }

func (f *fakeDSHBackend) Prompt(context.Context, agentbackend.PromptRequest) (<-chan agentbackend.Event, error) {
	ch := make(chan agentbackend.Event)
	close(ch)
	return ch, nil
}

func (f *fakeDSHBackend) ResolvePermission(context.Context, agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
	return agentbackend.PermissionDecision{}, nil
}

func (f *fakeDSHBackend) Abort(context.Context) error { return nil }

func (f *fakeDSHBackend) SetModelRoute(_ context.Context, route, modelID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modelCalls++
	f.modelRoute = route
	f.modelID = modelID
	if err := f.routeErrs[route]; err != nil {
		return err
	}
	return f.modelErr
}

func (f *fakeDSHBackend) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeCalls++
	f.dead = true
	return nil
}

func (f *fakeDSHBackend) Dead() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dead
}

func (f *fakeDSHBackend) closes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeCalls
}

// TestDSHProviderChangeRestarts verifies the contract from design §7.5/§12:
// changing the provider snapshot (binding / group order / enabled membership)
// restarts the DSH backend so the fallback chain is rebuilt. An unchanged
// snapshot reuses the existing process, and a dead process is rebuilt.
func TestDSHProviderChangeRestarts(t *testing.T) {
	s := newDSHTestSession(t)
	ctx := context.Background()

	first := &fakeDSHBackend{}
	second := &fakeDSHBackend{}
	third := &fakeDSHBackend{}

	sig := "sig-a"
	s.dshSignatureFn = func(context.Context) (string, error) { return sig, nil }
	s.dshBackend = first
	s.dshBackendKey = sig

	var mu sync.Mutex
	started := 0
	next := second
	s.dshBackendFactory = func(context.Context, string) (agentbackend.Backend, error) {
		mu.Lock()
		defer mu.Unlock()
		started++
		return next, nil
	}

	// Same signature: reuse the live backend, no new process.
	be, err := s.getOrStartDSHBackend(ctx, s.workDir)
	if err != nil {
		t.Fatalf("getOrStartDSHBackend(reuse): %v", err)
	}
	if be != first {
		t.Fatalf("expected cached backend, got %p (want %p)", be, first)
	}
	if started != 0 || first.closes() != 0 {
		t.Fatalf("unchanged snapshot must not restart: started=%d closed=%d", started, first.closes())
	}

	// Provider snapshot changed (e.g. group order / enabled state): the old
	// process must be closed and a fresh backend started.
	sig = "sig-b"
	be, err = s.getOrStartDSHBackend(ctx, s.workDir)
	if err != nil {
		t.Fatalf("getOrStartDSHBackend(restart): %v", err)
	}
	if be != second {
		t.Fatalf("expected restarted backend, got %p (want %p)", be, second)
	}
	if first.closes() != 1 {
		t.Fatalf("old backend must be closed exactly once, got %d", first.closes())
	}
	if started != 1 {
		t.Fatalf("expected 1 start after provider change, got %d", started)
	}
	s.mu.Lock()
	key := s.dshBackendKey
	cached := s.dshBackend
	s.mu.Unlock()
	if cached != second || key != "sig-b" {
		t.Fatalf("new backend not stored: backend=%p key=%q", cached, key)
	}

	// A dead process is rebuilt on the next turn even without a config change.
	second.mu.Lock()
	second.dead = true
	second.mu.Unlock()
	next = third
	be, err = s.getOrStartDSHBackend(ctx, s.workDir)
	if err != nil {
		t.Fatalf("getOrStartDSHBackend(dead): %v", err)
	}
	if be != third {
		t.Fatalf("expected rebuilt backend after death, got %p (want %p)", be, third)
	}
	if second.closes() != 1 {
		t.Fatalf("dead backend must be closed, got %d", second.closes())
	}
}

func TestDSHProfileArgsSplit(t *testing.T) {
	profile, extra := dshProfileAndArgs([]string{"--profile", "acp"})
	if profile != "acp" || len(extra) != 0 {
		t.Fatalf("default args: profile=%q extra=%v", profile, extra)
	}
	profile, extra = dshProfileAndArgs([]string{"--profile=foo", "--verbose"})
	if profile != "foo" || len(extra) != 1 || extra[0] != "--verbose" {
		t.Fatalf("inline profile: profile=%q extra=%v", profile, extra)
	}
}

// TestSelectPrimaryDSHModel pins design §5.5: after Start created or resumed
// the ACP session, the host must select the primary provider/model instead of
// leaving DSH on its built-in deepseek-official route (which has no key).
func TestSelectPrimaryDSHModel(t *testing.T) {
	be := &fakeDSHBackend{}
	primary := sceneenv.DSHProvider{ID: 23, Route: "niuniu-p23", ModelID: "deepseek-flash[1m]"}

	if err := selectPrimaryDSHModel(context.Background(), be, primary); err != nil {
		t.Fatalf("selectPrimaryDSHModel: %v", err)
	}
	if be.modelCalls != 1 || be.modelRoute != "niuniu-p23" || be.modelID != "deepseek-flash[1m]" {
		t.Fatalf("model switch = calls:%d route:%q model:%q",
			be.modelCalls, be.modelRoute, be.modelID)
	}
}

// A backend that cannot switch models (a test double, or a future runtime
// without the capability) must not fail startup.
func TestSelectPrimaryDSHModelWithoutSetter(t *testing.T) {
	var be agentbackend.Backend = struct{ agentbackend.Backend }{}
	if err := selectPrimaryDSHModel(context.Background(), be, sceneenv.DSHProvider{ID: 1, ModelID: "m"}); err != nil {
		t.Fatalf("backend without SetModel must be tolerated: %v", err)
	}
}

// A rejected switch must surface DSH's offered options instead of prompting on
// a route that reports a missing provider key at turn time.
func TestSelectPrimaryDSHModelError(t *testing.T) {
	be := &fakeDSHBackend{modelErr: errors.New("no model config option matches")}
	err := selectPrimaryDSHModel(context.Background(), be, sceneenv.DSHProvider{ID: 7, ModelID: "glm-5.1"})
	if err == nil || !strings.Contains(err.Error(), "select model glm-5.1 on niuniu-p7") {
		t.Fatalf("error = %v, want provider/model context", err)
	}
}

// An official DeepSeek workspace prefers deepseek-official, then retries the
// account route when the session does not offer the API-key pairing.
func TestSelectPrimaryDSHModelFallsBackToDeepSeekAccount(t *testing.T) {
	be := &fakeDSHBackend{routeErrs: map[string]error{
		sceneenv.DSHDeepSeekOfficialRoute: fmt.Errorf("%w: no pair", dshbackend.ErrModelOptionNotFound),
	}}
	primary := sceneenv.DSHProvider{
		ID:               23,
		Route:            sceneenv.DSHDeepSeekOfficialRoute,
		ModelID:          "deepseek-v4-flash[1m]",
		OfficialDeepSeek: true,
	}
	if err := selectPrimaryDSHModel(context.Background(), be, primary); err != nil {
		t.Fatalf("selectPrimaryDSHModel: %v", err)
	}
	if be.modelRoute != sceneenv.DSHDeepSeekAccountRoute || be.modelID != "deepseek-v4-flash[1m]" {
		t.Fatalf("account fallback = route:%q model:%q", be.modelRoute, be.modelID)
	}
}
