package api

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestToEnvProviderResponseIncludesCodexModel：codex_model 必须出现在 API
// 响应里。缺了它，前端编辑/复制弹窗读回空值，再保存一次就会把已设置的
// Codex 专用模型清空（"设置了又回去了"）。
func TestToEnvProviderResponseIncludesCodexModel(t *testing.T) {
	resp := toEnvProviderResponse(store.EnvProvider{
		Model:      "deepseek-flash",
		CodexModel: "deepseek-flash[1m]",
	})
	require.Equal(t, "deepseek-flash[1m]", resp.CodexModel)
}
