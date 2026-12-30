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
SELECT * FROM sessions WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT) AND kind = 'main' LIMIT 1;

-- name: CreateSession :one
INSERT INTO sessions (
    owner_type, owner_id, kind, project_id, bot_id, parent_session_id,
    title, goal_condition, contract_json, status, status_reason,
    source, source_ref, auto_start, workspace_owned, path,
    is_temporary, is_studio, cli_type, codex_sandbox_mode, codex_approval_policy,
    mcp_servers, strict_mcp_config, language, env_provider_id, env_provider_group,
    created_by, metadata
) VALUES (
    COALESCE(NULLIF(CAST(sqlc.arg(owner_type) AS TEXT), ''), 'user'), sqlc.arg(owner_id), COALESCE(NULLIF(CAST(sqlc.arg(kind) AS TEXT), ''), 'agent'), sqlc.arg(project_id), sqlc.arg(bot_id), sqlc.arg(parent_session_id),
    sqlc.arg(title), sqlc.arg(goal_condition), sqlc.arg(contract_json), COALESCE(NULLIF(CAST(sqlc.arg(status) AS TEXT), ''), 'queued'), sqlc.arg(status_reason),
    COALESCE(NULLIF(CAST(sqlc.arg(source) AS TEXT), ''), 'user'), sqlc.arg(source_ref), sqlc.arg(auto_start), sqlc.arg(workspace_owned), sqlc.arg(path),
    sqlc.arg(is_temporary), sqlc.arg(is_studio), COALESCE(NULLIF(CAST(sqlc.arg(cli_type) AS TEXT), ''), 'claude'), 'danger-full-access', 'never',
    '[]', 0, CAST(sqlc.arg(language) AS TEXT), sqlc.arg(env_provider_id), '', sqlc.arg(created_by), '{}'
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
WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT) AND kind IN ('agent', 'terminal')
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

-- name: ListSessions :many
-- All non-archived, non-main, non-temporary sessions (generic session list).
SELECT * FROM sessions
WHERE status <> 'archived' AND kind <> 'main' AND is_temporary = 0
ORDER BY last_activity_at DESC, id DESC;

-- name: ListSessionsByBotForOwner :many
SELECT * FROM sessions
WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT) AND owner_type = CAST(sqlc.arg(owner_type) AS TEXT) AND owner_id = CAST(sqlc.arg(owner_id) AS BIGINT) AND kind IN ('agent', 'terminal')
ORDER BY last_activity_at DESC, id DESC;

-- name: ListSessionsByProjectForOwner :many
SELECT * FROM sessions
WHERE project_id = ? AND owner_type = ? AND owner_id = ? AND kind IN ('agent', 'terminal')
ORDER BY last_activity_at DESC, id DESC;

-- name: GetSessionCodexConfig :one
SELECT cli_type, codex_sandbox_mode, codex_approval_policy
FROM sessions WHERE id = ?;

-- name: CountActiveSessionsForBot :one
SELECT CAST(COUNT(*) AS INTEGER) FROM sessions
WHERE bot_id = ? AND status IN ('running', 'waiting_human');

-- name: CountActiveSessionsForOwner :one
SELECT CAST(COUNT(*) AS INTEGER) FROM sessions
WHERE owner_type = ? AND owner_id = ? AND status IN ('running', 'waiting_human');

-- name: ListSessionsByBotAndStatus :many
SELECT * FROM sessions
WHERE bot_id = CAST(sqlc.arg(bot_id) AS BIGINT) AND status = CAST(sqlc.arg(status) AS TEXT)
ORDER BY id ASC;

-- name: UpdateSessionStatusIfIn :execrows
-- Conditional status transition: only applies when the current status matches
-- the expected status. Used by the concurrent-safe state machine.
UPDATE sessions
SET status = ?, status_reason = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status = ?;

-- name: ListArchivedSessions :many
SELECT * FROM sessions
WHERE status = 'archived'
ORDER BY archived_at DESC, id DESC;

-- name: ListProjectSessionsForMessaging :many
SELECT s.id AS session_id, s.title, s.status, s.agent_status, s.kind,
       COALESCE(s.project_id, 0) AS project_id
FROM sessions s
WHERE s.project_id = ? AND s.status NOT IN ('archived', 'done')
ORDER BY s.created_at DESC;
