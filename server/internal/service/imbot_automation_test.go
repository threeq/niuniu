package service

import (
	"context"
	"database/sql"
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

	// Connector approval cards pushed by an automation use the same callback
	// format and are authorized by the Bot owner's channel as well.
	f.askUser.calls = nil
	var connReqID int64
	if err := f.db.QueryRowContext(ctx,
		`INSERT INTO agent_ask_user_requests (workspace_id, owner_type, owner_id, session_id, questions_json, kind, metadata_json, status, requested_at, expires_at)
		 VALUES (?, 'user', 1, 's', ?, 'bot_connector_approval', '{}', 'pending', CURRENT_TIMESTAMP, ?) RETURNING id`,
		f.wsID, questions, time.Now().Add(time.Hour),
	).Scan(&connReqID); err != nil {
		t.Fatalf("seed connector approval request: %v", err)
	}
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: "oc_a", Kind: "action_callback",
		CallbackData: "askuser:" + itoa(connReqID) + ":1", EventID: "cb-connector-approval",
	})
	if len(f.askUser.calls) != 1 || f.askUser.calls[0].reqID != connReqID {
		t.Fatalf("connector approval callback not recorded: %+v", f.askUser.calls)
	}
	if got := f.askUser.calls[0].labels; len(got) != 1 || got[0] != "拒绝" {
		t.Fatalf("connector approval labels = %v, want [拒绝]", got)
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

func TestHandleInbound_BotAutomationApprovalDuplicateCallbackIdempotentAndAudited(t *testing.T) {
	f := newIMBotFixture(t)
	f.activeChat(t, "oc_a")
	ctx := context.Background()

	bot, err := f.q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: 1, Name: "approval-bot",
		MainWorkspaceID: sql.NullInt64{Int64: f.wsID, Valid: true},
		Status:          "active", Settings: "{}",
	})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	auto, err := f.q.CreateBotAutomation(ctx, store.CreateBotAutomationParams{
		BotID: bot.ID, OwnerType: "user", OwnerID: 1,
		ProjectID: sql.NullInt64{Int64: f.projectID, Valid: true},
		Name:      "approve", ScheduleSpec: "{}", TriggerSpec: "{}",
		ActionSpec: `{"type":"send_im_approval","message":"是否发布？"}`,
		Enabled:    1, Version: 1,
	})
	if err != nil {
		t.Fatalf("create automation: %v", err)
	}
	questions := `[{"question":"是否发布？","options":[{"label":"批准"},{"label":"拒绝"}]}]`
	var reqID int64
	if err := f.db.QueryRowContext(ctx,
		`INSERT INTO agent_ask_user_requests (workspace_id, owner_type, owner_id, session_id, questions_json, kind, metadata_json, status, decision_source, answers_json, requested_at, decided_at, expires_at)
		 VALUES (?, 'user', 1, 's', ?, 'bot_automation_approval', ?, 'answered', 'user', ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, ?) RETURNING id`,
		f.wsID, questions, `{"bot_id":`+itoa(bot.ID)+`}`,
		`[{"question":"是否发布？","labels":["批准"]}]`, time.Now().Add(time.Hour),
	).Scan(&reqID); err != nil {
		t.Fatalf("seed answered approval request: %v", err)
	}
	var runID int64
	if err := f.db.QueryRowContext(ctx,
		`INSERT INTO bot_automation_runs
		 (automation_id, bot_id, owner_type, owner_id, project_id, trigger_type, trigger_ref, idempotency_key, status, source_ref, details, approval_request_id, resume_context, started_at)
		 VALUES (?, ?, 'user', 1, ?, 'manual', 'manual', '', 'success', '', '{}', ?, '{}', CURRENT_TIMESTAMP) RETURNING id`,
		auto.ID, bot.ID, f.projectID, reqID,
	).Scan(&runID); err != nil {
		t.Fatalf("seed automation run: %v", err)
	}

	realAsk := NewAskUserService(f.db, nil, nil, time.Hour)
	f.svc.SetAskUserDecider(realAsk)
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: "oc_a", Kind: "action_callback",
		CallbackData: "askuser:" + itoa(reqID) + ":0", EventID: "cb-dup-1",
	})
	// A second tap on the same (already decided) card must be ignored.
	f.svc.HandleInbound(ctx, imbot.InboundEvent{
		ChannelID: f.channelID, ChatExtID: "oc_a", Kind: "action_callback",
		CallbackData: "askuser:" + itoa(reqID) + ":0", EventID: "cb-dup-2",
	})

	events, err := f.q.ListBotAuditEvents(ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: "user", OwnerID: 1, Limit: 50,
	})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	dups := 0
	for _, ev := range events {
		if ev.EventType == BotAuditEventAutomationApprovalDuplicate && ev.Outcome == BotAuditOutcomeDenied {
			dups++
			if ev.Reason == "" || ev.Details == "" {
				t.Fatalf("duplicate audit missing details: %+v", ev)
			}
		}
	}
	if dups < 2 {
		t.Fatalf("duplicate approval callback audits = %d, want >= 2: %+v", dups, events)
	}
	var status string
	if err := f.db.QueryRowContext(ctx, `SELECT status FROM bot_automation_runs WHERE id = ?`, runID).Scan(&status); err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if status != "success" {
		t.Fatalf("duplicate callbacks mutated run status to %q", status)
	}
}
