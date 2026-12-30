-- Per-user workspace pins for the overview page. All session_comments are pure ASCII
-- (a stray non-ASCII byte silently truncates a later query -- see CLAUDE.md).

-- name: PinSession :exec
-- Idempotent: re-pinning refreshes pinned_at so the row jumps to the top of
-- the pinned section. user_id / session_id anchor the ON CONFLICT target.
INSERT INTO session_pins (user_id, session_id, pinned_at)
VALUES (?, ?, CURRENT_TIMESTAMP)
ON CONFLICT (user_id, session_id) DO UPDATE SET pinned_at = CURRENT_TIMESTAMP;

-- name: UnpinSession :exec
DELETE FROM session_pins WHERE user_id = ? AND session_id = ?;

-- name: ListPinnedSessionIDsForUser :many
-- Ordered most-recently-pinned first, matching the sidebar pinned zone order.
SELECT session_id FROM session_pins WHERE user_id = ? ORDER BY pinned_at DESC, id DESC;
