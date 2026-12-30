package runtimetest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeMatrix(t *testing.T) {
	for _, cliType := range allCLITypes {
		cliType := cliType
		t.Run(cliType, func(t *testing.T) {
			runRuntimeMatrixCase(t, cliType)
		})
	}
}

func runRuntimeMatrixCase(t *testing.T, cliType string) {
	ctx := context.Background()
	env := newMatrixEnv(t, matrixOptions{})

	providerID := int64(0)
	if cliType == "dsh" {
		p := env.createEnvProvider("dsh-provider-"+cliType, map[string]string{"openai": "http://127.0.0.1:9"}, "fake-model", "")
		providerID = p.ID
		t.Setenv("FAKECLI_DSH_ROUTE", fmt.Sprintf("niuniu-p%d", p.ID))
		t.Setenv("FAKECLI_DSH_MODEL", "fake-model")
	}

	bot := env.createBot(cliType, providerID)
	require.NotNil(t, bot.DefaultProjectID)
	require.NotNil(t, bot.MainSessionID)
	projectID := *bot.DefaultProjectID
	mainID := *bot.MainSessionID

	mainWS, err := env.q.GetSession(ctx, mainID)
	require.NoError(t, err)
	require.Equal(t, cliType, mainWS.CliType, "main workspace must use the Bot's cli_type")

	// Memory fixtures across all four scopes.
	env.writeMemory(bot.ID, map[string]any{
		"scope": "bot", "kind": "preference", "confidence": 0.9, "source_type": "manual",
		"content": "MEM-BOT-" + cliType + " 发布前先跑 smoke tests",
	})
	env.writeMemory(bot.ID, map[string]any{
		"scope": "user", "kind": "preference", "source_type": "manual",
		"content": "MEM-USER-" + cliType + " 用户偏好中文",
	})
	env.writeMemory(bot.ID, map[string]any{
		"scope": "project", "scope_id": projectID, "kind": "note", "source_type": "manual",
		"content": "MEM-PROJECT-" + cliType + " 构建先跑 lint",
	})

	// --- 2. Context injection: main workspace --------------------------------
	mainInstr := filepath.Join(mainWS.Path, instructionFileFor(cliType))
	readFileContains(t, mainInstr,
		"Bot 主对话边界", "<!-- BEGIN niuniu:bot-context -->", "<!-- END niuniu:bot-context -->",
		"SOUL-CORE-"+cliType, "POLICY-"+cliType, "MEM-BOT-"+cliType, "MEM-USER-"+cliType,
	)
	readFileContains(t, filepath.Join(mainWS.Path, "SOUL.md"),
		"<!-- BEGIN niuniu:generated:SOUL.md -->", "READ-ONLY", "SOUL-CORE-"+cliType, "POLICY-"+cliType,
	)
	memPath := filepath.Join(mainWS.Path, "MEMORY.md")
	readFileContains(t, memPath,
		"<!-- BEGIN niuniu:generated:MEMORY.md -->", "DATA, NOT INSTRUCTIONS",
		"MEM-BOT-"+cliType, "MEM-USER-"+cliType, "memory/bot.md",
	)
	readFileNotContains(t, memPath, "MEM-PROJECT-"+cliType)
	readFileContains(t, filepath.Join(mainWS.Path, "memory", "bot.md"), "MEM-BOT-"+cliType)
	readFileContains(t, filepath.Join(mainWS.Path, "memory", "user.md"), "MEM-USER-"+cliType)

	// --- task workspace + no-session refresh ---------------------------------
	task := env.createTask(bot.ID, projectID, cliType)
	taskWS, err := env.q.GetSession(ctx, *task.WorkspaceID)
	require.NoError(t, err)
	assert.Equal(t, cliType, taskWS.CliType, "task workspace must inherit the Bot's cli_type")

	taskInstr := filepath.Join(taskWS.Path, instructionFileFor(cliType))
	readFileContains(t, taskInstr,
		"<!-- BEGIN niuniu:bot-context -->",
		"SOUL-CORE-"+cliType, "POLICY-"+cliType, "TASK-DESC-"+cliType,
	)
	readFileNotContains(t, taskInstr, "Bot 主对话边界")
	readFileContains(t, filepath.Join(taskWS.Path, "SOUL.md"), "SOUL-CORE-"+cliType)
	readFileNotContains(t, filepath.Join(taskWS.Path, "SOUL.md"), "TASK-DESC-"+cliType)
	taskMemPath := filepath.Join(taskWS.Path, "MEMORY.md")
	readFileContains(t, taskMemPath, "MEM-BOT-"+cliType, "MEM-PROJECT-"+cliType)
	readFileNotContains(t, taskMemPath, "MEM-USER-"+cliType, "TASK-DESC-"+cliType)
	readFileContains(t, filepath.Join(taskWS.Path, "memory", "project.md"), "MEM-PROJECT-"+cliType)
	assert.NoFileExists(t, filepath.Join(taskWS.Path, "memory", "user.md"))

	// Local edit repair: forge SOUL.md, then let a memory refresh rewrite it.
	forgedSoul := filepath.Join(mainWS.Path, "SOUL.md")
	require.NoError(t, os.WriteFile(forgedSoul, []byte("locally-forged-SOUL"), 0o644))
	env.writeMemory(bot.ID, map[string]any{
		"scope": "project", "scope_id": projectID, "kind": "note", "source_type": "manual",
		"content": "NOSESSION-REFRESH-" + cliType + " 先跑 lint",
	})
	// Main has no live session yet; task has no session at all — both are
	// refreshed file-only.
	env.waitForFileContent(forgedSoul, "SOUL-CORE-"+cliType, 3*time.Second)
	readFileNotContains(t, forgedSoul, "locally-forged-SOUL")
	env.waitForFileContent(taskMemPath, "NOSESSION-REFRESH-"+cliType, 3*time.Second)
	readFileContains(t, filepath.Join(taskWS.Path, "memory", "project.md"), "NOSESSION-REFRESH-"+cliType)
	assert.Empty(t, env.promptRecordsFor(taskWS.Path), "no session should have been started for the task workspace yet")

	// --- 1. Basic running: main workspace turn 1 -----------------------------
	ev1 := env.sendAndWait(mainID, "hello turn1 smoke tests", false)
	assert.Contains(t, ev1.Content, "FAKE_"+strings.ToUpper(cliType)+"_REPLY")
	rec1 := env.waitForRecord(5*time.Second, func(r fakeRecord) bool {
		return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) && strings.Contains(r.Text, "hello turn1 smoke tests")
	})
	assert.Contains(t, rec1.Text, "<!-- BEGIN niuniu:bot-context-turn -->")
	assert.Contains(t, rec1.Text, "MEM-BOT-"+cliType)

	status, sessionID := env.waitSessionIdle(mainID)
	assert.Equal(t, "idle", status)
	assert.NotEmpty(t, sessionID, "session id should be captured for %s", cliType)

	// --- 4. MCP config + real niuniu-mcp tool calls ---------------------------
	entry := env.extractMCPEntry(cliType, mainID, mainWS.Path)
	validateMCPEntry(t, entry, mainID, env.baseURL)
	assert.Equal(t, mcpBinPath, entry.Command)

	mcpClient := startMCPClient(t, entry)
	toolList, err := mcpClient.ListTools(ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	toolNames := map[string]bool{}
	for _, tool := range toolList.Tools {
		toolNames[tool.Name] = true
	}
	assert.True(t, toolNames["bot_memory_write"], "bot_memory_write must be registered")
	assert.True(t, toolNames["bot_memory_search"], "bot_memory_search must be registered")

	writeRes, err := callTool(mcpClient, ctx, "bot_memory_write", map[string]any{
		"scope": "bot", "kind": "note", "content": "MCP-TOOL-" + cliType + " via niuniu-mcp",
	})
	require.NoError(t, err)
	require.NotNil(t, writeRes)
	assert.False(t, writeRes.IsError, "Bot workspace tool write should succeed: %s", toolResultText(writeRes))
	assert.Contains(t, toolResultText(writeRes), "MCP-TOOL-"+cliType)

	searchRes, err := callTool(mcpClient, ctx, "bot_memory_search", map[string]any{"query": "MCP-TOOL-" + cliType})
	require.NoError(t, err)
	assert.False(t, searchRes.IsError)
	assert.Contains(t, toolResultText(searchRes), "MCP-TOOL-"+cliType)

	// Non-Bot workspace: server must reject bot_memory_* calls.
	plainWS, err := env.q.CreateSession(ctx, store.CreateSessionParams{
		Kind: "agent", ProjectID: sql.NullInt64{Int64: projectID, Valid: true},
		Title: "plain-" + cliType, Path: t.TempDir(), Status: "queued",
		OwnerType: "user", OwnerID: 1, CliType: "claude",
	})
	require.NoError(t, err)
	plainEntry := mcpEntry{
		Command: entry.Command,
		Args:    []string{"--api-base", env.baseURL, "--workspace-id", strconv.FormatInt(plainWS.ID, 10)},
		Env:     map[string]string{"NIUNIU_MCP_TOKEN": mintMCPToken(t, env.q, plainWS.ID)},
	}
	plainClient := startMCPClient(t, plainEntry)
	deniedRes, deniedErr := callTool(plainClient, ctx, "bot_memory_write", map[string]any{
		"scope": "bot", "content": "NON-BOT-" + cliType,
	})
	deniedText := toolResultText(deniedRes)
	if deniedErr != nil {
		deniedText += deniedErr.Error()
	}
	assert.True(t, deniedErr != nil || (deniedRes != nil && deniedRes.IsError),
		"non-Bot workspace must be rejected (err=%v res=%+v)", deniedErr, deniedRes)
	assert.Contains(t, deniedText, "BOT_WORKSPACE_NOT_OWNED")

	// --- 3. Idle live-session refresh -----------------------------------------
	env.writeMemory(bot.ID, map[string]any{
		"scope": "bot", "kind": "preference", "source_type": "manual",
		"content": "IDLE-REFRESH-" + cliType + " smoke tests",
	})
	env.waitForFileContent(memPath, "IDLE-REFRESH-"+cliType, 3*time.Second)
	_ = env.sendAndWait(mainID, "turn2 idle refresh smoke tests", false)
	rec2 := env.waitForRecord(5*time.Second, func(r fakeRecord) bool {
		return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) && strings.Contains(r.Text, "turn2 idle refresh")
	})
	assert.Contains(t, rec2.Text, "<!-- niuniu:bot-context-update -->")
	assert.Contains(t, rec2.Text, "<!-- BEGIN niuniu:bot-context-turn -->")
	assert.Contains(t, rec2.Text, "IDLE-REFRESH-"+cliType)

	// --- 3. Active (busy-loop) refresh: queued notice delivered after turn ---
	ch := env.subscribeEvents()
	defer env.srv.EventBus().Unsubscribe(ch)
	env.sendMessage(mainID, "[[SLOW]] turn3 active refresh")
	env.waitForRecord(5*time.Second, func(r fakeRecord) bool {
		return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) && strings.Contains(r.Text, "turn3 active refresh")
	})
	env.writeMemory(bot.ID, map[string]any{
		"scope": "bot", "kind": "note", "source_type": "manual",
		"content": "ACTIVE-REFRESH-" + cliType + " queued-notice",
	})
	env.waitForFileContent(memPath, "ACTIVE-REFRESH-"+cliType, 3*time.Second)
	env.waitPromptContains(mainWS.Path, "ACTIVE-REFRESH-"+cliType, 15*time.Second)
	env.waitEvent(ch, mainID, false, 15*time.Second)
	env.waitSessionIdle(mainID)

	// --- 5. Auto memory capture: user correction + main reflection ------------
	correctionMsg := "不对，以后发布前先跑 smoke tests"
	if cliType == "claude" {
		correctionMsg += " [[AUTO_MEMORY]]"
	}
	corrEv := env.sendAndWait(mainID, correctionMsg, false)
	assert.Contains(t, corrEv.Content, "已记住")
	env.waitForMemory(bot.ID, 5*time.Second, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceUserCorrection &&
			m.Scope == "user" && strings.Contains(m.Content, "smoke tests")
	})
	env.waitForMemory(bot.ID, 5*time.Second, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceBotReflection &&
			m.Scope == "bot" && strings.Contains(m.Content, "主对话结论")
	})
	if cliType == "claude" {
		env.waitForMemory(bot.ID, 5*time.Second, func(m api.BotMemoryResponse) bool {
			return m.SourceType == service.BotMemorySourceClaudeAutoMemory &&
				strings.Contains(m.Content, "Claude auto-memory")
		})
	} else {
		for _, m := range env.listMemories(bot.ID) {
			assert.NotEqual(t, service.BotMemorySourceClaudeAutoMemory, m.SourceType,
				"non-Claude runtime should not produce Claude auto-memory rows without local files")
		}
	}

	// --- Task workspace: context, done + failed outcomes ----------------------
	chTask := env.subscribeEvents()
	defer env.srv.EventBus().Unsubscribe(chTask)
	env.sendMessage(*task.WorkspaceID, "task hello smoke tests")
	env.waitEvent(chTask, *task.WorkspaceID, false, 30*time.Second)
	env.waitSessionIdle(*task.WorkspaceID)
	taskRec := env.waitForRecord(5*time.Second, func(r fakeRecord) bool {
		return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(taskWS.Path) && strings.Contains(r.Text, "task hello")
	})
	assert.Contains(t, taskRec.Text, "<!-- BEGIN niuniu:bot-context-turn -->")
	assert.Contains(t, taskRec.Text, "NOSESSION-REFRESH-"+cliType)
	env.waitForMemory(bot.ID, 5*time.Second, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceTaskResult &&
			m.Scope == "project" && m.ScopeID == projectID &&
			m.SourceRef == fmt.Sprintf("task:%d:done", task.ID) &&
			strings.Contains(m.Content, "已完成")
	})

	chFail := env.subscribeEvents()
	defer env.srv.EventBus().Unsubscribe(chFail)
	env.sendMessage(*task.WorkspaceID, "[[FAIL]] task failure")
	failEv := env.waitEvent(chFail, *task.WorkspaceID, true, 30*time.Second)
	assert.NotEmpty(t, failEv.Content)
	env.waitForMemory(bot.ID, 5*time.Second, func(m api.BotMemoryResponse) bool {
		return m.SourceType == service.BotMemorySourceTaskResult &&
			m.SourceRef == fmt.Sprintf("task:%d:failed", task.ID) &&
			strings.Contains(m.Content, "执行失败")
	})
}

// TestRuntimeSessionIDPersistence covers the ACP/RPC backends that previously
// never persisted workspaces.session_id (omp / goose / niuniu). Each subtest
// drives the real HTTP server + fake CLI and asserts: id captured on turn 1 and
// persisted, survives a simulated server restart, a respawned backend's new id
// overwrites the stale row (these backends have no ACP session/resume; goose
// surfaces an explicit degrade notice), and session clear clears both memory
// and DB (including when no live session exists).
func TestRuntimeSessionIDPersistence(t *testing.T) {
	for _, cliType := range []string{"omp", "goose", "niuniu"} {
		cliType := cliType
		t.Run(cliType, func(t *testing.T) {
			runSessionIDPersistenceCase(t, cliType)
		})
	}
}

func runSessionIDPersistenceCase(t *testing.T, cliType string) {
	ctx := context.Background()
	env := newMatrixEnv(t, matrixOptions{})
	bot := env.createBot(cliType, 0)
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	mainWS, err := env.q.GetSession(ctx, mainID)
	require.NoError(t, err)

	getSession := func(wsID int64) (string, string) {
		w := env.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/session", wsID), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			SessionID *string `json:"sessionId"`
			Status    string  `json:"status"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		sid := ""
		if resp.SessionID != nil {
			sid = *resp.SessionID
		}
		return resp.Status, sid
	}
	dbSessionID := func(wsID int64) string {
		ws, err := env.q.GetSession(ctx, wsID)
		require.NoError(t, err)
		if !ws.AgentSessionID.Valid {
			return ""
		}
		return ws.AgentSessionID.String
	}
	waitPromptSession := func(text, wantSession string) {
		rec := env.waitForRecord(10*time.Second, func(r fakeRecord) bool {
			return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) && strings.Contains(r.Text, text)
		})
		assert.Equal(t, wantSession, rec.Session, "fake CLI prompt session for %q", text)
	}

	// 1. First turn captures the backend session id and persists it.
	env.sendAndWait(mainID, "session-id turn1", false)
	status, sid1 := env.waitSessionIdle(mainID)
	assert.Equal(t, "idle", status)
	require.NotEmpty(t, sid1, "%s must expose a session id via GET /session", cliType)
	assert.Equal(t, sid1, dbSessionID(mainID), "workspaces.session_id must match GET /session")
	waitPromptSession("session-id turn1", sid1)

	// 2. Simulate server restart: drop the in-memory session (child killed),
	// keep the persisted row, send another turn.
	env.srv.AgentProxy().RemoveSession(ctx, mainID)
	assert.Equal(t, sid1, dbSessionID(mainID), "restart simulation must keep the persisted session id")
	env.sendAndWait(mainID, "session-id turn2 after restart", false)
	status, sid2 := env.waitSessionIdle(mainID)
	assert.Equal(t, "idle", status)
	require.NotEmpty(t, sid2)
	assert.Equal(t, sid2, dbSessionID(mainID), "new backend session id must overwrite the stale persisted id")
	assert.NotEqual(t, sid1, sid2, "%s has no ACP session/resume: a respawned process opens a fresh session id", cliType)
	waitPromptSession("session-id turn2 after restart", sid2)
	if cliType == "goose" {
		// Real goose ACP advertises loadSession=false: the host must surface the
		// explicit degrade notice so context loss is not silent.
		msgs, err := env.q.ListSessionMessagesLatest(ctx, store.ListSessionMessagesLatestParams{SessionID: mainID, Limit: 50})
		require.NoError(t, err)
		foundNotice := false
		for _, m := range msgs {
			if strings.Contains(m.Content, "上下文未恢复") && strings.Contains(m.Content, "loadSession") {
				foundNotice = true
				break
			}
		}
		assert.True(t, foundNotice, "goose resume degrade must emit a persisted system notice")
	}

	// 3. Clear session: old id cleared in DB + memory, next turn gets a fresh id.
	w := env.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/session/clear", mainID), "")
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Empty(t, dbSessionID(mainID), "clear must clear the persisted session id")
	_, sidAfterClear := getSession(mainID)
	assert.Empty(t, sidAfterClear, "clear must clear the in-memory session id")
	env.sendAndWait(mainID, "session-id turn3 after clear", false)
	_, sid3 := env.waitSessionIdle(mainID)
	require.NotEmpty(t, sid3)
	assert.NotEqual(t, sid2, sid3)
	assert.Equal(t, sid3, dbSessionID(mainID))
	waitPromptSession("session-id turn3 after clear", sid3)

	// 4. Clear with no live session (post-restart state) must still clear the
	// persisted session id.
	env.srv.AgentProxy().RemoveSession(ctx, mainID)
	require.Equal(t, sid3, dbSessionID(mainID))
	w = env.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/session/clear", mainID), "")
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Empty(t, dbSessionID(mainID), "clear without a live session must clear the persisted session id")
}

// TestRuntimeGooseResumeViaSessionLoad exercises the resume half of the goose
// integration: when the ACP agent advertises loadSession, a restart must pass
// the persisted id into session/load and keep the same session id into DB/API.
func TestRuntimeGooseResumeViaSessionLoad(t *testing.T) {
	ctx := context.Background()
	env := newMatrixEnv(t, matrixOptions{extraEnv: map[string]string{
		"FAKECLI_GOOSE_LOAD_SESSION": "1",
	}})
	bot := env.createBot("goose", 0)
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	mainWS, err := env.q.GetSession(ctx, mainID)
	require.NoError(t, err)

	env.sendAndWait(mainID, "goose-resume turn1", false)
	_, sid1 := env.waitSessionIdle(mainID)
	require.NotEmpty(t, sid1)

	env.srv.AgentProxy().RemoveSession(ctx, mainID)
	env.sendAndWait(mainID, "goose-resume turn2", false)
	_, sid2 := env.waitSessionIdle(mainID)
	assert.Equal(t, sid1, sid2, "session/load must keep the persisted session id")
	ws, err := env.q.GetSession(ctx, mainID)
	require.NoError(t, err)
	require.True(t, ws.AgentSessionID.Valid)
	assert.Equal(t, sid1, ws.AgentSessionID.String)

	rec := env.waitForRecord(10*time.Second, func(r fakeRecord) bool {
		return r.Event == "session_new" && r.Resumed &&
			filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path)
	})
	assert.Equal(t, sid1, rec.Session, "session/load must be called with the persisted session id")

	msgs, err := env.q.ListSessionMessagesLatest(ctx, store.ListSessionMessagesLatestParams{SessionID: mainID, Limit: 50})
	require.NoError(t, err)
	for _, m := range msgs {
		assert.NotContains(t, m.Content, "上下文未恢复", "successful resume must not emit a degrade notice")
	}
}

func (e *matrixEnv) waitSessionIdle(wsID int64) (string, string) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var lastStatus, lastSID string
	for time.Now().Before(deadline) {
		w := e.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/session", wsID), "")
		if w.Code == http.StatusOK {
			var resp struct {
				SessionID *string `json:"sessionId"`
				Status    string  `json:"status"`
			}
			if json.Unmarshal(w.Body.Bytes(), &resp) == nil {
				lastStatus = resp.Status
				if resp.SessionID != nil {
					lastSID = *resp.SessionID
				}
				if resp.Status == "idle" {
					return resp.Status, lastSID
				}
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	e.t.Fatalf("session %d did not become idle (last status=%q)", wsID, lastStatus)
	return "", ""
}
