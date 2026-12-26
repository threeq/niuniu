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

func writeFileForTest(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestBotMemoryHubE2E_LayersSessionAgentLocalProject(t *testing.T) {
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	t.Setenv("HOME", home)

	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	project, err := q.CreateProject(ctx, store.CreateProjectParams{
		Name: "项目甲", OwnerType: "user", OwnerID: 0,
	})
	require.NoError(t, err)
	h := srv.Engine()

	// Create Bot linked to the project; main workspace is provisioned.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"记忆中心","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainWS, err := q.GetWorkspace(ctx, *bot.MainWorkspaceID)
	require.NoError(t, err)
	base := "/api/bots/" + itoa(bot.ID)

	// Seed bot/project/user/run memories.
	w = botReq(t, h, http.MethodPost, base+"/memories", `{"scope":"bot","content":"BOT-PREF-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories", `{"scope":"user","scope_id":0,"content":"USER-PREF-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":`+itoa(project.ID)+`,"content":"PROJECT-CONVENTION-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/runs",
		`{"project_id":`+itoa(project.ID)+`,"input_summary":"run input","status":"running"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var run api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
	w = botReq(t, h, http.MethodPatch, base+"/runs/"+itoa(run.ID), `{"status":"running"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"run","scope_id":`+itoa(run.ID)+`,"content":"RUN-INTERMEDIATE-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	// Unified project memory store.
	w = botReq(t, h, http.MethodPost, "/api/memories",
		`{"project_id":`+itoa(project.ID)+`,"mem_type":"decision","title":"历史决策","content":"统一项目记忆内容"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Workspace session state artifacts.
	stateDir := filepath.Join(home, ".niuniu-agent", "projects", escapePathForTest(mainWS.Path))
	writeFileForTest(t, filepath.Join(stateDir, "session-state.json"),
		`{"summary":"正在处理任务","api_key":"sk-ant-api03-abcdefghijklmnopqrstuvwxyz","items":["保留"]}`)
	writeFileForTest(t, filepath.Join(stateDir, "impression.md"), "用户偏好简洁回复")
	writeFileForTest(t, filepath.Join(stateDir, "todos.json"),
		`[{"content":"完成面板","status":"in_progress"}]`)
	writeFileForTest(t, filepath.Join(stateDir, "history", "2026-12-26-a.json"),
		`{"message":"archived token ghp_abcdefghijklmnopqrstuvwxyz012345"}`)

	// niuniu-agent native memory (user + project layers).
	writeFileForTest(t, filepath.Join(home, ".niuniu-agent", "memory", "user-pref.md"),
		"---\ntitle: 咖啡偏好\ntype: user\ndomain: preference\ntags: coffee,drink\nlifecycle: open\ncreated: 2026-12-01T00:00:00Z\nupdated: 2026-12-20T00:00:00Z\n---\n\n用户喜欢美式咖啡\n")
	writeFileForTest(t, filepath.Join(mainWS.Path, ".niuniu-agent", "memory", "proj-gotcha.md"),
		"---\ntitle: 项目坑点\ntype: gotcha\ndomain: environment\nlifecycle: expired\nexpires_at: 2026-01-01T00:00:00Z\nupdated: 2026-12-02T00:00:00Z\n---\n\n旧环境问题\n")

	// Other local memory sources.
	claudeDir := filepath.Join(home, ".claude", "projects", escapePathForTest(mainWS.Path), "memory")
	writeFileForTest(t, filepath.Join(claudeDir, "claude-note.md"), "# note\nclaude auto memory")
	writeFileForTest(t, filepath.Join(mainWS.Path, "CLAUDE.md"), "# project instructions")

	// .learnings.generated.md in the workspace.
	writeFileForTest(t, filepath.Join(mainWS.Path, ".learnings.generated.md"),
		"# Project Memory\n- 发布前先跑测试")

	// 1. Overview.
	w = botReq(t, h, http.MethodGet, base+"/memory/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var overview service.BotMemoryOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &overview))
	require.Len(t, overview.Layers, 6)
	keys := make([]string, 0, len(overview.Layers))
	for _, l := range overview.Layers {
		keys = append(keys, l.Key)
	}
	assert.Equal(t, []string{"bot", "project", "run", "session", "agent_native", "other"}, keys)
	layerByKey := map[string]service.BotMemoryLayerInfo{}
	for _, l := range overview.Layers {
		layerByKey[l.Key] = l
	}
	assert.GreaterOrEqual(t, layerByKey["bot"].Counts.Active, 2)
	assert.False(t, layerByKey["bot"].ReadOnly)
	assert.GreaterOrEqual(t, layerByKey["project"].Counts.Active, 2) // bot project memory + unified project memory
	assert.Equal(t, 1, layerByKey["run"].Counts.Active)
	assert.True(t, layerByKey["session"].Available)
	assert.True(t, layerByKey["session"].ReadOnly)
	assert.True(t, layerByKey["session"].Controllable)
	assert.Equal(t, 4, layerByKey["session"].Counts.Active)
	assert.True(t, layerByKey["agent_native"].Available)
	assert.True(t, layerByKey["agent_native"].ReadOnly)
	assert.Equal(t, 2, layerByKey["agent_native"].Counts.Active+layerByKey["agent_native"].Counts.Expired)
	assert.GreaterOrEqual(t, layerByKey["other"].Counts.Active, 2)

	// Main chat context injects bot + user scopes only.
	assert.Equal(t, 2, overview.Context.InjectedMemoryCount)
	assert.Len(t, overview.Context.InjectedMemoryIDs, 2)
	assert.True(t, overview.Context.IsMain)
	require.NotNil(t, overview.Context.WorkspaceID)
	assert.Equal(t, mainWS.ID, *overview.Context.WorkspaceID)
	require.Len(t, overview.Projects, 1)
	assert.Equal(t, 1, overview.Projects[0].UnifiedMemoryCount)
	assert.Equal(t, 1, overview.Projects[0].BotMemoryCount)
	require.NotEmpty(t, overview.Runs)
	assert.Equal(t, run.ID, overview.Runs[0].ID)
	assert.Equal(t, "running", overview.Runs[0].Status)
	assert.Equal(t, 1, overview.Runs[0].Counts.Active)
	assert.NotEmpty(t, overview.Workspaces)

	// 2. Session memory read: structured, redacted, history and todos present.
	w = botReq(t, h, http.MethodGet, base+"/memory/session", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var session service.BotSessionMemory
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &session))
	assert.True(t, session.Available)
	assert.NotNil(t, session.SessionState)
	assert.NotContains(t, string(session.SessionState), "sk-ant-api03")
	assert.Contains(t, string(session.SessionState), "[REDACTED]")
	assert.Contains(t, session.Impression, "用户偏好简洁回复")
	assert.NotNil(t, session.Todos)
	assert.Contains(t, string(session.Todos), "完成面板")
	require.Len(t, session.History, 1)
	assert.Equal(t, "2026-12-26-a.json", session.History[0].Name)
	assert.NotContains(t, session.History[0].Preview, "ghp_abcdefghijklmnopqrstuvwxyz012345")
	assert.Contains(t, session.History[0].Preview, "[REDACTED]")
	assert.Equal(t, 4, session.Counts.Active)

	// 3. Session reset requires confirmation + valid targets, then writes audit.
	w = botReq(t, h, http.MethodPost, base+"/memory/session/reset", `{"targets":["state"]}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_CONFIRM_REQUIRED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/memory/session/reset", `{"targets":["bogus"],"confirm":true}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memory/session/reset", `{"confirm":true,"targets":["state","history"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var reset service.ResetBotSessionMemoryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reset))
	assert.Equal(t, mainWS.ID, reset.WorkspaceID)
	require.NotNil(t, reset.AuditEvent)
	_, statErr := os.Stat(filepath.Join(stateDir, "session-state.json"))
	assert.True(t, os.IsNotExist(statErr))
	_, statErr = os.Stat(filepath.Join(stateDir, "history"))
	assert.True(t, os.IsNotExist(statErr))
	_, statErr = os.Stat(filepath.Join(stateDir, "impression.md"))
	assert.NoError(t, statErr, "untargeted artifacts stay intact")
	w = botReq(t, h, http.MethodGet, base+"/audit-events", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "memory_session_reset")

	// 4. Agent native memory read + search + controlled delete.
	w = botReq(t, h, http.MethodGet, base+"/memory/agent-native", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var agent service.BotAgentNativeMemory
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &agent))
	assert.True(t, agent.ReadOnly)
	assert.True(t, agent.Controllable)
	require.Len(t, agent.Layers, 2)
	assert.Equal(t, "user", agent.Layers[0].Layer)
	assert.Equal(t, "project", agent.Layers[1].Layer)
	assert.Contains(t, agent.Layers[0].StoragePath, ".niuniu-agent")
	require.Len(t, agent.Layers[0].Entries, 1)
	assert.Equal(t, "咖啡偏好", agent.Layers[0].Entries[0].Title)
	assert.Equal(t, "preference", agent.Layers[0].Entries[0].Domain)
	assert.Equal(t, "open", agent.Layers[0].Entries[0].Lifecycle)
	require.Len(t, agent.Layers[1].Entries, 1)
	assert.Equal(t, "expired", agent.Layers[1].Entries[0].EffectiveLifecycle)
	assert.False(t, agent.Layers[1].Entries[0].Active)

	w = botReq(t, h, http.MethodGet, base+"/memory/agent-native?q=咖啡", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var filtered service.BotAgentNativeMemory
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &filtered))
	assert.Equal(t, 1, filtered.Total)

	w = botReq(t, h, http.MethodPost, base+"/memory/agent-native/delete",
		`{"layer":"user","id":"user-pref"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memory/agent-native/delete",
		`{"layer":"user","id":"../escape","confirm":true}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memory/agent-native/delete",
		`{"layer":"user","id":"user-pref","confirm":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var del service.DeleteBotAgentMemoryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &del))
	assert.True(t, del.Deleted)
	assert.Equal(t, "user", del.Layer)
	_, statErr = os.Stat(filepath.Join(home, ".niuniu-agent", "memory", "user-pref.md"))
	assert.True(t, os.IsNotExist(statErr))

	// 5. Other local memory sources.
	w = botReq(t, h, http.MethodGet, base+"/memory/local", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var local service.BotLocalMemory
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &local))
	require.Len(t, local.Sources, 2)
	assert.Equal(t, "claude_auto_memory", local.Sources[0].Key)
	assert.Equal(t, 1, local.Sources[0].EntryCount)
	assert.Equal(t, "claude-note.md", local.Sources[0].Entries[0].Name)
	assert.True(t, local.Sources[0].IncludedInContext)
	assert.False(t, local.Sources[0].ManagedByNiuNiu)
	assert.Equal(t, "workspace_instructions", local.Sources[1].Key)
	assert.Equal(t, 1, local.Sources[1].EntryCount)
	assert.Equal(t, "CLAUDE.md", local.Sources[1].Entries[0].Name)

	// 6. Project memory context (.learnings.generated.md).
	w = botReq(t, h, http.MethodGet, base+"/memory/project?project_id="+itoa(project.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var projCtx service.BotProjectMemoryContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projCtx))
	assert.True(t, projCtx.Available)
	assert.True(t, projCtx.LearningsFile.Exists)
	assert.Contains(t, projCtx.LearningsFile.Content, "发布前先跑测试")

	// Cross-owner / cross-bot isolation via a second owner's bot.
	otherBot := botReq(t, h, http.MethodPost, "/api/bots?owner=org:99", `{"name":"other"}`)
	require.Equal(t, http.StatusCreated, otherBot.Code, otherBot.Body.String())
	var ob api.BotResponse
	require.NoError(t, json.Unmarshal(otherBot.Body.Bytes(), &ob))
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(ob.ID)+"/memory/overview", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(ob.ID)+"/memory/overview?owner=org:99", "")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(ob.ID)+"/memory/session?owner=org:99&workspace_id="+itoa(mainWS.ID), "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Write a new bot memory and verify the overview reflects it immediately.
	w = botReq(t, h, http.MethodPost, base+"/memories", `{"scope":"bot","content":"AFTER-REFRESH"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, base+"/memory/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var after service.BotMemoryOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &after))
	assert.Equal(t, 3, after.Context.InjectedMemoryCount)
}

// escapePathForTest mirrors the agent's cwd → state-dir segment convention.
func escapePathForTest(cwd string) string {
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
