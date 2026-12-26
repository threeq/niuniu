package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUnifiedMemoryE2E_ThreeSystemsCollaboration walks the unified memory flow
// end to end across all three memory systems:
//   - Bot memory (bot_memories, scopes bot/project/user/run)
//   - project unified MemoryService (memories -> .learnings.generated.md)
//   - niuniu-agent native markdown memory (<workspace>/.niuniu-agent/memory)
//
// It verifies scoped sharing between task and main conversation, dedup/conflict
// detection, promotion/demotion, native sync, and observability.
func TestUnifiedMemoryE2E_ThreeSystemsCollaboration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()

	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "unified-p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	p2, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "unified-p2", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Bot linked to p1 only (p2 stays unlinked).
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"统一记忆助手","default_project_id":`+itoa(p1.ID)+`,"project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)
	require.NotNil(t, bot.MainWorkspaceID)
	mainWsID := *bot.MainWorkspaceID

	// Task workspace bound to p1 (the workspace used by task-side MCP memory tools).
	col, err := q.CreateColumn(ctx, store.CreateColumnParams{
		ProjectID: p1.ID, Name: "Todo", Position: 0, LifecycleMapping: "created",
	})
	require.NoError(t, err)
	issue, err := q.CreateIssue(ctx, store.CreateIssueParams{ColumnID: col.ID, Title: "统一记忆任务"})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, base+"/tasks",
		`{"task_type":"agent","title":"任务中沉淀项目记忆","source":"bot","project_id":`+itoa(p1.ID)+
			`,"issue_id":`+itoa(issue.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.WorkspaceID)
	taskWsID := *task.WorkspaceID
	require.NotEqual(t, mainWsID, taskWsID)

	taskToken := mintMCPToken(t, db, taskWsID)
	mainToken := mintMCPToken(t, db, mainWsID)

	// ------------------------------------------------ 1. Task writes project memory
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(taskWsID)+"/memory/generate", taskToken,
		`{"title":"task-decision","content":"TASK-MEMORY-E2E: run lint before build","mem_type":"decision","source_path":"server/Makefile"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var taskMem api.MemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskMem))
	require.NotNil(t, taskMem.ProjectID)
	assert.Equal(t, p1.ID, *taskMem.ProjectID)
	assert.Equal(t, "decision", taskMem.MemType)

	// Repeating the same write deduplicates (no duplicate row, dedup event).
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(taskWsID)+"/memory/generate", taskToken,
		`{"title":"task-decision","content":"TASK-MEMORY-E2E: run lint before build","mem_type":"decision"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var dupMem api.MemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dupMem))
	assert.Equal(t, taskMem.ID, dupMem.ID, "same title+content updates in place, never duplicates")
	var taskMemCount int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM memories WHERE project_id = ? AND title = 'task-decision' AND deleted_at IS NULL`, p1.ID).Scan(&taskMemCount))
	assert.Equal(t, 1, taskMemCount)

	// ------------------------------------------ 2. Bot long-term memory (bot scope)
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","kind":"preference","title":"release-flow","content":"BOT-LONG-E2E: always run smoke tests before release","confidence":0.9,"source_type":"user_correction"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var botLong api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botLong))

	// Bot-authored project note for p1.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":`+itoa(p1.ID)+`,"kind":"note","title":"conflict-e2e","content":"CONFLICT-BOT-SIDE"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Task writes a same-title divergent project memory -> conflict.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/workspaces/"+itoa(taskWsID)+"/memory/generate", taskToken,
		`{"title":"conflict-e2e","content":"CONFLICT-TASK-SIDE","mem_type":"note"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// ------------------------------------------ 3. MCP scoped search across stores
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/workspaces/"+itoa(taskWsID)+"/memory?scope=project&q=lint", taskToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mcpScoped service.UnifiedSearchResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mcpScoped))
	require.NotEmpty(t, mcpScoped.Hits)
	assert.Equal(t, service.MemorySourceProjectStore, mcpScoped.Hits[0].Memory.Source)
	assert.Contains(t, mcpScoped.Hits[0].Memory.Content, "TASK-MEMORY-E2E")

	// Main chat MCP search with scope=bot sees Bot long-term memory.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/workspaces/"+itoa(mainWsID)+"/memory?scope=bot&q=smoke", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mcpBotScoped service.UnifiedSearchResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mcpBotScoped))
	require.NotEmpty(t, mcpBotScoped.Hits)
	assert.Equal(t, service.MemorySourceBotStore, mcpBotScoped.Hits[0].Memory.Source)
	assert.Contains(t, mcpBotScoped.Hits[0].Memory.Content, "BOT-LONG-E2E")

	// ------------------------------------------ 4. Main chat scoped retrieval via HTTP
	w = botReq(t, h, http.MethodPost, base+"/memory-search",
		`{"scopes":[{"scope":"project","scope_id":`+itoa(p1.ID)+`}],"query":"lint","limit":20}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var searchRes service.UnifiedSearchResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &searchRes))
	foundTaskMem := false
	for _, hit := range searchRes.Hits {
		if hit.Memory.Source == service.MemorySourceProjectStore && hit.Memory.MemoryID == taskMem.ID {
			foundTaskMem = true
		}
	}
	assert.True(t, foundTaskMem, "task-produced project memory is retrievable by main chat by scope")

	// Conflict detection across bot project note + task project memory.
	w = botReq(t, h, http.MethodPost, base+"/memory-search",
		`{"scopes":[{"scope":"project","scope_id":`+itoa(p1.ID)+`}],"query":"conflict-e2e","limit":20}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var conflictRes service.UnifiedSearchResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflictRes))
	require.Len(t, conflictRes.Conflicts, 1)
	assert.Equal(t, "conflict-e2e", conflictRes.Conflicts[0].Title)
	assert.Equal(t, "returned_both", conflictRes.Conflicts[0].Resolution)

	// ------------------------------------------ 5. Context assembler scoped sharing
	// Default main chat: bot+user only; no project memory pollution.
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"main_chat","task_description":"发布问题","budget_tokens":1600}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainDefault service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainDefault))
	assert.Contains(t, mainDefault.Prompt, "BOT-LONG-E2E")
	assert.NotContains(t, mainDefault.Prompt, "TASK-MEMORY-E2E")

	// Explicit project scope on main chat retrieves task-produced project memory.
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"main_chat","query":"lint","task_description":"lint 问题","extra_scopes":[{"scope":"project","scope_id":`+itoa(p1.ID)+`}],"budget_tokens":1600}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainScoped service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainScoped))
	assert.Contains(t, mainScoped.Prompt, "TASK-MEMORY-E2E")
	assert.Contains(t, mainScoped.Prompt, "BOT-LONG-E2E")

	// Unlinked project scope is rejected (isolation).
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"main_chat","extra_scopes":[{"scope":"project","scope_id":`+itoa(p2.ID)+`}],"budget_tokens":1600}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// Task context sees both Bot long-term memory and project memory store.
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"task","task_id":`+itoa(task.ID)+`,"budget_tokens":1600}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var taskCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskCtx))
	assert.Contains(t, taskCtx.Prompt, "BOT-LONG-E2E")
	assert.Contains(t, taskCtx.Prompt, "TASK-MEMORY-E2E")

	// ------------------------------------------ 6. Promotion project -> bot
	w = botReq(t, h, http.MethodPost, base+"/memory-promote",
		`{"source":"project_store","memory_id":`+itoa(taskMem.ID)+`,"target_scope":"bot","reason":"applies everywhere"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var promoted service.PromoteMemoryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &promoted))
	assert.True(t, promoted.Promoted)
	assert.Equal(t, service.MemorySourceBotStore, promoted.TargetSource)

	// Promoted long-term memory is now visible in default main chat.
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"main_chat","query":"lint","task_description":"lint","budget_tokens":1600}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainPromoted service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainPromoted))
	assert.Contains(t, mainPromoted.Prompt, "TASK-MEMORY-E2E")

	// ------------------------------------------ 7. Native agent memory sync
	nativeDir := t.TempDir()
	writeNative := func(id, title, typ, lifecycle, content string) {
		t.Helper()
		data := "---\ntitle: " + title + "\ntype: " + typ + "\ndomain: pattern\ntags: native\nlifecycle: " + lifecycle +
			"\ncreated: 2026-12-01T00:00:00Z\nupdated: 2026-12-02T00:00:00Z\n---\n\n" + content + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(nativeDir, id+".md"), []byte(data), 0o644))
	}
	writeNative("native-synced", "native-synced", "pattern", "open", "NATIVE-E2E-SYNCED: use tx wrapper")
	writeNative("native-other", "native-other", "gotcha", "open", "NATIVE-E2E-OTHER: anchor placeholders")

	w = botReq(t, h, http.MethodPost, base+"/memory-sync-native",
		`{"project_id":`+itoa(p1.ID)+`,"native_dir":`+jsonString(nativeDir)+`}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var syncRes service.SyncNativeResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &syncRes))
	assert.Equal(t, 2, syncRes.Created)

	// Idempotent re-sync.
	w = botReq(t, h, http.MethodPost, base+"/memory-sync-native",
		`{"project_id":`+itoa(p1.ID)+`,"native_dir":`+jsonString(nativeDir)+`}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &syncRes))
	assert.Equal(t, 2, syncRes.Unchanged)
	assert.Equal(t, 0, syncRes.Created)

	// One more native-only entry so unified retrieval surfaces all three sources:
	// bot_store (conflict note), project_store (synced/task), agent_native (live).
	writeNative("native-live", "native-live", "decision", "open", "NATIVE-E2E-LIVE: agent-local note")
	w = botReq(t, h, http.MethodPost, base+"/memory-search",
		`{"scopes":[{"scope":"project","scope_id":`+itoa(p1.ID)+`}],"query":"NATIVE-E2E","limit":50,"include_native":true,"native_dir":`+jsonString(nativeDir)+`}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var nativeSearch service.UnifiedSearchResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &nativeSearch))
	assert.GreaterOrEqual(t, nativeSearch.SourceCounts[service.MemorySourceProjectStore], 1)
	assert.GreaterOrEqual(t, nativeSearch.SourceCounts[service.MemorySourceAgentNative], 1, "unsynced native entry is directly searchable")
	assert.GreaterOrEqual(t, nativeSearch.Deduplicated, 2, "synced native copies collapse with project_store rows")
	seenUnsynced := false
	for _, hit := range nativeSearch.Hits {
		if hit.Memory.Source == service.MemorySourceAgentNative && hit.Memory.NativeID == "native-live" {
			seenUnsynced = true
		}
	}
	assert.True(t, seenUnsynced)

	// Synced native memory is also visible in task context (via project store).
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"task","task_id":`+itoa(task.ID)+`,"query":"NATIVE-E2E","budget_tokens":2000}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var taskNativeCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskNativeCtx))
	assert.Contains(t, taskNativeCtx.Prompt, "NATIVE-E2E-SYNCED")

	// ------------------------------------------ 8. Demotion (archive) + observability
	w = botReq(t, h, http.MethodPost, base+"/memory-demote",
		`{"source":"bot_store","memory_id":`+itoa(botLong.Memory.ID)+`,"target_scope":"archive","reason":"obsolete"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var demoted service.DemoteMemoryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &demoted))
	assert.True(t, demoted.Demoted)
	assert.True(t, demoted.Archived)

	w = botReq(t, h, http.MethodGet, base+"/memory-observability", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var obs struct {
		Stats        service.MemoryEventStats `json:"stats"`
		RecentEvents []service.MemoryEvent    `json:"recent_events"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &obs))
	assert.GreaterOrEqual(t, obs.Stats.Writes, 4)
	assert.GreaterOrEqual(t, obs.Stats.Hits, 3)
	assert.GreaterOrEqual(t, obs.Stats.Conflicts, 1)
	assert.GreaterOrEqual(t, obs.Stats.Dedups, 3)
	assert.GreaterOrEqual(t, obs.Stats.Promotions, 1)
	assert.GreaterOrEqual(t, obs.Stats.Demotions, 1)
	assert.GreaterOrEqual(t, obs.Stats.Syncs, 2)
	assert.Greater(t, obs.Stats.BySource[service.MemorySourceBotStore], 0)
	assert.Greater(t, obs.Stats.BySource[service.MemorySourceProjectStore], 0)
	assert.Greater(t, obs.Stats.BySource[service.MemorySourceAgentNative], 0)
	assert.NotEmpty(t, obs.RecentEvents)

	w = botReq(t, h, http.MethodGet, base+"/memory-events?event_type=conflict&limit=10", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var events []service.MemoryEvent
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &events))
	assert.NotEmpty(t, events)
	for _, ev := range events {
		assert.Equal(t, service.MemoryEventConflict, ev.EventType)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
