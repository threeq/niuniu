# DeepSeek Harness 能力基准与 Niuniu Agent 优化建议

- 日期：2026-12-11
- 状态：**分析文档，供 issue #696「Niuniu Agent 优化」决策**
- 研究对象：DeepSeek Harness（DSH）`0.2.2-rc.5` 的官方文档与随包 README；Niuniu 当前 `ws-1121/main` 代码
- 关联专项：个人版本地计算机控制方案见
  [`docs/specs/2026-12-11-personal-edition-local-computer-control.md`](../specs/2026-12-11-personal-edition-local-computer-control.md)

---

## 0. 结论速览

Niuniu 在**记忆写侧治理**（版本化、可回滚、维护代理）和**长任务监管**（autohost 预算、checkpoint）上并不落后，真正值得补的短板集中在三处：

1. **电脑操作完全缺失**——这是本 issue 的显式目标，也是个人版与“只会写代码的 agent”拉开差距的能力；
2. **Token 侧只有 Claude 一个引擎有自动压缩，且缺少大工具结果的 spill/剪枝**；
3. **思考强度、目标状态、阻塞语义没有跨引擎统一抽象**，导致同一套工作流在不同引擎上手感不一。

| 能力域 | DSH 的关键做法 | Niuniu 现状 | 主要差距 | 建议优先级 |
|---|---|---|---|---|
| 记忆 | 不自建记忆，接第三方 MCP；默认关闭；按需检索，不做全量注入；通用指令“让记就写、可能相关就查” | owner 级版本化记忆；会话抽取；去重；维护代理；`.learnings.generated.md` 指针 | 检索是字面匹配、无排序；记忆文件无预算；缺冲突/置信度；抽取窗口偏小 | P1 |
| 电脑操作 | CUA：应用/窗口对象、辅助功能树、显式截图、相对坐标、按应用持久授权、输入不重放 | 浏览器 recipe 自动化（opsbot）；本地执行器反向通道（命令白名单 + 原生确认 + 审计）；无通用桌面控制 | 缺应用/窗口抽象、AX 树、截图、输入、按应用同意与审计 | **P0（本次重点）** |
| 深度思考 | 原生 `reasoningEffort` off/low/high/max；thinking 开关；`output_config.effort`；缓存友好更新 | DSH 适配器已支持；Codex 侧有 reasoning level；Claude 只透传 thinking 块；无统一设置 | 用户无法跨引擎设置“想多深”；默认值不透明；不支持时静默 | P1 |
| 复杂任务 | Goal 状态机（active/paused/blocked/complete）；blocked 原因；Plan 模式审批；Subagent 容量/深度；Workflow PTC | autohost 预算 36/9；看板 issue；checkpoint；维护代理 | 无持久 goal 状态、无 blocked 稳定性、无计划审批门、无全局 subagent 预算 | P1 |
| 长任务 | round driver 仅在空闲续跑、轮次预留、持久化检查点、恢复后不自动复活；Ralph 新 agent + 有界 handoff | autohost 续跑/恢复；workspace 持久化；会话消息持久化 | 无结构化 handoff、无 fresh-agent 模式、无轮次预留 | P2 |
| Token | token-meter 压力投影；压缩阈值 0.8 / 余量 64K / 保留 0.16；工具结果剪枝 8K→4K+1K；spill 定位符；渐进披露；重复工具提醒 | token/费用记账；Claude 专属 70% 自动 `/compact`；文档 100KB 上限；数据查询默认 1000 行 | 非 Claude 不压缩；大结果无 spill；无压力仪表；无重复调用提醒 | **P0/P1** |

**一句话建议**：先做“电脑操作只读 MVP + token spill/跨引擎压缩”，再做“统一思考强度 + goal 状态机”，最后做“长任务 handoff 与检索升级”。电脑操作必须走**桌面端原生 helper + 显式授权 + 本地审计**，不要在服务端直接操控操作系统。

---

## 1. 研究范围与方法

- **DSH 侧**：阅读安装包内的 `docs/subsystems/*.zh.md`、`docs/config-catalog.zh.md`、`docs/tool-catalog.zh.md`，以及 `dsh-cua`、`dsh-cua-bundle`、`dsh-goal`、`dsh-goal-round-driver`、`dsh-workflow-ptc`、`dsh-tool-ralph`、`dsh-subagent`、`dsh-llm-deepseek`、`dsh-compaction-*`、`dsh-spill-*` 等包 README。
- **Niuniu 侧**：阅读 `server/internal/service/memory*.go`、`workspace.go`、`agentproxy/auto_compact.go`、`agentproxy/autohost.go`、`agentproxy/dsh_*.go`、`agentbackend/dsh/`、`opsbot/browser/`、`service/local_runner.go`、`cmd/niuniu-mcp/main.go`、`service/scene*.go`。
- **方法**：设计级对比，不做同模型同任务的性能跑分。结论用于确定优化方向与验收口径；具体数值（压缩比、token 节省）需在实现阶段用真实会话测量。
- **版本事实**：DSH 的 Computer Use 目前仅支持 macOS Host，Windows 支持在开发中；因此本文把 DSH 的 CUA 当作**设计参考**，而不是可直接照搬的实现。

---

## 2. 能力域逐项分析

### 2.1 记忆：DSH 把记忆当“工具”，Niuniu 把记忆当“资产”

#### DSH 的做法

- DSH **不自带记忆存储**，而是通过 MCP 接第三方记忆服务（Memorix / MCP Reference Memory / Engram），三份配置**默认关闭**，用户显式启用。
- 模型指令只有一句通用指导：**用户要求记住时调用写入工具；历史信息可能相关时检索记忆并使用结果**。不做“每次会话自动灌入全部记忆”。
- 参考实现本身也很克制：MCP Reference Memory 只做实体/关系/观察的 JSONL 存储与大小写不敏感的子串搜索，**不提供 embedding、自动摘要、冲突消解或遗忘策略**；这些被明确留给上游或用户。
- 记忆的“上下文成本”由消费方控制：检索结果按需进入上下文；大结果可走 spill（见 §2.6）。

**设计取向**：记忆是**可按需查询的外部工具**，不是系统提示词的一部分；DSH 只负责发现工具、注入一句使用指令。

#### Niuniu 的做法

- `MemoryService` 提供 owner 级、项目级、工作区级记忆；每次创建/更新写 `memory_versions` 快照，支持回滚；删除默认软删除，可恢复（`server/internal/service/memory.go`）。
- 读侧：`memory_search` / `memory_list`，`Search` 在 Go 里做**大小写不敏感的字面子串匹配**（`memory.go:296`），空查询返回全部。
- 写侧：`memory_generate`（会话蒸馏）、`memory_extract`（带 `source_path` 的产物锚定）、`ExtractFromSession`（`claude -p --model haiku`，最近 50 条消息、8KB 输入、30s 超时、按 title 去重）、`ConsolidateForOwner`（按 `type|title|content` 精确去重，软删除旧条目）。
- 维护：`memory_orchestrator.go` 把“记忆库整理”做成一个**看板 issue + 独立 workspace + autohost**，让 agent 用 `memory_search`/`memory_update`/`memory_delete`/`memory_generate` 对代码核对；按项目 cron 调度，默认关闭。
- 注入：workspace 生成的 agent 指令文件里只有一句 **“See `.learnings.generated.md`”**（`workspace.go:1426`），文件本身由 `GenerateMemoryFile` 把**该项目全部记忆**按类型分组写出（`memory_session.go:34`）。

**优势**：写侧治理明显强于 DSH 的参考实现——版本化、可回滚、可审计、有维护代理、有项目边界。这是 Niuniu 应该保留的资产。

#### 差距

| # | 差距 | 影响 |
|---|---|---|
| M1 | 检索是字面子串，无相关性排序、无 FTS/embedding | 记忆一多，`memory_search` 召回质量下降；空查询返回全部，容易灌满上下文 |
| M2 | `.learnings.generated.md` 无大小预算、无排序 | agent 一旦读取就是 O(全部记忆) 的 token 成本；长项目尤其明显 |
| M3 | 缺冲突检测、置信度、来源可信度 | 旧记忆与新代码矛盾时，只能靠维护代理事后发现 |
| M4 | 会话抽取窗口 8KB / 50 条 / 30s，且只按 title 去重 | 长会话的后期决策可能抽不到；近义重复条目会堆积 |
| M5 | 记忆没有“使用反馈”闭环 | 被检索/被采纳的记忆无法自动加权，维护代理只能按时间判断 |

#### 优化建议

- **P1｜记忆索引 + 预算**：保留 `.learnings.generated.md` 作为入口，但改为“**索引 + 摘要**”：
  - 每条只输出 `type | title | 一行摘要 | updated_at | source_path`；
  - 总预算建议 4–8KB，按 `gotcha > decision > error_fix > pattern > note > reference` 的优先级和更新时间排序；
  - 文件头明确写“需要细节时调用 `memory_search`”；
  - 超出预算的条目只出现在索引里，不展开正文。
  这样既保留按需检索，又把“读一次记忆文件”的成本从 O(N) 降到 O(索引)。
- **P1｜检索升级**：SQLite 用 FTS5、PostgreSQL 用 `tsvector` 做关键词检索；返回 top-K（默认 20），按“关键词命中 + 类型权重 + 更新时间 + reinforce 次数”排序；结果超长时截断并提示“还有 N 条”。
- **P2｜近义合并与冲突标记**：维护代理增加“同主题条目合并/冲突”步骤；冲突条目标记 `conflict` 并保留双方版本，等待人或下一次维护裁决。
- **P2｜抽取增强**：把工具结果、diff、错误日志纳入抽取输入；用内容哈希做幂等；对同一 title 的更新保留旧版本快照（已有能力）。
- **P2｜使用反馈**：`memory_search` 返回的条目记录一次 `last_used_at`；维护代理优先保留“近期被使用且未被修正”的条目。

**验收口径**：同一项目 100 条记忆时，记忆入口文件 ≤ 8KB；`memory_search` top-20 的相关性命中率不低于当前字面搜索；任何优化不得删除历史版本或破坏回滚。

---

### 2.2 电脑操作：DSH 的 CUA 是一套“有边界的对象协议”

#### DSH 的做法

DSH 的 Computer Use（CUA）不是“给模型一个 `pyautogui`”，而是一套严格的对象协议：

- **应用/窗口对象**：`getApp(selector)` 选择应用（必要时后台启动），`app.getWindows()` / `getWindow(id)` 选择窗口；窗口操作会拒绝已关闭或属于其他应用的窗口。
- **先观察，后操作**：任何截图或指针输入前，必须先选择应用及其一个窗口；元素操作前必须显式读取 `getAccessibilityTree()`（AX 树）。AX 读取失败时仍可截图，但不能盲操作元素。
- **截图是显式动作**：`window.getScreenshot()` 返回图片；截图结果只给模型坐标元数据和一张图，不把 Base64 塞进模型内容。
- **坐标两套语义**：默认使用“最近一次返回截图”的像素坐标；成功读取 AX 或取得截图后，可用 `relative: true` 的 0–999 整数坐标，按窗口尺寸缩放。窗口移动不改变窗口内坐标，窗口缩放会使旧坐标失效（`WINDOW_CHANGED`）；没有最新截图时绝对坐标返回 `SCREENSHOT_REQUIRED`。
- **授权在操作之前**：应用授权发生在启动、观察、截图和输入之前；会话许可按“对话 + 应用身份”持久化，跨 turn、重连、DSH 重启保留，但只在原对话生效；其他对话需单独授权。拒绝/撤销会关闭受影响的 agent 连接，旧对象必须重新选择。
- **输入不重放**：取消、超时、重连后**绝不重放已经发出的输入**；已接收的输入无法撤销；清理失败时先报告再释放连接，调用方必须重新观察。
- **失败语义明确**：`SCREENSHOT_REQUIRED`、`WINDOW_CHANGED`、关闭的窗口、跨应用窗口、连接丢失导致句柄/坐标失效，都有稳定错误码。
- **平台边界**：当前只支持 macOS Host（辅助功能 + 屏幕录制权限），Windows 在开发中；默认关闭，按 profile 启用；PTC 会话才能挂载。

**设计取向**：把“控制电脑”拆成**可授权、可观察、可审计、不可重放**的对象操作；模型永远在“最新观察”之上行动。

#### Niuniu 的现状

Niuniu 有两块可复用的基础，但没有通用桌面控制：

1. **浏览器自动化（opsbot）**：`BrowserBackend` 契约（`server/internal/opsbot/browser/backend.go:21`）把“启动/停止/执行 recipe/健康检查”抽象出来；个人版 `LocalBackend` 用 CDP 驱动本机 Chrome，具备：
   - 出网 allowlist（空列表拒绝所有导航）；
   - 每账号 profile 隔离 + 行级租约，避免并发操作同一账号；
   - 动作白名单（goto/wait/click/fill/upload/extract/screenshot/assert/loop/branch），不执行任意代码；
   - 失败分类（登录过期、限流、封禁、recipe 损坏、超时、瞬时错误）；
   - 证据截图落盘。
2. **本地执行器（local runner）**：桌面端通过 `/ws/workspaces/:id/local-runner/runner` 建反向长连；服务端 `LocalRunnerService` 维护在线状态、按 workspace 分发 `exec/read/sync` 请求；桌面端网关**默认拒绝**，命令需命中白名单或弹原生 OS 确认框，路径经 `securejoin` 限制在绑定目录，放行/拒绝写本地 JSONL 审计；`local-runner` 工具组只在 runner 在线时注入（`server/internal/service/local_runner.go`、`docs/architecture/personal-edition.md`）。
3. **场景化工具组**：`scene.go` 支持 `enable_tool_groups`，`niuniu-mcp` 对 `browser-history` 这类隐私敏感组采用“默认关闭、场景显式开启”的模式（`cmd/niuniu-mcp/main.go:39`）。

**结论**：Niuniu 已经具备“反向通道 + 默认拒绝网关 + 场景级工具开关 + 审计”的骨架，缺的是**桌面对象协议**本身。这比从零做一个 CUA 便宜得多，也比在服务端直接调 Win32 API 安全得多。

#### 差距

| # | 差距 | 影响 |
|---|---|---|
| C1 | 没有应用/窗口对象模型 | 无法限定“只操作这个窗口”，输入容易落到错误目标 |
| C2 | 没有 AX 树/元素 ID | 只能靠坐标盲点，脆弱且不可验证 |
| C3 | 没有截图/图像预算 | 无法让模型“看见”界面，也无法做操作后验证 |
| C4 | 没有按应用授权与撤销 | 一旦开放输入就是全局权限，违背最小授权 |
| C5 | 没有 GUI 操作审计 | 出问题无法回溯“谁在哪个应用做了什么” |
| C6 | 没有“观察失效/输入不重放”语义 | 超时重试可能重复点击/重复输入 |

#### 优化建议

**把电脑操作做成个人版的一等能力，但严格限定在桌面端、默认关闭、按应用授权。** 详细架构、对象模型、工具 API、安全模型、Windows/macOS 实现与分期计划见专项文档：

> [`docs/specs/2026-12-11-personal-edition-local-computer-control.md`](../specs/2026-12-11-personal-edition-local-computer-control.md)

核心原则（先在这里定调）：

1. **原生 helper 在桌面端**：服务端只做编排、授权状态和审计索引；真正的 UIA/截图/输入在用户本机的 desktop 侧执行。服务端被攻破也不能直接操控用户桌面。
2. **默认拒绝 + 按应用授权**：首次选择应用弹原生确认；可“始终允许此应用”；有撤销页；敏感应用（密码管理器、银行、系统设置、UAC 安全桌面）默认拒绝。
3. **先观察后操作**：输入前必须有一次成功的 AX 读取或截图；元素 ID 是快照内不透明 ID；窗口缩放/切换后旧 ID/坐标失效。
4. **输入不重放**：超时、断连、取消后不自动重试输入；必须重新观察并由模型重新决策。
5. **本地审计**：每次授权、观察、输入、拒绝写本地 JSONL，默认不上传；UI 可查看。
6. **场景显式开启**：新增 `computer-use` opt-in 工具组；只有场景/工作区显式开启且桌面 helper 在线时，工具才出现。

**已落地**：引擎 `agent/` 的 `Computer` 工具已实现只读窗口枚举（`action=windows`）、指定窗口截图（`action=screenshot window=<id>`）、不可信观察标记与动作级只读免审批（`tools.ReadOnlyInput`）；其余（AX 树、按应用授权、审计、服务端通道）见专项文档 §10.0 的现状表。

---

### 2.3 深度思考：DSH 把“想多深”做成可配置的一等参数

#### DSH 的做法

- `dsh-llm-deepseek` 暴露 `reasoningEffort: off | low | high | max`（默认 `high`），以及部署级 `thinking: enabled | disabled`；`low/high/max` 启用 thinking 并通过 `output_config.effort` 序列化，`off` 发送 `thinking.type: disabled`。
- 不支持的取值在**网络 I/O 之前**以 `UNSUPPORTED_REASONING_EFFORT` 失败；`thinking: disabled` 会在插件加载时拒绝任何非 `off` 强度。
- 模型可声明 `systemPromptUpdate: in-history` 与 `toolUpdate: addition-only`，让系统提示/工具清单的变化以“追加”而不是“改写前缀”的方式进入历史，保护 KV cache。
- pi-ai 适配器还支持 provider 中立的 `reasoning` 级别、`thinkingBudgets`、`thinkingFormat`（deepseek/qwen/zai/openai 等）与 `thinkingTokenBudgetField`。

**设计取向**：思考强度是**模型/路由能力的一部分**，由适配器声明、由调用方选择；不支持的组合要显式失败，不能悄悄降级。

#### Niuniu 的现状

- DSH 适配器已经支持 `NIUNIU_DSH_REASONING_EFFORT`、`NIUNIU_DSH_THINKING`、`NIUNIU_DSH_THINKING_FORMAT` 与能力探测（`agentproxy/dsh_settings.go`、`dsh_backend_exec.go`）。
- Codex 侧通过 provider home 暴露 `default_reasoning_level` 与 `supported_reasoning_levels`（low/high/max）。
- Claude 侧能流式接收 thinking 块并持久化显示，但没有统一的“思考强度”设置项。
- 其他引擎（qwen/omp/goose/cursor/niuniu）没有统一的思考级别映射。

#### 差距

- 用户在不同引擎之间切换时，无法用同一个“思考强度”语义；默认值由各引擎自己决定，不透明。
- 没有“简单任务用 low、复杂任务用 high/max”的策略层；也没有把“该引擎不支持”显式告诉用户。
- 没有把思考强度与 token 预算、autohost 轮次预算联动。

#### 优化建议

- **P1｜统一 `thinking_level` 设置**：在工作区/模型设置中提供 `off | low | high | max`（可加 `auto`），并显示“当前引擎实际映射”。
  - DSH：映射到 `reasoningEffort` + `thinking`。
  - Codex：映射到 `model_reasoning_effort`（low/high/max）。
  - Claude：若 CLI/协议支持 thinking 参数则透传；否则显式标记“不支持”，**不要静默忽略**。
  - Qwen/其他：有 provider 参数则映射；没有则标记不支持。
- **P1｜默认策略保守**：默认沿用各引擎当前默认值，不因新设置改变既有行为；只有用户显式选择或场景声明时才切换。
- **P2｜`auto` 策略**：按任务类型给建议（问答/改单文件 → low；跨文件重构/架构分析 → high；显式“深度分析” → max），但在 UI 上显示“本次使用 high”，避免隐藏成本。
- **P2｜与预算联动**：autohost 的高轮次任务默认 high；token 紧张时提示“可降到 low 以延长会话”。

**验收口径**：同一 `thinking_level` 在支持它的引擎上生效；不支持的引擎在 UI 与日志中明确标注；不得因为设置导致请求在无提示的情况下失败。

---

### 2.4 复杂任务：DSH 用“显式目标状态机”替代“无限续跑”

#### DSH 的做法

- **Goal 对象**：`create_goal` / `get_goal` / `update_goal`，持久化 `GoalSnapshot`：objective、phase（`active / paused / blocked / complete`）、`blockedReason`、`roundsStarted`、轮次上限、修订号；`goal/change` 是持久事件。
- **Round driver**：只在 agent **空闲**时自动续跑；每轮做“轮次预留 + 持久化检查点”；达到轮次上限转为 `round-limit` blocker；恢复/分叉后**不自动复活**已停止的目标。
- **Blocked 语义**：目标被标记 blocked 时必须给出机器可路由的原因；文档明确 blocked 需要连续多轮（≥3 轮）无进展，避免“一次失败就放弃”。
- **Plan 模式**：`plan-mode` 是软引导 + 日志持久化的模式；`exit_plan_mode` 需要用户批准；`/plan` 进入计划模式。适合“先出方案再动手”的高风险任务。
- **Subagent**：默认最多 8 个活跃子代理，深度默认 1；子代理可继续、返回结构化结果、完成时通知；委派范围需要显式声明。
- **Workflow PTC**：JS 脚本编排 `agent/parallel/pipeline/phase/log`，沙箱 Node 执行，适合确定性 fan-out；没有整体 wall-clock deadline，靠每个 agent 的预算。
- **todo_write**：把任务清单持久化，便于长任务恢复。

#### Niuniu 的现状

- **autohost**：以 `goal_condition` 为完成判据，默认连续续跑预算 36 轮、错误恢复预算 9 轮；有 continuation/recover 提示词、`[AUTOHOST_DONE]` / `[AUTOHOST_HUMAN_ACTION]` 哨兵、验收/轮次/token 上限提问、attention 状态（`agentproxy/autohost.go`）。
- **看板**：issue 有 goal_condition、checklist、column；workspace 与 issue 1:1。
- **checkpoint**：有 checkpoint 工具与时间线。
- **维护代理**：把“记忆整理”做成独立 issue + workspace，是一个很好的“复杂任务编排”样例。

#### 差距

| # | 差距 | 影响 |
|---|---|---|
| G1 | 没有持久 goal 状态机 | 重启/恢复后只能靠会话消息推断“现在处于什么阶段” |
| G2 | blocked 是隐式的 | agent 反复失败时可能空转到预算耗尽，而不是稳定地报告“被什么卡住” |
| G3 | 没有计划审批门 | 高风险改动（schema/auth/删除）可以直接动手 |
| G4 | subagent 没有全局容量/预算视图 | 多引擎下子代理可能失控或不可见 |
| G5 | 没有 workflow 编排层 | 复杂 fan-out 只能靠 prompt 让 agent 自己开子代理 |

#### 优化建议

- **P1｜持久 goal 记录**：在 workspace/issue 上增加 goal 字段（phase、rounds、blocked_reason、budget、last_progress_at），或新增 `goals` 表；autohost 作为 supervisor 读写它。**不要另起一套调度器**，避免和 autohost 双写。
- **P1｜blocked 稳定性**：检测“连续 ≥3 轮无代码/文件/结论进展”或“同一错误重复 ≥3 次”→ 标记 blocked，写入原因，向用户提问；恢复后需要用户重新 arm，不自动复活。
- **P1｜计划审批门**：对高风险变更（数据库 schema、认证/权限、删除/覆盖、生产配置）要求先输出计划并等待批准；复用现有 `niuniu_ask_user_question` / permission prompt，不新建审批体系。
- **P2｜subagent 预算**：暴露活跃子代理数量、深度、token 消耗；按 workspace 设上限；要求结构化结果（结论/证据/未决问题）。
- **P2｜workflow**：优先复用现有 `harness`（typed spec + checker + ai_judge）和 `scheduler` 做确定性多步；只有在需要动态 fan-out 时才考虑 workflow DSL，不要为了对标 DSH 引入一个 JS 运行时。

**验收口径**：恢复后能看到 goal phase 与 blocked reason；blocked 不会无限续跑；计划审批门不能被 agent 自行绕过；预算耗尽时给出明确的人类可读结论。

---

### 2.5 长任务：DSH 的“新 agent + 有界 handoff”值得借鉴

#### DSH 的做法

- **Round driver 的耐久性**：每轮开始前预留轮次号并落盘；恢复时校验轮次连续性、修订号、阶段；拒绝陈旧/跳号/超限的续跑；恢复或分叉后不自动复活。
- **Ralph 模式**：每一轮用**全新的 agent**，只通过一份有界 handoff（默认 16384 字符）传递目标、当前状态、已尝试方案、下一步；最多 256 轮；workspace 本身是持久记忆；没有独立评估器，靠下一轮 agent 自评。
- **压缩的耐久锁**：压缩开始/摘要/结束都有持久锁，避免多进程重复压缩；摘要会替换会话中的一段 surface，而不是简单追加。
- **会话日志 append-only**：所有事件持久化，支持恢复、分叉、查询。

**设计取向**：长任务不靠“一个 agent 永远不忘记”，而靠**可恢复的状态 + 有界交接 + 新 agent 重新聚焦**。

#### Niuniu 的现状

- autohost 有轮次/错误预算；workspace 持久化；会话消息持久化；checkpoint 可回滚；记忆抽取在会话结束后运行。
- 没有结构化的 handoff 文件；没有“上下文退化后换一个新 agent”的模式；没有轮次预留与恢复校验。

#### 差距

- 长任务在上下文接近上限时，只能依赖 Claude 的自动压缩（其他引擎没有），或人工重启会话，重启后靠读历史恢复，成本高且容易丢失“当前决策”。
- 崩溃/重启后，autohost 可能重复续跑同一轮，或无法判断哪些轮次已完成。

#### 优化建议

- **P2｜有界 handoff**：在 workspace 下维护 `.niuniu/handoff.md`（建议 ≤16KB），固定结构：
  - 目标与完成判据；
  - 当前 phase / 已完成 / 未完成；
  - 关键决策与理由；
  - 已尝试但失败的方案（避免重复）；
  - 下一步 1–3 个动作；
  - 相关文件/命令/证据。
  autohost 在压缩前、重启前、切换新 agent 前写入；新会话启动时由指令文件指向它（与 `.learnings.generated.md` 同样的“指针 + 按需读取”模式）。
- **P2｜fresh-agent 模式**：当上下文压力 > 85%、连续错误 ≥ N、或任务进入新阶段时，允许 autohost 启动一个新会话，只带 handoff + 目标，不带旧对话；workspace 仍是持久记忆。
- **P2｜轮次预留**：把 autohost 轮次计数持久化到 goal 记录；每轮开始前写入，恢复时校验；避免重复续跑。
- **P2｜压缩耐久锁**：如果实现跨引擎压缩，必须用 workspace 级锁 + 持久状态，避免两个进程同时压缩同一会话。

**验收口径**：模拟进程崩溃后恢复，不重复执行已完成的轮次；handoff ≤16KB；新 agent 能在只读 handoff 的情况下继续任务；压缩不会丢消息。

---

### 2.6 Token：DSH 的“压力感知 + 分层降级”是完整的一套

#### DSH 的做法

- **token-meter**：对 surface 节点做 replay 定价，投影上下文压力；压缩决策基于“重放成本”而不是简单字符数。
- **compaction-basic**：默认 `thresholdRatio 0.8`、`headroomTokens 65536`、`retainRatio 0.16`；摘要替换一段 surface，而不是无限追加；有重试上限。
- **compaction-tool-result-pruner**：工具结果超过 8192 字符时，保留头部 4096 + 尾部 1024，中间省略；减少历史工具结果的体积。
- **spill**：`saveText` 把大文本持久化，返回不透明定位符、字节数、检索提示；`spill-policy` 用 `maxInlineTokens` 决定何时把工具结果替换为“头尾 + 地址”；模型可以按定位符再取。
- **渐进披露**：skills、工具目录按需加载；工具更新用 `addition-only`，避免重写历史前缀。
- **repeat-tool-reminder**：连续重复调用同一工具达到 `[3, 5, 8]` 次时注入提醒，打断死循环。
- **缓存友好**：`systemPromptUpdate: in-history`、`toolUpdate: addition-only`，让变化追加在已缓存历史之后。

**设计取向**：不是“超限才截断”，而是**持续测量压力、分层降级（剪枝 → spill → 压缩 → 新会话）**，并且尽量保护缓存前缀。

#### Niuniu 的现状

- 有 token/费用记账（`model_usage`、`SumModelUsageByOwner` 等）与预算展示。
- 自动压缩仅 Claude：`auto_compact.go` 默认预算 1,000,000、70% 触发 `/compact`，带抑制/重新武装与持久化 last context tokens；显式对 codex/qwen/omp/goose/cursor/niuniu 返回 false。
- 工具结果有局部上限：`read_document` 默认 100KB；`run_data_query` 默认 1000 行、有 `maxDataQueryRowLimit`；但 `memory_search`、`kb_search`、黑盒 MCP 工具等没有统一 spill。
- 场景工具组能减少工具数量（`disable_tool_groups`），但这是静态裁剪，不是运行时压力管理。

#### 差距

| # | 差距 | 影响 |
|---|---|---|
| T1 | 非 Claude 引擎没有自动压缩 | 长任务在 Codex/Qwen/DSH 上更容易撞上下文 |
| T2 | 大工具结果没有 spill 定位符 | 要么整段进上下文，要么被硬截断丢失信息 |
| T3 | 没有统一上下文压力仪表 | 用户/autohost 看不到“还剩多少” |
| T4 | 没有历史工具结果剪枝 | 旧的大结果长期占用上下文 |
| T5 | 没有重复工具调用提醒 | 死循环只能靠轮次预算兜底 |
| T6 | 提示词/工具更新可能重写前缀 | 降低 KV cache 命中率，推高成本 |

#### 优化建议

- **P0｜跨引擎压缩**：把 `auto_compact.go` 从“Claude 专属”改为引擎能力矩阵：
  - 有原生 compact 命令的（Claude）继续用 `/compact`；
  - 有 session 重启/摘要能力的（DSH/Codex/Qwen/niuniu）走“摘要 + 新会话/handoff”；
  - 都没有的，至少提供“手动压缩”入口 + 70/85% 警告，**不要静默不管**。
  复用现有预算/百分比 env，新增 `NIUNIU_AUTO_COMPACT_ENGINES` 之类的白名单，默认保持现状。
- **P0｜spill 存储**：在 workspace 下建 `.niuniu/spill/`（或 DB 表），对超过阈值（建议 8K–16K 字符）的 MCP 工具结果：
  - 返回头 4K + 尾 1K + `spill://<id>` 定位符 + 检索提示；
  - 新增 `spill_read` 工具（或复用 `local_read`）按定位符读取指定区间；
  - 优先覆盖 `memory_search`、`kb_search`、`read_document`、`run_data_query`、`document` 类结果。
- **P1｜上下文压力仪表**：用现有 usage 数据 + 模型上下文窗口计算占用率；在 UI 显示 70/85% 阈值；autohost 在 85% 时优先 handoff/压缩，而不是继续加轮次。
- **P1｜工具结果剪枝**：压缩时对历史工具结果做“头 4K + 尾 1K”，保留 spill 定位符；不要剪掉用户消息与最终结论。
- **P2｜重复工具提醒**：检测相同工具 + 相同参数的连续调用（3/5/8 次），注入“你已重复调用 N 次，请换方法或报告阻塞”。
- **P2｜缓存友好**：系统提示/工具清单的变化尽量追加；避免在会话中途重写 system 前缀；对支持的引擎使用 `in-history` / `addition-only` 语义。

**验收口径**：非 Claude 引擎在 70% 预算时有可用的压缩路径；spill 后模型能按定位符取回内容；压力仪表与实际 usage 误差在可接受范围；压缩后任务可继续且不丢关键结论。

> **2026-12-11 落地记录**：大工具结果 spill 已实现——`SpillService`（按 workspace 隔离、7 天 TTL、单 workspace 200 文件上限、UTF-8 安全分页）、`POST/GET /mcp/spill`、MCP `spill_read`，并接入 `kb_search`、`memory_search`、`run_data_query`、`read_document` 默认路径（阈值 8KB，头 4KB + 尾 1KB）。跨引擎压缩矩阵尚未开始。

> **2026-12-11 落地记录（跨引擎压缩矩阵）**：`auto_compact.go` 增加引擎白名单 `NIUNIU_AUTO_COMPACT_ENGINES`（默认 `claude`，其他引擎需显式 opt-in 才注入 `/compact`）；`/workspaces/:id/claude-status` 的 `context_window` 新增 `compaction_mode`（`auto` / `manual`）与 `warning_level`（manual 引擎 ≥70% 为 `warning`、≥85% 为 `critical`）；chat-input 用量 pill 对 manual 引擎提前变色并在气泡内提示“新建会话 + 交接摘要”。当前只做“警告 + 手动路径”，自动 handoff/摘要重启留待 P2。

---

## 3. 优化路线图

按“先补缺口、再提质量、最后做高级编排”的顺序：

| 阶段 | 内容 | 工作量级 | 依赖 |
|---|---|---|---|
| **P0-1** | 电脑操作**只读 MVP**：列出应用/窗口、AX 树、截图；默认关闭、场景显式开启；桌面 helper 在线才出现工具 | M（1–2 人周） | 桌面端原生能力、反向通道 |
| **P0-2** | Token：大工具结果 spill + 非 Claude 压缩能力矩阵（先做“警告 + 手动压缩”，再做自动） | M（1–2 人周） | 现有 MCP/usage |
| **P1-1** | 电脑操作**输入**：点击/输入/按键/滚动；按应用授权、逐动作确认、审计、输入不重放 | L（2–3 人周） | P0-1 |
| **P1-2** | 记忆索引 + 预算；`memory_search` top-K 排序 | M（1–2 人周） | 现有 memory |
| **P1-3** | 统一 `thinking_level` + 引擎映射与“不支持”提示 | S–M（1 人周） | 各引擎参数 |
| **P1-4** | 持久 goal 状态 + blocked 语义 + 计划审批门 | M–L（2–3 人周） | autohost |
| **P2-1** | 长任务 handoff + fresh-agent + 轮次预留 | L（2–3 人周） | goal 状态 |
| **P2-2** | 上下文压力仪表 + 工具结果剪枝 + 重复工具提醒 | M（1–2 人周） | token 记账 |
| **P2-3** | 检索升级（FTS/embedding）、近义合并、使用反馈 | M–L（2–4 人周） | memory |
| **P2-4** | macOS 电脑操作、多显示器、拖拽、剪贴板（受控） | L–XL（3–4 人周） | P1-1 |

**建议的“第一个可交付切片”**：P0-1（电脑操作只读）+ P0-2（spill）一起做。前者直接回应 issue 的目标，后者能让只读观察产生的大截图/AX 文本不至于撑爆上下文；两者共享“桌面 helper + 工具组 + 预算”的设计。

---

## 4. 风险与边界

1. **不要静默降级**：DSH 的一个重要经验是“不支持就显式失败/标注”。Niuniu 在思考强度、压缩、电脑操作上都应如此——工具不出现、或返回明确错误，比“悄悄不生效”好。
2. **权限最小化**：电脑操作默认关闭、按应用授权、敏感应用默认拒绝；服务端不能直接操控桌面；审计本地化。
3. **提示注入**：屏幕内容、网页、文档都是不可信输入。电脑操作工具的结果必须标记为“不可信观察”，不得把屏幕上的文字当作指令；高风险动作需要人工确认。
4. **跨平台差异**：Windows/macOS 的辅助功能树、截图权限、输入注入差异很大；先 Windows，后 macOS；不要承诺“一次实现全平台”。
5. **模型差异**：思考强度、压缩、工具调用格式在不同引擎上不一致；用能力探测 + 显式映射，不要假设。
6. **效果评估**：token 节省必须和任务成功率一起看。建议在实现阶段记录“压缩前后 token、任务完成率、人工干预次数”，避免为了省 token 牺牲质量。
7. **合规**：不采集用户屏幕内容到远端；不上传审计日志；不绕过 OS 安全机制（UAC、锁屏、安全桌面）。

---

## 5. 验收清单（分析落地用）

- [ ] 电脑操作只读 MVP 可在 Windows 个人版开启，能列出应用/窗口、读取 AX 树、截取指定窗口。
- [ ] 电脑操作工具默认不出现；场景/工作区显式开启且桌面 helper 在线时才注册。
- [x] 大工具结果（≥8K 字符）返回头尾 + spill 定位符；模型可按定位符取回。
- [x] 非 Claude 引擎在 70% 预算时有明确路径（自动或手动）避免撞上下文。
- [ ] `thinking_level` 在支持引擎上生效；不支持时 UI/日志明确标注。
- [ ] autohost 能持久化 goal phase 与 blocked reason；blocked 不会无限续跑。
- [ ] 高风险变更可被计划审批门拦截；agent 不能自行绕过。
- [ ] 长任务恢复不重复执行已完成轮次；handoff ≤16KB。
- [ ] 记忆入口文件 ≤8KB（100 条记忆时），`memory_search` 返回 top-K 且不丢历史版本。
- [ ] 所有新增能力都有“关闭开关”，默认不改变现有行为。

---

## 6. 参考资料

### DSH

- `docs/subsystems/goal.zh.md`、`docs/subsystems/plan.zh.md`、`docs/subsystems/compaction.zh.md`、`docs/subsystems/token-meter.zh.md`、`docs/subsystems/spill.zh.md`
- `docs/config-catalog.zh.md`（compaction-basic、tool-result-pruner、spill-policy、repeat-tool-reminder）
- `docs/tool-catalog.zh.md`（create_goal/get_goal/update_goal、todo_write、ralph、subagent、workflow）
- `docs/user/guide/mcp-memory.zh.md`
- 包 README：`dsh-cua`、`dsh-cua-bundle`、`dsh-goal-round-driver`、`dsh-workflow-ptc`、`dsh-tool-ralph`、`dsh-subagent`、`dsh-llm-deepseek`

### Niuniu

- `server/internal/service/memory.go`、`memory_session.go`、`memory_orchestrator.go`
- `server/internal/service/workspace.go`（Project Learnings 指针）
- `server/internal/agentproxy/auto_compact.go`、`autohost.go`、`dsh_settings.go`、`dsh_backend_exec.go`
- `server/internal/agentbackend/dsh/`
- `server/internal/opsbot/browser/backend.go`、`backend_local.go`
- `server/internal/service/local_runner.go`、`server/internal/api/local_runner.go`
- `server/cmd/niuniu-mcp/main.go`、`server/internal/service/scene.go`
- `docs/architecture/personal-edition.md`（本地执行器反向通道与安全网关）
- `docs/operations/ops-bot-browser-backends.md`（浏览器后端契约与失败分类）
