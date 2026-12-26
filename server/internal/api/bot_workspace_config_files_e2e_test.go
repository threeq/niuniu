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
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotWorkspaceConfigFilesE2E_SOULAndMemoryLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "alpha", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"配置E2E","default_project_id":`+itoa(p1.ID)+`,"project_ids":[`+itoa(p1.ID)+`],`+
			`"settings":{"soul_core":"CORE-E2E: 配置助手","soul_learned":"LEARNED-E2E","working_policy":"POLICY-E2E","allowed_tools":["read_file"],"allowed_connectors":["github"]}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainWS, err := q.GetWorkspace(ctx, *bot.MainWorkspaceID)
	require.NoError(t, err)
	base := "/api/bots/" + itoa(bot.ID)
	soulPath := filepath.Join(mainWS.Path, "SOUL.md")
	memPath := filepath.Join(mainWS.Path, "MEMORY.md")
	botTopic := filepath.Join(mainWS.Path, "memory", "bot.md")
	userTopic := filepath.Join(mainWS.Path, "memory", "user.md")

	// Bot creation immediately materializes the generated files (server wiring).
	waitForFileContent(t, soulPath, "CORE-E2E: 配置助手")
	waitForFileContent(t, memPath, "当前无生效记忆")
	waitForFileContent(t, botTopic, "当前无生效记忆")
	waitForFileContent(t, userTopic, "当前无生效记忆")
	soulRaw, err := os.ReadFile(soulPath)
	require.NoError(t, err)
	assert.Contains(t, string(soulRaw), "<!-- BEGIN niuniu:generated:SOUL.md -->")
	assert.Contains(t, string(soulRaw), "READ-ONLY")
	assert.Contains(t, string(soulRaw), "LEARNED-E2E")
	assert.Contains(t, string(soulRaw), "POLICY-E2E")
	assert.Contains(t, string(soulRaw), "read_file")

	// The file tree API already surfaces the generated files without UI changes.
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(mainWS.ID)+"/files?q=SOUL", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"SOUL.md"`)
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(mainWS.ID)+"/files?q=MEMORY", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"MEMORY.md"`)

	// Memory write refreshes MEMORY.md and the topic export.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","kind":"preference","content":"E2E-REFRESH-MEMORY","confidence":0.8,"source_type":"user_correction","source_ref":"msg:7"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var writeResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &writeResp))
	waitForFileContent(t, memPath, "E2E-REFRESH-MEMORY")
	waitForFileContent(t, botTopic, "E2E-REFRESH-MEMORY")

	// Update refreshes files in place.
	w = botReq(t, h, http.MethodPatch, base+"/memories/"+itoa(writeResp.Memory.ID),
		`{"content":"E2E-UPDATED-MEMORY"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitForFileContent(t, memPath, "E2E-UPDATED-MEMORY")
	waitForFileContent(t, botTopic, "E2E-UPDATED-MEMORY")
	memRaw, _ := os.ReadFile(memPath)
	assert.NotContains(t, string(memRaw), "E2E-REFRESH-MEMORY")
	assert.Contains(t, string(memRaw), "user_correction")

	// Delete removes the entry and restores the empty-state note.
	w = botReq(t, h, http.MethodDelete, base+"/memories/"+itoa(writeResp.Memory.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitForFileContent(t, memPath, "当前无生效记忆")
	botTopicRaw, _ := os.ReadFile(botTopic)
	assert.NotContains(t, string(botTopicRaw), "E2E-UPDATED-MEMORY")

	// Local edit is repaired on the next context refresh (settings update).
	require.NoError(t, os.WriteFile(soulPath, []byte("locally forged SOUL"), 0o644))
	w = botReq(t, h, http.MethodPatch, base,
		`{"settings":{"soul_core":"CORE-E2E-V2","soul_learned":"LEARNED-E2E-V2","working_policy":"POLICY-E2E"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitForFileContent(t, soulPath, "CORE-E2E-V2")
	repaired, _ := os.ReadFile(soulPath)
	assert.NotContains(t, string(repaired), "locally forged")
	assert.Contains(t, string(repaired), "LEARNED-E2E-V2")

	// Asset update refreshes SOUL.md with the SOP and its version source.
	w = botReq(t, h, http.MethodPost, base+"/assets",
		`{"kind":"sop","key":"deploy","name":"发布SOP","content":"SOP-E2E: 发布前验证"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	waitForFileContent(t, soulPath, "SOP-E2E: 发布前验证")
	soulWithSOP, _ := os.ReadFile(soulPath)
	assert.Contains(t, string(soulWithSOP), "sop/deploy v1")

	// User-scope memory appears in main workspace only, never in a task workspace.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"user","scope_id":0,"content":"USER-ONLY-MEMORY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	waitForFileContent(t, memPath, "USER-ONLY-MEMORY")

	// Task workspace gets the same generated config with task-context scopes.
	w = botReq(t, h, http.MethodPost, base+"/tasks",
		`{"title":"任务E2E","task_type":"agent","project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.WorkspaceID)
	taskWS, err := q.GetWorkspace(ctx, *task.WorkspaceID)
	require.NoError(t, err)
	taskSoul := filepath.Join(taskWS.Path, "SOUL.md")
	taskMem := filepath.Join(taskWS.Path, "MEMORY.md")
	taskProjectTopic := filepath.Join(taskWS.Path, "memory", "project.md")
	waitForFileContent(t, taskSoul, "CORE-E2E-V2")
	waitForFileContent(t, taskMem, "当前无生效记忆")
	waitForFileContent(t, taskProjectTopic, "当前无生效记忆")
	taskMemRaw, _ := os.ReadFile(taskMem)
	assert.NotContains(t, string(taskMemRaw), "USER-ONLY-MEMORY", "user-scope memory must not leak into task workspace")
	assert.NotContains(t, string(taskMemRaw), "任务E2E", "task description stays in the instruction block")
	assert.NoFileExists(t, filepath.Join(taskWS.Path, "memory", "user.md"))

	// Project-scope memory refresh reaches both the task workspace and is
	// excluded from main chat.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":`+itoa(p1.ID)+`,"content":"PROJECT-E2E-MEMORY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	waitForFileContent(t, taskMem, "PROJECT-E2E-MEMORY")
	waitForFileContent(t, taskProjectTopic, "PROJECT-E2E-MEMORY")
	mainMemAfter, _ := os.ReadFile(memPath)
	assert.NotContains(t, string(mainMemAfter), "PROJECT-E2E-MEMORY")

	// CLAUDE.md managed block logic still intact alongside generated files.
	instructionRaw, err := os.ReadFile(filepath.Join(mainWS.Path, "CLAUDE.md"))
	require.NoError(t, err)
	assert.Contains(t, string(instructionRaw), "<!-- BEGIN niuniu:bot-context -->")
	assert.Contains(t, string(instructionRaw), "CORE-E2E-V2")
	assert.True(t, strings.Contains(string(instructionRaw), "# Workspace"))
}

func waitForFileContent(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoErrorf(t, err, "read %s", path)
	require.Containsf(t, string(data), want, "file %s missing %q:\n%s", path, want, data)
}
