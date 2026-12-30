# 团队版 PostgreSQL 升级验证（旧库 v0.8.11 → 含 Bot/IM 的 main）

本文档记录使用 **Docker 中的真实 PostgreSQL 16** 验证团队版从旧版本（`v0.8.11`）升级到当前 main（含 Bot/IM 表与迁移）的完整步骤、命令和结果证据。全程不安装本机 PostgreSQL，不连接外部数据库，不使用真实密钥。

## 一键复现

```bash
cd server
./scripts/pg-upgrade-verify.sh
```

脚本会：

1. 用 `postgres:16-alpine` 在 `127.0.0.1:55432`（可用环境变量覆盖）启动临时容器，数据目录在 `mktemp -d` 临时目录，退出时自动 `docker rm -f` 并清理临时目录；
2. 施加 `v0.8.11` 的 PostgreSQL schema（`internal/migration/testdata/schema_postgres_v0.8.11.sql`，与 git tag `v0.8.11` 的 `server/internal/store/schema_postgres.sql` 逐字节一致）并写入旧版团队数据（`internal/migration/testdata/seed_v0811.sql`）；
3. 构建当前 main 的 `cmd/niuniu`，以 `storage.driver=postgres` + `NIUNIU_STORAGE_POSTGRES_DSN` 启动服务（走真实启动迁移链：`store.Open`/`ApplySchema` → `migration.MigrateOwnerModel` 等 → `server.New` 内的 `store.Migrate`）；
4. 校验新表、索引、约束/外键/审计触发器、旧数据保留、`MigrateIMBotLegacyChats` 迁移结果；
5. 第二次启动服务并对比全库每张表行数，验证重复启动迁移无副作用；
6. 以同一个 DSN 运行 Go 测试与 `make schema-diff`。

可选环境变量：`PG_IMAGE`、`PG_PORT`、`DB_NAME`、`SERVER_PORT`、`CONTAINER_NAME`。

## 升级前基线（v0.8.11）

`v0.8.11`（commit `c0f8b8b64a83f00dcaeee86224d70239f2ad67df`，2026-12-20）是 Bot/IM 收敛之前的版本：

- PG schema 共 132 条 `CREATE TABLE`；
- 存在旧 `im_bot_channels` / `im_bot_chats` / `im_bot_threads` / `im_bot_chat_messages` / `im_bot_onboarding_tokens` 与待下线的 `ops_*` 表；
- 不存在 `bots`、`bot_*`、`im_bot_channel_capabilities`、`memory_events` 等新表。

`seed_v0811.sql` 写入：

- 用户/组织/组织成员：`legacy-admin`、`legacy-member`、`legacy-org`；
- 项目 1/2（user/org 各一）、成员、列、issue、workspace 10；
- IM 渠道 `legacy-channel`、3 条 `im_bot_chats`（含 observe/auto、command、disabled）、1 条 thread、2 条观察消息、1 条项目级 onboarding token；
- 1 条待下线的 `ops_bots` 记录。

## 手动等价命令（脚本内部执行的关键步骤）

```bash
# 1. 启动临时 PostgreSQL 16（自定义端口 + 临时数据目录）
docker run --rm -d --name niuniu-pg-upgrade \
  -p 127.0.0.1:55432:5432 \
  -e POSTGRES_USER=niuniu -e POSTGRES_PASSWORD=niuniu_local_test_pw -e POSTGRES_DB=niuniu_upgrade \
  -v "$(mktemp -d)/pgdata:/var/lib/postgresql/data" postgres:16-alpine

# 2. 施加旧版 schema 与旧数据
docker exec -i niuniu-pg-upgrade psql -U niuniu -d niuniu_upgrade -v ON_ERROR_STOP=1 -q \
  < internal/migration/testdata/schema_postgres_v0.8.11.sql
docker exec -i niuniu-pg-upgrade psql -U niuniu -d niuniu_upgrade -v ON_ERROR_STOP=1 -q \
  < internal/migration/testdata/seed_v0811.sql

# 3. 用当前 main 的 server 迁移入口升级（真实启动一次 server 后优雅退出）
mkdir -p web/dist && touch web/dist/.gitkeep
go build -o /tmp/niuniu-server ./cmd/niuniu
HOME="$(mktemp -d)" \
NIUNIU_STORAGE_DRIVER=postgres \
NIUNIU_STORAGE_POSTGRES_DSN='postgres://niuniu:niuniu_local_test_pw@127.0.0.1:55432/niuniu_upgrade?sslmode=disable' \
NIUNIU_SERVER_HOST=127.0.0.1 NIUNIU_SERVER_PORT=39111 \
NIUNIU_AUTH_ENABLED=false NIUNIU_AUTH_SECRET='local-test-secret-not-a-real-key' \
NIUNIU_INTEGRATION_KEYRING_BACKEND=file NIUNIU_TELEMETRY_ENABLED=false \
/tmp/niuniu-server &   # 等待 HTTP 监听后 kill -TERM

# 4. 对真实 PG 运行测试与 schema 对比
NIUNIU_TEST_PG_DSN='postgres://niuniu:niuniu_local_test_pw@127.0.0.1:55432/niuniu_upgrade?sslmode=disable' \
  go test ./internal/store -run 'Bot|Pg|PG|First|Convergence|Observe' -count=1
NIUNIU_TEST_PG_DSN=... go test ./internal/migration \
  -run 'TestPostgresUpgradeFromV0811|TestDropWorkflowTables_Postgres' -count=1
cd .. && make schema-diff
```

## 自动化回归测试

- `server/internal/migration/postgres_upgrade_v0811_test.go` — `TestPostgresUpgradeFromV0811`
  - 在独立 schema 中施加 v0.8.11 schema + `seed_v0811.sql`，按 `main.go` + `server.New` 顺序执行完整启动迁移链两次；
  - 断言新表/索引/触发器/外键、旧数据保留、legacy IM 映射到 pending `bot_chat_requests`、重复启动每表行数不变、升级后约束与审计触发器生效。
- `server/internal/store/bot_first_migration_test.go` — `TestMigrateIMBotLegacyChats` 与 `TestMigrateIMBotBotFirst_OldSchemaUpgrade` 已改为 SQLite + PostgreSQL 双驱动：
  - 单 Bot Owner：旧 chat/thread 自动映射为 `bot_chat_bindings`；多 Bot / 无 Bot：生成 pending `bot_chat_requests`；disabled chat 跳过；幂等重跑。
- `server/internal/store/imbot_convergence_migration_test.go` — `TestMigrateIMBotLegacyConvergence` 已改为双驱动，在 PostgreSQL 上验证：
  - observe/employee 旧 chat → `purpose=observe` binding + `bot_observe_configs` + allowlist 复制；
  - 旧观察消息 → `bot_observe_messages`（`event_key=legacy:<id>`、untrusted、去重、幂等）；
  - 多 Bot 群聊/thread → pending `bot_chat_requests`；
  - onboarding token scope 归一化；旧表保留。
- `server/internal/store/bot_schema_pg_test.go` — PG 约束/审计触发器契约测试。

> 说明：v0.8.11 旧库中尚无 `bots` 表，因此真实升级首次迁移时 `MigrateIMBotLegacyChats` 走“0 Bot → 生成 pending `bot_chat_requests`”分支；单 Bot / 多 Bot 自动映射与 observe 配置/观察消息迁移由上面的 PG 双驱动测试覆盖。

## 2026-12-27 实测结果

环境：Docker `postgres:16-alpine`（PostgreSQL 16.16，aarch64），Go 1.25。

脚本输出摘要（`./scripts/pg-upgrade-verify.sh`）：

```
PASS  postgres ready: PostgreSQL 16.16 on 127.0.0.1:55432
PASS  old schema fixture matches git tag v0.8.11
PASS  applied v0.8.11 PostgreSQL schema
PASS  seeded legacy users/orgs/projects/workspaces and im_bot_* data
PASS  pre-upgrade bots table absent = t
PASS  pre-upgrade legacy im_bot_chats rows = 3
PASS  built current main server binary
PASS  server startup migration completed against v0.8.11 database
PASS  missing Bot/IM tables after upgrade = 0
PASS  missing Bot indexes after upgrade = 0
PASS  append-only audit trigger present = 1
PASS  deferred FK fk_bot_tasks_bot_run_id present = 1
PASS  bot_runs.project_id NOT NULL = NO
PASS  retired ops_* tables dropped = 0
PASS  legacy users preserved = 2
PASS  legacy organization preserved = 1
PASS  legacy projects preserved = 2
PASS  legacy issue preserved = 1
PASS  legacy workspace row preserved = 1
PASS  legacy im_bot_channels preserved = 1
PASS  legacy im_bot_chats table dropped = t
PASS  legacy im_bot_threads table dropped = t
PASS  legacy im_bot_chat_messages table dropped = t
PASS  legacy onboarding token backfilled = 1
PASS  legacy chats without Bots -> pending requests = 3
PASS  legacy thread request records issue = 1
PASS  disabled legacy chat not migrated = 0
PASS  second startup pass is a no-op (all table row counts unchanged)
ok  	github.com/niuniu-dev/niuniu/internal/store	24.424s
PASS  store Bot/PG tests passed against Docker PostgreSQL
ok  	github.com/niuniu-dev/niuniu/internal/migration	2.686s
PASS  PostgreSQL upgrade migration tests passed against Docker PostgreSQL
OK: no table-level drift detected between SQLite and PostgreSQL schemas
PASS  make schema-diff reported no drift

ALL CHECKS PASSED
```

结论：v0.8.11 旧库可成功升级到当前 main；Bot/IM 表、索引、外键与审计触发器齐全；非 IM 旧数据与 `im_bot_channels` 保留、旧项目级 IM 数据迁移后旧表整体 DROP；`MigrateIMBotLegacyChats` 在 PostgreSQL 上行为正确且幂等；连续启动两次无副作用；无未通过项。

## 验证过程中发现并修复的问题

1. **`TestPGSmoke_ServerSettings` 在真实 PG 上失败**：测试插入 `server_settings.updated_by=1` 但未先创建用户，SQLite 路径未开启外键故未暴露，PG 触发 `server_settings_updated_by_fkey`。修复为使用 `seedPGSmoke` 创建用户。
2. **`NIUNIU_STORAGE_POSTGRES_DSN` 环境变量未生效**：`config-postgres.example.yaml` 声明了该覆盖，但 `storage.postgres.dsn` 既无默认值也未 `BindEnv`，viper `Unmarshal` 读不到它（导致仅用环境变量启动服务器时回退到空 DSN）。已在 `Load()` 中显式绑定并补 `TestLoad_PostgresEnvOverrides`。
3. **PG schema 的延迟外键 DO 块未按 schema 作用域判断**：`schema_postgres.sql` 中 `pg_constraint` 探测未限定 namespace，列存在性检查硬编码 `table_schema = 'public'`。当目标库的 `public` 已有同名约束（例如对已升级库运行 `NIUNIU_TEST_PG_DSN` 测试、或部署在非 `public` schema）时，隔离 schema 内的外键会被错误跳过，`TestBotSchemas_PostgresConstraints` 的 deferred FK 断言因此失败。已改为 `current_schemas(false)` 作用域，并在升级测试中断言 6 个延迟外键（含 `fk_bot_tasks_bot_run_id`）。
4. **同类 catalog 探测（硬编码 `public`/未限定 namespace）**：`store/migrate.go` 的 `fk_*_created_by` 与 `project_learnings` 探测、`store/migrate_alias.go` 的旧 UNIQUE/别名约束探测、`migration/drop_legacy_phase7.go`、`migration/migrate_owner_model.go`、`migration/migrate_drop_harness_spec_owner.go` 统一改为 `current_schemas(false)`，保证在非 `public` schema 与测试 schema 隔离下行为一致。

## Session 统一模型升级验证（Phase 6，2026-12-31）

Session 统一迁移（`workspaces` + `bot_tasks` → `sessions` / `session_*`，并删除 Issue/Intake 域表）
另有独立的一键验证脚本：

```bash
server/scripts/pg-session-upgrade-verify.sh
```

脚本在 Docker 临时 PostgreSQL 16 容器（默认 `127.0.0.1:55433`）上施加
`internal/store/testdata/schema_postgres_session_unification_legacy.sql` 旧 schema 与
workspaces / bot_tasks / issue 种子数据，运行 `TestSessionUnificationPostgresUpgrade`（含两次
`MigrateSessionUnification` 幂等校验与 `TestBotSchemas_PostgresConstraints`），最后执行
`make schema-diff`。通过标准为末尾输出 `ALL CHECKS PASSED`。

2026-12-31 Phase 6 实跑结果：`ALL CHECKS PASSED`（`sessions=5 orphan_tasks=1
orphan_workspaces_dropped=1 status_conflicts=0 backfilled_bot_projects=1
broken_dependencies_dropped=0`，schema-diff 无漂移）。`server/scripts/pg-upgrade-verify.sh`
（v0.8.11 → 当前 main 含 Session 统一迁移）同期复跑同样 `ALL CHECKS PASSED`。
