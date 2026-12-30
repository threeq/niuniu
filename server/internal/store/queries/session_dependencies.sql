-- Bot task DAG dependencies (task #54).
-- All session_comments are pure ASCII. Every query is owner/bot scoped by the caller.

-- name: CreateSessionDependency :one
INSERT INTO session_dependencies (
    bot_id, owner_type, owner_id, session_id, depends_on_session_id, on_failure, created_by
) VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListSessionDependenciesByTask :many
SELECT * FROM session_dependencies
WHERE session_id = ?
ORDER BY id ASC;

-- name: ListSessionDependenciesByBot :many
SELECT * FROM session_dependencies
WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT)
ORDER BY id ASC;

-- name: ListSessionDependents :many
SELECT * FROM session_dependencies
WHERE depends_on_session_id = ?
ORDER BY id ASC;

-- name: UpdateSessionDependenciesOnFailure :exec
UPDATE session_dependencies
SET on_failure = ?
WHERE session_id = ?;

-- name: DeleteSessionDependenciesByTask :exec
DELETE FROM session_dependencies
WHERE session_id = ?;

-- name: DeleteSessionDependenciesForTask :exec
DELETE FROM session_dependencies
WHERE session_id = ? OR depends_on_session_id = ?;
