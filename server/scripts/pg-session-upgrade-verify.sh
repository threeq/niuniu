#!/usr/bin/env bash
# PostgreSQL session-unification upgrade verification (Docker).
#
# Starts postgres:16-alpine on a localhost port, then runs
# TestSessionUnificationPostgresUpgrade (internal/store): that test applies the
# pre-session-unification PostgreSQL schema snapshot
# (testdata/schema_postgres_session_unification_legacy.sql), seeds legacy
# workspaces/bot_tasks/issue data, applies the new schema, runs
# MigrateSessionUnification twice (idempotency) and asserts the unified
# sessions/session_* result. Also runs schema-diff.
#
# Usage: server/scripts/pg-session-upgrade-verify.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ROOT="$(cd "$SERVER_DIR/.." && pwd)"
PG_IMAGE="${PG_IMAGE:-postgres:16-alpine}"
PG_PORT="${PG_PORT:-55433}"
DB_NAME="${DB_NAME:-niuniu_session_upgrade}"
CONTAINER_NAME="${CONTAINER_NAME:-niuniu-pg-session-upgrade-$$}"
PG_USER="niuniu"
PG_PASSWORD="niuniu_local_test_pw"
DSN="postgres://${PG_USER}:${PG_PASSWORD}@127.0.0.1:${PG_PORT}/${DB_NAME}?sslmode=disable"

cleanup() { docker rm -f "$CONTAINER_NAME" >/dev/null 2>&1 || true; }
trap cleanup EXIT

command -v docker >/dev/null 2>&1 || { echo "FAIL  docker is required" >&2; exit 1; }
docker info >/dev/null 2>&1 || { echo "FAIL  Docker daemon is not reachable" >&2; exit 1; }

docker run --rm -d --name "$CONTAINER_NAME" \
  -p "127.0.0.1:${PG_PORT}:5432" \
  -e "POSTGRES_USER=${PG_USER}" \
  -e "POSTGRES_PASSWORD=${PG_PASSWORD}" \
  -e "POSTGRES_DB=${DB_NAME}" \
  "$PG_IMAGE" >/dev/null

for i in $(seq 1 60); do
  if docker exec "$CONTAINER_NAME" pg_isready -U "$PG_USER" -d "$DB_NAME" >/dev/null 2>&1; then
    break
  fi
  if [[ "$i" == 60 ]]; then
    echo "FAIL  postgres did not become ready" >&2
    exit 1
  fi
  sleep 1
done
echo "PASS  postgres ready on 127.0.0.1:${PG_PORT}"

(cd "$SERVER_DIR" && NIUNIU_TEST_PG_DSN="$DSN" go test ./internal/store \
  -run 'TestSessionUnificationPostgresUpgrade|TestBotSchemas_PostgresConstraints' -count=1 -v)
echo "PASS  session unification PostgreSQL upgrade test"

(cd "$REPO_ROOT" && make schema-diff)
echo "PASS  make schema-diff reported no drift"

echo
echo "ALL CHECKS PASSED"
