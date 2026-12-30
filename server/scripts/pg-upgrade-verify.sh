#!/usr/bin/env bash
# PostgreSQL upgrade verification for team-edition Niuniu (Docker only).
#
# Starts postgres:16-alpine in Docker on a custom localhost port with a
# temporary data directory, builds a database from the released v0.8.11
# PostgreSQL schema (pre Bot/IM convergence), seeds legacy team-edition data,
# then runs the current main server startup migration chain twice and verifies:
#   - all Bot/IM tables, indexes, deferred FK and append-only audit trigger;
#   - legacy rows (users/orgs/projects/workspaces/im_bot_channels) are preserved;
#   - MigrateIMBotLegacyChats maps legacy chats/threads to pending requests and
#     then DROPS the legacy im_bot_chats/threads/messages tables entirely;
#   - a second startup pass is a no-op (per-table row counts unchanged);
#   - the Go Bot/PG store tests and `make schema-diff` pass against this PG.
#
# No real secrets or external databases are used; the container listens on
# 127.0.0.1 only and is removed on exit.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ROOT="$(cd "$SERVER_DIR/.." && pwd)"

PG_IMAGE="${PG_IMAGE:-postgres:16-alpine}"
PG_PORT="${PG_PORT:-55432}"
DB_NAME="${DB_NAME:-niuniu_upgrade}"
CONTAINER_NAME="${CONTAINER_NAME:-niuniu-pg-upgrade-$$}"
SERVER_PORT="${SERVER_PORT:-$((39100 + RANDOM % 400))}"
PG_USER="niuniu"
PG_PASSWORD="niuniu_local_test_pw"
DSN="postgres://${PG_USER}:${PG_PASSWORD}@127.0.0.1:${PG_PORT}/${DB_NAME}?sslmode=disable"

OLD_SCHEMA="$SERVER_DIR/internal/migration/testdata/schema_postgres_v0.8.11.sql"
SEED_SQL="$SERVER_DIR/internal/migration/testdata/seed_v0811.sql"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/niuniu-pg-upgrade.XXXXXX")"
SERVER_PID=""
CREATED_WEB_DIST=0

pass() { printf 'PASS  %s\n' "$*"; }
fail() { printf 'FAIL  %s\n' "$*" >&2; exit 1; }

cleanup() {
  local status=$?
  if [[ -n "$SERVER_PID" ]] && kill -0 "$SERVER_PID" 2>/dev/null; then
    kill -TERM "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  docker rm -f "$CONTAINER_NAME" >/dev/null 2>&1 || true
  if [[ "$CREATED_WEB_DIST" == 1 ]]; then
    rm -rf "$SERVER_DIR/web/dist"
  fi
  rm -rf "$TMP_DIR"
  exit "$status"
}
trap cleanup EXIT

command -v docker >/dev/null 2>&1 || fail "docker is required"
docker info >/dev/null 2>&1 || fail "Docker daemon is not reachable"

psql_q() {
  docker exec -i "$CONTAINER_NAME" psql -U "$PG_USER" -d "$DB_NAME" -v ON_ERROR_STOP=1 -tAq -c "$1"
}
psql_file() {
  docker exec -i "$CONTAINER_NAME" psql -U "$PG_USER" -d "$DB_NAME" -v ON_ERROR_STOP=1 -q < "$1"
}
expect_eq() {
  local label="$1" got="$2" want="$3"
  if [[ "$got" != "$want" ]]; then
    fail "$label: got '$got', want '$want'"
  fi
  pass "$label = $got"
}
expect_count() {
  local label="$1" sql="$2" want="$3" got
  got="$(psql_q "$sql")"
  expect_eq "$label" "$got" "$want"
}

# ---------------------------------------------------------------- start PG ---
docker run --rm -d --name "$CONTAINER_NAME" \
  -p "127.0.0.1:${PG_PORT}:5432" \
  -e "POSTGRES_USER=${PG_USER}" \
  -e "POSTGRES_PASSWORD=${PG_PASSWORD}" \
  -e "POSTGRES_DB=${DB_NAME}" \
  -v "${TMP_DIR}/pgdata:/var/lib/postgresql/data" \
  "$PG_IMAGE" >/dev/null

for i in $(seq 1 60); do
  if docker exec "$CONTAINER_NAME" pg_isready -U "$PG_USER" -d "$DB_NAME" >/dev/null 2>&1; then
    break
  fi
  if [[ "$i" == 60 ]]; then
    fail "postgres did not become ready"
  fi
  sleep 1
done
pass "postgres ready: $(psql_q 'SELECT version()' | cut -d' ' -f1-2) on 127.0.0.1:${PG_PORT}"

# --------------------------------------------------- pre-upgrade (v0.8.11) ---
if git -C "$REPO_ROOT" rev-parse --verify -q v0.8.11 >/dev/null 2>&1; then
  if diff -q <(git -C "$REPO_ROOT" show v0.8.11:server/internal/store/schema_postgres.sql) "$OLD_SCHEMA" >/dev/null; then
    pass "old schema fixture matches git tag v0.8.11"
  else
    fail "old schema fixture differs from git tag v0.8.11"
  fi
fi
psql_file "$OLD_SCHEMA"
pass "applied v0.8.11 PostgreSQL schema"
psql_file "$SEED_SQL"
pass "seeded legacy users/orgs/projects/workspaces and im_bot_* data"

expect_eq "pre-upgrade bots table absent" \
  "$(psql_q "SELECT to_regclass('public.bots') IS NULL")" "t"
expect_count "pre-upgrade legacy im_bot_chats rows" \
  "SELECT count(*) FROM im_bot_chats" "3"

# ------------------------------------------------------- build current main --
if [[ ! -d "$SERVER_DIR/web/dist" ]]; then
  mkdir -p "$SERVER_DIR/web/dist"
  touch "$SERVER_DIR/web/dist/.gitkeep"
  CREATED_WEB_DIST=1
fi
(cd "$SERVER_DIR" && go build -o "$TMP_DIR/niuniu-server" ./cmd/niuniu)
pass "built current main server binary"

mkdir -p "$TMP_DIR/home"
run_server() {
  local log="$1"
  HOME="$TMP_DIR/home" \
  NIUNIU_STORAGE_DRIVER=postgres \
  NIUNIU_STORAGE_POSTGRES_DSN="$DSN" \
  NIUNIU_SERVER_HOST=127.0.0.1 \
  NIUNIU_SERVER_PORT="$SERVER_PORT" \
  NIUNIU_AUTH_ENABLED=false \
  NIUNIU_AUTH_SECRET="local-test-secret-not-a-real-key" \
  NIUNIU_INTEGRATION_KEYRING_BACKEND=file \
  NIUNIU_TELEMETRY_ENABLED=false \
  NIUNIU_LOG_LEVEL=info \
  NIUNIU_LOG_OUTPUT=terminal \
  "$TMP_DIR/niuniu-server" >"$log" 2>&1 &
  SERVER_PID=$!

  local up=0
  for _ in $(seq 1 90); do
    if curl -s -o /dev/null -m 1 "http://127.0.0.1:${SERVER_PORT}/"; then
      up=1
      break
    fi
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
      break
    fi
    sleep 1
  done
  if [[ "$up" != 1 ]]; then
    tail -80 "$log" >&2 || true
    fail "server did not start (log tail above)"
  fi
  kill -TERM "$SERVER_PID" 2>/dev/null || true
  wait "$SERVER_PID" 2>/dev/null || true
  SERVER_PID=""
  if grep -q "panic:" "$log"; then
    tail -80 "$log" >&2 || true
    fail "server panicked (log tail above)"
  fi
  grep -q "starting niuniu" "$log" || { tail -80 "$log" >&2 || true; fail "server never reached listening state"; }
}

run_server "$TMP_DIR/server-run1.log"
pass "server startup migration completed against v0.8.11 database"

# --------------------------------------------------------- schema assertions --
MISSING_TABLES="$(psql_q "SELECT count(*) FROM unnest(ARRAY[
  'bots','bot_projects','sessions','session_runs','session_events','session_dependencies',
  'session_messages','session_worktrees','session_env','session_stats','session_agent_state',
  'bot_memories','bot_assets',
  'bot_asset_versions','bot_audit_events','bot_automations','bot_automation_runs',
  'bot_automation_dead_letters','bot_workflow_runs','bot_workflow_steps',
  'session_provenance','bot_chat_bindings','bot_chat_requests',
  'bot_observe_configs','bot_observe_messages','im_bot_channels',
  'im_bot_channel_capabilities','bot_connectors','bot_memory_versions',
  'bot_memory_upkeep_leases','bot_safety_controls','memory_events'
]) AS t(name) WHERE to_regclass('public.' || t.name) IS NULL")"
expect_eq "missing Bot/IM tables after upgrade" "$MISSING_TABLES" "0"

MISSING_INDEXES="$(psql_q "SELECT count(*) FROM unnest(ARRAY[
  'idx_bots_owner','idx_bot_projects_one_default','idx_sessions_bot_main',
  'idx_sessions_owner_status','idx_session_runs_bot_created','idx_bot_memories_scope',
  'idx_bot_memories_active_scope','idx_bot_chat_bindings_bot',
  'idx_bot_chat_bindings_channel','idx_bot_chat_bindings_status',
  'idx_bot_chat_requests_owner','idx_bot_chat_requests_channel',
  'idx_bot_observe_messages_dedupe','idx_bot_asset_versions_applied',
  'idx_bot_audit_events_bot','idx_bot_automations_enabled_next',
  'idx_bot_workflow_runs_idempotency'
]) AS x(name) WHERE NOT EXISTS (
  SELECT 1 FROM pg_indexes WHERE schemaname = 'public' AND indexname = x.name
)")"
expect_eq "missing Bot indexes after upgrade" "$MISSING_INDEXES" "0"

expect_count "append-only audit trigger present" \
  "SELECT count(*) FROM pg_trigger t
   JOIN pg_class c ON c.oid = t.tgrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE n.nspname = 'public'
     AND t.tgname = 'trg_bot_audit_events_append_only'
     AND NOT t.tgisinternal" "1"
expect_count "deferred FK fk_sessions_bot_id present" \
  "SELECT count(*) FROM pg_constraint con
   JOIN pg_namespace n ON n.oid = con.connamespace
   WHERE n.nspname = 'public' AND con.conname = 'fk_sessions_bot_id'" "1"
expect_eq "sessions bot_id/main constraints present" \
  "$(psql_q "SELECT indexname FROM pg_indexes WHERE schemaname = 'public' AND indexname = 'idx_sessions_bot_main' LIMIT 1")" "idx_sessions_bot_main"
expect_count "retired ops_* tables dropped" \
  "SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'ops_%'" "0"

# ------------------------------------------------------ legacy data remains --
expect_count "legacy users preserved" \
  "SELECT count(*) FROM users WHERE username IN ('legacy-admin','legacy-member')" "2"
expect_count "legacy organization preserved" \
  "SELECT count(*) FROM organizations WHERE slug = 'legacy-org'" "1"
expect_count "legacy projects preserved" \
  "SELECT count(*) FROM projects WHERE id IN (1,2)" "2"
expect_eq "legacy issues table dropped" \
  "$(psql_q "SELECT to_regclass('public.issues') IS NULL")" "t"
expect_eq "legacy workspaces table dropped" \
  "$(psql_q "SELECT to_regclass('public.workspaces') IS NULL")" "t"
expect_count "legacy workspace migrated into sessions" \
  "SELECT count(*) FROM sessions WHERE id = 10 AND title = 'legacy-ws'" "1"
expect_count "legacy im_bot_channels preserved" \
  "SELECT count(*) FROM im_bot_channels WHERE name = 'legacy-channel'" "1"
expect_eq "legacy im_bot_chats table dropped" \
  "$(psql_q "SELECT to_regclass('public.im_bot_chats') IS NULL")" "t"
expect_eq "legacy im_bot_threads table dropped" \
  "$(psql_q "SELECT to_regclass('public.im_bot_threads') IS NULL")" "t"
expect_eq "legacy im_bot_chat_messages table dropped" \
  "$(psql_q "SELECT to_regclass('public.im_bot_chat_messages') IS NULL")" "t"
expect_count "legacy onboarding token backfilled" \
  "SELECT count(*) FROM im_bot_onboarding_tokens
   WHERE id = 1 AND scope = 'project' AND owner_type = 'user' AND owner_id = 1" "1"

# ---------------------------------------- legacy IM chat migration on PG -----
expect_count "legacy chats without Bots -> pending requests" \
  "SELECT count(*) FROM bot_chat_requests WHERE status = 'pending'" "3"
expect_count "legacy thread request records issue" \
  "SELECT count(*) FROM bot_chat_requests
   WHERE external_chat_id = 'oc_legacy_observe'
     AND external_thread_id = 'th_legacy_1'
     AND sample_message LIKE '%no bot owned%'
     AND sample_message LIKE '%issue #1%'" "1"
expect_count "disabled legacy chat not migrated" \
  "SELECT count(*) FROM bot_chat_requests WHERE external_chat_id = 'oc_legacy_off'" "0"

# ------------------------------------------------------- restart idempotency --
snapshot_counts() {
  psql_q "SELECT tablename || '=' ||
    (xpath('/row/c/text()', query_to_xml(
      format('SELECT count(*) AS c FROM %I.%I', schemaname, tablename),
      false, true, '')))[1]::text
    FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename"
}
snapshot_counts > "$TMP_DIR/counts-before.txt"
run_server "$TMP_DIR/server-run2.log"
snapshot_counts > "$TMP_DIR/counts-after.txt"
if ! diff -u "$TMP_DIR/counts-before.txt" "$TMP_DIR/counts-after.txt" > "$TMP_DIR/counts.diff"; then
  cat "$TMP_DIR/counts.diff" >&2
  fail "second startup pass changed table row counts"
fi
pass "second startup pass is a no-op (all table row counts unchanged)"

# ------------------------------------------------------------ Go test gates ---
(
  cd "$SERVER_DIR"
  NIUNIU_TEST_PG_DSN="$DSN" go test ./internal/store \
    -run 'Bot|Pg|PG|First|Convergence|Observe|SessionUnification' -count=1
)
pass "store Bot/PG tests passed against Docker PostgreSQL"

(
  cd "$SERVER_DIR"
  NIUNIU_TEST_PG_DSN="$DSN" go test ./internal/migration \
    -run 'TestPostgresUpgradeFromV0811|TestDropWorkflowTables_Postgres' -count=1
)
pass "PostgreSQL upgrade migration tests passed against Docker PostgreSQL"

(cd "$REPO_ROOT" && make schema-diff)
pass "make schema-diff reported no drift"

printf '\nALL CHECKS PASSED\n'
