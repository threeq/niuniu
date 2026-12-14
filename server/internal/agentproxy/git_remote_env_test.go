package agentproxy

import (
	"context"
	"slices"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/agentproxy/adapter"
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

// TestBuildOneShotExec_AppendsGitRemoteEnv pins the unified entry contract:
// Codex one-shot, Codex app-server (nil adapter → Codex fallback) and Qwen all
// spawn through buildOneShotExec, so the git credentials are injected there
// once rather than inside each engine builder.
func TestBuildOneShotExec_AppendsGitRemoteEnv(t *testing.T) {
	cases := []struct {
		name       string
		cliType    string
		cliAdapter adapter.Adapter
		cfg        config.Config
	}{
		{
			name:       "codex one-shot",
			cliType:    "codex",
			cliAdapter: adapter.CodexAdapter{},
			cfg: config.Config{Agent: config.AgentConfig{
				CodexCli: config.CodexCliConfig{Command: "codex"},
			}},
		},
		{
			name:       "codex app-server fallback (nil adapter)",
			cliType:    "codex",
			cliAdapter: nil,
			cfg: config.Config{Agent: config.AgentConfig{
				CodexCli: config.CodexCliConfig{Command: "codex"},
			}},
		},
		{
			name:       "qwen one-shot",
			cliType:    "qwen",
			cliAdapter: adapter.QwenAdapter{},
			cfg: config.Config{Agent: config.AgentConfig{
				QwenCli: config.QwenCliConfig{Command: "qwen"},
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := setupDispatchDB(t)
			ws := createGitEnvTestWorkspace(t, q, tc.cliType+"-git-env-test", tc.cliType)
			gotIDs := stubGitRemoteEnv(t, "GIT_SSH_COMMAND=ssh -F /tmp/gitcfg")
			cfg := tc.cfg
			s := &WorkspaceSession{
				workspaceID: ws.ID,
				q:           q,
				cliAdapter:  tc.cliAdapter,
				cfg:         &cfg,
			}

			_, _, env, err := s.buildOneShotExec(context.Background(), ws.Path)
			if err != nil {
				t.Fatalf("buildOneShotExec: %v", err)
			}
			if got := envLastValue(env, "GIT_SSH_COMMAND"); got != "ssh -F /tmp/gitcfg" {
				t.Fatalf("GIT_SSH_COMMAND = %q, want appended git env; env=%v", got, env)
			}
			if !slices.Contains(*gotIDs, ws.ID) {
				t.Fatalf("GitRemoteEnvFunc called with %v, want workspaceID %d", *gotIDs, ws.ID)
			}
		})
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
