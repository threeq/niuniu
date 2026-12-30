-- name: AggregateSessionCosts :many
-- Per-workspace cost roll-up. The two placeholder timestamps gate the
-- "today" and "week" CASE columns respectively. Use plain `?` only;
-- sqlc.arg(name) emits `?N` which ConvertPlaceholders mis-rewrites on
-- Postgres. See store/dbwrap.go for the rewriter.
SELECT
    session_id,
    COALESCE(SUM(cost_usd), 0)                                              AS total_cost,
    COALESCE(SUM(CASE WHEN created_at >= ? THEN cost_usd ELSE 0 END), 0)    AS today_cost,
    COALESCE(SUM(CASE WHEN created_at >= ? THEN cost_usd ELSE 0 END), 0)    AS week_cost,
    MAX(created_at)                                                         AS last_cost_at
FROM session_costs
GROUP BY session_id;

-- name: AggregateSessionMessages :many
-- Per-workspace message count + last-message timestamp.
SELECT
    session_id,
    COUNT(*)         AS message_count,
    MAX(created_at)  AS last_message_at
FROM session_messages
GROUP BY session_id;

-- name: AggregateSessionMessagesForSessions :many
-- Message count + last timestamp for a caller-scoped workspace set.
SELECT
    session_id,
    COUNT(*)         AS message_count,
    MAX(created_at)  AS last_message_at
FROM session_messages
WHERE session_id IN (sqlc.slice('workspace_ids'))
GROUP BY session_id;
