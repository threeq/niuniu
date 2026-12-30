-- name: GetSessionLocalRunner :one
SELECT * FROM session_local_runner WHERE session_id = ?;

-- name: UpsertSessionLocalRunner :one
INSERT INTO session_local_runner (
    session_id, local_dir, prompt_snippet, allowed_commands, always_allow_persist, updated_at
) VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
ON CONFLICT (session_id) DO UPDATE SET
    local_dir = excluded.local_dir,
    prompt_snippet = excluded.prompt_snippet,
    allowed_commands = excluded.allowed_commands,
    always_allow_persist = excluded.always_allow_persist,
    updated_at = CURRENT_TIMESTAMP
RETURNING *;

-- name: DeleteSessionLocalRunner :exec
DELETE FROM session_local_runner WHERE session_id = ?;
