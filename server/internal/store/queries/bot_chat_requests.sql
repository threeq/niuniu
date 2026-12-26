-- Bot-first inbound chat admission requests (task #23).
-- All comments are pure ASCII. Owner-scoped queries join the owning channel.

-- name: CreateBotChatRequest :one
INSERT INTO bot_chat_requests (
    channel_id, external_chat_id, external_thread_id, external_chat_name,
    external_chat_type, sender_ext_id, sender_name, sample_message, status
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotChatRequestByChat :one
SELECT * FROM bot_chat_requests
WHERE channel_id = ? AND external_chat_id = ? AND external_thread_id = ?;

-- name: GetBotChatRequest :one
SELECT * FROM bot_chat_requests WHERE id = ?;

-- name: GetBotChatRequestForOwner :one
SELECT r.* FROM bot_chat_requests r
JOIN im_bot_channels c ON c.id = r.channel_id
WHERE r.id = ? AND c.owner_type = ? AND c.owner_id = ?;

-- name: ListBotChatRequestsByChannel :many
SELECT * FROM bot_chat_requests WHERE channel_id = ? ORDER BY created_at ASC, id ASC;

-- name: ListPendingBotChatRequestsByOwner :many
SELECT r.* FROM bot_chat_requests r
JOIN im_bot_channels c ON c.id = r.channel_id
WHERE c.owner_type = ? AND c.owner_id = ? AND r.status = 'pending'
ORDER BY r.created_at ASC, r.id ASC;

-- name: UpdateBotChatRequestSample :one
UPDATE bot_chat_requests
SET sample_message = ?, sender_ext_id = ?, sender_name = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SetBotChatRequestStatus :one
UPDATE bot_chat_requests
SET status = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DeleteBotChatRequest :exec
DELETE FROM bot_chat_requests WHERE id = ?;
