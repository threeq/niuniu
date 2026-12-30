-- Owner-scoped session lists (docs/architecture/session-model-unification.md).
-- Comments are pure ASCII.
-- Use plain `?` placeholders only in queries that also use sqlc.slice:
-- sqlc.arg(name) emits a numbered placeholder (?N) whose index shifts when the
-- slice expands to NULL or N elements, breaking SQLite and PostgreSQL alike
-- (PG raises SQLSTATE 42P18 on empty org_ids). See store/pgplaceholder.go.

-- name: ListSessionsForOwners :many
-- Sessions accessible to the caller (personal + member orgs).
-- The three filter placeholders bind the same created_by value; 0 = no filter.
SELECT * FROM sessions s
WHERE s.status <> 'archived'
  AND s.kind <> 'main'
  AND ((s.owner_type = 'user' AND s.owner_id = ?)
    OR (s.owner_type = 'org' AND s.owner_id IN (sqlc.slice('org_ids'))))
  AND (
        CAST(? AS BIGINT) = 0
     OR s.created_by = CAST(? AS BIGINT)
     OR (
          s.created_by IS NULL
          AND s.owner_type = 'user'
          AND s.owner_id = CAST(? AS BIGINT)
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
