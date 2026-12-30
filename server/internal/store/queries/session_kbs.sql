-- name: CreateSessionKB :one
-- Records an explicit workspace -> KB mount. Unique per (workspace, kb); the
-- dataset_path is the read-only materialized dir inside the workspace tree.
INSERT INTO session_kbs (session_id, kb_id, dataset_path)
VALUES (?, ?, ?) RETURNING *;

-- name: GetSessionKB :one
SELECT * FROM session_kbs WHERE session_id = ? AND kb_id = ?;

-- name: DeleteSessionKBBySessionAndKB :exec
DELETE FROM session_kbs WHERE session_id = ? AND kb_id = ?;

-- name: ListSessionKBsForSession :many
SELECT * FROM session_kbs WHERE session_id = ? ORDER BY created_at ASC;

-- name: ListMountedKBsForSession :many
-- KBs explicitly mounted to a workspace, joined with their dataset_path so the
-- service can expose the read-only dir (and fall back to project-bound KBs when
-- a workspace has no explicit mounts). owner_type/owner_id enforce tenant
-- isolation; a disabled KB is excluded so disabling stops both kb_search and
-- the agent direct-read mount.
SELECT kb.id, kb.name, kb.description, kb.source_kind, kb.source_addr, kb.status,
       wk.dataset_path, wk.created_at
FROM session_kbs wk
JOIN knowledge_bases kb ON kb.id = wk.kb_id
WHERE wk.session_id = ?
  AND kb.owner_type = ?
  AND kb.owner_id = ?
  AND kb.status <> 'disabled'
ORDER BY wk.created_at ASC;