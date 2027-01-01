# Docker dual-instance node-join E2E

This directory contains a reproducible Docker environment that launches **two
real Niuniu instances** (A and B, each a desktop-equivalent embedded server
with its own SQLite DB, data directory and embedded SPA) and drives the real
desktop flows end to end:

1. B opens **Nodes → Add node** (node-dedicated LAN gateway starts, waiting).
2. A opens **Nodes → Join as node**, enters B's gateway address from the UI,
   and displays a 6-digit pairing code.
3. B enters the code under **Add node → Pairing code**.
4. A automatically connects; B's nodes page shows A online; B's sidebar node
   filter lists A.
5. B creates a Bot pinned to run on node A, creates tasks, starts them from
   the real task UI, and the tasks execute in A's node-join workspace.
6. The fake Claude CLI running on A starts the **real `niuniu-mcp` binary**
   from the generated `.mcp.json`, which performs a real MCP `tools/call`
   (`bot_memory_write`) over the **B node-dedicated LAN gateway** with the
   issued MCP session token. The written memory is visible on B.
7. Failure/recovery paths are covered: expired code, wrong code, duplicate
   code, A disconnect/reconnect, A server restart auto-resume, A container
   stop/start (offline scheduling + reconnect), and A leave.
8. Allowlist/security probes run from the **peer container A** against B,
   proving the full control-plane API/PTY is not exposed on the LAN.

Everything runs automatically; no manual command-line pairing step exists in
the product flow.

## Layout

| File | Purpose |
|------|---------|
| `docker-compose.yml` | Services `a`, `b` (real `niuniu-server`) and `tester` (Playwright), static IPs on `172.28.0.0/24`, isolated named volumes `a_data`, `b_data`, `e2e_shared` |
| `Dockerfile` | Builds the real `niuniu-server` + embedded SPA + real `niuniu-mcp`, plus test-only `claude` fake CLI and `e2e-uiproxy` |
| `Dockerfile.tester` | Debian chromium + `playwright-core` runner (no browser download) |
| `entrypoint.sh` | Optionally starts the allowlisted UI proxy, then execs the real `niuniu-server` |
| `helpers/fake-claude/main.go` | Deterministic Claude Code stream-json CLI that reads `.mcp.json`, spawns real `niuniu-mcp`, and issues MCP JSON-RPC calls |
| `helpers/uiproxy/main.go` | Test-only reverse proxy exposing the loopback UI/API **only** to the allowlisted tester IP |
| `tester/e2e.mjs` | Playwright phases (UI interactions + assertions) writing JSON results |
| `run.sh` | Orchestrates build/up/phases/restarts/stop-start/security probes; `CLEAN=1` starts from `down -v` |
| `REPORT.md` | Recorded run commands, actual results and findings |

## Run

Prerequisites: Docker with Compose v2 (`docker compose`), ~4 GB disk for images.

```bash
# Full clean run (down -v, build images, up containers, all phases, logs)
docker/e2e-node-join/run.sh

# Reuse built images and existing containers/volumes
CLEAN=0 SKIP_BUILD=1 docker/e2e-node-join/run.sh

# Manual equivalent
docker compose -f docker/e2e-node-join/docker-compose.yml build
docker compose -f docker/e2e-node-join/docker-compose.yml up -d --wait
docker compose -f docker/e2e-node-join/docker-compose.yml exec -T tester node /e2e/e2e.mjs tasks
docker compose -f docker/e2e-node-join/docker-compose.yml down -v
```

Runtime artifacts are written to `docker/e2e-node-join/reports/`
(`run-summary.txt`, `phase-*.log`, `results-*.json`, `security-probes.tsv`,
`docker-compose.log`).

## How the containers stay faithful to production defaults

- The personal-edition server binds its **full control plane to `127.0.0.1`**
  inside each container (`NIUNIU_AUTH_ENABLED=false`, no opt-out of loopback
  enforcement). No host ports are published.
- The only LAN listener on B is the node-dedicated gateway from task #151
  (`0.0.0.0:<persisted port>`), which allows only pairing, `/ws/nodes/:id` and
  `/mcp/*`.
- Playwright needs the UI, which is only reachable on loopback. A **test-only**
  `e2e-uiproxy` in each container listens on `0.0.0.0:8080` and serves only
  source IP `172.28.0.10` (the tester container). The peer container A
  (`172.28.0.11`) gets `403`, verified by a probe.
- `ANTHROPIC_API_KEY=e2e-dummy-key` is a non-secret placeholder. It makes the
  node capability probe report the fake `claude` CLI as logged in; the fake
  CLI ignores it. No real keys are used or required.
- Headless Docker has no OS keychain; both containers set
  `NIUNIU_INTEGRATION_KEYRING_BACKEND=file` (the server's documented opt-in).
- mDNS discovery is advertised by the gateway, but Docker's bridge network does
  not forward multicast across containers, so the test enters the gateway URL
  displayed in B's Add node dialog manually (the UI flow explicitly supports
  both discovery and manual address entry).
- The pairing-expiry path is driven without waiting 10 minutes: after A starts
  pairing through the UI, the host runner marks the pending pairing session
  expired in B's SQLite DB (test harness clock manipulation), then B claims the
  code through the UI and both sides surface `PAIRING_EXPIRED`.
