package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotChatBindingE2E exercises the Bot IM chat binding REST surface: CRUD,
// validation, default project, allowlist, enabled toggle and credential
// non-exposure. Routing and callback authorization are covered by service
// tests.
func TestBotChatBindingE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "binding-proj", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 0, ChannelType: "lark", Name: "api-ch",
		ConnectionMode: "stream", CredentialEnc: "ciphertext-should-not-leak",
		WebhookSecret: "webhook-secret-should-not-leak", Status: "active",
	})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"绑定助手","default_project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	// Create binding.
	body := `{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_api","external_thread_id":"th_api",` +
		`"purpose":"task","default_project_id":` + itoa(p.ID) + `,"allowlist":["u1","u2"],"enabled":true}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "ciphertext-should-not-leak")
	assert.NotContains(t, w.Body.String(), "webhook-secret-should-not-leak")
	var binding api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &binding))
	assert.Equal(t, bot.ID, binding.BotID)
	assert.Equal(t, ch.ID, binding.ChannelID)
	assert.Equal(t, "oc_api", binding.ExternalChatID)
	assert.Equal(t, "th_api", binding.ExternalThreadID)
	assert.Equal(t, "task", binding.Purpose)
	require.NotNil(t, binding.DefaultProjectID)
	assert.Equal(t, p.ID, *binding.DefaultProjectID)
	assert.Equal(t, []string{"u1", "u2"}, binding.Allowlist)
	assert.True(t, binding.Enabled)

	// Duplicate is rejected with 409.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings", body)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CHAT_BINDING_DUPLICATE", decodeErrorCode(t, w))

	// List and get.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/bindings", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(binding.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Patch purpose/allowlist/enabled/default project.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(binding.ID),
		`{"purpose":"notify","enabled":false,"allowlist":["u3"],"default_project_id":null}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var patched api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patched))
	assert.Equal(t, "notify", patched.Purpose)
	assert.False(t, patched.Enabled)
	assert.Equal(t, []string{"u3"}, patched.Allowlist)
	assert.Nil(t, patched.DefaultProjectID)

	// Validation failures.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings",
		`{"channel_id":`+itoa(ch.ID)+`,"external_chat_id":"oc_x","purpose":"bogus"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings",
		`{"channel_id":99999,"external_chat_id":"oc_x"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CHAT_BINDING_CHANNEL_NOT_FOUND", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings",
		`{"channel_id":`+itoa(ch.ID)+`,"external_thread_id":"th_no_chat"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings",
		`{"channel_id":`+itoa(ch.ID)+`,"external_chat_id":"oc_x","allowlist":{"bad":true}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// Missing Bot / binding are 404.
	w = botReq(t, h, http.MethodGet, "/api/bots/99999/bindings", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/bindings/99999", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Delete.
	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(binding.ID), "")
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(binding.ID), "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CHAT_BINDING_NOT_FOUND", decodeErrorCode(t, w))
}

func TestBotChatBindingE2EBotFirstFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "botfirst-proj", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 0, ChannelType: "lark", Name: "botfirst-ch",
		ConnectionMode: "stream", CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"收敛助手","default_project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	// Observe purpose + new Bot-first config fields round-trip.
	body := `{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_obs","external_chat_name":"研发群",` +
		`"external_chat_type":"group","purpose":"observe","trigger_mode":"mention",` +
		`"reply_policy":"progress_and_final","status":"active","allowlist":["u1"]}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, "observe", created.Purpose)
	assert.Equal(t, "mention", created.TriggerMode)
	assert.Equal(t, "progress_and_final", created.ReplyPolicy)
	assert.Equal(t, "active", created.Status)
	assert.Equal(t, "研发群", created.ExternalChatName)
	assert.Equal(t, "group", created.ExternalChatType)

	// Invalid trigger mode / reply policy / status are rejected.
	for _, bad := range []string{
		`{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_bad1","trigger_mode":"sometimes"}`,
		`{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_bad2","reply_policy":"shout"}`,
		`{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_bad3","status":"sleeping"}`,
	} {
		w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/bindings", bad)
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	}

	// Patch fields.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/bindings/"+itoa(created.ID),
		`{"trigger_mode":"observe","reply_policy":"none","status":"disabled","external_chat_name":"新群名"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var patched api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patched))
	assert.Equal(t, "observe", patched.TriggerMode)
	assert.Equal(t, "none", patched.ReplyPolicy)
	assert.Equal(t, "disabled", patched.Status)
	assert.False(t, patched.Enabled)
	assert.Equal(t, "新群名", patched.ExternalChatName)

	// Cross-owner/pending-request listing is not exposed here; service tests cover it.
	_ = ctx
}
