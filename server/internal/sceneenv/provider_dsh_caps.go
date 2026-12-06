// DSH capability profiles for llm-pi-ai routes.
//
// DSH's pi-ai adapter only applies its installed per-vendor/per-model catalog
// when the route key IS a catalog provider id. niuniu keeps one route per env
// provider (niuniu-p<id>) so multi-account fallback works, which means the
// catalog defaults do not apply. This file restores the minimum capability set
// that matters for correctness and quality: whether a model reasons, which
// modalities it accepts, and the OpenAI-compatible wire quirks its gateway
// expects.
package sceneenv

import (
	"net/url"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

func applyDSHCapabilityProfile(p store.EnvProvider, protocol string, dp *DSHProvider) {
	platform := strings.ToLower(strings.TrimSpace(p.Platform))
	host := dshEndpointHost(dp.BaseURL)
	model := strings.ToLower(dp.ModelID)

	switch {
	case strings.Contains(platform, "zhipu") || host == "open.bigmodel.cn" ||
		host == "api.z.ai":
		dp.Reasoning = true
		dp.DefaultReasoning = "high"
		dp.InputModalities = []string{"text"}
		dp.ThinkingFormat = "zai"
	case strings.Contains(platform, "tencent") || strings.Contains(host, "tencentmaas"):
		applyDeepSeekGatewayProfile(dp)
	case strings.HasPrefix(platform, "hs") || strings.Contains(host, "volces.com"):
		applyDeepSeekGatewayProfile(dp)
	case strings.Contains(platform, "deepseek"):
		applyDeepSeekGatewayProfile(dp)
		if strings.Contains(model, "flash") {
			dp.InputModalities = []string{"text", "image"}
		}
	case strings.Contains(platform, "moonshot") || strings.Contains(platform, "kimi") ||
		strings.Contains(host, "moonshot"):
		dp.Reasoning = true
		dp.DefaultReasoning = "high"
		dp.InputModalities = []string{"text", "image"}
		dp.ThinkingFormat = "deepseek"
		dp.SupportsStore = dshBoolPtr(false)
		dp.SupportsReasoningEffort = dshBoolPtr(false)
	case strings.Contains(platform, "minimax"):
		dp.Reasoning = true
		dp.DefaultReasoning = "high"
		dp.InputModalities = []string{"text"}
	case strings.Contains(platform, "qwen") || strings.Contains(platform, "bailian") ||
		strings.Contains(platform, "dashscope") || strings.Contains(host, "aliyuncs.com"):
		dp.Reasoning = true
		dp.DefaultReasoning = "high"
		dp.InputModalities = []string{"text"}
		dp.ThinkingFormat = "qwen"
		dp.SupportsStore = dshBoolPtr(false)
		dp.SupportsReasoningEffort = dshBoolPtr(false)
	case strings.Contains(platform, "anthropic") || host == "api.anthropic.com":
		dp.Reasoning = true
		dp.DefaultReasoning = "high"
		dp.InputModalities = []string{"text", "image"}
	case strings.Contains(platform, "openai") || host == "api.openai.com":
		dp.Reasoning = true
		dp.DefaultReasoning = "high"
		dp.InputModalities = []string{"text", "image"}
		dp.ThinkingFormat = "openai"
		dp.SupportsStore = dshBoolPtr(true)
		dp.SupportsReasoningEffort = dshBoolPtr(true)
	default:
		dp.InputModalities = []string{"text"}
	}

	// These switches are read only by the OpenAI-compatible protocols; an
	// anthropic-messages route must not carry them.
	if protocol != DSHAPIOpenAICompletions && protocol != DSHAPIOpenAIResponses {
		dp.ThinkingFormat = ""
		dp.SupportsStore = nil
		dp.SupportsReasoningEffort = nil
		dp.RequiresReasoningContent = false
	}
	if dp.Reasoning && len(dp.InputModalities) == 0 {
		dp.InputModalities = []string{"text"}
	}
}

// applyDeepSeekGatewayProfile describes DeepSeek-style OpenAI-compatible
// gateways (DeepSeek itself, Tencent TokenHub, Volcengine ARK). They stream
// reasoning_content and reject OpenAI-only request fields.
func applyDeepSeekGatewayProfile(dp *DSHProvider) {
	dp.Reasoning = true
	dp.DefaultReasoning = "high"
	dp.InputModalities = []string{"text"}
	dp.ThinkingFormat = "deepseek"
	dp.SupportsStore = dshBoolPtr(false)
	dp.SupportsReasoningEffort = dshBoolPtr(false)
	dp.RequiresReasoningContent = true
}

func dshBoolPtr(v bool) *bool { return &v }

func dshEndpointHost(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
