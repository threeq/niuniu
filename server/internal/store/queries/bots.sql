-- Bot data model (design 2026-12-23 section 3 and 10.1). All comments here are
-- pure ASCII. Owner-scoped queries always filter by owner_type + owner_id.

-- name: CreateBot :one
INSERT INTO bots (
    owner_type, owner_id, name, description, avatar,
    default_project_id, main_workspace_id, status, settings
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBot :one
SELECT * FROM bots WHERE id = ?;

-- name: GetBotForOwner :one
SELECT * FROM bots WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetBotByMainWorkspace :one
SELECT * FROM bots WHERE main_workspace_id = ? LIMIT 1;

-- name: GetBotByTaskWorkspace :one
SELECT b.* FROM bots b
JOIN bot_tasks t ON t.bot_id = b.id
WHERE t.workspace_id = ?
LIMIT 1;

-- name: ListBotsByOwner :many
SELECT * FROM bots
WHERE owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotsByOwnerAndStatus :many
SELECT * FROM bots
WHERE owner_type = ? AND owner_id = ? AND status = ?
ORDER BY created_at DESC, id DESC;

-- name: UpdateBot :one
UPDATE bots
SET name = ?, description = ?, avatar = ?, default_project_id = ?,
    main_workspace_id = ?, status = ?, settings = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotStatus :one
UPDATE bots SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: UpdateBotDefaultProject :one
UPDATE bots SET default_project_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: UpdateBotMainWorkspace :one
UPDATE bots SET main_workspace_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING *;

-- name: DeleteBot :exec
DELETE FROM bots WHERE id = ?;

-- name: UpsertBotProject :one
INSERT INTO bot_projects (bot_id, project_id, is_default, role)
VALUES (?, ?, ?, ?)
ON CONFLICT(bot_id, project_id) DO UPDATE SET
    is_default = excluded.is_default,
    role = excluded.role
RETURNING *;

-- name: GetBotProject :one
SELECT * FROM bot_projects WHERE bot_id = ? AND project_id = ?;

-- name: ListBotProjects :many
SELECT bp.bot_id, bp.project_id, bp.is_default, bp.role, bp.created_at,
       p.name AS project_name, p.description AS project_description, p.status AS project_status
FROM bot_projects bp
JOIN projects p ON p.id = bp.project_id
WHERE bp.bot_id = ?
ORDER BY bp.is_default DESC, bp.created_at ASC, bp.project_id ASC;

-- name: ListBotProjectsByProject :many
SELECT * FROM bot_projects WHERE project_id = ? ORDER BY created_at ASC, bot_id ASC;

-- name: RemoveBotProject :exec
DELETE FROM bot_projects WHERE bot_id = ? AND project_id = ?;

-- name: ClearBotProjectDefaults :exec
UPDATE bot_projects SET is_default = 0 WHERE bot_id = ?;

-- name: SetBotProjectDefault :exec
UPDATE bot_projects SET is_default = 1 WHERE bot_id = ? AND project_id = ?;

-- name: CreateBotTask :one
INSERT INTO bot_tasks (
    bot_id, owner_type, owner_id, project_id, issue_id, workspace_id,
    workspace_owned, task_type, title, status, source, source_ref,
    created_by, bot_run_id, auto_start, parent_task_id, metadata
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotTask :one
SELECT * FROM bot_tasks WHERE id = ?;

-- name: GetBotTaskForOwner :one
SELECT * FROM bot_tasks WHERE id = ? AND owner_type = ? AND owner_id = ?;

-- name: GetBotTaskByWorkspace :one
SELECT * FROM bot_tasks WHERE workspace_id = ?;

-- name: ListBotTasksByBot :many
SELECT * FROM bot_tasks
WHERE bot_id = ?
ORDER BY last_activity_at DESC, id DESC;

-- name: ListBotTasksByBotForOwner :many
SELECT * FROM bot_tasks
WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
ORDER BY last_activity_at DESC, id DESC;

-- name: ListBotTasksByProject :many
SELECT * FROM bot_tasks
WHERE project_id = ?
ORDER BY last_activity_at DESC, id DESC;

-- name: UpdateBotTask :one
UPDATE bot_tasks
SET title = ?, project_id = ?, issue_id = ?, metadata = ?,
    last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotTaskStatus :one
UPDATE bot_tasks
SET status = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotTaskStatusIfActive :one
UPDATE bot_tasks
SET status = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status NOT IN ('cancelled', 'archived')
RETURNING *;

-- name: ArchiveBotTask :one
UPDATE bot_tasks
SET status = 'archived', archived_at = CURRENT_TIMESTAMP,
    last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: RestoreBotTask :one
UPDATE bot_tasks
SET status = ?, archived_at = NULL,
    last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SetBotTaskWorkspace :one
UPDATE bot_tasks
SET workspace_id = ?, workspace_owned = ?,
    last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SetBotTaskRun :one
UPDATE bot_tasks
SET bot_run_id = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SetBotTaskAutoStart :one
UPDATE bot_tasks
SET auto_start = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: UpdateBotTaskStatusIfIn :one
UPDATE bot_tasks
SET status = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status IN (?, ?)
RETURNING *;

-- name: TouchBotTask :exec
UPDATE bot_tasks
SET last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DetachBotRunsFromTask :exec
UPDATE bot_runs
SET task_id = NULL, updated_at = CURRENT_TIMESTAMP
WHERE task_id = ?;

-- name: DeleteBotTask :exec
DELETE FROM bot_tasks WHERE id = ?;

-- name: CreateBotRun :one
INSERT INTO bot_runs (
    bot_id, task_id, project_id, trigger_type, trigger_ref, status,
    input_summary, asset_version_digest, trace_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetBotRun :one
SELECT * FROM bot_runs WHERE id = ?;

-- name: GetBotRunForOwner :one
SELECT r.* FROM bot_runs r
JOIN bots b ON b.id = r.bot_id
WHERE r.id = ? AND b.owner_type = ? AND b.owner_id = ?;

-- name: ListBotRunsByBot :many
SELECT * FROM bot_runs
WHERE bot_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotRunsByBotAndTask :many
SELECT * FROM bot_runs
WHERE bot_id = ? AND task_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListBotRunsByBotAndStatus :many
SELECT * FROM bot_runs
WHERE bot_id = ? AND status = ?
ORDER BY created_at DESC, id DESC;

-- name: StartBotRun :one
UPDATE bot_runs
SET status = 'running', started_at = COALESCE(started_at, CURRENT_TIMESTAMP),
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: FinishBotRun :one
UPDATE bot_runs
SET status = ?, finished_at = CURRENT_TIMESTAMP,
    started_at = COALESCE(started_at, CURRENT_TIMESTAMP),
    output_summary = ?, error = ?, cost_usd = ?,
    input_tokens = ?, output_tokens = ?,
    cache_creation_tokens = ?, cache_read_tokens = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: FinishActiveBotRun :one
UPDATE bot_runs
SET status = ?, finished_at = CURRENT_TIMESTAMP,
    started_at = COALESCE(started_at, CURRENT_TIMESTAMP),
    output_summary = ?, error = ?, cost_usd = ?,
    input_tokens = ?, output_tokens = ?,
    cache_creation_tokens = ?, cache_read_tokens = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status NOT IN ('done', 'failed', 'cancelled')
RETURNING *;

-- name: UpdateBotRun :one
UPDATE bot_runs
SET status = ?, output_summary = ?, error = ?, cost_usd = ?,
    input_tokens = ?, output_tokens = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;
