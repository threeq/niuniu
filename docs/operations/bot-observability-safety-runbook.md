# Bot 可观测性与安全应急运行手册（通用 Bot）

适用于 Phase 5 引入的统计、评估、安全审计与应急控制能力。所有接口按 Owner 隔离，认证与常规 `/api/bots/*` 路由一致。

## 可观测性接口

| 用途 | 接口 | 说明 |
|---|---|---|
| 任务 / 运行统计 | `GET /api/bots/:id/stats` | 支持 `project_id`、`since`、`until`（RFC3339）；返回成功率、耗时（平均/P95）、成本、token（输入/输出/缓存）、失败原因与项目维度汇总 |
| 自修改评估 | `GET /api/bots/:id/evaluation?window_days=7` | Eval 结果、记忆命中率、回滚次数与异常修改告警（`alerts` / `health`） |
| 安全审计 | `GET /api/bots/:id/security-audit` | 支持 `category`、`outcome`、`event_type`、`source_type`、`since`、`until`、`limit`（≤500）；类别覆盖越权尝试、外部注入、权限/凭据变更、审批绕过、任务/配置变更、应急控制 |
| 安全状态 | `GET /api/bots/:id/safety` | Owner Kill switch 状态、Bot 状态、自动化启用数与活动任务数 |

## 应急控制接口

| 操作 | 接口 | 行为 |
|---|---|---|
| Kill switch | `POST /api/bots/:id/kill-switch` `{"enabled":true,"reason":"..."}` | Owner 级硬停：阻止任务/运行创建、自动化触发、策略调用（工具/连接器/Skill）与 Bot 自修改；开关操作写入审计 |
| 暂停 / 恢复 Bot | `POST /api/bots/:id/pause`、`/resume` | 将 Bot 置为 `paused` / 恢复 `active`，并记录 `bot_pause` / `bot_resume` 审计 |
| 停止自动化 | `POST /api/bots/:id/automations/stop-all` | 停用该 Bot 的全部自动化并从调度器注销，记录 `automation_stop_all` |
| 紧急回滚 | `POST /api/bots/:id/emergency-rollback` `{"reason":"..."}`（可选 `asset_id` / `version`） | 未指定资产时回滚该 Bot 所有 Bot 作者的最新自修改版本到上一非 Bot 版本；同时暂停 Bot、停止自动化；历史版本保留 |

## IM 收敛后的安全边界（#22–#28）

- IM 内容一律视为不可信外部数据：observe 上下文写入 `bot_observe_messages`（`trust_level=untrusted`），注入时使用 `<observe_context trust="untrusted">` 围栏并转义；`source_type` 由服务端根据真实来源判定，模型自报的 `source_type` 不能降级外部来源，外部内容触发的配置修改/主动发送进入 pending 审批。
- 入站准入 fail-closed：Owner 身份永远允许；非 Owner 必须在绑定 allowlist；空名单=仅 Owner，不支持通配符；未授权消息不进入 Bot 逻辑并记 `im_inbound` denied 审计。
- 多 Bot 群禁止非 notify 绑定的 `trigger_mode=always`；Bot 消息默认不触发其他 Bot（防互回循环）。
- 主动发送只能发到本 Bot 的 active 绑定；跨 Bot / 跨 Owner / 未绑定 / 禁用目标拒绝并审计（`im_send_denied` / `im_send_failed` / `im_send_rate_limited`）；发送前对凭据形态内容脱敏。凭据只存 `im_bot_channels` 密文，任何响应/审计/日志不回显。
- 可审计事件：`im_inbound`（allowed/denied，含 binding/purpose/trigger/allowlist_result）、`outbox` `outbound_send` / `outbound_failed`、`observe_observed` / `observe_ignored` / `observe_responded`、`approval_callback`、`im_send_*`、`chat_binding_create/update/delete`。
- 相关测试：`server/internal/service/imbot_convergence_e2e_test.go`、`imbot_bot_first_test.go`、`bot_observe_test.go`、`bot_im_send_test.go`、`bot_automation_im_test.go`、`server/internal/api/bot_im_convergence_e2e_test.go`、`bot_im_send_e2e_test.go`、`bot_first_im_e2e_test.go`。

## 排查与处置建议

1. 先看 `evaluation.health` 与 `alerts`：`kill_switch_active`、`approval_bypass_attempts`、`sensitive_target_attempt` 为 `critical`。
2. 在 `security-audit?category=external_injection` 检查外部内容是否只生成 `pending` 提案，确认未直接生效。
3. 需要止损时依次使用 Kill switch（全局）→ 暂停 Bot → 停止自动化 → 紧急回滚；操作均可在 `security-audit?category=safety_control` 复核。
4. 恢复前确认 `kill_switch` 已关闭、Bot 已恢复 `active`，再按需重新启用自动化。

## 测试覆盖

- 后端：`server/internal/service/bot_observability_test.go`、`server/internal/api/bot_observability_e2e_test.go`、`server/internal/api/bot_full_chain_e2e_test.go`（全链路含 Kill switch）、`server/internal/api/bot_security_regression_e2e_test.go`。
- 前端：`server/web/src/components/bots/bot-observability-panels.test.tsx`。
- 双驱动 schema：`make schema-diff` 必须输出 `OK: no table-level drift detected`；`server/internal/store/bot_schema_pg_test.go` 覆盖 PostgreSQL 契约与约束（需要 Docker 或 `NIUNIU_TEST_PG_DSN`）。

通用 Bot 日常运维（生命周期、任务、记忆、自进化、自动化、IM、Connector/Skill）见 `docs/operations/bot-runbook.md`。
