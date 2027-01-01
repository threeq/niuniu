# E2E Node-Join Test Report (Docker dual instance)

Date: 2027-01-01/02 (UTC) · Branch: `ws-153/main` · Host Docker: 29.10.2, Compose v5.8.1

## Commands actually executed

```bash
# Image build (real niuniu-server + embedded SPA + real niuniu-mcp + helpers / tester)
docker compose -f docker/e2e-node-join/docker-compose.yml build --progress plain

# Full clean run: down -v → up -d --wait → all Playwright phases → restart/stop/start
# → gateway allowlist probes from peer container A → logs
CLEAN=1 docker/e2e-node-join/run.sh

# Explicit cleanup + verification
docker compose -f docker/e2e-node-join/docker-compose.yml down -v --remove-orphans
# → containers removed, volumes niuniu-e2e-node-join_{a_data,b_data,e2e_shared} removed,
#   network niuniu-e2e-node-join_e2e_net removed

# Second full run after down -v (reproducibility proof)
CLEAN=1 SKIP_BUILD=1 docker/e2e-node-join/run.sh

# Regression (#151/#152 backend)
cd server
go test -count=1 ./internal/nodejoin ./internal/nodegateway ./internal/discovery ./internal/node
go test -count=1 ./internal/server -run 'TestDesktopNodeJoinThroughLANGatewayEndToEnd|TestNodeGatewayAndNodeJoinLocalAPI'
go test -count=1 ./internal/api -run 'TestNode|TestPairing'
```

Key commands `run.sh` executes between Playwright phases (all visible in logs):

```bash
docker compose -f docker/e2e-node-join/docker-compose.yml up -d --wait
docker compose -f docker/e2e-node-join/docker-compose.yml exec -T tester node /e2e/e2e.mjs <phase>
docker compose -f docker/e2e-node-join/docker-compose.yml exec -T b sqlite3 /data/.niuniu/niuniu.db \
  "UPDATE node_pairing_sessions SET status='expired', expires_at='2000-01-01T00:00:00Z' WHERE status IN ('pending','claimed');"
docker compose -f docker/e2e-node-join/docker-compose.yml restart a
docker compose -f docker/e2e-node-join/docker-compose.yml stop a
docker compose -f docker/e2e-node-join/docker-compose.yml start a
docker compose -f docker/e2e-node-join/docker-compose.yml exec -T a sh -c 'curl ... http://b:<port>/...'  # probes
docker compose -f docker/e2e-node-join/docker-compose.yml logs --no-color > reports/docker-compose.log
```

## Results (both clean runs identical: `RESULT: PASS`)

| Phase | Checks passed | Failed | Key evidence |
|-------|---------------|--------|--------------|
| consent | 4 | 0 | Consent gate accepted via real UI on A and B |
| start-expired-pairing | 2 | 0 | B Add node UI showed gateway `http://172.28.0.12:<port>` waiting; A join UI displayed 6-digit code (e.g. `678585`) |
| claim-expired | 9 | 0 | B UI: "Pairing failed: pairing session expired"; A status error with `410 PAIRING_EXPIRED`; A UI leave → idle; B rejects wrong code (UI + API `404 PAIRING_NOT_FOUND`); no node created |
| pair | 11 | 0 | A UI→B UI pair; A auto-switches to connected; B nodes API `{status:"online"}`; B node card online + paired badge; B sidebar filter `All nodes (2) | Local | niuniu-node-a`; reuse claim/confirm `409 PAIRING_ALREADY_USED` |
| disconnect-reconnect | 3 | 0 | A UI disconnect keeps credentials (`state=disconnected, paired=true`), B node offline; A UI reconnect → online on both sides |
| verify-auto-resume | 3 | 0 | `docker compose restart a` → A auto-resumes `state=online, connected=true` with same node id; B online; A card connected |
| tasks | 24 | 0 | Bot created via B UI pinned to node A (`node_id=2`); task 1 metadata `{node_id:2, reason:"bot_node"}`; started from B task UI; status `done`; B chat UI/messages show `E2E_REPLY ... MCP_OK=true MCP_API_BASE=http://172.28.0.12:<gwport>`; A volume has workspace `.../node-join/node/workspaces/user-2/session-2/e2e-node-result.json` + `.mcp.json` (`command=/usr/local/bin/niuniu-mcp`, `--api-base` = B gateway, token present, `--workspace-id=2`); real `bot_memory_write` persisted on B |
| security probes (from peer container A) | 14 | 0 | See table below |
| offline-task | 6 | 0 | `docker compose stop a` → B shows offline; B UI start-task shows failure toast; API `409 NODE_OFFLINE`; task 2 stays `status=queued` with `execution_node.state=waiting_node_offline`; no local fallback |
| reconnect-task2 | 21 | 0 | `docker compose start a` → A auto-resumes online, B online; task 2 starts via B UI → `done`; full reply/MCP/workspace assertions pass for task 2 (`session-3`) |
| leave | 2 | 0 | A UI leave → `state=idle, paired=false`; B marks node offline |
| **Total** | **85** | **0** | plus 14/14 security probes and 6/6 Go regression packages |

Both runs: `CLEAN=1 docker/e2e-node-join/run.sh` (with build) and
`CLEAN=1 SKIP_BUILD=1 docker/e2e-node-join/run.sh` after an explicit
`down -v` produced `RESULT: PASS`, exit code 0.

### Security probes (executed inside peer container A, source IP 172.28.0.11)

| Probe | Expected | Got | Result |
|-------|----------|-----|--------|
| `GET http://b:3000/api/nodes` (full API loopback-only) | 000 (connection refused) | 000 | PASS |
| `GET http://b:8080/api/nodes` (test UI proxy rejects peer IP) | 403 | 403 | PASS |
| `GET http://b:8080/ws/sessions/1/terminal` (PTY via UI proxy) | 403 | 403 | PASS |
| `GET <gateway>/api/nodes` | 404 | 404 | PASS |
| `GET <gateway>/api/sessions/1` | 404 | 404 | PASS |
| `GET <gateway>/api/node-join/status` | 404 | 404 | PASS |
| `GET <gateway>/api/nodes/gateway/status` | 404 | 404 | PASS |
| `GET <gateway>/ws/sessions/1/terminal` | 404 | 404 | PASS |
| `GET <gateway>/api/nodes` with forged `X-Forwarded-For`/`X-Niuniu-Internal-Token`/`X-Real-IP` | 404 | 404 | PASS |
| `GET <gateway>/mcp/../api/nodes` (`curl --path-as-is`) | 404 | 404 | PASS |
| `GET <gateway>/mcp/sessions/1/bot/memories` (no bearer) | 401 | 401 | PASS |
| Same with `Authorization: Bearer invalid-token` | 401 | 401 | PASS |
| `POST <gateway>/api/node-pairing/sessions` `{}` (allowlist positive) | 400 | 400 | PASS |
| `GET <gateway>/api/node-pairing/sessions/nonexistent` (allowlist positive, upstream JSON) | 404:PAIRING_NOT_FOUND | 404:PAIRING_NOT_FOUND | PASS |

### Go regression tests (all passed)

```
ok  github.com/niuniu-dev/niuniu/internal/nodejoin    0.953s
ok  github.com/niuniu-dev/niuniu/internal/nodegateway 0.769s
ok  github.com/niuniu-dev/niuniu/internal/discovery   0.492s
ok  github.com/niuniu-dev/niuniu/internal/node        1.230s
ok  github.com/niuniu-dev/niuniu/internal/server      0.888s
ok  github.com/niuniu-dev/niuniu/internal/api         1.827s
```

## Findings / integration notes

1. **Headless Docker keyring prerequisite (documented, not a product defect).**
   Without an OS keychain the server refuses to start with an actionable error
   (`OS keychain error ... dbus-launch missing ... set
   NIUNIU_INTEGRATION_KEYRING_BACKEND=file`). Both E2E containers set
   `NIUNIU_INTEGRATION_KEYRING_BACKEND=file`; production security defaults were
   not changed.
2. **Node workspace layout.** The embedded node-join runtime stores per-session
   workspaces at `<data-dir>/node-join/node/workspaces/<owner-type>-<owner-id>/session-<id>`
   (`nodejoin.JoinDir` + `NodeDir`). The test discovers/asserts this path on A's
   mounted data volume; no product issue.
3. **UI access vs. loopback default.** Because the unauthenticated personal
   server deliberately forces a `127.0.0.1` bind, the E2E adds a test-only,
   IP-allowlisted UI proxy (tester `172.28.0.10` only). The peer container A is
   rejected with 403, and all full-API/PTY routes remain unreachable from A
   (probes above). Production defaults are untouched.
4. **MCP path verified.** The generated `.mcp.json` on A points the real
   `niuniu-mcp` binary at B's node-dedicated gateway (not loopback), with the
   control-plane-issued MCP session token. `bot_memory_write` through the
   gateway succeeded and the memory row is visible on B; missing/invalid
   bearer tokens get 401 at the gateway.
5. **No product endpoint/permission/network defect was found** in the #151/#152
   flow: pairing, auto-connect, gateway allowlist, disconnect/leave, restart
   auto-resume, offline scheduling (no local fallback) and reconnect retry all
   worked in real containers. No production source files were modified.

## Artifacts

Runtime artifacts are written to `docker/e2e-node-join/reports/` (gitignored;
regenerate with `run.sh`): `run-summary.txt`, `final-run-1.log`,
`final-run-2.log`, `phase-*.log`, `results-*.json`, `security-probes.tsv`,
`docker-compose.log`, `build.log`.
