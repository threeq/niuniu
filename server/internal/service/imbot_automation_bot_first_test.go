package service_test

import (
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotFirst_AutomationSendAndOwnerNotify verifies automation notifications
// and owner alerts target enabled Bot chat bindings only (the legacy
// im_bot_chats path was removed in task #44).
func TestBotFirst_AutomationSendAndOwnerNotify(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "notify-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	ch := e.newChannel(t, e.owner1, "notify-ch")
	binding := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_notify", Purpose: service.BotChatBindingPurposeNotify,
		TriggerMode: service.BotChatBindingTriggerAlways, ExternalChatType: "group",
	})

	sent, err := e.imbot.SendBotAutomationIM(e.ctx, e.owner1, service.BotAutomationIMTarget{}, "hello",
		[]imbot.Button{{Label: "批准", Value: "askuser:1:0"}})
	require.NoError(t, err)
	require.Equal(t, 1, sent)
	pushes := e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Equal(t, "oc_notify", pushes[0].ChatExtID)
	assert.Equal(t, "hello", pushes[0].Text)
	require.Len(t, pushes[0].Buttons, 1)

	// Explicit binding target narrows delivery; cross-owner is rejected.
	pushesBefore := len(e.adapter.snapshot())
	sent, err = e.imbot.SendBotAutomationIM(e.ctx, e.owner1, service.BotAutomationIMTarget{ChatID: binding.ID}, "only one", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	assert.Len(t, e.adapter.snapshot(), pushesBefore+1)
	_, err = e.imbot.SendBotAutomationIM(e.ctx, service.OwnerRef{Type: "user", ID: 2}, service.BotAutomationIMTarget{}, "nope", nil)
	assert.ErrorIs(t, err, service.ErrBotAutomationNoIMTarget)

	// Owner alerts reuse the same enabled bindings.
	beforeNotify := len(e.adapter.snapshot())
	e.imbot.NotifyOwnerText(e.ctx, e.owner1, "alert")
	pushes = e.adapter.snapshot()
	assert.Len(t, pushes, beforeNotify+1)
	assert.Equal(t, "alert", pushes[len(pushes)-1].Text)
}
