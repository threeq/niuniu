# Runtime matrix CI job

Task #35 — keeps the multi-agent runtime matrix from task #31 running on every
change.

## Job

- Workflow: `.github/workflows/ci.yml`
- Job id / name: `runtime-matrix` / **runtime matrix (Docker)**
- Runner: `ubuntu-latest`, `timeout-minutes: 30`
- Trigger: `pull_request`, `push` to `main`, and optional `workflow_dispatch`
  (input `runtime_matrix_run` restricts `GO_TEST_RUN`, e.g.
  `^TestRuntimeMatrix$/^(claude|codex)$`).

## What it runs

`bash docker/runtime-verify/ci-run.sh`:

1. Builds `docker/runtime-verify/Dockerfile` (`golang:1.25-bookworm` + git/gcc).
2. Runs inside the container (never on the host):
   `cd /src/server && go test -count=1 -timeout 20m -v ./internal/runtimetest`
   — `TestRuntimeMatrix/<runtime>` fake-CLI matrix for `claude`, `codex`,
   `qwen`, `omp`, `goose`, `cursor`, `niuniu`, `dsh`, plus
   `TestRealNiuniuAgent_MockProvider` (real `niuniu-agent` binary + real
   `niuniu-mcp` against a local mock Anthropic `/v1/messages` server).
3. No real agent CLI, real credential, or paid provider is used; all
   credentials are local fake values on loopback.
4. Go module/build caches are bind-mounted from `CACHE_ROOT` and persisted with
   `actions/cache` keyed on `go.work*` + every `go.mod`/`go.sum`; the runner
   workspace is mounted at `/src` so `TestMain` can build `fakecli`,
   `niuniu-mcp`, and `agent/cmd/niuniu-agent`.

No Docker-in-Docker is needed: tests run inside one Docker container and only
spawn local processes inside it. If a runner has no Docker, run the same script
on a Docker-capable runner; regular PRs must still run at least the fake-CLI
matrix (`GO_TEST_RUN='^TestRuntimeMatrix$'`).

## Expected duration

Measured locally with Docker Desktop (linux/arm64 container, Go 1.25.14):

- Cold cache (fresh `GOCACHE`/`GOMODCACHE`, image layers present): **103 s**
  total; `go test` itself 19.3 s (matrix 13.6 s, 8 runtimes ~1.7 s each; real
  `niuniu-agent` E2E 0.4 s).
- Warm cache: **~18–20 s** total (`go test` ~15.6 s).
- On a cold GitHub runner add image pull / `apt-get`; expect ~3–5 min cold,
  ~1 min warm, well within the 30 min job timeout and 20 min `go test` timeout.

## Failure triage

- The `runtime matrix summary` step of the job log prints PASS/FAIL per
  `TestRuntimeMatrix/<runtime>` and `TestRealNiuniuAgent_MockProvider`.
- On failure `ci-run.sh` prints the last 80 lines of the failing runtime's log,
  emits a GitHub `::error` annotation naming the failing test, and adds a
  results table to `$GITHUB_STEP_SUMMARY`.
- The `runtime-matrix-logs` artifact (always uploaded) contains:
  - `runtime-matrix.log` — full verbose output;
  - `runtime-matrix-<runtime>.log` — one section per runtime.
- Local reproduction (same command as CI, still isolated in Docker):
  ```bash
  bash docker/runtime-verify/ci-run.sh
  # one runtime only:
  GO_TEST_RUN='^TestRuntimeMatrix$/^claude$' bash docker/runtime-verify/ci-run.sh
  ```
  `GOPROXY`/`GOSUMDB` can be overridden (e.g. `GOPROXY=https://goproxy.cn,direct`)
  for slow networks; defaults match the GitHub runner (`proxy.golang.org`).

## Evidence

`reports/ci-runtime-matrix.log` — cold-cache run of the CI-equivalent command
(`CACHE_ROOT=/tmp/niuniu-verify-final-cache REPORT_DIR=... bash docker/runtime-verify/ci-run.sh`)
on 2026-12-27: exit 0, 8/8 runtime subtests PASS + `TestRealNiuniuAgent_MockProvider` PASS.
The script also verified `GO_TEST_RUN='^TestRuntimeMatrix$/^claude$'` (only
claude ran, PASS) and `GO_TEST_TIMEOUT=1ms` (exit 1, failure path reported).
