package service

import (
	"context"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func TestIMBotService_SendBotAutomationIM(t *testing.T) {
	f := newIMBotFixture(t)
	f.activeChat(t, "oc_a")
	f.activeChat(t, "oc_b")
	ctx := context.Background()
	owner := OwnerRef{Type: "user", ID: 1}

	sent, err := f.svc.SendBotAutomationIM(ctx, owner, BotAutomationIMTarget{}, "hello", []imbot.Button{{Label: "批准", Value: "askuser:1:0"}})
	if err != nil {
		t.Fatalf("SendBotAutomationIM: %v", err)
	}
	if sent != 2 {
		t.Fatalf("sent = %d, want 2", sent)
	}
	if len(f.adapter.pushes) != 2 {
		t.Fatalf("pushes = %d, want 2", len(f.adapter.pushes))
	}
	if f.adapter.pushes[0].Text != "hello" || len(f.adapter.pushes[0].Buttons) != 1 {
		t.Fatalf("unexpected outbound message: %+v", f.adapter.pushes[0])
	}

	// Explicit chat target narrows delivery; cross-owner target is rejected.
	f.adapter.pushes = nil
	chat, err := f.q.GetIMBotChatByExt(ctx, store.GetIMBotChatByExtParams{ChannelID: f.channelID, ChatExtID: "oc_a"})
	if err != nil {
		t.Fatalf("get chat: %v", err)
	}
	sent, err = f.svc.SendBotAutomationIM(ctx, owner, BotAutomationIMTarget{ChatID: chat.ID}, "only a", nil)
	if err != nil || sent != 1 || len(f.adapter.pushes) != 1 || f.adapter.pushes[0].ChatExtID != "oc_a" {
		t.Fatalf("explicit chat send = %d, %v, pushes=%+v", sent, err, f.adapter.pushes)
	}
	if _, err := f.svc.SendBotAutomationIM(ctx, OwnerRef{Type: "user", ID: 2}, BotAutomationIMTarget{ChatID: chat.ID}, "nope", nil); err != ErrBotAutomationNoIMTarget {
		t.Fatalf("cross-owner send error = %v, want ErrBotAutomationNoIMTarget", err)
	}
}

func TestHandleInbound_BotAutomationApprovalCallback(t *testing.T) {
	f := newIMBotFixture(t)
	f.activeChat(t, "oc_a")
	ctx := context.Background()
	var reqID int64
	questions := `[{"question":"是否发布？","options":[{"label":"批准"},{"label":"拒绝"}]}]`
	if err := f.db.QueryRowContext(ctx,
		`INSERT INTO agent_ask_user_requests (workspace_id, owner_type, owner_id, session_id, questions_json, kind, metadata_json, status, requested_at, expires_at)
		 VALUES (?, 'user', 1, 's', ?, 'bot_automation_approval', '{}', 'pending', CURRENT_TIMESTAMP, ?) RETURNING id`,
		f.wsID, questions, time.Now().Add(time.Hour),
	).Scan(&reqID); err != nil {
		t.Fatalf("seed approval request: %v", err)
	}

	// Channel owner matches the request owner -> allowed even though the
	// request workspace is not bound to the chat's project.
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: "oc_a", Kind: "action_callback",
		CallbackData: "askuser:" + itoa(reqID) + ":0", EventID: "cb-approval",
	})
	if len(f.askUser.calls) != 1 || f.askUser.calls[0].reqID != reqID {
		t.Fatalf("approval callback not recorded: %+v", f.askUser.calls)
	}
	if got := f.askUser.calls[0].labels; len(got) != 1 || got[0] != "批准" {
		t.Fatalf("approval labels = %v, want [批准]", got)
	}

	// A request owned by someone else is rejected.
	f.askUser.calls = nil
	var otherID int64
	if err := f.db.QueryRowContext(ctx,
		`INSERT INTO agent_ask_user_requests (workspace_id, owner_type, owner_id, session_id, questions_json, kind, metadata_json, status, requested_at, expires_at)
		 VALUES (?, 'user', 2, 's', ?, 'bot_automation_approval', '{}', 'pending', CURRENT_TIMESTAMP, ?) RETURNING id`,
		f.wsID, questions, time.Now().Add(time.Hour),
	).Scan(&otherID); err != nil {
		t.Fatalf("seed other-owner request: %v", err)
	}
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: "oc_a", Kind: "action_callback",
		CallbackData: "askuser:" + itoa(otherID) + ":0", EventID: "cb-approval-other",
	})
	if len(f.askUser.calls) != 0 {
		t.Fatalf("cross-owner approval callback must be rejected, got %+v", f.askUser.calls)
	}
}
