package service_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newHubTestEnv(t *testing.T) (*botTestEnv, *service.BotMemoryHubService, string) {
	t.Helper()
	env := newBotTestEnv(t)
	mem := service.NewBotMemoryService(env.q, env.db)
	hub := service.NewBotMemoryHubService(env.q, env.db, mem, env.dataDir)
	home := t.TempDir()
	hub.SetHomeDir(home)
	return env, hub, home
}

func writeHubTestFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestBotMemoryHubService_OwnerIsolation(t *testing.T) {
	env, hub, _ := newHubTestEnv(t)
	bot := env.newBot(t, env.owner1, "hub-bot")
	otherBot := env.newBot(t, env.owner2, "other-bot")

	// Cross-owner reads are rejected at the bot boundary.
	_, err := hub.Overview(env.ctx, env.owner2, bot.ID, service.BotMemoryHubQuery{})
	require.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = hub.SessionMemory(env.ctx, env.owner2, bot.ID, service.BotMemoryHubQuery{})
	require.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = hub.AgentNativeMemory(env.ctx, env.owner2, bot.ID, service.BotMemoryHubQuery{})
	require.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = hub.LocalMemory(env.ctx, env.owner2, bot.ID, service.BotMemoryHubQuery{})
	require.ErrorIs(t, err, service.ErrBotNotFound)

	// A Bot cannot read a workspace owned by another owner, even if the ID exists.
	require.True(t, otherBot.MainWorkspaceID.Valid)
	wsID := otherBot.MainWorkspaceID.Int64
	_, err = hub.SessionMemory(env.ctx, env.owner1, bot.ID, service.BotMemoryHubQuery{WorkspaceID: &wsID})
	require.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// A Bot cannot read another Bot's workspace within the same owner.
	wsOther := env.newWorkspace(t, env.owner1, "stranger")
	// Give it the canonical owner path so path validation passes only if ownership check did.
	canonical := env.owner1.WorkspacePath(env.dataDir, wsOther.ID)
	require.NoError(t, os.MkdirAll(canonical, 0o755))
	_, err = env.q.UpdateWorkspacePath(env.ctx, store.UpdateWorkspacePathParams{ID: wsOther.ID, Path: canonical})
	require.NoError(t, err)
	_, err = hub.SessionMemory(env.ctx, env.owner1, bot.ID, service.BotMemoryHubQuery{WorkspaceID: &wsOther.ID})
	require.ErrorIs(t, err, service.ErrBotInvalidWorkspace)

	// Reset on another owner's bot is rejected.
	_, err = hub.ResetSessionMemory(env.ctx, service.ResetBotSessionMemoryInput{
		Owner: env.owner1, BotID: otherBot.ID, Confirm: true,
	})
	require.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotMemoryHubService_WorkspacePathValidation(t *testing.T) {
	env, hub, _ := newHubTestEnv(t)
	bot := env.newBot(t, env.owner1, "path-bot")
	require.True(t, bot.MainWorkspaceID.Valid)
	wsID := bot.MainWorkspaceID.Int64
	ws, err := env.q.GetWorkspace(env.ctx, wsID)
	require.NoError(t, err)

	// Tamper the persisted path to point outside the owner workspace root.
	_, err = env.q.UpdateWorkspacePath(env.ctx, store.UpdateWorkspacePathParams{ID: wsID, Path: "/tmp/outside-workspace"})
	require.NoError(t, err)
	_, err = hub.Overview(env.ctx, env.owner1, bot.ID, service.BotMemoryHubQuery{WorkspaceID: &wsID})
	require.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)
	_, err = hub.SessionMemory(env.ctx, env.owner1, bot.ID, service.BotMemoryHubQuery{WorkspaceID: &wsID})
	require.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)
	_, err = hub.ResetSessionMemory(env.ctx, service.ResetBotSessionMemoryInput{
		Owner: env.owner1, BotID: bot.ID, WorkspaceID: &wsID, Confirm: true,
	})
	require.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)

	// Restore the canonical path for the remaining assertions.
	_, err = env.q.UpdateWorkspacePath(env.ctx, store.UpdateWorkspacePathParams{ID: wsID, Path: ws.Path})
	require.NoError(t, err)

	// A symlinked project memory directory escaping the workspace is ignored.
	outside := t.TempDir()
	writeHubTestFile(t, filepath.Join(outside, "leak.md"),
		"---\ntitle: leak\ntype: note\nlifecycle: open\n---\n\nSECRET-LEAK")
	memDir := filepath.Join(ws.Path, ".niuniu-agent", "memory")
	require.NoError(t, os.MkdirAll(filepath.Dir(memDir), 0o755))
	require.NoError(t, os.Symlink(outside, memDir))
	payload, err := hub.AgentNativeMemory(env.ctx, env.owner1, bot.ID, service.BotMemoryHubQuery{})
	require.NoError(t, err)
	var projectLayer *service.BotAgentMemoryLayer
	for i := range payload.Layers {
		if payload.Layers[i].Layer == service.BotAgentMemoryLayerProject {
			projectLayer = &payload.Layers[i]
		}
	}
	require.NotNil(t, projectLayer)
	assert.False(t, projectLayer.Available)
	assert.Equal(t, service.BotMemoryHubReasonPathNotAllowd, projectLayer.Reason)
	assert.Empty(t, projectLayer.Entries)
}

func TestBotMemoryHubService_SessionSymlinksAndReset(t *testing.T) {
	env, hub, home := newHubTestEnv(t)
	bot := env.newBot(t, env.owner1, "session-bot")
	ws, err := env.q.GetWorkspace(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)

	stateDir := filepath.Join(home, ".niuniu-agent", "projects", escapePathForHubTest(ws.Path))
	writeHubTestFile(t, filepath.Join(stateDir, "session-state.json"), `{"summary":"ok"}`)
	writeHubTestFile(t, filepath.Join(stateDir, "impression.md"), "impression body")
	writeHubTestFile(t, filepath.Join(stateDir, "todos.json"), `[{"content":"a","status":"pending"}]`)
	writeHubTestFile(t, filepath.Join(stateDir, "history", "real.json"), `{"msg":"real"}`)
	outside := filepath.Join(t.TempDir(), "outside.json")
	writeHubTestFile(t, outside, `{"msg":"OUTSIDE-SECRET"}`)
	require.NoError(t, os.Symlink(outside, filepath.Join(stateDir, "history", "link.json")))

	session, err := hub.SessionMemory(env.ctx, env.owner1, bot.ID, service.BotMemoryHubQuery{})
	require.NoError(t, err)
	require.Len(t, session.History, 1)
	assert.Equal(t, "real.json", session.History[0].Name)
	assert.NotContains(t, session.History[0].Preview, "OUTSIDE-SECRET")

	// Confirmation and target validation.
	_, err = hub.ResetSessionMemory(env.ctx, service.ResetBotSessionMemoryInput{
		Owner: env.owner1, BotID: bot.ID,
	})
	require.ErrorIs(t, err, service.ErrBotMemoryHubConfirmRequired)
	_, err = hub.ResetSessionMemory(env.ctx, service.ResetBotSessionMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Targets: []string{"bad"}, Confirm: true,
	})
	require.ErrorIs(t, err, service.ErrBotMemoryHubInvalidTarget)

	// Clearing state keeps impression and writes an audit event.
	res, err := hub.ResetSessionMemory(env.ctx, service.ResetBotSessionMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Targets: []string{"state"}, Confirm: true,
	})
	require.NoError(t, err)
	assert.NotNil(t, res.AuditEvent)
	_, err = os.Stat(filepath.Join(stateDir, "session-state.json"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(stateDir, "impression.md"))
	assert.NoError(t, err)
	events, err := env.q.ListBotAuditEvents(env.ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID, Limit: 20,
	})
	require.NoError(t, err)
	found := false
	for _, ev := range events {
		if ev.EventType == service.BotAuditEventMemorySessionReset {
			found = true
			assert.Equal(t, service.BotAuditOutcomeAllowed, ev.Outcome)
		}
	}
	assert.True(t, found, "reset must be audited")
}

func TestBotMemoryHubService_AgentMemoryDeleteSafety(t *testing.T) {
	env, hub, home := newHubTestEnv(t)
	bot := env.newBot(t, env.owner1, "agent-mem-bot")
	writeHubTestFile(t, filepath.Join(home, ".niuniu-agent", "memory", "entry.md"),
		"---\ntitle: entry\ntype: user\nlifecycle: open\n---\n\nbody")

	_, err := hub.DeleteAgentMemory(env.ctx, service.DeleteBotAgentMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Layer: "user", ID: "entry",
	})
	require.ErrorIs(t, err, service.ErrBotMemoryHubConfirmRequired)
	_, err = hub.DeleteAgentMemory(env.ctx, service.DeleteBotAgentMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Layer: "user", ID: "../entry", Confirm: true,
	})
	require.ErrorIs(t, err, service.ErrBotMemoryHubInvalidTarget)
	_, err = hub.DeleteAgentMemory(env.ctx, service.DeleteBotAgentMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Layer: "other", ID: "entry", Confirm: true,
	})
	require.ErrorIs(t, err, service.ErrBotMemoryHubInvalidTarget)

	// Symlink entry is never deleted or followed.
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeHubTestFile(t, outside, "do not delete")
	require.NoError(t, os.Symlink(outside, filepath.Join(home, ".niuniu-agent", "memory", "link.md")))
	_, err = hub.DeleteAgentMemory(env.ctx, service.DeleteBotAgentMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Layer: "user", ID: "link", Confirm: true,
	})
	require.ErrorIs(t, err, service.ErrBotMemoryHubEntryNotFound)
	_, statErr := os.Stat(outside)
	require.NoError(t, statErr, "symlink target must remain intact")

	// Deleting by another owner is rejected.
	_, err = hub.DeleteAgentMemory(env.ctx, service.DeleteBotAgentMemoryInput{
		Owner: env.owner2, BotID: bot.ID, Layer: "user", ID: "entry", Confirm: true,
	})
	require.ErrorIs(t, err, service.ErrBotNotFound)

	res, err := hub.DeleteAgentMemory(env.ctx, service.DeleteBotAgentMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Layer: "user", ID: "entry", Confirm: true,
	})
	require.NoError(t, err)
	assert.True(t, res.Deleted)
	assert.NotZero(t, res.AuditEventID)
	_, statErr = os.Stat(filepath.Join(home, ".niuniu-agent", "memory", "entry.md"))
	assert.True(t, os.IsNotExist(statErr))
}

// escapePathForHubTest mirrors the agent's cwd → state-dir segment convention.
func escapePathForHubTest(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err == nil {
		cwd = abs
	}
	out := make([]rune, 0, len(cwd))
	for _, r := range cwd {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out = append(out, r)
		} else {
			out = append(out, '-')
		}
	}
	return string(out)
}
