package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupIMBotOwnerActorRouter(t *testing.T) (*gin.Engine, *store.Queries, *service.IMBotService) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := openMCPPermTestDB(t)
	db.SetMaxOpenConns(1)
	q := store.New(db)

	// user 1 owns org 50; user 2 is a plain org member.
	mustExec(t, db, `INSERT INTO users (id, username, password_hash, role) VALUES (1,'u1','x','member')`)
	mustExec(t, db, `INSERT INTO users (id, username, password_hash, role) VALUES (2,'u2','x','member')`)
	mustExec(t, db, `INSERT INTO organizations (id, slug, name, created_by) VALUES (50,'org50','Org 50',1)`)
	mustExec(t, db, `INSERT INTO org_members (org_id, user_id, role) VALUES (50,1,'owner')`)
	mustExec(t, db, `INSERT INTO org_members (org_id, user_id, role) VALUES (50,2,'member')`)

	kr, err := crypto.LoadOrCreate(t.TempDir() + "/kr")
	require.NoError(t, err)
	adapters := map[imbot.ChannelType]imbot.ChannelAdapter{imbot.ChannelLark: &imbotMCPStubAdapter{}}
	authz := service.NewAuthz(q, db)
	svc := service.NewIMBotService(q, db, kr, authz, adapters)
	botSvc := service.NewBotService(q, db, authz)

	imHandler := api.NewIMBotHandler(svc, authz, db)
	botHandler := api.NewBotHandler(botSvc, authz)
	botHandler.DB = db

	r := gin.New()
	g := r.Group("/api")
	g.Use(func(c *gin.Context) {
		if uid := c.GetHeader("X-Test-Uid"); uid != "" {
			if n, err := strconv.ParseInt(uid, 10, 64); err == nil {
				c.Set("auth_user_id", n)
			}
		}
		c.Next()
	})
	g.POST("/imbot/channels", imHandler.CreateOwnerChannel)
	g.POST("/bots/:id/im/bindings", botHandler.CreateBinding)
	return r, q, svc
}

func imbotOwnerActorReq(t *testing.T, r *gin.Engine, method, path, uid, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Uid", uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestCreateOwnerChannel_PropagatesOwnerActorID is the regression for the bug
// where POST /api/imbot/channels parsed owner_actor_id into createChannelBody
// but dropped it before calling service.CreateChannel. It covers both personal
// and team/org owners and verifies the fail-closed allowlist admits the Owner
// actor inherited by a Bot chat binding.
func TestCreateOwnerChannel_PropagatesOwnerActorID(t *testing.T) {
	r, q, _ := setupIMBotOwnerActorRouter(t)
	ctx := context.Background()

	cases := []struct {
		name       string
		uid        string
		ownerQuery string
		ownerType  string
		ownerID    int64
		appID      string
		ownerActor string
	}{
		{
			name:       "personal owner",
			uid:        "1",
			ownerType:  "user",
			ownerID:    1,
			appID:      "cli_personal_owner_actor",
			ownerActor: "ou_owner_personal",
		},
		{
			name:       "org owner",
			uid:        "1",
			ownerQuery: "?owner=org:50",
			ownerType:  "org",
			ownerID:    50,
			appID:      "cli_org_owner_actor",
			ownerActor: "ou_owner_org50",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"channel_type":"lark","name":"` + tc.name + `-ch",` +
				`"credential":{"app_id":"` + tc.appID + `","app_secret":"secret"},` +
				`"owner_actor_id":"` + tc.ownerActor + `"}`
			w := imbotOwnerActorReq(t, r, http.MethodPost, "/api/imbot/channels"+tc.ownerQuery, tc.uid, body)
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var ch service.IMBotChannelDTO
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ch))
			assert.Equal(t, tc.ownerType, ch.OwnerType)
			assert.Equal(t, tc.ownerID, ch.OwnerID)

			row, err := q.GetIMBotChannel(ctx, ch.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.ownerActor, row.OwnerActorID,
				"POST /api/imbot/channels must persist owner_actor_id")

			bot, err := q.CreateBot(ctx, store.CreateBotParams{
				OwnerType: tc.ownerType, OwnerID: tc.ownerID,
				Name: tc.name + "-bot", Status: "active", Settings: "{}",
			})
			require.NoError(t, err)

			bindingBody := `{"channel_id":` + itoa(ch.ID) + `,"external_chat_id":"oc_` + tc.appID + `",` +
				`"purpose":"task","trigger_mode":"mention","allowlist":[]}`
			w = imbotOwnerActorReq(t, r, http.MethodPost,
				"/api/bots/"+itoa(bot.ID)+"/im/bindings"+tc.ownerQuery, tc.uid, bindingBody)
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var binding api.BotChatBindingResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &binding))
			assert.Equal(t, tc.ownerActor, binding.OwnerActorID,
				"binding must inherit owner_actor_id from the channel")

			bindingRow, err := q.GetBotChatBinding(ctx, binding.ID)
			require.NoError(t, err)
			assert.True(t, service.BotChatBindingAllowsActor(bindingRow, tc.ownerActor),
				"Owner actor must be admitted even with an empty allowlist")
			assert.False(t, service.BotChatBindingAllowsActor(bindingRow, "ou_stranger"),
				"non-owner actor must be denied with an empty allowlist")
		})
	}

	// A blank owner_actor_id keeps the legacy no-actor behaviour.
	w := imbotOwnerActorReq(t, r, http.MethodPost, "/api/imbot/channels", "1",
		`{"channel_type":"lark","name":"no-actor","credential":{"app_id":"cli_no_actor","app_secret":"secret"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var ch service.IMBotChannelDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ch))
	row, err := q.GetIMBotChannel(ctx, ch.ID)
	require.NoError(t, err)
	assert.Empty(t, row.OwnerActorID)
}
