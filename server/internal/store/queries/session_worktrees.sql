-- name: ListSessionSessionWorktrees :many
SELECT * FROM session_worktrees WHERE session_id = ?;

-- name: ListSessionSessionWorktreesWithRepository :many
SELECT
  wt.id, wt.session_id, wt.repository_id, wt.worktree_path, wt.branch, wt.base_branch, wt.created_at,
  r.id as r_id, r.name as r_name, r.path as r_path, r.git_remote as r_git_remote,
  r.default_branch as r_default_branch, r.created_at as r_created_at, r.updated_at as r_updated_at
FROM session_worktrees wt
JOIN repositories r ON r.id = wt.repository_id
WHERE wt.session_id = ?;

-- name: ListSessionSessionWorktreesWithRepositoryForSessions :many
-- Batched form of ListWorktreesWithRepository for the workspace sidebar: one
-- query returns the worktree+repository rows for every listed workspace so the
-- sidebar avoids a per-workspace round-trip. Caller groups rows by session_id.
SELECT
  wt.id, wt.session_id, wt.repository_id, wt.worktree_path, wt.branch, wt.base_branch, wt.created_at,
  r.id as r_id, r.name as r_name, r.path as r_path, r.git_remote as r_git_remote,
  r.default_branch as r_default_branch, r.created_at as r_created_at, r.updated_at as r_updated_at
FROM session_worktrees wt
JOIN repositories r ON r.id = wt.repository_id
WHERE wt.session_id IN (sqlc.slice('workspace_ids'));

-- name: ListSessionSessionWorktreesByRepository :many
SELECT * FROM session_worktrees WHERE repository_id = ?;

-- name: ListSessionSessionWorktreesBySessionAndRepo :many
SELECT * FROM session_worktrees WHERE session_id = ? AND repository_id = ?;

-- name: CreateSessionWorktree :one
INSERT INTO session_worktrees (session_id, repository_id, worktree_path, branch, base_branch) VALUES (?, ?, ?, ?, ?) RETURNING *;

-- name: DeleteSessionWorktree :exec
DELETE FROM session_worktrees WHERE id = ?;

-- name: GetSessionWorktreeBySessionAndRepo :one
SELECT * FROM session_worktrees WHERE session_id = ? AND repository_id = ?;

-- name: GetSessionWorktree :one
SELECT * FROM session_worktrees WHERE id = ?;

-- name: GetSessionByRepository :one
SELECT w.id, w.project_id AS issue_id, w.path, w.status, w.agent_pid, w.agent_status, w.created_at, w.updated_at
FROM session_worktrees wt
JOIN sessions w ON w.id = wt.session_id
WHERE wt.repository_id = ?;

-- name: ListSessionSessionWorktreesByRepositoryWithSession :many
SELECT wt.id, wt.session_id, wt.repository_id, wt.worktree_path, wt.branch, wt.base_branch, wt.created_at, w.path as workspace_path
FROM session_worktrees wt
JOIN sessions w ON w.id = wt.session_id
WHERE wt.repository_id = ?;

-- name: UpdateSessionWorktreePath :exec
UPDATE session_worktrees SET worktree_path = ? WHERE id = ?;

-- name: ListAllSessionSessionWorktrees :many
SELECT * FROM session_worktrees;
