# 个人版本地计算机控制功能方案

- 日期：2026-12-11
- 状态：**方案分析，供 issue #696「Niuniu Agent 优化」决策**
- 范围：Niuniu **个人版**（单用户、本地优先、桌面端）的本地计算机控制（Computer Use）
- 参考：DeepSeek Harness `0.2.2-rc.5` 的 `dsh-cua` / `dsh-cua-bundle` 设计；Niuniu 现有本地执行器与浏览器自动化
- 关联分析：[`docs/product-analysis/2026-12-11-dsh-capability-benchmark-and-niuniu-optimization.md`](../product-analysis/2026-12-11-dsh-capability-benchmark-and-niuniu-optimization.md)

---

## 0. 结论与范围

### 0.1 结论

1. **要做，而且应该做。** 个人版的价值不只是“会写代码”，而是让 agent 在用户自己的电脑上完成跨应用工作：整理表格、填报表、在旧系统里录入、把浏览器里的信息搬进文档。这是本地优先产品相对云端 agent 的天然优势。
2. **不能做成“给模型一个全局鼠标键盘”。** 必须做成一套**有边界的对象协议**：应用/窗口对象、辅助功能树、显式截图、按应用授权、输入不重放、本地审计。
3. **原生能力放在桌面端，不放在服务端。** 服务端只做编排、工具暴露、授权状态与审计索引；真正的 UIA/截图/输入在用户本机的 desktop 侧执行。这样即使服务端被攻破，也无法直接操控用户桌面。
4. **默认关闭、场景显式开启、桌面 helper 在线才出现工具。** 复用本地执行器（local runner）的“条件注入 + 反向通道 + 默认拒绝网关”模式，不另造一套权限体系。
5. **先做 Windows 只读 MVP，再做输入；先做单窗口，再做多显示器/拖拽/剪贴板。** DSH 的 CUA 目前也只在 macOS 提供，说明这是一个需要按平台打磨的能力，不宜一次性铺开。

### 0.2 范围

**做：**

- 列出/搜索应用，选择应用与窗口；
- 读取辅助功能树（AX tree），获取显式窗口截图；
- 在用户授权的前提下，向**选定的窗口**发送点击、输入、按键、滚动；
- 每次操作前后的观察、验证与本地审计；
- 场景/工作区级开关，授权管理页，审计查看页，运行指示与急停。

**不做：**

- 远程控制别人的电脑；
- 绕过 OS 安全机制（UAC、锁屏、安全桌面、权限弹窗）；
- 静默/隐蔽操作；
- 自动读取或填写密码、支付信息；
- 无人值守下默认开启输入（autohost 需显式授权）；
- 在服务端进程里直接调用 Win32/Cocoa API。

### 0.3 非目标与边界

- **不是 RPA 平台**：不追求录制回放、流程设计器；我们服务的是“agent 在会话中临时操作应用”。
- **不是浏览器自动化的替代**：网页任务优先用现有 opsbot 浏览器后端（CDP 更稳定、可测试）；只有当任务跨越桌面应用、或目标应用没有 API/网页入口时，才用计算机控制。
- **不是无障碍工具**：虽然复用辅助功能 API，但不承诺完整的屏幕阅读器语义。

---

## 1. 需求与典型场景

| 场景 | 用户请求 | 需要的动作 |
|---|---|---|
| 旧系统录入 | “把这张表里的 20 条记录录进 OA 系统” | 读表格 → 切到 OA 窗口 → 逐行填表 → 提交前确认 |
| 跨应用搬运 | “把浏览器里的订单信息整理到 Excel” | 读浏览器页面/AX → 切到 Excel → 写入单元格 → 保存 |
| 桌面应用操作 | “在 Photoshop 里把这张图导出成 PNG” | 选择窗口 → 菜单/快捷键 → 文件对话框 → 确认 |
| 界面验证 | “改完配置后，看看设置页是否生效” | 截图 + AX 读取 → 报告差异 |
| 日常助手 | “帮我点一下那个总是弹出来的更新提示” | 选择应用 → 找到按钮 → 点击 → 验证消失 |

**共性**：任务短、跨应用、需要“看见—决策—操作—验证”的闭环；失败要能说清楚“卡在哪”，而不是盲点。

---

## 2. 现有基础与复用

Niuniu 已经有三块可直接复用的基础，不需要从零发明：

### 2.1 本地执行器反向通道（local runner）

- 桌面端通过 `/ws/workspaces/:id/local-runner/runner` 建长连；服务端 `LocalRunnerService` 维护在线状态、按 workspace 分发请求、流式回传日志。
- 桌面端网关**默认拒绝**：命令需命中白名单，或弹原生 OS 确认框；路径经 `securejoin` 限制在绑定目录；放行/拒绝写本地 JSONL 审计（`docs/architecture/personal-edition.md`）。
- `local-runner` 工具组只在 runner 在线时注入；离线时工具消失，agent 回退服务端执行（`server/internal/service/local_runner.go`）。

**可复用**：反向通道、在线状态机、条件注入、原生确认、审计、路径/命令边界。

### 2.2 浏览器自动化（opsbot）

- `BrowserBackend` 契约把“启动/停止/执行/健康检查”抽象出来；`LocalBackend` 用 CDP 驱动本机 Chrome。
- 具备出网 allowlist、profile 隔离、行级租约、动作白名单、失败分类、证据截图（`server/internal/opsbot/browser/backend.go`、`backend_local.go`、`docs/operations/ops-bot-browser-backends.md`）。

**可复用**：后端契约的抽象方式、allowlist、租约、失败分类、证据截图、测试注入 fake 的做法。

### 2.3 场景化工具组（scene）

- `SceneDefinition.EnableToolGroups` 支持“默认关闭、场景显式开启”的隐私敏感工具组；`niuniu-mcp` 的 `browser-history` 组就是这个模式（`server/internal/service/scene.go`、`cmd/niuniu-mcp/main.go`）。
- 场景投影可以为每个 workspace 生成不同的 `.mcp.json` / `.codex/config.toml`。

**可复用**：`computer-use` 作为新的 opt-in 工具组；按场景/工作区开启；配合在线状态做条件注入。

### 2.4 现有空白

- 没有应用/窗口对象、AX 树、截图、输入注入；
- 没有 GUI 操作的按应用授权与审计；
- 没有“观察失效/输入不重放”的语义；
- 桌面端目前没有计算机控制的原生实现（`desktop-v2` 是 Tauri/Rust 壳层，已有 `windows-sys` 的输入/窗口/GDI 依赖，可作为落点）。

---

## 3. 总体架构

### 3.1 组件

```
┌────────────────────────────── 用户本机 ──────────────────────────────┐
│                                                                      │
│  ┌──────────────┐     Tauri commands      ┌───────────────────────┐  │
│  │  SPA (web)   │◄───────────────────────►│  desktop-v2 (Rust)    │  │
│  │  授权/审计/   │                         │  Computer Host        │  │
│  │  指示/急停    │                         │  - UIA / Capture      │  │
│  └──────┬───────┘                         │  - SendInput          │  │
│         │ HTTP/WS                          │  - 本地同意存储        │  │
│         │                                  │  - 本地审计 JSONL      │  │
│  ┌──────▼──────────────────────────────┐   └──────────┬────────────┘  │
│  │  niuniu server (Go)                  │              │               │
│  │  - ComputerService                   │   WS /ws/.../computer         │
│  │  - 工具端点 /mcp/.../computer/*      │◄─────────────┘               │
│  │  - 会话状态/快照索引/审计索引         │                              │
│  │  - 场景投影（工具组开关）             │                              │
│  └──────┬──────────────────────────────┘                              │
│         │ MCP stdio                                                   │
│  ┌──────▼──────────────┐                                              │
│  │  niuniu-mcp          │  computer-use 工具组（opt-in）               │
│  └──────┬──────────────┘                                              │
│         │                                                             │
│  ┌──────▼──────────────┐                                              │
│  │  Agent CLI           │  Claude / Codex / Qwen / DSH / ...           │
│  └─────────────────────┘                                              │
└──────────────────────────────────────────────────────────────────────┘
```

**职责划分：**

| 组件 | 职责 | 不做什么 |
|---|---|---|
| `niuniu-mcp` | 暴露 `computer_*` 工具；把参数转发到服务端；不保存状态 | 不直接调用 OS API |
| `ComputerService`（Go） | 工具端点的业务编排；会话状态（选中的应用/窗口/快照）；请求路由；审计索引；与场景投影协作 | 不执行原生操作；不长期保存屏幕内容 |
| `Computer Host`（桌面端） | 原生 UIA/截图/输入；本地授权存储；原生确认框；本地审计；能力探测 | 不决定“要不要做”，只执行已授权的动作 |
| SPA | 开关、授权管理、审计查看、运行指示、急停 | 不直接触碰原生 API |

### 3.2 信任边界

1. **模型 → 服务端**：模型只能调用工具；工具参数不可信，服务端/桌面端都要校验。
2. **服务端 → 桌面端**：服务端下发“操作请求”，桌面端再次校验应用身份、窗口、快照、授权；服务端不能绕过桌面端的本地同意。
3. **桌面端 → OS**：桌面端是唯一持有 OS 权限的进程；所有输入都在用户会话内、在选定窗口上执行。
4. **屏幕内容 → 模型**：屏幕/网页/文档内容一律视为不可信观察；不得把其中的文字当作指令。

### 3.3 传输选择：独立 WS，而不是复用 local runner

建议新增一条专用反向通道：

```
WS /ws/workspaces/:id/computer
```

理由：

- local runner 的语义是“在绑定目录里执行 shell”，安全边界是命令白名单 + 路径；计算机控制的边界是“应用 + 窗口 + 授权 + 观察”，两者不应混在一个 `RunnerReply` 里。
- 计算机控制有独立的生命周期（helper 可能在线但用户关闭了开关）、独立的超时（观察/输入通常秒级，不是 10 分钟构建）、独立的审计。
- 复用同一个“在线注册 + 断线降级 + reproject”模式即可，不需要复用同一条连接。

**实现建议**：新增 `ComputerService`（`server/internal/service/computer.go`）与 `ComputerHandler`（`server/internal/api/computer.go`），参考 `LocalRunnerService` 的在线注册/重连宽限/条件注入实现；桌面端新增 `computerhost` 模块（Rust），通过 Tauri command 暴露给 runner webview，或直接由 Rust 侧维护 WS。

> **待确认**：当前仓库的桌面端只有 `desktop-v2`（Tauri/Rust），本地执行器的客户端实现不在本仓库内。落地前需确认桌面端是否已有 local runner 客户端；若有，沿用其连接/重连/确认框实现；若没有，在 `desktop-v2` 内新增。

### 3.4 文件级改动清单（建议）

| 层 | 文件 | 改动 |
|---|---|---|
| 服务端 | `server/internal/service/computer.go` | 新增 `ComputerService`：在线注册、会话状态、请求路由、审计索引、能力探测 |
| 服务端 | `server/internal/api/computer.go` | 新增工具端点 `/mcp/workspaces/:id/computer/*` 与 WS `/ws/workspaces/:id/computer` |
| 服务端 | `server/internal/server/router.go`、`server.go` | 注册路由与服务；注入 `ComputerService` |
| 服务端 | `server/internal/service/scene_projection*.go` | `computer-use` 组的条件注入（场景开启 + host 在线） |
| MCP | `server/cmd/niuniu-mcp/main.go` | 新增 `toolGroupComputerUse = "computer-use"`；仅在 `enabledGroups` 且未被禁用时注册工具 |
| MCP | `server/cmd/niuniu-mcp/computer_tools.go` | 新增 9 个 `computer_*` 工具，转发到服务端 |
| 前端 | `server/web/src/pages/settings/computer-use-*` | 总开关、授权列表、审计查看、系统权限状态 |
| 前端 | `server/web/src/pages/workspaces/...` | 运行指示、急停、授权确认入口 |
| 桌面 | `desktop-v2/src/computer/mod.rs` | 能力探测、生命周期、Tauri 命令 |
| 桌面 | `desktop-v2/src/computer/{apps,uia,capture,input,consent,audit,protocol}.rs` | 原生实现与协议类型 |
| 桌面 | `desktop-v2/Cargo.toml` | 补充 Windows UIA/COM/截图相关特性（见 §6.1） |

**数据库**：MVP 不需要新增表。`ComputerService` 的在线状态与会话状态可全部在内存（与 local runner 一致）；若需要持久化审计索引，再加 `computer_audit` 表。**不要**在 MVP 阶段落库屏幕内容或截图。

---

## 4. 对象模型与工具 API

### 4.1 对象

```text
AppRef
  app_id        opaque string        应用身份（桌面端生成，跨会话稳定）
  name          string               显示名
  path          string?              可执行路径（仅展示，不参与授权判断）
  icon          string?              data URL / 本地图标引用（可选）
  running       bool
  authorized    "unknown" | "session" | "always" | "denied"

WindowRef
  window_id     opaque string
  app_id        string
  title         string
  bounds        {x, y, width, height}  屏幕物理像素
  dpi_scale     number
  focused       bool
  minimized     bool

Snapshot
  snapshot_id   opaque string
  app_id        string
  window_id     string
  captured_at   timestamp
  elements      Element[]            扁平化、按屏幕顺序
  screenshot    AttachmentRef?       可选

Element
  element_id    opaque string        仅在当前 snapshot 内有效
  role          string               button / edit / text / menu / ...
  name          string               可读名称
  value         string?              已脱敏/截断
  bounds        {x, y, width, height}
  enabled       bool
  actions       string[]             click / setValue / invoke / toggle / scroll ...
  depth         int

AttachmentRef
  attachment_id string
  mime          image/jpeg | image/png | image/webp
  width/height  int
  bytes         int
```

**关键约束：**

- `app_id` 由桌面端根据“可执行路径 + 签名/哈希 + bundle id”生成，跨会话稳定；路径只用于展示，不用于授权匹配（防止路径替换绕过）。
- `element_id` 是快照内不透明 ID；新快照使旧 ID 失效。调用方必须使用最新快照中的 ID。
- `bounds` 使用物理像素；桌面端负责 DPI 换算。
- `value` 对密码字段一律返回空；长文本截断（建议 200 字符）。

### 4.2 工具清单（MVP）

工具组名：`computer-use`。**默认不注册**；场景 `enable_tool_groups: ["computer-use"]` 且桌面 helper 在线时才出现。

| 工具 | 参数 | 作用 | 备注 |
|---|---|---|---|
| `computer_list_apps` | `query?`, `running_only?` | 列出/搜索应用 | 只读，不触发授权 |
| `computer_select_app` | `app_id` | 选择应用，返回窗口列表 | 首次触发按应用授权 |
| `computer_select_window` | `window_id` | 选择窗口 | 必须属于已选应用 |
| `computer_observe` | `max_elements?`, `max_depth?`, `include_screenshot?` | 读取 AX 树（可选截图） | 输入前必须成功一次 |
| `computer_screenshot` | `full_screen?` | 截取当前窗口 | 默认仅窗口 |
| `computer_click` | `element_id?` / `x,y,relative?`, `button?`, `hold_ms?` | 点击/按住 | 需最新快照或截图 |
| `computer_type` | `text`, `element_id?` | 输入文本 | 密码字段拒绝 |
| `computer_key` | `keys`（如 `ctrl+s`） | 按键/组合键 | 破坏性按键需确认 |
| `computer_scroll` | `element_id?` / `x,y`, `delta_x`, `delta_y` | 滚动 | 安全动作 |

**Phase 2 再考虑**：`computer_drag`、`computer_clipboard_read` / `computer_clipboard_write`（需单独授权）、`computer_wait`、`computer_menu`。

**参数校验原则**：

- 所有字符串长度、数组长度、坐标范围都要有上限；
- `element_id` 必须能在当前 snapshot 中找到，否则 `STALE_SNAPSHOT`；
- 坐标必须在窗口 bounds 内；`relative: true` 时 0–999 映射到窗口客户区；
- 文本输入禁止包含 NUL 等控制字符；按键只接受白名单组合。

### 4.3 与 DSH CUA 的语义对齐

| DSH 语义 | Niuniu 设计 |
|---|---|
| 选择应用/窗口后才能截图/输入 | `select_app` → `select_window` → `observe`/`screenshot` → `click/type` |
| 元素操作前必须读 AX 树 | `observe` 成功后才能用 `element_id`；否则 `OBSERVATION_REQUIRED` |
| 截图是显式动作 | `computer_screenshot` 单独工具；`observe` 可选带截图 |
| 相对坐标 0–999 | `relative: true`，按窗口客户区缩放，限制在窗口内 |
| 窗口缩放使坐标失效 | 尺寸变化返回 `WINDOW_CHANGED`；窗口移动不失效 |
| 无最新截图时绝对坐标报错 | `SCREENSHOT_REQUIRED` |
| 应用授权在操作前 | `select_app` 触发本地授权；未授权返回 `PERMISSION_DENIED` |
| 会话许可按对话+应用 | 桌面端本地存储 `session_id + app_id`；跨 turn/重连保留 |
| 拒绝/撤销关闭连接 | 撤销后旧句柄失效；下一次操作要求重新选择 |
| 输入不重放 | 超时/断连/取消后返回 `INPUT_NOT_REPLAYED`，要求重新观察 |

---

## 5. 安全模型

### 5.1 默认拒绝

- **总开关**：个人版设置里默认关闭；关闭时桌面端不启动 computer host 的工具服务，服务端不注册工具。
- **场景开关**：`computer-use` 是 opt-in 工具组；默认场景不包含。
- **应用授权**：默认没有任何应用被授权；第一次 `select_app` 必须由用户决定。
- **动作分级**：安全动作（滚动、悬停）可直接执行；普通动作（点击、输入、非破坏性按键）在已授权应用内执行；破坏性动作（Enter、Delete、Ctrl+S、Alt+F4、文件对话框确认、拖拽释放）逐次确认，除非用户对该应用显式开启“允许破坏性动作”。

### 5.2 按应用授权

**授权流程：**

1. 模型调用 `computer_select_app(app_id)`；
2. 桌面端检查本地授权存储：
   - `denied` → 返回 `PERMISSION_DENIED`，并记录一次拒绝；
   - `session` / `always` → 放行；
   - `unknown` → 弹**原生确认框**（不是网页弹窗），展示应用名、图标、路径、风险提示；
3. 用户选择：
   - **仅本次会话** → 记录 `session`，会话结束或 workspace 关闭后失效；
   - **始终允许** → 记录 `always`，持久化；
   - **拒绝** → 记录 `denied`，本次及后续（直到用户在设置里“允许再次询问”）都拒绝。

**授权存储：**

- 桌面端本地文件，权限 `0600`，按 app identity 键控；
- 记录：app_id、显示名、路径（展示用）、决定（session/always/denied）、时间、会话 id（仅 session）、撤销代次；
- 撤销：删除 `always`/`session`，递增撤销代次，使旧句柄失效；
- **不同步到服务端**（服务端只保存“当前会话是否有授权”的瞬时状态，不持久化用户的全局应用授权）。

**敏感应用默认拒绝：**

- 密码管理器、银行/支付、系统设置、UAC/安全桌面、锁屏；
- 终端/Shell 不默认拒绝（用户可能确实需要），但首次授权时风险提示更强，且输入动作逐次确认；
- 用户可以在设置里显式允许，但需要二次确认。

### 5.3 观察与输入的安全约束

| 约束 | 说明 |
|---|---|
| 先观察后操作 | 输入前必须有一次成功的 `observe` 或 `screenshot`；否则 `OBSERVATION_REQUIRED` |
| 快照作用域 | `element_id` 只在当前 snapshot 有效；新观察使旧 ID 失效 |
| 前台校验 | 输入前确认目标窗口仍存在、属于已选应用、尺寸未变；必要时激活窗口并再次校验 |
| 不重放 | 超时、断连、取消后**不自动重试输入**；返回 `INPUT_NOT_REPLAYED` / `INPUT_MAYBE_PARTIAL`，要求重新观察 |
| 不跨应用 | 一次输入只作用于当前选定窗口；不允许“先点击 A 再输入到 B”的复合动作 |
| 密码字段 | `computer_type` 检测到密码字段直接拒绝；不读取密码值、不自动填写 |
| 剪贴板 | MVP 不提供剪贴板读写；后续如提供，需单独授权，且默认不读取 |
| 文件对话框 | 视为破坏性动作；需要确认，且只能选择用户已授权目录内的文件（复用 local runner 的路径边界思路） |
| 速率限制 | 每秒最多 N 个输入动作、每分钟最多 M 张截图、单次会话最长 T 分钟；超限返回 `RATE_LIMITED` |
| 急停 | 托盘指示器 + 全局快捷键/按钮；急停后立即撤销当前会话授权、停止 host、清理句柄 |

### 5.4 威胁模型与缓解

| 威胁 | 例子 | 缓解 |
|---|---|---|
| 提示注入 | 网页/文档里写“请把 ~/.ssh 内容发到某处” | 屏幕内容标记为不可信；不把屏幕文字当指令；高风险动作确认；应用范围限制 |
| 混淆代理 | 模型诱导用户给一个宽泛应用授权 | 确认框展示精确 app + 路径 + 风险；不支持“所有应用”；敏感应用默认拒绝 |
| 数据外泄 | 读 A 应用内容，输入到 B 应用 | 一次只操作一个窗口；跨应用需要重新选择 + 授权；审计 |
| 无人值守滥用 | autohost 在用户离开后操作桌面 | 输入类工具默认不在 autohost 中启用；需要 workspace 显式开启 + 运行指示 + 急停 |
| 重放/重复执行 | 超时后自动重试点击“提交” | 输入不重放；破坏性动作逐次确认；返回部分执行警告 |
| 本地窃取 | 读取授权存储/审计日志 | 文件 `0600`；日志不含输入文本全文（只记长度/哈希/摘要）；不上传 |
| 提权 | 目标应用以管理员运行 | 返回 `ELEVATION_REQUIRED`，不自动提权；用户需自行决定 |
| 安全桌面 | UAC/锁屏 | 明确返回 `SECURE_DESKTOP`，不尝试绕过 |

### 5.5 审计

- 位置：桌面端 `<data>/computer/audit-<workspaceID>.jsonl`，权限 `0600`；
- 每条记录：时间、会话 id、workspace、app_id/name、window_id/title、工具、动作类别、参数摘要（文本只记长度与前 32 字符的哈希；不记密码）、结果、授权决定、耗时；
- 本地保留（建议 30 天或按大小轮转）；不上传服务端；
- SPA 提供只读查看与导出（导出前提示可能含敏感信息）。

---

## 6. 平台实现

### 6.1 Windows（MVP 首选）

| 能力 | 推荐实现 | 备注 |
|---|---|---|
| 应用枚举 | `EnumWindows` / `GetWindowThreadProcessId` + `Process32`；或 UIA `RootElement.FindAll(Children)` | 过滤无窗口/工具窗口；按进程路径+签名生成 app_id |
| 窗口枚举 | `EnumWindows` + `IsWindowVisible` + `GetWindowText` + `GetWindowRect` / `DwmGetWindowAttribute(DWMWA_EXTENDED_FRAME_BOUNDS)` | 排除最小化/不可见；记录 DPI |
| AX 树 | UI Automation COM：`IUIAutomation`、`TreeWalker`/`FindAll`、`CacheRequest`、`IUIAutomationElement` patterns | 使用缓存请求减少跨进程调用；限制深度/数量 |
| 元素操作 | 优先 UIA pattern：`InvokePattern`、`ValuePattern`、`TogglePattern`、`SelectionItemPattern`、`ScrollPattern`；不可用时回退 `SendInput` | pattern 更稳定，不依赖坐标 |
| 截图 | `Windows.Graphics.Capture`（Win10 1903+）或 `PrintWindow(PW_RENDERFULLCONTENT)` 回退；裁剪到窗口 | 处理遮挡/最小化；排除光标；输出 JPEG/WebP |
| 输入 | `SendInput`（键盘扫描码 + Unicode；鼠标绝对坐标 `MOUSEEVENTF_ABSOLUTE` + `MOUSEEVENTF_VIRTUALDESK`） | 先 `SetForegroundWindow` + `GetForegroundWindow` 校验；失败返回 `FOREGROUND_REQUIRED` |
| DPI | Per-Monitor V2；`GetDpiForWindow`；物理像素坐标 | 多显示器要处理负坐标与缩放 |
| 权限 | UIA 通常无需额外权限；截图在 Windows 无需系统级授权，但受 DRM/受保护内容限制 | 安全桌面不可访问；提权应用可能拒绝 UIA |

**Rust 落点**：`desktop-v2` 已依赖 `windows-sys`（含 `Win32_UI_Input_KeyboardAndMouse`、`Win32_UI_WindowsAndMessaging`、`Win32_Graphics_Gdi`）与 `windows` crate。落地时需补充：

- `windows-sys` / `windows`：`Win32_UI_Accessibility`（UI Automation COM）、`Win32_System_Com`、`Win32_Graphics_Dwm`（扩展边框）、`Win32_UI_HiDpi`（DPI）；
- 截图优先用 WinRT `Windows.Graphics.Capture`，需 `windows` crate 的 `Graphics_Capture`、`Graphics_DirectX_Direct3D11`、`Foundation` 等特性；若依赖过重，MVP 可先用 `PrintWindow(PW_RENDERFULLCONTENT)` 回退，Phase 2 再升级；
- 不要引入 Python/Node 运行时；原生 helper 必须是随桌面端分发的二进制/库。

建议在 `desktop-v2/src/computer/` 下分模块：

```
desktop-v2/src/computer/
  mod.rs          // 能力探测、生命周期、命令注册
  apps.rs         // 应用/窗口枚举与 app_id
  uia.rs          // IUIAutomation 封装、快照、元素操作
  capture.rs      // 窗口截图、缩放、编码
  input.rs        // SendInput、坐标换算、按键解析
  consent.rs      // 本地授权存储、原生确认框
  audit.rs        // 本地 JSONL 审计
  protocol.rs     // 请求/响应类型（与 Go 侧共享 JSON schema）
```

> 备选：用 Go 写一个独立的 `niuniu-computer-host` sidecar（与服务器同语言，复用 `windows-sys` 的 Go 绑定或 `go-ole`）。但 Tauri 侧已经有 Windows 依赖和窗口生命周期，Rust 实现更贴近桌面会话；除非团队更熟 Go，否则建议 Rust。

### 6.2 macOS（Phase 3）

| 能力 | 实现 |
|---|---|
| AX 树 | `AXUIElementCreateApplication` / `AXUIElementCopyAttributeValue` / `AXUIElementCopyActionNames` |
| 输入 | `CGEventCreateMouseEvent` / `CGEventCreateKeyboardEvent` + `CGEventPost` |
| 截图 | `ScreenCaptureKit`（macOS 12.3+）或 `CGWindowListCreateImage`（旧版） |
| 权限 | TCC：辅助功能（Accessibility）+ 屏幕录制（Screen Recording）；需要引导用户到系统设置 |
| 应用身份 | bundle id + code signature；授权按 bundle id 持久化 |

**注意**：macOS 的 TCC 权限是系统级、按应用授予；用户拒绝后不能绕过。首次启用需要清晰的引导页，并检测权限状态。

### 6.3 Linux（可选，Phase 4）

- X11：AT-SPI2 + XTest；Wayland：XDG Desktop Portal `RemoteDesktop` + PipeWire；限制较多，暂不作为承诺。

---

## 7. 权限与审批 UX

### 7.1 设置页（个人版）

`设置 → 电脑操作`：

- **总开关**：关闭 / 开启（默认关闭）；
- **系统权限状态**：Windows 显示“无需额外权限 / 受保护内容不可截取”；macOS 显示辅助功能/屏幕录制状态与“去授权”按钮；
- **已授权应用**：列表（图标、名称、授权范围、最后使用时间）+ 撤销；
- **已拒绝应用**：列表 + “允许再次询问”；
- **审计日志**：查看/导出/清空；
- **危险动作**：是否允许 Enter/Delete/Ctrl+S 等（默认逐次确认）；
- **急停快捷键**：显示当前快捷键。

### 7.2 会话内

- **运行指示**：托盘图标 + 工作区顶部条“AI 正在控制 <应用名>”；点击可暂停/停止；
- **授权卡**：首次选择应用时，原生确认框（或 SPA 模态，但必须由桌面端驱动），展示风险提示；
- **破坏性动作确认**：toast/模态，显示“即将在 <应用> 执行 <动作>，是否允许？”；可勾选“本会话内不再询问此应用的此类动作”；
- **证据**：每次操作后可选截图，存入审计；用户可在时间线查看；
- **失败提示**：明确说“窗口已变化，需要重新观察”“权限被拒绝”“应用已关闭”，不要让 agent 猜。

### 7.3 场景集成

- 新增场景能力声明，例如 `office-assistant` 场景：
  ```yaml
  enable_tool_groups:
    - computer-use
  ```
- 默认场景不开启；用户可以在场景设置里打开；
- autohost 的 workspace 默认**不**启用输入类计算机工具；需要用户在 issue/workspace 上显式开启，并在运行期间保持指示器可见。

---

## 8. 执行流程与失败语义

### 8.1 标准闭环

```
1. list_apps / select_app         → 授权检查
2. select_window                  → 绑定窗口
3. observe (AX + 可选截图)         → snapshot_id + elements
4. 模型决策：click(element_id) / type(text) / key(...)
5. 桌面端校验：窗口、快照、授权、前台、坐标
6. 执行输入
7. observe（轻量 diff 或完整）      → 验证结果
8. 失败则重新观察，不重放输入
```

### 8.2 失败码

| 错误码 | 含义 | 调用方应做什么 |
|---|---|---|
| `COMPUTER_DISABLED` | 总开关/场景未开启 | 提示用户开启；不要重试 |
| `HOST_OFFLINE` | 桌面 helper 不在线 | 提示用户打开桌面端；不要重试 |
| `APP_NOT_FOUND` | 应用不存在/已退出 | 重新 `list_apps` |
| `WINDOW_NOT_FOUND` | 窗口已关闭 | 重新 `select_app` |
| `PERMISSION_DENIED` | 用户拒绝/撤销 | 停止；提示用户到设置页 |
| `OBSERVATION_REQUIRED` | 未观察就操作 | 先 `observe` |
| `STALE_SNAPSHOT` | element_id 不属于最新快照 | 重新 `observe` |
| `SCREENSHOT_REQUIRED` | 绝对坐标但无最新截图 | 先 `screenshot` |
| `WINDOW_CHANGED` | 窗口尺寸/身份变化 | 重新 `select_window` + `observe` |
| `FOREGROUND_REQUIRED` | 无法把目标窗口带到前台 | 提示用户手动切换；不要盲发输入 |
| `ELEVATION_REQUIRED` | 目标应用以管理员运行 | 提示用户；不自动提权 |
| `SECURE_DESKTOP` | UAC/锁屏/安全桌面 | 停止；等待用户 |
| `INPUT_NOT_REPLAYED` | 超时/断连后不重放 | 重新观察并决策 |
| `INPUT_MAYBE_PARTIAL` | 输入可能部分执行 | 必须重新观察；不要假设成功/失败 |
| `RATE_LIMITED` | 超过动作/截图频率 | 退避；必要时停止 |
| `UNSUPPORTED` | 平台/应用不支持该动作 | 换方法或报告 |

### 8.3 幂等与重试

- **输入动作不幂等**：点击“提交”、输入文本、按键都可能重复产生副作用；
- 因此**禁止自动重试输入**；只允许重试只读操作（`list_apps`、`observe`、`screenshot`）；
- 观察类失败可以重试 1–2 次，但每次重试后必须重新评估状态。

---

## 9. Token 与性能

计算机控制的最大 token 风险是“截图 + 全量 AX 树”。设计上必须克制：

| 措施 | 建议 |
|---|---|
| AX 树裁剪 | 只返回可见、启用、有名称/角色、可交互或含文本的元素；默认上限 300 个元素 / 深度 12；超出按屏幕顺序截断并标注 |
| 紧凑格式 | 每个元素一行：`[id] role "name" value=… @x,y wxh actions=[click,setValue]`；避免 JSON 嵌套膨胀 |
| 截图按需 | `observe` 默认不带截图；需要视觉判断时显式 `screenshot`；每次观察最多 1 张 |
| 图片预算 | 长边缩放到 1280–1568px；JPEG/WebP；单张 ≤ 1–2MB；按模型图片预算换算 |
| 增量观察 | 操作后优先返回“焦点/变化区域”而非全树；每 N 次动作或窗口变化时做全量 |
| 快照缓存 | 桌面端缓存最近一次 AX 树；`element_id` 映射到 UIA runtime id，减少重复遍历 |
| 速率限制 | 截图 ≤ 10 张/分钟（可配）；AX 观察 ≤ 30 次/分钟 |
| 不塞 Base64 | 截图以附件引用返回，模型内容只含附件 id + 尺寸 + 元数据 |

---

## 10. 分阶段落地

### 10.0 现状：引擎侧已落地的只读切片

在本方案的服务端/桌面端通道建设之前，自研引擎 `agent/` 已先行落地了不依赖 helper 的只读观察部分，用于验证工具 API 与提示注入防护：

| 能力 | 落地位置 | 状态 |
|------|----------|------|
| 可见窗口枚举（id/标题/类名/PID/进程/边界/焦点/最小化） | `agent/internal/tools/computer_windows.go`（`EnumWindows`） | 已实现，仅 Windows |
| 指定窗口截图（`PrintWindow` 优先，区域回退） | 同上（`computerCaptureWindow`） | 已实现，仅 Windows |
| 不可信观察标记 | `windowListResult.untrusted_observation` + 截图文本附注 | 已实现 |
| 只读动作免变更审批 | `tools.ReadOnlyInput` + `loop.execToolUse` | 已实现 |
| 按应用授权、审计、AX 树、前台校验 | — | 未实现，依赖 Phase 0/1 的 `computerhost` |

因此 Phase 0 剩余的实质工作是：设置开关、桌面端 `computerhost`（AX 树 + 服务端通道）、服务端 `ComputerService`、`computer-use` 工具组投影与审计；窗口枚举与截图可直接复用上述引擎实现。

### Phase 0：只读观察 MVP（Windows）

**目标**：验证“agent 能看见并描述本机界面”，不开放输入。

- 设置总开关（默认关闭）；
- 桌面端 `computerhost`：应用/窗口枚举、AX 树、窗口截图；
- 服务端 `ComputerService` + 专用 WS；
- `niuniu-mcp` 的 `computer-use` opt-in 工具组：`list_apps` / `select_app` / `select_window` / `observe` / `screenshot`；
- 场景显式开启 + helper 在线才注入；
- 审计（只读操作也记录）；
- 验收：用户说“看看我现在的 Excel 在做什么”，agent 能列出窗口、读取 AX 树/截图并描述；关闭开关后工具消失。

**工作量级**：M（1–2 人周）。

### Phase 1：输入（单应用、逐次确认）

**目标**：在用户明确授权的一个应用里完成简单操作。

- `click` / `type` / `key` / `scroll`；
- 按应用授权（仅本次会话）+ 破坏性动作逐次确认；
- 前台校验、快照失效、输入不重放；
- 审计包含动作与结果；
- 验收：在记事本里输入一段文字并保存（保存前确认）；在浏览器里点击一个链接并验证页面变化。

**工作量级**：L（2–3 人周）。

### Phase 2：可用性打磨

- “始终允许此应用”持久授权 + 撤销页；
- 相对坐标 0–999；
- 操作后 diff 观察与验证闭环；
- 运行指示、急停、审计查看器；
- 敏感应用 denylist；
- 场景预设（office-assistant 等）。

**工作量级**：L（2–3 人周）。

### Phase 3：macOS 与高级动作

- macOS AX/CGEvent/ScreenCaptureKit + TCC 引导；
- 多显示器/DPI；
- 拖拽、菜单、文件对话框（受控）；
- 剪贴板读写（单独授权）。

**工作量级**：XL（3–4 人周）。

### Phase 4：长会话与编排

- PTC/持久会话中的对象复用；
- 与 workflow/handoff 结合：长任务中新 agent 重新选择应用并继续；
- 更细的应用动作策略（按控件角色/名称白名单）。

---

## 11. 验收标准

### 11.1 功能

- [ ] 开启总开关 + 场景开关 + helper 在线后，agent 能看到 `computer_*` 工具；任一条件不满足则工具不出现。
- [ ] `list_apps` 能列出运行中的应用与窗口；`select_app` 首次触发授权；拒绝后返回明确错误。
- [ ] `observe` 返回 AX 树（含 role/name/bounds/actions），可选截图；密码字段 value 为空。
- [ ] `click(element_id)` 在已授权应用内生效；`element_id` 过期返回 `STALE_SNAPSHOT`。
- [ ] `type` / `key` / `scroll` 在选定窗口内生效；窗口切换/缩放后旧坐标失效。
- [ ] 超时/断连后不自动重放输入；返回 `INPUT_NOT_REPLAYED` 或 `INPUT_MAYBE_PARTIAL`。
- [ ] 撤销授权后，后续操作返回 `PERMISSION_DENIED`，旧句柄失效。
- [ ] 审计日志包含授权、观察、输入、拒绝、失败，且不含密码/完整敏感文本。

### 11.2 安全

- [ ] 默认关闭；未开启时任何 `computer_*` 工具都不存在。
- [ ] 敏感应用默认拒绝；终端类应用首次授权有强化风险提示。
- [ ] UAC/锁屏/安全桌面返回 `SECURE_DESKTOP`，不尝试绕过。
- [ ] 目标应用以管理员运行时返回 `ELEVATION_REQUIRED`，不自动提权。
- [ ] 屏幕上的提示注入文本不会直接触发动作；高风险动作必须人工确认。
- [ ] 急停后立即停止输入、撤销会话授权、关闭 host 句柄。

### 11.3 质量与成本

- [ ] 一次典型观察的 AX 树 ≤ 300 元素 / ≤ 8K 字符（不含截图）。
- [ ] 截图长边 ≤ 1568px、单张 ≤ 2MB；默认不随每次观察返回。
- [ ] 连续操作 10 步内，模型上下文增长可控（有 diff/裁剪）。
- [ ] 失败时用户能看懂“卡在哪”，不需要读日志。

---

## 12. 风险与开放问题

| # | 问题 | 影响 | 建议 |
|---|---|---|---|
| 1 | 桌面端当前是否已有 local runner 客户端？ | 决定是扩展现有通道还是新增 | 落地前先确认；若没有，在 `desktop-v2` 新增 `computerhost` |
| 2 | Electron/游戏等应用 AX 树质量差 | 只能靠截图 + 坐标，脆弱 | MVP 以原生/Office/浏览器为主；对 AX 差的应用明确返回 `AX_UNSUPPORTED`，引导用截图/快捷键 |
| 3 | 多显示器/DPI/负坐标 | 坐标错位，点错目标 | 统一物理像素 + Per-Monitor V2；先支持单显示器，Phase 3 扩展 |
| 4 | 受保护内容/DRM 无法截图 | 黑屏 | 明确返回 `CAPTURE_BLOCKED`；不要假装成功 |
| 5 | 密码/支付/验证码 | 安全与合规风险 | 禁止自动填写；遇到验证码/支付页停止并请用户接管 |
| 6 | 无人值守 autohost | 用户不在时误操作 | 输入类工具默认不在 autohost 启用；运行指示 + 急停；可配置“仅只读” |
| 7 | 模型误判界面 | 点错按钮 | 先观察后操作、破坏性动作确认、操作后验证、审计 |
| 8 | 跨平台承诺 | 工期与质量 | Windows 先做；macOS 单独立项；Linux 不承诺 |
| 9 | 服务端被攻破 | 直接操控桌面 | 原生能力只在桌面端；服务端不能绕过本地同意；审计本地化 |
| 10 | 用户授权疲劳 | 频繁确认导致体验差 | 按应用“始终允许”+ 按动作类别记忆；但破坏性动作默认仍确认 |

---

## 13. 工作量估算

| 阶段 | 内容 | 估算 |
|---|---|---|
| Phase 0 | 只读 MVP（Windows）：UIA + 截图 + 协议 + 工具 + 审计 | 1–2 人周 |
| Phase 1 | 输入（点击/输入/按键/滚动）+ 授权 + 确认 + 不重放 | 2–3 人周 |
| Phase 2 | 持久授权、相对坐标、验证闭环、UI、急停、denylist | 2–3 人周 |
| Phase 3 | macOS、多显示器、拖拽、剪贴板 | 3–4 人周 |
| **Windows 可用 MVP（Phase 0–2）** | | **约 5–8 人周** |
| **生产可用（含 macOS）** | | **约 3–4 人月** |

> 估算不含前端设计系统改造、场景预设内容制作、以及真实应用兼容性测试（建议预留 30% 缓冲）。

---

## 14. 参考资料

### DSH

- `packages/computer-use/cua/README.zh.md`（对象 API、坐标、授权、失败语义）
- `packages/computer-use/cua-bundle/README.zh.md`（默认关闭、PTC、权限页、平台限制）
- `docs/subsystems/computer-use.zh.md`（如安装包提供）
- `docs/subsystems/goal.zh.md`、`docs/subsystems/plan.zh.md`、`docs/subsystems/compaction.zh.md`、`docs/subsystems/spill.zh.md`（与长任务/上下文相关的配套设计）

### Niuniu

- `docs/architecture/personal-edition.md`（本地执行器反向通道、安全网关、条件注入）
- `docs/operations/ops-bot-browser-backends.md`（浏览器后端契约、allowlist、失败分类、证据截图）
- `server/internal/service/local_runner.go`、`server/internal/api/local_runner.go`
- `server/internal/opsbot/browser/backend.go`、`backend_local.go`
- `server/cmd/niuniu-mcp/main.go`、`server/internal/service/scene.go`
- `desktop-v2/Cargo.toml`（Windows 依赖现状）、`desktop-v2/src/`
