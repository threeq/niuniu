#!/usr/bin/env bash
# Opt-in Docker-isolated smoke suite for the REAL agent CLIs (claude / codex /
# qwen / omp / goose / cursor with a local mock provider; no real API keys).
#
# Kept separate from run.sh / Dockerfile because the real-CLI image is large
# (it installs the actual CLIs) and default CI must not depend on it.
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
IMAGE="${IMAGE:-niuniu-real-cli-verify:local}"
REPORT_DIR="${REPORT_DIR:-$SCRIPT_DIR/reports}"
LOG="${LOG:-$REPORT_DIR/real-cli-smoke.log}"
mkdir -p "$REPORT_DIR"

echo "==> building Docker image $IMAGE (Dockerfile.real-cli)"
docker build -f "$SCRIPT_DIR/Dockerfile.real-cli" -t "$IMAGE" "$REPO_ROOT" || exit 1

echo "==> [real-cli-smoke] go test -v ./internal/runtimetest -run TestRealCLISmoke"
docker run --rm \
  -v "$REPO_ROOT:/src" \
  -v "niuniu-runtime-verify-gocache:/root/.cache/go-build" \
  -v "niuniu-runtime-verify-gomod:/go/pkg/mod" \
  -w /src/server \
  -e GOTOOLCHAIN=local \
  -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" \
  -e GOSUMDB="${GOSUMDB:-sum.golang.google.cn}" \
  -e NIUNIU_REAL_CLI_SMOKE=1 \
  "$IMAGE" \
  go test -count=1 -v -timeout 10m ./internal/runtimetest -run '^TestRealCLISmoke$' 2>&1 | tee "$LOG"
status="${PIPESTATUS[0]}"

echo "==> real-cli smoke finished (exit=$status); log in $LOG"
exit "$status"
