package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mcpBotMemoryListResp struct {
	Count    int                     `json:"count"`
	Memories []api.BotMemoryResponse `json:"memories"`
}

// TestBotMemoryVisibility_MainChatRememberManageable reproduces the task #18
// acceptance path: the main conversation writes a memory through the Bot memory
// MCP tool, the sidebar list API sees it immediately with provenance, and the
// owner can edit, delete and restore it without restarting.
func TestBotMemoryVisibility_MainChatRememberManageable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"remember-bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID
	mainToken := mintMCPToken(t, db, mainID)
	mcpBase := "/mcp/workspaces/" + itoa(mainID) + "/bot/memories"
	apiBase := "/api/bots/" + itoa(bot.ID) + "/memories"

	// Main conversation: user says "记住 X" -> agent calls bot_memory_write.
	w = mcpBotReq(t, h, http.MethodPost, mcpBase, mainToken,
		`{"scope":"bot","kind":"preference","content":"记住：以后回答先给结论再解释","confidence":0.9,"source_type":"user_correction","source_ref":"main_chat:turn:42"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var written api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &written))
	memoryID := written.Memory.ID

	// Sidebar list API (GET /api/bots/:id/memories) sees it immediately with
	// scope, source, confidence and version.
	w = botReq(t, h, http.MethodGet, apiBase, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	got := list[0]
	assert.Equal(t, memoryID, got.ID)
	assert.Equal(t, "bot", got.Scope)
	assert.Equal(t, service.BotMemorySourceUserCorrection, got.SourceType)
	assert.Equal(t, "main_chat:turn:42", got.SourceRef)
	assert.Equal(t, 0.9, got.Confidence)
	assert.Equal(t, int64(1), got.Version)
	assert.Contains(t, got.Content, "先给结论再解释")

	// Owner edits the memory from the sidebar (PATCH) -> version bumps, audit.
	w = botReq(t, h, http.MethodPatch, apiBase+"/"+itoa(memoryID),
		`{"content":"记住：以后回答先给结论，再分点解释","kind":"preference","confidence":0.95}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var edited api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &edited))
	assert.Equal(t, int64(2), edited.Version)
	assert.Equal(t, 0.95, edited.Confidence)
	assert.Contains(t, edited.Content, "再分点解释")

	// Agent lists its own memories through bot_memory_list.
	w = mcpBotReq(t, h, http.MethodGet, mcpBase+"/list?scope=bot", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var listResp mcpBotMemoryListResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Equal(t, 1, listResp.Count)
	assert.Equal(t, memoryID, listResp.Memories[0].ID)

	// Agent deletes (soft) via bot_memory_delete; sidebar default list hides it
	// but include_deleted shows it, and its source/scope remain inspectable.
	w = mcpBotReq(t, h, http.MethodPost, mcpBase+"/"+itoa(memoryID)+"/delete", mainToken,
		`{"reason":"outdated"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodGet, apiBase, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	list = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list)

	w = botReq(t, h, http.MethodGet, apiBase+"?include_deleted=true", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	list = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.NotNil(t, list[0].DeletedAt)

	// Agent restores it via bot_memory_restore -> active again.
	w = mcpBotReq(t, h, http.MethodPost, mcpBase+"/"+itoa(memoryID)+"/restore", mainToken, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var restored api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &restored))
	assert.Nil(t, restored.DeletedAt)
	assert.Equal(t, memoryID, restored.ID)

	w = botReq(t, h, http.MethodGet, apiBase, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	list = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
}

// TestBotMemoryVisibility_ClaudeAutoMemoryFilesImported verifies that legacy
// local Claude auto-memory files under ~/.claude/projects/<key>/memory are
// imported into bot_memories when the sidebar lists memories (and via the
// explicit sync endpoint), so existing memories are never lost or invisible.
func TestBotMemoryVisibility_ClaudeAutoMemoryFilesImported(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"claude-files-bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	ws, err := q.GetWorkspace(ctx, *bot.MainWorkspaceID)
	require.NoError(t, err)

	cfgDir := t.TempDir()
	memDir := filepath.Join(cfgDir, "projects", service.ClaudeAutoMemoryProjectKey(ws.Path), "memory")
	require.NoError(t, os.MkdirAll(memDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("- index\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(memDir, "feedback_style.md"), []byte(`---
name: reply-style
description: 用户偏好中文回复
metadata:
  type: feedback
---

用户偏好中文回复，先给结论。
`), 0o644))
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	// Opening the sidebar memory panel calls the list API -> files are
	// imported automatically and become visible without restart.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/memories", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, service.BotMemorySourceClaudeAutoMemory, list[0].SourceType)
	assert.Equal(t, "user", list[0].Scope)
	assert.Contains(t, list[0].SourceRef, "feedback_style.md")
	assert.Contains(t, list[0].Content, "用户偏好中文回复")

	// A second list does not duplicate the imported memory.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/memories", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	list = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Len(t, list, 1)

	// Explicit sync endpoint reports unchanged on repeat.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/memories/sync-claude-auto", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var syncRes service.ClaudeAutoMemorySyncResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &syncRes))
	assert.Equal(t, 0, syncRes.Created)
	assert.Equal(t, 1, syncRes.Unchanged)
}

// TestBotMemoryVisibility_RememberXAutoCaptureAndNewSessionRetrieval walks the
// acceptance path end to end: a main-chat "记住 X" turn (captured by the
// automatic pipeline) lands in bot_memories, is visible in the sidebar list,
// and is injected into a new main-conversation context by scope.
func TestBotMemoryVisibility_RememberXAutoCaptureAndNewSessionRetrieval(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"remember-x-bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID

	require.NoError(t, q.CreateAgentMessage(ctx, store.CreateAgentMessageParams{
		ID: "remember-user-1", WorkspaceID: mainID, Role: "user",
		Content: "记住：以后所有回复都先给结论", MessageID: "turn-remember-1", EventType: "text",
	}))
	reply := "好的，已记住：以后所有回复都先给结论。"
	require.NoError(t, q.CreateAgentMessage(ctx, store.CreateAgentMessageParams{
		ID: "remember-assistant-1", WorkspaceID: mainID, Role: "assistant",
		Content: reply, MessageID: "turn-remember-1", EventType: "text",
	}))
	srv.EventBus().Publish(event.OutputEvent{
		Type:        event.EventAgentDone,
		Content:     reply,
		WorkspaceId: mainID,
		Ts:          time.Now().UnixMilli(),
	})

	mem := waitForBotMemory(t, h, bot.ID, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceUserCorrection && m.Scope == service.BotMemoryScopeUser
	})
	assert.Contains(t, mem.Content, "先给结论")
	assert.Equal(t, "preference", mem.Kind)
	assert.Equal(t, int64(1), mem.Version)
	assert.Greater(t, mem.Confidence, 0.0)

	// Sidebar list sees the auto-captured memory immediately.
	list := fetchBotMemories(t, h, bot.ID, "")
	require.NotEmpty(t, list)
	found := false
	for _, m := range list {
		if m.ID == mem.ID {
			found = true
			assert.Equal(t, service.BotMemorySourceUserCorrection, m.SourceType)
		}
	}
	assert.True(t, found)

	// A new main-conversation context retrieves it by user/bot scope.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/context/assemble",
		`{"surface":"main_chat","query":"回复风格","budget_tokens":800}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var assembled service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &assembled))
	assert.Contains(t, assembled.Prompt, "先给结论")
}
