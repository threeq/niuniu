package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func botReq(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func decodeErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var resp api.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Error.Code
}

func TestBotHandler_CRUDAndProjectAssociations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	p2, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p2", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	p3, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p3", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Create with settings + default project + initial project links.
	body := `{"name":"助手","description":"desc","avatar":"a.png","settings":{"model":"claude-opus-5-5","language":"zh-CN"},"default_project_id":` + itoa(p1.ID) + `,"project_ids":[` + itoa(p1.ID) + `,` + itoa(p2.ID) + `]}`
	w := botReq(t, h, http.MethodPost, "/api/bots", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	assert.Equal(t, "助手", bot.Name)
	assert.Equal(t, "active", bot.Status)
	require.NotNil(t, bot.DefaultProjectID)
	assert.Equal(t, p1.ID, *bot.DefaultProjectID)
	var settings map[string]any
	require.NoError(t, json.Unmarshal(bot.Settings, &settings))
	assert.Equal(t, "claude-opus-5-5", settings["model"])

	// List returns the bot.
	w = botReq(t, h, http.MethodGet, "/api/bots", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, bot.ID, list[0].ID)

	// Get.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID), "")
	require.Equal(t, http.StatusOK, w.Code)
	var got api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.DefaultProjectID)
	assert.Equal(t, p1.ID, *got.DefaultProjectID)

	// Update partial fields + status + settings.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID),
		`{"name":"新名字","status":"paused","settings":{"model":"claude-sonnet-5-5"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, "新名字", got.Name)
	assert.Equal(t, "paused", got.Status)
	require.NoError(t, json.Unmarshal(got.Settings, &settings))
	assert.Equal(t, "claude-sonnet-5-5", settings["model"])

	// Settings with secret-looking keys are rejected.
	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"bad","settings":{"api_key":"sk-x"}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "SENSITIVE_SETTING_NOT_ALLOWED", decodeErrorCode(t, w))

	// Invalid status is rejected.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID), `{"status":"nope"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Project associations: list existing two links, p1 is default.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/projects", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var links []api.BotProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &links))
	require.Len(t, links, 2)
	for _, l := range links {
		if l.ProjectID == p1.ID {
			assert.True(t, l.IsDefault)
		} else {
			assert.False(t, l.IsDefault)
		}
	}

	// Add a third project as default; previous default is cleared.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/projects",
		`{"project_id":`+itoa(p3.ID)+`,"is_default":true,"role":"primary"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bp api.BotProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bp))
	assert.True(t, bp.IsDefault)
	assert.Equal(t, "primary", bp.Role)

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID), "")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.DefaultProjectID)
	assert.Equal(t, p3.ID, *got.DefaultProjectID)

	// Set default via dedicated route.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/projects/"+itoa(p2.ID)+"/default", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.DefaultProjectID)
	assert.Equal(t, p2.ID, *got.DefaultProjectID)

	// Remove project association (p2 was default -> default cleared).
	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(bot.ID)+"/projects/"+itoa(p2.ID), "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/projects", "")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &links))
	assert.Len(t, links, 2)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID), "")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Nil(t, got.DefaultProjectID)

	// Clear default via PATCH null.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/projects/"+itoa(p3.ID)+"/default", "")
	require.Equal(t, http.StatusOK, w.Code)
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID), `{"default_project_id":null}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Nil(t, got.DefaultProjectID)

	// Delete.
	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(bot.ID), "")
	require.Equal(t, http.StatusNoContent, w.Code)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestBotHandler_OwnerIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	pOther, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "po", OwnerType: "user", OwnerID: 2})
	require.NoError(t, err)
	h := srv.Engine()

	// Create a bot owned by user:1.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"u1bot","owner":{"type":"user","id":1}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	assert.Equal(t, "user", bot.OwnerType)
	assert.Equal(t, int64(1), bot.OwnerID)

	// Owner filter lists it only for user:1.
	w = botReq(t, h, http.MethodGet, "/api/bots?owner=user:1", "")
	require.Equal(t, http.StatusOK, w.Code)
	var list []api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Len(t, list, 1)

	w = botReq(t, h, http.MethodGet, "/api/bots?owner=user:2", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list)

	// Cross-owner read/update/delete all report not found.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"?owner=user:2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(bot.ID)+"?owner=user:2", `{"name":"stolen"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(bot.ID)+"?owner=user:2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Cross-owner project association is rejected.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/projects?owner=user:1",
		`{"project_id":`+itoa(pOther.ID)+`}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/projects?owner=user:1",
		`{"project_id":`+itoa(p1.ID)+`}`)
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Subresources are owner-scoped too.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/sessions?owner=user:1",
		`{"task_type":"agent","title":"t","source":"user","project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/sessions?owner=user:2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/runs?owner=user:2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestBotHandler_TasksAndRunsProjectResolution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	p2, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p2", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Bot without a default project: agent task and run require clarification.
	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"plain","project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var plain api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &plain))

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(plain.ID)+"/sessions",
		`{"task_type":"agent","title":"need project","source":"bot","source_ref":"msg:1"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", decodeErrorCode(t, w))
	var taskCount int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE bot_id = ? AND kind IN ('agent','terminal')`, plain.ID).Scan(&taskCount))
	assert.Equal(t, 0, taskCount, "unresolved project must not create a task")

	// Terminal task without a project is allowed (bot sandbox).
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(plain.ID)+"/sessions",
		`{"task_type":"terminal","title":"term","source":"user"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var term api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &term))
	assert.Nil(t, term.ProjectID)
	assert.Equal(t, "terminal", term.TaskType)
	assert.Equal(t, "queued", term.Status)

	// Run creation without any project resolution -> 409 and no run row.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(plain.ID)+"/runs",
		`{"trigger_type":"message","trigger_ref":"msg:1"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", decodeErrorCode(t, w))
	var runCount int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM session_runs WHERE bot_id = ?`, plain.ID).Scan(&runCount))
	assert.Equal(t, 0, runCount, "unresolved project must not create a run")

	// Explicit project creates an executable run with digests/trace/cost fields.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(plain.ID)+"/runs",
		`{"project_id":`+itoa(p2.ID)+`,"trigger_type":"message","trigger_ref":"msg:9","input_summary":"go","asset_version_digest":"d1","trace_id":"t1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var run api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
	assert.Equal(t, p2.ID, run.ProjectID)
	assert.Equal(t, "message", run.TriggerType)
	assert.Equal(t, "d1", run.AssetVersionDigest)
	assert.Equal(t, "t1", run.TraceID)

	// Run status lifecycle.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(plain.ID)+"/runs/"+itoa(run.ID), `{"status":"running"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
	assert.Equal(t, "running", run.Status)
	assert.NotNil(t, run.StartedAt)
	assert.Nil(t, run.FinishedAt)

	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(plain.ID)+"/runs/"+itoa(run.ID),
		`{"status":"done","output_summary":"ok","cost_usd":0.25,"input_tokens":10,"output_tokens":5}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
	assert.Equal(t, "done", run.Status)
	assert.NotNil(t, run.FinishedAt)
	assert.Equal(t, "ok", run.OutputSummary)
	assert.Equal(t, 0.25, run.CostUSD)
	assert.Equal(t, int64(10), run.InputTokens)
	assert.Equal(t, int64(5), run.OutputTokens)

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(plain.ID)+"/runs?status=done", "")
	require.Equal(t, http.StatusOK, w.Code)
	var runs []api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runs))
	require.Len(t, runs, 1)

	// Bot with default project: agent task resolves bot default.
	w = botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"withDefault","default_project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var withDefault api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &withDefault))

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(withDefault.ID)+"/sessions",
		`{"task_type":"agent","title":"agent task","source":"automation","source_ref":"auto:1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.ProjectID)
	assert.Equal(t, p1.ID, *task.ProjectID)
	assert.Equal(t, "automation", task.Source)
	assert.Equal(t, "auto:1", task.SourceRef)

	// Workspace link uniqueness via API.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(withDefault.ID)+"/sessions",
		`{"task_type":"terminal","title":"t2","project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task2 api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task2))

	// Bound default beats bot default on run creation.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(withDefault.ID)+"/runs",
		`{"bound_default_project_id":`+itoa(p2.ID)+`,"trigger_type":"automation","trigger_ref":"auto:2"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var boundRun api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &boundRun))
	assert.Equal(t, p2.ID, boundRun.ProjectID)

	// Task archive/restore and filters.
	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(withDefault.ID)+"/sessions/"+itoa(task.ID),
		`{"status":"archived"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	assert.Equal(t, "archived", task.Status)
	assert.NotNil(t, task.ArchivedAt)

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(withDefault.ID)+"/sessions?task_type=agent", "")
	require.Equal(t, http.StatusOK, w.Code)
	var tasks []api.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasks))
	assert.Empty(t, tasks, "archived tasks are excluded by default")

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(withDefault.ID)+"/sessions?task_type=agent&include_archived=true", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tasks))
	assert.Len(t, tasks, 1)

	w = botReq(t, h, http.MethodPatch, "/api/bots/"+itoa(withDefault.ID)+"/sessions/"+itoa(task.ID),
		`{"status":"done"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	assert.Equal(t, "done", task.Status)
	assert.Nil(t, task.ArchivedAt)

	w = botReq(t, h, http.MethodDelete, "/api/bots/"+itoa(withDefault.ID)+"/sessions/"+itoa(task2.ID), "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(withDefault.ID)+"/sessions/"+itoa(task2.ID), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestBotHandler_AuthzOwnerGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	authz := service.NewAuthz(q, db)
	dataDir := t.TempDir()
	wsSvc := service.NewSessionService(q, db, &config.WorkspaceConfig{
		BaseDir: filepath.Join(dataDir, "workspaces"),
	}, dataDir, nil, authz)
	svc := service.NewBotService(q, db, authz)
	svc.SetWorkspaceService(wsSvc)
	h := api.NewBotHandler(svc, authz)
	h.DB = db

	r := gin.New()
	g := r.Group("/api")
	g.Use(func(c *gin.Context) {
		if v := c.GetHeader("X-Test-Uid"); v != "" {
			var uid int64
			for _, ch := range v {
				uid = uid*10 + int64(ch-'0')
			}
			c.Set("auth_user_id", uid)
		}
		c.Next()
	})
	g.GET("/bots", h.List)
	g.POST("/bots", h.Create)
	g.GET("/bots/:id", h.Get)
	g.DELETE("/bots/:id", h.Delete)
	g.PATCH("/bots/:id", h.Update)
	g.POST("/bots/:id/projects", h.AddProject)

	do := func(method, path, uid, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Uid", uid)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// User 1 creates their own bot (owner defaults to caller).
	w := do(http.MethodPost, "/api/bots", "1", `{"name":"mine","project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	assert.Equal(t, int64(1), bot.OwnerID)

	// User 2 cannot see or touch it.
	w = do(http.MethodGet, "/api/bots", "2", "")
	require.Equal(t, http.StatusOK, w.Code)
	var list []api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list)

	w = do(http.MethodGet, "/api/bots/"+itoa(bot.ID), "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = do(http.MethodPatch, "/api/bots/"+itoa(bot.ID), "2", `{"name":"stolen"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = do(http.MethodDelete, "/api/bots/"+itoa(bot.ID), "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// User 2 cannot explicitly address user:1's owner scope or create for them.
	w = do(http.MethodGet, "/api/bots?owner=user:1", "2", "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	w = do(http.MethodPost, "/api/bots", "2", `{"name":"spoof","owner":{"type":"user","id":1}}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// User 2 cannot bind user:1's project to their own bot.
	w = do(http.MethodPost, "/api/bots", "2", `{"name":"other"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var otherBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherBot))
	w = do(http.MethodPost, "/api/bots/"+itoa(otherBot.ID)+"/projects", "2", `{"project_id":`+itoa(p1.ID)+`}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// User 1 can add their own project.
	w = do(http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/projects", "1", `{"project_id":`+itoa(p1.ID)+`}`)
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())

}

func TestBotHandler_ClarificationDetailsHaveNoProjectID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"b","project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code)
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/runs", `{}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var resp api.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", resp.Error.Code)
	details, ok := resp.Error.Details.(map[string]any)
	require.True(t, ok, "clarification details must be an object: %s", w.Body.String())
	assert.Equal(t, true, details["needs_clarification"])
	assert.Equal(t, "clarification", details["source"])
	assert.Nil(t, details["project_id"])
}

func TestBotHandler_MainConversationBoundaryAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Creating a Bot auto-provisions exactly one hidden main workspace.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"助手","default_project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	mainWS, err := q.GetSession(ctx, mainID)
	require.NoError(t, err)
	assert.False(t, mainWS.ProjectID.Valid, "main session must not be bound to a project")

	// The main workspace is hidden from the normal workspace list.
	w = botReq(t, h, http.MethodGet, "/api/sessions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var workspaces []api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &workspaces))
	for _, item := range workspaces {
		assert.NotEqual(t, itoa(mainID), item.ID, "main workspace must not appear in /api/sessions")
	}

	// Clicking the Bot opens its fixed main workspace and reuses workspace DTO.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/main/open", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var opened api.BotMainOpenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &opened))
	assert.Equal(t, mainID, opened.MainSessionID)
	assert.Equal(t, itoa(mainID), opened.Workspace.ID)
	assert.Nil(t, opened.Workspace.ProjectID)

	// Main workspace cannot be used for project operations or deletion.
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(mainID)+"/repositories",
		`{"repository_id":"999","branch":"main"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MAIN_WORKSPACE_BOUNDARY", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodDelete, "/api/sessions/"+itoa(mainID)+"?force=true", "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MAIN_WORKSPACE_BOUNDARY", decodeErrorCode(t, w))

	// Raw terminal is blocked on the main workspace (chat-only entry).
	w = botReq(t, h, http.MethodGet, "/ws/sessions/"+itoa(mainID)+"/terminal", "")
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MAIN_WORKSPACE_BOUNDARY", decodeErrorCode(t, w))

	// Main chat can create tasks; Agent tasks require project resolution.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/sessions",
		`{"task_type":"agent","title":"from main chat","source":"bot","source_ref":"main:msg-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.ProjectID)
	assert.Equal(t, p1.ID, *task.ProjectID)
	// Task runtime provisions a dedicated project workspace (distinct from the
	// Bot's hidden main workspace) when the task is created.
	require.NotNil(t, task.WorkspaceID)
	assert.NotEqual(t, mainID, *task.WorkspaceID)

	// Resetting main context clears only the main session and keeps history.
	require.NoError(t, q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
		AgentSessionID:     sql.NullString{String: "main-sess-api", Valid: true},
		AgentRuntimeStatus: sql.NullString{String: "idle", Valid: true},
		ID:                 mainID,
	}))
	require.NoError(t, q.CreateSessionMessage(ctx, store.CreateSessionMessageParams{
		ID: "api-main-msg-1", SessionID: mainID, Role: "user",
		Content: "history stays", MessageID: "m1", EventType: "text",
	}))

	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot.ID)+"/main/reset", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resetBody map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resetBody))
	assert.Equal(t, true, resetBody["session_reset"])
	assert.Equal(t, true, resetBody["history_preserved"])
	assert.Equal(t, "main-sess-api", resetBody["previous_session_id"])

	mainAfter, err := q.GetSession(ctx, mainID)
	require.NoError(t, err)
	assert.False(t, mainAfter.AgentSessionID.Valid)

	// History remains queryable through the existing workspace messages API.
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(mainID)+"/messages?limit=10", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "history stays")

	// Unresolved project: Agent task creation returns clarification, no task.
	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"无项目"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var noProjBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &noProjBot))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(noProjBot.ID)+"/sessions",
		`{"task_type":"agent","title":"needs project","source":"bot"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "PROJECT_CLARIFICATION_REQUIRED", decodeErrorCode(t, w))
}

func TestBotHandler_MainSessionStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"状态助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotNil(t, created.MainSessionID)
	require.NotNil(t, created.MainSessionStatus)
	assert.Equal(t, service.SessionStatusQueued, *created.MainSessionStatus)
	require.NotNil(t, created.AgentStatus)
	assert.Equal(t, "idle", *created.AgentStatus)

	mainID := *created.MainSessionID
	require.NoError(t, q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
		AgentStatus: sql.NullString{String: "running", Valid: true},
		ID:          mainID,
	}))
	_, err := q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
		Status: service.SessionStatusRunning,
		ID:     mainID,
	})
	require.NoError(t, err)

	// List exposes the main session status and agent status alongside the old fields.
	w = botReq(t, h, http.MethodGet, "/api/bots", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	require.NotNil(t, list[0].MainSessionID)
	assert.Equal(t, mainID, *list[0].MainSessionID)
	require.NotNil(t, list[0].MainSessionStatus)
	assert.Equal(t, service.SessionStatusRunning, *list[0].MainSessionStatus)
	require.NotNil(t, list[0].AgentStatus)
	assert.Equal(t, "running", *list[0].AgentStatus)
	assert.Equal(t, created.ID, list[0].ID)

	// Get reflects status transitions.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(created.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.MainSessionStatus)
	assert.Equal(t, service.SessionStatusRunning, *got.MainSessionStatus)

	_, err = q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
		Status: service.SessionStatusNeedsReview,
		ID:     mainID,
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(created.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.MainSessionStatus)
	assert.Equal(t, service.SessionStatusNeedsReview, *got.MainSessionStatus)
}
