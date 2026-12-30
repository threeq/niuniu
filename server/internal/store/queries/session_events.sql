-- Bot task message channel (task #52). All session_comments are pure ASCII.
-- Owner-scoped queries always filter by owner_type + owner_id.

-- name: CreateSessionEvent :one
INSERT INTO session_events (
    bot_id, owner_type, owner_id, session_id, run_id,
    kind, sender_role, content, payload, message_id, thread_id,
    parent_message_id, idempotency_key, delivered_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetSessionEvent :one
SELECT * FROM session_events WHERE id = ?;

-- name: GetSessionEventForOwner :one
SELECT * FROM session_events
WHERE id = ? AND owner_type = ? AND owner_id = ?
LIMIT 1;

-- name: GetSessionEventByIdempotencyKey :one
SELECT * FROM session_events
WHERE session_id = ? AND idempotency_key = ? AND idempotency_key <> ''
LIMIT 1;

-- name: ListSessionEventsByTask :many
SELECT * FROM session_events
WHERE session_id = ? AND bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY id ASC
LIMIT ?;

-- name: ListSessionEventsSince :many
SELECT * FROM session_events
WHERE session_id = ? AND bot_id = ? AND owner_type = ? AND owner_id = ? AND id > ?
ORDER BY id ASC
LIMIT ?;

-- name: GetLatestSessionEventByKind :one
SELECT * FROM session_events
WHERE session_id = ? AND kind = ?
ORDER BY id DESC
LIMIT 1;

-- name: GetLatestSessionProgressMessage :one
SELECT * FROM session_events
WHERE session_id = ? AND kind IN ('progress', 'question', 'result')
ORDER BY id DESC
LIMIT 1;

-- name: MarkSessionEventDelivered :exec
UPDATE session_events
SET delivered_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: MarkSessionEventRead :exec
UPDATE session_events
SET read_at = CURRENT_TIMESTAMP
WHERE id = ? AND read_at IS NULL;

-- name: DeleteSessionEvent :exec
DELETE FROM session_events WHERE id = ?;

-- name: DeleteSessionEventsByTask :exec
DELETE FROM session_events WHERE session_id = ?;

-- name: DeleteSessionEventsByBot :exec
DELETE FROM session_events WHERE bot_id = ?;
