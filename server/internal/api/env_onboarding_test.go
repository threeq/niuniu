package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func newEnvOnboardingRouter(t *testing.T) (*gin.Engine, *store.Queries) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := setupAdminSettingsDB(t)
	q := store.New(db)
	accountSvc := service.NewEnvAccountService(q, db, nil)
	providerSvc := service.NewEnvProviderService(q, db, nil)
	presetSvc := service.NewEnvPresetService(q, db, nil)

	accountHandler := api.NewEnvAccountHandler(accountSvc)
	accountHandler.DB = db
	providerHandler := api.NewEnvProviderHandler(providerSvc, presetSvc, accountSvc)
	providerHandler.DB = db

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("auth_user_id", int64(1))
		c.Next()
	})
	r.PUT("/env-accounts/:id", accountHandler.Update)
	r.GET("/env-accounts", accountHandler.List)
	r.POST("/env-providers/onboarding", providerHandler.Onboarding)
	r.GET("/env-providers", providerHandler.List)
	return r, q
}

func TestEnvAccountUpdate_PreservesLegacyPlatformWhenOmitted(t *testing.T) {
	r, q := newEnvOnboardingRouter(t)
	acc, err := q.CreateEnvAccount(t.Context(), store.CreateEnvAccountParams{
		Name: "Legacy", Platform: "legacy-platform", Description: "old", ApiKey: "sk-old",
		OwnerType: "user", OwnerID: 1,
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/env-accounts/"+strconv.FormatInt(acc.ID, 10),
		bytes.NewBufferString(`{"name":"Legacy","description":"new desc","api_key":"sk-new"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("update account status = %d body=%s", w.Code, w.Body.String())
	}
	got, err := q.GetEnvAccount(t.Context(), acc.ID)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	if got.Platform != "legacy-platform" {
		t.Errorf("platform = %q, want preserved legacy-platform", got.Platform)
	}
	if got.ApiKey != "sk-new" || got.Description != "new desc" {
		t.Errorf("update not applied: %+v", got)
	}
}

func TestEnvProviderOnboarding_HTTP(t *testing.T) {
	r, q := newEnvOnboardingRouter(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/env-providers/onboarding",
		bytes.NewBufferString(`{"platform":"openrouter","api_key":"sk-or-test"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("onboarding status = %d body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Provider struct {
			ID       int64             `json:"id"`
			Name     string            `json:"name"`
			Platform string            `json:"platform"`
			BaseUrls map[string]string `json:"base_urls"`
			ApiKey   string            `json:"api_key"`
			Model    string            `json:"model"`
			Enabled  bool              `json:"enabled"`
		} `json:"provider"`
		Account struct {
			Name   string `json:"name"`
			ApiKey string `json:"api_key"`
		} `json:"account"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v; body=%s", err, w.Body.String())
	}
	if out.Provider.Platform != "openrouter" || out.Provider.Model != "openrouter/auto" {
		t.Errorf("provider = %+v", out.Provider)
	}
	if out.Provider.BaseUrls["openai"] != "https://openrouter.ai/api/v1" {
		t.Errorf("base_urls = %+v", out.Provider.BaseUrls)
	}
	if out.Provider.ApiKey != "${ACCOUNT:OpenRouter}" || !out.Provider.Enabled {
		t.Errorf("provider api key/enabled = %+v", out.Provider)
	}
	if out.Account.Name != "OpenRouter" || out.Account.ApiKey != "sk-or-test" {
		t.Errorf("account = %+v", out.Account)
	}

	// Reusing an existing account: api_key may be omitted when account_name
	// points to an account that already stores a key.
	if _, err := q.CreateEnvAccount(t.Context(), store.CreateEnvAccountParams{
		Name: "Shared", Platform: "", Description: "shared key", ApiKey: "sk-shared",
		OwnerType: "user", OwnerID: 1,
	}); err != nil {
		t.Fatalf("create account: %v", err)
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/env-providers/onboarding",
		bytes.NewBufferString(`{"platform":"zhipu","account_name":"Shared","model":"glm-5-turbo"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("onboarding with existing account status = %d body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode existing-account: %v", err)
	}
	if out.Provider.ApiKey != "${ACCOUNT:Shared}" || out.Provider.Model != "glm-5-turbo" {
		t.Errorf("existing-account provider = %+v", out.Provider)
	}
	if out.Account.Name != "Shared" || out.Account.ApiKey != "sk-shared" {
		t.Errorf("existing-account account = %+v", out.Account)
	}

	// Missing both key and reusable account is a bad request.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/env-providers/onboarding",
		bytes.NewBufferString(`{"platform":"zhipu"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing api key status = %d, want 400", w.Code)
	}

	// Subscription CLI onboarding (claude/codex): no API key/provider needed.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/env-providers/onboarding",
		bytes.NewBufferString(`{"platform":"claude","cli_type":"niuniu"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("subscription onboarding status = %d body=%s", w.Code, w.Body.String())
	}
	var subOut struct {
		Kind      string `json:"kind"`
		Platform  string `json:"platform"`
		CliType   string `json:"cli_type"`
		Model     string `json:"model"`
		BoundBots int    `json:"bound_bots"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &subOut); err != nil {
		t.Fatalf("decode subscription: %v", err)
	}
	if subOut.Kind != "subscription" || subOut.Platform != "claude" || subOut.CliType != "niuniu" || subOut.Model != "opus" {
		t.Errorf("subscription onboarding response = %+v", subOut)
	}

	// Invalid runtime cli_type is rejected as a bad request.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/env-providers/onboarding",
		bytes.NewBufferString(`{"platform":"openrouter","api_key":"sk-x","cli_type":"bogus"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("invalid cli_type status = %d, want 400", w.Code)
	}

	// Unknown platform is rejected as a bad request.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/env-providers/onboarding",
		bytes.NewBufferString(`{"platform":"nope","api_key":"sk-x"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("unknown platform status = %d, want 400", w.Code)
	}
}
