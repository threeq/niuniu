package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

type securityEnv struct {
	db       *sql.DB
	q        *store.Queries
	authz    *service.Authz
	router   *gin.Engine
	botSvc   *service.BotService
	orgNode  store.Node
	privNode store.Node
	orgBot   store.Bot
	privBot  store.Bot
	orgTask  store.Session
	privTask store.Session
}

func setupSecurityEnv(t *testing.T) *securityEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO users (id, username, password_hash, role) VALUES (1,'admin','x','admin')`,
		`INSERT INTO users (id, username, password_hash, role) VALUES (2,'member','x','member')`,
		`INSERT INTO users (id, username, password_hash, role) VALUES (3,'outsider','x','member')`,
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (10,'org-a','Org A',1)`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,1,'admin')`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,2,'member')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	authz := service.NewAuthz(q, db)
	orgProject, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "org-proj", OwnerType: "org", OwnerID: 10})
	if err != nil {
		t.Fatal(err)
	}
	privProject, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "priv-proj", OwnerType: "user", OwnerID: 1})
	if err != nil {
		t.Fatal(err)
	}
	orgBot, err := q.CreateBot(ctx, store.CreateBotParams{OwnerType: "org", OwnerID: 10, Name: "org-bot", Status: "active", Settings: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	privBot, err := q.CreateBot(ctx, store.CreateBotParams{OwnerType: "user", OwnerID: 1, Name: "a-private-bot", Status: "active", Settings: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	newSession := func(ownerType string, ownerID int64, projectID, botID int64, title string) store.Session {
		s, serr := q.CreateSession(ctx, store.CreateSessionParams{
			OwnerType: ownerType, OwnerID: ownerID, Kind: "agent",
			ProjectID: sql.NullInt64{Int64: projectID, Valid: true},
			BotID:     sql.NullInt64{Int64: botID, Valid: true},
			Title:     title, Status: "running", Path: "/tmp/" + title, CliType: "claude",
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return s
	}
	orgTask := newSession("org", 10, orgProject.ID, orgBot.ID, "org-task")
	privTask := newSession("user", 1, privProject.ID, privBot.ID, "a-private-task")

	now := time.Now().UTC()
	makeNode := func(ownerType string, ownerID int64, name string) store.Node {
		n, nerr := q.CreateNode(ctx, store.CreateNodeParams{
			OwnerType: ownerType, OwnerID: ownerID, Name: name, Kind: "paired", Status: "pending",
			Capabilities: `{"clis":[{"name":"claude","available":true}],"toolchains":["git"]}`,
		})
		if nerr != nil {
			t.Fatal(nerr)
		}
		if _, err := q.CompleteNodePairing(ctx, n.ID, "hash-"+name, now); err != nil {
			t.Fatal(err)
		}
		if err := q.UpdateNodeOnline(ctx, n.ID, "1.0", "darwin", "arm64", `{"clis":[{"name":"claude","available":true}],"toolchains":["git"]}`, now); err != nil {
			t.Fatal(err)
		}
		return n
	}
	orgNode := makeNode("org", 10, "org-worker")
	privNode := makeNode("user", 1, "a-node")
	// Assign org task to org node and (maliciously) the personal task to the org
	// node too, to prove workload/inventory filtering uses owner + authz rather
	// than blindly listing node_id rows.
	if err := q.SetSessionNodeID(ctx, orgTask.ID, orgNode.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.SetSessionNodeID(ctx, privTask.ID, orgNode.ID); err != nil {
		t.Fatal(err)
	}
	// Assign both bots to the org node too (personal bot is intentionally
	// mis-assigned) to prove workload/inventory do not leak cross-owner rows.
	if err := q.SetBotNodeID(ctx, orgBot.ID, orgNode.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.SetBotNodeID(ctx, privBot.ID, orgNode.ID); err != nil {
		t.Fatal(err)
	}
	inv := node.Inventory{
		GeneratedAt: now, Source: "local_db", BotCount: 3, TaskCount: 3,
		Bots: []node.InventoryBot{
			{ID: orgBot.ID, Name: orgBot.Name, Status: "active"},
			{ID: privBot.ID, Name: privBot.Name, Status: "active"},
			{ID: 99999, Name: "ghost", Status: "active"},
		},
		Tasks: []node.InventoryTask{
			{ID: orgTask.ID, Title: orgTask.Title, Status: "running", Kind: "agent", BotID: orgBot.ID},
			{ID: privTask.ID, Title: privTask.Title, Status: "running", Kind: "agent", BotID: privBot.ID},
			{ID: 88888, Title: "ghost-task", Status: "running", Kind: "agent"},
		},
	}
	invRaw, _ := json.Marshal(inv)
	if err := q.SaveNodeInventory(ctx, orgNode.ID, string(invRaw), now); err != nil {
		t.Fatal(err)
	}

	botSvc := service.NewBotService(q, db, authz)
	nodeSvc := service.NewNodeService(q, store.Wrap(db))
	nodeSvc.SetRateLimits(0, 0, 0)
	nodeHandler := api.NewNodeHandler(nodeSvc, authz)
	nodeHandler.DB = db
	nodeHandler.Bots = botSvc
	botHandler := api.NewBotHandler(botSvc, authz)
	botHandler.DB = db

	dataDir := t.TempDir()
	wsSvc := service.NewSessionService(q, db, &config.WorkspaceConfig{BaseDir: filepath.Join(dataDir, "workspaces")}, dataDir, nil, authz)
	proxy := agentproxy.NewAgentProxy(q, &config.Config{DataDir: dataDir})
	agentHandler := api.NewAgentProxyHandler(proxy, wsSvc)
	agentHandler.Authz = authz

	r := gin.New()
	auth := func(c *gin.Context) {
		if v := c.GetHeader("X-Test-Uid"); v != "" {
			var uid int64
			fmt.Sscanf(v, "%d", &uid)
			c.Set("auth_user_id", uid)
		}
		c.Next()
	}
	r.Use(auth)
	r.GET("/api/bots", botHandler.List)
	r.GET("/api/bots/:id", botHandler.Get)
	r.GET("/api/bots/:id/sessions/:sessionId/messages", botHandler.ListTaskMessages)
	r.GET("/api/nodes", nodeHandler.List)
	r.POST("/api/nodes/pairing/claim", nodeHandler.ClaimPairing)
	r.GET("/api/nodes/:id", nodeHandler.Get)
	r.GET("/api/nodes/:id/work", nodeHandler.Workload)
	r.DELETE("/api/nodes/:id", nodeHandler.Remove)
	r.GET("/api/workspaces/:id/messages", agentHandler.ListMessages)
	r.POST("/api/workspaces/:id/messages", agentHandler.SendMessage)
	r.GET("/api/workspaces/:id/session", agentHandler.GetSession)
	r.DELETE("/api/workspaces/:id/session", agentHandler.StopSession)
	r.POST("/api/workspaces/:id/session/clear", agentHandler.ClearSession)
	r.GET("/ws/sse", agentHandler.SSE)

	return &securityEnv{
		db: db, q: q, authz: authz, router: r, botSvc: botSvc,
		orgNode: orgNode, privNode: privNode, orgBot: orgBot, privBot: privBot,
		orgTask: orgTask, privTask: privTask,
	}
}

func secReq(t *testing.T, r *gin.Engine, method, path, uid, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if uid != "" {
		req.Header.Set("X-Test-Uid", uid)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestNodeSecurity_PrivateBotAndTaskHiddenFromOtherUsers(t *testing.T) {
	e := setupSecurityEnv(t)

	// Member B (also in org 10) cannot see or operate A's private personal Bot/task.
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/bots/%d", e.privBot.ID), "2", ""); w.Code != http.StatusNotFound && w.Code != http.StatusForbidden {
		t.Fatalf("member B GET private bot = %d body=%s", w.Code, w.Body.String())
	}
	// Same Owner (client as user 1) can read it.
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/bots/%d", e.privBot.ID), "1", ""); w.Code != http.StatusOK {
		t.Fatalf("owner GET private bot = %d body=%s", w.Code, w.Body.String())
	}
	// B's accessible Bot list (scope=all) includes org Bot but not A's private Bot.
	w := secReq(t, e.router, "GET", "/api/bots?scope=all", "2", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list bots = %d body=%s", w.Code, w.Body.String())
	}
	var bots []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &bots); err != nil {
		t.Fatal(err)
	}
	var sawPrivate, sawOrg bool
	for _, b := range bots {
		id := int64(b["id"].(float64))
		if id == e.privBot.ID {
			sawPrivate = true
		}
		if id == e.orgBot.ID {
			sawOrg = true
		}
	}
	if sawPrivate {
		t.Fatal("member B must not see A's private personal Bot in accessible list")
	}
	if !sawOrg {
		t.Fatal("org member B should see the shared org Bot")
	}

	// Private task messages/actions denied to B, allowed to owner A.
	msgPath := fmt.Sprintf("/api/workspaces/%d/messages", e.privTask.ID)
	if w := secReq(t, e.router, "GET", msgPath, "2", ""); w.Code != http.StatusForbidden {
		t.Fatalf("B GET private task messages = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "POST", msgPath, "2", `{"content":"steal"}`); w.Code != http.StatusForbidden {
		t.Fatalf("B POST private task message = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/workspaces/%d/session", e.privTask.ID), "2", ""); w.Code != http.StatusForbidden {
		t.Fatalf("B GET private task session = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "DELETE", fmt.Sprintf("/api/workspaces/%d/session", e.privTask.ID), "2", ""); w.Code != http.StatusForbidden {
		t.Fatalf("B DELETE private task session = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "POST", fmt.Sprintf("/api/workspaces/%d/session/clear", e.privTask.ID), "2", ""); w.Code != http.StatusForbidden {
		t.Fatalf("B POST clear private task = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "GET", msgPath, "1", ""); w.Code != http.StatusOK {
		t.Fatalf("owner A GET private task messages = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/workspaces/%d/session", e.privTask.ID), "1", ""); w.Code != http.StatusOK {
		t.Fatalf("owner A GET private task session = %d body=%s", w.Code, w.Body.String())
	}
	// Private task Bot task messages API also concealed.
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/bots/%d/sessions/%d/messages", e.privBot.ID, e.privTask.ID), "2", ""); w.Code != http.StatusNotFound && w.Code != http.StatusForbidden {
		t.Fatalf("B GET private task message list = %d body=%s", w.Code, w.Body.String())
	}
	// SSE subscribe to the private workspace is filtered (returns forbidden, no stream).
	w = secReq(t, e.router, "GET", fmt.Sprintf("/ws/sse?windowId=b&workspaces=%d", e.privTask.ID), "2", "")
	if !strings.Contains(w.Body.String(), "forbidden") {
		t.Fatalf("B SSE private workspace not filtered: status=%d body=%s", w.Code, w.Body.String())
	}

	// Org member B may read org task messages; outsider C may not.
	orgMsg := fmt.Sprintf("/api/workspaces/%d/messages", e.orgTask.ID)
	if w := secReq(t, e.router, "GET", orgMsg, "2", ""); w.Code != http.StatusOK {
		t.Fatalf("member B GET org task messages = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "GET", orgMsg, "3", ""); w.Code != http.StatusForbidden {
		t.Fatalf("outsider C GET org task messages = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/ws/sse?windowId=c&workspaces=%d", e.orgTask.ID), "3", ""); !strings.Contains(w.Body.String(), "forbidden") {
		t.Fatalf("outsider C SSE org workspace not filtered: body=%s", w.Body.String())
	}
	// Authorized org member B can subscribe to the org workspace stream (it
	// opens without a forbidden control frame).
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", fmt.Sprintf("/ws/sse?windowId=b2&workspaces=%d", e.orgTask.ID), nil).WithContext(ctx)
	req.Header.Set("X-Test-Uid", "2")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		e.router.ServeHTTP(rec, req)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("authorized SSE handler did not exit after context cancel")
	}
	if strings.Contains(rec.Body.String(), "forbidden") {
		t.Fatalf("authorized org member SSE stream was forbidden: %s", rec.Body.String())
	}
}

func TestNodeSecurity_NodeInventoryAndWorkloadFilteredByCallerPermission(t *testing.T) {
	e := setupSecurityEnv(t)

	// Org member B lists org nodes with owner=org:10: inventory is filtered to
	// control-plane records owned by the org and assigned to the node.
	w := secReq(t, e.router, "GET", "/api/nodes?owner=org:10", "2", "")
	if w.Code != http.StatusOK {
		t.Fatalf("member B list org nodes = %d body=%s", w.Code, w.Body.String())
	}
	var nodes []api.NodeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &nodes); err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].ID != e.orgNode.ID {
		t.Fatalf("unexpected nodes for member B: %+v", nodes)
	}
	var inv node.Inventory
	if err := json.Unmarshal(nodes[0].Inventory, &inv); err != nil {
		t.Fatal(err)
	}
	if inv.BotCount != 1 || len(inv.Bots) != 1 || inv.Bots[0].ID != e.orgBot.ID {
		t.Fatalf("inventory bots not filtered: %+v", inv.Bots)
	}
	if inv.TaskCount != 1 || len(inv.Tasks) != 1 || inv.Tasks[0].ID != e.orgTask.ID {
		t.Fatalf("inventory tasks not filtered (personal/ghost task leaked?): %+v", inv.Tasks)
	}

	// Get node detail also filtered.
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/nodes/%d?owner=org:10", e.orgNode.ID), "2", ""); w.Code != http.StatusOK {
		t.Fatalf("member B get org node = %d body=%s", w.Code, w.Body.String())
	}
	// Outsider C cannot read org node inventory.
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/nodes/%d?owner=org:10", e.orgNode.ID), "3", ""); w.Code != http.StatusForbidden {
		t.Fatalf("outsider C get org node = %d body=%s", w.Code, w.Body.String())
	}

	// Workload lists only org-scoped records; the personal task assigned to the
	// same node row must not be exposed.
	w = secReq(t, e.router, "GET", fmt.Sprintf("/api/nodes/%d/work?owner=org:10", e.orgNode.ID), "2", "")
	if w.Code != http.StatusOK {
		t.Fatalf("member B node workload = %d body=%s", w.Code, w.Body.String())
	}
	var wl api.NodeWorkloadResponse
	if err := json.Unmarshal(w.Body.Bytes(), &wl); err != nil {
		t.Fatal(err)
	}
	if len(wl.Bots) != 1 || wl.Bots[0].ID != e.orgBot.ID {
		t.Fatalf("workload bots leaked: %+v", wl.Bots)
	}
	for _, s := range wl.Sessions {
		if s.SessionID == e.privTask.ID {
			t.Fatalf("workload leaked personal task to org member: %+v", wl.Sessions)
		}
	}
	if len(wl.Sessions) != 1 || wl.Sessions[0].SessionID != e.orgTask.ID {
		t.Fatalf("workload sessions unexpected: %+v", wl.Sessions)
	}
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/nodes/%d/work?owner=org:10", e.orgNode.ID), "3", ""); w.Code != http.StatusForbidden {
		t.Fatalf("outsider C node workload = %d body=%s", w.Code, w.Body.String())
	}

	// Personal node is only visible to its owner.
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/nodes/%d", e.privNode.ID), "2", ""); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Fatalf("member B get A personal node = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "GET", fmt.Sprintf("/api/nodes/%d", e.privNode.ID), "1", ""); w.Code != http.StatusOK {
		t.Fatalf("owner A get personal node = %d body=%s", w.Code, w.Body.String())
	}
}

func TestNodeSecurity_NodeManagementRequiresOwnerOrOrgAdmin(t *testing.T) {
	e := setupSecurityEnv(t)

	// Plain org member B cannot manage org worker nodes (remove / claim pairing).
	if w := secReq(t, e.router, "DELETE", fmt.Sprintf("/api/nodes/%d?owner=org:10", e.orgNode.ID), "2", ""); w.Code != http.StatusForbidden {
		t.Fatalf("member B remove org node = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "POST", "/api/nodes/pairing/claim?owner=org:10", "2", `{"pairing_id":"x","code":"123456"}`); w.Code != http.StatusForbidden {
		t.Fatalf("member B claim org node pairing = %d body=%s", w.Code, w.Body.String())
	}
	// Outsider cannot manage either.
	if w := secReq(t, e.router, "DELETE", fmt.Sprintf("/api/nodes/%d?owner=org:10", e.orgNode.ID), "3", ""); w.Code != http.StatusForbidden {
		t.Fatalf("outsider C remove org node = %d body=%s", w.Code, w.Body.String())
	}
	// Org admin A can remove the org node.
	if w := secReq(t, e.router, "DELETE", fmt.Sprintf("/api/nodes/%d?owner=org:10", e.orgNode.ID), "1", ""); w.Code != http.StatusOK {
		t.Fatalf("admin A remove org node = %d body=%s", w.Code, w.Body.String())
	}
	// Personal node management: only its owner (A) may remove it; B denied.
	if w := secReq(t, e.router, "DELETE", fmt.Sprintf("/api/nodes/%d?owner=user:1", e.privNode.ID), "2", ""); w.Code != http.StatusForbidden {
		t.Fatalf("member B remove A personal node = %d body=%s", w.Code, w.Body.String())
	}
	if w := secReq(t, e.router, "DELETE", fmt.Sprintf("/api/nodes/%d?owner=user:1", e.privNode.ID), "1", ""); w.Code != http.StatusOK {
		t.Fatalf("owner A remove personal node = %d body=%s", w.Code, w.Body.String())
	}
}
