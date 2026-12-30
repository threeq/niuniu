package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupBotGroupRouter(t *testing.T) (*gin.Engine, *sql.DB, *store.Queries, *service.BotGroupService) {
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
		`INSERT INTO workspaces (id, name, path, status, owner_type, owner_id) VALUES (101,'main-1','/tmp/main-101','created','user',1)`,
		`INSERT INTO workspaces (id, name, path, status, owner_type, owner_id) VALUES (102,'main-2','/tmp/main-102','created','user',1)`,
		`INSERT INTO workspaces (id, name, path, status, owner_type, owner_id) VALUES (103,'main-3','/tmp/main-103','created','user',2)`,
		`INSERT INTO workspaces (id, name, path, status, owner_type, owner_id) VALUES (104,'main-4','/tmp/main-104','created','org',10)`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status, main_workspace_id) VALUES (1,'user',1,'bot-u1-a','active',101)`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status, main_workspace_id) VALUES (2,'user',1,'bot-u1-b','active',102)`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status, main_workspace_id) VALUES (3,'user',2,'bot-u2','active',103)`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status, main_workspace_id) VALUES (4,'org',10,'bot-org-a','active',104)`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status) VALUES (5,'org',11,'bot-org-b','active')`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status) VALUES (6,'user',1,'bot-u1-archived','archived')`,
		`INSERT INTO bots (id, owner_type, owner_id, name, status) VALUES (7,'user',1,'bot-u1-outsider','active')`,
	} {
		_, err := db.Exec(stmt)
		require.NoError(t, err, stmt)
	}

	authz := service.NewAuthz(q, db)
	svc := service.NewBotGroupService(q, db, authz)
	h := api.NewBotGroupHandler(svc, authz)
	h.DB = db
	botSvc := service.NewBotService(q, db, authz)
	botH := api.NewBotHandler(botSvc, authz)
	botH.DB = db
	botH.Groups = svc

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
	g.GET("/bot-groups", h.List)
	g.POST("/bot-groups", h.Create)
	g.GET("/bot-groups/:id", h.Get)
	g.PATCH("/bot-groups/:id", h.Update)
	g.DELETE("/bot-groups/:id", h.Delete)
	g.GET("/bot-groups/:id/members", h.ListMembers)
	g.POST("/bot-groups/:id/members", h.AddMember)
	g.DELETE("/bot-groups/:id/members/:botId", h.RemoveMember)
	g.GET("/bot-groups/:id/messages", h.ListMessages)
	g.POST("/bot-groups/:id/messages", h.PostMessage)
	g.POST("/bot-groups/:id/messages/:messageId/retry", h.RetryDelivery)
	g.GET("/bots/:id/groups", botH.ListForBot)
	return r, db, q, svc
}

func groupReq(t *testing.T, r *gin.Engine, method, path, uid, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if uid != "" {
		req.Header.Set("X-Test-Uid", uid)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestBotGroupHandler_CRUDAndOwnerIsolation(t *testing.T) {
	r, _, _, _ := setupBotGroupRouter(t)

	// Owner 1 creates a group without ?owner (defaults to personal user:1).
	w := groupReq(t, r, http.MethodPost, "/api/bot-groups", "1",
		`{"name":"运维组","description":"ops","settings":{"announce":true}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var group api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &group))
	assert.Equal(t, "运维组", group.Name)
	assert.Equal(t, "user", group.OwnerType)
	assert.Equal(t, int64(1), group.OwnerID)
	assert.Equal(t, "active", group.Status)
	assert.Equal(t, int64(0), group.MemberCount)

	// Duplicate name -> 409.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups", "1", `{"name":"运维组"}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_GROUP_CONFLICT", decodeErrorCode(t, w))

	// Missing name -> 400.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups", "1", `{"name":"  "}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Settings with secret -> 400 BOT_GROUP_SENSITIVE.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups", "1", `{"name":"bad","settings":{"api_key":"sk-x"}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BOT_GROUP_SENSITIVE", decodeErrorCode(t, w))

	// List personal scope sees it.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, group.ID, list[0].ID)

	// Owner 2 explicit foreign ?owner= -> 403.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups?owner=user:1", "2", "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Owner 2 implicit /:id access is concealed as 404.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID), "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "BOT_GROUP_NOT_FOUND", decodeErrorCode(t, w))
	w = groupReq(t, r, http.MethodPatch, "/api/bot-groups/"+itoa(group.ID), "2", `{"name":"hijack"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodDelete, "/api/bot-groups/"+itoa(group.ID), "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/members", "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/messages", "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Update by owner 1.
	w = groupReq(t, r, http.MethodPatch, "/api/bot-groups/"+itoa(group.ID), "1",
		`{"description":"updated","status":"archived"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.Equal(t, "updated", updated.Description)
	assert.Equal(t, "archived", updated.Status)

	// Owner 1 delete -> 204, then 404.
	w = groupReq(t, r, http.MethodDelete, "/api/bot-groups/"+itoa(group.ID), "1", "")
	require.Equal(t, http.StatusNoContent, w.Code)
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID), "1", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestBotGroupHandler_MembersAndOrgScope(t *testing.T) {
	r, db, _, _ := setupBotGroupRouter(t)

	// Create group as user 1.
	w := groupReq(t, r, http.MethodPost, "/api/bot-groups", "1", `{"name":"g1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var group api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &group))

	// Add same-owner bot -> 201 with enriched bot info.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":1}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var member api.BotGroupMemberResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &member))
	assert.Equal(t, int64(1), member.BotID)
	assert.Equal(t, "bot-u1-a", member.BotName)
	assert.Equal(t, "member", member.Role)
	assert.True(t, member.Enabled)
	assert.Equal(t, "user", member.OwnerType)

	// Duplicate -> 409.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":1}`)
	assert.Equal(t, http.StatusConflict, w.Code)

	// Cross-owner bot -> 403 and audited.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":3}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_GROUP_OWNER_MISMATCH", decodeErrorCode(t, w))
	var denied int
	require.NoError(t, db.QueryRow(
		`SELECT COUNT(*) FROM bot_group_audit_events WHERE group_id = ? AND event_type = 'bot_group.member_add_denied' AND outcome = 'denied'`,
		group.ID).Scan(&denied))
	assert.Equal(t, 1, denied)

	// Nonexistent bot -> 404; archived bot -> 400.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":999}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":6}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Add second bot; list members shows count.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":2,"role":"moderator"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID), "1", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &group))
	assert.Equal(t, int64(2), group.MemberCount)

	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", "")
	require.Equal(t, http.StatusOK, w.Code)
	var members []api.BotGroupMemberResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &members))
	require.Len(t, members, 2)

	// Remove member -> 204, then 404.
	w = groupReq(t, r, http.MethodDelete, "/api/bot-groups/"+itoa(group.ID)+"/members/2", "1", "")
	require.Equal(t, http.StatusNoContent, w.Code)
	w = groupReq(t, r, http.MethodDelete, "/api/bot-groups/"+itoa(group.ID)+"/members/2", "1", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Org-scoped group: user 1 (org owner) creates with owner spec.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups", "1",
		`{"name":"org-team","owner":{"type":"org","id":10}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var orgGroup api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &orgGroup))
	assert.Equal(t, "org", orgGroup.OwnerType)
	assert.Equal(t, int64(10), orgGroup.OwnerID)

	// Org member user 2 can read it without repeating ?owner=.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(orgGroup.ID), "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Org group accepts org bot, rejects user-owned bot.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(orgGroup.ID)+"/members", "1", `{"bot_id":4}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(orgGroup.ID)+"/members", "1", `{"bot_id":1}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Non-member user 3 gets 404 implicitly and 403 with explicit owner.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(orgGroup.ID), "3", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups?owner=org:10", "3", "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	// scope=all lists personal + org groups for user 1.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups?scope=all", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var all []api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	ids := []int64{}
	for _, g := range all {
		ids = append(ids, g.ID)
	}
	assert.ElementsMatch(t, []int64{group.ID, orgGroup.ID}, ids)
}

func TestBotGroupHandler_MessagesHistory(t *testing.T) {
	r, db, q, _ := setupBotGroupRouter(t)
	authz := service.NewAuthz(q, db)
	svc := service.NewBotGroupService(q, db, authz)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 1}

	group, err := svc.CreateBotGroup(ctx, service.CreateBotGroupInput{Owner: owner, Name: "history"})
	require.NoError(t, err)
	_, err = svc.AddBotGroupMember(ctx, owner, group.ID, service.AddBotGroupMemberInput{BotID: 1})
	require.NoError(t, err)
	_, err = svc.AddBotGroupMember(ctx, owner, group.ID, service.AddBotGroupMemberInput{BotID: 2})
	require.NoError(t, err)

	bot1, bot2 := int64(1), int64(2)
	m1, _, err := svc.PostBotGroupMessage(ctx, service.BotGroupMessageInput{
		Owner: owner, GroupID: group.ID, SenderType: "bot", SenderBotID: &bot1,
		Content: "broadcast message", Metadata: `{"topic":"ops"}`,
	})
	require.NoError(t, err)
	m2, _, err := svc.PostBotGroupMessage(ctx, service.BotGroupMessageInput{
		Owner: owner, GroupID: group.ID, SenderType: "bot", SenderBotID: &bot1,
		ToBotID: &bot2, Content: "direct message", Kind: "delegate",
	})
	require.NoError(t, err)

	// Default list returns newest first with sender/target bot names.
	w := groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/messages", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var msgs []api.BotGroupMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &msgs))
	require.Len(t, msgs, 2)
	assert.Equal(t, m2.ID, msgs[0].ID)
	assert.Equal(t, "direct message", msgs[0].Content)
	assert.Equal(t, "bot", msgs[0].SenderType)
	require.NotNil(t, msgs[0].SenderBotID)
	assert.Equal(t, int64(1), *msgs[0].SenderBotID)
	assert.Equal(t, "bot-u1-a", msgs[0].SenderBotName)
	require.NotNil(t, msgs[0].ToBotID)
	assert.Equal(t, int64(2), *msgs[0].ToBotID)
	assert.Equal(t, "bot-u1-b", msgs[0].ToBotName)
	assert.Equal(t, "delegate", msgs[0].Kind)
	assert.Equal(t, m1.ID, msgs[1].ID)
	assert.Nil(t, msgs[1].ToBotID)
	assert.Equal(t, "", msgs[1].ToBotName)

	// Cursor pagination: limit=1 then before_id.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/messages?limit=1", "1", "")
	require.Equal(t, http.StatusOK, w.Code)
	var page []api.BotGroupMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page, 1)
	assert.Equal(t, m2.ID, page[0].ID)

	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/messages?limit=1&before_id="+itoa(m2.ID), "1", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page, 1)
	assert.Equal(t, m1.ID, page[0].ID)

	// Invalid query params -> 400.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/messages?limit=0", "1", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/messages?before_id=x", "1", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Cross-owner read denied.
	w = groupReq(t, r, http.MethodGet, "/api/bot-groups/"+itoa(group.ID)+"/messages", "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Delete group cascades messages + members.
	w = groupReq(t, r, http.MethodDelete, "/api/bot-groups/"+itoa(group.ID), "1", "")
	require.Equal(t, http.StatusNoContent, w.Code)
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM bot_group_messages WHERE group_id = ?`, group.ID).Scan(&n))
	assert.Equal(t, 0, n)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM bot_group_members WHERE group_id = ?`, group.ID).Scan(&n))
	assert.Equal(t, 0, n)
}

type apiDeliverCall struct {
	workspaceID int64
	workDir     string
	content     string
	attachments string
}

type apiRecordingDeliverer struct {
	mu    sync.Mutex
	calls []apiDeliverCall
	err   error
}

func (d *apiRecordingDeliverer) Deliver(_ context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return false, 0, d.err
	}
	d.calls = append(d.calls, apiDeliverCall{
		workspaceID: workspaceID, workDir: workDir, content: content, attachments: attachments,
	})
	return true, 0, nil
}

func (d *apiRecordingDeliverer) snapshot() []apiDeliverCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]apiDeliverCall, len(d.calls))
	copy(out, d.calls)
	return out
}

func TestBotGroupHandler_PostMessage(t *testing.T) {
	r, db, _, svc := setupBotGroupRouter(t)
	deliverer := &apiRecordingDeliverer{}
	svc.SetMessageDeliverer(deliverer)

	w := groupReq(t, r, http.MethodPost, "/api/bot-groups", "1", `{"name":"owner-send","settings":{"sender_target_cooldown_seconds":0}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var group api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &group))
	messagesPath := "/api/bot-groups/" + itoa(group.ID) + "/messages"

	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":1}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":2}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Empty / whitespace-only content rejected.
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"   "}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BAD_REQUEST", decodeErrorCode(t, w))

	// Over-length content rejected.
	longContent, err := json.Marshal(map[string]any{"content": strings.Repeat("a", 32*1024+1)})
	require.NoError(t, err)
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", string(longContent))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BAD_REQUEST", decodeErrorCode(t, w))

	// Broadcast with spoofed sender fields: sender_type is forced to user and
	// no Bot is woken.
	w = groupReq(t, r, http.MethodPost, messagesPath, "1",
		`{"content":"owner broadcast","sender_type":"bot","sender_bot_id":1,"sender_user_id":99}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var broadcast api.BotGroupPostMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &broadcast))
	assert.Equal(t, "user", broadcast.SenderType)
	assert.Nil(t, broadcast.SenderBotID)
	require.NotNil(t, broadcast.SenderUserID)
	assert.Equal(t, int64(1), *broadcast.SenderUserID)
	assert.Nil(t, broadcast.ToBotID)
	assert.True(t, broadcast.Broadcast)
	assert.Empty(t, broadcast.ToBotIDs)
	assert.Empty(t, broadcast.Deliveries)
	assert.Empty(t, deliverer.snapshot(), "broadcast must not wake any Bot")

	var persistedSenderType string
	var persistedSenderBotID sql.NullInt64
	require.NoError(t, db.QueryRow(
		`SELECT sender_type, sender_bot_id FROM bot_group_messages WHERE id = ?`, broadcast.ID,
	).Scan(&persistedSenderType, &persistedSenderBotID))
	assert.Equal(t, "user", persistedSenderType)
	assert.False(t, persistedSenderBotID.Valid)

	// Explicit to_bot_id wakes and delivers to that Bot.
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"owner to bot 1","to_bot_id":1}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var targeted api.BotGroupPostMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &targeted))
	assert.Equal(t, "user", targeted.SenderType)
	require.NotNil(t, targeted.ToBotID)
	assert.Equal(t, int64(1), *targeted.ToBotID)
	assert.Equal(t, "bot-u1-a", targeted.ToBotName)
	assert.False(t, targeted.Broadcast)
	assert.Equal(t, []int64{1}, targeted.ToBotIDs)
	require.Len(t, targeted.Deliveries, 1)
	assert.Equal(t, int64(1), targeted.Deliveries[0].BotID)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, targeted.Deliveries[0].Status)
	assert.Equal(t, int64(101), targeted.Deliveries[0].WorkspaceID)
	calls := deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, int64(101), calls[0].workspaceID)
	assert.Contains(t, calls[0].content, "owner to bot 1")
	assert.Contains(t, calls[0].content, "Owner #1")

	// Mentions without to_bot_id wakes the mentioned member Bot.
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"owner mentions bot 2","mentions":[2]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var mentioned api.BotGroupPostMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mentioned))
	require.NotNil(t, mentioned.ToBotID)
	assert.Equal(t, int64(2), *mentioned.ToBotID)
	require.Len(t, mentioned.Deliveries, 1)
	assert.Equal(t, int64(2), mentioned.Deliveries[0].BotID)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, mentioned.Deliveries[0].Status)
	assert.Len(t, deliverer.snapshot(), 2)

	// Target must be an active member of the group.
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"outsider","to_bot_id":7}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_GROUP_MEMBER_REQUIRED", decodeErrorCode(t, w))
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"cross owner bot","to_bot_id":3}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_GROUP_MEMBER_REQUIRED", decodeErrorCode(t, w))
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"bad target","to_bot_id":0}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Cross-owner access rejected: implicit 404, explicit owner 403.
	w = groupReq(t, r, http.MethodPost, messagesPath, "2", `{"content":"hijack"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodPost, messagesPath+"?owner=user:1", "2", `{"content":"hijack"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Len(t, deliverer.snapshot(), 2)

	// Posted user message appears in the history listing.
	w = groupReq(t, r, http.MethodGet, messagesPath, "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var history []api.BotGroupMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &history))
	require.Len(t, history, 3)
	assert.Equal(t, "owner mentions bot 2", history[0].Content)
	assert.Equal(t, "user", history[0].SenderType)
}

func TestBotHandler_ListGroupsForBot(t *testing.T) {
	r, _, _, _ := setupBotGroupRouter(t)

	// User 1 creates two groups and adds bots.
	createGroup := func(uid, body string) api.BotGroupResponse {
		w := groupReq(t, r, http.MethodPost, "/api/bot-groups", uid, body)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var g api.BotGroupResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &g))
		return g
	}
	g1 := createGroup("1", `{"name":"g1"}`)
	g2 := createGroup("1", `{"name":"g2"}`)
	addMember := func(uid string, groupID, botID int64) {
		w := groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(groupID)+"/members", uid,
			`{"bot_id":`+itoa(botID)+`}`)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}
	addMember("1", g1.ID, 1)
	addMember("1", g1.ID, 2)
	addMember("1", g2.ID, 1)

	// Bot 1 is in both groups, newest first, with member counts and the same
	// fields as GET /api/bot-groups.
	w := groupReq(t, r, http.MethodGet, "/api/bots/1/groups", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var groups []api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &groups))
	require.Len(t, groups, 2)
	assert.Equal(t, g2.ID, groups[0].ID)
	assert.Equal(t, g1.ID, groups[1].ID)
	assert.Equal(t, int64(1), groups[0].MemberCount)
	assert.Equal(t, int64(2), groups[1].MemberCount)
	assert.Equal(t, "g1", groups[1].Name)
	assert.Equal(t, "user", groups[1].OwnerType)
	assert.Equal(t, int64(1), groups[1].OwnerID)
	assert.Equal(t, "active", groups[1].Status)
	assert.NotNil(t, groups[1].Settings)

	// Bot with no groups returns an empty JSON array, not null.
	w = groupReq(t, r, http.MethodGet, "/api/bots/7/groups", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "[]", strings.TrimSpace(w.Body.String()))

	// Cross-owner implicit access is concealed as 404; explicit owner is 403.
	w = groupReq(t, r, http.MethodGet, "/api/bots/1/groups", "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "BOT_NOT_FOUND", decodeErrorCode(t, w))
	w = groupReq(t, r, http.MethodGet, "/api/bots/1/groups?owner=user:1", "2", "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Foreign or missing Bot -> 404; malformed id -> 400.
	w = groupReq(t, r, http.MethodGet, "/api/bots/3/groups", "1", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "BOT_NOT_FOUND", decodeErrorCode(t, w))
	w = groupReq(t, r, http.MethodGet, "/api/bots/9999/groups", "1", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "BOT_NOT_FOUND", decodeErrorCode(t, w))
	w = groupReq(t, r, http.MethodGet, "/api/bots/abc/groups", "1", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Org owner: user 2 is a member of org 10 and can read its Bot's groups;
	// user 3 is not a member and is denied.
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups", "1",
		`{"owner":{"type":"org","id":10},"name":"org-g"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var orgGroup api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &orgGroup))
	addMember("1", orgGroup.ID, 4)

	w = groupReq(t, r, http.MethodGet, "/api/bots/4/groups", "2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var orgGroups []api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &orgGroups))
	require.Len(t, orgGroups, 1)
	assert.Equal(t, orgGroup.ID, orgGroups[0].ID)
	assert.Equal(t, "org", orgGroups[0].OwnerType)
	assert.Equal(t, int64(10), orgGroups[0].OwnerID)
	assert.Equal(t, int64(1), orgGroups[0].MemberCount)

	w = groupReq(t, r, http.MethodGet, "/api/bots/4/groups", "3", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodGet, "/api/bots/4/groups?owner=org:10", "3", "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Removing membership drops the group from the listing.
	w = groupReq(t, r, http.MethodDelete, "/api/bot-groups/"+itoa(g1.ID)+"/members/1", "1", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = groupReq(t, r, http.MethodGet, "/api/bots/1/groups", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	groups = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &groups))
	require.Len(t, groups, 1)
	assert.Equal(t, g2.ID, groups[0].ID)

	// Deleting a group drops it from the listing too.
	w = groupReq(t, r, http.MethodDelete, "/api/bot-groups/"+itoa(g2.ID), "1", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = groupReq(t, r, http.MethodGet, "/api/bots/1/groups", "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "[]", strings.TrimSpace(w.Body.String()))
}
