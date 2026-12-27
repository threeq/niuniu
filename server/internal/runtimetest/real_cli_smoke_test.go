package runtimetest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Real-CLI smoke suite (task #36).
//
// Opt-in: only runs when NIUNIU_REAL_CLI_SMOKE=1 (set by
// docker/runtime-verify/run-real-cli.sh inside the real-cli image). The default
// runtime-verify image does not install any external agent CLI, so this suite
// skips without affecting the regular matrix run.
//
// Each subtest drives the REAL CLI binary end-to-end through the niuniu server
// and agentproxy, pointed at an in-process local mock provider (no real API
// keys, no paid/external API calls). It verifies startup, prompt/reply,
// instruction-file injection (CLAUDE.md / AGENTS.md / QWEN.md — real CLIs read
// AGENTS.md for codex/omp/goose/cursor; OMP.md/GOOSE.md were never read),
// Bot context / memory injection and MCP tool availability (niuniu-mcp tool
// call round trip writing a Bot memory).

var realCLISmokeOrder = []string{"claude", "codex", "qwen", "omp", "goose", "cursor"}

func TestRealCLISmoke(t *testing.T) {
	if os.Getenv("NIUNIU_REAL_CLI_SMOKE") != "1" {
		t.Skip("real-CLI smoke disabled (set NIUNIU_REAL_CLI_SMOKE=1 inside docker/runtime-verify/run-real-cli.sh)")
	}
	for _, cliType := range realCLISmokeOrder {
		cliType := cliType
		t.Run(cliType, func(t *testing.T) {
			runRealCLISmoke(t, cliType)
		})
	}
}

func realCLIBinaryName(cliType string) string {
	switch cliType {
	case "cursor":
		return "agent"
	default:
		return cliType
	}
}

// realCLICommandKey is the server config command slot for cliType.
func realCLICommandKey(cliType string) string {
	switch cliType {
	case "cursor":
		return "agent"
	default:
		return cliType
	}
}

func resolveRealCLI(t *testing.T, cliType string) (bin, version string, ok bool) {
	t.Helper()
	name := realCLIBinaryName(cliType)
	if dir := strings.TrimSpace(os.Getenv("NIUNIU_REAL_CLI_DIR")); dir != "" {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			bin = candidate
		}
	}
	if bin == "" {
		p, err := exec.LookPath(name)
		if err != nil {
			return "", "", false
		}
		bin = p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
	version = strings.TrimSpace(string(out))
	if err != nil {
		t.Logf("real %s binary %s --version failed: %v: %s", cliType, bin, err, version)
		return bin, version, false
	}
	if strings.Contains(strings.ToLower(version), "fake-") || strings.Contains(version, "fakecli") {
		t.Fatalf("resolved %s points at the fake CLI (%s), refusing to run real-CLI smoke", cliType, bin)
	}
	return bin, version, true
}

func realCLISmokeEnv() map[string]string {
	return map[string]string{
		"CI":       "1",
		"NO_COLOR": "1",
		// Claude Code refuses --dangerously-skip-permissions when running as
		// root unless it is told it is inside a sandbox; this suite only ever
		// runs inside the throwaway Docker verification container.
		"IS_SANDBOX": "1",
		"NO_PROXY":   "127.0.0.1,localhost",
		"no_proxy":   "127.0.0.1,localhost",
		// Keep the real CLIs from phoning home for telemetry/updates during the
		// isolated smoke run (the model traffic is pointed at the local mock).
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"DISABLE_AUTOUPDATER":                      "1",
		"DISABLE_TELEMETRY":                        "1",
		"DISABLE_ERROR_REPORTING":                  "1",
		"CLAUDE_CODE_DISABLE_UPDATE_CHECK":         "1",
		"GOOSE_DISABLE_KEYRING":                    "1",
		"GOOSE_TELEMETRY_ENABLED":                  "false",
		"OTEL_SDK_DISABLED":                        "true",
	}
}

func runRealCLISmoke(t *testing.T, cliType string) {
	ctx := context.Background()

	realBin, version, ok := resolveRealCLI(t, cliType)
	if !ok {
		t.Skipf("real %s CLI is not installed in this image (binary=%q); skipping", cliType, realBin)
	}
	t.Logf("real %s CLI: %s (%s)", cliType, realBin, version)

	if cliType == "cursor" {
		// Cursor CLI's ACP handshake requires a Cursor account (agent login or
		// CURSOR_API_KEY) and it has no documented env to redirect model traffic
		// to a local OpenAI/Anthropic-compatible mock. Running it would require a
		// real credential / external paid API, which the smoke suite forbids.
		t.Skipf("SKIP: real cursor CLI (%s) requires Cursor account auth (login/CURSOR_API_KEY) and cannot target the local mock provider; skipped, not counted as pass", version)
	}

	mock := newMockProvider(t, cliType, true)
	env := newMatrixEnv(t, matrixOptions{
		commandOverrides: map[string]string{realCLICommandKey(cliType): realBin},
		extraEnv:         realCLISmokeEnv(),
	})

	env.createEnvAccount("real-cli-"+cliType, "test-fake-api-key")
	provider := env.createEnvProvider("real-cli-"+cliType+"-provider",
		map[string]string{"anthropic": mock.URL(), "openai": mock.URL() + "/v1"},
		"fake-model", "${ACCOUNT:real-cli-"+cliType+"}")

	bot := env.createBot(cliType, provider.ID)
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID
	mainWS, err := env.q.GetWorkspace(ctx, mainID)
	require.NoError(t, err)

	env.writeMemory(bot.ID, map[string]any{
		"scope": "bot", "kind": "preference", "source_type": "manual",
		"content": "MEM-BOT-" + cliType + " 发布前先跑 smoke tests",
	})
	env.waitForFileContent(filepath.Join(mainWS.Path, "MEMORY.md"), "MEM-BOT-"+cliType, 3*time.Second)

	// Instruction file for this CLI must contain the managed Bot context.
	instrPath := filepath.Join(mainWS.Path, instructionFileFor(cliType))
	readFileContains(t, instrPath,
		"Bot 主对话边界", "<!-- BEGIN niuniu:bot-context -->", "<!-- END niuniu:bot-context -->",
		"SOUL-CORE-"+cliType, "POLICY-"+cliType, "MEM-BOT-"+cliType)

	// Real end-to-end turn through the real CLI.
	ev := env.sendAndWait(mainID, "hello real "+cliType+" smoke tests", false)
	assert.Contains(t, ev.Content, mock.finalReply())

	// The per-session MCP config (with session token) is written at spawn.
	checkRealCLIDiskMCPConfig(t, cliType, mainID, mainWS.Path, env.baseURL)

	reqs := mock.Requests()
	require.NotEmpty(t, reqs, "real %s CLI never called the local mock provider", cliType)
	toolNames := mock.ToolNames()
	t.Logf("real %s: %d mock request(s), advertised tool count=%d (%s)",
		cliType, len(reqs), len(toolNames), truncateToolNames(toolNames, 10))
	t.Logf("real %s: request paths=%v", cliType, mockRequestPaths(reqs))

	text := mock.RequestText()
	// Per-turn Bot context block must reach the model.
	assert.Contains(t, text, "<!-- BEGIN niuniu:bot-context-turn -->",
		"per-turn bot-context-turn prompt missing from real CLI model request")
	// Managed Bot context (from the CLI instruction file) must reach the model.
	assert.Contains(t, text, "SOUL-CORE-"+cliType,
		"SOUL-CORE missing from real CLI model request (instruction file not injected?)")
	assert.Contains(t, text, "POLICY-"+cliType,
		"POLICY missing from real CLI model request (instruction file not injected?)")
	assert.Contains(t, text, "MEM-BOT-"+cliType,
		"Bot memory missing from real CLI model request")

	// MCP tool surface must be visible to the model (config loaded by real CLI).
	// Some CLIs (newer Claude Code / Qwen / Codex namespace) expose MCP tools
	// via deferred lists or namespaced groups; omp exposes them as bash
	// subcommands in its system prompt after connecting to niuniu-mcp.
	hasMemoryTool := false
	for _, name := range toolNames {
		if strings.Contains(strings.ToLower(name), "bot_memory_write") {
			hasMemoryTool = true
		}
	}
	if !hasMemoryTool && strings.Contains(text, "mcp__niuniu__bot_memory_write") {
		hasMemoryTool = true
		t.Logf("real %s: bot_memory_write advertised via deferred-tool list", cliType)
	}
	ompMCP := strings.Contains(text, "mcp-niuniu") && strings.Contains(text, "MCP server niuniu")
	if cliType == "omp" {
		assert.True(t, ompMCP,
			"real omp CLI did not expose the connected niuniu MCP server in its system prompt")
		t.Logf("real omp: niuniu MCP server exposed as bash tool group (mcp-niuniu)")
	} else {
		assert.True(t, hasMemoryTool,
			"real %s CLI did not advertise niuniu MCP bot_memory_write tool; tools=%v", cliType, toolNames)
	}

	// The mock answered with a tool call to the real MCP tool (when advertised);
	// the real CLI must have executed it via real niuniu-mcp, writing the memory.
	if hasMemoryTool && cliType != "omp" {
		env.waitForMemory(bot.ID, 15*time.Second, func(m api.BotMemoryResponse) bool {
			return strings.Contains(m.Content, mock.toolMemoryContent())
		})
		assert.Contains(t, mock.RequestText(), mock.toolMemoryContent(),
			"tool result from real niuniu-mcp should be fed back to the model")
	}

	// Codex provider home should point at the local mock (no external endpoint).
	if cliType == "codex" {
		codexHome := filepath.Join(env.homeDir, ".niuniu", "codex-homes", fmt.Sprintf("ws-%d", mainID), "config.toml")
		readFileContains(t, codexHome, mock.URL()+"/v1", "fake-model", "wire_api = \"responses\"")
	}

	status, _ := env.waitSessionIdle(mainID)
	assert.Equal(t, "idle", status)
}

func truncateToolNames(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:n], ", ") + fmt.Sprintf(", ...(+%d)", len(names)-n)
}

func mockRequestPaths(reqs []mockRequest) []string {
	out := make([]string, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}

// checkRealCLIDiskMCPConfig verifies the on-disk MCP configuration written by
// niuniu for CLIs that use file-based MCP configs. goose (and cursor) receive
// mcpServers over the ACP session/new wire request instead, which is verified
// via the model request's advertised tools.
func checkRealCLIDiskMCPConfig(t *testing.T, cliType string, wsID int64, wsPath, apiBase string) {
	t.Helper()
	switch cliType {
	case "claude":
		entry := parseJSONMCPServerFile(t, filepath.Join(wsPath, ".mcp.json"))
		validateMCPEntry(t, entry, wsID, apiBase)
		readFileContains(t, filepath.Join(wsPath, ".claude", "settings.json"), "hooks")
	case "qwen":
		entry := parseJSONMCPServerFile(t, filepath.Join(wsPath, ".mcp.json"))
		validateMCPEntry(t, entry, wsID, apiBase)
		local := parseJSONMCPServerFile(t, filepath.Join(wsPath, ".qwen", "settings.local.json"))
		assert.Equal(t, entry.Args, local.Args, "qwen settings.local.json args must match .mcp.json")
	case "omp":
		entry := parseJSONMCPServerFile(t, filepath.Join(wsPath, ".mcp.json"))
		validateMCPEntry(t, entry, wsID, apiBase)
		ompEntry := parseJSONMCPServerFile(t, filepath.Join(wsPath, ".omp", "mcp.json"))
		assert.Equal(t, entry.Args, ompEntry.Args, "omp .omp/mcp.json args must match .mcp.json")
	case "codex":
		entry := parseCodexConfigToml(t, filepath.Join(wsPath, ".codex", "config.toml"))
		validateMCPEntry(t, entry, wsID, apiBase)
	case "goose", "cursor":
		// ACP session/new mcpServers: wire-level, verified via mock tool list.
	}
}
