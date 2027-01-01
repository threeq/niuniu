package agentproxy

import (
	"errors"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
)

// ErrOneShotNotConfigured signals that a niuniu-agent one-shot call has no
// usable model/provider configuration in its effective environment. Callers
// surface an actionable configuration hint instead of spawning the CLI.
var ErrOneShotNotConfigured = errors.New(
	"no model provider configured for AI suggestion; configure and bind a model provider in Settings → Subscription Platform",
)

type niuniuAgentEnvPair struct {
	Key   string
	Value string
}

// niuniuAgentProviderEnv adapts resolved session/provider env entries into the
// KEY=VALUE slice niuniu-agent expects. It is shared by the interactive ACP
// env builder and the one-shot path so both speak the same provider contract:
//   - NIUNIU_* control keys are stripped except agent tuning keys;
//   - an OpenAI-protocol provider (OPENAI_BASE_URL) selects
//     NIUNIU_AGENT_PROVIDER=openai; an Anthropic provider is pinned explicitly;
//   - NIUNIU_MODEL / OPENAI_MODEL feed the active family's *_MODEL key, with
//     Claude-style "[...]" tier suffixes stripped.
func niuniuAgentProviderEnv(pairs []niuniuAgentEnvPair) []string {
	var envSlice []string
	var niuniuModel, openaiModel string
	var openaiEndpoint, anthropicEndpoint bool
	for _, e := range pairs {
		if strings.HasPrefix(e.Key, "NIUNIU_") {
			if e.Key == "NIUNIU_MODEL" && e.Value != "" {
				niuniuModel = e.Value
			}
			switch e.Key {
			case "NIUNIU_AGENT_THINKING", "NIUNIU_AGENT_SEARCH",
				"NIUNIU_AGENT_MODEL_HIGH", "NIUNIU_AGENT_MODEL_FAST":
				if e.Value != "" {
					envSlice = append(envSlice, e.Key+"="+e.Value)
				}
			}
			continue
		}
		switch e.Key {
		case "OPENAI_BASE_URL":
			if e.Value != "" {
				openaiEndpoint = true
			}
		case "ANTHROPIC_BASE_URL":
			if e.Value != "" {
				anthropicEndpoint = true
			}
		case "OPENAI_MODEL":
			if openaiModel == "" {
				openaiModel = e.Value
			}
		}
		envSlice = append(envSlice, e.Key+"="+e.Value)
	}
	if openaiEndpoint {
		envSlice = append(envSlice, "NIUNIU_AGENT_PROVIDER=openai")
	} else if anthropicEndpoint {
		envSlice = append(envSlice, "NIUNIU_AGENT_PROVIDER=anthropic")
	}
	model := niuniuModel
	if model == "" {
		model = openaiModel
	}
	if model != "" {
		if i := strings.IndexByte(model, '['); i > 0 {
			model = model[:i]
		}
		if openaiEndpoint {
			envSlice = append(envSlice, "OPENAI_MODEL="+model)
		} else {
			envSlice = append(envSlice, "ANTHROPIC_MODEL="+model)
		}
	}
	return envSlice
}

// niuniuAgentProviderEnvFromEntries adapts KEY=VALUE entries (e.g. a global
// one-shot preset or caller-resolved session env) for niuniu-agent.
func niuniuAgentProviderEnvFromEntries(entries []string) []string {
	pairs := make([]niuniuAgentEnvPair, 0, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		pairs = append(pairs, niuniuAgentEnvPair{Key: key, Value: value})
	}
	return niuniuAgentProviderEnv(pairs)
}

// validateNiuniuAgentOneShotConfig checks the effective subprocess env for the
// model/auth keys niuniu-agent's LoadConfig requires. Failing here avoids
// spawning a CLI that can only exit with "no model configured".
func validateNiuniuAgentOneShotConfig(env []string) error {
	values := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		values[key] = value
	}
	provider := strings.ToLower(strings.TrimSpace(values["NIUNIU_AGENT_PROVIDER"]))
	if provider == "" {
		provider = "anthropic"
	}
	switch provider {
	case "anthropic":
		if strings.TrimSpace(values["ANTHROPIC_MODEL"]) == "" {
			return fmt.Errorf("%w: missing ANTHROPIC_MODEL", ErrOneShotNotConfigured)
		}
		if !hasUsableOneShotCredential(values["ANTHROPIC_AUTH_TOKEN"]) && !hasUsableOneShotCredential(values["ANTHROPIC_API_KEY"]) {
			return fmt.Errorf("%w: missing Anthropic credentials", ErrOneShotNotConfigured)
		}
		return nil
	case "openai":
		if strings.TrimSpace(values["OPENAI_MODEL"]) == "" {
			return fmt.Errorf("%w: missing OPENAI_MODEL", ErrOneShotNotConfigured)
		}
		if !hasUsableOneShotCredential(values["OPENAI_API_KEY"]) {
			return fmt.Errorf("%w: missing OPENAI_API_KEY", ErrOneShotNotConfigured)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown provider %q", ErrOneShotNotConfigured, provider)
	}
}

func hasUsableOneShotCredential(value string) bool {
	v := strings.TrimSpace(value)
	return v != "" && !strings.HasPrefix(v, sceneenv.AccountRefPrefix)
}
