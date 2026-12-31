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

func findOverviewGroup(ov service.ScheduleOverview, source string) *service.ScheduleOverviewGroup {
	for i := range ov.Groups {
		if ov.Groups[i].Source == source {
			return &ov.Groups[i]
		}
	}
	return nil
}

func findOverviewItem(ov service.ScheduleOverview, source, name string) *service.ScheduleOverviewItem {
	for i := range ov.Items {
		if ov.Items[i].Source == source && ov.Items[i].Name == name {
			return &ov.Items[i]
		}
	}
	return nil
}

func TestScheduleOverviewE2E_AggregatesSourcesAndRefreshes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := context.Background()

	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "overview-alpha", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Bot + auto-provisioned main workspace.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"定时任务助手","default_project_id":`+itoa(p1.ID)+`,"project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	base := "/api/bots/" + itoa(bot.ID)

	// A Bot task workspace bound to project p1 (used for workspace-scoped
	// schedules, native files and project/system aggregation).
	w = botReq(t, h, http.MethodPost, base+"/sessions",
		`{"task_type":"agent","title":"任务工作区","project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var botTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botTask))
	require.NotNil(t, botTask.WorkspaceID)
	taskWsID := *botTask.WorkspaceID
	require.NotEqual(t, mainID, taskWsID)
	taskWS, err := q.GetSession(ctx, taskWsID)
	require.NoError(t, err)

	// 1. Bot automations: one scheduled, one event-triggered.
	w = botReq(t, h, http.MethodPost, base+"/automations",
		`{"name":"每日巡检","schedule_spec":{"type":"daily","time":"09:00"},"action_spec":{"type":"create_task","title":"巡检任务"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var scheduledAuto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &scheduledAuto))

	w = botReq(t, h, http.MethodPost, base+"/automations",
		`{"name":"事件响应","trigger_spec":{"type":"event","events":["issue.created"]},"action_spec":{"type":"send_main_message","message":"收到事件"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// 2. Workspace schedule on the Bot's main workspace.
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(taskWsID)+"/schedules",
		`{"name":"工作日早报","schedule_type":"cron","cron_expr":"0 9 * * 1-5","default_message":"生成早报"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var wsSched api.ScheduleResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &wsSched))

	// 3. Managed task (create_managed_task via the workspace MCP token).
	token := mintMCPToken(t, db, mainID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/managed-tasks", token,
		`{"description":"每周一汇总进展","cron_expr":"0 9 * * 1","name":"周报汇总"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var managed api.ManagedTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &managed))
	require.NotZero(t, managed.SessionID)
	require.NotEqual(t, mainID, managed.SessionID)

	// 4. Agent-native scheduled tasks inside the main workspace.
	claudeDir := filepath.Join(taskWS.Path, ".claude")
	require.NoError(t, os.MkdirAll(claudeDir, 0o755))
	nativeBody := `{
	  "tasks": [
	    {"id":"nightly","name":"夜间检查","cron":"0 2 * * *","prompt":"检查构建","enabled":true,"sessionId":"sess-1"},
	    {"id":"paused","title":"暂停任务","cron":"0 3 * * *","prompt":"稍后再跑","paused":true}
	  ]
	}`
	require.NoError(t, os.WriteFile(filepath.Join(claudeDir, "scheduled_tasks.json"), []byte(nativeBody), 0o644))

	// A symlinked native file pointing outside the workspace must be ignored.
	outside := filepath.Join(t.TempDir(), "outside.json")
	require.NoError(t, os.WriteFile(outside, []byte(`{"tasks":[{"id":"leak","name":"外部任务","cron":"0 4 * * *"}]}`), 0o644))
	qwenDir := filepath.Join(taskWS.Path, ".qwen")
	require.NoError(t, os.MkdirAll(qwenDir, 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(qwenDir, "scheduled_tasks.json")))

	// 5. Project memory maintenance schedule.
	require.NoError(t, q.UpdateProjectMemorySweepCron(ctx, store.UpdateProjectMemorySweepCronParams{
		MemorySweepCron: "33 3 * * *",
		ID:              p1.ID,
	}))

	// 6. A zombie enabled schedule inserted directly without registering it on
	// the scheduler must NOT appear in the overview.
	zombie, err := q.CreateSessionSchedule(ctx, store.CreateSessionScheduleParams{
		SessionID:      mainID,
		Name:           "僵尸任务",
		DefaultMessage: "never fires",
		ScheduleType:   "cron",
		CronExpr:       "0 5 * * *",
		ActionKind:     "agent_message",
	})
	require.NoError(t, err)

	// --- Bot overview ---
	w = botReq(t, h, http.MethodGet, base+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var botOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botOv))
	assert.Equal(t, "bot", botOv.Scope)
	require.NotNil(t, botOv.BotID)
	assert.Equal(t, bot.ID, *botOv.BotID)

	// Groups: all five sources present.
	botGroup := findOverviewGroup(botOv, service.ScheduleSourceBotAutomation)
	require.NotNil(t, botGroup)
	assert.Len(t, botGroup.Items, 2)
	wsGroup := findOverviewGroup(botOv, service.ScheduleSourceWorkspace)
	require.NotNil(t, wsGroup)
	managedGroup := findOverviewGroup(botOv, service.ScheduleSourceManagedTask)
	require.NotNil(t, managedGroup)
	require.Len(t, managedGroup.Items, 1)
	nativeGroup := findOverviewGroup(botOv, service.ScheduleSourceAgentNative)
	require.NotNil(t, nativeGroup)
	assert.Len(t, nativeGroup.Items, 2)
	sysGroup := findOverviewGroup(botOv, service.ScheduleSourceProjectSystem)
	require.NotNil(t, sysGroup)
	assert.Len(t, sysGroup.Items, 2)

	// Zombie schedule is hidden; symlinked native file is hidden.
	assert.Nil(t, findOverviewItem(botOv, service.ScheduleSourceWorkspace, "僵尸任务"))
	assert.Nil(t, findOverviewItem(botOv, service.ScheduleSourceAgentNative, "外部任务"))
	_ = zombie

	// Bot automation details.
	daily := findOverviewItem(botOv, service.ScheduleSourceBotAutomation, "每日巡检")
	require.NotNil(t, daily)
	assert.Equal(t, "daily", daily.ScheduleKind)
	assert.Equal(t, "0 9 * * *", daily.Expression)
	assert.Equal(t, "schedule", daily.TriggerKind)
	assert.True(t, daily.Enabled)
	assert.Equal(t, service.ScheduleStatusActive, daily.Status)
	require.NotNil(t, daily.NextRunAt)
	assert.True(t, daily.Capabilities.CanToggle && daily.Capabilities.CanEdit && daily.Capabilities.CanTrigger && daily.Capabilities.CanViewHistory)
	assert.Equal(t, "bot", daily.Capabilities.ManageableBy)
	assert.Contains(t, daily.ActionSummary, "巡检任务")
	eventAuto := findOverviewItem(botOv, service.ScheduleSourceBotAutomation, "事件响应")
	require.NotNil(t, eventAuto)
	assert.Equal(t, "event", eventAuto.ScheduleKind)
	assert.Equal(t, "issue.created", eventAuto.Expression)
	assert.Nil(t, eventAuto.NextRunAt)
	assert.Equal(t, "bot", eventAuto.Capabilities.ManageableBy)

	// Workspace schedule details.
	wsItem := findOverviewItem(botOv, service.ScheduleSourceWorkspace, "工作日早报")
	require.NotNil(t, wsItem)
	assert.Equal(t, "0 9 * * 1-5", wsItem.Expression)
	assert.True(t, wsItem.Enabled)
	assert.Equal(t, "workspace", wsItem.Capabilities.ManageableBy)
	assert.True(t, wsItem.Capabilities.CanTrigger)
	require.NotNil(t, wsItem.WorkspaceID)
	assert.Equal(t, taskWsID, *wsItem.WorkspaceID)
	require.NotNil(t, wsItem.ProjectID)
	assert.Equal(t, p1.ID, *wsItem.ProjectID)
	require.NotNil(t, wsItem.BotID)
	assert.Equal(t, bot.ID, *wsItem.BotID)
	assert.Equal(t, "定时任务助手", wsItem.BotName)

	// Managed task details.
	managedItem := managedGroup.Items[0]
	assert.Equal(t, "周报汇总", managedItem.Name)
	assert.Equal(t, "0 9 * * 1", managedItem.Expression)
	assert.Equal(t, "cron", managedItem.ScheduleKind)
	assert.Equal(t, "workspace", managedItem.Capabilities.ManageableBy)
	assert.True(t, managedItem.Capabilities.CanToggle)
	require.NotNil(t, managedItem.WorkspaceID)
	assert.Equal(t, managed.SessionID, *managedItem.WorkspaceID)
	require.NotNil(t, managedItem.BotID)
	assert.Equal(t, bot.ID, *managedItem.BotID)
	assert.Equal(t, "定时任务助手", managedItem.BotName)

	// Agent-native details.
	nightly := findOverviewItem(botOv, service.ScheduleSourceAgentNative, "夜间检查")
	require.NotNil(t, nightly)
	assert.Equal(t, "claude", nightly.Engine)
	assert.Equal(t, ".claude/scheduled_tasks.json", nightly.StoragePath)
	assert.Equal(t, "cron", nightly.ScheduleKind)
	assert.Equal(t, "0 2 * * *", nightly.Expression)
	assert.True(t, nightly.Enabled)
	require.NotNil(t, nightly.NextRunAt)
	assert.Equal(t, "sess-1", nightly.SessionID)
	assert.True(t, nightly.Capabilities.ReadOnly)
	assert.False(t, nightly.Capabilities.CanDelete)
	assert.False(t, nightly.Capabilities.CanToggle)
	assert.Equal(t, "engine", nightly.Capabilities.ManageableBy)
	assert.Equal(t, "engine_managed", nightly.Capabilities.ReadOnlyReason)
	require.NotNil(t, nightly.BotID)
	assert.Equal(t, bot.ID, *nightly.BotID)
	assert.Equal(t, "定时任务助手", nightly.BotName)
	pausedNative := findOverviewItem(botOv, service.ScheduleSourceAgentNative, "暂停任务")
	require.NotNil(t, pausedNative)
	assert.False(t, pausedNative.Enabled)
	assert.Equal(t, service.ScheduleStatusPaused, pausedNative.Status)
	assert.Nil(t, pausedNative.NextRunAt)

	// Project/system item.
	memItem := findOverviewItem(botOv, service.ScheduleSourceProjectSystem, "Memory maintenance")
	require.NotNil(t, memItem)
	assert.Equal(t, "memory_maintenance", memItem.Kind)
	assert.Equal(t, "33 3 * * *", memItem.Expression)
	assert.True(t, memItem.Capabilities.ReadOnly)
	assert.Equal(t, "project", memItem.Capabilities.ManageableBy)
	require.NotNil(t, memItem.ProjectID)
	assert.Equal(t, p1.ID, *memItem.ProjectID)
	assert.Equal(t, "project", memItem.Scope)
	assert.Nil(t, memItem.BotID)

	// System-level item: no Bot/project/session attribution, scope=system.
	upkeep := findOverviewItem(botOv, service.ScheduleSourceProjectSystem, "Bot memory upkeep")
	require.NotNil(t, upkeep)
	assert.Equal(t, "bot_memory_upkeep", upkeep.Kind)
	assert.Equal(t, "system", upkeep.Scope)
	assert.Nil(t, upkeep.BotID)
	assert.Nil(t, upkeep.ProjectID)
	assert.Nil(t, upkeep.WorkspaceID)
	assert.Empty(t, upkeep.BotName)

	// Stats consistent: 2 automations + 1 workspace schedule + 1 managed task +
	// 2 native (1 paused) + Memory maintenance + Bot memory upkeep = 8.
	assert.Equal(t, 8, botOv.Stats.Total)
	assert.Equal(t, 7, botOv.Stats.Enabled)
	assert.Equal(t, 5, botOv.Stats.Upcoming) // daily + ws + managed + nightly + memory
	assert.Equal(t, 0, botOv.Stats.Failed)

	// --- Workspace overview (task workspace bound to p1) ---
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(taskWsID)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var wsOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &wsOv))
	assert.Equal(t, "workspace", wsOv.Scope)
	assert.NotNil(t, findOverviewGroup(wsOv, service.ScheduleSourceWorkspace))
	assert.NotNil(t, findOverviewGroup(wsOv, service.ScheduleSourceAgentNative))
	assert.NotNil(t, findOverviewGroup(wsOv, service.ScheduleSourceProjectSystem))
	// The Bot that owns this task workspace contributes its automations.
	wsBotGroup := findOverviewGroup(wsOv, service.ScheduleSourceBotAutomation)
	require.NotNil(t, wsBotGroup)
	assert.Len(t, wsBotGroup.Items, 2)
	assert.Nil(t, findOverviewGroup(wsOv, service.ScheduleSourceManagedTask))

	// --- Workspace overview (managed-task workspace) classifies as managed_task ---
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(managed.SessionID)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var managedOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &managedOv))
	mGroup := findOverviewGroup(managedOv, service.ScheduleSourceManagedTask)
	require.NotNil(t, mGroup)
	assert.Len(t, mGroup.Items, 1)
	assert.Equal(t, "周报汇总", mGroup.Items[0].Name)

	// --- Toggle / refresh: disabling reflects immediately ---
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(taskWsID)+"/schedules/"+itoa(wsSched.ID)+"/toggle", `{"enabled":false}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(taskWsID)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var toggledOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &toggledOv))
	toggled := findOverviewItem(toggledOv, service.ScheduleSourceWorkspace, "工作日早报")
	require.NotNil(t, toggled)
	assert.False(t, toggled.Enabled)
	assert.Equal(t, service.ScheduleStatusPaused, toggled.Status)
	assert.Nil(t, toggled.NextRunAt)

	// Re-enable -> active again with a future next run.
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(taskWsID)+"/schedules/"+itoa(wsSched.ID)+"/toggle", `{"enabled":true}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(taskWsID)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var reenabledOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reenabledOv))
	reenabled := findOverviewItem(reenabledOv, service.ScheduleSourceWorkspace, "工作日早报")
	require.NotNil(t, reenabled)
	assert.True(t, reenabled.Enabled)
	assert.Equal(t, service.ScheduleStatusActive, reenabled.Status)
	require.NotNil(t, reenabled.NextRunAt)

	// --- Automation disable reflects across bot overview ---
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(scheduledAuto.ID)+"/disable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, base+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var afterAutoDisable service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &afterAutoDisable))
	afterDaily := findOverviewItem(afterAutoDisable, service.ScheduleSourceBotAutomation, "每日巡检")
	require.NotNil(t, afterDaily)
	assert.False(t, afterDaily.Enabled)
	assert.Equal(t, service.ScheduleStatusPaused, afterDaily.Status)
}

func TestScheduleOverviewE2E_OwnerIsolationAndPathSafety(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := context.Background()

	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "isolation-p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	// Bot owned by user:0.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"owner0-bot","default_project_id":`+itoa(p1.ID)+`,"project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot0 api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot0))
	main0 := *bot0.MainSessionID

	// Second bot owned by user:2.
	w = botReq(t, h, http.MethodPost, "/api/bots?owner=user:2",
		`{"name":"owner2-bot"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot2 api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot2))
	base2 := "/api/bots/" + itoa(bot2.ID)

	// A schedule attached to the owner-2 bot's main workspace must not leak
	// into the owner-0 overview.
	w = botReq(t, h, http.MethodPost, base2+"/automations?owner=user:2",
		`{"name":"owner2-only","schedule_spec":{"type":"daily","time":"10:00"},"action_spec":{"type":"create_task","title":"仅 owner2"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Owner:0 bot overview only sees its own sources.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot0.ID)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ov0 service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov0))
	assert.Nil(t, findOverviewItem(ov0, service.ScheduleSourceBotAutomation, "owner2-only"))

	// Cross-owner access to the bot overview is rejected.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot0.ID)+"/schedules/overview?owner=user:2", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Cross-owner access to the workspace overview is rejected.
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(main0)+"/schedules/overview?owner=user:2", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/sessions/999999/schedules/overview", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Owner:2 can still read its own overview.
	w = botReq(t, h, http.MethodGet, base2+"/schedules/overview?owner=user:2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Path safety: a workspace row whose path points outside the owner's
	// workspace root must not have native files scanned; a workspace whose path
	// is a symlink to an outside directory is also skipped.
	ws0, err := q.GetSession(ctx, main0)
	require.NoError(t, err)
	outsideDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(outsideDir, ".claude"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outsideDir, ".claude", "scheduled_tasks.json"),
		[]byte(`{"tasks":[{"id":"outside","name":"越界任务","cron":"0 6 * * *"}]}`), 0o644))

	// Tamper the DB path to the outside dir (simulates a poisoned workspace row).
	_, err = db.Exec(`UPDATE sessions SET path = ? WHERE id = ?`, outsideDir, main0)
	require.NoError(t, err)
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(main0)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tamperedOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tamperedOv))
	assert.Nil(t, findOverviewItem(tamperedOv, service.ScheduleSourceAgentNative, "越界任务"))

	// Restore the legit path but replace the workspace directory with a symlink
	// pointing outside the owner root.
	realPath := ws0.Path
	require.NoError(t, os.RemoveAll(realPath))
	require.NoError(t, os.Symlink(outsideDir, realPath))
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(main0)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var symlinkOv service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &symlinkOv))
	assert.Nil(t, findOverviewItem(symlinkOv, service.ScheduleSourceAgentNative, "越界任务"))
}

func TestScheduleOverviewE2E_InvalidCronProjectScheduleIsFlagged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := context.Background()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "bad-cron", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	require.NoError(t, q.UpdateProjectMemorySweepCron(ctx, store.UpdateProjectMemorySweepCronParams{
		MemorySweepCron: "not a cron",
		ID:              p.ID,
	}))
	h := srv.Engine()
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"bad-cron-bot","default_project_id":`+itoa(p.ID)+`,"project_ids":[`+itoa(p.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))

	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(bot.ID)+"/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ov service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov))
	mem := findOverviewItem(ov, service.ScheduleSourceProjectSystem, "Memory maintenance")
	require.NotNil(t, mem)
	assert.Equal(t, service.ScheduleStatusFailed, mem.Status)
	assert.Equal(t, "invalid cron expression", mem.LastError)
	assert.Equal(t, 1, ov.Stats.Failed)
}

func TestScheduleOverviewE2E_GlobalAggregationAttributionAndIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	p0, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "global-attr-p0", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	p2, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "global-attr-p2", OwnerType: "user", OwnerID: 2})
	require.NoError(t, err)

	// Owner 0 bot + project + automation + workspace schedule.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"归属性机器人","default_project_id":`+itoa(p0.ID)+`,"project_ids":[`+itoa(p0.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot0 api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot0))
	require.NotNil(t, bot0.MainSessionID)
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot0.ID)+"/automations",
		`{"name":"归属自动化","schedule_spec":{"type":"daily","time":"09:00"},"action_spec":{"type":"send_main_message","message":"hi"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(bot0.ID)+"/sessions",
		`{"task_type":"agent","title":"归属任务工作区","project_id":`+itoa(p0.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var botTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botTask))
	require.NotNil(t, botTask.WorkspaceID)
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(*botTask.WorkspaceID)+"/schedules",
		`{"name":"归属工作区日程","schedule_type":"cron","cron_expr":"0 9 * * *","default_message":"hi"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.NoError(t, q.UpdateProjectMemorySweepCron(ctx, store.UpdateProjectMemorySweepCronParams{
		MemorySweepCron: "33 3 * * *",
		ID:              p0.ID,
	}))

	// Owner 2 bot + workspace schedule.
	w = botReq(t, h, http.MethodPost, "/api/bots?owner=user:2", `{"name":"二号机器人"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot2 api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot2))
	require.NotNil(t, bot2.MainSessionID)
	w = botReq(t, h, http.MethodPost, "/api/sessions/"+itoa(*bot2.MainSessionID)+"/schedules?owner=user:2",
		`{"name":"二号工作区日程","schedule_type":"cron","cron_expr":"0 10 * * *","default_message":"hi"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	_ = p2

	// Owner 0 global overview: attribution present and no owner-2 leakage.
	w = botReq(t, h, http.MethodGet, "/api/schedules/overview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ov0 service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov0))

	autoItem := findOverviewItem(ov0, service.ScheduleSourceBotAutomation, "归属自动化")
	require.NotNil(t, autoItem)
	require.NotNil(t, autoItem.BotID)
	assert.Equal(t, bot0.ID, *autoItem.BotID)
	assert.Equal(t, "归属性机器人", autoItem.BotName)

	wsItem := findOverviewItem(ov0, service.ScheduleSourceWorkspace, "归属工作区日程")
	require.NotNil(t, wsItem)
	require.NotNil(t, wsItem.BotID)
	assert.Equal(t, bot0.ID, *wsItem.BotID)
	assert.Equal(t, "归属性机器人", wsItem.BotName)
	require.NotNil(t, wsItem.ProjectID)
	assert.Equal(t, p0.ID, *wsItem.ProjectID)
	assert.Equal(t, "global-attr-p0", wsItem.ProjectName)

	memItem := findOverviewItem(ov0, service.ScheduleSourceProjectSystem, "Memory maintenance")
	require.NotNil(t, memItem)
	assert.Equal(t, "project", memItem.Scope)
	require.NotNil(t, memItem.ProjectID)
	assert.Equal(t, p0.ID, *memItem.ProjectID)
	assert.Equal(t, "global-attr-p0", memItem.ProjectName)
	assert.Nil(t, memItem.BotID)

	upkeep := findOverviewItem(ov0, service.ScheduleSourceProjectSystem, "Bot memory upkeep")
	require.NotNil(t, upkeep)
	assert.Equal(t, "system", upkeep.Scope)
	assert.Nil(t, upkeep.BotID)
	assert.Nil(t, upkeep.ProjectID)

	// No duplicates: each key appears once.
	seenKeys := map[string]bool{}
	for _, item := range ov0.Items {
		assert.False(t, seenKeys[item.Key], "duplicate key %s", item.Key)
		seenKeys[item.Key] = true
	}

	// No owner-2 items leak into owner-0 overview.
	assert.Nil(t, findOverviewItem(ov0, service.ScheduleSourceWorkspace, "二号工作区日程"))
	for _, item := range ov0.Items {
		if item.BotID != nil {
			assert.Equal(t, bot0.ID, *item.BotID, "item %s leaked bot %d", item.Key, *item.BotID)
		}
	}

	// Owner 2 overview attributes its schedule to its own bot only.
	w = botReq(t, h, http.MethodGet, "/api/schedules/overview?owner=user:2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ov2 service.ScheduleOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ov2))
	ws2 := findOverviewItem(ov2, service.ScheduleSourceWorkspace, "二号工作区日程")
	require.NotNil(t, ws2)
	require.NotNil(t, ws2.BotID)
	assert.Equal(t, bot2.ID, *ws2.BotID)
	assert.Equal(t, "二号机器人", ws2.BotName)
	assert.Nil(t, findOverviewItem(ov2, service.ScheduleSourceWorkspace, "归属工作区日程"))
	assert.Nil(t, findOverviewItem(ov2, service.ScheduleSourceBotAutomation, "归属自动化"))
}
