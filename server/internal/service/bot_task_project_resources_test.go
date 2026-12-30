package service_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/dataconn"
	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotTaskWorkspaceProjectResources covers Bot-created project task
// workspaces (issue_id NULL, project stored in bot_tasks.project_id) across the
// project-scoped resource surfaces: data sources, capability injection, and
// generated niuniu-mcp args. Cross-project and project-less workspaces keep
// seeing nothing.
func TestBotTaskWorkspaceProjectResources(t *testing.T) {
	e := newBotRuntimeTestEnv(t)
	ctx := context.Background()
	uid := e.owner1.ID

	bot := e.newBot(t, e.owner1, "bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	task, err := e.svc.CreateBotTask(ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "use project resources", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	ws, err := e.q.GetWorkspace(ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	require.False(t, ws.IssueID.Valid, "Bot task workspace must be issue-less")

	pid, err := e.q.GetProjectIDForWorkspace(ctx, ws.ID)
	require.NoError(t, err)
	require.Equal(t, e.p1.ID, pid)

	// Project-less workspaces: Bot main workspace, a plain workspace, and an
	// unbound terminal task workspace.
	botMainWS, err := e.q.GetWorkspace(ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	plainBot := e.newBot(t, e.owner1, "plain-bot")
	plainWS, err := e.q.CreateSessionWorkspace(ctx, store.CreateSessionWorkspaceParams{
		BotID: sql.NullInt64{Int64: plainBot.ID, Valid: true},
		Name:  "plain", Path: t.TempDir(), Status: "created",
		OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	unboundTask, err := e.svc.CreateBotTask(ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: plainBot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "sandbox", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	unboundWS, err := e.q.GetWorkspace(ctx, unboundTask.WorkspaceID.Int64)
	require.NoError(t, err)

	// Other-project workspace (owned by user1, bound to p2).
	otherTask, err := e.svc.CreateBotTask(ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "other project", ProjectID: int64Ptr(e.p2.ID),
	})
	require.NoError(t, err)
	otherProjectWS, err := e.q.GetWorkspace(ctx, otherTask.WorkspaceID.Int64)
	require.NoError(t, err)

	// --- Data sources ------------------------------------------------------
	kr, err := crypto.LoadOrCreate(filepath.Join(t.TempDir(), "integration_secret"))
	require.NoError(t, err)
	dsSvc := service.NewDataSourceService(e.q, e.db, kr, dataconn.NewRegistry())
	src, err := dsSvc.Create(ctx, service.CreateDataSourceInput{
		OwnerType: "user", OwnerID: uid, UserID: uid, Name: "analytics", Kind: "http",
		Config: map[string]any{"host": "api.example.com", "options": map[string]any{"scheme": "https"}},
	})
	require.NoError(t, err)
	require.NoError(t, dsSvc.SetBindings(ctx, src, uid, nil, []service.DataSourceBinding{
		{TargetType: "project", TargetID: e.p1.ID},
	}))

	vis, err := dsSvc.ListForWorkspace(ctx, ws, uid, nil)
	require.NoError(t, err)
	require.Len(t, vis, 1)
	assert.Equal(t, src, vis[0].ID)

	resolved, err := dsSvc.ResolveSourceIDForWorkspace(ctx, "analytics", ws, uid, nil)
	require.NoError(t, err)
	assert.Equal(t, src, resolved)

	_, err = dsSvc.CreateForWorkspace(ctx, ws, uid, service.CreateDataSourceInput{
		Name: "from-agent", Kind: "http",
		Config:            map[string]any{"host": "api.example.com"},
		DefaultAccessMode: "read", RequireConfirm: "writes_only",
	})
	require.NoError(t, err)
	vis, err = dsSvc.ListForWorkspace(ctx, ws, uid, nil)
	require.NoError(t, err)
	require.Len(t, vis, 2)

	for _, tc := range []struct {
		name string
		ws   store.Workspace
	}{
		{"bot main", botMainWS},
		{"plain", plainWS},
		{"unbound terminal task", unboundWS},
	} {
		got, err := dsSvc.ListForWorkspace(ctx, tc.ws, uid, nil)
		require.NoError(t, err, tc.name)
		assert.Empty(t, got, "%s workspace must see no data sources", tc.name)
		_, err = dsSvc.CreateForWorkspace(ctx, tc.ws, uid, service.CreateDataSourceInput{
			Name: "nope-" + tc.name, Kind: "http", Config: map[string]any{"host": "h"},
		})
		assert.ErrorIs(t, err, service.ErrWorkspaceNoProject, tc.name)
	}

	visOther, err := dsSvc.ListForWorkspace(ctx, otherProjectWS, uid, nil)
	require.NoError(t, err)
	assert.Empty(t, visOther, "another project must not see project-1 sources")

	// --- Capability docs (project-bound provider + data source) ------------
	providers := service.NewExternalProviderService(e.q, e.db)
	_, err = providers.Create(ctx, "pets", "Pets", "https://pets.example")
	require.NoError(t, err)
	_, err = e.db.ExecContext(ctx,
		`INSERT INTO project_external_sources (project_id, provider, source_key, credential_id) VALUES (?, 'pets', 'k', NULL)`,
		e.p1.ID)
	require.NoError(t, err)
	extSources := service.NewExternalSourceService(e.q, e.db, nil, nil, nil, nil)
	capSvc := service.NewCapabilityService(e.q, e.db, providers, dsSvc, extSources)

	docs, err := capSvc.WorkspaceCapabilities(ctx, ws.ID)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, d := range docs {
		got[d.TargetKind+":"+d.Name] = true
	}
	assert.True(t, got["provider:pets"], "project-bound external source capability missing: %v", got)
	assert.True(t, got["data_source:analytics"], "project-bound data source capability missing: %v", got)
	assert.True(t, got["data_source:from-agent"], "agent-created data source capability missing: %v", got)

	plainDocs, err := capSvc.WorkspaceCapabilities(ctx, plainWS.ID)
	require.NoError(t, err)
	assert.Empty(t, plainDocs)
	mainDocs, err := capSvc.WorkspaceCapabilities(ctx, botMainWS.ID)
	require.NoError(t, err)
	assert.Empty(t, mainDocs)
	otherDocs, err := capSvc.WorkspaceCapabilities(ctx, otherProjectWS.ID)
	require.NoError(t, err)
	assert.Empty(t, otherDocs)

	// --- MCP config carries --project-id -----------------------------------
	parent := t.TempDir()
	binDir := filepath.Join(parent, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	binName := "niuniu-mcp"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	require.NoError(t, os.WriteFile(filepath.Join(binDir, binName), []byte("stub"), 0o755))
	wsBase := filepath.Join(parent, "workspaces")
	require.NoError(t, os.MkdirAll(wsBase, 0o755))
	cfg := &config.Config{}
	cfg.Workspace.BaseDir = wsBase
	gen := service.NewMCPConfigGenerator(cfg)

	opts := config.MCPGenerateOptions{ProjectID: pid, WorkspaceID: ws.ID}
	entry, err := gen.NiuniuMcpServer(opts)
	require.NoError(t, err)
	assert.Equal(t, strconv.FormatInt(pid, 10), argAfter(entry.Args, "--project-id"))

	_, err = gen.Generate(ws.Path, opts, nil, "")
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(ws.Path, ".mcp.json"))
	require.NoError(t, err)
	var doc struct {
		MCPServers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(data, &doc))
	args := doc.MCPServers["niuniu"].Args
	assert.Equal(t, strconv.FormatInt(pid, 10), argAfter(args, "--project-id"))
	assert.Equal(t, strconv.FormatInt(ws.ID, 10), argAfter(args, "--workspace-id"))

	// Project-less workspace resolves no project, so no --project-id appears.
	_, err = e.q.GetProjectIDForWorkspace(ctx, plainWS.ID)
	assert.True(t, errors.Is(err, sql.ErrNoRows), "plain workspace project lookup = %v, want sql.ErrNoRows", err)
	plainEntry, err := gen.NiuniuMcpServer(config.MCPGenerateOptions{WorkspaceID: plainWS.ID})
	require.NoError(t, err)
	assert.Equal(t, "", argAfter(plainEntry.Args, "--project-id"))
}

func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
