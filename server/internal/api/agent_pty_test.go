package api_test

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStartAgent_UnsupportedPTYCliTypes asserts niuniu/dsh PTY starts return a
// friendly 400 with a stable error code rather than spawning the Claude CLI.
func TestStartAgent_UnsupportedPTYCliTypes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()

	for _, cliType := range []string{"niuniu", "dsh"} {
		t.Run(cliType, func(t *testing.T) {
			ws, err := q.CreateSession(ctx, store.CreateSessionParams{
				Title: "pty-" + cliType, Path: t.TempDir(), Status: "queued",
				OwnerType: "user", OwnerID: 0, CliType: cliType, Language: "en", ProjectID: sql.NullInt64{Int64: 1, Valid: true}})
			require.NoError(t, err)

			w := botReq(t, srv.Engine(), http.MethodPost,
				"/api/sessions/"+itoa(ws.ID)+"/agent/start", `{}`)
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, "AGENT_PTY_UNSUPPORTED", decodeErrorCode(t, w))
		})
	}
}
