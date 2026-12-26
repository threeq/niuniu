package service_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeClaudeMemoryFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
}

func TestBotMemoryAuto_SyncClaudeAutoMemory(t *testing.T) {
	env, mem, auto := newAutoMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "claude-auto-bot")
	require.True(t, bot.MainWorkspaceID.Valid)
	wsID := bot.MainWorkspaceID.Int64
	dir := t.TempDir()

	writeClaudeMemoryFile(t, dir, "MEMORY.md", "- index only, must not be imported as a memory\n")
	writeClaudeMemoryFile(t, dir, "feedback_auto_memory.md", `---
name: auto-memory-proactivity
description: 每轮主动判断重要信息并自动写入长期记忆
metadata:
  node_type: memory
  type: feedback
  modified: 2026-12-26T05:18:28.860Z
---

规则：每轮结束前主动评估是否产生值得跨会话保留的信息。
`)
	writeClaudeMemoryFile(t, dir, "project_bot_memory.md", `---
name: bot-memory-sidebar
description: 自动记忆必须写入 bot_memories
metadata:
  type: project
---

需求：Bot 自动产生的记忆必须在侧边栏可见。
`)
	writeClaudeMemoryFile(t, dir, "secret_note.md", `---
name: secret
description: leaked secret
metadata:
  type: project
---

api_key = sk-ant-1234567890abcdefghijklmnop
`)

	res, err := auto.SyncClaudeAutoMemory(env.ctx, env.owner1, bot, wsID, dir)
	require.NoError(t, err)
	assert.Equal(t, 3, res.Scanned, "MEMORY.md index is skipped")
	assert.Equal(t, 2, res.Created)
	assert.Equal(t, 1, res.Skipped, "sensitive file must be rejected")

	rows, err := mem.List(env.ctx, env.owner1, bot.ID, service.BotMemoryListFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	var feedback, project *store.BotMemory
	for i := range rows {
		switch rows[i].SourceRef {
		case "claude_auto_memory:" + itoaTest(wsID) + ":feedback_auto_memory.md":
			feedback = &rows[i]
		case "claude_auto_memory:" + itoaTest(wsID) + ":project_bot_memory.md":
			project = &rows[i]
		}
	}
	require.NotNil(t, feedback, "feedback memory file must be imported")
	assert.Equal(t, service.BotMemorySourceClaudeAutoMemory, feedback.SourceType)
	assert.Equal(t, service.BotMemoryScopeUser, feedback.Scope)
	assert.Equal(t, env.owner1.ID, feedback.ScopeID)
	assert.Equal(t, "preference", feedback.Kind)
	assert.Equal(t, int64(1), feedback.Version)
	assert.Equal(t, 0.75, feedback.Confidence)
	assert.Contains(t, feedback.Content, "每轮主动判断")
	assert.Contains(t, feedback.Content, "规则：")

	require.NotNil(t, project, "project memory file must be imported")
	assert.Equal(t, service.BotMemoryScopeBot, project.Scope)
	assert.Equal(t, "note", project.Kind)
	assert.Contains(t, project.Content, "侧边栏可见")

	// Re-running is idempotent.
	res, err = auto.SyncClaudeAutoMemory(env.ctx, env.owner1, bot, wsID, dir)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Created)
	assert.Equal(t, 2, res.Unchanged)

	// Changed file content updates the existing row and bumps its version.
	writeClaudeMemoryFile(t, dir, "feedback_auto_memory.md", `---
name: auto-memory-proactivity
description: 每轮主动判断重要信息并自动写入长期记忆
metadata:
  type: feedback
---

规则：每轮结束前主动评估；重要信息立即写入 bot_memories。
`)
	res, err = auto.SyncClaudeAutoMemory(env.ctx, env.owner1, bot, wsID, dir)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Updated)
	updated, err := mem.Get(env.ctx, env.owner1, bot.ID, feedback.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), updated.Version)
	assert.Contains(t, updated.Content, "立即写入 bot_memories")

	// An owner deletion is respected: sync must not resurrect deleted memories.
	require.NoError(t, mem.DeleteByActor(env.ctx, env.owner1, bot.ID, updated.ID, service.BotMemoryActorOwner, true))
	res, err = auto.SyncClaudeAutoMemory(env.ctx, env.owner1, bot, wsID, dir)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Skipped, "deleted memory and sensitive file are skipped")
	got, err := mem.Get(env.ctx, env.owner1, bot.ID, updated.ID)
	require.NoError(t, err)
	assert.True(t, got.DeletedAt.Valid, "deleted memory must stay deleted")

	// Automatic write/update/import is audited.
	events, err := env.q.ListBotAuditEvents(env.ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID, Limit: 100,
	})
	require.NoError(t, err)
	autoWrites := 0
	for _, ev := range events {
		if ev.SourceType != service.BotMemorySourceClaudeAutoMemory {
			continue
		}
		if ev.EventType == service.BotAuditEventMemoryAutoWrite {
			autoWrites++
		}
	}
	assert.GreaterOrEqual(t, autoWrites, 3, "2 imports + 1 refresh must be audited")
}

func TestBotMemoryAuto_SyncClaudeAutoMemory_DiscoveryByConfigDir(t *testing.T) {
	env, mem, auto := newAutoMemoryEnv(t)
	bot := env.newBot(t, env.owner1, "claude-discovery-bot")
	require.True(t, bot.MainWorkspaceID.Valid)
	ws, err := env.q.GetWorkspace(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)

	cfgDir := t.TempDir()
	key := service.ClaudeAutoMemoryProjectKey(ws.Path)
	require.True(t, strings.HasPrefix(key, "-"))
	memDir := filepath.Join(cfgDir, "projects", key, "memory")
	require.NoError(t, os.MkdirAll(memDir, 0o755))
	writeClaudeMemoryFile(t, memDir, "user_note.md", `---
description: 用户偏好中文回复
metadata:
  type: user
---

用户偏好中文回复，避免寒暄。
`)
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	res, err := auto.SyncClaudeAutoMemoryForBot(env.ctx, env.owner1, bot.ID)
	require.NoError(t, err)
	require.Equal(t, 1, res.Created)
	assert.Equal(t, []string{memDir}, res.MemoryDirs)

	rows, err := mem.List(env.ctx, env.owner1, bot.ID, service.BotMemoryListFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, service.BotMemorySourceClaudeAutoMemory, rows[0].SourceType)
	assert.Contains(t, rows[0].Content, "用户偏好中文回复")
}

func itoaTest(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
