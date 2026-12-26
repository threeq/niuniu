package api_test

import (
	"context"
	"encoding/json"
	"net/http"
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

// TestBotFirstIMAPI exercises the Bot-first IM REST surface: /im/bindings,
// owner-level /imbot/channels with enable/disable, chat-request approval and
// owner/bot-scoped onboarding tokens.
func TestBotFirstIMAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	// Seed the local single-user row so IdentityResolver stamps auth_user_id=1.
	_, err := db.Exec(`INSERT INTO users (id, username, password_hash, role) VALUES (1, 'local', 'x', 'member')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_consents (user_id, version) VALUES (1, ?)`, consent.CurrentVersion)
	require.NoError(t, err)

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "bot-first", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 1, ChannelType: "lark", Name: "seeded-ch",
		ConnectionMode: "stream", CredentialEnc: "secret-cipher", Status: "active",
	})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"BotFirst","default_project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	// --- Bot IM bindings under /api/bots/:id/im/bindings ---
	body := `{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_im","external_thread_id":"th_im",` +
		`"purpose":"observe","trigger_mode":"observe","reply_policy":"progress_and_final",` +
		`"external_chat_name":"研发群","external_chat_type":"group","allowlist":["u1"],"status":"active",` +
		`"default_project_id":` + itoa(p.ID) + `}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/im/bindings", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var binding api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &binding))
	assert.Equal(t, "observe", binding.Purpose)
	assert.Equal(t, "observe", binding.TriggerMode)
	assert.Equal(t, "progress_and_final", binding.ReplyPolicy)
	assert.Equal(t, "研发群", binding.ExternalChatName)
	assert.Equal(t, "group", binding.ExternalChatType)
	assert.Equal(t, "active", binding.Status)
	assert.True(t, binding.Enabled)

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/im/bindings", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)

	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/im/bindings/"+itoa(binding.ID),
		`{"status":"disabled","reply_policy":"none"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var patched api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patched))
	assert.Equal(t, "disabled", patched.Status)
	assert.False(t, patched.Enabled)
	assert.Equal(t, "none", patched.ReplyPolicy)

	// Invalid trigger_mode is a 400.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/im/bindings",
		`{"channel_id":`+itoa(ch.ID)+`,"external_chat_id":"oc_bad","trigger_mode":"junk"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// --- Owner-level channel connections ---
	w = botReq(t, h, http.MethodPost, "/api/imbot/channels",
		`{"channel_type":"lark","name":"ch-a","credential":{"app_id":"app-a","app_secret":"s"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var chA service.IMBotChannelDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chA))
	assert.NotEqual(t, ch.ID, chA.ID)

	// Same type, different app/name is allowed.
	w = botReq(t, h, http.MethodPost, "/api/imbot/channels",
		`{"channel_type":"lark","name":"ch-b","credential":{"app_id":"app-b","app_secret":"s"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var chB service.IMBotChannelDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chB))

	w = botReq(t, h, http.MethodPost, "/api/imbot/channels/"+itoa(chA.ID)+"/disable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var disabled service.IMBotChannelDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &disabled))
	assert.Equal(t, "disabled", disabled.Status)
	w = botReq(t, h, http.MethodPost, "/api/imbot/channels/"+itoa(chA.ID)+"/enable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var enabled service.IMBotChannelDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &enabled))
	assert.Equal(t, "active", enabled.Status)

	w = botReq(t, h, http.MethodGet, "/api/imbot/channels", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var channelsResp struct {
		Items []service.IMBotChannelDTO `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &channelsResp))
	assert.GreaterOrEqual(t, len(channelsResp.Items), 3)

	w = botReq(t, h, http.MethodPatch, "/api/imbot/channels/"+itoa(chB.ID), `{"name":"ch-b-renamed"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodDelete, "/api/imbot/channels/"+itoa(chB.ID), "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// --- Pending chat requests ---
	reqRow, err := q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType: "user", OwnerID: 1, ChannelID: ch.ID,
		ExternalChatID: "oc_req", ChatName: "请求群", ChatType: "group",
		ActorExtID: "ou_owner", SampleMessage: "hi bot", Status: "pending",
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodGet, "/api/imbot/chat-requests?status=pending", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var requests []api.BotChatRequestResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &requests))
	require.Len(t, requests, 1)
	assert.Equal(t, reqRow.ID, requests[0].ID)

	// Approving with another owner's bot is rejected.
	foreignBot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: 99, Name: "foreign", Status: "active", Settings: "{}",
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, "/api/imbot/chat-requests/"+itoa(reqRow.ID)+"/approve",
		`{"bot_id":`+itoa(foreignBot.ID)+`}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, "/api/imbot/chat-requests/"+itoa(reqRow.ID)+"/approve",
		`{"bot_id":`+itoa(bot.ID)+`,"purpose":"task","trigger_mode":"mention","reply_policy":"progress_and_final",`+
			`"default_project_id":`+itoa(p.ID)+`,"allowlist":["u1"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var approvedBinding api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &approvedBinding))
	assert.Equal(t, bot.ID, approvedBinding.BotID)
	assert.Equal(t, "oc_req", approvedBinding.ExternalChatID)
	assert.Equal(t, "请求群", approvedBinding.ExternalChatName)
	assert.Equal(t, "ou_owner", approvedBinding.OwnerActorID)
	assert.Equal(t, "active", approvedBinding.Status)
	require.NotNil(t, approvedBinding.PairedBy)
	require.NotNil(t, approvedBinding.PairedAt)

	// Double approve conflicts.
	w = botReq(t, h, http.MethodPost, "/api/imbot/chat-requests/"+itoa(reqRow.ID)+"/approve",
		`{"bot_id":`+itoa(bot.ID)+`}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CHAT_REQUEST_ALREADY_DECIDED", decodeErrorCode(t, w))

	// Reject flow.
	reqRow2, err := q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType: "user", OwnerID: 1, ChannelID: ch.ID,
		ExternalChatID: "oc_req2", ChatName: "拒绝群", ChatType: "group",
		ActorExtID: "u_x", SampleMessage: "spam", Status: "pending",
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, "/api/imbot/chat-requests/"+itoa(reqRow2.ID)+"/reject", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rejected api.BotChatRequestResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rejected))
	assert.Equal(t, "rejected", rejected.Status)
	require.NotNil(t, rejected.RejectedBy)

	w = botReq(t, h, http.MethodPost, "/api/imbot/chat-requests/99999/reject", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CHAT_REQUEST_NOT_FOUND", decodeErrorCode(t, w))

	// --- Owner/Bot-scoped onboarding tokens ---
	w = botReq(t, h, http.MethodPost, "/api/imbot/onboarding-tokens",
		`{"platform":"lark","channel_name":"owner-onb"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var ownerTok api.OnboardingTokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ownerTok))
	assert.NotEmpty(t, ownerTok.Token)
	assert.Contains(t, ownerTok.URL, "/imbot/onboarding/"+ownerTok.Token)
	assert.Equal(t, "owner", ownerTok.Scope)
	assert.Nil(t, ownerTok.BotID)
	assert.NotContains(t, w.Body.String(), "token_hash")

	w = botReq(t, h, http.MethodGet, "/api/imbot/onboarding-tokens", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tokensResp struct {
		Items []api.OnboardingTokenResponse `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tokensResp))
	assert.Len(t, tokensResp.Items, 1)
	assert.Empty(t, tokensResp.Items[0].Token, "list must not re-expose the raw token")

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/im/onboarding-tokens",
		`{"platform":"telegram","channel_name":"bot-onb"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var botTok api.OnboardingTokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botTok))
	assert.Equal(t, "bot", botTok.Scope)
	require.NotNil(t, botTok.BotID)
	assert.Equal(t, bot.ID, *botTok.BotID)

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/im/onboarding-tokens", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tokensResp))
	require.Len(t, tokensResp.Items, 1)
	assert.Equal(t, botTok.ID, tokensResp.Items[0].ID)

	w = botReq(t, h, http.MethodDelete, "/api/imbot/onboarding-tokens/"+itoa(ownerTok.ID), "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodDelete, "/api/imbot/onboarding-tokens/"+itoa(ownerTok.ID), "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "IMBOT_ONBOARDING_TOKEN_NOT_FOUND", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(bot.ID)+"/im/onboarding-tokens/"+itoa(botTok.ID), "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// Missing bot is 404 on /im/bindings.
	w = botReq(t, h, http.MethodGet, "/api/bots/99999/im/bindings", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
