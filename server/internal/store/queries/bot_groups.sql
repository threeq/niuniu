-- Bot discussion groups, members, messages and audit (W1 Bot<->Bot collaboration).
-- All comments here are pure ASCII. Owner-scoped queries always filter by owner_type + owner_id.

-- name: CreateBotGroup :one
INSERT INTO bot_groups (
    owner_type, owner_id, name, description, created_by, status, settings
) VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotGroup :one
SELECT * FROM bot_groups WHERE id = ?;

-- name: GetBotGroupForOwner :one
SELECT * FROM bot_groups WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetBotGroupByNameForOwner :one
SELECT * FROM bot_groups WHERE owner_type = ? AND owner_id = ? AND name = ?;

-- name: ListBotGroupsByOwner :many
SELECT * FROM bot_groups
WHERE owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotGroupsByOwnerAndStatus :many
SELECT * FROM bot_groups
WHERE owner_type = ? AND owner_id = ? AND status = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotGroupsForBot :many
SELECT g.id, g.owner_type, g.owner_id, g.name, g.description, g.created_by,
       g.status, g.settings, g.created_at, g.updated_at,
       (SELECT COUNT(*) FROM bot_group_members cm WHERE cm.group_id = g.id) AS member_count
FROM bot_group_members m
JOIN bot_groups g ON g.id = m.group_id
WHERE m.bot_id = ? AND m.enabled = 1
  AND g.owner_type = ? AND g.owner_id = ?
ORDER BY g.created_at DESC, g.id DESC;

-- name: UpdateBotGroup :one
UPDATE bot_groups
SET name = ?, description = ?, status = ?, settings = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DeleteBotGroup :exec
DELETE FROM bot_groups WHERE id = ?;

-- name: ListBotGroupMembers :many
SELECT m.id, m.group_id, m.bot_id, m.role, m.enabled, m.joined_at, m.created_at,
       b.name AS bot_name, b.avatar AS bot_avatar, b.status AS bot_status,
       b.owner_type AS bot_owner_type, b.owner_id AS bot_owner_id
FROM bot_group_members m
JOIN bots b ON b.id = m.bot_id
WHERE m.group_id = ?
ORDER BY m.id ASC;

-- name: GetBotGroupMember :one
SELECT * FROM bot_group_members WHERE id = ?;

-- name: GetBotGroupMemberByBot :one
SELECT * FROM bot_group_members WHERE group_id = ? AND bot_id = ?;

-- name: CountBotGroupMembers :one
SELECT COUNT(*) FROM bot_group_members WHERE group_id = ?;

-- name: AddBotGroupMember :one
INSERT INTO bot_group_members (group_id, bot_id, role, enabled)
VALUES (?, ?, ?, ?)
RETURNING *;

-- name: RemoveBotGroupMember :exec
DELETE FROM bot_group_members WHERE group_id = ? AND bot_id = ?;

-- name: RemoveAllBotGroupMembersForBot :exec
DELETE FROM bot_group_members WHERE bot_id = ?;

-- name: DeleteBotGroupMembers :exec
DELETE FROM bot_group_members WHERE group_id = ?;

-- name: CreateBotGroupMessage :one
INSERT INTO bot_group_messages (
    group_id, sender_type, sender_bot_id, sender_user_id, to_bot_id,
    kind, parent_message_id, content, metadata, idempotency_key
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotGroupMessage :one
SELECT * FROM bot_group_messages WHERE id = ?;

-- name: GetBotGroupMessageByIdempotencyKey :one
SELECT * FROM bot_group_messages
WHERE group_id = ? AND idempotency_key = ? AND idempotency_key <> ''
ORDER BY id DESC
LIMIT 1;

-- name: ListBotGroupMessages :many
SELECT m.id, m.group_id, m.sender_type, m.sender_bot_id, m.sender_user_id,
       m.to_bot_id, m.kind, m.parent_message_id, m.content, m.metadata,
       m.idempotency_key, m.created_at,
       COALESCE(sb.name, '') AS sender_bot_name,
       COALESCE(tb.name, '') AS target_bot_name
FROM bot_group_messages m
LEFT JOIN bots sb ON sb.id = m.sender_bot_id
LEFT JOIN bots tb ON tb.id = m.to_bot_id
WHERE m.group_id = ? AND m.id < ?
ORDER BY m.id DESC
LIMIT ?;

-- name: DeleteBotGroupMessages :exec
DELETE FROM bot_group_messages WHERE group_id = ?;

-- name: DetachBotGroupMessagesFromBot :exec
UPDATE bot_group_messages SET sender_bot_id = NULL WHERE sender_bot_id = ?;

-- name: DetachBotGroupMessagesToBot :exec
UPDATE bot_group_messages SET to_bot_id = NULL WHERE to_bot_id = ?;

-- name: CreateBotGroupAuditEvent :one
INSERT INTO bot_group_audit_events (
    owner_type, owner_id, group_id, actor_type, actor_user_id, actor_bot_id,
    event_type, outcome, bot_id, reason, details
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListBotGroupAuditEvents :many
SELECT * FROM bot_group_audit_events
WHERE owner_type = ? AND owner_id = ? AND group_id = ?
ORDER BY id DESC
LIMIT ?;
