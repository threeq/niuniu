-- name: ListSessionEnv :many
SELECT * FROM session_env WHERE session_id = ? ORDER BY key;

-- name: GetSessionEnv :many
SELECT * FROM session_env WHERE session_id = ? AND key = ?;

-- name: SetSessionEnv :exec
INSERT INTO session_env (session_id, key, value) VALUES (?, ?, ?)
ON CONFLICT(session_id, key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP;

-- name: DeleteSessionEnv :exec
DELETE FROM session_env WHERE session_id = ? AND key = ?;

-- name: DeleteAllSessionEnv :exec
DELETE FROM session_env WHERE session_id = ?;
