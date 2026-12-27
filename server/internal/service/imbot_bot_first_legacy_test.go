package service_test

import (
	"encoding/json"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotFirst_LegacyFallbackRetired verifies the legacy im_bot_chats tables
// and inbound fallback are gone (task #44): unknown chats always queue a
// pending Bot chat request, while Bot-first fail-closed allowlist and disabled
// binding boundaries remain enforced.
func TestBotFirst_LegacyFallbackRetired(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "legacy-retire-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	ch := e.newChannel(t, e.owner1, "legacy-retire-ch")
	e.ownerActor(t, ch.ID, "u_owner")

	// The retired legacy tables are not part of the schema.
	var legacyTables int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table'
		AND name IN ('im_bot_chats','im_bot_threads','im_bot_chat_messages')`).Scan(&legacyTables))
	assert.Equal(t, 0, legacyTables, "legacy project-level IM tables must not exist")

	// 1. Unknown chat becomes a pending Bot chat request; repeated events reuse it.
	ev := imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_unbound", ActorExtID: "ou_stranger",
		Text: "hello", MessageExtID: "om_1", Kind: "message", EventID: "leg-1",
	}
	e.imbot.HandleInbound(e.ctx, ev)
	req, err := e.q.GetBotChatRequestByChat(e.ctx, store.GetBotChatRequestByChatParams{ChannelID: ch.ID, ExternalChatID: "oc_unbound", ExternalThreadID: ""})
	require.NoError(t, err)
	assert.Equal(t, service.BotChatRequestStatusPending, req.Status)
	assert.Empty(t, e.deliverer.snapshot())
	ev.EventID = "leg-2"
	ev.MessageExtID = "om_2"
	e.imbot.HandleInbound(e.ctx, ev)
	reqs, err := e.svc.ListBotChatRequests(e.ctx, e.owner1, service.BotChatRequestStatusPending)
	require.NoError(t, err)
	require.Len(t, reqs, 1)
	assert.Empty(t, e.deliverer.snapshot())

	// 2. A disabled binding blocks both Bot execution and pending-request creation.
	disabled := false
	blocked := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_blocked",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
	})
	_, err = e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, blocked.ID, service.UpdateBotChatBindingInput{Enabled: &disabled})
	require.NoError(t, err)
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: "oc_blocked", ActorExtID: "u_owner",
		Text: "blocked", MessageExtID: "om_3", Kind: "message", EventID: "leg-3",
	})
	assert.Empty(t, e.deliverer.snapshot())
	reqs, err = e.svc.ListBotChatRequests(e.ctx, e.owner1, service.BotChatRequestStatusPending)
	require.NoError(t, err)
	require.Len(t, reqs, 1, "disabled binding must not create another pending request")

	// 3. Active binding allowlist is fail-closed for non-Owners; the Owner is allowed.
	active := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_allow",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
		Allowlist: json.RawMessage(`["ou_allowed"]`),
	})
	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: active.ExternalChatID, ActorExtID: "ou_stranger",
		Text: "not listed", MessageExtID: "om_4", Kind: "message", EventID: "leg-4",
	})
	assert.Empty(t, e.deliverer.snapshot(), "non-owner outside allowlist must be denied")
	pushes := e.adapter.snapshot()
	require.NotEmpty(t, pushes)
	assert.Contains(t, pushes[len(pushes)-1].Text, "权限")

	e.imbot.HandleInbound(e.ctx, imbot.InboundEvent{
		ChannelID: ch.ID, ChatExtID: active.ExternalChatID, ActorExtID: "u_owner",
		Text: "owner allowed", MessageExtID: "om_5", Kind: "message", EventID: "leg-5",
	})
	assert.NotEmpty(t, e.deliverer.snapshot(), "owner must be allowed through the Bot binding")
}
