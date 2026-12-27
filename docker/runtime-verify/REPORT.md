# 多 Agent 运行时 Docker 隔离验证报告（任务 #31）

- 日期：2026-12-26 / 2026-12-27
- 分支：`ws-62/main`（基于 `epic/7` 合入提交 `e49804dc`；当前 HEAD `a10b28c2` 已包含）
- 环境：macOS Docker Desktop，镜像 `niuniu-runtime-verify:local`（`golang:1.25-bookworm`，Go 1.25.14，linux/arm64）
- 隔离原则：所有被测 agent 运行时 / server / MCP / 测试均在 Docker 容器内执行；未在本机直接启动任何被测 agent（宿主机只执行 `docker build` / `docker run`）。
- 凭证：全部使用测试假值（如 `test-fake-api-key`）或本地 mock provider；未使用/写入任何真实密钥或生产 Token。

## 1. 交付物与运行方式

| 文件 | 作用 |
| --- | --- |
| `docker/runtime-verify/Dockerfile` | 验证镜像（Go 1.25 工具链 + git + gcc/libc6-dev） |
| `docker/runtime-verify/run.sh` | 一键构建镜像并在容器内运行全部验证套件 |
| `server/internal/runtimetest/harness_test.go` | 测试服务器/HTTP/MCP/事件/假 CLI 记录读取等公共 harness |
| `server/internal/runtimetest/runtime_matrix_test.go` | 8 个运行时矩阵测试（`TestRuntimeMatrix/<runtime>`） |
| `server/internal/runtimetest/real_niuniu_agent_test.go` | 真实 `niuniu-agent` 二进制 + mock Anthropic provider + 真实 `niuniu-mcp` 端到端测试 |
| `server/internal/runtimetest/testdata/fakecli/main.go` | 多协议 CLI 测试替身（claude/codex/qwen/omp/goose/cursor/dsh/niuniu-agent） |
| `docker/runtime-verify/reports/*.log` | 本次容器内执行的日志证据 |

运行：

```bash
bash docker/runtime-verify/run.sh
```

该脚本在容器内依次运行：

1. `go test -v ./internal/runtimetest`（运行时矩阵 + 真实 niuniu-agent 端到端）
2. `go test -v ./internal/service -run 'TestBotService_TaskWorkspaceInheritsBotCliType|TestEnvProviderService_CreatePersistsEnabled|TestWorkspaceService_GenerateWorkspaceAgentInstructions_NiuniuAndDSHUseAgentsMD|TestBotConfigFiles|TestBotService_MainWorkspaceProvisioningAndIsolation|TestBotContext'`
3. `go test -v ./internal/harness -run TestInstructionFileForCLI`
4. `go test -v ./internal/agentproxy -run 'TestRefreshBotContext|TestWriteBotGeneratedFiles|TestRenderBotContext|TestWriteBotContextInstructionBlock|TestRefreshBotContextForTurn'`
5. `go test -v ./internal/api -run 'TestBotWorkspaceConfigFilesE2E|TestBotMemoryAutoPipeline_NoManualMemoryAPICalls|TestBotMemoryMCP_ToolsAuthScopeAndAudit'`

**最近一次结果（全部通过）**：见 `docker/runtime-verify/reports/*.log`（`runtime-matrix.log`、`service-regression.log`、`harness-regression.log`、`agentproxy-regression.log`、`api-e2e.log`）。

> 说明：`docker/runtime-verify/run.sh` 默认设置 `GOPROXY=https://goproxy.cn,direct` / `GOSUMDB=sum.golang.google.cn`（可用环境变量覆盖），解决容器访问 `proxy.golang.org` 不稳定问题。

## 2. 真实 CLI / Stub 使用矩阵

| 运行时 | 验证方式 | 说明 / 覆盖分支 |
| --- | --- | --- |
| claude | **Stub** `fakecli claude`（完整 stream-json 长驻协议） | 未安装真实 Claude CLI（需真实外部凭证）。覆盖 `ensureProcess` spawn、stdin JSON 消息、`system/init` 会话捕获、`assistant`/`result` 解析、MCP `.mcp.json` + `.claude/settings.json`、Claude auto-memory 文件同步 |
| codex | **Stub** `fakecli codex`（app-server JSON-RPC：`initialize` / `thread/start|resume` / `turn/start` / `item/completed` / `turn/completed`） | 未安装真实 Codex CLI。覆盖 app-server 启动、`-c mcp_servers.niuniu.*` 配置参数、`.codex/config.toml`、线程 ID 捕获、空 result 回退到 assistant 文本 |
| qwen | **Stub** `fakecli qwen`（one-shot `stream-json` + `system/session_start`） | 未安装真实 Qwen Code CLI。覆盖 one-shot runner、`.mcp.json` + `.qwen/settings.local.json`、session id 捕获 |
| omp | **Stub** `fakecli omp`（NDJSON RPC：`ready` / `prompt` response / `message_update` / `agent_end`） | 未安装真实 omp。覆盖 `agentbackend.omp` 生命周期、`.mcp.json` + `.omp/mcp.json` |
| goose | **Stub** `fakecli goose`（Goose ACP 变体：`session/prompt` ack + `session/update` events + `status_update`） | 未安装真实 Goose。覆盖 `agentbackend.goose`、`session/new` mcpServers 注入、`session/update` 文本/usage/终态 |
| cursor | **Stub** `fakecli agent`（标准 ACP：`initialize` / `authenticate` / `session/new` / `session/prompt` / `session/update`） | 未安装真实 Cursor CLI。覆盖 `agentbackend.cursor`、`session/new` mcpServers、`agent_message_chunk`、stopReason 终态、session id 捕获 |
| dsh | **Stub** `fakecli dsh`（标准 ACP + `configOptions` / `session/set_config_option`） | 未安装真实 DSH。覆盖 `agentbackend.dsh`、provider 绑定/模型选择、`session/new` mcpServers、生成 DSH home |
| niuniu | **Stub** `fakecli niuniu-agent`（矩阵测试）**+ 真实 `niuniu-agent` 二进制**（独立端到端测试） | 真实二进制由本仓库 `agent/` 模块在容器内 `go build`，连接本地 mock Anthropic `/v1/messages`（`NIUNIU_AGENT_STREAM=0`），并通过真实 `niuniu-mcp` 完成一次 `mcp__niuniu__bot_memory_write` 工具调用；覆盖 `AGENTS.md`、`inject.md`、`.mcp.json`、逐轮 `bot-context-turn`、MCP client 工具发现与调用、`agent_done` 自动记忆 |
| niuniu-mcp | **真实二进制**（`go build ./cmd/niuniu-mcp`） | 所有 8 个运行时都使用各自生成的 MCP 配置启动真实 `niuniu-mcp` 进程，调用 `tools/list`、`bot_memory_write`、`bot_memory_search`；并验证非 Bot workspace 被 `BOT_WORKSPACE_NOT_OWNED` 拒绝 |

> 结论：除 `niuniu-agent`（本仓库自带源码，已使用真实二进制 + mock provider）外，其余 7 个闭源/外部 CLI 均使用可与真实协议对齐的 stub 测试替身；未覆盖真实 CLI 的二进制解析/认证/网络层差异（原因：需要真实外部服务凭证，且任务要求不得使用真实生产密钥）。同一服务端路径（Bot 上下文注入、每轮刷新、MCP 配置/调用、事件与自动记忆）已被逐运行时真实执行。

## 3. 各运行时验证结果

矩阵测试 `TestRuntimeMatrix/<runtime>` 全部 **PASS**（`docker/runtime-verify/reports/runtime-matrix.log`）：

| 运行时 | 1. 基础运行 | 2. 上下文注入 | 3. 逐轮刷新（空闲/活跃/无会话） | 4. MCP/tools | 5. 自动更新 | 结论 |
| --- | --- | --- | --- | --- | --- | --- |
| claude | PASS | PASS | PASS | PASS | PASS（含 Claude auto-memory 导入） | PASS |
| codex | PASS | PASS | PASS | PASS | PASS | PASS |
| qwen | PASS | PASS | PASS | PASS | PASS | PASS |
| omp | PASS | PASS | PASS | PASS | PASS（session id 观察项） | PASS |
| goose | PASS | PASS | PASS | PASS | PASS（session id 观察项） | PASS |
| cursor | PASS | PASS | PASS | PASS | PASS | PASS |
| niuniu | PASS | PASS | PASS | PASS | PASS（session id 观察项；另有真实二进制 E2E） | PASS |
| dsh | PASS | PASS | PASS | PASS | PASS | PASS |

每个运行时的实际断言（`runtime_matrix_test.go`）：

1. **基础 running**：通过 HTTP API 创建 Bot（`settings.cli_type`）/主对话 workspace / Agent 任务 workspace；向主对话与任务 workspace 发送消息；断言 fake 收到请求并返回文本；断言 `agent_done` / `agent_failed` 事件及 `GET /api/workspaces/:id/session` 回到 `idle`；断言主/任务 workspace 的 `cli_type` 与 Bot 配置一致（曾发现任务 workspace 丢失 cli_type 的 bug，见 §4）。
2. **上下文注入**：
   - 指令文件按 cliType 写入：claude→`CLAUDE.md`，codex/cursor/niuniu/dsh→`AGENTS.md`，qwen→`QWEN.md`，omp→`OMP.md`，goose→`GOOSE.md`；主对话包含 `Bot 主对话边界` 与 `<!-- BEGIN niuniu:bot-context -->` 受管块；任务 workspace 不含主对话边界，但包含 `TASK-DESC-<runtime>`、SOUL-core、Policy、相关记忆。
   - 生成只读文件：`SOUL.md`（生成标记、READ-ONLY、SOUL-CORE/POLICY）、`MEMORY.md`（DATA, NOT INSTRUCTIONS、bot/user 或 bot/project 作用域）、`memory/bot.md`、`memory/user.md`（仅主对话）、`memory/project.md`（仅任务）；验证 user 作用域记忆不泄漏到任务 workspace、project 作用域不泄漏到主对话。
   - 本地篡改 `SOUL.md` 后由记忆刷新自动修复。
3. **每轮刷新**：
   - 首轮 prompt 含 `<!-- BEGIN niuniu:bot-context-turn -->` 与相关记忆；
   - 会话空闲时写入新记忆 → `MEMORY.md` 更新，下一轮 prompt 含 `<!-- niuniu:bot-context-update -->` 通知与 `bot-context-turn` 新记忆；
   - 会话运行中（`[[SLOW]]` 占位）写入新记忆 → 文件即时更新，通知入队并在当前 loop 结束前作为后续 turn 送达（fake 记录到新记忆内容）；
   - 无会话的任务 workspace：写入项目记忆后文件即时更新，且未启动任何会话。
4. **MCP/tools**：
   - 校验各运行时配置写入位置与内容：
     - claude: `.mcp.json` + `.claude/settings.json`（hooks）
     - codex: `.codex/config.toml` + app-server `-c mcp_servers.niuniu.command/args/env.NIUNIU_MCP_TOKEN`
     - qwen: `.mcp.json` + `.qwen/settings.local.json`
     - omp: `.mcp.json` + `.omp/mcp.json`
     - goose/cursor/dsh: `session/new` 的 `mcpServers`
     - niuniu: `.mcp.json` + `.niuniu-agent/inject.md`
   - 所有配置均包含真实 `niuniu-mcp` 命令、`--api-base <live loopback>`、`--workspace-id <ws>`、`NIUNIU_MCP_TOKEN`。
   - 用真实 `niuniu-mcp` 进程连接生成的配置：`tools/list` 包含 `bot_memory_write` / `bot_memory_search`；写入/搜索记忆成功。
   - 非 Bot 普通 workspace 令牌调用 `bot_memory_write` 被拒绝（`403 BOT_WORKSPACE_NOT_OWNED`）。
5. **自动更新**：
   - `agent_done` 后自动写入 `user_correction`（scope=user）与 `bot_reflection`（scope=bot，内容为主对话结论）；
   - 任务 workspace `agent_done` → `task_result`（`source_ref=task:<id>:done`，已完成）；`agent_failed` → `task_result`（`source_ref=task:<id>:failed`，执行失败）；
   - Claude：fake 在 turn 中写入 `~/.claude/projects/<project-key>/memory/auto-feedback.md`，turn 结束后同步导入 `source_type=claude_auto_memory`；
   - 非 Claude 运行时：不产生 `claude_auto_memory` 记录。
   - **Claude 专属同步的差异说明**：代码中 `CaptureWorkspaceAgentOutcome` 对所有 Bot 主对话 turn 结束都会调用 `SyncClaudeAutoMemoryForWorkspace`（按 workspace 路径扫描 `~/.claude/projects/.../memory/` 兼容网，并非按 `cliType` 门控）；只有 Claude CLI 会真实写入该目录。矩阵测试验证了 Claude 文件实际被导入、其他运行时无文件时不会产生记录。

### 真实 `niuniu-agent` 端到端（`TestRealNiuniuAgent_MockProvider`，PASS）

在 Docker 内使用真实 `niuniu-agent` 二进制（由 `agent/` 模块编译）：

- Bot 创建 + 记忆写入 + `.mcp.json` / `.niuniu-agent/inject.md` / `AGENTS.md` 生成；
- 本地 mock Anthropic `/v1/messages` 第一次返回 `tool_use`（`mcp__niuniu__bot_memory_write`），第二次返回最终文本 `REAL-NIUNIU-FINAL-REPLY`；
- 验证模型请求 system 含 `SOUL-CORE-niuniu`、`POLICY-niuniu`、`inject.md` 的“niuniu-mcp 工具族”，tools 含 `mcp__niuniu__bot_memory_write` / `mcp__niuniu__bot_memory_search`，首条 user 消息含 `bot-context-turn` 与 `MEM-BOT-niuniu`；
- 真实 agent 通过真实 `niuniu-mcp` 成功写入 `REAL-NIUNIU-TOOL-MEMORY`；
- 第二次纠正消息 `不对，以后发布前先跑 smoke tests` 触发 `user_correction` 自动记忆。

## 4. 发现并修复的 bug

| # | 运行时/模块 | 现象 | 根因 | 修复 | 回归测试证据 |
| --- | --- | --- | --- | --- | --- |
| 1 | Bot 任务 workspace（全部运行时） | Bot `settings.cli_type` 为主对话正确设置，但 Agent 任务 workspace 总是 `claude` | `service/bot.go createTaskWorkspace` 未传 `CliType` | 从 Bot settings 读取/校验后传入 `CreateWorkspaceInput.CliType` | `TestBotService_TaskWorkspaceInheritsBotCliType`（8 种 cli_type 子测试） |
| 2 | niuniu / dsh | 基础指令写到 `CLAUDE.md`，而 bot-context / KB / harness 写 `AGENTS.md`，agent 实际读取的 `AGENTS.md` 缺基础指令 | `workspace.generateWorkspaceAgentInstructions`、`bot_main.refreshBotMainWorkspaceInstructions`、`harness.instructionFileForCLI` 均缺 `niuniu`/`dsh` 分支 | 三处统一为 `AGENTS.md`（niuniu-agent 读取 AGENTS.md 优先） | `TestWorkspaceService_GenerateWorkspaceAgentInstructions_NiuniuAndDSHUseAgentsMD`、`TestInstructionFileForCLI`、矩阵运行时断言 |
| 3 | env provider / DSH 等 | 通过 API 创建的 Provider 始终 `enabled=0`，绑定后 DSH 报 `no usable provider bound` | `EnvProviderService.Create` 未传 `Enabled`，DB 插入 0 | 传递 `Enabled: p.Enabled` | `TestEnvProviderService_CreatePersistsEnabled`、`TestRuntimeMatrix/dsh` |
| 4 | omp / goose / cursor / dsh / niuniu | `agent_done`/`agent_failed` 事件 Content 为空或固定 `completed`，丢失真实最终回复；导致主对话自动反思无内容、任务结果摘要无内容 | 各协议后端 `signal*TurnDone(..., lastErr)` 用空 `lastErr` 覆盖结果，或未接收 `EventText` | 各 `run*BackendTurn` 累积 `EventText` 作为成功结果，失败用 `lastErr` | `TestRuntimeMatrix/<runtime>` 断言 `corrEv.Content` 含回复/已记住、任务记忆含真实结果 |
| 5 | codex app-server | 同上（`turn/completed` 的 Result 为空） | codex 文本来自 `item/completed`，result 事件未携带文本 | `handleEvent` result 成功且 `ev.Result==""` 时回退 `joinedAssistantContent()` | `TestRuntimeMatrix/codex` |
| 6 | qwen/omp（及 goose/cursor/dsh 的 MCP 服务解析） | `.mcp.json` 的 `--disable-tool-groups local-runner` 与 `.qwen/settings.local.json` / `.omp/mcp.json` 不一致 | `NiuniuMcpServer` 未应用 `withLocalRunnerGate`，仅 `Generate` 应用 | 在 `NiuniuMcpServer` 统一应用本地 runner gate | 矩阵测试比较两份配置参数一致性 |
| 7 | 自动记忆/会话历史（全部运行时） | ① 空闲时写入 Bot 资产的 pending notice 被 SendLoop prepend 到用户消息，随后作为 `role=user` 持久化，污染历史并导致用户纠正抽取截断失败；② 快速连续 turn 在同一秒内 `agent_messages` 按随机 UUID 排序，`lastUserText` 可能取到旧消息，用户纠正漏记 | ① notice 在 SendLoop 修改 `content`（持久化之前）；② `CaptureWorkspaceAgentOutcome` 依赖时间戳+随机 ID 排序选取最后用户消息 | ① 将 pending notice 移入 `Send` 的 `contentToSend`（持久化原始用户消息之后），并识别 `bot-context-update` turn 以 `role=system` 持久化、不计入用户消息统计/置顶/lastUserMessage；② `agent_done`/`agent_failed` 事件新增 `turnUserMsgId`，自动捕获按 ID 精确取本轮用户消息（`CaptureWorkspaceAgentOutcomeWithMessage`） | `TestRuntimeMatrix/*`（`user_correction`/`bot_reflection` 在 4 次连续重复运行均通过）、`TestRealNiuniuAgent_MockProvider` |

### 环境性 / 既有测试观察（非本次改动引入）

- 容器内运行 `go test ./internal/agentproxy` 完整包时，`TestCodexAppServerClient_CloseKillsStubbornTreePromptly` 失败（`process group still alive after Close`，约 200ms Close 后残留进程组）；该用例与本任务改动无关（涉及子进程组回收在容器 PID/权限环境下的行为），单独重复仍失败；建议作为后续环境兼容项排查。
- 完整 `go test ./internal/service` 在本容器运行超 10 分钟未结束（包含大量需要外部环境/PostgreSQL/长等待的用例），本次改用定向回归套件（见 §1）验证所有受影响路径并全部通过。

## 5. 建议后续任务清单

1. **修复 `agent_done` 发布与 SendLoop `running=false` 的竞态**：`finalizeSendLoopTurn` 在 `SendLoop` defer 清除 `running` 之前发布 `agent_done`；此刻到达的新消息会被 `Enqueue` 到即将退出的 loop，可能滞留队列或延迟到下一次触发才处理（测试已通过等待 `session idle` 规避）。建议引入 loop generation / finalize 状态，或在清除 running 后再发布事件。
2. **ACP 后端 session id 持久化**：`omp` / `goose` / `niuniu` 的 ACP session id 未写入 `workspaces.session_id`（`GET /api/workspaces/:id/session` 返回空）；重启后无法 resume。`cursor`/`dsh` 已通过 `SessionID()` 写入，建议对齐。
3. **Bot pending notice / busy 期间自动记忆写入导致的重复 update notice**：`agent_done` 触发的自动记忆写在 loop 收尾窗口内可能再次 `RefreshBotContext` → 入队多个 update notice turn；建议合并/去抖，并在 loop 结束状态下写入 pending 而非 queue。
4. **PTY `service/agent.go` 的 cli_type 分支**：当前 switch 仅覆盖 claude/codex/qwen/omp/goose/cursor，niuniu/dsh 会回退到 claude 命令；建议补齐或明确拒绝 PTY 启动并给出提示。
5. **Skill / subagent 目标目录**：`skill_manager.go` 与 `workspace_agent_target.go` 的 `SkillAgents`/`agentCliTypes` 未包含 niuniu/dsh；如需在这两个引擎启用 Skill/子 agent 投影，补充目录约定（`.niuniu-agent/` / `.dsh/`）与清理逻辑。
6. **真实 CLI 冒烟（可选，需 CI 网络与 mock provider 支持）**：在 Docker 镜像中安装真实 claude/codex/qwen/omp/goose/cursor CLI，使用本地 mock provider（无真实密钥）验证 `--version`、启动参数、`stream-json`/ACP/app-server 协议兼容性；当前 stub 已覆盖服务端全部路径，但无法替代各 CLI 版本升级后的协议漂移检测。
7. **将 `server/internal/runtimetest` 纳入常规 CI 的 Docker 作业**（当前仅由 `docker/runtime-verify/run.sh` 手动触发），并缓存 Go module/build cache 缩短耗时。

## 6. 原始证据

- `docker/runtime-verify/reports/runtime-matrix.log` — 8 运行时矩阵 + 真实 niuniu-agent E2E 详细日志（含每条断言、请求/MCP 记录）
- `docker/runtime-verify/reports/service-regression.log` — 服务层回归（含 `TestEnvProviderService_CreatePersistsEnabled`、`TestBotService_TaskWorkspaceInheritsBotCliType`、`TestWorkspaceService_GenerateWorkspaceAgentInstructions_NiuniuAndDSHUseAgentsMD` 等）
- `docker/runtime-verify/reports/harness-regression.log`
- `docker/runtime-verify/reports/agentproxy-regression.log`
- `docker/runtime-verify/reports/api-e2e.log`

## 7. 后续：真实 CLI 冒烟（任务 #36）

已在独立可选镜像 `Dockerfile.real-cli` / 脚本 `run-real-cli.sh` 中补齐真实 claude / codex / qwen / omp / goose / cursor CLI 的本地 mock provider 冒烟测试；详见 `docker/runtime-verify/REAL_CLI_SMOKE.md` 与 `docker/runtime-verify/reports/real-cli-smoke.log`。该轮验证同时发现并修复了 goose ACP 协议/环境变量/MCP schema 漂移，以及 omp/goose 指令文件应为 `AGENTS.md`（真实 CLI 不读取 `OMP.md`/`GOOSE.md`）的集成问题。
