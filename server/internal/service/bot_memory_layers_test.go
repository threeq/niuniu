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

func testAgentStateDir(t *testing.T, home, cwd string) string {
	t.Helper()
	escaped := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, cwd)
	return filepath.Join(home, ".niuniu-agent", "projects", escaped)
}

func testWriteFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestBotMemoryLayersService_SnapshotAllLayers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	env := newBotTestEnv(t)
	memSvc := service.NewBotMemoryService(env.q, env.db)
	projectMemSvc := service.NewMemoryService(env.q, env.db, "echo")
	layersSvc := service.NewBotMemoryLayersService(env.q, env.db, memSvc)

	bot := env.newBot(t, env.owner1, "layer-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(env.p1.ID)
		in.ProjectIDs = []int64{env.p1.ID}
	})
	mainWS, err := env.q.GetWorkspace(env.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)

	task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "实现统一记忆面板",
		Metadata: `{"description":"让侧边栏显示所有记忆层次"}`,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	taskWS, err := env.q.GetWorkspace(env.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)

	run, err := env.svc.CreateBotRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, TaskID: &task.ID,
		TriggerType: service.BotTriggerBot, TriggerRef: "task:test",
		InputSummary: "执行统一记忆面板任务",
	})
	require.NoError(t, err)
	run, err = env.q.StartBotRun(env.ctx, run.ID)
	require.NoError(t, err)

	// 1. Four-scope bot memories + core.
	for _, in := range []service.WriteBotMemoryInput{
		{Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Content: "BOT-DURABLE"},
		{Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Kind: "core", Content: "CORE-IDENTITY"},
		{Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeUser, Content: "USER-PREF"},
		{Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeProject, ScopeID: env.p1.ID, Content: "BOT-PROJECT-SCOPE"},
		{Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeRun, ScopeID: run.ID, Content: "RUN-SCRATCH"},
	} {
		_, werr := memSvc.Write(env.ctx, in)
		require.NoError(t, werr)
	}

	// 2. Unified project memories (one active, one soft-deleted).
	activeProjMem, err := projectMemSvc.Create(env.ctx, service.CreateMemoryInput{
		Owner: env.owner1, ProjectID: int64Ptr(env.p1.ID),
		MemType: "decision", Title: "项目约定 A", Content: "DEPLOY-ON-FRIDAY", Source: "extract",
	})
	require.NoError(t, err)
	deletedProjMem, err := projectMemSvc.Create(env.ctx, service.CreateMemoryInput{
		Owner: env.owner1, ProjectID: int64Ptr(env.p1.ID),
		MemType: "gotcha", Title: "旧坑", Content: "STALE-GOTCHA", Source: "manual",
	})
	require.NoError(t, err)
	require.NoError(t, projectMemSvc.SoftDelete(env.ctx, deletedProjMem.ID))

	// 3. Learnings file + workspace task + todos on the task workspace.
	testWriteFile(t, filepath.Join(taskWS.Path, ".learnings.generated.md"), "# Project Memory\n\n- DEPLOY-ON-FRIDAY\n")
	stateDir := testAgentStateDir(t, home, taskWS.Path)
	testWriteFile(t, filepath.Join(stateDir, "session-state.json"),
		`{"goal":"完成统一记忆面板","key_decisions":["分层展示"],"open_items":["补测试"],"compactions":2}`)
	testWriteFile(t, filepath.Join(stateDir, "history", "100-0000.json"),
		`{"at":1700000000,"role":"user","text":"HISTORY-DETAIL-TOKEN"}`)
	testWriteFile(t, filepath.Join(stateDir, "sessions", "sess-1.json"),
		`{"id":"sess-1","saved_at":"2026-12-20T10:00:00Z","messages":[{"role":"user","blocks":[{"type":"text","text":"SESSION-PREVIEW"}]}]}`)
	testWriteFile(t, filepath.Join(stateDir, "impression.md"), "技术栈: Go/TS\n关键决策: 分层\n")
	testWriteFile(t, filepath.Join(stateDir, "todos.json"), `[{"content":"STEP-IN-PROGRESS","status":"in_progress"}]`)

	// 4. niuniu-agent native memory (project + user layers).
	testWriteFile(t, filepath.Join(taskWS.Path, ".niuniu-agent", "memory", "deploy-rule.md"),
		"---\ntitle: Deploy Rule\ntype: gotcha\ndomain: decision\nlifecycle: open\nupdated: 2026-12-20T10:00:00Z\n---\n\nNATIVE-PROJECT-ENTRY\n")
	testWriteFile(t, filepath.Join(home, ".niuniu-agent", "memory", "user-pref.md"),
		"---\ntitle: User Pref\ntype: user\nlifecycle: open\nupdated: 2026-12-21T10:00:00Z\n---\n\nNATIVE-USER-ENTRY\n")

	// 5. Claude Code auto-memory for the main workspace.
	claudeKey := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, filepath.Clean(mainWS.Path))
	testWriteFile(t, filepath.Join(home, ".claude", "projects", claudeKey, "memory", "topic.md"),
		"---\nname: Claude Topic\ndescription: CLAUDE-OTHER-ENGINE\n---\n\nClaude body\n")

	// 6. DB session state, chat messages and workspace tasks.
	require.NoError(t, env.q.UpsertSessionState(env.ctx, store.UpsertSessionStateParams{
		WorkspaceID: taskWS.ID, SessionID: "sess-1", RepoStates: "{}", LastUserMsg: "继续实现",
	}))
	_, err = env.db.Exec(`INSERT INTO agent_messages (id, workspace_id, role, content, message_id, event_type) VALUES (?,?,?,?,?,?)`,
		"msg-1", taskWS.ID, "user", "DB-MESSAGE-CONTENT", "m1", "text")
	require.NoError(t, err)

	snap, err := layersSvc.Snapshot(env.ctx, service.BotMemoryLayersInput{Owner: env.owner1, BotID: bot.ID})
	require.NoError(t, err)

	// Layers metadata.
	require.Len(t, snap.Layers, 6)
	byKey := map[string]service.MemoryLayerSummary{}
	for _, l := range snap.Layers {
		byKey[l.Key] = l
	}
	assert.Equal(t, 3, byKey[service.MemoryLayerKeyBot].Count, "bot+user+core")
	assert.True(t, byKey[service.MemoryLayerKeyBot].Injected)
	assert.True(t, byKey[service.MemoryLayerKeyBot].Editable)
	assert.False(t, byKey[service.MemoryLayerKeySession].Editable)
	assert.True(t, byKey[service.MemoryLayerKeySession].Clearable)
	assert.True(t, byKey[service.MemoryLayerKeyAgentNative].Clearable)
	assert.False(t, byKey[service.MemoryLayerKeyOtherEngine].Injected)

	// Project layer.
	var sawActive, sawArchived bool
	for _, pm := range snap.ProjectMemories {
		if pm.Memory.ID == activeProjMem.ID {
			sawActive = true
			assert.Equal(t, "active", pm.Status)
			assert.Equal(t, "p1", pm.ProjectName)
		}
		if pm.Memory.ID == deletedProjMem.ID {
			sawArchived = true
			assert.Equal(t, "archived", pm.Status)
		}
	}
	assert.True(t, sawActive)
	assert.True(t, sawArchived)
	require.NotEmpty(t, snap.LearningsFiles)
	var learnTxt string
	for _, f := range snap.LearningsFiles {
		if f.WorkspaceID == taskWS.ID {
			assert.True(t, f.Exists)
			learnTxt = f.Content
		}
	}
	assert.Contains(t, learnTxt, "DEPLOY-ON-FRIDAY")

	// Run layer.
	require.Len(t, snap.Runs, 1)
	assert.Equal(t, run.ID, snap.Runs[0].RunID)
	assert.Equal(t, "实现统一记忆面板", snap.Runs[0].TaskTitle)
	assert.Equal(t, taskWS.ID, *snap.Runs[0].WorkspaceID)
	assert.NotEmpty(t, snap.Runs[0].MemoryIDs)
	require.NotEmpty(t, snap.Runs[0].Todos)
	assert.Equal(t, "STEP-IN-PROGRESS", snap.Runs[0].Todos[0].Content)

	// Session layer for the task workspace.
	var taskSess *service.SessionMemoryContext
	for i := range snap.Sessions {
		if snap.Sessions[i].WorkspaceID == taskWS.ID {
			taskSess = &snap.Sessions[i]
		}
	}
	require.NotNil(t, taskSess)
	assert.True(t, taskSess.SessionState.Exists)
	assert.Equal(t, "完成统一记忆面板", taskSess.SessionState.Goal)
	assert.Equal(t, 2, taskSess.SessionState.Compactions)
	require.Len(t, taskSess.DbSnapshots, 1)
	assert.Equal(t, "继续实现", taskSess.DbSnapshots[0].LastUserMsg)
	require.NotEmpty(t, taskSess.History)
	assert.Contains(t, taskSess.History[0].Text, "HISTORY-DETAIL-TOKEN")
	require.NotEmpty(t, taskSess.Snapshots)
	assert.Equal(t, "SESSION-PREVIEW", taskSess.Snapshots[0].Preview)
	require.NotEmpty(t, taskSess.Messages)
	assert.Equal(t, "DB-MESSAGE-CONTENT", taskSess.Messages[0].Content)
	assert.True(t, taskSess.Impression.Exists)
	assert.Contains(t, taskSess.Impression.Content, "技术栈")

	// Agent native layer.
	require.Len(t, snap.AgentNative.UserLayer.Entries, 1)
	assert.Equal(t, "NATIVE-USER-ENTRY", snap.AgentNative.UserLayer.Entries[0].Content)
	require.NotEmpty(t, snap.AgentNative.ProjectLayers)
	var foundProjectNative bool
	for _, pl := range snap.AgentNative.ProjectLayers {
		if pl.WorkspaceID == taskWS.ID {
			for _, e := range pl.Entries {
				if e.Title == "Deploy Rule" {
					foundProjectNative = true
					assert.Equal(t, "active", e.Status)
					assert.Contains(t, e.Content, "NATIVE-PROJECT-ENTRY")
				}
			}
			assert.True(t, pl.Impression.Exists)
		}
	}
	assert.True(t, foundProjectNative, "expected project-layer native entry")

	// Other engine layer.
	var foundClaude bool
	for _, oe := range snap.OtherEngines {
		if oe.WorkspaceID == mainWS.ID {
			assert.True(t, oe.Exists)
			for _, e := range oe.Entries {
				if e.Description == "CLAUDE-OTHER-ENGINE" {
					foundClaude = true
				}
			}
		}
	}
	assert.True(t, foundClaude, "expected Claude auto-memory entry")

	// Query filtering.
	filtered, err := layersSvc.Snapshot(env.ctx, service.BotMemoryLayersInput{
		Owner: env.owner1, BotID: bot.ID, Query: "DEPLOY-ON-FRIDAY",
	})
	require.NoError(t, err)
	require.Len(t, filtered.ProjectMemories, 1)
	assert.Equal(t, activeProjMem.ID, filtered.ProjectMemories[0].Memory.ID)

	// Ownership isolation: another owner cannot read this Bot's layers.
	_, err = layersSvc.Snapshot(env.ctx, service.BotMemoryLayersInput{Owner: env.owner2, BotID: bot.ID})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotMemoryLayersService_ResetSessionAndNativeWithAudit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	env := newBotTestEnv(t)
	memSvc := service.NewBotMemoryService(env.q, env.db)
	layersSvc := service.NewBotMemoryLayersService(env.q, env.db, memSvc)
	bot := env.newBot(t, env.owner1, "reset-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(env.p1.ID)
		in.ProjectIDs = []int64{env.p1.ID}
	})
	task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "清理测试任务",
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	ws, err := env.q.GetWorkspace(env.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	stateDir := testAgentStateDir(t, home, ws.Path)
	testWriteFile(t, filepath.Join(stateDir, "session-state.json"), `{"goal":"x","key_decisions":[],"open_items":[],"compactions":1}`)
	testWriteFile(t, filepath.Join(stateDir, "history", "1-0000.json"), `{"at":1,"role":"user","text":"hi"}`)
	testWriteFile(t, filepath.Join(stateDir, "sessions", "s1.json"), `{"id":"s1","messages":[]}`)
	testWriteFile(t, filepath.Join(stateDir, "impression.md"), "impression")
	testWriteFile(t, filepath.Join(ws.Path, ".niuniu-agent", "memory", "rule.md"), "---\ntitle: Rule\ntype: gotcha\n---\nbody")
	testWriteFile(t, filepath.Join(home, ".niuniu-agent", "memory", "user.md"), "---\ntitle: User\n---\nbody")

	// Unconfirmed reset is rejected and audited as denied.
	_, err = layersSvc.Reset(env.ctx, service.ResetBotMemoryLayerInput{
		Owner: env.owner1, BotID: bot.ID, Layer: service.MemoryResetLayerSession,
		Target: service.MemoryResetTargetAll, WorkspaceID: &ws.ID,
	})
	assert.ErrorIs(t, err, service.ErrBotMemoryResetConfirmRequired)
	events, err := env.q.ListBotAuditEvents(env.ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID, Limit: 10,
	})
	require.NoError(t, err)
	require.NotEmpty(t, events)
	assert.Equal(t, service.BotAuditEventMemoryReset, events[0].EventType)
	assert.Equal(t, service.BotAuditOutcomeDenied, events[0].Outcome)

	// Confirmed session reset removes files and DB rows.
	require.NoError(t, env.q.UpsertSessionState(env.ctx, store.UpsertSessionStateParams{
		WorkspaceID: ws.ID, SessionID: "s1", RepoStates: "{}", LastUserMsg: "hello",
	}))
	_, err = env.db.Exec(`INSERT INTO agent_messages (id, workspace_id, role, content, message_id, event_type) VALUES (?,?,?,?,?,?)`,
		"m-reset", ws.ID, "user", "hello", "m1", "text")
	require.NoError(t, err)

	res, err := layersSvc.Reset(env.ctx, service.ResetBotMemoryLayerInput{
		Owner: env.owner1, BotID: bot.ID, Layer: service.MemoryResetLayerSession,
		Target: service.MemoryResetTargetAll, WorkspaceID: &ws.ID, Confirm: true,
	})
	require.NoError(t, err)
	assert.Greater(t, res.RemovedFiles, 0)
	assert.Greater(t, res.RemovedRows, int64(0))
	assert.NotZero(t, res.AuditEventID)
	_, statErr := os.Stat(filepath.Join(stateDir, "session-state.json"))
	assert.True(t, os.IsNotExist(statErr))
	_, statErr = os.Stat(filepath.Join(stateDir, "history"))
	assert.True(t, os.IsNotExist(statErr))
	remaining, err := env.q.CountAgentMessages(env.ctx, ws.ID)
	require.NoError(t, err)
	assert.Zero(t, remaining)

	// Native reset: project layer for this workspace + user layer globally + impression.
	res, err = layersSvc.Reset(env.ctx, service.ResetBotMemoryLayerInput{
		Owner: env.owner1, BotID: bot.ID, Layer: service.MemoryResetLayerAgentNative,
		Target: service.MemoryResetTargetAll, WorkspaceID: &ws.ID, Confirm: true,
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.RemovedEntries, 1)
	_, statErr = os.Stat(filepath.Join(ws.Path, ".niuniu-agent", "memory"))
	assert.True(t, os.IsNotExist(statErr))
	_, statErr = os.Stat(filepath.Join(home, ".niuniu-agent", "memory"))
	assert.True(t, os.IsNotExist(statErr))
	_, statErr = os.Stat(filepath.Join(stateDir, "impression.md"))
	assert.True(t, os.IsNotExist(statErr))

	// The bot's own four-scope memories are untouched by session/native resets.
	_, werr := memSvc.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot, Content: "KEEP-ME",
	})
	require.NoError(t, werr)
	botMems, err := memSvc.List(env.ctx, env.owner1, bot.ID, service.BotMemoryListFilter{})
	require.NoError(t, err)
	require.Len(t, botMems, 1)

	// Invalid target / workspace errors.
	_, err = layersSvc.Reset(env.ctx, service.ResetBotMemoryLayerInput{
		Owner: env.owner1, BotID: bot.ID, Layer: service.MemoryResetLayerSession,
		Target: "bogus", Confirm: true,
	})
	assert.ErrorIs(t, err, service.ErrBotMemoryResetInvalidTarget)
	otherWS := env.newWorkspace(t, env.owner1, "other-ws")
	_, err = layersSvc.Reset(env.ctx, service.ResetBotMemoryLayerInput{
		Owner: env.owner1, BotID: bot.ID, Layer: service.MemoryResetLayerSession,
		Target: service.MemoryResetTargetAll, WorkspaceID: &otherWS.ID, Confirm: true,
	})
	assert.ErrorIs(t, err, service.ErrBotMemoryResetInvalidWorkspace)

	// Audit entries all carry the memory_reset event type and allowed/denied outcome.
	events, err = env.q.ListBotAuditEvents(env.ctx, store.ListBotAuditEventsParams{
		BotID: bot.ID, OwnerType: env.owner1.Type, OwnerID: env.owner1.ID, Limit: 20,
	})
	require.NoError(t, err)
	var allowed, denied int
	for _, ev := range events {
		if ev.EventType != service.BotAuditEventMemoryReset {
			continue
		}
		switch ev.Outcome {
		case service.BotAuditOutcomeAllowed:
			allowed++
		case service.BotAuditOutcomeDenied:
			denied++
		}
	}
	assert.Equal(t, 2, allowed)
	assert.Equal(t, 1, denied)
}
