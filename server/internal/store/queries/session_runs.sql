-- Session execution runs (formerly bot_runs; session_runs).
-- All comments pure ASCII.

-- name: CreateSessionRun :one
INSERT INTO session_runs (
    bot_id, session_id, project_id, trigger_type, trigger_ref, status,
    input_summary, asset_version_digest, trace_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetSessionRun :one
SELECT * FROM session_runs WHERE id = ?;

-- name: GetSessionRunForOwner :one
SELECT r.* FROM session_runs r
JOIN bots b ON b.id = r.bot_id
WHERE r.id = ? AND b.owner_type = ? AND b.owner_id = ?;

-- name: ListSessionRunsByBot :many
SELECT * FROM session_runs
WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT)
ORDER BY created_at DESC, id DESC;

-- name: ListSessionRunsByBotAndSession :many
SELECT * FROM session_runs
WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT) AND session_id = CAST(sqlc.arg(session_id) AS BIGINT)
ORDER BY created_at DESC, id DESC;

-- name: ListSessionRunsByBotAndStatus :many
SELECT * FROM session_runs
WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT) AND status = CAST(sqlc.arg(status) AS TEXT)
ORDER BY created_at DESC, id DESC;

-- name: ListSessionRunsBySession :many
SELECT * FROM session_runs
WHERE session_id = CAST(sqlc.arg(session_id) AS BIGINT)
ORDER BY created_at DESC, id DESC;

-- name: StartSessionRun :one
UPDATE session_runs
SET status = 'running', started_at = COALESCE(started_at, CURRENT_TIMESTAMP),
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: FinishSessionRun :one
UPDATE session_runs
SET status = ?, finished_at = CURRENT_TIMESTAMP,
    started_at = COALESCE(started_at, CURRENT_TIMESTAMP),
    output_summary = ?, error = ?, cost_usd = ?,
    input_tokens = ?, output_tokens = ?,
    cache_creation_tokens = ?, cache_read_tokens = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: FinishActiveSessionRun :one
UPDATE session_runs
SET status = ?, finished_at = CURRENT_TIMESTAMP,
    started_at = COALESCE(started_at, CURRENT_TIMESTAMP),
    output_summary = ?, error = ?, cost_usd = ?,
    input_tokens = ?, output_tokens = ?,
    cache_creation_tokens = ?, cache_read_tokens = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status NOT IN ('done', 'failed', 'cancelled')
RETURNING *;

-- name: UpdateSessionRun :one
UPDATE session_runs
SET status = ?, output_summary = ?, error = ?, cost_usd = ?,
    input_tokens = ?, output_tokens = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DetachSessionRunsFromSession :exec
UPDATE session_runs
SET session_id = NULL, updated_at = CURRENT_TIMESTAMP
WHERE session_id = ?;
