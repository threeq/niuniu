package service_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupBlueprintTest(t *testing.T) (*service.ProjectBlueprintService, *sql.DB, *store.Queries, context.Context) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:?_foreign_keys=ON")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(store.Schema)
	require.NoError(t, err)
	store.Migrate(db)

	q := store.New(db)
	bp := service.NewProjectBlueprintService(db, q)
	return bp, db, q, context.Background()
}

func insertScene(t *testing.T, db *sql.DB, ownerType string, ownerID int64, slug, source string) int64 {
	t.Helper()
	res, err := db.Exec(
		`INSERT INTO scenes (owner_type, owner_id, slug, display_name, description, tags, source, source_slug, definition, content_hash, enabled)
		 VALUES (?, ?, ?, ?, '', '[]', ?, '', '{}', 'h', 1)`,
		ownerType, ownerID, slug, slug, source)
	require.NoError(t, err)
	id, _ := res.LastInsertId()
	return id
}

func createTestProject(t *testing.T, q *store.Queries, ctx context.Context, name string, ownerID int64) store.Project {
	t.Helper()
	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: name, OwnerType: "user", OwnerID: ownerID})
	require.NoError(t, err)
	return p
}

func TestProjectBlueprint_SaveAndApply(t *testing.T) {
	bp, db, q, ctx := setupBlueprintTest(t)
	src := createTestProject(t, q, ctx, "src", 7)
	sceneID := insertScene(t, db, "user", 7, "go-dev", "user")
	_, err := q.AttachProjectDefault(ctx, store.AttachProjectDefaultParams{ProjectID: src.ID, SceneID: sceneID, Position: 0})
	require.NoError(t, err)

	blueprint, err := bp.SaveFromProject(ctx, src.ID, "my-template", "tmpl desc", "user", 7)
	require.NoError(t, err)
	assert.Equal(t, "my-template", blueprint.Name)
	require.Len(t, blueprint.Scenes, 1)
	assert.Equal(t, "go-dev", blueprint.Scenes[0].Slug)

	got, err := bp.Get(ctx, blueprint.ID)
	require.NoError(t, err)
	dst := createTestProject(t, q, ctx, "dst", 7)
	require.NoError(t, bp.AttachScenesToProject(ctx, dst.ID, service.OwnerRef{Type: "user", ID: 7}, got.Scenes))

	defaults, err := q.ListProjectDefaults(ctx, dst.ID)
	require.NoError(t, err)
	require.Len(t, defaults, 1)
	assert.Equal(t, "go-dev", defaults[0].SceneSlug)
}

func TestProjectBlueprint_SceneResolvesBuiltinFallback(t *testing.T) {
	bp, db, q, ctx := setupBlueprintTest(t)
	insertScene(t, db, "user", 0, "ts-react", "builtin")
	dst := createTestProject(t, q, ctx, "p", 9)
	scenes := []service.BlueprintScene{{Slug: "ts-react", DisplayName: "TS", Source: "builtin"}}
	require.NoError(t, bp.AttachScenesToProject(ctx, dst.ID, service.OwnerRef{Type: "user", ID: 9}, scenes))
	defaults, err := q.ListProjectDefaults(ctx, dst.ID)
	require.NoError(t, err)
	require.Len(t, defaults, 1)
	assert.Equal(t, "ts-react", defaults[0].SceneSlug)
}

func TestProjectBlueprint_SceneUnresolvedSkipped(t *testing.T) {
	bp, _, q, ctx := setupBlueprintTest(t)
	dst := createTestProject(t, q, ctx, "p", 5)
	require.NoError(t, bp.AttachScenesToProject(ctx, dst.ID, service.OwnerRef{Type: "user", ID: 5},
		[]service.BlueprintScene{{Slug: "does-not-exist"}}))
	defaults, err := q.ListProjectDefaults(ctx, dst.ID)
	require.NoError(t, err)
	assert.Len(t, defaults, 0)
}

func TestProjectBlueprint_DuplicateNameRejected(t *testing.T) {
	bp, _, q, ctx := setupBlueprintTest(t)
	src := createTestProject(t, q, ctx, "src", 3)
	_, err := bp.SaveFromProject(ctx, src.ID, "dup", "", "user", 3)
	require.NoError(t, err)
	_, err = bp.SaveFromProject(ctx, src.ID, "dup", "", "user", 3)
	require.Error(t, err)
	assert.True(t, errors.Is(err, service.ErrBlueprintNameExists))
}

func TestProjectBlueprint_ListOwnerScoped(t *testing.T) {
	bp, _, q, ctx := setupBlueprintTest(t)
	src := createTestProject(t, q, ctx, "src", 1)
	_, err := bp.SaveFromProject(ctx, src.ID, "user1-tmpl", "", "user", 1)
	require.NoError(t, err)
	list, err := bp.ListForOwner(ctx, service.OwnerRef{Type: "user", ID: 1})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "user1-tmpl", list[0].Name)
	list2, err := bp.ListForOwner(ctx, service.OwnerRef{Type: "user", ID: 2})
	require.NoError(t, err)
	assert.Len(t, list2, 0)
}

func TestProjectBlueprint_SeedAndDefault(t *testing.T) {
	bp, _, _, ctx := setupBlueprintTest(t)
	require.NoError(t, bp.SeedBuiltins(ctx))
	owner := service.OwnerRef{Type: "user", ID: 4}

	list, err := bp.ListForOwner(ctx, owner)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(list), 4)
	for _, b := range list {
		assert.Equal(t, "builtin", b.Source)
	}
	defID, err := bp.ResolveDefaultID(ctx, owner)
	require.NoError(t, err)
	def, err := bp.Get(ctx, defID)
	require.NoError(t, err)
	assert.Equal(t, "standard-dev", def.Slug)
	assert.True(t, def.IsDefault)

	before := len(list)
	require.NoError(t, bp.SeedBuiltins(ctx))
	list2, err := bp.ListForOwner(ctx, owner)
	require.NoError(t, err)
	assert.Len(t, list2, before)

	var simpleID int64
	for _, b := range list {
		if b.Slug == "simple-kanban" {
			simpleID = b.ID
		}
	}
	require.NotZero(t, simpleID)
	require.NoError(t, bp.SetDefault(ctx, owner, simpleID))
	got, err := bp.ResolveDefaultID(ctx, owner)
	require.NoError(t, err)
	assert.Equal(t, simpleID, got)

	otherDef, err := bp.ResolveDefaultID(ctx, service.OwnerRef{Type: "user", ID: 99})
	require.NoError(t, err)
	assert.Equal(t, defID, otherDef)
}

func TestProjectBlueprint_SeedsSceneBuiltins(t *testing.T) {
	bp, _, _, ctx := setupBlueprintTest(t)
	require.NoError(t, bp.SeedBuiltins(ctx))
	owner := service.OwnerRef{Type: "user", ID: 7}
	list, err := bp.ListForOwner(ctx, owner)
	require.NoError(t, err)
	bySlug := map[string]service.ProjectBlueprint{}
	for _, b := range list {
		bySlug[b.Slug] = b
	}
	cases := map[string]string{
		"office-report-ppt":      "writing-studio",
		"office-weekly-report":   "data-analysis",
		"office-poster":          "media-studio",
		"content-marketing-flow": "content-marketing",
		"social-weekly-ops":      "social-ops",
		"wechat-mp-ops":          "wechat-mp",
		"content-marketing-ops":  "content-marketing",
	}
	for slug, sceneSlug := range cases {
		summ, ok := bySlug[slug]
		require.Truef(t, ok, "builtin %q should be seeded", slug)
		require.Lenf(t, summ.Scenes, 1, "%s should snapshot one scene", slug)
		assert.Equal(t, sceneSlug, summ.Scenes[0].Slug)
	}
}

func TestProjectBlueprint_BackfillBlueprints(t *testing.T) {
	bp, db, _, ctx := setupBlueprintTest(t)
	_, err := db.Exec(
		`INSERT INTO project_blueprints (owner_type, owner_id, name, description, content, source, slug, is_default)
		 VALUES ('user', 0, 'legacy', '', '{"columns":[],"scenes":[]}', 'builtin', 'legacy-x', 0)`)
	require.NoError(t, err)
	countBySlug := func(slug string) int {
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM project_blueprints WHERE slug = ?`, slug).Scan(&n))
		return n
	}
	for _, slug := range []string{"content-marketing-flow", "social-weekly-ops"} {
		require.Equal(t, 0, countBySlug(slug))
	}
	require.NoError(t, bp.BackfillMarketingBlueprints(ctx))
	require.NoError(t, bp.BackfillMarketingBlueprints(ctx))
	for _, slug := range []string{"content-marketing-flow", "social-weekly-ops"} {
		assert.Equalf(t, 1, countBySlug(slug), "%s seeded exactly once", slug)
	}
	_, err = db.Exec(`DELETE FROM project_blueprints WHERE slug = 'content-marketing-flow'`)
	require.NoError(t, err)
	require.NoError(t, bp.BackfillMarketingBlueprints(ctx))
	assert.Equal(t, 0, countBySlug("content-marketing-flow"), "user deletion must not be resurrected")

	require.NoError(t, bp.BackfillOpenSpecSuperpowers(ctx))
	assert.Equal(t, 1, countBySlug("openspec-superpowers"))
	require.NoError(t, bp.BackfillOpsLoopBlueprints(ctx))
	assert.Equal(t, 1, countBySlug("wechat-mp-ops"))
	assert.Equal(t, 1, countBySlug("content-marketing-ops"))
}

func TestProjectBlueprint_SetDefaultForbidsForeignUserBlueprint(t *testing.T) {
	bp, _, q, ctx := setupBlueprintTest(t)
	src := createTestProject(t, q, ctx, "src", 1)
	saved, err := bp.SaveFromProject(ctx, src.ID, "u1", "", "user", 1)
	require.NoError(t, err)
	err = bp.SetDefault(ctx, service.OwnerRef{Type: "user", ID: 2}, saved.ID)
	assert.ErrorIs(t, err, service.ErrForbidden)
}

func TestProjectBlueprint_CreateUpdateDuplicate(t *testing.T) {
	bp, _, _, ctx := setupBlueprintTest(t)
	owner := service.OwnerRef{Type: "user", ID: 8}
	created, err := bp.Create(ctx, owner, "my-flow", "desc",
		[]service.BlueprintScene{{Slug: "go-dev", DisplayName: "Go", Source: "builtin"}})
	require.NoError(t, err)
	assert.Equal(t, "user", created.Source)
	require.Len(t, created.Scenes, 1)

	keep, err := bp.Update(ctx, created.ID, "my-flow-keep", "d", nil, false)
	require.NoError(t, err)
	require.Len(t, keep.Scenes, 1, "scenes kept when replaceScenes=false")

	updated, err := bp.Update(ctx, created.ID, "my-flow-2", "desc2", []service.BlueprintScene{}, true)
	require.NoError(t, err)
	assert.Equal(t, "my-flow-2", updated.Name)
	assert.Len(t, updated.Scenes, 0, "scenes replaced (cleared)")

	dup, err := bp.Duplicate(ctx, created.ID, owner, "my-flow-copy")
	require.NoError(t, err)
	assert.NotEqual(t, created.ID, dup.ID)
	assert.Equal(t, "user", dup.Source)
}

func TestProjectBlueprint_CreateAllowsEmptyScenes(t *testing.T) {
	bp, _, _, ctx := setupBlueprintTest(t)
	created, err := bp.Create(ctx, service.OwnerRef{Type: "user", ID: 1}, "x", "", nil)
	require.NoError(t, err)
	assert.Empty(t, created.Scenes)
}

func TestProjectBlueprint_GetNotFound(t *testing.T) {
	bp, _, _, ctx := setupBlueprintTest(t)
	_, err := bp.Get(ctx, 4242)
	assert.True(t, errors.Is(err, service.ErrNotFound))
}
