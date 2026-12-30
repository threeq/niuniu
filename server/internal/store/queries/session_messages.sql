-- name: CreateSessionMessage :exec
INSERT INTO session_messages (id, session_id, role, content, message_id, event_type, tool_name, tool_input, tool_use_id, is_error, cost_usd, num_turns, duration_ms, input_tokens, output_tokens, attachments, agent_id, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP);

-- name: ListSessionMessages :many
SELECT * FROM session_messages
WHERE session_id = ?
ORDER BY created_at ASC, id ASC
LIMIT ? OFFSET ?;

-- name: ListSessionMessagesLatest :many
SELECT * FROM (
    SELECT * FROM session_messages
    WHERE session_id = ?
    ORDER BY created_at DESC, id DESC
    LIMIT ?
) ORDER BY created_at ASC, id ASC;

-- name: ListSessionMessagesBefore :many
SELECT * FROM (
    SELECT am.* FROM session_messages am
    WHERE am.session_id = ?
      AND (am.created_at < (SELECT am2.created_at FROM session_messages am2 WHERE am2.id = ?)
           OR (am.created_at = (SELECT am2.created_at FROM session_messages am2 WHERE am2.id = ?) AND am.id < ?))
    ORDER BY am.created_at DESC, am.id DESC
    LIMIT ?
) ORDER BY created_at ASC, id ASC;

-- name: ListSessionMessagesAfter :many
SELECT am.* FROM session_messages am
WHERE am.session_id = ?
  AND (am.created_at > (SELECT am2.created_at FROM session_messages am2 WHERE am2.id = ?)
       OR (am.created_at = (SELECT am2.created_at FROM session_messages am2 WHERE am2.id = ?) AND am.id > ?))
ORDER BY am.created_at ASC, am.id ASC
LIMIT ?;

-- name: CountSessionMessages :one
SELECT COUNT(*) FROM session_messages
WHERE session_id = ?;

-- name: GetSessionMessage :one
SELECT * FROM session_messages
WHERE id = ?;

-- name: GetLastSessionMessage :one
SELECT * FROM session_messages
WHERE session_id = ?
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: ListSessionMessagesByAgent :many
SELECT * FROM session_messages
WHERE session_id = ? AND agent_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?;

-- name: PruneSessionMessages :exec
-- Delete messages older than cutoff for archived sessions (retention policy).
DELETE FROM session_messages
WHERE session_id IN (SELECT id FROM sessions WHERE status = 'archived')
  AND session_messages.created_at < ?;

-- name: PruneOrphanedSessionMessages :exec
-- Delete session_messages whose workspace no longer exists.
-- Handles rows left behind by older versions where foreign_keys was disabled.
DELETE FROM session_messages WHERE session_id NOT IN (SELECT id FROM sessions);

-- name: SearchSessionIDsByUserContentForOwners :many
-- Distinct workspace IDs (within the caller's accessible scope) that contain at
-- least one user-authored chat message whose text content matches the keyword.
-- role='user' selects messages the human sent (assistant/tool output excluded);
-- event_type='text' skips tool_use/thinking/system rows. No ESCAPE clause (sqlc
-- parser limitation); user wildcards %,_ match as SQL wildcards (same as user
-- search). Caller pre-narrows scope via authz to avoid cross-owner leaks.
SELECT DISTINCT w.id
FROM session_messages m
JOIN sessions w ON w.id = m.session_id
WHERE w.status <> 'archived'
  AND w.kind <> 'main'
  AND m.role = 'user'
  AND m.event_type = 'text'
  AND LOWER(m.content) LIKE LOWER(?)
  AND ((w.owner_type = 'user' AND w.owner_id = ?)
    OR (w.owner_type = 'org'  AND w.owner_id IN (sqlc.slice('org_ids'))))
ORDER BY w.id;

-- name: SessionLatestMessagePerAgent :many
SELECT am.*
FROM session_messages am
WHERE am.session_id = ?
  AND am.agent_id IS NOT NULL
  AND am.id = (
    SELECT am2.id FROM session_messages am2
    WHERE am2.session_id = am.session_id
      AND am2.agent_id = am.agent_id
    ORDER BY am2.created_at DESC, am2.id DESC
    LIMIT 1
  );

