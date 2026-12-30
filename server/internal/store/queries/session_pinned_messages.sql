-- name: ListSessionSessionPinnedMessages :many
SELECT * FROM session_pinned_messages
WHERE session_id = ?
ORDER BY created_at ASC, id ASC;

-- name: CreateSessionPinnedMessage :one
-- Upsert: re-pinning the same message refreshes the captured preview/role.
INSERT INTO session_pinned_messages (session_id, message_id, role, preview)
VALUES (?, ?, ?, ?)
ON CONFLICT (session_id, message_id) DO UPDATE SET
    role = excluded.role,
    preview = excluded.preview
RETURNING *;

-- name: DeleteSessionPinnedMessage :exec
DELETE FROM session_pinned_messages
WHERE id = ? AND session_id = ?;
