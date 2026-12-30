-- name: UpsertSessionStatsAI :exec
-- Accumulate one AI ("done") interaction. owner_* set on first insert only.
INSERT INTO session_stats (
    session_id, owner_type, owner_id,
    ai_message_count, interaction_count, total_turns, total_duration_ms,
    input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
    last_activity_at, updated_at
) VALUES (?, ?, ?, 1, 1, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
ON CONFLICT(session_id) DO UPDATE SET
    ai_message_count      = session_stats.ai_message_count + 1,
    interaction_count     = session_stats.interaction_count + 1,
    total_turns           = session_stats.total_turns + excluded.total_turns,
    total_duration_ms     = session_stats.total_duration_ms + excluded.total_duration_ms,
    input_tokens          = session_stats.input_tokens + excluded.input_tokens,
    output_tokens         = session_stats.output_tokens + excluded.output_tokens,
    cache_creation_tokens = session_stats.cache_creation_tokens + excluded.cache_creation_tokens,
    cache_read_tokens     = session_stats.cache_read_tokens + excluded.cache_read_tokens,
    last_activity_at      = CURRENT_TIMESTAMP,
    updated_at            = CURRENT_TIMESTAMP;

-- name: IncrSessionStatsUserMessage :exec
INSERT INTO session_stats (session_id, owner_type, owner_id, user_message_count, last_activity_at, updated_at)
VALUES (?, ?, ?, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
ON CONFLICT(session_id) DO UPDATE SET
    user_message_count = session_stats.user_message_count + 1,
    last_activity_at   = CURRENT_TIMESTAMP,
    updated_at         = CURRENT_TIMESTAMP;

-- name: GetSessionStats :one
SELECT * FROM session_stats WHERE session_id = ?;

-- name: ListSessionStatsForSessions :many
SELECT * FROM session_stats
WHERE session_id IN (sqlc.slice('workspace_ids'));
