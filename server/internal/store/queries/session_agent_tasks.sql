-- name: SessionGetLatestBatchId :one
SELECT batch_id FROM session_agent_tasks
WHERE session_id = ? AND batch_id != ''
ORDER BY created_at DESC
LIMIT 1;

-- name: ListSessionTasksByBatch :many
SELECT * FROM session_agent_tasks
WHERE session_id = ? AND batch_id = ?
AND status != 'deleted'
ORDER BY created_at ASC;

-- name: UpsertSessionTask :one
INSERT INTO session_agent_tasks (
    session_id, agent_task_id, subject, description,
    active_form, status, phase, message_id, batch_id, harness_run_id, started_at, completed_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (session_id, agent_task_id) DO UPDATE SET
    subject = excluded.subject,
    description = excluded.description,
    active_form = excluded.active_form,
    status = excluded.status,
    phase = excluded.phase,
    message_id = excluded.message_id,
    started_at = COALESCE(excluded.started_at, session_agent_tasks.started_at),
    completed_at = excluded.completed_at,
    updated_at = CURRENT_TIMESTAMP
RETURNING *;

-- name: SessionInterruptInProgressTasks :exec
UPDATE session_agent_tasks
SET status = 'interrupted', updated_at = CURRENT_TIMESTAMP
WHERE session_id = ? AND status = 'in_progress';

-- name: SessionInterruptInProgressTasksByBatch :exec
UPDATE session_agent_tasks
SET status = 'interrupted', updated_at = CURRENT_TIMESTAMP
WHERE session_id = ? AND batch_id = ? AND status = 'in_progress';

-- name: UpdateSessionTaskByAgent :one
-- CAST() forces sqlc to generate string-typed params instead of interface{}
UPDATE session_agent_tasks SET
    subject = CASE WHEN CAST(sqlc.arg(new_subject) AS TEXT) != '' THEN CAST(sqlc.arg(new_subject) AS TEXT) ELSE subject END,
    active_form = CASE WHEN CAST(sqlc.arg(new_active_form) AS TEXT) != '' THEN CAST(sqlc.arg(new_active_form) AS TEXT) ELSE active_form END,
    status = CAST(sqlc.arg(new_status) AS TEXT),
    started_at = CASE WHEN CAST(sqlc.arg(new_status) AS TEXT) = 'in_progress' AND started_at IS NULL THEN CURRENT_TIMESTAMP ELSE started_at END,
    completed_at = CASE WHEN CAST(sqlc.arg(new_status) AS TEXT) = 'completed' THEN CURRENT_TIMESTAMP ELSE completed_at END,
    updated_at = CURRENT_TIMESTAMP
WHERE session_id = sqlc.arg(session_id) AND agent_task_id = CAST(sqlc.arg(agent_task_id) AS TEXT)
RETURNING *;

-- name: SessionListInProgressTasks :many
SELECT * FROM session_agent_tasks
WHERE session_id = ? AND status = 'in_progress';

-- name: SessionGetLatestBatchTaskStats :one
SELECT
  COUNT(*) as total,
  SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END) as completed
FROM session_agent_tasks
WHERE session_id = ? AND batch_id = ? AND status != 'deleted';

-- name: SessionGetInProgressTaskActiveForm :one
SELECT active_form FROM session_agent_tasks
WHERE session_id = ? AND batch_id = ? AND status = 'in_progress'
LIMIT 1;

-- name: GetLatestBatchTaskStatsForSessions :many
-- Batched form of GetLatestBatchId + GetLatestBatchTaskStats +
-- GetInProgressTaskActiveForm for the workspace sidebar. For every listed
-- workspace it picks the most recent non-empty batch (ROW_NUMBER window) and
-- returns that batch's task totals plus one in-progress active_form, in a
-- single query instead of up to three per workspace.
WITH ranked AS (
  SELECT
    session_agent_tasks.session_id AS session_id,
    session_agent_tasks.batch_id AS batch_id,
    ROW_NUMBER() OVER (PARTITION BY session_agent_tasks.session_id ORDER BY session_agent_tasks.created_at DESC) AS rn
  FROM session_agent_tasks
  WHERE session_agent_tasks.session_id IN (sqlc.slice('workspace_ids')) AND session_agent_tasks.batch_id != ''
),
latest AS (
  SELECT ranked.session_id AS session_id, ranked.batch_id AS batch_id
  FROM ranked
  WHERE ranked.rn = 1
)
SELECT
  l.session_id,
  COUNT(*) AS total,
  SUM(CASE WHEN t.status = 'completed' THEN 1 ELSE 0 END) AS completed,
  MAX(CASE WHEN t.status = 'in_progress' THEN t.active_form ELSE NULL END) AS active_form
FROM latest l
JOIN session_agent_tasks t
  ON t.session_id = l.session_id AND t.batch_id = l.batch_id AND t.status != 'deleted'
GROUP BY l.session_id;

-- name: SessionMarkBatchTasksDeletedExcept :exec
-- Marks every non-deleted task in (session_id, batch_id) whose
-- agent_task_id is NOT in keep_ids as 'deleted'. Used by handleTodoWrite to
-- reconcile a TodoWrite array (which is the full desired state) against
-- previously-recorded tasks for the same batch.
UPDATE session_agent_tasks
SET status = 'deleted', updated_at = CURRENT_TIMESTAMP
WHERE session_id = ?
  AND batch_id = ?
  AND status != 'deleted'
  AND agent_task_id NOT IN (sqlc.slice('keep_ids'));
