package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotOverviewMCP_OneCallSummaryAndProjectProgress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "overview-project", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	_, err = q.CreateSession(ctx, store.CreateSessionParams{
		Kind: "agent", ProjectID: sql.NullInt64{Int64: project.ID, Valid: true},
		Title: "正在开发的任务", Status: "running",
	})

	h := srv.Engine()
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"overview-bot","default_project_id":`+itoa(project.ID)+`,"project_ids":[`+itoa(project.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainSessionID)
	token := mintMCPToken(t, db, *bot.MainSessionID)

	w = mcpBotReq(t, h, http.MethodGet, "/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/overview", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var overview service.BotOverview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &overview))
	assert.Equal(t, "overview-bot", overview.Bot.Name)
	require.Len(t, overview.Projects, 1)
	assert.Equal(t, "overview-project", overview.Projects[0].ProjectName)
	assert.Equal(t, 1, overview.Projects[0].TotalSessions)
	assert.Equal(t, 1, overview.Projects[0].OpenSessions)
	require.Len(t, overview.Projects[0].ActiveSessions, 1)
	assert.Equal(t, "正在开发的任务", overview.Projects[0].ActiveSessions[0].Title)

	w = mcpBotReq(t, h, http.MethodGet,
		"/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/project-progress?project_name="+url.QueryEscape("overview-project")+"&active_limit=5",
		token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var progress service.BotProjectProgress
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &progress))
	assert.Equal(t, project.ID, progress.ProjectID)
	assert.Equal(t, 1, progress.TotalSessions)

	w = mcpBotReq(t, h, http.MethodGet,
		"/mcp/sessions/"+itoa(*bot.MainSessionID)+"/bot/project-progress?project_name=unknown", token, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
