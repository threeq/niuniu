-- Bot operational assets, versions and audit events (design 2026-12-23 section 7 and 10.1).
-- All comments are pure ASCII. Owner-scoped queries always filter by owner_type + owner_id.

-- name: CreateBotAsset :one
INSERT INTO bot_assets (
    bot_id, owner_type, owner_id, kind, key, name, description, content,
    scope, project_id, status, locked, current_version, eval_cases, metadata
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotAsset :one
SELECT * FROM bot_assets WHERE id = ?;

-- name: GetBotAssetForOwner :one
SELECT * FROM bot_assets
WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetBotAssetByKindKey :one
SELECT * FROM bot_assets
WHERE bot_id = ? AND kind = ? AND key = ?;

-- name: ListBotAssetsByBotForOwner :many
SELECT * FROM bot_assets
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY kind ASC, key ASC, id ASC;

-- name: UpdateBotAssetContent :one
UPDATE bot_assets
SET content = ?, current_version = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND current_version = ?
RETURNING *;

-- name: UpdateBotAssetMeta :one
UPDATE bot_assets
SET name = ?, description = ?, status = ?, eval_cases = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotAssetMetadata :one
UPDATE bot_assets
SET metadata = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: CreateBotAssetVersion :one
INSERT INTO bot_asset_versions (
    asset_id, bot_id, version, content, diff, summary, author,
    source_type, source_ref, base_version, status, eval_status, eval_result
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListBotAssetVersions :many
SELECT * FROM bot_asset_versions
WHERE asset_id = ?
ORDER BY id DESC;

-- name: ListBotAssetVersionsByBot :many
SELECT * FROM bot_asset_versions
WHERE bot_id = ?
ORDER BY id DESC;

-- name: ListPendingBotAssetVersions :many
SELECT * FROM bot_asset_versions
WHERE bot_id = ? AND status = 'pending'
ORDER BY id ASC;

-- name: GetBotAssetVersion :one
SELECT * FROM bot_asset_versions WHERE id = ?;

-- name: GetAppliedBotAssetVersion :one
SELECT * FROM bot_asset_versions
WHERE asset_id = ? AND version = ? AND status = 'applied';

-- name: ApplyBotAssetVersion :one
UPDATE bot_asset_versions
SET status = 'applied'
WHERE id = ? AND status = 'pending'
RETURNING *;

-- name: UpdateBotAssetVersionStatus :one
UPDATE bot_asset_versions
SET status = ?, eval_status = ?, eval_result = ?
WHERE id = ?
RETURNING *;

-- name: CountRecentBotAssetVersions :one
SELECT COUNT(*) FROM bot_asset_versions
WHERE bot_id = ? AND status IN ('applied', 'pending') AND created_at >= ?;

-- name: CreateBotAuditEvent :one
INSERT INTO bot_audit_events (
    bot_id, owner_type, owner_id, event_type, actor, source_type, source_ref,
    asset_id, asset_kind, asset_key, version, outcome, reason, details
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListBotAuditEvents :many
SELECT * FROM bot_audit_events
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY id DESC
LIMIT ?;

-- name: GetBotAuditEventForOwner :one
SELECT * FROM bot_audit_events
WHERE id = ? AND owner_type = ? AND owner_id = ?;
