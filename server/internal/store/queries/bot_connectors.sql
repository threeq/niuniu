-- Bot connector bindings (design 2026-12-23 section 3.3 and Phase 4).
-- All comments are pure ASCII. Owner-scoped queries join the owning Bot.

-- name: CreateBotConnector :one
INSERT INTO bot_connectors (
    bot_id, kind, key, name, description, target_ref, credential_ref,
    allowed_operations, approval_mode, enabled, metadata
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotConnector :one
SELECT * FROM bot_connectors WHERE id = ?;

-- name: GetBotConnectorForOwner :one
SELECT c.* FROM bot_connectors c
JOIN bots b ON b.id = c.bot_id
WHERE c.id = ? AND c.bot_id = ? AND b.owner_type = ? AND b.owner_id = ?;

-- name: GetBotConnectorByKey :one
SELECT * FROM bot_connectors WHERE bot_id = ? AND key = ?;

-- name: ListBotConnectorsByBotForOwner :many
SELECT c.* FROM bot_connectors c
JOIN bots b ON b.id = c.bot_id
WHERE c.bot_id = ? AND b.owner_type = ? AND b.owner_id = ?
ORDER BY c.created_at ASC, c.id ASC;

-- name: ListEnabledBotConnectorsByBotForOwner :many
SELECT c.* FROM bot_connectors c
JOIN bots b ON b.id = c.bot_id
WHERE c.bot_id = ? AND b.owner_type = ? AND b.owner_id = ? AND c.enabled = 1
ORDER BY c.created_at ASC, c.id ASC;

-- name: UpdateBotConnector :one
UPDATE bot_connectors
SET kind = ?, name = ?, description = ?, target_ref = ?, credential_ref = ?,
    allowed_operations = ?, approval_mode = ?, metadata = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND bot_id = ?
RETURNING *;

-- name: SetBotConnectorEnabled :one
UPDATE bot_connectors
SET enabled = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND bot_id = ?
RETURNING *;

-- name: DeleteBotConnector :exec
DELETE FROM bot_connectors WHERE id = ? AND bot_id = ?;

-- name: GetBotConnectorCredentialOwner :one
SELECT id, owner_type, owner_id, provider FROM external_provider_credentials
WHERE id = ?;
