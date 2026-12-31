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

-- name: ListBotAutomationsByOwner :many
SELECT * FROM bot_automations
WHERE owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotAutomationsByOwnerAndEnabled :many
SELECT * FROM bot_automations
WHERE owner_type = ? AND owner_id = ? AND enabled = ?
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
    trigger_ref, idempotency_key, status, source_ref, details, started_at, attempts
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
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
SET status = ?, project_id = ?, session_id = ?, error = ?, hint = ?,
    cost_usd = ?, input_tokens = ?, output_tokens = ?,
    cache_creation_tokens = ?, cache_read_tokens = ?,
    source_ref = ?, details = ?, finished_at = ?,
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
SET status = ?, session_id = ?, approval_request_id = ?, resume_context = ?,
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
-- name: UpdateBotAutomationRunUsage :one
UPDATE bot_automation_runs
SET cost_usd = ?, input_tokens = ?, output_tokens = ?,
    cache_creation_tokens = ?, cache_read_tokens = ?,
    details = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: RetryBotAutomationRun :one
UPDATE bot_automation_runs
SET status = 'running', error = '', hint = '', session_id = NULL,
    cost_usd = 0, input_tokens = 0, output_tokens = 0,
    cache_creation_tokens = 0, cache_read_tokens = 0,
    attempts = attempts + 1, started_at = CURRENT_TIMESTAMP,
    finished_at = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: ListBotAutomationRunsByTaskID :many
SELECT * FROM bot_automation_runs
WHERE session_id = ?
ORDER BY id DESC;

-- name: CountActiveBotAutomationTasks :one
SELECT COUNT(*) FROM sessions t
JOIN bot_automation_runs r ON r.session_id = t.id
WHERE r.automation_id = ?
  AND t.kind IN ('agent','terminal')
  AND t.status IN ('queued','running','waiting_human');

-- name: CountActiveBotAutomationSteps :one
SELECT COUNT(*) FROM session_agent_tasks wt
JOIN sessions t ON t.id = wt.session_id
JOIN bot_automation_runs r ON r.session_id = t.id
WHERE r.automation_id = ?
  AND wt.status = 'in_progress'
  AND t.status NOT IN ('queued','running','waiting_human');

-- name: CreateBotAutomationDeadLetter :one
INSERT INTO bot_automation_dead_letters (
    automation_id, bot_id, owner_type, owner_id, trigger_type, trigger_ref,
    event_kind, event_source_ref, idempotency_key, payload, error, attempts,
    status, last_attempt_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'dead', ?)
RETURNING *;

-- name: GetBotAutomationDeadLetter :one
SELECT * FROM bot_automation_dead_letters WHERE id = ?;

-- name: GetBotAutomationDeadLetterByIdempotencyKey :one
SELECT * FROM bot_automation_dead_letters
WHERE automation_id = ? AND idempotency_key = ? AND idempotency_key <> ''
ORDER BY id DESC
LIMIT 1;

-- name: UpdateBotAutomationDeadLetterFailure :one
UPDATE bot_automation_dead_letters
SET error = ?, attempts = ?, last_attempt_at = ?, status = 'dead', updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: ListBotAutomationDeadLettersByBotForOwner :many
SELECT * FROM bot_automation_dead_letters
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?;

-- name: ListBotAutomationDeadLettersByAutomation :many
SELECT * FROM bot_automation_dead_letters
WHERE automation_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?;

-- name: MarkBotAutomationDeadLetterReplayed :one
UPDATE bot_automation_dead_letters
SET status = 'replayed', replayed_run_id = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: MarkBotAutomationDeadLetterDiscarded :one
UPDATE bot_automation_dead_letters
SET status = 'discarded', updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: CountActiveBotAutomationRunsWithoutTask :one
SELECT COUNT(*) FROM bot_automation_runs r
WHERE r.automation_id = ?
  AND r.status IN ('queued','running')
  AND (r.session_id IS NULL OR NOT EXISTS (
      SELECT 1 FROM sessions t
      WHERE t.id = r.session_id
        AND t.status IN ('queued','running','waiting_human')
  ));

-- name: CountActiveBotAutomationBotRuns :one
SELECT COUNT(*) FROM session_runs br
JOIN sessions t ON t.id = br.session_id
JOIN bot_automation_runs r ON r.session_id = t.id
WHERE r.automation_id = ?
  AND br.status IN ('queued','running','waiting_human')
  AND t.status NOT IN ('queued','running','waiting_human');
