# Agent 会话 ID 持久化与重启恢复（各引擎能力矩阵）

所有引擎的 CLI 会话 ID 统一持久化在 `sessions.agent_session_id`，并通过
`GET /api/sessions/:id/session` 暴露；重启后新的进程/会话会覆盖旧值。
写入路径统一走 `WorkspaceSession.handleEvent` 的 `system/init` 捕获分支
（同时更新内存 `sessionId` 与 DB），清空走 `POST /api/sessions/:id/session/clear`
（同时清内存与 DB，即使当前没有存活 session）。

## 捕获方式

| 引擎 | Session ID 捕获来源 | Host 入口 |
| --- | --- | --- |
| claude / codex / qwen | CLI stdout `system/init`（`session_id`） | 既有 stdout 解析路径 |
| cursor | ACP `session/new` 响应的 `sessionId` → `SessionID()` | `getOrStartCursorBackend` |
| dsh | ACP `session/new` / `session/resume` 的 `sessionId` → `SessionID()` | `getOrStartDSHBackend` |
| goose | ACP `session/new` / `session/load` 的 `sessionId` → `SessionID()` | `getOrStartGooseBackend` |
| omp | RPC `get_state`（`data.sessionId`），兼容 `session_info_update` / `ready` / 事件帧上的 `sessionId` → `SessionID()` | `getOrStartOMPBackend` |
| niuniu-agent | ACP `session/new` 的 `sessionId` → `SessionID()` | `getOrStartNiuniuAgentBackend` |

## 重启 / 恢复能力

| 引擎 | 后端是否支持按保存 ID 恢复 | 重启后的行为 |
| --- | --- | --- |
| claude / codex / qwen | 支持（既有 `--resume` / `thread/resume` 参数） | 行为不变 |
| dsh | 支持：ACP `session/resume`（要求 cwd 一致） | 按 `sessions.agent_session_id` 恢复；会话不存在或 cwd 不一致时新建并提示“上下文未恢复” |
| goose | 能力协商：ACP `session/load`（需 `agentCapabilities.loadSession=true`） | 支持时按保存 ID 走 `session/load`；当前 `goose acp` 若声明 `loadSession=false` 则降级为 `session/new`，并持久化一条“上下文未恢复”系统提示，随后用新 ID 覆盖 `sessions.agent_session_id` |
| cursor | 不支持（ACP 无 `session/load` 握手） | 新建会话；新 ID 覆盖旧值并持久化展示 |
| omp | 不支持（`--mode rpc` v1 无 `session/resume` / `session/load`，且未持久化 sessionFile 路径） | 新建会话；新 ID 覆盖旧值并持久化展示 |
| niuniu-agent | ACP `loadSession=false`，无 `session/load`；但 agent 自身在 `session/new` 时按 cwd 自动恢复最近一次会话快照（`NIUNIU_AGENT_NO_RESUME=1` 可关闭） | 上下文由 niuniu-agent 自动续接；ACP session id 是进程级的，重启后为新的 `s-<n>` 并覆盖旧值 |

## 并发与错误路径

- `getOrStart*Backend` 通过 spawn mutex 串行化（缓存检查 → Start → 安装后端），
  避免并发拉起两个进程或写出两个不同的 session id。
- 只有在 `Start` 成功且本实例成为被缓存的后端后才调用 `handleEvent(init)`；
  失败路径不会写入 id，竞争的失败方会关闭自己的进程且不写 id。
- 重置会话会关闭并清空所有后端进程/内存 session id，同时清 DB 中的
  `agent_session_id`；无存活 session 时（如刚重启后的 session）清除接口也会清 DB。
