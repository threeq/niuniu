# 真实 CLI Docker 隔离冒烟测试报告（任务 #36）

- 日期：2026-12-27
- 分支：`ws-67/main`
- 环境：macOS Docker Desktop，镜像 `niuniu-real-cli-verify:local`（基于 `golang:1.25-bookworm` + Node 22.24.0，linux/arm64，约 4.45GB，**可选镜像**）
- 隔离原则：所有被测真实 CLI / server / niuniu-mcp / 测试均在 Docker 容器内执行；未在本机直接运行任何被测 CLI。
- 凭证：本地 in-process mock provider + 测试假值（`test-fake-api-key`），未使用任何真实密钥，未访问任何外网付费 API；CLI 的模型请求只指向 `127.0.0.1` 的 mock。

## 1. 交付物与运行方式

| 文件 | 作用 |
| --- | --- |
| `docker/runtime-verify/Dockerfile.real-cli` | 可选重镜像：安装真实 claude / codex / qwen / omp / goose / cursor CLI（版本固定） |
| `docker/runtime-verify/run-real-cli.sh` | 构建真实 CLI 镜像并在容器内运行真实 CLI 冒烟套件 |
| `docker/runtime-verify/run.sh` | 新增 `--real-cli` 开关：`bash docker/runtime-verify/run.sh --real-cli` 转发到上述脚本；默认行为不变（不构建真实 CLI 镜像） |
| `server/internal/runtimetest/mockprovider_test.go` | 本地 mock provider（Anthropic Messages / OpenAI Chat Completions / OpenAI Responses / models / count_tokens / props），支持 SSE 流式与工具调用回环，并记录全部请求 |
| `server/internal/runtimetest/real_cli_smoke_test.go` | `TestRealCLISmoke`（仅在 `NIUNIU_REAL_CLI_SMOKE=1` 时运行；默认 `go test ./internal/runtimetest` 自动 skip） |
| `docker/runtime-verify/reports/real-cli-smoke.log` | 本次容器内实际运行证据 |
| `docker/runtime-verify/REAL_CLI_SMOKE.md` | 本报告 |

运行：

```bash
# 仅真实 CLI 冒烟（会构建 4.45GB 可选镜像）
bash docker/runtime-verify/run-real-cli.sh

# 等价写法
bash docker/runtime-verify/run.sh --real-cli
```

默认套件（`bash docker/runtime-verify/run.sh`，只构建 1.23GB 的 `Dockerfile` 镜像）**不依赖**本镜像；`TestRealCLISmoke` 在未设置 `NIUNIU_REAL_CLI_SMOKE=1` 时直接 skip。

镜像内固定版本：

| CLI | 版本 | 安装方式 |
| --- | --- | --- |
| claude | 2.1.358 | `@anthropic-ai/claude-code` (npm) |
| codex | 0.180.0 | `@openai/codex` (npm) |
| qwen | 0.32.0 | `@qwen-code/qwen-code` (npm) |
| omp | 19.8.14 | `can1357/oh-my-pi` release binary |
| goose | 1.64.0 | `aaif-goose/goose` release `goose-acp`（包装为 `goose acp`） |
| cursor | 2026.12.23-045d656 | `https://cursor.com/install` |

## 2. 覆盖矩阵与结果

容器内实际运行结果（`docker/runtime-verify/reports/real-cli-smoke.log`）：

| CLI | 覆盖项 | 结果 | 说明 |
| --- | --- | --- | --- |
| claude | 启动/真实模型请求、CLAUDE.md 注入、Bot 上下文/记忆/`bot-context-turn`、`.mcp.json` + `.claude/settings.json`、MCP 工具调用写入 Bot 记忆 | **PASS** | 新版 Claude Code 将 MCP 工具延迟到 `ToolSearch`：mock 依次返回 `ToolSearch` → `mcp__niuniu__bot_memory_write` 调用 → 最终回复；真实 CLI 通过真实 `niuniu-mcp` 成功写入 `REAL-CLI-TOOL-MEMORY-claude` |
| codex | 启动/app-server、AGENTS.md 注入、Bot 上下文/记忆/`bot-context-turn`、`.codex/config.toml`、CODEX_HOME 指向本地 mock、MCP 工具调用写入记忆 | **PASS** | `tools` 中 `mcp__niuniu` 命名空间下嵌套 `bot_memory_write`；mock 以 `function_call{name:"bot_memory_write", namespace:"mcp__niuniu"}` 调用成功，真实 CLI 通过 `niuniu-mcp` 写入 `REAL-CLI-TOOL-MEMORY-codex`，下一轮请求带回 tool 结果 |
| qwen | 启动/one-shot stream-json、QWEN.md 注入、Bot 上下文/记忆/`bot-context-turn`、`.mcp.json` + `.qwen/settings.local.json`、MCP 工具调用写入记忆 | **PASS** | Qwen Code 将 MCP 工具延迟到 `tool_search` + `tool_call` 代理；mock 依次返回 `tool_search(select:mcp__niuniu__bot_memory_write)` → `tool_call` → 最终回复，真实 CLI 通过 `niuniu-mcp` 写入 `REAL-CLI-TOOL-MEMORY-qwen` |
| omp | 启动/`--mode rpc`、AGENTS.md 注入、Bot 上下文/记忆/`bot-context-turn`、`.mcp.json` + `.omp/mcp.json`、MCP 连接与工具暴露 | **PASS** | 真实 omp 连接 `niuniu-mcp` 并在 system prompt 暴露 `mcp-niuniu` bash 工具组（113 个 MCP 工具）；omp 以 bash 子命令形态调用 MCP，不是 LLM tool_call，因此校验“连接 + 工具已枚举暴露”+ 真实回复 |
| goose | 启动/ACP 握手、AGENTS.md 注入、Bot 上下文/记忆/`bot-context-turn`、ACP `session/new` mcpServers、MCP 工具调用写入记忆 | **PASS** | 修复后真实 `goose-acp` 启动并流式返回回复；模型 `tools` 包含 `niuniu__bot_memory_write` 等 113 个 MCP 工具；mock 返回工具调用后真实 CLI 通过 `niuniu-mcp` 写入 `REAL-CLI-TOOL-MEMORY-goose` |
| cursor | 仅验证二进制安装与 `--version` | **SKIP** | Cursor CLI 的 ACP 认证需要 Cursor 账号（`agent login` 或 `CURSOR_API_KEY`），且没有将模型流量重定向到本地 OpenAI/Anthropic mock 的配置项；为避免使用真实凭据/外网付费 API，**跳过并记录原因，不计为通过** |

每个非跳过 CLI 的断言（`runRealCLISmoke`）：

1. 解析到真实二进制并校验 `--version` 不是 fake CLI；
2. 通过 niuniu HTTP API 创建 env account / provider（base_url 指向本地 mock）/ Bot（对应 `cli_type`）；
3. 写入 Bot 记忆并等待 `MEMORY.md` 更新；断言指令文件包含 `Bot 主对话边界`、`<!-- BEGIN niuniu:bot-context -->`、`SOUL-CORE-*`、`POLICY-*`、`MEM-BOT-*`；
4. 发送消息并等待 `agent_done`；断言收到 mock 返回的最终回复；
5. 断言模型请求（全部由本地 mock 记录）包含 `bot-context-turn`、`SOUL-CORE-*`、`POLICY-*`、`MEM-BOT-*`；
6. 断言 MCP 配置落盘位置与内容（`.mcp.json`/`.codex/config.toml`/`.qwen/settings.local.json`/`.omp/mcp.json`，含 `--api-base`/`--workspace-id`/`NIUNIU_MCP_TOKEN`）；
7. 断言 MCP 工具对模型可见并完成工具调用回环：mock 返回对 `bot_memory_write` 的调用，真实 CLI 执行真实 `niuniu-mcp` 后 Bot 记忆中出现 `REAL-CLI-TOOL-MEMORY-<cli>`，且下一轮请求包含该工具结果。

`codex` 额外断言 `CODEX_HOME/config.toml` 指向本地 mock（无外部端点）。

## 3. 发现并修复的真实 CLI 集成问题（stub 无法发现）

| # | 模块 | 真实 CLI 现象 | 根因 | 修复 | 验证 |
| --- | --- | --- | --- | --- | --- |
| 1 | goose ACP 握手 | `goose initialize error: Invalid params`（`invalid type: string "v1", expected u16`） | `agentbackend/goose` 发送 `protocolVersion:"v1"` 字符串；ACP 规范是整数 `1` | `initializeParams.ProtocolVersion` 改为 `int`，发送 `1` | `TestRealCLISmoke/goose`、`go test ./internal/agentbackend/goose` |
| 2 | goose ACP 会话更新/回合结束 | 真实 goose 回复后 niuniu 收不到事件/超时 | 真实 goose（1.64）使用标准 ACP：`session/update` 带 `sessionUpdate` 判别字段（如 `agent_message_chunk`），`session/prompt` 响应在回合结束才返回 `{stopReason, usage}`；旧后端只认 `status/events` 旧变体，且同步等待 `session/prompt` 响应造成事件死锁 | 保留旧变体兼容的同时新增标准 ACP `sessionUpdate` 映射（文本/工具/用量）；`session/prompt` 异步发送，由响应 `stopReason` 结束回合并回填 usage；支持带 id 的标准 `session/request_permission` | `TestRealCLISmoke/goose`、`TestRuntimeMatrix/goose`、`internal/agentbackend/goose` 全部通过 |
| 3 | goose provider 环境变量 | 真实 goose 不向 mock 发请求（走默认 `api.openai.com`） | 新版本 goose openai provider 读取标准 `OPENAI_BASE_URL`/`OPENAI_API_KEY`；旧 `GOOSE_PROVIDER__TYPE/HOST/API_KEY` 已不被读取 | `goose_exec.go` 在保留旧三元组的同时注入 `OPENAI_BASE_URL` / `OPENAI_API_KEY` | `TestRealCLISmoke/goose` |
| 4 | goose ACP MCP 配置 | 真实 goose 完全忽略 `mcpServers`（无任何 `niuniu-mcp` 调用） | ACP v1 schema 要求 `{type:"stdio", name, command, args, env:[{name,value}]}`；`NewSessionRequest.mcpServers` 对非法项是“静默跳过”，旧的 `{name, config:{...}}` 形状被丢弃 | `mcpServersParam` 改为标准 ACP `McpServerStdio` 形状（`type:"stdio"` + env 数组）；更新 `goose_test.go` 断言 | `TestRealCLISmoke/goose`（123 tools 含 113 个 niuniu 工具）、`TestRuntimeMatrix/goose` |
| 5 | omp / goose 指令文件 | 真实 omp / goose 的模型请求不含 `SOUL-CORE` / `POLICY`（Bot 上下文未注入） | 真实 omp（oh-my-pi）与 goose 都读取 `AGENTS.md`，不读取 `OMP.md` / `GOOSE.md`；此前 stub 测试仅验证文件写入，未验证 CLI 实际读取 | 统一 omp/goose 的指令文件为 `AGENTS.md`（与 codex/cursor 一致），同步 `workspace.go`、`bot_main.go`、`kb_expose.go`、`harness/claudemd.go` 及相关测试 | `TestRealCLISmoke/omp`、`TestRealCLISmoke/goose`、`TestRuntimeMatrix/*`、service/harness 回归全部通过 |

> 备注：`IS_SANDBOX=1` 仅由真实 CLI 冒烟测试注入（容器内以 root 运行时 Claude Code 拒绝 `--dangerously-skip-permissions`），不属于产品配置变更。

## 4. 默认套件回归

在 `niuniu-real-cli-verify:local` 容器内（不设置 `NIUNIU_REAL_CLI_SMOKE`，`TestRealCLISmoke` 自动 skip）回归：

- `go test ./internal/agentbackend/goose` — PASS
- `go test ./internal/harness -run TestInstructionFileForCLI` — PASS
- `go test ./internal/runtimetest -run 'TestRuntimeMatrix|TestRealNiuniuAgent_MockProvider'` — PASS（8 运行时矩阵 + 真实 niuniu-agent E2E）
- `go test ./internal/service -run '...'`（`run.sh` 列出的服务层回归）— PASS
- `go test ./internal/api -run '...'`（`run.sh` 列出的 API E2E）— PASS
- `go test ./internal/agentproxy -run '...|Goose|Omp|OMP'` — PASS
- `go vet ./internal/agentbackend/goose ./internal/agentproxy ./internal/runtimetest ./internal/service ./internal/harness` — 通过

## 5. 限制与后续

- 真实 CLI 冒烟依赖外网构建可选镜像（下载 npm 包 / GitHub release / Cursor installer）；已通过固定版本与 Docker layer 缓存保证可重复性。默认 CI 不构建该镜像。
- `cursor` 未覆盖真实模型回环（原因见上表）。若未来提供可指向本地兼容 endpoint 的 Cursor CLI，可在 `runRealCLISmoke` 中补充同样断言并移除 skip。
- 真实 CLI 的协议随版本漂移（本次即发现 Claude Code 延迟工具、Codex namespace 工具、Qwen tool_search/tool_call 代理、goose ACP 标准更新与 MCP schema 等变化），建议版本升级时重新运行 `run-real-cli.sh`。
- `omp` 通过 bash 工具组（`mcp-niuniu`）调用 MCP，未走 LLM 工具调用，因此其 MCP 断言为“真实连接 + 工具枚举暴露”，不包含 `bot_memory_write` 调用回环。
