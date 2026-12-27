package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/kbindex"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

// TestBotTaskWorkspaceProjectID_API covers the MCP-facing workspace project
// resolution routes for a Bot-created project task workspace: /project-id
// resolves the project from bot_tasks.project_id and kb/list sees project-bound
// KBs. An unbound Bot workspace still reports project_id=null with the Bot hint.
func TestBotTaskWorkspaceProjectID_API(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openMCPPermTestDB(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	q := store.New(db)

	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "bot-task", Path: t.TempDir(), Status: "created", OwnerType: "user", OwnerID: 1, CliType: "claude",
	})
	require.NoError(t, err)
	unboundWS, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "bot-main", Path: t.TempDir(), Status: "created", OwnerType: "user", OwnerID: 1, CliType: "claude",
	})
	require.NoError(t, err)
	var botID int64
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO bots (owner_type, owner_id, name) VALUES ('user', 1, 'b') RETURNING id`).Scan(&botID))
	_, err = db.ExecContext(ctx,
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		 VALUES (?, 'user', 1, ?, ?, 'agent', 't', 'queued', 'user')`, botID, proj.ID, ws.ID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO bot_tasks (bot_id, owner_type, owner_id, project_id, workspace_id, task_type, title, status, source)
		 VALUES (?, 'user', 1, NULL, ?, 'terminal', 't', 'queued', 'user')`, botID, unboundWS.ID)
	require.NoError(t, err)

	// Project-bound KB + unbound KB owned by the workspace owner.
	mgr := kbindex.NewManager("sqlite", nil)
	t.Cleanup(func() { mgr.Close() })
	kbSvc := service.NewKBService(q, t.TempDir(), mgr)
	owner := service.OwnerRef{Type: "user", ID: 1}
	boundKB, err := kbSvc.CreateKB(ctx, owner, service.CreateKBParams{
		Name: "bound-kb", SourceKind: "url", SourceAddr: "https://example.com/kb",
	})
	require.NoError(t, err)
	require.NoError(t, q.CreateKBBinding(ctx, store.CreateKBBindingParams{
		KbID: boundKB.ID, TargetType: "project", TargetID: proj.ID,
	}))
	_, err = kbSvc.CreateKB(ctx, owner, service.CreateKBParams{
		Name: "unbound-kb", SourceKind: "url", SourceAddr: "https://example.com/other",
	})
	require.NoError(t, err)

	memSvc := service.NewMemoryService(q, db, "claude")
	authz := service.NewAuthz(q, db)
	memHandler := api.NewMemoryHandler(memSvc, authz, db, nil)
	kbHandler := api.NewKBHandler(kbSvc, db)
	mcpSess := service.NewMCPSessionService(q)

	r := gin.New()
	g := r.Group("/mcp")
	g.Use(api.LocalhostOnly())
	g.Use(api.MCPTokenAuth(mcpSess, store.New(db)))
	g.GET("/workspaces/:id/project-id", memHandler.GetWorkspaceProjectID)
	g.GET("/workspaces/:id/kb/list", kbHandler.MCPList)

	get := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.RemoteAddr = "127.0.0.1:9999"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	wsID := strconv.FormatInt(ws.ID, 10)
	token := mintMCPToken(t, db, ws.ID)

	w := get("/mcp/workspaces/"+wsID+"/project-id", token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var pidResp struct {
		Data struct {
			ProjectID *int64 `json:"project_id"`
			BotOwned  bool   `json:"bot_owned"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pidResp))
	require.NotNil(t, pidResp.Data.ProjectID)
	require.Equal(t, proj.ID, *pidResp.Data.ProjectID)

	w = get("/mcp/workspaces/"+wsID+"/kb/list", token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var kbs []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &kbs))
	require.Len(t, kbs, 1)
	require.Equal(t, boundKB.ID, kbs[0].ID)
	require.Equal(t, "bound-kb", kbs[0].Name)

	// Unbound Bot workspace keeps project_id=null + Bot memory hint.
	unboundPath := "/mcp/workspaces/" + strconv.FormatInt(unboundWS.ID, 10) + "/project-id"
	w = get(unboundPath, mintMCPToken(t, db, unboundWS.ID))
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var unboundResp struct {
		Data struct {
			ProjectID *int64 `json:"project_id"`
			BotOwned  bool   `json:"bot_owned"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &unboundResp))
	require.Nil(t, unboundResp.Data.ProjectID)
	require.True(t, unboundResp.Data.BotOwned)
}
