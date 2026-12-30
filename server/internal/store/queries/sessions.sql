-- Unified Session model (docs/architecture/session-model-unification.md).
-- All comments must be pure ASCII. Owner-scoped queries filter by owner_type +
-- owner_id. status values: queued/running/needs_review/waiting_human/attention/
-- blocked/done/failed/cancelled/archived. kind values: main/agent/terminal.

-- name: GetSession :one
SELECT * FROM sessions WHERE id = ?;

-- name: GetSessionForOwner :one
SELECT * FROM sessions WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetSessionProjectID :one
SELECT project_id FROM sessions WHERE id = ? AND project_id IS NOT NULL;

-- name: GetMainSessionByBot :one
SELECT * FROM sessions WHERE bot_id = ? AND kind = 'main' LIMIT 1;

-- name: CreateSession :one
INSERT INTO sessions (
    owner_type, owner_id, kind, project_id, bot_id, parent_session_id,
    title, goal_condition, contract_json, status, status_reason,
    source, source_ref, auto_start, workspace_owned, path,
    is_temporary, is_studio, cli_type, codex_sandbox_mode, codex_approval_policy,
    mcp_servers, strict_mcp_config, language, env_provider_id, env_provider_group,
    created_by, metadata
) VALUES (
    ?, ?, ?, ?, ?, ?,
    ?, ?, ?, ?, ?,
    ?, ?, ?, ?, ?,
    ?, ?, COALESCE(NULLIF(CAST(sqlc.arg(cli_type) AS TEXT), ''), 'claude'), 'danger-full-access', 'never',
    '[]', 0, CAST(sqlc.arg(language) AS TEXT), ?, '', ?, '{}'
)
RETURNING *;

-- name: ListSessionsByOwner :many
SELECT * FROM sessions
WHERE owner_type = ? AND owner_id = ?
  AND status <> 'archived' AND kind <> 'main'
ORDER BY last_activity_at DESC, id DESC;

-- name: ListSessionsByBot :many
-- Bot task list: main conversation excluded, project + unbound tasks included.
SELECT * FROM sessions
WHERE bot_id = ? AND kind IN ('agent', 'terminal')
ORDER BY last_activity_at DESC, id DESC;

-- name: ListSessionsByProject :many
-- Project area list: main conversation excluded, grouped by bot_id in the UI.
SELECT * FROM sessions
WHERE project_id = CAST(sqlc.arg(project_id) AS BIGINT) AND kind IN ('agent', 'terminal')
ORDER BY last_activity_at DESC, id DESC;

-- name: ListArchivedSessionsByOwner :many
SELECT * FROM sessions
WHERE owner_type = ? AND owner_id = ? AND status = 'archived'
ORDER BY archived_at DESC, id DESC;

-- name: ListSessionsForCleanup :many
-- Project auto-cleanup candidates: done (completed) and queued (not started).
-- Excludes main, archived, Bot sessions, active/attention/failed/cancelled rows.
SELECT s.id AS session_id,
       s.status,
       s.agent_status,
       s.agent_runtime_status,
       s.updated_at,
       st.last_activity_at
FROM sessions s
LEFT JOIN session_stats st ON st.session_id = s.id
WHERE s.project_id = CAST(sqlc.arg(project_id) AS BIGINT)
  AND s.kind IN ('agent', 'terminal')
  AND s.bot_id IS NULL
  AND s.is_temporary = 0
  AND s.path <> ''
  AND (
        s.status = 'done'
        OR (
            s.status = 'queued'
            AND s.status_reason = ''
            AND NOT EXISTS (SELECT 1 FROM session_runs r WHERE r.session_id = s.id)
            AND NOT EXISTS (SELECT 1 FROM session_messages m WHERE m.session_id = s.id)
        )
      )
ORDER BY s.id;

-- name: ListSessionsForExpiry :many
-- Global expiry sweeper candidates: all live non-main non-archived sessions.
SELECT s.id AS session_id,
       COALESCE(s.project_id, 0) AS project_id,
       s.status,
       s.agent_status,
       s.agent_runtime_status,
       s.updated_at,
       st.last_activity_at
FROM sessions s
LEFT JOIN session_stats st ON st.session_id = s.id
WHERE s.status NOT IN ('archived', 'cancelled')
  AND s.is_temporary = 0
  AND s.kind <> 'main'
  AND s.bot_id IS NULL
  AND s.path <> '';

-- name: UpdateSessionTitle :exec
UPDATE sessions SET title = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionStatus :one
UPDATE sessions
SET status = ?, status_reason = '', last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateSessionStatusConditional :execrows
UPDATE sessions
SET status = ?, status_reason = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status = ?;

-- name: UpdateSessionStatusAndReason :one
UPDATE sessions
SET status = ?, status_reason = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateSessionPath :one
UPDATE sessions SET path = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: UpdateSessionGoalCondition :exec
UPDATE sessions SET goal_condition = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionContract :exec
UPDATE sessions SET contract_json = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionMetadata :exec
UPDATE sessions SET metadata = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionSource :exec
UPDATE sessions SET source = ?, source_ref = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionParent :exec
UPDATE sessions SET parent_session_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionProject :one
UPDATE sessions SET project_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: UpdateSessionBot :one
UPDATE sessions SET bot_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: UpdateSessionKind :one
UPDATE sessions SET kind = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: SetSessionAutoStart :exec
UPDATE sessions SET auto_start = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionAgentStatus :exec
UPDATE sessions SET agent_pid = ?, agent_status = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionAgentRuntime :exec
UPDATE sessions SET agent_session_id = ?, agent_runtime_status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionMcpServers :exec
UPDATE sessions SET mcp_servers = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: UpdateSessionStrictMCP :exec
UPDATE sessions SET strict_mcp_config = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: SetSessionEnvProvider :exec
UPDATE sessions SET env_provider_id = ?, env_provider_group = '', updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: SetSessionEnvProviderGroup :exec
UPDATE sessions SET env_provider_group = ?, env_provider_id = NULL, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: SetSessionActiveEnvProvider :exec
UPDATE sessions SET active_env_provider_name = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: SetSessionCodexSandbox :exec
UPDATE sessions SET codex_sandbox_mode = ?, codex_approval_policy = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: SetSessionStudio :exec
UPDATE sessions SET is_studio = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: ArchiveSession :one
UPDATE sessions
SET status = 'archived', archived_at = CURRENT_TIMESTAMP, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: ArchiveSessionClearingPath :exec
UPDATE sessions
SET status = 'archived', archived_at = CURRENT_TIMESTAMP, path = '', updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: RestoreSession :one
UPDATE sessions
SET status = ?, archived_at = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: TouchSessionActivity :exec
UPDATE sessions SET last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = ?;

-- name: UpdateSessionSessionUser :exec
UPDATE sessions SET current_session_user_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: CountSessionsByStatus :many
SELECT status, CAST(COUNT(*) AS INTEGER) AS count
FROM sessions
WHERE owner_type = ? AND owner_id = ? AND kind <> 'main'
GROUP BY status;

-- name: CountSessionsByStatusForProject :many
SELECT status, CAST(COUNT(*) AS INTEGER) AS count
FROM sessions
WHERE project_id = CAST(sqlc.arg(project_id) AS BIGINT) AND kind <> 'main'
GROUP BY status;
