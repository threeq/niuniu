-- Bot IM chat bindings (design 2026-12-23 section 9 and 10.1).
-- All comments are pure ASCII. Owner-scoped queries join the owning Bot.

-- name: CreateBotChatBinding :one
INSERT INTO bot_chat_bindings (
    bot_id, channel_id, external_chat_id, external_thread_id, purpose,
    default_project_id, allowlist, enabled, status, trigger_mode, reply_policy,
    external_chat_name, external_chat_type, last_message_at, paired_by,
    paired_at, owner_actor_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotChatBinding :one
SELECT * FROM bot_chat_bindings WHERE id = ?;

-- name: GetBotChatBindingForOwner :one
SELECT bcb.* FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
WHERE bcb.id = ? AND bcb.bot_id = ? AND b.owner_type = ? AND b.owner_id = ?;

-- name: ListBotChatBindingsByBotForOwner :many
SELECT bcb.* FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
WHERE bcb.bot_id = ? AND b.owner_type = ? AND b.owner_id = ?
ORDER BY bcb.created_at ASC, bcb.id ASC;

-- name: ListEnabledBotChatBindingsByBotForOwner :many
SELECT bcb.* FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
WHERE bcb.bot_id = ? AND b.owner_type = ? AND b.owner_id = ? AND bcb.enabled = 1
ORDER BY bcb.created_at ASC, bcb.id ASC;

-- name: ListEnabledBotChatBindingsByBotAndPurposeForOwner :many
SELECT bcb.* FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
WHERE bcb.bot_id = ? AND b.owner_type = ? AND b.owner_id = ?
  AND bcb.purpose = ? AND bcb.enabled = 1
ORDER BY bcb.created_at ASC, bcb.id ASC;

-- name: FindBotChatBindingDuplicate :one
SELECT * FROM bot_chat_bindings
WHERE bot_id = ? AND channel_id = ? AND external_chat_id = ?
  AND external_thread_id = ? AND purpose = ?
LIMIT 1;

-- name: ListActiveBotChatBindingsByChat :many
-- All active bindings targeting an exact channel/chat/thread, across every Bot.
-- Used to enforce the same-bot active uniqueness and multi-Bot trigger rules.
SELECT * FROM bot_chat_bindings
WHERE channel_id = ? AND external_chat_id = ? AND external_thread_id = ?
  AND status = 'active'
ORDER BY id ASC;

-- name: ListMatchingBotChatBindingsForInbound :many
-- Enabled bindings whose owning Bot and channel share the same owner. A binding
-- with an empty chat/thread acts as a wildcard for that dimension; exact
-- matches sort ahead of wildcards so specific bindings win.
SELECT bcb.* FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
JOIN im_bot_channels c ON c.id = bcb.channel_id
WHERE bcb.channel_id = sqlc.arg(channel_id)
  AND bcb.enabled = 1
  AND c.owner_type = b.owner_type AND c.owner_id = b.owner_id
  AND (bcb.external_chat_id = '' OR bcb.external_chat_id = sqlc.arg(chat_ext_id))
  AND (bcb.external_thread_id = '' OR bcb.external_thread_id = sqlc.arg(thread_ext_id))
ORDER BY
  CASE WHEN bcb.external_thread_id <> '' THEN 0 ELSE 1 END,
  CASE WHEN bcb.external_chat_id <> '' THEN 0 ELSE 1 END,
  bcb.id ASC;

-- name: UpdateBotChatBinding :one
UPDATE bot_chat_bindings
SET external_chat_id = ?, external_thread_id = ?, purpose = ?,
    default_project_id = ?, allowlist = ?, enabled = ?,
    status = ?, trigger_mode = ?, reply_policy = ?,
    external_chat_name = ?, external_chat_type = ?,
    paired_by = ?, paired_at = ?, owner_actor_id = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND bot_id = ?
RETURNING *;

-- name: SetBotChatBindingEnabled :one
UPDATE bot_chat_bindings
SET enabled = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND bot_id = ?
RETURNING *;

-- name: SetBotChatBindingStatus :one
UPDATE bot_chat_bindings
SET status = ?, enabled = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND bot_id = ?
RETURNING *;

-- name: SetBotChatBindingPaired :one
-- Record the pairing actor identity (Owner's IM actor id) on first pairing
-- without overwriting an already-recorded value.
UPDATE bot_chat_bindings
SET owner_actor_id = CASE WHEN owner_actor_id = '' THEN ? ELSE owner_actor_id END,
    paired_by = COALESCE(paired_by, ?),
    paired_at = COALESCE(paired_at, CURRENT_TIMESTAMP),
    updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND bot_id = ?
RETURNING *;

-- name: TouchBotChatBindingLastMessage :exec
UPDATE bot_chat_bindings
SET last_message_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DeleteBotChatBinding :exec
DELETE FROM bot_chat_bindings WHERE id = ? AND bot_id = ?;

-- name: ListAllMatchingBotChatBindingsForInbound :many
-- Every binding (enabled or disabled) matching the channel/chat/thread. Used to
-- decide whether a chat is Bot-managed at all: a disabled binding must block the
-- legacy im_bot_chats fallback rather than silently re-enabling project routing.
SELECT bcb.* FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
JOIN im_bot_channels c ON c.id = bcb.channel_id
WHERE bcb.channel_id = sqlc.arg(channel_id)
  AND c.owner_type = b.owner_type AND c.owner_id = b.owner_id
  AND (bcb.external_chat_id = '' OR bcb.external_chat_id = sqlc.arg(chat_ext_id))
  AND (bcb.external_thread_id = '' OR bcb.external_thread_id = sqlc.arg(thread_ext_id))
ORDER BY
  CASE WHEN bcb.external_thread_id <> '' THEN 0 ELSE 1 END,
  CASE WHEN bcb.external_chat_id <> '' THEN 0 ELSE 1 END,
  bcb.id ASC;

-- name: CountDistinctBotsBoundToOwnerChat :one
-- Number of distinct Bots bound to the same external chat/thread across all of
-- an owner's channels. >1 means a multi-Bot group, where non-notify bindings
-- must be mention/observe (never always).
SELECT COUNT(DISTINCT bcb.bot_id) FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
JOIN im_bot_channels c ON c.id = bcb.channel_id
WHERE b.owner_type = sqlc.arg(owner_type) AND b.owner_id = sqlc.arg(owner_id)
  AND c.owner_type = b.owner_type AND c.owner_id = b.owner_id
  AND bcb.enabled = 1
  AND bcb.status <> 'disabled'
  AND bcb.purpose <> 'notify'
  AND (bcb.external_chat_id = '' OR bcb.external_chat_id = sqlc.arg(chat_ext_id))
  AND (bcb.external_thread_id = '' OR bcb.external_thread_id = sqlc.arg(thread_ext_id));
