package agentproxy

import (
	"context"
	"database/sql"
	"strconv"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedBotTaskWorkspace(t *testing.T, db *store.DB, q *store.Queries, projectID *int64) store.Session {
	t.Helper()
	ctx := context.Background()
	var botID int64
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO bots (owner_type, owner_id, name) VALUES ('user', 1, 'b') RETURNING id`).Scan(&botID))
	params := store.CreateSessionParams{
		Title: "bot-task-ws", Path: t.TempDir(), Status: "queued",
		OwnerType: "user", OwnerID: 1, CliType: "claude", Kind: "agent", Source: "bot",
		BotID: sql.NullInt64{Int64: botID, Valid: true},
	}
	if projectID != nil {
		params.ProjectID = sql.NullInt64{Int64: *projectID, Valid: true}
	}
	ws, err := createTestSession(ctx, q, params)
	require.NoError(t, err)
	return ws
}

func TestGetOrStartSession_BotTaskWorkspaceResolvesProject(t *testing.T) {
	db, q := setupDispatchDBRaw(t)
	ctx := context.Background()
	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)

	ws := seedBotTaskWorkspace(t, db, q, &proj.ID)
	p := NewAgentProxy(q, &config.Config{})
	sess, err := p.GetOrStartSession(ctx, ws.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, proj.ID, sess.projectID)
	assert.Equal(t, int64(0), sess.issueID)

	// A project-less session resolves to 0.
	unbound := seedBotTaskWorkspace(t, db, q, nil)
	unboundSess, err := p.GetOrStartSession(ctx, unbound.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(0), unboundSess.projectID)
}

type recordingMCPWriter struct {
	opts  []config.MCPGenerateOptions
	calls int
}

func (w *recordingMCPWriter) Generate(_ string, opts config.MCPGenerateOptions, _ []string, _ string) (*MCPGenerateResult, error) {
	w.opts = append(w.opts, opts)
	w.calls++
	return &MCPGenerateResult{}, nil
}

func (w *recordingMCPWriter) GenerateClaudeSettings(string) error { return nil }

func (w *recordingMCPWriter) GenerateCodexConfigToml(_ string, opts config.MCPGenerateOptions) error {
	w.opts = append(w.opts, opts)
	return nil
}

func (w *recordingMCPWriter) GenerateCodexConfigArgs(opts config.MCPGenerateOptions) ([]string, error) {
	w.opts = append(w.opts, opts)
	return nil, nil
}

func (w *recordingMCPWriter) NiuniuMcpServer(opts config.MCPGenerateOptions) (config.McpServerEntry, error) {
	w.opts = append(w.opts, opts)
	return config.McpServerEntry{
		Name:    "niuniu",
		Command: "niuniu-mcp",
		Args:    []string{"--project-id", strconv.FormatInt(opts.ProjectID, 10)},
	}, nil
}

func (w *recordingMCPWriter) WriteJSONMCPServer(_ string, opts config.MCPGenerateOptions) error {
	w.opts = append(w.opts, opts)
	return nil
}

func (w *recordingMCPWriter) SetWorkspaceKBReadonly(string, []string) error { return nil }

func TestDshMcpServers_BotTaskWorkspacePassesProjectID(t *testing.T) {
	db, q := setupDispatchDBRaw(t)
	ctx := context.Background()
	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	ws := seedBotTaskWorkspace(t, db, q, &proj.ID)

	writer := &recordingMCPWriter{}
	s := &WorkspaceSession{
		workspaceID:  ws.ID,
		workDir:      ws.Path,
		q:            q,
		db:           db,
		mcpWriter:    writer,
		sessionToken: "tok",
	}
	servers := s.dshMcpServers(ctx, ws.Path)
	require.NotEmpty(t, servers)
	require.NotEmpty(t, writer.opts)
	for _, opts := range writer.opts {
		assert.Equal(t, proj.ID, opts.ProjectID)
		assert.Equal(t, ws.ID, opts.WorkspaceID)
	}

	// Project-less workspace still gets projectID 0.
	plain := seedBotTaskWorkspace(t, db, q, nil)
	plainWriter := &recordingMCPWriter{}
	plainSess := &WorkspaceSession{workspaceID: plain.ID, workDir: plain.Path, q: q, db: db, mcpWriter: plainWriter}
	_ = plainSess.dshMcpServers(ctx, plain.Path)
	require.NotEmpty(t, plainWriter.opts)
	for _, opts := range plainWriter.opts {
		assert.Equal(t, int64(0), opts.ProjectID)
	}
}
