package agentproxy

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
)

type blockingDoneHook struct {
	session *WorkspaceSession
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	sawRun  []bool
	mu      sync.Mutex
}

func (h *blockingDoneHook) OnAgentEvent(_ context.Context, _ int64, eventType string) {
	h.mu.Lock()
	if h.session != nil {
		h.session.mu.Lock()
		h.sawRun = append(h.sawRun, h.session.running)
		h.session.mu.Unlock()
	}
	h.mu.Unlock()
	if eventType == "done" {
		h.once.Do(func() { close(h.entered) })
		<-h.release
	}
}

type observedStatusHook struct {
	session *WorkspaceSession
	mu      sync.Mutex
	events  []string
	running []bool
}

func (h *observedStatusHook) OnAgentEvent(_ context.Context, _ int64, eventType string) {
	h.mu.Lock()
	h.events = append(h.events, eventType)
	if h.session != nil {
		h.session.mu.Lock()
		h.running = append(h.running, h.session.running)
		h.session.mu.Unlock()
	}
	h.mu.Unlock()
}

func (h *observedStatusHook) snapshot() ([]string, []bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.events...), append([]bool(nil), h.running...)
}

func waitAgentDone(t *testing.T, ch chan event.OutputEvent, timeout time.Duration) event.OutputEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-ch:
			if ev.Type == event.EventAgentDone {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for agent_done")
			return event.OutputEvent{}
		}
	}
}

func sessionRunning(s *WorkspaceSession) (bool, SessionStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running, s.status
}

// TestSendLoopReleasesRunningBeforeAgentDonePublication is the regression guard
// for the agent_done vs SendLoop running=false race: finalize must clear
// running BEFORE the status hook / agent_done event are published, and a
// message arriving in that window must start a fresh loop immediately instead
// of being queued into the exiting loop.
func TestSendLoopReleasesRunningBeforeAgentDonePublication(t *testing.T) {
	ctx := context.Background()
	s := newTransientRetrySession(t)
	s.eventBus = event.NewBus()
	hook := &blockingDoneHook{
		session: s,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	s.statusHook = hook

	var turns int32
	s.turnResultOverride = func() (string, bool) {
		n := atomic.AddInt32(&turns, 1)
		return fmt.Sprintf("reply-%d", n), false
	}

	ch := s.eventBus.Subscribe()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.SendLoop(ctx, ".", "first message", "")
	}()

	select {
	case <-hook.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("status hook did not fire")
	}

	// By the time the terminal status hook runs, loop ownership must already
	// have been released.
	if running, status := sessionRunning(s); running || status != StatusIdle {
		t.Fatalf("running/status not released before status hook/publication: running=%v status=%v", running, status)
	}

	// Message sent while the old loop is still publishing agent_done: it must
	// NOT be queued behind the dying loop.
	queued, _, err := s.Enqueue(ctx, "second message", "")
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if queued {
		t.Fatal("message sent after loop ownership release must not queue behind the exiting loop")
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.SendLoop(ctx, ".", "second message", "")
	}()

	// Let the first loop finish publishing; the second loop must then run.
	close(hook.release)

	ev1 := waitAgentDone(t, ch, 5*time.Second)
	if ev1.Content != "reply-1" {
		t.Fatalf("first agent_done content = %q, want reply-1", ev1.Content)
	}
	ev2 := waitAgentDone(t, ch, 5*time.Second)
	if ev2.Content != "reply-2" {
		t.Fatalf("second agent_done content = %q, want reply-2", ev2.Content)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SendLoop goroutines did not finish")
	}
	if got := atomic.LoadInt32(&turns); got != 2 {
		t.Fatalf("turns = %d, want 2", got)
	}
	items, err := s.q.ListSessionSessionSessionQueueItems(ctx, s.workspaceID)
	if err != nil {
		t.Fatalf("ListSessionSessionSessionQueueItems: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected empty queue, got %+v", items)
	}
	hook.mu.Lock()
	saw := append([]bool(nil), hook.sawRun...)
	hook.mu.Unlock()
	if len(saw) == 0 || saw[0] {
		t.Fatalf("status hook observed running=%v; must be false before publication", saw)
	}
}

// TestAgentDoneImmediateSendRepeated stresses the exact event-consumer pattern:
// the moment agent_done is received, send the next message immediately without
// waiting for session idle. Repeated runs must never drop/delay the follow-up.
func TestAgentDoneImmediateSendRepeated(t *testing.T) {
	ctx := context.Background()
	s := newTransientRetrySession(t)
	s.eventBus = event.NewBus()
	s.statusHook = &observedStatusHook{session: s}

	var turns int32
	s.turnResultOverride = func() (string, bool) {
		n := atomic.AddInt32(&turns, 1)
		return fmt.Sprintf("reply-%d", n), false
	}

	const iterations = 20
	ch := s.eventBus.Subscribe()
	var wg sync.WaitGroup

	send := func(msg string) {
		queued, _, err := s.Enqueue(ctx, msg, "")
		if err != nil {
			t.Fatalf("Enqueue(%q): %v", msg, err)
		}
		if queued {
			t.Fatalf("Enqueue(%q) unexpectedly queued while idle", msg)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.SendLoop(ctx, ".", msg, "")
		}()
	}

	send("message-0")
	for i := 0; i < iterations; i++ {
		ev := waitAgentDone(t, ch, 5*time.Second)
		if ev.Content == "" {
			t.Fatalf("iteration %d: empty agent_done content", i)
		}
		if running, _ := sessionRunning(s); running {
			t.Fatalf("iteration %d: running must be false when agent_done is observed", i)
		}
		if i+1 < iterations {
			send(fmt.Sprintf("message-%d", i+1))
		}
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("SendLoop goroutines did not finish")
	}
	if got := atomic.LoadInt32(&turns); got != iterations {
		t.Fatalf("turns = %d, want %d", got, iterations)
	}
	items, err := s.q.ListSessionSessionSessionQueueItems(ctx, s.workspaceID)
	if err != nil {
		t.Fatalf("ListSessionSessionSessionQueueItems: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected empty queue after immediate sends, got %d items", len(items))
	}
}

// TestFinalizeSendLoopTurnForLoopDrainsRacedMessage: a message that managed to
// enter the DB queue just before loop ownership was released must be handed
// back to SendLoop for draining, not stranded.
func TestFinalizeSendLoopTurnForLoopDrainsRacedMessage(t *testing.T) {
	ctx := context.Background()
	s := newTransientRetrySession(t)
	s.eventBus = event.NewBus()
	hook := &observedStatusHook{session: s}
	s.statusHook = hook

	s.mu.Lock()
	s.loopGen = 1
	s.running = true
	s.status = StatusRunning
	s.mu.Unlock()

	queued, _, err := s.Enqueue(ctx, "raced message", "")
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if !queued {
		t.Fatal("precondition: Enqueue while running must queue")
	}

	ch := s.eventBus.Subscribe()
	continued, next, _ := s.finalizeSendLoopTurnForLoop(ctx, 1, false, "done-1", false)
	if !continued || next != "raced message" {
		t.Fatalf("expected finalize to hand back raced message: continued=%v next=%q", continued, next)
	}
	if running, status := sessionRunning(s); !running || status != StatusRunning {
		t.Fatalf("loop must keep ownership while draining raced message: running=%v status=%v", running, status)
	}
	select {
	case ev := <-ch:
		t.Fatalf("agent_done must not publish while a raced message is being drained: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
	if events, _ := hook.snapshot(); len(events) != 0 {
		t.Fatalf("status hook fired before final end: %v", events)
	}

	// Queue now empty: finalize releases ownership then publishes.
	continued, _, _ = s.finalizeSendLoopTurnForLoop(ctx, 1, false, "done-2", false)
	if continued {
		t.Fatal("empty queue must end the loop")
	}
	if running, status := sessionRunning(s); running || status != StatusIdle {
		t.Fatalf("running/status must be released before publication: running=%v status=%v", running, status)
	}
	ev := waitAgentDone(t, ch, 2*time.Second)
	if ev.Content != "done-2" {
		t.Fatalf("agent_done content = %q, want done-2", ev.Content)
	}
	events, runningAtHook := hook.snapshot()
	if len(events) != 1 || events[0] != "done" {
		t.Fatalf("status hook events = %v, want [done]", events)
	}
	if len(runningAtHook) != 1 || runningAtHook[0] {
		t.Fatalf("status hook observed running=%v, want false", runningAtHook)
	}
}
