package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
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

type apiTaskMsgDeliverCall struct {
	WorkspaceID int64
	Content     string
}

type apiTaskMsgDeliverer struct {
	mu    sync.Mutex
	calls []apiTaskMsgDeliverCall
}

func (d *apiTaskMsgDeliverer) Deliver(_ context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, apiTaskMsgDeliverCall{WorkspaceID: workspaceID, Content: content})
	return false, 0, nil
}

func (d *apiTaskMsgDeliverer) snapshot() []apiTaskMsgDeliverCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]apiTaskMsgDeliverCall(nil), d.calls...)
}

type botTaskMsgAPIEnv struct {
	engine     *gin.Engine
	db         *sql.DB
	q          *store.Queries
	svc        *service.BotService
	deliverer  *apiTaskMsgDeliverer
	owner      service.OwnerRef
	project    store.Project
	bot        store.Bot
	otherBot   store.Bot
	task       store.Session
	mainWS     int64
	taskWS     int64
	otherWS    int64
	mainToken  string
	taskToken  string
	otherToken string
}

func newBotTaskMsgAPIEnv(t *testing.T) *botTaskMsgAPIEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 0}
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "msg-proj", OwnerType: owner.Type, OwnerID: owner.ID})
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
		Owner: owner, Name: "消息接口助手", DefaultProjectID: &pid, ProjectIDs: []int64{project.ID},
	})
	require.NoError(t, err)
	otherBot, err := svc.CreateBot(ctx, service.CreateBotInput{
		Owner: owner, Name: "另一个消息助手", DefaultProjectID: &pid, ProjectIDs: []int64{project.ID},
	})
	require.NoError(t, err)
	require.True(t, bot.MainSessionID.Valid)
	require.True(t, otherBot.MainSessionID.Valid)

	task, err := svc.CreateBotTask(ctx, service.CreateBotTaskInput{
		Owner: owner, BotID: bot.ID, ProjectID: &pid,
		TaskType: service.BotTaskTypeAgent, Title: "消息通道任务",
		Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	require.True(t, task.ID != 0)

	handler := api.NewBotHandler(svc, authz)
	handler.DB = db
	r := gin.New()
	apiGroup := r.Group("/api")
	apiGroup.POST("/bots", handler.Create)
	apiGroup.GET("/bots/:id", handler.Get)
	apiGroup.GET("/bots/:id/sessions", handler.ListTasks)
	apiGroup.POST("/bots/:id/sessions", handler.CreateTask)
	apiGroup.POST("/bots/:id/sessions/:sessionId/stop", handler.StopTask)
	apiGroup.GET("/bots/:id/sessions/:sessionId", handler.GetTask)
	apiGroup.GET("/bots/:id/sessions/:sessionId/messages", handler.ListTaskMessages)
	apiGroup.POST("/bots/:id/sessions/:sessionId/messages", handler.PostTaskMessage)

	mcpGroup := r.Group("/mcp")
	mcpGroup.Use(api.MCPTokenAuth(service.NewMCPSessionService(q), q))
	mcpGroup.POST("/sessions/:id/bot/tasks", handler.MCPBotCreateTask)
	mcpGroup.GET("/sessions/:id/bot/tasks", handler.MCPBotListTasks)
	mcpGroup.GET("/sessions/:id/bot/tasks/:sessionId", handler.MCPBotGetTask)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/start", handler.MCPBotStartTask)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/stop", handler.MCPBotStopTask)
	mcpGroup.GET("/sessions/:id/bot/tasks/:sessionId/messages", handler.MCPBotTaskMessages)
	mcpGroup.POST("/sessions/:id/bot/tasks/:sessionId/messages", handler.MCPBotTaskSendMessage)
	mcpGroup.POST("/sessions/:id/bot/task/progress", handler.MCPBotTaskProgress)
	mcpGroup.POST("/sessions/:id/bot/task/question", handler.MCPBotTaskAskMain)
	mcpGroup.POST("/sessions/:id/bot/task/result", handler.MCPBotTaskReportResult)

	return &botTaskMsgAPIEnv{
		engine: r, db: db, q: q, svc: svc, deliverer: deliverer, owner: owner,
		project: project, bot: bot, otherBot: otherBot, task: task,
		mainWS:     bot.MainSessionID.Int64,
		taskWS:     task.ID,
		otherWS:    otherBot.MainSessionID.Int64,
		mainToken:  mintMCPToken(t, db, bot.MainSessionID.Int64),
		taskToken:  mintMCPToken(t, db, task.ID),
		otherToken: mintMCPToken(t, db, otherBot.MainSessionID.Int64),
	}
}

func TestBotTaskMessageAPI_RESTContractAndLifecycle(t *testing.T) {
	e := newBotTaskMsgAPIEnv(t)
	h := e.engine

	// REST create with structured contract (array and single-string list forms).
	parentBody := `{"title":"父任务","task_type":"agent","project_id":` + itoa(e.project.ID) + `}`
	w := botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions", parentBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var parent api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parent))

	body := `{"title":"契约任务","task_type":"agent","project_id":` + itoa(e.project.ID) + `,` +
		`"goal":"实现双向消息","context_refs":["msg:1",{"type":"issue","id":9}],` +
		`"constraints":["向后兼容","不破坏 #46"],"acceptance":"双库测试通过",` +
		`"artifacts":["验收报告"],"parent_session_id":` + itoa(parent.ID) + `}`
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotNil(t, created.Contract)
	assert.Contains(t, string(created.Contract), `"goal":"实现双向消息"`)
	assert.Contains(t, string(created.Contract), `"constraints":["向后兼容","不破坏 #46"]`)
	assert.Contains(t, string(created.Contract), `"acceptance":["双库测试通过"]`)
	assert.Contains(t, string(created.Metadata), `"task_contract"`)
	require.NotNil(t, created.WorkspaceID)

	// GET task exposes the contract.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.Contract)
	assert.Contains(t, string(got.Contract), `"parent_session_id":`+itoa(parent.ID))

	// Invalid contract payloads are rejected.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions",
		`{"title":"坏契约","task_type":"agent","project_id":`+itoa(e.project.ID)+`,"context_refs":{"bad":true}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BOT_TASK_CONTRACT_INVALID_CONTEXT_REFS", decodeErrorCode(t, w))

	// REST POST instruction to a queued task starts it (with contract in prompt)
	// and records the instruction.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID)+"/messages",
		`{"kind":"instruction","text":"追加指令：先写设计","idempotency_key":"rest-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var msg api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &msg))
	assert.Equal(t, "instruction", msg.Kind)
	assert.Equal(t, "parent", msg.SenderRole)
	assert.NotNil(t, msg.DeliveredAt)
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, *created.WorkspaceID, calls[0].WorkspaceID)
	assert.Contains(t, calls[0].Content, "实现双向消息")
	assert.Contains(t, calls[0].Content, "追加指令：先写设计")

	// Idempotent replay returns the same row and does not re-deliver.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID)+"/messages",
		`{"kind":"instruction","text":"追加指令：先写设计","idempotency_key":"rest-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var dup api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dup))
	assert.Equal(t, msg.ID, dup.ID)
	assert.Len(t, e.deliverer.snapshot(), 1)

	// GET messages timeline.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID)+"/messages", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.NotEmpty(t, list)
	foundInstruction := false
	for _, m := range list {
		if m.Kind == "instruction" && m.ID == msg.ID {
			foundInstruction = true
		}
	}
	assert.True(t, foundInstruction)

	// Invalid input validation.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID)+"/messages", `{"text":"  "}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BOT_TASK_MESSAGE_EMPTY", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID)+"/messages", `{"kind":"progress","text":"x"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BOT_TASK_MESSAGE_INVALID_KIND", decodeErrorCode(t, w))

	// Stop closes the task: further instructions are rejected.
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID)+"/stop", `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/sessions/"+itoa(created.ID)+"/messages", `{"text":"太晚了"}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_TASK_MESSAGE_TASK_CLOSED", decodeErrorCode(t, w))
}

func TestBotTaskMessageMCP_MainTaskFlowAndIsolation(t *testing.T) {
	e := newBotTaskMsgAPIEnv(t)
	h := e.engine
	mainPath := "/mcp/sessions/" + itoa(e.mainWS) + "/bot/tasks"

	// MCP create with contract fields.
	w := mcpBotReq(t, h, http.MethodPost, mainPath, e.mainToken,
		`{"title":"MCP 契约任务","task_type":"agent","project_id":`+itoa(e.project.ID)+`,`+
			`"goal":"端到端消息闭环","context_refs":["msg:42"],"constraints":["安全"],"acceptance":["测试通过"],"artifacts":["报告"]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.NotNil(t, task.Contract)
	assert.Contains(t, string(task.Contract), `"goal":"端到端消息闭环"`)
	assert.Contains(t, string(task.Metadata), `"task_contract"`)
	require.NotNil(t, task.WorkspaceID)
	taskID := task.ID
	taskWS := *task.WorkspaceID
	taskToken := mintMCPToken(t, e.db, taskWS)

	// Start the task through MCP (fake deliverer).
	w = mcpBotReq(t, h, http.MethodPost, mainPath+"/"+itoa(taskID)+"/start", e.mainToken, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	before := len(e.deliverer.snapshot())

	// Main conversation sends an instruction.
	w = mcpBotReq(t, h, http.MethodPost, mainPath+"/"+itoa(taskID)+"/messages", e.mainToken,
		`{"kind":"instruction","text":"只改消息模块"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var instruction api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &instruction))
	assert.Equal(t, "instruction", instruction.Kind)
	calls := e.deliverer.snapshot()
	require.Greater(t, len(calls), before)
	assert.Equal(t, taskWS, calls[len(calls)-1].WorkspaceID)
	assert.Contains(t, calls[len(calls)-1].Content, "只改消息模块")

	// Task workspace cannot use the main-side send tool.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(taskWS)+"/bot/tasks/"+itoa(taskID)+"/messages", taskToken,
		`{"kind":"instruction","text":"越权"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_MAIN_CHAT_ONLY", decodeErrorCode(t, w))

	// Task side reports progress -> delivered to main workspace.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(taskWS)+"/bot/task/progress", taskToken,
		`{"text":"进度 50%","payload":{"step":1},"idempotency_key":"prog-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var progress api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &progress))
	assert.Equal(t, "progress", progress.Kind)
	assert.Equal(t, "session", progress.SenderRole)
	calls = e.deliverer.snapshot()
	assert.Equal(t, e.mainWS, calls[len(calls)-1].WorkspaceID)
	assert.Contains(t, calls[len(calls)-1].Content, "进度 50%")

	// Task asks main a question -> waiting_human + delivered to main.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(taskWS)+"/bot/task/question", taskToken,
		`{"question":"是否继续？","options":["是","否"]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var question api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &question))
	assert.Equal(t, "question", question.Kind)
	assert.Contains(t, string(question.Payload), `"options":["是","否"]`)
	taskNow, err := e.svc.GetBotTask(context.Background(), e.owner, e.bot.ID, taskID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusWaitingHuman, taskNow.Status)
	calls = e.deliverer.snapshot()
	assert.Equal(t, e.mainWS, calls[len(calls)-1].WorkspaceID)
	assert.Contains(t, calls[len(calls)-1].Content, "是否继续？")

	// Main answers -> delivered to task workspace and task resumes running.
	w = mcpBotReq(t, h, http.MethodPost, mainPath+"/"+itoa(taskID)+"/messages", e.mainToken,
		`{"kind":"answer","text":"继续执行"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var answer api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	assert.Equal(t, "answer", answer.Kind)
	calls = e.deliverer.snapshot()
	assert.Equal(t, taskWS, calls[len(calls)-1].WorkspaceID)
	assert.Contains(t, calls[len(calls)-1].Content, "继续执行")
	taskNow, err = e.svc.GetBotTask(context.Background(), e.owner, e.bot.ID, taskID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, taskNow.Status)

	// Task reports structured result with terminal status.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(taskWS)+"/bot/task/result", taskToken,
		`{"summary":"全部完成","status":"done","artifacts":["a.md"],"changed_files":["x.go"],"test_evidence":["go test ok"],"idempotency_key":"res-mcp"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var result api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "result", result.Kind)
	assert.Contains(t, string(result.Payload), `"changed_files":["x.go"]`)
	assert.Contains(t, string(result.Payload), `"test_evidence":["go test ok"]`)

	// MCP get returns contract + latest progress summary + result.
	w = mcpBotReq(t, h, http.MethodGet, mainPath+"/"+itoa(taskID), e.mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var fetched api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &fetched))
	assert.Equal(t, "done", fetched.Status)
	require.NotNil(t, fetched.Contract)
	assert.Contains(t, string(fetched.Result), `"summary":"全部完成"`)
	require.NotNil(t, fetched.LatestProgress)
	assert.Equal(t, "result", fetched.LatestProgress.Kind)

	// Timeline read via main token and task token.
	w = mcpBotReq(t, h, http.MethodGet, mainPath+"/"+itoa(taskID)+"/messages", e.mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var msgs []api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &msgs))
	kinds := map[string]bool{}
	for _, m := range msgs {
		kinds[m.Kind] = true
	}
	for _, want := range []string{"instruction", "progress", "question", "answer", "result"} {
		assert.True(t, kinds[want], "timeline missing kind %s", want)
	}
	w = mcpBotReq(t, h, http.MethodGet, mainPath+"/"+itoa(taskID)+"/messages?since_id="+itoa(question.ID), e.mainToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var since []api.BotTaskMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &since))
	for _, m := range since {
		assert.Greater(t, m.ID, question.ID)
	}
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(taskWS)+"/bot/tasks/"+itoa(taskID)+"/messages", taskToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Task workspace cannot read another task id.
	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(taskWS)+"/bot/tasks/999999/messages", taskToken, "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Main workspace cannot call task-side tools.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(e.mainWS)+"/bot/task/progress", e.mainToken, `{"text":"x"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_TASK_WORKSPACE_ONLY", decodeErrorCode(t, w))

	// Cross-bot / cross-workspace isolation.
	w = mcpBotReq(t, h, http.MethodPost, mainPath+"/"+itoa(taskID)+"/messages", e.otherToken, `{"text":"越权"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_WORKSPACE_MISMATCH", decodeErrorCode(t, w))
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(e.otherWS)+"/bot/tasks/"+itoa(taskID)+"/messages", e.otherToken, `{"text":"越权"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_NOT_FOUND", decodeErrorCode(t, w))
	// Wrong task_id in task-side body is rejected.
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(taskWS)+"/bot/task/progress", taskToken,
		`{"session_id":999999,"text":"伪造"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Plain non-Bot workspace is rejected for task-side tools.
	plain, err := e.q.CreateSession(context.Background(), store.CreateSessionParams{
		Title: "plain-ws", Path: "/tmp/plain-ws", Status: "queued", OwnerType: e.owner.Type, OwnerID: e.owner.ID, ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
	require.NoError(t, err)
	plainToken := mintMCPToken(t, e.db, plain.ID)
	w = mcpBotReq(t, h, http.MethodPost, "/mcp/sessions/"+itoa(plain.ID)+"/bot/task/progress", plainToken, `{"text":"x"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_TASK_TASK_WORKSPACE_ONLY", decodeErrorCode(t, w))
}
