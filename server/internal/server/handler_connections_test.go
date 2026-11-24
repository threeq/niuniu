package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"

	"github.com/niuniu-dev/niuniu/internal/dataconn"
	"github.com/niuniu-dev/niuniu/internal/integration"
	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// connTestVerifier stands in for the network probe so the handler test is
// hermetic; the probe's own egress path is covered by the service e2e test.
type connTestVerifier struct{}

func (connTestVerifier) VerifyProvider(context.Context, string, int64, int64, string) (*service.DraftVerifyResult, error) {
	return &service.DraftVerifyResult{OK: true, Detail: "test"}, nil
}
func (connTestVerifier) VerifyDataSource(context.Context, int64, int64, []int64) (*service.DraftVerifyResult, error) {
	return &service.DraftVerifyResult{OK: true}, nil
}

// newConnectionHTTPTest wires the real ConnectionService over an in-memory DB
// and registers the user-facing connection routes with an auth stub.
func newConnectionHTTPTest(t *testing.T) (*gin.Engine, *service.ConnectionService, *service.CredentialOnboardingService, int64) {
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
	if _, err := db.Exec(`INSERT INTO users (id, username, password_hash, role) VALUES (1, 'u1', 'x', 'admin')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	kr, err := crypto.LoadOrCreate(filepath.Join(t.TempDir(), "integration_secret"))
	if err != nil {
		t.Fatalf("keyring: %v", err)
	}
	q := store.New(store.Wrap(db))
	provSvc := service.NewExternalProviderService(q, db)
	credSvc := service.NewExternalCredentialService(q, db, kr, integration.NewRegistry())
	authz := service.NewAuthz(q, db)
	policy := service.NewCredentialUsagePolicyService(q, db, credSvc, authz)
	sourceSvc := service.NewExternalSourceService(q, db, credSvc, integration.NewRegistry(), authz, policy)
	dsSvc := service.NewDataSourceService(q, db, kr, dataconn.NewRegistry())
	health := service.NewIntegrationHealthService(q, db, provSvc, nil, dsSvc,
		service.IntegrationHealthConfig{Enabled: false, FailureThreshold: 3})
	drafts := service.NewIntegrationDraftService(q, provSvc, dsSvc, nil, health)
	drafts.SetVerifier(connTestVerifier{})
	onboard := service.NewCredentialOnboardingService(q, credSvc, dsSvc)
	conn := service.NewConnectionService(q, db, provSvc, credSvc, sourceSvc, drafts, onboard, nil, authz, policy)

	project, err := q.CreateProject(context.Background(), store.CreateProjectParams{
		Name: "handler-project", OwnerType: "user", OwnerID: 1,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("auth_user_id", int64(1)) })
	srv := &Server{connectionSvc: conn}
	me := r.Group("/api/me")
	me.GET("/connections/catalog", srv.connectionCatalog)
	me.GET("/connections", srv.connectionList)
	me.GET("/connections/state", srv.connectionState)
	me.POST("/connections/start", srv.connectionStart)
	me.POST("/connections/approve", srv.connectionApprove)
	return r, conn, onboard, project.ID
}

func postJSON(t *testing.T, r *gin.Engine, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestConnectionRoutes_StartApproveList walks the whole user surface: catalog,
// start (card + link), state, approve, idempotent approve, aggregated list.
func TestConnectionRoutes_StartApproveList(t *testing.T) {
	r, _, onboard, projectID := newConnectionHTTPTest(t)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/me/connections/catalog", nil))
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"tapd"`)) {
		t.Fatalf("catalog: %d %s", w.Code, w.Body)
	}

	w = postJSON(t, r, "/api/me/connections/start", map[string]any{
		"project_id": projectID, "service": "tapd",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var started struct {
		Data service.ConnectionStartResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	card := started.Data
	if card.DraftID == 0 || card.Alias == "" || card.CredentialURL == "" {
		t.Fatalf("start card missing fields: %+v", card)
	}

	statePath := "/api/me/connections/state?project_id=" + itoa(projectID) +
		"&provider=" + card.Provider + "&alias=" + card.Alias
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, statePath, nil))
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"credential_present":false`)) {
		t.Fatalf("state before credential: %d %s", w.Code, w.Body)
	}

	rawToken := card.CredentialURL[len("/credential/"):]
	if _, err := onboard.Submit(context.Background(), rawToken, map[string]any{"token": "t"}); err != nil {
		t.Fatalf("submit: %v", err)
	}

	approveBody := map[string]any{
		"project_id": projectID, "provider": card.Provider,
		"alias": card.Alias, "draft_id": card.DraftID,
	}
	for i := 0; i < 2; i++ {
		w = postJSON(t, r, "/api/me/connections/approve", approveBody)
		if w.Code != http.StatusOK {
			t.Fatalf("approve #%d: %d %s", i+1, w.Code, w.Body)
		}
		var res struct {
			Data service.ConnectionApproveResult `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || !res.Data.Connected {
			t.Fatalf("approve #%d must connect: %+v err=%v", i+1, res.Data, err)
		}
	}

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/me/connections", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var listed struct {
		Data []service.ConnectionView `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Data) != 1 || listed.Data[0].Status != "connected" || len(listed.Data[0].Projects) != 1 {
		t.Fatalf("expected one connected row with one project, got %+v", listed.Data)
	}
	if listed.Data[0].Label != "TAPD" {
		t.Fatalf("TAPD rows must render as one service, got %q", listed.Data[0].Label)
	}
}

func itoa(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
