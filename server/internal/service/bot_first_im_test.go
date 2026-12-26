package service_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotChatBinding_BotFirstFieldsAndValidation(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "fields-bot")
	ch := e.newChannel(t, e.owner1, "fields-ch")

	b := e.createBinding(t, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID:        ch.ID,
		ExternalChatID:   "oc_fields",
		Purpose:          service.BotChatBindingPurposeObserve,
		ReplyPolicy:      service.BotChatBindingReplyProgressAndFinal,
		DefaultProjectID: int64Ptr(e.p1.ID),
		Allowlist:        json.RawMessage(`["u1"]`),
		Status:           service.BotChatBindingStatusDisabled,
		ExternalChatName: "研发群",
		ExternalChatType: service.BotChatBindingChatTypeGroup,
		OwnerActorID:     "ou_owner",
	})
	assert.Equal(t, service.BotChatBindingPurposeObserve, b.Purpose)
	assert.Equal(t, service.BotChatBindingTriggerObserve, b.TriggerMode)
	assert.Equal(t, service.BotChatBindingReplyProgressAndFinal, b.ReplyPolicy)
	assert.Equal(t, service.BotChatBindingStatusDisabled, b.Status)
	assert.Equal(t, int64(0), b.Enabled)
	assert.Equal(t, "研发群", b.ExternalChatName)
	assert.Equal(t, service.BotChatBindingChatTypeGroup, b.ExternalChatType)
	assert.Equal(t, "ou_owner", b.OwnerActorID)

	// Invalid enum values are rejected.
	_, err := e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_bad1", TriggerMode: "bogus",
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingTriggerInvalid)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_bad2", ReplyPolicy: "bogus",
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingReplyInvalid)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_bad3", Status: "bogus",
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingStatusInvalid)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_bad4", ExternalChatType: "channel",
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingChatTypeInvalid)
	// Wildcards are no longer valid allowlist entries.
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner1, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_bad5", Allowlist: json.RawMessage(`["*"]`),
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingAllowlist)

	// Status/enabled synchronization on update.
	active := service.BotChatBindingStatusActive
	updated, err := e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID, service.UpdateBotChatBindingInput{
		Status:      &active,
		TriggerMode: strPtr(service.BotChatBindingTriggerAlways),
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotChatBindingStatusActive, updated.Status)
	assert.Equal(t, int64(1), updated.Enabled)
	assert.Equal(t, service.BotChatBindingTriggerAlways, updated.TriggerMode)

	disabled := false
	updated, err = e.svc.UpdateBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID, service.UpdateBotChatBindingInput{
		Enabled: &disabled,
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotChatBindingStatusDisabled, updated.Status)
	assert.Equal(t, int64(0), updated.Enabled)

	// Touch last_message_at.
	require.NoError(t, e.svc.TouchBotChatBindingLastMessage(e.ctx, b.ID))
	got, err := e.svc.GetBotChatBinding(e.ctx, e.owner1, bot.ID, b.ID)
	require.NoError(t, err)
	assert.True(t, got.LastMessageAt.Valid)
}

func TestBotChatBinding_AllowlistFailClosed(t *testing.T) {
	ownerBound := store.BotChatBinding{Allowlist: `[]`, OwnerActorID: "ou_owner"}
	assert.True(t, service.BotChatBindingAllowsActor(ownerBound, "ou_owner"), "owner identity always allowed")
	assert.False(t, service.BotChatBindingAllowsActor(ownerBound, "stranger"), "empty allowlist is owner-only")
	assert.False(t, service.BotChatBindingAllowsActor(ownerBound, ""))

	listBound := store.BotChatBinding{Allowlist: `["u1"]`}
	assert.True(t, service.BotChatBindingAllowsActor(listBound, "u1"))
	assert.False(t, service.BotChatBindingAllowsActor(listBound, "u2"))
	assert.False(t, service.BotChatBindingAllowsActor(listBound, "*"), "wildcard must not pass")

	// Wildcard stored in legacy rows fails closed.
	legacyWildcard := store.BotChatBinding{Allowlist: `["*"]`}
	assert.False(t, service.BotChatBindingAllowsActor(legacyWildcard, "u1"))
	assert.False(t, service.BotChatBindingAllowsActor(legacyWildcard, "*"))

	_, _, err := service.NormalizeBotChatBindingAllowlist(json.RawMessage(`["*"]`))
	assert.ErrorIs(t, err, service.ErrBotChatBindingAllowlist)
}

func TestBotChatBinding_MultiBotAndActiveRules(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot1 := e.newBot(t, e.owner2, "multi-a")
	bot2 := e.newBot(t, e.owner2, "multi-b")
	ch := e.newChannel(t, e.owner2, "multi-ch")

	b1 := e.createBinding(t, e.owner2, bot1.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_group",
		Purpose: service.BotChatBindingPurposeTask,
	})
	// A second bot may join with mention/observe.
	b2 := e.createBinding(t, e.owner2, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_group",
		Purpose: service.BotChatBindingPurposeTask,
	})
	assert.Equal(t, bot2.ID, b2.BotID)
	// Now trigger_mode=always is forbidden on the multi-bot chat.
	always := service.BotChatBindingTriggerAlways
	_, err := e.svc.UpdateBotChatBinding(e.ctx, e.owner2, bot1.ID, b1.ID, service.UpdateBotChatBindingInput{TriggerMode: &always})
	assert.ErrorIs(t, err, service.ErrBotChatBindingMultiBotAlways)
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner2, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_other", ExternalThreadID: "th",
		Purpose: service.BotChatBindingPurposeTask, TriggerMode: service.BotChatBindingTriggerAlways,
	})
	require.NoError(t, err) // single-bot chat may use always

	// Same bot + channel + chat + thread: only one active non-notify binding.
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner2, bot1.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_group",
		Purpose: service.BotChatBindingPurposeMain,
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingDuplicate)

	// Notify bindings are exempt and may coexist / be multiple across bots.
	n1 := e.createBinding(t, e.owner2, bot1.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_group",
		Purpose: service.BotChatBindingPurposeNotify,
	})
	assert.Equal(t, service.BotChatBindingPurposeNotify, n1.Purpose)
	n2 := e.createBinding(t, e.owner2, bot2.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_group",
		Purpose: service.BotChatBindingPurposeNotify, TriggerMode: service.BotChatBindingTriggerAlways,
	})
	assert.Equal(t, service.BotChatBindingPurposeNotify, n2.Purpose)

	// Another bot trying to join a chat whose existing bot uses always is rejected.
	bot3 := e.newBot(t, e.owner2, "multi-c")
	_, err = e.svc.CreateBotChatBinding(e.ctx, e.owner2, bot3.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_other", ExternalThreadID: "th",
		Purpose: service.BotChatBindingPurposeTask,
	})
	assert.ErrorIs(t, err, service.ErrBotChatBindingMultiBotAlways)
}

func TestBotChatRequest_ApprovalFlowAndIsolation(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "req-bot")
	otherBot := e.newBot(t, e.owner2, "req-other-bot")
	ch := e.newChannel(t, e.owner1, "req-ch")
	_ = otherBot

	req, err := e.svc.RecordBotChatRequest(e.ctx, e.owner1, service.CreateBotChatRequestInput{
		ChannelID: ch.ID, ExternalChatID: "oc_req", ChatName: "请求群",
		ChatType:   service.BotChatBindingChatTypeGroup,
		ActorExtID: "ou_owner", SampleMessage: "hello",
	})
	require.NoError(t, err)
	assert.Equal(t, "pending", req.Status)
	assert.Equal(t, e.owner1.Type, req.OwnerType)
	assert.Equal(t, e.owner1.ID, req.OwnerID)

	// Repeated inbound refreshes the same pending request.
	req2, err := e.svc.RecordBotChatRequest(e.ctx, e.owner1, service.CreateBotChatRequestInput{
		ChannelID: ch.ID, ExternalChatID: "oc_req", ChatName: "请求群",
		ActorExtID: "ou_owner", SampleMessage: "second message",
	})
	require.NoError(t, err)
	assert.Equal(t, req.ID, req2.ID)
	assert.Equal(t, "second message", req2.SampleMessage)

	// Cross-owner access is isolated.
	_, err = e.svc.GetBotChatRequest(e.ctx, e.owner2, req.ID)
	assert.ErrorIs(t, err, service.ErrBotChatRequestNotFound)
	_, err = e.svc.RejectBotChatRequest(e.ctx, e.owner2, req.ID, 2)
	assert.ErrorIs(t, err, service.ErrBotChatRequestNotFound)
	_, err = e.svc.ApproveBotChatRequest(e.ctx, e.owner1, req.ID, 1, service.ApproveBotChatRequestInput{
		BotID: otherBot.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotNotFound)

	list, err := e.svc.ListBotChatRequests(e.ctx, e.owner1, "pending")
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, err = e.svc.ListBotChatRequests(e.ctx, e.owner1, "bogus")
	assert.ErrorIs(t, err, service.ErrBotChatRequestStatusInvalid)

	binding, err := e.svc.ApproveBotChatRequest(e.ctx, e.owner1, req.ID, 77, service.ApproveBotChatRequestInput{
		BotID:            bot.ID,
		Purpose:          service.BotChatBindingPurposeTask,
		TriggerMode:      service.BotChatBindingTriggerMention,
		ReplyPolicy:      service.BotChatBindingReplyProgressAndFinal,
		DefaultProjectID: int64Ptr(e.p1.ID),
		Allowlist:        json.RawMessage(`["u1"]`),
	})
	require.NoError(t, err)
	assert.Equal(t, bot.ID, binding.BotID)
	assert.Equal(t, "oc_req", binding.ExternalChatID)
	assert.Equal(t, "请求群", binding.ExternalChatName)
	assert.Equal(t, service.BotChatBindingReplyProgressAndFinal, binding.ReplyPolicy)
	assert.Equal(t, service.BotChatBindingStatusActive, binding.Status)
	assert.Equal(t, int64(1), binding.Enabled)
	assert.Equal(t, "ou_owner", binding.OwnerActorID)
	require.True(t, binding.PairedBy.Valid)
	assert.Equal(t, int64(77), binding.PairedBy.Int64)
	assert.True(t, binding.PairedAt.Valid)
	require.True(t, binding.DefaultProjectID.Valid)
	assert.Equal(t, e.p1.ID, binding.DefaultProjectID.Int64)

	// Owner actor recorded on binding and channel is always allowed.
	assert.True(t, service.BotChatBindingAllowsActor(binding, "ou_owner"))
	updatedCh, err := e.q.GetIMBotChannel(e.ctx, ch.ID)
	require.NoError(t, err)
	assert.Equal(t, "ou_owner", updatedCh.OwnerActorID)

	approved, err := e.svc.GetBotChatRequest(e.ctx, e.owner1, req.ID)
	require.NoError(t, err)
	assert.Equal(t, "approved", approved.Status)
	require.True(t, approved.ApprovedBotID.Valid)
	assert.Equal(t, bot.ID, approved.ApprovedBotID.Int64)
	require.True(t, approved.ApprovedBindingID.Valid)
	assert.Equal(t, binding.ID, approved.ApprovedBindingID.Int64)
	require.True(t, approved.ApprovedBy.Valid)
	assert.Equal(t, int64(77), approved.ApprovedBy.Int64)
	assert.True(t, approved.DecidedAt.Valid)

	// Double decision conflicts.
	_, err = e.svc.ApproveBotChatRequest(e.ctx, e.owner1, req.ID, 77, service.ApproveBotChatRequestInput{BotID: bot.ID})
	assert.ErrorIs(t, err, service.ErrBotChatRequestAlreadyDecided)
	_, err = e.svc.RejectBotChatRequest(e.ctx, e.owner1, req.ID, 77)
	assert.ErrorIs(t, err, service.ErrBotChatRequestAlreadyDecided)

	// Reject flow.
	req3, err := e.svc.RecordBotChatRequest(e.ctx, e.owner1, service.CreateBotChatRequestInput{
		ChannelID: ch.ID, ExternalChatID: "oc_req2", ActorExtID: "u_x",
	})
	require.NoError(t, err)
	rejected, err := e.svc.RejectBotChatRequest(e.ctx, e.owner1, req3.ID, 88)
	require.NoError(t, err)
	assert.Equal(t, "rejected", rejected.Status)
	require.True(t, rejected.RejectedBy.Valid)
	assert.Equal(t, int64(88), rejected.RejectedBy.Int64)
	assert.True(t, rejected.DecidedAt.Valid)
}

func TestBotOnboardingToken_OwnerBotScope(t *testing.T) {
	e := newBotBindingTestEnv(t)
	bot := e.newBot(t, e.owner1, "onb-bot")
	otherBot := e.newBot(t, e.owner2, "onb-other")
	_ = otherBot

	kr, err := crypto.LoadOrCreate(t.TempDir() + "/kr")
	require.NoError(t, err)
	im := service.NewIMBotService(e.q, e.db, kr, service.NewAuthz(e.q, e.db), nil)

	rawOwner, ownerRow, err := e.svc.IssueOwnerOnboardingToken(e.ctx, e.owner1, 11, "lark", "owner-bot", "stream")
	require.NoError(t, err)
	assert.NotEmpty(t, rawOwner)
	assert.Equal(t, service.OnboardingTokenScopeOwner, ownerRow.Scope)
	assert.Equal(t, e.owner1.Type, ownerRow.OwnerType)
	assert.Equal(t, e.owner1.ID, ownerRow.OwnerID)
	assert.False(t, ownerRow.ProjectID.Valid)
	assert.False(t, ownerRow.BotID.Valid)

	// Submitting the owner-scoped token creates a channel under owner1.
	chID, err := im.SubmitOnboardingCredential(e.ctx, rawOwner, map[string]any{"app_id": "owner-app", "app_secret": "s"})
	require.NoError(t, err)
	ch, err := e.q.GetIMBotChannel(e.ctx, chID)
	require.NoError(t, err)
	assert.Equal(t, e.owner1.Type, ch.OwnerType)
	assert.Equal(t, e.owner1.ID, ch.OwnerID)

	// Bot-scoped token.
	rawBot, botRow, err := e.svc.IssueBotOnboardingToken(e.ctx, e.owner1, bot.ID, 11, "telegram", "bot-token", "stream")
	require.NoError(t, err)
	assert.Equal(t, service.OnboardingTokenScopeBot, botRow.Scope)
	require.True(t, botRow.BotID.Valid)
	assert.Equal(t, bot.ID, botRow.BotID.Int64)
	chID2, err := im.SubmitOnboardingCredential(e.ctx, rawBot, map[string]any{"token": "123:abc"})
	require.NoError(t, err)
	ch2, err := e.q.GetIMBotChannel(e.ctx, chID2)
	require.NoError(t, err)
	assert.Equal(t, e.owner1.ID, ch2.OwnerID)

	// Owner isolation for Bot-scoped tokens.
	_, _, err = e.svc.IssueBotOnboardingToken(e.ctx, e.owner2, bot.ID, 11, "lark", "x", "stream")
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.ListOnboardingTokens(e.ctx, e.owner2, &bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	err = e.svc.RevokeOnboardingToken(e.ctx, e.owner2, nil, ownerRow.ID)
	assert.ErrorIs(t, err, service.ErrOnboardingTokenNotFound)

	// List scoping.
	all, err := e.svc.ListOnboardingTokens(e.ctx, e.owner1, nil)
	require.NoError(t, err)
	assert.Len(t, all, 2)
	botOnly, err := e.svc.ListOnboardingTokens(e.ctx, e.owner1, &bot.ID)
	require.NoError(t, err)
	assert.Len(t, botOnly, 1)

	// Revoke an unused token.
	rawRevoke, rowRevoke, err := e.svc.IssueOwnerOnboardingToken(e.ctx, e.owner1, 11, "lark", "revoke-me", "stream")
	require.NoError(t, err)
	require.NotEmpty(t, rawRevoke)
	require.NoError(t, e.svc.RevokeOnboardingToken(e.ctx, e.owner1, nil, rowRevoke.ID))
	assert.ErrorIs(t, e.svc.RevokeOnboardingToken(e.ctx, e.owner1, nil, rowRevoke.ID), service.ErrOnboardingTokenNotFound)
	_, err = im.SubmitOnboardingCredential(e.ctx, rawRevoke, map[string]any{"app_id": "a", "app_secret": "b"})
	assert.ErrorIs(t, err, service.ErrOnboardingTokenInvalid)
}

func TestLegacyIMBotChatBindingMapping(t *testing.T) {
	e := newBotBindingTestEnv(t)
	ch := e.newChannel(t, e.owner1, "legacy-map-ch")
	chat, err := e.q.CreateIMBotChat(e.ctx, store.CreateIMBotChatParams{
		ChannelID: ch.ID, ChatExtID: "oc_legacy", ChatName: "Legacy", Status: "active",
	})
	require.NoError(t, err)
	_, err = e.q.UpdateIMBotChatAgentMode(e.ctx, store.UpdateIMBotChatAgentModeParams{
		AgentMode: "observe", ID: chat.ID,
	})
	require.NoError(t, err)

	mapping, err := e.imbot.GetLegacyIMBotChatBindingMapping(e.ctx, ch.ID, "oc_legacy")
	require.NoError(t, err)
	assert.Equal(t, chat.ID, mapping.ChatID)
	assert.Equal(t, service.BotChatBindingPurposeObserve, mapping.Purpose)
	assert.Equal(t, service.BotChatBindingTriggerObserve, mapping.TriggerMode)
	assert.Equal(t, service.BotChatBindingReplyFinalOnly, mapping.ReplyPolicy)
	assert.Empty(t, mapping.Allowlist)

	_, err = e.imbot.GetLegacyIMBotChatBindingMapping(e.ctx, ch.ID, "missing")
	assert.ErrorIs(t, err, service.ErrIMBotNotFound)
}

func TestIMBotChannel_EnableDisableAndMultiSameType(t *testing.T) {
	e := newBotBindingTestEnv(t)
	ctx := context.Background()
	ch1 := e.newChannel(t, e.owner1, "lark-a")
	ch2 := e.newChannel(t, e.owner1, "lark-b")
	assert.NotEqual(t, ch1.ID, ch2.ID)

	disabled, err := e.imbot.SetChannelEnabled(ctx, e.owner1, ch1.ID, false)
	require.NoError(t, err)
	assert.Equal(t, "disabled", disabled.Status)
	enabled, err := e.imbot.SetChannelEnabled(ctx, e.owner1, ch1.ID, true)
	require.NoError(t, err)
	assert.Equal(t, "active", enabled.Status)

	// Cross-owner isolation.
	_, err = e.imbot.SetChannelEnabled(ctx, e.owner2, ch1.ID, false)
	assert.ErrorIs(t, err, service.ErrIMBotNotFound)
}
