package agentproxy

import (
	"context"
	"slices"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// stubGitRemoteEnv replaces the boot-wired GitRemoteEnvFunc for one test and
// records the workspace IDs it is called with.
func stubGitRemoteEnv(t *testing.T, env ...string) *[]int64 {
	t.Helper()
	var gotIDs []int64
	prev := GitRemoteEnvFunc
	GitRemoteEnvFunc = func(_ context.Context, workspaceID int64) []string {
		gotIDs = append(gotIDs, workspaceID)
		return env
	}
	t.Cleanup(func() { GitRemoteEnvFunc = prev })
	return &gotIDs
}

// envLastValue mirrors os/exec's duplicate-key rule: the last value wins.
func envLastValue(env []string, key string) string {
	prefix := key + "="
	value := ""
	for _, item := range env {
		if len(item) >= len(prefix) && item[:len(prefix)] == prefix {
			value = item[len(prefix):]
		}
	}
	return value
}

func TestAppendGitRemoteEnv_AppendsAtEnd(t *testing.T) {
	stubGitRemoteEnv(t, "GIT_SSH_COMMAND=ssh -F /tmp/gitcfg", "GIT_CONFIG_COUNT=1")
	s := &WorkspaceSession{workspaceID: 7}

	env := s.appendGitRemoteEnv(context.Background(), []string{"PATH=/bin", "GIT_SSH_COMMAND=inherited"})
	want := []string{
		"PATH=/bin",
		"GIT_SSH_COMMAND=inherited",
		"GIT_SSH_COMMAND=ssh -F /tmp/gitcfg",
		"GIT_CONFIG_COUNT=1",
	}
	if !slices.Equal(env, want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
}

func TestAppendGitRemoteEnv_NoopWhenUnwired(t *testing.T) {
	prev := GitRemoteEnvFunc
	GitRemoteEnvFunc = nil
	t.Cleanup(func() { GitRemoteEnvFunc = prev })

	orig := []string{"PATH=/bin"}
	s := &WorkspaceSession{workspaceID: 7}
	if env := s.appendGitRemoteEnv(context.Background(), orig); !slices.Equal(env, orig) {
		t.Fatalf("env = %v, want unchanged %v", env, orig)
	}
}

func createGitEnvTestWorkspace(t *testing.T, q *store.Queries, name, cliType string) store.Workspace {
	t.Helper()
	ws, err := q.CreateWorkspace(context.Background(), store.CreateWorkspaceParams{
		Name:      name,
		Path:      t.TempDir(),
		Status:    "created",
		OwnerType: "user",
		OwnerID:   1,
		CliType:   cliType,
	})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	return ws
}

func TestBuildCodexOneShotExec_AppendsGitRemoteEnv(t *testing.T) {
	q := setupDispatchDB(t)
	ws := createGitEnvTestWorkspace(t, q, "codex-git-env-test", "codex")
	gotIDs := stubGitRemoteEnv(t, "GIT_SSH_COMMAND=ssh -F /tmp/gitcfg")
	s := &WorkspaceSession{
		workspaceID: ws.ID,
		q:           q,
		cfg: &config.Config{
			Agent: config.AgentConfig{CodexCli: config.CodexCliConfig{Command: "codex"}},
		},
	}

	_, _, env, err := s.buildCodexOneShotExec(context.Background(), ws.Path)
	if err != nil {
		t.Fatalf("buildCodexOneShotExec: %v", err)
	}
	if got := envLastValue(env, "GIT_SSH_COMMAND"); got != "ssh -F /tmp/gitcfg" {
		t.Fatalf("GIT_SSH_COMMAND = %q, want appended git env; env=%v", got, env)
	}
	if !slices.Contains(*gotIDs, ws.ID) {
		t.Fatalf("GitRemoteEnvFunc called with %v, want workspaceID %d", *gotIDs, ws.ID)
	}
}

func TestBuildQwenOneShotExec_AppendsGitRemoteEnv(t *testing.T) {
	q := setupDispatchDB(t)
	ws := createGitEnvTestWorkspace(t, q, "qwen-git-env-test", "qwen")
	stubGitRemoteEnv(t, "GIT_SSH_COMMAND=ssh -F /tmp/qwencfg")
	s := &WorkspaceSession{
		workspaceID: ws.ID,
		q:           q,
		cfg: &config.Config{
			Agent: config.AgentConfig{QwenCli: config.QwenCliConfig{Command: "qwen"}},
		},
	}

	_, _, env, err := s.buildQwenOneShotExec(context.Background(), ws.Path)
	if err != nil {
		t.Fatalf("buildQwenOneShotExec: %v", err)
	}
	if got := envLastValue(env, "GIT_SSH_COMMAND"); got != "ssh -F /tmp/qwencfg" {
		t.Fatalf("GIT_SSH_COMMAND = %q, want appended git env; env=%v", got, env)
	}
}

func TestBuildNiuniuAgentEnv_AppendsGitRemoteEnv(t *testing.T) {
	q := setupDispatchDB(t)
	ws := createGitEnvTestWorkspace(t, q, "niuniu-agent-git-env-test", "niuniu")
	stubGitRemoteEnv(t, "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=credential.helper",
		"GIT_CONFIG_VALUE_0=store --file=/tmp/creds")
	s := &WorkspaceSession{workspaceID: ws.ID, q: q}

	env := s.buildNiuniuAgentEnv(context.Background())
	if got := envLastValue(env, "GIT_CONFIG_VALUE_0"); got != "store --file=/tmp/creds" {
		t.Fatalf("GIT_CONFIG_VALUE_0 = %q, want appended git env; env=%v", got, env)
	}
	if got := envLastValue(env, "NIUNIU_AGENT_PERMISSION_MODE"); got != "bypass" {
		t.Fatalf("NIUNIU_AGENT_PERMISSION_MODE = %q, want bypass; env=%v", got, env)
	}
}
