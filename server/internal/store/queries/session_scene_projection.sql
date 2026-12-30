-- name: SessionGetProjection :one
SELECT * FROM session_scene_projection WHERE session_id = ?;

-- name: SessionUpsertProjection :exec
-- Cached projection per workspace. PRIMARY KEY is session_id so a vanilla
-- ON CONFLICT (session_id) DO UPDATE is sqlc-safe (no partial-index conflict
-- target, unlike session_scene_layers; see InsertBaseLayer header).
INSERT INTO session_scene_projection
  (session_id, digest, projected_definition, missing_credentials,
   install_failures, restart_required, hot_applied_at, recomputed_at)
VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
ON CONFLICT (session_id) DO UPDATE SET
  digest = excluded.digest,
  projected_definition = excluded.projected_definition,
  missing_credentials = excluded.missing_credentials,
  install_failures = excluded.install_failures,
  restart_required = excluded.restart_required,
  hot_applied_at = excluded.hot_applied_at,
  recomputed_at = CURRENT_TIMESTAMP;

-- name: SessionSetDismissedPlugins :exec
-- Overwrites the per-workspace dismissed plugin source list. Only touches the
-- dismissed_plugins column so a concurrent UpsertProjection (recompute) does
-- not clobber it, and vice versa. Requires the projection row to already
-- exist (it does whenever the banner is showing).
UPDATE session_scene_projection SET dismissed_plugins = ? WHERE session_id = ?;

-- name: SessionDeleteProjection :exec
DELETE FROM session_scene_projection WHERE session_id = ?;
