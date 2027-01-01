package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedAPIScene(t *testing.T, q *store.Queries, ownerType string, ownerID int64, slug, name, desc string, tags []string, def service.SceneDefinition) store.Scene {
	t.Helper()
	defJSON, err := json.Marshal(def)
	require.NoError(t, err)
	tagsJSON, err := json.Marshal(tags)
	require.NoError(t, err)
	sc, err := q.CreateScene(context.Background(), store.CreateSceneParams{
		OwnerType: ownerType, OwnerID: ownerID, Slug: slug, DisplayName: name, Description: desc,
		Tags: string(tagsJSON), Source: "user", SourceSlug: slug, Definition: string(defJSON),
		ContentHash: "hash-" + slug, Enabled: 1,
	})
	require.NoError(t, err)
	return sc
}

func TestBotTaskSceneSelectionAPI_PreviewCreateAndMCP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "scene-api-project", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)

	keywordDef := service.SceneDefinition{Match: service.MatchRules{Rules: []service.MatchRule{{
		Signal: "task.has_keyword", Args: map[string]any{"keywords": []any{"周报"}}, Weight: 30,
	}}}}
	defaultScene := seedAPIScene(t, q, "user", 0, "default-doc", "默认文档", "默认文档场景", []string{"doc"}, service.SceneDefinition{})
	weeklyScene := seedAPIScene(t, q, "user", 0, "weekly-report", "运营周报助手", "撰写周报", []string{"report"}, keywordDef)
	explicitScene := seedAPIScene(t, q, "user", 0, "explicit-mail", "邮件助手", "处理往来邮件", []string{"mail"}, service.SceneDefinition{})
	otherOwnerScene := seedAPIScene(t, q, "user", 99, "other-owner-scene", "他人场景", "不可访问", []string{"other"}, service.SceneDefinition{})
	_, err = q.AttachProjectDefault(ctx, store.AttachProjectDefaultParams{
		ProjectID: project.ID, SceneID: defaultScene.ID, Position: 0,
	})
	require.NoError(t, err)

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"scene-api-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`],"settings":{"cli_type":"claude","env_provider_mode":"none"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)

	// --- Preview endpoint: deterministic selection, no task/workspace writes ---
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/sessions", "")
	require.Equal(t, http.StatusOK, w.Code)
	var tasksBefore []api.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasksBefore))

	previewBody := `{"title":"帮我写一篇运营周报","description":"总结本周运营数据","task_type":"agent","project_id":` + itoa(project.ID) + `}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/scene-selection/preview", previewBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var preview service.TaskSceneSelection
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &preview))
	assert.Equal(t, service.TaskSceneSelectionModeAuto, preview.Mode)
	assert.True(t, preview.FallbackUsed)
	assert.Equal(t, "provider_binding_none", preview.FallbackReason)
	items := map[int64]service.TaskSceneSelectionItem{}
	for _, it := range preview.Items {
		items[it.SceneID] = it
	}
	assert.Equal(t, service.TaskSceneSourceDefault, items[defaultScene.ID].Source)
	assert.Equal(t, service.TaskSceneSourceRule, items[weeklyScene.ID].Source)
	assert.Nil(t, items[weeklyScene.ID].Attached)
	assert.NotEmpty(t, preview.Candidates)

	// Preview again: idempotent and still no task/workspace rows created.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/scene-selection/preview", previewBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var preview2 service.TaskSceneSelection
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &preview2))
	assert.Equal(t, len(preview.Items), len(preview2.Items))

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/sessions", "")
	require.Equal(t, http.StatusOK, w.Code)
	var tasksAfter []api.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasksAfter))
	assert.Equal(t, len(tasksBefore), len(tasksAfter), "preview must not create tasks")

	// Preview rejects unknown/cross-owner scene ids.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/tasks/scene-selection/preview",
		`{"title":"x","task_type":"agent","project_id":`+itoa(project.ID)+`,"scene_ids":[`+itoa(otherOwnerScene.ID)+`]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "INVALID_SCENE", decodeErrorCode(t, w))

	// --- REST task creation with explicit scene_ids and auto disabled ---
	createBody := `{"title":"显式场景任务","task_type":"agent","project_id":` + itoa(project.ID) + `,"scene_ids":[` + itoa(explicitScene.ID) + `],"auto_scene_selection":false}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/sessions", createBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotNil(t, created.WorkspaceID)
	var meta struct {
		SceneSelection service.TaskSceneSelection `json:"scene_selection"`
	}
	require.NoError(t, json.Unmarshal(created.Metadata, &meta))
	assert.Equal(t, service.TaskSceneSelectionModeDisabled, meta.SceneSelection.Mode)
	assert.False(t, meta.SceneSelection.FallbackUsed)
	metaItems := map[int64]service.TaskSceneSelectionItem{}
	for _, it := range meta.SceneSelection.Items {
		metaItems[it.SceneID] = it
	}
	assert.Equal(t, service.TaskSceneSourceDefault, metaItems[defaultScene.ID].Source)
	assert.Equal(t, service.TaskSceneSourceExplicit, metaItems[explicitScene.ID].Source)
	require.NotNil(t, metaItems[explicitScene.ID].Attached)
	assert.True(t, *metaItems[explicitScene.ID].Attached)

	rows, err := q.ListAttachedSceneIDs(ctx, *created.WorkspaceID)
	require.NoError(t, err)
	attached := map[int64]bool{}
	for _, r := range rows {
		if r.Valid {
			attached[r.Int64] = true
		}
	}
	assert.True(t, attached[defaultScene.ID])
	assert.True(t, attached[explicitScene.ID])
	assert.False(t, attached[weeklyScene.ID], "auto selection was disabled")

	// Invalid explicit scene id on task creation returns clear error.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/sessions",
		`{"title":"越权场景","task_type":"agent","project_id":`+itoa(project.ID)+`,"scene_ids":[`+itoa(otherOwnerScene.ID)+`]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "INVALID_SCENE", decodeErrorCode(t, w))

	// --- MCP create + scene list ---
	token := mintMCPToken(t, db, *bot.MainSessionID)
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/scenes", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var scenes []api.BotSceneSummary
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &scenes))
	sceneIDs := map[int64]bool{}
	for _, sc := range scenes {
		sceneIDs[sc.ID] = true
	}
	assert.True(t, sceneIDs[weeklyScene.ID])
	assert.False(t, sceneIDs[otherOwnerScene.ID], "scene list must not leak other owners' scenes")

	mcpCreateBody := `{"title":"MCP 显式场景任务","task_type":"agent","project_id":` + itoa(project.ID) +
		`,"scene_ids":[` + itoa(explicitScene.ID) + `],"auto_scene_selection":false}`
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/tasks", token, mcpCreateBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var mcpTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mcpTask))
	meta = struct {
		SceneSelection service.TaskSceneSelection `json:"scene_selection"`
	}{}
	require.NoError(t, json.Unmarshal(mcpTask.Metadata, &meta))
	assert.Equal(t, service.TaskSceneSelectionModeDisabled, meta.SceneSelection.Mode)
	metaItems = map[int64]service.TaskSceneSelectionItem{}
	for _, it := range meta.SceneSelection.Items {
		metaItems[it.SceneID] = it
	}
	assert.Equal(t, service.TaskSceneSourceExplicit, metaItems[explicitScene.ID].Source)
}
