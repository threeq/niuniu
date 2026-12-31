package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type botTaskDAGAPIEnv struct {
	engine     *gin.Engine
	db         *sql.DB
	q          *store.Queries
	svc        *service.BotService
	deliverer  *apiTaskMsgDeliverer
	owner      service.OwnerRef
	project    store.Project
	bot        store.Bot
	otherBot   store.Bot
	mainToken  string
	otherToken string
}

func newBotTaskDAGAPIEnv(t *testing.T) *botTaskDAGAPIEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 0}
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "dag-proj", OwnerType: owner.Type, OwnerID: owner.ID})
	require.NoError(t, err)
	authz := service.NewAuthz(q, db)
	dataDir := t.TempDir()
	wsSvc := service.NewSessionService(q, db, &config.WorkspaceConfig{
		BaseDir: filepath.Join(dataDir, "workspaces"),
	}, dataDir, nil, authz)
	svc := service.NewBotService(q, db, authz)
	svc.SetWorkspaceService(wsSvc)
	deliverer := &apiTaskMsgDeliverer{}
	svc.SetMessageDeliverer(deliverer)

	pid := project.ID
	bot, err := svc.CreateBot(ctx, service.CreateBotInput{
		Owner: owner, Name: "DAG 助手", DefaultProjectID: &pid, ProjectIDs: []int64{project.ID},
	})
	require.NoError(t, err)
	otherBot, err := svc.CreateBot(ctx, service.CreateBotInput{
		Owner: owner, Name: "另一个助手", DefaultProjectID: &pid, ProjectIDs: []int64{project.ID},
	})
	require.NoError(t, err)
	require.True(t, bot.MainSessionID.Valid)
	require.True(t, otherBot.MainSessionID.Valid)

	handler := api.NewBotHandler(svc, authz)
	handler.DB = db
	r := gin.New()
	apiGroup := r.Group("/api")
	apiGroup.POST("/bots/:id/sessions", handler.CreateTask)
	apiGroup.POST("/bots/:id/sessions/:sessionId/start", handler.StartTask)
	apiGroup.POST("/bots/:id/sessions/:sessionId/dependencies", handler.UpdateTaskDependencies)
	apiGroup.POST("/bots/:id/sessions/:sessionId/cancel-subtree", handler.CancelTaskSubtree)
	apiGroup.POST("/bots/:id/sessions/:sessionId/retry", handler.RetryTask)
	apiGroup.GET("/bots/:id/plan", handler.GetTaskPlan)

	mcpGroup := r.Group("/mcp")
	mcpGroup.Use(api.MCPTokenAuth(service.NewMCPSessionService(q), q))
	mcpGroup.POST("/sessions/:id/bot/tasks", handler.MCPBotCreateTask)
	mcpGroup.GET("/sessions/:id/bot/tasks", handler.MCPBotListTasks)
	mcpGroup.GET("/sessions/:id/bot/tasks/:sessionId", handler.MCPBotGetTask)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/start", handler.MCPBotStartTask)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/continue", handler.MCPBotContinueTask)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/dependencies", handler.MCPBotUpdateTaskDependencies)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/cancel-subtree", handler.MCPBotCancelTaskSubtree)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/retry", handler.MCPBotRetryTask)
	mcpGroup.GET("/sessions/:id/bot/plan", handler.MCPBotTaskPlanStatus)

	return &botTaskDAGAPIEnv{
		engine: r, db: db, q: q, svc: svc, deliverer: deliverer, owner: owner,
		project: project, bot: bot, otherBot: otherBot,
		mainToken:  mintMCPToken(t, db, bot.MainSessionID.Int64),
		otherToken: mintMCPToken(t, db, otherBot.MainSessionID.Int64),
	}
}

func (e *botTaskDAGAPIEnv) mcpCreate(t *testing.T, token string, body map[string]any) api.BotTaskResponse {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	w := mcpBotReq(t, e.engine, http.MethodPost, "/mcp/sessions/"+itoa(e.bot.MainSessionID.Int64)+"/bot/tasks", token, string(raw))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var resp api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

func TestBotTaskDAG_MCPAndRESTFlow(t *testing.T) {
	e := newBotTaskDAGAPIEnv(t)
	mainTasks := "/mcp/sessions/" + itoa(e.bot.MainSessionID.Int64) + "/bot/tasks"
	planPath := "/mcp/sessions/" + itoa(e.bot.MainSessionID.Int64) + "/bot/plan"

	// Create A, then B depending on A via MCP.
	a := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "上游 A", "project_id": e.project.ID,
	})
	assert.Equal(t, service.BotTaskStatusQueued, a.Status)
	assert.True(t, a.AutoStart)
	b := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "下游 B", "project_id": e.project.ID, "depends_on": []any{a.ID},
	})
	assert.Equal(t, service.BotTaskStatusBlocked, b.Status)
	// Plan status from MCP exposes dependency and blocked reason.
	w := mcpBotReq(t, e.engine, http.MethodGet, planPath+"?session_id="+itoa(b.ID), e.mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var plan service.BotTaskPlanStatus
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &plan))
	require.NotNil(t, plan.FocusTaskID)
	assert.Equal(t, b.ID, *plan.FocusTaskID)
	foundB := false
	for _, n := range plan.Tasks {
		if n.TaskID == b.ID {
			foundB = true
			assert.Equal(t, []int64{a.ID}, n.DependsOnIDs)
			assert.True(t, n.Blocked)
			assert.Equal(t, "waiting_dependencies", n.BlockedReason)
		}
	}
	assert.True(t, foundB)

	// Starting B via MCP is rejected because dependencies are unsatisfied.
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(b.ID)+"/start", e.mainToken, `{}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_TASK_DEPENDENCIES_UNSATISFIED", decodeErrorCode(t, w))

	// Scheduler starts A; A done auto-starts B.
	_, err := e.svc.ReconcileBotTaskDAG(context.Background())
	require.NoError(t, err)
	aStored, err := e.svc.GetBotTask(context.Background(), e.owner, e.bot.ID, a.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, aStored.Status)
	e.svc.HandleTaskAgentOutcome(context.Background(), event.OutputEvent{
		Type: event.EventAgentDone, WorkspaceId: aStored.ID, Content: "A done",
	})
	bStored, err := e.svc.GetBotTask(context.Background(), e.owner, e.bot.ID, b.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, bStored.Status)

	// REST plan endpoint works too.
	w = botReq(t, e.engine, http.MethodGet, "/api/bots/"+itoa(e.bot.ID)+"/plan", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Dependency cycle / self / cross-bot rejected through MCP.
	x := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "X", "project_id": e.project.ID, "auto_start": false,
	})
	y := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "Y", "project_id": e.project.ID, "auto_start": false,
	})
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(x.ID)+"/dependencies", e.mainToken,
		`{"depends_on":[`+itoa(y.ID)+`]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(y.ID)+"/dependencies", e.mainToken,
		`{"depends_on":[`+itoa(x.ID)+`]}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_TASK_DEPENDENCY_CYCLE", decodeErrorCode(t, w))

	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(x.ID)+"/dependencies", e.mainToken,
		`{"depends_on":[`+itoa(x.ID)+`]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BOT_TASK_DEPENDENCY_SELF", decodeErrorCode(t, w))

	// Cross-bot task dependency rejected.
	otherTask, err := e.svc.CreateBotTask(context.Background(), service.CreateBotTaskInput{
		Owner: e.owner, BotID: e.otherBot.ID, ProjectID: &e.project.ID,
		TaskType: service.BotTaskTypeAgent, Title: "other bot task", Source: service.BotTaskSourceUser,
		AutoStart: boolPtrAPITest(false),
	})
	require.NoError(t, err)
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(x.ID)+"/dependencies", e.mainToken,
		`{"depends_on":[`+itoa(otherTask.ID)+`]}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_TASK_DEPENDENCY_CROSS_BOT", decodeErrorCode(t, w))

	// Cross-bot / cross-token isolation: other bot's main token cannot touch X.
	otherMain := "/mcp/sessions/" + itoa(e.otherBot.MainSessionID.Int64) + "/bot/tasks/" + itoa(x.ID)
	w = mcpBotReq(t, e.engine, http.MethodPost, otherMain+"/dependencies", e.otherToken, `{"depends_on":[]}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "BOT_TASK_NOT_FOUND", decodeErrorCode(t, w))

	// Task workspace token is not the main conversation -> rejected.
	taskToken := mintMCPToken(t, e.db, bStored.ID)
	w = mcpBotReq(t, e.engine, http.MethodPost, "/mcp/sessions/"+itoa(bStored.ID)+"/bot/tasks/"+itoa(x.ID)+"/dependencies", taskToken, `{"depends_on":[]}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_TASK_MAIN_CHAT_ONLY", decodeErrorCode(t, w))

	// Retry failed task via MCP creates a new run.
	r := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "R", "project_id": e.project.ID, "auto_start": false,
	})
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(r.ID)+"/start", e.mainToken, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	rStored, err := e.svc.GetBotTask(context.Background(), e.owner, e.bot.ID, r.ID)
	require.NoError(t, err)
	e.svc.HandleTaskAgentOutcome(context.Background(), event.OutputEvent{
		Type: event.EventAgentFailed, WorkspaceId: rStored.ID, Content: "boom",
	})
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(r.ID)+"/retry", e.mainToken, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var retryResp api.BotTaskRetryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &retryResp))
	require.NotNil(t, retryResp.Run)
	assert.Equal(t, service.BotTaskStatusRunning, retryResp.Task.Status)

	// Cancel subtree via MCP cancels root + downstream.
	p := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "P", "project_id": e.project.ID, "auto_start": false,
	})
	q := e.mcpCreate(t, e.mainToken, map[string]any{
		"title": "Q", "project_id": e.project.ID, "depends_on": []any{p.ID},
	})
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(p.ID)+"/start", e.mainToken, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = mcpBotReq(t, e.engine, http.MethodPost, mainTasks+"/"+itoa(p.ID)+"/cancel-subtree", e.mainToken, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cancelResp service.BotTaskCancelSubtreeResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelResp))
	assert.ElementsMatch(t, []int64{p.ID, q.ID}, cancelResp.Cancelled)
	assert.Equal(t, 1, cancelResp.CancelledRuns)
}

func boolPtrAPITest(v bool) *bool { return &v }
