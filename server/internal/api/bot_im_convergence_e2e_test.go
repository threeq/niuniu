package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/consent"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIMConvergence_LegacyProjectIME2EDownline verifies the task #28 legacy
// IM downline: project-level IM mutations/onboarding return 410 migration
// guidance, read-only compatibility endpoints keep working without leaking
// credentials, owner-level legacy routing mutations are retired, and the
// Bot-first Owner/Bot APIs (including Owner-scoped onboarding tokens) work.
func TestIMConvergence_LegacyProjectIME2EDownline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := context.Background()

	_, err := db.Exec(`INSERT INTO users (id, username, password_hash, role) VALUES (1, 'local', 'x', 'member')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_consents (user_id, version) VALUES (1, ?)`, consent.CurrentVersion)
	require.NoError(t, err)

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "convergence-proj", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 1, ChannelType: "lark", Name: "legacy-owner-ch",
		ConnectionMode: "stream", CredentialEnc: "cipher-must-not-leak", WebhookSecret: "wh-must-not-leak", Status: "active",
	})
	require.NoError(t, err)
	legacyChat, err := q.CreateIMBotChat(ctx, store.CreateIMBotChatParams{
		ChannelID: ch.ID, ChatExtID: "oc_legacy_view", ChatName: "Legacy View Group", Status: "active",
	})
	require.NoError(t, err)
	_, err = q.ApproveIMBotChatToProject(ctx, store.ApproveIMBotChatToProjectParams{
		ProjectID: sql.NullInt64{Int64: p.ID, Valid: true}, PairedBy: sql.NullInt64{Int64: 1, Valid: true}, ID: legacyChat.ID,
	})
	require.NoError(t, err)

	h := srv.Engine()

	// --- 1. Read-only compatibility endpoints stay available (no secrets). ---
	compatReads := []string{
		"/api/projects/" + itoa(p.ID) + "/imbot/channels",
		"/api/projects/" + itoa(p.ID) + "/imbot/chats",
		"/api/imbot/channels",
		"/api/imbot/bots",
		"/api/imbot/chat-requests",
		"/api/imbot/pending-chats",
		"/api/imbot/chats",
	}
	for _, path := range compatReads {
		w := botReq(t, h, http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, w.Code, "GET %s: %s", path, w.Body.String())
		assert.NotContains(t, w.Body.String(), "cipher-must-not-leak", "GET %s leaked credential ciphertext", path)
		assert.NotContains(t, w.Body.String(), "wh-must-not-leak", "GET %s leaked webhook secret", path)
	}
	// Project read-only channel list still shows the legacy channel by name.
	w := botReq(t, h, http.MethodGet, "/api/projects/"+itoa(p.ID)+"/imbot/channels", "")
	assert.Contains(t, w.Body.String(), "legacy-owner-ch")
	// Project read-only chat list still shows the legacy chat for migration reference.
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(p.ID)+"/imbot/chats", "")
	assert.Contains(t, w.Body.String(), "Legacy View Group")

	// --- 2. Project-level IM mutations/onboarding fail closed with 410. ---
	base := "/api/projects/" + itoa(p.ID) + "/imbot"
	projectMutations := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, base + "/channels", `{"channel_type":"lark","name":"new-ch","credential":{"app_id":"a","app_secret":"b"}}`},
		{http.MethodPatch, base + "/channels/" + itoa(ch.ID), `{"name":"renamed"}`},
		{http.MethodDelete, base + "/channels/" + itoa(ch.ID), ""},
		{http.MethodPost, base + "/channels/" + itoa(ch.ID) + "/test", ""},
		{http.MethodPost, base + "/channels/" + itoa(ch.ID) + "/chats", `{"chat_ext_id":"oc_x"}`},
		{http.MethodPost, base + "/chats/" + itoa(legacyChat.ID) + "/approve", ""},
		{http.MethodPatch, base + "/chats/" + itoa(legacyChat.ID), `{"agent_mode":"observe"}`},
		{http.MethodDelete, base + "/chats/" + itoa(legacyChat.ID), ""},
		{http.MethodPost, base + "/onboarding", ""},
		{http.MethodPost, base + "/wechat-link", `{"name":"wx"}`},
	}
	for _, tc := range projectMutations {
		w := botReq(t, h, tc.method, tc.path, tc.body)
		assert.Equal(t, http.StatusGone, w.Code, "%s %s: %s", tc.method, tc.path, w.Body.String())
		var payload api.ErrorResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload), w.Body.String())
		assert.Equal(t, api.ErrorCodeProjectIMDeprecated, payload.Error.Code)
		assert.Contains(t, payload.Error.Message, "Bot")
		details, ok := payload.Error.Details.(map[string]any)
		require.True(t, ok, "migration details missing: %s", w.Body.String())
		assert.Equal(t, "/api/imbot/channels", details["channels"])
		assert.Equal(t, "/api/bots/:id/im/bindings", details["bindings"])
	}
	// The mutation attempts did not modify the legacy channel/chat.
	still, err := q.GetIMBotChannel(ctx, ch.ID)
	require.NoError(t, err)
	assert.Equal(t, "legacy-owner-ch", still.Name)
	chatStill, err := q.GetIMBotChat(ctx, legacyChat.ID)
	require.NoError(t, err)
	assert.Equal(t, "command", chatStill.AgentMode)

	// --- 3. Legacy owner-level project-routing mutations are retired (410). ---
	ownerMutations := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/imbot/chats/" + itoa(legacyChat.ID) + "/approve", `{"project_id":` + itoa(p.ID) + `}`},
		{http.MethodPost, "/api/imbot/chats/" + itoa(legacyChat.ID) + "/reassign", `{"project_id":` + itoa(p.ID) + `}`},
		{http.MethodPatch, "/api/imbot/chats/" + itoa(legacyChat.ID), `{"agent_mode":"observe"}`},
		{http.MethodDelete, "/api/imbot/chats/" + itoa(legacyChat.ID), ""},
		{http.MethodPost, "/api/imbot/bots", `{"name":"legacy"}`},
		{http.MethodPut, "/api/imbot/bots/" + itoa(ch.ID), `{"name":"x"}`},
		{http.MethodDelete, "/api/imbot/bots/" + itoa(ch.ID), ""},
		{http.MethodPost, "/api/imbot/bots/" + itoa(ch.ID) + "/enable", ""},
		{http.MethodPost, "/api/imbot/bots/" + itoa(ch.ID) + "/disable", ""},
	}
	for _, tc := range ownerMutations {
		w := botReq(t, h, tc.method, tc.path, tc.body)
		assert.Equal(t, http.StatusGone, w.Code, "%s %s: %s", tc.method, tc.path, w.Body.String())
		assert.Equal(t, api.ErrorCodeProjectIMDeprecated, decodeErrorCode(t, w))
	}

	// --- 4. Bot-first Owner/Bot flow works. ---
	w = botReq(t, h, http.MethodPost, "/api/imbot/channels",
		`{"channel_type":"lark","name":"owner-conv","credential":{"app_id":"cli_conv","app_secret":"secret"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var ownerCh service.IMBotChannelDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ownerCh))
	assert.NotEqual(t, ch.ID, ownerCh.ID)

	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"收敛验收 Bot","default_project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/im/bindings",
		`{"channel_id":`+itoa(ownerCh.ID)+`,"external_chat_id":"oc_new","purpose":"task",`+
			`"trigger_mode":"mention","reply_policy":"progress_and_final","default_project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var binding api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &binding))
	assert.Equal(t, "progress_and_final", binding.ReplyPolicy)

	// --- 5. Owner-scoped onboarding token → credential submission creates an
	// Owner-level channel with no project involved; secrets are never echoed. ---
	w = botReq(t, h, http.MethodPost, "/api/imbot/onboarding-tokens",
		`{"platform":"lark","channel_name":"owner-onboarded"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var tok api.OnboardingTokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	require.NotEmpty(t, tok.Token)
	assert.Equal(t, "owner", tok.Scope)
	assert.Nil(t, tok.BotID)

	w = botReq(t, h, http.MethodPost, "/api/imbot/onboarding/"+tok.Token+"/credential",
		`{"app_id":"cli_owner_scoped","app_secret":"onboard-secret-value"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "onboard-secret-value")
	assert.NotContains(t, w.Body.String(), "cli_owner_scoped")
	var submitted struct {
		OK        bool  `json:"ok"`
		ChannelID int64 `json:"channel_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &submitted))
	assert.True(t, submitted.OK)
	require.NotZero(t, submitted.ChannelID)

	created, err := q.GetIMBotChannel(ctx, submitted.ChannelID)
	require.NoError(t, err)
	assert.Equal(t, "user", created.OwnerType)
	assert.Equal(t, int64(1), created.OwnerID)
	assert.Equal(t, "owner-onboarded", created.Name)
	assert.NotEmpty(t, created.CredentialEnc)
	assert.NotContains(t, created.CredentialEnc, "onboard-secret-value")

	// Token is single-use: info/submission after use fail with 410.
	w = botReq(t, h, http.MethodGet, "/api/imbot/onboarding/"+tok.Token+"/info", "")
	assert.Equal(t, http.StatusGone, w.Code, w.Body.String())
}

// TestIMConvergence_MCPProjectIMHandlersDeprecated verifies the MCP-facing
// project-level IM handlers return the same 410 migration envelope.
func TestIMConvergence_MCPProjectIMHandlersDeprecated(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := api.NewIMBotHandler(nil, nil, nil)
	r := gin.New()
	r.POST("/mcp/projects/:id/imbot/onboarding-token", h.MCPProjectIMDeprecated)
	r.GET("/mcp/projects/:id/imbot/pending-chats", h.MCPProjectIMDeprecated)
	r.POST("/mcp/projects/:id/imbot/chats/:chatid/approve", h.MCPProjectIMDeprecated)

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/mcp/projects/1/imbot/onboarding-token"},
		{http.MethodGet, "/mcp/projects/1/imbot/pending-chats"},
		{http.MethodPost, "/mcp/projects/1/imbot/chats/5/approve"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusGone, w.Code, tc.path)
		assert.True(t, strings.Contains(w.Body.String(), api.ErrorCodeProjectIMDeprecated), w.Body.String())
		assert.True(t, strings.Contains(w.Body.String(), "/api/bots/:id/im/bindings"), w.Body.String())
	}
}
