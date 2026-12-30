# 牛牛 Bot 设计：常驻 AI 同事、主对话与任务

> **注意（2026-12-31，Phase 6）**：Bot 功能仍有效，但存储与 API 已统一到 Session 模型——
> `bot_tasks` / `bot_runs` / `bot_task_messages` / `bot_task_dependencies` / `main_workspace_id`
> 等已迁移为 `sessions` / `session_runs` / `session_events` / `session_dependencies`，路由为 `/api/sessions/*`
> 与 `/mcp/sessions/:id/*`。本文中旧的表名/路由名仅作历史设计记录；当前规范见
> [`docs/architecture/session-model-unification.md`](../../../architecture/session-model-unification.md)
> 与 [`docs/operations/bot-runbook.md`](../../../operations/bot-runbook.md)。

日期：2026-12-23 ｜ 状态：已实现（Phase 0–5）

参考：Orca Bots、现有 Workspace / AgentProxy / Terminal / Scheduler / Event / Integration / Memory / IM Bot 底座。

## 0. 一句话

在牛牛现有项目、工作区、Agent 对话、终端、自动化、记忆和 IM 能力之上，增加**归属于 Owner 的常驻 Bot**：每个 Bot 有唯一主对话空间，可关联多个项目，拥有可版本化、可审计、可回滚的记忆与运营层自进化能力，并能创建 Agent 任务和 Terminal 任务、运行自动化、接入 IM 与外部 Connector。

Ops Bot 不再保留为独立概念，其表、代码、接口、前端入口与文档全部直接删除，不做数据迁移。

---

## 1. 背景与目标

### 1.1 现有底座

- **项目 / Issue / 看板**：项目、Issue、列、Epic、Workflow。
- **执行**：Workspace、worktree、AgentProxy、Terminal、Autohost、Harness。
- **编排**：Scheduler、schedule_runs、Event bus、blackboard、agent-to-agent 消息。
- **记忆**：服务端版本化 MemoryService，以及 Agent 端 Markdown 记忆。
- **对外**：IM Bot 渠道（飞书 / 钉钉 / 企微 / 微信 / Telegram）、chat 配对、卡片回调。
- **外部能力**：Integration provider、MCP、数据源、凭据代理、egress 审计。
- **治理**：owner 隔离、worktree 隔离、completion profile、门禁、成本分析。

### 1.2 设计原则

1. **Bot 是 Owner 级实体**，不强制归属单一项目；Bot 与项目多对多。
2. **一次执行必须有明确项目**：`bot_runs.project_id` 必填，解析顺序为显式指定 → 自动化 / IM 绑定默认项目 → Bot 默认项目 → 澄清。
3. **主对话是 Bot 的门面**：每个 Bot 固定有一个主对话空间；项目工作放到任务中执行。
4. **任务复用现有执行能力**：Agent 任务就是标准对话工作区；Terminal 任务就是标准终端工作区。
5. **运营层可自进化，核心层锁定**：Bot 可自主修改 SOUL 学习层、Skill、工作策略、记忆和自动化草稿；安全规则、权限、凭据、审批和 Kill switch 不可由 Bot 修改。
6. **一切自修改可追溯**：版本化、diff、审计、可回滚；外部内容不能直接触发配置变更。
7. **没有 Ops Bot**：运营能力以通用 Bot + 模板 + Skill + Connector + Automation 表达。

### 1.3 非目标

- 不新建聊天系统或执行引擎，复用 workspace / agentproxy / terminal。
- 不假设每个 Bot 必须有一台独立电脑。
- 不把密钥、Token、密码放入 SOUL、记忆、对话或日志。
- 不让 Bot 自行提权、获取新凭据、关闭审批或修改安全策略。
- 不做模型训练。
- 不自动迁移 Ops Bot 数据。

---

## 2. 已确认决策

| # | 决策 | 结论 |
|---|---|---|
| 1 | Bot 归属 | 归属 Owner；可通过 `bot_projects` 关联多个项目，不强制单一项目 |
| 2 | 执行目标项目 | 每次 Run 必须解析到一个项目，`bot_runs.project_id NOT NULL` |
| 3 | Bot 入口 | 每个 Bot 有且仅有一个主对话空间；点击 Bot 默认进入 |
| 4 | Bot 任务 | 分为 Agent 任务（对话）和 Terminal 任务（手工终端） |
| 5 | 任务可见性 | Bot 创建的任务在 Bot 下可见；绑定项目的任务同时可在项目侧看到 |
| 6 | 记忆 | Bot 拥有独立记忆，按 bot / project / user / run 作用域隔离 |
| 7 | 自进化 | Bot 自主修改运营层，核心与治理层锁定；版本化、审计、可回滚 |
| 8 | 外部输入 | 外部内容一律作为数据，不得直接触发配置修改或提权 |
| 9 | 自动化 | 支持定时、事件、Webhook、IM 触发；可创建任务或运行 |
| 10 | IM | 复用现有 imbot 渠道；绑定到 Bot，支持 allowlist 和默认项目 |
| 11 | UI 位置 | 在“会话”侧边栏增加一级 Bot 分组，不新增顶部导航 |
| 12 | Ops Bot | 取消独立概念；直接删除表、代码、接口、UI 和文档，不迁移数据 |

---

## 3. 领域模型

### 3.1 核心关系

```
Owner
 └── Bot ── N BotProject ── Project
      ├── 主对话空间（唯一）
      ├── BotTask
      │    ├── Agent 任务 ── Workspace（对话 / Agent）
      │    └── Terminal 任务 ── Workspace（终端）
      ├── BotRun（必须有 project_id）
      ├── SOUL（core / learned）
      ├── Memory（bot / project / user / run）
      ├── Skill / Working Policy
      ├── Automation
      ├── ChatBinding
      └── Audit / Version
```

### 3.2 Bot 资产分层

| 层级 | 内容 | Bot 是否可自主修改 |
|---|---|---|
| **核心层（锁定）** | 安全边界、系统底座指令、工具权限、凭据绑定、审批规则、预算上限、Kill switch、审计规则、Owner 控制项 | 否；仅 Owner 显式操作 |
| **身份层 SOUL-core** | Bot 的身份、职责、禁做事项、与 Owner 的契约 | 否；Owner 可编辑 |
| **身份层 SOUL-learned** | 学到的表达风格、偏好、经验教训、工作习惯 | 是，受策略门禁与版本控制 |
| **运营层** | Skill、SOP、任务模板、工作策略、自动化草稿、项目偏好 | 是，受策略门禁与版本控制 |
| **记忆层** | Bot / Project / User / Run 记忆 | 是，受记忆规则约束；删除 Owner 记忆需确认 |
| **运行层** | 主对话、任务、Run、临时上下文 | 由交互和事件产生，不直接等同长期配置 |

### 3.3 概念边界

- **Bot**：长期存在的 AI 同事，拥有身份、记忆、权限和配置。
- **主对话**：与 Bot 本体交互的唯一入口，用于问答、训练、配置和管理任务。
- **任务**：可独立执行的工作单元，有明确类型、上下文和工作区。
- **Run**：一次具体触发（消息、自动化、IM、手动）产生的执行记录，必须关联项目和触发来源。
- **Skill**：可复用指令、SOP 或工作流，可绑定 Bot / 项目范围。
- **Connector**：外部系统连接能力与凭据绑定，受策略引擎控制。
- **Item / Feedback / Eval**：面向后续反馈闭环的观察对象和评估记录，不作为第一阶段必需项。

---

## 4. 主对话空间

### 4.1 定义

每个 Bot 创建时自动拥有且仅拥有一个主对话空间：

- 点击侧边栏 Bot 或 Bot 名称时默认进入。
- 用于与 Bot 对话、调整人格/Skill/策略、管理记忆与自动化、查看和创建任务、接收任务进展。
- 主对话复用现有 Agent 对话基础设施，默认不绑定项目，不在项目工作区列表中展示，也不属于 Bot 任务。
- 内部可以“重置上下文”或新开内部会话，但 UI 上始终是一个固定主入口；历史记录保留可查。

### 4.2 能力边界

- **可以直接做**：回答问题、查询 Bot 配置/记忆/任务状态、创建任务、调整运营层配置、管理自动化。
- **应转为任务**：需要修改项目代码、运行长时间任务、持续执行、需要独立 worktree / 终端环境的项目工作。
- 主对话中可以选择一个项目作为当前上下文，但项目改动仍通过对应项目的 Agent 任务完成，避免主对话变成无归属执行空间。
- 主对话与所有任务共享 Bot 的 SOUL、长期记忆、Skill 和权限策略；任务拥有独立对话上下文。

### 4.3 数据承载

- 主对话使用 Bot 专属的隐藏 workspace（`issue_id IS NULL`，不进入普通项目会话列表）承载现有 Agent 会话能力，通过 `bots.main_workspace_id` 1:1 关联。
- 主对话的会话 ID、消息、审批和运行状态复用现有 AgentProxy / workspace 机制。
- 主对话不计入 `bot_tasks`，不显示类型标签。

---

## 5. Bot 任务

### 5.1 两种任务

| 类型 | 标识 | 主要界面 | 执行方式 |
|---|---|---|---|
| **Agent 任务** | `agent` | 与现有工作区对话完全一致的三栏聊天界面 | 启动 Agent 会话；可多轮对话、查看改动、审批、继续执行 |
| **Terminal 任务** | `terminal` | 以终端为主界面的工作区 | 不启动 Agent 会话；由用户手工执行终端命令，支持重连和重启 shell |

### 5.2 任务规则

- 每个任务有确定类型，列表和入口显示类型标识；创建时确定。
- Agent 任务必须绑定目标项目（若主对话/自动化未指定，按项目解析顺序处理或发起澄清）。
- Terminal 任务可绑定项目并使用项目 worktree，也可使用 Bot 专属的受控沙箱目录；不能指向任意宿主机路径。
- Terminal 任务默认不允许 Bot 自动注入或执行命令；Bot 可生成任务说明和建议命令，但由用户手工执行。必要时以后增加显式“让 Bot 执行”动作，并受权限与审批约束。
- Terminal 任务可在后续显式转换为 Agent 任务；第一版可不做隐式转换或自动升级。
- 一个任务可包含多个 Run；Run 的详情、成本、结果和日志挂在任务下。
- 任务归档/删除由用户控制，Bot 不能静默删除用户任务；归档任务保留审计和运行记录。

### 5.3 状态

`queued` → `running` → `waiting_human` → `done` / `failed`，另有 `archived`。Terminal 任务主要使用 `waiting_human` / `running` / `done`，不强制 Agent 生命周期。

### 5.4 任务来源

- `user`：用户手动创建。
- `bot`：主对话中由 Bot 创建。
- `automation`：自动化创建。
- `im`：IM 消息触发创建。
- 每个任务记录 `source_ref`（消息 ID、automation_run_id、IM 消息 ID 等）便于回溯。

### 5.5 项目关联与可见性

- `bot_tasks.project_id` 可空；Agent 任务通常必有，Terminal 任务可选。
- Bot 创建的所有任务都出现在该 Bot 的任务列表。
- 绑定项目的任务同时出现在对应项目的会话/任务视图中；两处指向同一 workspace，状态实时同步，不复制数据。
- 未绑定项目的 Terminal 任务只出现在 Bot 下。
- 任务可选择关联一个 Issue（`issue_id`），用于需要进入看板跟踪的情况；不强制每个 Bot 任务都创建看板 Issue。

---

## 6. 记忆设计

### 6.1 作用域

| 作用域 | 内容 | 加载时机 |
|---|---|---|
| `bot` | Bot 长期偏好、经验、SOP、身份学习 | 主对话及该 Bot 的所有任务 |
| `project` | 某 Bot 在某项目中的约定、上下文、历史决策 | 任务 / Run 绑定该项目时 |
| `user` | 与 Owner 的交互偏好、授权范围内的个人偏好 | 与 Owner 交互时 |
| `run` | 本次任务 / Run 的临时事实和中间结果 | 仅当前 Run；默认不提升为长期记忆 |

### 6.2 记忆形态

参考 Orca 的 `SOUL.md` / `MEMORY.md` / `memory/` 结构，但由服务端版本化管理：

- **SOUL-core**：锁定身份与边界。
- **SOUL-learned**：可自进化的风格、习惯、经验。
- **MEMORY 索引**：精简、可读的长期记忆摘要。
- **主题记忆条目**：按作用域、主题、来源组织的结构化记录。
- 运行上下文通过 Context Assembler 按预算注入：SOUL-core → SOUL-learned → 相关记忆 → 任务说明 → 当前策略 → 工具/连接器列表。

### 6.3 写入与维护

- 来源包括：用户纠正、任务结果、自动化反馈、Bot 反思。
- 写入记录 `source_type`、`source_ref`、置信度、作用域和版本；去重、过期标记、覆盖关系可追踪。
- 定期或夜间执行 Memory Upkeep：无工具权限，只做摘要、合并、去重、过期标记；每次变更生成版本，可查看 diff、可 Undo。
- 记忆不携带密钥；敏感值只存凭据引用。
- Bot 不能删除 Owner 控制的核心记忆或审计记录；删除用户记忆需 Owner 确认。
- 新 Task / Run 默认不会自动继承无关任务记忆，只按作用域检索。

---

## 7. 自进化与安全边界

### 7.1 自主修改范围

Bot 可自主完成并立即生效（带版本、审计、可回滚）：

- SOUL-learned 的风格、偏好、经验教训。
- Skill（Bot 自建或修改运营 Skill）。
- SOP、任务模板、工作策略、提示词模板。
- 记忆及其整理结果。
- 自动化草稿与运营配置。
- 任务说明和项目内工作约定。

Bot 不可修改：

- 安全边界、系统底座指令、Owner 契约。
- 工具白名单/黑名单、权限范围、审批策略、预算上限。
- 凭据、Connector 授权、密钥引用。
- Kill switch、审计开关、日志保留策略。
- 其他 Bot 的配置和记忆。
- 自己的核心 SOUL。

“Policy”拆分为：**治理 Policy（锁定）** 与 **工作 Policy（可自进化）**，避免 Bot 通过改 Policy 绕过权限。

### 7.2 修改门禁

每次自修改必须经过服务端策略门禁：

1. **来源溯源**：记录触发消息/Run/事件；外部网页、IM、邮件等不可信内容只能作为数据，不能直接调用配置修改能力。
2. **能力检查**：不得新增权限、Connector、凭据、工具或审批豁免；不得扩大工作目录和网络范围。
3. **结构与大小限制**：Schema 校验、内容长度、频率限制、变更字段白名单。
4. **Diff 与冲突处理**：以版本为基础生成 diff；并发修改时拒绝或合并，不静默覆盖。
5. **可选 Eval**：对 Skill、SOP、提示词运行回归样例；失败则保留旧版本并记录。
6. **生效与通知**：写入新版本和审计日志，主对话/设置中可查看；Owner 可一键回滚。
7. **敏感动作审批**：发布、外发消息、资金/下单、删除数据、凭据访问等仍由能力策略和审批控制，不因自修改而绕过。

### 7.3 Prompt Injection 防护

- 外部内容始终被标记为不可信数据，不能作为系统指令。
- 配置修改 API 是内部受控能力，不暴露给任意工具输入；必须带已验证的 Bot / Owner / Run 上下文。
- 权限由服务端策略引擎强制执行，不依赖模型“承诺遵守”。
- 外部内容触发的自修改只允许进入待审计的运营变更，不能改权限、凭据和审批。
- 高风险行为、越权尝试和审批绕过尝试记录安全审计。

### 7.4 版本与回滚

- 所有可变资产（SOUL-learned、Skill、工作 Policy、Automation、Memory）均版本化。
- 版本记录：资产 ID、版本号、内容快照、diff、作者（Bot / Owner / System）、来源、创建时间。
- 回滚不是删除历史，而是基于旧版本生成新版本。
- 审计日志只追加、不可由 Bot 修改。

---

## 8. 自动化

### 8.1 触发方式

复用 Scheduler 与 Event bus，支持：

- 定时：hourly / daily / weekdays / weekly / cron / RRULE。
- 事件：Issue、Workspace、Git、Scheduler、Webhook、IM、Integration 事件。
- 手动：主对话、UI、API。

### 8.2 动作

- 创建 Agent 任务 / Terminal 任务。
- 向 Bot 主对话发送消息或汇总。
- 发送 IM 通知、审批卡片。
- 调用 Bot 允许的 Skill / Connector（受能力策略约束）。
- 更新自己的运营配置草稿（受自进化门禁约束）。

### 8.3 规则

- 每个可执行自动化必须能解析目标项目，否则不执行并提示。
- 记录幂等键、触发记录、执行状态、成本和错误。
- 支持启用/停用、频率和并发限制、预算上限。
- 自动化产生的任务必须出现在 Bot 任务列表，并保留触发来源。

---

## 9. IM 与外部交互（Bot-first 模型）

IM 接入收敛为 **Bot 第一公民**：渠道连接归 Owner，IM 会话绑定归 Bot，项目只作为任务的默认上下文。旧的“项目级 IM（`im_bot_chats` 路由到项目 + 旧 Agent 员工 / intake）”已迁移并下线写入口，详见 §9.5。

### 9.1 渠道连接（Owner 级，可被多个 Bot 共用）

- 复用现有 `im_bot_channels` 与各平台适配器，不新建渠道系统；连接归属 `(owner_type, owner_id)`，不属于任何项目。
- 允许同一 Owner 创建**多条同类型连接**（例如两个飞书自建应用）；每条连接是独立的 app/凭据，凭据仅以 AES-GCM 密文保存于 `credential_enc`，任何 DTO / 日志 / 审计都不回显。
- 一条连接可被多个 Bot 绑定到不同 chat/thread（按 chat 路由）；同一外部群也可存在多个连接/应用，各绑定不同 Bot（@ 谁由谁响应）。
- 管理接口：`GET/POST /api/imbot/channels`、`GET/PATCH/PUT/DELETE /api/imbot/channels/:cid`、`POST .../:cid/test|enable|disable`；旧 `/api/imbot/bots` 写入口下线为 410 迁移指引（只保留只读兼容读）。
- Owner 的 IM 身份记录在 `im_bot_channels.owner_actor_id`（配对/审批时自动写入），用于白名单 fail-closed 下的 Owner 永远放行。

### 9.2 Bot 会话绑定（`bot_chat_bindings`）

- 接口：`GET/POST/PATCH/DELETE /api/bots/:id/im/bindings`（兼容别名 `/api/bots/:id/bindings`）。
- 字段：`channel_id`、`external_chat_id`、`external_thread_id`、`purpose`、`trigger_mode`、`reply_policy`、`default_project_id`、`allowlist`、`status`、`external_chat_name`、`external_chat_type`（`p2p`/`group`）、`last_message_at`、`paired_by`、`paired_at`、`owner_actor_id`。
- `purpose`：
  - `main`：消息进入 Bot 主对话（隐藏 workspace），回复按来源定点回传，不再广播到该 Bot 的所有绑定。
  - `task`：按项目解析规则创建 Bot 任务（`source=im`），`metadata.im_origin` 记录 `channel_id/chat_id/thread_id/external_message_id/binding_id/sender_id/sender_name/reply_policy`。
  - `observe`：群观察者模式（见 §9.4）。
  - `notify`：只作为主动推送 / 审批 / 结果通知目的地，可多个；忽略普通入站消息。
- 约束：同一 `bot + channel + chat + thread` 仅一条 active 非 notify 绑定；重复返回 `409 BOT_CHAT_BINDING_DUPLICATE`。
- 多 Bot 同群：任何非 notify 绑定都只允许 `trigger_mode=mention|observe`，`trigger_mode=always` 被拒绝（`409 BOT_CHAT_BINDING_MULTI_BOT_ALWAYS`）；单 Bot 私聊/群可用 `always|mention`。`trigger_mode=observe` 与 `purpose=observe` 等价。
- 项目解析顺序：显式指定（事件 metadata 或 `/project` 命令）→ 绑定 `default_project_id` → Bot 默认项目 → 澄清卡片。

### 9.3 准入白名单与 pending 审批（fail-closed）

- 白名单 `allowlist` 为 JSON 字符串数组，**fail-closed**：Owner 的 IM 身份（`owner_actor_id`）永远允许；非 Owner 必须在白名单中；空或非法名单 = 仅 Owner；不支持 `*` 通配。未授权消息不触发任何 Bot/主对话/任务，记审计（`im_inbound` denied）并推送权限提示。
- 无 active 绑定的未知 chat/thread 入站：只创建/复用一条 `bot_chat_requests` 待审批请求（记录 channel/chat/thread/名称/类型/actor/样例消息），不执行任何 Bot 逻辑；重复消息去重。
- 审批：`GET /api/imbot/chat-requests?status=pending`、`POST /api/imbot/chat-requests/:id/approve`（传 `bot_id`、`purpose`、`trigger_mode`、`default_project_id`、`allowlist`、`reply_policy` 等；批准时把请求 actor 记为该绑定的 Owner actor 并创建 active 绑定）、`POST /api/imbot/chat-requests/:id/reject`。重复决策返回 `409 BOT_CHAT_REQUEST_ALREADY_DECIDED`。
- Bot 发出的消息（`ActorIsBot` / `bot:` 身份 / 平台 bot 标记）默认不触发任何 Bot，防止多 Bot 互回循环（observe 侧仅当 Bot 自身配置显式 `allow_bot_messages` 且有跳数/冷却上限时才受限接收）。

### 9.4 observe 群观察者模式

- 在 `purpose=observe` 绑定上配置（`GET/PUT /api/bots/:id/bindings/:bindingId/observe-config`）；默认安全：`proactive_enabled=false`、`respond_mode=task`、主动发言默认静默。
- 被 @（或 DM/显式命令/无结构化 mention 平台的文本 @ 降级）→ 按 `respond_mode` 正常响应：创建 Bot 任务（带来源）或回复主对话。
- 未 @ 群消息：仅当平台 + 渠道能力允许接收全量群消息时记录为**有界、去重的不可信外部数据**（`bot_observe_messages`，`trust_level=untrusted`，按 Bot/chat/thread 保留条数与时长上限），注入上下文时使用 `<observe_context trust="untrusted">` 数据围栏并转义；否则明确降级为仅 @ 触发（不伪装支持）。
- 平台能力与渠道开关：`GET/PUT /api/imbot/bots/:cid/group-message-capability`；微信个人号 iLink 不支持接收全量群消息，开启返回 `400 CHANNEL_CAPABILITY_UNSUPPORTED`。
- 主动发言必须由 Bot 自己的规则 / 关键词 / SOP / 自动化显式开启，受限频、冷却、每小时 token、日预算、Bot 跳数与审计约束；每个观察结果记审计（observed / ignored(原因) / responded）。主动产生的实质工作创建 `source=im` 的 Bot 任务（默认项目为绑定 `default_project_id`）。
- 若 Bot 记忆写入开启，观察/主动产出以 `source_type=external_im`、`trust_level=untrusted` 写入 `bot_memories`。

### 9.5 结果回传、出站队列与 reply_policy

- 任务创建/运行保存 `im_origin`（含 `reply_policy` 快照；后续修改绑定不影响已创建任务）。任务完成/失败时自动把结果/失败原因回传原 chat/thread；平台支持时优先回复原消息或使用原 thread，否则回落原 chat。
- `reply_policy`：`final_only`（默认，仅最终结果/失败）、`progress_and_final`（创建回执 + 关键进展 + 最终结果）、`none`（不回传）。
- 主对话回复定点化：按 `bot_workspace_provenance` 中持久化的待回复来源（`im:origin:<b64>`）路由回原 chat/thread/binding，不广播；WebUI 发起的回合不回传 IM；重启后来源仍可恢复。
- 统一出站队列（`IMBotOutboundQueue`）：幂等键去重、按 chat 串行、可重试错误指数退避（≥3 次）、永久错误（4xx）不重试、目标每次重新校验 Owner/Bot/binding 归属、发送前对凭据形态内容脱敏（`[已脱敏]`）、成功/失败写审计（`outbound_send` / `outbound_failed`）。

### 9.6 主动发消息与审批

- MCP 工具（Bot-owned workspace）：`bot_send_im_message` / `send_im_message`、`bot_im_bindings_list`；REST：`POST /api/bots/:id/im/messages`、MCP `/mcp/workspaces/:id/bot/im/messages` 与 `/mcp/workspaces/:id/bot/im/bindings`。
- 目标：`origin`（当前会话来源）、`binding_id` 或按 `purpose`（如 `notify`）选择；只能发到本 Bot 的 active 绑定，跨 Bot / 跨 Owner / 未绑定 / 禁用目标一律拒绝并审计；Bot/Owner 由服务端根据 workspace 解析，不信任模型自报参数。
- 限频、内容长度上限、幂等键、失败重试与审计；外部不可信内容（IM/webhook/email/tool output）触发的发送必须经过策略门禁进入 pending 审批（`BOT_IM_SEND_APPROVAL_*`），不能伪造可信 `source_type` 绕过。
- 自动化动作：`send_im_message`（模板渲染、notify/绑定/origin 目标、结果回流 automation run）与 `send_im_approval`（审批卡片路由到绑定/origin，IM 回调 approve/reject 幂等驱动 `waiting_human` 工作流继续或终止；发送失败保留等待上下文）。

### 9.7 迁移与旧路径下线

- 自动迁移与删表（`store.Migrate` → `MigrateIMBotLegacyChats`，幂等可重跑，先映射再 DROP 旧表）：
  - 旧 `im_bot_chats`：Owner 只有一个 Bot 时自动映射为 Bot 绑定（`agent_mode=observe` 或旧 `intake_mode=observe|auto` → `purpose/trigger_mode=observe`，否则 `task/mention`；`project_id → default_project_id`；旧 allowlist 复制；active/pending 状态保留）；Owner 无 Bot 或多 Bot 时生成 pending `bot_chat_requests`（带手工指定提示）。
  - 旧 `im_bot_threads`：映射为 thread 级绑定（单 Bot）或 pending 请求（多 Bot，附旧 issue 提示）。
  - 旧 `agent_mode` / `intake_mode` 配置（当前 schema 无独立 `im_bot_employee` / `im_bot_intake` 表）：写入 observe 绑定配置（仅旧 `agent_mode=observe && intake_mode=auto` 时 `proactive_enabled=true`）；旧观察日志 `im_bot_chat_messages` 复制为不可信 `bot_observe_messages`（`event_key=legacy:<id>` 去重，最多 4000 字符）。
  - 映射完成后 DROP 旧表：同一事务内 `DROP TABLE IF EXISTS im_bot_chat_messages / im_bot_threads / im_bot_chats`（PostgreSQL 与 SQLite 双路径）；`im_bot_channels`、`im_bot_inbox`、onboarding tokens、Bots、Projects 不删除；schema 文件、sqlc queries/生成代码与旧业务代码同步移除；重复启动幂等。
  - 旧 onboarding token：补齐 Owner 归属；无项目且绑定 Bot 的归一化为 `scope=bot`，无项目有 Owner 的归一化为 `scope=owner`；`project_id` 可为空。
- 旧项目级 IM API 下线：`/api/projects/:id/imbot/*` 全部（含原只读 `GET .../channels`、`GET .../chats`）及 `/mcp/projects/:id/imbot/*` 返回 `410 PROJECT_IM_API_DEPRECATED` + 迁移指引；旧 Owner 级 `GET /api/imbot/pending-chats`、`GET /api/imbot/chats`、`/api/imbot/chats/:id/{approve,reassign}`、`PATCH/DELETE /api/imbot/chats/:id` 与 `/api/imbot/bots` 写入口同样 410（只保留 `GET /api/imbot/bots` 兼容读）。
- 旧入站 fallback 已移除：未绑定 chat/thread 一律进入 pending `bot_chat_requests`，不再回落旧 `im_bot_chats` 项目路由；Owner 豁免与白名单 fail-closed 由 Bot-first 绑定执行；旧员工循环因旧数据清理而不再有输入。
- 限制：历史 intake decisions/events 等旧项目级数据不自动转换为 Bot 任务（保留原表供追溯），需要时由 Owner 通过 Bot observe 处理；旧 IM 表结构随迁移 DROP（schema-diff 通过）。

---

## 10. 数据模型

### 10.1 新增表

#### `bots`

- `id` PK
- `owner_type`、`owner_id`（与现有 owner 模型一致）
- `name`、`description`、`avatar`
- `default_project_id`（可空，FK projects）
- `main_workspace_id`（唯一，FK workspaces；主对话隐藏 workspace）
- `status`（`active` / `paused` / `archived`）
- `settings` JSON（模型、语言、工作偏好等非敏感配置）
- `created_at`、`updated_at`

#### `bot_projects`

- `bot_id`、`project_id` 复合主键
- `is_default`、`role`、`created_at`
- 约束：Bot 与项目同 Owner；删除 Bot/项目时级联清理关联。

#### `bot_tasks`

- `id`、`bot_id`、`owner_type`、`owner_id`
- `project_id`（可空，FK projects）
- `issue_id`（可空，FK issues）
- `workspace_id`（唯一，FK workspaces）
- `task_type`（`agent` / `terminal`）
- `title`、`status`、`source`、`source_ref`
- `created_by`、`bot_run_id`（可空）
- `last_activity_at`、`archived_at`
- `metadata` JSON
- 索引：`(bot_id, last_activity_at DESC)`、`(project_id, last_activity_at DESC)`、`(workspace_id)`。

#### `bot_runs`

- `id`、`bot_id`、`task_id`（可空）
- `project_id` **NOT NULL**
- `trigger_type`、`trigger_ref`
- `status`、`started_at`、`finished_at`
- `input_summary`、`output_summary`、`error`
- `cost` / token 统计
- `asset_version_digest`（本次运行使用的 SOUL/Skill/Policy 版本指纹）
- `trace_id`

#### `bot_assets` / `bot_asset_versions`

- `bot_assets`：当前生效资产（`kind`: `soul_core` / `soul_learned` / `skill` / `sop` / `working_policy` / `prompt_template` / `automation_draft` / `ops_config`；`key`、`scope`、`project_id`、`content`、`current_version`、`eval_cases`、`status`（`active` / `archived` / `draft`））。
- `bot_asset_versions`：历史版本快照、diff、摘要、作者、来源、`base_version`、状态（`applied` / `pending` / `rejected` / `failed`）、Eval 状态与结果、时间。不可信外部来源的修改只生成 `pending` 提案，由 Owner 审批后生效。
- 核心资产标记 `locked = 1`，Bot 修改请求由策略门禁拒绝；`soul_core` 仅 Owner 可显式编辑。

#### `bot_memories`

- `id`、`bot_id`
- `scope`（`bot` / `project` / `user` / `run`）
- `scope_id`（project_id / user_id / run_id，bot 作用域为空）
- `kind`、`content`、`confidence`
- `source_type`、`source_ref`
- `version`、`superseded_by`、`last_used_at`
- `created_at`、`updated_at`
- 可按需增加 `bot_memory_versions` 保存历史快照。

#### `bot_automations`

- `id`、`bot_id`、`project_id`（可空）
- `name`、`schedule_spec` / `trigger_spec`、`action_spec`
- `enabled`、`last_run_at`、`next_run_at`、`version`

#### `bot_chat_bindings`

- `id`、`bot_id`、`channel_id`、`external_chat_id`、`external_thread_id`
- `purpose`（`main` / `task` / `observe` / `notify`）
- `trigger_mode`（`mention` / `always` / `observe`）、`reply_policy`（`final_only` / `progress_and_final` / `none`）
- `default_project_id`、`allowlist` JSON（fail-closed，空=仅 Owner）、`enabled`、`status`（`pending` / `active` / `disabled`，与 `enabled` 同步）
- `external_chat_name`、`external_chat_type`（`p2p` / `group`）、`last_message_at`、`paired_by`、`paired_at`、`owner_actor_id`

#### `bot_chat_requests`

- 待审批会话请求：`owner_type`、`owner_id`、`channel_id`、`external_chat_id`、`external_thread_id`、`chat_name`、`chat_type`、`actor_ext_id`、`sample_message`、`status`（`pending` / `approved` / `rejected`）、`approved_bot_id`、`approved_binding_id`、`approved_by`、`rejected_by`、`decided_at`；`UNIQUE(channel_id, external_chat_id, external_thread_id)` 用于去重。

#### `bot_observe_configs` / `bot_observe_messages` / `im_bot_channel_capabilities`

- `bot_observe_configs`：按 `binding_id` 保存 observe 绑定配置（proactive_enabled、respond_mode、rules/keywords/SOP keys、限频/冷却/预算/token、存储上限等）。
- `bot_observe_messages`：按 Bot/chat/thread 有界存储的不可信观察上下文（`trust_level=untrusted`、`event_key` 去重、outcome observed/ignored/responded）。
- `im_bot_channel_capabilities`：每渠道的 `receive_all_group_messages` 运维开关；平台不支持时拒绝开启并降级为仅 @ 触发。

#### `bot_audit_events`

- `id`、`bot_id`、`owner_type`、`owner_id`
- `actor`（`bot` / `owner` / `system` / `external`）
- `event_type`、`asset_id`、`asset_kind`、`asset_key`、`version`
- `outcome`（`allowed` / `denied` / `pending`）、`reason`、`details` JSON
- `source_type`、`source_ref`、`created_at`
- 只追加；记录自修改、审批、任务创建/删除、权限与配置变更。

### 10.2 约束

- 所有服务通过 `*store.DB` 访问；SQLite / PostgreSQL 双 schema 同步修改并通过 `make schema-diff`。
- 表和索引遵循现有 owner 隔离与级联规则。
- `bot_runs.project_id` 不可为空；未解析出项目时先澄清或不创建 Run。
- 主对话 workspace 不出现在项目工作区列表；任务 workspace 通过 `bot_tasks` 关联。
- 敏感凭据不写入 Bot 表，只保存凭据引用或 Connector 绑定 ID。

---

## 11. Ops Bot 硬删除

确认当前无人使用，**不迁移数据**。

### 11.1 删除表与列

- `ops_bots`
- `ops_publish_records`
- `ops_metrics_daily`
- `ops_engagements`
- `ops_browser_sessions`
- `im_bot_chats.ops_bot_id`

同步修改 `schema.sql` 与 `schema_postgres.sql`，新增一次性清理迁移执行 `DROP TABLE IF EXISTS` 并移除列；SQLite 若不支持 `DROP COLUMN`，按现有迁移方式重建必要表。保留历史迁移文件，不修改已发布迁移。

### 11.2 删除代码与入口

- `server/internal/opsbot/` 全目录。
- `server/internal/api/opsbot.go` 及测试。
- `server/internal/server/ops_*.go` 及路由 `/api/ops`、`/mcp/ops` 的注册与装配。
- `server/cmd/niuniu-mcp/opsbot_tools.go` 及 MCP `opsbot_*` 工具。
- `server/internal/service/imbot*.go` 中 Ops Bot 字段、路由、回调、审批逻辑。
- `server/internal/store/queries/opsbot.sql`、生成的 `opsbot.sql.go`、`migrate.go` 中 `im_bot_chats.ops_bot_id` 添加逻辑。
- 前端 `pages/ops-bots.tsx`、`components/ops/`、`types/ops.ts`、路由、项目详情入口、API 方法和 i18n。
- Ops Bot 设计/实施文档、runbook、browser backends 文档及相关测试。

### 11.3 验证

- 全仓库无 `opsbot` / `ops_bots` / `ops-bot` 残留引用。
- Go 测试、前端测试和构建通过。
- `make schema-diff` 通过。
- 启动后确认 `/api/ops`、`/mcp/ops` 不再注册。

---

## 12. API 草案

所有接口走现有认证与 Owner 隔离（个人版默认 auth off，仍需按 owner 过滤）：

- `GET/POST /api/bots`、`GET/PATCH/DELETE /api/bots/:id`
- `GET/POST/DELETE /api/bots/:id/projects`
- `POST /api/bots/:id/main/open` 或复用 workspace 会话接口打开主对话
- `GET/POST /api/bots/:id/tasks`、`GET/PATCH/DELETE /api/bots/:id/tasks/:taskId`
- `GET /api/bots/:id/runs`
- `GET/POST/PATCH/DELETE /api/bots/:id/memories`
- `GET /api/bots/:id/assets`、`GET /api/bots/:id/assets/:assetId/versions`、`POST /api/bots/:id/assets/:assetId/rollback`
- `GET/POST/PATCH/DELETE /api/bots/:id/automations`
- `GET/POST/PATCH/DELETE /api/bots/:id/bindings`
- `GET /api/bots/:id/audit`
- 聊天消息、审批、终端连接复用现有 workspace / agentproxy / terminal 接口。

---

## 13. UI 设计

### 13.1 会话侧边栏

在现有“会话”侧边栏增加与项目分组同级的 Bot 分组，不新增顶部导航：

```
会话
▾ 🤖 Bot
  ▾ 运营助手
      主对话
      任务 (5)
        [Agent] 修复登录页构建失败 · 运行中
        [Terminal] 检查服务器磁盘占用 · 待处理
        [Agent] 生成周报草稿 · 已完成
  ▾ 客服 Bot
      ...
▾ 项目 A
```

- 点击 Bot 或“主对话”打开 Bot 主对话。
- 任务可按 `全部 / Agent / Terminal` 和状态筛选，按最近活动排序。
- 绑定项目的任务同时出现在对应项目会话列表，并显示 Bot 标识。

### 13.2 页面

- **主对话页**：复用现有三栏对话布局；右栏提供 Bot 概览、记忆、自动化、连接、任务、运行记录、版本与自修改日志等入口。
- **Agent 任务页**：与当前会话完全一致，保留项目选择器和 Bot 上下文标识。
- **Terminal 任务页**：终端优先布局，显示任务说明、创建来源、关联项目；支持终端重连和重启。
- **Bot 创建 / 编辑**：选择模板（通用 Bot、运营 Bot 模板等）、关联项目、模型、Connector 和初始 SOUL；模板不构成独立 Ops 产品概念。
- 所有 UI 遵循 `docs/design-system.md`：统一 token、shadcn 组件、`lucide-react`、`t()` i18n 和暗色模式。

---

## 14. 分阶段实施

### Phase 0：删除 Ops Bot

按第 11 节直接硬删除，双 schema 与迁移同步，完成残留引用和构建验证。

### Phase 1：Bot 基础与主对话、两类任务

- `bots`、`bot_projects`、`bot_tasks`、`bot_runs` 等基础表与服务。
- Bot CRUD、多项目关联、主对话隐藏 workspace。
- Agent / Terminal 任务创建、列表、状态和 workspace 复用。
- 会话侧边栏 Bot 分组、主对话页、Agent 任务页、Terminal 任务页。
- 项目解析规则和 Run 的 `project_id` 强约束。

### Phase 2：记忆与自进化

- Bot 四作用域记忆与 Context Assembler。
- SOUL learned、Skill、工作 Policy、自动化草稿的版本化。
- 策略门禁、来源溯源、审计、回滚和 Memory Upkeep。
- 主对话和设置中的查看、对比、Undo 界面。

### Phase 3：自动化与事件

- Scheduler / Event bus / Webhook 触发。
- 自动创建任务、主对话汇总、预算与频率限制。
- 运行记录和幂等控制。

### Phase 4：IM、Connector 与 Skill

- Bot-first IM：Owner 级渠道连接（多 Bot 共用）、Bot 会话绑定（main/task/observe/notify）、多 Bot 群规则、fail-closed 白名单与 pending 审批、observe 群观察者模式、结果回传 reply_policy 与出站队列、主动发消息与审批回调；旧项目级 IM 数据迁移 API/入口下线。
- Connector 凭据绑定与最小权限。
- Bot 自建 Skill 的校验、测试和启停。

### Phase 5：评估与可观测性

- Eval 回归、失败率监控、自修改效果评估。
- 成本、任务成功率、记忆命中率等指标。
- 安全审计和异常自修改告警。

---

## 15. 风险与缓解

| 风险 | 缓解 |
|---|---|
| Bot 自修改导致行为漂移 | 版本化 + diff + Eval + 可回滚 + 频率限制 |
| Prompt Injection 诱导改配置 | 外部内容只作数据；配置写入走内部受控 API 和策略门禁 |
| 权限提升 / 凭据泄露 | 核心层锁定；凭据只存引用；Connector 最小权限；审计告警 |
| 任务归属混乱 | 每次 Run 强制项目解析；Task 记录 source 和 project_id |
| 主对话与任务上下文串扰 | 主对话独立 workspace；任务使用独立上下文与记忆作用域 |
| 多项目任务难追踪 | Bot 任务列表 + 项目视图双向关联同一 workspace |
| 自进化误删记忆 | 删除保护、版本历史、Undo、Owner 确认 |
| 自动化失控 | 幂等、频率/并发/预算上限、停用开关和 Kill switch |