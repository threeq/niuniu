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
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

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

	// DSHDeepSeekContextWindow is the official DeepSeek catalog window. The
	// native llm-deepseek adapter also defaults unlisted models to it.
	DSHDeepSeekContextWindow int64 = 1048576
)

// Native DeepSeek routes owned by the llm-deepseek adapter. A DSH process can
// register each route once, so only the first official DeepSeek member in the
// chain claims DSHDeepSeekOfficialRoute; other official members stay on
// llm-pi-ai so they remain available as fallback targets.
const (
	DSHDeepSeekOfficialRoute = "deepseek-official"
	DSHDeepSeekAccountRoute  = "deepseek-account"
)

// DSHProvider is one provider entry in the generated DSH patch (an llm-pi-ai
// route, or the native llm-deepseek route). It carries no credential: the API
// key is injected separately as the NIUNIU_DSH_KEY_P<ID> process environment
// variable so it never reaches YAML, logs or prompts.
type DSHProvider struct {
	ID int64 `json:"id"`
	// Route is the DSH provider route the session selects. It is
	// "niuniu-p<id>" for llm-pi-ai entries and "deepseek-official" for the
	// native llm-deepseek entry.
	Route string `json:"route"`
	// Native marks the one provider registered through llm-deepseek. Native
	// providers get DeepSeek's system-prompt/tool-update cache shaping and
	// native thinking effort; credentials still travel by env var.
	Native bool `json:"native,omitempty"`
	// OfficialDeepSeek records that this endpoint is the official DeepSeek
	// API. It is internal: ResolveDSHProviders uses it to assign the single
	// native route.
	OfficialDeepSeek bool `json:"-"`

	// Platform is the env_providers.platform value; the capability profile uses
	// it alongside the endpoint and model id.
	Platform string `json:"platform,omitempty"`
	// Capability profile for llm-pi-ai routes. The native llm-deepseek entry
	// brings its own DeepSeek defaults and ignores these.
	Reasoning                bool     `json:"reasoning,omitempty"`
	DefaultReasoning         string   `json:"default_reasoning,omitempty"`
	InputModalities          []string `json:"input_modalities,omitempty"`
	ThinkingFormat           string   `json:"thinking_format,omitempty"`
	SupportsStore            *bool    `json:"supports_store,omitempty"`
	SupportsReasoningEffort  *bool    `json:"supports_reasoning_effort,omitempty"`
	RequiresReasoningContent bool     `json:"requires_reasoning_content,omitempty"`

	DisplayName   string `json:"display_name"`
	API           string `json:"api"`
	BaseURL       string `json:"base_url"`
	ModelID       string `json:"model_id"`
	ModelName     string `json:"model_name"`
	ContextWindow int64  `json:"context_window"`
	MaxTokens     int64  `json:"max_tokens"`
}

// DSHProviderSnapshot is the provider set resolved for one DSH workspace:
// the expanded entries, the ordered fallback chain, and each provider's
// resolved API key (kept separate so it never lands in patch.yml).
type DSHProviderSnapshot struct {
	Protocol  string
	Providers []DSHProvider
	Fallback  []string
	Keys      map[int64]string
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
	official := protocol == DSHAPIAnthropicMessages && isDeepSeekOfficialEndpoint(baseURL)
	ctxWindow := p.ContextWindow
	if ctxWindow <= 0 {
		if official {
			ctxWindow = DSHDeepSeekContextWindow
		} else {
			ctxWindow = DSHDefaultContextWindow
		}
	}
	maxTokens := DSHDefaultMaxTokens
	if official {
		// The native adapter owns its 256k output default; a pi-ai-sized
		// 8192 cap here would silently shrink DeepSeek's output budget.
		maxTokens = 0
	}
	dp := DSHProvider{
		ID:               p.ID,
		Route:            DSHProviderName(p.ID),
		OfficialDeepSeek: official,
		Platform:         p.Platform,
		DisplayName:      name,
		API:              protocol,
		BaseURL:          baseURL,
		ModelID:          p.Model,
		ModelName:        p.Model,
		ContextWindow:    ctxWindow,
		MaxTokens:        maxTokens,
	}
	applyDSHCapabilityProfile(p, protocol, &dp)
	return dp, true
}

// isDeepSeekOfficialEndpoint reports whether baseURL points at DeepSeek's own
// API. Only the official endpoint gets the native llm-deepseek route; custom
// gateways keep the generic llm-pi-ai route even when they proxy DeepSeek.
func isDeepSeekOfficialEndpoint(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.deepseek.com")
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

// ResolveDSHProviders snapshots the workspace's provider binding for DSH.
//
// The primary comes from ActiveProvider (bound provider, or the group's best
// usable member). The protocol is derived from that primary, and the rest of
// its group is appended in manual order (group_position, then id) — but only
// enabled, non-cooldown members that serve the SAME protocol. This is the
// "no blind cross-protocol fallback" rule from the design. Keys are resolved
// from env_accounts (${ACCOUNT:<name>}) into the returned map; they are never
// placed on DSHProvider.
//
// ok=false means there is no usable provider to generate a home from; the
// caller must not start DSH.
func ResolveDSHProviders(ctx context.Context, q Querier, wsID int64) (DSHProviderSnapshot, bool) {
	primary, ok := ActiveProvider(ctx, q, wsID)
	if !ok {
		return DSHProviderSnapshot{}, false
	}
	protocol := DSHProtocolForProvider(primary)
	if protocol == "" {
		return DSHProviderSnapshot{}, false
	}

	accountParams, providerParams := ownerScopeParams(ctx, q, wsID)
	accounts, _ := q.ListEnvAccountsForOwners(ctx, accountParams)

	candidates := []store.EnvProvider{primary}
	if primary.GroupName != "" {
		all, err := q.ListEnvProvidersForOwners(ctx, providerParams)
		if err == nil {
			members := make([]store.EnvProvider, 0, len(all))
			for _, p := range all {
				if p.ID == primary.ID || p.GroupName != primary.GroupName {
					continue
				}
				members = append(members, p)
			}
			sort.SliceStable(members, func(i, j int) bool {
				if members[i].GroupPosition != members[j].GroupPosition {
					return members[i].GroupPosition < members[j].GroupPosition
				}
				return members[i].ID < members[j].ID
			})
			candidates = append(candidates, members...)
		}
	}

	now := time.Now()
	seen := make(map[int64]struct{}, len(candidates))
	snap := DSHProviderSnapshot{Protocol: protocol, Keys: map[int64]string{}}
	for _, p := range candidates {
		if _, dup := seen[p.ID]; dup {
			continue
		}
		seen[p.ID] = struct{}{}
		if !providerUsable(p, now) {
			continue // disabled or cooling down: not in the initial chain
		}
		dp, ok := ExpandDSHProviderForProtocol(p, protocol)
		if !ok {
			continue // cross-protocol member: never fall back across protocols
		}
		snap.Providers = append(snap.Providers, dp)
		snap.Fallback = append(snap.Fallback, DSHProviderName(dp.ID))
		if key := providerKey(p.ApiKey, accounts, false); key != "" {
			snap.Keys[dp.ID] = key
		}
	}
	if len(snap.Providers) == 0 {
		return DSHProviderSnapshot{}, false
	}
	// llm-deepseek owns exactly one deepseek-official route. Give it to the
	// first official member (the primary when it is official); other official
	// DeepSeek members remain llm-pi-ai routes so they stay usable in the
	// fallback chain.
	for i := range snap.Providers {
		if snap.Providers[i].OfficialDeepSeek {
			snap.Providers[i].Route = DSHDeepSeekOfficialRoute
			snap.Providers[i].Native = true
			break
		}
	}
	snap.Fallback = snap.Fallback[:0]
	for _, dp := range snap.Providers {
		snap.Fallback = append(snap.Fallback, dp.Route)
	}
	return snap, true
}

// providerServesCLIProtocol reports whether p can serve a workspace of the
// given CLI type. For DSH, any of the three wire protocols counts (the exact
// protocol is fixed later from the primary provider); every other CLI keeps
// the single protocol from ProtocolForCLI.
func providerServesCLIProtocol(p store.EnvProvider, cliType string) bool {
	if cliType == CLIDsh {
		urls := decodeBaseURLs(p.BaseUrls)
		return urls[ProviderProtocolAnthropic] != "" ||
			urls[ProviderProtocolOpenAI] != "" ||
			urls["codex"] != ""
	}
	return ProviderServesProtocol(p, ProtocolForCLI(cliType))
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
