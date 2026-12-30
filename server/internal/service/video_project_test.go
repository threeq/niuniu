package service_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/require"
)

// videoProjectEnv is a temp-dir workspace backed by an in-memory DB: project /
// column / root issue / (optionally) the four discipline child issues + the
// workspace row. Paths resolve through OwnerRef exactly like production.
type videoProjectEnv struct {
	t        *testing.T
	ctx      context.Context
	q        *store.Queries
	svc      *service.VideoProjectService
	dataDir  string
	columnID int64
	wsID     int64
	wsDir    string
	issueID  map[string]int64 // "root", "screenwriter", "characters", "scenes", "storyboard"
}

func setupVideoProjectEnv(t *testing.T, withIssueTree bool) *videoProjectEnv {
	t.Helper()
	prev := store.Driver
	store.Driver = "sqlite"
	t.Cleanup(func() { store.Driver = prev })
	db := testutil.SetupTestDB(t)
	store.Migrate(db)
	q := store.New(db)
	ctx := context.Background()

	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "video-proj", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	_ = withIssueTree
	env := &videoProjectEnv{t: t, ctx: ctx, q: q}

	ws, err := q.CreateSession(ctx, store.CreateSessionParams{
		Title:     "video-ws",
		Path:      "/tmp/ws-video",
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   1, ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true}})
	require.NoError(t, err)
	env.wsID = ws.ID
	env.dataDir = t.TempDir()
	owner := service.OwnerRef{Type: "user", ID: 1}
	env.wsDir = owner.WorkspacePath(env.dataDir, ws.ID)
	require.NoError(t, os.MkdirAll(env.wsDir, 0o755))

	env.svc = service.NewVideoProjectService(q, env.dataDir)
	return env
}

func (e *videoProjectEnv) projectDir() string { return filepath.Join(e.wsDir, "video-project") }

// write creates parent dirs and writes a file relative to the workspace dir.
func (e *videoProjectEnv) write(rel, body string) string {
	e.t.Helper()
	abs := filepath.Join(e.wsDir, filepath.FromSlash(rel))
	require.NoError(e.t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(e.t, os.WriteFile(abs, []byte(body), 0o644))
	return abs
}

func (e *videoProjectEnv) read(rel string) string {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.wsDir, filepath.FromSlash(rel)))
	require.NoError(e.t, err)
	return string(raw)
}

func videoProjectProductsByKey(t *testing.T, agg service.VideoProjectAggregate) map[string]service.VideoProduct {
	t.Helper()
	out := make(map[string]service.VideoProduct, len(agg.Products))
	for _, p := range agg.Products {
		out[p.Key] = p
	}
	return out
}

// findVideoTmpFiles returns any atomic-write temp residue under root.
func findVideoTmpFiles(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), ".tmp-") {
			found = append(found, path)
		}
		return nil
	})
	require.NoError(t, err)
	return found
}

// TestVideoProjectAggregateRead covers the aggregate read: six whitelisted
// products, the corrupt-JSON error path (per-entry, not fatal), changes, the
// outputs list (both sources, newest first) and the shard counts.
func TestVideoProjectAggregateRead(t *testing.T) {
	env := setupVideoProjectEnv(t, true)
	base := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)

	env.write("video-project/directorial-brief.md", "导演阐述：一支 30 秒的咖啡广告。")
	env.write("video-project/storyline.json", `{"revision": 5, "review_status": "in-review", "beats": ["开场", "冲突"]}`)
	env.write("video-project/script.json", `{"revision": 2, `) // 损坏的 JSON
	env.write("video-project/changes/chg-20260927-001.json",
		`{"id":"chg-20260927-001","target":"storyboard.json#shots[2]","kind":"annotation","content":"第二个镜头再慢一点","status":"pending","dispatched_to_issue":0,"created_at":"2026-09-27T10:00:00Z"}`)
	env.write("video-project/changes/chg-20260927-002.json",
		`{"id":"chg-20260927-002","target":"characters.json#c-hero","kind":"edit","content":"外套改成风衣","status":"dispatched","dispatched_to_issue":42,"created_at":"2026-09-27T11:00:00Z"}`)
	env.write("video-project/quotes/q1.json", "{}")
	env.write("video-project/quotes/q2.json", "{}")
	env.write("video-project/qc/q1.json", "{}")
	env.write("video-project/output/final.mp4", "final")
	env.write("video-project/output/draft.mp4", "draft")
	env.write("video-project/shots/01-a.mp4", "shot-a")
	// Deterministic mtimes: shots/01-a.mp4 newest → draft.mp4 → final.mp4.
	proj := env.projectDir()
	require.NoError(t, os.Chtimes(filepath.Join(proj, "output", "final.mp4"), base.Add(time.Minute), base.Add(time.Minute)))
	require.NoError(t, os.Chtimes(filepath.Join(proj, "output", "draft.mp4"), base.Add(2*time.Minute), base.Add(2*time.Minute)))
	require.NoError(t, os.Chtimes(filepath.Join(proj, "shots", "01-a.mp4"), base.Add(3*time.Minute), base.Add(3*time.Minute)))

	agg, err := env.svc.GetAggregate(env.ctx, env.wsID)
	require.NoError(t, err)
	require.True(t, agg.Exists)
	require.Len(t, agg.Products, 6)
	byKey := videoProjectProductsByKey(t, agg)

	brief := byKey["brief"]
	require.True(t, brief.Present)
	require.Equal(t, "markdown", brief.Kind)
	require.Equal(t, "video-project/directorial-brief.md", brief.File)
	require.Zero(t, brief.Revision)
	require.Empty(t, brief.ReviewStatus)
	require.Empty(t, brief.Error)
	var briefText string
	require.NoError(t, json.Unmarshal(brief.Data, &briefText))
	require.Equal(t, "导演阐述：一支 30 秒的咖啡广告。", briefText)

	storyline := byKey["storyline"]
	require.True(t, storyline.Present)
	require.EqualValues(t, 5, storyline.Revision)
	require.Equal(t, "in-review", storyline.ReviewStatus)
	require.Empty(t, storyline.Error)
	require.NotEmpty(t, storyline.Data)

	// Corrupt JSON: per-entry Chinese error, no data, the rest of the read is fine.
	script := byKey["script"]
	require.True(t, script.Present)
	require.Contains(t, script.Error, "JSON 解析失败")
	require.Empty(t, script.Data)

	require.False(t, byKey["characters"].Present)
	require.False(t, byKey["scenes"].Present)
	require.False(t, byKey["storyboard"].Present)

	require.Len(t, agg.Changes, 2, "newest first")
	require.Equal(t, "chg-20260927-002", agg.Changes[0].ID)
	require.Equal(t, "dispatched", agg.Changes[0].Status)
	require.EqualValues(t, 42, agg.Changes[0].DispatchedToIssue)
	require.Equal(t, "edit", agg.Changes[0].Kind)
	require.Equal(t, "chg-20260927-001", agg.Changes[1].ID)
	require.Equal(t, "annotation", agg.Changes[1].Kind)
	require.Equal(t, "pending", agg.Changes[1].Status)

	require.Len(t, agg.Outputs, 3)
	require.Equal(t, "video-project/shots/01-a.mp4", agg.Outputs[0].Path)
	require.Equal(t, "video-project/output/draft.mp4", agg.Outputs[1].Path)
	require.Equal(t, "video-project/output/final.mp4", agg.Outputs[2].Path)
	require.EqualValues(t, int64(len("shot-a")), agg.Outputs[0].Size)
	_, terr := time.Parse(time.RFC3339, agg.Outputs[0].ModifiedAt)
	require.NoError(t, terr)

	require.Equal(t, 2, agg.Shards.Quotes)
	require.Equal(t, 1, agg.Shards.QC)
}

// TestVideoProjectAggregateMissing: no video-project dir → exists=false with
// empty collections, never a 404.
func TestVideoProjectAggregateMissing(t *testing.T) {
	env := setupVideoProjectEnv(t, false)
	agg, err := env.svc.GetAggregate(env.ctx, env.wsID)
	require.NoError(t, err)
	require.False(t, agg.Exists)
	require.Empty(t, agg.Products)
	require.Empty(t, agg.Changes)
	require.Empty(t, agg.Outputs)
	require.Equal(t, 0, agg.Shards.Quotes)
	require.Equal(t, 0, agg.Shards.QC)
}

// TestVideoProjectSaveProduct covers the happy path (revision bump, client
// revision/updated_at ignored), the 409 concurrency guard, the 400 validation
// paths, markdown saves, and the atomic write (no tmp residue).
func TestVideoProjectSaveProduct(t *testing.T) {
	env := setupVideoProjectEnv(t, false)
	zero, one := int64(0), int64(1)
	var vpErr *service.VideoProjectError

	// Create with expected_revision=0; client-supplied revision/updated_at ignored.
	saved, err := env.svc.SaveProduct(env.ctx, env.wsID, "storyboard",
		`{"revision": 99, "updated_at": "2000-01-01T00:00:00Z", "review_status": "draft", "shots": [{"id": 1}]}`, &zero)
	require.NoError(t, err)
	require.True(t, saved.Present)
	require.EqualValues(t, 1, saved.Revision)
	require.Equal(t, "draft", saved.ReviewStatus)
	require.Empty(t, saved.Error)

	var onDisk struct {
		Revision     int64  `json:"revision"`
		UpdatedAt    string `json:"updated_at"`
		ReviewStatus string `json:"review_status"`
		Shots        []struct {
			ID int `json:"id"`
		} `json:"shots"`
	}
	require.NoError(t, json.Unmarshal([]byte(env.read("video-project/storyboard.json")), &onDisk))
	require.EqualValues(t, 1, onDisk.Revision)
	require.Equal(t, "draft", onDisk.ReviewStatus)
	require.Len(t, onDisk.Shots, 1)
	require.NotEmpty(t, onDisk.UpdatedAt)
	_, terr := time.Parse(time.RFC3339, onDisk.UpdatedAt)
	require.NoError(t, terr)

	// Bump again with the current revision.
	saved, err = env.svc.SaveProduct(env.ctx, env.wsID, "storyboard", env.read("video-project/storyboard.json"), &one)
	require.NoError(t, err)
	require.EqualValues(t, 2, saved.Revision)

	// Stale expected_revision → 409, file untouched.
	before := env.read("video-project/storyboard.json")
	_, err = env.svc.SaveProduct(env.ctx, env.wsID, "storyboard", `{"revision": 0}`, &one)
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusConflict, vpErr.Status)
	require.Contains(t, vpErr.Message, "revision")
	require.Equal(t, before, env.read("video-project/storyboard.json"), "冲突时不得落盘")

	// Invalid JSON → 400 Chinese.
	_, err = env.svc.SaveProduct(env.ctx, env.wsID, "storyboard", `{"revision": `, &one)
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusBadRequest, vpErr.Status)
	require.Contains(t, vpErr.Message, "JSON")

	// Non-object JSON → 400.
	_, err = env.svc.SaveProduct(env.ctx, env.wsID, "scenes", `[1, 2]`, &zero)
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusBadRequest, vpErr.Status)

	// json product without expected_revision → 400.
	_, err = env.svc.SaveProduct(env.ctx, env.wsID, "scenes", `{"revision": 0}`, nil)
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusBadRequest, vpErr.Status)
	require.Contains(t, vpErr.Message, "expected_revision")

	// Unknown key → 400 mentioning the whitelist.
	_, err = env.svc.SaveProduct(env.ctx, env.wsID, "nope", `{}`, &zero)
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusBadRequest, vpErr.Status)
	require.Contains(t, vpErr.Message, "nope")

	// Markdown: no expected_revision required, raw text round-trips.
	md, err := env.svc.SaveProduct(env.ctx, env.wsID, "brief", "# 导演阐述\n基调：轻快", nil)
	require.NoError(t, err)
	require.True(t, md.Present)
	require.Equal(t, "markdown", md.Kind)
	var mdText string
	require.NoError(t, json.Unmarshal(md.Data, &mdText))
	require.Equal(t, "# 导演阐述\n基调：轻快", mdText)
	require.Equal(t, "# 导演阐述\n基调：轻快", env.read("video-project/directorial-brief.md"))

	require.Empty(t, findVideoTmpFiles(t, env.projectDir()), "原子写不得残留 tmp 文件")
}

// TestVideoProjectCreateChange covers the chg-<yyyymmdd>-<seq3> id sequence
// (per-day max + 1), the persisted pending change, and the 400 validation
// paths.
func TestVideoProjectCreateChange(t *testing.T) {
	env := setupVideoProjectEnv(t, false)
	day := time.Now().Format("20060102")
	var vpErr *service.VideoProjectError

	env.write(fmt.Sprintf("video-project/changes/chg-%s-002.json", day),
		fmt.Sprintf(`{"id":"chg-%s-002","target":"x","kind":"edit","content":"y","status":"pending"}`, day))

	chg, err := env.svc.CreateChange(env.ctx, env.wsID, "storyboard.json#shots[0].visual.prompt", "annotation", "镜头再慢一点")
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf("chg-%s-003", day), chg.ID)
	require.Equal(t, "pending", chg.Status)
	require.Zero(t, chg.DispatchedToIssue)
	require.Equal(t, "annotation", chg.Kind)
	_, perr := time.Parse(time.RFC3339, chg.CreatedAt)
	require.NoError(t, perr)

	var parsed service.VideoChange
	require.NoError(t, json.Unmarshal([]byte(env.read("video-project/changes/"+chg.ID+".json")), &parsed))
	require.Equal(t, chg, parsed)

	next, err := env.svc.CreateChange(env.ctx, env.wsID, "script.json", "edit", "换一个开场")
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf("chg-%s-004", day), next.ID, "seq 当天递增")

	agg, err := env.svc.GetAggregate(env.ctx, env.wsID)
	require.NoError(t, err)
	require.Len(t, agg.Changes, 3)

	// Validation: kind whitelist, empty target, empty content.
	_, err = env.svc.CreateChange(env.ctx, env.wsID, "storyboard.json", "note", "x")
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusBadRequest, vpErr.Status)
	require.Contains(t, vpErr.Message, "annotation")

	_, err = env.svc.CreateChange(env.ctx, env.wsID, "   ", "edit", "x")
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusBadRequest, vpErr.Status)

	_, err = env.svc.CreateChange(env.ctx, env.wsID, "storyboard.json", "edit", "  \n ")
	require.ErrorAs(t, err, &vpErr)
	require.Equal(t, http.StatusBadRequest, vpErr.Status)

	require.Empty(t, findVideoTmpFiles(t, env.projectDir()), "原子写不得残留 tmp 文件")
}

// TestVideoProjectAPIContract drives the REST endpoints (plan §4.2) over gin:
// exists=false aggregate (200, empty collections — not 404), a product save
// returning a single product object, 409 on a stale expected_revision and
// change creation.
func TestVideoProjectAPIContract(t *testing.T) {
	env := setupVideoProjectEnv(t, true)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	h := api.NewVideoProjectHandler(env.svc)
	router.GET("/api/sessions/:id/video-project", h.Get)
	router.PUT("/api/sessions/:id/video-project/products/:key", h.PutProduct)
	router.POST("/api/sessions/:id/video-project/changes", h.CreateChange)

	base := func(p string) string {
		return fmt.Sprintf("/api/sessions/%d/video-project%s", env.wsID, p)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, path, nil)
		} else {
			req = httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// exists=false → 200 with empty collections.
	w := do(http.MethodGet, base(""), "")
	require.Equal(t, http.StatusOK, w.Code)
	var empty service.VideoProjectAggregate
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &empty))
	require.False(t, empty.Exists)
	require.Empty(t, empty.Products)
	require.Empty(t, empty.Changes)
	require.Empty(t, empty.Outputs)

	// Product save → 200, single product object, server-owned revision bump.
	w = do(http.MethodPut, base("/products/storyboard"),
		`{"content": "{\"review_status\": \"draft\", \"shots\": []}", "expected_revision": 0}`)
	require.Equal(t, http.StatusOK, w.Code)
	var saved service.VideoProduct
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &saved))
	require.Equal(t, "storyboard", saved.Key)
	require.True(t, saved.Present)
	require.EqualValues(t, 1, saved.Revision)
	require.Equal(t, "draft", saved.ReviewStatus)

	// Stale revision → 409 CONFLICT.
	w = do(http.MethodPut, base("/products/storyboard"), `{"content": "{}", "expected_revision": 0}`)
	require.Equal(t, http.StatusConflict, w.Code)
	var apiErr struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &apiErr))
	require.Equal(t, "CONFLICT", apiErr.Error.Code)
	require.NotEmpty(t, apiErr.Error.Message)

	// Invalid JSON content → 400.
	w = do(http.MethodPut, base("/products/storyboard"), `{"content": "{", "expected_revision": 1}`)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Change creation → 201 + the change object.
	w = do(http.MethodPost, base("/changes"),
		`{"target":"storyboard.json#shots[0].visual.prompt","kind":"annotation","content":"镜头慢一点"}`)
	require.Equal(t, http.StatusCreated, w.Code)
	var chg service.VideoChange
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chg))
	require.True(t, strings.HasPrefix(chg.ID, "chg-"), "got id %q", chg.ID)
	require.Equal(t, "pending", chg.Status)

}
