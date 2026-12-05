package sceneenv

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

func TestExpandDSHProviderProtocol(t *testing.T) {
	p := store.EnvProvider{
		ID:       12,
		Name:     "zhipu",
		BaseUrls: `{"anthropic":"https://x"}`,
		Model:    "glm-5.1",
	}
	got := ExpandDSHProvider(p, nil)
	if got.API != DSHAPIAnthropicMessages || got.BaseURL != "https://x" {
		t.Fatalf("got %+v", got)
	}
	if got.ID != 12 || got.ModelID != "glm-5.1" || got.DisplayName != "zhipu" {
		t.Fatalf("provider fields not carried: %+v", got)
	}
	if got.ContextWindow != DSHDefaultContextWindow || got.MaxTokens != DSHDefaultMaxTokens {
		t.Fatalf("expected conservative model defaults, got %+v", got)
	}
}

func TestExpandDSHProviderProtocolMappings(t *testing.T) {
	cases := []struct {
		cli  string
		want string
	}{
		{"claude", DSHAPIAnthropicMessages},
		{"niuniu", DSHAPIAnthropicMessages},
		{"", DSHAPIAnthropicMessages},
		{"codex", DSHAPIOpenAIResponses},
		{"qwen", DSHAPIOpenAICompletions},
		{"dsh", DSHAPIOpenAICompletions},
	}
	for _, c := range cases {
		if got := DSHProtocolForCLI(c.cli); got != c.want {
			t.Errorf("DSHProtocolForCLI(%q) = %q, want %q", c.cli, got, c.want)
		}
	}
}

func TestExpandDSHProviderCrossProtocolFiltered(t *testing.T) {
	anthropic := store.EnvProvider{
		ID: 1, Name: "anthropic", Model: "glm-5.1",
		BaseUrls: `{"anthropic":"https://a"}`,
	}
	openai := store.EnvProvider{
		ID: 2, Name: "openai", Model: "deepseek-chat",
		BaseUrls: `{"openai":"https://o"}`,
	}
	codexOnly := store.EnvProvider{
		ID: 3, Name: "codex", Model: "gpt-5",
		BaseUrls: `{"codex":"https://c"}`,
	}

	providers, chain := ExpandDSHProvidersForProtocol(
		[]store.EnvProvider{anthropic, openai, codexOnly},
		DSHAPIAnthropicMessages,
	)
	if len(providers) != 1 || providers[0].ID != 1 {
		t.Fatalf("anthropic chain = %+v", providers)
	}
	if len(chain) != 1 || chain[0] != "niuniu-p1" {
		t.Fatalf("chain = %v", chain)
	}

	// A provider without a base_url for the explicit protocol is not usable,
	// even though it serves a different protocol.
	if _, ok := ExpandDSHProviderForProtocol(openai, DSHAPIAnthropicMessages); ok {
		t.Fatal("openai-only provider must not expand for anthropic-messages")
	}
	// A codex-only provider is reachable through openai-responses.
	if dp, ok := ExpandDSHProviderForProtocol(codexOnly, DSHAPIOpenAIResponses); !ok || dp.BaseURL != "https://c" {
		t.Fatalf("codex-only provider should serve openai-responses: %+v ok=%v", dp, ok)
	}
}

func dshProvider(id, pos int64, name, baseURLs, apiKey string) store.EnvProvider {
	return store.EnvProvider{
		ID:            id,
		Name:          name,
		GroupName:     "智谱",
		GroupPosition: pos,
		BaseUrls:      baseURLs,
		ApiKey:        apiKey,
		Model:         "glm-5.1",
		Enabled:       1,
	}
}

func TestResolveDSHProvidersGroupChain(t *testing.T) {
	// DSH workspaces have no single protocol of their own: group selection must
	// accept anthropic-only members, then the chain is pinned to the primary's
	// protocol and cross-protocol members are dropped.
	healthyLow := dshProvider(13, 1, "智谱-1", `{"anthropic":"https://a1"}`, "${ACCOUNT:智谱-1}")
	cooling := dshProvider(14, 2, "智谱-2", `{"anthropic":"https://a2"}`, "${ACCOUNT:智谱-2}")
	cooling.CooldownUntil = sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true}
	crossProto := dshProvider(15, 2, "智谱-3", `{"openai":"https://o3"}`, "${ACCOUNT:智谱-3}")
	disabled := dshProvider(16, 0, "智谱-4", `{"anthropic":"https://a4"}`, "${ACCOUNT:智谱-4}")
	disabled.Enabled = 0
	healthyHigh := dshProvider(12, 3, "智谱-5", `{"anthropic":"https://a5"}`, "${ACCOUNT:智谱-5}")

	q := fakeQuerier{
		groupBinding: "智谱",
		cliType:      "dsh",
		providers:    []store.EnvProvider{healthyHigh, cooling, crossProto, disabled, healthyLow},
		accounts: []store.EnvAccount{
			{Name: "智谱-1", ApiKey: "sk-1"},
			{Name: "智谱-5", ApiKey: "sk-5"},
		},
	}
	snap, ok := ResolveDSHProviders(context.Background(), q, 7)
	if !ok {
		t.Fatal("expected a usable DSH snapshot")
	}
	if snap.Protocol != DSHAPIAnthropicMessages {
		t.Fatalf("protocol = %q", snap.Protocol)
	}
	if len(snap.Providers) != 2 || snap.Providers[0].ID != 13 || snap.Providers[1].ID != 12 {
		t.Fatalf("providers = %+v", snap.Providers)
	}
	if len(snap.Fallback) != 2 || snap.Fallback[0] != "niuniu-p13" || snap.Fallback[1] != "niuniu-p12" {
		t.Fatalf("fallback = %v", snap.Fallback)
	}
	if snap.Keys[13] != "sk-1" || snap.Keys[12] != "sk-5" {
		t.Fatalf("keys = %v", snap.Keys)
	}
	for _, id := range []int64{14, 15, 16} {
		if _, present := snap.Keys[id]; present {
			t.Errorf("provider %d must be filtered out", id)
		}
	}
}

func TestResolveDSHProvidersBoundPrimaryFirst(t *testing.T) {
	bound := dshProvider(20, 9, "绑定", `{"anthropic":"https://bound"}`, "sk-bound")
	earlier := dshProvider(21, 1, "组内更早", `{"anthropic":"https://early"}`, "sk-early")
	q := fakeQuerier{
		boundProvider: &bound,
		cliType:       "dsh",
		providers:     []store.EnvProvider{earlier, bound},
	}
	snap, ok := ResolveDSHProviders(context.Background(), q, 7)
	if !ok {
		t.Fatal("expected bound provider")
	}
	if len(snap.Providers) != 2 || snap.Providers[0].ID != 20 {
		t.Fatalf("explicitly bound provider must lead the chain: %+v", snap.Providers)
	}
	if snap.Keys[20] != "sk-bound" || snap.Keys[21] != "sk-early" {
		t.Fatalf("keys = %v", snap.Keys)
	}
}

func TestResolveDSHProvidersNoUsableMember(t *testing.T) {
	cooling := dshProvider(30, 1, "冷却", `{"anthropic":"https://a"}`, "sk")
	cooling.CooldownUntil = sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true}
	q := fakeQuerier{groupBinding: "智谱", cliType: "dsh", providers: []store.EnvProvider{cooling}}
	if _, ok := ResolveDSHProviders(context.Background(), q, 7); ok {
		t.Fatal("expected ok=false when every member is cooling down")
	}
}

func officialDeepSeekProvider(id, pos int64, name, key string) store.EnvProvider {
	p := dshProvider(id, pos, name, `{"anthropic":"https://api.deepseek.com/anthropic"}`, key)
	p.Model = "deepseek-v4-flash[1m]"
	p.ContextWindow = 0
	return p
}

// TestResolveDSHProvidersNativeDeepSeekPrimary pins the llm-deepseek mapping:
// the official primary takes deepseek-official, gets the native 1M window /
// native output default, and the fallback chain names that route.
func TestResolveDSHProvidersNativeDeepSeekPrimary(t *testing.T) {
	primary := officialDeepSeekProvider(31, 1, "DeepSeek 主账号", "sk-main")
	primary.GroupName = ""
	q := fakeQuerier{
		boundProvider: &primary,
		cliType:       "dsh",
		providers:     []store.EnvProvider{primary},
	}
	snap, ok := ResolveDSHProviders(context.Background(), q, 7)
	if !ok {
		t.Fatal("expected a usable snapshot")
	}
	if len(snap.Providers) != 1 {
		t.Fatalf("providers = %+v", snap.Providers)
	}
	p := snap.Providers[0]
	if p.Route != DSHDeepSeekOfficialRoute || !p.Native || !p.OfficialDeepSeek {
		t.Fatalf("official primary must use the native route: %+v", p)
	}
	if p.ContextWindow != DSHDeepSeekContextWindow {
		t.Fatalf("context window = %d, want native %d", p.ContextWindow, DSHDeepSeekContextWindow)
	}
	if p.MaxTokens != 0 {
		t.Fatalf("native provider must defer to the adapter's output default, got %d", p.MaxTokens)
	}
	if len(snap.Fallback) != 1 || snap.Fallback[0] != DSHDeepSeekOfficialRoute {
		t.Fatalf("fallback = %v", snap.Fallback)
	}
}

// A second official DeepSeek account cannot own deepseek-official (the adapter
// registers it once), so it stays a pi-ai fallback route.
func TestResolveDSHProvidersSecondOfficialStaysPiAI(t *testing.T) {
	primary := officialDeepSeekProvider(41, 1, "DeepSeek 主账号", "sk-main")
	backup := officialDeepSeekProvider(42, 2, "DeepSeek 备用", "sk-backup")
	q := fakeQuerier{
		boundProvider: &primary,
		cliType:       "dsh",
		providers:     []store.EnvProvider{primary, backup},
	}
	snap, ok := ResolveDSHProviders(context.Background(), q, 7)
	if !ok {
		t.Fatal("expected a usable snapshot")
	}
	if len(snap.Providers) != 2 {
		t.Fatalf("providers = %+v", snap.Providers)
	}
	if snap.Providers[0].Route != DSHDeepSeekOfficialRoute || !snap.Providers[0].Native {
		t.Fatalf("primary = %+v", snap.Providers[0])
	}
	if snap.Providers[1].Route != DSHProviderName(42) || snap.Providers[1].Native {
		t.Fatalf("backup must stay on pi-ai: %+v", snap.Providers[1])
	}
	want := []string{DSHDeepSeekOfficialRoute, DSHProviderName(42)}
	if len(snap.Fallback) != 2 || snap.Fallback[0] != want[0] || snap.Fallback[1] != want[1] {
		t.Fatalf("fallback = %v, want %v", snap.Fallback, want)
	}
}

func TestIsDeepSeekOfficialEndpoint(t *testing.T) {
	cases := map[string]bool{
		"https://api.deepseek.com/anthropic": true,
		"https://API.DEEPSEEK.COM":           true,
		"https://api.deepseek.com/v1":        true,
		"https://tokenhub.tencentmaas.com":   false,
		"https://api.deepseek.com.example":   false,
		"":                                   false,
	}
	for raw, want := range cases {
		if got := isDeepSeekOfficialEndpoint(raw); got != want {
			t.Errorf("isDeepSeekOfficialEndpoint(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestDSHCapabilityProfiles(t *testing.T) {
	cases := []struct {
		name           string
		platform       string
		baseURL        string
		protocol       string
		model          string
		wantReasoning  bool
		wantInput      string
		wantFormat     string
		wantStore      string
		wantRequiresRC bool
	}{
		{
			name: "zhipu anthropic", platform: "zhipu",
			baseURL: "https://open.bigmodel.cn/api/anthropic", protocol: DSHAPIAnthropicMessages,
			model: "GLM-5.3-Flash[1m]", wantReasoning: true, wantInput: "text",
		},
		{
			name: "tencent deepseek gateway", platform: "tencent",
			baseURL: "https://tokenhub.tencentmaas.com", protocol: DSHAPIOpenAICompletions,
			model: "deepseek/deepseek-flash", wantReasoning: true, wantInput: "text",
			wantFormat: "deepseek", wantStore: "false", wantRequiresRC: true,
		},
		{
			name: "volcengine deepseek gateway", platform: "hs-zyzy",
			baseURL: "https://ark.cn-beijing.volces.com/api/v3", protocol: DSHAPIOpenAICompletions,
			model: "deepseek-v4-1-flash-economy-261017", wantReasoning: true, wantInput: "text",
			wantFormat: "deepseek", wantStore: "false", wantRequiresRC: true,
		},
		{
			name: "kimi", platform: "moonshot",
			baseURL: "https://api.moonshot.cn/v1", protocol: DSHAPIOpenAICompletions,
			model: "kimi-k2.6", wantReasoning: true, wantInput: "text,image",
			wantFormat: "deepseek", wantStore: "false",
		},
		{
			name: "minimax", platform: "minimax",
			baseURL: "https://api.minimaxi.com/anthropic", protocol: DSHAPIAnthropicMessages,
			model: "MiniMax-M2.7", wantReasoning: true, wantInput: "text",
		},
		{
			name: "unknown gateway", platform: "custom",
			baseURL: "https://gateway.example/v1", protocol: DSHAPIOpenAICompletions,
			model: "my-model", wantReasoning: false, wantInput: "text",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := store.EnvProvider{
				ID: 1, Name: tc.name, Platform: tc.platform, Model: tc.model,
				BaseUrls: fmt.Sprintf(`{"%s":%q}`,
					map[string]string{DSHAPIAnthropicMessages: "anthropic", DSHAPIOpenAICompletions: "openai"}[tc.protocol],
					tc.baseURL),
			}
			dp, ok := ExpandDSHProviderForProtocol(p, tc.protocol)
			if !ok {
				t.Fatalf("expand failed")
			}
			if dp.Reasoning != tc.wantReasoning {
				t.Errorf("reasoning = %v, want %v", dp.Reasoning, tc.wantReasoning)
			}
			if got := strings.Join(dp.InputModalities, ","); got != tc.wantInput {
				t.Errorf("input = %q, want %q", got, tc.wantInput)
			}
			if dp.ThinkingFormat != tc.wantFormat {
				t.Errorf("thinkingFormat = %q, want %q", dp.ThinkingFormat, tc.wantFormat)
			}
			if tc.wantStore != "" {
				if dp.SupportsStore == nil || fmt.Sprint(*dp.SupportsStore) != tc.wantStore {
					t.Errorf("supportsStore = %v, want %s", dp.SupportsStore, tc.wantStore)
				}
			}
			if dp.RequiresReasoningContent != tc.wantRequiresRC {
				t.Errorf("requiresReasoningContent = %v, want %v", dp.RequiresReasoningContent, tc.wantRequiresRC)
			}
		})
	}
}
