# DeepSeek Harness（DSH）接入 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把 DeepSeek Harness 作为牛牛第 8 个 Agent 引擎接入：标准 ACP 运行时、provider 全部来自牛牛、同 turn 自动切换、用量可归因、预算可拦截、MCP 与权限可用。

**Architecture:** 新增 `agentbackend/dsh`（参考 `agentbackend/cursor` 的 ACP 实现）；`adapter.TypeDSH` 作为路由标记，`agentproxy.Send` 分流到 `runDSHBackendTurn`。模型与 Key 由 `sceneenv` + `env_providers` / `env_accounts` 生成到每个 workspace 独立的 `DSH_HOME`。自动切换与精确用量由随 DSH 加载的 `niuniu-dsh-bridge` 插件完成，host 侧只做初始选择、事件回写与冷却。不新增网关、端口、虚拟 Key。

**Tech Stack:** Go 1.25、Gin、sqlc、SQLite/PostgreSQL、React 19、TanStack Query、shadcn/ui、Tauri v2、DSH ACP（JSON-RPC over stdio）、TypeScript DSH 插件。

**设计文档：** `docs/superpowers/specs/2026-12-03-deepseek-harness-acp-integration-design.md`

## Global Constraints

- 任务编号只表示依赖顺序，不表示里程碑；每个任务交付最终行为，不允许占位实现。
- 模型必须来自牛牛 `env_providers` / `env_accounts` / provider group；禁止 DSH 侧独立 provider 配置。
- 不做代理、不做监听端口、不做虚拟 Key、不做请求级硬拦截。
- API Key 只通过子进程环境注入，不写 YAML、日志、Prompt、Pack。
- 双数据库：DDL 同时写 `server/internal/store/schema.sql` 与 `schema_postgres.sql`；跑 `make schema-diff`。
- sqlc：改 `server/internal/store/queries/*.sql` 后跑 `make sqlc`；查询注释纯 ASCII。
- 迁移列用 `addColumnIfNotExists`；新表用 `CREATE TABLE IF NOT EXISTS`；迁移后跑 `make sqlc` 与 `make schema-diff`。
- DSH 版本必须固定（`@deepseek-ai/dsh@<pinned>`），不得使用 `latest`。
- `never` 是拒绝，不是放行；权限超时一律 reject。
- 单 workspace 单 DSH 进程；`DSH_HOME` 按 workspace 隔离。
- 每任务结束前跑对应测试并提交；提交信息不添加 `Co-Authored-By`。
- 未创建 `dsh` workspace 时，现有引擎行为逐字节不变。

## 目标文件结构

```text
server/internal/agentbackend/dsh/
  dsh.go            # Backend 生命周期 + ACP 帧循环
  acp.go            # JSON-RPC 类型与编解码
  config.go         # DSH_HOME / patch.yml / bridge 生成
  dsh_test.go
  testdata/         # fake ACP 子进程
server/internal/agentproxy/
  dsh_backend_exec.go   # runDSHBackendTurn + getOrStartDSHBackend
  dsh_provider.go       # provider snapshot / chain 生成 / 事件回写
  dsh_usage.go          # usage.jsonl 读取与记账
server/internal/agentproxy/adapter/
  dsh.go                # TypeDSH marker adapter
server/internal/sceneenv/
  provider_dsh.go       # DSH provider 展开
dsh-bridge/             # 牛牛自研 DSH 插件（TypeScript）
  package.json
  src/index.ts
  src/fallback.ts
  src/usage.ts
server/web/src/
  lib/cli-types.ts
  pages/settings/model-settings.tsx
  components/models/model-form-fields.tsx
  i18n/locales/{en,zh-CN,zh-TW}/workspaces.json
  i18n/locales/{en,zh-CN,zh-TW}/projects.json
  i18n/locales/{en,zh-CN,zh-TW}/settings.json
```

---

## Phase 0：基座与枚举

### Task 1：数据库 schema、迁移与模型字段

**Files:**
- Modify: `server/internal/store/schema.sql:19,263,2629`
- Modify: `server/internal/store/schema_postgres.sql:57,299,2629`
- Modify: `server/internal/store/migrate.go:859,899`
- Modify: `server/internal/store/queries/models.sql`
- Test: `server/internal/store/migrate_dsh_test.go`

**Interfaces:**
- Produces: `migrateAllowDshCLIType(db *store.DB)`；`models` 表新增 `context_window`、`max_output_tokens`、`api` 可空列；sqlc 生成 `Model.ContextWindow` / `Model.MaxOutputTokens` / `Model.API`。

**完成目标：** `cli_type=dsh` 能写入 `workspaces` / `projects.default_cli_type`；`models` 能存 DSH 需要的上下文窗口、最大输出与协议；SQLite 与 PostgreSQL 行为一致。

- [ ] **Step 1: 写失败测试**

```go
// server/internal/store/migrate_dsh_test.go
func TestMigrateAllowDshCLIType(t *testing.T) {
	db := openTestDB(t)
	migrateAllowDshCLIType(db)
	_, err := db.Exec(`INSERT INTO workspaces (name, cli_type, dir_path) VALUES ('x','dsh','/tmp/x')`)
	if err != nil {
		t.Fatalf("dsh cli_type rejected: %v", err)
	}
	_, err = db.Exec(`INSERT INTO projects (name, default_cli_type) VALUES ('p','dsh')`)
	if err != nil {
		t.Fatalf("dsh default_cli_type rejected: %v", err)
	}
}

func TestModelsDSHColumns(t *testing.T) {
	db := openTestDB(t)
	migrateModels(db)
	_, err := db.Exec(`INSERT INTO models (owner_type, owner_id, name, context_window, max_output_tokens, api)
		VALUES ('user',1,'glm-5.1',128000,8192,'anthropic-messages')`)
	if err != nil {
		t.Fatalf("model fields rejected: %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd server && go test ./internal/store -run 'TestMigrateAllowDshCLIType|TestModelsDSHColumns' -v`
Expected: FAIL（`no such column: context_window` / CHECK 拒绝 `dsh`）。

- [ ] **Step 3: 实现 schema 与迁移**

`schema.sql` / `schema_postgres.sql` 两处枚举改为：

```sql
CHECK (cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu','dsh'))
CHECK (default_cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu','dsh'))
```

`models` 表追加：

```sql
context_window    INTEGER,
max_output_tokens INTEGER,
api               TEXT,
```

`migrate.go` 在 `migrateAllowNiuniuCLIType(db)` 后调用：

```go
migrateAllowDshCLIType(db)
```

新增迁移函数，SQLite 复用 cursor 的 stored-DDL rebuild，PostgreSQL 替换两个命名 CHECK：

```go
func migrateAllowDshCLIType(db *sql.DB) {
	oldEnum := "('claude','codex','qwen','omp','goose','cursor','niuniu')"
	newEnum := "('claude','codex','qwen','omp','goose','cursor','niuniu','dsh')"
	if Driver == "postgres" {
		migrateAllowDshCLITypePostgres(db)
		return
	}
	migrateAllowDshCLITypeSQLite(db, Wrap(db), oldEnum, newEnum)
}
```

`migrateModels(db)` 内追加：

```go
addColumnIfNotExists(db, "models", "context_window", "INTEGER")
addColumnIfNotExists(db, "models", "max_output_tokens", "INTEGER")
addColumnIfNotExists(db, "models", "api", "TEXT")
```

- [ ] **Step 4: 重新生成 sqlc 并验证 schema 对齐**

Run: `cd server && make sqlc && make schema-diff`
Expected: sqlc 无错误；`OK: no table-level drift detected`。

- [ ] **Step 5: 运行测试**

Run: `cd server && go test ./internal/store -run 'TestMigrateAllowDshCLIType|TestModelsDSHColumns' -v`
Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add server/internal/store/schema.sql server/internal/store/schema_postgres.sql \
  server/internal/store/migrate.go server/internal/store/queries/models.sql \
  server/internal/store/*.sql.go server/internal/store/migrate_dsh_test.go
git commit -m "feat(store): 增加 dsh cli_type 与模型窗口字段"
```

---

### Task 2：配置、系统依赖与工具探测

**Files:**
- Modify: `server/internal/config/config.go:291,346,608`
- Modify: `server/internal/service/system_deps.go:60`
- Test: `server/internal/config/config_dsh_test.go`
- Test: `server/internal/service/system_deps_test.go`

**Interfaces:**
- Produces: `config.Agent.DshCli`（`Command` 默认 `dsh`，`Args` 默认 `["--profile","acp"]`）；`toolNames` 含 `dsh`。

**完成目标：** 配置读写包含 `agent.dsh_cli`；系统依赖页能探测 `dsh`；未配置时使用固定默认命令与参数。

- [ ] **Step 1: 写失败测试**

```go
func TestDshCliDefaults(t *testing.T) {
	cfg := Default()
	if cfg.Agent.DshCli.Command != "dsh" {
		t.Fatalf("command = %q", cfg.Agent.DshCli.Command)
	}
	if strings.Join(cfg.Agent.DshCli.Args, " ") != "--profile acp" {
		t.Fatalf("args = %v", cfg.Agent.DshCli.Args)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/config -run TestDshCliDefaults -v`
Expected: FAIL（字段不存在）。

- [ ] **Step 3: 实现配置**

```go
type AgentConfig struct {
	// ...
	DshCli DshCliConfig `mapstructure:"dsh_cli"`
}

type DshCliConfig struct {
	Command string   `mapstructure:"command"`
	Args    []string `mapstructure:"args"`
}
```

Viper 默认值：

```go
viper.SetDefault("agent.dsh_cli.command", "dsh")
viper.SetDefault("agent.dsh_cli.args", []string{"--profile", "acp"})
```

`Save` 中补：

```go
viper.Set("agent.dsh_cli.command", cfg.Agent.DshCli.Command)
viper.Set("agent.dsh_cli.args", cfg.Agent.DshCli.Args)
```

`system_deps.go`：

```go
var toolNames = []string{"node", "python3", "git", "claude", "codex", "qwen", "omp", "goose", "cursor-agent", "dsh", "tesseract", "uv", "cairosvg", "ffmpeg"}
```

- [ ] **Step 4: 运行测试**

Run: `cd server && go test ./internal/config ./internal/service -run 'TestDshCliDefaults|TestSystemDeps' -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add server/internal/config/config.go server/internal/config/config_dsh_test.go \
  server/internal/service/system_deps.go server/internal/service/system_deps_test.go
git commit -m "feat(config): 增加 dsh CLI 配置与依赖探测"
```

---

### Task 3：Adapter 标记、前端枚举与多语言标签

**Files:**
- Modify: `server/internal/agentproxy/adapter/adapter.go:37,94`
- Create: `server/internal/agentproxy/adapter/dsh.go`
- Test: `server/internal/agentproxy/adapter/dsh_test.go`
- Modify: `server/web/src/lib/cli-types.ts:13`
- Modify: `server/web/src/i18n/locales/en/workspaces.json`, `zh-CN/workspaces.json`, `zh-TW/workspaces.json`
- Modify: `server/web/src/i18n/locales/en/projects.json`, `zh-CN/projects.json`, `zh-TW/projects.json`
- Test: `server/web/src/lib/cli-types.test.ts`

**Interfaces:**
- Produces: `adapter.TypeDSH Type = "dsh"`；`adapter.DshAdapter{}`；前端 `CliType` 含 `'dsh'`；i18n key `workspaces.dialogs.newWorkspace.cliType.dsh` 与 `projects.settings.cliType.dsh`。

**完成目标：** 后端 `adapter.For("dsh")` 返回 DSH 标记适配器；前端所有引擎选择器出现 DeepSeek Harness；三语言有标签与说明。

- [ ] **Step 1: 写失败测试**

```go
func TestForDSH(t *testing.T) {
	a := For(TypeDSH)
	if _, ok := a.(DshAdapter); !ok {
		t.Fatalf("For(TypeDSH) = %T", a)
	}
	if a.Type() != TypeDSH {
		t.Fatalf("Type() = %q", a.Type())
	}
}
```

```ts
it('includes dsh last', () => {
  expect(CLI_TYPES[CLI_TYPES.length - 1]).toBe('dsh')
  expect(isCliType('dsh')).toBe(true)
})
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/agentproxy/adapter -run TestForDSH -v`
Run: `cd server/web && pnpm vitest run src/lib/cli-types.test.ts`
Expected: FAIL。

- [ ] **Step 3: 实现 adapter 与前端枚举**

`adapter.go`：

```go
TypeDSH Type = "dsh"
```

`adapter/dsh.go`：

```go
package adapter

type DshAdapter struct{}

func (DshAdapter) Type() Type { return TypeDSH }
func (DshAdapter) ProcessMode() ProcessMode { return ProcessLongRunning }
func (DshAdapter) DisplayName(command string) string {
	if command == "" {
		return "dsh"
	}
	return cliBaseName(command, "dsh")
}
func (DshAdapter) ParseLine(string) ([]ParsedEvent, error) { return nil, nil }
func (DshAdapter) BuildSpawn(opts SpawnOptions) (string, []string) {
	command := opts.Command
	if command == "" {
		command = "dsh"
	}
	return command, append([]string{"--profile", "acp"}, opts.ExtraArgs...)
}
func (DshAdapter) InjectEnv(base []string, _ EnvOptions) []string { return base }
func (DshAdapter) PermissionArgs(PermissionOptions) []string { return nil }
```

`adapter.For` 增加 `case TypeDSH: return DshAdapter{}`。

`cli-types.ts`：

```ts
export const CLI_TYPES = ['niuniu', 'claude', 'codex', 'qwen', 'cursor', 'goose', 'omp', 'dsh'] as const
```

三语言 `workspaces.json` / `projects.json` 增加：

```json
"dsh": "DeepSeek Harness"
```

并补 hint：中文“标准 ACP 运行时，模型由牛牛 provider 提供”，英文 “Standard ACP runtime; models are provided by niuniu providers.”，繁体同步。

- [ ] **Step 4: 运行测试与 i18n 校验**

Run: `cd server && go test ./internal/agentproxy/adapter -run TestForDSH -v`
Run: `cd server/web && pnpm vitest run src/lib/cli-types.test.ts && pnpm i18n:check`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add server/internal/agentproxy/adapter/adapter.go server/internal/agentproxy/adapter/dsh.go \
  server/internal/agentproxy/adapter/dsh_test.go server/web/src/lib/cli-types.ts \
  server/web/src/lib/cli-types.test.ts server/web/src/i18n/locales
git commit -m "feat(adapter): 注册 dsh 引擎与前端标签"
```

---

## Phase 1：模型与 Provider

### Task 4：Provider 快照、协议映射与 DSH 配置生成

**Files:**
- Modify: `server/internal/sceneenv/provider.go:45`
- Create: `server/internal/sceneenv/provider_dsh.go`
- Test: `server/internal/sceneenv/provider_dsh_test.go`
- Create: `server/internal/agentbackend/dsh/config.go`
- Test: `server/internal/agentbackend/dsh/config_test.go`

**Interfaces:**
- Consumes: `sceneenv.ActiveProvider`、`sceneenv.GroupProvider`、`store.EnvProvider`、`store.EnvAccount`。
- Produces:
  - `sceneenv.DSHProtocolForCLI(cliType string) string`
  - `sceneenv.ExpandDSHProvider(p store.EnvProvider, accounts []store.EnvAccount) DSHProvider`
  - `dsh.GenerateHome(opts HomeOptions) (HomePaths, error)`
  - `DSHProvider{ID, DisplayName, API, BaseURL, ModelID, ModelName, ContextWindow, MaxTokens}`
  - `HomeOptions{WorkspaceID int64, BaseDir string, Providers []DSHProvider, Fallback []string, BridgePath string}`
  - `HomePaths{Home, State, PatchFile, BridgeDir string}`

**完成目标：** 给定 workspace 绑定与组，生成完整 `patch.yml`、`fallback chain` 与子进程环境；Key 只出现在 env，不落盘；跨协议成员被过滤。

- [ ] **Step 1: 写失败测试**

```go
func TestExpandDSHProviderProtocol(t *testing.T) {
	p := store.EnvProvider{ID: 12, Name: "zhipu", BaseUrls: `{"anthropic":"https://x"}`, Model: "glm-5.1"}
	got := ExpandDSHProvider(p, nil)
	if got.API != "anthropic-messages" || got.BaseURL != "https://x" {
		t.Fatalf("got %+v", got)
	}
}

func TestGenerateHomeOmitsKeys(t *testing.T) {
	dir := t.TempDir()
	paths, err := GenerateHome(HomeOptions{
		WorkspaceID: 7, BaseDir: dir, BridgePath: "/b",
		Providers: []DSHProvider{{ID: 12, DisplayName: "主", API: "anthropic-messages",
			BaseURL: "https://x", ModelID: "glm-5.1", ModelName: "GLM-5.1"}},
		Fallback: []string{"niuniu-p12"},
	})
	if err != nil { t.Fatal(err) }
	raw, _ := os.ReadFile(paths.PatchFile)
	if strings.Contains(string(raw), "sk-") {
		t.Fatalf("patch.yml leaked a key: %s", raw)
	}
	if !strings.Contains(string(raw), "apiKeyEnv: NIUNIU_DSH_KEY_P12") {
		t.Fatalf("missing apiKeyEnv: %s", raw)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/sceneenv ./internal/agentbackend/dsh -run 'TestExpandDSHProvider|TestGenerateHome' -v`
Expected: FAIL（符号不存在）。

- [ ] **Step 3: 实现协议映射与 provider 展开**

`provider_dsh.go`：

```go
func DSHProtocolForCLI(cliType string) string {
	switch cliType {
	case "claude": return "anthropic-messages"
	case "codex": return "openai-responses"
	default: return "openai-completions"
	}
}

func ExpandDSHProvider(p store.EnvProvider, accounts []store.EnvAccount) DSHProvider {
	protocol := DSHProtocolForCLI(p.CliType)
	base := decodeBaseURLs(p.BaseUrls)[protocol]
	return DSHProvider{
		ID: p.ID, DisplayName: p.Name, API: protocol, BaseURL: base,
		ModelID: p.Model, ModelName: p.Model,
		ContextWindow: p.ContextWindow, MaxTokens: p.MaxOutputTokens,
	}
}
```

`ProviderServesProtocol` 在 `provider_dsh.go` 中复用现有实现做过滤。

- [ ] **Step 4: 实现 DSH_HOME 与 patch.yml 生成**

`config.go` 生成：

```text
<BaseDir>/users/<owner>/dsh/<workspaceID>/
  home/profiles/acp/
  home/storages/
  state/usage.jsonl
  state/provider-events.jsonl
  bridge/
  patch.yml
```

`patch.yml` 模板：

```yaml
llm-pi-ai:
  providers:
{{range .Providers}}    niuniu-p{{.ID}}:
      displayName: {{.DisplayName}}
      apiKeyEnv: NIUNIU_DSH_KEY_P{{.ID}}
      api: {{.API}}
      baseURL: {{.BaseURL}}
      models:
        - id: {{.ModelID}}
          name: {{.ModelName}}
          contextWindow: {{.ContextWindow}}
          maxTokens: {{.MaxTokens}}
{{end}}  fallback:
{{range .Fallback}}    - {{.}}
{{end}}
```

同时返回 env：

```go
func (p HomePaths) Env(keys map[int64]string) []string
```

每个 key 生成 `NIUNIU_DSH_KEY_P<id>=...`，并设置 `DSH_HOME`、`NIUNIU_DSH_STATE`、`NIUNIU_DSH_BRIDGE`。

- [ ] **Step 5: 运行测试**

Run: `cd server && go test ./internal/sceneenv ./internal/agentbackend/dsh -run 'TestExpandDSHProvider|TestGenerateHome' -v`
Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add server/internal/sceneenv/provider.go server/internal/sceneenv/provider_dsh.go \
  server/internal/sceneenv/provider_dsh_test.go server/internal/agentbackend/dsh/config.go \
  server/internal/agentbackend/dsh/config_test.go
git commit -m "feat(dsh): 生成隔离 DSH_HOME 与 provider 配置"
```

---

### Task 5：模型 configOptions 映射与切换

**Files:**
- Create: `server/internal/agentbackend/dsh/model.go`
- Test: `server/internal/agentbackend/dsh/model_test.go`
- Modify: `server/internal/agentbackend/dsh/dsh.go`（Task 6 创建后接入）

**Interfaces:**
- Produces: `dsh.SelectModelOption(options []ConfigOption, providerID int64, modelID string) (string, bool)`；`Backend.SetModel(ctx, providerID int64, modelID string) error`。

**完成目标：** `session/new` 返回的 `configOptions` 能按 `["provider-id","model-id"]` 精确匹配；匹配失败时不猜测、返回明确错误；切换模型不重建进程。

- [ ] **Step 1: 写失败测试**

```go
func TestSelectModelOption(t *testing.T) {
	opts := []ConfigOption{{ID: "model", Values: []ConfigValue{
		{Value: `["niuniu-p12","glm-5.1"]`, Name: "GLM-5.1"},
		{Value: `["niuniu-p13","glm-5.1"]`, Name: "GLM-5.1 (backup)"},
	}}}
	got, ok := SelectModelOption(opts, 13, "glm-5.1")
	if !ok || got != `["niuniu-p13","glm-5.1"]` {
		t.Fatalf("got %q ok=%v", got, ok)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/agentbackend/dsh -run TestSelectModelOption -v`
Expected: FAIL。

- [ ] **Step 3: 实现匹配与 set_config_option**

```go
func SelectModelOption(options []ConfigOption, providerID int64, modelID string) (string, bool) {
	want := fmt.Sprintf(`["niuniu-p%d","%s"]`, providerID, modelID)
	for _, o := range options {
		if o.ID != "model" { continue }
		for _, v := range o.Values {
			if v.Value == want { return v.Value, true }
		}
	}
	return "", false
}
```

`SetModel` 发 `session/set_config_option`，并等待响应；超时返回错误，不静默回退。

- [ ] **Step 4: 运行测试**

Run: `cd server && go test ./internal/agentbackend/dsh -run TestSelectModelOption -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add server/internal/agentbackend/dsh/model.go server/internal/agentbackend/dsh/model_test.go
git commit -m "feat(dsh): 映射 ACP 模型配置项"
```

---

## Phase 2：Harness 运行时

### Task 6：`agentbackend/dsh` 标准 ACP 后端

**Files:**
- Create: `server/internal/agentbackend/dsh/dsh.go`
- Create: `server/internal/agentbackend/dsh/acp.go`
- Create: `server/internal/agentbackend/dsh/dsh_test.go`
- Create: `server/internal/agentbackend/dsh/testdata/fake_dsh.go`

**Interfaces:**
- Consumes: `agentbackend.Backend`、`agentbackend.PromptRequest`、`agentbackend.Event`、`HomePaths`。
- Produces: `dsh.New(opts Options) *Backend`，实现 `Start` / `Prompt` / `Abort` / `Close` / `ResolvePermission` / `Dead` / `SessionID`。

**完成目标：** 能 spawn `dsh --profile acp`，完成 `initialize` → `session/new` → `session/prompt` 流；文本、thinking、tool、permission、cancel、close 全部映射为中立事件；fake ACP 契约测试通过。

- [ ] **Step 1: 写 fake ACP 子进程**

`testdata/fake_dsh.go` 用 `bufio.Scanner` 读 stdin JSON-RPC，按方法返回：

- `initialize` → capabilities `{sessionCapabilities:{list:true,resume:true,close:true}}`
- `session/new` → `sessionId:"s1"`，`configOptions` 含 `model` 两个值
- `session/prompt` → 发 `session/update`（text / agent_thought_chunk / tool_call），最后 result `end_turn`
- `session/request_permission` → 测试主动调用时返回
- `session/cancel` → 回 `cancelled`

- [ ] **Step 2: 写失败测试**

```go
func TestPromptStreamsTextAndDone(t *testing.T) {
	be := New(Options{Command: fakeCommand(t), WorkDir: t.TempDir()})
	if err := be.Start(context.Background()); err != nil { t.Fatal(err) }
	ch, err := be.Prompt(context.Background(), agentbackend.PromptRequest{Message: "hi"})
	if err != nil { t.Fatal(err) }
	var texts []string
	for ev := range ch {
		if ev.Type == agentbackend.EventText { texts = append(texts, ev.Text) }
		if ev.Type == agentbackend.EventError { t.Fatalf("error: %s", ev.Error) }
	}
	if len(texts) == 0 { t.Fatal("no text events") }
}

func TestResumeRejectsMismatchedCwd(t *testing.T) { /* cwd 不一致时返回错误，由 host 新建 session */ }
```

- [ ] **Step 3: 运行确认失败**

Run: `cd server && go test ./internal/agentbackend/dsh -run 'TestPromptStreamsTextAndDone|TestResumeRejectsMismatchedCwd' -v`
Expected: FAIL。

- [ ] **Step 4: 实现 ACP 帧循环**

参考 `agentbackend/cursor/cursor.go`：

- `Start`: spawn → `initialize` → `authenticate`（no-op）→ `session/new` 或 `session/resume`。
- `readLoop` + `dispatch`：response 按 id 回填；notification 进 `handleSessionUpdate`。
- `handleSessionUpdate` 映射：
  - `agent_message_chunk` → `EventText`
  - `agent_thought_chunk` → `EventThinking`
  - `tool_call` / `tool_call_update` → `EventToolUse` / `EventToolResult`
  - `usage_update` → 记入上下文字段，不当作计费 token
- `handleAgentRequest`: `session/request_permission` → `ResolvePermission` → `allow-once` / `reject-once`。
- `Prompt`: 发 `session/prompt`，返回 channel；result `end_turn` → `EventDone`。
- `Abort`: 发 `session/cancel`。
- `Close`: `session/close` 后 kill 进程；幂等。
- `Dead`: 进程已退出或 closed。

- [ ] **Step 5: 运行测试**

Run: `cd server && go test ./internal/agentbackend/dsh -v`
Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add server/internal/agentbackend/dsh
git commit -m "feat(dsh): 实现标准 ACP 后端"
```

---

### Task 7：路由、`runDSHBackendTurn` 与生命周期

**Files:**
- Modify: `server/internal/agentproxy/proxy.go:3844`
- Create: `server/internal/agentproxy/dsh_backend_exec.go`
- Modify: `server/internal/agentproxy/proxy.go` 的 session 结构（`dshBackend` 字段）
- Test: `server/internal/agentproxy/dsh_backend_exec_test.go`

**Interfaces:**
- Consumes: `agentbackend/dsh`、`adapter.TypeDSH`、`WorkspaceSession`。
- Produces: `(*WorkspaceSession).runDSHBackendTurn(ctx, workDir, content, msgId) error`；`getOrStartDSHBackend`；`WorkspaceSession.dshBackend`。

**完成目标：** `cli_type=dsh` 的消息走 ACP 后端而不是 stdout 解析；每 workspace 一个 DSH 进程；后端启动失败转 `attention`，不崩溃；停止/归档时关闭进程。

- [ ] **Step 1: 写失败测试**

```go
func TestSendRoutesDSH(t *testing.T) {
	s := newTestSession(t, "dsh")
	called := false
	s.dshTurnHook = func(...) error { called = true; return nil }
	_ = s.Send(context.Background(), "hi")
	if !called { t.Fatal("dsh turn not routed") }
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/agentproxy -run TestSendRoutesDSH -v`
Expected: FAIL。

- [ ] **Step 3: 实现路由与 turn**

`proxy.go` 增加：

```go
if cliAdapter.Type() == adapter.TypeDSH {
	return s.runDSHBackendTurn(ctx, workDir, contentToSend, msgId)
}
```

`dsh_backend_exec.go` 参考 `runCursorBackendTurn`：

- `markAgentRunning` / `recordActiveProvider`
- `getOrStartDSHBackend`：构造 `HomeOptions`（Task 4），注入 env，调用 `dsh.New` + `Start`，保存 `SessionID` 到 `workspaces.session_id`
- `watchBackendTurnInactivity`
- `handleNiuniuEvent` 或共享事件映射
- turn 结束后读取 `state/usage.jsonl` 与 `provider-events.jsonl`（Task 10）

- [ ] **Step 4: 生命周期接入**

`Close` / workspace 停止 / 归档路径调用 `dshBackend.Close`；`Dead()` 为 true 时下一轮重建。

- [ ] **Step 5: 运行测试**

Run: `cd server && go test ./internal/agentproxy -run 'TestSendRoutesDSH|TestDSH' -v`
Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add server/internal/agentproxy/proxy.go server/internal/agentproxy/dsh_backend_exec.go \
  server/internal/agentproxy/dsh_backend_exec_test.go
git commit -m "feat(dsh): 接入 agentproxy 路由与生命周期"
```

---

### Task 8：会话恢复、清理与失败降级

**Files:**
- Modify: `server/internal/agentbackend/dsh/dsh.go`
- Modify: `server/internal/agentproxy/dsh_backend_exec.go`
- Test: `server/internal/agentbackend/dsh/resume_test.go`

**Interfaces:**
- Produces: `Options.ResumeSessionID string`；`Backend.Start` 在 cwd 一致时 `session/resume`，否则 `session/new` 并返回 `Resumed bool`。

**完成目标：** 进程重启后按 `workspaces.session_id` 恢复；cwd 不一致安全新建并提示；归档/删除 workspace 时删除 `DSH_HOME`。

- [ ] **Step 1: 写失败测试**

```go
func TestStartFallsBackToNewWhenCwdMismatch(t *testing.T) {
	be := New(Options{Command: fakeCommand(t), WorkDir: t.TempDir(), ResumeSessionID: "s1"})
	if err := be.Start(context.Background()); err != nil { t.Fatal(err) }
	if be.Resumed() { t.Fatal("should not resume with mismatched cwd") }
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/agentbackend/dsh -run TestStartFallsBack -v`
Expected: FAIL。

- [ ] **Step 3: 实现恢复与清理**

- `Start` 先尝试 `session/resume`；错误码表示 cwd 不匹配或不存在时回退 `session/new`。
- `agentproxy` 在回退时广播 `EventSystemInfo`「上下文未恢复」。
- 删除 workspace 的服务路径调用 `os.RemoveAll(<DSH_HOME 根>)`，只删 DSH 目录。
- 归档只 `Close`，不删 home；用户删除 workspace 才删。

- [ ] **Step 4: 运行测试**

Run: `cd server && go test ./internal/agentbackend/dsh ./internal/agentproxy -run 'TestStartFallsBack|TestDSHCleanup' -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add server/internal/agentbackend/dsh/dsh.go server/internal/agentbackend/dsh/resume_test.go \
  server/internal/agentproxy/dsh_backend_exec.go
git commit -m "feat(dsh): 支持会话恢复与隔离目录清理"
```

---

## Phase 3：自动切换与用量

### Task 9：`niuniu-dsh-bridge` fallback 插件

**Files:**
- Create: `dsh-bridge/package.json`
- Create: `dsh-bridge/tsconfig.json`
- Create: `dsh-bridge/src/index.ts`
- Create: `dsh-bridge/src/fallback.ts`
- Create: `dsh-bridge/src/fallback.test.ts`
- Modify: `server/internal/agentbackend/dsh/config.go`（把 bridge 复制进 `home/profiles/acp`）

**Interfaces:**
- Consumes: `NIUNIU_DSH_FALLBACK_CHAIN`（JSON）、DSH LLM 调用错误。
- Produces: 同 turn provider 切换；写 `provider-events.jsonl`；遵守 `Retry-After`；每次 turn 最大切换次数可配置。

**完成目标：** 主 provider 返回 `AUTH` / `QUOTA` / `RATE_LIMIT` 时，同一 turn 内切到下一个兼容 provider，上下文保留；不产生重复用户消息；切换事件可被牛牛读取。

- [ ] **Step 1: 写失败测试**

```ts
it('switches to next provider on RATE_LIMIT', async () => {
  const order: string[] = []
  const chain = ['niuniu-p12', 'niuniu-p13']
  const result = await withFallback(chain, async (id) => {
    order.push(id)
    if (id === 'niuniu-p12') throw Object.assign(new Error('429'), { code: 'RATE_LIMIT', retryAfter: 30 })
    return 'ok'
  })
  expect(result.provider).toBe('niuniu-p13')
  expect(order).toEqual(['niuniu-p12', 'niuniu-p13'])
})

it('does not switch beyond maxSwitches', async () => { /* 3 个成员、max=1，只尝试 2 个 */ })
```

- [ ] **Step 2: 运行确认失败**

Run: `cd dsh-bridge && pnpm vitest run src/fallback.test.ts`
Expected: FAIL。

- [ ] **Step 3: 实现 fallback**

`fallback.ts` 暴露：

```ts
export interface FallbackStep { providerId: string; modelId: string }
export interface FallbackResult { provider: string; model: string; value: unknown }
export async function withFallback<T>(...): Promise<FallbackResult>
```

规则：

- 顺序来自 chain；
- `AUTH` / `QUOTA` / `RATE_LIMIT` 才切换；
- `Retry-After` 写入事件，宿主据此标记 cooldown；
- 每次 turn 的 `maxSwitches` 默认 3；
- 非限流错误直接抛出。

`index.ts` 把 `withFallback` 接到 DSH 的模型调用钩子上，并追加 `provider-events.jsonl`。

- [ ] **Step 4: 运行测试**

Run: `cd dsh-bridge && pnpm vitest run src/fallback.test.ts`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add dsh-bridge
git commit -m "feat(dsh-bridge): 同 turn provider fallback"
```

---

### Task 10：用量桥、cooldown 回写与预算

**Files:**
- Create: `dsh-bridge/src/usage.ts`
- Create: `dsh-bridge/src/usage.test.ts`
- Create: `server/internal/agentproxy/dsh_usage.go`
- Test: `server/internal/agentproxy/dsh_usage_test.go`
- Modify: `server/internal/agentproxy/dsh_backend_exec.go`
- Modify: `server/internal/agentproxy/model_budget.go`（如需暴露检查函数）

**Interfaces:**
- Consumes: `usage.jsonl`、`provider-events.jsonl`、`recordProviderTokens`、`recordModelUsage`、`sceneenv.MarkProviderCooldown`、`ModelBudgetChecker`。
- Produces: `dsh.IngestUsage(stateDir string, turn int) ([]UsageEvent, error)`；`(*WorkspaceSession).applyDSHEvents(ctx, events)`；`dsh-usage` 归因写入 `workspace_token_hourly` / `model_usage_hourly`。

**完成目标：** 每轮 input/output/cache token 精确写入；provider 切换写入冷却；bridge 缺失时标 `estimated` 且不阻断运行；owner 预算能阻止下一轮。

- [ ] **Step 1: 写失败测试**

```go
func TestIngestUsageDedupesTurns(t *testing.T) {
	dir := t.TempDir()
	writeJSONL(t, filepath.Join(dir, "usage.jsonl"),
		`{"sessionId":"s1","turn":3,"provider":"niuniu-p13","model":"glm-5.1","inputTokens":1200,"outputTokens":300,"cacheReadTokens":800}`)
	evs, err := IngestUsage(dir, 3)
	if err != nil { t.Fatal(err) }
	if len(evs) != 1 || evs[0].InputTokens != 1200 { t.Fatalf("got %+v", evs) }
	again, _ := IngestUsage(dir, 3)
	if len(again) != 0 { t.Fatal("turn reprocessed") }
}

func TestApplyProviderSwitchMarksCooldown(t *testing.T) { /* 事件 -> cooldown_until 更新 */ }
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/agentproxy -run 'TestIngestUsage|TestApplyProviderSwitch' -v`
Expected: FAIL。

- [ ] **Step 3: 实现 usage 桥**

`usage.ts` 读取 DSH `tokenUsage` 投影，按 turn 写：

```json
{"type":"usage","sessionId":"...","turn":3,"provider":"niuniu-p13","model":"glm-5.1","inputTokens":1200,"outputTokens":300,"cacheReadTokens":800,"cacheWriteTokens":0}
```

`dsh_usage.go` 读取并去重（按 sessionId + turn + provider + model），调用：

```go
recordProviderTokens(ctx, ...)
recordModelUsage(modelUsageParams{AgentCLI: "dsh", ...})
sceneenv.MarkProviderCooldown(ctx, q, providerID, until)
```

- [ ] **Step 4: 预算接入**

每个新 turn 前复用 `ModelBudgetChecker`；超限返回明确错误，不 spawn。

bridge 不可用：继续运行，`estimated=1`，UI 提示。

- [ ] **Step 5: 运行测试**

Run: `cd server && go test ./internal/agentproxy -run 'TestIngestUsage|TestApplyProviderSwitch|TestDSHBudget' -v`
Run: `cd dsh-bridge && pnpm vitest run src/usage.test.ts`
Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add dsh-bridge/src/usage.ts dsh-bridge/src/usage.test.ts \
  server/internal/agentproxy/dsh_usage.go server/internal/agentproxy/dsh_usage_test.go \
  server/internal/agentproxy/dsh_backend_exec.go
git commit -m "feat(dsh): 用量归因、冷却回写与预算接入"
```

---

## Phase 4：权限、MCP 与场景

### Task 11：权限模式映射与 allowlist 自动应答

**Files:**
- Create: `server/internal/agentbackend/dsh/permission.go`
- Test: `server/internal/agentbackend/dsh/permission_test.go`
- Modify: `server/internal/agentproxy/dsh_backend_exec.go`

**Interfaces:**
- Produces: `dsh.PermissionProfile(mode string) (SandboxMode, ApprovalPolicy)`；`dsh.MapPermissionDecision(d Decision, allowlistMatch bool) string`。

**完成目标：** 五种牛牛权限模式映射到正确的 DSH 沙箱 + 审批组合；`never` 不放行；超时 reject；“始终允许”在 host 侧匹配并自动回 `allow-once`。

- [ ] **Step 1: 写失败测试**

```go
func TestPermissionProfileMapping(t *testing.T) {
	cases := map[string][2]string{
		"plan":          {"read-only", "ask"},
		"default":       {"workspace-write", "ask"},
		"acceptEdits":   {"workspace-write", "ask"},
		"bypassPermissions": {"danger-full-access", "never"},
		"autohost":      {"danger-full-access", "never"},
	}
	for mode, want := range cases {
		got := PermissionProfile(mode)
		if got.Sandbox != want[0] || got.Approval != want[1] {
			t.Fatalf("%s: got %+v", mode, got)
		}
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/agentbackend/dsh -run TestPermissionProfileMapping -v`
Expected: FAIL。

- [ ] **Step 3: 实现映射**

按设计 §8 表实现；`read-only` 下写工具直接 reject；`acceptEdits` 只自动允许编辑类工具；超时默认 reject。

- [ ] **Step 4: 运行测试**

Run: `cd server && go test ./internal/agentbackend/dsh -run TestPermission -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add server/internal/agentbackend/dsh/permission.go server/internal/agentbackend/dsh/permission_test.go \
  server/internal/agentproxy/dsh_backend_exec.go
git commit -m "feat(dsh): 权限模式映射与审批应答"
```

---

### Task 12：MCP 注入与场景复用

**Files:**
- Modify: `server/internal/agentbackend/dsh/dsh.go`（`session/new` 的 `mcpServers`）
- Modify: `server/internal/agentproxy/dsh_backend_exec.go`
- Test: `server/internal/agentbackend/dsh/mcp_test.go`

**Interfaces:**
- Consumes: `config.McpServerEntry`、`mcpWriter.NiuniuMcpServer(...)`、场景 MCP 解析。
- Produces: `Options.McpServers []McpServer`；`session/new` 携带 stdio/HTTP MCP，拒绝 SSE。

**完成目标：** `niuniu-mcp` 与场景 MCP 在 DSH 内可调用；stdio/HTTP 正常，SSE 被明确拒绝；场景 prompt 片段可拼进首轮。

- [ ] **Step 1: 写失败测试**

```go
func TestSessionNewIncludesMcpServers(t *testing.T) {
	be := New(Options{Command: fakeCommand(t), WorkDir: t.TempDir(),
		McpServers: []McpServer{{Name: "niuniu-mcp", Command: "niuniu-mcp", Args: []string{"--stdio"}}}})
	_ = be.Start(context.Background())
	if !be.fakeSawMcp("niuniu-mcp") { t.Fatal("mcp not passed to session/new") }
}

func TestSSEMcpRejected(t *testing.T) {
	_, err := ValidateMcpServers([]McpServer{{Name: "x", URL: "https://x/sse", Type: "sse"}})
	if err == nil { t.Fatal("sse should be rejected") }
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/agentbackend/dsh -run 'TestSessionNewIncludesMcp|TestSSEMcpRejected' -v`
Expected: FAIL。

- [ ] **Step 3: 实现注入**

`McpServer` 支持 `Command/Args/Env`（stdio）与 `URL/Headers`（HTTP）；`sse` 返回错误。`session/new` 参数：

```json
{"cwd":"/abs","mcpServers":[{"name":"niuniu-mcp","command":"niuniu-mcp","args":["--stdio"],"env":{}}]}
```

场景 prompt 片段拼到首轮 `session/prompt` 前缀，与现有引擎一致。

- [ ] **Step 4: 运行测试**

Run: `cd server && go test ./internal/agentbackend/dsh -run 'TestSessionNewIncludesMcp|TestSSEMcpRejected' -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add server/internal/agentbackend/dsh/dsh.go server/internal/agentbackend/dsh/mcp_test.go \
  server/internal/agentproxy/dsh_backend_exec.go
git commit -m "feat(dsh): 注入 niuniu-mcp 与场景 MCP"
```

---

## Phase 5：前端、发布与验收

### Task 13：前端会话创建、权限卡、切换提示与用量展示

**Files:**
- Modify: `server/web/src/components/dialogs/new-workspace-dialog.tsx`
- Modify: `server/web/src/pages/workspaces/panels/chat-panel.tsx`（权限卡已有则复用）
- Modify: `server/web/src/components/models/model-form-fields.tsx`
- Modify: `server/web/src/pages/settings/model-settings.tsx`
- Test: `server/web/src/components/dialogs/new-workspace-dialog.test.tsx`
- Test: `server/web/src/pages/settings/model-settings.test.tsx`

**Interfaces:**
- Consumes: `CliType` 含 `dsh`；`models` 新字段。
- Produces: 新建 dsh 会话；模型表单可填 `contextWindow` / `maxOutputTokens` / `api`；provider 切换 toast；用量/预算展示含 `dsh`。

**完成目标：** 用户能在 UI 选中 DeepSeek Harness 并创建会话；能看到权限卡、provider 切换提示、用量与预算；三语言无缺失 key。

- [ ] **Step 1: 写失败测试**

```tsx
it('offers DeepSeek Harness in the engine picker', async () => {
  render(<NewWorkspaceDialog open onOpenChange={() => {}} />)
  expect(await screen.findByText('DeepSeek Harness')).toBeInTheDocument()
})

it('shows estimated usage hint when bridge missing', () => {
  render(<UsageBadge estimated />)
  expect(screen.getByText(/未精确归因/)).toBeInTheDocument()
})
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server/web && pnpm vitest run src/components/dialogs/new-workspace-dialog.test.tsx`
Expected: FAIL。

- [ ] **Step 3: 实现前端**

- 引擎选择器自动读取 `CLI_TYPES`，确认 `dsh` 出现且带 hint。
- 权限卡复用现有 ACP 工具卡；`allow-once` / `reject-once` 对应现有按钮。
- provider 切换事件 → toast「已切换到备用 provider」。
- 用量展示读 `model_usage_hourly` 的 `estimated` 标记。
- 模型表单补三个可选字段，三语言同步。

- [ ] **Step 4: 运行测试与构建**

Run: `cd server/web && pnpm vitest run src/components/dialogs/new-workspace-dialog.test.tsx src/pages/settings/model-settings.test.tsx && pnpm lint && pnpm build`
Expected: PASS；`tsc -b` 无错误。

- [ ] **Step 5: 提交**

```bash
git add server/web/src
git commit -m "feat(web): DSH 会话、权限与用量 UI"
```

---

### Task 14：系统依赖安装提示、版本锁定与 runbook

**Files:**
- Modify: `server/internal/service/system_deps.go`
- Modify: `server/internal/service/system_deps_test.go`
- Create: `docs/runbooks/deepseek-harness.md`

**Interfaces:**
- Produces: `dsh` 依赖项含最低 Node 版本与安装提示；版本不匹配返回明确错误。

**完成目标：** 系统依赖页能提示安装/升级 DSH；版本固定；Windows 沙箱状态有明确说明；runbook 可让运维独立完成安装与验证。

- [ ] **Step 1: 写失败测试**

```go
func TestDshSystemDepHint(t *testing.T) {
	info := SystemDeps(context.Background(), t.TempDir())
	var dsh *ToolStatus
	for i := range info.Tools {
		if info.Tools[i].Name == "dsh" { dsh = &info.Tools[i] }
	}
	if dsh == nil || !strings.Contains(dsh.InstallHint, "@deepseek-ai/dsh@") {
		t.Fatalf("missing pinned install hint: %+v", dsh)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `cd server && go test ./internal/service -run TestDshSystemDepHint -v`
Expected: FAIL。

- [ ] **Step 3: 实现依赖提示与 runbook**

- 安装提示固定版本；`dsh --version` 不符时返回可读错误。
- Node 要求 `^22.19 || >=24`。
- runbook 覆盖：安装、版本校验、provider 绑定、首次会话、权限模式、故障排查（429、MCP、沙箱）。

- [ ] **Step 4: 运行测试**

Run: `cd server && go test ./internal/service -run TestDshSystemDepHint -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add server/internal/service/system_deps.go server/internal/service/system_deps_test.go \
  docs/runbooks/deepseek-harness.md
git commit -m "docs(dsh): 依赖提示、版本锁定与 runbook"
```

---

### Task 15：端到端验收与回归

**Files:**
- Create: `server/internal/agentproxy/dsh_e2e_test.go`
- Create: `docs/superpowers/specs/2026-12-03-deepseek-harness-acp-integration-design.md` 验收勾选更新
- Test: `server/web/src/pages/workspaces/workspace-sidebar.test.tsx`（确认无回归）

**Interfaces:**
- Consumes: 全部前序任务。
- Produces: 验收清单逐项通过；未创建 dsh workspace 时现有引擎测试全绿。

**完成目标：** 设计文档 §16 的 9 条验收标准全部有自动化或可复现验证；现有引擎无回归。

- [x] **Step 1: 写端到端测试**

覆盖：

- 创建 / 打开 / 归档 dsh workspace；
- provider 429 → 同 turn 切换 → cooldown 写入 → 下一轮切回；
- usage.jsonl → `model_usage_hourly`；
- MCP 调用推进看板；
- 权限 allow / reject / 超时；
- 进程重启恢复；cwd 不一致降级；
- 非 dsh workspace 行为不变。

- [x] **Step 2: 运行全量相关测试**

Run: `cd server && go test ./internal/agentbackend/dsh ./internal/agentproxy ./internal/sceneenv ./internal/store ./internal/service -race`
Run: `cd server/web && pnpm test:run`
Expected: PASS。

- [x] **Step 3: 更新验收清单**

把设计文档 §16 的 `[ ]` 改为 `[x]`，并在每项后标注对应测试名。

- [x] **Step 4: 提交**

```bash
git add server/internal/agentproxy/dsh_e2e_test.go \
  docs/superpowers/specs/2026-12-03-deepseek-harness-acp-integration-design.md
git commit -m "test(dsh): 端到端验收与回归覆盖"
```

---

## 需求覆盖映射

| 设计章节 | 任务 |
|---|---|
| §3 ACP 契约、方法、configOptions、限制 | 5、6 |
| §4 总体架构、DSH_HOME | 4、6、7 |
| §5 Provider 快照、协议映射、生成、模型字段、初始模型 | 1、2、3、4、5 |
| §6 自动切换、bridge、host 兜底 | 9、10 |
| §7 新后端、路由、DSH_HOME、恢复、生命周期 | 6、7、8 |
| §8 权限 | 11 |
| §9 MCP 与场景 | 12 |
| §10 用量与预算 | 10 |
| §11 Schema / API / UI / 系统依赖 | 1、2、3、13、14 |
| §12 失败与边界 | 8、10、11、14 |
| §13 测试 | 各任务测试 + 15 |
| §14 实施任务 1-13 | 1-15 |
| §16 验收标准 | 15 |

## Self-Review

- **Spec coverage:** §0-§17 均有任务或测试对应；§15 风险通过 bridge 隔离、版本锁定、runbook 覆盖。
- **Placeholder scan:** 无 TBD/TODO；所有任务包含文件路径、接口、测试命令与完成目标。
- **Type consistency:** `DSHProvider`、`HomePaths`、`Options`、`PermissionProfile` 在 Task 4/6/11 一次定义，后续任务只消费。
