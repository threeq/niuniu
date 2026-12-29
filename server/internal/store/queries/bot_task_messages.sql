-- Bot task message channel (task #52). All comments are pure ASCII.
-- Owner-scoped queries always filter by owner_type + owner_id.

-- name: CreateBotTaskMessage :one
INSERT INTO bot_task_messages (
    bot_id, owner_type, owner_id, task_id, task_run_id,
    kind, sender_role, content, payload, message_id, thread_id,
    parent_message_id, idempotency_key, delivered_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotTaskMessage :one
SELECT * FROM bot_task_messages WHERE id = ?;

-- name: GetBotTaskMessageForOwner :one
SELECT * FROM bot_task_messages
WHERE id = ? AND owner_type = ? AND owner_id = ?
LIMIT 1;

-- name: GetBotTaskMessageByIdempotencyKey :one
SELECT * FROM bot_task_messages
WHERE task_id = ? AND idempotency_key = ? AND idempotency_key <> ''
LIMIT 1;

-- name: ListBotTaskMessagesByTask :many
SELECT * FROM bot_task_messages
WHERE task_id = ? AND bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY id ASC
LIMIT ?;

-- name: ListBotTaskMessagesSince :many
SELECT * FROM bot_task_messages
WHERE task_id = ? AND bot_id = ? AND owner_type = ? AND owner_id = ? AND id > ?
ORDER BY id ASC
LIMIT ?;

-- name: GetLatestBotTaskMessageByKind :one
SELECT * FROM bot_task_messages
WHERE task_id = ? AND kind = ?
ORDER BY id DESC
LIMIT 1;

-- name: GetLatestBotTaskProgressMessage :one
SELECT * FROM bot_task_messages
WHERE task_id = ? AND kind IN ('progress', 'question', 'result')
ORDER BY id DESC
LIMIT 1;

-- name: MarkBotTaskMessageDelivered :exec
UPDATE bot_task_messages
SET delivered_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: MarkBotTaskMessageRead :exec
UPDATE bot_task_messages
SET read_at = CURRENT_TIMESTAMP
WHERE id = ? AND read_at IS NULL;

-- name: DeleteBotTaskMessage :exec
DELETE FROM bot_task_messages WHERE id = ?;

-- name: DeleteBotTaskMessagesByTask :exec
DELETE FROM bot_task_messages WHERE task_id = ?;

-- name: DeleteBotTaskMessagesByBot :exec
DELETE FROM bot_task_messages WHERE bot_id = ?;
