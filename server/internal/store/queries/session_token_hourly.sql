-- name: UpsertSessionSessionTokenHourly :exec
INSERT INTO session_token_hourly (
    session_id, bucket_hour,
    input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, interaction_count
) VALUES (?, ?, ?, ?, ?, ?, 1)
ON CONFLICT(session_id, bucket_hour) DO UPDATE SET
    input_tokens          = session_token_hourly.input_tokens + excluded.input_tokens,
    output_tokens         = session_token_hourly.output_tokens + excluded.output_tokens,
    cache_creation_tokens = session_token_hourly.cache_creation_tokens + excluded.cache_creation_tokens,
    cache_read_tokens     = session_token_hourly.cache_read_tokens + excluded.cache_read_tokens,
    interaction_count     = session_token_hourly.interaction_count + 1;

-- name: ListSessionSessionTokenHourly :many
SELECT bucket_hour, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, interaction_count
FROM session_token_hourly
WHERE session_id = ? AND bucket_hour >= ? AND bucket_hour < ?
ORDER BY bucket_hour;

-- name: ListOwnerSessionTokenHourly :many
SELECT
    h.bucket_hour,
    CAST(COALESCE(SUM(h.input_tokens),0)          AS BIGINT) AS input_tokens,
    CAST(COALESCE(SUM(h.output_tokens),0)         AS BIGINT) AS output_tokens,
    CAST(COALESCE(SUM(h.cache_creation_tokens),0) AS BIGINT) AS cache_creation_tokens,
    CAST(COALESCE(SUM(h.cache_read_tokens),0)     AS BIGINT) AS cache_read_tokens,
    CAST(COALESCE(SUM(h.interaction_count),0)     AS BIGINT) AS interaction_count
FROM session_token_hourly h
JOIN sessions w ON w.id = h.session_id
WHERE w.owner_type = ? AND w.owner_id = ?
  AND h.bucket_hour >= ? AND h.bucket_hour < ?
GROUP BY h.bucket_hour
ORDER BY h.bucket_hour;

-- name: PruneSessionSessionTokenHourly :exec
DELETE FROM session_token_hourly WHERE bucket_hour < ?;

-- name: SumSessionTokensBySession :one
SELECT
    CAST(COALESCE(SUM(input_tokens), 0) AS INTEGER) AS input_tokens,
    CAST(COALESCE(SUM(output_tokens), 0) AS INTEGER) AS output_tokens,
    CAST(COALESCE(SUM(cache_creation_tokens), 0) AS INTEGER) AS cache_creation_tokens,
    CAST(COALESCE(SUM(cache_read_tokens), 0) AS INTEGER) AS cache_read_tokens
FROM session_token_hourly
WHERE session_id = ?;
