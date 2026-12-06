package agentproxy

import (
	"context"
	"strconv"
	"strings"

	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
)

// Workspace env keys backing the DSH Agent settings dialog. They are per
// workspace (hence per session) and read whenever the DSH backend starts.
const (
	dshEnvReasoningEffort = "NIUNIU_DSH_REASONING_EFFORT"
	dshEnvThinking        = "NIUNIU_DSH_THINKING"
	dshEnvThinkingFormat  = "NIUNIU_DSH_THINKING_FORMAT"
	dshEnvMaxOutputTokens = "NIUNIU_DSH_MAX_OUTPUT_TOKENS"
	dshEnvMaxSwitches     = "NIUNIU_DSH_MAX_SWITCHES"
	dshEnvCapVision       = "NIUNIU_DSH_CAP_VISION"
	dshEnvCapReasoning    = "NIUNIU_DSH_CAP_REASONING"
	dshEnvCompactPercent  = "NIUNIU_DSH_COMPACT_THRESHOLD"
)

var (
	dshReasoningEfforts = map[string]bool{"off": true, "low": true, "high": true, "max": true}
	dshThinkingStates   = map[string]bool{"enabled": true, "disabled": true}
	dshThinkingFormats  = map[string]bool{
		"auto": true, "deepseek": true, "openai": true, "openrouter": true,
		"qwen": true, "qwen-chat-template": true, "zai": true,
		"string-thinking": true, "chat-template": true, "baseten": true,
		"together": true, "ant-ling": true,
	}
	dshTristates = map[string]bool{"auto": true, "on": true, "off": true}
)

// dshSettings reads the workspace's DSH-specific settings. Invalid values are
// ignored (auto/default), so a stale env row can never brick the engine.
func (s *WorkspaceSession) dshSettings(ctx context.Context) dshbackend.Settings {
	settings := dshbackend.Settings{}
	if s.q == nil {
		return settings
	}
	rows, err := s.q.ListWorkspaceEnv(ctx, s.workspaceID)
	if err != nil {
		return settings
	}
	env := make(map[string]string, len(rows))
	for _, row := range rows {
		env[row.Key] = row.Value
	}
	if v := strings.ToLower(strings.TrimSpace(env[dshEnvReasoningEffort])); dshReasoningEfforts[v] {
		settings.ReasoningEffort = v
	}
	if v := strings.ToLower(strings.TrimSpace(env[dshEnvThinking])); dshThinkingStates[v] {
		settings.Thinking = v
	}
	if v := strings.ToLower(strings.TrimSpace(env[dshEnvThinkingFormat])); dshThinkingFormats[v] {
		settings.ThinkingFormat = v
	}
	if raw := strings.TrimSpace(env[dshEnvMaxOutputTokens]); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			settings.MaxOutputTokens = n
		}
	}
	if raw := strings.TrimSpace(env[dshEnvMaxSwitches]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			settings.MaxSwitches = &n
		}
	}
	if v := strings.ToLower(strings.TrimSpace(env[dshEnvCapVision])); dshTristates[v] {
		settings.VisionOverride = v
	}
	if v := strings.ToLower(strings.TrimSpace(env[dshEnvCapReasoning])); dshTristates[v] {
		settings.ReasoningOverride = v
	}
	if raw := strings.TrimSpace(env[dshEnvCompactPercent]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n < 100 {
			settings.CompactThreshold = float64(n) / 100
		}
	}
	return settings
}
