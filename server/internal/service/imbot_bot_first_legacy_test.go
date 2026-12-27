package service

import (
	"context"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestBotFirst_LegacyFallbackRetired verifies the legacy im_bot_chats inbound
// fallback is gone (task #44): even when a legacy active project-routed chat
// row exists, inbound events resolve only through Bot-first bindings or land
// in a pending bot_chat_requests row. Security boundaries (disabled bindings,
// fail-closed allowlist, Owner exemption) remain enforced on the Bot-first path.
func TestBotFirst_LegacyFallbackRetired(t *testing.T) {
	f := newIMBotFixture(t)
	ctx := context.Background()
	bots := NewBotService(f.q, f.db, nil)
	f.svc.SetBotService(bots)

	// 1. A legacy active chat row no longer routes project traffic. The unknown
	// chat becomes a pending Bot chat-request instead, and repeated events reuse it.
	legacyChat := f.activeChat(t, "oc_legacy")
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: legacyChat.ChatExtID, ActorExtID: "ou_stranger",
		MessageExtID: "om_leg1", Text: "hello", Kind: "message", EventID: "leg-1",
	})
	if f.router.calls != 0 || len(f.deliverer.calls) != 0 {
		t.Fatalf("legacy chat must not route project traffic: router=%d deliver=%d",
			f.router.calls, len(f.deliverer.calls))
	}
	var reqID int64
	var reqStatus, reqActor string
	if err := f.db.QueryRow(`SELECT id, status, actor_ext_id FROM bot_chat_requests
		WHERE channel_id = ? AND external_chat_id = ? AND external_thread_id = ''`,
		f.channelID, legacyChat.ChatExtID).Scan(&reqID, &reqStatus, &reqActor); err != nil {
		t.Fatalf("expected pending bot_chat_request for legacy chat: %v", err)
	}
	if reqStatus != BotChatRequestStatusPending || reqActor != "ou_stranger" {
		t.Fatalf("pending request = %s/%s, want pending/ou_stranger", reqStatus, reqActor)
	}

	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: legacyChat.ChatExtID, ActorExtID: "ou_owner",
		MessageExtID: "om_leg2", Text: "hello again", Kind: "message", EventID: "leg-2",
	})
	var reqCount int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM bot_chat_requests
		WHERE channel_id = ? AND external_chat_id = ? AND external_thread_id = ''`,
		f.channelID, legacyChat.ChatExtID).Scan(&reqCount); err != nil {
		t.Fatalf("count requests: %v", err)
	}
	if reqCount != 1 {
		t.Fatalf("pending requests = %d, want 1 (reused, no duplicate)", reqCount)
	}
	if f.router.calls != 0 {
		t.Fatalf("legacy chat still routed project traffic: router=%d", f.router.calls)
	}

	// 2. A disabled Bot binding blocks both Bot execution and legacy fallback.
	blockedChat := f.activeChat(t, "oc_legacy_blocked")
	res, err := f.db.Exec(`INSERT INTO bots (owner_type, owner_id, name, status) VALUES ('user', 1, 'legacy-bot', 'active')`)
	if err != nil {
		t.Fatalf("insert bot: %v", err)
	}
	botID, _ := res.LastInsertId()
	_, err = f.q.CreateBotChatBinding(ctx, store.CreateBotChatBindingParams{
		BotID: botID, ChannelID: f.channelID, ExternalChatID: blockedChat.ChatExtID,
		ExternalThreadID: "", Purpose: BotChatBindingPurposeMain, Allowlist: "[]",
		Enabled: 0, Status: BotChatBindingStatusDisabled,
		TriggerMode: BotChatBindingTriggerAlways, ReplyPolicy: BotChatBindingReplyFinalOnly,
	})
	if err != nil {
		t.Fatalf("create disabled binding: %v", err)
	}
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: blockedChat.ChatExtID, ActorExtID: "ou_owner",
		MessageExtID: "om_leg3", Text: "should not run", Kind: "message", EventID: "leg-3",
	})
	if f.router.calls != 0 || len(f.deliverer.calls) != 0 {
		t.Fatalf("disabled binding must block execution: router=%d deliver=%d",
			f.router.calls, len(f.deliverer.calls))
	}
	var blockedRequests int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM bot_chat_requests
		WHERE channel_id = ? AND external_chat_id = ?`,
		f.channelID, blockedChat.ChatExtID).Scan(&blockedRequests); err != nil {
		t.Fatalf("count blocked requests: %v", err)
	}
	if blockedRequests != 0 {
		t.Fatalf("disabled binding chat must not create a pending request: got %d", blockedRequests)
	}

	// 3. Active binding allowlist is fail-closed for non-Owners; the Owner is
	// always allowed and routes through the Bot binding.
	activeChat := f.activeChat(t, "oc_legacy_allow")
	_, err = f.q.CreateBotChatBinding(ctx, store.CreateBotChatBindingParams{
		BotID: botID, ChannelID: f.channelID, ExternalChatID: activeChat.ChatExtID,
		ExternalThreadID: "", Purpose: BotChatBindingPurposeTask, Allowlist: `["ou_allowed"]`,
		Enabled: 1, Status: BotChatBindingStatusActive,
		TriggerMode: BotChatBindingTriggerAlways, ReplyPolicy: BotChatBindingReplyFinalOnly,
	})
	if err != nil {
		t.Fatalf("create active binding: %v", err)
	}
	pushesBefore := len(f.adapter.pushes)
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: activeChat.ChatExtID, ActorExtID: "ou_stranger",
		MessageExtID: "om_leg4", Text: "not listed", Kind: "message", EventID: "leg-4",
	})
	if len(f.adapter.pushes) != pushesBefore+1 {
		t.Fatalf("expected allowlist denial push for non-owner, got pushes=%d", len(f.adapter.pushes))
	}
	if !strings.Contains(f.adapter.pushes[len(f.adapter.pushes)-1].Text, "权限") {
		t.Fatalf("expected permission denial text, got %q", f.adapter.pushes[len(f.adapter.pushes)-1].Text)
	}
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: activeChat.ChatExtID, ActorExtID: "ou_owner",
		MessageExtID: "om_leg5", Text: "owner allowed", Kind: "message", EventID: "leg-5",
	})
	if f.router.calls != 0 {
		t.Fatalf("allowlist denial must not route through legacy path: router=%d", f.router.calls)
	}
	var audits int
	rows, aerr := f.q.ListBotAuditEvents(ctx, store.ListBotAuditEventsParams{BotID: botID, OwnerType: "user", OwnerID: 1, Limit: 50})
	if aerr == nil {
		for _, ev := range rows {
			if ev.EventType == BotAuditEventChatBindingInbound {
				audits++
			}
		}
	}
	if audits == 0 {
		t.Fatalf("expected binding inbound audit events, got %d audit rows", len(rows))
	}
	// Owner route must not create a pending chat request.
	var activeRequests int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM bot_chat_requests
		WHERE channel_id = ? AND external_chat_id = ?`,
		f.channelID, activeChat.ChatExtID).Scan(&activeRequests); err != nil {
		t.Fatalf("count active requests: %v", err)
	}
	if activeRequests != 0 {
		t.Fatalf("bound chat must not create pending request: got %d", activeRequests)
	}
}
