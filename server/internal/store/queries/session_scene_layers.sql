-- name: ListLayersForSession :many
SELECT * FROM session_scene_layers
WHERE session_id = ?
ORDER BY position ASC;

-- name: SessionGetBaseLayer :one
SELECT * FROM session_scene_layers
WHERE session_id = ? AND is_base = 1
LIMIT 1;

-- name: SessionInsertBaseLayer :exec
-- Insert a base layer row. Callers must check for existence first via
-- GetBaseLayer or use UpdateBaseLayer for re-saves.
--
-- NOTE: a single-statement ON CONFLICT(session_id) WHERE is_base = 1 ...
-- DO UPDATE upsert was attempted (partial-index conflict target supported
-- by SQLite 3.24+ and PG), but sqlc v1.30.0's query parser fails on the
-- partial-WHERE clause. Splitting into InsertBaseLayer + UpdateBaseLayer
-- per plan Sec 1.8 fallback. Service code (BasePromotion) is responsible for
-- the SELECT-then-insert-or-update sequence inside a tx.
INSERT INTO session_scene_layers
  (session_id, scene_id, position, is_base, base_definition)
VALUES (?, NULL, 0, 1, ?);

-- name: SessionUpdateBaseLayer :exec
UPDATE session_scene_layers
SET base_definition = ?, updated_at = CURRENT_TIMESTAMP
WHERE session_id = ? AND is_base = 1;

-- name: SessionAttachLayer :one
INSERT INTO session_scene_layers
  (session_id, scene_id, position, is_base, base_definition)
VALUES (?, ?, ?, 0, '')
RETURNING id, session_id, scene_id, position, is_base, base_definition,
          created_at, updated_at;

-- name: SessionUpdateLayerPosition :exec
UPDATE session_scene_layers
SET position = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND is_base = 0;

-- name: SessionDetachLayer :exec
DELETE FROM session_scene_layers WHERE id = ? AND is_base = 0;

-- name: SessionNextLayerPosition :one
SELECT COALESCE(MAX(position), 0) + 1 AS next_pos
FROM session_scene_layers
WHERE session_id = ?;
