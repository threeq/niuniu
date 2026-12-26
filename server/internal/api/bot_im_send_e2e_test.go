package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type apiIMStubAdapter struct {
	mu     sync.Mutex
	pushes []imbot.OutboundMessage
}

func (a *apiIMStubAdapter) Type() imbot.ChannelType { return imbot.ChannelLark }
func (a *apiIMStubAdapter) Connect(_ context.Context, _ imbot.Credential, _ imbot.InboundHandler) error {
	return nil
}
func (a *apiIMStubAdapter) Push(_ context.Context, _ imbot.Credential, msg imbot.OutboundMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pushes = append(a.pushes, msg)
	return nil
}
func (a *apiIMStubAdapter) VerifyWebhook(*http.Request, imbot.Credential) (imbot.InboundEvent, error) {
	return imbot.InboundEvent{}, nil
}
func (a *apiIMStubAdapter) Challenge(*http.Request) ([]byte, bool) { return nil, false }

func (a *apiIMStubAdapter) snapshot() []imbot.OutboundMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]imbot.OutboundMessage(nil), a.pushes...)
}

type botIMAPITestEnv struct {
	engine    *gin.Engine
	q         *store.Queries
	botSvc    *service.BotService
	im        *service.IMBotService
	ask       *service.AskUserService
	adapter   *apiIMStubAdapter
	assets    *service.BotAssetService
	owner     service.OwnerRef
	bot       store.Bot
	otherBot  store.Bot
	binding   store.BotChatBinding
	mainWS    int64
	otherWS   int64
	otherBind store.BotChatBinding
}

func newBotIMAPITestEnv(t *testing.T) *botIMAPITestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 0}
	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "im-api-proj", OwnerType: owner.Type, OwnerID: owner.ID})
	require.NoError(t, err)

	authz := service.NewAuthz(q, db)
	dataDir := t.TempDir()
	wsSvc := service.NewWorkspaceService(q, db, &config.WorkspaceConfig{
		BaseDir: filepath.Join(dataDir, "workspaces"),
	}, dataDir, nil, authz)
	botSvc := service.NewBotService(q, db, authz)
	botSvc.SetWorkspaceService(wsSvc)

	adapter := &apiIMStubAdapter{}
	im := service.NewIMBotService(q, db, nil, authz, map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark: adapter,
	})
	bus := event.NewBus()
	ask := service.NewAskUserService(db, bus, nil, time.Hour)
	policy := service.NewBotPolicyService(q, db, nil, nil, nil)
	policy.SetApprovalService(ask)
	im.SetBotService(botSvc)
	im.SetBotApprovalService(ask)
	im.SetAskUserDecider(ask)
	im.SetPolicyService(policy)

	projectID := p.ID
	bot, err := botSvc.CreateBot(ctx, service.CreateBotInput{
		Owner: owner, Name: "IM 接口助手", DefaultProjectID: &projectID,
	})
	require.NoError(t, err)
	require.True(t, bot.MainWorkspaceID.Valid)
	otherBot, err := botSvc.CreateBot(ctx, service.CreateBotInput{
		Owner: owner, Name: "另一个助手", DefaultProjectID: &projectID,
	})
	require.NoError(t, err)
	require.True(t, otherBot.MainWorkspaceID.Valid)

	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: owner.Type, OwnerID: owner.ID, ChannelType: "lark", Name: "im-api-ch",
		ConnectionMode: "stream", CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	require.NoError(t, err)
	binding, err := botSvc.CreateBotChatBinding(ctx, owner, bot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_api_notify", Purpose: service.BotChatBindingPurposeNotify,
		Allowlist: json.RawMessage(`[]`),
	})
	require.NoError(t, err)
	otherBinding, err := botSvc.CreateBotChatBinding(ctx, owner, otherBot.ID, service.CreateBotChatBindingInput{
		ChannelID: ch.ID, ExternalChatID: "oc_api_other", Purpose: service.BotChatBindingPurposeNotify,
		Allowlist: json.RawMessage(`[]`),
	})
	require.NoError(t, err)

	handler := api.NewBotHandler(botSvc, authz)
	handler.DB = db
	handler.IM = im
	handler.Policy = policy

	r := gin.New()
	mcp := r.Group("/mcp")
	mcp.Use(func(c *gin.Context) {
		wsID := bot.MainWorkspaceID.Int64
		if h := strings.TrimSpace(c.GetHeader("X-Test-Workspace")); h != "" {
			if parsed, err := strconv.ParseInt(h, 10, 64); err == nil && parsed > 0 {
				wsID = parsed
			}
		}
		c.Set("mcp_workspace_id", wsID)
		c.Next()
	})
	mcp.POST("/workspaces/:id/bot/im/messages", handler.MCPBotSendIMMessage)
	mcp.GET("/workspaces/:id/bot/im/bindings", handler.MCPBotListIMBindings)
	r.POST("/api/bots/:id/im/messages", handler.SendIMMessage)

	return &botIMAPITestEnv{
		engine: r, q: q, botSvc: botSvc, im: im, ask: ask, adapter: adapter,
		assets: service.NewBotAssetService(q, db), owner: owner, bot: bot, otherBot: otherBot,
		binding: binding, mainWS: bot.MainWorkspaceID.Int64,
		otherWS: otherBot.MainWorkspaceID.Int64, otherBind: otherBinding,
	}
}

func doBotIMReq(t *testing.T, e *botIMAPITestEnv, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

func TestBotIMSendE2E_MCPRESTPermissionsAndApproval(t *testing.T) {
	e := newBotIMAPITestEnv(t)
	mcpPath := "/mcp/workspaces/" + itoa(e.mainWS) + "/bot/im/messages"

	// MCP send to notify binding succeeds.
	w := doBotIMReq(t, e, http.MethodPost, mcpPath, `{"message":"MCP 进度通知","target":"notify","idempotency_key":"api-1"}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var res service.BotIMSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.Equal(t, service.BotIMSendStatusSent, res.Status)
	assert.Equal(t, 1, res.Sent)
	pushes := e.adapter.snapshot()
	require.Len(t, pushes, 1)
	assert.Equal(t, "MCP 进度通知", pushes[0].Text)
	assert.Equal(t, "oc_api_notify", pushes[0].ChatExtID)

	// Same idempotency key deduplicates the MCP send.
	w = doBotIMReq(t, e, http.MethodPost, mcpPath, `{"message":"MCP 进度通知","target":"notify","idempotency_key":"api-1"}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	res = service.BotIMSendResult{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.True(t, res.Deduplicated)
	assert.Len(t, e.adapter.snapshot(), 1)

	// Explicit binding_id works; another Bot's binding is rejected.
	w = doBotIMReq(t, e, http.MethodPost, mcpPath,
		`{"message":"指定绑定","binding_id":`+itoa(e.binding.ID)+`}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = doBotIMReq(t, e, http.MethodPost, mcpPath,
		`{"message":"越权绑定","binding_id":`+itoa(e.otherBind.ID)+`}`, nil)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CHAT_BINDING_NOT_FOUND", decodeErrorCode(t, w))

	// Binding list.
	w = doBotIMReq(t, e, http.MethodGet, "/mcp/workspaces/"+itoa(e.mainWS)+"/bot/im/bindings", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var bindings []api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bindings))
	require.Len(t, bindings, 1)
	assert.Equal(t, e.binding.ID, bindings[0].ID)

	// Wrong workspace token cannot reach another workspace.
	w = doBotIMReq(t, e, http.MethodPost, "/mcp/workspaces/"+itoa(e.otherWS)+"/bot/im/messages",
		`{"message":"跨工作区","target":"notify"}`, map[string]string{"X-Test-Workspace": itoa(e.mainWS)})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Content length limit.
	w = doBotIMReq(t, e, http.MethodPost, mcpPath,
		`{"message":"`+strings.Repeat("长", service.BotIMSendMaxContentRunes+1)+`","target":"notify"}`, nil)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_IM_SEND_CONTENT_TOO_LONG", decodeErrorCode(t, w))

	// Untrusted workspace provenance + forged source_type -> 202 pending approval.
	require.NoError(t, e.assets.RecordWorkspaceProvenance(context.Background(), e.mainWS,
		service.BotAssetSourceExternalIM, "im:1:evt"))
	w = doBotIMReq(t, e, http.MethodPost, mcpPath,
		`{"message":"外部内容外发","target":"notify","source_type":"user_message","idempotency_key":"api-untrusted"}`, nil)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	res = service.BotIMSendResult{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.Equal(t, service.BotIMSendStatusPendingApproval, res.Status)
	assert.True(t, res.UntrustedData)
	require.Greater(t, res.ApprovalRequestID, int64(0))
	before := len(e.adapter.snapshot())
	// Approve and retry with approval_request_id.
	require.NoError(t, e.ask.Decide(context.Background(), res.ApprovalRequestID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Labels: []string{"批准"}}},
	}))
	w = doBotIMReq(t, e, http.MethodPost, mcpPath,
		`{"message":"外部内容外发","target":"notify","approval_request_id":`+itoa(res.ApprovalRequestID)+`}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	pushes = e.adapter.snapshot()
	assert.Equal(t, "外部内容外发", pushes[len(pushes)-1].Text)
	assert.Equal(t, before+1, len(pushes))

	// REST owner API sends to the Bot's notify binding; empty content rejected.
	w = doBotIMReq(t, e, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/im/messages",
		`{"message":"REST 通知","target":"notify"}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	pushes = e.adapter.snapshot()
	assert.Equal(t, "REST 通知", pushes[len(pushes)-1].Text)
	w = doBotIMReq(t, e, http.MethodPost, "/api/bots/"+itoa(e.bot.ID)+"/im/messages",
		`{"message":"   ","target":"notify"}`, nil)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}
