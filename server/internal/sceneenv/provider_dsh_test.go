package sceneenv

import (
	"testing"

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
