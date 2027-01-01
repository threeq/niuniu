#!/usr/bin/env bash
# Reproducible Docker dual-instance node-join E2E runner.
#
# Usage:
#   docker/e2e-node-join/run.sh            # clean start (down -v), build, run all phases
#   CLEAN=0 docker/e2e-node-join/run.sh    # reuse existing containers/volumes
#   SKIP_BUILD=1 docker/e2e-node-join/run.sh
#
# All assertions are executed inside the `tester` container (Playwright driving
# the real A/B UIs) plus curl probes executed inside the peer container A.
set -uo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_FILE="$DIR/docker-compose.yml"
REPORT_DIR="$DIR/reports"
mkdir -p "$REPORT_DIR"
: > "$REPORT_DIR/run-summary.txt"

compose() {
  docker compose -f "$COMPOSE_FILE" "$@"
}

FAILED=0
note() {
  echo "$*" | tee -a "$REPORT_DIR/run-summary.txt"
}
record_fail() {
  FAILED=1
  echo "FAIL $*" | tee -a "$REPORT_DIR/run-summary.txt"
}

cleanup_logs() {
  if [ "${KEEP_RUNNING:-0}" != "1" ]; then
    compose logs --no-color > "$REPORT_DIR/docker-compose.log" 2>&1 || true
  fi
}
trap 'cleanup_logs' EXIT

wait_healthy() {
  local svc="$1"
  local cid
  cid="$(compose ps -q "$svc")"
  for _ in $(seq 1 90); do
    local status
    status="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || echo missing)"
    if [ "$status" = "healthy" ] || [ "$status" = "running" ]; then
      return 0
    fi
    sleep 1
  done
  echo "service $svc not healthy (last=$status)" >&2
  return 1
}

wait_health_endpoint() {
  local svc="$1"
  for _ in $(seq 1 60); do
    if compose exec -T "$svc" curl -fsS http://127.0.0.1:3000/api/health >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "service $svc health endpoint not ready" >&2
  return 1
}

run_phase() {
  local phase="$1"
  note "==> phase: $phase"
  set -o pipefail
  if compose exec -T tester node /e2e/e2e.mjs "$phase" 2>&1 | tee "$REPORT_DIR/phase-$phase.log"; then
    note "PASS phase $phase"
    return 0
  else
    record_fail "phase $phase"
    return 1
  fi
}

read_state_field() {
  local field="$1"
  compose exec -T tester node -e "
    const fs = require('fs');
    const s = JSON.parse(fs.readFileSync('/e2e-shared/state.json', 'utf8'));
    process.stdout.write(String(s['$field'] ?? ''));
  " | tr -d '\r'
}

security_probe() {
  local name="$1" expected="$2" cmd="$3"
  local got
  got="$(compose exec -T a sh -c "$cmd" 2>/dev/null | tr -d '\r\n' || true)"
  if [ "$got" = "$expected" ]; then
    note "PASS security[$name] expected=$expected got=$got"
    printf '%s\tPASS\t%s\t%s\n' "$name" "$expected" "$got" >> "$REPORT_DIR/security-probes.tsv"
  else
    record_fail "security[$name] expected=$expected got=$got"
    printf '%s\tFAIL\t%s\t%s\n' "$name" "$expected" "$got" >> "$REPORT_DIR/security-probes.tsv"
  fi
}

run_security_probes() {
  : > "$REPORT_DIR/security-probes.tsv"
  local gw_url gw_host gw_port
  gw_url="$(read_state_field gatewayUrl)"
  gw_port="${gw_url##*:}"
  gw_url="http://b:${gw_port}"
  note "==> security probes from peer container A against B (gateway $gw_url)"

  # Full control plane is loopback-only and NOT reachable from A.
  security_probe "direct_full_api_loopback_only" "000" "curl -s -o /dev/null -w '%{http_code}' --max-time 3 http://b:3000/api/nodes"
  # Test-only UI proxy must reject the peer container A (only tester is allowlisted).
  security_probe "ui_proxy_rejects_peer_container" "403" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://b:8080/api/nodes"
  security_probe "ui_proxy_rejects_peer_pty_ws" "403" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://b:8080/ws/sessions/1/terminal"
  # Node-dedicated LAN gateway allowlist: everything outside the allowlist is 404.
  security_probe "gateway_disallows_api_nodes" "404" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 $gw_url/api/nodes"
  security_probe "gateway_disallows_api_sessions" "404" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 $gw_url/api/sessions/1"
  security_probe "gateway_disallows_api_node_join" "404" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 $gw_url/api/node-join/status"
  security_probe "gateway_disallows_gateway_control" "404" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 $gw_url/api/nodes/gateway/status"
  security_probe "gateway_disallows_pty_ws" "404" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 $gw_url/ws/sessions/1/terminal"
  security_probe "gateway_disallows_forged_internal_header" "404" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 -H 'X-Forwarded-For: 1.2.3.4' -H 'X-Niuniu-Internal-Token: forged' -H 'X-Real-IP: 127.0.0.1' $gw_url/api/nodes"
  security_probe "gateway_rejects_path_traversal" "404" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 --path-as-is $gw_url/mcp/../api/nodes"
  security_probe "gateway_mcp_requires_bearer_token" "401" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 $gw_url/mcp/sessions/1/bot/memories"
  security_probe "gateway_mcp_rejects_invalid_token" "401" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 -H 'Authorization: Bearer invalid-token' $gw_url/mcp/sessions/1/bot/memories"
  # Allowlist positive: pairing endpoints reach the upstream (400 invalid body / 403 missing secret, not gateway 404).
  security_probe "gateway_allows_pairing_create" "400" "curl -s -o /dev/null -w '%{http_code}' --max-time 5 -X POST -H 'Content-Type: application/json' -d '{}' $gw_url/api/node-pairing/sessions"
  # Upstream answers unknown pairing ids with a JSON PAIRING_NOT_FOUND 404
  # (distinct from the gateway's plain 404 for disallowed paths).
  security_probe "gateway_allows_pairing_poll" "404:PAIRING_NOT_FOUND" "code=\$(curl -s -o /tmp/pbody -w '%{http_code}' --max-time 5 $gw_url/api/node-pairing/sessions/nonexistent); if grep -q PAIRING_NOT_FOUND /tmp/pbody; then echo \"\$code:PAIRING_NOT_FOUND\"; else echo \"\$code:\$(cat /tmp/pbody)\"; fi"
}

note "=== Niuniu Docker dual-instance node-join E2E ==="
note "date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"

if [ "${CLEAN:-1}" = "1" ]; then
  note "==> clean up previous environment (docker compose down -v)"
  compose down -v --remove-orphans >/dev/null 2>&1 || true
  compose exec -T tester true >/dev/null 2>&1 || true
  rm -f "$REPORT_DIR"/results-*.json "$REPORT_DIR"/phase-*.log "$REPORT_DIR"/security-probes.tsv
fi

if [ "${SKIP_BUILD:-0}" != "1" ]; then
  note "==> docker compose build"
  if ! compose build --progress plain > "$REPORT_DIR/build.log" 2>&1; then
    note "FAIL docker compose build (see $REPORT_DIR/build.log)"
    tail -30 "$REPORT_DIR/build.log" | tee -a "$REPORT_DIR/run-summary.txt"
    exit 1
  fi
  note "PASS docker compose build"
fi

note "==> docker compose up -d --wait"
if ! compose up -d --wait 2>&1 | tee -a "$REPORT_DIR/run-summary.txt"; then
  record_fail "docker compose up"
  compose logs --no-color > "$REPORT_DIR/docker-compose.log" 2>&1 || true
  exit 1
fi
wait_healthy b || exit 1
wait_healthy a || exit 1
for _ in $(seq 1 30); do
  if compose exec -T tester true >/dev/null 2>&1; then break; fi
  sleep 1
done

# 1. Consent + initial UI readiness.
run_phase consent || { exit 1; }

# 2. Expired pairing code: A starts pairing (real UI) → host expires the session
#    in B's DB → B tries to claim it (real UI) and sees the expiry error.
run_phase start-expired-pairing || { exit 1; }
note "==> expire pending pairing sessions in B DB (test harness clock manipulation)"
if ! compose exec -T b sqlite3 /data/.niuniu/niuniu.db \
    "UPDATE node_pairing_sessions SET status='expired', expires_at='2000-01-01T00:00:00Z' WHERE status IN ('pending','claimed');" \
    > "$REPORT_DIR/expire-pairing.log" 2>&1; then
  record_fail "expire pairing sessions"
  exit 1
fi
run_phase claim-expired || { exit 1; }

# 3. Real pairing through both UIs + duplicate-code + sidebar filter.
run_phase pair || { exit 1; }

# 4. A-side disconnect/reconnect via UI.
run_phase disconnect-reconnect || { exit 1; }

# 5. Restart A server; it must auto-resume the pairing without manual steps.
note "==> docker compose restart a (restart auto-resume)"
compose restart a >/dev/null
wait_healthy a || { record_fail "restart a"; exit 1; }
run_phase verify-auto-resume || { exit 1; }

# 6. Task execution on A + remote MCP tool call via B node gateway.
run_phase tasks || { exit 1; }

# 7. Gateway allowlist / control-plane isolation probes from peer container A.
run_security_probes

# 8. Stop A: B shows offline; starting task 2 is rejected and parked queued.
note "==> docker compose stop a (offline scheduling semantics)"
compose stop a >/dev/null
run_phase offline-task || { exit 1; }

# 9. Start A again: auto-resume online, task 2 starts and executes on A.
note "==> docker compose start a (node reconnect)"
compose start a >/dev/null
wait_healthy a || { record_fail "start a"; exit 1; }
run_phase reconnect-task2 || { exit 1; }

# 10. A leaves: clears local pairing; B shows node offline.
run_phase leave || { exit 1; }

note "==> docker compose ps"
compose ps >> "$REPORT_DIR/run-summary.txt" 2>&1 || true
note "==> docker compose logs snapshot"
compose logs --no-color > "$REPORT_DIR/docker-compose.log" 2>&1 || true

if [ "$FAILED" = "0" ]; then
  note "RESULT: PASS"
else
  note "RESULT: FAIL"
fi
exit "$FAILED"
