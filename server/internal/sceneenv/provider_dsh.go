// DSH provider expansion: turns an env_providers row into one llm-pi-ai
// provider entry for DeepSeek Harness.
//
// DSH speaks a wire protocol per provider ("anthropic-messages",
// "openai-responses", "openai-completions"), while env_providers stores a
// base_url per niuniu protocol key ("anthropic", "openai", "codex"). The two
// are different namespaces, so this file owns the mapping. A provider that has
// no base_url for a protocol cannot participate in a chain for that protocol —
// cross-protocol fallback would send a request to an endpoint that does not
// speak the model's protocol, so those members are filtered out.
package sceneenv

import (
	"fmt"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// DSH llm-pi-ai API protocol values.
const (
	DSHAPIAnthropicMessages = "anthropic-messages"
	DSHAPIOpenAIResponses   = "openai-responses"
	DSHAPIOpenAICompletions = "openai-completions"
)

// Conservative defaults for model metadata the model library may not have yet
// (design §5.4: legacy rows fall back to safe defaults). DSH requires both
// fields for a custom provider model entry.
const (
	DSHDefaultContextWindow int64 = 128000
	DSHDefaultMaxTokens     int64 = 8192
)

// DSHProvider is one provider entry in the generated DSH patch.yml. It carries
// no credential: the API key is injected separately as the NIUNIU_DSH_KEY_P<ID>
// process environment variable so it never reaches YAML, logs or prompts.
type DSHProvider struct {
	ID            int64  `json:"id"`
	DisplayName   string `json:"display_name"`
	API           string `json:"api"`
	BaseURL       string `json:"base_url"`
	ModelID       string `json:"model_id"`
	ModelName     string `json:"model_name"`
	ContextWindow int64  `json:"context_window"`
	MaxTokens     int64  `json:"max_tokens"`
}

// DSHProviderName is the stable key DSH uses to identify a niuniu provider.
func DSHProviderName(id int64) string {
	return fmt.Sprintf("niuniu-p%d", id)
}

// DSHProtocolForCLI maps a niuniu CLI type to the DSH wire protocol its models
// are spoken with. Mirrors ProtocolForCLI's anthropic/openai split, with codex
// mapped to the Responses API.
func DSHProtocolForCLI(cliType string) string {
	switch cliType {
	case "", CLIClaude, CLINiuniu:
		return DSHAPIAnthropicMessages
	case CLICodex:
		return DSHAPIOpenAIResponses
	default:
		return DSHAPIOpenAICompletions
	}
}

// ExpandDSHProvider expands the provider's preferred endpoint into a DSH
// provider entry. The protocol is derived from the provider's configured
// base_urls (anthropic first, then openai, then the codex-specific endpoint)
// because DSH itself has no cli_type of its own to inherit. When the provider
// serves no known protocol, the zero DSHProvider is returned (BaseURL == "");
// callers must treat that as "not usable for DSH" instead of generating an
// invalid entry.
//
// accounts is part of the expansion contract for symmetry with future
// per-account metadata, but keys are deliberately NOT copied into the returned
// value — they travel only through HomePaths.Env.
func ExpandDSHProvider(p store.EnvProvider, accounts []store.EnvAccount) DSHProvider {
	_ = accounts
	dp, _ := ExpandDSHProviderForProtocol(p, DSHProtocolForProvider(p))
	return dp
}

// ExpandDSHProviderForProtocol expands a provider for an explicit DSH protocol.
// ok=false means the provider has no base_url for that protocol (cross-protocol
// member) or lacks a model id, so it must be filtered out of the chain.
func ExpandDSHProviderForProtocol(p store.EnvProvider, protocol string) (DSHProvider, bool) {
	key, ok := dshProtocolKey(protocol)
	if !ok {
		return DSHProvider{}, false
	}
	urls := decodeBaseURLs(p.BaseUrls)
	baseURL := urls[key]
	// openai-responses prefers the codex-specific endpoint but may fall back to
	// the generic openai endpoint when the provider only declares that one.
	if baseURL == "" && protocol == DSHAPIOpenAIResponses {
		baseURL = urls[ProviderProtocolOpenAI]
	}
	if baseURL == "" || p.Model == "" {
		return DSHProvider{}, false
	}
	name := p.Name
	if name == "" {
		name = DSHProviderName(p.ID)
	}
	ctxWindow := p.ContextWindow
	if ctxWindow <= 0 {
		ctxWindow = DSHDefaultContextWindow
	}
	maxTokens := DSHDefaultMaxTokens
	return DSHProvider{
		ID:            p.ID,
		DisplayName:   name,
		API:           protocol,
		BaseURL:       baseURL,
		ModelID:       p.Model,
		ModelName:     p.Model,
		ContextWindow: ctxWindow,
		MaxTokens:     maxTokens,
	}, true
}

// DSHProtocolForProvider returns the protocol a provider should be expanded
// with when the caller has no explicit CLI hint: prefer an anthropic endpoint
// (the dominant subscription-platform shape), then generic OpenAI, then the
// codex-specific Responses endpoint. Returns "" when the provider serves none.
func DSHProtocolForProvider(p store.EnvProvider) string {
	urls := decodeBaseURLs(p.BaseUrls)
	switch {
	case urls[ProviderProtocolAnthropic] != "":
		return DSHAPIAnthropicMessages
	case urls[ProviderProtocolOpenAI] != "":
		return DSHAPIOpenAICompletions
	case urls["codex"] != "":
		return DSHAPIOpenAIResponses
	default:
		return ""
	}
}

// ExpandDSHProvidersForProtocol filters providers down to the ones that can
// serve protocol, expands them in input order, and returns the matching
// fallback-chain names. Cross-protocol members are skipped, which is exactly
// the rule that keeps a chain from blindly falling back to an incompatible
// endpoint.
func ExpandDSHProvidersForProtocol(providers []store.EnvProvider, protocol string) ([]DSHProvider, []string) {
	out := make([]DSHProvider, 0, len(providers))
	chain := make([]string, 0, len(providers))
	for _, p := range providers {
		dp, ok := ExpandDSHProviderForProtocol(p, protocol)
		if !ok {
			continue
		}
		out = append(out, dp)
		chain = append(chain, DSHProviderName(dp.ID))
	}
	return out, chain
}

// dshProtocolKey maps a DSH protocol to the env_providers base_urls key that
// stores its endpoint.
func dshProtocolKey(protocol string) (string, bool) {
	switch protocol {
	case DSHAPIAnthropicMessages:
		return ProviderProtocolAnthropic, true
	case DSHAPIOpenAIResponses:
		return "codex", true
	case DSHAPIOpenAICompletions:
		return ProviderProtocolOpenAI, true
	default:
		return "", false
	}
}
