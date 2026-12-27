package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// newOpenAPIDraftTestServer wires the minimal Server slice proxyOpenAPIDraft
// needs (externalProviderSvc over an in-memory SQLite) plus a gin router with an
// auth stub. The SSRF gate is opened so the handler may fetch an httptest
// loopback document.
func newOpenAPIDraftTestServer(t *testing.T) (*gin.Engine, *service.ExternalProviderService, *gin.Engine, *sql.DB) {
	t.Helper()

	prev := service.KBAllowLocalSources()
	service.SetKBAllowLocalSources(true)
	t.Cleanup(func() { service.SetKBAllowLocalSources(prev) })

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE external_providers (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		name        TEXT NOT NULL UNIQUE,
		label       TEXT NOT NULL DEFAULT '',
		api_base_url TEXT NOT NULL,
		auth_type   TEXT NOT NULL DEFAULT 'bearer',
		auth_header TEXT NOT NULL DEFAULT 'Authorization',
		auth_prefix TEXT NOT NULL DEFAULT 'Bearer',
		profile     TEXT NOT NULL DEFAULT '',
		openapi_url TEXT NOT NULL DEFAULT '',
		whitelist   TEXT NOT NULL DEFAULT '[]',
		enabled     INTEGER NOT NULL DEFAULT 1,
		health_status       TEXT NOT NULL DEFAULT 'unknown',
		consecutive_failures INTEGER NOT NULL DEFAULT 0,
		last_probe_at       TIMESTAMP DEFAULT NULL,
		last_probe_error    TEXT NOT NULL DEFAULT '',
		auto_disabled_at    TIMESTAMP DEFAULT NULL,
		probe_interval_seconds INTEGER NOT NULL DEFAULT 86400,
		upstream_spec_digest TEXT NOT NULL DEFAULT '',
		contract_drift      INTEGER NOT NULL DEFAULT 0,
		last_drift_at       TIMESTAMP DEFAULT NULL,
		created_by  TEXT NOT NULL DEFAULT 'user',
		created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	// Minimal tables the MCP-path scoping walks: workspace -> issue -> column ->
	// project (falling back to bot_tasks.project_id), then
	// project_external_sources.
	for _, ddl := range []string{
		`CREATE TABLE workspaces (id INTEGER PRIMARY KEY, issue_id INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE issues (id INTEGER PRIMARY KEY, column_id INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE columns (id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE bot_tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER, project_id INTEGER)`,
		`CREATE TABLE project_external_sources (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			provider TEXT NOT NULL,
			source_key TEXT NOT NULL DEFAULT '',
			credential_id INTEGER,
			config TEXT NOT NULL DEFAULT '{}',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("create scoping table: %v", err)
		}
	}

	q := store.New(store.Wrap(db))
	svc := service.NewExternalProviderService(q, db)
	srv := &Server{
		externalProviderSvc: svc,
		queries:             q,
		extSourceSvc:        service.NewExternalSourceService(q, db, nil, nil, nil, nil),
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("auth_user_id", int64(1)) })
	r.POST("/api/me/external-proxy/providers/:provider/openapi-draft", srv.proxyOpenAPIDraft)
	// Same handler on an MCP-shaped route, with the workspace resolved from the
	// session token (as MCPTokenAuth does in production).
	mcp := gin.New()
	mcp.Use(func(c *gin.Context) {
		c.Set("auth_user_id", int64(1))
		c.Set("mcp_workspace_id", int64(7))
	})
	mcp.POST("/mcp/external-proxy/providers/:provider/openapi-draft", srv.proxyOpenAPIDraft)
	return r, svc, mcp, db
}

func petstoreDoc(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "service", "testdata", "openapi", "petstore3.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return b
}

// TestProxyOpenAPIDraft_GeneratesFromProvider: the endpoint fetches the
// provider's openapi_url and returns both draft shapes as untrusted data.
func TestProxyOpenAPIDraft_GeneratesFromProvider(t *testing.T) {
	docSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(petstoreDoc(t))
	}))
	defer docSrv.Close()

	r, svc, _, _ := newOpenAPIDraftTestServer(t)
	ctx := t.Context()
	if _, err := svc.Create(ctx, "petstore", "Petstore", "https://api.petstore.example/v1"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := svc.Update(ctx, 1, "Petstore", "https://api.petstore.example/v1", "bearer", "Authorization", "Bearer",
		`[{"method":"GET","path":"*"}]`, "", docSrv.URL, true); err != nil {
		t.Fatalf("Update: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/me/external-proxy/providers/1/openapi-draft", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}

	var env struct {
		Data struct {
			Provider     map[string]any `json:"provider"`
			Draft        map[string]any `json:"draft"`
			DraftPayload map[string]any `json:"draft_payload"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.Draft["untrusted_source"] != true {
		t.Fatalf("draft must be marked untrusted: %v", env.Data.Draft["untrusted_source"])
	}
	contract, ok := env.Data.Draft["provider_contract"].(map[string]any)
	if !ok || len(contract["operations"].([]any)) == 0 {
		t.Fatalf("provider contract draft missing operations: %v", env.Data.Draft["provider_contract"])
	}
	ds, ok := env.Data.Draft["http_data_source"].(map[string]any)
	if !ok {
		t.Fatalf("http data source draft missing: %v", env.Data.Draft)
	}
	scope := ds["scope_config"].(map[string]any)
	methods := scope["methods"].([]any)
	if len(methods) != 1 || methods[0] != "GET" {
		t.Fatalf("scope must start read-only, got %v", methods)
	}
	if ds["default_access_mode"] != "read" {
		t.Fatalf("access mode must start read-only, got %v", ds["default_access_mode"])
	}

	// draft_payload is the same result shaped as the #734 pipeline's inputs, so
	// an agent can hand it to draft_integration without transcribing paths.
	pl, ok := env.Data.DraftPayload["provider"].(map[string]any)
	if !ok {
		t.Fatalf("draft_payload.provider missing: %v", env.Data.DraftPayload)
	}
	if pl["write_enabled"] != false {
		t.Fatalf("draft_payload must never enable writes, got %v", pl["write_enabled"])
	}
	plDS, ok := env.Data.DraftPayload["data_source"].(map[string]any)
	if !ok {
		t.Fatalf("draft_payload.data_source missing: %v", env.Data.DraftPayload)
	}
	plScope := plDS["scope_config"].(map[string]any)
	plMethods := plScope["methods"].([]any)
	if len(plMethods) != 1 || plMethods[0] != "GET" {
		t.Fatalf("draft_payload scope must start read-only, got %v", plMethods)
	}
	ops, ok := env.Data.DraftPayload["doc_ops"].([]any)
	if !ok || len(ops) == 0 {
		t.Fatalf("draft_payload.doc_ops must carry the document's declared operations, got %v", env.Data.DraftPayload["doc_ops"])
	}
}

// TestProxyOpenAPIDraft_NoURL: a provider without an openapi_url is a 400, not a
// fetch attempt.
func TestProxyOpenAPIDraft_NoURL(t *testing.T) {
	r, svc, _, _ := newOpenAPIDraftTestServer(t)
	if _, err := svc.Create(t.Context(), "plain", "Plain", "https://plain.dev"); err != nil {
		t.Fatalf("Create: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/me/external-proxy/providers/1/openapi-draft", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a provider with no openapi_url, got %d body %s", w.Code, w.Body)
	}
}

// TestProxyOpenAPIDraft_BadDocument: a non-OpenAPI document yields 502 with a
// reason, never a panic.
func TestProxyOpenAPIDraft_BadDocument(t *testing.T) {
	docSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html>not an api document</html>"))
	}))
	defer docSrv.Close()

	r, svc, _, _ := newOpenAPIDraftTestServer(t)
	ctx := t.Context()
	if _, err := svc.Create(ctx, "bad", "Bad", "https://bad.dev"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := svc.Update(ctx, 1, "Bad", "https://bad.dev", "bearer", "Authorization", "Bearer",
		`[{"method":"GET","path":"*"}]`, "", docSrv.URL, true); err != nil {
		t.Fatalf("Update: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/me/external-proxy/providers/1/openapi-draft", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for an unusable document, got %d body %s", w.Code, w.Body)
	}
}

// TestProxyOpenAPIDraft_MCPPathScopedToProject: on the MCP path an agent may
// only draft a provider bound to its own workspace's project — the same scoping
// the provider list applies, so an agent cannot probe the catalog by id.
func TestProxyOpenAPIDraft_MCPPathScopedToProject(t *testing.T) {
	docSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(petstoreDoc(t))
	}))
	defer docSrv.Close()

	_, svc, mcp, db := newOpenAPIDraftTestServer(t)
	ctx := t.Context()

	for _, name := range []string{"bound", "unbound"} {
		if _, err := svc.Create(ctx, name, name, "https://"+name+".example"); err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
		id := providerIDByName(t, db, name)
		if _, err := svc.Update(ctx, id, name, "https://"+name+".example", "bearer", "Authorization", "Bearer",
			`[{"method":"GET","path":"*"}]`, "", docSrv.URL, true); err != nil {
			t.Fatalf("Update %s: %v", name, err)
		}
	}

	// Workspace 7 -> issue 1 -> column 2 -> project 5; only "bound" is a source
	// of project 5.
	for _, stmt := range []string{
		`INSERT INTO workspaces (id, issue_id) VALUES (7, 1)`,
		`INSERT INTO issues (id, column_id) VALUES (1, 2)`,
		`INSERT INTO columns (id, project_id) VALUES (2, 5)`,
		`INSERT INTO project_external_sources (project_id, provider) VALUES (5, 'bound')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed scoping row: %v", err)
		}
	}

	boundID := providerIDByName(t, db, "bound")
	unboundID := providerIDByName(t, db, "unbound")

	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/mcp/external-proxy/providers/%d/openapi-draft", boundID), nil)
	w := httptest.NewRecorder()
	mcp.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("a provider bound to the workspace project must be draftable, got %d body %s", w.Code, w.Body)
	}

	req = httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/mcp/external-proxy/providers/%d/openapi-draft", unboundID), nil)
	w = httptest.NewRecorder()
	mcp.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("a provider outside the workspace project must 404, got %d body %s", w.Code, w.Body)
	}
	if body := w.Body.String(); strings.Contains(body, "unbound") {
		t.Fatalf("the scoped 404 must not reveal the provider: %s", body)
	}
}

func providerIDByName(t *testing.T, db *sql.DB, name string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(`SELECT id FROM external_providers WHERE name = ?`, name).Scan(&id); err != nil {
		t.Fatalf("lookup provider %s: %v", name, err)
	}
	return id
}
