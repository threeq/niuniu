package agentproxy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

type stubBotContextResolver struct {
	prompt string
	digest string
	files  []BotContextFile
}

func (s *stubBotContextResolver) WorkspaceBotContext(_ context.Context, _ int64) (*BotContextData, error) {
	return &BotContextData{Prompt: s.prompt, Digest: s.digest, Files: s.files}, nil
}

func TestRefreshBotContext_WritesInstructionFileAndNotifiesLiveSession(t *testing.T) {
	ctx := context.Background()
	q := setupDispatchDB(t)
	dir := t.TempDir()
	ws, err := createTestSession(ctx, q, store.CreateSessionParams{
		Title: "bot-refresh", Path: dir, Status: "created", OwnerType: "user", CliType: "claude",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	resolver := &stubBotContextResolver{prompt: "## SOUL-core\n\nV1", digest: "d1"}
	p := NewAgentProxy(q, nil)
	t.Cleanup(p.Stop)
	p.SetBotContextResolver(resolver)

	// No live session: refresh writes the managed block to CLAUDE.md only.
	res, err := p.RefreshBotContext(ctx, ws.ID)
	if err != nil {
		t.Fatalf("RefreshBotContext: %v", err)
	}
	if !res.Refreshed || !res.PromptChanged || res.LiveSession || res.Digest != "d1" {
		t.Fatalf("unexpected no-session result: %+v", res)
	}
	file := filepath.Join(dir, "CLAUDE.md")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	if !strings.Contains(string(data), "V1") || !strings.Contains(string(data), BotContextBlockBegin) {
		t.Fatalf("CLAUDE.md missing refreshed block:\n%s", data)
	}

	// Idle live session: the notice is held for the next turn.
	sess, err := p.GetOrStartSession(ctx, ws.ID, 0)
	if err != nil {
		t.Fatalf("GetOrStartSession: %v", err)
	}
	sess.markBotContextNotified("d1")
	resolver.prompt = "## SOUL-core\n\nV2"
	resolver.digest = "d2"
	res, err = p.RefreshBotContext(ctx, ws.ID)
	if err != nil {
		t.Fatalf("RefreshBotContext idle: %v", err)
	}
	if !res.LiveSession || !res.Pending || res.Queued {
		t.Fatalf("unexpected idle-session result: %+v", res)
	}
	notice := sess.takePendingBotContextNotice()
	if !strings.Contains(notice, "V2") || !strings.Contains(notice, "d2") {
		t.Fatalf("pending notice missing new context: %q", notice)
	}
	data, _ = os.ReadFile(file)
	if !strings.Contains(string(data), "V2") || strings.Contains(string(data), "V1") {
		t.Fatalf("CLAUDE.md not updated to V2:\n%s", data)
	}

	// Same digest again must not enqueue or re-pend.
	res, err = p.RefreshBotContext(ctx, ws.ID)
	if err != nil {
		t.Fatalf("RefreshBotContext dedupe: %v", err)
	}
	if res.Pending || res.Queued {
		t.Fatalf("expected dedupe, got %+v", res)
	}
	if got := sess.takePendingBotContextNotice(); got != "" {
		t.Fatalf("unexpected pending notice after dedupe: %q", got)
	}

	// Running loop: refresh queues the notice into workspace_queue.
	sess.mu.Lock()
	sess.running = true
	sess.mu.Unlock()
	t.Cleanup(func() {
		sess.mu.Lock()
		sess.running = false
		sess.mu.Unlock()
	})
	resolver.prompt = "## SOUL-core\n\nV3"
	resolver.digest = "d3"
	res, err = p.RefreshBotContext(ctx, ws.ID)
	if err != nil {
		t.Fatalf("RefreshBotContext running: %v", err)
	}
	if !res.LiveSession || !res.Queued || res.QueueID <= 0 {
		t.Fatalf("unexpected running-session result: %+v", res)
	}
	items, err := q.ListSessionSessionSessionQueueItems(ctx, ws.ID)
	if err != nil {
		t.Fatalf("ListSessionSessionSessionQueueItems: %v", err)
	}
	if len(items) != 1 || !strings.Contains(items[0].Content, "V3") {
		t.Fatalf("queued notice missing V3: %+v", items)
	}
}

func TestRefreshBotContext_WritesGeneratedConfigFiles(t *testing.T) {
	ctx := context.Background()
	q := setupDispatchDB(t)
	dir := t.TempDir()
	ws, err := createTestSession(ctx, q, store.CreateSessionParams{
		Title: "bot-config-files", Path: dir, Status: "created", OwnerType: "user", CliType: "claude",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	resolver := &stubBotContextResolver{
		prompt: "## SOUL-core\n\nV1",
		digest: "d1",
		files: []BotContextFile{
			{Path: "SOUL.md", Content: "<!-- BEGIN niuniu:generated:SOUL.md -->\nSOUL-REFRESH\n<!-- END niuniu:generated:SOUL.md -->\n"},
			{Path: "MEMORY.md", Content: "<!-- BEGIN niuniu:generated:MEMORY.md -->\nMEMORY-REFRESH\n<!-- END niuniu:generated:MEMORY.md -->\n"},
			{Path: "memory/bot.md", Content: "<!-- BEGIN niuniu:generated:memory/bot.md -->\nTOPIC-REFRESH\n"},
		},
	}
	p := NewAgentProxy(q, nil)
	t.Cleanup(p.Stop)
	p.SetBotContextResolver(resolver)
	if _, err := p.RefreshBotContext(ctx, ws.ID); err != nil {
		t.Fatalf("RefreshBotContext: %v", err)
	}
	for path, want := range map[string]string{
		"SOUL.md":       "SOUL-REFRESH",
		"MEMORY.md":     "MEMORY-REFRESH",
		"memory/bot.md": "TOPIC-REFRESH",
		"CLAUDE.md":     BotContextBlockBegin,
	} {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if !strings.Contains(string(data), want) {
			t.Fatalf("%s missing %q:\n%s", path, want, data)
		}
	}
}
