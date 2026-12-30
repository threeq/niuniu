-- name: ListSessionSessionCommentsBySession :many
SELECT * FROM session_comments WHERE session_id = ? ORDER BY created_at;

-- name: GetSessionComment :one
SELECT * FROM session_comments WHERE id = ?;

-- name: CreateSessionComment :one
INSERT INTO session_comments (session_id, repo, file_path, line_number, content, side, commit_sha, blob_sha, context_lines) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: MarkSessionCommentSent :exec
UPDATE session_comments SET sent_to_agent = TRUE WHERE id = ?;

-- name: ResolveSessionComment :one
-- Review verdict, orthogonal to sent_to_agent (delivery/outbox state).
UPDATE session_comments SET resolved = TRUE, resolved_at = CURRENT_TIMESTAMP, resolved_by = ? WHERE id = ? RETURNING *;

-- name: UnresolveSessionComment :one
-- Reopen: clears the audit fields so a stale reviewer/timestamp never outlives
-- the verdict it belonged to.
UPDATE session_comments SET resolved = FALSE, resolved_at = NULL, resolved_by = '' WHERE id = ? RETURNING *;

-- name: UpdateSessionCommentAnchor :exec
-- Relocation result written back by the anchor resolver: a comment whose context
-- snapshot was found at a new offset moves to that line and re-pins its blob.
UPDATE session_comments SET line_number = ?, blob_sha = ? WHERE id = ?;
