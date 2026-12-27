#!/usr/bin/env bash
# CI entry point for the Docker-isolated multi-agent runtime matrix.
#
# Builds docker/runtime-verify/Dockerfile and runs server/internal/runtimetest
# (fake-CLI matrix for all eight runtimes + the real niuniu-agent binary against
# a local mock Anthropic provider) INSIDE the container. No real agent CLI,
# credential, or paid provider is used. Logs are split per runtime so a red run
# points directly at the failing runtime.
#
# Env overrides:
#   IMAGE            image tag (default niuniu-runtime-verify:ci)
#   CACHE_ROOT       host dir for Go build/module caches (default ${RUNNER_TEMP:-/tmp}/niuniu-runtime-verify)
#   REPORT_DIR       host dir for logs (default docker/runtime-verify/reports/ci)
#   GO_TEST_RUN      optional go test -run regex to split the matrix
#                    (e.g. '^TestRuntimeMatrix$/^(claude|codex)$')
#   GO_TEST_TIMEOUT  go test timeout (default 20m)
#   GOPROXY/GOSUMDB  module proxy settings in the container
#   CONTAINER_USER   'host' (default: map to host uid:gid) or 'root'
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
IMAGE="${IMAGE:-niuniu-runtime-verify:ci}"
CACHE_ROOT="${CACHE_ROOT:-${RUNNER_TEMP:-/tmp}/niuniu-runtime-verify}"
REPORT_DIR="${REPORT_DIR:-$SCRIPT_DIR/reports/ci}"
GO_TEST_RUN="${GO_TEST_RUN:-}"
GO_TEST_TIMEOUT="${GO_TEST_TIMEOUT:-20m}"

mkdir -p "$CACHE_ROOT/go-build" "$CACHE_ROOT/go-mod" "$CACHE_ROOT/gopath" "$CACHE_ROOT/home" "$REPORT_DIR"

TEST_LOG="$REPORT_DIR/runtime-matrix.log"
rm -f "$TEST_LOG" "$REPORT_DIR"/runtime-matrix-*.log

echo "==> building Docker image $IMAGE"
if ! docker build -f "$SCRIPT_DIR/Dockerfile" -t "$IMAGE" "$REPO_ROOT"; then
  echo "runtime-verify: docker build failed" >&2
  exit 1
fi

user_args=()
if [ "${CONTAINER_USER:-host}" != "root" ] && [ "$(id -u)" -ne 0 ]; then
  user_args=(--user "$(id -u):$(id -g)")
fi

go_test_args=(-count=1 -timeout "$GO_TEST_TIMEOUT" -v)
if [ -n "$GO_TEST_RUN" ]; then
  go_test_args+=(-run "$GO_TEST_RUN")
fi
go_test_args+=(./internal/runtimetest)

echo "==> [runtime-matrix] go test ${go_test_args[*]}"
docker run --rm \
  "${user_args[@]}" \
  -v "$REPO_ROOT:/src" \
  -v "$CACHE_ROOT/go-build:/cache/go-build" \
  -v "$CACHE_ROOT/go-mod:/cache/go-mod" \
  -v "$CACHE_ROOT/gopath:/cache/gopath" \
  -v "$CACHE_ROOT/home:/cache/home" \
  -w /src/server \
  -e HOME=/cache/home \
  -e GOCACHE=/cache/go-build \
  -e GOMODCACHE=/cache/go-mod \
  -e GOPATH=/cache/gopath \
  -e GOTOOLCHAIN=local \
  -e GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}" \
  -e GOSUMDB="${GOSUMDB:-sum.golang.org}" \
  "$IMAGE" \
  go test "${go_test_args[@]}" 2>&1 | tee "$TEST_LOG"
status=${PIPESTATUS[0]}

# Split the verbose log into one file per TestRuntimeMatrix/<runtime> subtest.
# Subtests run sequentially, so each section between "=== RUN" markers belongs
# to exactly one runtime; deferred "--- PASS/FAIL: TestRuntimeMatrix/<rt>"
# result lines are appended to the matching runtime's file.
awk -v outdir="$REPORT_DIR" '
  function runtime_file(name) {
    gsub(/[^a-zA-Z0-9_.-]/, "_", name)
    return outdir "/runtime-matrix-" name ".log"
  }
  /^=== RUN   TestRuntimeMatrix\// {
    name = $0
    sub(/^=== RUN[[:space:]]+TestRuntimeMatrix\//, "", name)
    sub(/[[:space:]].*$/, "", name)
    out = runtime_file(name)
    printf "" > out
    print > out
    insec = 1
    next
  }
  /^=== (RUN|PAUSE|CONT) / {
    insec = 0
  }
  insec { print > out }
  /^[[:space:]]*--- (PASS|FAIL|SKIP): TestRuntimeMatrix\// {
    line = $0
    sub(/^.*TestRuntimeMatrix\//, "", line)
    sub(/[[:space:]].*$/, "", line)
    sub(/\/.*$/, "", line)
    print >> runtime_file(line)
  }
' "$TEST_LOG" 2>/dev/null

echo
echo "==> runtime matrix summary"
fail_count=0
summary_lines=()
seen_tests=""
while IFS= read -r line; do
  line="${line#"${line%%[![:space:]]*}"}"
  if [[ "$line" =~ ^---\ (PASS|FAIL|SKIP):\ (TestRuntimeMatrix/[^ ]+|TestRealNiuniuAgent_MockProvider) ]]; then
    state="${BASH_REMATCH[1]}"
    test_name="${BASH_REMATCH[2]}"
    case $'\n'"$seen_tests" in
      *$'\n'"$test_name"$'\n'*) continue ;;
    esac
    seen_tests="${seen_tests}${test_name}"$'\n'
    echo "  $state  $test_name"
    summary_lines+=("| \`$test_name\` | $state |")
    if [ "$state" = "FAIL" ]; then
      fail_count=$((fail_count + 1))
      echo "  --- failing output for $test_name (last 80 lines of $TEST_LOG) ---"
      if [[ "$test_name" == TestRuntimeMatrix/* ]]; then
        rt="${test_name#TestRuntimeMatrix/}"
        rt_log="$REPORT_DIR/runtime-matrix-$rt.log"
      else
        rt_log="$TEST_LOG"
      fi
      tail -n 80 "$rt_log" 2>/dev/null | sed 's/^/    /'
      if [ "${GITHUB_ACTIONS:-}" = "true" ]; then
        echo "::error title=Runtime matrix failed::${test_name} failed — see artifact runtime-matrix-logs (${rt_log##*/})"
      fi
    fi
  fi
done < "$TEST_LOG"

if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  {
    echo "## Multi-agent runtime matrix (Docker)"
    echo
    echo "| Test | Result |"
    echo "| --- | --- |"
    printf '%s\n' "${summary_lines[@]}"
    echo
    echo "Per-runtime logs are in the \`runtime-matrix-logs\` workflow artifact."
  } >> "$GITHUB_STEP_SUMMARY"
fi

if [ "$status" -ne 0 ] || [ "$fail_count" -ne 0 ]; then
  echo "==> runtime matrix FAILED (go test exit=$status, failed tests=$fail_count); logs in $REPORT_DIR"
  exit 1
fi
echo "==> runtime matrix PASSED; logs in $REPORT_DIR"
exit 0
