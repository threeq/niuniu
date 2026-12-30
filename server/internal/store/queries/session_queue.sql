-- name: ListSessionSessionSessionQueueItems :many
SELECT * FROM session_queue
WHERE session_id = ?
ORDER BY position ASC;

-- name: GetSessionSessionQueueItem :one
SELECT * FROM session_queue WHERE id = ?;

-- name: CreateSessionSessionQueueItem :one
INSERT INTO session_queue (session_id, content, position, source, attachments)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: GetMaxSessionQueuePosition :one
SELECT CAST(COALESCE(MAX(position), 0) AS REAL) AS max_position
FROM session_queue
WHERE session_id = ?;

-- name: GetMinSessionQueuePosition :one
SELECT CAST(COALESCE(MIN(position), 0) AS REAL) AS min_position
FROM session_queue
WHERE session_id = ?;

-- name: UpdateSessionSessionQueueItemContent :exec
UPDATE session_queue
SET content = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND session_id = ?;

-- name: UpdateSessionSessionQueueItemPosition :exec
UPDATE session_queue
SET position = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND session_id = ?;

-- name: DeleteSessionSessionQueueItem :exec
DELETE FROM session_queue WHERE id = ? AND session_id = ?;

-- name: SessionDequeueMessage :one
DELETE FROM session_queue
WHERE id = (
    SELECT wq.id FROM session_queue wq
    WHERE wq.session_id = ?
    ORDER BY wq.position ASC
    LIMIT 1
)
RETURNING *;

-- name: CountSessionSessionSessionQueueItems :one
SELECT COUNT(*) AS count FROM session_queue
WHERE session_id = ?;

-- name: SessionHasRetryItem :one
SELECT COUNT(*) AS count FROM session_queue
WHERE session_id = ? AND source = 'retry';
