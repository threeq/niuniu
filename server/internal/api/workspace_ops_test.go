package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/require"
)

// seedWorkspaceForMarkDone creates a minimal project/column/issue/workspace
// chain with the workspace pre-seeded at the given status, and returns the
// workspace ID. Mirrors setupMarkDoneTest in service/workspace_ops_test.go
// but uses the handler-level testutil.SetupTestServer DB.
func seedWorkspaceForMarkDone(t *testing.T, db *sql.DB, status string) int64 {
	t.Helper()
	ctx := context.Background()
	q := store.New(db)

	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p-" + status, OwnerType: "user"})
	require.NoError(t, err)
	ws, err := q.CreateSession(ctx, store.CreateSessionParams{
		Kind:      "agent",
		ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true},
		Title:     "ws-" + status,
		Path:      t.TempDir(),
		Status:    status,
		OwnerType: "user",
		OwnerID:   0,
	})
	require.NoError(t, err)
	return ws.ID
}

// hasErrorCode returns true if the response body is a JSON object whose
// "code" or "error.code" field equals `want`. Standard response.go envelopes
// use either flat {"code":"..."} or {"error":{"code":"..."}}.
func hasErrorCode(body []byte, want string) bool {
	var flat struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &flat); err != nil {
		return false
	}
	return flat.Code == want || flat.Error.Code == want
}

func TestMarkDoneHandler_RejectsRunning(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	wsID := seedWorkspaceForMarkDone(t, db, "running")

	rec := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/sessions/"+strconv.FormatInt(wsID, 10)+"/mark-done", nil)
	srv.Engine().ServeHTTP(rec, req)

	require.Equal(t, http.StatusConflict, rec.Code, "body=%s", rec.Body.String())
	require.True(t, hasErrorCode(rec.Body.Bytes(), "WORKSPACE_RUNNING"),
		"response should contain WORKSPACE_RUNNING code, got %s", rec.Body.String())
}

func TestMarkDoneHandler_RejectsArchived(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	// Seed a non-running workspace, then archive it so CheckNotArchived trips.
	wsID := seedWorkspaceForMarkDone(t, db, "needs_review")
	q := store.New(db)
	require.NoError(t, q.ArchiveSessionClearingPath(context.Background(), wsID))

	rec := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/sessions/"+strconv.FormatInt(wsID, 10)+"/mark-done", nil)
	srv.Engine().ServeHTTP(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code, "body=%s", rec.Body.String())
	require.True(t, hasErrorCode(rec.Body.Bytes(), "WORKSPACE_ARCHIVED"),
		"response should contain WORKSPACE_ARCHIVED code, got %s", rec.Body.String())
}

func TestMarkDoneHandler_SucceedsOnNeedsReview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	wsID := seedWorkspaceForMarkDone(t, db, "needs_review")

	rec := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/sessions/"+strconv.FormatInt(wsID, 10)+"/mark-done", nil)
	srv.Engine().ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	// Happy path: response must NOT contain warnings field.
	var resp map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp), "body=%s", rec.Body.String())
	if _, ok := resp["warnings"]; ok {
		t.Errorf("expected no warnings on happy path, got body=%s", rec.Body.String())
	}

	q := store.New(db)
	ws, err := q.GetSession(context.Background(), wsID)
	require.NoError(t, err)
	require.Equal(t, "done", ws.Status,
		"workspace.status = %q, want completed", ws.Status)
}
