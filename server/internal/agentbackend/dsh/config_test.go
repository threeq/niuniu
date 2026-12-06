package dsh

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
)

func testProvider(id int64) sceneenv.DSHProvider {
	return sceneenv.DSHProvider{
		ID:            id,
		DisplayName:   "主账号",
		API:           sceneenv.DSHAPIAnthropicMessages,
		BaseURL:       "https://x",
		ModelID:       "glm-5.1",
		ModelName:     "GLM-5.1",
		ContextWindow: 128000,
		MaxTokens:     8192,
	}
}

func TestGenerateHomeOmitsKeys(t *testing.T) {
	dir := t.TempDir()
	paths, err := GenerateHome(HomeOptions{
		WorkspaceID: 7,
		BaseDir:     dir,
		BridgePath:  "/b",
		Providers:   []sceneenv.DSHProvider{testProvider(12)},
		Fallback:    []string{"niuniu-p12"},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(paths.PatchFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-") {
		t.Fatalf("patch.yml leaked a key: %s", raw)
	}
	if !strings.Contains(string(raw), "apiKeyEnv: NIUNIU_DSH_KEY_P12") {
		t.Fatalf("missing apiKeyEnv: %s", raw)
	}
	if !strings.Contains(string(raw), "api: anthropic-messages") {
		t.Fatalf("missing api protocol: %s", raw)
	}
	// The file must be a DSH patch layer (array of {id, config} entries), and
	// the fallback chain is env-only: llm-pi-ai has no `fallback` config field.
	if !strings.Contains(string(raw), "- id: llm-pi-ai") || !strings.Contains(string(raw), "config:") {
		t.Fatalf("not a DSH patch layer: %s", raw)
	}
	if strings.Contains(string(raw), "fallback:") {
		t.Fatalf("fallback chain must not be written into the patch: %s", raw)
	}

	// The key is available to the child process only through Env, and the
	// secret value itself must not appear in the patch.
	env := strings.Join(paths.Env(map[int64]string{12: "sk-secret-value"}), "\n")
	if !strings.Contains(env, "NIUNIU_DSH_KEY_P12=sk-secret-value") {
		t.Fatalf("missing key env: %s", env)
	}
	if strings.Contains(string(raw), "sk-secret-value") {
		t.Fatalf("secret leaked into patch: %s", raw)
	}
}

func TestGenerateHomeLayoutAndIsolation(t *testing.T) {
	dir := t.TempDir()
	a, err := GenerateHome(HomeOptions{
		WorkspaceID: 101,
		BaseDir:     dir,
		Providers:   []sceneenv.DSHProvider{testProvider(1), testProvider(2)},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := GenerateHome(HomeOptions{
		WorkspaceID: 102,
		BaseDir:     dir,
		Providers:   []sceneenv.DSHProvider{testProvider(1)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.Home == b.Home || a.State == b.State || a.PatchFile == b.PatchFile {
		t.Fatalf("workspaces must not share a DSH home: %+v vs %+v", a, b)
	}
	if want := filepath.Join(a.Home, "cordis.patch.yml"); a.PatchFile != want {
		t.Fatalf("provider patch = %s, want the DSH home-level layer %s", a.PatchFile, want)
	}
	for _, p := range []string{
		filepath.Join(a.Home, "profiles", "acp"),
		filepath.Join(a.Home, "storages"),
		a.State,
		a.BridgeDir,
		a.PatchFile,
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing generated path %s: %v", p, err)
		}
	}

	env := strings.Join(a.Env(map[int64]string{1: "sk-1", 2: "sk-2", 99: "sk-99"}), "\n")
	for _, want := range []string{
		"DSH_HOME=" + a.Home,
		"NIUNIU_DSH_STATE=" + a.State,
		"NIUNIU_DSH_BRIDGE=" + a.BridgeDir,
		"NIUNIU_DSH_KEY_P1=sk-1",
		"NIUNIU_DSH_KEY_P2=sk-2",
		`NIUNIU_DSH_FALLBACK_CHAIN=[{"providerId":"niuniu-p1","modelId":"glm-5.1"},{"providerId":"niuniu-p2","modelId":"glm-5.1"}]`,
	} {
		if !strings.Contains(env, want) {
			t.Errorf("env missing %q in:\n%s", want, env)
		}
	}
	if strings.Contains(env, "NIUNIU_DSH_KEY_P99") {
		t.Errorf("env must only include providers present in this home:\n%s", env)
	}
}

func nativeDeepSeekProvider() sceneenv.DSHProvider {
	p := testProvider(23)
	p.Route = sceneenv.DSHDeepSeekOfficialRoute
	p.Native = true
	p.OfficialDeepSeek = true
	p.API = sceneenv.DSHAPIAnthropicMessages
	p.BaseURL = "https://api.deepseek.com/anthropic"
	p.ModelID = "deepseek-v4-flash[1m]"
	p.ModelName = "deepseek-v4-flash[1m]"
	p.ContextWindow = sceneenv.DSHDeepSeekContextWindow
	p.MaxTokens = 0
	p.InputModalities = []string{"text", "image"}
	return p
}

// TestGenerateHomeNativeDeepSeek covers the native llm-deepseek route: one
// DeepSeek patch entry, no pi-ai twin for the same provider, and the model
// entry that opts into DSH's prefix-preserving prompt/tool updates.
func TestGenerateHomeNativeDeepSeek(t *testing.T) {
	paths, err := GenerateHome(HomeOptions{
		WorkspaceID: 7,
		BaseDir:     t.TempDir(),
		BridgePath:  "/b",
		Providers:   []sceneenv.DSHProvider{nativeDeepSeekProvider()},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(paths.PatchFile)
	if err != nil {
		t.Fatal(err)
	}
	patch := string(raw)
	for _, want := range []string{
		"- id: llm-deepseek",
		"name: '@deepseek-ai/dsh-llm-deepseek-api-key'",
		"apiKeyEnv: NIUNIU_DSH_KEY_P23",
		"baseURL: https://api.deepseek.com/anthropic",
		"id: deepseek-v4-flash[1m]",
		"systemPromptUpdate: in-history",
		"toolUpdate: addition-only",
		"- id: acp",
		"provider: deepseek-official",
	} {
		if !strings.Contains(patch, want) {
			t.Errorf("native patch missing %q:\n%s", want, patch)
		}
	}
	if strings.Contains(patch, "llm-pi-ai") {
		t.Errorf("a lone native provider must not also register a pi-ai route:\n%s", patch)
	}
	if strings.Contains(patch, "sk-") {
		t.Errorf("patch leaked a key: %s", patch)
	}
}

func TestGenerateHomeSettingsNative(t *testing.T) {
	maxSwitches := 0
	paths, err := GenerateHome(HomeOptions{
		WorkspaceID: 7,
		BaseDir:     t.TempDir(),
		BridgePath:  "/b",
		Providers:   []sceneenv.DSHProvider{nativeDeepSeekProvider()},
		Settings: Settings{
			Thinking:        "disabled",
			ReasoningEffort: "high",
			MaxOutputTokens: 12345,
			VisionOverride:  "off",
			MaxSwitches:     &maxSwitches,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(paths.PatchFile)
	if err != nil {
		t.Fatal(err)
	}
	patch := string(raw)
	for _, want := range []string{
		"thinking: disabled",
		`reasoningEffort: "off"`,
		"maxTokens: 12345",
	} {
		if !strings.Contains(patch, want) {
			t.Errorf("native settings patch missing %q:\n%s", want, patch)
		}
	}
	if strings.Contains(patch, "image") {
		t.Errorf("vision override off must drop image input:\n%s", patch)
	}
	env := strings.Join(paths.Env(nil), "\n")
	if !strings.Contains(env, "NIUNIU_DSH_MAX_SWITCHES=0") {
		t.Errorf("max switches not injected:\n%s", env)
	}
}

func TestGenerateHomeSettingsPiAI(t *testing.T) {
	deny := false
	p := testProvider(12)
	p.Reasoning = true
	p.DefaultReasoning = "high"
	p.API = sceneenv.DSHAPIOpenAICompletions
	p.InputModalities = []string{"text", "image"}
	p.ThinkingFormat = "deepseek"
	p.SupportsStore = &deny
	p.SupportsReasoningEffort = &deny
	p.RequiresReasoningContent = true

	paths, err := GenerateHome(HomeOptions{
		WorkspaceID: 7,
		BaseDir:     t.TempDir(),
		BridgePath:  "/b",
		Providers:   []sceneenv.DSHProvider{p},
		Settings: Settings{
			ReasoningOverride: "off",
			VisionOverride:    "off",
			ThinkingFormat:    "qwen",
			MaxOutputTokens:   32768,
			CompactThreshold:  0.65,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(paths.PatchFile)
	if err != nil {
		t.Fatal(err)
	}
	patch := string(raw)
	for _, want := range []string{
		"maxTokens: 32768",
		`reasoning: "off"`,
		"thinkingFormat: qwen",
		"supportsStore: false",
		"requiresReasoningContentOnAssistantMessages: true",
		"- id: compaction-basic",
		"thresholdRatio: 0.65",
	} {
		if !strings.Contains(patch, want) {
			t.Errorf("pi-ai settings patch missing %q:\n%s", want, patch)
		}
	}
	if strings.Contains(patch, "image") {
		t.Errorf("vision override off must drop image input:\n%s", patch)
	}
}

func TestGenerateHomeFailureDoesNotStart(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		opts HomeOptions
	}{
		{
			name: "no providers",
			opts: HomeOptions{WorkspaceID: 7, BaseDir: dir},
		},
		{
			name: "unknown fallback member",
			opts: HomeOptions{
				WorkspaceID: 7,
				BaseDir:     dir,
				Providers:   []sceneenv.DSHProvider{testProvider(12)},
				Fallback:    []string{"niuniu-p99"},
			},
		},
		{
			name: "provider without base url",
			opts: HomeOptions{
				WorkspaceID: 7,
				BaseDir:     dir,
				Providers: []sceneenv.DSHProvider{{
					ID: 12, API: sceneenv.DSHAPIAnthropicMessages, ModelID: "glm-5.1",
				}},
			},
		},
		{
			name: "invalid workspace id",
			opts: HomeOptions{WorkspaceID: 0, BaseDir: dir, Providers: []sceneenv.DSHProvider{testProvider(12)}},
		},
		{
			name: "empty base dir",
			opts: HomeOptions{WorkspaceID: 7, Providers: []sceneenv.DSHProvider{testProvider(12)}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			paths, err := GenerateHome(c.opts)
			if err == nil {
				t.Fatalf("expected generation to fail, got paths %+v", paths)
			}
			if !reflect.DeepEqual(paths, HomePaths{}) {
				t.Fatalf("failed generation must return zero paths, got %+v", paths)
			}
			// No partial home may be left behind for the caller to start.
			if _, statErr := os.Stat(filepath.Join(dir, "dsh", "7")); statErr == nil {
				t.Fatalf("failed generation created a home directory: %v", statErr)
			}
		})
	}
}
