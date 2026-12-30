package agentproxy

import (
	"context"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
)

func waitTerminalAgentEvent(t *testing.T, ch chan event.OutputEvent) event.OutputEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == event.EventAgentDone || ev.Type == event.EventAgentFailed {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for terminal agent event")
			return event.OutputEvent{}
		}
	}
}

func TestSystemTurnEventFlag(t *testing.T) {
	t.Run("real user turn is not marked as system turn", func(t *testing.T) {
		ctx := context.Background()
		s := newTransientRetrySession(t)
		s.eventBus = event.NewBus()
		s.turnResultOverride = func() (string, bool) { return "真实回复", false }
		ch := s.eventBus.Subscribe()

		go s.SendLoop(ctx, ".", "1月4号和花王团队沟通UPMS升级方案", "")

		ev := waitTerminalAgentEvent(t, ch)
		if ev.Type != event.EventAgentDone {
			t.Fatalf("event type = %q, want agent_done", ev.Type)
		}
		if ev.SystemTurn {
			t.Fatal("real user turn must not be marked SystemTurn")
		}
	})

	t.Run("bot context update notice turn is marked as system turn", func(t *testing.T) {
		ctx := context.Background()
		s := newTransientRetrySession(t)
		s.eventBus = event.NewBus()
		s.turnResultOverride = func() (string, bool) {
			return "上下文已同步，当前无新的 IM 请求，等待你的下一步指示。", false
		}
		ch := s.eventBus.Subscribe()

		go s.SendLoop(ctx, ".", "<!-- niuniu:bot-context-update -->\n[系统通知] ctx", "")

		ev := waitTerminalAgentEvent(t, ch)
		if ev.Type != event.EventAgentDone {
			t.Fatalf("event type = %q, want agent_done", ev.Type)
		}
		if !ev.SystemTurn {
			t.Fatal("bot-context-update turn must be marked SystemTurn")
		}
	})

	t.Run("bot context update failure is marked as system turn", func(t *testing.T) {
		ctx := context.Background()
		s := newTransientRetrySession(t)
		s.eventBus = event.NewBus()
		s.turnResultOverride = func() (string, bool) { return "boom", true }
		ch := s.eventBus.Subscribe()

		go s.SendLoop(ctx, ".", "<!-- niuniu:bot-context-update -->\n[系统通知] ctx", "")

		ev := waitTerminalAgentEvent(t, ch)
		if ev.Type != event.EventAgentFailed {
			t.Fatalf("event type = %q, want agent_failed", ev.Type)
		}
		if !ev.SystemTurn {
			t.Fatal("failed bot-context-update turn must be marked SystemTurn")
		}
	})

	t.Run("autohost injected turn is marked as system turn", func(t *testing.T) {
		ctx := context.Background()
		s := newTransientRetrySession(t)
		s.eventBus = event.NewBus()
		s.turnResultOverride = func() (string, bool) { return "continue result", false }
		ch := s.eventBus.Subscribe()

		if err := s.Send(ctx, ".", "autohost continue prompt", "", true); err != nil {
			t.Fatalf("Send: %v", err)
		}
		s.finalizeSendLoopTurn(ctx, false, "continue result", false)

		ev := waitTerminalAgentEvent(t, ch)
		if ev.Type != event.EventAgentDone {
			t.Fatalf("event type = %q, want agent_done", ev.Type)
		}
		if !ev.SystemTurn {
			t.Fatal("autohost injected turn must be marked SystemTurn")
		}
	})
}
