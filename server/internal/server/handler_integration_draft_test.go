package server

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// newDraftAgentTestRouter wires the AGENT surface of the draft pipeline. The
// service is built over an empty in-memory database on purpose: the refusal is
// decided before any query runs, so the test proves the route itself cannot be
// used by an agent — not merely that the store rejects it.
func newDraftAgentTestRouter(t *testing.T) *gin.Engine {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	srv := &Server{integrationDraftSvc: service.NewIntegrationDraftService(store.New(store.Wrap(db)), nil, nil, nil, nil)}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("auth_user_id", int64(1)) })
	// Mirror router.go: the agent group registers publish and rollback so the
	// refusal is a real response rather than a 404.
	r.POST("/mcp/integration-drafts/:id/publish", srv.draftPublishAgent)
	r.POST("/mcp/integration-versions/:id/rollback", srv.draftRollbackAgent)
	r.POST("/api/me/integration-drafts/:id/publish", srv.draftPublish)
	return r
}

// newDraftBindingTestServer wires the slice bindPublishedProvider needs: the
// full schema on an in-memory SQLite plus real Authz and external services.
func newDraftBindingTestServer(t *testing.T) (*Server, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("apply schema: %v", err)
	}
	q := store.New(store.Wrap(db))
	authz := service.NewAuthz(q, db)
	srv := &Server{
		queries:             q,
		authzSvc:            authz,
		integrationDraftSvc: service.NewIntegrationDraftService(q, nil, nil, nil, nil),
		extSourceSvc:        service.NewExternalSourceService(q, db, nil, nil, authz, nil),
		extCredSvc:          service.NewExternalCredentialService(q, db, nil, nil),
	}
	return srv, db
}

// TestBindPublishedProvider_RejectsInaccessibleWorkspace: the chat card sends
// workspace_id, so binding must authorize it before resolving workspace ->
// project — a caller cannot probe or write into another user's project.
func TestBindPublishedProvider_RejectsInaccessibleWorkspace(t *testing.T) {
	srv, db := newDraftBindingTestServer(t)
	if _, err := db.Exec(
		`INSERT INTO sessions (id, path, owner_type, owner_id, project_id) VALUES (7, '/tmp/ws', 'user', 2, 1)`); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}

	out := srv.bindPublishedProvider(t.Context(), 1, "user", 1, 999, 7, "")
	if out == nil || !strings.Contains(out.Error, "access denied") {
		t.Fatalf("expected an access-denied binding error, got %+v", out)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM project_external_sources`).Scan(&n); err != nil {
		t.Fatalf("count sources: %v", err)
	}
	if n != 0 {
		t.Fatalf("no binding may be written for an inaccessible workspace, got %d", n)
	}
}

// TestBindPublishedProvider_AllowsAccessibleWorkspace: a workspace the caller
// owns passes the gate (the dummy draft id stops the flow afterwards), so the
// check does not break the normal in-chat publish path.
func TestBindPublishedProvider_AllowsAccessibleWorkspace(t *testing.T) {
	srv, db := newDraftBindingTestServer(t)
	if _, err := db.Exec(
		`INSERT INTO sessions (id, path, owner_type, owner_id, project_id) VALUES (7, '/tmp/ws', 'user', 1, 1)`); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}

	out := srv.bindPublishedProvider(t.Context(), 1, "user", 1, 999, 7, "")
	if out == nil {
		t.Fatal("expected a binding result")
	}
	if out.Error != "" {
		t.Fatalf("a workspace the caller owns must pass the access check, got %q", out.Error)
	}
}

// TestDraftRoutes_AgentSurfaceRefusesAuthorizationActions pins the permission
// principle at the HTTP boundary: an agent's publish/rollback attempt is a 403
// with a machine-readable code (never a 404, and never carried out).
func TestDraftRoutes_AgentSurfaceRefusesAuthorizationActions(t *testing.T) {
	r := newDraftAgentTestRouter(t)

	for _, tc := range []struct {
		name string
		path string
	}{
		{"publish", "/mcp/integration-drafts/1/publish"},
		{"rollback", "/mcp/integration-versions/1/rollback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
			}
			if body := w.Body.String(); !strings.Contains(body, "AGENT_CANNOT_AUTHORIZE") {
				t.Fatalf("expected the AGENT_CANNOT_AUTHORIZE code, got %s", body)
			}
		})
	}
}
