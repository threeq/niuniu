-- Bot four-scope memory queries (design 2026-12-23 section 6 and 10.1).
-- All comments are pure ASCII. Owner-scoped queries always filter by
-- owner_type + owner_id.

-- name: CreateBotMemory :one
INSERT INTO bot_memories (
    bot_id, owner_type, owner_id, scope, scope_id, kind, content, confidence,
    source_type, source_ref, credential_ref, trust_level, version, dedup_key, expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotMemory :one
SELECT * FROM bot_memories WHERE id = ?;

-- name: GetBotMemoryForOwner :one
SELECT * FROM bot_memories
WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: ListBotMemoriesByBotForOwner :many
SELECT * FROM bot_memories
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY updated_at DESC, id DESC;

-- name: ListActiveBotMemoriesByScope :many
SELECT * FROM bot_memories
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
  AND scope = ? AND scope_id = ?
  AND deleted_at IS NULL
  AND superseded_by IS NULL
  AND expired_at IS NULL
ORDER BY confidence DESC, updated_at DESC, id DESC;

-- name: GetActiveBotMemoryByDedupKey :one
SELECT * FROM bot_memories
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
  AND scope = ? AND scope_id = ? AND dedup_key = ?
  AND deleted_at IS NULL
  AND superseded_by IS NULL
  AND expired_at IS NULL
ORDER BY id DESC
LIMIT 1;

-- name: UpdateBotMemoryContent :one
UPDATE bot_memories
SET kind = ?, content = ?, confidence = ?, source_type = ?, source_ref = ?,
    credential_ref = ?, trust_level = ?, expires_at = ?, dedup_key = ?,
    version = version + 1, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotMemoryTrustLevel :exec
UPDATE bot_memories
SET trust_level = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: UpdateBotMemoryConfidence :one
UPDATE bot_memories
SET confidence = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SupersedeBotMemory :exec
UPDATE bot_memories
SET superseded_by = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DeleteBotMemory :exec
UPDATE bot_memories
SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: RestoreBotMemory :one
UPDATE bot_memories
SET deleted_at = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: TouchBotMemoryLastUsed :exec
UPDATE bot_memories
SET last_used_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: TouchBotMemoriesLastUsed :exec
-- Batched form of TouchBotMemoryLastUsed so retrieval updates every selected
-- memory in a single statement instead of one write per row.
UPDATE bot_memories
SET last_used_at = CURRENT_TIMESTAMP
WHERE id IN (sqlc.slice('ids'));

-- name: ExpireBotMemory :exec
UPDATE bot_memories
SET expired_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND expired_at IS NULL;

-- name: ExpireDueBotMemories :execrows
UPDATE bot_memories
SET expired_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
  AND deleted_at IS NULL
  AND expired_at IS NULL
  AND expires_at IS NOT NULL
  AND expires_at <= CURRENT_TIMESTAMP;

-- name: RestoreBotMemoryMaintenanceState :one
UPDATE bot_memories
SET superseded_by = ?, expired_at = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: RestoreBotMemorySnapshot :one
UPDATE bot_memories
SET kind = ?, content = ?, confidence = ?, source_type = ?, source_ref = ?,
    credential_ref = ?, dedup_key = ?, expires_at = ?, expired_at = ?,
    superseded_by = ?, deleted_at = ?,
    version = version + 1, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: ListBotMemoryVersions :many
SELECT * FROM bot_memory_versions
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY version DESC;

-- name: GetBotMemoryVersionForOwner :one
SELECT * FROM bot_memory_versions
WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetLatestBotMemoryVersion :one
SELECT * FROM bot_memory_versions
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY version DESC
LIMIT 1;

-- name: CreateBotMemoryVersion :one
INSERT INTO bot_memory_versions (
    bot_id, owner_type, owner_id, version, kind, summary, diff,
    before_snapshot, after_snapshot, author, source_type, source_ref,
    base_version, status
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;
