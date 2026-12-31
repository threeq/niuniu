package service

import "encoding/json"

// EnvPlatformPreset describes one well-known subscription platform: its
// platform type value, the official Anthropic/OpenAI-compatible base URLs, the
// default model(s), and the default account/provider name. The same registry
// backs both the first-run seeds (env_provider/env_account.SeedDefaults) and
// the quick first-use onboarding flow, so the backend stays consistent with
// the frontend template list (server/web/src/lib/provider-presets.ts).
type EnvPlatformPreset struct {
	// ID is the provider platform type value (e.g. "deepseek", "openrouter").
	ID string
	// AccountName is the default account/provider name for the platform.
	AccountName string
	// Description is the default description for the seeded account/provider.
	Description string
	// PresetDescription is the description used by the raw env preset seed.
	PresetDescription string
	BaseURLs          map[string]string
	// Model is the default model (latest flagship, Flash preferred when the
	// platform offers one). Models lists the flagship/Flash candidates offered
	// in the UI dropdown; users may still enter any model name manually.
	Model         string
	Models        []string
	HaikuModel    string
	SonnetModel   string
	OpusModel     string
	SubagentModel string
	CodexModel    string
	ExtraEnv      map[string]string
	ContextWindow int64
}

var envPlatformPresets = []EnvPlatformPreset{
	{
		ID:                "deepseek",
		AccountName:       "DeepSeek",
		Description:       "DeepSeek API Key",
		PresetDescription: "DeepSeek V4",
		BaseURLs: map[string]string{
			"anthropic": "https://api.deepseek.com/anthropic",
			"openai":    "https://api.deepseek.com/v1",
		},
		Model:         "deepseek-v4-flash[1m]",
		Models:        []string{"deepseek-v4-flash[1m]", "deepseek-v4-flash", "deepseek-v4-pro[1m]", "deepseek-v4-pro"},
		HaikuModel:    "deepseek-v4-flash",
		SonnetModel:   "deepseek-v4-flash[1m]",
		OpusModel:     "deepseek-v4-flash[1m]",
		SubagentModel: "deepseek-v4-flash",
		CodexModel:    "deepseek-v4-flash[1m]",
		ExtraEnv: map[string]string{
			"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "786432",
			"CLAUDE_CODE_EFFORT_LEVEL":        "max",
		},
		ContextWindow: 1_000_000,
	},
	{
		ID:                "minimax",
		AccountName:       "MiniMax",
		Description:       "MiniMax M2.7 API Key",
		PresetDescription: "MiniMax M2.7 模型",
		BaseURLs: map[string]string{
			"anthropic": "https://api.minimaxi.com/anthropic",
			"openai":    "https://api.minimaxi.com/v1",
		},
		Model:         "MiniMax-M2.7",
		Models:        []string{"MiniMax-M2.7", "MiniMax-M2.7-Flash", "MiniMax-M2.7-Pro"},
		HaikuModel:    "MiniMax-M2.7",
		SonnetModel:   "MiniMax-M2.7",
		OpusModel:     "MiniMax-M2.7",
		ContextWindow: 1_000_000,
	},
	{
		ID:                "zhipu",
		AccountName:       "智谱",
		Description:       "智谱 GLM 系列 API Key",
		PresetDescription: "智谱 GLM 系列模型",
		BaseURLs: map[string]string{
			"anthropic": "https://open.bigmodel.cn/api/anthropic",
			"openai":    "https://open.bigmodel.cn/api/paas/v4",
		},
		Model:         "glm-5.1",
		Models:        []string{"glm-5.1", "glm-5-turbo", "glm-4.5-air"},
		HaikuModel:    "glm-4.5-air",
		SonnetModel:   "glm-5-turbo",
		OpusModel:     "glm-5.1",
		ContextWindow: 1_000_000,
	},
	{
		ID:                "openrouter",
		AccountName:       "OpenRouter",
		Description:       "OpenRouter API Key",
		PresetDescription: "OpenRouter (OpenAI 兼容)",
		BaseURLs: map[string]string{
			"openai": "https://openrouter.ai/api/v1",
		},
		Model:  "openrouter/auto",
		Models: []string{"openrouter/auto", "anthropic/claude-sonnet-4.5", "openai/gpt-5"},
	},
	{
		ID:                "qwen",
		AccountName:       "通义千问",
		Description:       "通义千问 DashScope API Key",
		PresetDescription: "通义千问 Qwen 3.6",
		BaseURLs: map[string]string{
			"anthropic": "https://coding.dashscope.aliyuncs.com/apps/anthropic",
			"openai":    "https://dashscope.aliyuncs.com/compatible-mode/v1",
		},
		Model:         "qwen3.6-plus",
		Models:        []string{"qwen3.6-plus"},
		HaikuModel:    "qwen3.6-plus",
		SonnetModel:   "qwen3.6-plus",
		OpusModel:     "qwen3.6-plus",
		SubagentModel: "qwen3.6-plus",
		ContextWindow: 262_144,
	},
	{
		ID:                "moonshot",
		AccountName:       "Kimi",
		Description:       "Kimi 月之暗面 API Key",
		PresetDescription: "Kimi K2.6",
		BaseURLs: map[string]string{
			"anthropic": "https://api.moonshot.cn/anthropic",
			"openai":    "https://api.moonshot.cn/v1",
		},
		Model:         "kimi-k2.6",
		Models:        []string{"kimi-k2.6"},
		HaikuModel:    "kimi-k2.6",
		SonnetModel:   "kimi-k2.6",
		OpusModel:     "kimi-k2.6",
		SubagentModel: "kimi-k2.6",
		ExtraEnv: map[string]string{
			"ENABLE_TOOL_SEARCH": "false",
		},
		ContextWindow: 262_144,
	},
	{
		ID:                "volcengine-ark",
		AccountName:       "火山方舟",
		Description:       "火山方舟 API Key",
		PresetDescription: "火山方舟 DeepSeek V4",
		BaseURLs: map[string]string{
			"anthropic": "https://ark.cn-beijing.volces.com/api/coding",
			"openai":    "https://ark.cn-beijing.volces.com/api/v3",
		},
		Model:         "deepseek-v4-pro",
		Models:        []string{"deepseek-v4-pro", "deepseek-v4-flash"},
		HaikuModel:    "deepseek-v4-flash",
		SonnetModel:   "deepseek-v4-pro",
		OpusModel:     "deepseek-v4-pro",
		SubagentModel: "deepseek-v4-pro",
		ContextWindow: 128_000,
	},
}

// EnvPlatformPresets returns a copy of the built-in platform presets.
func EnvPlatformPresets() []EnvPlatformPreset {
	out := make([]EnvPlatformPreset, len(envPlatformPresets))
	copy(out, envPlatformPresets)
	return out
}

// FindEnvPlatformPreset looks up a built-in platform preset by its ID /
// platform type value.
func FindEnvPlatformPreset(id string) (EnvPlatformPreset, bool) {
	for _, p := range envPlatformPresets {
		if p.ID == id {
			return p, true
		}
	}
	return EnvPlatformPreset{}, false
}

func presetJSONObject(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}
