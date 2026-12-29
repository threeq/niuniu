package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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

type groupMCPDeliverCall struct {
	WorkspaceID int64
	Content     string
}

type groupMCPDeliverer struct {
	mu    sync.Mutex
	calls []groupMCPDeliverCall
	err   error
}

func (d *groupMCPDeliverer) Deliver(_ context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return false, 0, d.err
	}
	d.calls = append(d.calls, groupMCPDeliverCall{WorkspaceID: workspaceID, Content: content})
	return false, 0, nil
}

func (d *groupMCPDeliverer) snapshot() []groupMCPDeliverCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]groupMCPDeliverCall(nil), d.calls...)
}

type botGroupMCPEnv struct {
	engine       *gin.Engine
	db           *sql.DB
	q            *store.Queries
	botSvc       *service.BotService
	groupSvc     *service.BotGroupService
	deliverer    *groupMCPDeliverer
	owner        service.OwnerRef
	foreign      service.OwnerRef
	botA         store.Bot
	botB         store.Bot
	botC         store.Bot
	outsider     store.Bot
	foreignBot   store.Bot
	group        store.BotGroup
	foreignGroup store.BotGroup
	tokenA       string
	tokenB       string
	tokenC       string
	tokenOut     string
	tokenForeign string
}

func newBotGroupMCPEnv(t *testing.T) *botGroupMCPEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 0}
	foreign := service.OwnerRef{Type: "user", ID: 2}
	authz := service.NewAuthz(q, db)
	dataDir := t.TempDir()
	wsSvc := service.NewWorkspaceService(q, db, &config.WorkspaceConfig{
		BaseDir: filepath.Join(dataDir, "workspaces"),
	}, dataDir, nil, authz)
	botSvc := service.NewBotService(q, db, authz)
	botSvc.SetWorkspaceService(wsSvc)
	deliverer := &groupMCPDeliverer{}
	botSvc.SetMessageDeliverer(deliverer)

	groupSvc := service.NewBotGroupService(q, db, authz)
	groupSvc.SetBotService(botSvc)
	groupSvc.SetMessageDeliverer(deliverer)

	botA, err := botSvc.CreateBot(ctx, service.CreateBotInput{Owner: owner, Name: "api-alpha", Description: "alpha desc"})
	require.NoError(t, err)
	botB, err := botSvc.CreateBot(ctx, service.CreateBotInput{Owner: owner, Name: "api-beta", Description: "beta desc"})
	require.NoError(t, err)
	botC, err := botSvc.CreateBot(ctx, service.CreateBotInput{Owner: owner, Name: "api-gamma"})
	require.NoError(t, err)
	outsider, err := botSvc.CreateBot(ctx, service.CreateBotInput{Owner: owner, Name: "api-outsider"})
	require.NoError(t, err)
	foreignBot, err := botSvc.CreateBot(ctx, service.CreateBotInput{Owner: foreign, Name: "api-foreign"})
	require.NoError(t, err)
	for _, b := range []store.Bot{botA, botB, botC, outsider, foreignBot} {
		require.True(t, b.MainWorkspaceID.Valid)
	}

	group, err := groupSvc.CreateBotGroup(ctx, service.CreateBotGroupInput{
		Owner: owner, Name: "api-group", Description: "api group",
		Settings: `{"sender_target_cooldown_seconds":0,"max_bot_messages_per_round":50}`,
	})
	require.NoError(t, err)
	for _, b := range []store.Bot{botA, botB, botC} {
		_, err = groupSvc.AddBotGroupMember(ctx, owner, group.ID, service.AddBotGroupMemberInput{BotID: b.ID})
		require.NoError(t, err)
	}
	foreignGroup, err := groupSvc.CreateBotGroup(ctx, service.CreateBotGroupInput{
		Owner: foreign, Name: "foreign-group",
	})
	require.NoError(t, err)
	_, err = groupSvc.AddBotGroupMember(ctx, foreign, foreignGroup.ID, service.AddBotGroupMemberInput{BotID: foreignBot.ID})
	require.NoError(t, err)

	handler := api.NewBotGroupHandler(groupSvc, authz)
	handler.DB = db
	r := gin.New()
	mcpGroup := r.Group("/mcp")
	mcpGroup.Use(api.MCPTokenAuth(service.NewMCPSessionService(q), q))
	mcpGroup.GET("/workspaces/:id/bot/groups", handler.MCPBotGroupList)
	mcpGroup.GET("/workspaces/:id/bot/groups/:groupId/members", handler.MCPBotGroupMembers)
	mcpGroup.GET("/workspaces/:id/bot/groups/:groupId/messages", handler.MCPBotGroupMessages)
	mcpGroup.POST("/workspaces/:id/bot/groups/:groupId/messages", handler.MCPBotGroupSend)
	mcpGroup.POST("/workspaces/:id/bot/groups/:groupId/messages/:messageId/retry", handler.MCPBotGroupRetryDelivery)

	return &botGroupMCPEnv{
		engine: r, db: db, q: q, botSvc: botSvc, groupSvc: groupSvc, deliverer: deliverer,
		owner: owner, foreign: foreign, botA: botA, botB: botB, botC: botC,
		outsider: outsider, foreignBot: foreignBot, group: group, foreignGroup: foreignGroup,
		tokenA:       mintMCPToken(t, db, botA.MainWorkspaceID.Int64),
		tokenB:       mintMCPToken(t, db, botB.MainWorkspaceID.Int64),
		tokenC:       mintMCPToken(t, db, botC.MainWorkspaceID.Int64),
		tokenOut:     mintMCPToken(t, db, outsider.MainWorkspaceID.Int64),
		tokenForeign: mintMCPToken(t, db, foreignBot.MainWorkspaceID.Int64),
	}
}

func groupMCPReq(t *testing.T, h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestBotGroupMCP_DiscoverySendReadAndIsolation(t *testing.T) {
	e := newBotGroupMCPEnv(t)
	wsA := itoa(e.botA.MainWorkspaceID.Int64)
	base := "/mcp/workspaces/" + wsA + "/bot/groups"

	// Discovery: Bot A sees only its group.
	w := groupMCPReq(t, e.engine, http.MethodGet, base, e.tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var groups []service.BotGroupMembershipGroup
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &groups))
	require.Len(t, groups, 1)
	assert.Equal(t, e.group.ID, groups[0].ID)
	assert.Equal(t, "api-group", groups[0].Name)
	assert.Equal(t, service.BotGroupMemberRoleMember, groups[0].Role)
	assert.Equal(t, int64(3), groups[0].MemberCount)

	// Token workspace mismatch -> 403.
	w = groupMCPReq(t, e.engine, http.MethodGet, base, e.tokenB, "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Members: excludes self, exposes descriptions/capabilities.
	w = groupMCPReq(t, e.engine, http.MethodGet, base+"/"+itoa(e.group.ID)+"/members", e.tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var members []service.BotGroupMemberInfo
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &members))
	require.Len(t, members, 2)
	for _, m := range members {
		assert.NotEqual(t, e.botA.ID, m.BotID)
		assert.NotEmpty(t, m.Name)
		assert.True(t, m.CanReceiveMessages)
		assert.NotEmpty(t, m.Capabilities)
	}
	var betaMember *service.BotGroupMemberInfo
	for i := range members {
		if members[i].BotID == e.botB.ID {
			betaMember = &members[i]
		}
	}
	require.NotNil(t, betaMember)
	assert.Equal(t, "beta desc", betaMember.Description)

	// Broadcast: persisted, no delivery.
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/"+itoa(e.group.ID)+"/messages", e.tokenA, `{"text":"hello all"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var broadcast service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &broadcast))
	assert.True(t, broadcast.Broadcast)
	assert.Empty(t, broadcast.Deliveries)
	assert.NotEmpty(t, broadcast.ThreadID)
	assert.Empty(t, e.deliverer.snapshot())

	// Targeted send (with deduped to_bot_ids + mentions) delivers structured envelope.
	body := `{"text":"please review","to_bot_id":` + itoa(e.botB.ID) + `,` +
		`"to_bot_ids":[` + itoa(e.botB.ID) + `,` + itoa(e.botB.ID) + `],` +
		`"mentions":[` + itoa(e.botC.ID) + `],"idempotency_key":"api-idem-1"}`
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/"+itoa(e.group.ID)+"/messages", e.tokenA, body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var sent service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sent))
	assert.False(t, sent.Broadcast)
	assert.Equal(t, []int64{e.botB.ID, e.botC.ID}, sent.ToBotIDs)
	require.Len(t, sent.Deliveries, 2)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, sent.Deliveries[0].Status)
	assert.Equal(t, e.botB.MainWorkspaceID.Int64, sent.Deliveries[0].WorkspaceID)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, sent.Deliveries[1].Status)
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 2)
	assert.Equal(t, e.botB.MainWorkspaceID.Int64, calls[0].WorkspaceID)
	assert.Contains(t, calls[0].Content, "api-group")
	assert.Contains(t, calls[0].Content, "api-alpha")
	assert.Contains(t, calls[0].Content, "please review")
	assert.Contains(t, calls[0].Content, "bot_group_send")

	// Target workspace provenance carries no IM origin.
	var sourceRef string
	err := e.db.QueryRow(`SELECT source_ref FROM bot_workspace_provenance WHERE workspace_id = ?`, e.botB.MainWorkspaceID.Int64).Scan(&sourceRef)
	if err == nil {
		assert.False(t, strings.HasPrefix(sourceRef, "im:origin:"))
	}

	// Idempotent replay returns the existing message and does not re-deliver.
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/"+itoa(e.group.ID)+"/messages", e.tokenA, body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var replay service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &replay))
	assert.True(t, replay.Duplicated)
	assert.Equal(t, sent.MessageID, replay.MessageID)
	assert.Len(t, e.deliverer.snapshot(), 2)

	// Reply from B uses thread_id/reply_to.
	wsB := itoa(e.botB.MainWorkspaceID.Int64)
	replyBody := `{"text":"ack","reply_to":` + itoa(sent.MessageID) + `}`
	w = groupMCPReq(t, e.engine, http.MethodPost, "/mcp/workspaces/"+wsB+"/bot/groups/"+itoa(e.group.ID)+"/messages", e.tokenB, replyBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var reply service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
	assert.Equal(t, sent.ThreadID, reply.ThreadID)
	assert.Equal(t, 1, reply.Hop)
	require.NotNil(t, reply.ParentMessageID)
	assert.Equal(t, sent.MessageID, *reply.ParentMessageID)

	// History read: chronological, with thread_id/hop and pagination.
	w = groupMCPReq(t, e.engine, http.MethodGet, base+"/"+itoa(e.group.ID)+"/messages", e.tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var history []service.BotGroupMessageItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &history))
	require.Len(t, history, 3)
	assert.Equal(t, broadcast.MessageID, history[0].ID)
	assert.Equal(t, sent.MessageID, history[1].ID)
	assert.Equal(t, sent.ThreadID, history[1].ThreadID)
	assert.Equal(t, reply.MessageID, history[2].ID)
	assert.Equal(t, 1, history[2].Hop)

	w = groupMCPReq(t, e.engine, http.MethodGet, base+"/"+itoa(e.group.ID)+"/messages?limit=1", e.tokenA, "")
	require.Equal(t, http.StatusOK, w.Code)
	var limited []service.BotGroupMessageItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &limited))
	require.Len(t, limited, 1)
	assert.Equal(t, reply.MessageID, limited[0].ID)

	w = groupMCPReq(t, e.engine, http.MethodGet, base+"/"+itoa(e.group.ID)+"/messages?since_id="+itoa(sent.MessageID), e.tokenA, "")
	require.Equal(t, http.StatusOK, w.Code)
	var since []service.BotGroupMessageItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &since))
	require.Len(t, since, 1)
	assert.Equal(t, reply.MessageID, since[0].ID)

	w = groupMCPReq(t, e.engine, http.MethodGet, base+"/"+itoa(e.group.ID)+"/messages?limit=0", e.tokenA, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Non-member in same owner: denied reads and sends.
	wsOut := itoa(e.outsider.MainWorkspaceID.Int64)
	w = groupMCPReq(t, e.engine, http.MethodGet, "/mcp/workspaces/"+wsOut+"/bot/groups/"+itoa(e.group.ID)+"/members", e.tokenOut, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_GROUP_MEMBER_REQUIRED", decodeErrorCode(t, w))
	w = groupMCPReq(t, e.engine, http.MethodGet, "/mcp/workspaces/"+wsOut+"/bot/groups/"+itoa(e.group.ID)+"/messages", e.tokenOut, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	w = groupMCPReq(t, e.engine, http.MethodPost, "/mcp/workspaces/"+wsOut+"/bot/groups/"+itoa(e.group.ID)+"/messages", e.tokenOut, `{"text":"intrude"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Cross-owner group concealed as 404.
	wsF := itoa(e.foreignBot.MainWorkspaceID.Int64)
	w = groupMCPReq(t, e.engine, http.MethodGet, "/mcp/workspaces/"+wsF+"/bot/groups", e.tokenForeign, "")
	require.Equal(t, http.StatusOK, w.Code)
	var foreignGroups []service.BotGroupMembershipGroup
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &foreignGroups))
	require.Len(t, foreignGroups, 1)
	assert.Equal(t, e.foreignGroup.ID, foreignGroups[0].ID)
	w = groupMCPReq(t, e.engine, http.MethodGet, base+"/"+itoa(e.foreignGroup.ID)+"/members", e.tokenA, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/"+itoa(e.foreignGroup.ID)+"/messages", e.tokenA, `{"text":"cross"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupMCPReq(t, e.engine, http.MethodGet, base+"/"+itoa(e.foreignGroup.ID)+"/messages", e.tokenA, "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Self target and non-member target rejected.
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/"+itoa(e.group.ID)+"/messages", e.tokenA,
		`{"text":"self","to_bot_id":`+itoa(e.botA.ID)+`}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/"+itoa(e.group.ID)+"/messages", e.tokenA,
		`{"text":"nonmember","to_bot_id":`+itoa(e.outsider.ID)+`}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Audit events exist for the group without leaking message bodies.
	events, err := e.groupSvc.ListBotGroupAuditEvents(context.Background(), e.owner, e.group.ID, 200)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	for _, ev := range events {
		assert.NotContains(t, ev.Details, "please review")
	}
}

func TestBotGroupMCP_TargetUnavailableAndHopLimit(t *testing.T) {
	e := newBotGroupMCPEnv(t)
	base := "/mcp/workspaces/" + itoa(e.botA.MainWorkspaceID.Int64) + "/bot/groups/" + itoa(e.group.ID) + "/messages"

	// Paused target: 201 with skipped delivery, message retained.
	paused := service.BotStatusPaused
	_, err := e.botSvc.UpdateBot(context.Background(), e.owner, e.botC.ID, service.UpdateBotInput{Status: &paused})
	require.NoError(t, err)
	w := groupMCPReq(t, e.engine, http.MethodPost, base, e.tokenA,
		`{"text":"paused target","to_bot_id":`+itoa(e.botC.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var res service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	require.Len(t, res.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusSkipped, res.Deliveries[0].Status)
	assert.Equal(t, "target_paused", res.Deliveries[0].Reason)
	assert.Empty(t, e.deliverer.snapshot())

	// Hop limit over HTTP (group settings limit 1 for this new group).
	hopGroup, err := e.groupSvc.CreateBotGroup(context.Background(), service.CreateBotGroupInput{
		Owner: e.owner, Name: "hop-api", Settings: `{"max_hops":1,"sender_target_cooldown_seconds":0}`,
	})
	require.NoError(t, err)
	_, err = e.groupSvc.AddBotGroupMember(context.Background(), e.owner, hopGroup.ID, service.AddBotGroupMemberInput{BotID: e.botA.ID})
	require.NoError(t, err)
	hopBase := "/mcp/workspaces/" + itoa(e.botA.MainWorkspaceID.Int64) + "/bot/groups/" + itoa(hopGroup.ID) + "/messages"
	w = groupMCPReq(t, e.engine, http.MethodPost, hopBase, e.tokenA, `{"text":"root"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var root service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &root))
	w = groupMCPReq(t, e.engine, http.MethodPost, hopBase, e.tokenA, `{"text":"hop1","reply_to":`+itoa(root.MessageID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var hop1 service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &hop1))
	assert.Equal(t, 1, hop1.Hop)
	w = groupMCPReq(t, e.engine, http.MethodPost, hopBase, e.tokenA, `{"text":"hop2","reply_to":`+itoa(hop1.MessageID)+`}`)
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "BOT_GROUP_RATE_LIMITED", decodeErrorCode(t, w))
}
