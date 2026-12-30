package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mcpBotMemorySearchResp struct {
	Scopes   []service.MemoryScopeRef      `json:"scopes"`
	Count    int                           `json:"count"`
	Memories []api.BotMemoryScoredResponse `json:"memories"`
}

func TestBotMemoryMCP_ToolsAuthScopeAndAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "mem-project", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	unlinkedProject, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "not-linked", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"memory-mcp-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	mainToken := mintMCPToken(t, db, mainID)
	base := "/mcp/sessions/" + itoa(mainID) + "/bot/memories"

	// 1. Write a bot-scope memory from the main conversation workspace. Bot and
	// owner are derived server-side from the workspace token.
	w = mcpBotReq(t, h, http.MethodPost, base, mainToken,
		`{"scope":"bot","kind":"note","content":"Bot 发布前需要运行 smoke tests","confidence":0.9,"source_type":"manual","source_ref":"test:write:1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	botMem := created.Memory
	assert.Equal(t, bot.ID, botMem.BotID)
	assert.Equal(t, "bot", botMem.Scope)
	assert.Equal(t, int64(0), botMem.ScopeID)
	assert.Equal(t, "note", botMem.Kind)
	assert.Equal(t, 0.9, botMem.Confidence)
	assert.Equal(t, "manual", botMem.SourceType)
	assert.Equal(t, "test:write:1", botMem.SourceRef)
	assert.Equal(t, int64(1), botMem.Version)
	assert.False(t, created.Deduplicated)

	// 2. Writing the same content deduplicates (idempotent) and creates no new audit row.
	w = mcpBotReq(t, h, http.MethodPost, base, mainToken,
		`{"scope":"bot","content":"  Bot 发布前需要运行   SMOKE TESTS "}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var dup api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dup))
	assert.True(t, dup.Deduplicated)
	assert.Equal(t, botMem.ID, dup.Memory.ID)

	// 3. Search returns the memory with provenance; default scopes are bot+user.
	w = mcpBotReq(t, h, http.MethodGet, base+"?query=smoke", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var searchResp mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &searchResp))
	require.GreaterOrEqual(t, searchResp.Count, 1)
	require.Len(t, searchResp.Scopes, 2)
	assert.Equal(t, "bot", searchResp.Scopes[0].Scope)
	assert.Equal(t, "user", searchResp.Scopes[1].Scope)
	found := false
	for _, hit := range searchResp.Memories {
		if hit.Memory.ID == botMem.ID {
			found = true
			assert.Equal(t, "test:write:1", hit.Memory.SourceRef)
			assert.Equal(t, int64(1), hit.Memory.Version)
		}
	}
	assert.True(t, found)

	// 4. User-scope memory can be written and searched explicitly.
	w = mcpBotReq(t, h, http.MethodPost, base, mainToken,
		`{"scope":"user","content":"Owner 喜欢中文回复","kind":"preference"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var userMem api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &userMem))
	assert.Equal(t, "user", userMem.Memory.Scope)
	w = mcpBotReq(t, h, http.MethodGet, base+"?scope=user", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var userSearch mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &userSearch))
	require.Len(t, userSearch.Memories, 1)
	assert.Equal(t, userMem.Memory.ID, userSearch.Memories[0].Memory.ID)

	// 5. Update bumps version and records audit.
	w = mcpBotReq(t, h, http.MethodPatch, base+"/"+itoa(botMem.ID), mainToken,
		`{"content":"Bot 发布前需要运行 smoke tests 并检查回滚步骤","confidence":0.95,"source_type":"user_correction"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.Equal(t, int64(2), updated.Version)
	assert.Equal(t, "user_correction", updated.SourceType)
	assert.Equal(t, 0.95, updated.Confidence)

	// 6. Supersede creates a new version and links the old row forward.
	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(botMem.ID)+"/supersede", mainToken,
		`{"content":"Bot 发布前必须运行 smoke tests、lint 并确认回滚","source_type":"user_correction","source_ref":"test:supersede:1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var superseded api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &superseded))
	require.NotNil(t, superseded.SupersededID)
	assert.Equal(t, botMem.ID, *superseded.SupersededID)
	assert.NotEqual(t, botMem.ID, superseded.Memory.ID)
	assert.Equal(t, int64(3), superseded.Memory.Version)
	assert.Equal(t, "user_correction", superseded.Memory.SourceType)

	// The supersede chain is visible through the owner API.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/memories/"+itoa(botMem.ID)+"/chain", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var chain []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chain))
	require.Len(t, chain, 2)
	assert.Equal(t, botMem.ID, chain[0].ID)
	assert.Equal(t, superseded.Memory.ID, chain[1].ID)

	// Active search only returns the replacement.
	w = mcpBotReq(t, h, http.MethodGet, base+"?query=smoke", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var activeSearch mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &activeSearch))
	ids := map[int64]bool{}
	for _, hit := range activeSearch.Memories {
		ids[hit.Memory.ID] = true
	}
	assert.True(t, ids[superseded.Memory.ID])
	assert.False(t, ids[botMem.ID])

	// 7. Forget soft-deletes; the memory disappears from active search and is audited.
	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(superseded.Memory.ID)+"/forget", mainToken, `{"reason":"obsolete"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var forgetResp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &forgetResp))
	assert.Equal(t, true, forgetResp["forgotten"])
	assert.Equal(t, float64(superseded.Memory.ID), forgetResp["memory_id"])
	w = mcpBotReq(t, h, http.MethodGet, base+"?query=smoke", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var afterForget mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &afterForget))
	for _, hit := range afterForget.Memories {
		assert.NotEqual(t, superseded.Memory.ID, hit.Memory.ID, "forgotten memory must not be retrievable")
		assert.NotEqual(t, botMem.ID, hit.Memory.ID, "superseded memory must not be retrievable")
	}

	// 8. Safety and protection gates.
	w = mcpBotReq(t, h, http.MethodPost, base, mainToken,
		`{"scope":"bot","content":"api key is sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_SENSITIVE", decodeErrorCode(t, w))

	// Bot cannot forget a user-scope memory without owner confirmation.
	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(userMem.Memory.ID)+"/forget", mainToken, `{}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_CONFIRM_REQUIRED", decodeErrorCode(t, w))

	// Core memory is protected from Bot update/forget.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/memories",
		`{"scope":"bot","kind":"core","content":"CORE-PROTECTED"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var coreResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &coreResp))
	w = mcpBotReq(t, h, http.MethodPost, base+"/"+itoa(coreResp.Memory.ID)+"/forget", mainToken, `{}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_PROTECTED", decodeErrorCode(t, w))
	w = mcpBotReq(t, h, http.MethodPatch, base+"/"+itoa(coreResp.Memory.ID), mainToken, `{"content":"changed"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_PROTECTED", decodeErrorCode(t, w))

	// 9. Scope validation: a project not linked to the Bot is rejected; a linked
	// project is allowed but excluded from the main-conversation default search.
	w = mcpBotReq(t, h, http.MethodPost, base, mainToken,
		`{"scope":"project","scope_id":`+itoa(unlinkedProject.ID)+`,"content":"bad project scope"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = mcpBotReq(t, h, http.MethodPost, base, mainToken,
		`{"scope":"run","scope_id":99999,"content":"bad run scope"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	w = mcpBotReq(t, h, http.MethodPost, base, mainToken,
		`{"scope":"project","scope_id":`+itoa(project.ID)+`,"content":"PROJECT-SCOPED-MEMORY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var projectMem api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectMem))
	assert.Equal(t, "project", projectMem.Memory.Scope)
	assert.Equal(t, project.ID, projectMem.Memory.ScopeID)

	w = mcpBotReq(t, h, http.MethodGet, base+"?query=PROJECT-SCOPED-MEMORY", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainDefaultSearch mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainDefaultSearch))
	for _, hit := range mainDefaultSearch.Memories {
		assert.NotEqual(t, projectMem.Memory.ID, hit.Memory.ID, "main chat default search must not include project memory")
	}

	w = mcpBotReq(t, h, http.MethodGet, base+"?scope=project&scope_id="+itoa(project.ID)+"&query=PROJECT-SCOPED-MEMORY", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var projectSearch mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectSearch))
	require.Len(t, projectSearch.Memories, 1)
	assert.Equal(t, projectMem.Memory.ID, projectSearch.Memories[0].Memory.ID)

	// 10. Owner/bot isolation: another Bot cannot see, update or forget this Bot's memories.
	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"other-memory-bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var otherBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherBot))
	otherToken := mintMCPToken(t, db, *otherBot.MainSessionID)
	otherBase := "/mcp/sessions/" + itoa(*otherBot.MainSessionID) + "/bot/memories"
	w = mcpBotReq(t, h, http.MethodGet, otherBase, otherToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var otherSearch mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherSearch))
	assert.Equal(t, 0, otherSearch.Count, "another Bot must not read this Bot's memories")
	w = mcpBotReq(t, h, http.MethodGet, otherBase+"?scope=project&scope_id="+itoa(project.ID), otherToken, "")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String(), "another Bot cannot target a project not linked to it")
	w = mcpBotReq(t, h, http.MethodPatch, otherBase+"/"+itoa(projectMem.Memory.ID), otherToken, `{"content":"hijack"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_NOT_FOUND", decodeErrorCode(t, w))
	w = mcpBotReq(t, h, http.MethodPost, otherBase+"/"+itoa(projectMem.Memory.ID)+"/forget", otherToken, `{}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_NOT_FOUND", decodeErrorCode(t, w))

	// 11. Token/workspace boundaries.
	w = mcpBotReq(t, h, http.MethodGet, base, otherToken, "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_WORKSPACE_MISMATCH", decodeErrorCode(t, w))

	plainWS, err := q.CreateSession(ctx, store.CreateSessionParams{
		Title: "plain-memory-ws", Path: "/tmp/plain-memory-ws", Status: "queued", OwnerType: "user", OwnerID: 0, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	require.NoError(t, err)
	plainToken := mintMCPToken(t, db, plainWS.ID)
	plainBase := "/mcp/sessions/" + itoa(plainWS.ID) + "/bot/memories"
	w = mcpBotReq(t, h, http.MethodGet, plainBase, plainToken, "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_WORKSPACE_NOT_OWNED", decodeErrorCode(t, w))
	w = mcpBotReq(t, h, http.MethodPost, plainBase, plainToken, `{"content":"not bot owned"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_WORKSPACE_NOT_OWNED", decodeErrorCode(t, w))

	// 12. Audit events cover direct tool writes, updates, supersedes and forgets.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/audit-events?limit=100", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var events []api.BotAuditEventResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &events))
	counts := map[string]int{}
	var toolWriteActor string
	for _, ev := range events {
		if ev.Outcome != service.BotAuditOutcomeAllowed {
			continue
		}
		counts[ev.EventType]++
		if ev.EventType == service.BotAuditEventMemoryWrite && ev.SourceRef == "test:write:1" {
			toolWriteActor = ev.Actor
		}
	}
	// The initial MCP write produced exactly one memory_write event; the
	// deduplicated repeat produced none (same provenance -> single event).
	assert.Equal(t, service.BotMemoryActorBot, toolWriteActor)
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemoryUpdate], 1)
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemorySupersede], 1)
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemoryDelete], 1)
}

func TestBotMemoryMCP_TaskWorkspaceAndBoundaryUX(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "task-mem-project", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"task-memory-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	mainToken := mintMCPToken(t, db, mainID)

	// Create an Agent task -> its own workspace with a project.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/sessions",
		`{"task_type":"agent","title":"记忆任务","project_id":`+itoa(project.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.WorkspaceID)
	taskID := *task.WorkspaceID
	taskToken := mintMCPToken(t, db, taskID)
	taskBase := "/mcp/sessions/" + itoa(taskID) + "/bot/memories"

	// In a task workspace, project scope defaults to the task's project; the
	// default search covers bot + project + run scopes.
	w = mcpBotReq(t, h, http.MethodPost, taskBase, taskToken,
		`{"scope":"project","content":"任务工作区记录的项目约定","kind":"note"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var taskProjectMem api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskProjectMem))
	assert.Equal(t, "project", taskProjectMem.Memory.Scope)
	assert.Equal(t, project.ID, taskProjectMem.Memory.ScopeID)

	w = mcpBotReq(t, h, http.MethodPost, taskBase, taskToken,
		`{"content":"任务工作区记录到 Bot 作用域","kind":"reflection"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var taskBotMem api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskBotMem))
	assert.Equal(t, "bot", taskBotMem.Memory.Scope)

	w = mcpBotReq(t, h, http.MethodGet, taskBase, taskToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var taskSearch mcpBotMemorySearchResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskSearch))
	foundProject := false
	for _, s := range taskSearch.Scopes {
		if s.Scope == "project" && s.ScopeID == project.ID {
			foundProject = true
		}
	}
	assert.True(t, foundProject, "task default search must include the task's project scope")
	contents := map[int64]bool{}
	for _, hit := range taskSearch.Memories {
		contents[hit.Memory.ID] = true
	}
	assert.True(t, contents[taskProjectMem.Memory.ID])
	assert.True(t, contents[taskBotMem.Memory.ID])

	// Bot main workspace boundary UX: no NO_PROJECT for project-id or extraction.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(mainID)+"/project-id", mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var projectIDResp struct {
		Data struct {
			ProjectID   *int64 `json:"project_id"`
			BotOwned    bool   `json:"bot_owned"`
			BotID       int64  `json:"bot_id"`
			MemoryScope string `json:"memory_scope"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectIDResp))
	assert.Nil(t, projectIDResp.Data.ProjectID)
	assert.True(t, projectIDResp.Data.BotOwned)
	assert.Equal(t, bot.ID, projectIDResp.Data.BotID)
	assert.Equal(t, "bot", projectIDResp.Data.MemoryScope)

	// Legacy project-memory MCP tools on the Bot main workspace return an
	// actionable boundary error pointing at bot_memory_* instead of NO_PROJECT.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(mainID)+"/memory?q=x", mainToken, "")
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Equal(t, "BOT_WORKSPACE_USE_BOT_MEMORY", decodeErrorCode(t, w))
	assert.Contains(t, w.Body.String(), "bot_memory_")
	assert.NotContains(t, strings.ToUpper(w.Body.String()), "NO_PROJECT")

	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(mainID)+"/memory/generate", mainToken,
		`{"title":"t","content":"c"}`)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Equal(t, "BOT_WORKSPACE_USE_BOT_MEMORY", decodeErrorCode(t, w))

	// Project-memory extraction on the Bot main workspace is skipped, not 422 NO_PROJECT.
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(mainID)+"/extract-learnings", "")
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var extractResp struct {
		Data struct {
			Running bool   `json:"running"`
			Skipped bool   `json:"skipped"`
			Reason  string `json:"reason"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &extractResp))
	assert.False(t, extractResp.Data.Running)
	assert.True(t, extractResp.Data.Skipped)
	assert.Equal(t, "bot_workspace", extractResp.Data.Reason)

	// A non-Bot workspace old-memory search still works (no project boundary error).
	plainWS, err := q.CreateSession(ctx, store.CreateSessionParams{
		Title: "plain-old-mem", Path: "/tmp/plain-old-mem", Status: "queued", OwnerType: "user", OwnerID: 0, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	require.NoError(t, err)
	plainToken := mintMCPToken(t, db, plainWS.ID)
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(plainWS.ID)+"/memory?q=x", plainToken, "")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}
