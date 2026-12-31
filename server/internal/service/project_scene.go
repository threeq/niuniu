package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// ErrSceneNotFound is returned when an explicitly requested project scene id
// does not exist.
var ErrSceneNotFound = errors.New("scene not found")

// ProjectSceneService resolves and attaches a project's default scenes. The
// project_default_scenes relation is the single source of truth: new sessions
// created under the project prefill from it.
type ProjectSceneService struct {
	db *store.DB
}

func NewProjectSceneService(db *sql.DB) *ProjectSceneService {
	return &ProjectSceneService{db: store.Wrap(db)}
}

// ResolveIDsBySlug maps each slug to a scene accessible under owner (owner's
// own scene first, then builtin fallback). Unknown slugs are skipped.
func (s *ProjectSceneService) ResolveIDsBySlug(ctx context.Context, owner OwnerRef, slugs []string) ([]int64, error) {
	ids := make([]int64, 0, len(slugs))
	seen := make(map[string]bool, len(slugs))
	for _, raw := range slugs {
		slug := strings.TrimSpace(raw)
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		var sceneID int64
		err := s.db.QueryRowContext(ctx,
			`SELECT id FROM scenes WHERE slug = ? AND owner_type = ? AND owner_id = ? LIMIT 1`,
			slug, owner.Type, owner.ID).Scan(&sceneID)
		if errors.Is(err, sql.ErrNoRows) {
			err = s.db.QueryRowContext(ctx,
				`SELECT id FROM scenes WHERE slug = ? AND source = 'builtin' LIMIT 1`,
				slug).Scan(&sceneID)
		}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, sceneID)
	}
	return ids, nil
}

// AttachScenesBySlug resolves slugs and attaches them as project defaults,
// skipping slugs that no longer resolve or scenes already attached.
func (s *ProjectSceneService) AttachScenesBySlug(ctx context.Context, projectID int64, owner OwnerRef, slugs []string) error {
	ids, err := s.ResolveIDsBySlug(ctx, owner, slugs)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := attachSceneIDsTx(ctx, tx, projectID, ids, true); err != nil {
		return err
	}
	return tx.Commit()
}

// attachSceneIDsTx attaches sceneIDs to projectID inside tx, preserving order
// and skipping scenes already attached. When skipMissing is false a missing
// scene id returns ErrSceneNotFound (letting the caller roll back the tx).
func attachSceneIDsTx(ctx context.Context, tx *store.Tx, projectID int64, sceneIDs []int64, skipMissing bool) error {
	qtx := tx.Queries()
	existing, err := qtx.ListProjectDefaults(ctx, projectID)
	if err != nil {
		return err
	}
	attached := make(map[int64]bool, len(existing))
	for _, row := range existing {
		attached[row.SceneID] = true
	}
	pos, err := qtx.NextProjectDefaultPosition(ctx, projectID)
	if err != nil {
		return err
	}
	seen := make(map[int64]bool, len(sceneIDs))
	for _, sceneID := range sceneIDs {
		if sceneID <= 0 || seen[sceneID] {
			continue
		}
		seen[sceneID] = true
		if attached[sceneID] {
			continue
		}
		if _, err := qtx.GetScene(ctx, sceneID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				if skipMissing {
					continue
				}
				return ErrSceneNotFound
			}
			return err
		}
		if _, err := qtx.AttachProjectDefault(ctx, store.AttachProjectDefaultParams{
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
