-- name: ListSessionSessionSchedules :many
SELECT * FROM session_schedules
WHERE session_id = ?
ORDER BY created_at ASC;

-- name: GetSessionSchedule :one
SELECT * FROM session_schedules WHERE id = ?;

-- name: CreateSessionSchedule :one
INSERT INTO session_schedules (session_id, name, default_message, schedule_type, cron_expr, run_at, action_kind)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateSessionSchedule :exec
UPDATE session_schedules
SET name = ?, default_message = ?, schedule_type = ?, cron_expr = ?, run_at = ?, action_kind = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DeleteSessionSchedule :exec
DELETE FROM session_schedules WHERE id = ?;

-- name: PruneOrphanedSessionSessionSessionSchedules :exec
-- Delete schedules whose workspace no longer exists (avoids FK errors from scheduler).
DELETE FROM session_schedules WHERE session_id NOT IN (SELECT id FROM sessions);

-- name: ToggleSessionSchedule :exec
UPDATE session_schedules
SET enabled = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: MarkSessionScheduleFired :exec
UPDATE session_schedules
SET fired_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: MarkSessionScheduleRan :exec
UPDATE session_schedules
SET last_run_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DisableSessionSchedule :exec
UPDATE session_schedules
SET enabled = 0, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DisableSessionSessionSchedulesBySession :exec
UPDATE session_schedules
SET enabled = 0, updated_at = CURRENT_TIMESTAMP
WHERE session_id = ?;

-- name: ListEnabledSessionSessionSchedules :many
SELECT * FROM session_schedules
WHERE enabled = 1;

-- name: ListUnfiredOnceSessionSessionSchedules :many
SELECT * FROM session_schedules
WHERE enabled = 1 AND schedule_type = 'once' AND fired_at IS NULL;

-- name: ListAllSessionSessionSchedulesWithSession :many
SELECT ws.*, w.title AS workspace_name, w.status AS workspace_status
FROM session_schedules ws
JOIN sessions w ON w.id = ws.session_id
ORDER BY ws.session_id, ws.created_at ASC;

-- name: CountEnabledSessionSessionSchedulesBySession :many
SELECT session_id, COUNT(*) AS count
FROM session_schedules
WHERE enabled = 1
GROUP BY session_id;
