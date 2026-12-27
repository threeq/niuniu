#!/usr/bin/env bash
# Docker-isolated runtime verification for all eight niuniu agent runtimes.
# Builds the toolchain image, mounts the repo read-write, and runs every test
# suite INSIDE the container (never on the host).
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
for arg in "$@"; do
  if [ "$arg" = "--real-cli" ]; then
    exec bash "$SCRIPT_DIR/run-real-cli.sh"
  fi
done
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
IMAGE="${IMAGE:-niuniu-runtime-verify:local}"
REPORT_DIR="${REPORT_DIR:-$SCRIPT_DIR/reports}"
mkdir -p "$REPORT_DIR"

echo "==> building Docker image $IMAGE"
docker build -f "$SCRIPT_DIR/Dockerfile" -t "$IMAGE" "$REPO_ROOT" || exit 1

run_suite() {
  local name="$1"; shift
  echo "==> [$name] go test $*"
  docker run --rm \
    -v "$REPO_ROOT:/src" \
    -v "niuniu-runtime-verify-gocache:/root/.cache/go-build" \
    -v "niuniu-runtime-verify-gomod:/go/pkg/mod" \
    -w /src/server \
    -e GOTOOLCHAIN=local \
    -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" \
    -e GOSUMDB="${GOSUMDB:-sum.golang.google.cn}" \
    "$IMAGE" \
    go test -count=1 -timeout 20m "$@" 2>&1 | tee "$REPORT_DIR/$name.log"
  return "${PIPESTATUS[0]}"
}

status=0
run_suite runtime-matrix -v ./internal/runtimetest || status=1
run_suite service-regression -v ./internal/service \
  -run 'TestBotService_TaskWorkspaceInheritsBotCliType|TestEnvProviderService_CreatePersistsEnabled|TestWorkspaceService_GenerateWorkspaceAgentInstructions_NiuniuAndDSHUseAgentsMD|TestBotConfigFiles|TestBotService_MainWorkspaceProvisioningAndIsolation|TestBotContext|TestSkillDirFor_AllAgents|TestSkillManager_|TestWorkspaceAgentTargetFor|TestRenderCodexAgentTOML|TestIsManagedByNiuniuTOML|TestUnquoteTOMLBasic|TestMaterializeWorkspaceSkills_|TestSceneProjector_|TestCleanWorkspaceAgents_|TestAgentManager_StartRejectsUnsupportedPTYCliTypes' || status=1
run_suite harness-regression -v ./internal/harness -run 'TestInstructionFileForCLI' || status=1
run_suite agentproxy-regression -v ./internal/agentproxy \
  -run 'TestRefreshBotContext|TestWriteBotGeneratedFiles|TestRenderBotContext|TestWriteBotContextInstructionBlock|TestRefreshBotContextForTurn|TestSendLoopReleasesRunningBeforeAgentDonePublication|TestAgentDoneImmediateSendRepeated|TestFinalizeSendLoopTurnForLoopDrainsRacedMessage|TestRefreshBotContext_BusyCoalesceRepeated' || status=1
run_suite api-e2e -v ./internal/api \
  -run 'TestBotWorkspaceConfigFilesE2E|TestBotMemoryAutoPipeline_NoManualMemoryAPICalls|TestBotMemoryMCP_ToolsAuthScopeAndAudit|TestStartAgent_UnsupportedPTYCliTypes' || status=1

echo "==> suites finished (exit=$status); logs in $REPORT_DIR"
exit "$status"
