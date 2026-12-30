package api_test

import (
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

// setupOrgBotRouter wires the Bot REST surface with a stub auth middleware
// (X-Test-Uid → auth_user_id) and real authz so tests can switch callers.
//
// Seed:
//   - users 1 (org10 owner), 2 (plain member of org10), 3 (org11 owner)
//   - orgs 10 and 11
//   - user1 owns project 1 (personal) and project 2 belongs to org10
//   - user3 owns project 3 (personal) and project 4 belongs to org11
func setupOrgBotRouter(t *testing.T) (*gin.Engine, *sql.DB, *store.Queries) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)

	for _, stmt := range []string{
		`INSERT INTO users (id, username, password_hash, role) VALUES (1,'u1','x','member')`,
		`INSERT INTO users (id, username, password_hash, role) VALUES (2,'u2','x','member')`,
		`INSERT INTO users (id, username, password_hash, role) VALUES (3,'u3','x','member')`,
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (10,'org-a','Org A',1)`,
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (11,'org-b','Org B',3)`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,1,'owner')`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,2,'member')`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (11,3,'owner')`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1,'p1','user',1)`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (2,'orgA-p','org',10)`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (3,'p3','user',3)`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (4,'orgB-p','org',11)`,
	} {
		_, err := db.Exec(stmt)
		require.NoError(t, err, stmt)
	}
	_ = q

	authz := service.NewAuthz(q, db)
	dataDir := t.TempDir()
	wsSvc := service.NewSessionService(q, db, &config.WorkspaceConfig{
		BaseDir: filepath.Join(dataDir, "workspaces"),
	}, dataDir, nil, authz)
	botSvc := service.NewBotService(q, db, authz)
	botSvc.SetWorkspaceService(wsSvc)

	memSvc := service.NewBotMemoryService(q, db)
	assetSvc := service.NewBotAssetService(q, db)
	connSvc := service.NewBotConnectorService(q, db)
	skillSvc := service.NewBotSkillService(assetSvc)
	autoSvc := service.NewBotAutomationService(q, db, botSvc)
	safetySvc := service.NewBotSafetyService(q, db, botSvc, assetSvc, autoSvc)
	obsSvc := service.NewBotObservabilityService(q, db)

	h := api.NewBotHandler(botSvc, authz)
	h.DB = db
	h.Memories = memSvc
	h.Assets = assetSvc
	h.Connectors = connSvc
	h.Skills = skillSvc
	h.Automations = autoSvc
	h.Safety = safetySvc
	h.Observability = obsSvc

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
	g.PATCH("/bots/:id", h.Update)
	g.DELETE("/bots/:id", h.Delete)
	g.GET("/bots/:id/projects", h.ListProjects)
	g.POST("/bots/:id/projects", h.AddProject)
	g.DELETE("/bots/:id/projects/:projectId", h.RemoveProject)
	g.POST("/bots/:id/projects/:projectId/default", h.SetDefaultProject)
	g.GET("/bots/:id/sessions", h.ListTasks)
	g.POST("/bots/:id/sessions", h.CreateTask)
	g.GET("/bots/:id/sessions/:sessionId", h.GetTask)
	g.PATCH("/bots/:id/sessions/:sessionId", h.UpdateTask)
	g.DELETE("/bots/:id/sessions/:sessionId", h.DeleteTask)
	g.GET("/bots/:id/runs", h.ListRuns)
	g.POST("/bots/:id/runs", h.CreateRun)
	g.GET("/bots/:id/memories", h.ListMemories)
	g.POST("/bots/:id/memories", h.CreateMemory)
	g.GET("/bots/:id/assets", h.ListAssets)
	g.POST("/bots/:id/assets", h.CreateAsset)
	g.GET("/bots/:id/automations", h.ListAutomations)
	g.POST("/bots/:id/automations", h.CreateAutomation)
	g.GET("/bots/:id/stats", h.BotStats)
	g.GET("/bots/:id/im/bindings", h.ListBindings)
	g.POST("/bots/:id/im/bindings", h.CreateBinding)
	g.GET("/bots/:id/im/bindings/:bindingId", h.GetBinding)
	g.PATCH("/bots/:id/im/bindings/:bindingId", h.UpdateBinding)
	g.DELETE("/bots/:id/im/bindings/:bindingId", h.DeleteBinding)
	g.GET("/bots/:id/im/bindings/:bindingId/known-actors", h.ListBindingKnownActors)
	g.GET("/bots/:id/im/known-actors", h.ListKnownActors)
	return r, db, q
}

func orgBotReq(t *testing.T, r *gin.Engine, method, path, uid, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Uid", uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeOrgBotList(t *testing.T, w *httptest.ResponseRecorder) []api.BotResponse {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	return list
}

func TestBotHandler_OrgSharedBotOwnerScope(t *testing.T) {
	r, _, _ := setupOrgBotRouter(t)

	// Plain org member (user 2) can create an org Bot owned by org:10 and
	// bind it to an org project.
	w := orgBotReq(t, r, http.MethodPost, "/api/bots", "2",
		`{"name":"team-bot","owner":{"type":"org","id":10},"project_ids":[2],"default_project_id":2}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var orgBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &orgBot))
	assert.Equal(t, "org", orgBot.OwnerType)
	assert.Equal(t, int64(10), orgBot.OwnerID)
	require.NotNil(t, orgBot.DefaultProjectID)
	assert.Equal(t, int64(2), *orgBot.DefaultProjectID)

	// User 1 (org owner) also creates a personal Bot to verify mixed grouping.
	w = orgBotReq(t, r, http.MethodPost, "/api/bots", "1", `{"name":"u1-personal"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var personal api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &personal))
	assert.Equal(t, "user", personal.OwnerType)
	assert.Equal(t, int64(1), personal.OwnerID)

	// scope=all for org owner and plain member both include the shared org Bot
	// plus their own personal Bots, and never another user's personal Bot.
	for _, uid := range []string{"1", "2"} {
		list := decodeOrgBotList(t, orgBotReq(t, r, http.MethodGet, "/api/bots?scope=all", uid, ""))
		ids := map[int64]string{}
		for _, b := range list {
			ids[b.ID] = b.OwnerType + ":" + itoa(b.OwnerID)
		}
		assert.Equal(t, "org:10", ids[orgBot.ID], "uid=%s must see the shared org bot", uid)
		if uid == "1" {
			assert.Contains(t, ids, personal.ID, "user 1 must see their own personal bot")
		} else {
			assert.NotContains(t, ids, personal.ID, "uid=%s must not see another user's personal bot", uid)
		}
	}

	// Explicit owner filtering still works for a plain member.
	list := decodeOrgBotList(t, orgBotReq(t, r, http.MethodGet, "/api/bots?owner=org:10", "2", ""))
	require.Len(t, list, 1)
	assert.Equal(t, orgBot.ID, list[0].ID)

	// Any org member can get/update/delete-scope and operate subresources
	// WITHOUT repeating ?owner=: the handler resolves the Bot's owner by id.
	// (User 2 is a plain member, not an org admin.)
	base := "/api/bots/" + itoa(orgBot.ID)
	w = orgBotReq(t, r, http.MethodGet, base, "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodPatch, base, "1", `{"name":"team-bot-renamed"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Project association: org project OK, personal project rejected.
	w = orgBotReq(t, r, http.MethodPost, base+"/projects", "2", `{"project_id":2,"is_default":true}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodPost, base+"/projects", "2", `{"project_id":1}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodGet, base+"/projects", "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var links []api.BotProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &links))
	require.Len(t, links, 1)

	// Task + run subresources work for a plain member.
	w = orgBotReq(t, r, http.MethodPost, base+"/sessions", "2",
		`{"task_type":"agent","title":"team task","source":"user"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	assert.Equal(t, orgBot.ID, task.BotID)
	require.NotNil(t, task.ProjectID)
	assert.Equal(t, int64(2), *task.ProjectID)
	w = orgBotReq(t, r, http.MethodGet, base+"/sessions", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodPost, base+"/runs", "2",
		`{"trigger_type":"manual","trigger_ref":"t1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodGet, base+"/runs", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Memory + asset + automation subresources work for any org member.
	w = orgBotReq(t, r, http.MethodPost, base+"/memories", "2",
		`{"scope":"bot","content":"team shared memory"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodGet, base+"/memories", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodPost, base+"/assets", "2",
		`{"kind":"skill","key":"team-skill","content":"# team skill"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodGet, base+"/assets", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	// Observability read.
	w = orgBotReq(t, r, http.MethodGet, base+"/stats", "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// ---- Cross-org isolation: user 3 is not a member of org 10. ----
	list = decodeOrgBotList(t, orgBotReq(t, r, http.MethodGet, "/api/bots?scope=all", "3", ""))
	for _, b := range list {
		assert.NotEqual(t, orgBot.ID, b.ID, "cross-org member must not see org 10 bot")
	}
	w = orgBotReq(t, r, http.MethodGet, "/api/bots?owner=org:10", "3", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodPost, "/api/bots", "3",
		`{"name":"steal","owner":{"type":"org","id":10}}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Auto-resolved access without ?owner= returns 404 (does not reveal existence).
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, base, ""},
		{http.MethodPatch, base, `{"name":"stolen"}`},
		{http.MethodDelete, base, ""},
		{http.MethodGet, base + "/projects", ""},
		{http.MethodPost, base + "/sessions", `{"task_type":"terminal","title":"x"}`},
		{http.MethodGet, base + "/sessions", ""},
		{http.MethodGet, base + "/memories", ""},
		{http.MethodPost, base + "/memories", `{"scope":"bot","content":"x"}`},
		{http.MethodGet, base + "/stats", ""},
	} {
		w = orgBotReq(t, r, tc.method, tc.path, "3", tc.body)
		assert.Equal(t, http.StatusNotFound, w.Code, "%s %s: %s", tc.method, tc.path, w.Body.String())
	}
	// Explicit owner scope is rejected with 403.
	w = orgBotReq(t, r, http.MethodGet, base+"?owner=org:10", "3", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodPost, base+"/sessions?owner=org:10", "3",
		`{"task_type":"terminal","title":"x"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Personal owner behavior is unchanged: a personal Bot can only link a
	// personal project; an org Bot cannot link a personal project (asserted
	// above) and user 3 cannot access user 1's personal Bot.
	w = orgBotReq(t, r, http.MethodPost, "/api/bots/"+itoa(personal.ID)+"/projects?owner=user:1",
		"1", `{"project_id":2}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodPost, "/api/bots/"+itoa(personal.ID)+"/projects",
		"1", `{"project_id":1}`)
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodGet, "/api/bots/"+itoa(personal.ID), "3", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Org 11 owner can create and use their own org Bot with org 11 project.
	w = orgBotReq(t, r, http.MethodPost, "/api/bots", "3",
		`{"name":"orgB-bot","owner":{"type":"org","id":11},"project_ids":[4],"default_project_id":4}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}
