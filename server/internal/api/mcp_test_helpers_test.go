package api_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
)

// itoa formats an int64 as a decimal string. Shared across api_test handler
// tests for building request paths.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// mcpPOST / mcpGET are shared HTTP helpers for MCP endpoint tests. They were
// originally defined in mcp_phase_test.go (removed when template-run was
// decommissioned); kept here for the surviving MCP tests.
func mcpPOST(t *testing.T, r *gin.Engine, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.RemoteAddr = "127.0.0.1:9999"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func mcpGET(t *testing.T, r *gin.Engine, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.RemoteAddr = "127.0.0.1:9999"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// projectSessionsFlat fetches GET /api/projects/:id/sessions (grouped by Bot)
// and flattens every group's sessions into a single slice.
func projectSessionsFlat(t *testing.T, h http.Handler, projectID int64, query string) []api.SessionResponse {
	t.Helper()
	path := "/api/projects/" + strconv.FormatInt(projectID, 10) + "/sessions"
	if query != "" {
		path += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Groups []struct {
			Sessions []api.SessionResponse `json:"sessions"`
		} `json:"groups"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), "body=%s", w.Body.String())
	var out []api.SessionResponse
	for _, g := range resp.Groups {
		out = append(out, g.Sessions...)
	}
	return out
}
