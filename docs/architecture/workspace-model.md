# Workspace 数据模型（已取代 / SUPERSEDED）

> **状态：已取代（Superseded）** — 2026-12-31（Phase 6 收尾）。
> 本文描述的旧模型（`workspaces`、`issues`、`columns`、`workspace.issue_id → issue.column_id → column.project_id`
> 查询链，以及 Issue / 看板 / Intake 域）已在 Session 统一模型（Phase 1–5）中整体移除。
> **不要再按本文实现任何逻辑。**
>
> 当前唯一权威设计见 [`session-model-unification.md`](./session-model-unification.md)。

## 现在的模型（一句话）

`Project`、`Bot`、`Session`、`BotGroup` 是仅有的四个目标实体；`Workspace` 与 `Bot Task` 已合并为唯一的
**Session**（表 `sessions`），Issue / 列 / 标签 / 清单 / Completion / Intake / 外部 Issue 同步链路已整体下线。
不做旧 ID / 旧 API 运行时兼容。

## 当前必须遵守的核心规则

1. **一个 Session 一条 `sessions` 行**：`kind ∈ {main, agent, terminal}`；`project_id` 与 `bot_id` 至少一个非空；
   `kind=main` 仅属于 Bot（`project_id IS NULL`，每个 Bot 唯一主对话，部分唯一索引 `idx_sessions_bot_main`）。
2. **项目归属直读 `sessions.project_id`**：不再有 issue/column JOIN 链；新代码禁止查询不存在的
   `workspaces` / `issues` / `columns` 表。
3. **项目 + Bot 同时存在时 `bot_projects` 是硬 ACL**：Bot 必须已绑定目标项目（同时兼容
   `bots.default_project_id`），创建/改绑/启动/工具调用均校验。
4. **工作目录**：`sessions.path` 保存实际目录；worktree 关系在 `session_worktrees`（1 会话 N 仓库），
   零行即 `no_repo` 语义（不落独立列）。
5. **调度挂在 Session 上**：`session_schedules` / `session_schedule_runs`（原 `workspace_schedules`），
   不存在脱离 Session 的全局调度。
6. **状态机**：`sessions.status` 为 10 值规范集合
   `queued / running / needs_review / waiting_human / attention / blocked / done / failed / cancelled / archived`，
   转换由服务层校验（`service/session_status.go`）。
7. **消息/事件/运行分层**：`session_messages`（agent transcript）、`session_events`（父子/系统时间线）、
   `session_runs`（执行记录）、`session_dependencies`（DAG 调度边）。
8. **API / MCP 命名**：统一 `/api/sessions/*` 与 `/mcp/sessions/:id/*`，ID 统一 `session_id`；
   旧 `/api/workspaces/*`、`/api/issues/*`、`/api/columns/*`、`/api/intake/*`、`/api/completion/*` 及
   `/mcp/workspaces/*` 均已删除。

历史文档（旧 workspace/issue 规则、on_schedule / project-scoped pre_commit 落地路径等）保留在 git 历史中，
不再具有约束力；如需了解迁移前的设计请查看 `session-model-unification.md` §1 / §3 与 git log。
