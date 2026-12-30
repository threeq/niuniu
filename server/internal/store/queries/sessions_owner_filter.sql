-- Owner-scoped session lists (docs/architecture/session-model-unification.md).
-- Comments are pure ASCII.

-- name: ListSessionsForOwners :many
-- Sessions accessible to the caller (personal + member orgs).
SELECT * FROM sessions s
WHERE s.status <> 'archived'
  AND s.kind <> 'main'
  AND ((s.owner_type = 'user' AND s.owner_id = ?)
    OR (s.owner_type = 'org' AND s.owner_id IN (sqlc.slice('org_ids'))))
  AND (
        CAST(sqlc.arg(created_by_filter) AS BIGINT) = 0
     OR s.created_by = CAST(sqlc.arg(created_by_filter) AS BIGINT)
     OR (
          s.created_by IS NULL
          AND s.owner_type = 'user'
          AND s.owner_id = CAST(sqlc.arg(created_by_filter) AS BIGINT)
        )
  )
ORDER BY s.created_at DESC;

-- name: ListSessionCreatorsForOwners :many
-- Distinct creators within the caller's accessible scope.
SELECT DISTINCT u.id, u.username, u.display_name
FROM sessions s
JOIN users u ON u.id = s.created_by
WHERE s.status <> 'archived'
  AND s.kind <> 'main'
  AND s.created_by IS NOT NULL
  AND ((s.owner_type = 'user' AND s.owner_id = ?)
    OR (s.owner_type = 'org' AND s.owner_id IN (sqlc.slice('org_ids'))))
ORDER BY u.display_name, u.username;
