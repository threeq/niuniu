-- Bot automations, schedules and execution records (design 2026-12-23 section 8 and 10.1).
-- All comments are pure ASCII. Owner-scoped queries always filter by owner_type + owner_id.

-- name: CreateBotAutomation :one
INSERT INTO bot_automations (
    bot_id, owner_type, owner_id, project_id, name,
    schedule_spec, trigger_spec, action_spec, enabled, next_run_at, version
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotAutomation :one
SELECT * FROM bot_automations WHERE id = ?;

-- name: GetBotAutomationForOwner :one
SELECT * FROM bot_automations
WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: ListBotAutomationsByBotForOwner :many
SELECT * FROM bot_automations
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotAutomationsByBotForOwnerAndEnabled :many
SELECT * FROM bot_automations
WHERE bot_id = ? AND owner_type = ? AND owner_id = ? AND enabled = ?
ORDER BY created_at DESC, id DESC;

-- name: ListEnabledBotAutomations :many
SELECT * FROM bot_automations
WHERE enabled = 1
ORDER BY id ASC;

-- name: ListEnabledBotAutomationsByOwner :many
SELECT * FROM bot_automations
WHERE owner_type = ? AND owner_id = ? AND enabled = 1
ORDER BY id ASC;

-- name: UpdateBotAutomation :one
UPDATE bot_automations
SET project_id = ?, name = ?, schedule_spec = ?, trigger_spec = ?,
    action_spec = ?, enabled = ?, next_run_at = ?,
    version = version + 1, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SetBotAutomationEnabled :one
UPDATE bot_automations
SET enabled = ?, next_run_at = ?, version = version + 1, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotAutomationLastRun :one
UPDATE bot_automations
SET last_run_at = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotAutomationRunTimes :one
UPDATE bot_automations
SET last_run_at = ?, next_run_at = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotAutomationNextRun :one
UPDATE bot_automations
SET next_run_at = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DeleteBotAutomation :exec
DELETE FROM bot_automations WHERE id = ?;

-- name: CreateBotAutomationRun :one
INSERT INTO bot_automation_runs (
    automation_id, bot_id, owner_type, owner_id, project_id, trigger_type,
    trigger_ref, idempotency_key, status, source_ref, details, started_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotAutomationRun :one
SELECT * FROM bot_automation_runs WHERE id = ?;

-- name: GetBotAutomationRunForOwner :one
SELECT * FROM bot_automation_runs
WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetBotAutomationRunByIdempotencyKey :one
SELECT * FROM bot_automation_runs
WHERE automation_id = ? AND idempotency_key = ? AND idempotency_key <> ''
ORDER BY id DESC
LIMIT 1;

-- name: ListBotAutomationRunsByAutomationForOwner :many
SELECT * FROM bot_automation_runs
WHERE automation_id = ? AND bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?;

-- name: UpdateBotAutomationRun :one
UPDATE bot_automation_runs
SET status = ?, project_id = ?, task_id = ?, error = ?, hint = ?,
    cost_usd = ?, source_ref = ?, details = ?, finished_at = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: CountBotAutomationRunsSince :one
SELECT COUNT(*) FROM bot_automation_runs
WHERE automation_id = ?
  AND created_at >= ?
  AND status IN ('queued','running','waiting_human','success','failed');

-- name: CountActiveBotAutomationRuns :one
SELECT COUNT(*) FROM bot_automation_runs
WHERE automation_id = ? AND status IN ('queued','running','waiting_human');

-- name: ListBotAutomationRunsSince :many
SELECT * FROM bot_automation_runs
WHERE automation_id = ?
  AND created_at >= ?
ORDER BY created_at ASC, id ASC;

-- name: UpdateBotAutomationRunWaiting :one
UPDATE bot_automation_runs
SET status = ?, task_id = ?, approval_request_id = ?, resume_context = ?,
    details = ?, error = '', hint = '', finished_at = NULL,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: ClaimBotAutomationRunResume :one
UPDATE bot_automation_runs
SET status = 'running', updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status = 'waiting_human'
RETURNING *;

-- name: GetBotAutomationRunByApprovalRequestID :one
SELECT * FROM bot_automation_runs
WHERE approval_request_id = ?
ORDER BY id DESC
LIMIT 1;

-- name: ListBotAutomationRunsByStatus :many
SELECT * FROM bot_automation_runs
WHERE status = ?
ORDER BY id ASC
LIMIT ?;
