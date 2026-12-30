package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionREST_ProjectGroupingBotListAndEventsRuns(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()

	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p-group", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	res, err := db.ExecContext(ctx, `INSERT INTO bots (name, owner_type, owner_id) VALUES ('Bot A', 'user', 1)`)
	require.NoError(t, err)
	botID, err := res.LastInsertId()
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO bot_projects (bot_id, project_id) VALUES (?, ?)`, botID, project.ID)
	require.NoError(t, err)

	insertSession := func(title, kind, status string, projectID, botID sql.NullInt64) int64 {
		t.Helper()
		s, err := q.CreateSession(ctx, store.CreateSessionParams{
			OwnerType: "user", OwnerID: 1, Title: title, Kind: kind, Status: status,
			Path: "/tmp/" + title, ProjectID: projectID, BotID: botID,
		})
		require.NoError(t, err)
		return s.ID
	}
	mainID := insertSession("main", "main", "queued", sql.NullInt64{}, sql.NullInt64{Int64: botID, Valid: true})
	botAgentID := insertSession("bot-agent", "agent", "queued", sql.NullInt64{Int64: project.ID, Valid: true}, sql.NullInt64{Int64: botID, Valid: true})
	botTermID := insertSession("bot-term", "terminal", "running", sql.NullInt64{Int64: project.ID, Valid: true}, sql.NullInt64{Int64: botID, Valid: true})
	plainID := insertSession("plain", "agent", "needs_review", sql.NullInt64{Int64: project.ID, Valid: true}, sql.NullInt64{})
	archivedID := insertSession("archived", "agent", "archived", sql.NullInt64{Int64: project.ID, Valid: true}, sql.NullInt64{})

	// Project sessions grouped by Bot + no-Bot group; main and archived excluded.
	h := srv.Engine()
	w := botReq(t, h, http.MethodGet, "/api/projects/"+itoa(project.ID)+"/sessions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var grouped struct {
		Groups []struct {
			BotID    *int64                `json:"bot_id"`
			BotName  *string               `json:"bot_name"`
			Sessions []api.SessionResponse `json:"sessions"`
		} `json:"groups"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &grouped))
	require.Len(t, grouped.Groups, 2)
	var botGroup, noBotGroup *struct {
		BotID    *int64                `json:"bot_id"`
		BotName  *string               `json:"bot_name"`
		Sessions []api.SessionResponse `json:"sessions"`
	}
	for i := range grouped.Groups {
		if grouped.Groups[i].BotID != nil {
			botGroup = &grouped.Groups[i]
		} else {
			noBotGroup = &grouped.Groups[i]
		}
	}
	require.NotNil(t, botGroup)
	require.NotNil(t, noBotGroup)
	assert.Equal(t, botID, *botGroup.BotID)
	assert.Equal(t, "Bot A", *botGroup.BotName)
	require.Len(t, botGroup.Sessions, 2)
	require.Len(t, noBotGroup.Sessions, 1)
	assert.Equal(t, plainID, noBotGroup.Sessions[0].ID)

	// include_archived surfaces archived sessions.
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(project.ID)+"/sessions?include_archived=1", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &grouped))
	var archivedFound []api.SessionResponse
	for _, g := range grouped.Groups {
		if g.BotID == nil {
			archivedFound = g.Sessions
		}
	}
	require.Len(t, archivedFound, 2)
	foundArchived := false
	for _, s := range archivedFound {
		if s.ID == archivedID {
			foundArchived = true
		}
	}
	assert.True(t, foundArchived)

	// Cross-owner filter against the project owner is rejected.
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(project.ID)+"/sessions?owner=user:2", "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Bot sessions exclude the Bot main conversation; kind/status filters work.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(botID)+"/sessions?owner=user:1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var botSessions []api.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botSessions))
	require.Len(t, botSessions, 2)
	for _, s := range botSessions {
		assert.NotEqual(t, mainID, s.ID)
		assert.NotEqual(t, "main", s.Kind)
	}
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(botID)+"/sessions?owner=user:1&kind=terminal", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botSessions))
	require.Len(t, botSessions, 1)
	assert.Equal(t, botTermID, botSessions[0].ID)

	// Bot main conversation uses the dedicated endpoint.
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(botID)+"/main?owner=user:1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainResp struct {
		MainSessionID int64               `json:"main_session_id"`
		Session       api.SessionResponse `json:"session"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainResp))
	assert.Equal(t, mainID, mainResp.MainSessionID)
	assert.Equal(t, mainID, mainResp.Session.ID)
	assert.Equal(t, "main", mainResp.Session.Kind)

	// Unified session GET exposes canonical fields.
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(botAgentID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var one api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &one))
	assert.Equal(t, botAgentID, one.SessionID)
	assert.Equal(t, "agent", one.Kind)
	require.NotNil(t, one.BotID)
	assert.Equal(t, botID, *one.BotID)

	// Events + runs unified endpoints.
	_, err = db.ExecContext(ctx, `INSERT INTO session_events (session_id, kind, sender_role, content) VALUES (?, 'instruction', 'parent', 'hello')`, botAgentID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO session_runs (session_id, bot_id, trigger_type, status) VALUES (?, ?, 'manual', 'done')`, botAgentID, botID)
	require.NoError(t, err)
	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(botAgentID)+"/events", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var evResp struct {
		Events []api.SessionEventResponse `json:"events"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &evResp))
	require.Len(t, evResp.Events, 1)
	assert.Equal(t, "instruction", evResp.Events[0].Kind)
	assert.Equal(t, "parent", evResp.Events[0].SenderRole)

	w = botReq(t, h, http.MethodGet, "/api/sessions/"+itoa(botAgentID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runResp struct {
		Runs []map[string]any `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runResp))
	require.NotEmpty(t, runResp.Runs)
}
