package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

func setupGoalSuggestTest(t *testing.T) (*api.SessionHandler, *gin.Engine, *store.Queries, context.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	ctx := context.Background()
	svc := service.NewSessionService(q, db, nil, t.TempDir(), nil, nil)
	h := api.NewSessionHandler(svc)
	h.Q = q
	r := gin.New()
	r.POST("/sessions/:id/suggest-goal-condition", h.SuggestGoalCondition)
	return h, r, q, ctx
}

func clearGoalSuggestHostEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_MODEL",
		"OPENAI_BASE_URL", "OPENAI_API_KEY", "OPENAI_MODEL",
		"NIUNIU_MODEL", "NIUNIU_AGENT_PROVIDER",
	} {
		prev, ok := os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
		t.Cleanup(func() {
			if ok {
				_ = os.Setenv(key, prev)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}
	prev := agentproxy.OneShotProviderEnvFunc
	agentproxy.OneShotProviderEnvFunc = nil
	t.Cleanup(func() { agentproxy.OneShotProviderEnvFunc = prev })
}

func configureGoalSuggestAgentBinary(t *testing.T, bin string) {
	t.Helper()
	prevAvailable := agentproxy.SetNiuniuAgentAvailableForTest(true)
	prevBinary := agentproxy.NiuniuAgentBinary()
	agentproxy.SetNiuniuAgentConfiguredCommand(bin)
	t.Cleanup(func() {
		agentproxy.SetNiuniuAgentConfiguredCommand(prevBinary)
		agentproxy.SetNiuniuAgentAvailableForTest(prevAvailable)
	})
}

func createGoalSuggestSession(t *testing.T, q *store.Queries, ctx context.Context, cliType string) store.Session {
	t.Helper()
	proj, err := q.CreateProject(ctx, store.CreateProjectParams{
		Name: fmt.Sprintf("goal-suggest-project-%d", time.Now().UnixNano()), OwnerType: "user", OwnerID: 1,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	sess, err := q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType: "user",
		OwnerID:   1,
		Kind:      "agent",
		ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true},
		Title:     "Goal suggest session",
		Path:      t.TempDir(),
		Status:    "queued",
		Source:    "user",
		CliType:   cliType,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return sess
}

func createGoalSuggestProvider(t *testing.T, q *store.Queries, ctx context.Context, baseURLs, apiKey, model, codexModel string) store.EnvProvider {
	t.Helper()
	p, err := q.CreateEnvProvider(ctx, store.CreateEnvProviderParams{
		Name:       "goal-suggest-provider",
		Platform:   "test",
		BaseUrls:   baseURLs,
		ApiKey:     apiKey,
		Model:      model,
		CodexModel: codexModel,
		Enabled:    1,
		OwnerType:  "user",
		OwnerID:    1,
	})
	if err != nil {
		t.Fatalf("CreateEnvProvider: %v", err)
	}
	return p
}

func bindGoalSuggestProvider(t *testing.T, q *store.Queries, ctx context.Context, sessionID, providerID int64) {
	t.Helper()
	if err := q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{
		EnvProviderID: sql.NullInt64{Int64: providerID, Valid: true},
		ID:            sessionID,
	}); err != nil {
		t.Fatalf("SetSessionEnvProvider: %v", err)
	}
}

func postGoalSuggest(t *testing.T, r *gin.Engine, sessionID int64) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/sessions/"+itoaForTest(sessionID)+"/suggest-goal-condition", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func itoaForTest(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func readGoalSuggestEnvFile(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}

func TestSuggestGoalCondition_HandlerUsesSessionProviderEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell stub for the niuniu-agent binary")
	}
	_, r, q, ctx := setupGoalSuggestTest(t)
	clearGoalSuggestHostEnv(t)

	_, err := q.CreateEnvAccount(ctx, store.CreateEnvAccountParams{
		Name:      "GoalSuggestAcc",
		Platform:  "test",
		ApiKey:    "sk-resolved-secret",
		OwnerType: "user",
		OwnerID:   1,
	})
	if err != nil {
		t.Fatalf("CreateEnvAccount: %v", err)
	}
	provider := createGoalSuggestProvider(t, q, ctx,
		`{"anthropic":"https://anthropic.provider.example","openai":"https://openai.provider.example/v1","codex":"https://codex.provider.example/v1"}`,
		"${ACCOUNT:GoalSuggestAcc}", "anthropic-model", "codex-model[1m]")

	stubDir := t.TempDir()
	bin := filepath.Join(stubDir, "niuniu-agent")
	script := "#!/bin/sh\ncat >/dev/null\nenv > \"$NIUNIU_TEST_ENV_DUMP\"\nprintf '%s' '{\"suggestion\":\"Provider-backed suggestion\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	configureGoalSuggestAgentBinary(t, bin)

	t.Run("anthropic provider session", func(t *testing.T) {
		sess := createGoalSuggestSession(t, q, ctx, "claude")
		bindGoalSuggestProvider(t, q, ctx, sess.ID, provider.ID)
		envDump := filepath.Join(t.TempDir(), "env.txt")
		t.Setenv("NIUNIU_TEST_ENV_DUMP", envDump)

		w := postGoalSuggest(t, r, sess.ID)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		var resp struct {
			Suggestion string `json:"suggestion"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.Suggestion != "Provider-backed suggestion" {
			t.Fatalf("suggestion = %q", resp.Suggestion)
		}
		env := readGoalSuggestEnvFile(t, envDump)
		want := map[string]string{
			"ANTHROPIC_BASE_URL":    "https://anthropic.provider.example",
			"ANTHROPIC_AUTH_TOKEN":  "sk-resolved-secret",
			"ANTHROPIC_MODEL":       "anthropic-model",
			"NIUNIU_AGENT_PROVIDER": "anthropic",
		}
		for k, v := range want {
			if env[k] != v {
				t.Errorf("child env %s = %q, want %q", k, env[k], v)
			}
		}
	})

	t.Run("openai provider session", func(t *testing.T) {
		sess := createGoalSuggestSession(t, q, ctx, "codex")
		bindGoalSuggestProvider(t, q, ctx, sess.ID, provider.ID)
		envDump := filepath.Join(t.TempDir(), "env.txt")
		t.Setenv("NIUNIU_TEST_ENV_DUMP", envDump)

		w := postGoalSuggest(t, r, sess.ID)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		env := readGoalSuggestEnvFile(t, envDump)
		want := map[string]string{
			"OPENAI_BASE_URL":       "https://codex.provider.example/v1",
			"OPENAI_API_KEY":        "sk-resolved-secret",
			"OPENAI_MODEL":          "codex-model",
			"NIUNIU_AGENT_PROVIDER": "openai",
		}
		for k, v := range want {
			if env[k] != v {
				t.Errorf("child env %s = %q, want %q", k, env[k], v)
			}
		}
		if _, ok := env["NIUNIU_MODEL"]; ok {
			t.Errorf("NIUNIU_MODEL must be stripped before spawning niuniu-agent")
		}
	})
}

func TestSuggestGoalCondition_HandlerNoConfigFriendlyError(t *testing.T) {
	_, r, q, ctx := setupGoalSuggestTest(t)
	clearGoalSuggestHostEnv(t)
	// Ensure LookPath succeeds; validation must reject before executing it.
	configureGoalSuggestAgentBinary(t, os.Args[0])

	sess := createGoalSuggestSession(t, q, ctx, "claude")
	w := postGoalSuggest(t, r, sess.ID)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422, body = %s", w.Code, w.Body.String())
	}
	var resp api.ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if resp.Error.Code != "GOAL_SUGGEST_NOT_CONFIGURED" {
		t.Fatalf("error code = %q, want GOAL_SUGGEST_NOT_CONFIGURED", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, "Settings → Subscription Platform") {
		t.Errorf("error message should include actionable settings hint: %q", resp.Error.Message)
	}
	if strings.Contains(resp.Error.Message, "exit status") || strings.Contains(resp.Error.Message, "niuniu-agent subprocess") {
		t.Errorf("error message leaked raw CLI output: %q", resp.Error.Message)
	}
}

func TestSuggestGoalCondition_HandlerOneShotFailureReturnsSafeError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell stub for the niuniu-agent binary")
	}
	_, r, q, ctx := setupGoalSuggestTest(t)
	clearGoalSuggestHostEnv(t)

	provider := createGoalSuggestProvider(t, q, ctx,
		`{"anthropic":"https://anthropic.provider.example"}`,
		"sk-provider-secret", "anthropic-model", "")
	sess := createGoalSuggestSession(t, q, ctx, "claude")
	bindGoalSuggestProvider(t, q, ctx, sess.ID, provider.ID)

	bin := filepath.Join(t.TempDir(), "niuniu-agent")
	script := "#!/bin/sh\ncat >/dev/null\necho 'niuniu-agent subprocess: exit status 1: internal stack trace sk-provider-secret' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	configureGoalSuggestAgentBinary(t, bin)

	w := postGoalSuggest(t, r, sess.ID)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502, body = %s", w.Code, w.Body.String())
	}
	var resp api.ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if resp.Error.Code != "GOAL_SUGGEST_FAILED" {
		t.Fatalf("error code = %q, want GOAL_SUGGEST_FAILED", resp.Error.Code)
	}
	body := w.Body.String()
	for _, leak := range []string{"internal stack trace", "sk-provider-secret", "niuniu-agent subprocess", "exit status"} {
		if strings.Contains(body, leak) {
			t.Errorf("error response leaked %q: %s", leak, body)
		}
	}
}
