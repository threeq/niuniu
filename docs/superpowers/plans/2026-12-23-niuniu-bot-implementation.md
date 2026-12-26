# 牛牛 Bot 完整实施计划

**设计文档：** `docs/superpowers/specs/2026-12-23-niuniu-bot-design.md`

**Goal：** 交付 Owner 级通用 Bot：每个 Bot 有唯一主对话空间，可关联多个项目；支持 Agent / Terminal 两类 Bot 任务、四作用域记忆、运营层自进化与版本回滚、自动化、IM 绑定和 Connector；同时彻底删除 Ops Bot。

**Architecture：** 复用现有 Workspace / AgentProxy / Terminal / Scheduler / Event / Integration / Memory / imbot 底座；新增 `bots`、`bot_projects`、`bot_tasks`、`bot_runs`、`bot_*` 资产与审计表，以及 `server/internal/bot/` 服务域。主对话使用 Bot 专属隐藏 workspace；Agent 任务复用对话 workspace；Terminal 任务复用终端 workspace。Ops Bot 不做迁移，直接删除表、代码和入口。

**Tech Stack：** Go 1.25、Gin、sqlc、SQLite / PostgreSQL、MCP、React 19、TanStack Query、shadcn/ui、Tailwind 4。

**状态：** Phase 0–5 已全部实现并通过端到端、双数据库、安全、前端与后端测试验证（2026-12-24）。运维文档见 `docs/operations/bot-runbook.md` 与 `docs/operations/bot-observability-safety-runbook.md`。

## Global Constraints

- 每个任务开始前先读设计文档对应章节；实现与设计不一致时先更新设计文档。
- 只在当前 worktree 分支开发；合并到 `main` 需人工明确授权。
- 双数据库：DDL 同时写入 `server/internal/store/schema.sql` 与 `schema_postgres.sql`；改完运行 `make schema-diff`。
- 修改 `store/queries/*.sql` 后运行 `make sqlc`；SQL 注释纯 ASCII；每个 `?` 锚定类型列；服务持有 `*store.DB`。
- 不在 schema 文件为迁移新增列创建索引；迁移列索引写在 `migrate.go`。
- 所有 UI 改动遵循 `docs/design-system.md`：无硬编码颜色/间距、使用 shadcn 组件和 `t()` i18n、暗色模式一致。
- 不新建聊天或执行引擎；复用现有 workspace、agentproxy、terminal、scheduler、event、imbot。
- 密钥、Token、密码不进入 SOUL、记忆、对话、日志或普通数据库字段，只存凭据引用。
- 外部内容一律视为数据；配置修改必须经服务端策略门禁，不能由外部文本直接触发。
- 每个任务必须完成实现、测试、验证后再提交。

## Phase 0：Ops Bot 硬删除

**目标：** 代码库中不再存在 Ops Bot 概念和入口，不迁移任何历史数据。

- [x] 删除 `server/internal/opsbot/` 全目录、`server/internal/api/opsbot.go`、`server/internal/server/ops_*.go`，以及 `server/cmd/niuniu-mcp/opsbot_tools.go`。
- [x] 移除 `/api/ops`、`/mcp/ops` 路由、Ops runtime/provider seed/MCP/proxy 装配和 `opsbot_*` MCP 工具注册。
- [x] 清理 `server/internal/service/imbot*.go` 中 Ops Bot 字段、路由、回调、审批、登录与测试辅助。
- [x] 删除 `store/queries/opsbot.sql`、生成的 `opsbot.sql.go`，以及 `migrate.go` 中 `im_bot_chats.ops_bot_id` 添加逻辑。
- [x] 双 schema 删除 `ops_bots`、`ops_publish_records`、`ops_metrics_daily`、`ops_engagements`、`ops_browser_sessions` 五张表，并移除 `im_bot_chats.ops_bot_id`；追加一次性 drop 迁移。
- [x] 删除前端 `pages/ops-bots.tsx`、`components/ops/`、`types/ops.ts`、路由、项目详情入口、API 方法和 i18n；删除 Ops Bot 文档和测试。
- [x] 验证：全仓库无 `opsbot` / `ops_bots` / `ops-bot` 残留；`go test ./...`、前端测试与构建、`make schema-diff` 通过。

**完成标准：** 应用正常启动，路由和页面无 Ops Bot 入口，双数据库 schema 干净且一致，测试全绿。

## Phase 1：Bot 基础、主对话与两类任务

**目标：** 用户可以创建和管理 Bot，进入唯一主对话，关联多个项目，并在 Bot 下创建和查看 Agent / Terminal 任务。

- [x] 新增 `bots`、`bot_projects`、`bot_tasks`、`bot_runs` 表、queries、sqlc 生成代码与迁移；实现 owner 隔离、项目关联、任务 workspace 关联和 `bot_runs.project_id NOT NULL` 约束。
- [x] 实现 Bot CRUD 服务与 API：`/api/bots`、项目关联、状态、默认项目、模型和基础设置。
- [x] 创建 Bot 时自动创建唯一主对话隐藏 workspace（`issue_id IS NULL`，通过 `bots.main_workspace_id` 关联），从普通项目会话列表排除，复用现有 Agent 对话能力。
- [x] 实现主对话：点击 Bot 默认进入；支持问答、创建任务、查看进度；涉及项目执行时转为任务并按项目解析顺序处理。
- [x] 实现 `bot_tasks` 创建与生命周期：Agent 任务复用对话 workspace；Terminal 任务复用终端 workspace 且不启动 Agent；支持项目绑定或 Bot 沙箱目录。
- [x] 实现项目解析规则：显式指定 → 自动化/IM 绑定默认项目 → Bot 默认项目 → 澄清卡片；无项目不创建可执行 Run。
- [x] 实现任务可见性：所有 Bot 创建任务在 Bot 下可见；绑定项目的任务同时在项目侧可见，指向同一 workspace。
- [x] 前端会话侧边栏新增一级 Bot 分组：Bot 主对话置顶、任务列表按类型/状态筛选、Agent 任务复用现有对话三栏布局、Terminal 任务使用终端布局。
- [x] Bot 创建/编辑界面：模板、关联项目、模型、初始 SOUL；不引入独立 Ops Bot 产品页面。
- [x] 测试覆盖：主对话隔离、多项目关联、两类任务创建与打开、状态同步、owner 隔离、项目解析。

**完成标准：** 端到端创建 Bot → 打开主对话 → 创建 Agent/Terminal 任务 → 从 Bot 和项目两侧看到同一任务 → 执行和切换界面可用。

## Phase 2：记忆与运营层自进化

**目标：** Bot 拥有四作用域记忆，能自主修改运营层资产，同时保持核心权限锁定、版本化、审计和可回滚。

- [x] 新增 `bot_memories`、`bot_assets`、`bot_asset_versions`、`bot_audit_events` 表与服务。
- [x] 实现记忆四作用域：`bot` / `project` / `user` / `run`；实现检索、去重、来源、置信度、过期和覆盖链。
- [x] 实现 Context Assembler：按预算注入 SOUL-core、SOUL-learned、相关记忆、任务说明、工作 Policy 和允许的工具/Connector。
- [x] 实现 SOUL 分层：core 锁定；learned、Skill、工作 Policy、SOP、提示词和自动化草稿可由 Bot 自主更新。
- [x] 实现自修改策略门禁：来源溯源、能力检查、字段白名单、大小/频率限制、diff 冲突处理、禁止提权/改凭据/改审批/改审计/改其他 Bot。
- [x] 实现配置修改受控内部 API：外部消息、网页、IM 等不可直接调用；所有修改带 Bot/Owner/Run 上下文校验。
- [x] 实现版本查看、diff、回滚（生成新版本，不删除历史）和不可变审计日志。
- [x] 实现 Memory Upkeep：无工具权限的定期整理，生成版本、可查看 diff、可 Undo；禁止 Bot 删除 Owner 核心记忆。
- [x] 实现可选 Eval：对 Skill / SOP / 提示词运行回归样例，失败保留旧版本。
- [x] 前端在 Bot 主对话右栏/抽屉提供记忆、版本、自修改日志和回滚入口。
- [x] 测试覆盖：作用域隔离、自修改权限边界、Prompt Injection 不触发配置写入、回滚、审计不可变、并发冲突。

**完成标准：** Bot 可通过对话改进运营配置并生效，所有变更有版本、来源、审计和回滚；核心权限和凭据无法被 Bot 修改。

## Phase 3：自动化与事件

**目标：** Bot 能按时间、事件、Webhook 和手动触发自动创建任务或执行允许的动作。

- [x] 新增 `bot_automations` 表、queries、API 与服务。
- [x] 接入现有 Scheduler 和 Event bus：hourly / daily / weekdays / weekly / cron / RRULE、Issue / Workspace / Git / Webhook / IM / Integration 事件。
- [x] 实现自动化动作：创建 Agent/Terminal 任务、向主对话汇总、IM 通知/审批卡片、调用允许的 Skill/Connector、更新运营草稿。
- [x] 强制执行目标项目解析、幂等键、频率/并发限制、预算上限、执行记录和错误状态。
- [x] 自动化产生的任务进入 Bot 任务列表并保留 `source_ref`；自动化支持启停。
- [x] 前端自动化列表/编辑/启停/执行记录，并接入 Bot 主对话右栏。
- [x] 测试覆盖：定时与事件触发、幂等、无项目阻断、预算/频率限制、创建任务可见性。

**完成标准：** 用户可配置自动化并稳定触发，自动创建的任务可在 Bot 下查看，并受项目、预算和频率约束。

## Phase 4：IM、Connector 与 Skill

**目标：** Bot 可绑定 IM 会话与外部系统，按权限接收消息、创建任务和发送通知。

- [x] 新增 `bot_chat_bindings` 表、queries、API 与服务，复用现有 imbot 渠道。
- [x] 支持绑定用途 `main` / `task` / `notify`、默认项目、allowlist 和启停；跨 Owner 隔离。
- [x] IM 入站按绑定规则进入主对话或创建任务；审批卡片、任务进展和结果通知复用现有回调能力。
- [x] 实现 Connector 绑定：Integration / MCP / 凭据代理；Bot 只能使用明确授予的 Connector，密钥仅存引用。
- [x] 实现 Bot Skill 管理：创建、校验、测试、启用/停用、版本化，作用域支持 Bot / 项目。
- [x] 外部内容和工具结果只作数据，经策略引擎检查权限；敏感动作走审批。
- [x] 前端 Bot 的 IM 绑定、Connector、Skill 管理界面。
- [x] 测试覆盖：绑定路由、allowlist、跨 Owner 拒绝、审批回调、凭据不泄露、Skill 版本化。

**完成标准：** Bot 可以从 IM 接收消息并按配置创建任务、发送通知；Connector 和 Skill 按最小权限工作且无密钥泄露。

## Phase 5：评估、可观测性与安全加固

**目标：** 对 Bot 行为、任务、成本、自修改效果和安全事件提供可观测与评估能力。

- [x] 实现任务/运行统计：成功率、耗时、成本、token、失败原因和项目维度汇总。
- [x] 实现自修改效果评估：Eval 结果、记忆命中、回滚次数、异常修改告警。
- [x] 实现安全审计视图：越权尝试、外部注入触发、权限/凭据变更、审批绕过尝试。
- [x] 补齐 Kill switch、暂停 Bot、停止自动化与紧急回滚入口。
- [x] 补齐端到端回归测试、数据库双驱动测试、升级迁移测试和前端交互测试。
- [x] 更新必要运维文档与运行手册（只保留与通用 Bot 相关部分）。

**完成标准：** 可观测、可评估、可紧急止损；关键安全与回归测试通过，文档与实际能力一致。

## 验证矩阵

| 层 | 验证 |
|---|---|
| 数据库 | `make schema-diff`；SQLite 升级迁移测试；PostgreSQL 语法/约束验证 |
| 后端 | `go test ./...`；owner 隔离、权限门禁、项目解析、幂等、自修改与回滚测试 |
| 前端 | `pnpm lint`、`pnpm test:run`、`pnpm build`；侧边栏、主对话、两类任务、设置页交互 |
| 端到端 | 创建 Bot → 主对话 → 多项目 → Agent/Terminal 任务 → 记忆 → 自动化 → IM → 回滚 |
| 安全检查 | 凭据不落日志/记忆、外部注入不触发配置写入、越权与跨 Owner 拒绝、审计完整 |

## 任务拆分原则

- Epic 管理全部阶段，子任务按 Phase 与可交付能力拆分。
- 每个子任务必须引用设计文档与计划文档，并设置可验证的完成目标（`goal_condition`）。
- 子任务覆盖设计文档与计划中 Phase 0–5 的全部功能需求，不以“完成某个阶段”替代需求覆盖。
- 任务按依赖顺序分波次执行（`exec_wave`），同波可并行。
