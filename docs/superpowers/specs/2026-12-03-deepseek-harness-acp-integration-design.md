# DeepSeek Harness（DSH）接入设计：ACP 模式 + 牛牛 Provider

日期：2026-12-03 ｜ 状态：已确认（2026-12-03）
关联：`2026-11-19-shared-model-library-design.md`、`2026-09-21-provider-group-reresolve-design.md`、`2026-06-29-domestic-general-agent-engine-selection.md`

## 0. 一句话

把 DeepSeek Harness 作为牛牛的第 8 个 Agent 引擎接入：运行时使用标准 ACP（`dsh --profile acp`），模型路由完全由牛牛 `env_providers` / `env_accounts` / provider group 生成，并在 DSH 内部完成同 turn 的 provider 自动切换；不新增网关、不新增监听端口、不做虚拟 Key。

---

## 1. 背景

### 1.1 DSH 是什么

DeepSeek Harness（DSH）是 DeepSeek 开源的插件化 Agent 框架，定位公式为 `Agent = Model + Harness`：

- Cordis 微内核，模型、工具、会话、沙箱、Agent Loop、UI 都是插件。
- 提供 `web` / `headless` / `acp` / `sdk` 等 profile。
- 会话是只追加事件日志，支持恢复、分叉、回放。
- 支持 MCP 客户端、子 Agent、workflow、PTC 模式。
- 当前仍是开发者预览版，协议和插件 API 仍在演进。

### 1.2 牛牛现状

| 能力 | 现状 |
|---|---|
| Agent 引擎 | `niuniu / claude / codex / qwen / cursor / goose / omp`，无 `dsh` |
| ACP 后端 | `agentbackend/goose`、`agentbackend/cursor`、`agentbackend/niuniuagent` 已实现标准/变体 ACP |
| Provider | `env_providers` 按协议存 base URL、模型字段、账号引用、分组、429 冷却；`sceneenv.ActiveProvider` / `GroupProvider` 负责组内选择 |
| 模型库 | owner 级共享模型清单，支持 provider 下拉与刷新；模型用量按 owner / 项目 / workspace / CLI / 模型 / provider 归因 |
| 预算 | owner 月度 token 硬上限 + 项目软上限；每轮开始前检查 |
| MCP | 各 CLI 通过 `session/new` 或配置文件挂载 `niuniu-mcp` |
| Harness | `server/internal/harness` 是 Gate / checker 流水线，不是 Agent 运行时 |

### 1.3 为什么采用 ACP

对比 headless：

| 维度 | ACP `dsh --profile acp` | Headless `--profile headless --json` |
|---|---|---|
| 多轮 | 支持，一个进程多轮 | 一次一个任务，进程退出 |
| 权限 | `session/request_permission` 可接审批卡 | 无实时审批通道 |
| 会话恢复 | `session/resume` / `session/list` | `--session-id` |
| 模型切换 | `session/set_config_option` | 主要靠静态配置 |
| MCP | `session/new` 传入 | 靠 profile 配置 |
| 与牛牛架构 | 与 cursor/goose 同族 | 仅适合 CI / 自动化回退 |

结论：**ACP 是主路径，headless 不作为首期能力。**

### 1.4 为什么不做网关

共享模型库设计已明确“不做代理、不做虚拟 Key、不做请求级 fallback”。DSH 接入沿用该边界：

- 不新增 OpenAI/Anthropic 兼容监听端口；
- 不把 provider 选择搬到 DSH 外部代理；
- 模型 Key 仍由牛牛在 spawn 时注入；
- fallback 由 DSH 内部插件完成，牛牛负责初始选择、cooldown 记录与用量归因。

如果未来要求“每请求硬拦截 / 请求级计费”，只能重新评估内嵌网关；这不在本设计范围内。

---

## 2. 目标与非目标

### 2.1 目标

- **G1 新引擎**：`cli_type=dsh` 的 workspace 能创建、对话、审批、取消、恢复、归档。
- **G2 Provider 单一来源**：DSH 的 provider base URL、模型、Key 全部来自牛牛，不允许 DSH 侧独立配置。
- **G3 自动切换**：组内 provider 触发 429 / QUOTA / RATE_LIMIT 时，在同一个 turn 内切换到下一个可用成员，保留上下文。
- **G4 用量可归因**：记录 DSH 的输入/输出/缓存 token，按 owner / 项目 / workspace / 模型 / provider 归因。
- **G5 预算可用**：复用 owner 月度硬上限与项目软上限。
- **G6 MCP 可用**：`niuniu-mcp` 与场景 MCP 能注入 DSH。
- **G7 安全边界**：默认关闭 DSH 创造模式与自动插件安装；权限请求必须经过牛牛审批。
- **G8 零回归**：未创建 `dsh` workspace 时，现有引擎行为不变。

### 2.2 非目标

- 不接入 DSH Web UI / SDK profile。
- 不做 DSH 插件市场、创造模式、DSH 内部轨迹 UI。
- 不实现 DSH 的子 Agent UI；子 Agent 仍在单个 DSH 进程内运行。
- 不做请求级硬预算拦截。
- 不做 Claude Skill / Plugin 到 DSH 的自动迁移。
- 不支持 DSH 的 `additionalDirectories`、`session/load`、fork、删除会话。
- 不做内嵌网关。

---

## 3. DSH ACP 契约

启动：

```bash
dsh --profile acp
```

### 3.1 方法

| 方法 | 用途 |
|---|---|
| `initialize` | ACP v1；能力含 `session/list`、`session/resume`、`session/close`、stdio/HTTP MCP |
| `authenticate` | no-op |
| `session/new` | 绝对 `cwd`，可带 `mcpServers`；返回 `sessionId` 与 `configOptions` |
| `session/list` | 列出可恢复会话，可按 cwd 过滤 |
| `session/resume` | 恢复持久会话；cwd 必须一致 |
| `session/close` | 取消、drain、flush 后释放 |
| `session/prompt` | 发送一轮用户消息 |
| `session/cancel` / `$/cancel_request` | 取消当前 turn |
| `session/set_config_option` | 更新 `model` 或 `reasoning_effort` |
| `session/request_permission` | 一次性 allow / reject |
| `session/update` | 提交后的文本、思考、工具、配置、上下文用量 |

### 3.2 `configOptions` 与模型

`session/new` 返回的 `model` 选项值是 DSH 内部的不透明字符串，格式等价于：

```json
["provider-id", "model-id"]
```

真实 ACP 返回的 `model` 选项是**分组**结构，`options` 的第一层是 provider 分组，
模型值在分组的 `options` 里；`reasoning_effort` 则是扁平结构：

```json
{
  "id": "model",
  "category": "model",
  "type": "select",
  "currentValue": "[\"deepseek-official\",\"deepseek-flash\"]",
  "options": [
    {
      "group": "deepseek-official",
      "name": "DeepSeek",
      "options": [
        { "value": "[\"deepseek-official\",\"deepseek-flash\"]", "name": "deepseek-flash" }
      ]
    }
  ]
}
```

牛牛必须：

1. 读取 `configOptions`；
2. 先把 `model.options[].options[]` 扁平化（不能把分组名 `DeepSeek` 当成模型），
   再找到与当前 provider/model 匹配的选项；
3. 调用 `session/set_config_option({ configId: "model", value })`；
4. 监听 `config_option_update` 同步 UI；
5. `reasoning_effort` 由 chat-input 的 **DSH Agent 设置** 弹窗写入
   `NIUNIU_DSH_REASONING_EFFORT`，生成到 pi-ai 的 route `reasoning` 或原生
   `reasoningEffort`。

模型切换不需要重建 DSH 进程。

### 3.3 已知限制

- 只支持一个主 workspace；`additionalDirectories` 会被拒绝。
- 不支持 `session/load`、fork、删除会话、SSE MCP、客户端文件系统操作。
- `session/update` 的 `usage_update` 只提供 `used` / `size`，即上下文压力，**不是可计费 token**。
- 会话恢复要求 cwd 一致。
- 权限请求只有 `allow-once` / `reject-once`，没有持久授权。

---

## 4. 总体架构

```text
Workspace (cli_type=dsh)
  │
  ├─ 牛牛 provider snapshot
  │    env_providers / env_accounts / group / cooldown
  │
  ├─ 生成 DSH_HOME
  │    home/cordis.patch.yml: 官方 DeepSeek → llm-deepseek；其余 → llm-pi-ai
  │    bridge 插件: fallback + usage + provider events
  │
  ├─ 注入环境
  │    DSH_HOME / DEEPSEEK_API_KEY / NIUNIU_DSH_KEY_<provider>
  │
  ├─ dsh --profile acp
  │    initialize
  │    session/new(cwd, mcpServers)
  │    session/set_config_option(model)
  │
  ├─ session/prompt
  │    session/update → 牛牛消息 / 工具 / thinking
  │    request_permission → 牛牛审批卡
  │    provider 429 → bridge 切下一个 provider（同 turn）
  │
  └─ turn 结束
       bridge 写入 usage / provider 事件
       牛牛记录 token、cooldown、当前 provider
```

---

## 5. 第 1 层：模型与 Provider

### 5.1 Provider 快照

workspace 启动时读取：

- `workspaces.env_provider_id` 或 `workspaces.env_provider_group`
- `env_providers`：`base_urls`、`model`、`group_name`、`group_position`、`enabled`、`cooldown_until`
- `env_accounts`：API Key
- 当前 `cli_type` 对应的协议

复用：

- `sceneenv.ActiveProvider`：选主 provider
- `sceneenv.GroupProvider`：按 `group_position` 选组内最优
- `sceneenv.MarkProviderCooldown` / `ParseRateLimitReset`：429 冷却

### 5.2 协议映射

| 牛牛协议 | DSH `api` |
|---|---|
| anthropic | `anthropic-messages` |
| codex | `openai-responses` |
| openai | `openai-completions` |

只有能为当前模型提供对应协议的组内成员才能进入 fallback chain；跨协议不能盲目 fallback。

### 5.2.1 官方 DeepSeek：原生 `llm-deepseek` 路由

当主 provider 的 `anthropic` 端点主机是 `api.deepseek.com`（官方 API）时，不生成
`llm-pi-ai` 条目，而是 patch DSH 自带的 `llm-deepseek` 行：

```yaml
- id: llm-deepseek
  name: '@deepseek-ai/dsh-llm-deepseek-api-key'
  config:
    apiKeyEnv: NIUNIU_DSH_KEY_P23
    baseURL: https://api.deepseek.com/anthropic
    models:
      - id: deepseek-v4-flash[1m]
        name: deepseek-v4-flash[1m]
        contextWindow: 1048576
        systemPromptUpdate: in-history
        toolUpdate: addition-only
```

这样会启用 DSH 针对 DeepSeek 的原生优化：`output_config.effort` thinking
（默认 `high`）、256k 默认输出上限、官方模型能力和前缀缓存友好的 system/tool
更新。API Key 仍只经 `NIUNIU_DSH_KEY_P<id>` 注入，不写 YAML。

约束：

- `deepseek-official` 每条 DSH 进程只能注册一次，因此只给组内**第一个**官方 DeepSeek
  成员（主 provider 是官方时即主 provider）原生路由；其他官方成员仍生成 `llm-pi-ai`
  路由，作为 fallback。
- 牛牛按绑定的模型生成单条 `models` 目录，因此不使用 DSH 的官方模型列表自动发现；
  代价是模型选择器只出现牛牛绑定的模型，换来精确的上下文/输出能力和缓存优化。
- 同时 patch `acp` 行的 `provider/model` 默认值，避免 DSH 内置默认模型
  （`deepseek-v4-flash`）不在单条目录中导致 session/new 建会话失败。
- 会话仍用 `session/set_config_option(model)` 切到 `["deepseek-official", model]`；
  若该 pair 未被提供但用户已登录 DSH 的 DeepSeek 账号，则回退
  `["deepseek-account", model]`。
- 自定义网关（含代理 DeepSeek 的网关）不判定为官方，继续走 `llm-pi-ai`。

### 5.3 生成 DSH provider

每个可参与 fallback 的 provider 生成一个条目：

```yaml
- id: llm-pi-ai
  config:
    providers:
      niuniu-p12:
        displayName: 智谱主账号
        apiKeyEnv: NIUNIU_DSH_KEY_P12
        api: anthropic-messages
        baseURL: https://open.bigmodel.cn/api/anthropic
        models:
          - id: glm-5.1
            name: GLM-5.1
            contextWindow: 128000
            maxTokens: 8192

      niuniu-p13:
        displayName: 智谱备用
        apiKeyEnv: NIUNIU_DSH_KEY_P13
        api: anthropic-messages
        baseURL: https://open.bigmodel.cn/api/anthropic
        models:
          - id: glm-5.1
            name: GLM-5.1
            contextWindow: 128000
            maxTokens: 8192
```

Key 只通过进程环境注入：

```text
NIUNIU_DSH_KEY_P12=<env_account key>
NIUNIU_DSH_KEY_P13=<env_account key>
NIUNIU_DSH_FALLBACK_CHAIN=[{"providerId":"niuniu-p12","modelId":"glm-5.1"},{"providerId":"niuniu-p13","modelId":"glm-5.1"}]
```

要求：

- 不写进 YAML、日志、Prompt、Pack。
- 每个 provider 独立 env 变量，避免多账号冲突。
- 自定义 provider 的 `apiKeyEnv` 统一以 `NIUNIU_DSH_KEY_` 开头。

### 5.4 模型库字段

DSH 自定义 provider 的模型条目需要 `contextWindow` / `maxTokens`，牛牛 `models` 表目前没有这两个字段。

设计：

- 给 `models` 增加 `context_window`、`max_output_tokens`、`api` 三个可空字段；
- SQLite / PostgreSQL 双 schema 同步；
- 模型库表单补充可选字段；
- 旧数据为空时使用保守默认值，并在生成配置时标记 `estimated`。

### 5.5 初始模型

- 主 provider 由 `ActiveProvider` 选择。
- 若主 provider 在 cooldown，自动选择组内下一个可用成员。
- 初始模型沿用 workspace 当前模型；模型库名用于 DSH `id` 映射。
- 通过 `session/set_config_option` 应用；不重建进程。

### 5.6 能力画像与每会话设置

`llm-pi-ai` 的厂商目录只在 route key 等于已知 provider id 时生效；牛牛为了多账号
fallback 使用 `niuniu-p<id>` 自定义路由，因此由 `sceneenv` 生成一份最小能力画像：

| 平台 | 协议 | 推理 | 视觉 | OpenAI 兼容开关 |
|---|---|---|---|---|
| 智谱 / GLM | anthropic-messages | 是 | 否 | 不适用 |
| 腾讯云 DeepSeek | openai-completions | 是 | 否 | `thinkingFormat: deepseek`、`supportsStore: false`、reasoning_content 回放 |
| 火山 ARK DeepSeek | openai-completions | 是 | 否 | 同上 |
| Kimi | openai-completions | 是 | 是 | `thinkingFormat: deepseek`、`supportsStore: false` |
| MiniMax | anthropic-messages | 是 | 否 | 不适用 |
| 官方 DeepSeek | 原生 llm-deepseek | 是 | Flash 支持 | 原生适配器 |
| Anthropic / OpenAI 官方 | anthropic / responses | 是 | 是 | OpenAI 使用 `thinkingFormat: openai` |

每会话（workspace）可在 chat-input 工具栏的 **DSH Agent 设置** 弹窗覆盖以下
`workspace_env`（保存后下一轮重启 DSH 进程生效）：

| 键 | 作用 |
|---|---|
| `NIUNIU_DSH_REASONING_EFFORT` | `off` / `low` / `high` / `max` |
| `NIUNIU_DSH_THINKING` | `enabled` / `disabled`（原生 DeepSeek 同时把 effort 锁到 off） |
| `NIUNIU_DSH_THINKING_FORMAT` | `auto` / `deepseek` / `qwen` / `zai` / `openai` 等 |
| `NIUNIU_DSH_MAX_OUTPUT_TOKENS` | 单次输出上限；原生与 pi-ai 路由都生效 |
| `NIUNIU_DSH_MAX_SWITCHES` | bridge 同轮最大 provider 切换次数 |
| `NIUNIU_DSH_CAP_VISION` | `auto` / `on` / `off` |
| `NIUNIU_DSH_CAP_REASONING` | `auto` / `on` / `off` |
| `NIUNIU_DSH_COMPACT_THRESHOLD` | 上下文压缩阈值百分比（1–99，生成 `compaction-basic.thresholdRatio`） |

这些设置参与 DSH backend 指纹：任一键变化都会在下一次 turn 前重启进程并重新生成
`cordis.patch.yml`。

---

## 6. 自动切换（核心）

### 6.1 现有机制为什么不够

牛牛现有 provider fallback：

1. 解析 CLI stdout 中的 429 文本；
2. `MarkProviderCooldown`；
3. kill 进程；
4. 重新 spawn；
5. 重跑同一条消息。

DSH ACP：

- stdout 是 JSON-RPC 帧，不包含裸 429 文本；
- provider 失败表现为 `session/prompt` reject；
- 失败后输入可能仍留在队列，直接重发有重复执行风险。

因此必须新增 DSH 专用 fallback。

### 6.2 方案：DSH 内部 fallback 链

牛牛生成 chain：

```text
niuniu-p12/glm-5.1  →  niuniu-p13/glm-5.1  →  niuniu-p14/glm-5.1
```

规则：

- 顺序来自 `group_position`；
- 过滤 `enabled=0`；
- 初始 chain 排除 cooldown 成员；
- 只包含与当前模型协议兼容的成员；
- 每个 step 限制最大切换次数，避免循环；
- 429 时遵守 `Retry-After`；
- 失败 provider 进入 bridge 内部冷却；
- 冷却结束后按策略切回主 provider。

### 6.3 实现：`niuniu-dsh-bridge` 插件

新增一个牛牛自有 DSH 插件（TypeScript 小包），随 DSH profile 以本地路径加载：

职责：

1. 读取生成的 fallback chain；
2. 在 DSH LLM 调用层拦截 `AUTH` / `QUOTA` / `RATE_LIMIT`；
3. 在同一个 step/turn 内切换到下一个 provider/model；
4. 写 provider 切换事件；
5. 读取 DSH `tokenUsage` 投影，写用量事件。

输出文件：

```text
<DSH_STATE>/usage.jsonl
<DSH_STATE>/provider-events.jsonl
```

事件示例：

```json
{"type":"provider_switch","sessionId":"...","turn":3,"from":"niuniu-p12","to":"niuniu-p13","reason":"RATE_LIMIT","at":"..."}
{"type":"usage","sessionId":"...","turn":3,"provider":"niuniu-p13","model":"glm-5.1","inputTokens":1200,"outputTokens":300,"cacheReadTokens":800,"cacheWriteTokens":0,"at":"..."}
```

牛牛在 `session/prompt` 返回后读取并：

- 写 `workspace_token_hourly` / `model_usage_hourly`；
- 按模型库费率计算成本；
- 调 `MarkProviderCooldown`；
- 在 UI 显示“已切换到备用 provider”。

### 6.4 备选方案

如果首期不实现自有插件：

- 临时锁定社区 `dsh-llm-fallbacks`，固定版本并做安全审计；
- 但它不解决用量桥，仍需读取 DSH projcache 或接受估算；
- 不建议作为长期核心依赖。

### 6.5 Host 侧兜底

仅作为安全网：

- bridge 不可用或 DSH 报 terminal provider error 时，牛牛记录错误并转 `attention`；
- 不自动重发同一条消息，避免重复执行；
- 用户可手动切换 provider 后继续。

---

## 7. 第 2 层：Harness 运行时

### 7.1 新后端

```text
server/internal/agentbackend/dsh/
```

实现标准 ACP：

- `Start`：spawn `dsh --profile acp`，注入 `DSH_HOME`、provider Key、权限环境。
- `initialize`。
- `session/new` 或 `session/resume`。
- 读取 `configOptions`，调用 `set_config_option`。
- `Prompt` → `session/prompt`。
- `Abort` → `session/cancel`。
- `Close` → `session/close` 后退出进程。
- `ResolvePermission` → 牛牛审批卡。

结构参考 `agentbackend/cursor`，事件映射参考 `handleNiuniuEvent` / `recordGooseCost`。

### 7.2 路由

修改：

- `adapter.Type` 增加 `TypeDSH`；
- `adapter.For` 返回 DSH marker adapter；
- `agentproxy.Send` 路由到 `runDSHBackendTurn`；
- 新增 `agentproxy/dsh_backend_exec.go`；
- `config.Agent` 增加 `DshCli`，默认：

```yaml
agent:
  dsh_cli:
    command: dsh
    args: ["--profile", "acp"]
```

### 7.3 DSH_HOME

每个 workspace 独立：

```text
~/.niuniu/users/<owner>/dsh/<workspaceID>/
  home/
    profiles/acp/
    storages/
    cordis.patch.yml
  state/
    usage.jsonl
    provider-events.jsonl
  bridge/
```

设置：

```text
DSH_HOME=.../home
NIUNIU_DSH_STATE=.../state
```

隔离理由：

- DSH 会话、投影缓存、插件都落在 DSH_HOME；
- 避免 `session/list` 跨 workspace 泄露；
- 删除 / 归档 workspace 时整体清理；
- 不污染 workspace 文件树。

### 7.4 会话恢复

复用 `workspaces.session_id`：

- 有 DSH sessionId 且 cwd 一致 → `session/resume`；
- session 不存在或 cwd 不一致 → 新建 session，并在 UI 提示上下文未恢复；
- DSH 会话日志只用于恢复 Agent 上下文；牛牛 DB 仍是消息与成本的事实源。

### 7.5 生命周期

- 一个 workspace 一个 DSH 进程；不在单进程内复用多 workspace。
- 空闲超时、workspace 停止、归档时 `session/close` + `Close`。
- 进程崩溃时由现有 DeadChecker / 重启逻辑处理；下一轮重新 Start。
- provider 配置变更（用户改绑定 / 组顺序 / 禁用）时，重启 DSH 后端重建 chain。

---

## 8. 权限

DSH 权限是“沙箱模式 + 审批策略”两个独立旋钮；`never` 是拒绝，不是自动放行。

| 牛牛模式 | DSH 组合 | 行为 |
|---|---|---|
| `plan` | `read-only` + `ask` | 只读；写操作由牛牛自动拒绝 |
| `default` | `workspace-write` + `ask` | 每个工具请求都要审批 |
| `acceptEdits` | `workspace-write` + `ask` | 牛牛自动允许编辑类工具，其余仍审批 |
| `bypassPermissions` | `danger-full-access` + `never` | 仅在牛牛隔离目录内使用 |
| `autohost` | `danger-full-access` + `never` | 无人值守 |

补充：

- DSH ACP 只提供 `allow-once` / `reject-once`；牛牛的“始终允许”白名单在 host 侧匹配并自动回复 allow。
- 权限模式改变需要重启 DSH 进程（沙箱预设是启动级配置）。
- 权限请求超时由牛牛权限服务返回 reject，不默认放行。
- 创造模式默认关闭；第三方插件安装默认禁止。

---

## 9. MCP 与场景

### 9.1 MCP

`session/new` 传入：

- `niuniu-mcp`（boards / data / memory / documents / inbox）；
- 场景声明的 MCP；
- 支持 stdio 与 HTTP，不支持 SSE。

复用 `mcpWriter.NiuniuMcpServer(...)`，与 cursor/goose 同构。

### 9.2 场景

- MCP 可以复用。
- Claude Skill / Plugin 不能平移到 DSH；首期不承诺。
- 场景 prompt 片段可以拼进 DSH persona 或任务前缀。
- DSH 插件只允许官方白名单；禁止自动安装。
- 创造模式默认关闭。

### 9.3 命名

- 新包：`agentbackend/dsh`。
- UI：`DeepSeek Harness`。
- 不新增 `harness` 包名，避免与 `server/internal/harness`（Gate 流水线）混淆。

---

## 10. 用量与预算

### 10.1 ACP 的缺口

`usage_update` 只有：

```json
{ "used": 12345, "size": 128000 }
```

`used` 是上下文压力，不是计费 token；ACP 不暴露 `inputTokens` / `outputTokens` / `cache*`。

因此必须通过 bridge 读取 DSH `tokenUsage` 投影。

### 10.2 Bridge 用量

Bridge 每轮写入：

- `inputTokens`
- `outputTokens`
- `cacheReadTokens`
- `cacheWriteTokens`
- provider / model / turn / sessionId

牛牛读取后：

- 写 `workspace_token_hourly`；
- 写 `model_usage_hourly`（`agent_cli='dsh'`）；
- 调 `recordProviderTokens`；
- 计算成本（若模型库有费率）。

### 10.3 预算

- 每轮开始前复用 `ModelBudgetChecker` 做 owner 硬上限检查。
- 轮后记账；单轮内可能超限，与现有 CLI 引擎一致。
- 如果 bridge 不可用：
  - DSH 仍可运行；
  - 用量标记 `estimated`；
  - UI 提示“用量未精确归因”；
  - owner 预算仍按最后一次已知值检查。

---

## 11. Schema / API / UI / 系统依赖

### 11.1 数据库

- `schema.sql` 与 `schema_postgres.sql` 的 `workspaces.cli_type`、`projects.default_cli_type` CHECK 增加 `dsh`。
- 新增 `migrateAllowDshCLIType`：
  - SQLite 复用 `migrateAllowCursorCLIType` 的 stored-DDL rebuild；
  - PostgreSQL 替换 CHECK 约束。
- `models` 增加 `context_window`、`max_output_tokens`、`api`。
- 无新增 DSH 专用表；会话 id 复用 `workspaces.session_id`。

### 11.2 前端

- `lib/cli-types.ts` 增加 `dsh`。
- 三语言新增 `dialogs.newWorkspace.cliType.dsh` 与 hint。
- 新建项目、新建会话、issue 内新建会话自动带出。
- 环境变量 Provider 预览的 CLI 列表增加 `dsh`（若提供 DSH 预览）。
- chat-input 工具栏新增 **DSH Agent 设置** 弹窗（`dsh-settings-dialog.tsx`）：
  推理档位 / 思考开关 / 思考协议 / 推理与视觉能力覆盖 / 最大输出 / 同轮切换次数 /
  上下文压缩阈值；
  读写 `workspace_env` 的 `NIUNIU_DSH_*` 键，仅影响当前会话。

### 11.3 系统依赖

- `toolNames` 增加 `dsh`。
- Node `^22.19 || >=24`。
- 安装提示：固定版本 `@deepseek-ai/dsh@<pinned>`，不使用 latest。
- Windows 需验证 DSH 本地沙箱；不满足时标记“实验性”。
- `dsh --version` 与预期版本不符时给出明确提示。

---

## 12. 失败与边界

| 场景 | 处理 |
|---|---|
| DSH 未安装 / Node 版本不符 | 启动失败，workspace `attention` |
| profile / patch 生成失败 | 不启动，返回明确错误 |
| `session/resume` cwd 不匹配 | 新建 session，提示上下文未恢复 |
| provider 全部不可用 | prompt 失败，转 `attention` |
| 429 / QUOTA | bridge 同 turn 切换；写 cooldown |
| MCP 启动失败 | 交互模式降级并显示 banner；autohost 失败 |
| 权限请求超时 | reject |
| DSH 进程崩溃 | 复用现有重启逻辑 |
| 用户改 provider 绑定 | 重启 DSH 后端，重建 chain |
| 归档 / 删除 workspace | 删除 DSH_HOME |
| DSH 升级 | 锁版本 + fake ACP 契约测试 |

---

## 13. 测试

### 13.1 后端

- fake DSH ACP 子进程，覆盖：
  - initialize / session/new / prompt / cancel / close；
  - configOptions + set_config_option；
  - request_permission allow / reject；
  - session/update 文本 / thinking / tool；
  - resume cwd 匹配与不匹配。
- fallback：
  - 主 provider 429 → 同 turn 切备用；
  - Retry-After 冷却；
  - 组内全部不可用；
  - 跨协议成员被过滤；
  - 切回主 provider。
- usage bridge：
  - 每轮 token 差值；
  - 去重；
  - 缺失时 estimated。

### 13.2 前端

- CLI 选择出现 `dsh`；
- 新建 dsh 会话；
- 权限卡；
- 模型 / provider 切换提示；
- 用量与预算展示。

### 13.3 集成

- 真实 DSH + DeepSeek 官方 provider 的端到端（受环境变量保护）。
- Windows / macOS / Linux 沙箱验证。

---

## 14. 实施任务（初版）

1. `agentbackend/dsh` 标准 ACP 后端 + fake 测试。
2. `TypeDSH`、adapter、Send 路由、`runDSHBackendTurn`。
3. `DshCli` 配置 + 默认命令/参数。
4. DSH_HOME 与 profile/patch 生成器。
5. provider snapshot + DSH provider 配置生成。
6. `session/new` configOptions + `set_config_option` 模型映射。
7. `niuniu-dsh-bridge`：
   - fallback chain；
   - 429 / Retry-After；
   - usage；
   - provider 事件。
8. cooldown / usage 事件回写牛牛。
9. 权限模式映射 + allowlist 自动应答。
10. niuniu-mcp + 场景 MCP 注入。
11. schema 迁移 + CLI 枚举 + 系统依赖 + 前端标签。
12. 会话恢复 / 清理 / 失败降级。
13. 测试、runbook、版本锁定。

---

## 15. 风险与待确认

| 风险 | 说明 | 缓解 |
|---|---|---|
| ACP 用量不完整 | 只有上下文压力，没有计费 token | 自研 bridge 读取 tokenUsage |
| DSH 预览版 | ACP / 插件 API 可能变化 | 锁版本 + 契约测试 |
| 自研 bridge 维护 | 需要跟随 DSH 插件 API | 最小职责、隔离包、版本门禁 |
| 模型库字段不足 | 缺少 contextWindow / maxTokens | 增加模型字段或使用保守默认 |
| 权限语义差异 | `never` 是拒绝，不是放行 | 明确映射 + host 自动应答 |
| 插件供应链 | 第三方 fallback 插件风险 | 优先自研；第三方需审计锁版本 |
| Windows 沙箱 | 可能只部分执行 | 实测，必要时标记实验性 |
| 双会话存储 | DSH 日志 + 牛牛 DB | 牛牛 DB 为事实源，DSH 仅恢复上下文 |

待确认：

1. 是否接受“bridge 插件”作为首期必需项；没有它预算只能估算。
2. ~~是否首期支持 `reasoning_effort` UI。~~ 已支持：见 §5.6。
3. 是否首期支持图片提示。
4. DSH 插件与场景的长期映射策略。
5. Windows 是否作为首发支持平台。

---

## 16. 验收标准

- [x] 可以创建、打开、归档 `cli_type=dsh` 的 workspace。
  验证：`TestDSHE2ECreateOpenArchive`（创建 → Send 打开 → 归档关闭进程并保留 DSH home 以便恢复）+ `TestDSHE2EDeleteCleanupBoundary`（删除只清理本 workspace 的 DSH home，兄弟目录与 owner 根文件保留）+ `TestWorkspaceDeleteCleansDSHHome`（service.Delete 接入该清理）。
- [x] DSH 使用牛牛 provider 的 base URL / Key / model，不存在 DSH 侧独立 Key。
  验证：`TestDSHE2EProviderUsesNiuniuKey` / `TestDSHE2EPrimaryModelSelected`（home 级 `cordis.patch.yml` 只有 `apiKeyEnv`，密钥仅经 `NIUNIU_DSH_KEY_P<id>` 环境变量注入；会话随后用 `session/set_config_option` 切到该 provider）。
- [x] 主 provider 429 时，同一 turn 内切换到组内备用 provider，上下文不丢。
  验证：`dsh-bridge/src/fallback.test.ts`（`withFallback` 的 RATE_LIMIT / AUTH / QUOTA 用例）+ `dsh-bridge/src/index.test.ts`（`re-dispatches the same request`）+ `TestDSHE2ESameTurnFallbackCooldown`（host 在同一轮应用 switch 事件且对话文本正常返回）。
- [x] 切换后牛牛记录 cooldown，下一轮按策略切回。
  验证：`TestDSHE2ESameTurnFallbackCooldown`（cooldown 生效时链首为备用，过期后恢复绑定主 provider）。
- [x] 每轮 token 用量写入牛牛统计，owner 预算能阻止下一轮。
  验证：`TestDSHE2EUsageAndBudget`（usage.jsonl → workspace_token_hourly / model_usage_hourly，estimated=0；预算耗尽后下一轮在启动 DSH 前被拒绝）。
- [x] `niuniu-mcp` 在 DSH 内可调用，能推进看板任务。
  验证：`TestDSHE2EMcpInjectedAndAdvanceCallable`（session/new 注入 niuniu-mcp + 实际调用 `advance_issue` 打到 `/mcp/issues/{id}/advance`）+ `TestAdvanceIssue_NoneColumn_PlainMove`（看板列移动语义）。
- [x] 权限请求显示牛牛审批卡，allow / reject / 超时行为正确。
  验证：`TestDSHE2EPermissionDecisions`（allow-once / reject-once / timeout 全部 fail-closed）+ `TestPermissionTimeoutRejects`。
- [x] DSH 进程重启后能按 `session_id` 恢复；cwd 不一致时安全降级。
  验证：`TestDSHE2EResumeAndCwdMismatchDegrade`（匹配 cwd 恢复 `sess-resume`；cwd 不一致新建会话并广播“上下文未恢复”提示）。
- [x] 未创建 dsh workspace 时现有引擎无行为变化。
  验证：`TestDSHE2ENonDshEnginesUnchanged`（7 个既有引擎 adapter 身份不变、默认 cli_type 仍为 claude、claude turn 不进入 DSH 分支）+ `go test ./internal/agentbackend/dsh ./internal/agentproxy ./internal/sceneenv ./internal/store ./internal/api -race` 全绿；`internal/service` 全量（1749 个用例）在默认 SQLite 驱动下 `NIUNIU_TEST_SQLITE_ONLY=1 go test ./internal/service -race` 通过，其中 DSH/预算/看板验收用例（`TestAdvanceIssue_*`、`TestBudget*`、`TestE2E_OwnerBudgetBlocksNewSessionThenRecovers`）另行 `-race` 通过。

实现覆盖核对（Task 15）：§2 目标/非目标、§3 ACP 契约、§4 架构与 DSH_HOME、§5 Provider 与模型、§6 fallback、§7 运行时/恢复、§8 权限、§9 MCP/场景、§10 用量/预算、§11 Schema/API/UI/系统依赖、§12 失败与边界、§13 测试，均已由实施计划 Task 1-15 落地；§15 的首期假设为 bridge 必需、图片提示按能力画像降级、场景只复用 MCP 与 prompt 片段、Windows 标记实验性；推理档位与能力覆盖已由 §5.6 的 Agent 设置弹窗接管。

---

## 17. 参考

- [DeepSeek Harness GitHub](https://github.com/deepseek-ai/deepseek-harness)
- [DSH ACP 包 README](https://raw.githubusercontent.com/deepseek-ai/deepseek-harness/master/packages/acp/acp/README.zh.md)
- [DSH headless README](https://raw.githubusercontent.com/deepseek-ai/deepseek-harness/master/packages/bundle/headless/README.md)
- [DSH Token 计量](https://deepseek-harness.github.io/deepseek-harness/reference/subsystems/token-meter)
- [DSH llm-pi-ai Provider 配置](https://github.com/deepseek-ai/deepseek-harness/blob/25d959aa085865f9d889e3a663ce018669258207/packages/llm/llm-pi-ai/README.zh.md)
- [DSH llm-deepseek 原生适配器](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/llm/llm-deepseek/README.zh.md)
- [DSH 权限预设](https://deepseek-harness.github.io/deepseek-harness/en/reference/subsystems/permission-presets.md)
- [ACP Prompt Turn 规范](https://agentclientprotocol.com/protocol/v1/prompt-turn)
- [dsh-llm-fallbacks（社区 fallback 插件，仅作对比）](https://github.com/omdsh-dev/dsh-llm-fallbacks)
