package api_test

import (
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

func TestGlobalAutomationCenterE2E_AggregatesBotsAndFilters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	h := srv.Engine()

	// Empty state: no automations yet.
	w := botReq(t, h, http.MethodGet, "/api/automations", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var empty []api.GlobalBotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &empty))
	assert.Empty(t, empty)

	// Create a project and two Bots, each with automations.
	w = botReq(t, h, http.MethodPost, "/api/projects", `{"name":"global-auto-p1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var project api.ProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &project))

	w = botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"全球助手A","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var botA api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botA))
	baseA := "/api/bots/" + itoa(botA.ID)

	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"全球助手B"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var botB api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botB))
	baseB := "/api/bots/" + itoa(botB.ID)

	w = botReq(t, h, http.MethodPost, baseA+"/automations",
		`{"name":"A 每日巡检","schedule_spec":{"type":"daily","time":"09:00"},"action_spec":{"type":"create_task","title":"巡检"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, baseB+"/automations",
		`{"name":"B 事件响应","trigger_spec":{"type":"event","events":["issue.created"]},"action_spec":{"type":"send_main_message","message":"收到"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, baseB+"/automations",
		`{"name":"B 已停用","enabled":false,"schedule_spec":{"type":"hourly"},"action_spec":{"type":"send_main_message","message":"停用"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	taskIDs := map[float64]string{}
	add := func(body []byte) {
		var list []api.GlobalBotAutomationResponse
		require.NoError(t, json.Unmarshal(body, &list))
		for _, row := range list {
			taskIDs[float64(row.ID)] = row.BotName
		}
	}

	// List all across Bots.
	w = botReq(t, h, http.MethodGet, "/api/automations", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var all []api.GlobalBotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	require.Len(t, all, 3)
	byName := map[string]api.GlobalBotAutomationResponse{}
	for _, row := range all {
		byName[row.Name] = row
	}
	assert.Equal(t, botA.ID, byName["A 每日巡检"].BotID)
	assert.Equal(t, "全球助手A", byName["A 每日巡检"].BotName)
	assert.Equal(t, "active", byName["A 每日巡检"].BotStatus)
	assert.Equal(t, botB.ID, byName["B 事件响应"].BotID)
	assert.Equal(t, "全球助手B", byName["B 事件响应"].BotName)
	assert.True(t, byName["A 每日巡检"].Enabled)
	assert.False(t, byName["B 已停用"].Enabled)

	// Enabled filter.
	w = botReq(t, h, http.MethodGet, "/api/automations?enabled=true", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	add(w.Body.Bytes())
	assert.Len(t, taskIDs, 2)
	w = botReq(t, h, http.MethodGet, "/api/automations?enabled=false", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var disabled []api.GlobalBotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &disabled))
	require.Len(t, disabled, 1)
	assert.Equal(t, "B 已停用", disabled[0].Name)

	// Owner filter for the default personal owner.
	w = botReq(t, h, http.MethodGet, "/api/automations?owner=user:0", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var owned []api.GlobalBotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &owned))
	assert.Len(t, owned, 3)

	// Schedule overview aggregates across Bots/sources without duplicates.
	w = botReq(t, h, http.MethodGet, "/api/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ov service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov))
	assert.Equal(t, "owner", ov.Scope)
	group := findOverviewGroup(ov, service.ScheduleSourceBotAutomation)
	require.NotNil(t, group)
	assert.Equal(t, 3, group.Count)
	assert.Equal(t, 3, ov.Stats.Total-countNonBotSources(ov))
	// Both Bots' automations present, each with its Bot ID.
	seenBots := map[int64]bool{}
	for _, item := range group.Items {
		require.NotNil(t, item.BotID)
		seenBots[*item.BotID] = true
	}
	assert.True(t, seenBots[botA.ID])
	assert.True(t, seenBots[botB.ID])

	// Add a workspace schedule and an Agent-native schedule, then re-check
	// global aggregation and dedup.
	require.NotNil(t, botA.MainSessionID)
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(*botA.MainSessionID)+"/schedules",
		`{"name":"工作日早报","schedule_type":"cron","cron_expr":"0 9 * * 1-5","default_message":"生成早报"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Managed task (created via the workspace MCP token).
	token := mintMCPToken(t, db, *botA.MainSessionID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/managed-tasks", token,
		`{"description":"每周一汇总进展","cron_expr":"0 9 * * 1","name":"周报汇总"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Project memory maintenance schedule.
	require.NoError(t, q.UpdateProjectMemorySweepCron(t.Context(), store.UpdateProjectMemorySweepCronParams{
		MemorySweepCron: "33 3 * * *",
		ID:              project.ID,
	}))

	mainWS, err := q.GetSession(t.Context(), *botA.MainSessionID)
	require.NoError(t, err)
	claudeDir := filepath.Join(mainWS.Path, ".claude")
	require.NoError(t, os.MkdirAll(claudeDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(claudeDir, "scheduled_tasks.json"),
		[]byte(`{"tasks":[{"id":"nightly","name":"夜间检查","cron":"0 2 * * *","prompt":"检查构建"}]}`), 0o644))

	w = botReq(t, h, http.MethodGet, "/api/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov))
	wsGroup := findOverviewGroup(ov, service.ScheduleSourceWorkspace)
	require.NotNil(t, wsGroup)
	assert.Equal(t, 1, wsGroup.Count)
	nativeGroup := findOverviewGroup(ov, service.ScheduleSourceAgentNative)
	require.NotNil(t, nativeGroup)
	assert.Equal(t, 1, nativeGroup.Count)
	managedGroup := findOverviewGroup(ov, service.ScheduleSourceManagedTask)
	require.NotNil(t, managedGroup)
	assert.Equal(t, 1, managedGroup.Count)
	projectSystemGroup := findOverviewGroup(ov, service.ScheduleSourceProjectSystem)
	require.NotNil(t, projectSystemGroup)
	assert.NotNil(t, findOverviewItem(ov, service.ScheduleSourceProjectSystem, "Memory maintenance"))
	assert.NotNil(t, findOverviewItem(ov, service.ScheduleSourceProjectSystem, "Bot memory upkeep"))
	// Bot automations still exactly 3 (no duplication from workspace iteration).
	require.NotNil(t, findOverviewGroup(ov, service.ScheduleSourceBotAutomation))
	assert.Equal(t, 3, findOverviewGroup(ov, service.ScheduleSourceBotAutomation).Count)

	// Explicit owner filter still scopes to the same personal owner.
	w = botReq(t, h, http.MethodGet, "/api/schedules/overview?owner=user:0", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func countNonBotSources(ov service.ScheduleOverview) int {
	n := 0
	for _, g := range ov.Groups {
		if g.Source != service.ScheduleSourceBotAutomation {
			n += g.Count
		}
	}
	return n
}

func setupGlobalAuthzRouter(t *testing.T) (*gin.Engine, *store.Queries) {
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
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1,'p-u1','user',1)`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (2,'p-org-a','org',10)`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (3,'p-u3','user',3)`,
		`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (4,'p-org-b','org',11)`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status) VALUES (1,'user',1,'bot-u1','active')`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status) VALUES (2,'org',10,'bot-org-a','active')`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status) VALUES (3,'user',3,'bot-u3','active')`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status) VALUES (4,'org',11,'bot-org-b','active')`,
	} {
		_, err := db.Exec(stmt)
		require.NoError(t, err, stmt)
	}
	seedAuto := func(botID int64, ownerType string, ownerID int64, name string) {
		_, err := q.CreateBotAutomation(t.Context(), store.CreateBotAutomationParams{
			BotID:        botID,
			OwnerType:    ownerType,
			OwnerID:      ownerID,
			Name:         name,
			ScheduleSpec: `{"type":"daily","time":"09:00"}`,
			TriggerSpec:  `{}`,
			ActionSpec:   `{"type":"send_main_message","message":"hi"}`,
			Enabled:      1,
			Version:      1,
		})
		require.NoError(t, err)
	}
	seedAuto(1, "user", 1, "auto-u1")
	seedAuto(2, "org", 10, "auto-org-a")
	seedAuto(3, "user", 3, "auto-u3")
	seedAuto(4, "org", 11, "auto-org-b")

	authz := service.NewAuthz(q, db)
	botSvc := service.NewBotService(q, db, authz)
	autoSvc := service.NewBotAutomationService(q, db, botSvc)
	botH := api.NewBotHandler(botSvc, authz)
	botH.DB = db
	botH.Automations = autoSvc

	overviewSvc := service.NewScheduleOverviewService(q, db, t.TempDir())
	overviewH := api.NewScheduleOverviewHandler(overviewSvc, q, authz, db)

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
	g.GET("/automations", botH.ListGlobalAutomations)
	g.GET("/schedules/overview", overviewH.GlobalOverview)
	return r, q
}

func autoNames(t *testing.T, body []byte) []string {
	t.Helper()
	var list []api.GlobalBotAutomationResponse
	require.NoError(t, json.Unmarshal(body, &list))
	out := make([]string, 0, len(list))
	for _, row := range list {
		out = append(out, row.Name)
	}
	return out
}

func TestGlobalAutomationCenterE2E_OwnerOrgIsolation(t *testing.T) {
	r, _ := setupGlobalAuthzRouter(t)

	// Plain member of org A sees only org A's bot automation.
	w := orgBotReq(t, r, http.MethodGet, "/api/automations", "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.ElementsMatch(t, []string{"auto-org-a"}, autoNames(t, w.Body.Bytes()))

	// Member of org A filtered to org A explicitly.
	w = orgBotReq(t, r, http.MethodGet, "/api/automations?owner=org:10", "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.ElementsMatch(t, []string{"auto-org-a"}, autoNames(t, w.Body.Bytes()))

	// Accessing another org or another user's owner scope is forbidden.
	w = orgBotReq(t, r, http.MethodGet, "/api/automations?owner=org:11", "2", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = orgBotReq(t, r, http.MethodGet, "/api/automations?owner=user:1", "2", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// org A owner sees personal + org A, never org B or user 3.
	w = orgBotReq(t, r, http.MethodGet, "/api/automations", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.ElementsMatch(t, []string{"auto-u1", "auto-org-a"}, autoNames(t, w.Body.Bytes()))

	// Active-only filter applies per owner scope.
	w = orgBotReq(t, r, http.MethodGet, "/api/automations?owner=user:1&enabled=false", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, autoNames(t, w.Body.Bytes()))

	// org B owner sees personal + org B only.
	w = orgBotReq(t, r, http.MethodGet, "/api/automations", "3", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.ElementsMatch(t, []string{"auto-u3", "auto-org-b"}, autoNames(t, w.Body.Bytes()))

	// Global schedule overview follows the same isolation.
	w = orgBotReq(t, r, http.MethodGet, "/api/schedules/overview", "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ov service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov))
	assert.Equal(t, "global", ov.Scope)
	group := findOverviewGroup(ov, service.ScheduleSourceBotAutomation)
	require.NotNil(t, group)
	assert.Equal(t, 1, group.Count)
	assert.Equal(t, "auto-org-a", group.Items[0].Name)

	w = orgBotReq(t, r, http.MethodGet, "/api/schedules/overview", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov))
	group = findOverviewGroup(ov, service.ScheduleSourceBotAutomation)
	require.NotNil(t, group)
	assert.Equal(t, 2, group.Count)

	// Explicit owner scope on overview.
	w = orgBotReq(t, r, http.MethodGet, "/api/schedules/overview?owner=org:10", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov))
	assert.Equal(t, "owner", ov.Scope)
	group = findOverviewGroup(ov, service.ScheduleSourceBotAutomation)
	require.NotNil(t, group)
	assert.Equal(t, 1, group.Count)

	// Cross-owner overview request is forbidden.
	w = orgBotReq(t, r, http.MethodGet, "/api/schedules/overview?owner=org:11", "2", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// A caller with no accessible owners gets a clean empty overview.
	w = orgBotReq(t, r, http.MethodGet, "/api/schedules/overview", "99", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var emptyOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &emptyOv))
	assert.Equal(t, "owner", emptyOv.Scope)
	assert.Zero(t, emptyOv.Stats.Total)
	assert.Empty(t, emptyOv.Groups)
	assert.Empty(t, emptyOv.Items)
}
