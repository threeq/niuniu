-- name: CreateSessionShare :one
INSERT INTO session_shares (session_id, token_hash, password_hash, expires_at, created_by, allow_chat)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateSessionShareAllowChat :exec
UPDATE session_shares
SET allow_chat = ?
WHERE id = ? AND session_id = ?;

-- name: ListSessionSharesBySession :many
SELECT * FROM session_shares
WHERE session_id = ?
ORDER BY created_at DESC, id DESC;

-- name: GetSessionShareByTokenHash :one
SELECT * FROM session_shares
WHERE token_hash = ?;

-- name: GetSessionShare :one
SELECT * FROM session_shares
WHERE id = ? AND session_id = ?;

-- name: RevokeSessionShare :exec
UPDATE session_shares
SET revoked_at = CURRENT_TIMESTAMP
WHERE id = ? AND session_id = ? AND revoked_at IS NULL;

-- name: TouchSessionShareAccess :exec
UPDATE session_shares
SET last_access_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DeleteExpiredSessionShares :exec
-- Retention sweep: rows already past their expiry (plus a grace window so the
-- owner still sees recently-expired shares in the list) are physical-deleted.
DELETE FROM session_shares
WHERE expires_at < ?;
