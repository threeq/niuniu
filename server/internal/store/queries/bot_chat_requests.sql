-- Bot IM chat pairing requests. All comments here are pure ASCII.
-- A pending request represents an unpaired chat/thread that sent an inbound
-- message; approving it creates a Bot chat binding.

-- name: CreateBotChatRequest :one
INSERT INTO bot_chat_requests (
    owner_type, owner_id, channel_id, external_chat_id, external_thread_id,
    chat_name, chat_type, actor_ext_id, sample_message, status
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotChatRequest :one
SELECT * FROM bot_chat_requests WHERE id = ?;

-- name: GetBotChatRequestForOwner :one
SELECT * FROM bot_chat_requests
WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetBotChatRequestByChat :one
SELECT * FROM bot_chat_requests
WHERE channel_id = ? AND external_chat_id = ? AND external_thread_id = ?;

-- name: ListBotChatRequestsByOwner :many
SELECT * FROM bot_chat_requests
WHERE owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotChatRequestsByOwnerAndStatus :many
SELECT * FROM bot_chat_requests
WHERE owner_type = ? AND owner_id = ? AND status = ?
ORDER BY created_at DESC, id DESC;

-- name: UpdateBotChatRequestPending :one
UPDATE bot_chat_requests
SET chat_name = ?, chat_type = ?, actor_ext_id = ?, sample_message = ?,
    status = 'pending', approved_bot_id = NULL, approved_binding_id = NULL,
    approved_by = NULL, rejected_by = NULL, decided_at = NULL,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: ApproveBotChatRequest :one
UPDATE bot_chat_requests
SET status = 'approved', approved_bot_id = ?, approved_binding_id = ?,
    approved_by = ?, decided_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status = 'pending'
RETURNING *;

-- name: RejectBotChatRequest :one
UPDATE bot_chat_requests
SET status = 'rejected', rejected_by = ?, decided_at = CURRENT_TIMESTAMP,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status = 'pending'
RETURNING *;

-- name: UpdateBotChatRequestStatus :one
UPDATE bot_chat_requests
SET status = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;
