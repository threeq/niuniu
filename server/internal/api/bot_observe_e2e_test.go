package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotObserveBindingAndContextAPI exercises the observe-mode REST surface:
// creating a purpose=observe binding with config, reading/updating its config,
// listing observation context, and the legacy migration endpoint.
func TestBotObserveBindingAndContextAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "observe-proj", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 0, ChannelType: "lark", Name: "observe-ch",
		ConnectionMode: "stream", CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"观察助手","default_project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	body := `{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_observe","purpose":"observe",` +
		`"default_project_id":` + itoa(p.ID) + `,"observe_config":{"proactive_enabled":true,"keywords":["故障"],"rate_limit_per_hour":4}}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var binding api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &binding))
	assert.Equal(t, service.BotChatBindingPurposeObserve, binding.Purpose)
	require.NotNil(t, binding.ObserveConfig)
	var cfg service.BotObserveConfig
	require.NoError(t, json.Unmarshal(binding.ObserveConfig, &cfg))
	assert.True(t, cfg.ProactiveEnabled)
	assert.Equal(t, []string{"故障"}, cfg.Keywords)
	assert.Equal(t, 4, cfg.RateLimitPerHour)

	// Get config.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(binding.ID)+"/observe-config", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Update config (wrapped body also accepted).
	w = botReq(t, h, http.MethodPut, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(binding.ID)+"/observe-config",
		`{"observe_config":{"proactive_enabled":false,"respond_mode":"reply"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cfg2 service.BotObserveConfig
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cfg2))
	assert.False(t, cfg2.ProactiveEnabled)
	assert.Equal(t, service.BotObserveRespondModeReply, cfg2.RespondMode)

	// Invalid config rejected.
	w = botReq(t, h, http.MethodPut, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(binding.ID)+"/observe-config",
		`{"respond_mode":"bogus"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// Observation context list (empty initially) and owner isolation (other owner cannot see bot).
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/observe/messages", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"items":[]`)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/observe/messages?owner=user:99", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Legacy migration endpoint runs idempotently (no legacy chats -> empty report).
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/observe/migrate-legacy", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"items":[]`)
}
