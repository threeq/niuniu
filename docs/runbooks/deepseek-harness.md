# DeepSeek Harness（DSH）运维手册

对应设计：`docs/superpowers/specs/2026-12-03-deepseek-harness-acp-integration-design.md` §11.3、§12、§13.3
对应计划：`docs/superpowers/plans/2026-12-03-deepseek-harness-acp-integration-implementation.md` Task 14
对应实现：`server/internal/service/system_deps.go`（依赖探测与固定版本）、`server/internal/agentbackend/dsh/`（ACP 运行时）、`server/internal/sceneenv/provider_dsh.go`（provider 展开）

本手册面向运维/发布负责人，目标是在一台干净机器上独立完成：安装 DSH、校验版本、绑定 provider、跑通首次会话、设置权限模式，并排查常见故障。

---

## 1. 版本与平台基线（必须锁定）

| 项目 | 要求 |
|---|---|
| DSH npm 包 | `@deepseek-ai/dsh` |
| DSH 固定版本 | `0.2.2-rc.5`（`DshPinnedVersion`） |
| Node.js | `^22.19 || >=24`（即 22.19+ 或 24+；不含 Node 23） |
| 包管理器 | npm（随 Node 安装） |
| Windows 沙箱 | **实验性**：DSH 本地沙箱在 Windows 上可能只能部分执行，见 §7.5 |

规则：

- 安装/升级一律使用固定版本，**禁止 `latest`**。
- 升级 DSH 必须同时更新代码中的 `DshPinnedVersion`、fake ACP 契约测试和本手册，并重新走一次 §8 验收。
- 系统依赖页的 dsh 行会显示固定安装命令和 Node 版本要求；两者都由后端 `install_hint` / `node_requirement` 提供。

---

## 2. 安装 DSH

### 2.1 检查 Node

```bash
node --version
```

要求输出 `v22.19.0` 及以上（22.x），或 `v24.0.0` 及以上。若低于要求，先升级 Node 再继续。

### 2.2 安装固定版本

```bash
npm install -g @deepseek-ai/dsh@0.2.2-rc.5
```

也可以在「设置 → 系统依赖」页面点击 dsh 行的一键安装；后端执行的是同一条固定版本命令。

### 2.3 校验版本

```bash
dsh --version
```

输出中必须包含 `0.2.2-rc.5`（例如 `0.2.2-rc.5` 或 `dsh 0.2.2-rc.5`）。版本不符时，系统依赖页会给出可读错误，并附带升级命令。

### 2.4 校验 ACP 入口

```bash
dsh --profile acp --help
```

只要命令能被解析、没有 `unknown profile` / `command not found` 即可。牛牛实际通过 stdio 启动 `dsh --profile acp`。

---

## 3. 系统依赖页行为

进入「设置 → 系统依赖」，dsh 行应展示：

- 安装/升级命令：`npm install -g @deepseek-ai/dsh@0.2.2-rc.5`
- Node 要求：`^22.19 || >=24`
- 已安装但版本不符时的红色错误（期望版本、当前版本、升级命令）
- Node 不满足要求时的错误（当前 Node 版本）
- 未安装时可一键安装；安装后点击「重新检测」刷新

后端探测逻辑（`SystemDepsService.Probe`）会：

1. `LookPath("dsh")` 与 `dsh --version`；
2. 解析 semver 并与 `DshPinnedVersion` 精确比较；
3. 读取 node 行版本并校验 `^22.19 || >=24`；
4. 把 `install_hint`、`pinned_version`、`node_requirement`、`version_ok`、`version_error` 一起返回给前端。

---

## 4. Provider 绑定

### 4.1 在牛牛中配置 provider 与账号

1. 「设置 → 环境变量 → Providers」新增或确认 provider：
   - `base_urls`：对应协议的 base URL
   - `model`：模型 ID
   - `group_name` / `group_position`：需要组内自动切换时填写
   - `enabled`
2. 「设置 → 环境变量 → Accounts」为 provider 绑定 API Key。
3. 在 workspace 上选择 `env_provider_id`（单 provider）或 `env_provider_group`（provider 组）。

### 4.2 协议映射

牛牛协议到 DSH `api` 的映射是固定的：

| 牛牛协议 | DSH `api` |
|---|---|
| `anthropic` | `anthropic-messages` |
| `codex` | `openai-responses` |
| `openai` | `openai-completions` |

只有能为当前模型提供对应协议的组内成员才会进入 fallback chain；跨协议不会盲目切换。

### 4.3 DSH 侧不保存 Key

- 每个 provider 生成一个 `niuniu-p<id>` 条目，`apiKeyEnv` 固定为 `NIUNIU_DSH_KEY_P<id>`。
- API Key 只通过子进程环境注入；不写入 YAML、日志、Prompt、Pack。
- 每个 workspace 使用独立的 `DSH_HOME`：

```text
~/.niuniu/users/<owner>/dsh/<workspaceID>/
  home/                 # DSH_HOME
    profiles/acp/
    storages/
  state/
    usage.jsonl
    provider-events.jsonl
  bridge/
  patch.yml
```

- `patch.yml` 由牛牛生成（provider、模型、fallback chain），不要手工修改；改 provider 绑定后牛牛会重启 DSH 后端并重建 chain。
- 归档/删除 workspace 时，整个 DSH_HOME 会被清理。

### 4.4 校验绑定

启动一次 dsh workspace 会话后检查：

```bash
cat ~/.niuniu/users/<owner>/dsh/<workspaceID>/patch.yml
```

- `providers` 中出现 `niuniu-p<id>`；
- `apiKeyEnv` 为 `NIUNIU_DSH_KEY_P<id>`；
- `fallback` 顺序与 provider 组顺序一致；
- 文件权限应为 `0600`，内容中没有明文 Key。

---

## 5. 首次会话

1. 新建 workspace，引擎选择 **DeepSeek Harness (dsh)**（`cli_type=dsh`）。
2. 选择模型；模型必须来自已绑定 provider 的模型库。
3. 打开会话，发送一条最小 prompt，例如：`请只回复 OK`。
4. 预期过程：
   - 牛牛生成 DSH_HOME / patch.yml；
   - spawn `dsh --profile acp`；
   - 完成 ACP `initialize`、`session/new`；
   - 通过 `configOptions` 应用模型；
   - 返回消息，并在用量统计中写入 token。
5. 检查 `state/usage.jsonl` 是否产生记录；若 conversation 报错但进程已启动，先看 §7.4 / §7.6。

会话恢复：有 `session_id` 且 cwd 一致时走 `session/resume`；session 不存在或 cwd 不一致时新建会话，并提示上下文未恢复。

---

## 6. 权限模式

DSH 的权限是「沙箱模式 + 审批策略」两个独立旋钮。`never` 表示拒绝，不是自动放行。

| 牛牛模式 | DSH 组合 | 行为 |
|---|---|---|
| `plan` | `read-only` + `ask` | 只读；写操作由牛牛自动拒绝 |
| `default` | `workspace-write` + `ask` | 每个工具请求都要审批 |
| `acceptEdits` | `workspace-write` + `ask` | 牛牛自动允许编辑类工具，其余仍审批 |
| `bypassPermissions` | `danger-full-access` + `never` | 仅在牛牛隔离目录内使用 |
| `autohost` | `danger-full-access` + `never` | 无人值守 |

注意：

- 权限模式改变需要重启 DSH 进程（沙箱预设是启动级配置）。
- 权限请求超时、取消、拒绝一律映射为 `reject-once`。
- 「始终允许」白名单在牛牛 host 侧匹配，DSH 侧仍回复 `allow-once`。

---

## 7. 故障排查

### 7.1 DSH 未安装

现象：系统依赖页 dsh 行显示「未安装」；创建 dsh workspace 后会话启动失败。

处理：

```bash
npm install -g @deepseek-ai/dsh@0.2.2-rc.5
dsh --version
```

然后回到系统依赖页点击「重新检测」。

### 7.2 Node 版本不符

现象：dsh 行显示 `Node.js 版本不符：需要 ^22.19 || >=24，当前 vX.Y.Z`。

处理：升级 Node 到 22.19+ 或 24+，确认 `node --version` 后重新检测。Node 23 也在不支持范围内。

### 7.3 DSH 版本不符

现象：dsh 行显示 `DSH 版本不符：需要 0.2.2-rc.5，当前 ...`。

处理：

```bash
npm install -g @deepseek-ai/dsh@0.2.2-rc.5
```

不要用 `npm update -g` 或 `@latest`，那会绕过版本锁定。

### 7.4 429 / QUOTA

- 主 provider 返回 429/额度错误时，`niuniu-dsh-bridge` 会在**同一 turn** 内切换到组内下一个可用 provider，上下文不丢。
- 牛牛记录 cooldown，下一轮按策略切回。
- 检查 `state/provider-events.jsonl` 中是否有 `fallback` / `cooldown` 事件。
- 若所有 provider 都不可用：prompt 失败，workspace 转为 `attention`。检查 provider 的 Key、余额、`cooldown_until` 和组顺序。

### 7.5 MCP 启动失败

- 交互模式：DSH 会降级为不带 MCP 的 `session/new`，并在会话中显示 banner；牛牛工具暂不可用。
- autohost：直接失败，避免无人值守时静默失去工具。
- 排查：
  1. 查看 workspace 的 `.mcp.json` 是否生成；
  2. 手动执行 `niuniu-mcp` 确认二进制可用；
  3. 检查场景是否提供了不支持的 SSE transport（DSH 不支持 SSE）；
  4. 修复后重新打开会话。

### 7.6 Windows 沙箱（实验性）

- Windows 上 DSH 的本地沙箱可能只部分执行，暂标记为「实验性」。
- 首次在 Windows 验证时，请在**独立测试 workspace** 中依次验证：
  - `plan`：写文件被拒绝；
  - `default`：写文件弹出审批卡；
  - `bypassPermissions`：仅在隔离目录内可用。
- 若沙箱行为不符合预期，不要在生产 workspace 使用 `bypassPermissions`；优先在 WSL / Linux / macOS 上运行，或等待 DSH 修复后重新验收。

### 7.7 DSH 进程崩溃

- 复用牛牛现有 DeadChecker / 重启逻辑；下一轮会重新 `Start`。
- 查看会话日志与 `state/` 下的文件；确认 `dsh --version` 仍为固定版本。
- 连续崩溃时先停用该 workspace 的 dsh 引擎，回退到其他引擎，避免影响看板任务。

### 7.8 会话恢复失败

- `session/resume` 的 cwd 必须与原始会话一致。
- cwd 不一致或 session 不存在时，牛牛会新建 session 并提示上下文未恢复；这是安全降级，不是故障。

### 7.9 profile / patch 生成失败

- provider 为空、provider ID 非法、base URL / model 缺失、fallback 引用了未知成员时，牛牛不会启动 DSH，并返回明确错误。
- 按错误提示修复「设置 → 环境变量」中的 provider / 账号 / 组配置后重试。

### 7.10 归档 / 删除 workspace

- 归档或删除 workspace 会删除对应 `~/.niuniu/users/<owner>/dsh/<workspaceID>/`。
- 如需保留排查现场，请先备份 `state/` 与 `patch.yml`（注意其中可能包含 provider 名称，但不含明文 Key）。

### 7.11 niuniu-dsh-bridge 缺失 / 用量 estimated

`niuniu-dsh-bridge` 负责同 turn provider 切换、精确 token 用量和 provider 事件。**bridge 缺失不是致命错误**：会话仍会运行，但自动切换不可用，用量会以 `estimated=1` 记录。

排查步骤：

1. 确认 bridge 源存在：仓库根目录下应有 `dsh-bridge/src/index.ts`；也可以用 `NIUNIU_DSH_BRIDGE_SRC` 指向自定义目录。
2. 确认 bridge 已装入当前 workspace 的 profile：

   ```bash
   ls ~/.niuniu/users/<owner>/dsh/<workspaceID>/bridge
   ls ~/.niuniu/users/<owner>/dsh/<workspaceID>/home/profiles/acp
   ```

   正常应看到 `niuniu-dsh-bridge`，并且 profile 的 `cordis.patch.yml` 中注册了该插件。
3. 查看 bridge 输出：

   ```bash
   cat ~/.niuniu/users/<owner>/dsh/<workspaceID>/state/usage.jsonl
   cat ~/.niuniu/users/<owner>/dsh/<workspaceID>/state/provider-events.jsonl
   ```

   若没有文件或没有本轮记录，而会话仍成功，说明本次用量走了 estimated 路径。
4. 重新生成 DSH_HOME：重启该 workspace 的 DSH 后端（例如切换 provider 绑定或停止后重开会话），让牛牛重新复制 bridge 并写入 profile。
5. 若 bridge 已存在但加载失败：
   - 确认 `dsh --version` 仍为固定版本 `0.2.2-rc.5`，不要用 `latest` 绕过插件 API 差异；
   - 查看 DSH 启动日志中的插件加载错误；
   - bridge 与当前 DSH 插件 API 不兼容时，回退到固定版本 DSH，或暂时把该 workspace 切回其他引擎。

影响范围：

- 429/QUOTA 时不会自动切换 provider，可能直接转 `attention`；
- 用量为估算值，预算仍按估算值拦截/告警，但不保证与实际计费 token 一致。

---

## 8. 发布验收清单

在干净环境逐项执行：

```bash
node --version                       # 22.19+ 或 24+
npm install -g @deepseek-ai/dsh@0.2.2-rc.5
dsh --version                        # 包含 0.2.2-rc.5
```

- [ ] 系统依赖页 dsh 行显示固定安装命令与 Node 要求。
- [ ] 手动改成其他版本后，页面显示版本不符错误与升级命令。
- [ ] Node 降到 22.18 后，页面显示 Node 版本不符错误。
- [ ] 创建 dsh workspace 能完成首次会话并写入用量。
- [ ] provider 429 时同 turn 切换成功，cooldown 有记录。
- [ ] 权限卡 allow/reject/超时行为符合 §6。
- [ ] Windows 沙箱验证结论已记录；不满足时保持「实验性」标记。

相关自动化测试：

```bash
cd server
go test ./internal/service -run TestDshSystemDepHint -v
go test ./internal/service -run 'TestDshSystemDep|TestNodeSatisfiesDshRequirement|TestInstall_DshUsesPinnedNpmVersion' -v
```
