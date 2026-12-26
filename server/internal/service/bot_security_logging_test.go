package service_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotSecurity_NoSecretsInLogs drives failure and success paths that carry
// credential-shaped input and asserts the server logs never contain the raw
// values.
func TestBotSecurity_NoSecretsInLogs(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	e := newConnectorSkillEnv(t)
	bot := e.newBot(t, e.owner1, "log-bot", func(in *service.CreateBotInput) {
		in.Settings = `{"allowed_connectors":["github:listIssues"],"allowed_tools":["read_file"]}`
	})
	e.ensureProvider(t, "github", 1)
	memSvc := service.NewBotMemoryService(e.q, e.db)

	const (
		skSecret     = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz012345"
		ghSecret     = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
		passwordVal  = "hunter2"
		cipherSecret = "aes-gcm-ciphertext-value"
	)
	secrets := []string{skSecret, ghSecret, passwordVal, cipherSecret}

	// Secret-shaped inputs are rejected on every write path.
	_, err := memSvc.Write(e.ctx, service.WriteBotMemoryInput{
		Owner: e.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Content: "remember " + skSecret,
	})
	require.ErrorIs(t, err, service.ErrBotMemorySensitive)

	_, err = e.connectors.CreateConnector(e.ctx, e.owner1, bot.ID, service.CreateBotConnectorInput{
		Kind: service.BotConnectorKindIntegration, Key: "bad-meta", TargetRef: "github",
		AllowedOperations: []string{"listIssues"},
		Metadata:          map[string]any{"note": ghSecret},
	})
	require.ErrorIs(t, err, service.ErrBotConnectorSensitiveMetadata)

	_, err = e.connectors.CreateConnector(e.ctx, e.owner1, bot.ID, service.CreateBotConnectorInput{
		Kind: service.BotConnectorKindIntegration, Key: "bad-ref", TargetRef: "github",
		AllowedOperations: []string{"listIssues"}, CredentialRef: ghSecret,
	})
	require.ErrorIs(t, err, service.ErrBotConnectorInvalidCredRef)

	_, err = e.assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:    service.BotAssetKindSoulLearned, Key: "default",
		Patch: map[string]any{"content": "password=" + passwordVal},
	})
	require.ErrorIs(t, err, service.ErrBotAssetSensitive)

	// A successful connector call whose output embeds secrets redacts them
	// before the result enters audit/context. Credential references stay opaque.
	_, err = e.connectors.CreateConnector(e.ctx, e.owner1, bot.ID, service.CreateBotConnectorInput{
		Kind: service.BotConnectorKindIntegration, Key: "github", TargetRef: "github",
		CredentialRef: "vault:secret/github/work", AllowedOperations: []string{"listIssues"},
	})
	require.NoError(t, err)
	e.invoker.res = service.BotPolicyConnectorResult{
		Output:  map[string]any{"token": ghSecret, "config": cipherSecret},
		Details: map[string]any{"password": passwordVal},
	}
	res, err := e.policy.InvokeConnector(e.ctx, service.BotConnectorCallRequest{
		Owner: e.owner1, BotID: bot.ID, Connector: "github", Operation: "listIssues",
		SourceType: "bot", TriggerRef: "run:1",
	})
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprint(res.Output.Data), ghSecret)
	assert.NotContains(t, fmt.Sprint(res.Output.Details), passwordVal)

	// External content is wrapped as data and secret patterns are redacted.
	wrapped := service.WrapBotExternalContentAsData(service.BotAssetSourceExternalWeb,
		"page leaked "+skSecret)
	assert.True(t, wrapped.Redacted)
	assert.NotContains(t, wrapped.Data, skSecret)

	logs := buf.String()
	for _, secret := range secrets {
		assert.NotContains(t, logs, secret, "secret leaked into logs: %s", secret)
	}
}
