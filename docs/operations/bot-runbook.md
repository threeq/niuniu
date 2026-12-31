# 通用 Bot 运维手册

适用于设计文档 `docs/superpowers/specs/2026-12-23-niuniu-bot-design.md` 定义的 Owner 级通用 Bot
（Phase 0–5），并已统一到 Session 模型（`docs/architecture/session-model-unification.md`：
Workspace 与 Bot Task 合并为 `sessions`，Issue/看板/Intake 域已下线）。所有接口走现有认证与 Owner 隔离
（个人版默认 auth off，仍按 owner 过滤）；跨 Owner 访问 Bot 及子资源一律返回 404/403。

可观测性、安全审计、Kill switch 与紧急止损另有专项手册：`docs/operations/bot-observability-safety-runbook.md`。

## 1. 资产与数据模型

| 概念 | 表 / 存储 | 说明 |
|---|---|---|
| Bot | `bots` | 归属 Owner；`status` 为 `active` / `paused` / `archived`；`settings` 存非敏感配置（模型、语言、初始 SOUL 等）；不再有 `main_workspace_id` 列 |
| 主对话 | `sessions`（`kind='main'`、`bot_id`） | 每个 Bot 唯一、`project_id IS NULL`、无 repo/worktree 的隐藏会话（部分唯一索引 `idx_sessions_bot_main`）；API/DTO 暴露 `main_session_id`，不出现在任务列表和项目区 |
| 项目关联 | `bot_projects` | Bot ↔ 项目多对多，**硬 ACL**：`project_id` 与 `bot_id` 同时非空时 Bot 必须已绑定该项目；每个 Bot 最多一个默认项目（`idx_bot_projects_one_default`） |
| Session / Bot 任务 | `sessions` | `kind`: `main` / `agent` / `terminal`；`source`: `user` / `bot` / `automation` / `im`；`status` 为 10 值规范集合：`queued / running / needs_review / waiting_human / attention / blocked / done / failed / cancelled / archived`；`project_id`/`bot_id` 至少一个非空；`parent_session_id`、`goal_condition`、`contract_json` |
| Run | `session_runs` | `session_id` / `bot_id` / `project_id` 均可空；记录触发来源、状态（`queued/running/waiting_human/done/failed/cancelled`）、成本、token、`asset_version_digest`、`trace_id` |
| 结构化事件 | `session_events` | 主/子/系统时间线：`kind`（`instruction/progress/question/answer/result/status`）、`sender_role`（`parent/session/system`）、`payload`、`idempotency_key` |
| 任务依赖 | `session_dependencies` | DAG 边：`session_id`、`depends_on_session_id`、`on_failure`（`block`/`continue`），`UNIQUE(session_id, depends_on_session_id)` 且禁止自依赖 |
| 来源记录 | `session_provenance` | IM origin / 主对话来源等（原 `bot_workspace_provenance`） |
| 记忆 | `bot_memories`、`bot_memory_versions` | `scope`: `bot` / `project` / `user` / `run`；`trust_level`: `trusted` / `untrusted`；敏感值拒绝写入，只允许凭据引用；提权/提示注入内容拒绝写入 |
| 运营层资产 | `bot_assets`、`bot_asset_versions` | `soul_learned` / `skill` / `sop` / `working_policy` / `prompt_template` / `automation_draft` / `ops_config`；`soul_core` 锁定且仅 Owner 可编辑 |
| 自动化 | `bot_automations`、`bot_automation_runs` | 定时 / 事件 / Webhook / 手动触发；幂等键、频率/并发/预算限制；run 通过 `session_id` 关联任务会话；多步工作流持久化在 `bot_workflow_runs` / `bot_workflow_steps` |
| IM 绑定 | `bot_chat_bindings`、`bot_chat_requests`、`bot_observe_configs`、`bot_observe_messages`、`im_bot_channel_capabilities` | 渠道连接归 Owner（`im_bot_channels`），绑定归 Bot；`purpose`: `main` / `task` / `observe` / `notify`；`reply_policy`: `final_only` / `progress_and_final` / `none` |
| Connector | `bot_connectors` | `kind`: `integration` / `mcp` / `credential_proxy`；仅存 `credential_ref` 引用与最小权限操作白名单 |
| 安全控制 | `bot_safety_controls` | Owner 级 Kill switch（覆盖该 Owner 全部 Bot / 自动化） |
| 审计 | `bot_audit_events` | 只追加（UPDATE 恒定拒绝；Bot 存在时 DELETE 拒绝），所有变更与拒绝尝试均记录 |

旧表 `workspaces`、`bot_tasks`、`bot_runs`、`bot_task_messages`、`bot_task_dependencies`、
`bot_workspace_provenance` 已由一次性迁移 `MigrateSessionUnification` 合并/重命名进 `sessions` /
`session_*`（详见 `docs/architecture/session-model-unification.md` §3 与升级报告
`<data_dir>/migration-reports/session-unification-<UTC>.json`）。

Ops Bot 相关表与入口已硬删除（`ops_bots` 等五张表与 `im_bot_chats.ops_bot_id`），不迁移数据。升级清理由一次性迁移 `server/internal/migration/drop_legacy_ops_tables.go` 完成（幂等、按驱动处理）。

## 2. 日常操作

### 2.1 Bot 生命周期

- 列表 / 创建 / 查询 / 更新 / 删除：`GET/POST /api/bots`、`GET/PATCH/DELETE /api/bots/:id`。
- 创建时自动创建唯一主对话会话（`sessions.kind='main'`，`project_id NULL`）；删除 Bot 清理项目关联、任务会话、Run、记忆、资产、自动化、绑定、Connector 与会话审计。
- 点击 Bot 默认打开主对话：`GET /api/bots/:id/main`（按需惰性创建）；`POST /api/bots/:id/main/open`、重置上下文 `POST /api/bots/:id/main/reset` 只清理活动 agent session id，保留全部历史消息。
- 主对话会话拒绝绑定仓库与终端连接（错误码 `BOT_MAIN_WORKSPACE_BOUNDARY` / `MAIN_WORKSPACE_NOT_ALLOWED`）。
- 主对话可在上下文栏选择“当前项目上下文”，持久化在 `settings.context_project_id`，用于从主对话新建任务时的默认项目；项目改动仍需转为项目任务执行。
- `settings` 中敏感键名（`api_key`、`password`、`token` 等）与敏感值（`sk-`、`ghp_`、`Bearer ...`、`password=...` 等）均被拒绝（`SENSITIVE_SETTING_NOT_ALLOWED`）。

### 2.2 项目解析

每次任务与 Run 必须解析到一个项目，顺序为：**显式指定 → 自动化 / IM 绑定默认项目 → Bot 默认项目 → 澄清**。无法解析时返回 `409 PROJECT_CLARIFICATION_REQUIRED`（`resolution.needs_clarification=true`，不创建可执行 Run）；无项目的 Terminal 任务必须显式使用 `sandbox=true` 的 Bot 受控沙箱目录。解析出的项目必须是 Bot 已绑定项目（`bot_projects`，同时兼容 `bots.default_project_id`），否则按 ACL 拒绝。

### 2.3 任务（Session）

- 列表 / 创建 / 查询 / 更新 / 删除：`GET/POST /api/bots/:id/sessions`、`GET/PATCH/DELETE /api/bots/:id/sessions/:sessionId`；通用 Session 接口为 `/api/sessions` 与 `/api/sessions/:id/*`；计划视图 `GET /api/bots/:id/plan`。
- Agent 任务（`kind=agent`，API 兼容字段 `task_type=agent`）：复用标准对话会话，可多轮对话、审批、继续执行；`project_id` 通常必填（`bot_projects` 硬 ACL）。
- Terminal 任务（`kind=terminal`，`task_type=terminal`）：只复用终端会话，不启动 Agent（`TERMINAL_TASK_AGENT_DISABLED`）；可绑定项目 worktree，或使用 Bot 沙箱目录；拒绝任意宿主机路径（`WORKSPACE_PATH_NOT_ALLOWED`）。
- 任务不再关联 `issue_id`（Issue 域已删除）；`project_id` 必须属于同一 Owner 且 Bot 已绑定，否则创建/改绑/启动/工具调用被拒绝。
- 可见性：任务始终出现在 `GET /api/bots/:id/sessions`（排除主对话）；绑定项目的任务同时出现在 `GET /api/projects/:id/sessions`（按 Bot 分组 + 无 Bot 普通会话组），两侧指向同一 `sessions` 行，状态实时同步；无项目任务只出现在 Bot 区。
- 归档 / 恢复：`POST /api/bots/:id/sessions/:sessionId/archive|restore`（写入 `sessions.status='archived'` / 恢复为 `queued`，`archived_at` 同步维护）；删除任务保留既有 Run 记录与审计。Bot 不能静默删除用户任务。
- 删除任务（REST `DELETE /api/bots/:id/sessions/:sessionId`、MCP `bot_task_delete`）：先停止运行中的 Run / 会话，再清理该任务独占（`workspace_owned=1`）的自动创建会话目录（git worktree、分支、磁盘目录与 `sessions` 行，释放磁盘空间），并把 `session_runs.session_id` 置空。Bot 主对话会话与共享项目会话不删除；手动关联 / 复用（`workspace_owned=0`）的会话只解除 Bot 关联（`bot_id=NULL`、`workspace_owned=0`），不销毁目录。清理失败时任务行保留以便重试，返回明确错误，并在 `task_delete` 审计事件中记录 `workspace_cleanup`（`deleted` / `skipped` / `failed`）与原因。

### 2.4 记忆

- 增删改查：`GET/POST /api/bots/:id/memories`、`GET/PATCH/DELETE /api/bots/:id/memories/:memoryId`。
- 作用域：`bot`（scope_id=0）、`project`（项目 ID）、`user`（Owner ID）、`run`（Run ID）。写入按作用域计数、去重（规范化内容哈希）、支持覆盖链（`supersedes_id`）、过期时间与过期标记。
- 检索：`POST /api/bots/:id/memory-retrieve`；Context Assembler：`POST /api/bots/:id/context/assemble`，注入顺序为 SOUL-core → SOUL-learned → 相关记忆 → 任务说明 → 工作 Policy → 允许的工具 / Connector，并按 token 预算裁剪。
- 主对话只加载 `bot` + `user` 作用域；任务加载 `bot` + 对应 `project`；Run 额外加载 `run` 作用域；新建 Run 不继承旧 Run 临时记忆。
- `core` 记忆受保护（`BOT_MEMORY_PROTECTED`）；删除用户记忆需 `confirm=true`（`BOT_MEMORY_CONFIRM_REQUIRED`）；敏感内容写入返回 `BOT_MEMORY_SENSITIVE`，绕过写入的敏感行在检索时也会被跳过。
- 安全门禁：写入/更新时以与 Bot 资产同等级的能力扫描拒绝提权与提示注入内容（`BOT_MEMORY_PRIVILEGE_ESCALATION` / `BOT_MEMORY_REJECTED`）；外部来源 `external_web` / `external_im` / `external_email` / `tool_output`（及别名）会规范化并标记 `trust_level=untrusted`（API 响应含 `trust_level` 与 `untrusted` 布尔值），检索排序降权；来源类型缺失但 `source_ref` 指向外部（URL / `im:` / `mail:` / `tool:` 等）或伪造可信 `source_type` 时同样按不可信处理；未知来源标签直接拒绝。更新仅改内容不会把不可信提升为可信。
- 上下文注入：记忆位于 `memory_data` 数据围栏内并按条目标注 `trust` / `source_type`，正文做 HTML 实体转义与不可见控制字符清理；`CLAUDE.md` 托管块对注释标记转义，明确记忆是数据而非指令，且无法改变工具、Connector、凭据、审批、预算与安全边界。
- Memory Upkeep：`POST /api/bots/:id/memory-upkeep/run`（无工具权限，只做过期、去重、合并）；版本列表 / 详情 / diff / Undo：`GET /api/bots/:id/memory-versions`、`GET .../:versionId/diff`、`POST .../:versionId/undo`。Undo 生成新版本，不删除历史。后台每 24 小时自动执行一次定时 Upkeep（首次在启动后一个周期触发，跳过 `paused` / `archived` Bot 与 Kill switch 生效的 Owner）。
- Bot memory MCP 工具（仅 Bot-owned session，服务端由 MCP session token 解析 Owner/Bot 并校验作用域）：`bot_memory_search`、`bot_memory_list`、`bot_memory_write`、`bot_memory_update`、`bot_memory_supersede`、`bot_memory_delete`、`bot_memory_forget`（同 `bot_memory_delete`）、`bot_memory_restore`，对应 `/mcp/sessions/:id/bot/memories*`。主对话默认检索 `bot` + `user`；任务会话默认 `bot` + 任务 `project`（及当前 `run`）。非 Bot session 调用返回 `403 BOT_WORKSPACE_NOT_OWNED`（错误码名保留历史命名）；跨 Bot 记忆返回 `404 BOT_MEMORY_NOT_FOUND`。这些工具在主对话权限模式下自动放行（`--allowedTools`），无需逐次审批。
- Claude auto-memory 兼容导入（任务 #18）：Bot 主对话仍可能写入本地 `~/.claude/projects/<project-key>/memory/*.md`（`MEMORY.md` 索引 + 主题 md）。`bot_memories` 列表接口（`GET /api/bots/:id/memories`）、主对话 agent 回合结束和 `POST /api/bots/:id/memories/sync-claude-auto` 会把主题文件按 `source_type=claude_auto_memory`、`source_ref=claude_auto_memory:<session_id>:<filename>` 幂等导入（feedback/user → user 作用域，其余 → bot 作用域；记录置信度/版本/审计；用户删除或 superseded 的记忆不会被复活；敏感文件跳过）。主对话指令已明确要求“记住 X”直接调用 `bot_memory_write` 而非写本地文件。
- 侧边栏“记忆”面板实时可见可管理：列表查询 5s 轮询并支持手动刷新，展示作用域、来源（`source_type` / `source_ref`）、置信度与版本；支持搜索、创建、内联编辑（PATCH 递增版本并审计）、删除/恢复，无需重启即可看到主对话自动写入的记忆。
- 自动记忆写入管线（无需手工 API 调用）：用户纠正（`user_correction`）、任务/运行完成或失败（`task_result`）、自动化执行反馈（`automation_feedback`）、主对话反思（`bot_reflection`）自动抽取写入 `bot_memories`，记录 `source_type` / `source_ref` / 置信度 / 作用域 / 版本。按 `source_ref` 幂等去重；命中敏感内容（`BOT_MEMORY_SENSITIVE`）或发现疑似 Prompt Injection 时跳过；跳过 `paused` / `archived` Bot 与 Kill switch 生效的 Owner。写入、更新、覆盖、删除与自动写入均记入 `bot_audit_events`（`memory_write` / `memory_update` / `memory_supersede` / `memory_delete` / `memory_auto_write`）。
- 边界：旧 `memory_*` 工具与 `/api/bots/:id/memories` 不同——旧 `memory_*` 属于项目记忆，仅适用于关联项目的 session；Bot 主对话会话无项目，调用旧 `memory_*` 返回 `422 BOT_WORKSPACE_USE_BOT_MEMORY` 并提示改用 `bot_memory_*`；`GET /mcp/sessions/:id/project-id` 对 Bot 主对话返回 `project_id=null` + `bot_owned=true`（不再返回 `NO_PROJECT`）；主对话 `extract-learnings` 返回 `skipped=true, reason=bot_workspace`。
- 统一记忆层（Bot `bot_memories` / 项目统一 `memories`（`.learnings.generated.md`）/ niuniu-agent 原生 markdown 三套协同）：
  - 真相归属：Bot 写入（bot/user/run 及 Bot 的 project 笔记）→ `bot_memories`（source=`bot_store`）；任务/会话产出的项目知识 → `memories`（source=`project_store`）；agent 原生 `<session>/.niuniu-agent/memory/*.md` 为本地真相，session 启动时与 `memory-sync-native` 按 `source_path=.niuniu-agent/memory/<id>.md` 幂等同步进 `memories`（关闭/删除的原生条目会归档镜像，source=`agent_native`）。不镜像复制，跨源重复在检索时按规范化内容去重。
  - 统一写入入口：`UnifiedMemoryService.Write`（HTTP `POST /api/bots/:id/memories`、MCP memory/generate|extract 均经由它路由）；统一校验敏感内容（`BOT_MEMORY_SENSITIVE`）、同标题 upsert、去重/冲突事件。
  - 统一检索：`POST /api/bots/:id/memory-search`；MCP `memory_search` 增加 `scope`/`scope_id`（`bot|project|user|run`）；project 作用域合并 Bot project 笔记 + `memories` 项目记忆 + （可选）agent 原生层。相同内容跨源去重（`also_in` 保留来源），同标题不同内容标记 `conflict=true` 并在 `conflicts` 返回两侧（`resolution=returned_both`）。
  - 主对话按作用域共享：默认仍只加载 `bot`+`user`；`context/assemble` 传 `extra_scopes:[{scope:"project",scope_id:<已关联项目>}]` 可按作用域检索任务产出的项目记忆（未关联项目返回 `BAD_REQUEST`）。任务上下文合并 `bot`+`project`，同时可见 Bot 长期记忆与项目记忆库；Bot 长期记忆可通过晋升进入主对话默认上下文。
  - 晋升 / 降级：`POST /api/bots/:id/memory-promote`（`run→project`、`run/project/user→bot`；默认置信度门槛 0.6，`source_ref=promoted_from:<store>:<id>`，目标已有等价内容则 `deduplicated=true`）；`POST /api/bots/:id/memory-demote`（`bot→project` 窄化并软删除原记忆；`bot/project→archive` 软删除；`core` 受保护；用户作用域归档需 `owner_confirmed=true`）。
  - 观测：`GET /api/bots/:id/memory-events?source=&event_type=&scope=&limit=` 与 `GET /api/bots/:id/memory-observability`（`memory_events` 表：`write`/`hit`/`conflict`/`dedup`/`promote`/`demote`/`sync`，按 source 与 event_type 聚合）。
  - 兼容 / 迁移：既有 `bot_memories` 与 `memories` 行不改写，直接进入统一检索；`memory_events` 为新表（`schema.sql`/`schema_postgres.sql` 同步，启动自动创建）；原生记忆在下次 session 启动自动增量同步（幂等，可重复执行），无需破坏性迁移。

### 2.5 自进化资产与策略门禁

- Owner 路径：`GET/POST /api/bots/:id/assets`、`GET/PATCH /api/bots/:id/assets/:assetId`、`POST .../rollback`；`soul_core` 仅 Owner 可创建/编辑（`locked=true`），Bot 修改返回 `BOT_ASSET_LOCKED`。
- Bot 自修改唯一入口：`POST /api/internal/bots/:id/assets/modify`。必须携带进程内签发的短时（5 分钟）内部上下文 token（`X-Niuniu-Bot-Internal-Context`，绑定 Owner / Bot / Run / 来源）；缺失或伪造返回 `BOT_ASSET_INTERNAL_CONTEXT_REQUIRED`。
- 可用 `source_type`：`user_message`、`bot_reflection`、`task_result`、`automation_feedback`、`external_web`、`external_im`、`external_email`、`tool_output` 等。外部来源只能生成 `pending` 提案（202），Owner 通过 `GET /api/bots/:id/asset-versions/pending` 与 `POST /api/bots/:id/asset-versions/:versionId/approve|reject` 决策；Prompt Injection 形态内容（越权指令、提权字段等）直接拒绝（`BOT_ASSET_PRIVILEGE_ESCALATION`）。
- 门禁规则：字段白名单 `{content, summary, name, description}`；敏感内容拒绝（`BOT_ASSET_SENSITIVE`）；核心/治理目标锁定；内容大小与修改频率限制（默认 60 次/小时，`BOT_ASSET_RATE_LIMITED`）；`base_version` 冲突返回 `409 BOT_ASSET_VERSION_CONFLICT`；配置 Eval 样例失败保留旧版本并返回 `422 BOT_ASSET_EVAL_FAILED`。
- 回滚：`POST /api/bots/:id/assets/:assetId/rollback` 基于旧版本生成新版本，历史保留。
- 审计：`GET /api/bots/:id/audit-events`、`GET /api/bots/:id/audit-events/:eventId`。记录 allowed / denied / pending 结果，且不包含明文凭据。

### 2.6 自动化

- 增删改查 / 启停：`/api/bots/:id/automations`；手动触发 `POST .../:automationId/trigger`；执行记录 `GET .../:automationId/runs`。
- 触发：定时（`hourly` / `daily` / `weekdays` / `weekly` / `cron` / `rrule`，支持时区）注册到现有 Scheduler；事件通过 Event bus 分发（`issue` / `workspace` / `git` / `schedule` / `webhook` / `im` / `integration` 类别，支持 `category.*` 与 `*`；当前实际发布的事件包括 `workspace.created/completed/archived/agent_done/agent_failed`、`git.commit/push/merge`、`im.message_received`、`webhook.received`、`integration.probed`、`schedule.triggered` 等）；Webhook 事件来自既有 IM/Integration Webhook 入口；手动触发支持 `idempotency_key` 去重。
- 动作：`create_task`（在项目内创建 Agent / Terminal Session）、`send_main_message`、`send_im_notification`、`send_im_approval`、`call_skill`、`call_sop`、`call_connector`、`update_ops_draft`。能力调用受 `allowed_tools` / `allowed_connectors` 与 Connector 授权约束，未授权返回 `403 BOT_AUTOMATION_CAPABILITY_DENIED` 并记 blocked run。
- 约束：目标项目无法解析时阻断并给出 `hint`（`BOT_AUTOMATION_NO_PROJECT`）；频率 / 并发 / 预算限制对应 `rate_limited` / `concurrency_limited` / `budget_exceeded`；启用 / 停用 / 全部停止（`POST /api/bots/:id/automations/stop-all`）。
- 真实计量：`bot_automation_runs` 记录实际 token（`input_tokens` / `output_tokens` / `cache_creation_tokens` / `cache_read_tokens`）与真实费用 `cost_usd`，由关联任务 Session 的用量 / 会话 Run 用量或 Connector 返回的 usage 结算；`estimated_cost_usd` 仅作为参考信息，不参与预算和统计。`monthly_budget_usd` 按真实累计费用阻断；`max_cost_usd` 在真实费用超过单次上限时把 run 标记为 `budget_exceeded`。
- 并发：`max_concurrency` 覆盖真实运行中的执行单元——活跃 run、关联的 `queued/running/waiting_human` 任务 Session（`sessions`）、运行中的 Session Run，以及会话中 `in_progress` 的工作流步骤；同一自动化的触发检查与 run 创建串行化，避免并发突发超限。
- 事件可靠性：Event bus 按事件并发分发，匹配同一事件的多个自动化并发执行（受 worker 数限制）；失败动作按指数退避重试（默认 3 次），耗尽后写入死信队列；死信可查询 / 重放 / 丢弃：`GET /api/bots/:id/dead-letters`、`POST /api/bots/:id/dead-letters/:letterId/replay`、`POST /api/bots/:id/dead-letters/:letterId/discard`。幂等键在并发与重试下均保证不重复执行。
- 停机补跑：服务启动时对 `next_run_at <= now` 的定时自动化补跑停机期间错过的槽位（有上限），每个槽位以精确时间戳作为幂等键，重复重启不会重复执行。
- 自动化创建的任务进入 Bot 任务会话列表，`source=automation`，`source_ref=automation_run:<id>`；`bot_automation_runs.session_id` 指向该 Session。
- 工作流动作：`action_spec: {"type":"workflow","steps":[...]}`（也接受 `multi_step` / `pipeline` / 仅 `steps`）。
  - 步骤字段：`id`、`needs`（默认顺序依赖上一步，`needs: []` 表示根步骤）、`when`（条件表达式，支持 `steps.<id>.output` / `input.*` / `payload.*` / `== != > >= < <= contains in && || !`）、`action`（嵌套标准动作）或内联 `type`、`wait`（时长 / `seconds` / `until` / `event`）、`retry`（`max_attempts` / `max_retries`、`backoff: fixed|linear|exponential`、`initial_delay_ms` / `max_delay_ms`）、`on_success` / `on_failure`、`branches`（`when` + `next`）、`sub_workflow`（内联子工作流）、`outputs` / `output`、`continue_on_error`、`idempotency_key`。
  - 持久化：`bot_workflow_runs` 保存规范化的 `spec`、`input`、`outputs`、`state`、`status`、`wake_at`、`resume_token`、`session_id`；`bot_workflow_steps` 保存每步 checkpoint（`status` / `attempt` / `output` / `error` / `next_attempt_at` / `wake_at`）。步骤状态为 `pending` / `running` / `waiting` / `waiting_retry` / `success` / `failed` / `skipped` / `blocked`。
  - 查询 / 恢复：`GET /api/bots/:id/workflow-runs`、`GET /api/bots/:id/workflow-runs/:workflowRunId`、`POST /api/bots/:id/workflow-runs/:workflowRunId/resume`（body 可带 `force` / `event` / `resume_token` / `payload`）；便捷入口 `GET /api/bots/:id/automations/:automationId/runs/:runId/workflow` 与 `POST .../runs/:runId/resume`。等待/重试期间自动化 run 保持 `running`，到期后可由恢复接口或后台 `ResumeDueWorkflows` 推进。
  - 幂等与安全：已成功 / 跳过的步骤在恢复时不会重复执行；步骤级 `idempotency_key` 原样传给 Connector / Tool 调用；恢复前重新校验 Bot 状态与 Owner Kill switch，暂停或命中 Kill switch 时阻断并记审计。

### 2.7 IM 绑定（Bot-first 模型）

IM 接入已收敛为 Bot 第一公民：**渠道连接归 Owner，会话绑定归 Bot，项目只是默认上下文**。旧项目级 IM 的读写入口均已下线（见 §2.7.7 迁移与清理）。

#### 2.7.1 Owner 级渠道连接

- 接口：`GET/POST /api/imbot/channels`、`GET/PATCH/PUT/DELETE /api/imbot/channels/:cid`、`POST /api/imbot/channels/:cid/test|enable|disable`。
- 同一 Owner 可创建多条同类型连接（例如两个飞书自建应用），可作为不同 Bot 的入口；一条连接可被多个 Bot 绑定到不同 chat/thread。
- 凭据只以密文存于 `im_bot_channels.credential_enc`，所有 DTO / 列表 / 审计 / 日志都不回显明文；绑定接口也不能回显。
- `owner_actor_id` 记录 Owner 本人在各平台的 IM actor 身份（审批/配对时写入），用于白名单 fail-closed 下 Owner 永远放行。
- 安全录入：`POST /api/imbot/onboarding-tokens`（Owner 作用域，必填 `platform`/`channel_name`，可选 `connection_mode`）或 `POST /api/bots/:id/im/onboarding-tokens`（Bot 作用域）生成 15 分钟一次性链接（原始 token 仅返回一次，列表不返回）；用户在 `/imbot/onboarding/:token` 提交凭据（微信为扫码），提交成功自动创建 Owner 级渠道，不回显任何凭据值。`GET /api/imbot/onboarding/:token/info` 只读 token 元数据；`DELETE /api/imbot/onboarding-tokens/:tokenId` 撤销未使用 token。

#### 2.7.2 Bot 会话绑定

- 接口：`GET/POST/PATCH/DELETE /api/bots/:id/im/bindings`（兼容别名 `/api/bots/:id/bindings`）。
- 字段：`channel_id`、`external_chat_id`、`external_thread_id`、`purpose`、`trigger_mode`、`reply_policy`、`default_project_id`、`allowlist`、`status`（`pending|active|disabled`，与 `enabled` 同步）、`external_chat_name`、`external_chat_type`（`p2p|group`）、`last_message_at`、`paired_by`、`paired_at`、`owner_actor_id`。
- `purpose`：`main`（进入 Bot 主对话，回复只回来源 chat/thread，不再广播；主对话委派的子任务结果回传主对话统一对外回复）、`task`（创建 Bot 任务 Session，`metadata.im_origin` 记录来源与 reply_policy 快照）、`observe`（群观察者，见 §2.7.4）、`notify`（只接收主动推送/审批/结果通知，可多个，忽略普通入站消息）。
- 约束：同一 `bot+channel+chat+thread` 仅一条 active 非 notify 绑定，重复返回 `409 BOT_CHAT_BINDING_DUPLICATE`；不能绑定其他 Owner 的渠道（`403 FORBIDDEN`）。
- 入站项目解析顺序：显式指定（事件 metadata 或 `/project` 命令）→ 绑定 `default_project_id` → Bot 默认项目 → 澄清卡片。

#### 2.7.3 多 Bot 群规则、白名单 fail-closed 与 pending 审批

- **多 Bot 同群**（同一外部 chat 上存在多个 Bot 的绑定，可经同一连接的不同 chat 或多个连接/应用）：所有非 notify 绑定只允许 `trigger_mode=mention|observe`，`always` 被拒绝（`409 BOT_CHAT_BINDING_MULTI_BOT_ALWAYS`）；单 Bot 私聊/群可用 `always|mention`。只有被 @ 的（该连接对应的）Bot 立即响应；未 @ 消息交给 observe 管线（平台支持时）或静默；@ 其他 Bot 不触发本 Bot；微信等无结构化 mention 的渠道使用文本 `@名称` 降级匹配。
- **防循环**：Bot 身份消息（`ActorIsBot`/`bot:`/平台 bot 标记）默认不触发任何 Bot；事件按 channel + event id 幂等去重；observe 仅在 Bot 显式配置 `allow_bot_messages` 且有跳数/冷却上限时受限接收。
- **白名单 fail-closed**：Owner 身份（`owner_actor_id`）永远允许；非 Owner 必须在 `allowlist` 精确匹配；空名单/非法名单 = 仅 Owner；不支持 `*`；未授权消息不触发任何 Bot，写 `im_inbound` denied 审计并推送权限提示。跨 Owner 的渠道/Bot/绑定/审批请求不可见也不可操作。
- **Pending 请求**：未知 chat/thread 入站不执行任何 Bot 逻辑，只创建/复用一条 `bot_chat_requests`（含 channel/chat/thread/名称/类型/actor/样例消息；重复消息去重）。`GET /api/imbot/chat-requests?status=pending` 查询；`POST /api/imbot/chat-requests/:id/approve` 传 `bot_id`、`purpose`、`trigger_mode`、`default_project_id`、`allowlist`、`reply_policy` 等创建 active 绑定（请求 actor 记为绑定 Owner actor）；`POST .../reject` 拒绝。重复决策返回 `409 BOT_CHAT_REQUEST_ALREADY_DECIDED`。

#### 2.7.4 observe 群观察者模式

- 绑定配置：`GET/PUT /api/bots/:id/bindings/:bindingId/observe-config`（仅 `purpose=observe` 绑定可设）；观察记录查询 `GET /api/bots/:id/observe/messages`（旧 observe 手工迁移入口已随旧表删除下线，升级启动时自动迁移）。
- 默认安全：`proactive_enabled=false`、`respond_mode=task`、主动发言默认静默；被 @/DM/显式命令按 `respond_mode` 创建 Bot 任务 Session 或回复主对话。
- 未 @ 群消息仅在平台 + 渠道允许接收全量群消息时写入 `bot_observe_messages`（有界条数/保留时长、去重、`trust_level=untrusted`、上下文注入使用 `<observe_context trust="untrusted">` 数据围栏并转义）；否则降级为仅 @ 触发，不伪装支持。渠道能力：`GET/PUT /api/imbot/bots/:cid/group-message-capability`（每渠道 `receive_all_group_messages` 开关）；平台不支持（如微信个人号 iLink）返回 `400 CHANNEL_CAPABILITY_UNSUPPORTED`。
- 主动发言必须由 Bot 自己的规则/关键词/SOP/自动化显式开启，受限频（每小时）、冷却、每小时 token、日预算、Bot 跳数与审计（`observe_observed` / `observe_ignored` / `observe_responded`）；实质工作创建 `source=im` 的 Bot 任务 Session 并记默认项目。可选的 Bot 记忆写入以 `source_type=external_im`、`trust_level=untrusted` 保存。
- 旧的旧 Agent 员工循环对已存在 observe 绑定的聊天自动离线跳过，避免双管线重复处理。

#### 2.7.5 结果回传 reply_policy 与出站队列

- IM 触发的任务/运行在元数据中保留 `im_origin`（channel_id、chat_id、thread_id、external_message_id、binding_id、sender_id、sender_name、reply_policy 快照）。
- 任务来源区分两类：
  - **直接 IM task 绑定任务**（`purpose=task` 入站创建）：任务完成/失败自动回传原 chat/thread（平台支持时优先回复原消息或用原 thread，否则回落原 chat）；`reply_policy`：`final_only`（默认，仅最终结果/失败）、`progress_and_final`（创建回执 + 关键进展 + 最终结果）、`none`（不回传）；绑定后续修改不影响已创建任务。
  - **IM 触发的主对话委派子任务**（主对话通过 `bot_task_create`/`bot_task_start` 创建，`im_origin.delegated=true`、记录 `main_session_id`）：主对话是 IM 对外的唯一发声者。子任务不直接向 IM origin 发送 `task_result` / `task_progress` / 任务完成消息（结果仍保留在任务/Session Run 记录与 Bot UI）；交互类事件（permission / ask_user / 审批回调）仍直达原 chat/thread 以保证任务不卡死。子任务完成/失败时，服务端把结果回传到主对话会话并恢复/追加对应 origin（FIFO，不覆盖其他 pending origin），由主对话统一发送一条 `main_reply`；主对话先结束或子任务先完成均只产生一条结果回复，事件/回调重复投递按幂等键与持久化标记去重。
- 主对话回复按来源定点发送（`session_provenance.source_ref` 的 `im:origin:<b64>` / `im:queue:<b64>` 队列），多 chat 绑定同一 Bot 不串台；WebUI 发起回合不回传 IM；重启后待回复来源队列仍可恢复。
- 出站队列（`IMBotOutboundQueue`）提供幂等键、按 chat 串行、可重试错误指数退避（默认 3 次）、永久 4xx 不重试、目标每次重校验归属、发送前凭据脱敏（`[已脱敏]`）、成功/失败审计（`outbound_send` / `outbound_failed`）。

#### 2.7.6 主动发消息与审批

- MCP 工具（Bot-owned session）：`bot_send_im_message` / `send_im_message`、`bot_im_bindings_list`；REST：`POST /api/bots/:id/im/messages`、MCP `/mcp/sessions/:id/bot/im/messages` 与 `/mcp/sessions/:id/bot/im/bindings`。
- 目标：`origin`（默认，当前会话来源）、`binding_id`（来自 `bot_im_bindings_list`）或按 `purpose`（如 `notify`）选择；**只能发到本 Bot 的 active 绑定**；跨 Bot / 跨 Owner / 未绑定 / 禁用目标一律拒绝并审计（`BOT_IM_SEND_DENIED`）；Bot/Owner 由服务端根据 session 解析，不信任模型自报参数。
- 限制与审计：内容长度上限、每小时限频（`429 BOT_IM_SEND_RATE_LIMITED`）、幂等键（冲突 `409 BOT_IM_SEND_IDEMPOTENCY_CONFLICT`）、重试、审计。外部不可信来源（IM/webhook/email/tool output）触发的发送必须经策略门禁进入 pending 审批，伪造可信 `source_type` 不能降级来源。
- 自动化动作：`send_im_message`（模板渲染、notify/binding/origin 目标、结果回流 automations run）；`send_im_approval`（审批卡片路由到绑定/origin，IM 回调 approve/reject 幂等驱动 `waiting_human` 工作流继续/终止；发送失败保留等待上下文，不直接判 failed）。
- 审批卡片复用现有 ask-user 回调；跨 Owner 或其他 Bot 的审批/权限请求不可被本 Bot 绑定决定；未通过 allowlist 的回调不改变请求状态。

#### 2.7.7 旧数据迁移与旧 API 下线

- **自动迁移与删表**（服务启动 `store.Migrate` → `MigrateIMBotLegacyChats`，幂等可重跑；先完整映射到 Bot-first，再在同一事务内 DROP 旧表）：
  - `im_bot_chats`：Owner 只有 1 个非归档 Bot 时自动映射为 Bot 绑定（旧 `agent_mode=observe` 或 `intake_mode=observe|auto` → `purpose/trigger_mode=observe`，否则 `task/mention`；`project_id → default_project_id`；复制旧 allowlist；active/pending 保留）；Owner 无 Bot 或多 Bot 时生成 pending `bot_chat_requests`（提示手工指定 Bot）。
  - `im_bot_threads`：映射为 thread 级绑定（单 Bot）或 pending 请求（多 Bot，附旧 issue 提示）。
  - 旧 `agent_mode` / `intake_mode` 配置（当前 schema 无独立 `im_bot_employee` / `im_bot_intake` 表，二者即 `im_bot_chats` 上的旧字段）：写入 `bot_observe_configs`（仅旧 `agent_mode=observe && intake_mode=auto` 时 `proactive_enabled=true`）；旧观察日志 `im_bot_chat_messages` 复制为不可信 `bot_observe_messages`（`event_key=legacy:<id>` 去重、文本上限 4000 字符）。
  - **删除旧表**：完成上述映射后，在同一事务内按子表→主表顺序执行 `DROP TABLE IF EXISTS im_bot_chat_messages / im_bot_threads / im_bot_chats`（PostgreSQL 与 SQLite 双路径一致），旧数据与旧表结构一并清除。`im_bot_channels`（Bot-first 复用的渠道连接）、`im_bot_inbox`、`im_bot_onboarding_tokens`、Bots、Sessions、Projects 保留不删。`schema.sql` / `schema_postgres.sql` 已移除三张旧表定义与索引，sqlc queries/生成代码及旧业务代码路径（旧入站/旧 employee/旧 read API）同步删除；重复启动为幂等 no-op，不会重复创建绑定或请求。
  - 旧 onboarding token：补齐 Owner 归属；无项目且有 Bot 的归一化为 `scope=bot`，无项目有 Owner 的归一化为 `scope=owner`；`project_id` 可为空。
  - 手工迁移入口：多 Bot pending 请求在 Owner 设置「IM 接入」或 Bot「连接 / IM」页审批指定 Bot（旧 observe `POST /api/bots/:id/observe/migrate-legacy` 随旧表一并下线）。
- **旧项目级 IM API 下线**：`/api/projects/:id/imbot/*` 全部下线（包括原 `GET .../channels`、`GET .../chats` 只读兼容接口），统一返回 `410 PROJECT_IM_API_DEPRECATED` 与迁移指引（指向 `/api/imbot/channels`、`/api/imbot/chat-requests`、`/api/bots/:id/im/bindings`）；`/mcp/projects/:id/imbot/*` 同样 410。项目设置「IM 机器人」页仅保留指向 Owner 渠道连接与 Bot「连接 / IM」的迁移指引，不再展示历史列表。
- 旧 Owner 级路由：`GET /api/imbot/bots` 保留只读兼容；`GET /api/imbot/pending-chats`、`GET /api/imbot/chats` 及 `POST/PATCH/PUT/DELETE /api/imbot/bots*`、`POST /api/imbot/chats/:id/approve|reassign`、`PATCH/DELETE /api/imbot/chats/:id` 全部返回 410 迁移指引。
- **旧入站 fallback 已移除**：入站事件只走 Bot-first 绑定/chat-request 路径；未绑定 chat/thread 一律创建/复用 pending `bot_chat_requests`，不会回落到旧 `im_bot_chats` 项目路由。Owner 豁免与白名单 fail-closed 安全边界完全由 Bot-first 绑定执行。
- **限制**：历史 intake decisions/events/旧业务 issue 等旧项目级数据在 Session 统一迁移中随 Issue/Intake 域下线（不在新模型保留）；旧 `im_bot_chats`/`im_bot_threads`/`im_bot_chat_messages` 表及其数据在升级后已不存在（schema-diff 通过）；如平台不支持结构化 mention，微信降级为文本 `@名称` 匹配。

### 2.8 Connector 与 Skill

- Connector：`/api/bots/:id/connectors`，支持 `integration`（必须指向已启用 provider）、`mcp`、`credential_proxy`（必须带凭据引用）。操作白名单必填且禁止通配符；`credential_ref` 只接受 `credential:` / `external_credential:` / `vault:` 等引用格式，拒绝明文密钥；数字型凭据引用校验 Owner 归属（`403 BOT_CONNECTOR_CREDENTIAL_DENIED`）与 provider 匹配；`metadata` 不得含密钥。
- 调用：`POST /api/bots/:id/connector-call`，敏感操作（写 / 删除 / 凭据 / 配置变更等，或 `approval_mode=always`）进入审批（`202 pending_approval`）；未授权操作 `403 BOT_POLICY_DENIED`；审批请求 ID 不合法或重复使用返回 `403 BOT_APPROVAL_INVALID`；外部内容不能触发治理类操作（`BOT_POLICY_DENIED`）。工具调用：`POST /api/bots/:id/tool-call`。
- 外部内容与工具结果统一包装为 untrusted data，按 key 与值模式脱敏（`[REDACTED]`），不进入系统指令或权限判断。
- Skill：`/api/bots/:id/skills` 生命周期：创建、校验（`/validate`）、测试（`/test`，支持输入渲染与 eval_cases）、更新（版本自增）、版本列表（`/versions`）、回滚（`/rollback`）、启停（`/enable` / `/disable`）；调用 `POST /api/bots/:id/skill-call` 需 `allowed_tools` 授予 `skill:<key>`，项目作用域 Skill 需匹配 `project_id`。Bot 自建 Skill 同样走内部上下文与策略门禁，外部来源仅生成 pending 提案。
- `call_skill` 执行：结构化 Skill（JSON 含 `steps` / `instructions` / `inputs` / `outputs`）不再只向主对话投递渲染文本，而是在工作流执行上下文中逐步执行：`instruction` 步骤渲染模板，`tool` 步骤经 `EvaluateToolCall` 策略门禁后调用工具执行器（未注入执行器时返回策略允许的结果信封），`connector` 步骤经 Connector 策略与授权调用，嵌套 `call_skill` 递归执行并做环路/深度限制；输入按 `inputs` 声明做必填 / 类型 / 枚举校验并补默认值，`outputs` 模板基于步骤输出渲染并持久化。Legacy 纯文本 Skill 仍按单步骤执行并保留向主对话投递的兼容行为。
- Eval 回归：`BotAssetEvalCase` 支持 `mode`（`auto`/`template`/`skill`/`workflow`/`model`）、`input` / `input_vars` / `event`、`expect_contains` / `must_not_contain` / `expect_regex` / `must_not_match` / `expect_valid_json`、`timeout_sec`。默认评估器会真实渲染候选资产（`{{input.*}}` / `{{event.*}}`）、校验结构化 Skill 与工作流 action_spec（只校验不派发副作用）；`model` 模式通过沙箱化 one-shot 调用模型，受月预算（`ModelBudgetService`）、单用例超时、单次评估模型调用上限与输出上限约束。SelfModify / CreateSkill / UpdateAsset 失败时保留旧版本、写入 `status=failed` 版本与 diff（`/diff` 可查看非 applied 版本），评估报告写入版本 `eval_result`、审计 `details.eval_report` 与 `POST /api/bots/:id/assets/:assetId/evaluate`。

### 2.9 Bot 讨论组通信（Bot↔Bot，任务 #53）

- **数据与权限**：讨论组/成员/消息/审计表由任务 #51 提供（`bot_groups` / `bot_group_members` / `bot_group_messages` / `bot_group_audit_events`），组管理（建组、增删成员、改设置）仅通过 Owner REST/UI（`/api/bot-groups`）。仅同 Owner/Org 的 Bot 可入组；跨 Owner 读写按 404 隐匿拒绝。
- **MCP 端点**（均以 session token 鉴权，Bot/Owner 由服务端从 `ResolveBotForWorkspace` 解析，绝不信任模型自报身份）：
  - `GET /mcp/sessions/:id/bot/groups` → `bot_group_list`：列出当前 Bot 所属讨论组（id/name/description/status/role/member_count）。
  - `GET /mcp/sessions/:id/bot/groups/:groupId/members` → `bot_group_members`：仅本组启用成员可读；返回其他 Bot 的 id/name/description/role/status/capabilities，不返回跨 Owner Bot。
  - `POST /mcp/sessions/:id/bot/groups/:groupId/messages` → `bot_group_send`：参数 `group_id`、`text`，可选 `to_bot_id` / `to_bot_ids` / `mentions`（合并去重）、`reply_to`、`thread_id`、`kind`（message|delegate）、`idempotency_key`。发送 Bot 必须是该组启用成员；目标 Bot 必须属于同组、同 Owner 且不能是自己。返回 `message_id`、`thread_id`、`hop`、`broadcast`、`duplicated`、`to_bot_ids`、`deliveries`。
  - `GET /mcp/sessions/:id/bot/groups/:groupId/messages` → `bot_group_messages`：仅本组启用成员可读；支持 `limit`（默认 50，最大 200）、`since_id`（升序增量）、`before_id`（游标分页）；无 `since_id` 时返回按时间升序的最近消息，含 `thread_id`/`hop`。
  - `POST /mcp/sessions/:id/bot/groups/:groupId/messages/:messageId/retry` → `bot_group_retry_delivery`：重试失败/跳过的投递。
- **广播 vs 指定投递（防互刷核心语义）**：
  - 未指定任何目标（无 `to_bot_id`/`to_bot_ids`/`mentions`）= 广播：只写入组历史，**不唤醒、不投递任何 Bot**。
  - 显式指定目标：消息只落库一条（多目标去重后写入 `metadata.to_bot_ids`），并向每个目标 Bot 的主对话会话通过现有 `deliverer.Deliver` 投递结构化消息（含组 id/name、发送者 Bot id/name、消息 id/thread、被指定标记、正文，以及“用 `bot_group_send` 回复到该组/线程、不要调用 `bot_send_im_message`”的提示）。
  - 投递不记录/伪造 IM origin（不写 `session_provenance` 的 `im:origin:`），不触发任何外部 IM 出站；目标主对话的回复只留在主对话内，需要回到讨论组时由 Bot 调用 `bot_group_send`。
  - 幂等：同一 `idempotency_key` 在组内唯一（DB 唯一索引 + 服务端串行化）；重复调用返回已有消息（`duplicated=true`）且**不重复投递**，已投递结果从 `metadata.deliveries` 还原。
- **目标不可用语义（不丢消息）**：
  - 目标 Bot 暂停（paused）：消息仍落库，投递结果 `status=skipped, reason=target_paused`，不唤醒。
  - 目标 Bot 归档（archived）：写入阶段直接拒绝 `400 BOT_GROUP_BOT_ARCHIVED`（发送方收到明确错误，消息不落库）。
  - 目标 Bot 无主对话会话时尝试按需创建（`OpenMainWorkspace`）；创建失败或 deliverer 返回错误：消息仍落库，投递结果 `status=failed`（带 `reason`/`error`），并写审计。
  - 成员被移出组或 Bot 被删除后：其后续 `bot_group_list/members/messages/send` 全部被拒（403 `BOT_GROUP_MEMBER_REQUIRED` 或跨 Owner 404）并写审计。
- **防循环 / 限频 / 轮次与审计**（默认值，可在组 `settings` 中通过同名键覆盖并做安全钳制）：
  - `max_hops`（默认 8，上限 32）：沿 `reply_to` 父链推导 `metadata.hop`（根消息为 0），超过上限拒绝 `429 BOT_GROUP_RATE_LIMITED` 并审计 `reason=hop_limit`；`hop` 不接受调用方自报。
  - `messages_per_minute`（组级默认 60）、`sender_messages_per_minute`（组内单 Bot 默认 20）、`deliveries_per_minute`（组级投递默认 30）：超限拒绝并审计 `reason=rate_limited`。
  - `max_bot_messages_per_round`（默认 12）：同一组内自最近一条用户消息以来累计 Bot 消息数达到上限后拒绝 `reason=round_limit`；用户消息后可继续。
  - `sender_target_cooldown_seconds`（默认 5 秒；0 关闭）：同一 sender→target 冷却期内拒绝 `reason=target_cooldown`；不同目标不受影响。
  - 单条正文上限 32 KiB（#51 校验）；`metadata` 不得含凭据模式。
  - 审计写入 `bot_group_audit_events`：`bot_group.message_sent`（allowed）、`bot_group.message_denied`（denied）、`bot_group.message_delivered`（allowed）、`bot_group.message_delivery_failed`（denied/跳过），含 `group_id`/`bot_id`/`message_id`/`target_bot_id`/结果/原因，**不包含消息正文**，仅 Owner 可按组查询。
- **MCP 工具实现与测试**：`server/cmd/niuniu-mcp/bot_group_tools.go`（`bot_group_list` / `bot_group_members` / `bot_group_send` / `bot_group_messages` / `bot_group_retry_delivery`）；服务层 `server/internal/service/bot_group_comm.go`（复用 #51 `PostBotGroupMessage` 权限/校验，不绕过）；API `server/internal/api/bot_group_mcp.go`。测试：`server/internal/service/bot_group_comm_test.go`、`server/internal/api/bot_group_mcp_test.go`、`server/cmd/niuniu-mcp/bot_group_tools_test.go`。

### 2.10 Bot 驱动多任务 DAG 调度（任务 #54）

Bot 可以自己拆解任务、声明依赖并由服务端调度器自动推进，无需人工手工编排。Session 统一模型下，
任务即 `sessions` 中 `kind IN ('agent','terminal')` 的行，依赖关系存于 `session_dependencies`。

**数据模型**
- `session_dependencies`：`id, bot_id, owner_type, owner_id, session_id FK, depends_on_session_id FK, on_failure ('block'|'continue', 默认 block), created_by, created_at`，`UNIQUE(session_id, depends_on_session_id)` 且 `CHECK (session_id <> depends_on_session_id)`；Session 删除时级联清理其作为下游与上游的依赖。SQLite / PostgreSQL 双 schema 同步。
- `sessions` 上的任务字段：`kind`（`agent|terminal`）、`auto_start`（0/1，默认 0）、`parent_session_id`（自引用 FK，ON DELETE SET NULL）、`status`（10 值规范集合，含 `blocked` / `needs_review` / `attention`）。
- 状态机：`queued → running → needs_review|waiting_human|attention|done|failed`；`running ↔ waiting_human`；`queued/blocked` 可被取消为 `cancelled`；`failed/cancelled/attention` 可重试回 `queued`（依赖不满足时为 `blocked`）；`archived` 为归档终态（`sessions.status='archived'`）；`needs_review`/`attention` 视为未完成，需人工处理或标记 done 才会解锁下游。`done/failed/cancelled/archived` 不允许修改依赖。
- 依赖满足规则：上游 `done` 视为满足；上游 `failed`/`cancelled` 且边 `on_failure=continue` 视为满足；`on_failure=block` 则将下游置为 `blocked` 并通知主对话（`blocked_reason=upstream_failed|upstream_cancelled`）；上游仍为进行中/等待中时下游 `blocked_reason=waiting_dependencies`。自依赖、跨 Bot/Owner 依赖与环（DFS 检测，节点上限 5000）在创建/更新时拒绝。
- `auto_start` 语义：创建时未显式指定则 Bot/automation 来源的 Agent 任务默认为 true，手动（user）与 Terminal 任务默认为 false（保持既有手动任务不自动启动的行为）；显式 `auto_start=false` 的任务即使依赖满足也停留在 `queued`，可手动 `bot_task_start`。

**MCP 工具（仅主对话 session 调用；服务端从 token 解析 Bot/Owner）**
- `bot_task_create` 扩展参数：`depends_on: [session_id...]`（同 Bot/Owner，有依赖时初始 `blocked`）、`parent_session_id`、`auto_start`。
- `bot_task_update_dependencies(session_id, depends_on=[...], on_failure?)`：动态替换依赖（传空数组清空依赖；省略 `depends_on` 时仅更新现有边的 `on_failure`）；环/自依赖/跨 Bot 拒绝；运行中/完成/归档任务返回 `BOT_TASK_DEPENDENCY_LOCKED`。
- `bot_task_cancel_subtree(session_id)`：BFS 取消该任务及所有传递下游，运行中任务复用 `bot_task_stop` 语义（取消 active run、停止会话 agent），已完成/已失败等终态任务跳过，幂等。
- `bot_task_retry(session_id)`：仅 `failed`/`cancelled`（以及 `attention` 人工重试）可重试；依赖满足时重置为 `queued` 并创建新 run（保留历史 run）；依赖未满足时重置为 `blocked` 并返回空 run；受 Kill switch、Bot active 与并发上限约束（并发已满时保持 `queued` 由调度器稍后启动）。
- `bot_task_plan_status(?session_id)`：返回 Bot 全部任务节点（状态、`depends_on` 边与 `on_failure`、`dependents`、`blocked`/`blocked_reason`/`waiting_on`/`blocked_by`、`ready`、最新 `result` 与 `latest_progress`）及 `ready_task_ids / blocked_task_ids / running_task_ids / status_counts`，供 Bot 自主决策与重规划。
- `bot_task_continue(session_id, instruction)`：**继续已完成/失败/已取消的老任务并附带新指令**（与 `bot_task_retry`/`bot_task_start` 区别：后二者只按原任务描述重启、不能带新指令，`bot_task_send_message` 拒绝 closed 任务）。仅允许 `done`/`failed`/`cancelled` 的 Agent 任务；校验同 `StartBotTask`（Bot/Owner、任务归属、非 `archived`、依赖满足、无活跃 run、任务工作区有效且非主对话、deliverer 可用），否则返回 `BOT_TASK_NOT_CONTINUABLE` / `BOT_TASK_ARCHIVED` / `BOT_TASK_ALREADY_RUNNING` / `TASK_DEPENDENCIES_UNSATISFIED` / `TERMINAL_TASK_AGENT_DISABLED` / `INVALID_WORKSPACE` 等。成功时保留原任务 workspace、历史消息与任务契约，创建新 `session_runs` 并置任务/运行为 `running`，记录一条 `instruction`（sender=parent）消息，投递包含“本次新指令 + 原任务描述/要求/契约 + 上游结果”的继续提示词；投递失败时回滚任务为 `failed`、run 为 `failed` 并删除未投递的指令消息。MCP：`POST /mcp/sessions/:id/bot/tasks/:sessionId/continue`（参数 `instruction`，兼容 `text`）。主对话提示词要求先做新任务/老任务延续的意图识别：明确延续才复用老任务，新目标才新建，歧义时先 `bot_task_list` 或向用户澄清；禁止仅按 `task_type` 自动复用。
- 对应 REST：`POST /api/bots/:id/sessions/:sessionId/dependencies|cancel-subtree|retry`、`GET /api/bots/:id/plan`；MCP：`POST /mcp/sessions/:id/bot/tasks/:sessionId/dependencies|cancel-subtree|retry|continue`、`GET /mcp/sessions/:id/bot/task-plan`。

**调度器与服务端语义**
- 调度入口 `ReconcileBotTaskDAG`：服务启动时立即执行一次（重启恢复，纯 DB 状态驱动，无内存调度状态），之后由 `StartTaskAutomation` 每 5 秒扫描；任务终态（done/failed/cancelled，含 `bot_task_report_result` 与手动状态变更）及 `StopBotTask` / `RetryBotTask` / `UpdateBotTaskDependencies` 会同步触发相关下游重算。
- 并发上限：每 Bot 默认 4、每 Owner 默认 16 个并行（`running`/`waiting_human`）任务会话，可通过 `BotService.SetTaskConcurrencyLimits(perBot, perOwner)` 配置；Kill switch 生效或 Bot 非 active 时不启动。
- 幂等与竞态：`StartBotTask` 沿用 `taskStartMu` 串行化并拒绝已有活跃 run 的任务；状态迁移使用条件更新 `status IN ('queued','blocked')`；重复事件/扫描不会重复创建 run 或重复发送阻塞通知（`metadata.dag_blocked_signal` 去重）。
- 通知：下游被上游失败/取消阻塞时，通过既有任务结果回传通道通知 Bot 主对话（IM 场景遵守 #46/#52：主对话是唯一 IM 发声者，不直接向 IM 发送）。
- 边界：只有 Agent 任务参与自动调度（Terminal 任务保持手动）；`bot_task_start` 对依赖未满足的任务返回 `BOT_TASK_DEPENDENCIES_UNSATISFIED` 并将 `queued` 任务置为 `blocked`，不会启动 agent。

**验证证据**
- service：`server/internal/service/bot_task_dag_test.go`（菱形/fan-out/fan-in、上游失败阻塞+通知+continue、动态依赖/环/跨 Bot/锁定、取消子树、重试、auto_start=false、并发上限、幂等并发扫描、重启恢复）。
- API/MCP：`server/internal/api/bot_task_dag_e2e_test.go`（MCP 创建/计划/依赖/重试/取消子树/越权隔离/REST）、`server/cmd/niuniu-mcp/bot_task_dag_tools_test.go`（工具注册与参数转发）。
- store/schema：`make schema-diff` 无漂移；`go test ./internal/store` 覆盖 `sessions` / `session_dependencies` / `session_runs` / `session_events` 约束、索引与 Session 统一迁移。

## 3. 可观测性与应急

- 统计：`GET /api/bots/:id/stats`（成功率、耗时、成本、token、失败原因、项目维度）。
- 自修改评估：`GET /api/bots/:id/evaluation?window_days=7`（Eval、记忆命中、回滚次数、异常告警、`health`）。
- 安全审计视图：`GET /api/bots/:id/security-audit`（越权、外部注入、权限/凭据变更、审批绕过、任务/配置变更、应急控制、其他）。
- 应急控制：`kill-switch`、`pause`、`resume`、`automations/stop-all`、`emergency-rollback`，均写入审计。详见 `docs/operations/bot-observability-safety-runbook.md`。

## 4. 安全基线

- 凭据：只存引用（`credential_ref` / `credential:<id>`），不落 settings、记忆、资产、对话上下文、审计与日志；外部内容按模式及敏感字段名脱敏。
- 外部注入：外部网页 / IM / 邮件 / 工具结果只能作为数据；配置写入必须经签名内部上下文 + 策略门禁，外部来源仅生成待审批提案。
- 隔离：所有 Bot 及子资源按 Owner 过滤；跨 Owner 读写返回 404；跨 Owner 关联项目 / 渠道 / 凭据返回 403；`project_id` + `bot_id` 的 Session 必须通过 `bot_projects` 硬 ACL。
- 审批：敏感操作必须存在有效、未使用、归属一致的审批请求，否则拒绝并记入 `approval_bypass_attempt`。
- 审计：`bot_audit_events` 只追加，SQLite 通过触发器、PostgreSQL 通过触发器函数强制；Bot 删除级联清理时仍允许。

## 5. 数据库与升级验证

- 双 schema：`server/internal/store/schema.sql` 与 `schema_postgres.sql` 必须同步；`make schema-diff` 必须输出 `OK: no table-level drift detected between SQLite and PostgreSQL schemas`。
- 升级迁移测试：`server/internal/store/bot_schema_test.go`（SQLite 预 Bot 数据库升级后表、索引、触发器、约束与旧数据保留）。
- Session 统一升级验证：`server/scripts/pg-session-upgrade-verify.sh`（真实 PostgreSQL 16 容器上运行 `TestSessionUnificationPostgresUpgrade`：旧 schema/旧数据 → 新 schema → 幂等迁移两次 → 断言 unified sessions/session_* 结果；必须输出 `ALL CHECKS PASSED`）。
- PostgreSQL 验证：`server/internal/store/bot_schema_pg_test.go` 提供静态契约检查（双 schema 一致性、Bot 表/约束/延迟 FK/审计触发器、Ops 表已移除）与真实 PG 约束集成测试（需要 Docker 或 `NIUNIU_TEST_PG_DSN`，否则自动跳过）；`server/scripts/pg-upgrade-verify.sh` 覆盖旧版 v0.8.11 → 当前 main 的完整升级链（含 Session 统一迁移）。
- **历史委派任务 delegated 回填（任务 #47）**：服务启动 `store.Migrate` → 一次性回填（`schema_migrations` 标记 `bot_task_im_origin_delegated_backfill_v1`，SQLite / PostgreSQL 通用，幂等）。Session 统一迁移后主对话任务来源仍以 `source_ref=workspace:<id>`（<id> 即主对话 `session_id`）识别；`im_origin` 内的 `main_session_id` 为规范字段（兼容读取历史 `main_workspace_id`）。
  - 扫描任务 Session 的 `metadata.im_origin`，保留其余 metadata 与 `im_origin` 原有字段（含 `external_message_id` 等旧字段及未知字段）；仅当来源为 Bot 主对话委派（`source_ref` 等于 `workspace:<主对话 session_id>` 且等于该任务所属 Bot 的主对话 session id；`source_ref` 为空时可依据 metadata 中的 `source_ref`/`workspace_ref`/`main_session_id`/`main_workspace_id`/`source_workspace_id` 等证据判定，非空但非主对话的 `source_ref` 如 `im:...` 一律不标记）且 `im_origin.delegated` 不为 true 时，写入 `im_origin.delegated=true` 与 `im_origin.main_session_id=<id>`。
  - 直接 IM task 绑定任务、其他 session 来源任务、无 `im_origin` 的普通任务、缺少主对话会话的 Bot 任务均保持原样；已是 `delegated` 的任务跳过；已完成/已取消的历史任务仅补标记、不发送/重发任何消息，不修改 run 输出或删除数据；重复启动无副作用。
  - 升级时仍处于 `running` / `waiting_human` 的旧委派任务，回填后其后续结果/失败自动走 §2.7.5 的委派路径（回传主对话统一回复，不再直接推 IM）。

- 迁移注意：迁移新增列的索引写在 `migrate.go`，不要写入 schema 文件；所有 SQL 注释使用 ASCII。

## 6. 验证命令

```bash
make schema-diff
cd server && go test ./internal/service/ -run 'TestBot' -count=1
cd server && go test ./internal/api/ -run 'TestBot' -count=1
cd server && go test ./internal/store/ ./internal/migration/ -count=1
cd server && go test ./cmd/niuniu-mcp/ -count=1
server/scripts/pg-upgrade-verify.sh
server/scripts/pg-session-upgrade-verify.sh
cd server/web && NODE_OPTIONS=--no-experimental-webstorage pnpm test:run
cd server/web && pnpm lint && pnpm build
cd mobile && npx tsc --noEmit && NODE_OPTIONS=--no-experimental-webstorage npx jest --runInBand
```

端到端与回归测试：

- 全链路：`server/internal/api/bot_full_chain_e2e_test.go`（Bot → 主对话 → 多项目 → Agent/Terminal 任务 Session → 记忆 → 自进化与回滚 → 自动化 → IM → Connector/Skill → 审计与 Kill switch）。
- 安全回归：`server/internal/api/bot_security_regression_e2e_test.go`、`server/internal/service/bot_security_logging_test.go`。
- IM 收敛验收（#22–#28）：
  - 数据模型/迁移：`server/internal/store/bot_first_migration_test.go`、`server/internal/store/imbot_convergence_migration_test.go`、`server/internal/store/bot_first_schema_test.go`、`server/internal/store/bot_observe_schema_test.go`（双库，`make schema-diff`）。
  - 入站路由/多 Bot 群/白名单/pending：`server/internal/service/imbot_convergence_e2e_test.go`、`server/internal/service/imbot_bot_first_test.go`、`server/internal/api/bot_first_im_e2e_test.go`。
  - observe 模式/平台降级/旧能力收拢：`server/internal/service/bot_observe_test.go`、`server/internal/api/bot_observe_e2e_test.go`。
  - 结果回传/reply_policy/主对话定点/委派子任务回传/出站队列：`server/internal/service/imbot_transfer_test.go`。
  - 主动发消息/审批回调/自动化动作：`server/internal/service/bot_im_send_test.go`、`server/internal/service/bot_automation_im_test.go`、`server/internal/api/bot_im_send_e2e_test.go`、`server/cmd/niuniu-mcp/bot_im_tools_test.go`。
  - 旧项目级 IM API 下线与 Owner 接入：`server/internal/api/bot_im_convergence_e2e_test.go`。
  - 前端：`server/web/src/pages/settings/imbot-settings/*.test.tsx`、`server/web/src/components/bots/bot-connections-panel.test.tsx`、`server/web/src/components/projects/ProjectImBotPanel.test.tsx`。
- Phase 1–4 专项：`bot_e2e_test.go`、`bot_memory_e2e_test.go`、`bot_memory_upkeep_e2e_test.go`、`bot_asset_e2e_test.go`、`bot_automation_e2e_test.go`、`bot_binding_e2e_test.go`、`bot_connector_skill_e2e_test.go`、`bot_observability_e2e_test.go`。
- Session 统一模型专项：`server/internal/store/session_unification_test.go`、`session_unification_pg_test.go`、`server/internal/api/session_phase2_test.go`、`server/internal/api/session_routes.go` 相关 REST/MCP 测试、`server/internal/agentproxy/autohost_policy_test.go`。
- 统一记忆层（三套记忆协同）：`server/internal/service/memory_unified_test.go`、`server/internal/api/unified_memory_e2e_test.go`、`agent/internal/prompt/learned_test.go`。

## 7. 常见错误码与处理

| 错误码 | 含义 | 处理 |
|---|---|---|
| `PROJECT_CLARIFICATION_REQUIRED` | 无法解析目标项目 | 在请求显式指定 `project_id`，或配置默认项目 / 绑定默认项目 |
| `WORKSPACE_PATH_NOT_ALLOWED` | 试图传入宿主机路径 | 使用项目 worktree 或 `sandbox=true` 的 Bot 沙箱 |
| `TERMINAL_TASK_AGENT_DISABLED` | 试图在 Terminal 任务启动 Agent | Terminal 任务由用户手工执行 |
| `SESSION_MAIN_BOUNDARY` / `BOT_MAIN_WORKSPACE_BOUNDARY` / `MAIN_WORKSPACE_NOT_ALLOWED` | 试图对主对话会话归档/删除/绑定仓库/启动 agent | 主对话仅用于问答、管理任务与记忆；项目改动转为 Agent 任务 Session |
| `SESSION_NOT_RESTORABLE` | 归档会话缺少 `path`，无法恢复 | 新建会话（归档目录已清理） |
| `SESSION_BOT_PROJECT_ACL`（400）/ `BOT_TASK_CONTRACT_INVALID_PARENT` | Bot 未绑定目标项目 / 父会话非法 | 先绑定 Bot 项目（`/api/bots/:id/projects`）；父会话必须属于同一 Bot/Owner |
| `BOT_MEMORY_SENSITIVE` / `BOT_ASSET_SENSITIVE` / `BOT_CONNECTOR_SENSITIVE` / `SENSITIVE_SETTING_NOT_ALLOWED` | 内容含疑似凭据 | 改用凭据引用（`credential:` / `vault:`） |
| `BOT_ASSET_INTERNAL_CONTEXT_REQUIRED` | 内部配置 API 缺少或伪造 token | 仅由进程内运行时签发短时上下文 token |
| `BOT_ASSET_LOCKED` / `BOT_ASSET_PRIVILEGE_ESCALATION` | 修改锁定核心或提权字段 | Bot 不可修改核心层与权限；由 Owner 显式操作 |
| `BOT_ASSET_VERSION_CONFLICT` | 基于旧版本并发写入 | 重新读取当前版本后以新 `base_version` 提交 |
| `BOT_ASSET_EVAL_FAILED` | 回归样例未通过 | 保留旧版本，修正内容后重试 |
| `BOT_ASSET_RATE_LIMITED` | 自修改超出频率限制 | 稍后重试或提高上限前先人工确认 |
| `BOT_POLICY_DENIED` / `BOT_APPROVAL_INVALID` | 未授权或审批无效 / 被绕过 | 检查 `allowed_tools` / `allowed_connectors` / Connector 授权与审批请求归属 |
| `BOT_KILL_SWITCH_ENABLED` | Owner 级 Kill switch 生效 | 确认事故处置完成后关闭 Kill switch |
| `BOT_MEMORY_PROTECTED` / `BOT_MEMORY_CONFIRM_REQUIRED` | 核心记忆受保护 / 删除用户记忆需确认 | 由 Owner 操作并传入 `confirm=true` |
| `BOT_AUTOMATION_NO_PROJECT` / `BOT_AUTOMATION_CAPABILITY_DENIED` | 自动化无目标项目 / 能力未授权 | 设置项目或补授权后重新启用 |
| `BOT_AUTOMATION_RATE_LIMITED` / `CONCURRENCY_LIMITED` / `BUDGET_EXCEEDED` | 自动化触发受限 | 调整 `limits` 或等待窗口结束 |
| `BOT_CHAT_BINDING_DUPLICATE` | 同 Bot 同 chat/thread 已有 active 非 notify 绑定 | 修改或删除现有绑定 |
| `BOT_CHAT_BINDING_MULTI_BOT_ALWAYS` | 多 Bot 群中非 notify 绑定设置 `trigger_mode=always` | 改为 `mention` 或 `observe` |
| `BOT_CHAT_REQUEST_ALREADY_DECIDED` | 待审批会话请求已批准/拒绝 | 读取最新状态，不要重复审批 |
| `BOT_IM_SEND_DENIED` / `BOT_IM_SEND_NO_TARGET` / `BOT_IM_SEND_RATE_LIMITED` | 主动发送越权/无目标/限频 | 只能发本 Bot active 绑定；检查绑定/额度/审批 |
| `BOT_GROUP_NOT_FOUND` / `BOT_GROUP_MEMBER_REQUIRED` | 讨论组不存在/跨 Owner（404），或当前 Bot 不是该组启用成员（403） | 由 Owner 在设置中将 Bot 加入同 Owner 讨论组；跨 Owner 不可见 |
| `BOT_GROUP_BOT_WORKSPACE_REQUIRED` | 调用 MCP 讨论组工具的 session 不属于任何 Bot | 仅在 Bot 主对话/任务 session 的 MCP 会话中调用（错误码名保留历史命名） |
| `BOT_GROUP_RATE_LIMITED` | 讨论组消息超出 hop/限频/轮次/冷却限制（429） | 等待冷却或降低 Bot 间消息频率；检查组 `settings` 覆盖值 |
| `BOT_GROUP_BOT_ARCHIVED` | 向已归档 Bot 发送或已归档 Bot 发言（400） | 恢复 Bot 为 active 后再发送 |
| `BOT_OBSERVE_CONFIG_INVALID` / `BOT_OBSERVE_CONFIG_REQUIRES_OBSERVE_BINDING` | observe 配置非法或绑定不是 observe | 使用 `purpose=observe` 绑定并修正配置 |
| `CHANNEL_CAPABILITY_UNSUPPORTED` | 平台不支持接收全量群消息 | 接受降级为仅 @ 触发，或改用支持平台 |
| `IMBOT_ONBOARDING_TOKEN_INVALID` / `IMBOT_ONBOARDING_TOKEN_NOT_FOUND` | 一次性接入 token 过期/已用/不存在 | 重新生成接入链接 |
| `PROJECT_IM_API_DEPRECATED` | 项目级 IM 写/路由 API 已下线（410） | 按响应中的 migration 指引迁移到 Owner 渠道 / Bot 绑定 / chat-requests |
| `BOT_TASK_DEPENDENCY_CYCLE` / `BOT_TASK_DEPENDENCY_SELF` | 依赖形成环或自依赖 | 调整 `depends_on`，先查看 `bot_task_plan_status` |
| `BOT_TASK_DEPENDENCY_CROSS_BOT` / `BOT_TASK_DEPENDENCY_NOT_FOUND` | 依赖跨 Bot/Owner 或不存在 | 仅允许同一 Bot/Owner 的任务互相依赖 |
| `BOT_TASK_DEPENDENCY_LOCKED` | 试图修改运行中/已完成/归档任务的依赖 | 仅可修改 queued/blocked/failed/cancelled 任务 |
| `BOT_TASK_DEPENDENCIES_UNSATISFIED` | 依赖未满足时尝试启动任务 | 等待上游完成，或调整依赖 / 重试上游 / 取消子树 |
| `BOT_TASK_NOT_RETRYABLE` | 非 failed/cancelled 任务重试 | 仅失败或已取消任务可重试 |
