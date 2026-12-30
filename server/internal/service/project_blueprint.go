// Package service: ProjectBlueprintService — persistence + apply logic for
// project blueprints (UI: "项目模板" / project template). A blueprint is a
// reusable snapshot of a project's default scenes (the legacy kanban columns
// were removed with the Issue domain in session unification Phase 3).
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// ErrBlueprintNameExists is returned when a blueprint with the same name already
// exists under the same owner (the per-owner UNIQUE index).
var ErrBlueprintNameExists = errors.New("blueprint name already exists")

const builtinDefaultSlug = "standard-dev"

const builtinOpenSpecSuperpowersSlug = "openspec-superpowers"

const (
	marketingContentFlowSlug = "content-marketing-flow"
	marketingSocialOpsSlug   = "social-weekly-ops"
)

const (
	opsLoopWechatSlug           = "wechat-mp-ops"
	opsLoopContentMarketingSlug = "content-marketing-ops"
)

const blueprintSelectCols = `id, owner_type, owner_id, name, description, content, source, slug, is_default, created_at`

// BlueprintScene is one scene reference inside a blueprint.
type BlueprintScene struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	Source      string `json:"source"`
}

// blueprintContent is the JSON persisted in project_blueprints.content.
// Legacy "columns" keys in existing rows are ignored on decode.
type blueprintContent struct {
	Scenes []BlueprintScene `json:"scenes"`
}

// ProjectBlueprint is the decoded, in-memory view of a blueprint row.
type ProjectBlueprint struct {
	ID          int64
	Owner       OwnerRef
	Name        string
	Description string
	Source      string // 'user' | 'builtin'
	Slug        string
	IsDefault   bool
	Scenes      []BlueprintScene
	CreatedAt   time.Time
}

// ProjectBlueprintService persists and applies project blueprints.
type ProjectBlueprintService struct {
	db *store.DB
	q  *store.Queries
}

func NewProjectBlueprintService(db *sql.DB, q *store.Queries) *ProjectBlueprintService {
	return &ProjectBlueprintService{db: store.Wrap(db), q: q}
}

// SaveFromProject snapshots a project's default scenes into a new user blueprint.
func (s *ProjectBlueprintService) SaveFromProject(ctx context.Context, projectID int64, name, description, ownerType string, ownerID int64) (ProjectBlueprint, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ProjectBlueprint{}, fmt.Errorf("blueprint name is required")
	}
	scenes, err := s.snapshotScenes(ctx, projectID)
	if err != nil {
		return ProjectBlueprint{}, err
	}
	return s.insertUserBlueprint(ctx, OwnerRef{Type: ownerType, ID: ownerID}, name, description, scenes)
}

func (s *ProjectBlueprintService) insertUserBlueprint(ctx context.Context, owner OwnerRef, name, description string, scenes []BlueprintScene) (ProjectBlueprint, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ProjectBlueprint{}, fmt.Errorf("blueprint name is required")
	}
	if scenes == nil {
		scenes = []BlueprintScene{}
	}
	raw, err := json.Marshal(blueprintContent{Scenes: scenes})
	if err != nil {
		return ProjectBlueprint{}, err
	}
	var id int64
	var createdAt time.Time
	err = s.db.QueryRowContext(ctx,
		`INSERT INTO project_blueprints (owner_type, owner_id, name, description, content, source, slug, is_default)
		 VALUES (?, ?, ?, ?, ?, 'user', '', 0) RETURNING id, created_at`,
		owner.Type, owner.ID, name, description, string(raw),
	).Scan(&id, &createdAt)
	if err != nil {
		if isUniqueViolation(err) {
			return ProjectBlueprint{}, fmt.Errorf("%w: %q", ErrBlueprintNameExists, name)
		}
		return ProjectBlueprint{}, err
	}
	return ProjectBlueprint{
		ID: id, Owner: owner, Name: name, Description: description, Source: "user",
		Scenes: scenes, CreatedAt: createdAt,
	}, nil
}

// Create builds a brand-new user template from explicit scenes.
func (s *ProjectBlueprintService) Create(ctx context.Context, owner OwnerRef, name, description string, scenes []BlueprintScene) (ProjectBlueprint, error) {
	return s.insertUserBlueprint(ctx, owner, name, description, scenes)
}

// Update replaces a template's name / description. When replaceScenes is true
// the scenes are replaced with the given list; otherwise the existing scenes
// are kept.
func (s *ProjectBlueprintService) Update(ctx context.Context, id int64, name, description string, scenes []BlueprintScene, replaceScenes bool) (ProjectBlueprint, error) {
	existing, err := s.Get(ctx, id)
	if err != nil {
		return ProjectBlueprint{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ProjectBlueprint{}, fmt.Errorf("blueprint name is required")
	}
	finalScenes := existing.Scenes
	if replaceScenes {
		finalScenes = scenes
		if finalScenes == nil {
			finalScenes = []BlueprintScene{}
		}
	}
	raw, err := json.Marshal(blueprintContent{Scenes: finalScenes})
	if err != nil {
		return ProjectBlueprint{}, err
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE project_blueprints SET name = ?, description = ?, content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		name, description, string(raw), id)
	if err != nil {
		if isUniqueViolation(err) {
			return ProjectBlueprint{}, fmt.Errorf("%w: %q", ErrBlueprintNameExists, name)
		}
		return ProjectBlueprint{}, err
	}
	existing.Name = name
	existing.Description = description
	existing.Scenes = finalScenes
	return existing, nil
}

// Duplicate copies an existing template's scenes into a new user template.
func (s *ProjectBlueprintService) Duplicate(ctx context.Context, id int64, owner OwnerRef, name string) (ProjectBlueprint, error) {
	src, err := s.Get(ctx, id)
	if err != nil {
		return ProjectBlueprint{}, err
	}
	return s.insertUserBlueprint(ctx, owner, name, src.Description, src.Scenes)
}

// ListForOwner returns every blueprint usable by owner: all builtins plus the
// owner's own blueprints.
func (s *ProjectBlueprintService) ListForOwner(ctx context.Context, owner OwnerRef) ([]ProjectBlueprint, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+blueprintSelectCols+` FROM project_blueprints
		 WHERE source = 'builtin' OR (owner_type = ? AND owner_id = ?)
		 ORDER BY is_default DESC, source ASC, created_at ASC, id ASC`,
		owner.Type, owner.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectBlueprints(rows)
}

// Get loads a single blueprint.
func (s *ProjectBlueprintService) Get(ctx context.Context, id int64) (ProjectBlueprint, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+blueprintSelectCols+` FROM project_blueprints WHERE id = ?`, id)
	bp, err := scanBlueprintRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectBlueprint{}, ErrNotFound
	}
	if err != nil {
		return ProjectBlueprint{}, err
	}
	return bp, nil
}

// Delete removes a blueprint by id. Authorization is the handler's job.
func (s *ProjectBlueprintService) Delete(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM project_blueprints WHERE id = ?`, id)
	return err
}

// ResolveDefaultID returns the blueprint id pre-selected when creating a project.
func (s *ProjectBlueprintService) ResolveDefaultID(ctx context.Context, owner OwnerRef) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT b.id FROM default_project_blueprints d
		   JOIN project_blueprints b ON b.id = d.blueprint_id
		  WHERE d.owner_type = ? AND d.owner_id = ?`, owner.Type, owner.ID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	err = s.db.QueryRowContext(ctx,
		`SELECT id FROM project_blueprints WHERE source = 'builtin' AND is_default = 1
		 ORDER BY id ASC LIMIT 1`).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	err = s.db.QueryRowContext(ctx,
		`SELECT id FROM project_blueprints WHERE source = 'builtin' ORDER BY id ASC LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

// SetDefault upserts owner's default-blueprint pointer.
func (s *ProjectBlueprintService) SetDefault(ctx context.Context, owner OwnerRef, blueprintID int64) error {
	bp, err := s.Get(ctx, blueprintID)
	if err != nil {
		return err
	}
	usable := bp.Source == "builtin" || (bp.Owner.Type == owner.Type && bp.Owner.ID == owner.ID)
	if !usable {
		return ErrForbidden
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO default_project_blueprints (owner_type, owner_id, blueprint_id)
		 VALUES (?, ?, ?)
		 ON CONFLICT (owner_type, owner_id)
		 DO UPDATE SET blueprint_id = excluded.blueprint_id, updated_at = CURRENT_TIMESTAMP`,
		owner.Type, owner.ID, blueprintID)
	return err
}

// AttachScenesToProject resolves each blueprint scene under the target project's
// owner and attaches it as a project default.
func (s *ProjectBlueprintService) AttachScenesToProject(ctx context.Context, projectID int64, owner OwnerRef, scenes []BlueprintScene) error {
	pos := int64(0)
	for _, sc := range scenes {
		if sc.Slug == "" {
			continue
		}
		var sceneID int64
		err := s.db.QueryRowContext(ctx,
			`SELECT id FROM scenes WHERE slug = ? AND owner_type = ? AND owner_id = ? LIMIT 1`,
			sc.Slug, owner.Type, owner.ID).Scan(&sceneID)
		if errors.Is(err, sql.ErrNoRows) {
			err = s.db.QueryRowContext(ctx,
				`SELECT id FROM scenes WHERE slug = ? AND source = 'builtin' LIMIT 1`,
				sc.Slug).Scan(&sceneID)
		}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := s.q.AttachProjectDefault(ctx, store.AttachProjectDefaultParams{
			ProjectID: projectID,
			SceneID:   sceneID,
			Position:  pos,
		}); err != nil {
			if isUniqueViolation(err) {
				continue
			}
			return err
		}
		pos++
	}
	return nil
}

// SeedBuiltins inserts the builtin blueprint set the first time none exist.
func (s *ProjectBlueprintService) SeedBuiltins(ctx context.Context) error {
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM project_blueprints WHERE source = 'builtin'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	for _, def := range builtinBlueprintDefs() {
		scenes := def.scenes
		if scenes == nil {
			scenes = []BlueprintScene{}
		}
		raw, err := json.Marshal(blueprintContent{Scenes: scenes})
		if err != nil {
			return err
		}
		isDefault := 0
		if def.slug == builtinDefaultSlug {
			isDefault = 1
		}
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO project_blueprints (owner_type, owner_id, name, description, content, source, slug, is_default)
			 VALUES ('user', 0, ?, ?, ?, 'builtin', ?, ?)`,
			def.name, def.description, string(raw), def.slug, isDefault); err != nil {
			if isUniqueViolation(err) {
				continue
			}
			return err
		}
	}
	return nil
}

// BackfillOpenSpecSuperpowers seeds the openspec-superpowers builtin into
// upgraded DBs once via the migration ledger.
func (s *ProjectBlueprintService) BackfillOpenSpecSuperpowers(ctx context.Context) error {
	return s.backfillSlug(ctx, builtinOpenSpecSuperpowersSlug)
}

// BackfillMarketingBlueprints seeds the marketing/ops builtins into upgraded DBs.
func (s *ProjectBlueprintService) BackfillMarketingBlueprints(ctx context.Context) error {
	for _, slug := range []string{marketingContentFlowSlug, marketingSocialOpsSlug} {
		if err := s.backfillSlug(ctx, slug); err != nil {
			return err
		}
	}
	return nil
}

// BackfillOpsLoopBlueprints seeds the ops-loop loop blueprints into upgraded DBs.
func (s *ProjectBlueprintService) BackfillOpsLoopBlueprints(ctx context.Context) error {
	for _, slug := range []string{opsLoopWechatSlug, opsLoopContentMarketingSlug} {
		if err := s.backfillSlug(ctx, slug); err != nil {
			return err
		}
	}
	return nil
}

func (s *ProjectBlueprintService) backfillSlug(ctx context.Context, slug string) error {
	def, ok := builtinBlueprintDefBySlug(slug)
	if !ok {
		return nil
	}
	scenes := def.scenes
	if scenes == nil {
		scenes = []BlueprintScene{}
	}
	raw, err := json.Marshal(blueprintContent{Scenes: scenes})
	if err != nil {
		return err
	}
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
	insert := fmt.Sprintf(
		`INSERT INTO project_blueprints (owner_type, owner_id, name, description, content, source, slug, is_default)
		 SELECT 'user', 0, %s, %s, %s, 'builtin', %s, 0
		 WHERE NOT EXISTS (SELECT 1 FROM project_blueprints WHERE slug = %s)`,
		q(def.name), q(def.description), q(string(raw)), q(def.slug), q(def.slug),
	)
	return store.EnsureMigration(s.db, "seed_"+strings.ReplaceAll(def.slug, "-", "_")+"_blueprint_v1", insert)
}

func builtinBlueprintDefBySlug(slug string) (builtinBlueprintDef, bool) {
	for _, d := range builtinBlueprintDefs() {
		if d.slug == slug {
			return d, true
		}
	}
	return builtinBlueprintDef{}, false
}

func (s *ProjectBlueprintService) snapshotScenes(ctx context.Context, projectID int64) ([]BlueprintScene, error) {
	rows, err := s.q.ListProjectDefaults(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := []BlueprintScene{}
	for _, r := range rows {
		out = append(out, BlueprintScene{Slug: r.SceneSlug, DisplayName: r.SceneDisplayName, Source: r.SceneSource})
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBlueprintRow(r rowScanner) (ProjectBlueprint, error) {
	var (
		bp        ProjectBlueprint
		ownerType string
		ownerID   int64
		content   string
		isDefault int64
	)
	if err := r.Scan(&bp.ID, &ownerType, &ownerID, &bp.Name, &bp.Description, &content,
		&bp.Source, &bp.Slug, &isDefault, &bp.CreatedAt); err != nil {
		return ProjectBlueprint{}, err
	}
	bp.Owner = OwnerRef{Type: ownerType, ID: ownerID}
	bp.IsDefault = isDefault != 0
	var decoded blueprintContent
	if err := json.Unmarshal([]byte(content), &decoded); err != nil {
		return ProjectBlueprint{}, fmt.Errorf("decode blueprint %d content: %w", bp.ID, err)
	}
	bp.Scenes = decoded.Scenes
	if bp.Scenes == nil {
		bp.Scenes = []BlueprintScene{}
	}
	return bp, nil
}

func collectBlueprints(rows *sql.Rows) ([]ProjectBlueprint, error) {
	out := []ProjectBlueprint{}
	for rows.Next() {
		bp, err := scanBlueprintRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, bp)
	}
	return out, rows.Err()
}

type builtinBlueprintDef struct {
	slug        string
	name        string
	description string
	scenes      []BlueprintScene
}

func builtinBlueprintDefs() []builtinBlueprintDef {
	return []builtinBlueprintDef{
		{slug: builtinDefaultSlug, name: "标准开发流程", description: "标准开发流程模板。"},
		{slug: "simple-kanban", name: "简单看板", description: "最轻量的通用项目模板。"},
		{slug: "bug-tracking", name: "缺陷跟踪", description: "面向缺陷处理流程。"},
		{slug: "content-creation", name: "内容创作", description: "面向写作与内容生产。"},
		{slug: builtinOpenSpecSuperpowersSlug, name: "规格驱动开发（OpenSpec+Superpowers）", description: "融合 OpenSpec 规格链与 Superpowers 的 TDD 与双阶段审查。"},
		{
			slug:        "office-report-ppt",
			name:        "汇报 PPT",
			description: "面向汇报演示文稿（输出 PPT）。",
			scenes:      []BlueprintScene{{Slug: "writing-studio", DisplayName: "写作舱", Source: "builtin"}},
		},
		{
			slug:        "office-weekly-report",
			name:        "数据周报",
			description: "面向周期性数据汇报（输出表格/文档）。",
			scenes:      []BlueprintScene{{Slug: "data-analysis", DisplayName: "数据分析", Source: "builtin"}},
		},
		{
			slug:        "office-poster",
			name:        "海报设计",
			description: "面向海报与视觉物料（输出图片/PDF）。",
			scenes:      []BlueprintScene{{Slug: "media-studio", DisplayName: "媒体舱", Source: "builtin"}},
		},
		{
			slug:        marketingContentFlowSlug,
			name:        "内容营销全流程",
			description: "面向跨境与品牌内容营销的端到端闭环（配「内容营销全流程」场景）。",
			scenes:      []BlueprintScene{{Slug: "content-marketing", DisplayName: "内容营销全流程", Source: "builtin"}},
		},
		{
			slug:        marketingSocialOpsSlug,
			name:        "社媒运营周报",
			description: "面向社媒运营的周期化闭环（配「社媒运营周报」场景）。",
			scenes:      []BlueprintScene{{Slug: "social-ops", DisplayName: "社媒运营周报", Source: "builtin"}},
		},
		{
			slug:        opsLoopWechatSlug,
			name:        "微信公众号运营",
			description: "面向微信公众号运营的端到端闭环（配「微信公众号运营」官方 API 场景）。",
			scenes:      []BlueprintScene{{Slug: "wechat-mp", DisplayName: "微信公众号运营", Source: "builtin"}},
		},
		{
			slug:        opsLoopContentMarketingSlug,
			name:        "内容营销闭环",
			description: "面向内容营销的端到端闭环（配「内容营销全流程」场景）。",
			scenes:      []BlueprintScene{{Slug: "content-marketing", DisplayName: "内容营销全流程", Source: "builtin"}},
		},
	}
}
