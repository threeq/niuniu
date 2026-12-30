# Session 统一模型：依赖清点、状态机与迁移设计

> 状态：**Phase 0–6 全部完成（2026-12-31）**（Phase 0 设计定稿 W9-1 / 任务 #68；Phase 1–5 已合并；Phase 6 收尾见 §5 实现备注） ｜ 日期：2026-12-30
> 基线：`main = 4e2b9310`（Phase 0 设计基线；实现已随 Phase 1–6 合入）
> 范围：Phase 0 设计 + Phase 1–6 实现备注；§1 的清点数字为设计基线快照，最终实现见 §5 各阶段备注。
> 后续实现以此文档为唯一蓝图；实现阶段按 §4 拆分推进。

---

## 0. 一句话

把当前并存的 **Workspace**（`workspaces`）与 **Bot Task**（`bot_tasks`）收敛为唯一的
**Session** 实体（`sessions`），顺手整体删除 **Issue 域**（看板/列/标签/清单/评论/活动/exec
events/Epic/Completion Profiles/列级 gate specs）和 **Intake 与外部 Issue 同步**链路；
用户已明确：**不做旧 ID / 旧 API 的运行时兼容，只做一次性数据迁移，无法迁移的数据丢弃并输出报告**。

已确认的关键决策（来自任务上下文的用户拍板，本设计不再讨论兼容方案）：

1. 目标实体：`Project`、`Bot`、`Session`（= Workspace = Task = 会话）、`BotGroup`。
2. Session `kind = main | agent | terminal`；`project_id` / `bot_id` 至多一个为空、至少一个非空；
   两者都有时 Bot 必须已绑定该项目（`bot_projects`）；无项目任务只出现在 Bot 区；
   Bot 主对话 `kind=main` 只属于该 Bot，不进任务列表 / 项目区。
3. Session 自带 `goal_condition`（原 `issues.goal_condition` 迁入）、`status`、
   `source`(user|bot|automation|im)、`parent_session_id`、消息/执行记录/进度/结果/worktree/path/归档等。
4. 项目区展示属于该项目的 Session：Bot 会话按 Bot 名称分组，无 Bot 普通会话单独一组；
   无项目任务不在项目区。
5. 删除 Issue 域整体 + Intake / 外部 Issue 同步一起下线；保留数据源 / 知识库绑定。
6. `ProjectCleanupPolicyCard` 改按 Session 状态判断。
7. **不做旧 ID / 旧 API 运行时兼容**；旧 task_id 不保留兼容解析，旧路由不保留；一次性数据迁移，
   无法迁移的数据可以丢弃并输出报告。

---

## 1. 现状依赖与数据清点

> 以下数字与路径均基于 `main = 4e2b9310` 的实际代码 / schema 核对（`schema.sql` 与
> `schema_postgres.sql` 各 152 张表，表名集合完全一致；索引存在一处历史漂移
> `idx_harness_checks_run` 仅 PG 有，见 §1.5）。

### 1.1 全部表分类（152 张）

分类口径：

- **A 保留**：与 Session 统一无直接结构变化，原样保留。
- **B 迁移进 Session 域**：合并进 `sessions`，或表/列重命名到 `session_*` / `session_id`。
- **C 删除**：随 Issue 域 / Intake / 外部 Issue 同步 / 看板一起下线。
- **D 灰色**：需要明确判断（本设计已给出推荐处置，见 §1.4 与 §6 Decision log）。

合计：**A 81 + B 40 + C 25 + D 6 = 152**。

> 关键结构依赖：当前 `workspaces` 没有 `project_id` 列，project 只能通过
> `workspaces.issue_id → issues.column_id → columns.project_id` 反查；查询
> `GetProjectIDForWorkspace` / `GetProjectIDByWorkspaceID`（`queries/workspaces.sql:180-192,254-272`）
> 被约 30 个非测试 Go 文件调用（`agentproxy/*_exec.go`、`codex_appserver.go`、`dsh_mcp.go`、
> `api/{memory,kb}.go`、`service/{agent,workspace,workspace_mcp,scene_projection_apply,data_source,external_proxy,capability_service,connection,kb}.go`、
> `server/handler_{external_proxy,integration_draft}.go` 等）。新模型用 `sessions.project_id` 直列
> 彻底消除该 JOIN 链，这些调用方全部改为读 `session.project_id`。

#### A. 保留（81）

| 领域 | 表 |
|---|---|
| 项目/仓库 | `projects`、`repositories`、`project_repositories`、`project_members`、`project_default_scenes` |
| 用户/组织 | `users`、`user_consents`、`refresh_tokens`、`login_attempts`、`ip_lockouts`、`user_mfa`、`user_mfa_backup_codes`、`mfa_trusted_devices`、`organizations`、`org_members`、`org_audit_log`、`integration_approval_requests` |
| 凭据/git 身份 | `external_provider_credentials`、`git_remote_credentials`、`user_repository_git_identities` |
| 记忆 | `memories`\*、`memory_versions`、`memory_sweep_runs`、`memory_events`（\* `memories.workspace_id` 见 B，表保留） |
| 知识库/数据源/看板 | `knowledge_bases`、`kb_documents`、`kb_bindings`、`data_sources`、`data_source_audit`、`data_source_bindings`、`dashboards`、`dashboard_panels` |
| 环境/模型 | `env_presets`、`env_accounts`、`env_providers`、`capability_backends`、`models`、`model_budget_settings`、`provider_token_hourly` |
| Agent/场景/杂项 | `agents`、`community_agents`、`quick_actions`、`scenes`、`server_settings`、`app_license` |
| 集成/外部 API | `external_providers`、`external_api_audit`、`external_api_write_prefs`、`integration_probe_runs`、`integration_capabilities`、`integration_drafts`、`integration_versions`、`integration_functions`、`integration_function_versions`、`function_idempotency`、`credential_onboarding_tokens` |
| IM 渠道 | `im_bot_channels`、`im_bot_inbox`、`im_bot_onboarding_tokens`、`im_bot_channel_capabilities` |
| Bot 主体/资产/记忆/自动化 | `bots`\*、`bot_projects`、`bot_automations`、`bot_workflow_steps`、`bot_automation_dead_letters`、`bot_memories`、`bot_chat_bindings`、`bot_chat_requests`、`bot_observe_configs`、`bot_observe_messages`、`bot_connectors`、`bot_assets`、`bot_asset_versions`、`bot_audit_events`、`bot_memory_versions`、`bot_memory_upkeep_leases`、`bot_safety_controls`（\* `bots.main_workspace_id` 列按下文迁移后删除） |
| Bot 讨论组 | `bot_groups`、`bot_group_members`、`bot_group_messages`、`bot_group_audit_events` |
| Harness 全局库 | `harness_specs`（保留为全局工程标准库；`column_gate_specs` 已删除，见 §3.11） |

#### B. 迁移进 Session 域（40）

| 旧表 | 新表 / 处置 | 变更 |
|---|---|---|
| `workspaces` | **`sessions`**（新表，显式建表 + 回填） | 见 §3.2；`issue_id` 不再保留（转为 `project_id` / `goal_condition` / `parent_session_id`） |
| `bot_tasks` | 合并入 **`sessions`** | 不保留独立表；`task_type` → `kind`；`task_id` 映射到 `session_id` |
| `bot_runs` | `session_runs` | `task_id` → `session_id`（映射）；`bot_id` / `project_id` 改为可空 |
| `bot_task_messages` | `session_events` | `task_id` → `session_id`；`task_run_id` → `run_id`；`sender_role`: `main/task/system` → `parent/session/system` |
| `bot_task_dependencies` | `session_dependencies` | `task_id/depends_on_task_id` → `session_id/depends_on_session_id`（映射） |
| `bot_automation_runs` | 保留表名 | `task_id` → `session_id`（映射） |
| `bot_workflow_runs` | 保留表名 | `task_id` → `session_id`（映射） |
| `bot_workspace_provenance` | `session_provenance` | `workspace_id` → `session_id` |
| `worktrees` | `session_worktrees` | `workspace_id` → `session_id` |
| `workspace_local_runner` | `session_local_runner` | `workspace_id` → `session_id` |
| `comments` | `session_comments` | `workspace_id` → `session_id` |
| `workspace_env` | `session_env` | `workspace_id` → `session_id` |
| `agent_messages` | `session_messages` | `workspace_id` → `session_id` |
| `workspace_costs` | `session_costs` | `workspace_id` → `session_id` |
| `workspace_stats` | `session_stats` | `workspace_id` → `session_id` |
| `workspace_token_hourly` | `session_token_hourly` | `workspace_id` → `session_id` |
| `session_state` | `session_agent_state` | `workspace_id` → `session_id`；CLI 会话 ID 列 `session_id` → `agent_session_id`（消除歧义） |
| `workspace_tasks` | `session_agent_tasks` | `workspace_id` → `session_id` |
| `pinned_messages` | `session_pinned_messages` | `workspace_id` → `session_id` |
| `workspace_queue` | `session_queue` | `workspace_id` → `session_id` |
| `workspace_schedules` | `session_schedules` | `workspace_id` → `session_id` |
| `schedule_runs` | `session_schedule_runs` | `workspace_id` → `session_id` |
| `workspace_pins` | `session_pins` | `workspace_id` → `session_id` |
| `workspace_scene_layers` | `session_scene_layers` | `workspace_id` → `session_id` |
| `workspace_scene_projection` | `session_scene_projection` | `workspace_id` → `session_id` |
| `workspace_kbs` | `session_kbs` | `workspace_id` → `session_id` |
| `workspace_shares` | `session_shares` | `workspace_id` → `session_id` |
| `harness_checks` | 保留表名 | `workspace_id` → `session_id` |
| `blackboard_entries` | 保留表名 | `workspace_id` → `session_id` |
| `mcp_session_tokens` | 保留表名 | `workspace_id` → `session_id`（token 语义不变：会话级 MCP token） |
| `agent_permission_requests` | 保留表名 | `workspace_id` → `session_id` |
| `agent_permission_allowlist` | 保留表名 | `workspace_id` → `session_id` |
| `agent_ask_user_requests` | 保留表名 | `workspace_id` → `session_id` |
| `scene_asset_imports` | 保留表名 | `workspace_id` → `session_id` |
| `memories` | 保留表名 | 可空 `workspace_id` → `session_id`（`ON DELETE SET NULL`） |
| `saved_queries` | 保留表名 | 可空 `workspace_id` → `session_id` |
| `provider_rate_limit_events` | 保留表名 | 可空 `workspace_id` → `session_id` |
| `model_usage_hourly` | 保留表名 | `workspace_id` → `session_id`（非 FK；重建 UNIQUE 索引） |
| `function_call_audit` | 保留表名 | `workspace_id` → `session_id`（非 FK，默认 0） |
| `credential_usage_grants` | 保留表名 | `scope_type` 枚举值 `'workspace'` → `'session'`（CHECK 重建） |

> 注：`bots.main_workspace_id` 是 `bots` 表上的列变更（表本身 A 类），迁移后删除，
> 主对话通过 `sessions.kind='main' AND bot_id=?` + 部分唯一索引定位（见 §3.2）。

#### C. 删除（25）

| 子域 | 表 |
|---|---|
| Issue/看板 | `columns`、`issues`、`issue_exec_events`、`issue_checklists`、`issue_comments`、`issue_activities`、`issue_route_visits`、`issue_labels`、`issue_assignees`、`labels` |
| 列级 gate / Brief / Completion | `column_gate_specs`、`task_briefs`、`completion_settings`、`completion_profiles` |
| Intake | `intake_settings`、`intake_project_state`、`intake_rules`、`intake_policy_versions`、`intake_events`、`intake_decisions`、`intake_daily_usage` |
| 外部 Issue 同步 | `email_source_poll_state`、`github_source_poll_state`、`github_thread_bindings`、`github_reply_deliveries` |

删除顺序必须 **子表先于父表**（SQLite 关闭外键、PG 先删约束/列或 `CASCADE`），
见 §3.2 Step 5。

#### D. 灰色表（6）与推荐处置

| 表 | 现状 | 推荐处置 |
|---|---|---|
| `workspace_start_queue` | 按 owner 并发上限排队启动「issue → workspace」，仅 `orchestration_guard` 使用 | **删除**（Issue 域消失后队列无对象）；若仍需并发上限，Phase 2 在 `sessions` 创建/启动路径上重新实现（不保留旧表历史，队列是瞬时状态） |
| `project_blueprints` | 内容 JSON = `columns` + `scenes`（看板列 + 默认 scene 快照） | **重写**：保留「项目模板」概念但移除 `columns` 字段，只保留 `scenes`（及相关预设）；迁移时剥离 `content.columns` 并输出报告，无 columns 后的空模板可保留 |
| `default_project_blueprints` | 每 owner 默认项目模板指针 | **保留**（随 `project_blueprints` 重写，结构不变） |
| `external_user_identities` | 外部身份映射；除 `integration/provider.go` 注释外无运行时引用 | **删除**（历史包袱清理；无消费方） |
| `external_write_prefs` | 外部写开关；无运行时引用 | **删除**（同上） |
| `project_external_sources` | 外部 Issue tracker 绑定（GitHub repo / TAPD workspace / Jira）；同时被**通用集成链路**引用：`service/connection.go`、`capability_service.go`、`external_credential.go`、`handler_external_proxy.go`、`scene_projection_email.go` | **保留表结构、收敛语义**：Issue tracker 绑定入口（`ExternalSourcesPanel`、`external_source.go`、`/api/projects/:id/external-sources`、`list_external_sources`）与 Intake 绑定（`intake_source.go`、`email_source.go`、`webhook_source.go` 等）删除；表只保留「项目 ↔ 外部集成 provider 绑定」（connection/capability 仍读它）。若确认 connection/capability 也不需要，则在 Phase 3 一并删表并清理 5 个消费方（见 §1.4.2） |

### 1.2 现状关系（需要被收敛的两套模型）

```
Issue 域（删除）:
  project 1─N column 1─N issue 1─N (workspace.issue_id)
                                  └─ issue_checklists / issue_comments / issue_activities
                                     / issue_labels / issue_assignees / issue_exec_events
                                     / task_briefs / issue_route_visits / epics(parent_issue_id)
  completion_settings / completion_profiles（issue 级 autohost 策略）
  column_gate_specs（列出口 gate） / harness_specs（全局库）

Workspace 域（留下 → 迁移入 Session）:
  workspace 1─1 worktrees(repo) / workspace_env / session_state / workspace_stats ...
  workspace 1─N agent_messages / workspace_costs / workspace_queue / workspace_schedules
  workspace 1─N comments / pinned_messages / mcp_session_tokens ...
  workspace.status ∈ {created,running,needs_review,attention,completed,deleting}
  (paused 仅在 undo 白名单出现，无写入方)
  workspace.agent_status ∈ {idle,running}；workspace.session_status ∈ {idle,running}
  workspace.session_id = 底层 CLI 会话 ID（与 Session 实体同名冲突，迁移重命名 agent_session_id）

Bot 域：
  bot 1─1 main workspace（bots.main_workspace_id，issue_id IS NULL，无 repo）
  bot 1─N bot_tasks（workspace_id UNIQUE 可空；task_type agent|terminal；
                    status ∈ {queued,running,waiting_human,blocked,done,failed,cancelled,archived}）
  bot 1─N bot_runs（task_id 可空，project_id NOT NULL；status ∈ {queued,running,waiting_human,done,failed,cancelled}）
  bot_tasks 1─N bot_task_messages / bot_task_dependencies(task DAG)
  bot 1─N bot_projects（当前仅为候选/默认项目列表，不是硬 ACL）
  bot 1─N bot_groups（讨论组，独立于 Session，保持不变）
```

### 1.3 存量数据迁移风险与规则

| 风险 | 检测 | 迁移规则 |
|---|---|---|
| **一个 issue 多个 workspace** | `workspaces.issue_id` 非 UNIQUE（`idx_workspaces_issue` 非唯一）：`SELECT issue_id, COUNT(*) FROM workspaces WHERE issue_id IS NOT NULL GROUP BY issue_id HAVING COUNT(*)>1` | 每个 workspace 独立迁成一条 Session（不丢历史）；`min(workspace.id)` 为主 Session，继承 issue 的 `goal_condition`、`parent_issue_id`（映射到父 issue 主 Session）、issue 标题；其余 workspace 为同 `project_id` 的独立 Session，`goal_condition` 从 issue 复制，`parent_session_id=NULL`；报告 `multi_workspace_issues` 数量 |
| **`bot_tasks.workspace_id` 为空**（历史/测试/workspace 被删 `SET NULL`） | `SELECT COUNT(*) FROM bot_tasks WHERE workspace_id IS NULL OR workspace_id NOT IN (SELECT id FROM workspaces)` | 分配新 `session.id`（从 `MAX(workspaces.id)+1` 起，避免与保留的 workspace id 冲突），`path=''`；终态（done/failed/cancelled/archived）按原状态迁移；活跃态（queued/running/waiting_human/blocked）转 `attention` 并写 `metadata.migration_note='orphan_task_no_workspace'`；报告明细 |
| **孤立无 project 无 bot 的 workspace**（from-directory studio、项目已删后 `issue_id SET NULL` 的孤儿、bot main 之外的 issue-less workspace） | `issue_id IS NULL AND id NOT IN (bots.main_workspace_id) AND id NOT IN (bot_tasks.workspace_id)` | 新约束 `project_id IS NOT NULL OR bot_id IS NOT NULL` 无法容纳 → 默认**丢弃并写入报告**（按用户「无法迁移可丢弃」决定）；若用户选择保留（见 §6 Decision log Q1），备选方案 A：有未删除项目时挂到 owner 当前/默认项目；备选方案 B：owner 级「未归属」占位项目 |
| **Bot 主 workspace 识别** | `bots.main_workspace_id = workspaces.id`（列上 UNIQUE） | 命中者 `kind='main'`、`bot_id=bot.id`、`project_id=NULL`；若同一 workspace 同时被 `bot_tasks.workspace_id` 引用（代码禁止但历史脏数据可能存在），主对话优先，对应 bot_task 按「无 workspace 孤儿」规则另建 Session 并报告 |
| **`bot_tasks.id` 与 `workspaces.id` 映射** | 两套自增 ID 会碰撞 | 不保留旧 task_id → session_id 的运行时映射；迁移期建临时映射 `_session_mig_map(old_task_id → session_id)`：有 workspace 的任务取 `session_id = workspace_id`；孤儿任务取新分配 id。所有引用 `task_id` 的子表（runs/messages/deps/automation_runs/workflow_runs）在迁移中按映射改写 |
| **`bot_task_messages` / `bot_task_dependencies` / `bot_runs` 引用** | FK 到 `bot_tasks` | 复制到新表时按映射改写 `task_id`；`bot_task_dependencies` 两端都映射；映射后若出现自依赖/环（脏数据）→ 丢弃该边并报告 |
| **`bot_tasks.bot_id` 对应的 Bot 未绑定任务项目**（`bot_projects` 缺失） | `NOT EXISTS (bot_projects WHERE bot_id=t.bot_id AND project_id=p)` | 为保持「project_id+bot_id 时 Bot 必须绑定该项目」不变量：迁移自动补 `bot_projects(bot_id, project_id, role='member', is_default=0)`，报告 `backfilled_bot_projects` 数量（`idx_bot_projects_one_default` 部分唯一索引不受影响） |
| **删除中 / 已归档状态** | `workspaces.status='deleting'`、`is_archived=1` | `deleting`：视为已删除，不迁入（报告 count）；`is_archived=1` 或 bot_task `archived`：`status='archived'`、`archived_at` 取原 `archived_at`；旧 archive 已删除磁盘目录，`path` 按原值保留（可能为空），后续 restore 规则见 §3.3 |
| **状态冲突（bot_task 状态 vs workspace 状态不一致）** | 例如 task=done 但 ws=needs_review | 以 bot_task 状态为准（任务生命周期是权威）；workspace 原始状态写入 `metadata.migrated_workspace_status` 并在报告统计冲突数 |
| **`workspaces.is_temporary`** | `is_temporary=1` | 保留为 `sessions.is_temporary`（agentproxy 仍读取）；Phase 2 再评估是否折叠进 metadata |
| **`memories` 仍引用 workspace_id** | `memories.workspace_id REFERENCES workspaces(id)` | 值不变（workspace_id 即 session_id），列重命名 `session_id`；null 保持 null |
| **SQLite 外键开关是连接级** | `PRAGMA foreign_keys` 在连接池上不可靠 | 迁移在固定 `*sql.Conn` 上执行（沿用 `rebuildSQLiteTableDDL` 模式，见 `store/migrate.go:2854`） |
| **旧迁移代码在新 schema 上失败** | `open.go` / `migrate.go` 有大量 `ALTER TABLE issues/columns ...` 迁移 | 实现阶段必须同步删除/用 `tableExists` 守护所有 issue/column/bot_task 旧迁移，否则 fresh DB 启动即报错 |

**丢弃报告**：迁移结束写 `<data_dir>/migration-reports/session-unification-<UTC时间戳>.json`
（字段：`started_at`、`finished_at`、`driver`、各表 `before/after` 计数、`dropped` 分类计数与样例 id、
`multi_workspace_issues`、`orphan_tasks`、`orphan_workspaces_dropped`、`backfilled_bot_projects`、
`status_conflicts`、`broken_dependencies_dropped`），并打一条结构化 `slog.Info` 摘要。
PG 另在 `schema_migrations` 写 marker `session_unification_v1`（报告写到配置的数据目录）。

### 1.4 代码影响清单

> 规模基线：非测试 Go 文件中，`server/internal/{service,api,store,server,agentproxy,harness}`
> 有 **114 个文件**引用了 Issue/列/Intake/Completion/Brief/Epic 域；前端 `server/web/src`
> **191 / 749 个** ts/tsx 文件命中 issue/kanban/intake 关键词（其中纯 issue 命名 61 个，约 1.18 万行）；
> 移动端 18 个文件命中 issue。

#### 1.4.1 Store / SQL / 迁移

| 文件 / 区域 | 处置 | 说明 |
|---|---|---|
| `server/internal/store/schema.sql` + `schema_postgres.sql` | **重写** | 新增 `sessions` + `session_*` 表；删除 C 类 26 张表；B 类表/列改名；`bots` 删 `main_workspace_id`；新索引 |
| `server/internal/store/open.go` | **重写** | 删除/守护 `migrateIssueFields`、`addLifecycleStatusColumn`、`addColumnLifecycleMapping`、`addColumnsExtensionFields`、`migrateColumnsToNewDefaults`、`migrateLifecycleStatusValues`、`addTestColumnToExistingProjects`、`addIsTemporaryColumn` 等 issue 时代迁移；否则 fresh DB 无 `issues`/`columns` 表时启动失败 |
| `server/internal/store/migrate.go` | **重写（保留框架）** | 删除 issue/column/epic/intake/bot_task 旧迁移函数（如 `migrateAINativeBoard*`、`migrateIssueCheckpoints*`、`migrateIntakeCompletion`、`migrateBotTask*`、`migrateWorkspaceStartQueueIndexes` 等）；新增 `migrateSessionUnification`（§4）；保留 `EnsureMigration`/`schema_migrations` 机制 |
| `server/internal/store/owner_schema.go` | **重写** | `topLevelOwnedTables` 中 `workspaces` → `sessions`；`addOwnerModel` 对 `sessions` 的引用 |
| `server/internal/store/queries/*.sql`（104 个文件） | 混合 | **删除 23 个**：`issues/columns/labels/issue_*/column_gate_specs/completion/task_briefs/intake_*/external_issues/workspace_start_queue`；**重写**：`workspaces.sql`→`sessions.sql`、`workspaces_owner_filter.sql`→`sessions_owner_filter.sql`、`bots.sql`（拆出 bot_tasks/bot_runs 部分到 `sessions*`/`session_runs`）、`bot_task_messages.sql`→`session_events.sql`、`bot_task_dependencies.sql`→`session_dependencies.sql`、`agent_messages.sql`→`session_messages.sql`、`bot_automations.sql`、`imbot.sql`、`projects.sql`、`orchestration_guard.sql`（删除）、`credential_usage_grants.sql`、`token_hourly.sql`、`worktrees.sql`、`harness_specs.sql` 等引用 rename 的部分；`project_external_sources.sql` 保留但删除 Issue tracker/Intake 专用查询 |
| `server/internal/store/*.sql.go`（生成物） | 重新生成 | `make sqlc`（schema 指向新 `schema.sql`）；手写辅助 `bot_workflow.go` 同步；`models.go` 随 sqlc 去除 Issue/Column/Label 等结构体 |
| `server/internal/store/*_test.go` | 重写/删除 | 依赖 issues/workspaces/bot_tasks 的 schema/迁移测试同步更新 |

#### 1.4.2 `internal/service`（550 个文件中 63 个命中 Issue 域）

**删除（整体下线）**：
`kanban.go`、`label.go`、`issue_activity.go`、`issue_checklist.go`、`issue_comment.go`、
`issue_exec_event.go`、`epic_execution.go`、`completion.go`、`task_brief.go`、
`intake.go`、`intake_defaults.go`、`intake_delivery_health.go`、`intake_network.go`、
`intake_source.go`、`imbot_intake.go`、`github_reply.go`、`github_source.go`、`email_source.go`、
`email_parse.go`、`imap_verify.go`、`webhook_source.go`、`external_source.go`、
`external_credential.go`、`ai_native_advance.go`、`ai_native_board_prompt.go`、
`ai_native_review.go`、`gate_spec_executor.go`、`exit_gate.go`、
`orchestration_guard.go`、`orchestration_settings.go`、`plan_router.go`、`run.go`（issue 看板 move
调度）、`ops_loop.go`（看板列编排提示词）；以及 `internal/{intake,githubsource,webhooksource}` 整个包
（`internal/completion` 折叠进 session 服务后删除）。

**重写**：
- `workspace*.go`（`workspace.go`、`workspace_ops.go`、`workspace_cleanup.go`、`workspace_overview.go`、
  `workspace_pins.go`、`workspace_share.go`、`workspace_message.go`、`workspace_mcp.go`、
  `workspace_agent_target.go`）→ `session*.go`；核心实体与 API 全部改 `sessions`；
  所有 `GetProjectIDForWorkspace` 调用改为 `session.project_id`。
- `bot.go`、`bot_task_start.go`、`bot_task_stop.go`、`bot_task_manager.go`、`bot_task_dag.go`、
  `bot_task_messages.go`、`bot_main.go` → 读写 `sessions` / `session_runs` / `session_events` /
  `session_dependencies`；`bot_projects` 升为硬 ACL（§2.6）。
- `bot_automation*.go`、`bot_workflow*.go`、`bot_context*.go`、`bot_overview.go`、`bot_policy.go`、
  `bot_observability.go`、`bot_memory*.go`、`bot_workspace_provenance.go` → 引用
  `task_id/workspace_id` 改 `session_id`；overview/progress 的「按列/issue」统计改为「按 session 状态」；
  `bot_automation.go` 去掉对 `EventKanbanUpdate`/`EventIssueMoved`/`EventIssueLifecycleChanged` 的订阅。
- `agent.go`、`session_state.go`、`token_usage.go`、`model_usage.go`、`schedule_overview.go`、
  `floor_gate.go`（当前与列/issue 强绑定：保留 `projects.floor_command` 检查，重写为 session 级
  floor 校验，删除 `column_gate_specs` 部分）、`memory_orchestrator.go`（不再建 issue，直接建 Session）、
  `dispatch_service.go`（issue+workspace → session）、`project.go`（issue 统计 → session 统计）、
  `project_blueprint.go`（scenes-only）、`prompt_gen.go`（删 `SuggestColumnOpFields`）、
  `imbot_*.go`、`video_project.go`（`DispatchChange` 去掉 issue 分发）、`scene_matcher.go` /
  `scene_matcher_signals.go`（去掉看板 label/title 特征）、`checkpoint.go`（session-keyed）、
  `ask_user.go`（去 issue exec 投影）、`authz.go`（`CanAccessIssue` → `CanAccessSession`/项目 ACL）、
  `org.go`（成员移除不再清 `issue_assignees`）、`admin_user.go`、`agent_proxy_shim.go`、
  `mission_control.go`（intake/completion 指标面板删除或改写为 session 指标）、
  `server/handler_external_proxy.go`、`server/handler_integration_draft.go`（`GetProjectIDForWorkspace` 改直列）。
- `internal/completion/policy.go` → 折叠为 session 级 autohost 配置解析（§2.9）。

**保留（少量适配）**：
`harness.go`（保留全局 spec 与 pre_commit/gate-check，删列级关联与 `issue-conformance-ai` 默认 spec）、
`project_floor.go`（保留 `projects.floor_command` 配置）、`scene*.go`、`memory*.go`（`workspace_id`
列名改 `session_id`）、`kb*.go`、`data_source.go`、`permission*.go`、`ask_user.go`、`checkpoint.go`、
`review*.go`、`bot_group*.go`（BotGroup 不变）、`bot_asset*.go`、`bot_memory*.go`、`bot_safety.go`、
`bot_connector.go`、`bot_skill.go`、`bot_chat_binding.go`、`bot_observe*.go`、`bot_im_*.go`。

#### 1.4.3 `internal/api`（242 文件，27 个命中）

| 处置 | 文件 |
|---|---|
| 删除 | `kanban.go`、`issue.go`、`issue_checklist.go`、`issue_comment.go`、`issue_timeline.go`、`label.go`、`epic_execution.go`、`completion.go`、`task_brief.go`、`intake.go`、`intake_source.go`、`intake_webhook.go`、`integration_webhook.go`、`external_source.go`、`mission_control.go`、`project_blueprint.go`（重写为 scenes-only） |
| 重写 | `workspace.go`、`workspace_*.go` → `session*.go`；`bot.go`、`bot_task_mcp.go`、`bot_task_messages.go`、`bot_task_dag.go`、`bot_overview_mcp.go`；`agentproxy.go`；`project.go`（统计改 session）；`managed_task.go`、`managed_task_api.go`（改创建 Session）；`external_credential.go`、`prompt_gen.go`（删 `SuggestColumnOp`）、`response.go`（DTO 去 issue 字段）、`admin_settings.go`（去 orchestration guard 键）、`share_public.go`（去 IssueTitle）、`checkpoint.go`（kanban authz → session）；`server/server.go` 装配（删 Issue/Intake/Completion/Epic/Guard 服务构造与 wiring，约 40 处）、`event/types.go`、`notify/types.go`、`scheduler/scheduler.go`（去 GitHub/Email poll 注册）、`config/config.go`（去 IntakeConfig / orchestration.max_batch_issues）、`harness/*`（去 `TargetIssueConformance`/`issue-conformance-ai` 默认 spec 与 `IssueText` 输入）、`agentproxy/{goal_condition_suggest,column_op_suggest,oneshot,cli_probe,autohost,proxy}.go`、`internal/testing/*_fixtures.go` |
| 保留 | `bot_*.go`（资产/记忆/自动化/群组/连接器/技能/安全等）、`data_source.go`、`knowledge_base.go`、`harness.go`（去列级）、`project_floor.go`、`checkpoint.go`、`scene*.go`、`dashboard.go`、`repository.go`、`tasks` 相关 |

#### 1.4.4 `internal/server/router.go`

- 删除路由组：`/api/columns`、`/api/issues`、`/api/checklists`、`/api/issue-comments`、
  `/api/projects/:id/columns|issues|labels|intake/*|completion/*|external-sources|blueprints|cleanup-policy 旧逻辑`、
  `/api/intake/*`、`/api/integrations/{github/webhook,webhook,email,ci}` 公开回调、
  `/api/projects/:id/bot-tasks`（改 `/api/sessions?project_id=`）、`/api/bots/:id/tasks/*`、`/api/bots/:id/runs`；
  MCP 路由 `/mcp/projects/:id/issues*`、`/mcp/issues/*`、`/mcp/checklists/*`、
  `/mcp/projects/:id/completion/*`、`/mcp/projects/:id/intake/*`、`/mcp/decisions/*`、
  `/mcp/workspaces/:id/bot/task*`（改为 `/mcp/sessions/:id/...`）。
- 新增/统一：`/api/sessions` CRUD + `/:id/{messages,events,runs,dependencies,start,stop,retry,cancel-subtree,
  complete,mark-done,unmark-done,reopen,archive,restore,tree,repositories,env,queue,schedules,pin,
  permission-requests,ask-user-requests,goal-condition,suggest-goal-condition}`；
  项目会话列表 `/api/projects/:id/sessions`（按 Bot 分组由前端/接口 `group_by=bot` 完成）；
  Bot 主对话 `/api/bots/:id/main`（open/reset 保留）。
- 保留：auth、org、projects（去 issue stats）、repositories、worktrees、agents、quick-actions、
  env-*、models、scenes、dashboards、memories、harness specs、bot-*（非 task）、bot-groups、
  data-sources、knowledge-bases、integration-*、tools/credentials 等。

#### 1.4.5 `cmd/niuniu-mcp`（MCP 工具）

- **删除**：`abandon_issue`、`add_checklist_item`、`advance_issue`、`approve_review`、
  `batch_create_issues`、`batch_delete_issues`、`batch_move_issues`、`batch_update_issues`、
  `completion_list_profiles`、`completion_set_policy`、`completion_upsert_profile`、
  `delete_checklist_item`、`delete_issue`、`get_issue_detail`、`issue_get_brief`、
  `issue_set_completion_profile`、`list_issues`、`request_changes`、`update_checklist_item`、
  `update_issue`、`intake_*`（14 个：`intake_tools.go` 5 + `intake_source_tools.go` 7 + 相关）、
  `list_external_sources`（Issue tracker 绑定；若保留需重写为通用集成源）、`start_workspace`（issue 版）、
  `send_workspace_message`（重写为 `send_session_message`）。
- **重写**：`create_managed_task`、`get_project_summary`（issue 统计 → session）、`list_workspaces`→
  `list_sessions`、`local_*`、`checkpoint_*`、`harness_pre_commit_check`（后端 `api/harness.go:387-398`
  不再读 issue 文本）、`gate_run`/`gate_results`（保留 harness gate，去掉列级语义）、`worktree` 工具、
  `bot_task_*`（`bot_task_tools.go` 去掉 `issue_id` 参数；工具名可保留，参数/返回 `workspace_id/task_id`
  → `session_id`；调用路径改 `/mcp/sessions/:id/...`）、`bot_overview`/`bot_project_progress`
  （按 session 状态统计）。
- **保留**：`bot_task_message_tools.go`（5 个 `bot_task_*` 消息工具，无 issue 耦合，仅路径/字段改 session）、
  bot assets/memory/skill/connector/automation/group/im、integration 工具（`call_external_api` /
  `list_providers` / `get_provider_schema` / `verify_provider` / `publish_provider`）、
  `kb_search`/`ingest_directory`、`run_data_query`/dashboards、`memory_*`、`model_*`、
  `niuniu_permission_prompt`/`niuniu_ask_user_question`、`spill_*`、`read_document`/`read_image`。

#### 1.4.6 `web` 前端（`server/web/src`）

> **现状重要事实**：前端已**部分迁移**——`pages/project/settings-tab.tsx:25-29` 已移除 board/labels/
> intake/completion/imbot 分区并回落到 `basic`；`pages/projects/project-detail-page.tsx:12-22` 已移除项目看板
> （`?tab=kanban` 回落）。但**大量孤儿组件/页面仍留在代码库**（`KanbanBoard`、`IssueWorkspace`、
> `columns-editor-section` 等不再被路由挂载），Phase 4 主要是「删除孤儿 + 重写仍挂载的 workspace 面板/
> 侧栏/Bot 任务页」。
>
> 仍被挂载的 issue/旧域 Surface：`pages/workspaces/workspace-page.tsx` 的 `IssuePanel`
> （`pages/workspaces/panels/issue-panel.tsx`）、`workspace-sidebar-card/priority-card` 的
> `WorkspaceIssueTypeMarker`、`pages/project/settings-tab.tsx` 的 `ExternalSourcesPanel`；
> 设置页 `ProjectBlueprintsSettings`（含列编辑器）、`HarnessSettings`（含 `ProjectFloorOverview`）、
> `WorkspaceCleanupSettings`、`OrchestrationSettings`；`global-rail.tsx` 的 `/intake` 入口；
> `workspaces-overview.tsx` 的 `mission-control-panels` / `attention-issues-panel`。

| 处置 | 路径 |
|---|---|
| 删除页面/路由 | `pages/intake/*`、`pages/intake-secret.tsx`、路由 `/intake`、`/intake/sources/secret/$token` |
| 删除组件/孤儿 | `components/issue/*`（13 文件约 2.9k 行，`issue-goal-condition-panel` 重写为 session 版）、`components/shared/kanban/*`（15 文件约 3.9k 行）、`components/kanban/ExternalIssueBadge.tsx`、`components/intake/*`（8 文件 1.3k）、`components/projects/intake/*`（9 文件 2.8k）、`components/completion/*`（4 文件 537）、`components/projects/{ExternalSourcesPanel,AddSourceDialog}.tsx`、`hooks/useExternalSources.ts`、`components/dialogs/{delete-issue,create-column,delete-column,column-extension,column-gate-specs}-dialog.tsx`、`pages/project/{columns-editor-section,labels-section,default-scenes-section,save-as-template-dialog}.tsx`（后两个孤儿/迁移）、`components/workspaces/{mission-control-panels,attention-issues-panel}.tsx` + `lib/mission-control-api.ts`、`pages/settings/orchestration-settings.tsx`、`lib/{intake-api,completion-policy,issue-draft,kanban-columns,label-color,mission-control-api}.ts`、`lib/hooks/{use-columns,use-issues,use-bulk-issues,use-issue-checklists,use-issue-comments,use-issue-timeline}.ts` |
| 重写 | `pages/projects/project-detail-page.tsx`（→ Session 列表分组：按 Bot 名称 + 无 Bot 普通会话组）、`pages/project/settings-tab.tsx`、`pages/project/cleanup-policy-card.tsx`（状态选项改 Session 状态）、`pages/project/project-floor-card.tsx`、`components/dialogs/new-workspace-dialog.tsx`→`new-session-dialog.tsx`、`pages/workspaces/*`（`workspace-page.tsx` 去 IssuePanel；侧栏/卡片/树/overview/priority 改 Session 字段）、`pages/bots/{bot-main-page,bot-task-page,terminal-task-page}.tsx`、`components/bots/{bot-sidebar-section,bot-task-dag-panel,bot-task-messages-panel,create-bot-task-dialog,bot-task-*}.tsx`、`components/dialogs/{blueprint-editor-dialog,blueprint-detail-dialog}.tsx` + `pages/settings/project-blueprints-settings.tsx` + `lib/project-blueprint-api.ts`（scenes-only）、`pages/settings/harness-settings.tsx`（去 floor overview / 列级说明）、`components/layout/global-rail.tsx`（去 intake 导航）、`lib/notification-dispatcher.ts`（去 kanban/intake_health 失效）、`lib/api.ts`、`lib/hooks/*`（新增 `use-sessions`）、`types/api.ts`（`WorkspaceStatus` → `SessionStatus` 等）、`router.tsx`（`/workspaces/$id` → `/sessions/$id`，`/bots/$id/tasks/$taskId` → `/sessions/$taskId` 或嵌套 Bot 路由）、i18n 三套 locale（`en/zh-CN/zh-TW`：`issues.json`/`intake.json` 删除，`projects/settings/workspaces/bots` 修剪 + 新增 session 词条） |
| 保留（适配字段） | `components/projects/ProjectDataSourcesPanel.tsx`、`ProjectKnowledgeBasesPanel.tsx`、`ProjectImBotPanel.tsx`、`components/bots/bot-groups*`、memory/config/dashboard/data-sources/KB 等 |

#### 1.4.7 `mobile`（React Native / Expo）

- **删除**：`app/project/[id].tsx` 中的看板/Issue 视图（870 行，重写为分组 Session 列表）、
  `src/components/IssueCard.tsx`、`IssueDetailSheet.tsx`（937 行）、`CreateIssueSheet.tsx`、
  `src/api/__tests__/issueCrud.test.ts`；`ProjectCard`/`projectCardHelpers.ts` 中 issue 统计。
- **重写**：`app/workspace/[id].tsx`（1636 行，去掉 `workspace.issue_id` 分支与 `IssueDetailSheet`）、
  `app/(tabs)/workspaces/*`、`app/(tabs)/projects/*`、`src/api/types.ts`（`WorkspaceStatus` →
  `SessionStatus`，删除 `Issue/Column/IssueChecklist/IssueComment/IssueActivity/ExecutionPlanIssue`）、
  `src/api/*`（workspace → session）、`src/utils/{workspaceCardHelpers,groupWorkspaces,projectCardHelpers}.ts`、
  `CreateWorkspaceSheet.tsx` → `CreateSessionSheet.tsx`、`ProjectDrawer.tsx`。
- **保留**：聊天/SSE/通知/仓库/设置等（字段 `workspace_id` → `session_id`）。

#### 1.4.8 Docs

- 新增本文档；`docs/architecture/workspace-model.md` 在实现阶段标记 superseded / 重写为 session 模型。
- 删除/归档：`docs/operations/intake-sources-runbook.md`、`docs/operations/intake-completion-rollout.md`、
  `docs/superpowers/specs/2026-11-03/04/06-intake-*`、`docs/superpowers/plans/2026-11-06-intake-*`、
  `docs/superpowers/specs/2026-09-28-epic-unified-branch-design.md`（标注 superseded）。
- 重新生成：`docs/openapi.yaml`、`docs/swagger.{json,yaml}`、`docs/docs.go`（`make docs`）。
- 更新：`CLAUDE.md`（Workspace↔issue 1:1 规则、双 schema 规则）、`docs/architecture/README.md` 索引、
  `docs/scenes/skills/*` 中 `goal_condition`/issue 引用、`docs/images/board.png` 移除。

### 1.5 双 schema / 迁移基础设施事实（实现约束）

- 两份 schema 表集合一致（均 152）；`schema-diff` 只比较表/列（规范化类型、剥离 FK），**不比较索引与触发器**；
  已有一处漂移仅 PG 的 `idx_harness_checks_run`（顺带在实现阶段清理）。
- 启动顺序：`store.Open` → `ApplySchema(db)`（执行 schema.sql 或 schema_postgres.sql + `open.go` 的列迁移）
  → `migration.MigrateOwnerModel`/`store.Migrate(db *sql.DB)`（`migrate.go` 大函数顺序执行）。
- 无版本号只有 `schema_migrations(key, applied_at)`，`EnsureMigration(w, key, ddl)` 标记一次性迁移；
  `addColumnIfNotExists`/`dropColumnIfExists`/`columnExists` 支持双驱动；
  SQLite 重建表参考 `rebuildSQLiteTableDDL`（`migrate.go:2854`，固定 `*sql.Conn` + `PRAGMA foreign_keys=OFF`）。
- **关键坑**：对已有库，`ApplySchema` 先于 `Migrate` 执行。若 schema 文件里新表 `sessions` 与旧表 `workspaces`
  并存，`CREATE TABLE IF NOT EXISTS sessions` 会先建空表，之后不能用 `ALTER TABLE workspaces RENAME TO sessions`。
  因此迁移采用 **copy-based**（从旧表 `INSERT INTO` 新表，再 DROP 旧表），而不是重命名表（详见 §4）。
- PG 的外键大量使用 deferred `ALTER TABLE ... ADD CONSTRAINT`；downgrade 不存在，迁移前备份 DB 文件 / 快照。

---

## 2. 统一模型设计

### 2.1 实体关系

```
Owner (user | org)
 ├── Project 1─N Session(project_id)          ── 项目区展示（排除 kind=main）
 ├── Bot ── N BotProject ── Project
 │    ├── Session(kind=main, bot_id, project_id NULL)   唯一主对话（隐藏）
 │    ├── Session(kind=agent|terminal, bot_id, project_id 可空)
 │    │      ├── parent_session_id（展示/嵌套关系）
 │    │      ├── session_dependencies（DAG 调度边）
 │    │      ├── session_runs（执行记录：trigger/cost/tokens）
 │    │      ├── session_messages（底层 agent 对话 transcript）
 │    │      └── session_events（父子/系统结构化时间线）
 │    ├── BotMemory / BotAsset / BotSkill / BotConnector / BotAutomation
 │    └── BotGroup（多 Bot 协作，保持不变）
 └── Session(project_id, bot_id NULL)  ── 无 Bot 普通会话
```

### 2.2 `sessions` 表：新建而非复用/重命名 `workspaces`

**选择：新建干净表 `sessions`（schema 最终态），迁移一次性从 `workspaces` + `bot_tasks` 回填。**

理由：

1. 最终约束（`kind`、`status` 枚举、`project_id`/`bot_id` 至少一个非空、`kind=main` 约束、`DECIMAL`
   等）与旧 `workspaces` 不同；SQLite 改 CHECK 必须整表重建，PG 也需拆约束，**直接按最终 DDL 建新表再回填
   比反复 rebuild 更干净、两端一致**。
2. 迁移时 `ApplySchema` 先建空 `sessions`，copy-based 不受「旧表重命名撞名」影响。
3. `workspaces.id` 作为 `sessions.id` 保留（减少子表改写），而 `bot_tasks` 合并进同表；旧 `workspaces`
   的 `issue_id`、`harness` 时代空列、`session_id` 歧义列名全部自然消失。
4. 外键迁移成本可控：40 张 B 类表本来就要改列名/表名；保留 workspace id 后大部分子表**只是列改名，值不变**。

### 2.3 `sessions` 字段设计（显式列 vs JSON）

```sql
-- SQLite（schema.sql）；PG 版按双 schema 规则：BIGSERIAL PRIMARY KEY / BIGINT / TIMESTAMP，
-- JSON 仍用 TEXT（与本仓库现有双 schema 一致）
CREATE TABLE IF NOT EXISTS sessions (
    id                       INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type               TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id                 INTEGER NOT NULL DEFAULT 0,
    kind                     TEXT NOT NULL DEFAULT 'agent' CHECK (kind IN ('main','agent','terminal')),
    project_id               INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    bot_id                   INTEGER DEFAULT NULL REFERENCES bots(id) ON DELETE SET NULL,
    parent_session_id        INTEGER DEFAULT NULL REFERENCES sessions(id) ON DELETE SET NULL,
    title                    TEXT NOT NULL DEFAULT '',
    goal_condition           TEXT NOT NULL DEFAULT '',
    contract_json            TEXT NOT NULL DEFAULT '',   -- 结构化任务契约（原 bot_tasks.metadata.task_contract）
    status                   TEXT NOT NULL DEFAULT 'queued'
                             CHECK (status IN ('queued','running','needs_review','waiting_human',
                                               'attention','blocked','done','failed','cancelled','archived')),
    status_reason            TEXT NOT NULL DEFAULT '',
    source                   TEXT NOT NULL DEFAULT 'user' CHECK (source IN ('user','bot','automation','im')),
    source_ref               TEXT NOT NULL DEFAULT '',
    auto_start               INTEGER NOT NULL DEFAULT 0 CHECK (auto_start IN (0,1)),
    workspace_owned          INTEGER NOT NULL DEFAULT 0 CHECK (workspace_owned IN (0,1)),
    path                     TEXT NOT NULL DEFAULT '',
    is_temporary             INTEGER NOT NULL DEFAULT 0,
    is_studio                INTEGER NOT NULL DEFAULT 0,
    cli_type                 TEXT NOT NULL DEFAULT 'claude'
                             CHECK (cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu','dsh')),
    codex_sandbox_mode       TEXT NOT NULL DEFAULT 'danger-full-access'
                             CHECK (codex_sandbox_mode IN ('read-only','workspace-write','danger-full-access')),
    codex_approval_policy    TEXT NOT NULL DEFAULT 'never'
                             CHECK (codex_approval_policy IN ('untrusted','on-failure','on-request','never')),
    mcp_servers              TEXT NOT NULL DEFAULT '[]',
    strict_mcp_config        INTEGER NOT NULL DEFAULT 0,
    language                 TEXT NOT NULL DEFAULT '',
    env_provider_id          INTEGER DEFAULT NULL REFERENCES env_providers(id) ON DELETE SET NULL,
    env_provider_group       TEXT NOT NULL DEFAULT '',
    active_env_provider_name TEXT NOT NULL DEFAULT '',
    created_by               INTEGER DEFAULT NULL REFERENCES users(id) ON DELETE SET NULL,
    current_session_user_id  INTEGER DEFAULT NULL REFERENCES users(id) ON DELETE SET NULL,
    -- agentproxy 运行时状态（原 workspaces.agent_* / session_*，保持字段名不冲突）
    agent_pid                INTEGER DEFAULT NULL,
    agent_status             TEXT DEFAULT 'idle',          -- idle | running
    agent_session_id         TEXT DEFAULT NULL,            -- 原 workspaces.session_id（CLI resume id）
    agent_runtime_status     TEXT DEFAULT 'idle',          -- 原 workspaces.session_status（idle|running）
    metadata                 TEXT NOT NULL DEFAULT '{}',   -- 低频扩展：im_origin、dag_blocked_signal、migration_note...
    last_activity_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    archived_at              TIMESTAMP DEFAULT NULL,
    created_at               TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at               TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK (project_id IS NOT NULL OR bot_id IS NOT NULL),
    CHECK (kind <> 'main' OR (bot_id IS NOT NULL AND project_id IS NULL))
);
```

PG 版额外对齐：`BIGSERIAL PRIMARY KEY`、所有 id/FK `BIGINT`、时间列 `TIMESTAMP`（与现有 `workspaces`
一致；新表也可统一 `TIMESTAMPTZ`，需与 schema-diff 规范化兼容——建议沿用 `TIMESTAMP` 减少 diff 噪音）。

**索引 / 约束**（两端同构）：

```sql
CREATE INDEX IF NOT EXISTS idx_sessions_owner ON sessions(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_sessions_owner_status ON sessions(owner_type, owner_id, status);
CREATE INDEX IF NOT EXISTS idx_sessions_project_activity ON sessions(project_id, last_activity_at DESC);
CREATE INDEX IF NOT EXISTS idx_sessions_bot_activity ON sessions(bot_id, last_activity_at DESC);
CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_session_id);
CREATE INDEX IF NOT EXISTS idx_sessions_source ON sessions(source, source_ref);
-- 每个 Bot 唯一主对话（SQLite / PG 均支持 partial unique index）
CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_bot_main ON sessions(bot_id) WHERE kind = 'main';
-- path 非空时唯一（迁移前先审计重复值，重复则该索引降级为普通索引并报告）
-- CREATE UNIQUE INDEX IF NOT EXISTS uq_sessions_path ON sessions(path) WHERE path <> '';
```

**不变量（服务层强制 + 迁移后审计）**：

1. `project_id IS NOT NULL OR bot_id IS NOT NULL`（DB CHECK 强制）。
2. `kind='main'` ⇒ `bot_id NOT NULL AND project_id IS NULL`，且每个 Bot 恰好一条（partial unique）。
3. `project_id` 与 `bot_id` 同时非空 ⇒ 存在 `bot_projects(bot_id, project_id)`（创建/改绑时校验；
   迁移补录，见 §1.3）。
4. `project_id` / `bot_id` / `bot_projects` 二者的 `owner_type/owner_id` 必须一致。
5. `kind='agent'|'terminal'` 必须 `project_id` 非空 **或** `bot_id` 非空（即 CHECK 1）。

**显式列 vs JSON 的取舍**：

| 数据 | 归属 | 理由 |
|---|---|---|
| 归属/生命周期/权限 | 显式列：`owner_*`、`kind`、`project_id`、`bot_id`、`parent_session_id`、`status`、`source`、`source_ref`、`auto_start`、`archived_at` | 全部用于 WHERE / 排序 / 授权 / 索引 |
| 执行环境 | 显式列：`path`、`cli_type`、`codex_*`、`env_provider*`、`language`、`is_studio`、`is_temporary`、`mcp_servers`、`strict_mcp_config`、运行时 `agent_*` | 与 agentproxy/场景投影强绑定，沿用现有字段 |
| 目标/契约 | `goal_condition`（显式列，TEXT，热路径：autohost 判断、提示词渲染、UI 展示）；`contract_json`（显式 JSON 列：`{goal, context_refs, constraints, acceptance, artifacts}`） | `goal_condition` 在原 `issues` 上就是独立列，迁移直接落到同列；结构化契约整体存取、不被 SQL 过滤 |
| 其他 Bot 任务元数据 | `metadata` JSON：`im_origin`（IM 来源/回复策略/委派标记）、`dag_blocked_signal`、`prompt_template`、`migration_note`、archive 的 `previous_status` 等 | 低频、格式随集成方变化，避免为每种来源加列；约定 schema 并集中归一化（`NormalizeBotMetadata`） |
| autohost 策略（原 completion profiles） | `metadata.autohost`（`{enabled,max_rounds,token_budget,stop_on_decision,require_review}`，缺省回退 Bot settings/server 默认） | 原 `completion_settings/profiles` 是 issue 级；取消 profile 表后每会话一份策略，放 JSON 足够，不新增 5 个列 |

**工作目录 / worktree**：`sessions.path` 继续保存实际目录（沿用
`OwnerRef.WorkspacePath(dataDir, sessionID)` 生成的 `.../workspaces/<id>` 物理布局；**不移动已存在目录**，
新会话继续用同布局或后续统一为 `sessions/<id>`；路径以 DB 为准）。worktree 关系保留在
`session_worktrees`（1 会话 N 仓库）。`no_repo` 语义不变：`session_worktrees` 零行。

**归档**：`status='archived'` + `archived_at`（不再用独立 `is_archived` 布尔列，避免双源）。
Bot task archive 保留 path 可 restore；workspace 旧 archive 会清理目录并清空 path，因此
`archived` 的 restore 仅在 `path <> ''` 时允许，否则只能新建（与现有不可恢复语义一致）。
`kind='main'` 不可归档/不可删除（沿用现有 `ErrWorkspaceBotMainBoundary`）。

**ID 策略**：新 `sessions.id` 自增。迁移时 `workspaces.id` 原值作为 `sessions.id`（子表值不变），
孤儿 bot task 从 `MAX(workspaces.id)+1` 起分配。旧 `bot_task.id` 不再作为任何 API 标识（不兼容），
仅迁移期用于映射。

### 2.4 统一状态机

#### 2.4.1 现有状态全集与映射

**workspaces.status**（来源：`schema.sql:248` 默认 `created`，Go 常量散落在
`service/workspace.go`、`service/agent.go`、`service/workspace_ops.go`、`agentproxy/proxy.go`；
无 DB CHECK，前端类型 `server/web/src/types/api.ts:502`）：

| 旧值 | 含义/写入方 | → 新 `sessions.status` |
|---|---|---|
| `created` | `WorkspaceService.Create` 初始；`ReopenForMessage` | `queued` |
| `running` | `OnAgentEvent("running")` / 首次交互 | `running` |
| `needs_review` | `OnAgentEvent("done")`（SendLoop 退出） | `needs_review` |
| `attention` | `OnAgentEvent("attention"/"error")`、review 超时、floor gate 失败、ai_native | `attention` |
| `completed` | 唯一写点 `finalizeCompletion` | `done` |
| `deleting` | `BatchDelete` 异步删除中 | 不迁移（视为已删，报告） |
| `paused` | 仅 undo 白名单，无写入方 | `waiting_human`（保留语义，正常流程不会出现） |

**bot_tasks.status**（schema CHECK `schema.sql:2564`；Go 常量 `service/bot.go:28`）：

| 旧值 | 写入方（摘要） | → 新 `sessions.status` |
|---|---|---|
| `queued` | `CreateBotTask`；DAG 晋升；retry | `queued` |
| `running` | `StartBotTask`；主对话指令；IM；终端连接 | `running` |
| `waiting_human` | `AskMainFromTask`；终端断开；主对话 answer 前 | `waiting_human` |
| `blocked` | DAG 依赖未满足 | `blocked` |
| `done` | 任务结果/agent outcome 成功/自动化 | `done` |
| `failed` | 任务结果失败/agent error | `failed` |
| `cancelled` | `StopBotTask`/`CancelBotTaskSubtree` | `cancelled` |
| `archived` | `UpdateBotTask` archive | `archived` |

**bot_runs.status**（`queued/running/waiting_human/done/failed/cancelled`）保留为
`session_runs.status`（不做合并，run 是执行尝试而非会话生命周期）。

#### 2.4.2 规范状态集合（10 个）

```
queued         已创建、等待开始（含从未启动的 not-started 占位）
running        正在执行（agent 轮次 / 终端已连接）
needs_review   agent 完成一轮，等待人工查看/确认（原 workspace needs_review）
waiting_human  等待人工输入/审批/终端接入（原 bot waiting_human）
attention      需要人工介入：错误、超时升级、autohost 主动停下（原 workspace attention）
blocked        DAG 上游依赖未满足（原 bot blocked）
done           正常完成（原 workspace completed / bot done）
failed         执行失败终态（原 bot failed）
cancelled      被用户/父会话/自动化取消（原 bot cancelled）
archived       归档（原 bot archived / workspace is_archived）
```

说明：
- **保留 `attention` 与 `blocked` 两个独立状态**：`blocked` 专指 DAG 依赖（可自动解除→`queued`），
  `attention` 专指「需要人看一眼」（错误/预算耗尽/评审超时，不会自动解除，但可继续对话/重试）。
- **`needs_review` 与 `waiting_human` 区分**：前者是 agent 正常跑完一轮、等待 review；后者是运行中显式
  停下来等回答（ask_main/权限/终端重连）。终态：`done`、`failed`、`cancelled`、`archived`。
- 运行时字段 `agent_status` / `agent_runtime_status` 仍独立存在（idle/running），用于并发守卫与进程状态；
  `sessions.status` 是唯一业务状态源（`workspace_cleanup` 的 running 守卫改为直接看 `status='running'`，
  可选保留 `agent_status='running'` 冗余兜底）。

#### 2.4.3 状态转换表（服务层强制；DB 仅 CHECK 成员资格）

| From \ To | queued | running | needs_review | waiting_human | attention | blocked | done | failed | cancelled | archived |
|---|---|---|---|---|---|---|---|---|---|---|
| queued | – | ✔ start | – | – | – | ✔ deps 未满足 | ✔ 手动完成 | – | ✔ stop | ✔ archive |
| running | – | – | ✔ turn 完成 | ✔ ask_main / 终端断开 | ✔ error / 超时 / autohost 停 | – | ✔ finalize/结果成功 | ✔ 结果失败 | ✔ stop / cancel-subtree | ✔ archive |
| needs_review | – | ✔ 新消息 | – | – | ✔ 超时/错误 | – | ✔ mark-done | – | ✔ stop | ✔ archive |
| waiting_human | – | ✔ answer / 终端重连 / 新指令 | – | – | ✔ 超时/错误 | – | ✔ 手动完成（terminal） | – | ✔ stop | ✔ archive |
| attention | ✔ retry | ✔ 新消息 / resume | – | – | – | – | ✔ mark-done | ✔ 标记失败 | ✔ stop | ✔ archive |
| blocked | ✔ 依赖满足 | ✔ 依赖满足且可立即启动 | – | – | – | – | – | – | ✔ cancel | ✔ archive |
| done | – | ✔ reopen（新消息/父会话） | – | – | – | – | –（幂等） | – | – | ✔ archive |
| failed | ✔ retry | – | – | – | – | ✔ retry 且依赖未满足 | – | – | ✔ stop（幂等） | ✔ archive |
| cancelled | ✔ retry | – | – | – | – | ✔ retry 且依赖未满足 | – | – | –（幂等） | ✔ archive |
| archived | ✔ restore（仅 bot task 且 path<>''） | – | – | – | – | – | – | – | – | – |

说明：
- 条件写用 `UPDATE sessions SET status=? WHERE id=? AND status IN (...)`（沿用
  `UpdateWorkspaceStatusConditional` / `UpdateBotTaskStatusIfIn` 思路），并发安全。
- `done` 只能由 `finalizeCompletion` 单点写入（保留现有不变量测试思路），写入前仍走 floor gate
  （项目 `projects.floor_command` 保留，见 §3.11）。
- `attention` 超时升级：`needs_review` 超时（`workspaceReviewTimeout`）对 `kind='agent'` 仍升级到
  `attention`；**`kind='main'` 不升级**（主对话不产生告警噪音）。

#### 2.4.4 `kind` 特殊规则

| 规则 | `main`（Bot 主对话） | `terminal` | `agent` |
|---|---|---|---|
| 允许的 kind 专属状态 | `queued`（空闲就绪）、`running`、`needs_review`、`attention`；**不允许** `blocked/done/failed/cancelled/archived`（stop 回到 `queued`，reset 清 CLI 会话回 `queued`） | `queued`（未连接）、`running`（用户终端已连接）、`waiting_human`（断开等待重连）、`blocked`（若配置了 DAG 依赖）、`done/failed/cancelled/archived`；**不产生** `needs_review`/`attention` | 全状态集合 |
| `project_id` | 必须 NULL | 可空（可绑定项目或 owner 隔离 sandbox 目录，`no_repo`） | 通常必填（Bot agent 任务需要项目上下文） |
| `bot_id` | 必须非空且唯一 | 可空/可绑定 | 可空/可绑定 |
| DAG 调度与 auto_start | 不参与（唯一主对话不是 task） | 不参与 auto-start（仅可被手动启动/连接）；依赖仍可限制手动启动 | 参与；`auto_start=1` 且上游满足时由 reconciler 启动 |
| worktree / 仓库 | 禁止（无 repo，边界沿用 `ErrWorkspaceBotMainBoundary`） | 可绑定项目 worktree，或 no_repo sandbox | 可绑定项目 worktree / no_repo |
| agent 进程 | 允许 | 禁止启动 agent（`EnsureAgentAllowedOnWorkspace`） | 允许 |
| 归档/删除 | 禁止 | 允许 | 允许 |
| 项目区/任务列表可见性 | 永不出现 | 出现（在所属区） | 出现 |

#### 2.4.5 `needs_review` / `attention` 处理

- `needs_review` 仍承担「agent 一轮结束，可能需要人工 review」；前端状态徽标与通知逻辑保留，只是
  枚举统一进 `sessions.status`。
- `attention` 的三种来源保留：
  1. agent 错误（`OnAgentEvent("error")`）→ `attention`，队列消息回滚；
  2. autohost 主动停（预算/轮数/需人工决策，`OnAgentEvent("attention")`）→ `attention`，不回滚队列；
  3. `needs_review` 超时（review timer）→ `attention`（仅 `kind='agent'`）。
- 原 issue 的 `exec_status`（idle/running/done/failed/paused/reviewing/gate_checking/gate_blocked/
  waiting_input/abandoned）与 `lifecycle_status`（created/spec/spec-review/plan/plan-review/implement/
  implement-review/test/completed）**整体废弃**：它们只服务于看板列，没有保留映射；看板语义由
  `sessions.status` + `project_cleanup` 分类承接（§3.9）。历史统计报告记录丢弃。
- floor gate：`projects.floor_command/floor_timeout_sec` 保留；`RequestWorkspaceCompletion →
  finalizeCompletion` 改为按 Session 执行（不再回写 issue lifecycle / exec_status）。

#### 2.4.6 DAG blocked 与 `on_failure` 语义

迁移到 `session_dependencies (session_id, depends_on_session_id, on_failure, created_by, created_at,
UNIQUE(session_id, depends_on_session_id), CHECK(session_id <> depends_on_session_id))`，语义保持：

- 上游 `status='done'` → 满足。
- 上游 `failed` / `cancelled`：边 `on_failure='continue'` → 视为满足；否则阻塞（原因
  `upstream_failed` / `upstream_cancelled`）。
- 上游 `archived` → 永远阻塞（`upstream_archived`）。
- 上游处于 `queued/running/needs_review/waiting_human/attention/blocked` → 仍等待
  （**注意**：新增的 `needs_review/attention` 均视为未完成，需人工处理或标记 done 才会解锁下游）。
- `queued` 且依赖未满足 → `blocked`；`blocked` 且依赖满足 → `queued`（随后若 `auto_start=1`
  且 Bot active、kill switch off、并发未超限则启动）。
- 并发限制：保留「每 Bot 4 / 每 Owner 16」默认（可配），计数条件改为
  `sessions WHERE bot_id=? AND status IN ('running','waiting_human')`（原 bot_tasks 同条件）。
- 重试：仅 `failed`/`cancelled`（以及新模型下 `attention` 的人工重试）→ `queued` 或 `blocked`。
- 取消子树：沿 `session_dependencies` 向下游 BFS，取消所有非终态会话并 stop 运行中的 agent/run
  （幂等，已完成/失败/取消/归档节点不动）。
- 依赖校验：同 owner、同 Bot（若两者都有 bot_id 则必须同一 Bot）、禁止自依赖、禁止环。

### 2.5 消息 / 事件 / 运行模型

**现状**：
- `agent_messages`（`workspace_id` 维度）：底层 CLI 对话 transcript（user/assistant/tool_use/
  tool_result/thinking/system/done/error，id TEXT PK，SSE 流式持久化），SPA 聊天面板读取。
- `bot_task_messages`（`task_id` 维度）：任务控制面语义时间线（instruction/answer/progress/
  question/result/status，sender main/task/system），同时投递文本进目标 workspace 的 transcript。
- `bot_runs`：一次触发的执行记录（trigger_type/ref、status、started/finished、input/output summary、
  cost/tokens、asset_version_digest、trace_id）。
- `workspace_queue`：待发送消息队列；`worktrees`：仓库 worktree 绑定。

**建议：保留「transcript」与「结构化事件」两层，不合并为单表**。理由：transcript 高写入/高频流式
事件且有序按 `created_at` 渲染，事件用于跨会话协作/状态机/幂等投递（idempotency_key、已读/投递状态）。
硬合并会让每次流式事件都与控制面字段耦合，且破坏现有 agentproxy 路径的最小改动目标。

| 职责 | 新表 | 关键字段 / 说明 |
|---|---|---|
| 会话聊天 transcript | `session_messages`（原 `agent_messages`） | `id TEXT PK`、`session_id` FK CASCADE、`role`、`content`、`message_id`、`event_type`、`tool_name`、`tool_input`、`tool_use_id`、`is_error`、`cost_usd`、`num_turns`、`duration_ms`、`input_tokens`、`output_tokens`、`attachments`、`author_user_id`、`created_at`；索引 `(session_id, created_at)`；删除遗留 `harness_run_id`/`workspace_agent_id` 死列（或保留 `workspace_agent_id` → `agent_id` 如仍有用） |
| 结构化事件时间线 | `session_events`（原 `bot_task_messages`） | `session_id` FK CASCADE、`run_id` FK `session_runs(id)` SET NULL、`kind` (`instruction/progress/question/answer/result/status`)、`sender_role` (`parent/session/system`)、`content`、`payload` JSON、`message_id`、`thread_id`、`parent_message_id`、`idempotency_key`（`UNIQUE(session_id, idempotency_key) WHERE <> ''`）、`delivered_at/read_at`、`created_at`；`bot_id` 可空 |
| 执行 run | `session_runs`（原 `bot_runs`） | `session_id` SET NULL（映射）、`bot_id` 可空、`project_id` 可空（从 session 继承；main 无项目）、`trigger_type` (`manual/message/bot/automation/im/webhook`)、`trigger_ref`、`status` (`queued/running/waiting_human/done/failed/cancelled`)、`started_at/finished_at`、`input_summary/output_summary/error`、`cost_usd`、tokens、`asset_version_digest`、`trace_id`、`created_at/updated_at` |
| 消息队列 | `session_queue`（原 `workspace_queue`） | `session_id`、`content`、`position`、`source`、`attachments` |
| 运行状态快照 | `session_agent_state`（原 `session_state`） | `session_id`、`agent_session_id`（CLI 会话 id）、`repo_states`、`last_user_msg`、`last_context_tokens`、`snapshot_at`、`UNIQUE(session_id, agent_session_id)` |
| worktree | `session_worktrees`（原 `worktrees`） | `session_id`、`repository_id`、`worktree_path UNIQUE`、`branch`、`base_branch` |
| 成本/统计 | `session_costs` / `session_stats` / `session_token_hourly` | 仅 `workspace_id` → `session_id` |

**API 返回结构（新，不做旧兼容）**：

```jsonc
// GET /api/sessions/:id
{
  "id": 123, "kind": "agent", "title": "...",
  "project_id": 7, "bot_id": 3, "parent_session_id": null,
  "status": "needs_review", "status_reason": "",
  "source": "bot", "source_ref": "workspace:9",
  "goal_condition": "...", "contract": { "goal": "...", "acceptance": ["..."] },
  "workspace_owned": 1, "auto_start": 1,
  "path": "...", "cli_type": "claude", "repository_worktrees": [...],
  "runtime": { "agent_status": "idle", "agent_session_id": "...", "runtime_status": "idle" },
  "metadata": {...}, "last_activity_at": "...", "archived_at": null,
  "created_at": "...", "updated_at": "..."
}

// GET /api/sessions/:id/messages?before=...   → { "messages": [ {id, role, event_type, content, ...} ] }
// GET /api/sessions/:id/events?since_id=...   → { "events": [ {id, kind, sender_role, content, payload, ...} ] }
// GET /api/sessions/:id/runs                  → { "runs": [ {id, trigger_type, status, cost_usd, ...} ] }
// GET /api/projects/:id/sessions              → { "groups": [
//     { "bot_id": 3, "bot_name": "Bot A", "sessions": [...] },
//     { "bot_id": null, "bot_name": null, "sessions": [...] }   // 无 Bot 普通会话一组
// ] }
```

### 2.6 权限规则

**身份解析**：REST 请求 → `(user, owner)` + `authz`；MCP 请求 → 由 MCP token 解析
`mcp_workspace_id` → 对应 `session_id`（`mcp_session_tokens.session_id`），**绝不信任调用方传入的
owner/session 身份**（沿用现有 `ResolveBotForWorkspace`/任务侧消息从 token 推身份的做法）。

**项目资源访问判定（数据源、KB、仓库、项目记忆、项目上下文等）**：

```text
canAccessProject(authzCtx, session, projectID):
  require owner(session) == owner(project)
  switch session.kind:
    "main":
      return projectID == currentProjectContext(session) && botProjectLinked(session.bot_id, projectID)
    "agent" | "terminal":
      if session.project_id != projectID: return false
      if session.bot_id != NULL && !botProjectLinked(session.bot_id, projectID): return false
      return true
```

- `botProjectLinked(botID, projectID)`：`bot_projects` 中存在 `(bot_id, project_id)`，或
  `bots.default_project_id == projectID`（当前 `botHasProject` 口径，保留兼容；default 项目通常也在
  `bot_projects`）。
- `currentProjectContext(mainSession)` 解析顺序（服务端确定性）：
  1. 本次请求显式携带且为 Bot 已绑定的 `project_id`；
  2. 当前 IM 绑定的 `bot_chat_bindings.default_project_id`；
  3. `bots.default_project_id`；
  4. 无则「无项目上下文」→ 任何项目资源拒绝（主对话可以做问答/管理任务/记忆，但不能读项目数据）。
- **主对话不能直接改项目代码**：即使是当前项目上下文，主对话禁止挂 repo/worktree、禁止启动项目
  agent run；项目工作必须通过 `bot_task_create` 创建 `kind='agent'` 的 Session（继承 `project_id`）。
- **普通会话**（bot_id NULL）：只能访问 `session.project_id` 对应的项目资源，不能访问其他项目。
- **Bot 项目任务**：`session.project_id` 必须等于目标项目且在 `bot_projects` 中；**变化点**：当前实现
  `CreateBotTask`/`ResolveProject` 对显式 `project_id` 并不校验 `bot_projects`（仅是候选/默认列表），
  新模型将其升级为**硬 ACL**（创建/改绑/启动/工具调用都校验）。
- **Owner/Org 隔离**：所有 session 查询 `WHERE owner_type=? AND owner_id=?`；`sessions.project_id` /
  `sessions.bot_id` / `bot_projects` 必须同 owner；跨 owner 引用在服务层拒绝；迁移后审计 SQL 校验。
- **主对话权限默认安全缺口（实施注意）**：`service/bot_main.go:81-92` 的默认 permission mode 是
  `bypassPermissions`，与注释「approval-based permissions」不符。新模型建议主对话默认改为需审批模式
  （或至少非 bypass），Owner 可显式覆盖；列入 Phase 2 验收。

**项目区展示与可见性**：

| 视图/列表 | 过滤条件 | 分组/排序 |
|---|---|---|
| 项目区 | `project_id = P AND kind IN ('agent','terminal') AND status <> 'archived'`（归档列表单列） | 按 `bot_id` 分组：`bot_id` 非空 → Bot 名称分组；`bot_id IS NULL` → 「普通会话」一组；组内按 `last_activity_at DESC` |
| Bot 区任务列表 | `bot_id = B AND kind IN ('agent','terminal')`（含项目任务与无项目任务；无项目任务**只**出现在这里） | `last_activity_at DESC`；支持 DAG/parent 展示 |
| Bot 主对话 | `kind='main' AND bot_id = B` 固定入口 | 不出现在任务列表/项目区/全局会话列表 |
| 全局会话侧栏 | 排除 `kind='main'`；按项目区/Bot 区/无 Bot 分组展示（与现侧栏结构对齐） | — |
| 归档列表 | `status='archived'`（项目/Owner 维度） | `archived_at DESC` |

**Bot 解绑项目后的历史会话**（推荐语义，见 §6 Decision log Q3）：
- 解绑（删除 `bot_projects` 行）**不删除、不修改**历史 Session 的 `project_id/bot_id`；
- 项目区仍按 Bot 名称分组展示（标记「已解绑/历史」，只读：不可启动新 run、不可派发新任务）；
- 该 Bot 不能再为该项目新建 Session/任务，主对话的 `currentProjectContext` 不再解析到该项目；
- 若允许重新绑定，历史会话自动恢复可写；
- 新不变量校验只作用于「新建/改绑/启动」，不因解绑而回写历史数据（DB 不建跨表触发器）。

### 2.7 DAG / 父子关系

- `parent_session_id`：展示/嵌套/结果回传的父子关系（原 `bot_tasks.parent_task_id` 与
  `issues.parent_issue_id`）。不参与调度；一个会话至多一个父会话；删除父会话时 `ON DELETE SET NULL`
  （或服务层清理）。
- `session_dependencies`：独立调度 DAG 边（原 `bot_task_dependencies`），可多对多；`on_failure`
  `block|continue` 语义见 §2.4.6。
- DAG 调度循环沿用：`StartTaskAutomation` 每 5s reconcile（可保持）+ 事件驱动（agent 结束/结果上报/
  停止/手动改状态后立即 reconcile 依赖方）；`ReconcileBotTaskDAG` → 按 Bot + owner 的并发上限启动。
- 终止/重试/取消子树：保留 `StopSession`（`cancelled` + 取消活动 run + 停止 agent）、
  `RetrySession`（仅 failed/cancelled/attention → queued/blocked）、`CancelSessionSubtree`（BFS 下游）。
- 自动化/工作流 `bot_automation_runs.session_id` / `bot_workflow_runs.session_id` 改为可空映射字段。

### 2.8 Project cleanup policy 按 Session 状态判定

保留 `projects.cleanup_enabled / cleanup_inactive_days / cleanup_statuses`（配置不变，UI 文案改为
Session 状态），`workspace_cleanup.go` 重写为 `session_cleanup.go`：

| 分类（`cleanup_statuses` 值） | 新判定规则 |
|---|---|
| `completed` | `sessions.status = 'done'` |
| `not_started` | `sessions.status = 'queued'` 且从未启动：`NOT EXISTS (session_runs)` 且 `NOT EXISTS (session_messages)` 且 `status_reason = ''`（可选：`last_activity_at <= created_at + 同刻`） |
| 排除（永不自动清理） | `kind='main'`（主对话）；`status='archived'`（已归档）；`status IN ('running','needs_review','waiting_human','attention','blocked','failed','cancelled')`；`is_temporary=1`（沿用全局过期豁免？原 query 未排除 temp，仅全局过期排除 — 按原样保留：per-project 不豁免 temp，但 cleanup 前仍检查 `agent_status/session_status` running 守卫）；`bot_id IS NOT NULL`（Bot 任务历史——推荐排除，见 §6 Q3）；`path=''`（无目录可删） |
| 额外安全网 | 保留「有未提交 git 改动则跳过」`CheckWorkspaceChanges`；时间窗口沿用 `COALESCE(session_stats.last_activity_at, sessions.updated_at)` |

删除动作变为：teardown 会话目录/worktree + 删除 `sessions` 行（无 Issue 需要再删）。
全局过期窗口 `server_settings['workspace.expire_days']`（按 owner 无活动时间删会话）保留逻辑，
但排除 `kind='main'`、`status='archived'`、`deleting`（不再存在该状态）、bot 会话（推荐）。

`ProjectCleanupPolicyCard`：仅状态选项标签/说明按新分类改写（completed = 已完成会话 done；
not_started = 未开始会话 queued），API 结构 `{enabled,inactive_days,statuses}` 不变。

### 2.9 `goal_condition` 的消费方与迁移

**现状消费方**（全部核对）：

| 消费方 | 位置 | 新模型中的去向 |
|---|---|---|
| autohost 判定（核心） | `agentproxy/autohost.go:493,713,764-771` 读 `issues.goal_condition`，拼 continue/recover prompt 与 `[AUTOHOST_DONE]` 哨兵 | 改读 `sessions.goal_condition`（仅 `session.ID`，去掉 issue 查询） |
| 提示词渲染 | `service/ai_native_board_prompt.go:284-366`（issue 看板提示词）；`agentproxy/autohost.go` | 看板提示词删除；新建 session 启动提示词（原 `bot_task_start.go` + `RenderBotTaskContract`）合并渲染 `goal_condition` + `contract_json` |
| 写入/推断 | `ai_native_advance.go`（推断/落库/审计）、`epic_execution.go`（epic 目标）、`dispatch_service.go`（默认=description）、`task_brief.go`、`api/intake.go`（suggest-goal-condition）、`api/managed_task_api.go`（attach/set goal） | 删除 ai_native/epic/dispatch/task_brief/intake；`managed_task` 改为创建/更新 Session 时写 `sessions.goal_condition`；`agentproxy.SuggestGoalCondition` 保留，对外改为 `POST /api/sessions/:id/suggest-goal-condition`（创建会话向导可选调用） |
| 前端 | `components/issue/issue-goal-condition-panel.tsx`、`KanbanIssueDetailPanel`、`pages/workspaces/panels/issue-panel.tsx`、`autohost-settings-dialog.tsx` | 重写为 Session 头的 goal 面板 / autohost 配置卡（显示/编辑 `goal_condition`） |
| MCP | `update_issue` 的 goal 参数；`create_managed_task` 的 `goal_condition` | `update_issue` 删除；`create_managed_task` / `bot_task_create` 写 `sessions.goal_condition` |
| completion 策略（autohost 轮数/预算/开关） | `internal/completion/policy.go` 读 `completion_settings/profiles`（issue 级）；`autohostEffectivePolicy` | 删除 `completion_settings/profiles` 表与 profile 解析；改为 `metadata.autohost`（会话级，缺省回退 Bot settings / 服务端默认）；`agentproxy` 注入 session-scoped resolver |
| Task Brief | `task_briefs` 表；`intake/brief.go` | 表删除；brief 的 `goal` → `sessions.goal_condition`；`acceptance/scope_in/scope_out/delivery` → `sessions.contract_json`（若该会话来自 intake 则随 intake 一起不迁，报表记录） |

**结论**：`goal_condition` 保留为 **会话级一等字段**（TEXT 列），用途明确为「autohost 自判完成条件 +
执行提示词目标」；删除 gate/看板后它依然有真实消费方（agentproxy autohost 是核心消费方），
并成为新模型里替代 `issues.goal_condition` 的唯一目标字段。结构化验收/约束放在 `contract_json`
（`goal/context_refs/constraints/acceptance/artifacts`），不重复。

### 2.10 BotGroup 在统一模型中的位置

`bot_groups`、`bot_group_members`、`bot_group_messages`、`bot_group_audit_events` **保持不变**；
讨论组是 Owner 级的多 Bot 协作实体，不属于任何 Session，也不随 Session 迁移变化。仅需同步：

- 群消息触发的 Bot 任务创建（如 `bot_group_comm.go` 调用 create task 的路径）改创建 Session；
- `bot_group_messages` / `bot_group_audit_events` 不涉及 workspace_id。

### 2.11 API / MCP / 前端命名（不兼容策略）

既然不做运行时兼容：**资源统一叫 `session`，ID 统一 `session_id`**。

| 旧 | 新 |
|---|---|
| `/api/workspaces/*` | `/api/sessions/*` |
| `/api/bots/:id/tasks/*`、`/:taskId` | `/api/sessions?bot_id=:id` + `/api/sessions/:id/*`（Bot 嵌套路由可保留薄封装 `/api/bots/:id/sessions` 仅作列表） |
| `/api/bots/:id/runs`、`/tasks/:taskId/runs` | `/api/sessions/:id/runs`（`/api/bots/:id/runs` 保留列表） |
| `/api/issues/*`、`/api/columns/*`、`/api/checklists/*`、`/api/issue-comments/*`、`/api/intake/*`、`/api/projects/:id/{columns,issues,labels,intake,completion,external-sources}` | **删除** |
| `/mcp/workspaces/:id/...` | `/mcp/sessions/:id/...` |
| MCP 工具参数 `workspace_id` / `task_id` | `session_id` |
| 字段 `workspace_id` / `task_id` / `workspace_owned` | `session_id` / `parent_session_id` / `workspace_owned` |
| 前端路由 `/workspaces/$id`、`/bots/$id/tasks/$taskId` | `/sessions/$id`（Bot 任务可 `/bots/$id/sessions/$id`）；`/intake` 删除 |
| 状态类型 `WorkspaceStatus` / `BotTaskStatus` | `SessionStatus`（10 值） |

---

## 3. 一次性迁移与清理方案（SQLite + PostgreSQL）

### 3.1 总体原则

- 单一入口：`store/migrate.go` 新增 `migrateSessionUnification(db)`，门槛 marker
  `session_unification_v1`（`schema_migrations`）；已有 marker 直接返回（幂等）。
- 触发条件：`tableExists("workspaces")`（旧 schema 特征）。fresh DB 的新 schema 没有
  `workspaces` / `bot_tasks` / `issues` 表，直接跳过，不写任何旧数据逻辑。
- **copy-based**：`ApplySchema` 先按新 schema 建好所有新表（空），迁移在事务里从旧表
  `INSERT ... SELECT` 到新表，再重建/重命名子表列、最后 DROP 旧表。
- **双驱动**：每步 SQL 使用 `store.DB` wrapper（`?` 占位符、`INSERT OR IGNORE` 自动改写）；
  差异点（PRAGMA / BIGINT / 序列）显式分支。
- **事务与 FK**：
  - PostgreSQL：整个迁移在单个事务内（DDL 可回滚），结束后 `setval` 序列。
  - SQLite：按 `rebuildSQLiteTableDDL` 模式，取单个 `*sql.Conn`，`PRAGMA foreign_keys = OFF`，
    `BEGIN IMMEDIATE`，所有复制/重建/DROP 后执行 `PRAGMA foreign_key_check`，为空才 `COMMIT`，
    最后恢复 `PRAGMA foreign_keys = ON`；失败回滚且不写 marker。
- **备份与不可逆**：迁移前把 SQLite 文件复制为 `<db>.pre-session-unification.bak`（或提示运维备份）；
  PG 依赖事务 + 运维快照；不提供 down migration，回滚 = 恢复备份。
- 迁移完成后写报告（§1.3）与 marker；日志打印摘要。

### 3.2 迁移顺序（步骤与 SQL 逻辑）

> 下面 SQL 为逻辑说明（`<map>` 代表临时映射表 `_session_mig_map(old_task_id, session_id)`）。

**Step 0 — 预检与计数**：统计旧库各表行数写入报告；确认 `sessions` 为空（若已有数据且 marker 未写 →
冲突，中止并报错，避免覆盖）。

**Step 1 — 建任务映射**

```sql
-- 有 workspace 的 bot_task：session_id = workspace_id
CREATE TEMP TABLE _session_mig_map AS
  SELECT id AS old_task_id, workspace_id AS session_id
  FROM bot_tasks WHERE workspace_id IS NOT NULL;
-- 孤儿 bot_task（workspace 为空或悬空）：分配 MAX(workspaces.id)+1 起的新 id
-- 实现上用 Go 逐行分配（或 row_number() 窗口），并记录到 _session_mig_map
```

**Step 2 — 回填 `sessions`（3 个来源，按优先级避免重复）**

(a) Bot 主对话（`bots.main_workspace_id`）：

```sql
INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, bot_id, title, status,
                      source, path, cli_type, codex_sandbox_mode, codex_approval_policy,
                      mcp_servers, strict_mcp_config, language, env_provider_id, env_provider_group,
                      active_env_provider_name, is_studio, is_temporary, created_by,
                      agent_pid, agent_status, agent_session_id, agent_runtime_status,
                      last_activity_at, archived_at, created_at, updated_at, metadata)
SELECT w.id, w.owner_type, w.owner_id, 'main', NULL, b.id, w.name,
       CASE WHEN w.is_archived = 1 THEN 'archived'
            WHEN w.status = 'running' THEN 'running'
            WHEN w.status = 'needs_review' THEN 'needs_review'
            WHEN w.status = 'attention' THEN 'attention'
            ELSE 'queued' END,
       'user', w.path, w.cli_type, ..., w.created_by,
       w.agent_pid, w.agent_status, w.session_id, w.session_status,
       w.updated_at, w.archived_at, w.created_at, w.updated_at, '{}'
FROM workspaces w JOIN bots b ON b.main_workspace_id = w.id
WHERE w.is_archived = 0 OR w.status <> 'deleting';
```

(b) 来自 `bot_tasks` 的会话（非主对话）：

- `kind = task.task_type`（`agent`→`agent`, `terminal`→`terminal`）；
- `project_id = COALESCE(task.project_id, issue→column→project)`（task 无 project 但从 issue 可解析则取）；
- `bot_id = task.bot_id`；
- `title = COALESCE(NULLIF(task.title,''), w.name)`；
- `status` 映射：按 §2.4.1 的 bot_task 状态表；`w.is_archived=1` 或 task=`archived` → `archived`；
  task 状态优先于 workspace 状态（冲突写 `metadata.migrated_workspace_status`）；
- `source/source_ref/auto_start/workspace_owned/parent_session_id`（`parent_task_id` 经映射）、
  `last_activity_at/archived_at/created_at/updated_at`；
- `contract_json` = `json_extract(task.metadata, '$.task_contract')`（去掉该 key 后写 `metadata`）；
- `goal_condition` = `COALESCE(NULLIF(issue.goal_condition,''), json_extract(task.metadata,'$.task_contract.goal'), '')`；
- `path/cli_type/.../agent_*` 从 `workspaces` 取（孤儿 task 用默认值 + `path=''`，
  活跃态转 `attention` + `metadata.migration_note`）。

(c) 其余普通 workspace（非 main、未被任何 bot_task 引用，且 `issue_id` 可解析到 project）：

- `kind='agent'`、`bot_id=NULL`、`project_id = c.project_id`、`title = COALESCE(NULLIF(w.name,''), i.title)`；
- 若同一 issue 有多个 workspace：仅 `MIN(w.id)` 继承 `goal_condition` 与 `parent_issue_id` 映射；
  其余复制 goal，`parent_session_id=NULL`；
- `goal_condition = i.goal_condition`；`status` 按 workspace 状态表；
- `created_by = COALESCE(w.created_by, ...)`；`source='user'`。

(d) 丢弃：无 project 无 bot 的孤立 workspace（默认丢弃+报告，可选方案见 Q1）；
`status='deleting'` 的 workspace；孤儿 task 中映射后依赖自环的边。

**Step 3 — 补 `bot_projects` 硬 ACL 记录**

```sql
INSERT INTO bot_projects (bot_id, project_id, is_default, role, created_at)
SELECT DISTINCT s.bot_id, s.project_id, 0, 'member', CURRENT_TIMESTAMP
FROM sessions s
WHERE s.bot_id IS NOT NULL AND s.project_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM bot_projects bp
                  WHERE bp.bot_id = s.bot_id AND bp.project_id = s.project_id);
```
（`is_default=1` 唯一索引已存在，不会被影响；若 Bot 已有 default，补 0 即可。）

**Step 4 — 子表迁移（按 B 类表映射）**

- **值不变的 workspace 维度表（40 张中大部分）**：新表与旧表结构一致，只是 `workspace_id→session_id`
  （表名可能改 `session_*`）：
  `INSERT INTO session_worktrees(session_id, repository_id, worktree_path, branch, base_branch, created_at)
   SELECT workspace_id, repository_id, worktree_path, branch, base_branch, created_at FROM worktrees;`
  —— 逐表同理（`session_messages`、`session_comments`、`session_queue`、`session_schedules`、
  `session_env`、`session_costs`、`session_stats`、`session_token_hourly`、`session_agent_state`、
  `session_agent_tasks`、`session_pinned_messages`、`session_pins`、`session_scene_layers`、
  `session_scene_projection`、`session_kbs`、`session_shares`、`session_local_runner`、
  `session_provenance`、`harness_checks`、`blackboard_entries`、`mcp_session_tokens`、
  `agent_permission_requests`、`agent_permission_allowlist`、`agent_ask_user_requests`、
  `scene_asset_imports`、`session_schedule_runs` 等）。
- **保留旧表名的表（列改名）**（`memories`、`saved_queries`、`provider_rate_limit_events`、
  `model_usage_hourly`、`function_call_audit`、`credential_usage_grants`）：
  - PG：`ALTER TABLE ... RENAME COLUMN workspace_id TO session_id;`（并重建受影响索引/UNIQUE；
    `credential_usage_grants` 先 `UPDATE SET scope_type='session' WHERE scope_type='workspace'`、重建 CHECK）；
  - SQLite：这些表若只是列改名可用 `ALTER TABLE ... RENAME COLUMN`（SQLite ≥3.25 自动更新
    UNIQUE/index；仓库 Go 1.25 附带 SQLite 满足）；但 `credential_usage_grants` 改 CHECK 需 rebuild。
  - `memories`/`saved_queries`/`provider_rate_limit_events` 原 FK 指向 `workspaces(id)`：新 schema 的
    FK 改为 `sessions(id)`，SQLite 需重建表（`rebuildSQLiteTableDDL`）；PG 先 drop 旧约束再 add 新约束。
- **映射改值的表**：
  - `bot_runs → session_runs`：`task_id` 经 `_session_mig_map` 映射为 `session_id`（NULL 保留）；
    `bot_id` 可空、`project_id` 可空（原值非空保持）。
  - `bot_task_messages → session_events`：`task_id → session_id`（映射）、`task_run_id → run_id`；
    `sender_role`：`'main'→'parent'`、`'task'→'session'`、`'system'` 不变；
    `bot_id` 保留可空。
  - `bot_task_dependencies → session_dependencies`：两端经映射；映射后 `session_id = depends_on_session_id`
    或环 → 丢弃并报告。
  - `bot_automation_runs.task_id → session_id`、`bot_workflow_runs.task_id → session_id`（映射，NULL 保留）。
  - `bots.main_workspace_id`：迁移完 Step 2 后 drop 列（SQLite rebuild / PG DROP COLUMN）。
- **`workspaces.issue_id` / `bot_tasks.issue_id`**：不迁移（Issue 域删除，仅保留 `project_id` 与
  `goal_condition`/`parent_session_id`；来源/关联信息如需保留可写入 `metadata.legacy_issue_id`，
  但按「历史包袱全部清理」原则默认不写）。

**Step 5 — 删除旧表（C + 旧 B 源表 + D）**

顺序（子→父；两端均 `DROP TABLE IF EXISTS`，SQLite 关闭 FK / PG 先删被保留表的旧 FK 列）：

1. 旧 B 源表（已复制/映射完）：
   `bot_task_messages` → `bot_task_dependencies` → `bot_runs` → `bot_tasks` →
   `workspaces` → `worktrees`、`agent_messages`、`workspace_costs`、`workspace_stats`、
   `workspace_token_hourly`、`session_state`、`workspace_tasks`、`pinned_messages`、`workspace_queue`、
   `workspace_schedules`、`schedule_runs`、`workspace_env`、`comments`、`workspace_pins`、
   `workspace_local_runner`、`workspace_scene_layers`、`workspace_scene_projection`、`workspace_kbs`、
   `workspace_shares`、`bot_workspace_provenance` 等。
2. D 类：`workspace_start_queue`、`external_user_identities`、`external_write_prefs`；
   `project_blueprints` / `default_project_blueprints` 保留表但重置 `content`：
   `UPDATE project_blueprints SET content = json_remove(content, '$.columns')`（PG 用 `content::jsonb - 'columns'`
   并回写 TEXT；或 Go 逐行重写并报告）。
3. C 类（子表先，父表后）：
   `issue_exec_events`、`issue_checklists`、`issue_comments`、`issue_activities`、`issue_route_visits`、
   `issue_labels`、`issue_assignees`、`column_gate_specs`、`task_briefs`、`completion_profiles`、
   `completion_settings`、`intake_decisions`、`intake_events`、`intake_policy_versions`、`intake_rules`、
   `intake_settings`、`intake_project_state`、`intake_daily_usage`、`email_source_poll_state`、
   `github_source_poll_state`、`github_thread_bindings`、`github_reply_deliveries`、`labels`、`issues`、
   `columns`。
   `project_external_sources` **保留**（D 类，语义收敛为通用外部集成绑定；若 Phase 3 决定不再需要，
   再在后续迁移中 `DROP TABLE IF EXISTS project_external_sources` 并清理 5 个消费方）。

> 注：新 schema 中这些表定义已删除；`migrate.go` 中对旧表的 `ALTER TABLE issues/columns ...` 迁移必须
> 在实现阶段清除（否则 fresh DB 启动失败）。历史 `internal/migration/drop_*.go` 因为带
> `IF EXISTS`/marker，保留无害；但需检查其中对 `issues`/`columns` 的引用。

**Step 6 — 序列与自增**

- PG：`SELECT setval(pg_get_serial_sequence('sessions','id'), COALESCE((SELECT MAX(id) FROM sessions), 1), true);`
  （`sessions` 为 `BIGSERIAL`）。
- SQLite：显式插入 id 后 `sqlite_sequence` 自动记录最大值（验证 `SELECT * FROM sqlite_sequence WHERE name='sessions'`）；
  若为空则 `INSERT OR REPLACE INTO sqlite_sequence(name, seq) VALUES('sessions', (SELECT COALESCE(MAX(id),0) FROM sessions))`。

**Step 7 — 校验 + 写报告 + 写 marker**

校验 SQL（任一失败回滚）：

```sql
SELECT COUNT(*) FROM sessions WHERE project_id IS NULL AND bot_id IS NULL;            -- 必须 0
SELECT COUNT(*) FROM sessions WHERE kind='main' AND (bot_id IS NULL OR project_id IS NOT NULL); -- 0
SELECT bot_id, COUNT(*) FROM sessions WHERE kind='main' GROUP BY bot_id HAVING COUNT(*) > 1;  -- 0 行
SELECT COUNT(*) FROM sessions s WHERE s.bot_id IS NOT NULL AND s.project_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM bot_projects bp WHERE bp.bot_id=s.bot_id AND bp.project_id=s.project_id); -- 0
-- 子表保留量核对：session_messages count == 旧 agent_messages 保留量（按保留会话过滤）等
```

（SQLite 额外 `PRAGMA foreign_key_check;` 返回空。）

### 3.3 schema 文件 / sqlc / 测试改动

- `schema.sql` 与 `schema_postgres.sql` 同步新增 `sessions` 及 B 类新表、删除 C/D 表、改列名/FK；
  `make schema-diff` 必须 `OK: no table-level drift detected`（并顺手对齐 `idx_harness_checks_run`）。
- `open.go` 去掉旧表列迁移；`migrate.go` 去掉旧域迁移并挂 `migrateSessionUnification`（或放到
  `internal/migration` 包，与 `MigrateDropWorkflowTables` 同级；推荐新包文件
  `internal/migration/session_unification.go`，由 `cmd/niuniu/main.go` 在已有 drop 迁移之后调用，
  或在 `store.Migrate` 内调用——需保证 `ApplySchema` 之后、server 启动之前）。
- `queries/*.sql` 删除/重写后 `make sqlc` 重新生成；所有 `*.sql.go` 旧引用清除。
- 依赖旧 schema 的 store/migration/service 测试同步更新。

### 3.4 迁移后验收测试方案

**A. Schema 与迁移（必须全过）**

1. `make schema-diff` 通过；两份 schema 表/索引/触发器人工核对（重点：新表 CHECK/partial unique/FK）。
2. `make sqlc` 无误、`go vet ./...` 干净。
3. **Fresh DB 启动**（SQLite + PG）：空库执行 schema，`sessions` 等新表存在，旧 C 表不存在；
   `open.go/migrate.go` 不报错。
4. **旧库升级测试**（SQLite `internal/migration` 新 `TestSessionUnification` + PG 跑
   `go test -race ./internal/store/... ./internal/migration/...`）：
   - 构造旧 schema（可用 `testdata/schema_postgres_v0.8.11.sql` 或迁移前版本的 schema.sql 快照）并 seed：
     多 workspace 的 issue、普通 issue workspace、孤立无 project workspace、bot 主 workspace、
     workspace 绑定 bot task、孤儿 bot task（workspace_id NULL）、有/无 `bot_projects` 绑定的 task、
     `bot_runs/messages/dependencies`、`archived/deleting`、`intake_*` 数据；
   - 启动迁移 → 断言 `sessions` 数量/字段/状态映射/映射后的子表 FK/`goal_condition`/`contract_json`；
   - 断言报告 JSON 中丢弃项与计数准确；
   - 断言二次启动幂等（marker 生效，无变化、不报错）；
   - 断言 `PRAGMA foreign_key_check`（SQLite）为空、约束校验（PG）通过。
5. **PG 升级脚本**：扩展 `server/scripts/pg-upgrade-verify.sh`（或新增
   `pg-session-upgrade-verify.sh`），在 Docker postgres:16 上跑旧 schema+seed → 当前 server 启动两次 →
   校验新表/约束/序列/保留数据/报告/幂等。
6. **不变量测试**（Go 单测）：`project_id/bot_id` 双空插入被 CHECK 拒绝；`kind=main` 带 project 被拒；
   每 Bot 第二个 main 被 partial unique 拒绝；`credential_usage_grants.scope_type='session'` 生效。

**B. 功能 E2E**

1. 创建项目 → 创建无 Bot 普通 Session（agent）出现在项目区「普通会话」组；创建 Bot 绑定项目 →
   创建项目任务 → 同时出现在 Bot 任务列表与项目区 Bot 分组；创建无项目 terminal 任务 → 只在 Bot 区。
2. Bot 主对话（`kind=main`）：不出现在项目区/任务列表；可通过当前项目上下文访问已绑定项目资源；
   未绑定/非当前项目被拒绝；主对话默认权限模式非 bypass（若采纳建议）。
3. DAG：A、B 依赖 edge + `on_failure=block|continue`；A done → B 自动启动；A failed → B blocked 或继续；
   cancel subtree；retry；并发上限；5s reconcile + 事件驱动。
4. 状态机：agent running → needs_review →（超时）attention；mark-done 触发 floor gate → done；
   reopen；stop → cancelled；archive/restore。
5. 消息：transcript (`GET /sessions/:id/messages`) + events (`/events`) + runs；主对话↔任务消息投递、
   waiting_human→running；幂等键。
6. Cleanup：done / 未启动 queued 按策略清理；running/needs_review/waiting_human/attention/blocked/
   failed/cancelled/main/archived/bot 会话不被清理；有未提交改动跳过。
7. goal_condition：新建会话设置 goal → autohost 读取并注入 prompt/哨兵；suggest 接口；managed task
   设置会话 goal；`contract_json` 渲染（goal/context/constraints/acceptance/artifacts）。
8. 定时任务 / 自动化 / IM：创建 Session（source=automation/im + source_ref），`bot_automation_runs.session_id`
   与 `session_runs` 正确关联。
9. Bot 解绑项目：历史会话仍展示在项目区 Bot 分组（只读标记），不能再新建/启动；重新绑定后恢复。
10. Owner/Org 隔离：跨 owner 访问 project/session/memory/data source 拒绝；MCP token 解析 session 身份，
    伪造 workspace_id/owner 无效；凭据接口不回显明文（沿用现有断言）。
11. 知识库/数据源绑定保留：项目绑定列表、workspace/session 挂载 KB 正常（`session_kbs`）。
12. 无外部 Issue 绑定回归：`ExternalSourcesPanel` 入口移除，数据源/知识库面板正常。

**C. 数据量对比报表**

迁移报告中的每表 `before/after` 计数（旧表行数 vs 新表相关行数 + 丢弃计数）需人工/CI 核对；
测试里对 seed 数据的精确数量断言。

---

## 4. 实施阶段与任务拆分建议

> 推荐**彻底替换**：不做兼容层，按阶段在 worktree 分支开发、逐阶段合并；每阶段可独立测试。
> 粗略工作量（单人，含测试；实际取决于前端重构取舍）。

| 阶段 | 内容 | 依赖 | 主要改动范围 | 估算 | 风险 |
|---|---|---|---|---|---|
| **Phase 1：Schema + 迁移 + store/sqlc 基座** | 新 `sessions`/`session_*` 表两端 schema；删除 C 表；B 列改名；`migrateSessionUnification` + 报告 + 序列 + 校验；清理 `open.go/migrate.go` 旧域迁移；queries 删/改 + `make sqlc`；迁移/不变量/store 测试 | 无 | `store/schema*.sql`、`migrate.go`、`open.go`、`queries/*`、`*.sql.go`、`internal/migration`、测试 | 4–6 人日 | 高（双 schema 漂移、SQLite rebuild/FK、旧迁移清理遗漏） |
| **Phase 2：Session 核心服务与 API** | `service/session*.go`（CRUD/状态机/消息/队列/schedule/worktree/cleanup/floor gate/checkpoint/概览/搜索/权限 ACL）；`api/session*.go`；统一 DAG/run 服务（吸收 `bot_task_*` 逻辑）；主对话入口；`goal_condition` + `contract_json` + `metadata.autohost`；`agentproxy` 改读 `sessions` / `session_messages` / `session_agent_state`；路由组替换 | P1 | `service/session*`、`service/agent.go`、`service/floor_gate.go`、`service/workspace_cleanup.go`、`api/session*`、`router.go`、`agentproxy/`、`internal/completion` 折叠 | 6–9 人日 | 中高（状态机并发、agentproxy 耦合、权限提升） |
| **Phase 3：Issue/Intake 域下线与依赖重写** | 删除 §1.4.2/1.4.3 的 Issue/Intake/Epic/Completion 服务与 API、`internal/{completion,intake,githubsource,webhooksource}`；重写 `bot*.go`（任务→Session、bot overview/context 按 session 状态）、`imbot_*`、`dispatch/managed_task`、`memory_orchestrator`、`project.go` 统计、`project_blueprint`（仅 scenes）、`mission_control`；MCP 工具删/改 | P1（P2 可并行部分） | `internal/service`、`internal/api`、`internal/{intake,completion,githubsource,webhooksource}`、`internal/server/server.go` 装配、`cmd/niuniu-mcp` | 6–9 人日 | 高（面广、编译依赖链长） |
| **Phase 4：Web 前端收敛** | 删除 issue/kanban/intake/completion 组件与路由；项目详情改分组 Session 列表；workspace→session 页面/侧栏/hooks/api/types/i18n；cleanup 卡片改 Session 状态；goal 面板；Bot 任务/终端页改 Session | P2 后可用 mock/契约并行 | `server/web/src/**` | 8–12 人日 | 中（纯前端量大、i18n 三语、测试更新） |
| **Phase 5：Mobile 适配** | 删除 issue 组件/接口；workspace→session 类型/卡片/列表/创建；项目页分组会话 | P2 | `mobile/**` | 3–5 人日 | 低中 |
| **Phase 6：文档、MCP、端到端验收** | MCP 工具 finalize；`make docs` 重生成；docs 清理/重写（workspace-model superseded）；CLAUDE.md；§3.4 A/B/C 全量 E2E；安全回归；升级脚本 | P1–P5 | `docs/**`、`openapi/swagger`、`scripts/`、测试 | 3–5 人日 | 中 |

**依赖关系**：P1 → (P2 → P4/P5；P2 与 P3 部分并行) → P6。总计约 **30–46 人日**（单人约 6–9 周）。
**阶段合入门禁**：每阶段 `make schema-diff`、`go vet ./...`、相关 Go 测试、`pnpm build`（前端阶段）、
`make test`；涉及 DB 的 PR 必须带 SQLite/PG 迁移测试；不做任何旧 API/ID 兼容代码。

---

## 5. Decision log / 待确认问题

### 已决策（记录在案，实现不再讨论）

- D1：统一实体为 `sessions`；`workspace` / `bot_task` 两套实体合并；旧 API 路由、旧 ID 不保留兼容。
- D2：`kind = main | agent | terminal`；`project_id`/`bot_id` 至少一个非空；`kind=main` 仅属 Bot、`project_id` 必须 NULL、每 Bot 唯一；`project_id+bot_id` 时 Bot 必须绑定项目（`bot_projects` 升级为硬 ACL）。
- D3：Issue 域与 Intake / 外部 Issue 同步整体删除（26 张表 + 相关服务/API/MCP/前端/路由）；保留数据源/知识库绑定与 Bot 讨论组。
- D4：迁移为一次性、copy-based、单事务/marker 幂等、无法迁移数据丢弃并写 JSON 报告；无 down migration。
- D5：消息保留两层：`session_messages`（transcript）+ `session_events`（结构化主/子/系统时间线）；执行记录用 `session_runs`。
- D6：`goal_condition` 保留为会话级显式字段，由 autohost/提示词/UI 消费；结构化契约放 `contract_json`；原 completion profiles 折叠为 `metadata.autohost`。
- D7：`sessions.status` 10 值：`queued/running/needs_review/waiting_human/attention/blocked/done/failed/cancelled/archived`；`attention` 与 `blocked` 保持独立。
- D8：旧 `workspaces.id` 保留为 `sessions.id`；孤儿 bot task 分配 `MAX+1` 起的新 id；旧 `bot_task.id` 不保留。
- D9：Project cleanup 分类：completed = `done`；not_started = `queued` 且无 run/message；排除 main/archived/活跃态/失败取消态。
- D10：Bot 解绑项目不修改历史 Session 的 project_id/bot_id，历史在项目区只读展示（推荐语义，见 Q3 确认）。

### 已确认（Phase 1 实施前用户拍板，2026-12-30）

1. **Q1（已确认）— 无 project 无 bot 的历史 workspace（孤立/from-directory studio）**：
   **丢弃并写入迁移报告**（不归入默认项目、不建占位项目）。迁移按 `orphan_workspaces_dropped`
   计数并在报告的 `dropped.orphan_workspaces.sample_ids` 列样例。`workspaces.status='deleting'`
   同样不迁入，计入 `deleting_workspaces_dropped`。
2. **Q2（已确认）— 删除 Project 时属于该项目的 Session**：
   **Bot 会话保留**（`project_id` 置空，归 Bot 区）；**无 Bot 普通会话随项目级联删除/清理**。
   Phase 1 在双端 schema 用 `BEFORE DELETE ON projects` 触发器
   `trg_projects_delete_non_bot_sessions` 删除 `bot_id IS NULL` 的 sessions，随后 FK
   `project_id REFERENCES projects(id) ON DELETE SET NULL` 把 Bot 会话的 `project_id` 置空
   （满足 `project_id IS NOT NULL OR bot_id IS NOT NULL` CHECK）。服务层磁盘/worktree 清理在 Phase 2
   的 session cleanup 中补充。
3. **Q3（已确认）— Bot 解绑项目后的历史会话 + 自动清理边界**：
   解绑（删除 `bot_projects` 行）不改写历史 Session 的 `bot_id/project_id`；项目区按 Bot 名称只读展示
   （不可启动/新建，重新绑定自动恢复）。自动 cleanup **排除所有 `bot_id IS NOT NULL` 的会话**
   （`ListSessionsForCleanup` / `ListSessionsForExpiry` 已带 `s.bot_id IS NULL` 条件）。

### Phase 1 实现备注（2026-12-30）

- **列名冲突处理**：旧 `workspace_costs.session_id`（CLI 会话 ID）、`session_state.session_id`
  （`session_state` 重命名为 `session_agent_state`）、`agent_permission_requests.session_id`、
  `agent_ask_user_requests.session_id` 与新 `session_id`（session FK）冲突，统一把旧 CLI 会话 ID
  列重命名为 `agent_session_id`；`workspaces.session_id` 重命名为 `sessions.agent_session_id`，
  `workspaces.session_status` 重命名为 `sessions.agent_runtime_status`。
- **session_messages**：由 `agent_messages` 重命名；删除死列 `harness_run_id`；
  `workspace_agent_id` 重命名为 `agent_id`；新增 `author_user_id`（可空 FK users）。
- **索引**：保留表（`memories` / `blackboard_entries` / `harness_checks` / `mcp_session_tokens` /
  `agent_permission_*` / `agent_ask_user_requests` / `scene_asset_imports` 等）的重命名列索引
  不写入 schema 文件（旧库在 ApplySchema 阶段尚无新列），由
  `MigrateSessionUnification` → `ensureSessionUnificationIndexesTx` 在 fresh/upgraded 两种路径上统一创建，
  并清理旧索引名（含 PG 历史漂移 `idx_harness_checks_run`）。
- **SQLite 备份**：升级前将 SQLite 主库复制为 `<db>.pre-session-unification.bak`（内存库跳过）。
- **PG 序列**：`sessions` 及所有显式拷贝 id 的 `session_*` 表拷贝后统一 `setval` 重置序列。
- **报告**：`<data_dir>/migration-reports/session-unification-<UTC>.json`；`store.MigrationReportDir`
  由 `cmd/niuniu` 注入 `cfg.DataDir`，SQLite 缺省从数据库文件目录推导。
- **临时 staging（Phase 1）**：为保持服务层/API 可编译，`internal/store/staging_legacy_*.go` 保留旧
  Go 查询/模型符号（重命名表映射到新 `sessions`/`session_*` 表，已删除域返回
  `errLegacyDomainRemoved` 错误）；`sqlc.yaml` 临时把 `bots` 模型重命名为 `BotRecord`、
  `bot_workflow_runs` 模型重命名为 `BotWorkflowRunRecord`。这些 staging 文件在 Phase 2/3 服务层
  迁移到 canonical `sessions.sql` / `session_runs.sql` / `sessions_owner_filter.sql` / `bots.sql`
  查询后删除。
- **Q2 触发器**：SQLite `CREATE TRIGGER ... BEFORE DELETE ON projects`；PG 使用
  `niuniu_delete_project_non_bot_sessions()` + `trg_projects_delete_non_bot_sessions`。
- **旧迁移清理**：删除 `store` 中仅针对已删除表的死迁移函数/文件（旧 bot_task 状态回填、
  intake/issue_checkpoint/ai-native board 迁移、workspace FK 重建、`migrate_bot_task_*` 等）；
  仅保留升级路径中针对 legacy `workspaces`/`agent_messages`/`workspace_schedules` 的
  `ApplySchema` 前置列补齐（由 `hasOld` 表存在性守卫），供统一迁移读取旧数据。
- **验证**：`make schema-diff`、`go build ./...`、`go vet ./...`、`go test ./internal/store
  ./internal/migration`、`scripts/pg-session-upgrade-verify.sh` 与 `scripts/pg-upgrade-verify.sh`
  全部通过；仍依赖已删除 Issue/Intake/Epic/Completion 域的服务层测试（Project stats、VideoProject、
  RunDueCleanup、Org assignee 清理等）留待 Phase 3 重写，不属于 Phase 1 门禁。

### Phase 2 实现备注（2026-12-31）

- **Session 核心服务**：`workspace.go` / `workspace_*.go` 已迁移为 canonical `session*.go`：
  - `session_status.go` 提供 10 状态常量、`ValidateSessionTransition`（含 `kind=main/agent/terminal`
    状态规则）、`NormalizeSessionMetadata`、`metadata.autohost` 策略解析；
  - `session.go` 的 `SessionService` 实现 CRUD、项目/Bot 硬约束与 `bot_projects` ACL
    （同时接受 `bots.default_project_id` 映射）、`kind=main` 每 Bot 唯一与不可归档/删除边界、
    归档/恢复/删除（`MarkSessionDeleting` + archived 校验）、owner 过滤与通用列表排除 Bot 无项目会话；
  - `session_ops.go` 收敛最终 `done` 写入点（拒绝 running、幂等）、`UnmarkSessionDone`
    （仅允许白名单回退状态，不再走普通状态机）与 `ReopenForMessage`（done→queued，archived 拒绝）；
  - `session_cleanup.go` 按 D9 分类（`done`→completed、`queued` 且无 run/message→not_started），
    清理候选查询全部排除 `bot_id IS NOT NULL`（Q3）；支持过期清理与 bounded concurrency；
  - 主对话入口 `session_main.go`、开始/停止 `session_start.go`/`session_stop.go`、队列/调度/worktree/env/mcp
    继续沿用 Session 关键路径；`session_events.go` 使用 `sender_role` `parent/session/system`；
  - DAG 统一吸收 `bot_task_*`（`session_dependencies`，`on_failure=block|continue`、自动调度、并发上限、
    blocked 通知、子树取消、重试、plan status）；`session_peer_message.go` 跨会话消息；
  - 概览/搜索/checkpoint/floor gate 均改读 `sessions`/`session_*`；`checkpoint.go` 改用新增
    `session_checkpoints` 表（双端 schema + `ensureSessionCheckpointsTable` 升级保障）；
  - `bot_management_policy.go` / `bot_context.go` / `bot_memory_auto.go` 通过
    `GetBotByMainSession` 优先识别 main 会话；IM 分发主对话走 main 分支；
  - `video_project.go` 移除 `DispatchChange` 的 issue 分发路径与路由（原依赖已删除的 Issue 域）。
- **统一 REST API**：
  - 路由组 `/api/sessions`（含 `/:id`、messages、events、runs、start/stop/retry/cancel-subtree/
    dependencies/plan/goal-condition/archive/restore 等）；`/api/projects/:id/sessions`
    按 Bot 名称 + 无 Bot 分组返回（排除 main、`include_archived` 可含归档，owner 查询不匹配返回 403）；
    `/api/bots/:id/sessions` 排除 main 并支持 kind/task_type/status 过滤；`/api/bots/:id/main`
    为独立主对话入口；`/api/sessions/overview`、`/search`、`sidebar-git`、`/checkpoint*` 等统一走
    Session 语义；`SessionResponse` 为 canonical 表示。
  - 旧 `/api/workspaces*`、旧 `/api/bots/:id/tasks*` 兼容路由、旧 Issue/Column/Label/Intake/Completion/
    External-Source/Webhook REST 路由与 handler 全部删除；旧 `api/integration_webhook.go` 等已删除；
    不恢复任何旧 API/ID 兼容语义。
  - managed task 改为创建/绑定 no-repo Session（`session_id`/`parent_session_id`），`bot_overview`
    项目进度改按 `ListSessionsByProject` 统计；`project_blueprint` 快照不再生成旧看板列（保留 scenes）。
- **agentproxy**：读写 `sessions` / `session_messages` / `session_agent_state`；`RefreshBotContext`、
  `SendLoop`、`agent_done` / `EventAgentDone` 适配 Session kind/status/SystemTurn；首次发送将
  `queued` 会话激活；autohost prompt 始终叠加 session `metadata.autohost` 策略（默认 StopOnDecision /
  HUMAN_ACTION），acceptance 由 `contract_json`/session 元数据驱动，不再依赖 Issue/Completion 表。
- **MCP**：
  - `/mcp/sessions/:id/...` 覆盖 Bot 任务创建/列表/查询/start/stop/delete/retry/cancel-subtree/
    dependencies/plan/messages/progress/question/result；工具参数统一 `session_id` /
    `parent_session_id`，移除 `issue_id`；plan-status 查询参数为 `session_id`；
  - 返回结构使用 `session_id` / `parent_session_id` / `depends_on_session_id` /
    `root_session_id` / `cancelled_session_ids` 等 canonical 字段；
  - 跨会话消息工具保持 `list_sessions` / `send_session_message`，服务端 HTTP 路由改为
    `/mcp/peer-sessions`；无旧 `list_workspaces` / `send_workspace_message` / `start_workspace` 别名；
  - Bot 任务/消息/视图/DAG 工具名保留 `bot_task_*`（设计允许），参数与调用路径均为 Session 语义。
- **staging 清理与保留项**：
  - 已删除 `api` 层旧域 handler/路由、`api/integration_webhook.go` 及依赖已删除 Issue/Intake/Epic/
    Completion 域的过期 API/service 测试；`internal/testing/external_fixtures.go` 旧 Issue/Comment 夹具
    与测试已移除；store/api/service 测试改为 canonical `sessions`/`session_*` 表。
  - 仍保留 25 个 `internal/store/staging_legacy_*.go`（`assignable`、`column_gate_specs`、`columns`、
    `completion`、`email_source`、`external_issues`、`intake_*`（7）、`issue_*`（8）、`labels`、
    `orchestration_guard`、`task_briefs`、`workspace_start_queue`、`models`、`errors`）返回
    `errLegacyDomainRemoved`，仅用于让尚未在 Phase 3 删除的旧域生产代码继续编译；运行时不可用。
  - 仍保留但运行时不可用（返回 staging stub 错误或未被路由挂载）的旧域服务：`kanban.go`、
    `issue_*`、`label.go`、`completion.go`、`task_brief.go`、`intake*.go`、`external_source.go`、
    `email_source.go` / `github_source.go` / `webhook_source.go`、`epic_execution.go`、
    `ai_native_*.go`、`dispatch_service.go`、`orchestration_*.go`、`mission_control.go`、`run.go`、
    `plan_router.go`、`floor_gate.go`（issue gate 部分）、`internal/{completion,intake,githubsource,
    webhooksource}` 包；以及 `cmd/niuniu-mcp` 中仍指向旧域的内部引用（若有）。这些在 Phase 3 彻底删除。
- **验证**：`make schema-diff`、`go build ./...`、`go vet ./...` 通过；`go test ./internal/store
  ./internal/api ./internal/agentproxy ./internal/completion ./internal/scheduler ./internal/server
  ./internal/testing ./cmd/niuniu-mcp` 通过；`internal/service` 仅剩已知环境性基线失败
  （`TestClaudeConfigList*` 依赖宿主 Playwright 配置；`TestOperationFunction*` 沙箱 fence 在本机
  abort trap），以及 `internal/{agentproxy/adapter,git,imageopt,runtimetest,sandbox}` 的已知基线失败。
  新增 Phase 2 测试覆盖：状态机/kind 规则、创建约束与 ACL/main 唯一性、并发 mark-done、
  项目 Session 分组/跨 owner 拒绝/Bot 列表/main 入口/events/runs REST、MCP 参数与路由转发。
  剩余 Phase 3+：删除旧域生产服务与 `internal/{completion,intake,githubsource,webhooksource}`、
  清理 25 个 staging legacy 文件、完成 `bot_automation_spec`/旧 overview 字段与前端/Mobile 适配、
  `bot*.go`/`dispatch`/`managed_task` 残余旧字段收敛、MCP 工具 finalize 与文档/Swagger 重生成。

### Phase 3 实现备注（2026-12-31）

- **旧域彻底下线**：
  - 删除全部 25 个 `internal/store/staging_legacy_*.go`，以及 `internal/{completion,intake,githubsource,webhooksource}` 四个包
    （`completion` 的策略解析折叠进 `agentproxy/autohost_policy.go`，读取 `sessions.metadata.autohost`）；
  - 删除旧域 service 文件：`kanban.go`、`label.go`、`issue_*`（4）、`epic_execution.go`、`completion.go`、`task_brief.go`、
    `intake*.go`（5）、`imbot_intake.go`、`github_*`/`email_*`/`imap_verify.go` 之外的外部 Issue/Intake 适配
    （`github_reply.go`、`github_source.go`、`email_source.go`、`email_parse.go`、`webhook_source.go`）、
    `ai_native_*.go`、`gate_spec_executor.go`、`exit_gate.go`、`orchestration_*.go`、`plan_router.go`、`run.go`、
    `ops_loop.go`、`prompt_gen.go` 的列编排部分、`mission_control.go`；
  - 删除旧域 API handler / 路由（旧 Issue/Column/Label/Intake/Completion/External-Source/Webhook 入口、`CreateForIssue`、
    `GetByIssue`、`ListAssignableUsers` 等），`api/prompt_gen.go` 仅保留通用 `GeneratePrompt` / `OptimizePrompt`；
  - `cmd/niuniu-mcp` 无遗留 Issue/Intake 工具；`bot_task_*`/`list_sessions`/`send_session_message` 参数统一 `session_id`；
    保留通用 credential / external-proxy / data-source / KB / connection 绑定（`project_external_sources` 表与
    `ExternalSourceService` 仅服务通用集成链路，`imap_verify.go` 保留给 office-mail scene credential 校验）。
- **Session 语义重写**：
  - `bot_overview.go`：`BotProjectProgress` 改为 `total_sessions/open_sessions/completed_sessions/sessions_by_status/
    sessions_by_kind/active_sessions/recent_sessions`（`BotSessionBrief`）；`BotOverviewProfile.main_session_id`；
    `BotOverviewTask` 去掉重复的 `issue_id/workspace_id`，使用 `parent_session_id`；`BotOverviewRun.session_id`；
    MCP `bot_overview`/`bot_project_progress` 描述同步；
  - `dispatch_service.go`：`RouteInProject`/`CreatePlanInProject` 直接创建 agent Session（`ProjectID`/`GoalCondition`/
    `ParentSessionID`）；`DeleteTask` 按 project 校验后删除 Session；移除 Issue/Column/PlanRouter 依赖；
  - `memory_orchestrator.go`：维护任务直接创建项目内 Session（`Source=automation`、`PermissionMode=autohost`），
    通过 `MessageDeliverer` 启动，`MemoryMaintResult.session_id`；
  - `project.go`：`Create` 直接走 `ProjectService`（不再依赖 Kanban；同名冲突返回 `ErrProjectNameExists`），
    删除 completion/intake 默认值回填；项目统计仅保留 `Ws []ProjectWsStats`（按 session 状态）；
  - `project_blueprint.go` + `api/project_blueprint.go`：blueprint 内容仅保留 `scenes`（解码忽略历史 `columns`），
    CRUD/DTO 去除列字段；内置模板保留 slug/名称/场景快照；
  - `floor_gate.go`：session 级 project floor 校验，仅检查 `projects.floor_command`，移除 `column_gate_specs` / issue
    `exec_status` 写入；失败落 session `attention` + `status_reason`，重试计数存 `sessions.metadata.floor_retry_count`；
  - `scene_matcher.go`/`scene_matcher_signals.go`：移除看板 label/title 特征与 `kanban.label_term_frequency` 信号；
  - `harness.go`：`IsSpecBoundAsFloor` 恒 false（列级 gate 绑定已删除）；
  - `ask_user.go`/`session_ops.go`：移除 issue exec 投影与 `ExecEventService`；`NewSessionOpsService` 去掉 kanban 参数；
  - `server.go` 装配清理约 40 处旧域 service/Epic/Orchestration/RunService/Intake/GitHub/Email wiring；
    `config.go` 删除 `Orchestration`/`Intake` 配置与默认值；`schedule_overview` 移除 github/email poll 系统任务；
    保留 `NewCheckRunnerExec` 供 project floor command 执行。
- **命名收敛（不兼容）**：
  - API/service 所有 `json:"workspace_id"` / `task_id` / `workspace_ids` / `task_ids` / `main_workspace_id"` 字段改为
    `session_id(s)` / `main_session_id`；查询参数 `workspace_id=` 改为 `session_id=`（git-ops/skills/worktree/bot memory hub）；
    `WorkspaceCompletedEvent` 改为 `{session_id, success}`；`imbot_origin` metadata 键 `main_session_id`；
    `BotTriggerSpec.SessionID`（`session_id`）；`session_dag` `depends_on_session_ids`；MCP inbox payload `session_id`；
    agent CLI 会话 ID 字段统一 `agent_session_id` 以避免与新 `session_id` 冲突；
  - 删除 `Authz.CanAccessIssue`、`SessionService.GetWorkspacesByIssue` 等旧域 shim；主对话提示词改为
    `session_id` / `list_sessions` / `send_session_message`。
- **测试**：
  - 删除旧域测试（staging/legacy fixtures、旧 blueprint 列测试、Intake/Issue fixtures 等）；
  - 重写 `project_blueprint_test.go`（scenes-only CRUD/backfill/默认值）、`memory_orchestrator_test.go`（Session 维护流程）、
    bot overview / blueprint handler / admin settings / scene matcher 等测试；新增 `agentproxy/autohost_policy_test.go`；
  - 全量 JSON/query 命名断言更新为 `session_id`。
- **验证**：
  - `go build ./...`、`go vet ./...` 通过；`make schema-diff` → `OK: no table-level drift detected`；
  - `scripts/pg-upgrade-verify.sh`、`scripts/pg-session-upgrade-verify.sh` 全部 `ALL CHECKS PASSED`；
  - `go test ./internal/config ./internal/store ./internal/api ./internal/server ./cmd/niuniu-mcp ./internal/agentproxy` 全部通过；
  - `go test ./internal/service` 仅剩已知环境性基线失败（`TestClaudeConfigList*` 依赖宿主 Playwright 配置；
    `TestOperationFunction*` 沙箱 fence 在本机 abort trap），与本次改动无关；Phase 2 遗留失败
    （Project stats、VideoProject、RunDueCleanup、Org/Completion 用例）已随旧域删除/重写消除。
- **剩余 Phase 5+**：
  - Phase 5 Mobile：删除 issue 组件/接口，workspace→session 类型/卡片/列表/创建，项目页分组会话；
  - Phase 6 文档/MCP finalize：`make docs` 重生成 Swagger/OpenAPI；`docs/operations/intake-*` 与旧 epic/intake 设计文档归档；
    `CLAUDE.md`、`docs/architecture/workspace-model.md`（标记 superseded）更新；§3.4 全量 E2E/安全回归；
  - 可选后续清理：审计/日志 details map 中剩余 `workspace_id`/`task_id` 键、`bot_task_*` 工具名是否最终更名、
    `project_external_sources` 是否在 connection/capability 之外彻底下线、旧 `GetIssueDefaultRepos`/`IssueDefaultRepo`
    命名与 `agentproxy.ClassifyIssueForKickoff` 未使用辅助的清理；Web 端剩余 `workspace_id` 内部变量/类型命名与
    孤立 `project-floor-card` / `workspace-cleanup-settings` 的最终归位。

### Phase 4 实现备注（2026-12-31）

- **旧域 UI 删除**：
  - 删除 `components/{issue,kanban,intake,completion,projects/intake,shared/kanban}`、`components/workspaces/{mission-control-panels,attention-issues-panel}`、
    `components/projects/{ExternalSourcesPanel,AddSourceDialog}`、`hooks/useExternalSources`、`pages/{intake,intake-secret}`、`pages/project/{columns-editor-section,labels-section,default-scenes-section,save-as-template-dialog}`、
    `pages/settings/{orchestration-settings,project-floor-overview}`、旧 `issue-panel` / `issue-goal-condition-panel` / `workspace-sidebar-issue-type-marker`、
    旧 dialogs（`delete-issue`/`create-column`/`delete-column`/`column-extension`/`column-gate-specs`）与对应测试；
  - 删除 `lib/{intake-api,completion-policy,issue-draft,kanban-columns,label-color,mission-control-api,project-template-api}` 与旧 hooks
    （`use-issues`/`use-bulk-issues`/`use-columns`/`use-issue-*`）；删除 i18n `issues` / `intake` 命名空间；
  - 项目设置只保留「基本信息 / 仓库 / 资源（数据源 + 知识库）/ 会话清理 / 危险操作」；`ProjectBlueprintsSettings`、`BlueprintEditorDialog`、
    `BlueprintDetailDialog` 与 `project-blueprint-api` 收敛为 scenes-only；`harness-settings` 移除 floor overview 与 issue 级 target。
- **Session 前端数据层**：
  - `lib/api.ts` 全部 `/workspaces*` → `/sessions*`，新增统一 Session 生命周期/事件/运行/DAG/goal-condition/project-sessions/bot-sessions 方法
    （`getSession`/`updateSession`/`startSession`/`stopSession`/`retrySession`/`cancelSessionSubtree`/`updateSessionDependencies`/`getSessionPlan`/
    `getSessionGoalCondition`/`setSessionGoalCondition`/`suggestSessionGoalCondition`/`listSessionEvents`/`listSessionRuns`/`getProjectSessions`/`getBotSessions`）；
  - `lib/session.ts` 提供 `normalizeSession(s)` 将 canonical `SessionResponse`（数字 `id`）与 sidebar `WorkspaceResponse`（字符串 `id` + `session_id`）
    统一为单一 `Session` 类型（`id/session_id/kind/title/project_id/bot_id/parent_session_id/status/source/goal_condition/contract/metadata/runtime/...`）；
  - `types/api.ts` 移除旧 Issue/Column/Label/TaskBrief/Epic/Completion/Cleanup 双实体类型，新增 `SessionKind/SessionStatus/SessionEvent/
    ProjectSessionGroup/SessionOverview*` 等；`types/bot.ts` 移除 `BotTask/BotTaskType/BotTaskStatus`，`Bot.main_session_id`、
    `BotTaskMessage.session_id/run_id`、`SessionPlanStatus/SessionPlanNode/SessionDependencyView` 对齐 canonical DTO；
  - `lib/hooks/use-sessions.ts`（替换 `use-workspaces`）提供 `useSessions/useArchivedSessions/useSessionContentSearch/useMarkSessionDone`，
    查询键统一 `['sessions']` / `['project-sessions']` / `['session', id]`；`bot-api.ts` 任务接口改 `/bots/:id/sessions`、
    plan 改 `/bots/:id/plan?session_id=`、主对话入口改 `GET /bots/:id/main`；
  - 同步 `session_id` 命名：权限/ask-user/pinned-message/schedule/schedule-overview/dashboard/skill/bot-memory/checkpoint/team/workspace-task
    等 DTO 与请求参数改为 `session_id`（CLI 会话 ID 改 `agent_session_id`）。
- **路由、页面与侧栏**：
  - `pages/workspaces` → `pages/sessions`；统一路由 `/sessions`、`/sessions/overview`、`/sessions/$sessionId`；
    `/workspaces`、`/workspaces/$id`、`/bots/$id/tasks/$taskId`、`/intake` 仅做前端重定向（旧 API 不兼容）；`/bots/$id` 保持 Bot 主对话（kind=main，经 `/bots/:id/main`）；`/bot-groups/$groupId` 保留；
  - `SessionPage`（原 `WorkspacePage`）统一承接 agent/terminal/main 会话：未知 Bot 的 session 自动按 `session.bot_id` 解析 Bot 上下文
    （BotContextBar + BotRightRail 的消息/DAG/运行入口），`kind=terminal` 走终端视图；新增「目标」面板 `SessionGoalPanel`
    （goal_condition 编辑/AI 建议、contract、状态/来源/项目/Bot、runs、events 时间线）；工具栏提供 start/stop/retry/archive/restore/delete 操作；
  - `SessionSidebar`：Bots 区展示 `/bots/:id/sessions`（排除 main，含 Bot 行/任务行/讨论组同级行，保留 #62/#63/#67 设计）；
    项目区改为按项目调用 `/projects/:id/sessions`，按 Bot 名称分组 + 无 Bot「普通会话」组渲染；无项目任务只在 Bots 区；
    `Bots 区域 +` 菜单保留新建 Bot/新建讨论组；Bot 主对话入口走 `/api/bots/:id/main`；
  - 项目详情新增「会话」tab（`ProjectSessionsTab`：按 Bot 分组 + 普通会话组，点击进入 `/sessions/:id`，含归档切换与错误态）；
    `new-workspace-dialog` → `new-session-dialog`（无 Issue 选择，创建走 `/sessions`）；
  - 全局左侧图标栏移除 `/intake` 入口，主导航 `/sessions`；通知失效映射清理 `kanban`/`intake_health`/`by-issue`，新增 `project-sessions`/`bot-tasks`；
    cleanup 卡片文案按 Session 语义（`done` / `queued` 无执行记录）更新。
- **i18n**：`workspaces` 命名空间重命名 `sessions`（三语），删除 `issues`/`intake` 命名空间；新增 Session 状态（10 值）、
  `sidebar.noBotGroup`、`toolbar.*`（actions/retry/archive/restore/delete）、`goal.*`、`project.detail.sessions.*`、
  `checkpointTimeline.*`、`cliType.*` 等词条；清理 projects 的 `kanban`/`issue`/`externalSources` 等废弃块与 settings 的 `orchestration` 块；
  zh-TW 由 `scripts/i18n-build-twn.mjs` 从 zh-CN 重新生成，`node scripts/i18n-check.mjs` exit 0（仅保留既有 glossary WARN）。
- **测试与构建**：
  - 删除旧域前端测试；重写/新增 `session-sidebar`（Bot/普通分组、pinned/priority/pending-auth、搜索、作用域）、`workspace-sidebar-virtual-list`（Bot 子组行）、
    `workspace-tree`（`parent_session_id`）、`session-page`（agent/terminal/Bot 任务/主对话/未找到）、`project/sessions-tab`（分组/空/403 错误）、
    `session-goal-panel`（目标/契约/runs/events/保存/建议）、`lib/api.sessions`（规范化/403/过滤/事件/计划）、`use-sessions`（mark-done）、
    各 Bot 页面/面板/侧栏/项目设置/项目详情/通知/backfill/bot-api 等测试；
  - 验证：`tsc -b`（`tsc -p tsconfig.app.json --noEmit`）通过；`vitest run --maxWorkers=1` 153 files / 1059 tests 全部通过
    （Node 26 下使用 `NODE_OPTIONS=--localstorage-file=/tmp/niuniu-vitest-ls.json`）；`i18n-check` 通过；
    `vite build --mode production` 成功；关键改动文件 ESLint 通过。
- **剩余 Phase 5+**：
  - Phase 5 Mobile 同构收敛（issue 组件/接口、workspace→session 类型/卡片/列表/创建、项目页分组会话）；
  - Phase 6 文档/Swagger/CLAUDE.md/workspace-model superseded 与全量 E2E 回归；
  - Web 可选后续清理：`project-floor-card` / `workspace-cleanup-settings` 是否并入项目「会话清理」、若干 `workspace*` 内部变量/文件名
    （`workspace-sidebar-*`、`workspace-toolbar`、`hooks/use-workspace-*`）后续重命名、`VideoChange.dispatched_to_issue` 等旧字段清理。

### Phase 5 实现备注（2026-12-31）

- **旧域移动端代码删除**：
  - 删除 Issue/看板组件与测试：`src/components/{IssueCard,IssueDetailSheet,CreateIssueSheet,CreateWorkspaceSheet,WorkspaceCard,GroupedWorkspaceList}.tsx`、
    `src/api/__tests__/{issueCrud,workspaceApi,workspaceCardHelpers}.test.ts`；
  - 删除旧 Workspace 路由与命名：`app/(tabs)/workspaces/*`、`app/workspace/*`、`src/stores/workspace{Detail,Chat}Store.ts`、
    `src/hooks/useWorkspaceSSE.ts`、`src/utils/{groupWorkspaces,workspaceCardHelpers}.ts` 与对应测试；移动端不再引用
    `/workspaces*`、`/issues*`、`/columns*`、`/projects/:id/issues|columns|execution-plans` 等已删除端点（grep 验证）。
- **Session 数据层**：
  - 新增 `src/api/sessions.ts`：`normalizeSession/normalizeSessions` 兼容 canonical `SessionResponse`（数字 id）与
    富化 `WorkspaceResponse`（字符串 id + `session_id`）及 Bot task 响应，统一为 `Session`（`id/session_id/kind/title/project_id/bot_id/
    parent_session_id/status/source/goal_condition/contract/path/archived_at/runtime/...`）；`sessionApi` 覆盖
    `/sessions` CRUD、start/stop/retry/archive/restore、events/runs/goal-condition、messages/agent-status/attachments/queue、
    `/projects/:id/sessions`、`/bots/:id/sessions`、`/bots/:id/main`、bots/bot-groups/members/messages；
  - `src/api/types.ts` 移除旧 Issue/Column/IssueChecklist/IssueComment/IssueActivity/ExecutionPlan/Timeline 类型，替换为
    `SessionKind/SessionStatus/Session/SessionEvent/SessionRun/ProjectSessionGroup/Bot/BotGroup/...`；`WorktreeEntry.workspace_id` → `session_id`；
  - 新增/重命名 `sessionChatStore`、`sessionDetailStore`、`useSessionSSE`、`sessionCardHelpers`、`groupSessions`；
    `useSSE` 通知适配 `sessionId`/`workspaceId` 事件字段并写入 `sessionId` 维度通知。
- **页面与交互**：
  - 会话 Tab（`app/(tabs)/sessions`，底部 Tab「工作空间」→「会话」）：`GET /sessions` 列表 + 项目分组/状态筛选/搜索；
    同一页提供「Bots」列表（`GET /bots`）入口；
  - 项目详情（`app/project/[id]`）：重写为 `GET /projects/:id/sessions` 分组视图（按 Bot 名称分组 + 无 Bot「普通会话」组），
    支持「显示归档」、删除项目、创建会话；移除看板/Issue/列/统计/执行计划全部逻辑；
  - 统一会话页（`app/session/[id]`）：展示 title/status/kind/source/project/bot/goal；消息对话（发送/附件/历史分页/工具调用折叠）；
    terminal kind 显示终端提示兼容视图（不提供 agent 聊天发送）；菜单提供事件时间线、运行记录、任务列表、执行队列、
    start/stop/retry/清空对话/archive/restore/delete（含删除冲突 `force` 引导）；
  - Bot 页（`app/bot/[id]`）：`GET /bots/:id/main` 主对话入口、`GET /bots/:id/sessions` 会话列表（排除 main）、
    `GET /bots/:id/groups` 讨论组列表，FAB 创建 Bot 会话；讨论组页（`app/bot-group/[id]`）支持消息列表轮询、发送（可指定唤醒成员 Bot）；
  - 创建会话 Sheet（`CreateSessionSheet`）：`POST /sessions`，支持 Agent/终端 kind、项目（可选，无项目需选 Bot）、
    Bot（可选，校验 `/bots/:id/projects` 绑定关系）、项目仓库/分支选择或 `no_repo`；
  - Dashboard/项目卡片/项目抽屉/仓库 worktree 清理 Issue/Workspace 文案与统计（`ws_stats` 保留会话状态高亮）；
    `StatusBadge` 支持 10 个 canonical Session 状态。
- **验证**：
  - `mobile`：`npx tsc --noEmit` 通过；`NODE_OPTIONS=--no-experimental-webstorage npx jest --runInBand` → 44 suites / 302 tests 全部通过
    （`package.json` 无 lint/build/typecheck scripts，仅有 start/android/ios/web/test；Expo 原生构建未在本次环境执行）；
  - 后端未改动；临时创建 `server/web/dist/index.html` 占位后 `cd server && go build ./...` 通过、`make schema-diff` →
    `OK: no table-level drift detected between SQLite and PostgreSQL schemas`；
  - 移动端 grep 仅剩当前后端仍提供的 `/sessions/:id/workspace-tasks`（Session agent tasks 读取接口）。
- **剩余 Phase 6 清单**：
  - 文档与契约：`make docs` 重生成 Swagger/OpenAPI；归档/重写 intake/epic 旧设计文档；更新 `CLAUDE.md`、
    `docs/architecture/workspace-model.md`（标记 superseded）；§3.4 A/B/C 全量 E2E 与安全回归；升级脚本/报告校验；
  - 后端可选命名清理：`/sessions/:id/workspace-tasks` 路由与相关 `SessionAgentTask` 命名后续可统一为 session 语义；
    `GET /sessions` 侧栏响应补充 `bot_name` 以便移动端全局列表直接显示 Bot 名称（当前无 bot_name 时回退 `Bot #id`）；
  - 移动端后续：按环境补跑 Expo 原生打包/端到端冒烟；如产品需要，可将 Bot 列表并入独立 Tab 或左侧导航；
    `useSSE` 通知名称目前以 `会话 {id}` 占位，可在服务端事件携带 title 后完善。

### Phase 6 实现备注（2026-12-31）

- **文档与规范**：
  - `docs/architecture/workspace-model.md` 整体重写为 **SUPERSEDED** 摘要（旧 Workspace/Issue 规则作废，指向本文并列出当前 Session 核心规则）；`docs/architecture/README.md` 索引同步。
  - `CLAUDE.md` 与 `AGENTS.md` 同步更新：Project at a glance、Session 统一模型核心约束（`sessions`/`kind`/`project_id`/`bot_id`+`bot_projects` 硬 ACL/10 状态/消息事件运行分层/`/api/sessions/*`+`/mcp/sessions/:id/*`）、Session isolation、autohost、session-scoped model providers；移除过期的 `project_templates` 术语行，注明保留的历史标识（`workspace_owned`、`OwnerRef.WorkspacePath`、`bot_task_*` 工具名）。
  - `README.md` / `README.zh-CN.md` 改写为 Project → Repository → Session + Bot 模型，移除 Kanban/Issue 旧特性与 `docs/images/board.png`（图片已删除）；截图说明改为会话/会话总览/场景。
  - `docs/operations/bot-runbook.md` 全量更新到 Session 表结构（`sessions`/`session_runs`/`session_events`/`session_dependencies`/`session_provenance`）、路由（`/api/bots/:id/sessions`、`/api/sessions/*`、`/mcp/sessions/:id/*`）、错误码与 DAG/IM/记忆/自动化语义；`docs/operations/bot-observability-safety-runbook.md` 保持不变。
  - 旧域文档归档：`docs/operations/intake-sources-runbook.md`、`docs/operations/intake-completion-rollout.md`、`docs/superpowers/specs/2026-11-03/04/06-intake-*`、`docs/superpowers/plans/2026-11-06-intake-*`、`docs/superpowers/specs/2026-09-28-epic-unified-branch-design.md` 顶部加 `SUPERSEDED` banner；`docs/superpowers/specs/2026-12-23-niuniu-bot-design.md` 顶部加 Session 迁移说明；`docs/scenes/{marketing,wechat-mp}-scene-e2e-example.md` 标注为旧 Issue/看板模型历史示例。
  - 其余当前文档改为 session 语义：`agent-session-id-resume.md`（`sessions.agent_session_id`、`/api/sessions/:id/session`）、`agentproxy-flow.md`（`sessions.status`、`session_queue`、`sessions.goal_condition`）、`personal-edition.md`、`shared-model-library-runbook.md`、`deepseek-harness.md`、`postgres-upgrade-verification.md`（增补 `pg-session-upgrade-verify.sh` 说明与 2026-12-31 结果）。
  - 场景/技能文档与内置镜像：`docs/scenes/builtin/*.yaml` 与 `docs/scenes/skills/{info-radar,shortvideo-forge}` 移除已删除 MCP 工具引用（`batch_create_issues`/`start_workspace`/`advance_issue`/`update_issue`/`approve_review`/`request_changes`/`list_issues`/`get_issue_detail`/`ai_native_review`），改为 Session / `bot_task_*`（`parent_session_id`/`depends_on`/`goal`/`bot_task_report_result` 等）语义；移除无消费方的 `kanban.label_term_frequency` 场景匹配规则；"工作空间" 文案统一为 "会话"；同步 `server/internal/service/builtin_scenes` 与 `builtin_skills`（并顺带把内置 `integration-onboarding` 的新版内容同步回 `docs/scenes/skills`）。
  - API 文档：修复 `make docs`（原硬编码 Windows 路径且未指定入口文件）为 `go run github.com/swaggo/swag/cmd/swag@v1.16.6 init -g cmd/niuniu/main.go --output ../docs ...`；更新 Swagger 注解（`/workspaces*`→`/sessions*`、`/ws/workspaces`→`/ws/sessions`、`@Tags Workspaces`→`Sessions`、`session_id` 参数、移除 kanban/issue 描述），重生成 `docs/docs.go`、`docs/swagger.{json,yaml}`（68 paths，已无旧域路由）；并用 `swagger2openapi` 从 swagger.json 重新生成 OpenAPI 3 `docs/openapi.yaml`（原手写旧文件已整体替换）。
- **MCP/工具与旧术语残留**：
  - `server/cmd/niuniu-mcp` 工具说明/注释统一为 Session 语义（`bot_task_*`、`bot_memory_*`、`kb_*`、`memory_*`、`data_proxy`、`localrunner`、`managed_task`、`dashboard/connection/draft` 等；automation 事件示例改为实际发布的 `workspace.created`/`git.push`）；确认所有工具参数均无 `workspace_id`/`task_id`/`issue_id`（`bot_task_*` 工具名与 `task_type` 兼容参数保留，`task_type` 映射到 `sessions.kind`）；未恢复旧兼容入口。
  - 修复前后端 Session 字段契约残留（后端已输出 `session_id`，前端仍读写 `workspace_id` 导致真实界面/接口不匹配）：connections（`/me/connections/start|approve` body 与 `/me/connections/state` query 统一 `session_id`，`ConnectionStartResult.session_id`）、dashboards `PinQueryBody.session_id`、integration draft publish `session_id`、git status `?session_id=`、slash-commands query `session_id`、Bot 记忆中心（`session_id` 响应/请求字段与 hooks/components/tests）、BotTriggerSpec / BotGroupMessageDelivery、repository `WorktreeWithWorkspace.session_id`、Memory/Learning/Queue/SceneLayer 等 DTO 字段；同步更新对应测试 fixture。
  - 死代码/死字段清理：`api/response.go` 与 `service/session.go` 移除无写入的 `lifecycle_status`/`issue_type`/`parent_issue_id` 与对应 SidebarMeta 字段；`store/open.go` 删除 4 个无调用的旧 issue 迁移函数（`addLifecycleStatusColumn`/`migrateIssueFields`/`addColumnLifecycleMapping`/`addIssueExternalColumns`）；删除无调用 sqlc 查询 `GetProjectContextByWorkspace`、`GetSessionByRepository` 并重生成 sqlc；删除死错误 `ErrBotIssueMismatch`/`ISSUE_PROJECT_MISMATCH` 映射；`memory_orchestrator` 会话标题去“看板”；前端删除死类型字段 `issue_stats`/`issueTitle`/`pinned_issue_id`、`share` 页死字段与测试 fixture。
  - i18n 清理：删除已确认无引用的旧域 key（sessions `panels.issue`/旧 `dialogs.newWorkspace` 字段/`sidebar.openKanban`/`sidebar.card.subIssueMarker`/`workspace.empty`/`artifactPreview.sendToKanban*`/`videoProduct.dispatched*`；projects `tabs.detail.defaultTemplate`/`tabs.settings.specs`/`settings.labels`/`imbot.intakeMode*` 等；settings `imbot.intakeMode*`/`routeNoIssues`；bots `task.noWorkspace*`），并更新仍在使用的旧文案（`sidebar.kanbanOverview`→会话总览、`markDone.partialSuccess`、autohost fallback hint、项目删除/清理/floors/模板说明、bots 自动化占位示例/任务删除确认/表单模板、通知 scope 说明、蓝图编辑器列字段）；zh-TW 重新生成，`i18n-check` exit 0（仅保留既有 glossary WARN）。
  - 保留的历史命名（有意保留或后续可选清理，见下）：`bot_task_*` MCP 工具名；错误码 `BOT_MAIN_WORKSPACE_BOUNDARY` / `MAIN_WORKSPACE_NOT_ALLOWED` / `BOT_WORKSPACE_NOT_OWNED` / `BOT_WORKSPACE_USE_BOT_MEMORY` / `BOT_TASK_TASK_WORKSPACE_ONLY` / `WORKSPACE_PATH_NOT_ALLOWED`；列名 `sessions.workspace_owned`、`OwnerRef.WorkspacePath`；SSE `OutputEvent.WorkspaceId`（wire `workspaceId`）；`/api/model-usage/summary?group_by=workspace`；`/api/sessions/:id/workspace-tasks`；`video_project.go` 持久化字段 `dispatched_to_issue`；前端 `/workspaces`、`/intake` 重定向（Phase 4 有意保留）；MCP/后端上下文 key `mcp_workspace_id`；日志/审计 details 中的 `workspace_id`/`task_id` 键（Phase 3 已记录为可选后续清理）；`types/team.ts` 未挂载的旧类型与 `mocks/handlers.ts` 内部 mock 命名。
- **全量验证（2026-12-31）**：
  - `make schema-diff` → `OK: no table-level drift detected between SQLite and PostgreSQL schemas`。
  - `go build ./...` 通过；`go vet ./...` 通过。
  - `go test ./internal/store ./internal/migration ./internal/api ./internal/agentproxy ./internal/server ./internal/scheduler ./internal/testing ./cmd/niuniu-mcp -count=1` 全部通过；`go test ./internal/service -count=1` 仅剩两项已知环境基线失败：`TestClaudeConfigList` / `TestClaudeConfigListInstalledFlag`（依赖宿主 Playwright 配置）与 `TestOperationFunctionEndToEnd` / `TestOperationFunctionRefusesToRunWithoutAFence`（沙箱 fenced-spawn 在 macOS 本机 `signal: abort trap`），与本阶段改动无关。
  - PostgreSQL 升级脚本（Docker 真实 PG16）：`server/scripts/pg-upgrade-verify.sh` → `ALL CHECKS PASSED`；`server/scripts/pg-session-upgrade-verify.sh` → `ALL CHECKS PASSED`（`TestSessionUnificationPostgresUpgrade`、`TestBotSchemas_PostgresConstraints` 通过，schema-diff 无漂移）。注：两者并行首次运行时 pg-upgrade 容器初始化出现瞬时失败，单独复跑通过。
  - 前端：`npx tsc -p tsconfig.app.json --noEmit` 通过；`node scripts/i18n-check.mjs` exit 0；`NODE_OPTIONS=--localstorage-file=/tmp/niuniu-vitest-ls.json npx vitest run --maxWorkers=1` 153 files / 1059 tests 全部通过；`npx vite build --mode production` 成功。
  - Mobile：`npx tsc --noEmit` 通过；`NODE_OPTIONS=--no-experimental-webstorage npx jest --runInBand` 44 suites / 302 tests 全部通过。
  - 安全回归：权限/隔离/安全测试存在并通过（`api/{permission,owner_filter,project_handler,data_source_owner,bot_org_owner,bot_security_regression_e2e,bot_memory_security_e2e,mcp_token,events_permission,streaming_isolation}_test.go`、`service/{authz_test,bot_security_logging_test}.go` 等随上列包测试通过）；密钥/后门扫描未发现生产代码硬编码密钥或调试后门，命中仅为测试 fixture 与 UI 占位/提示文案（未打印密钥值）。
- **遗留项（none blocking）**：
  - 可选后续命名清理（不阻塞 Phase 6）：上述保留历史标识（错误码名、`mcp_workspace_id` 上下文 key、SSE `workspaceId`、`group_by=workspace`、`/workspace-tasks`、`bot_task_*` 工具名与 `task_type` 参数、`workspace_owned`、`dispatched_to_issue` 持久化字段、审计/日志 details 键）；`types/team.ts` 未挂载旧类型与 `mocks/handlers.ts` 内部命名；`docs/specs/*` / `docs/product-analysis/*` / `docs/superpowers/*` 中历史日期 spec/plan 的旧术语未逐条改写（仅旧域文档加 SUPERSEDED 标记）。
  - `mobile` Expo 原生打包未在本次环境执行（环境限制）；`server/web` 测试需 Node 26 下 `NODE_OPTIONS=--localstorage-file=...`（已有基线说明）。

---

## 附录 A：表分类速查（按字母序）

> A=保留（81）B=迁移进 Session 域（40）C=删除（25）D=灰色（6）

| 表 | 类 | 目标 / 备注 |
|---|---|---|
| `agent_ask_user_requests` | B | `workspace_id→session_id` |
| `agent_messages` | B | → `session_messages` |
| `agent_permission_allowlist` | B | `workspace_id→session_id` |
| `agent_permission_requests` | B | `workspace_id→session_id` |
| `agents` | A | 保留 |
| `app_license` | A | 保留 |
| `blackboard_entries` | B | `workspace_id→session_id` |
| `bot_asset_versions` | A | 保留 |
| `bot_assets` | A | 保留 |
| `bot_audit_events` | A | 保留（append-only 触发器不变） |
| `bot_automation_dead_letters` | A | 保留 |
| `bot_automation_runs` | B | `task_id→session_id` |
| `bot_automations` | A | 保留 |
| `bot_chat_bindings` | A | 保留 |
| `bot_chat_requests` | A | 保留 |
| `bot_connectors` | A | 保留 |
| `bot_group_audit_events` | A | 保留 |
| `bot_group_members` | A | 保留 |
| `bot_group_messages` | A | 保留 |
| `bot_groups` | A | 保留 |
| `bot_memories` | A | 保留 |
| `bot_memory_upkeep_leases` | A | 保留 |
| `bot_memory_versions` | A | 保留 |
| `bot_observe_configs` | A | 保留 |
| `bot_observe_messages` | A | 保留 |
| `bot_projects` | A | 保留（升级为硬 ACL，迁移补录） |
| `bot_runs` | B | → `session_runs` |
| `bot_safety_controls` | A | 保留 |
| `bot_task_dependencies` | B | → `session_dependencies` |
| `bot_task_messages` | B | → `session_events` |
| `bot_tasks` | B | 合并入 `sessions` |
| `bot_workflow_runs` | B | `task_id→session_id` |
| `bot_workflow_steps` | A | 保留 |
| `bot_workspace_provenance` | B | → `session_provenance` |
| `bots` | A | 保留；`main_workspace_id` 删除 |
| `capability_backends` | A | 保留 |
| `column_gate_specs` | C | 删除 |
| `columns` | C | 删除 |
| `comments` | B | → `session_comments` |
| `community_agents` | A | 保留 |
| `completion_profiles` | C | 删除 |
| `completion_settings` | C | 删除 |
| `credential_onboarding_tokens` | A | 保留 |
| `credential_usage_grants` | B | `scope_type 'workspace'→'session'` |
| `dashboard_panels` | A | 保留 |
| `dashboards` | A | 保留 |
| `data_source_audit` | A | 保留 |
| `data_source_bindings` | A | 保留 |
| `data_sources` | A | 保留 |
| `default_project_blueprints` | D | 保留（随 blueprint 重写） |
| `email_source_poll_state` | C | 删除 |
| `env_accounts` | A | 保留 |
| `env_presets` | A | 保留 |
| `env_providers` | A | 保留 |
| `external_api_audit` | A | 保留 |
| `external_api_write_prefs` | A | 保留 |
| `external_provider_credentials` | A | 保留 |
| `external_providers` | A | 保留 |
| `external_user_identities` | D | 删除（无消费方） |
| `external_write_prefs` | D | 删除（无消费方） |
| `function_call_audit` | B | `workspace_id→session_id` |
| `function_idempotency` | A | 保留 |
| `git_remote_credentials` | A | 保留 |
| `github_reply_deliveries` | C | 删除 |
| `github_source_poll_state` | C | 删除 |
| `github_thread_bindings` | C | 删除 |
| `harness_checks` | B | `workspace_id→session_id` |
| `harness_specs` | A | 保留（全局库；列级 gate 关联删除） |
| `im_bot_channel_capabilities` | A | 保留 |
| `im_bot_channels` | A | 保留 |
| `im_bot_inbox` | A | 保留 |
| `im_bot_onboarding_tokens` | A | 保留 |
| `intake_daily_usage` | C | 删除 |
| `intake_decisions` | C | 删除 |
| `intake_events` | C | 删除 |
| `intake_policy_versions` | C | 删除 |
| `intake_project_state` | C | 删除 |
| `intake_rules` | C | 删除 |
| `intake_settings` | C | 删除 |
| `integration_approval_requests` | A | 保留 |
| `integration_capabilities` | A | 保留 |
| `integration_drafts` | A | 保留 |
| `integration_function_versions` | A | 保留 |
| `integration_functions` | A | 保留 |
| `integration_probe_runs` | A | 保留 |
| `integration_versions` | A | 保留 |
| `ip_lockouts` | A | 保留 |
| `issue_activities` | C | 删除 |
| `issue_assignees` | C | 删除 |
| `issue_checklists` | C | 删除 |
| `issue_comments` | C | 删除 |
| `issue_exec_events` | C | 删除 |
| `issue_labels` | C | 删除 |
| `issue_route_visits` | C | 删除 |
| `issues` | C | 删除 |
| `kb_bindings` | A | 保留 |
| `kb_documents` | A | 保留 |
| `knowledge_bases` | A | 保留 |
| `labels` | C | 删除 |
| `login_attempts` | A | 保留 |
| `mcp_session_tokens` | B | `workspace_id→session_id` |
| `memories` | B | `workspace_id→session_id`（表保留） |
| `memory_events` | A | 保留 |
| `memory_sweep_runs` | A | 保留 |
| `memory_versions` | A | 保留 |
| `mfa_trusted_devices` | A | 保留 |
| `model_budget_settings` | A | 保留 |
| `model_usage_hourly` | B | `workspace_id→session_id` |
| `models` | A | 保留 |
| `org_audit_log` | A | 保留 |
| `org_members` | A | 保留 |
| `organizations` | A | 保留 |
| `pinned_messages` | B | → `session_pinned_messages` |
| `project_blueprints` | D | 重写（移除 columns） |
| `project_default_scenes` | A | 保留 |
| `project_external_sources` | D | 保留表，语义收敛为通用外部集成绑定；Issue tracker 绑定入口删除 |
| `project_members` | A | 保留 |
| `project_repositories` | A | 保留 |
| `projects` | A | 保留（cleanup 语义改 Session 状态） |
| `provider_rate_limit_events` | B | `workspace_id→session_id`（可空） |
| `provider_token_hourly` | A | 保留 |
| `quick_actions` | A | 保留 |
| `refresh_tokens` | A | 保留 |
| `repositories` | A | 保留 |
| `saved_queries` | B | `workspace_id→session_id`（可空） |
| `scene_asset_imports` | B | `workspace_id→session_id` |
| `scenes` | A | 保留 |
| `schedule_runs` | B | → `session_schedule_runs` |
| `server_settings` | A | 保留 |
| `session_state` | B | → `session_agent_state` |
| `task_briefs` | C | 删除 |
| `user_consents` | A | 保留 |
| `user_mfa` | A | 保留 |
| `user_mfa_backup_codes` | A | 保留 |
| `user_repository_git_identities` | A | 保留 |
| `users` | A | 保留 |
| `workspace_costs` | B | → `session_costs` |
| `workspace_env` | B | → `session_env` |
| `workspace_kbs` | B | → `session_kbs` |
| `workspace_local_runner` | B | → `session_local_runner` |
| `workspace_pins` | B | → `session_pins` |
| `workspace_queue` | B | → `session_queue` |
| `workspace_scene_layers` | B | → `session_scene_layers` |
| `workspace_scene_projection` | B | → `session_scene_projection` |
| `workspace_schedules` | B | → `session_schedules` |
| `workspace_shares` | B | → `session_shares` |
| `workspace_start_queue` | D | 删除（或 Phase 2 重做） |
| `workspace_stats` | B | → `session_stats` |
| `workspace_tasks` | B | → `session_agent_tasks` |
| `workspace_token_hourly` | B | → `session_token_hourly` |
| `workspaces` | B | → `sessions`（新表 + 回填） |
| `worktrees` | B | → `session_worktrees` |

---

## 附录 B：关键现状代码定位（供实现查阅）

- 状态：`service/agent.go:910-1100`（needs_review→attention 超时/恢复）、
  `service/workspace_ops.go:380-570`（completed 单点写入、unmark、reopen）、
  `service/workspace.go` / `api/workspace.go`（创建/归档/删除）、
  `service/bot.go:28-58,320-340,1515-1660,1966-1990`、`service/bot_task_*.go`。
- 主对话：`service/bot_main.go:97-130,178-230,310-360`；`bots.main_workspace_id` 隐藏规则见
  `queries/workspaces.sql:5-11`。
- cleanup：`service/workspace_cleanup.go:46-331`、`queries/workspaces.sql:57-76`、
  `web/src/pages/project/cleanup-policy-card.tsx`。
- goal_condition：`agentproxy/autohost.go:493,713,764-771`、`service/kanban.go:1412-1465`、
  `service/ai_native_advance.go:388-628`、`api/managed_task_api.go`、`api/intake.go:530-587`。
- 迁移基建：`store/open.go:460-654`、`store/migrate.go:23-260,5038-5057`、
  `internal/migration/drop_workflow_tables.go`（drop 先例）、
  `scripts/pg-upgrade-verify.sh`、`cmd/niuniu/admin.go`（schema-diff）。
- 状态类型（前端/移动端）：`web/src/types/api.ts:502`、`mobile/src/api/types.ts:73-77`。
