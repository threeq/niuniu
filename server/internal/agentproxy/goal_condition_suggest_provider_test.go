package agentproxy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearOneShotModelEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_MODEL",
		"OPENAI_BASE_URL", "OPENAI_API_KEY", "OPENAI_MODEL",
		"NIUNIU_MODEL", "NIUNIU_AGENT_PROVIDER",
	} {
		unsetEnvForTest(t, key)
	}
}

func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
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

// configureSuggestStub points the niuniu-agent one-shot command at the test
// binary in stub mode and returns the path where the child dumps its env.
func configureSuggestStub(t *testing.T, stdout string, exit int) string {
	t.Helper()
	clearOneShotModelEnv(t)

	prevEnvFunc := OneShotProviderEnvFunc
	OneShotProviderEnvFunc = nil
	t.Cleanup(func() { OneShotProviderEnvFunc = prevEnvFunc })

	prevAvailable := SetNiuniuAgentAvailableForTest(true)
	prevBinary := NiuniuAgentBinary()
	SetNiuniuAgentConfiguredCommand(os.Args[0])
	t.Cleanup(func() {
		SetNiuniuAgentConfiguredCommand(prevBinary)
		SetNiuniuAgentAvailableForTest(prevAvailable)
	})

	envDump := filepath.Join(t.TempDir(), "env.json")
	t.Setenv(stubEnvVar, "1")
	t.Setenv(stubOutputEnvVar, filepath.Join(t.TempDir(), "argv.json"))
	t.Setenv(stubEnvDumpVar, envDump)
	t.Setenv(stubStdoutEnvVar, stdout)
	if exit > 0 {
		t.Setenv(stubExitEnvVar, string(rune('0'+exit)))
	}
	return envDump
}

func readStubEnvDump(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	var entries []string
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatalf("unmarshal env dump: %v", err)
	}
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}

func TestSuggestGoalConditionWithEnv_AnthropicProviderEnv(t *testing.T) {
	envDump := configureSuggestStub(t, `{"suggestion":"Anthropic goal"}`, 0)

	suggestion, err := SuggestGoalConditionWithEnv(context.Background(), "title", "desc", "", []string{
		"ANTHROPIC_BASE_URL=https://anthropic.provider.example",
		"ANTHROPIC_AUTH_TOKEN=sk-ant-provider",
		"ANTHROPIC_MODEL=claude-provider-model",
	})
	if err != nil {
		t.Fatalf("SuggestGoalConditionWithEnv: %v", err)
	}
	if suggestion != "Anthropic goal" {
		t.Fatalf("suggestion = %q, want Anthropic goal", suggestion)
	}
	got := readStubEnvDump(t, envDump)
	want := map[string]string{
		"ANTHROPIC_BASE_URL":    "https://anthropic.provider.example",
		"ANTHROPIC_AUTH_TOKEN":  "sk-ant-provider",
		"ANTHROPIC_MODEL":       "claude-provider-model",
		"NIUNIU_AGENT_PROVIDER": "anthropic",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("child env %s = %q, want %q", k, got[k], v)
		}
	}
}

func TestSuggestGoalConditionWithEnv_OpenAIProviderEnv(t *testing.T) {
	envDump := configureSuggestStub(t, `{"suggestion":"OpenAI goal"}`, 0)

	suggestion, err := SuggestGoalConditionWithEnv(context.Background(), "title", "desc", "", []string{
		"OPENAI_BASE_URL=https://openai.provider.example/v1",
		"OPENAI_API_KEY=sk-openai-provider",
		"OPENAI_MODEL=provider-model[1m]",
		"NIUNIU_MODEL=provider-model[1m]",
	})
	if err != nil {
		t.Fatalf("SuggestGoalConditionWithEnv: %v", err)
	}
	if suggestion != "OpenAI goal" {
		t.Fatalf("suggestion = %q, want OpenAI goal", suggestion)
	}
	got := readStubEnvDump(t, envDump)
	want := map[string]string{
		"OPENAI_BASE_URL":       "https://openai.provider.example/v1",
		"OPENAI_API_KEY":        "sk-openai-provider",
		"OPENAI_MODEL":          "provider-model",
		"NIUNIU_AGENT_PROVIDER": "openai",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("child env %s = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["NIUNIU_MODEL"]; ok {
		t.Errorf("NIUNIU_MODEL must not leak to niuniu-agent child env: %q", got["NIUNIU_MODEL"])
	}
}

func TestSuggestGoalConditionWithEnv_MissingConfigFriendlyError(t *testing.T) {
	envDump := configureSuggestStub(t, `{"suggestion":"should not spawn"}`, 0)

	_, err := SuggestGoalConditionWithEnv(context.Background(), "title", "desc", "", nil)
	if err == nil {
		t.Fatal("expected error when no model/provider config is available")
	}
	if !errors.Is(err, ErrOneShotNotConfigured) {
		t.Fatalf("error should wrap ErrOneShotNotConfigured, got: %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "Settings → Subscription Platform") {
		t.Errorf("error should include an actionable settings hint, got: %s", msg)
	}
	if strings.Contains(msg, "niuniu-agent subprocess") || strings.Contains(msg, "exit status") {
		t.Errorf("error should not expose raw CLI failure output, got: %s", msg)
	}
	if _, statErr := os.Stat(envDump); statErr == nil {
		t.Errorf("CLI must not be spawned when model config is missing")
	}
}

func TestSuggestGoalConditionWithEnv_MissingModelButHasCredsDoesNotSpawn(t *testing.T) {
	envDump := configureSuggestStub(t, `{"suggestion":"should not spawn"}`, 0)

	_, err := SuggestGoalConditionWithEnv(context.Background(), "title", "desc", "", []string{
		"ANTHROPIC_BASE_URL=https://anthropic.provider.example",
		"ANTHROPIC_AUTH_TOKEN=sk-ant-provider",
	})
	if !errors.Is(err, ErrOneShotNotConfigured) {
		t.Fatalf("expected ErrOneShotNotConfigured, got: %v", err)
	}
	if _, statErr := os.Stat(envDump); statErr == nil {
		t.Errorf("CLI must not be spawned when model is missing")
	}
}

func TestSuggestGoalConditionWithEnv_UnresolvedAccountRefDoesNotSpawn(t *testing.T) {
	envDump := configureSuggestStub(t, `{"suggestion":"should not spawn"}`, 0)

	_, err := SuggestGoalConditionWithEnv(context.Background(), "title", "desc", "", []string{
		"ANTHROPIC_BASE_URL=https://anthropic.provider.example",
		"ANTHROPIC_AUTH_TOKEN=${ACCOUNT:MissingAccount}",
		"ANTHROPIC_MODEL=claude-provider-model",
	})
	if !errors.Is(err, ErrOneShotNotConfigured) {
		t.Fatalf("expected ErrOneShotNotConfigured for unresolved account ref, got: %v", err)
	}
	if _, statErr := os.Stat(envDump); statErr == nil {
		t.Errorf("CLI must not be spawned when the provider credential is unresolved")
	}
}

func TestSuggestGoalConditionWithEnv_LegacyOneShotPresetStillWorks(t *testing.T) {
	envDump := configureSuggestStub(t, `{"suggestion":"Preset goal"}`, 0)
	OneShotProviderEnvFunc = func(context.Context) []string {
		return []string{
			"ANTHROPIC_BASE_URL=https://preset.provider.example",
			"ANTHROPIC_AUTH_TOKEN=preset-token",
			"ANTHROPIC_MODEL=preset-model",
		}
	}

	suggestion, err := SuggestGoalConditionWithEnv(context.Background(), "title", "desc", "", nil)
	if err != nil {
		t.Fatalf("legacy one-shot preset should still work: %v", err)
	}
	if suggestion != "Preset goal" {
		t.Fatalf("suggestion = %q, want Preset goal", suggestion)
	}
	got := readStubEnvDump(t, envDump)
	if got["ANTHROPIC_BASE_URL"] != "https://preset.provider.example" ||
		got["ANTHROPIC_AUTH_TOKEN"] != "preset-token" ||
		got["ANTHROPIC_MODEL"] != "preset-model" {
		t.Errorf("preset env not forwarded: %+v", got)
	}
}

func TestSuggestGoalConditionWithEnv_SessionEnvWinsOverPreset(t *testing.T) {
	envDump := configureSuggestStub(t, `{"suggestion":"Session goal"}`, 0)
	OneShotProviderEnvFunc = func(context.Context) []string {
		return []string{
			"ANTHROPIC_BASE_URL=https://preset.provider.example",
			"ANTHROPIC_AUTH_TOKEN=preset-token",
			"ANTHROPIC_MODEL=preset-model",
		}
	}

	_, err := SuggestGoalConditionWithEnv(context.Background(), "title", "desc", "", []string{
		"ANTHROPIC_BASE_URL=https://session.provider.example",
		"ANTHROPIC_AUTH_TOKEN=session-token",
		"ANTHROPIC_MODEL=session-model",
	})
	if err != nil {
		t.Fatalf("SuggestGoalConditionWithEnv: %v", err)
	}
	got := readStubEnvDump(t, envDump)
	if got["ANTHROPIC_BASE_URL"] != "https://session.provider.example" ||
		got["ANTHROPIC_AUTH_TOKEN"] != "session-token" ||
		got["ANTHROPIC_MODEL"] != "session-model" {
		t.Errorf("session env should override preset: %+v", got)
	}
}
