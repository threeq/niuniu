package agentproxy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

func newBotContextTestProxy(t *testing.T) (*AgentProxy, *store.Queries, store.Session, *stubBotContextResolver) {
	t.Helper()
	ctx := context.Background()
	q := setupDispatchDB(t)
	dir := t.TempDir()
	ws, err := createTestSession(ctx, q, store.CreateSessionParams{
		Title: "bot-notice", Path: dir, Status: "created", OwnerType: "user", CliType: "claude",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	resolver := &stubBotContextResolver{prompt: "## SOUL-core\n\nP0", digest: "d0"}
	p := NewAgentProxy(q, nil)
	t.Cleanup(p.Stop)
	p.SetBotContextResolver(resolver)
	return p, q, ws, resolver
}

func setResolverContext(resolver *stubBotContextResolver, label, digest string) {
	resolver.prompt = "## SOUL-core\n\n" + label
	resolver.digest = digest
}

func TestRefreshBotContext_NoticeMatrix(t *testing.T) {
	t.Run("no live session writes files only", func(t *testing.T) {
		ctx := context.Background()
		p, q, ws, resolver := newBotContextTestProxy(t)
		setResolverContext(resolver, "P1", "d1")
		res, err := p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext: %v", err)
		}
		if !res.Refreshed || res.LiveSession || res.Queued || res.Pending {
			t.Fatalf("unexpected no-session result: %+v", res)
		}
		data, err := os.ReadFile(filepath.Join(ws.Path, "CLAUDE.md"))
		if err != nil || !strings.Contains(string(data), "P1") {
			t.Fatalf("instruction file not refreshed: %v %q", err, string(data))
		}
		items, _ := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
		if len(items) != 0 {
			t.Fatalf("no-session refresh must not queue notices: %+v", items)
		}
	})

	t.Run("live idle holds pending notice and dedupes digest", func(t *testing.T) {
		ctx := context.Background()
		p, q, ws, resolver := newBotContextTestProxy(t)
		sess, err := p.GetOrStartSession(ctx, ws.ID, 0)
		if err != nil {
			t.Fatalf("GetOrStartSession: %v", err)
		}
		sess.markBotContextNotified("d0")

		setResolverContext(resolver, "P1", "d1")
		res, err := p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext idle: %v", err)
		}
		if !res.LiveSession || !res.Pending || res.Queued {
			t.Fatalf("unexpected idle result: %+v", res)
		}
		// Same digest again: must not re-pend or queue.
		res, err = p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext dedupe: %v", err)
		}
		if res.Pending || res.Queued {
			t.Fatalf("same digest must not notify again: %+v", res)
		}
		notice := sess.takePendingBotContextNotice()
		if !strings.Contains(notice, "P1") || !strings.Contains(notice, "d1") {
			t.Fatalf("pending notice missing P1/d1: %q", notice)
		}

		// A newer digest while pending is still unconsumed replaces the notice.
		setResolverContext(resolver, "P2", "d2")
		res, err = p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext idle P2: %v", err)
		}
		if !res.Pending || res.Queued {
			t.Fatalf("expected pending for d2, got %+v", res)
		}
		notice = sess.takePendingBotContextNotice()
		if !strings.Contains(notice, "P2") || strings.Contains(notice, "P1") {
			t.Fatalf("pending notice not coalesced to latest digest: %q", notice)
		}
		items, _ := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
		if len(items) != 0 {
			t.Fatalf("idle refresh must not queue notices: %+v", items)
		}
	})

	t.Run("live busy coalesces repeated refreshes into one queue item", func(t *testing.T) {
		ctx := context.Background()
		p, q, ws, resolver := newBotContextTestProxy(t)
		sess, err := p.GetOrStartSession(ctx, ws.ID, 0)
		if err != nil {
			t.Fatalf("GetOrStartSession: %v", err)
		}
		sess.markBotContextNotified("d0")
		sess.mu.Lock()
		sess.running = true
		sess.status = StatusRunning
		sess.mu.Unlock()
		t.Cleanup(func() {
			sess.mu.Lock()
			sess.running = false
			sess.status = StatusIdle
			sess.mu.Unlock()
		})

		var firstID int64
		for i := 1; i <= 3; i++ {
			label := "BUSY-" + string(rune('0'+i))
			digest := "dbusy" + string(rune('0'+i))
			setResolverContext(resolver, label, digest)
			res, err := p.RefreshBotContext(ctx, ws.ID)
			if err != nil {
				t.Fatalf("RefreshBotContext busy #%d: %v", i, err)
			}
			if !res.LiveSession || !res.Queued || res.QueueID <= 0 {
				t.Fatalf("busy #%d: expected queued notice, got %+v", i, res)
			}
			if i == 1 {
				firstID = res.QueueID
			} else if res.QueueID != firstID {
				t.Fatalf("busy #%d: expected coalesced queueId %d, got %d", i, firstID, res.QueueID)
			}
			items, err := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
			if err != nil {
				t.Fatalf("ListSessionSessionSessionQueueItems: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("busy #%d: expected exactly 1 coalesced notice, got %d: %+v", i, len(items), items)
			}
			if !strings.Contains(items[0].Content, label) || !strings.Contains(items[0].Content, digest) {
				t.Fatalf("busy #%d: queued notice not updated to latest: %q", i, items[0].Content)
			}
		}

		// Same digest again while busy: no new update/queue.
		res, err := p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext busy dedupe: %v", err)
		}
		if res.Queued || res.Pending {
			t.Fatalf("same digest while busy must not notify again: %+v", res)
		}
		items, _ := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
		if len(items) != 1 {
			t.Fatalf("same digest must keep one queued notice, got %d", len(items))
		}

		// The loop dequeued the notice (now processing it): a newer digest must
		// create a fresh queue item instead of being dropped by stale tracking.
		if _, err := q.SessionDequeueMessage(ctx, ws.ID); err != nil {
			t.Fatalf("SessionDequeueMessage: %v", err)
		}
		setResolverContext(resolver, "BUSY-4", "dbusy4")
		res, err = p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext after dequeue: %v", err)
		}
		if !res.Queued || res.QueueID <= 0 || res.QueueID == firstID {
			t.Fatalf("expected fresh queue item after prior notice was dequeued: %+v (oldID=%d)", res, firstID)
		}
		items, _ = q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
		if len(items) != 1 || !strings.Contains(items[0].Content, "BUSY-4") {
			t.Fatalf("fresh notice missing BUSY-4: %+v", items)
		}

		// Rewriting the instruction file (changed=true) for the SAME digest must
		// not enqueue another notice.
		if err := os.WriteFile(filepath.Join(ws.Path, "CLAUDE.md"), []byte("tampered"), 0o644); err != nil {
			t.Fatalf("tamper CLAUDE.md: %v", err)
		}
		res, err = p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext changed same digest: %v", err)
		}
		if !res.PromptChanged {
			t.Fatalf("expected file repair to report PromptChanged: %+v", res)
		}
		if res.Queued || res.Pending {
			t.Fatalf("changed=true with same digest must not enqueue duplicate notice: %+v", res)
		}
		items, _ = q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
		if len(items) != 1 {
			t.Fatalf("expected still one queued notice, got %d", len(items))
		}
	})

	t.Run("loop ended writes pending not queue", func(t *testing.T) {
		ctx := context.Background()
		p, q, ws, resolver := newBotContextTestProxy(t)
		sess, err := p.GetOrStartSession(ctx, ws.ID, 0)
		if err != nil {
			t.Fatalf("GetOrStartSession: %v", err)
		}
		sess.markBotContextNotified("d0")
		sess.mu.Lock()
		sess.running = false
		sess.status = StatusIdle
		sess.mu.Unlock()

		setResolverContext(resolver, "AFTER-END", "dend")
		res, err := p.RefreshBotContext(ctx, ws.ID)
		if err != nil {
			t.Fatalf("RefreshBotContext after loop end: %v", err)
		}
		if !res.LiveSession || !res.Pending || res.Queued {
			t.Fatalf("loop-ended refresh must hold pending notice, got %+v", res)
		}
		items, _ := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
		if len(items) != 0 {
			t.Fatalf("loop-ended refresh must not enqueue into dead queue: %+v", items)
		}
		if notice := sess.takePendingBotContextNotice(); !strings.Contains(notice, "AFTER-END") {
			t.Fatalf("pending notice missing AFTER-END: %q", notice)
		}
	})

	t.Run("concurrent refreshes while busy enqueue exactly one notice", func(t *testing.T) {
		ctx := context.Background()
		p, q, ws, resolver := newBotContextTestProxy(t)
		sess, err := p.GetOrStartSession(ctx, ws.ID, 0)
		if err != nil {
			t.Fatalf("GetOrStartSession: %v", err)
		}
		sess.markBotContextNotified("d0")
		sess.mu.Lock()
		sess.running = true
		sess.status = StatusRunning
		sess.mu.Unlock()
		t.Cleanup(func() {
			sess.mu.Lock()
			sess.running = false
			sess.status = StatusIdle
			sess.mu.Unlock()
		})
		setResolverContext(resolver, "CONCURRENT", "dconc")

		const workers = 8
		var wg sync.WaitGroup
		var queuedCount int32
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, rerr := p.RefreshBotContext(ctx, ws.ID)
				if rerr != nil {
					errs <- rerr
					return
				}
				if res.Queued {
					atomic.AddInt32(&queuedCount, 1)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("RefreshBotContext concurrent: %v", err)
		}
		if got := atomic.LoadInt32(&queuedCount); got != 1 {
			t.Fatalf("exactly one concurrent refresh may report Queued, got %d", got)
		}
		items, err := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
		if err != nil {
			t.Fatalf("ListSessionSessionSessionQueueItems: %v", err)
		}
		if len(items) != 1 || !strings.Contains(items[0].Content, "CONCURRENT") {
			t.Fatalf("expected exactly one coalesced notice, got %d items: %+v", len(items), items)
		}
	})
}

// TestRefreshBotContext_BusyCoalesceRepeated runs the busy coalescing cycle
// repeatedly to catch flaky duplicate/stale tracking behavior.
func TestRefreshBotContext_BusyCoalesceRepeated(t *testing.T) {
	ctx := context.Background()
	p, q, ws, resolver := newBotContextTestProxy(t)
	sess, err := p.GetOrStartSession(ctx, ws.ID, 0)
	if err != nil {
		t.Fatalf("GetOrStartSession: %v", err)
	}
	sess.markBotContextNotified("d0")
	sess.mu.Lock()
	sess.running = true
	sess.status = StatusRunning
	sess.mu.Unlock()
	t.Cleanup(func() {
		sess.mu.Lock()
		sess.running = false
		sess.status = StatusIdle
		sess.mu.Unlock()
	})

	for cycle := 0; cycle < 15; cycle++ {
		var wantID int64
		for write := 0; write < 4; write++ {
			label := "CYCLE-" + strings.Repeat("X", cycle+1) + "-W" + string(rune('0'+write))
			digest := "dc" + string(rune('a'+cycle)) + string(rune('0'+write))
			setResolverContext(resolver, label, digest)
			res, err := p.RefreshBotContext(ctx, ws.ID)
			if err != nil {
				t.Fatalf("cycle %d write %d: %v", cycle, write, err)
			}
			if !res.Queued || res.QueueID <= 0 {
				t.Fatalf("cycle %d write %d: expected queued, got %+v", cycle, write, res)
			}
			if write == 0 {
				wantID = res.QueueID
			} else if res.QueueID != wantID {
				t.Fatalf("cycle %d write %d: queueId changed %d -> %d", cycle, write, wantID, res.QueueID)
			}
			items, err := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
			if err != nil {
				t.Fatalf("ListSessionSessionSessionQueueItems: %v", err)
			}
			if len(items) != 1 || !strings.Contains(items[0].Content, label) {
				t.Fatalf("cycle %d write %d: expected single latest notice, got %d items", cycle, write, len(items))
			}
		}
		if _, err := q.SessionDequeueMessage(ctx, ws.ID); err != nil {
			t.Fatalf("cycle %d SessionDequeueMessage: %v", cycle, err)
		}
	}
}
