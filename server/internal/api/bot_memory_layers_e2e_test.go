package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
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

func TestBotMemoryLayersE2E_AllLayersAndConfirmedReset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{
		Name: "layer-project", OwnerType: "user", OwnerID: 0,
	})
	require.NoError(t, err)

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"分层记忆助手","default_project_id":`+itoa(p.ID)+`,"project_ids":[`+itoa(p.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// Four-scope memories.
	w = botReq(t, h, http.MethodPost, base+"/memories", `{"scope":"bot","content":"BOT-API-MEMORY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories", `{"scope":"user","content":"USER-API-MEMORY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":`+itoa(p.ID)+`,"content":"BOT-PROJECT-MEMORY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Unified project memory.
	w = botReq(t, h, http.MethodPost, "/api/memories",
		`{"project_id":`+itoa(p.ID)+`,"mem_type":"decision","title":"统一项目记忆","content":"UNIFIED-API-PROJECT","source":"manual"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Task + workspace + run.
	w = botReq(t, h, http.MethodPost, base+"/sessions",
		`{"task_type":"agent","title":"层级面板任务","project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.WorkspaceID)

	w = botReq(t, h, http.MethodPost, base+"/runs",
		`{"session_id":`+itoa(task.ID)+`,"project_id":`+itoa(p.ID)+`,"trigger_type":"bot","input_summary":"运行上下文"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var run api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"run","scope_id":`+itoa(run.ID)+`,"content":"RUN-API-MEMORY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	ws, err := q.GetSession(ctx, *task.WorkspaceID)
	require.NoError(t, err)
	escaped := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, ws.Path)
	stateDir := filepath.Join(home, ".niuniu-agent", "projects", escaped)
	write := func(path, content string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	write(filepath.Join(ws.Path, ".learnings.generated.md"), "# Project Memory\n- LEARNINGS-FILE")
	write(filepath.Join(ws.Path, ".niuniu-agent", "memory", "rule.md"),
		"---\ntitle: Native Rule\ntype: gotcha\nlifecycle: open\n---\nNATIVE-RULE-CONTENT")
	write(filepath.Join(stateDir, "session-state.json"),
		`{"goal":"API session goal","key_decisions":["k"],"open_items":["o"],"compactions":1}`)
	write(filepath.Join(stateDir, "history", "1-0000.json"), `{"at":1,"role":"user","text":"API-HISTORY"}`)
	write(filepath.Join(stateDir, "sessions", "s1.json"),
		`{"id":"s1","messages":[{"role":"user","blocks":[{"type":"text","text":"API-SNAPSHOT"}]}]}`)
	write(filepath.Join(stateDir, "impression.md"), "API impression")

	// GET memory layers.
	w = botReq(t, h, http.MethodGet, base+"/memory-layers", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var layers api.BotMemoryLayersResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &layers))
	assert.Equal(t, bot.ID, layers.BotID)
	require.Len(t, layers.Layers, 6)
	assert.Len(t, layers.BotMemories, 4)
	require.NotEmpty(t, layers.ProjectMemories)
	assert.Equal(t, "UNIFIED-API-PROJECT", layers.ProjectMemories[0].Content)
	assert.Equal(t, "active", layers.ProjectMemories[0].Status)
	var foundLearnings, foundNative, foundOther bool
	for _, f := range layers.LearningsFiles {
		if f.Exists && strings.Contains(f.Content, "LEARNINGS-FILE") {
			foundLearnings = true
		}
	}
	for _, e := range layers.AgentNative.ProjectLayers {
		for _, n := range e.Entries {
			if strings.Contains(n.Content, "NATIVE-RULE-CONTENT") {
				foundNative = true
			}
		}
	}
	for _, oe := range layers.OtherEngines {
		assert.False(t, oe.Exists, "no Claude auto-memory created in this test")
		foundOther = true
	}
	assert.True(t, foundLearnings)
	assert.True(t, foundNative)
	assert.True(t, foundOther)
	require.Len(t, layers.Runs, 1)
	assert.Equal(t, run.ID, layers.Runs[0].RunID)
	require.Len(t, layers.Runs[0].Memories, 1)
	assert.Equal(t, "RUN-API-MEMORY", layers.Runs[0].Memories[0].Content)
	var taskSession *service.SessionMemoryContext
	for i := range layers.Sessions {
		if layers.Sessions[i].WorkspaceID == ws.ID {
			taskSession = &layers.Sessions[i]
		}
	}
	require.NotNil(t, taskSession)
	assert.True(t, taskSession.SessionState.Exists)
	assert.Equal(t, "API session goal", taskSession.SessionState.Goal)
	assert.NotEmpty(t, taskSession.History)
	assert.NotEmpty(t, taskSession.Snapshots)
	assert.True(t, taskSession.Impression.Exists)

	// Search across layers.
	w = botReq(t, h, http.MethodGet, base+"/memory-layers?q=UNIFIED-API-PROJECT", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var filtered api.BotMemoryLayersResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &filtered))
	assert.Len(t, filtered.ProjectMemories, 1)
	assert.Empty(t, filtered.BotMemories)

	// Reset without confirmation -> 400 + code.
	w = botReq(t, h, http.MethodPost, base+"/memory-layers/reset",
		`{"layer":"session","target":"all","workspace_id":`+itoa(ws.ID)+`}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_RESET_CONFIRM_REQUIRED", decodeErrorCode(t, w))

	// Reset confirmed -> files removed.
	w = botReq(t, h, http.MethodPost, base+"/memory-layers/reset",
		`{"layer":"session","target":"all","workspace_id":`+itoa(ws.ID)+`,"confirm":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resetRes service.ResetBotMemoryLayerResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resetRes))
	assert.Equal(t, ws.ID, resetRes.WorkspaceIDs[0])
	assert.NotZero(t, resetRes.AuditEventID)
	_, statErr := os.Stat(filepath.Join(stateDir, "session-state.json"))
	assert.True(t, os.IsNotExist(statErr))

	// Native reset confirmed.
	w = botReq(t, h, http.MethodPost, base+"/memory-layers/reset",
		`{"layer":"agent_native","target":"project","workspace_id":`+itoa(ws.ID)+`,"confirm":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, statErr = os.Stat(filepath.Join(ws.Path, ".niuniu-agent", "memory"))
	assert.True(t, os.IsNotExist(statErr))

	// Audit trail records allowed + denied memory_reset events.
	w = botReq(t, h, http.MethodGet, base+"/audit-events?limit=50", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var audit []api.BotAuditEventResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &audit))
	var allowed, denied int
	for _, ev := range audit {
		if ev.EventType != "memory_reset" {
			continue
		}
		switch ev.Outcome {
		case "allowed":
			allowed++
		case "denied":
			denied++
		}
	}
	assert.Equal(t, 2, allowed)
	assert.Equal(t, 1, denied)

	// Another bot cannot reset this bot's task workspace.
	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"另一个 Bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var otherBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherBot))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(otherBot.ID)+"/memory-layers/reset",
		`{"layer":"session","target":"all","workspace_id":`+itoa(ws.ID)+`,"confirm":true}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_RESET_INVALID_WORKSPACE", decodeErrorCode(t, w))
}
