package api_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"

	_ "modernc.org/sqlite"
)

// setupAdminSettingsDB opens an in-memory SQLite DB with the schema applied.
// Inlined here to avoid an api → testing → server → api import cycle when
// using niutest helpers.
func setupAdminSettingsDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store.Driver = "sqlite"
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	store.Migrate(db)
	return db
}

func newAdminSettingsRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := setupAdminSettingsDB(t)
	svc := service.NewServerSettingsService(store.Wrap(db))
	h := api.NewAdminSettingsHandler(svc)
	r := gin.New()
	r.GET("/admin/settings/:key", h.GetSetting)
	r.PUT("/admin/settings/:key", h.PutSetting)
	return r
}

func TestAdminSettings_WorkspaceExpireDays(t *testing.T) {
	r := newAdminSettingsRouter(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/admin/settings/workspace.expire_days",
		bytes.NewBufferString(`{"value":"30"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT expire days got %d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/admin/settings/workspace.expire_days", nil)
	r.ServeHTTP(w, req)
	var got map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got["value"] != "30" {
		t.Fatalf("workspace.expire_days = %q, want 30", got["value"])
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest("PUT", "/admin/settings/workspace.expire_days",
		bytes.NewBufferString(`{"value":"-1"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("negative expire days expected 400, got %d", w.Code)
	}
	// Removed orchestration keys are no longer whitelisted.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("PUT", "/admin/settings/orchestration.chain_cost_budget_usd",
		bytes.NewBufferString(`{"value":"45"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("removed orchestration key expected 404, got %d", w.Code)
	}
}

func TestAdminSettings_UnknownKey(t *testing.T) {
	r := newAdminSettingsRouter(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/admin/settings/unknown.key", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET unknown got %d, want 404", w.Code)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest("PUT", "/admin/settings/unknown.key",
		bytes.NewBufferString(`{"value":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("PUT unknown got %d, want 404", w.Code)
	}
}
