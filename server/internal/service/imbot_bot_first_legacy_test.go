package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestBotFirst_LegacyFallbackAdmission verifies the legacy im_bot_chats path is
// still reachable (compatibility) but never bypasses Owner/allowlist admission
// and is blocked when a Bot binding exists for the same chat.
func TestBotFirst_LegacyFallbackAdmission(t *testing.T) {
	f := newIMBotFixture(t)
	ctx := context.Background()
	bots := NewBotService(f.q, f.db, nil)
	f.svc.SetBotService(bots)

	chat := f.activeChat(t, "oc_legacy")
	owner := OwnerRef{Type: "user", ID: 1}

	// 1. Empty Owner actor + empty allowlist = fail closed: non-Owner denied.
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: chat.ChatExtID, ActorExtID: "ou_stranger",
		MessageExtID: "om_leg1", Text: "hello", Kind: "message", EventID: "leg-1",
	})
	if f.router.calls != 0 {
		t.Fatalf("legacy route executed for unlisted actor: router.calls=%d", f.router.calls)
	}
	if len(f.adapter.pushes) == 0 || !strings.Contains(f.adapter.pushes[len(f.adapter.pushes)-1].Text, "权限") {
		t.Fatalf("expected legacy admission denial push, got %+v", f.adapter.pushes)
	}

	// 2. Owner actor configured -> Owner allowed through legacy path.
	if err := f.svc.SetChannelOwnerActorID(ctx, owner, f.channelID, "ou_owner"); err != nil {
		t.Fatalf("set owner actor: %v", err)
	}
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: chat.ChatExtID, ActorExtID: "ou_owner",
		MessageExtID: "om_leg2", Text: "hello owner", Kind: "message", EventID: "leg-2",
	})
	if f.router.calls != 1 {
		t.Fatalf("legacy route not reached for owner: router.calls=%d", f.router.calls)
	}

	// 3. Non-Owner listed in the legacy chat allowlist is admitted.
	chat2 := f.activeChat(t, "oc_legacy_allow")
	if err := f.q.SetIMBotChatAllowlist(ctx, store.SetIMBotChatAllowlistParams{
		Allowlist: `["ou_member"]`, ID: chat2.ID,
	}); err != nil {
		t.Fatalf("set legacy allowlist: %v", err)
	}
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: chat2.ChatExtID, ActorExtID: "ou_member",
		MessageExtID: "om_leg3", Text: "hello member", Kind: "message", EventID: "leg-3",
	})
	if f.router.calls != 2 {
		t.Fatalf("legacy route not reached for allowlisted member: router.calls=%d", f.router.calls)
	}

	// 4. A disabled Bot binding blocks legacy fallback for the same chat.
	chat3 := f.activeChat(t, "oc_legacy_blocked")
	res, err := f.db.Exec(`INSERT INTO bots (owner_type, owner_id, name, status) VALUES ('user', 1, 'legacy-bot', 'active')`)
	if err != nil {
		t.Fatalf("insert bot: %v", err)
	}
	botID, _ := res.LastInsertId()
	_, err = f.q.CreateBotChatBinding(ctx, store.CreateBotChatBindingParams{
		BotID: botID, ChannelID: f.channelID, ExternalChatID: chat3.ChatExtID,
		ExternalThreadID: "", Purpose: BotChatBindingPurposeMain, Allowlist: "[]",
		Enabled: 0, Status: BotChatBindingStatusDisabled,
		TriggerMode: BotChatBindingTriggerAlways, ReplyPolicy: BotChatBindingReplyPolicyReply,
	})
	if err != nil {
		t.Fatalf("create disabled binding: %v", err)
	}
	before := f.router.calls
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: chat3.ChatExtID, ActorExtID: "ou_owner",
		MessageExtID: "om_leg4", Text: "should not reach legacy", Kind: "message", EventID: "leg-4",
	})
	if f.router.calls != before {
		t.Fatalf("disabled binding must block legacy fallback: router.calls %d -> %d", before, f.router.calls)
	}

	// 5. An enabled binding whose allowlist rejects the actor blocks legacy too.
	_, err = f.q.CreateBotChatBinding(ctx, store.CreateBotChatBindingParams{
		BotID: botID, ChannelID: f.channelID, ExternalChatID: chat3.ChatExtID,
		ExternalThreadID: "", Purpose: BotChatBindingPurposeTask, Allowlist: `["ou_allowed"]`,
		Enabled: 1, Status: BotChatBindingStatusActive,
		TriggerMode: BotChatBindingTriggerAlways, ReplyPolicy: BotChatBindingReplyPolicyReply,
	})
	if err != nil {
		t.Fatalf("create binding: %v", err)
	}
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: chat3.ChatExtID, ActorExtID: "ou_owner",
		MessageExtID: "om_leg5", Text: "owner denied by binding allowlist? no: owner allowed", Kind: "message", EventID: "leg-5",
	})
	// Owner is always allowed, so this must route through the Bot binding
	// (task creation may fail without a project, but it must not touch legacy).
	if f.router.calls != before {
		t.Fatalf("enabled binding must take precedence over legacy fallback: router.calls %d -> %d", before, f.router.calls)
	}
	var audits int
	rows, aerr := f.q.ListBotAuditEvents(ctx, store.ListBotAuditEventsParams{BotID: botID, OwnerType: "user", OwnerID: 1, Limit: 50})
	if aerr == nil {
		for _, ev := range rows {
			if ev.EventType == BotAuditEventChatBindingInbound {
				audits++
				var details map[string]any
				_ = json.Unmarshal([]byte(ev.Details), &details)
			}
		}
	}
	if audits == 0 {
		t.Fatalf("expected binding inbound audit event, got %d audit rows", len(rows))
	}
}
