-- Bot data model (bots + bot_projects). Main sessions live in sessions
-- (kind='main', bot_id=?, project_id NULL), not on a bots.main_workspace_id
-- column. Query methods use the *Record suffix so the staging legacy query
-- surface (STAGING, Phase 1) keeps the old names until Phase 2 removes it.
-- All comments pure ASCII.

-- name: CreateBotRecord :one
INSERT INTO bots (
    owner_type, owner_id, name, description, avatar,
    default_project_id, status, settings
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotRecord :one
SELECT * FROM bots WHERE id = ?;

-- name: GetBotRecordForOwner :one
SELECT * FROM bots WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetBotRecordByMainSession :one
SELECT b.* FROM bots b
JOIN sessions s ON s.bot_id = b.id AND s.kind = 'main'
WHERE s.id = ?
LIMIT 1;

-- name: ListBotRecordsByOwner :many
SELECT * FROM bots
WHERE owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotRecordsByOwnerAndStatus :many
SELECT * FROM bots
WHERE owner_type = ? AND owner_id = ? AND status = ?
ORDER BY created_at DESC, id DESC;

-- name: UpdateBotRecord :one
UPDATE bots
SET name = ?, description = ?, avatar = ?, default_project_id = ?,
    status = ?, settings = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotRecordStatus :one
UPDATE bots SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: UpdateBotRecordDefaultProject :one
UPDATE bots SET default_project_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: DeleteBotRecord :exec
DELETE FROM bots WHERE id = ?;

-- name: UpsertBotProjectLink :one
INSERT INTO bot_projects (bot_id, project_id, is_default, role)
VALUES (?, ?, ?, ?)
ON CONFLICT(bot_id, project_id) DO UPDATE SET
    is_default = excluded.is_default,
    role = excluded.role
RETURNING *;

-- name: GetBotProjectLink :one
SELECT * FROM bot_projects WHERE bot_id = ? AND project_id = ?;

-- name: ListBotProjectsForBot :many
SELECT bp.bot_id, bp.project_id, bp.is_default, bp.role, bp.created_at,
       p.name AS project_name, p.description AS project_description, p.status AS project_status
FROM bot_projects bp
JOIN projects p ON p.id = bp.project_id
WHERE bp.bot_id = ?
ORDER BY bp.is_default DESC, bp.created_at ASC, bp.project_id ASC;

-- name: ListBotProjectsByProjectLink :many
SELECT * FROM bot_projects WHERE project_id = ? ORDER BY created_at ASC, bot_id ASC;

-- name: RemoveBotProjectLink :exec
DELETE FROM bot_projects WHERE bot_id = ? AND project_id = ?;

-- name: ClearBotProjectDefaultsLink :exec
UPDATE bot_projects SET is_default = 0 WHERE bot_id = ?;

-- name: SetBotProjectDefaultLink :exec
UPDATE bot_projects SET is_default = 1 WHERE bot_id = ? AND project_id = ?;
