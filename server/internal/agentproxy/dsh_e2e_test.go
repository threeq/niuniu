package agentproxy

// End-to-end acceptance tests for DeepSeek Harness (design §16).
//
// These tests drive the real agentproxy DSH turn path
// (Send -> runDSHBackendTurn -> agentbackend.dsh.Backend) against the compiled
// fake ACP server used by the backend package, and a real store. That keeps the
// wire protocol, event mapping, permission bridge, usage ingest and lifecycle
// code in the loop instead of mocking the functions under test.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
	"github.com/niuniu-dev/niuniu/internal/agentproxy/adapter"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/mcpclient"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// dshE2EExeSuffix returns the platform executable suffix.
func dshE2EExeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

var (
	dshE2EFakeOnce sync.Once
	dshE2EFakePath string
	dshE2EFakeErr  error
)

// dshE2EFakeBinary compiles the fake ACP server once per test process. The
// binary speaks the real newline-framed JSON-RPC surface, so the host's ACP
// client, permission resolution and event mapping are exercised end to end.
func dshE2EFakeBinary(t *testing.T) string {
	t.Helper()
	dshE2EFakeOnce.Do(func() {
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			dshE2EFakeErr = fmt.Errorf("locate test source")
			return
		}
		pkgDir := filepath.Dir(file)
		backendDir := filepath.Join(pkgDir, "..", "agentbackend", "dsh")
		dir, err := os.MkdirTemp("", "niuniu-dsh-e2e-*")
		if err != nil {
			dshE2EFakeErr = err
			return
		}
		out := filepath.Join(dir, "fakedsh"+dshE2EExeSuffix())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "build", "-o", out, "./testdata/fake_dsh.go")
		cmd.Dir = backendDir
		if raw, err := cmd.CombinedOutput(); err != nil {
			dshE2EFakeErr = fmt.Errorf("build fake dsh: %w\n%s", err, raw)
			return
		}
		dshE2EFakePath = out
	})
	if dshE2EFakeErr != nil {
		t.Fatalf("%v", dshE2EFakeErr)
	}
	return dshE2EFakePath
}

// newE2ESession creates a real workspace row and a WorkspaceSession wired the
// same way the server wires it (store, hub, adapter, DSH binary config).
func newE2ESession(t *testing.T, cliType string, mutate ...func(*WorkspaceSession)) *WorkspaceSession {
	t.Helper()
	db, q := setupDispatchDBRaw(t)
	ws, err := q.CreateWorkspace(context.Background(), store.CreateWorkspaceParams{
		Name:      "dsh-e2e-" + cliType,
		Path:      t.TempDir(),
		Status:    "created",
		OwnerType: "user",
		OwnerID:   1,
		CliType:   cliType,
	})
	require.NoError(t, err)

	hub := NewSessionHub()
	t.Cleanup(hub.Stop)

	cfg := &config.Config{DataDir: t.TempDir()}
	cfg.Agent.DshCli.Command = dshE2EFakeBinary(t)
	cfg.Agent.DshCli.Args = []string{"--profile", "acp"}
	// Existing engines must not accidentally spawn the host's real CLIs in a
	// routing test; point Claude at a path that cannot exist.
	cfg.Agent.ClaudeCode.Command = filepath.Join(t.TempDir(), "missing-claude")

	s := &WorkspaceSession{
		workspaceID: ws.ID,
		workDir:     ws.Path,
		cliType:     cliType,
		cliAdapter:  adapter.For(adapter.Type(cliType)),
		status:      StatusIdle,
		hub:         hub,
		q:           q,
		db:          db,
		ownerType:   "user",
		ownerID:     1,
		cfg:         cfg,
	}
	for _, m := range mutate {
		m(s)
	}
	// Windows keeps a process's cwd locked; close any DSH child before the
	// t.TempDir cleanups run.
	t.Cleanup(func() {
		s.mu.Lock()
		be := s.dshBackend
		s.dshBackend = nil
		s.dshBackendKey = ""
		s.dshStartedMode = ""
		s.mu.Unlock()
		if be != nil {
			_ = be.Close(context.Background())
		}
	})
	return s
}

// newDSHE2ESession is the common dsh workspace fixture.
func newDSHE2ESession(t *testing.T, mutate ...func(*WorkspaceSession)) *WorkspaceSession {
	return newE2ESession(t, "dsh", mutate...)
}

// addE2EProvider inserts an account + provider visible to the workspace owner.
// The provider references the account by ${ACCOUNT:<name>}, exactly like the
// real configuration path, so key resolution is part of the test.
func addE2EProvider(t *testing.T, q *store.Queries, ownerID int64, name, group string, position int64, baseURL, model string) (store.EnvProvider, string) {
	t.Helper()
	ctx := context.Background()
	secret := "sk-e2e-" + name
	_, err := q.CreateEnvAccount(ctx, store.CreateEnvAccountParams{
		Name:      name,
		Platform:  "deepseek",
		ApiKey:    secret,
		OwnerType: "user",
		OwnerID:   ownerID,
		Slug:      name,
	})
	require.NoError(t, err)
	p, err := q.CreateEnvProvider(ctx, store.CreateEnvProviderParams{
		Name:          name,
		Platform:      "deepseek",
		BaseUrls:      fmt.Sprintf(`{"anthropic":%q}`, baseURL),
		ApiKey:        "${ACCOUNT:" + name + "}",
		Model:         model,
		ContextWindow: 64000,
		GroupName:     group,
		GroupPosition: position,
		Enabled:       1,
		OwnerType:     "user",
		OwnerID:       ownerID,
		Slug:          name,
	})
	require.NoError(t, err)
	return p, secret
}

// bindE2EProvider binds the workspace to a specific provider (primary).
func bindE2EProvider(t *testing.T, q *store.Queries, workspaceID, providerID int64) {
	t.Helper()
	require.NoError(t, q.SetWorkspaceEnvProvider(context.Background(), store.SetWorkspaceEnvProviderParams{
		ID:            workspaceID,
		EnvProviderID: sql.NullInt64{Int64: providerID, Valid: true},
	}))
}

// dshE2EStateDir mirrors dshStateDir for assertions on bridge output.
func dshE2EStateDir(s *WorkspaceSession) string {
	return filepath.Join(s.cfg.DataDir, "users", fmt.Sprintf("%d", s.ownerID),
		"dsh", fmt.Sprintf("%d", s.workspaceID), "state")
}

// writeDSHBridgeJSONL writes one bridge output file (usage.jsonl or
// provider-events.jsonl) before the turn, exactly where the plugin would.
func writeDSHBridgeJSONL(t *testing.T, path string, events ...DSHEvent) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	var body strings.Builder
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		require.NoError(t, err)
		body.Write(raw)
		body.WriteByte('\n')
	}
	require.NoError(t, os.WriteFile(path, []byte(body.String()), 0o600))
}

// waitDSHTurnDone drains the hub until the turn's done event or a timeout.
func waitDSHTurnDone(t *testing.T, ch chan OutputEvent) []OutputEvent {
	t.Helper()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	var out []OutputEvent
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
			if ev.Type == EventDone {
				return out
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for DSH turn done; got %d events", len(out))
		}
	}
}

// assistantText concatenates assistant text deltas.
func assistantText(evs []OutputEvent) string {
	var b strings.Builder
	for _, ev := range evs {
		if ev.Type == EventText && ev.Role == "assistant" {
			b.WriteString(ev.Content)
		}
	}
	return b.String()
}

func systemText(evs []OutputEvent) string {
	var b strings.Builder
	for _, ev := range evs {
		if ev.Type == EventSystemInfo {
			b.WriteString(ev.Content)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// TestDSHE2ECreateOpenArchive covers §16.1 plus the conversation path:
// create a cli_type=dsh workspace, open it by sending a turn (status flips to
// running), then archive it. Archive keeps the isolated DSH home for resume,
// matching the delete-vs-archive boundary.
func TestDSHE2ECreateOpenArchive(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FAKEDSH_MODE", "text-only")
	s := newDSHE2ESession(t)
	p, _ := addE2EProvider(t, s.q, 1, "e2e-primary", "", 0, "https://primary.e2e.test/anthropic", "deepseek-chat")
	bindE2EProvider(t, s.q, s.workspaceID, p.ID)

	require.Equal(t, adapter.TypeDSH, s.cliAdapter.Type())

	sub := s.hub.Subscribe(s.workspaceID, "e2e-create-open-archive")
	defer s.hub.Unsubscribe(s.workspaceID, "e2e-create-open-archive")

	require.NoError(t, s.Send(ctx, s.workDir, "hello", "", false))
	evs := waitDSHTurnDone(t, sub)
	require.Equal(t, "hello world", assistantText(evs))

	ws, err := s.q.GetWorkspace(ctx, s.workspaceID)
	require.NoError(t, err)
	require.Equal(t, "running", ws.Status, "sending the first turn must open the workspace")

	homeRoot := dshbackend.WorkspaceHomeRoot(mustDSHBaseDir(t, s), s.workspaceID)
	require.DirExists(t, homeRoot)

	s.killProcess()
	s.mu.Lock()
	require.Nil(t, s.dshBackend, "archive path must tear down the DSH process")
	s.mu.Unlock()

	require.NoError(t, s.q.ArchiveWorkspace(ctx, s.workspaceID))
	ws, err = s.q.GetWorkspace(ctx, s.workspaceID)
	require.NoError(t, err)
	require.EqualValues(t, 1, ws.IsArchived)
	require.Equal(t, "", ws.Path)
	require.DirExists(t, homeRoot, "archive keeps the DSH home so the session can be resumed")
}

func mustDSHBaseDir(t *testing.T, s *WorkspaceSession) string {
	t.Helper()
	base, err := s.dshBaseDir()
	require.NoError(t, err)
	return base
}

// TestDSHE2EDeleteCleanupBoundary covers the delete half of §16.1: deleting a
// dsh workspace removes only its own DSH home (the service calls
// dshbackend.RemoveWorkspaceHome), leaving sibling workspaces and unrelated
// owner-root files untouched. Archive is the opposite boundary and is covered
// by TestDSHE2ECreateOpenArchive (process closed, home kept for resume).
func TestDSHE2EDeleteCleanupBoundary(t *testing.T) {
	ctx := context.Background()
	s := newDSHE2ESession(t)
	p, _ := addE2EProvider(t, s.q, 1, "e2e-delete", "", 0, "https://delete.e2e.test/anthropic", "deepseek-chat")
	bindE2EProvider(t, s.q, s.workspaceID, p.ID)

	snap, ok := sceneenv.ResolveDSHProviders(ctx, s.q, s.workspaceID)
	require.True(t, ok)
	base := mustDSHBaseDir(t, s)
	paths, err := dshbackend.GenerateHome(dshbackend.HomeOptions{
		WorkspaceID: s.workspaceID,
		BaseDir:     base,
		Providers:   snap.Providers,
		Fallback:    snap.Fallback,
	})
	require.NoError(t, err)
	sibling, err := dshbackend.GenerateHome(dshbackend.HomeOptions{
		WorkspaceID: s.workspaceID + 1000,
		BaseDir:     base,
		Providers:   snap.Providers,
		Fallback:    snap.Fallback,
	})
	require.NoError(t, err)
	keepFile := filepath.Join(base, "keep.txt")
	require.NoError(t, os.WriteFile(keepFile, []byte("keep"), 0o600))

	require.DirExists(t, filepath.Dir(paths.Home))
	require.NoError(t, dshbackend.RemoveWorkspaceHome(base, s.workspaceID))
	require.NoDirExists(t, filepath.Dir(paths.Home), "deleting the workspace must remove its DSH home")
	require.FileExists(t, sibling.PatchFile, "sibling DSH home must survive")
	require.FileExists(t, keepFile, "unrelated owner-root files must survive")

	// Idempotent: deleting a workspace whose home never existed is success.
	require.NoError(t, dshbackend.RemoveWorkspaceHome(base, s.workspaceID+9999))
}

// TestDSHE2EProviderUsesNiuniuKey covers §16.2. DSH receives the niuniu
// endpoint and model in patch.yml, and the key only via the child environment —
// there is no DSH-side credential file or YAML secret.
func TestDSHE2EProviderUsesNiuniuKey(t *testing.T) {
	ctx := context.Background()
	s := newDSHE2ESession(t)
	p, secret := addE2EProvider(t, s.q, 1, "e2e-key", "", 0, "https://provider.example/anthropic", "deepseek-chat")
	bindE2EProvider(t, s.q, s.workspaceID, p.ID)

	snap, ok := sceneenv.ResolveDSHProviders(ctx, s.q, s.workspaceID)
	require.True(t, ok)
	require.Equal(t, sceneenv.DSHAPIAnthropicMessages, snap.Protocol)
	require.Len(t, snap.Providers, 1)
	require.Equal(t, "https://provider.example/anthropic", snap.Providers[0].BaseURL)
	require.Equal(t, "deepseek-chat", snap.Providers[0].ModelID)
	require.Equal(t, secret, snap.Keys[p.ID])

	paths, err := dshbackend.GenerateHome(dshbackend.HomeOptions{
		WorkspaceID: s.workspaceID,
		BaseDir:     mustDSHBaseDir(t, s),
		Providers:   snap.Providers,
		Fallback:    snap.Fallback,
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(paths.PatchFile)
	require.NoError(t, err)
	patch := string(raw)
	require.Contains(t, patch, "https://provider.example/anthropic")
	require.Contains(t, patch, "deepseek-chat")
	require.Contains(t, patch, "apiKeyEnv: NIUNIU_DSH_KEY_P"+fmt.Sprintf("%d", p.ID))
	require.NotContains(t, patch, secret, "credentials must never be written to patch.yml")

	env := paths.Env(snap.Keys)
	require.Contains(t, env, "DSH_HOME="+paths.Home)
	require.Contains(t, env, "NIUNIU_DSH_KEY_P"+fmt.Sprintf("%d", p.ID)+"="+secret)
}

// TestDSHE2EPrimaryModelSelected covers the prompt-time half of §16.2: the
// session starts on the generated provider route, not DSH's built-in
// deepseek-official route. Without this switch DSH fails with
// "llm-deepseek: no API key for provider route \"deepseek-official\"", because
// niuniu injects the key only for its own NIUNIU_DSH_KEY_P<id> routes.
func TestDSHE2EPrimaryModelSelected(t *testing.T) {
	ctx := context.Background()
	marker := filepath.Join(t.TempDir(), "config.txt")
	t.Setenv("FAKEDSH_CONFIG_MARKER", marker)
	s := newDSHE2ESession(t)
	p, _ := addE2EProvider(t, s.q, 1, "e2e-model", "", 0, "https://model.e2e.test/anthropic", "deepseek-chat")
	bindE2EProvider(t, s.q, s.workspaceID, p.ID)

	require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "hi", "msg-model"))

	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.Contains(t, string(raw), `model=["niuniu-p`+fmt.Sprintf("%d", p.ID)+`","deepseek-chat"]`)
}

// TestDSHE2ENativeDeepSeekRoute: an official DeepSeek provider must use
// llm-deepseek's deepseek-official route, not a generic pi-ai route, so DSH's
// native thinking/prefix-cache behavior applies. The generated patch carries
// the native adapter config and the session switches to that route.
func TestDSHE2ENativeDeepSeekRoute(t *testing.T) {
	ctx := context.Background()
	marker := filepath.Join(t.TempDir(), "config.txt")
	t.Setenv("FAKEDSH_CONFIG_MARKER", marker)
	s := newDSHE2ESession(t)
	p, _ := addE2EProvider(t, s.q, 1, "e2e-official", "", 0,
		"https://api.deepseek.com/anthropic", "deepseek-v4-flash[1m]")
	bindE2EProvider(t, s.q, s.workspaceID, p.ID)
	setWorkspaceEnv(t, s.q, s.workspaceID, dshEnvReasoningEffort, "low")

	require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "hi", "msg-native"))

	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.Contains(t, string(raw), `model=["deepseek-official","deepseek-v4-flash[1m]"]`)
	require.Contains(t, string(raw), "reasoning_effort=low")

	base, err := s.dshBaseDir()
	require.NoError(t, err)
	patchPath := filepath.Join(dshbackend.WorkspaceHomeRoot(base, s.workspaceID), "home", "cordis.patch.yml")
	patch, err := os.ReadFile(patchPath)
	require.NoError(t, err)
	require.Contains(t, string(patch), "- id: llm-deepseek")
	require.Contains(t, string(patch), "apiKeyEnv: NIUNIU_DSH_KEY_P"+fmt.Sprintf("%d", p.ID))
	require.Contains(t, string(patch), "systemPromptUpdate: in-history")
	require.Contains(t, string(patch), "toolUpdate: addition-only")
	require.NotContains(t, string(patch), "llm-pi-ai")
}

// TestDSHE2ESameTurnFallbackCooldown covers §16.3/§16.4 on the host side. The
// bridge reports a same-turn switch; after the turn the host must have applied
// the switch, attributed the turn's usage to the provider that served it,
// recorded a cooldown for the failed provider, and resolve back to the primary
// once the cooldown expires.
//
// The actual same-turn HTTP retry lives in dsh-bridge (see
// dsh-bridge/src/fallback.test.ts "switches to the next provider on
// RATE_LIMIT" and index.test.ts "re-dispatches the same request").
func TestDSHE2ESameTurnFallbackCooldown(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FAKEDSH_MODE", "text-only")
	s := newDSHE2ESession(t)

	primary, _ := addE2EProvider(t, s.q, 1, "e2e-main", "e2e-group", 1, "https://primary.e2e.test/anthropic", "deepseek-chat")
	backup, _ := addE2EProvider(t, s.q, 1, "e2e-backup", "e2e-group", 2, "https://backup.e2e.test/anthropic", "deepseek-chat")
	bindE2EProvider(t, s.q, s.workspaceID, primary.ID)

	initial, ok := sceneenv.ResolveDSHProviders(ctx, s.q, s.workspaceID)
	require.True(t, ok)
	require.Equal(t, []string{
		sceneenv.DSHProviderName(primary.ID),
		sceneenv.DSHProviderName(backup.ID),
	}, initial.Fallback)

	at := time.Now().UTC().Truncate(time.Second)
	stateDir := dshE2EStateDir(s)
	writeDSHBridgeJSONL(t, filepath.Join(stateDir, dshProviderEventsFile), DSHEvent{
		Type:         "provider_switch",
		SessionID:    "sess-fake-1",
		Turn:         1,
		From:         sceneenv.DSHProviderName(primary.ID),
		To:           sceneenv.DSHProviderName(backup.ID),
		Reason:       "RATE_LIMIT",
		RetryAfterMs: 60_000,
		At:           at.Format(time.RFC3339Nano),
	})
	writeDSHBridgeJSONL(t, filepath.Join(stateDir, dshUsageFile), DSHEvent{
		Type:         "usage",
		SessionID:    "sess-fake-1",
		Turn:         1,
		Provider:     sceneenv.DSHProviderName(backup.ID),
		Model:        "deepseek-chat",
		InputTokens:  900,
		OutputTokens: 120,
		At:           at.Format(time.RFC3339Nano),
	})

	sub := s.hub.Subscribe(s.workspaceID, "e2e-switch")
	defer s.hub.Unsubscribe(s.workspaceID, "e2e-switch")
	require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "hello", "msg-switch"))
	evs := waitDSHTurnDone(t, sub)
	require.Equal(t, "hello world", assistantText(evs), "context must survive the provider switch")

	s.mu.Lock()
	active := s.activeProviderID
	s.mu.Unlock()
	require.Equal(t, backup.ID, active)

	got, err := s.q.GetEnvProvider(ctx, primary.ID)
	require.NoError(t, err)
	require.True(t, got.CooldownUntil.Valid)
	require.True(t, got.CooldownUntil.Time.After(time.Now().Add(30*time.Second)),
		"Retry-After must become a ~60s cooldown, got %v", got.CooldownUntil.Time)

	// Next turn: the bound primary is cooling down, so the chain starts at the
	// healthy group member.
	cooling, ok := sceneenv.ResolveDSHProviders(ctx, s.q, s.workspaceID)
	require.True(t, ok)
	require.Equal(t, []string{sceneenv.DSHProviderName(backup.ID)}, cooling.Fallback)

	// After the cooldown expires the bound primary is selected again.
	require.NoError(t, sceneenv.MarkProviderCooldown(ctx, s.q, primary.ID, time.Now().Add(-time.Minute)))
	recovered, ok := sceneenv.ResolveDSHProviders(ctx, s.q, s.workspaceID)
	require.True(t, ok)
	require.Equal(t, sceneenv.DSHProviderName(primary.ID), recovered.Fallback[0])
	require.Contains(t, recovered.Fallback, sceneenv.DSHProviderName(backup.ID))
}

// TestDSHE2EUsageAndBudget covers §16.5: bridge usage becomes niuniu hourly
// usage/model rows, and once that usage consumes the owner budget the next turn
// is refused before DSH is spawned.
func TestDSHE2EUsageAndBudget(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FAKEDSH_MODE", "text-only")
	promptMarker := filepath.Join(t.TempDir(), "prompts.txt")
	t.Setenv("FAKEDSH_PROMPT_MARKER", promptMarker)

	s := newDSHE2ESession(t)
	p, _ := addE2EProvider(t, s.q, 1, "e2e-usage", "", 0, "https://usage.e2e.test/anthropic", "deepseek-chat")
	bindE2EProvider(t, s.q, s.workspaceID, p.ID)

	at := time.Now().UTC().Truncate(time.Second)
	writeDSHBridgeJSONL(t, filepath.Join(dshE2EStateDir(s), dshUsageFile), DSHEvent{
		Type:             "usage",
		SessionID:        "sess-fake-1",
		Turn:             1,
		Provider:         sceneenv.DSHProviderName(p.ID),
		Model:            "deepseek-chat",
		InputTokens:      1200,
		OutputTokens:     300,
		CacheReadTokens:  800,
		CacheWriteTokens: 40,
		At:               at.Format(time.RFC3339Nano),
	})

	require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "hello", "msg-usage"))
	require.Equal(t, 1, countFileLines(t, promptMarker))

	rows, err := s.q.ListWorkspaceTokenHourly(ctx, store.ListWorkspaceTokenHourlyParams{
		WorkspaceID:  s.workspaceID,
		BucketHour:   at.Add(-time.Hour),
		BucketHour_2: at.Add(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1200, rows[0].InputTokens)
	require.EqualValues(t, 300, rows[0].OutputTokens)
	require.EqualValues(t, 40, rows[0].CacheCreationTokens)
	require.EqualValues(t, 800, rows[0].CacheReadTokens)
	require.EqualValues(t, 1, rows[0].InteractionCount,
		"the generic done-event accounting must not double-count a DSH turn")

	byCLI, err := s.q.ListModelUsageByCLI(ctx, store.ListModelUsageByCLIParams{
		OwnerType:    "user",
		OwnerID:      1,
		BucketHour:   at.Add(-time.Hour),
		BucketHour_2: at.Add(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, byCLI, 1)
	require.Equal(t, "dsh", byCLI[0].AgentCli)
	require.EqualValues(t, 2340, byCLI[0].TotalTokens)

	var estimated int64
	require.NoError(t, s.db.QueryRowContext(ctx,
		`SELECT estimated FROM model_usage_hourly WHERE workspace_id = ? AND agent_cli = 'dsh'`,
		s.workspaceID).Scan(&estimated))
	require.Zero(t, estimated, "bridge-reported usage must not be marked estimated")

	s.mu.Lock()
	beBefore := s.dshBackend
	s.mu.Unlock()

	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	used, err := s.q.SumModelUsageByOwner(ctx, store.SumModelUsageByOwnerParams{
		OwnerType:    "user",
		OwnerID:      1,
		BucketHour:   monthStart,
		BucketHour_2: monthStart.AddDate(0, 1, 0),
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, used, int64(2340))
	s.budgetChecker = dshE2EUsageBudget{q: s.q, limit: used}

	err = s.runDSHBackendTurn(ctx, s.workDir, "second", "msg-budget")
	require.ErrorIs(t, err, ErrModelBudgetExceeded)
	require.Equal(t, 1, countFileLines(t, promptMarker), "budget-blocked turn must not reach DSH")

	s.mu.Lock()
	beAfter := s.dshBackend
	s.mu.Unlock()
	require.Equal(t, beBefore, beAfter, "budget-blocked turn must not restart the DSH backend")
}

// dshE2EUsageBudget is a store-backed budget checker, mirroring the production
// enforcement contract (monthly owner usage vs. limit).
type dshE2EUsageBudget struct {
	q     *store.Queries
	limit int64
}

func (b dshE2EUsageBudget) Check(ctx context.Context, ownerType string, ownerID, projectID int64) (BudgetDecision, error) {
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	used, err := b.q.SumModelUsageByOwner(ctx, store.SumModelUsageByOwnerParams{
		OwnerType:    ownerType,
		OwnerID:      ownerID,
		BucketHour:   start,
		BucketHour_2: start.AddDate(0, 1, 0),
	})
	if err != nil {
		return BudgetDecision{}, err
	}
	return BudgetDecision{
		Allowed:     used < b.limit,
		UsedTokens:  used,
		LimitTokens: b.limit,
	}, nil
}

func countFileLines(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	count := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

// TestDSHE2EMcpInjectedAndAdvanceCallable covers §16.6: DSH receives
// niuniu-mcp (plus scene MCP) at session/new, and that exact binary can call
// advance_issue against the niuniu API.
func TestDSHE2EMcpInjectedAndAdvanceCallable(t *testing.T) {
	ctx := context.Background()
	mcpBin := buildE2ENiuniuMCP(t)

	// The MCP binary -> niuniu API edge. advance_issue must POST to the board
	// route with the requested column and session token.
	var gotPath, gotBody, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotPath = r.URL.Path
		gotBody = string(raw)
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"issue_id":42,"to_column":"完成"}`))
	}))
	defer srv.Close()

	client := mcpclient.New(mcpclient.Config{
		Command: []string{mcpBin, "-api-base", srv.URL, "-workspace-id", "1", "-project-id", "1"},
		Env:     map[string]string{"NIUNIU_MCP_TOKEN": "e2e-token"},
	})
	defer client.Close()

	callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_, status, err := client.CallTool(callCtx, "advance_issue", map[string]any{
		"issue_id":  float64(42),
		"to_column": "完成",
		"reason":    "e2e",
	})
	require.NoError(t, err)
	require.Equal(t, 200, status)
	require.Equal(t, "/mcp/issues/42/advance", gotPath)
	require.Contains(t, gotBody, `"to_column":"完成"`)
	require.Equal(t, "Bearer e2e-token", gotAuth)

	// The DSH edge: session/new carries niuniu-mcp and the scene server.
	t.Setenv("FAKEDSH_MODE", "text-only")
	marker := filepath.Join(t.TempDir(), "mcp.txt")
	t.Setenv("FAKEDSH_MCP_MARKER", marker)
	s := newDSHE2ESession(t, func(s *WorkspaceSession) {
		s.mcpWriter = &dshTestMCPWriter{entry: config.McpServerEntry{
			Name:    "niuniu",
			Command: mcpBin,
			Args:    []string{"-api-base", "http://127.0.0.1:1"},
			Env:     map[string]string{"NIUNIU_MCP_TOKEN": "e2e-token"},
		}}
	})
	p, _ := addE2EProvider(t, s.q, 1, "e2e-mcp", "", 0, "https://mcp.e2e.test/anthropic", "deepseek-chat")
	bindE2EProvider(t, s.q, s.workspaceID, p.ID)
	require.NoError(t, os.WriteFile(filepath.Join(s.workDir, ".mcp.json"),
		[]byte(`{"mcpServers":{"scene-http":{"type":"http","url":"https://mcp.example/mcp"}}}`), 0o600))

	require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "hello", "msg-mcp"))
	servers := readFile(t, marker)
	require.Contains(t, servers, "niuniu")
	require.Contains(t, servers, "scene-http")
}

var (
	dshE2EMCPOnce sync.Once
	dshE2EMCPPath string
	dshE2EMCPErr  error
)

func buildE2ENiuniuMCP(t *testing.T) string {
	t.Helper()
	dshE2EMCPOnce.Do(func() {
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			dshE2EMCPErr = fmt.Errorf("locate test source")
			return
		}
		serverDir := filepath.Join(filepath.Dir(file), "..", "..")
		dir, err := os.MkdirTemp("", "niuniu-mcp-e2e-*")
		if err != nil {
			dshE2EMCPErr = err
			return
		}
		out := filepath.Join(dir, "niuniu-mcp"+dshE2EExeSuffix())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "build", "-o", out, "./cmd/niuniu-mcp")
		cmd.Dir = serverDir
		if raw, err := cmd.CombinedOutput(); err != nil {
			dshE2EMCPErr = fmt.Errorf("build niuniu-mcp: %w\n%s", err, raw)
			return
		}
		dshE2EMCPPath = out
	})
	if dshE2EMCPErr != nil {
		t.Fatalf("%v", dshE2EMCPErr)
	}
	return dshE2EMCPPath
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}

// TestDSHE2EPermissionDecisions covers §16.7: the ACP request_permission bridge
// surfaces a host decision and answers allow-once / reject-once. A timeout (or
// any gate error) fails closed.
func TestDSHE2EPermissionDecisions(t *testing.T) {
	cases := []struct {
		name     string
		behavior string
		err      error
		want     string
	}{
		{name: "allow", behavior: "allow", want: "selected:allow-once"},
		{name: "reject", behavior: "deny", want: "selected:reject-once"},
		{name: "timeout", err: context.DeadlineExceeded, want: "selected:reject-once"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			t.Setenv("FAKEDSH_MODE", "permission")
			gate := &fakeDSHPermissionGate{behavior: tc.behavior, err: tc.err}
			s := newDSHE2ESession(t, func(s *WorkspaceSession) { s.permissionGate = gate })
			p, _ := addE2EProvider(t, s.q, 1, "e2e-perm-"+tc.name, "", 0, "https://perm.e2e.test/anthropic", "deepseek-chat")
			bindE2EProvider(t, s.q, s.workspaceID, p.ID)

			sub := s.hub.Subscribe(s.workspaceID, "e2e-perm-"+tc.name)
			defer s.hub.Unsubscribe(s.workspaceID, "e2e-perm-"+tc.name)

			require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "rm", "msg-perm-"+tc.name))
			evs := waitDSHTurnDone(t, sub)
			require.Contains(t, assistantText(evs), "decision="+tc.want)
			require.Equal(t, 1, gate.calls, "interactive mode must surface exactly one card")
		})
	}
}

// TestDSHE2EResumeAndCwdMismatchDegrade covers §16.8: restart resumes by
// session_id, and a cwd mismatch degrades to a fresh session with a user-visible
// notice instead of failing the turn.
func TestDSHE2EResumeAndCwdMismatchDegrade(t *testing.T) {
	t.Run("resume", func(t *testing.T) {
		ctx := context.Background()
		t.Setenv("FAKEDSH_MODE", "text-only")
		s := newDSHE2ESession(t, func(s *WorkspaceSession) { s.sessionId = "sess-resume" })
		p, _ := addE2EProvider(t, s.q, 1, "e2e-resume", "", 0, "https://resume.e2e.test/anthropic", "deepseek-chat")
		bindE2EProvider(t, s.q, s.workspaceID, p.ID)

		require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "hello", "msg-resume"))
		s.mu.Lock()
		sid := s.sessionId
		be := s.dshBackend
		s.mu.Unlock()
		require.Equal(t, "sess-resume", sid)
		resumer, ok := be.(interface{ Resumed() bool })
		require.True(t, ok)
		require.True(t, resumer.Resumed(), "matching cwd must resume the persisted session")
	})

	t.Run("cwd-mismatch", func(t *testing.T) {
		ctx := context.Background()
		t.Setenv("FAKEDSH_MODE", "cwd-mismatch")
		s := newDSHE2ESession(t, func(s *WorkspaceSession) { s.sessionId = "sess-resume" })
		p, _ := addE2EProvider(t, s.q, 1, "e2e-mismatch", "", 0, "https://mismatch.e2e.test/anthropic", "deepseek-chat")
		bindE2EProvider(t, s.q, s.workspaceID, p.ID)

		sub := s.hub.Subscribe(s.workspaceID, "e2e-mismatch")
		defer s.hub.Unsubscribe(s.workspaceID, "e2e-mismatch")
		require.NoError(t, s.runDSHBackendTurn(ctx, s.workDir, "hello", "msg-mismatch"))
		evs := waitDSHTurnDone(t, sub)

		require.Contains(t, systemText(evs), "上下文未恢复")
		require.Equal(t, "hello world", assistantText(evs), "the turn must still run on a fresh session")
		s.mu.Lock()
		sid := s.sessionId
		be := s.dshBackend
		s.mu.Unlock()
		require.Equal(t, "sess-fake-1", sid)
		resumer, ok := be.(interface{ Resumed() bool })
		require.True(t, ok)
		require.False(t, resumer.Resumed())
	})
}

// TestDSHE2ENonDshEnginesUnchanged covers §16.9. Creating a DSH workspace is an
// additive branch: every existing engine keeps its adapter identity, a default
// workspace is still claude, and a claude turn never enters the DSH dispatcher.
func TestDSHE2ENonDshEnginesUnchanged(t *testing.T) {
	for _, typ := range []adapter.Type{
		adapter.TypeClaude,
		adapter.TypeCodex,
		adapter.TypeQwen,
		adapter.TypeOmp,
		adapter.TypeGoose,
		adapter.TypeCursor,
		adapter.TypeNiuniuAgent,
	} {
		a := adapter.For(typ)
		require.Equal(t, typ, a.Type())
		require.NotEqual(t, adapter.TypeDSH, a.Type())
	}

	// A workspace created without an explicit cli_type still defaults to claude.
	_, q := setupDispatchDBRaw(t)
	ws, err := q.CreateWorkspace(context.Background(), store.CreateWorkspaceParams{
		Name:      "legacy-default",
		Path:      t.TempDir(),
		Status:    "created",
		OwnerType: "user",
		OwnerID:   1,
	})
	require.NoError(t, err)
	cliType, err := q.GetWorkspaceCliType(context.Background(), ws.ID)
	require.NoError(t, err)
	require.Equal(t, "claude", cliType)

	// A claude session must not route through runDSHBackendTurn. Pointing the
	// binary at a missing path makes the turn fail fast without spawning a real
	// agent; the DSH hook must stay untouched.
	s := newE2ESession(t, "claude")
	called := false
	s.dshTurnHook = func(context.Context, string, string, string) error {
		called = true
		return nil
	}
	err = s.Send(context.Background(), s.workDir, "hi", "", false)
	require.Error(t, err, "the missing claude binary must fail the turn")
	require.False(t, called, "claude turns must never use the DSH ACP path")
}
