-- Bot task DAG dependencies (task #54).
-- All comments are pure ASCII. Every query is owner/bot scoped by the caller.

-- name: CreateBotTaskDependency :one
INSERT INTO bot_task_dependencies (
    bot_id, owner_type, owner_id, task_id, depends_on_task_id, on_failure, created_by
) VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListBotTaskDependenciesByTask :many
SELECT * FROM bot_task_dependencies
WHERE task_id = ?
ORDER BY id ASC;

-- name: ListBotTaskDependenciesByBot :many
SELECT * FROM bot_task_dependencies
WHERE bot_id = ?
ORDER BY id ASC;

-- name: ListBotTaskDependents :many
SELECT * FROM bot_task_dependencies
WHERE depends_on_task_id = ?
ORDER BY id ASC;

-- name: UpdateBotTaskDependenciesOnFailure :exec
UPDATE bot_task_dependencies
SET on_failure = ?
WHERE task_id = ?;

-- name: DeleteBotTaskDependenciesByTask :exec
DELETE FROM bot_task_dependencies
WHERE task_id = ?;

-- name: DeleteBotTaskDependenciesForTask :exec
DELETE FROM bot_task_dependencies
WHERE task_id = ? OR depends_on_task_id = ?;
