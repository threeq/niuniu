package api_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func postProject(t *testing.T, engine *gin.Engine, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/projects", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(w, req)
	return w
}

func projectDefaultSceneIDs(t *testing.T, db *sql.DB, projectID int64) []int64 {
	t.Helper()
	rows, err := db.Query(`SELECT scene_id FROM project_default_scenes WHERE project_id = ? ORDER BY position ASC, id ASC`, projectID)
	require.NoError(t, err)
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return ids
}

func TestCreateProject_WithSceneIDsAttachesDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)

	rows, err := db.Query(`SELECT id FROM scenes ORDER BY id ASC LIMIT 2`)
	require.NoError(t, err)
	var sceneIDs []int64
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		sceneIDs = append(sceneIDs, id)
	}
	rows.Close()
	require.GreaterOrEqual(t, len(sceneIDs), 2)

	w := postProject(t, srv.Engine(), map[string]any{
		"name":      "scene-proj",
		"scene_ids": sceneIDs,
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var proj api.ProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &proj))

	assert.Equal(t, sceneIDs, projectDefaultSceneIDs(t, db, proj.ID))
}

func TestCreateProject_WithoutScenesSucceeds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)

	w := postProject(t, srv.Engine(), map[string]any{"name": "no-scenes"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var proj api.ProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &proj))

	assert.Empty(t, projectDefaultSceneIDs(t, db, proj.ID))
}

func TestCreateProject_SceneSlugsResolve(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)

	rows, err := db.Query(`SELECT id, slug FROM scenes WHERE source = 'builtin' ORDER BY id ASC LIMIT 1`)
	require.NoError(t, err)
	require.True(t, rows.Next())
	var sceneID int64
	var slug string
	require.NoError(t, rows.Scan(&sceneID, &slug))
	rows.Close()

	w := postProject(t, srv.Engine(), map[string]any{
		"name":        "slug-proj",
		"scene_slugs": []string{slug},
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var proj api.ProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &proj))

	assert.Equal(t, []int64{sceneID}, projectDefaultSceneIDs(t, db, proj.ID))
}

func TestCreateProject_InvalidSceneRollsBack(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)

	w := postProject(t, srv.Engine(), map[string]any{
		"name":      "bad-scene",
		"scene_ids": []int64{999999},
	})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM projects WHERE name = 'bad-scene'`).Scan(&n))
	assert.Zero(t, n, "failed scene attach must not leave a half-created project")
}

func TestCreateProject_DoesNotTouchExistingProjectScenes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)

	rows, err := db.Query(`SELECT id FROM scenes ORDER BY id ASC LIMIT 2`)
	require.NoError(t, err)
	var sceneIDs []int64
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		sceneIDs = append(sceneIDs, id)
	}
	rows.Close()
	require.GreaterOrEqual(t, len(sceneIDs), 2)

	w := postProject(t, srv.Engine(), map[string]any{"name": "old-proj", "scene_ids": []int64{sceneIDs[0]}})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var oldProj api.ProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &oldProj))

	w = postProject(t, srv.Engine(), map[string]any{"name": "new-proj", "scene_ids": []int64{sceneIDs[1]}})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = postProject(t, srv.Engine(), map[string]any{"name": "plain-proj"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	assert.Equal(t, []int64{sceneIDs[0]}, projectDefaultSceneIDs(t, db, oldProj.ID))
}

func TestCreateProject_BuiltinSceneWithAuthEnabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := sql.Open("sqlite", ":memory:?_foreign_keys=ON")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(store.Schema)
	require.NoError(t, err)
	store.Migrate(db)

	res, err := db.Exec(
		`INSERT INTO scenes (owner_type, owner_id, slug, display_name, description, tags, source, source_slug, definition, content_hash, enabled)
		 VALUES ('user', 0, 'office-doc', 'Office Doc', '', '[]', 'builtin', '', '{}', 'h', 1)`)
	require.NoError(t, err)
	sceneID, err := res.LastInsertId()
	require.NoError(t, err)

	q := store.New(db)
	authz := service.NewAuthz(q, db)
	projSvc := service.NewProjectService(q, db, nil, authz)
	h := api.NewProjectHandler(projSvc, service.NewProjectSceneService(db), authz)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(
		http.MethodPost, "/api/projects",
		strings.NewReader(`{"name":"auth-proj","scene_ids":[`+itoa(sceneID)+`]}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth_user_id", int64(1))
	c.Set("auth_role", "member")

	h.Create(c)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM project_default_scenes WHERE scene_id = ?`, sceneID).Scan(&n))
	assert.Equal(t, 1, n)
}
