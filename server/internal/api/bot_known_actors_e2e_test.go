package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/consent"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotKnownActorsE2E covers the known-actors aggregation endpoint:
// chat_request + observe + audit_denied sources, dedup, ordering, owner/allowed
// flags and owner-scoped authorization.
func TestBotKnownActorsE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	_, err := db.Exec(`INSERT INTO users (id, username, password_hash, role) VALUES (1, 'local', 'x', 'member')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_consents (user_id, version) VALUES (1, ?)`, consent.CurrentVersion)
	require.NoError(t, err)

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "known-actors", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 1, ChannelType: "lark", Name: "seeded-ch",
		ConnectionMode: "stream", CredentialEnc: "secret-cipher", Status: "active",
	})
	require.NoError(t, err)
	require.NoError(t, q.SetIMBotChannelOwnerActor(ctx, store.SetIMBotChannelOwnerActorParams{
		OwnerActorID: "ou_owner", ID: ch.ID,
	}))
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"KnownActors","default_project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/im/bindings",
		`{"channel_id":`+itoa(ch.ID)+`,"external_chat_id":"oc_known","purpose":"task",`+
			`"external_chat_name":"研发群","allowlist":["ou_allowed"],"status":"active"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var binding api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &binding))
	require.Equal(t, "ou_owner", binding.OwnerActorID)

	// 1. chat_request source (ou_req newest, ou_observe duplicated across sources).
	reqRow, err := q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType: "user", OwnerID: 1, ChannelID: ch.ID,
		ExternalChatID: "oc_known", ExternalThreadID: "t1", ChatName: "研发群", ChatType: "group",
		ActorExtID: "ou_req", SampleMessage: "hi", Status: "pending",
	})
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE bot_chat_requests SET created_at = ?, updated_at = ? WHERE id = ?`,
		"2026-12-01 10:00:00", "2026-12-05 10:00:00", reqRow.ID)
	require.NoError(t, err)
	dupReq, err := q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType: "user", OwnerID: 1, ChannelID: ch.ID,
		ExternalChatID: "oc_known", ExternalThreadID: "t2", ChatName: "研发群", ChatType: "group",
		ActorExtID: "ou_observe", SampleMessage: "hi", Status: "pending",
	})
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE bot_chat_requests SET created_at = ?, updated_at = ? WHERE id = ?`,
		"2026-12-01 09:00:00", "2026-12-01 09:00:00", dupReq.ID)
	require.NoError(t, err)
	allowedReq, err := q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType: "user", OwnerID: 1, ChannelID: ch.ID,
		ExternalChatID: "oc_known", ExternalThreadID: "t3", ChatName: "研发群", ChatType: "group",
		ActorExtID: "ou_allowed", SampleMessage: "hi", Status: "pending",
	})
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE bot_chat_requests SET created_at = ?, updated_at = ? WHERE id = ?`,
		"2026-12-02 08:00:00", "2026-12-02 08:00:00", allowedReq.ID)
	require.NoError(t, err)
	// Unrelated actor in a different chat must not leak in.
	_, err = q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType: "user", OwnerID: 1, ChannelID: ch.ID,
		ExternalChatID: "oc_other", ChatName: "别的群", ChatType: "group",
		ActorExtID: "ou_elsewhere", SampleMessage: "hi", Status: "pending",
	})
	require.NoError(t, err)

	// 2. observe source (and owner actor seen in observe).
	_, err = db.Exec(`INSERT INTO bot_observe_messages
		(bot_id, binding_id, channel_id, owner_type, owner_id, external_chat_id, actor_ext_id, actor_name, observed_at)
		VALUES (?, ?, ?, 'user', 1, 'oc_known', 'ou_observe', '观察者', ?)`,
		bot.ID, binding.ID, ch.ID, "2026-12-02 10:00:00")
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO bot_observe_messages
		(bot_id, binding_id, channel_id, owner_type, owner_id, external_chat_id, actor_ext_id, actor_name, observed_at)
		VALUES (?, ?, ?, 'user', 1, 'oc_known', 'ou_owner', '群主', ?)`,
		bot.ID, binding.ID, ch.ID, "2026-12-03 10:00:00")
	require.NoError(t, err)

	// 3. audit denied source.
	_, err = db.Exec(`INSERT INTO bot_audit_events
		(bot_id, owner_type, owner_id, event_type, actor, source_type, source_ref, outcome, reason, details, created_at)
		VALUES (?, 'user', 1, 'im_inbound', 'external', 'im', ?, 'denied', 'actor not in allowlist', ?, ?)`,
		bot.ID, "im:"+itoa(ch.ID)+":ev-denied",
		`{"binding_id":`+itoa(binding.ID)+`,"actor_ext_id":"ou_denied","owner_match":false,"allowlist_result":"denied"}`,
		"2026-12-04 10:00:00")
	require.NoError(t, err)
	// Audit row for a different channel/binding must not leak in.
	_, err = db.Exec(`INSERT INTO bot_audit_events
		(bot_id, owner_type, owner_id, event_type, actor, source_type, source_ref, outcome, reason, details, created_at)
		VALUES (?, 'user', 1, 'im_inbound', 'external', 'im', ?, 'denied', 'actor not in allowlist', ?, ?)`,
		bot.ID, "im:999:ev-other",
		`{"binding_id":99999,"actor_ext_id":"ou_wrong_binding"}`,
		"2026-12-06 10:00:00")
	require.NoError(t, err)

	w = botReq(t, h, http.MethodGet,
		"/api/bots/"+itoa(bot.ID)+"/im/bindings/"+itoa(binding.ID)+"/known-actors", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Items []api.BotKnownActorResponse `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 5, w.Body.String())

	// Ordered by last_seen_at desc: ou_req (12-05), ou_denied (12-04),
	// ou_owner (12-03), ou_observe (12-02), ou_allowed (12-02).
	assert.Equal(t, []string{"ou_req", "ou_denied", "ou_owner", "ou_observe", "ou_allowed"},
		knownActorIDs(resp.Items))

	byID := map[string]api.BotKnownActorResponse{}
	for _, item := range resp.Items {
		byID[item.ActorExtID] = item
	}
	assert.Equal(t, []string{"chat_request"}, byID["ou_req"].Sources)
	assert.Equal(t, []string{"audit_denied"}, byID["ou_denied"].Sources)
	assert.Equal(t, []string{"observe"}, byID["ou_owner"].Sources)
	assert.True(t, byID["ou_owner"].IsOwner)
	assert.False(t, byID["ou_owner"].Allowed)
	assert.Equal(t, "群主", byID["ou_owner"].ActorName)
	assert.ElementsMatch(t, []string{"chat_request", "observe"}, byID["ou_observe"].Sources)
	assert.Equal(t, "观察者", byID["ou_observe"].ActorName)
	assert.True(t, byID["ou_allowed"].Allowed)
	assert.False(t, byID["ou_allowed"].IsOwner)
	require.NotNil(t, byID["ou_denied"].LastSeenAt)
	assert.Equal(t, "2026-12-04T10:00:00Z", byID["ou_denied"].LastSeenAt.UTC().Format("2006-01-02T15:04:05Z"))

	// Channel-level scope returns the same actors (allowed=false without binding).
	w = botReq(t, h, http.MethodGet,
		"/api/bots/"+itoa(bot.ID)+"/im/known-actors?channel_id="+itoa(ch.ID)+"&chat_ext_id=oc_known", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var channelResp struct {
		Items []api.BotKnownActorResponse `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &channelResp))
	require.Len(t, channelResp.Items, 5)
	for _, item := range channelResp.Items {
		assert.False(t, item.Allowed)
	}

	// Invalid channel scope is 400.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/im/known-actors?channel_id=abc", "")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// One-click owner / allowlist updates go through PATCH and are audited.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"/im/bindings/"+itoa(binding.ID),
		`{"owner_actor_id":"ou_denied","allowlist":["ou_allowed","ou_observe"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var patched api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patched))
	assert.Equal(t, "ou_denied", patched.OwnerActorID)
	assert.Equal(t, []string{"ou_allowed", "ou_observe"}, patched.Allowlist)

	w = botReq(t, h, http.MethodGet,
		"/api/bots/"+itoa(bot.ID)+"/im/bindings/"+itoa(binding.ID)+"/known-actors", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	for _, item := range resp.Items {
		switch item.ActorExtID {
		case "ou_denied":
			assert.True(t, item.IsOwner)
		case "ou_observe":
			assert.True(t, item.Allowed)
		case "ou_req":
			assert.False(t, item.Allowed)
			assert.False(t, item.IsOwner)
		}
	}
	var auditDetails string
	err = db.QueryRow(`SELECT details FROM bot_audit_events
		WHERE bot_id = ? AND event_type = 'chat_binding_update' ORDER BY id DESC LIMIT 1`, bot.ID).Scan(&auditDetails)
	require.NoError(t, err)
	assert.Contains(t, auditDetails, `"owner_actor_id":"ou_denied"`)
	assert.Contains(t, auditDetails, `"allowlist":["ou_allowed","ou_observe"]`)

	// Cross-owner: an explicit foreign owner scope is forbidden, and a bot
	// owned by another user resolves to 404 (no existence leak).
	w = botReq(t, h, http.MethodGet,
		"/api/bots/"+itoa(bot.ID)+"/im/bindings/"+itoa(binding.ID)+"/known-actors?owner=user:2", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	foreignCh, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 2, ChannelType: "lark", Name: "foreign-ch",
		ConnectionMode: "stream", CredentialEnc: "secret-cipher", Status: "active",
	})
	require.NoError(t, err)
	foreignBot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: 2, Name: "foreign", Status: "active", Settings: "{}",
	})
	require.NoError(t, err)
	foreignBinding, err := q.CreateBotChatBinding(ctx, store.CreateBotChatBindingParams{
		BotID: foreignBot.ID, ChannelID: foreignCh.ID, ExternalChatID: "oc_f",
		Purpose: "task", Allowlist: "[]", Enabled: 1, Status: "active",
		TriggerMode: "mention", ReplyPolicy: "final_only", ExternalChatType: "group",
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodGet,
		"/api/bots/"+itoa(foreignBot.ID)+"/im/bindings/"+itoa(foreignBinding.ID)+"/known-actors", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

// TestBotKnownActorsOrgOwner verifies org-owned Bots resolve owner scope for
// org members and reject outsiders.
func TestBotKnownActorsOrgOwner(t *testing.T) {
	r, _, q := setupOrgBotRouter(t)
	ctx := context.Background()

	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "org", OwnerID: 10, ChannelType: "lark", Name: "org-ch",
		ConnectionMode: "stream", CredentialEnc: "secret", Status: "active", OwnerActorID: "ou_org_owner",
	})
	require.NoError(t, err)
	bot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "org", OwnerID: 10, Name: "org-bot", Status: "active", Settings: "{}",
	})
	require.NoError(t, err)
	binding, err := q.CreateBotChatBinding(ctx, store.CreateBotChatBindingParams{
		BotID: bot.ID, ChannelID: ch.ID, ExternalChatID: "oc_org",
		Purpose: "task", Allowlist: `["ou_member"]`, Enabled: 1, Status: "active",
		TriggerMode: "mention", ReplyPolicy: "final_only", ExternalChatType: "group",
	})
	require.NoError(t, err)
	_, err = q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType: "org", OwnerID: 10, ChannelID: ch.ID,
		ExternalChatID: "oc_org", ChatName: "组织群", ChatType: "group",
		ActorExtID: "ou_member", SampleMessage: "hi", Status: "pending",
	})
	require.NoError(t, err)

	path := "/api/bots/" + itoa(bot.ID) + "/im/bindings/" + itoa(binding.ID) + "/known-actors"
	for _, uid := range []string{"1", "2"} {
		w := orgBotReq(t, r, http.MethodGet, path, uid, "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			Items []api.BotKnownActorResponse `json:"items"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		assert.Equal(t, "ou_member", resp.Items[0].ActorExtID)
		assert.True(t, resp.Items[0].Allowed)
		assert.False(t, resp.Items[0].IsOwner)
	}

	// Org member can update owner/allowlist.
	w := orgBotReq(t, r, http.MethodPatch,
		"/api/bots/"+itoa(bot.ID)+"/im/bindings/"+itoa(binding.ID), "2",
		`{"owner_actor_id":"ou_member"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Outsider (user 3, different org) gets 404 without ?owner and 403 with it.
	w = orgBotReq(t, r, http.MethodGet, path, "3", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodGet, path+"?owner=org:10", "3", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func knownActorIDs(items []api.BotKnownActorResponse) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.ActorExtID)
	}
	return out
}
