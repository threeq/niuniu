package service

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// IMBotDispatcher subscribes to the in-process event bus and pushes outbound
// notifications to the IM chats of the affected project (Feishu/Lark WS long
// connection Push — LAN-friendly, no public URL). It is the outbound half of
// the W1 end-to-end path: an agent finishes / needs approval -> the bound
// project's active chats get a de-jargonized message.
type IMBotDispatcher struct {
	bus      *event.Bus
	q        *store.Queries
	svc      *IMBotService
	adapters map[imbot.ChannelType]imbot.ChannelAdapter

	mu sync.Mutex
	// ch/stop/done are guarded by mu.
	ch   chan event.OutputEvent
	stop chan struct{}
	done chan struct{}
}

// NewIMBotDispatcher builds a dispatcher. svc supplies credential decryption
// (decrypt only happens in the service layer).
func NewIMBotDispatcher(bus *event.Bus, q *store.Queries, svc *IMBotService, adapters map[imbot.ChannelType]imbot.ChannelAdapter) *IMBotDispatcher {
	return &IMBotDispatcher{bus: bus, q: q, svc: svc, adapters: adapters}
}

// Start subscribes to the bus and runs the dispatch loop until Stop.
func (d *IMBotDispatcher) Start() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ch != nil {
		return
	}
	d.ch = d.bus.Subscribe()
	d.stop = make(chan struct{})
	d.done = make(chan struct{})
	go d.loop(d.ch, d.stop, d.done)
	slog.Info("imbot: dispatcher started")
}

// Stop unsubscribes and waits for the loop to exit.
func (d *IMBotDispatcher) Stop() {
	d.mu.Lock()
	ch, stop, done := d.ch, d.stop, d.done
	d.ch, d.stop, d.done = nil, nil, nil
	d.mu.Unlock()
	if ch == nil {
		return
	}
	close(stop)
	d.bus.Unsubscribe(ch)
	<-done

}

func (d *IMBotDispatcher) loop(ch chan event.OutputEvent, stop, done chan struct{}) {
	defer close(done)
	for {
		select {
		case <-stop:
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			d.handle(ev, stop)
		}
	}
}

// maxOutboundLen caps a forwarded agent reply so a long answer never trips a
// platform message-size limit (Telegram ~4096; keep headroom for the title).
const maxOutboundLen = 3500

// failureDetailMaxRunes bounds the failure reason carried into a chat. An agent
// failure can be a multi-screen stack trace; the first few hundred runes hold the
// part someone can act on, and the rest would bury it.
const failureDetailMaxRunes = 300

// interestedIn reports whether an event type should reach IM chats. Streaming
// text/tool noise is ignored; only meaningful lifecycle/interaction events.
// EventAgentDone now carries the agent's real final reply (proxy publishes the
// turn's last assistant text) — that is the primary per-turn chat message.
// EventAgentFailed is the same turn's other outcome and must be forwarded too
// (issue #680): without it a crashed agent looks exactly like a working one,
// because the only visible change is the 🐂 marker disappearing.
// EventWorkspaceCompleted is intentionally NOT forwarded: it would double up on
// the agent_done reply and re-create the old "『…』已完成" spam.
func interestedIn(t string) bool {
	switch t {
	case event.EventAgentDone,
		event.EventAgentFailed,
		event.EventScheduleTrigger,
		event.EventGateDone,
		event.EventAskUserRequest,
		event.EventPermissionRequest:
		return true
	}
	return false
}

func (d *IMBotDispatcher) handle(ev event.OutputEvent, _ <-chan struct{}) {
	if !interestedIn(ev.Type) || ev.WorkspaceId == 0 {
		return
	}
	ctx := context.Background()
	d.handleBotWorkspaceEvent(ctx, ev)
}

// handleBotWorkspaceEvent routes events for Bot-owned workspaces (hidden main
// conversation or Bot task workspaces) to the Bot's chat bindings. Task
// completion/failure also updates the task status and pushes the result to the
// notify bindings (plus the originating task binding stored in metadata).
func (d *IMBotDispatcher) handleBotWorkspaceEvent(ctx context.Context, ev event.OutputEvent) bool {
	if d.svc == nil || d.svc.bots == nil {
		return false
	}
	// Server-synthesized turns (autohost / bot-context-update) are not user
	// replies: never consume a pending IM origin, emit an IM message, or
	// finalize a Bot task on their outcome.
	if ev.SystemTurn {
		return true
	}
	// A finished agent turn clears any "processing" marker placed on the inbound
	// message that triggered it (both main and task workspaces).
	if ev.Type == event.EventAgentDone || ev.Type == event.EventAgentFailed {
		d.svc.clearProcessingReactions(ctx, ev.WorkspaceId)
	}
	wsRef := sql.NullInt64{Int64: ev.WorkspaceId, Valid: true}
	if task, terr := d.q.GetBotTaskByWorkspace(ctx, wsRef); terr == nil {
		// A stopped task consumes late agent outcomes without overwriting its
		// cancelled status or pushing a stale result to IM bindings.
		if task.Status == BotTaskStatusCancelled {
			return true
		}
		bot, berr := d.q.GetBot(ctx, task.BotID)
		if berr != nil || bot.OwnerType != task.OwnerType || bot.OwnerID != task.OwnerID {
			return false
		}
		owner := OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}
		eventKind := ""
		switch ev.Type {
		case event.EventAgentDone:
			updated, uerr := d.q.UpdateBotTaskStatusIfActive(ctx, store.UpdateBotTaskStatusIfActiveParams{Status: BotTaskStatusDone, ID: task.ID})
			if uerr == nil {
				task = updated
			} else if fresh, ferr := d.q.GetBotTask(ctx, task.ID); ferr == nil && fresh.Status == BotTaskStatusCancelled {
				return true
			}
			eventKind = "result_done"
		case event.EventAgentFailed:
			updated, uerr := d.q.UpdateBotTaskStatusIfActive(ctx, store.UpdateBotTaskStatusIfActiveParams{Status: BotTaskStatusFailed, ID: task.ID})
			if uerr == nil {
				task = updated
			} else if fresh, ferr := d.q.GetBotTask(ctx, task.ID); ferr == nil && fresh.Status == BotTaskStatusCancelled {
				return true
			}
			eventKind = "result_failed"
		}
		text, buttons := renderOutbound(ev, task.ID, task.Title)
		if text == "" {
			return true
		}
		if origin, hasOrigin := taskIMOrigin(task); hasOrigin {
			// IM-triggered task: report the result back only to its originating
			// chat/thread/binding, honoring the snapshotted reply_policy.
			if ev.Type == event.EventAgentDone || ev.Type == event.EventAgentFailed {
				policy := d.svc.resolveTaskReplyPolicy(ctx, owner, bot, task, origin)
				if policy == BotReplyPolicyNone {
					return true
				}
				if origin.Delegated {
					// A task delegated by an IM-triggered main conversation must
					// not push its result to IM directly: the main conversation is
					// the single outward speaker. Feed the result back into it so
					// its reply is the only IM message.
					d.svc.routeDelegatedTaskResult(ctx, owner, bot, task, origin, eventKind, ev.Content, eventTurnRef(ev))
					return true
				}
				key := botTaskResultKey(task, eventKind, eventTurnRef(ev), ev.Content, origin)
				if err := d.svc.enqueueOriginOutbound(ctx, owner, bot, origin, text, buttons, "task_result", key, true); err != nil {
					slog.Warn("imbot: bot task origin result push failed", "bot", bot.ID, "task", task.ID, "event", eventKind, "error", err)
				}
				return true
			}
			// Interaction events (permission/ask_user/...) must reach the chat that
			// started the task even when reply_policy is none — otherwise the task
			// blocks forever waiting for an answer nobody sees.
			key := fmt.Sprintf("task-interaction:%d:%s:%s:%s", task.ID, ev.Type, eventTurnRef(ev), origin.targetKey())
			if err := d.svc.enqueueOriginOutbound(ctx, owner, bot, origin, text, buttons, "task_interaction", key, true); err != nil {
				slog.Warn("imbot: bot task origin interaction push failed", "bot", bot.ID, "task", task.ID, "event", eventKind, "error", err)
			}
			return true
		}
		bindings := d.svc.botTaskNotificationBindings(ctx, owner, bot, &task)
		if len(bindings) > 0 {
			if _, serr := d.svc.sendToBotBindings(ctx, owner, bot, bindings, text, buttons); serr != nil {
				slog.Warn("imbot: bot task result push failed", "bot", bot.ID, "task", task.ID, "event", eventKind, "error", serr)
			}
		}
		return true
	}
	bot, berr := d.q.GetBotByMainWorkspace(ctx, wsRef)
	if berr != nil {
		return false
	}
	owner := OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}
	text, buttons := renderOutbound(ev, 0, bot.Name)
	if text == "" {
		return true
	}
	// Main conversation replies are point-to-point: route to the chat/thread
	// that produced this turn only. The pending origin is consumed on turn end
	// (agent_done/agent_failed) and peeked for mid-turn interaction cards. With
	// no recorded IM origin (e.g. a WebUI-initiated turn) nothing is broadcast
	// to IM bindings.
	consume := ev.Type == event.EventAgentDone || ev.Type == event.EventAgentFailed
	origin, hasOrigin := d.svc.popPendingMainOrigin(ctx, ev.WorkspaceId, consume)
	if !hasOrigin {
		slog.Debug("imbot: main conversation event without IM origin; not broadcasting", "workspace", ev.WorkspaceId, "type", ev.Type)
		return true
	}
	key := fmt.Sprintf("main:%d:%s:%s:%s", ev.WorkspaceId, ev.Type, eventTurnRef(ev), origin.targetKey())
	if err := d.svc.enqueueOriginOutbound(ctx, owner, bot, origin, text, buttons, "main_reply", key, true); err != nil {
		slog.Warn("imbot: bot main conversation reply push failed", "bot", bot.ID, "workspace", ev.WorkspaceId, "error", err)
	}
	return true
}

// outboundTitle is the `#<id> <名字>` line prefixed on every outbound message so
// the user can tell which conversation (workspace/task) it came from — and can
// reply `#<id>` to switch back to it (see parseHashSwitch). The full title is
// shown (no length cap); the `#<id>` prefix has no space so it matches the reply
// syntax verbatim.
func outboundTitle(issueID int64, issueTitle string) string {
	return formatTaskRef(issueID, issueTitle)
}

// formatTaskRef renders the `#<id> <标题>` reference shared by the outbound header
// and the new-conversation task marker. The full title is shown (no length cap);
// a blank title falls back to "任务". The `#<id>` prefix has no space so it
// matches the `#<id>` reply-to-switch syntax verbatim.
func formatTaskRef(issueID int64, issueTitle string) string {
	title := strings.TrimSpace(issueTitle)
	if title == "" {
		title = "任务"
	}
	return "#" + strconv.FormatInt(issueID, 10) + " " + title
}

// truncateOutbound bounds a forwarded reply to maxOutboundLen runes, appending a
// marker so a clipped answer is obviously incomplete rather than silently cut.
func truncateOutbound(s string) string {
	r := []rune(s)
	if len(r) <= maxOutboundLen {
		return s
	}
	return string(r[:maxOutboundLen]) + "\n…（内容较长已截断，完整结果请到牛牛里查看）"
}

// renderOutbound turns a bus event into the message pushed to IM. Every message
// is titled with `#<id> <名字>` (outboundTitle). EventAgentDone forwards the
// agent's real reply verbatim (below the title); the rest are de-jargonized
// interaction/lifecycle lines. For a permission request it also returns the
// approve/deny buttons whose callback payloads the inbound handler decodes back
// into a PermissionService.Decide (the W2 permission闭环).
func renderOutbound(ev event.OutputEvent, issueID int64, issueTitle string) (string, []imbot.Button) {
	header := sanitizeOutboundText(outboundTitle(issueID, issueTitle))
	switch ev.Type {
	case event.EventAgentDone:
		body := strings.TrimSpace(sanitizeOutboundText(ev.Content))
		if body == "" || body == "completed" {
			body = "✅ 已处理完成。"
		}
		return header + "\n\n" + truncateOutbound(body), nil
	case event.EventAgentFailed:
		// The failure REASON is the actionable part — a CLI/auth/provider message
		// tells someone what to fix, while a generic "出错了" only tells them to go
		// look somewhere else. Same reasoning as the employee's
		// reportAnalysisTrouble, which carries its cause for exactly this reason.
		//
		// Clipped rather than truncated to the full outbound budget: an agent failure
		// can carry a very long stack trace, and a wall of it in a group chat buries
		// the one line that matters.
		body := clipDetail(sanitizeOutboundText(ev.Content), failureDetailMaxRunes)
		if body == "" {
			return header + "\n\n❌ 执行失败了，请到牛牛里查看详情。", nil
		}
		return header + "\n\n❌ 执行失败了。原因：" + body + "\n\n详情请到牛牛里查看。", nil
	case event.EventScheduleTrigger:
		return header + "\n\n⏰ 定时任务已触发。", nil
	case event.EventGateDone:
		// Informative result instead of a bare "检查已完成": pass/fail + failure count
		// so the user knows whether to look, without opening 牛牛.
		if ev.GateDone != nil && !ev.GateDone.Passed {
			n := ev.GateDone.FailureCount
			if n <= 0 {
				n = 1
			}
			return header + "\n\n🔎 检查未通过，发现 " + strconv.Itoa(n) + " 处问题，请到牛牛里查看详情。", nil
		}
		return header + "\n\n✅ 检查通过。", nil
	case event.EventAskUserRequest:
		text, buttons := renderAskUser(header, ev)
		return sanitizeOutboundText(text), buttons
	case event.EventPermissionRequest:
		if ev.PermissionRequest == nil || ev.PermissionRequest.RequestID <= 0 {
			// No decidable request id — fall back to a "go check in 牛牛" nudge.
			return header + "\n\n🔐 请求执行一项操作，请到牛牛里批准或拒绝。", nil
		}
		id := strconv.FormatInt(ev.PermissionRequest.RequestID, 10)
		text := header + "\n\n🔐 想执行一项操作"
		if tool := strings.TrimSpace(ev.PermissionRequest.ToolName); tool != "" {
			text += "（" + tool + "）"
		}
		text += "，允许吗？"
		buttons := []imbot.Button{
			{Label: "允许", Value: "permission:approve:" + id},
			{Label: "始终允许", Value: "permission:always:" + id},
			{Label: "拒绝", Value: "permission:deny:" + id},
		}
		return text, buttons
	}
	return "", nil
}

// maxAskUserButtons caps how many option buttons a pushed ask-user card carries;
// beyond it (or for multi-question / multi-select requests) the card degrades to a
// "go answer in 牛牛" nudge rather than rendering an unwieldy button wall.
const maxAskUserButtons = 10

// renderAskUser turns an ask_user request into a question card with one tappable
// button per option — the in-IM answer path. It only handles the common shape
// (exactly one single-select question with a manageable option count); anything
// richer (several questions, multi-select) still routes the user to 牛牛, since a
// flat button row cannot express it faithfully.
func renderAskUser(header string, ev event.OutputEvent) (string, []imbot.Button) {
	nudge := header + "\n\n❓ 需要你的确认，请到牛牛里查看。"
	d := ev.AskUserRequest
	if d == nil || d.RequestID <= 0 || len(d.Questions) != 1 {
		return nudge, nil
	}
	q := d.Questions[0]
	if q.MultiSelect || len(q.Options) == 0 || len(q.Options) > maxAskUserButtons {
		return nudge, nil
	}
	id := strconv.FormatInt(d.RequestID, 10)
	text := header + "\n\n❓ "
	if h := strings.TrimSpace(q.Header); h != "" {
		text += "[" + h + "] "
	}
	text += strings.TrimSpace(q.Question)
	buttons := make([]imbot.Button, 0, len(q.Options))
	for i, opt := range q.Options {
		label := strings.TrimSpace(opt.Label)
		if label == "" {
			continue
		}
		buttons = append(buttons, imbot.Button{Label: label, Value: "askuser:" + id + ":" + strconv.Itoa(i)})
	}
	if len(buttons) == 0 {
		return nudge, nil
	}
	return text, buttons
}
