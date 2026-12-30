-- ============================================================
-- Projects table
-- ============================================================
CREATE TABLE IF NOT EXISTS projects (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL,
    description TEXT DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'active',
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    color       TEXT DEFAULT NULL,
    -- Per-project schedule (5-field cron, server local time) for the automatic
    -- automatic memory-maintenance schedule. Empty means OFF (the default); a
    -- non-empty cron opts the project in. When enabled the UI suggests 33 3 3 * *.
    memory_sweep_cron TEXT NOT NULL DEFAULT '',
    -- Default agent CLI for workspaces created under this project. Pre-selected
    -- in the create UI and used verbatim when a workspace is auto-created from
    -- an issue. Mirrors workspaces.cli_type's closed set.
    default_cli_type TEXT NOT NULL DEFAULT 'claude' CHECK (default_cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu','dsh')),
    -- Default subscription-platform provider for workspaces created under this
    -- project. Inherited by a new workspace's env_provider_id at creation time
    -- (a snapshot; the workspace can override afterward). NULL = no default.
    env_provider_id INTEGER DEFAULT NULL REFERENCES env_providers(id) ON DELETE SET NULL,
    env_provider_group TEXT NOT NULL DEFAULT '', -- bind to a provider GROUP instead of one provider
    -- Per-project workspace auto-cleanup policy. cleanup_enabled=0 (default) is
    -- OFF; when 1, an hourly sweeper deletes each workspace (and its issue) whose
    -- linked issue falls in one of cleanup_statuses (comma-separated subset of
    -- 'completed','not_started') and that has had no activity for at least
    -- cleanup_inactive_days days. 0 days means the policy is inert.
    cleanup_enabled       INTEGER NOT NULL DEFAULT 0,
    cleanup_inactive_days INTEGER NOT NULL DEFAULT 0,
    cleanup_statuses      TEXT NOT NULL DEFAULT 'completed,not_started',
    -- The project's 底线 (floor): a single shell command that must exit 0 before
    -- an issue may complete. Empty (default) = no floor, completion is not gated.
    -- This is the one engineering standard that is universally applicable and has
    -- no sensible default, because only the user knows how their project builds.
    -- It is deliberately a plain project column rather than a harness_specs row:
    -- that table is a global library keyed by (category, name), so it cannot hold
    -- a different command per project. The floor gate reads this column directly.
    floor_command      TEXT NOT NULL DEFAULT '',
    floor_timeout_sec  INTEGER NOT NULL DEFAULT 600,
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Repositories table
-- ============================================================
CREATE TABLE IF NOT EXISTS repositories (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    name           TEXT NOT NULL,
    path           TEXT NOT NULL,
    git_remote     TEXT DEFAULT '',
    default_branch TEXT DEFAULT 'main',
    owner_type     TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id       INTEGER NOT NULL DEFAULT 0,
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Columns table
-- ============================================================
CREATE TABLE IF NOT EXISTS columns (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id        INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name              TEXT NOT NULL,
    position          INTEGER NOT NULL DEFAULT 0,
    lifecycle_mapping TEXT NOT NULL DEFAULT '',
    reviewer_agent    TEXT,
    phase_prompt      TEXT,
    auto_advance      INTEGER NOT NULL DEFAULT 0
);

-- ============================================================
-- Issues table
-- ============================================================
CREATE TABLE IF NOT EXISTS issues (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    column_id           INTEGER NOT NULL REFERENCES columns(id) ON DELETE CASCADE,
    title               TEXT NOT NULL,
    description         TEXT DEFAULT '',
    priority            INTEGER DEFAULT 0,
    position            INTEGER NOT NULL DEFAULT 0,
    lifecycle_status    TEXT NOT NULL DEFAULT 'created',
    start_date          TEXT DEFAULT '',
    due_date            TEXT DEFAULT '',
    estimate_type       TEXT DEFAULT '',
    estimate            REAL DEFAULT 0,
    actual_time         REAL DEFAULT 0,
    external_source     TEXT DEFAULT '',
    external_id         TEXT DEFAULT '',
    external_url        TEXT DEFAULT '',
    external_snapshot_at TIMESTAMP DEFAULT NULL,
    external_comments_snapshot    TEXT DEFAULT '',
    external_comments_snapshot_at TIMESTAMP DEFAULT NULL,
    goal_condition      TEXT NOT NULL DEFAULT '',
    parent_issue_id     INTEGER REFERENCES issues(id) ON DELETE SET NULL,
    issue_type          TEXT NOT NULL DEFAULT 'task' CHECK (issue_type IN ('task','epic')),
    exec_wave           INTEGER NOT NULL DEFAULT 0,
    exec_status         TEXT NOT NULL DEFAULT 'idle' CHECK (exec_status IN ('idle','running','done','failed','paused','reviewing','gate_checking','gate_blocked','waiting_input','abandoned')),
    exec_status_reason  TEXT,
    -- completion_profile_id: issue-level auto-completion profile. NULL inherits
    -- the project default (completion_settings). Added to existing DBs by
    -- migrate.go (addColumnIfNotExists) without a CHECK.
    completion_profile_id INTEGER DEFAULT NULL REFERENCES completion_profiles(id) ON DELETE SET NULL,
    created_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by          INTEGER DEFAULT NULL REFERENCES users(id) ON DELETE SET NULL
);

-- ============================================================
-- Issue execution timeline (AI-native board stage 7, spec section 23.7):
-- first-class append-only log of an issue's execution trajectory.
-- ============================================================
CREATE TABLE IF NOT EXISTS issue_exec_events (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    issue_id     INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    workspace_id INTEGER,
    kind         TEXT NOT NULL CHECK (kind IN ('advance','gate','ask_user','terminal','cost','intervention','intake')),
    summary      TEXT NOT NULL,
    detail_json  TEXT,
    cost_usd     REAL NOT NULL DEFAULT 0,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_issue_exec_events_issue ON issue_exec_events(issue_id, created_at);

-- ============================================================
-- Issue checklists table
-- ============================================================
CREATE TABLE IF NOT EXISTS issue_checklists (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    issue_id     INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    title        TEXT NOT NULL,
    is_completed INTEGER NOT NULL DEFAULT 0,
    position     INTEGER NOT NULL DEFAULT 0,
    -- kind separates manual/agent execution items ('task', the default and the
    -- pre-existing behavior) from Brief-materialized acceptance items
    -- ('acceptance'); acceptance rows carry the brief version they came from.
    -- Added to existing DBs by migrate.go without a CHECK.
    kind         TEXT NOT NULL DEFAULT 'task',
    brief_id     INTEGER DEFAULT NULL REFERENCES task_briefs(id) ON DELETE SET NULL,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Issue comments table
-- ============================================================
CREATE TABLE IF NOT EXISTS issue_comments (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    issue_id   INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    author     TEXT NOT NULL DEFAULT '',
    content    TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Issue activities table
-- ============================================================
CREATE TABLE IF NOT EXISTS issue_activities (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    issue_id   INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    action     TEXT NOT NULL,
    field      TEXT DEFAULT '',
    old_value  TEXT DEFAULT '',
    new_value  TEXT DEFAULT '',
    author     TEXT DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Harness specs table (engineering standard definitions)
-- ============================================================
-- harness_specs is a single GLOBAL engineering-standards library. It is NOT
-- owner-scoped and NOT project-scoped: the per-kanban relationship lives in
-- column_gate_specs (column_id <-> spec_id). The former scope/project_id/
-- owner_type/owner_id columns were dropped (migration MigrateDropHarnessSpecOwner).
CREATE TABLE IF NOT EXISTS harness_specs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    category    TEXT NOT NULL CHECK (category IN ('commit', 'quality', 'workflow', 'agent')),
    name        TEXT NOT NULL,
    enabled     INTEGER NOT NULL DEFAULT 1,
    severity    TEXT NOT NULL DEFAULT 'warning' CHECK (severity IN ('error', 'warning', 'info')),
    config      TEXT NOT NULL DEFAULT '{}',
    -- kind values are validated at the service layer (validateSpecInput +
    -- harness.IsValidKind). No DB CHECK to keep parity with the migration
    -- path (addColumnIfNotExists cannot retrofit a CHECK on existing DBs).
    kind                TEXT    NOT NULL DEFAULT 'regex_match',
    target              TEXT    NOT NULL DEFAULT '',
    pattern             TEXT    NOT NULL DEFAULT '',
    pattern_flags       TEXT    NOT NULL DEFAULT '',
    command             TEXT    NOT NULL DEFAULT '',
    timeout_sec         INTEGER NOT NULL DEFAULT 120,
    expected_exit_code  INTEGER NOT NULL DEFAULT 0,
    extract_regex       TEXT    NOT NULL DEFAULT '',
    threshold_value     REAL    NOT NULL DEFAULT 0,
    threshold_op        TEXT    NOT NULL DEFAULT '',
    file_paths          TEXT    NOT NULL DEFAULT '[]',
    trigger_on          TEXT    NOT NULL DEFAULT 'phase_exit',
    judge_prompt        TEXT    NOT NULL DEFAULT '',
    judge_model         TEXT    NOT NULL DEFAULT 'claude-haiku-4-5-20251001',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(category, name)
);

CREATE INDEX IF NOT EXISTS idx_harness_specs_category ON harness_specs(category);
-- idx_harness_specs_kind is created by migrateHarnessSpecsTypedColumns in
-- store/migrate.go AFTER the kind column is ensured by addColumnIfNotExists.
-- CLAUDE.md rule: never CREATE INDEX in schema files for a column added by
-- a migration — schema runs first on existing DBs and would fail on the
-- unknown column (SQLSTATE 42703 on PG, "no such column" on SQLite).

-- ============================================================
-- Column gate specs (column-based Harness model: column 出口 gate spec 关联)
-- ============================================================
CREATE TABLE IF NOT EXISTS column_gate_specs (
    column_id     INTEGER NOT NULL REFERENCES columns(id) ON DELETE CASCADE,
    spec_id       INTEGER NOT NULL REFERENCES harness_specs(id) ON DELETE CASCADE,
    position      INTEGER NOT NULL DEFAULT 0,
    applicability TEXT NOT NULL DEFAULT 'if_routed' CHECK (applicability IN ('if_routed','always')),
    PRIMARY KEY (column_id, spec_id)
);
CREATE INDEX IF NOT EXISTS idx_column_gate_specs_column ON column_gate_specs(column_id);

-- Routing livelock counters (AI-native board, stage 5; spec
-- 2026-06-05-ai-native-board-execution-design.md §23.2): per (issue, column)
-- visit count. total routing steps for an issue = SUM(visit_count); a single
-- column's re-entry count = its visit_count. Written by advance_issue via raw
-- SQL (not modelled in sqlc, matching the stage-1a/4 migrate-only convention).
CREATE TABLE IF NOT EXISTS issue_route_visits (
    issue_id    INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    column_id   INTEGER NOT NULL REFERENCES columns(id) ON DELETE CASCADE,
    visit_count INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (issue_id, column_id)
);

-- ============================================================
-- Workspaces table
-- ============================================================
CREATE TABLE IF NOT EXISTS workspaces (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    issue_id       INTEGER REFERENCES issues(id) ON DELETE SET NULL,
    name           TEXT NOT NULL DEFAULT '',
    path           TEXT NOT NULL,
    status         TEXT NOT NULL DEFAULT 'created',
    agent_pid      INTEGER DEFAULT NULL,
    agent_status   TEXT DEFAULT 'idle',
    session_id     TEXT DEFAULT NULL,
    session_status TEXT DEFAULT 'idle',
    owner_type               TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id                 INTEGER NOT NULL DEFAULT 0,
    current_session_user_id  INTEGER DEFAULT NULL REFERENCES users(id) ON DELETE SET NULL,
    created_by               INTEGER DEFAULT NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    is_temporary   INTEGER NOT NULL DEFAULT 0,
    is_archived    INTEGER NOT NULL DEFAULT 0,
    archived_at    TIMESTAMP DEFAULT NULL,
    mcp_servers TEXT NOT NULL DEFAULT '[]',
    cli_type TEXT NOT NULL DEFAULT 'claude' CHECK (cli_type IN ('claude','codex','qwen','omp','goose','cursor','niuniu','dsh')),
    codex_sandbox_mode TEXT NOT NULL DEFAULT 'danger-full-access'
        CHECK (codex_sandbox_mode IN ('read-only','workspace-write','danger-full-access')),
    codex_approval_policy TEXT NOT NULL DEFAULT 'never'
        CHECK (codex_approval_policy IN ('untrusted','on-failure','on-request','never')),
    -- is_studio marks workspaces created via the "from local directory" studio
    -- flow (issue #232): they get a preset git Bash allowlist and a delivery
    -- hint in the IDE. 1 = studio, 0 = regular dev workspace.
    is_studio      INTEGER NOT NULL DEFAULT 0,
    strict_mcp_config INTEGER NOT NULL DEFAULT 0,
    -- language is the creating user's UI language code (e.g. 'zh-CN'); it seeds
    -- the "User Language" directive in generated CLAUDE.md/AGENTS.md and is
    -- inherited by epic-derived child workspaces. '' = unknown (generic directive).
    language TEXT NOT NULL DEFAULT '',
    -- env_provider_id is the subscription-platform provider this workspace
    -- uses directly (issue #653 simplification): at spawn, sceneenv.Resolve
    -- expands it per the workspace's cli_type without requiring a scene. NULL
    -- means no direct binding (fall back to scene-declared providers/presets).
    env_provider_id INTEGER DEFAULT NULL REFERENCES env_providers(id) ON DELETE SET NULL,
    env_provider_group TEXT NOT NULL DEFAULT '', -- bind to a provider GROUP instead of one provider
    -- provider NAME the workspace's agent process actually spawned with,
    -- recorded at each spawn from sceneenv.ActiveProvider ('' = none). NOT
    -- cleared on unbind: it describes the running process until the next
    -- spawn. See docs/superpowers/specs/2026-09-21-provider-group-reresolve-design.md.
    active_env_provider_name TEXT NOT NULL DEFAULT ''
);

-- ============================================================
-- Worktrees table (links repos to workspaces with git worktree paths)
-- ============================================================
CREATE TABLE IF NOT EXISTS worktrees (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id      INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    repository_id     INTEGER NOT NULL REFERENCES repositories(id),
    worktree_path     TEXT NOT NULL UNIQUE,
    branch            TEXT NOT NULL,
    base_branch       TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workspace_id, repository_id)
);

-- ============================================================
-- Workspace local-runner binding (Epic #526 子B)
-- Per-workspace desktop local-runner config. Workspace-scoped child (owner
-- inherited via the workspace FK). One row per workspace; presence/online is
-- in-memory only (the reverse-channel connection), never persisted.
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_local_runner (
    workspace_id         INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    local_dir            TEXT NOT NULL DEFAULT '',
    prompt_snippet       TEXT NOT NULL DEFAULT '',
    allowed_commands     TEXT NOT NULL DEFAULT '[]',
    always_allow_persist INTEGER NOT NULL DEFAULT 0,
    created_at           TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at           TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Comments table
-- ============================================================
-- side / commit_sha / blob_sha / context_lines are the anchor (#683 wave 1): a
-- line number alone silently re-points at whatever now occupies that line after
-- the agent edits the file. The context snapshot lets the reader relocate the
-- comment, or mark it outdated — never silently drift.
-- resolved is the REVIEW verdict and is orthogonal to sent_to_agent (a one-shot
-- delivery/outbox flag): a comment can be delivered and still unresolved.
-- NOTE: the columns after created_at are appended in the same order migrate.go
-- adds them, so fresh and upgraded databases end up with identical layouts.
CREATE TABLE IF NOT EXISTS comments (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id  INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    repo          TEXT NOT NULL DEFAULT '',
    file_path     TEXT NOT NULL,
    line_number   INTEGER,
    content       TEXT NOT NULL,
    sent_to_agent BOOLEAN DEFAULT FALSE,
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    side          TEXT NOT NULL DEFAULT 'new',
    commit_sha    TEXT NOT NULL DEFAULT '',
    blob_sha      TEXT NOT NULL DEFAULT '',
    context_lines TEXT NOT NULL DEFAULT '',
    resolved      BOOLEAN NOT NULL DEFAULT FALSE,
    resolved_at   TIMESTAMP DEFAULT NULL,
    resolved_by   TEXT NOT NULL DEFAULT ''
);

-- ============================================================
-- Workspace environment variables table
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_env (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    key          TEXT NOT NULL,
    value        TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workspace_id, key)
);

-- ============================================================
-- Indexes
-- ============================================================
CREATE INDEX IF NOT EXISTS idx_columns_project_position ON columns(project_id, position);
CREATE INDEX IF NOT EXISTS idx_issues_column_position ON issues(column_id, position);
-- idx_issues_exec_status lives in migrate.go (exec_status is a migration-added column).
-- Workspace-by-issue lookup (1:1 reverse; used by GetWorkspaceByIssue)
CREATE INDEX IF NOT EXISTS idx_workspaces_issue ON workspaces(issue_id);
CREATE INDEX IF NOT EXISTS idx_issue_checklists_issue ON issue_checklists(issue_id, position);
CREATE INDEX IF NOT EXISTS idx_issue_comments_issue ON issue_comments(issue_id, created_at);
CREATE INDEX IF NOT EXISTS idx_issue_activities_issue ON issue_activities(issue_id, created_at);
CREATE INDEX IF NOT EXISTS idx_worktrees_workspace ON worktrees(workspace_id);
CREATE INDEX IF NOT EXISTS idx_worktrees_repository ON worktrees(repository_id);
CREATE INDEX IF NOT EXISTS idx_comments_workspace ON comments(workspace_id);
CREATE INDEX IF NOT EXISTS idx_workspace_env_workspace ON workspace_env(workspace_id);
-- Note: idx_workspaces_created_by is created by migrate.go after
-- addColumnIfNotExists adds the column. Declaring it here would fail on
-- upgraded DBs where CREATE TABLE IF NOT EXISTS no-ops and created_by
-- therefore doesn't exist at schema-execution time.

-- ============================================================
-- Agent messages history (AI CLI chat history)
-- ============================================================
CREATE TABLE IF NOT EXISTS agent_messages (
    id                 TEXT PRIMARY KEY,
    workspace_id       INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    role               TEXT NOT NULL,            -- 'user' | 'assistant' | 'system'
    content            TEXT NOT NULL DEFAULT '', -- text content
    message_id         TEXT NOT NULL,            -- groups events within one turn
    event_type         TEXT NOT NULL DEFAULT 'text', -- text|tool_use|tool_result|thinking|system_info|done|error
    tool_name          TEXT DEFAULT '',          -- tool name (tool_use/tool_result events)
    tool_input         TEXT DEFAULT '',          -- tool input summary (tool_use events)
    tool_use_id        TEXT DEFAULT '',          -- links tool_use to tool_result
    is_error           INTEGER NOT NULL DEFAULT 0, -- 1 if tool_result is an error
    cost_usd           REAL DEFAULT 0,          -- total cost (done events)
    num_turns          INTEGER DEFAULT 0,       -- total turns (done events)
    duration_ms        INTEGER DEFAULT 0,       -- total duration ms (done events)
    input_tokens       INTEGER DEFAULT 0,       -- input tokens (done events)
    output_tokens      INTEGER DEFAULT 0,       -- output tokens (done events)
    harness_run_id     INTEGER,                 -- legacy column; harness_runs table dropped, no FK
    attachments        TEXT DEFAULT NULL,            -- JSON array of attachment metadata
    workspace_agent_id INTEGER,
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_agent_messages_ws
    ON agent_messages(workspace_id, created_at);

-- ============================================================
-- Workspace cost records — permanent, never deleted by /clear
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_costs (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id   INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    session_id     TEXT DEFAULT '',          -- claude session id
    message_id     TEXT DEFAULT '',          -- correlates with agent_messages
    cost_usd       REAL NOT NULL DEFAULT 0,  -- cost for this interaction
    num_turns      INTEGER NOT NULL DEFAULT 0,
    duration_ms    INTEGER NOT NULL DEFAULT 0,
    harness_run_id INTEGER,                 -- legacy column; harness_runs table dropped, no FK
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_workspace_costs_ws
    ON workspace_costs(workspace_id, created_at);

-- ============================================================
-- Per-workspace lifetime stats (token by type + message counts).
-- Survives /clear. owner_type/owner_id are denormalized from
-- workspaces for fast per-owner aggregation; NOT a top-level owned
-- table (excluded from topLevelOwnedTables, like
-- external_provider_credentials).
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_stats (
    workspace_id          INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    owner_type            TEXT    NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id              INTEGER NOT NULL DEFAULT 0,
    user_message_count    INTEGER NOT NULL DEFAULT 0,
    ai_message_count      INTEGER NOT NULL DEFAULT 0,
    interaction_count     INTEGER NOT NULL DEFAULT 0,
    total_turns           INTEGER NOT NULL DEFAULT 0,
    total_duration_ms     INTEGER NOT NULL DEFAULT 0,
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    last_activity_at      TIMESTAMP,
    updated_at            TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_workspace_stats_owner ON workspace_stats (owner_type, owner_id);

-- ============================================================
-- Hourly token history (workspace grain, one year retention).
-- owner-grain reporting derives via JOIN workspaces + SUM.
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_token_hourly (
    workspace_id          INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    bucket_hour           TIMESTAMP NOT NULL,
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    interaction_count     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (workspace_id, bucket_hour)
);
CREATE INDEX IF NOT EXISTS idx_workspace_token_hourly_time ON workspace_token_hourly (bucket_hour);

-- ============================================================
-- Hourly token history at SUBSCRIPTION-PLATFORM (env_providers) grain,
-- three months retention. workspace_token_hourly answers "which workspace
-- burned tokens"; this answers "which platform did we burn them ON", so a
-- user can compare consumption across the platforms and see how much of a
-- plan's quota each hour used.
--
-- owner_type/owner_id are part of the PK (denormalized from the CONSUMING
-- workspace, like workspace_stats). They cannot be derived by JOINing
-- env_providers: the seeded default providers are shared rows
-- (owner_id = 0), so a JOIN would attribute every user's consumption to
-- owner 0. Keying on the consumer keeps per-owner reporting correct while
-- still letting several owners share one platform config.
-- ============================================================
CREATE TABLE IF NOT EXISTS provider_token_hourly (
    provider_id           INTEGER NOT NULL REFERENCES env_providers(id) ON DELETE CASCADE,
    owner_type            TEXT    NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id              INTEGER NOT NULL DEFAULT 0,
    bucket_hour           TIMESTAMP NOT NULL,
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    interaction_count     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (provider_id, owner_type, owner_id, bucket_hour)
);
CREATE INDEX IF NOT EXISTS idx_provider_token_hourly_time ON provider_token_hourly (bucket_hour);
CREATE INDEX IF NOT EXISTS idx_provider_token_hourly_owner ON provider_token_hourly (owner_type, owner_id, bucket_hour);

-- ============================================================
-- Rate-limit event log (one row per 429 quota rejection), three months
-- retention. env_providers.cooldown_until is a single mutable cell that the
-- next 429 overwrites, so it cannot answer "how often does this platform
-- throttle us and for how long". This table keeps the flow:
--
--   triggered_at -> the 429 was detected and the provider went into cooldown
--   reset_at     -> the reset time parsed out of the platform's error text
--   resumed_at   -> the provider was actually SELECTED for a spawn again
--                   (the real "unblocked and back in use" moment, which
--                   trails reset_at by however long the workspace was idle)
--
-- resumed_at stays NULL while the provider is still sidelined, so
-- "currently limited" is a NULL check and blocked duration is
-- resumed_at - triggered_at. cleared_manually marks the rows where the user
-- cut the cooldown short via the provider list instead of waiting.
-- ============================================================
CREATE TABLE IF NOT EXISTS provider_rate_limit_events (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    provider_id     INTEGER NOT NULL REFERENCES env_providers(id) ON DELETE CASCADE,
    -- The workspace whose turn hit the limit. SET NULL so deleting a
    -- workspace keeps the platform-level history intact.
    workspace_id    INTEGER REFERENCES workspaces(id) ON DELETE SET NULL,
    owner_type      TEXT    NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    triggered_at    TIMESTAMP NOT NULL,
    reset_at        TIMESTAMP NOT NULL,
    resumed_at      TIMESTAMP,
    cleared_manually INTEGER NOT NULL DEFAULT 0,
    -- Trimmed excerpt of the platform's 429 text, for diagnosing which quota
    -- (5-hour / weekly / token-plan) actually tripped.
    detail          TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_provider_rate_limit_events_provider ON provider_rate_limit_events (provider_id, triggered_at);
CREATE INDEX IF NOT EXISTS idx_provider_rate_limit_events_owner ON provider_rate_limit_events (owner_type, owner_id, triggered_at);
CREATE INDEX IF NOT EXISTS idx_provider_rate_limit_events_open ON provider_rate_limit_events (provider_id, resumed_at);

-- ============================================================
-- Session state snapshots — captures workspace file/git state when a
-- Claude session goes idle, so the next --resume can detect external
-- changes (manual edits, git pull, sibling-process commits) and inject
-- a system note into the conversation. One row per (workspace, session).
-- ============================================================
CREATE TABLE IF NOT EXISTS session_state (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id  INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    session_id    TEXT NOT NULL,
    repo_states   TEXT NOT NULL DEFAULT '{}',  -- JSON: {worktree_path: {commit_sha, dirty_hash, dirty_files}}
    last_user_msg TEXT NOT NULL DEFAULT '',    -- summary for resume banner
    -- last observed context-window occupancy (tokens) of the agent session, so
    -- auto-compact survives process restarts on long --resume conversations.
    last_context_tokens INTEGER NOT NULL DEFAULT 0,
    snapshot_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workspace_id, session_id)
);

CREATE INDEX IF NOT EXISTS idx_session_state_ws
    ON session_state(workspace_id);

-- ============================================================
-- Agents table (file-based agent metadata)
-- ============================================================
CREATE TABLE IF NOT EXISTS agents (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT NOT NULL UNIQUE,
    description  TEXT NOT NULL DEFAULT '',
    dir_path     TEXT NOT NULL,
    file_hash    TEXT NOT NULL DEFAULT '',
    source_url   TEXT,
    driver       TEXT NOT NULL DEFAULT 'claude-cli',
    capabilities TEXT NOT NULL DEFAULT '',
    owner_type   TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id     INTEGER NOT NULL DEFAULT 0,
    created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Community agents cache (for registry)
-- ============================================================
CREATE TABLE IF NOT EXISTS community_agents (
    id            TEXT PRIMARY KEY,
    registry_name TEXT NOT NULL,
    name          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    content       TEXT NOT NULL DEFAULT '',
    author        TEXT NOT NULL DEFAULT '',
    tags          TEXT NOT NULL DEFAULT '[]',
    source_url    TEXT NOT NULL DEFAULT '',
    cached_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(registry_name, name)
);

-- ============================================================
-- Workspace tasks table (agent task tracking)
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_tasks (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id   INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    agent_task_id  TEXT    NOT NULL,
    subject        TEXT    NOT NULL,
    description    TEXT    NOT NULL DEFAULT '',
    active_form    TEXT    NOT NULL DEFAULT '',
    status         TEXT    NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'in_progress', 'completed', 'deleted', 'interrupted')),
    phase          TEXT    NOT NULL DEFAULT 'tasks',
    message_id     TEXT    NOT NULL DEFAULT '',
    batch_id       TEXT    NOT NULL DEFAULT '',
    harness_run_id INTEGER,                 -- legacy column; harness_runs table dropped, no FK
    started_at     DATETIME,
    completed_at   DATETIME,
    created_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workspace_id, agent_task_id)
);

CREATE INDEX IF NOT EXISTS idx_workspace_tasks_ws_batch
    ON workspace_tasks(workspace_id, batch_id);

-- ============================================================
-- Pinned chat messages (workspace-scoped; owner inherited via workspace)
-- Bookmarks for individual chat-flow messages so the user can jump back to
-- them from the pin panel. message_id is the stable server messageId
-- (DOM id = msg-<message_id>); preview is captured at pin time so the panel
-- can render even when the message is not currently loaded (pagination).
-- ============================================================
CREATE TABLE IF NOT EXISTS pinned_messages (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    message_id   TEXT    NOT NULL,
    role         TEXT    NOT NULL DEFAULT '',
    preview      TEXT    NOT NULL DEFAULT '',
    created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workspace_id, message_id)
);

CREATE INDEX IF NOT EXISTS idx_pinned_messages_ws
    ON pinned_messages(workspace_id, created_at);

-- ============================================================
-- Quick actions table (global, shared across all workspaces)
-- ============================================================
CREATE TABLE IF NOT EXISTS quick_actions (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    label      TEXT NOT NULL,
    content    TEXT NOT NULL,
    auto_send  INTEGER NOT NULL DEFAULT 0,
    position   INTEGER NOT NULL DEFAULT 0,
    owner_type TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id   INTEGER NOT NULL DEFAULT 0,
    slug       TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_quick_actions_position ON quick_actions(position);
-- idx_quick_actions_owner_slug is created in store/migrate.go after the
-- slug column is added by addAssetSlugColumns, since pre-scene-feature DBs
-- don't have the column yet (CREATE INDEX would fail with SQLSTATE 42703).

-- ============================================================
-- Workspace queue (persistent message queue for agent conversations)
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_queue (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    content      TEXT NOT NULL,
    position     REAL NOT NULL DEFAULT 0,
    source       TEXT NOT NULL DEFAULT 'user',
    attachments  TEXT DEFAULT NULL,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_workspace_queue_ws_pos
    ON workspace_queue(workspace_id, position);

-- ============================================================
-- Workspace schedules (cron and one-time scheduled tasks)
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_schedules (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id  INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name          TEXT NOT NULL DEFAULT '',
    default_message TEXT NOT NULL DEFAULT '',
    schedule_type TEXT NOT NULL CHECK (schedule_type IN ('cron', 'once')),
    cron_expr     TEXT NOT NULL DEFAULT '',
    run_at        TIMESTAMP,
    enabled       INTEGER NOT NULL DEFAULT 1,
    fired_at      TIMESTAMP,
    last_run_at   TIMESTAMP,
    action_kind   TEXT NOT NULL DEFAULT 'agent_message',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_workspace_schedules_ws
    ON workspace_schedules(workspace_id);

-- ============================================================
-- Schedule runs table (execution log for schedules)
-- ============================================================
CREATE TABLE IF NOT EXISTS schedule_runs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    schedule_id  INTEGER NOT NULL REFERENCES workspace_schedules(id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    status       TEXT NOT NULL CHECK (status IN ('triggered', 'skipped', 'failed')),
    message      TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_schedule_runs_schedule_time
    ON schedule_runs(schedule_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_schedule_runs_workspace
    ON schedule_runs(workspace_id, created_at DESC);

-- ============================================================
-- Env Presets table (environment variable configuration groups)
-- ============================================================
CREATE TABLE IF NOT EXISTS env_presets (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    env         TEXT NOT NULL DEFAULT '{}',  -- JSON: Record<string, string>
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    slug        TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- idx_env_presets_owner_slug is created in store/migrate.go after the
-- slug column is added by addAssetSlugColumns (existing DBs predate it).

-- ============================================================
-- Env accounts table (subscription-platform credential references)
-- An env account holds a real API key/token for a subscription platform
-- (e.g. DeepSeek, 智谱, MiniMax). Env presets reference accounts via a
-- ${ACCOUNT:<name>} placeholder in an env value instead of embedding the
-- secret inline; sceneenv.Resolve substitutes the account's api_key at
-- spawn time. One account can be referenced by many presets, so changing
-- the key once updates every agent that uses it.
-- ============================================================
CREATE TABLE IF NOT EXISTS env_accounts (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL,
    platform    TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    api_key     TEXT NOT NULL DEFAULT '',
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    slug        TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_env_accounts_owner_slug ON env_accounts(owner_type, owner_id, slug);

-- ============================================================
-- Env providers table (unified subscription-platform configs)
-- A provider holds natural model-endpoint fields plus a base_url PER protocol
-- (anthropic / openai), so one provider serves multiple agent types — at spawn
-- the agent's cli_type picks the protocol (claude→anthropic, codex/qwen/omp/
-- goose→openai) and uses base_urls[protocol]. api_key is a literal secret or a
-- "${ACCOUNT:<name>}" reference. Expand turns the fields into the correct env
-- key/value pair for that agent, so the user configures once per protocol
-- instead of hand-writing raw env var names per agent.
-- ============================================================
CREATE TABLE IF NOT EXISTS env_providers (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT NOT NULL,
    platform      TEXT NOT NULL DEFAULT '',
    description   TEXT NOT NULL DEFAULT '',
    base_urls     TEXT NOT NULL DEFAULT '{}',  -- JSON: Record<protocol, base_url> e.g. {"anthropic":"...","openai":"..."}
    api_key       TEXT NOT NULL DEFAULT '',
    model         TEXT NOT NULL DEFAULT '',
    haiku_model   TEXT NOT NULL DEFAULT '',
    sonnet_model  TEXT NOT NULL DEFAULT '',
    opus_model    TEXT NOT NULL DEFAULT '',
    subagent_model TEXT NOT NULL DEFAULT '',
    codex_model   TEXT NOT NULL DEFAULT '', -- codex-specific model; empty = use model
    extra_env     TEXT NOT NULL DEFAULT '{}',  -- JSON: Record<string, string> passthrough
    context_window INTEGER NOT NULL DEFAULT 0, -- model context window in tokens (0 = unknown)
    group_name    TEXT NOT NULL DEFAULT '',   -- fallback group; empty = standalone
    group_position INTEGER NOT NULL DEFAULT 0, -- manual order within group; smaller = used first for fallback
    enabled       INTEGER NOT NULL DEFAULT 1,  -- 1 = usable; 0 = manually disabled (out of rotation)
    cooldown_until TIMESTAMP,                 -- rate-limit reset time; provider is skipped while in the future (NULL = healthy)
    owner_type    TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id      INTEGER NOT NULL DEFAULT 0,
    slug          TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_env_providers_owner_slug ON env_providers(owner_type, owner_id, slug);

-- ============================================================
-- Capability backends table (video-creation capability config)
-- Deliberately separate from env_providers: those serve the agent's LLM
-- accounts, these bind tool-layer generation services (tts / image / video)
-- to a backend adapter implementation, and are projected into the capability
-- module process as NN_CAP_<CAP>_* environment variables.
-- owner_type 'workspace' (owner_id = workspace id) is a per-workspace
-- override; 'user' is a global default (owner_id = user id, 0 = system-wide
-- when auth is off). ResolveEnv prefers the workspace row per capability.
-- api_key is stored inline and NEVER returned by the API (has_api_key only).
-- UNIQUE keeps one name per (owner, module, capability).
-- ============================================================
CREATE TABLE IF NOT EXISTS capability_backends (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type    TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','workspace')),
    owner_id      INTEGER NOT NULL DEFAULT 0,
    module        TEXT NOT NULL DEFAULT '',   -- capability module name (e.g. video-gen)
    capability    TEXT NOT NULL DEFAULT '',   -- capability family: tts | image | video
    backend       TEXT NOT NULL DEFAULT '',   -- adapter implementation name (e.g. openai-compat)
    name          TEXT NOT NULL DEFAULT '',   -- user-facing label for this binding
    base_url      TEXT NOT NULL DEFAULT '',
    api_key       TEXT NOT NULL DEFAULT '',
    extra_config  TEXT NOT NULL DEFAULT '{}', -- JSON: Record<string, string> backend params
    enabled       INTEGER NOT NULL DEFAULT 1, -- 1 = usable; 0 = manually disabled
    position      INTEGER NOT NULL DEFAULT 0, -- order within (owner, module, capability); smaller wins
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (owner_type, owner_id, module, capability, name)
);
CREATE INDEX IF NOT EXISTS idx_capability_backends_module ON capability_backends(module);

-- Note: agent_messages.harness_run_id is a retained-but-dead legacy column
-- (workflow subsystem decommissioned). It has no index — the old
-- idx_agent_messages_harness_run was dropped by the drop_workflow_tables_v1
-- migration and is intentionally not recreated.

-- ============================================================
-- Harness check results table (gate check execution log)
-- ============================================================
CREATE TABLE IF NOT EXISTS harness_checks (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id  INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    run_id        INTEGER,  -- legacy column; harness_runs table dropped, no FK
    spec_id       INTEGER NOT NULL REFERENCES harness_specs(id) ON DELETE CASCADE,
    phase_name    TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL CHECK (status IN ('pass', 'fail', 'skip', 'error')),
    message       TEXT NOT NULL DEFAULT '',
    details       TEXT NOT NULL DEFAULT '',
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    cost_usd      REAL    NOT NULL DEFAULT 0,
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_harness_checks_workspace ON harness_checks(workspace_id, created_at DESC);
-- harness_checks.run_id is a dead legacy column (harness_runs dropped); no index.

-- ============================================================
-- Users table (auth)
-- ============================================================
CREATE TABLE IF NOT EXISTS users (
    id                       INTEGER PRIMARY KEY AUTOINCREMENT,
    username                 TEXT NOT NULL UNIQUE,
    password_hash            TEXT NOT NULL,
    display_name             TEXT NOT NULL DEFAULT '',
    email                    TEXT NOT NULL DEFAULT '',
    role                     TEXT NOT NULL DEFAULT 'member'
        CHECK (role IN ('admin', 'member', 'viewer')),
    locked_until             TIMESTAMP,
    lockout_count            INTEGER NOT NULL DEFAULT 0,
    require_password_change  INTEGER NOT NULL DEFAULT 0,
    password_changed_at      TIMESTAMP,
    mfa_enabled              INTEGER NOT NULL DEFAULT 0,
    created_at               TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at               TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- User consent table (privacy & disclaimer agreement gate)
-- One row per user; records the last agreement version they accepted.
-- consent.CurrentVersion is bumped when the agreement text changes,
-- forcing re-consent. Accessed via raw *store.DB in internal/consent.
-- ============================================================
CREATE TABLE IF NOT EXISTS user_consents (
    user_id   INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    version   TEXT NOT NULL,
    agreed_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Refresh tokens table (auth)
-- ============================================================
CREATE TABLE IF NOT EXISTS refresh_tokens (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMP NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user ON refresh_tokens(user_id);
CREATE INDEX IF NOT EXISTS idx_refresh_tokens_hash ON refresh_tokens(token_hash);

-- ============================================================
-- Login attempts audit (auth security Phase A)
-- Every /login and /refresh records here (success+failure).
-- Drives both login-history UI and lockout state machine.
-- ============================================================
CREATE TABLE IF NOT EXISTS login_attempts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER,                       -- NULL when username unknown
    username   TEXT NOT NULL,
    ip         TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    success    INTEGER NOT NULL,              -- 1 = success, 0 = failure
    reason     TEXT NOT NULL,                 -- ok | bad_password | account_locked | ip_locked | unknown_user | ...
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_login_attempts_user    ON login_attempts(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_login_attempts_ip      ON login_attempts(ip, created_at);
CREATE INDEX IF NOT EXISTS idx_login_attempts_created ON login_attempts(created_at);

-- ============================================================
-- IP-level lockouts (auth security Phase A)
-- Independent from per-account lockout (users.locked_until).
-- ============================================================
CREATE TABLE IF NOT EXISTS ip_lockouts (
    ip           TEXT PRIMARY KEY,
    fail_count   INTEGER NOT NULL DEFAULT 0,
    locked_until TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- MFA tables (auth security Phase B)
-- ============================================================
CREATE TABLE IF NOT EXISTS user_mfa (
    user_id            INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    method             TEXT NOT NULL DEFAULT 'totp',
    secret_ciphertext  BLOB NOT NULL,
    enabled_at         TIMESTAMP,
    confirmed_at       TIMESTAMP,
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS user_mfa_backup_codes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash  TEXT NOT NULL,
    used_at    TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_backup_codes_user ON user_mfa_backup_codes(user_id);

CREATE TABLE IF NOT EXISTS mfa_trusted_devices (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE,
    user_agent   TEXT NOT NULL DEFAULT '',
    last_seen_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at   TIMESTAMP NOT NULL,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_mfa_trust_user ON mfa_trusted_devices(user_id);

-- ============================================================
-- Alter existing tables
-- Note: lifecycle_status column migration is handled in store/open.go
-- via addLifecycleStatusColumn() to avoid duplicate column errors.
-- ============================================================

-- Task Analysis: is_temporary column migration is handled in store/open.go
-- via addIsTemporaryColumn() to avoid duplicate column errors.

-- ============================================================
-- Blackboard entries table (shared workspace knowledge store)
-- ============================================================
CREATE TABLE IF NOT EXISTS blackboard_entries (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    producer_agent  TEXT NOT NULL,
    entry_type      TEXT NOT NULL,
    entry_key       TEXT NOT NULL,
    content         TEXT NOT NULL DEFAULT '',
    metadata        TEXT NOT NULL DEFAULT '{}',
    ref_path        TEXT,
    harness_run_id  INTEGER,  -- legacy column; harness_runs table dropped, no FK
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_blackboard_workspace ON blackboard_entries(workspace_id);

-- NOTE: project_learnings was unified into `memories` (#256) and the physical
-- table is dropped by migrate.go dropProjectLearningsTable on existing DBs.
-- New databases never create it. See the `memories` / `memory_versions` tables.
CREATE UNIQUE INDEX IF NOT EXISTS idx_blackboard_ws_key ON blackboard_entries(workspace_id, entry_key);

-- ============================================================
-- White-box memory (owner-scoped, traceable, versioned, soft-deletable)
-- Net-new tables: columns AND indexes live here (the table never existed
-- before, so CREATE TABLE IF NOT EXISTS builds it complete on every DB).
-- owner columns are inline (not enrolled via topLevelOwnedTables: no
-- pre-existing rows to migrate), same precedent as external_provider_credentials.
-- ============================================================
CREATE TABLE IF NOT EXISTS memories (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type   TEXT    NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id     INTEGER NOT NULL DEFAULT 0,
    project_id   INTEGER REFERENCES projects(id) ON DELETE CASCADE,
    workspace_id INTEGER REFERENCES workspaces(id) ON DELETE SET NULL,
    mem_type     TEXT    NOT NULL DEFAULT 'note' CHECK (mem_type IN ('pattern','gotcha','decision','error_fix','note','reference')),
    title        TEXT    NOT NULL,
    content      TEXT    NOT NULL DEFAULT '',
    source       TEXT    NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','mcp','extract','generate','consolidate')),
    source_path  TEXT    NOT NULL DEFAULT '',
    version      INTEGER NOT NULL DEFAULT 1,
    -- Auto-evolution signals: how often this memory has been reaffirmed by later
    -- sessions, when it was last reaffirmed, and (when auto-corrected) the newer
    -- memory that replaced it. Used by EvolveForProject to archive stale entries
    -- and supersede contradicted ones without user intervention.
    reinforce_count    INTEGER NOT NULL DEFAULT 0,
    last_reinforced_at TIMESTAMP,
    superseded_by      INTEGER REFERENCES memories(id) ON DELETE SET NULL,
    -- Staleness management (memory_staleness.go): when a memory is judged to no
    -- longer match the project's latest code it is soft-deleted with a reason.
    -- pending_review=1 means it was soft-deleted but awaits human confirm/restore
    -- (AI-suspected, or a hard-stale human-authored memory); pending_review=0 with
    -- a stale_reason is an auto-applied removal of a machine memory.
    pending_review     INTEGER NOT NULL DEFAULT 0,
    stale_reason       TEXT    NOT NULL DEFAULT '',
    deleted_at   TIMESTAMP,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_memories_owner ON memories(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_memories_project ON memories(project_id);
CREATE INDEX IF NOT EXISTS idx_memories_workspace ON memories(workspace_id);

CREATE TABLE IF NOT EXISTS memory_versions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    memory_id   INTEGER NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    version     INTEGER NOT NULL,
    mem_type    TEXT    NOT NULL,
    title       TEXT    NOT NULL,
    content     TEXT    NOT NULL DEFAULT '',
    source      TEXT    NOT NULL DEFAULT 'manual',
    source_path TEXT    NOT NULL DEFAULT '',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(memory_id, version)
);
CREATE INDEX IF NOT EXISTS idx_memory_versions_mem ON memory_versions(memory_id, version DESC);

-- Execution log of automatic staleness sweeps (memory_staleness.go). One row per
-- run per project so the weekly background sweep and session-start checks are
-- user-visible (what ran, when, how many memories were auto-removed vs queued).
CREATE TABLE IF NOT EXISTS memory_sweep_runs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id   INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    trigger      TEXT    NOT NULL DEFAULT 'schedule' CHECK (trigger IN ('schedule','session','manual')),
    scanned      INTEGER NOT NULL DEFAULT 0,
    auto_deleted INTEGER NOT NULL DEFAULT 0,
    queued       INTEGER NOT NULL DEFAULT 0,
    detail       TEXT    NOT NULL DEFAULT '',
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_memory_sweep_runs_project ON memory_sweep_runs(project_id, created_at DESC);

-- Unified memory observability (memory_unified.go): append-only log of memory
-- writes, retrieval hits, cross-source conflicts, dedup merges, promotions,
-- demotions and native-agent syncs. One row per event; source identifies which
-- of the three memory systems produced it (bot_store / project_store /
-- agent_native). Used by the unified retrieval layer and the memory events API.
CREATE TABLE IF NOT EXISTS memory_events (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type TEXT    NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id   INTEGER NOT NULL DEFAULT 0,
    source     TEXT    NOT NULL DEFAULT '',
    event_type TEXT    NOT NULL,
    scope      TEXT    NOT NULL DEFAULT '',
    scope_id   INTEGER NOT NULL DEFAULT 0,
    memory_ref TEXT    NOT NULL DEFAULT '',
    query      TEXT    NOT NULL DEFAULT '',
    detail     TEXT    NOT NULL DEFAULT '{}',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_memory_events_owner ON memory_events(owner_type, owner_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_memory_events_type ON memory_events(owner_type, owner_id, event_type, created_at DESC);

-- ============================================================
-- Organizations (multi-tenant)
-- ============================================================
CREATE TABLE IF NOT EXISTS organizations (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    slug                TEXT    NOT NULL UNIQUE,
    name                TEXT    NOT NULL,
    description         TEXT    NOT NULL DEFAULT '',
    external_account_id TEXT    DEFAULT NULL,
    quota_json          TEXT    NOT NULL DEFAULT '{}',
    created_by          INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_orgs_external_account
    ON organizations(external_account_id) WHERE external_account_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS org_members (
    org_id     INTEGER NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL DEFAULT 'member'
                 CHECK (role IN ('owner', 'admin', 'member')),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (org_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_org_members_user ON org_members(user_id);

CREATE TABLE IF NOT EXISTS org_audit_log (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    org_id         INTEGER NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    actor_user_id  INTEGER REFERENCES users(id) ON DELETE SET NULL,
    actor_label    TEXT    NOT NULL DEFAULT '',
    action         TEXT    NOT NULL,
    target_type    TEXT    NOT NULL DEFAULT '',
    target_id      INTEGER NOT NULL DEFAULT 0,
    payload        TEXT    NOT NULL DEFAULT '{}',
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_org_audit_org_time
    ON org_audit_log(org_id, created_at DESC);

-- Project-level role (project admin). Org roles (owner/admin/member) live in
-- org_members; this adds a project-scoped delegation so a project's integration
-- actions can be approved by that project's admins without requiring an
-- org-wide admin. The project owner is implicit and need not be listed.
CREATE TABLE IF NOT EXISTS project_members (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL DEFAULT 'project_admin'
                 CHECK (role IN ('project_admin')),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (project_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_project_members_user ON project_members(user_id);

-- Team-edition integration authorization approvals. A member's request to run a
-- privileged integration action (draft confirm / relax scope / enable write /
-- publish) is parked here as 'pending' and routed to members holding the
-- required role (never the requester). Decisions are written to org_audit_log.
-- Removing a member invalidates the rows they requested.
CREATE TABLE IF NOT EXISTS integration_approval_requests (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type       TEXT NOT NULL DEFAULT 'org' CHECK (owner_type IN ('user','org')),
    owner_id         INTEGER NOT NULL,
    project_id       INTEGER REFERENCES projects(id) ON DELETE SET NULL,
    action           TEXT NOT NULL CHECK (action IN ('draft_confirm','scope_relax','enable_write','publish')),
    subject_type     TEXT NOT NULL DEFAULT '',
    subject_id       INTEGER NOT NULL DEFAULT 0,
    subject_label    TEXT NOT NULL DEFAULT '',
    diff             TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    requested_by     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    required_role    TEXT NOT NULL CHECK (required_role IN ('project_admin','admin','owner')),
    status           TEXT NOT NULL CHECK (status IN ('pending','approved','denied','expired','cancelled','invalidated')),
    decided_by       INTEGER REFERENCES users(id) ON DELETE SET NULL,
    decided_at       TIMESTAMP,
    decision_note    TEXT NOT NULL DEFAULT '',
    escalation_count INTEGER NOT NULL DEFAULT 0,
    escalated_at     TIMESTAMP,
    expires_at       TIMESTAMP NOT NULL,
    created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_iar_owner_status
    ON integration_approval_requests(owner_type, owner_id, status);
CREATE INDEX IF NOT EXISTS idx_iar_requester_status
    ON integration_approval_requests(requested_by, status);
CREATE INDEX IF NOT EXISTS idx_iar_pending_expires
    ON integration_approval_requests(expires_at) WHERE status='pending';

CREATE TABLE IF NOT EXISTS mcp_session_tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    token_hash   TEXT    NOT NULL UNIQUE,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at   TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mcp_session_workspace
    ON mcp_session_tokens(workspace_id);

-- ============================================================
-- Project ↔ Repository association (many-to-many).
-- Enforced at service layer: project.owner == repository.owner.
-- Cascade-delete on either side cleans this row up.
-- ============================================================
CREATE TABLE IF NOT EXISTS project_repositories (
    project_id     INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    repository_id  INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    default_branch TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (project_id, repository_id)
);
CREATE INDEX IF NOT EXISTS idx_project_repositories_repo ON project_repositories(repository_id);

-- ----- Agent permission prompts (chat-inline tool authorization) -----
-- Generated by --permission-prompt-tool MCP mechanism. See spec
-- 2026-05-01-chat-permission-prompt-design.md.
CREATE TABLE IF NOT EXISTS agent_permission_requests (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    session_id      TEXT NOT NULL,
    tool_name       TEXT NOT NULL,
    tool_input      TEXT NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('pending','allowed','denied','timeout','cancelled')),
    decision_source TEXT,
    decided_by      INTEGER REFERENCES users(id) ON DELETE SET NULL,
    deny_message    TEXT,
    matcher_used    TEXT,
    requested_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    decided_at      TIMESTAMP,
    expires_at      TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_apr_workspace_status ON agent_permission_requests(workspace_id, status);
CREATE INDEX IF NOT EXISTS idx_apr_owner ON agent_permission_requests(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_apr_expires ON agent_permission_requests(expires_at) WHERE status='pending';

CREATE TABLE IF NOT EXISTS agent_permission_allowlist (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    tool_name       TEXT NOT NULL,
    matcher_kind    TEXT NOT NULL CHECK (matcher_kind IN ('any','exact','prefix','glob','domain')),
    matcher_value   TEXT NOT NULL DEFAULT '',
    created_by      INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_apa_ws_tool_kind_value
    ON agent_permission_allowlist(workspace_id, tool_name, matcher_kind, matcher_value);
CREATE INDEX IF NOT EXISTS idx_apa_workspace_tool ON agent_permission_allowlist(workspace_id, tool_name);

-- Per-user workspace pins (overview page). Keyed by (user, workspace);
-- pinned_at drives the pinned-section ordering (most-recent first). Not an
-- ownable top-level resource -- scoped directly to the acting user.
CREATE TABLE IF NOT EXISTS workspace_pins (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    pinned_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_workspace_pins_user_ws ON workspace_pins(user_id, workspace_id);

-- Agent ask-user requests (niuniu_ask_user_question MCP tool). Parallels
-- agent_permission_requests: the MCP tool blocks until a row in this table
-- moves out of 'pending'. questions_json holds the AskUserQuestion-shaped
-- input; answers_json holds the user's selections per question.
CREATE TABLE IF NOT EXISTS agent_ask_user_requests (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    session_id      TEXT NOT NULL,
    questions_json  TEXT NOT NULL,
    -- kind classifies the request (ordinary agent questions use the default).
    -- Retrofitted onto existing DBs by addColumnIfNotExists.
    kind            TEXT NOT NULL DEFAULT 'agent_question',
    metadata_json   TEXT NOT NULL DEFAULT '{}',
    status          TEXT NOT NULL CHECK (status IN ('pending','answered','timeout','cancelled')),
    decision_source TEXT,
    decided_by      INTEGER REFERENCES users(id) ON DELETE SET NULL,
    answers_json    TEXT,
    requested_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    decided_at      TIMESTAMP,
    expires_at      TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_aaur_workspace_status ON agent_ask_user_requests(workspace_id, status);
CREATE INDEX IF NOT EXISTS idx_aaur_owner ON agent_ask_user_requests(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_aaur_expires ON agent_ask_user_requests(expires_at) WHERE status='pending';

-- ============================================================
-- Labels (project-level shared dictionary) — added 2026-05-01
-- ============================================================
CREATE TABLE IF NOT EXISTS labels (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id   INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    color        TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by   INTEGER NOT NULL REFERENCES users(id),
    UNIQUE(project_id, name)
);
CREATE INDEX IF NOT EXISTS idx_labels_project ON labels(project_id);

CREATE TABLE IF NOT EXISTS issue_labels (
    issue_id  INTEGER NOT NULL REFERENCES issues(id)  ON DELETE CASCADE,
    label_id  INTEGER NOT NULL REFERENCES labels(id)  ON DELETE CASCADE,
    PRIMARY KEY (issue_id, label_id)
);
CREATE INDEX IF NOT EXISTS idx_issue_labels_label ON issue_labels(label_id);

CREATE TABLE IF NOT EXISTS issue_assignees (
    issue_id    INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    user_id     INTEGER NOT NULL REFERENCES users(id)  ON DELETE CASCADE,
    assigned_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (issue_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_issue_assignees_user ON issue_assignees(user_id);

-- ============================================================
-- External provider credentials (per-user, AES-GCM encrypted)
-- ============================================================
CREATE TABLE IF NOT EXISTS external_provider_credentials (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type       TEXT NOT NULL CHECK (owner_type IN ('user','org')),
    owner_id         INTEGER NOT NULL,
    user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider         TEXT NOT NULL,
    alias            TEXT NOT NULL DEFAULT '',
    config           TEXT NOT NULL DEFAULT '{}',
    last_verified_at TIMESTAMP DEFAULT NULL,
    created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id, user_id, provider, alias)
);

-- ============================================================
-- Per-user SSH credentials for git remote authentication (per-host).
-- Spec: docs/superpowers/specs/2026-05-19-per-user-git-identity-design.md
--       v5 Phase 2 sub-phase A.
-- Private key is AES-GCM encrypted with the integration keyring;
-- public_key + fingerprint are derived at create-time so the UI
-- can display them without re-decrypting.
-- ============================================================
CREATE TABLE IF NOT EXISTS git_remote_credentials (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    host         TEXT NOT NULL,
    username     TEXT NOT NULL DEFAULT 'git',
    kind         TEXT NOT NULL DEFAULT 'ssh',
    encrypted    TEXT NOT NULL,
    public_key   TEXT NOT NULL,
    fingerprint  TEXT NOT NULL,
    last_used_at TIMESTAMP DEFAULT NULL,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, host)
);
CREATE INDEX IF NOT EXISTS idx_git_remote_credentials_user ON git_remote_credentials(user_id);

-- ============================================================
-- Per-(user, repository) Git author identity overrides.
-- Spec: docs/superpowers/specs/2026-05-19-per-user-git-identity-design.md
--       v5.1 §3.1.6.
-- When set, overrides the user's global Git signing identity for that
-- repository. Either name or email can be left empty (falls through to
-- the global default).
-- ============================================================
CREATE TABLE IF NOT EXISTS user_repository_git_identities (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repository_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    name          TEXT NOT NULL DEFAULT '',
    email         TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, repository_id)
);
CREATE INDEX IF NOT EXISTS idx_user_repo_git_identities_user ON user_repository_git_identities(user_id);

-- ============================================================
-- Project external sources (GitHub repo / TAPD workspace bindings)
-- ============================================================
CREATE TABLE IF NOT EXISTS project_external_sources (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    provider      TEXT NOT NULL,
    source_key    TEXT NOT NULL,
    credential_id INTEGER REFERENCES external_provider_credentials(id) ON DELETE RESTRICT,
    config        TEXT NOT NULL DEFAULT '{}',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, provider, source_key)
);

-- ============================================================
-- Email source IMAP poll cursor (one row per binding + mailbox).
-- Spec: docs/superpowers/specs/2026-11-06-intake-ci-email-webhook-design.md §9
-- ============================================================
CREATE TABLE IF NOT EXISTS email_source_poll_state (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    binding_id    INTEGER NOT NULL REFERENCES project_external_sources(id) ON DELETE CASCADE,
    mailbox       TEXT NOT NULL DEFAULT 'INBOX',
    uid_validity  INTEGER NOT NULL DEFAULT 0,
    last_uid      INTEGER NOT NULL DEFAULT 0,
    backoff_until TIMESTAMP,
    last_error    TEXT NOT NULL DEFAULT '',
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(binding_id, mailbox)
);

-- ============================================================
-- External user identity mapping (cross-provider user normalization)
-- See docs/superpowers/plans/2026-05-15-l4-mcp-intent-tools.md
-- ============================================================
CREATE TABLE IF NOT EXISTS external_user_identities (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider      TEXT NOT NULL,
    external_user TEXT NOT NULL,
    display_name  TEXT NOT NULL DEFAULT '',
    avatar_url    TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, provider, external_user)
);
CREATE INDEX IF NOT EXISTS idx_external_user_identities_provider_user
    ON external_user_identities(provider, external_user);

-- ============================================================
-- External write permissions (per-user, per-provider toggle)
-- Default: disabled. Each provider must be explicitly enabled.
-- ============================================================
CREATE TABLE IF NOT EXISTS external_write_prefs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider    TEXT NOT NULL,
    enabled     INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0,1)),
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, provider)
);

-- ============================================================
-- Orchestration cost guardrails (spec 2026-06-06 section 16, phase 6)
-- Overflow queue for start_workspace when an owner is at its concurrent
-- active-workspace cap. Secondary indexes live in migrate.go per repo convention.
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_start_queue (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    issue_id    INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    status      TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','started','canceled')),
    enqueued_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    started_at  TIMESTAMP DEFAULT NULL
);

-- ============================================================
-- Server-wide K/V settings (admin-only writes)
-- ============================================================
CREATE TABLE IF NOT EXISTS server_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by INTEGER REFERENCES users(id) ON DELETE SET NULL
);

-- ============================================================
-- License / authorization gate (single row, id = 1)
-- ============================================================
CREATE TABLE IF NOT EXISTS app_license (
    id               INTEGER PRIMARY KEY,
    license_blob     TEXT NOT NULL DEFAULT '',
    is_trial         INTEGER NOT NULL DEFAULT 1,
    trial_started_at INTEGER NOT NULL DEFAULT 0,
    high_water_mark  INTEGER NOT NULL DEFAULT 0,
    customer         TEXT NOT NULL DEFAULT '',
    max_seats        INTEGER NOT NULL DEFAULT 0,
    issued_at        INTEGER NOT NULL DEFAULT 0,
    expires_at       INTEGER NOT NULL DEFAULT 0,
    license_id       TEXT NOT NULL DEFAULT '',
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Scenes (M1 — scene-based MCP/plugin management)
-- ============================================================
CREATE TABLE IF NOT EXISTS scenes (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type   TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id     INTEGER NOT NULL DEFAULT 0,
    slug         TEXT NOT NULL,
    display_name TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    tags         TEXT NOT NULL DEFAULT '[]',
    source       TEXT NOT NULL DEFAULT 'user',
    source_slug  TEXT NOT NULL DEFAULT '',
    definition   TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 1,
    created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_scenes_owner_slug ON scenes(owner_type, owner_id, slug);
CREATE INDEX IF NOT EXISTS idx_scenes_owner ON scenes(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_scenes_source ON scenes(source);

-- workspace_scene_layers: ordered scene layers per workspace (incl. implicit base layer)
CREATE TABLE IF NOT EXISTS workspace_scene_layers (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    scene_id        INTEGER REFERENCES scenes(id) ON DELETE RESTRICT,
    position        INTEGER NOT NULL,
    is_base         INTEGER NOT NULL DEFAULT 0,
    base_definition TEXT NOT NULL DEFAULT '{}',
    created_at      DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK ((is_base = 1 AND scene_id IS NULL) OR (is_base = 0 AND scene_id IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_ws_scene_layers_pos ON workspace_scene_layers(workspace_id, position);
CREATE UNIQUE INDEX IF NOT EXISTS idx_ws_scene_layers_base ON workspace_scene_layers(workspace_id) WHERE is_base = 1;
CREATE INDEX IF NOT EXISTS idx_ws_scene_layers_scene ON workspace_scene_layers(scene_id);

-- workspace_scene_projection: cached merged definition per workspace
CREATE TABLE IF NOT EXISTS workspace_scene_projection (
    workspace_id         INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    digest               TEXT NOT NULL DEFAULT '',
    projected_definition TEXT NOT NULL DEFAULT '{}',
    missing_credentials  TEXT NOT NULL DEFAULT '[]',
    install_failures     TEXT NOT NULL DEFAULT '[]',
    hot_applied_at       DATETIME,
    restart_required     INTEGER NOT NULL DEFAULT 0,
    recomputed_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    dismissed_plugins    TEXT NOT NULL DEFAULT '[]'
);

-- scene_asset_imports: tracks niuniu assets imported per scene per workspace
CREATE TABLE IF NOT EXISTS scene_asset_imports (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    scene_id     INTEGER NOT NULL REFERENCES scenes(id) ON DELETE CASCADE,
    asset_kind   TEXT NOT NULL CHECK (asset_kind IN ('env_preset','project_template','quick_action','harness_spec','agent')),
    asset_id     INTEGER NOT NULL,
    imported_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_scene_asset_imports_ws ON scene_asset_imports(workspace_id);
CREATE INDEX IF NOT EXISTS idx_scene_asset_imports_scene ON scene_asset_imports(scene_id);
CREATE INDEX IF NOT EXISTS idx_scene_asset_imports_asset ON scene_asset_imports(asset_kind, asset_id);

-- project_default_scenes: prefill scenes for new workspaces created from a project
CREATE TABLE IF NOT EXISTS project_default_scenes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    scene_id   INTEGER NOT NULL REFERENCES scenes(id) ON DELETE CASCADE,
    position   INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_default_scenes_unique ON project_default_scenes(project_id, scene_id);
CREATE INDEX IF NOT EXISTS idx_project_default_scenes_pos ON project_default_scenes(project_id, position);

-- ============================================================
-- Project blueprints (UI: "项目模板" / project template). A reusable snapshot
-- of a project's kanban columns + default scenes, applied when creating a new
-- project. Net-new owner-scoped table: columns + indexes inline (no historical
-- rows to migrate, so it stays out of topLevelOwnedTables — same precedent as
-- `memories`). NOT the decommissioned legacy `project_templates` run engine.
-- ============================================================
CREATE TABLE IF NOT EXISTS project_blueprints (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    content     TEXT NOT NULL,
    source      TEXT NOT NULL DEFAULT 'user' CHECK (source IN ('user','builtin')),
    slug        TEXT NOT NULL DEFAULT '',
    is_default  INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_blueprints_owner_name ON project_blueprints(owner_type, owner_id, name);
CREATE INDEX IF NOT EXISTS idx_project_blueprints_owner ON project_blueprints(owner_type, owner_id);

-- Per-owner pointer to the default blueprint pre-selected when creating a
-- project. One row per owner; absent → falls back to the builtin is_default
-- blueprint. Net-new table: columns + indexes inline.
CREATE TABLE IF NOT EXISTS default_project_blueprints (
    owner_type   TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id     INTEGER NOT NULL DEFAULT 0,
    blueprint_id INTEGER NOT NULL REFERENCES project_blueprints(id) ON DELETE CASCADE,
    updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (owner_type, owner_id)
);

-- ============================================================
-- External API proxy: provider definitions
-- AI-adaptive external API proxy redesign. Stores per-provider
-- configuration (base URL, auth, OpenAPI URL, whitelist) so AI
-- can call any external service through a single generic proxy.
-- ============================================================
CREATE TABLE IF NOT EXISTS external_providers (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE,
    label       TEXT NOT NULL DEFAULT '',
    api_base_url TEXT NOT NULL,
    auth_type   TEXT NOT NULL DEFAULT 'bearer',
    auth_header TEXT NOT NULL DEFAULT 'Authorization',
    auth_prefix TEXT NOT NULL DEFAULT 'Bearer',
    profile     TEXT NOT NULL DEFAULT '',
    openapi_url TEXT NOT NULL DEFAULT '',
    whitelist   TEXT NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1,
    -- Continuous health (Epic #726 / #744): the same health columns as
    -- data_sources, plus contract-drift state. upstream_spec_digest is the
    -- sha256 of the upstream OpenAPI document as last reviewed;
    -- contract_drift flips to 1 when a probe fetches a document whose digest
    -- differs, until the user re-reviews (acknowledge) and re-baselines it.
    health_status       TEXT NOT NULL DEFAULT 'unknown',
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    last_probe_at       TIMESTAMP DEFAULT NULL,
    last_probe_error    TEXT NOT NULL DEFAULT '',
    auto_disabled_at    TIMESTAMP DEFAULT NULL,
    probe_interval_seconds INTEGER NOT NULL DEFAULT 86400,
    upstream_spec_digest TEXT NOT NULL DEFAULT '',
    contract_drift      INTEGER NOT NULL DEFAULT 0,
    last_drift_at       TIMESTAMP DEFAULT NULL,
    created_by  TEXT NOT NULL DEFAULT 'user',
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- External API proxy: audit log.
-- body_sha256 / body_bytes / body_fields fingerprint the outbound request body
-- of write methods (POST/PUT/PATCH/DELETE): SHA-256 of the exact bytes sent,
-- the byte count, and a JSON array of TOP-LEVEL FIELD NAMES. Field VALUES are
-- never persisted -- the fingerprint answers "what shape left this machine"
-- without leaking the payload (Epic #726 / #747). Empty for reads.
--
-- credential_id records WHICH credential authenticated the call (0 = none, or
-- a row written before this column existed). The provider is a global
-- definition shared by everyone; the credential is the owned thing ("组织的哪份
-- 凭证"), so this is what lets the team-edition audit view (#743) scope to
-- org-owned credentials exactly instead of inferring them from (user, provider).
CREATE TABLE IF NOT EXISTS external_api_audit (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id       INTEGER NOT NULL,
    provider_id   INTEGER NOT NULL,
    credential_id INTEGER NOT NULL DEFAULT 0,
    method        TEXT NOT NULL,
    path          TEXT NOT NULL,
    status_code   INTEGER NOT NULL DEFAULT 0,
    body_sha256   TEXT NOT NULL DEFAULT '',
    body_bytes    INTEGER NOT NULL DEFAULT 0,
    body_fields   TEXT NOT NULL DEFAULT '[]',
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Per-OWNER, per-provider write toggle for external API proxy. The owner is
-- the workspace's owner scope ('user' personal space or 'org'), NOT the
-- browser user who flipped the toggle — an org grant governs every member's
-- agent running in that org's workspaces.
-- Distinct from external_write_prefs (which governs github/jira/tapd
-- credential-based integrations).
CREATE TABLE IF NOT EXISTS external_api_write_prefs (
    owner_type  TEXT NOT NULL DEFAULT 'user',
    owner_id    INTEGER NOT NULL,
    provider_id INTEGER NOT NULL REFERENCES external_providers(id) ON DELETE CASCADE,
    enabled     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (owner_type, owner_id, provider_id)
);

-- Continuous health probe runs (Epic #726 / #744).
-- One row per probe of an integration source (Provider or DataSource), the
-- health analog of schedule_runs. Lives in its own table rather than
-- schedule_runs because that table's schedule_id/workspace_id are NOT NULL and
-- foreign-keyed to workspace_schedules -- integration sources are owner-scoped
-- or global, not per-workspace (workspace <-> schedule is 1:1 by design).
CREATE TABLE IF NOT EXISTS integration_probe_runs (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    subject_kind         TEXT NOT NULL CHECK (subject_kind IN ('provider','data_source')),
    subject_id           INTEGER NOT NULL,
    owner_type           TEXT NOT NULL DEFAULT 'user',
    owner_id             INTEGER NOT NULL DEFAULT 0,
    status               TEXT NOT NULL CHECK (status IN ('ok','failed','drift','skipped')),
    message              TEXT NOT NULL DEFAULT '',
    latency_ms           INTEGER NOT NULL DEFAULT 0,
    contract_digest      TEXT NOT NULL DEFAULT '',
    upstream_digest      TEXT NOT NULL DEFAULT '',
    drift                INTEGER NOT NULL DEFAULT 0,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    auto_disabled        INTEGER NOT NULL DEFAULT 0,
    created_at           TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_integration_probe_runs_subject
    ON integration_probe_runs(subject_kind, subject_id, created_at DESC);

-- Operable capability descriptions (Epic #726 / #738). One row per integration
-- source (Provider or DataSource): the two-layer "how to drive this thing"
-- document an agent reads. The document is a pure function of the CONFIRMED
-- contract / source metadata, so it is regenerated whenever source_digest no
-- longer matches the current digest -- that is the anti-drift guarantee. Kept in
-- its own table rather than a column on external_providers/data_sources so the
-- description never feeds back into the contract digest.
CREATE TABLE IF NOT EXISTS integration_capabilities (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    subject_kind  TEXT NOT NULL CHECK (subject_kind IN ('provider','data_source')),
    subject_id    INTEGER NOT NULL,
    source_digest TEXT NOT NULL DEFAULT '',
    doc           TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (subject_kind, subject_id)
);

-- ============================================================
-- Integration draft pipeline (Epic #726 / #734): draft -> lint -> impact
-- confirmation -> publish -> verify/rollback, shared by both onboarding lines
-- (kind=provider / kind=data_source).
--
-- A draft is a PERSISTED candidate configuration that is NOT live. Creating one
-- changes nothing about the running integration, so an agent may draft freely;
-- publishing it (or widening its scope / turning on writes) is a user
-- authorization action that an agent may never perform on its own — see
-- agent_authored below. Persisting the draft is also what makes an interrupted
-- agent task harmless: the candidate survives in the row, not in a conversation.
--
-- payload holds the candidate config as JSON. It carries NO secrets: the
-- credential VALUES arrive through the one-time credential link (#727), and
-- credential_fields records only which fields the draft needs.
--
-- confirm_json is the exact DecisionPayload the reviewer approved (advisory
-- region dropped by construction); ack_json is the acknowledged risk keys, and
-- second_confirmed records the separate confirmation a widening change demands.
CREATE TABLE IF NOT EXISTS integration_drafts (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type        TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id          INTEGER NOT NULL DEFAULT 0,
    kind              TEXT NOT NULL CHECK (kind IN ('provider','data_source')),
    -- target_name is the provider name / data-source name the draft publishes
    -- into. It is an identifier, never model-authored prose.
    target_name       TEXT NOT NULL,
    -- target_id is the live row's id once known (0 = a draft for a new entity).
    target_id         INTEGER NOT NULL DEFAULT 0,
    status            TEXT NOT NULL DEFAULT 'draft'
                      CHECK (status IN ('draft','lint_failed','confirmed','published','rejected')),
    payload           TEXT NOT NULL DEFAULT '{}',
    -- Provenance + quarantine of the source document this draft came from, so
    -- the confirmation card can show where the material came from.
    origin_json       TEXT NOT NULL DEFAULT '{}',
    advisory_json     TEXT NOT NULL DEFAULT '[]',
    doc_ops_json      TEXT NOT NULL DEFAULT '[]',
    doc_host          TEXT NOT NULL DEFAULT '',
    lint_json         TEXT NOT NULL DEFAULT '[]',
    confirm_json      TEXT NOT NULL DEFAULT '',
    ack_json          TEXT NOT NULL DEFAULT '[]',
    second_confirmed  INTEGER NOT NULL DEFAULT 0,
    -- 1 when the draft was created through the agent-facing (MCP) path. Such a
    -- draft can never be published, and its scope can never be widened, by the
    -- agent that created it.
    agent_authored    INTEGER NOT NULL DEFAULT 0,
    created_by        INTEGER NOT NULL DEFAULT 0,
    published_at      TIMESTAMP DEFAULT NULL,
    created_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_integration_drafts_owner
    ON integration_drafts(owner_type, owner_id, kind, created_at DESC);

-- Published versions of an integration (the rollback chain).
-- One row per successful publish; `active` marks the version currently live.
-- A rollback restores an older row's payload, and because that can re-grant
-- authority the user had since revoked, it is itself an authorization action
-- requiring a fresh confirmation when scope changes (see integration_draft.go).
CREATE TABLE IF NOT EXISTS integration_versions (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    kind            TEXT NOT NULL CHECK (kind IN ('provider','data_source')),
    target_name     TEXT NOT NULL,
    target_id       INTEGER NOT NULL DEFAULT 0,
    version         INTEGER NOT NULL DEFAULT 1,
    payload         TEXT NOT NULL DEFAULT '{}',
    -- scope_json records what this version granted (scope_config for a data
    -- source; the operation set + write gate for a provider). It is the audit
    -- trail of the authority each version carried; the rollback decision itself
    -- is made by rebuilding the confirmation card from payload, so that "what
    -- the user reviewed" and "what is compared" are the same thing.
    scope_json      TEXT NOT NULL DEFAULT '{}',
    digest          TEXT NOT NULL DEFAULT '',
    active          INTEGER NOT NULL DEFAULT 1,
    published_by    INTEGER NOT NULL DEFAULT 0,
    source_draft_id INTEGER NOT NULL DEFAULT 0,
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_integration_versions_target
    ON integration_versions(kind, target_name, version DESC);

-- ============================================================
-- Data integration: external data sources (SQL/Redis/CK/Mongo).
-- Spec: docs/superpowers/specs/2026-06-04-data-integration-and-dashboard-design.md
-- config is AES-GCM encrypted (host/port/user/password/options).
-- owner columns added by owner_schema.addOwnerModel.
-- ============================================================
CREATE TABLE IF NOT EXISTS data_sources (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type          TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id            INTEGER NOT NULL DEFAULT 0,
    user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name                TEXT NOT NULL,
    kind                TEXT NOT NULL CHECK (kind IN ('mysql','postgres','clickhouse','mssql','mariadb','tidb','oceanbase','starrocks','doris','cockroachdb','greenplum','redshift','opengauss','polardbpg','yugabyte','redis','mongo','trino','elasticsearch','http')),
    config              TEXT NOT NULL DEFAULT '{}',
    scope_config        TEXT NOT NULL DEFAULT '{}',
    default_access_mode TEXT NOT NULL DEFAULT 'read' CHECK (default_access_mode IN ('read','readwrite')),
    -- 'never' is a deprecated legacy value (behaved as 'writes_only'); kept here
    -- so pre-existing rows stay valid, but the service normalizes it on read+write.
    require_confirm     TEXT NOT NULL DEFAULT 'writes_only' CHECK (require_confirm IN ('always','writes_only','never')),
    last_verified_at    TIMESTAMP DEFAULT NULL,
    -- Continuous health (Epic #726 / #744). enabled=0 means the source is
    -- switched off -- by the user or automatically once consecutive_failures
    -- reached the configured threshold. health_status is the last probe
    -- verdict: unknown | healthy | unhealthy | disabled. Deliberately not
    -- CHECK-constrained so the migration-added column is byte-identical
    -- between fresh and upgraded databases.
    enabled             INTEGER NOT NULL DEFAULT 1,
    health_status       TEXT NOT NULL DEFAULT 'unknown',
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    last_probe_at       TIMESTAMP DEFAULT NULL,
    last_probe_error    TEXT NOT NULL DEFAULT '',
    auto_disabled_at    TIMESTAMP DEFAULT NULL,
    probe_interval_seconds INTEGER NOT NULL DEFAULT 86400,
    created_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id, name)
);

CREATE TABLE IF NOT EXISTS data_source_audit (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id           INTEGER NOT NULL,
    source_id         INTEGER NOT NULL,
    access_mode       TEXT NOT NULL,
    database_name     TEXT NOT NULL DEFAULT '',
    objects           TEXT NOT NULL DEFAULT '[]',
    statement_summary TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT '',
    rows              INTEGER NOT NULL DEFAULT 0,
    duration_ms       INTEGER NOT NULL DEFAULT 0,
    created_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- data_source_bindings scopes a data source to one or more targets
-- (workspace / project / scene). A workspace's agent sees a source only when
-- the source is bound to that workspace, to its project, or to a scene the
-- workspace currently has attached. A source with NO bindings is invisible to
-- every agent (see service.DataSourceService.ListForWorkspace). Child of
-- data_sources (owner is inherited via the source row) -> no owner columns.
CREATE TABLE IF NOT EXISTS data_source_bindings (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    source_id   INTEGER NOT NULL REFERENCES data_sources(id) ON DELETE CASCADE,
    target_type TEXT NOT NULL CHECK (target_type IN ('project')),
    target_id   INTEGER NOT NULL,
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(source_id, target_type, target_id)
);
CREATE INDEX IF NOT EXISTS idx_data_source_bindings_target ON data_source_bindings(target_type, target_id);

-- ============================================================
-- Data dashboards: saved (read-only) queries, dashboards, and panels.
-- Spec: docs/superpowers/specs/2026-06-04-data-integration-and-dashboard-design.md
-- saved_queries.workspace_id records the ORIGIN workspace (nullable) so a
-- dashboard panel can link back to the workspace it was pinned from.
-- owner columns on saved_queries/dashboards added by owner_schema.addOwnerModel.
-- ============================================================
CREATE TABLE IF NOT EXISTS saved_queries (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type   TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id     INTEGER NOT NULL DEFAULT 0,
    source_id    INTEGER REFERENCES data_sources(id) ON DELETE CASCADE,
    workspace_id INTEGER REFERENCES workspaces(id) ON DELETE SET NULL,
    name         TEXT NOT NULL,
    operation    TEXT NOT NULL DEFAULT '{}',
    chart_spec   TEXT NOT NULL DEFAULT '{}',
    snapshot     TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS dashboards (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    name        TEXT NOT NULL,
    layout      TEXT NOT NULL DEFAULT '{}',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS dashboard_panels (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    dashboard_id         INTEGER NOT NULL REFERENCES dashboards(id) ON DELETE CASCADE,
    saved_query_id       INTEGER NOT NULL REFERENCES saved_queries(id) ON DELETE CASCADE,
    title                TEXT NOT NULL DEFAULT '',
    viz_type             TEXT NOT NULL DEFAULT 'table',
    chart_spec           TEXT NOT NULL DEFAULT '{}',
    grid_x               INTEGER NOT NULL DEFAULT 0,
    grid_y               INTEGER NOT NULL DEFAULT 0,
    grid_w               INTEGER NOT NULL DEFAULT 6,
    grid_h               INTEGER NOT NULL DEFAULT 4,
    refresh_interval_sec INTEGER NOT NULL DEFAULT 0,
    created_at           TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- knowledge_bases: first-class owner-scoped knowledge stores (KB), independent
-- of project-learning memories. Metadata + pluggable source descriptor live in
-- the main DB; the full-text index lives in a per-owner SQLite sidecar
-- (kb_index.db) that is NOT part of dual-schema parity (see internal/kbindex).
-- source_kind: 'local' (directory/upload), 'url' (network address, async
-- download in Wave2 #500), 'repo' (reserved, not implemented this wave).
CREATE TABLE IF NOT EXISTS knowledge_bases (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type    TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id      INTEGER NOT NULL DEFAULT 0,
    name          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    source_kind   TEXT NOT NULL DEFAULT 'local' CHECK (source_kind IN ('local','url','repo','mcp')),
    source_addr   TEXT NOT NULL DEFAULT '',
    source_config TEXT NOT NULL DEFAULT '{}',
    status        TEXT NOT NULL DEFAULT 'enabled', -- added by migrate.go for existing DBs
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id, name)
);

-- kb_documents: one row per ingested source file within a KB. Owner is
-- inherited via knowledge_bases -> no owner columns. content_hash drives
-- idempotent re-ingest; the chunk text itself lives in the kb_index sidecar.
CREATE TABLE IF NOT EXISTS kb_documents (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    kb_id        INTEGER NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    rel_path     TEXT NOT NULL,
    uri          TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    chunk_count  INTEGER NOT NULL DEFAULT 0,
    byte_size    INTEGER NOT NULL DEFAULT 0,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(kb_id, rel_path)
);
CREATE INDEX IF NOT EXISTS idx_kb_documents_kb ON kb_documents(kb_id);

-- kb_bindings scopes a knowledge base to one or more targets (currently
-- projects). Owner is inherited via knowledge_bases -> no owner columns.
CREATE TABLE IF NOT EXISTS kb_bindings (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    kb_id       INTEGER NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    target_type TEXT NOT NULL CHECK (target_type IN ('project')),
    target_id   INTEGER NOT NULL,
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(kb_id, target_type, target_id)
);
CREATE INDEX IF NOT EXISTS idx_kb_bindings_target ON kb_bindings(target_type, target_id);

-- workspace_kbs: explicit per-workspace knowledge-base mounts (KB as a
-- first-class citizen, mirroring worktrees). Mounting a KB materializes its
-- source content read-only into <workspace>/datasets/<kb>/ (visible in the
-- workspace file tree) and replaces project-level implicit inheritance for
-- workspace agent visibility. Owner is inherited via workspaces /
-- knowledge_bases -> no owner columns.
CREATE TABLE IF NOT EXISTS workspace_kbs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    kb_id        INTEGER NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    dataset_path TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workspace_id, kb_id)
);
CREATE INDEX IF NOT EXISTS idx_workspace_kbs_workspace ON workspace_kbs(workspace_id);
CREATE INDEX IF NOT EXISTS idx_workspace_kbs_kb ON workspace_kbs(kb_id);

-- ============================================================
-- IM Bot remote channels (Epic #555). im_bot_channels is owner-level: a bot is
-- owned by an (owner_type, owner_id) and belongs to no project. Child tables
-- scope via channel_id -> channel -> owner (Bot bindings/requests reference
-- channels and external chat ids). Credentials never live here: im_bot_channels stores only an
-- AES-GCM ciphertext (credential_enc) decrypted solely in the service layer;
-- DTOs never carry plaintext.
-- ============================================================

-- im_bot_channels: one channel bot instance (a Lark self-built app / a TG bot)
-- owned by (owner_type, owner_id). A shared bot serves all of the owner's
-- projects equally; it has no home / default project. connection_mode defaults
-- to 'stream' (outbound long connection, LAN-friendly, no public webhook required).
CREATE TABLE IF NOT EXISTS im_bot_channels (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    -- owner_actor_id: the Owner's own IM actor identity on this platform, recorded
    -- at pairing time so the Owner is always allowed by fail-closed allowlists.
    owner_actor_id  TEXT NOT NULL DEFAULT '',
    credential_fingerprint TEXT NOT NULL DEFAULT '',
    channel_type    TEXT NOT NULL CHECK (channel_type IN ('lark','dingtalk','telegram','wework','wechat')),
    name            TEXT NOT NULL,
    connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
    credential_enc  TEXT NOT NULL DEFAULT '',
    webhook_secret  TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id, channel_type, name)
);
-- NOTE: idx_im_bot_channels_owner (owner_type, owner_id) is created in migrate.go
-- (migrateIMBotSharedBot), NOT here. On a DB upgraded from a version that already
-- had im_bot_channels, owner_type/owner_id are added by that migration, which runs
-- AFTER this schema on every startup; declaring the index here fails with
-- "no such column: owner_type" -> Open() errors -> the embedded server exits
-- before the ready handshake ("bundle: server exited before ready handshake").
-- See the DB red lines in CLAUDE.md (never CREATE INDEX in schema files for a
-- migration-added column).
CREATE INDEX IF NOT EXISTS idx_im_bot_channels_status_mode ON im_bot_channels(status, connection_mode);

-- im_bot_inbox: idempotent dedupe of processed inbound event ids (platforms
-- re-deliver). Prevents building duplicate tasks on redelivery.
CREATE TABLE IF NOT EXISTS im_bot_inbox (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    channel_id   INTEGER NOT NULL REFERENCES im_bot_channels(id) ON DELETE CASCADE,
    event_ext_id TEXT NOT NULL,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(channel_id, event_ext_id)
);

-- im_bot_onboarding_tokens: one-time credential-entry token for IM Bot AI
-- onboarding. A short-lived token lets an admin hand off bot credential setup
-- to the server without exposing long-term secrets in URLs.
-- scope='project' keeps the legacy project-scoped shape (project_id set);
-- scope='owner' binds to (owner_type, owner_id); scope='bot' additionally binds
-- to a Bot via bot_id. project_id is nullable for owner/bot scopes.
CREATE TABLE IF NOT EXISTS im_bot_onboarding_tokens (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash      TEXT NOT NULL UNIQUE,
    project_id      INTEGER REFERENCES projects(id) ON DELETE CASCADE,
    platform        TEXT NOT NULL CHECK (platform IN ('lark','dingtalk','telegram','wework','wechat')),
    channel_name    TEXT NOT NULL DEFAULT '',
    connection_mode TEXT NOT NULL DEFAULT 'stream' CHECK (connection_mode IN ('stream','webhook')),
    issued_by_user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
    expires_at      TIMESTAMP NOT NULL,
    used_at         TIMESTAMP,
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    scope           TEXT NOT NULL DEFAULT 'project',
    owner_type      TEXT NOT NULL DEFAULT '',
    owner_id        INTEGER NOT NULL DEFAULT 0,
    bot_id          INTEGER DEFAULT NULL
);

-- credential_onboarding_tokens: generic one-time credential-entry token shared
-- by every credential-bearing onboarding flow (provider credentials, data
-- sources). Generalizes im_bot_onboarding_tokens (kept untouched for
-- zero-regression). Only the sha256 hex of the raw token is stored; the raw
-- token is returned exactly once and never persisted. fields_json/target_json
-- carry NON-SECRET descriptors only (which fields the public form must render,
-- and where the submitted values get written).
CREATE TABLE IF NOT EXISTS credential_onboarding_tokens (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash  TEXT NOT NULL UNIQUE,
    project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    issued_by   INTEGER NOT NULL DEFAULT 0,
    -- Team-edition owner binding (issue #742): the owner the completed
    -- credential/source will belong to, captured at issue time. A submission
    -- whose project no longer resolves to this owner is rejected (cross-owner
    -- submit / takeover). Empty for legacy rows (resolved from the project).
    owner_type  TEXT NOT NULL DEFAULT '',
    owner_id    INTEGER NOT NULL DEFAULT 0,
    kind        TEXT NOT NULL CHECK (kind IN ('provider_credential','data_source')),
    title       TEXT NOT NULL DEFAULT '',
    fields_json TEXT NOT NULL DEFAULT '[]',
    target_json TEXT NOT NULL DEFAULT '{}',
    expires_at  TIMESTAMP NOT NULL,
    used_at     TIMESTAMP,
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ============================================================
-- Sandbox operation functions (Epic #726 / #739).
--
-- An operation function is AI-authored code that turns ONE integration
-- operation into the HTTP calls it needs, for cases the declarative path
-- cannot express (exchange a token then query, sign a request). It is stored
-- per provider, published only through the integration draft pipeline (human
-- review), and executed on every call in a throwaway OS-fenced process.
--
-- code_hash pins the exact published source: each call records the hash it ran,
-- so "what was live when this happened" stays answerable, and a rollback
-- restores a byte-identical body rather than whatever the row says later.
--
-- egress_json is the operation allowlist and the authorization object: the box
-- cannot name a URL, only an operation, and the host refuses any operation not
-- listed here. enabled is independent of the provider so one function can be
-- switched off without touching the source.
-- ============================================================
CREATE TABLE IF NOT EXISTS integration_functions (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type        TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id          INTEGER NOT NULL DEFAULT 0,
    provider_id       INTEGER NOT NULL,
    provider_name     TEXT NOT NULL,
    name              TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    runtime           TEXT NOT NULL DEFAULT 'goja',
    code              TEXT NOT NULL,
    code_hash         TEXT NOT NULL DEFAULT '',
    entry             TEXT NOT NULL DEFAULT 'main',
    limits_json       TEXT NOT NULL DEFAULT '{}',
    egress_json       TEXT NOT NULL DEFAULT '[]',
    idempotent        INTEGER NOT NULL DEFAULT 0,
    enabled           INTEGER NOT NULL DEFAULT 1,
    version           INTEGER NOT NULL DEFAULT 1,
    status            TEXT NOT NULL DEFAULT 'observing'
                      CHECK (status IN ('observing','active','disabled')),
    observation_calls INTEGER NOT NULL DEFAULT 0,
    observation_limit INTEGER NOT NULL DEFAULT 20,
    observation_until TIMESTAMP DEFAULT NULL,
    created_by        INTEGER NOT NULL DEFAULT 0,
    created_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (provider_id, name)
);
CREATE INDEX IF NOT EXISTS idx_integration_functions_provider
    ON integration_functions(provider_id, name);
CREATE INDEX IF NOT EXISTS idx_integration_functions_owner
    ON integration_functions(owner_type, owner_id, created_at DESC);

-- Published versions of a function: the rollback chain. One row per publish;
-- active marks the live one. scope_json denormalizes the authority the version
-- carried (its egress operation set and idempotency), which is what a rollback
-- diffs to decide whether restoring it re-grants authority.
CREATE TABLE IF NOT EXISTS integration_function_versions (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    function_id     INTEGER NOT NULL,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    provider_id     INTEGER NOT NULL,
    name            TEXT NOT NULL,
    version         INTEGER NOT NULL DEFAULT 1,
    code            TEXT NOT NULL,
    code_hash       TEXT NOT NULL DEFAULT '',
    egress_json     TEXT NOT NULL DEFAULT '[]',
    limits_json     TEXT NOT NULL DEFAULT '{}',
    idempotent      INTEGER NOT NULL DEFAULT 0,
    scope_json      TEXT NOT NULL DEFAULT '{}',
    active          INTEGER NOT NULL DEFAULT 1,
    published_by    INTEGER NOT NULL DEFAULT 0,
    source_draft_id INTEGER NOT NULL DEFAULT 0,
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_integration_function_versions_fn
    ON integration_function_versions(function_id, version DESC);

-- One row per invocation: the per-call audit record. input_sha256 is a digest,
-- never the input itself. egress_ops is the request trail an operator reviews
-- during the first-run observation window.
CREATE TABLE IF NOT EXISTS function_call_audit (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type        TEXT NOT NULL DEFAULT 'user',
    owner_id          INTEGER NOT NULL DEFAULT 0,
    user_id           INTEGER NOT NULL DEFAULT 0,
    function_id       INTEGER NOT NULL,
    provider_id       INTEGER NOT NULL,
    function_name     TEXT NOT NULL DEFAULT '',
    provider_name     TEXT NOT NULL DEFAULT '',
    workspace_id      INTEGER NOT NULL DEFAULT 0,
    caller            TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL,
    error_code        TEXT NOT NULL DEFAULT '',
    error_message     TEXT NOT NULL DEFAULT '',
    duration_ms       INTEGER NOT NULL DEFAULT 0,
    egress_calls      INTEGER NOT NULL DEFAULT 0,
    egress_ops        TEXT NOT NULL DEFAULT '[]',
    input_sha256      TEXT NOT NULL DEFAULT '',
    input_bytes       INTEGER NOT NULL DEFAULT 0,
    output_bytes      INTEGER NOT NULL DEFAULT 0,
    peak_memory_bytes INTEGER NOT NULL DEFAULT 0,
    idempotency_key   TEXT NOT NULL DEFAULT '',
    replayed          INTEGER NOT NULL DEFAULT 0,
    observation       INTEGER NOT NULL DEFAULT 0,
    fence_backend     TEXT NOT NULL DEFAULT '',
    code_hash         TEXT NOT NULL DEFAULT '',
    created_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_function_call_audit_function
    ON function_call_audit(function_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_function_call_audit_owner
    ON function_call_audit(owner_type, owner_id, created_at DESC);

-- Idempotency ledger. A non-idempotent function's repeated key is REFUSED (the
-- platform never auto-replays something that could charge twice); an idempotent
-- function's repeated key returns the recorded outcome instead of re-running.
CREATE TABLE IF NOT EXISTS function_idempotency (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    function_id   INTEGER NOT NULL,
    idem_key      TEXT NOT NULL,
    call_audit_id INTEGER NOT NULL DEFAULT 0,
    status        TEXT NOT NULL DEFAULT '',
    output_json   TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (function_id, idem_key)
);
-- credential_usage_grants: team-edition usage policy for ORG-owned provider
-- credentials (issue #742). An org credential is usable only in the explicitly
-- granted scopes (default minimal: no grants => no project may bind or use it).
-- Personal (user-owned) credentials ignore this table entirely. scope_type
-- 'project' authorizes the whole project (and therefore its 1:1 workspaces);
-- 'workspace' authorizes a single workspace. cascade removes grants with the
-- credential.
CREATE TABLE IF NOT EXISTS credential_usage_grants (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    credential_id INTEGER NOT NULL REFERENCES external_provider_credentials(id) ON DELETE CASCADE,
    scope_type    TEXT NOT NULL CHECK (scope_type IN ('project','workspace')),
    scope_id      INTEGER NOT NULL,
    granted_by    INTEGER NOT NULL DEFAULT 0,
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(credential_id, scope_type, scope_id)
);
CREATE INDEX IF NOT EXISTS idx_credential_usage_grants_cred ON credential_usage_grants(credential_id);
CREATE INDEX IF NOT EXISTS idx_credential_usage_grants_scope ON credential_usage_grants(scope_type, scope_id);
-- ============================================================
-- Workspace shares (UI: "分享" / workspace share). Team-edition feature
-- (license.FeatureWorkspaceShare): a read-only, password-protected,
-- time-limited external link to a workspace's chat conversation at
-- /share/ws/:token. Only the HASH of the public URL token is stored - the raw
-- token exists solely in the share link handed to the viewer. Password is a
-- bcrypt hash. expires_at is mandatory (a share must always expire);
-- revoked_at marks an early manual revoke.
-- ============================================================
CREATE TABLE IF NOT EXISTS workspace_shares (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id   INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    token_hash     TEXT NOT NULL UNIQUE,
    password_hash  TEXT NOT NULL,
    expires_at     TIMESTAMP NOT NULL,
    created_by     INTEGER NOT NULL REFERENCES users(id),
    revoked_at     TIMESTAMP,
    last_access_at TIMESTAMP,
    -- allow_chat: viewer may send chat messages to the workspace agent. DEFAULT 0
    -- (read-only) -- an anonymous external viewer driving the agent is strictly
    -- opt-in per share.
    allow_chat     INTEGER NOT NULL DEFAULT 0,
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_workspace_shares_workspace ON workspace_shares(workspace_id);

-- ============================================================
-- Task intake (任务来源) + auto-completion (自动完成).
-- Spec: docs/superpowers/specs/2026-11-03-intake-completion-autonomy-design.md
-- §6.8. JSON payloads are stored as TEXT on both drivers; CHECK constraints
-- are deliberately omitted so new enum values do not require a table rebuild.
-- ============================================================

-- Per project + source intake configuration. mode is off | observe | auto;
-- observe records dry-run decisions without creating issues. UNIQUE makes the
-- settings row addressable by (project_id, source_kind) for upserts.
CREATE TABLE IF NOT EXISTS intake_settings (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id      INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    source_kind     TEXT NOT NULL,
    enabled         INTEGER NOT NULL DEFAULT 1,
    mode            TEXT NOT NULL DEFAULT 'observe',
    daily_cap       INTEGER NOT NULL DEFAULT 4,
    allow_list_json TEXT NOT NULL DEFAULT '[]',
    bot_list_json   TEXT NOT NULL DEFAULT '[]',
    updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, source_kind)
);

-- Project-level intake pause. A missing row means not paused. While paused the
-- pipeline forces every source to mode off: explicit requests keep working
-- (mode off still runs them) but inferred/observe work stops immediately and
-- resuming needs no re-calibration.
CREATE TABLE IF NOT EXISTS intake_project_state (
    project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    paused     INTEGER NOT NULL DEFAULT 0,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Ordered intake rules evaluated per source; higher priority wins.
CREATE TABLE IF NOT EXISTS intake_rules (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id      INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    source_kind     TEXT NOT NULL,
    name            TEXT NOT NULL,
    instruction     TEXT NOT NULL,
    conditions_json TEXT NOT NULL DEFAULT '{}',
    priority        INTEGER NOT NULL DEFAULT 0,
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Append-only snapshot of settings+rules per change, so an intake decision can
-- be traced to the exact policy it was made under.
CREATE TABLE IF NOT EXISTS intake_policy_versions (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    source_kind   TEXT NOT NULL,
    version       INTEGER NOT NULL,
    snapshot_json TEXT NOT NULL DEFAULT '{}',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, source_kind, version)
);

-- Inbound event log. The natural key (source_kind, source_ref, event_ext_id)
-- makes redelivery idempotent: a repeated event inserts no new row.
CREATE TABLE IF NOT EXISTS intake_events (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    source_kind   TEXT NOT NULL,
    source_ref    TEXT NOT NULL,
    event_ext_id  TEXT NOT NULL,
    event_kind    TEXT NOT NULL,
    actor_ext_id  TEXT NOT NULL DEFAULT '',
    actor_name    TEXT NOT NULL DEFAULT '',
    thread_ext_id TEXT NOT NULL DEFAULT '',
    payload_json  TEXT NOT NULL DEFAULT '{}',
    received_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(source_kind, source_ref, event_ext_id)
);
CREATE INDEX IF NOT EXISTS idx_intake_events_project ON intake_events(project_id, received_at);

-- Decision taken for an event. executed=0 is a dry-run record (observe mode);
-- strength is explicit | inferred | denied, decision is accept | resume |
-- ignore | unavailable (plain TEXT so new values need no migration).
CREATE TABLE IF NOT EXISTS intake_decisions (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id              INTEGER NOT NULL REFERENCES intake_events(id) ON DELETE CASCADE,
    project_id            INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    mode_at_decision      TEXT NOT NULL,
    strength              TEXT NOT NULL,
    decision              TEXT NOT NULL,
    executed              INTEGER NOT NULL DEFAULT 0,
    reason_code           TEXT NOT NULL DEFAULT '',
    reason_text           TEXT NOT NULL DEFAULT '',
    matched_rule_ids_json TEXT NOT NULL DEFAULT '[]',
    policy_version        INTEGER NOT NULL DEFAULT 0,
    issue_id              INTEGER,
    workspace_id          INTEGER,
    -- Conversation the decision came from, so a later automatic execution can
    -- consume that conversation's pending suggestions exactly once.
    conversation_ext_id TEXT NOT NULL DEFAULT '',
    consumed_at     TIMESTAMP DEFAULT NULL,
    would_do_json         TEXT NOT NULL DEFAULT '{}',
    created_at            TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_intake_decisions_pending ON intake_decisions(project_id, executed, decision);

-- Daily inferred-intake reservations: one row per (project, source, local day).
-- Reservation is a single atomic INSERT ... ON CONFLICT DO UPDATE ... WHERE
-- used < cap, so concurrent inferred events cannot all pass a check-then-act
-- window and overshoot daily_cap.
CREATE TABLE IF NOT EXISTS intake_daily_usage (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    source_kind TEXT NOT NULL,
    day         TEXT NOT NULL,
    used        INTEGER NOT NULL DEFAULT 0,
    UNIQUE(project_id, source_kind, day)
);

-- GitHub Source polling cursors (Epic #755 / design §6.10). One row per
-- (project, repo, event stream): the since/ETag cursor plus failure backoff.
-- Timestamps are RFC3339 text for SQLite/PostgreSQL parity.
CREATE TABLE IF NOT EXISTS github_source_poll_state (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id     INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    repo           TEXT NOT NULL,
    stream         TEXT NOT NULL,
    since_ts       TEXT,
    etag           TEXT NOT NULL DEFAULT '',
    failure_count  INTEGER NOT NULL DEFAULT 0,
    backoff_until  TEXT,
    last_polled_at TEXT,
    last_error     TEXT NOT NULL DEFAULT '',
    UNIQUE(project_id, repo, stream)
);

-- GitHub thread bindings (Epic #755 / design §6.10). One row per
-- (project, repo, PR/issue number): the upstream thread -> task mapping, so a
-- later comment resumes the same workspace instead of being triaged again.
-- state='ended' after the PR closes/merges; the thread stops being a work
-- target and further events are ignored. last_event_* is the per-thread read
-- position (the repo-wide poll cursor lives in github_source_poll_state).
CREATE TABLE IF NOT EXISTS github_thread_bindings (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    repo          TEXT NOT NULL,
    thread_ext_id TEXT NOT NULL,
    issue_id      INTEGER NOT NULL DEFAULT 0,
    workspace_id  INTEGER NOT NULL DEFAULT 0,
    state         TEXT NOT NULL DEFAULT 'open',
    ended_reason  TEXT NOT NULL DEFAULT '',
    last_event_id TEXT NOT NULL DEFAULT '',
    last_event_at TEXT,
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, repo, thread_ext_id)
);

-- Outbound result delivery: one row per (workspace, finished turn). The UNIQUE
-- key makes a duplicated bus event or a retry a no-op instead of a second
-- comment. status: pending | sent | failed | blocked (blocked = a guard refused
-- the write; nothing was sent). error carries the guard reason or API error.
CREATE TABLE IF NOT EXISTS github_reply_deliveries (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    repo          TEXT NOT NULL,
    thread_ext_id TEXT NOT NULL,
    issue_id      INTEGER NOT NULL DEFAULT 0,
    workspace_id  INTEGER NOT NULL DEFAULT 0,
    event_key     TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'pending',
    comment_id    INTEGER NOT NULL DEFAULT 0,
    comment_url   TEXT NOT NULL DEFAULT '',
    error         TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workspace_id, event_key)
);
CREATE INDEX IF NOT EXISTS idx_github_reply_deliveries_issue ON github_reply_deliveries(issue_id, created_at);

-- Task Brief: append-only 1:N versions per issue; current version = MAX(version).
-- Provenance links back to the intake decision that created the brief.
CREATE TABLE IF NOT EXISTS task_briefs (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    issue_id           INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    version            INTEGER NOT NULL,
    goal               TEXT NOT NULL DEFAULT '',
    acceptance_json    TEXT NOT NULL DEFAULT '[]',
    scope_in_json      TEXT NOT NULL DEFAULT '[]',
    scope_out_json     TEXT NOT NULL DEFAULT '[]',
    delivery_json      TEXT NOT NULL DEFAULT '{}',
    provenance_json    TEXT NOT NULL DEFAULT '{}',
    intake_decision_id INTEGER,
    policy_version     INTEGER NOT NULL DEFAULT 0,
    created_by         INTEGER,
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(issue_id, version)
);
CREATE INDEX IF NOT EXISTS idx_task_briefs_issue ON task_briefs(issue_id, version);

-- Project-level auto-completion defaults (one row per project).
CREATE TABLE IF NOT EXISTS completion_settings (
    project_id       INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    autohost_enabled INTEGER NOT NULL DEFAULT 1,
    max_rounds       INTEGER NOT NULL DEFAULT 20,
    token_budget     INTEGER NOT NULL DEFAULT 0,
    stop_on_decision INTEGER NOT NULL DEFAULT 1,
    require_review   INTEGER NOT NULL DEFAULT 0,
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Named auto-completion profiles; an issue may point at one via
-- issues.completion_profile_id and otherwise inherits the project default.
CREATE TABLE IF NOT EXISTS completion_profiles (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id       INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    autohost_enabled INTEGER NOT NULL DEFAULT 1,
    max_rounds       INTEGER NOT NULL DEFAULT 20,
    token_budget     INTEGER NOT NULL DEFAULT 0,
    stop_on_decision INTEGER NOT NULL DEFAULT 1,
    require_review   INTEGER NOT NULL DEFAULT 0,
    created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name)
);

-- ============================================================
-- Shared model library + usage budget
-- (docs/superpowers/specs/2026-11-19-shared-model-library-design.md 5).
--
-- models: owner-scoped model names. Rows with owner_id=0 are system builtins
-- visible to every owner; an owner row of the same name overrides its display
-- name / enabled state. source is diagnostic only (builtin|refreshed|manual).
--
-- model_usage_hourly: per-hour token attribution keyed by owner, project,
-- workspace, CLI, model and provider. project_id=0 / provider_id=0 / model_name=''
-- mean "unknown" for that dimension. estimated=1 marks an hour whose usage
-- could not be read from upstream (tokens 0, interaction still counted).
--
-- model_budget_settings: project_id=0 is the owner monthly token hard cap;
-- project_id>0 is a per-project soft cap (warn only). monthly_tokens=0 is
-- unlimited; no row also means unlimited.
-- ============================================================
CREATE TABLE IF NOT EXISTS models (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type   TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id     INTEGER NOT NULL DEFAULT 0,
    name         TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1,
    source       TEXT NOT NULL DEFAULT 'manual',
    context_window    INTEGER,
    max_output_tokens INTEGER,
    api               TEXT,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id, name)
);
CREATE INDEX IF NOT EXISTS idx_models_owner ON models(owner_type, owner_id, enabled);

CREATE TABLE IF NOT EXISTS model_usage_hourly (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type            TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id              INTEGER NOT NULL DEFAULT 0,
    project_id            INTEGER NOT NULL DEFAULT 0,
    workspace_id          INTEGER NOT NULL DEFAULT 0,
    agent_cli             TEXT NOT NULL DEFAULT '',
    model_name            TEXT NOT NULL DEFAULT '',
    provider_id           INTEGER NOT NULL DEFAULT 0,
    bucket_hour           TIMESTAMP NOT NULL,
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    interaction_count     INTEGER NOT NULL DEFAULT 0,
    estimated             INTEGER NOT NULL DEFAULT 0,
    UNIQUE(owner_type, owner_id, project_id, workspace_id, agent_cli, model_name, provider_id, bucket_hour)
);
CREATE INDEX IF NOT EXISTS idx_model_usage_owner_time
    ON model_usage_hourly(owner_type, owner_id, bucket_hour);
CREATE INDEX IF NOT EXISTS idx_model_usage_project_time
    ON model_usage_hourly(project_id, bucket_hour);

CREATE TABLE IF NOT EXISTS model_budget_settings (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type     TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id       INTEGER NOT NULL DEFAULT 0,
    project_id     INTEGER NOT NULL DEFAULT 0,
    monthly_tokens INTEGER NOT NULL DEFAULT 0,
    enabled        INTEGER NOT NULL DEFAULT 1,
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id, project_id)
);

-- ============================================================
-- Bots: owner-level AI teammates with a unique main workspace, linked
-- projects, tasks and project-bound runs (design 2026-12-23 §3, §10.1).
-- ============================================================
CREATE TABLE IF NOT EXISTS bots (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type         TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id           INTEGER NOT NULL DEFAULT 0,
    name               TEXT NOT NULL,
    description        TEXT NOT NULL DEFAULT '',
    avatar             TEXT NOT NULL DEFAULT '',
    default_project_id INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    main_workspace_id  INTEGER UNIQUE REFERENCES workspaces(id) ON DELETE SET NULL,
    status             TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused','archived')),
    settings           TEXT NOT NULL DEFAULT '{}',
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bots_owner ON bots(owner_type, owner_id);

CREATE TABLE IF NOT EXISTS bot_projects (
    bot_id     INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0,1)),
    role       TEXT NOT NULL DEFAULT 'member',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (bot_id, project_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_projects_project ON bot_projects(project_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_projects_one_default ON bot_projects(bot_id) WHERE is_default = 1;

CREATE TABLE IF NOT EXISTS bot_tasks (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id           INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type       TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id         INTEGER NOT NULL DEFAULT 0,
    project_id       INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    issue_id         INTEGER DEFAULT NULL REFERENCES issues(id) ON DELETE SET NULL,
    workspace_id     INTEGER UNIQUE REFERENCES workspaces(id) ON DELETE SET NULL,
    workspace_owned  INTEGER NOT NULL DEFAULT 0,
    task_type        TEXT NOT NULL DEFAULT 'agent' CHECK (task_type IN ('agent','terminal')),
    title            TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','waiting_human','blocked','done','failed','cancelled','archived')),
    source           TEXT NOT NULL DEFAULT 'user' CHECK (source IN ('user','bot','automation','im')),
    source_ref       TEXT NOT NULL DEFAULT '',
    created_by       INTEGER DEFAULT NULL,
    bot_run_id       INTEGER DEFAULT NULL REFERENCES bot_runs(id) ON DELETE SET NULL,
    last_activity_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    archived_at      TIMESTAMP DEFAULT NULL,
    auto_start       INTEGER NOT NULL DEFAULT 0 CHECK (auto_start IN (0,1)),
    parent_task_id   INTEGER DEFAULT NULL REFERENCES bot_tasks(id) ON DELETE SET NULL,
    metadata         TEXT NOT NULL DEFAULT '{}',
    created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_tasks_bot_activity ON bot_tasks(bot_id, last_activity_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_tasks_project_activity ON bot_tasks(project_id, last_activity_at DESC);

CREATE TABLE IF NOT EXISTS bot_runs (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id                INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    task_id               INTEGER DEFAULT NULL REFERENCES bot_tasks(id) ON DELETE SET NULL,
    project_id            INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    trigger_type          TEXT NOT NULL DEFAULT 'manual' CHECK (trigger_type IN ('manual','message','bot','automation','im','webhook')),
    trigger_ref           TEXT NOT NULL DEFAULT '',
    status                TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','waiting_human','done','failed','cancelled')),
    started_at            TIMESTAMP DEFAULT NULL,
    finished_at           TIMESTAMP DEFAULT NULL,
    input_summary         TEXT NOT NULL DEFAULT '',
    output_summary        TEXT NOT NULL DEFAULT '',
    error                 TEXT NOT NULL DEFAULT '',
    cost_usd              REAL NOT NULL DEFAULT 0,
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    asset_version_digest  TEXT NOT NULL DEFAULT '',
    trace_id              TEXT NOT NULL DEFAULT '',
    created_at            TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_runs_bot_created ON bot_runs(bot_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_runs_task ON bot_runs(task_id);
CREATE INDEX IF NOT EXISTS idx_bot_runs_project_created ON bot_runs(project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_runs_trace ON bot_runs(trace_id);

-- Bot task message channel (task #52): structured task<->main conversation
-- timeline. Kinds: instruction/answer (main -> task), progress/question/result
-- (task -> main), status (system state events). Messages cascade-delete with
-- the task; idempotency_key is unique per task when non-empty.
CREATE TABLE IF NOT EXISTS bot_task_messages (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id            INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type        TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id          INTEGER NOT NULL DEFAULT 0,
    task_id           INTEGER NOT NULL REFERENCES bot_tasks(id) ON DELETE CASCADE,
    task_run_id       INTEGER DEFAULT NULL REFERENCES bot_runs(id) ON DELETE SET NULL,
    kind              TEXT NOT NULL CHECK (kind IN ('instruction','progress','question','answer','result','status')),
    sender_role       TEXT NOT NULL CHECK (sender_role IN ('main','task','system')),
    content           TEXT NOT NULL DEFAULT '',
    payload           TEXT NOT NULL DEFAULT '{}',
    message_id        TEXT DEFAULT NULL,
    thread_id         TEXT DEFAULT NULL,
    parent_message_id TEXT DEFAULT NULL,
    idempotency_key   TEXT NOT NULL DEFAULT '',
    delivered_at      TIMESTAMP DEFAULT NULL,
    read_at           TIMESTAMP DEFAULT NULL,
    created_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_task_messages_task ON bot_task_messages(task_id, id);
CREATE INDEX IF NOT EXISTS idx_bot_task_messages_bot_task_created ON bot_task_messages(bot_id, task_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_task_messages_idempotency ON bot_task_messages(task_id, idempotency_key) WHERE idempotency_key <> '';

-- Bot task DAG dependencies (task #54): task_id depends on depends_on_task_id.
-- on_failure controls downstream handling when the upstream terminates with
-- failed/cancelled: block (default) marks dependents blocked; continue lets
-- dependents proceed. Self-dependency is rejected; cycles are rejected by the
-- service layer. Dependencies cascade-delete with either task.
CREATE TABLE IF NOT EXISTS bot_task_dependencies (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id             INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type         TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id           INTEGER NOT NULL DEFAULT 0,
    task_id            INTEGER NOT NULL REFERENCES bot_tasks(id) ON DELETE CASCADE,
    depends_on_task_id INTEGER NOT NULL REFERENCES bot_tasks(id) ON DELETE CASCADE,
    on_failure         TEXT NOT NULL DEFAULT 'block' CHECK (on_failure IN ('block','continue')),
    created_by         TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(task_id, depends_on_task_id),
    CHECK (task_id <> depends_on_task_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_task_dependencies_bot ON bot_task_dependencies(bot_id);
CREATE INDEX IF NOT EXISTS idx_bot_task_dependencies_depends_on ON bot_task_dependencies(depends_on_task_id);

-- Bot automations: schedule/event/manual triggers with validated specs and
-- bounded execution records (design 2026-12-23 section 8 and 10.1).
CREATE TABLE IF NOT EXISTS bot_automations (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id        INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type    TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id      INTEGER NOT NULL DEFAULT 0,
    project_id    INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    name          TEXT NOT NULL,
    schedule_spec TEXT NOT NULL DEFAULT '{}',
    trigger_spec  TEXT NOT NULL DEFAULT '{}',
    action_spec   TEXT NOT NULL DEFAULT '{}',
    enabled       INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    last_run_at   TIMESTAMP DEFAULT NULL,
    next_run_at   TIMESTAMP DEFAULT NULL,
    version       INTEGER NOT NULL DEFAULT 1,
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_automations_bot ON bot_automations(bot_id);
CREATE INDEX IF NOT EXISTS idx_bot_automations_owner ON bot_automations(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_bot_automations_enabled_next ON bot_automations(enabled, next_run_at);

CREATE TABLE IF NOT EXISTS bot_automation_runs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    automation_id   INTEGER NOT NULL REFERENCES bot_automations(id) ON DELETE CASCADE,
    bot_id          INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    project_id      INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    task_id         INTEGER DEFAULT NULL REFERENCES bot_tasks(id) ON DELETE SET NULL,
    trigger_type    TEXT NOT NULL DEFAULT 'manual' CHECK (trigger_type IN ('manual','schedule','event','webhook')),
    trigger_ref     TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('queued','running','waiting_human','success','failed','blocked','skipped','rate_limited','concurrency_limited','budget_exceeded')),
    error           TEXT NOT NULL DEFAULT '',
    hint            TEXT NOT NULL DEFAULT '',
    cost_usd        REAL NOT NULL DEFAULT 0,
    input_tokens            INTEGER NOT NULL DEFAULT 0,
    output_tokens           INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens   INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens       INTEGER NOT NULL DEFAULT 0,
    attempts                INTEGER NOT NULL DEFAULT 0,
    source_ref      TEXT NOT NULL DEFAULT '',
    details         TEXT NOT NULL DEFAULT '{}',
    approval_request_id INTEGER DEFAULT NULL,
    resume_context  TEXT NOT NULL DEFAULT '{}',
    started_at      TIMESTAMP DEFAULT NULL,
    finished_at     TIMESTAMP DEFAULT NULL,
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_automation_runs_automation_created ON bot_automation_runs(automation_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_automation_runs_bot_created ON bot_automation_runs(bot_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_automation_runs_owner ON bot_automation_runs(owner_type, owner_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_automation_runs_idempotency ON bot_automation_runs(automation_id, idempotency_key) WHERE idempotency_key <> '';

-- Bot multi-step workflow runs and durable per-step checkpoints. A workflow run
-- belongs to one automation run (or stands alone) and persists the normalized
-- workflow definition, input/output and state so it can be queried, audited
-- and resumed after a wait or retry without re-executing completed steps.
CREATE TABLE IF NOT EXISTS bot_workflow_runs (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    automation_id     INTEGER DEFAULT NULL REFERENCES bot_automations(id) ON DELETE CASCADE,
    automation_run_id INTEGER DEFAULT NULL REFERENCES bot_automation_runs(id) ON DELETE CASCADE,
    bot_id            INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type        TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id          INTEGER NOT NULL DEFAULT 0,
    project_id        INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    task_id           INTEGER DEFAULT NULL REFERENCES bot_tasks(id) ON DELETE SET NULL,
    workflow_key      TEXT NOT NULL DEFAULT '',
    trigger_type      TEXT NOT NULL DEFAULT 'manual',
    trigger_ref       TEXT NOT NULL DEFAULT '',
    idempotency_key   TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','waiting','waiting_retry','success','failed','blocked','cancelled')),
    current_step_id   TEXT NOT NULL DEFAULT '',
    wake_at           TIMESTAMP DEFAULT NULL,
    resume_token      TEXT NOT NULL DEFAULT '',
    input             TEXT NOT NULL DEFAULT '{}',
    outputs           TEXT NOT NULL DEFAULT '{}',
    spec              TEXT NOT NULL DEFAULT '{}',
    state             TEXT NOT NULL DEFAULT '{}',
    error             TEXT NOT NULL DEFAULT '',
    hint              TEXT NOT NULL DEFAULT '',
    cost_usd          REAL NOT NULL DEFAULT 0,
    started_at        TIMESTAMP DEFAULT NULL,
    finished_at       TIMESTAMP DEFAULT NULL,
    created_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_workflow_runs_automation_run ON bot_workflow_runs(automation_run_id);
CREATE INDEX IF NOT EXISTS idx_bot_workflow_runs_bot_created ON bot_workflow_runs(bot_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_workflow_runs_owner ON bot_workflow_runs(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_bot_workflow_runs_status_wake ON bot_workflow_runs(status, wake_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_workflow_runs_idempotency ON bot_workflow_runs(automation_id, idempotency_key) WHERE idempotency_key <> '';

CREATE TABLE IF NOT EXISTS bot_workflow_steps (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    workflow_run_id INTEGER NOT NULL REFERENCES bot_workflow_runs(id) ON DELETE CASCADE,
    step_id         TEXT NOT NULL,
    name            TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','waiting','waiting_retry','success','failed','skipped','blocked')),
    attempt         INTEGER NOT NULL DEFAULT 0,
    max_attempts    INTEGER NOT NULL DEFAULT 1,
    next_attempt_at TIMESTAMP DEFAULT NULL,
    wake_at         TIMESTAMP DEFAULT NULL,
    resume_token    TEXT NOT NULL DEFAULT '',
    input           TEXT NOT NULL DEFAULT '{}',
    output          TEXT NOT NULL DEFAULT '{}',
    error           TEXT NOT NULL DEFAULT '',
    hint            TEXT NOT NULL DEFAULT '',
    details         TEXT NOT NULL DEFAULT '{}',
    idempotency_key TEXT NOT NULL DEFAULT '',
    started_at      TIMESTAMP DEFAULT NULL,
    finished_at     TIMESTAMP DEFAULT NULL,
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(workflow_run_id, step_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_workflow_steps_run_status ON bot_workflow_steps(workflow_run_id, status);
-- Failed event deliveries after retries are exhausted. Retained for operator
-- inspection and explicit replay. One row per (automation, idempotency_key):
-- redelivery of the same event bumps attempts instead of duplicating the row.
CREATE TABLE IF NOT EXISTS bot_automation_dead_letters (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    automation_id    INTEGER NOT NULL REFERENCES bot_automations(id) ON DELETE CASCADE,
    bot_id           INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type       TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id         INTEGER NOT NULL DEFAULT 0,
    trigger_type     TEXT NOT NULL DEFAULT 'event',
    trigger_ref      TEXT NOT NULL DEFAULT '',
    event_kind       TEXT NOT NULL DEFAULT '',
    event_source_ref TEXT NOT NULL DEFAULT '',
    idempotency_key  TEXT NOT NULL DEFAULT '',
    payload          TEXT NOT NULL DEFAULT '{}',
    error            TEXT NOT NULL DEFAULT '',
    attempts         INTEGER NOT NULL DEFAULT 0,
    status           TEXT NOT NULL DEFAULT 'dead' CHECK (status IN ('dead','replayed','discarded')),
    replayed_run_id  INTEGER DEFAULT NULL,
    last_attempt_at  TIMESTAMP DEFAULT NULL,
    created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_automation ON bot_automation_dead_letters(automation_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_bot ON bot_automation_dead_letters(bot_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_owner ON bot_automation_dead_letters(owner_type, owner_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_automation_dead_letters_idempotency ON bot_automation_dead_letters(automation_id, idempotency_key) WHERE idempotency_key <> '';

-- Bot four-scope memory (design 2026-12-23 section 6 and 10.1). scope is one
-- of bot / project / user / run; scope_id is 0 for bot scope, otherwise the
-- project id, user id, or run id. Active retrieval excludes deleted,
-- superseded and expired rows.
CREATE TABLE IF NOT EXISTS bot_memories (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id         INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type     TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id       INTEGER NOT NULL DEFAULT 0,
    scope          TEXT NOT NULL CHECK (scope IN ('bot','project','user','run')),
    scope_id       INTEGER NOT NULL DEFAULT 0,
    kind           TEXT NOT NULL DEFAULT 'note',
    content        TEXT NOT NULL,
    confidence     REAL NOT NULL DEFAULT 0.5 CHECK (confidence >= 0 AND confidence <= 1),
    source_type    TEXT NOT NULL DEFAULT 'manual' CHECK (source_type IN ('user_correction','task_result','automation_feedback','bot_reflection','claude_auto_memory','manual','system','external_web','external_im','external_email','tool_output')),
    source_ref     TEXT NOT NULL DEFAULT '',
    credential_ref TEXT NOT NULL DEFAULT '',
    trust_level    TEXT NOT NULL DEFAULT 'trusted',
    version        INTEGER NOT NULL DEFAULT 1,
    dedup_key      TEXT NOT NULL DEFAULT '',
    superseded_by  INTEGER DEFAULT NULL REFERENCES bot_memories(id) ON DELETE SET NULL,
    expires_at     TIMESTAMP DEFAULT NULL,
    expired_at     TIMESTAMP DEFAULT NULL,
    last_used_at   TIMESTAMP DEFAULT NULL,
    deleted_at     TIMESTAMP DEFAULT NULL,
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_memories_scope ON bot_memories(bot_id, scope, scope_id);
CREATE INDEX IF NOT EXISTS idx_bot_memories_dedup ON bot_memories(bot_id, scope, scope_id, dedup_key);
CREATE INDEX IF NOT EXISTS idx_bot_memories_superseded ON bot_memories(superseded_by);
CREATE INDEX IF NOT EXISTS idx_bot_memories_owner ON bot_memories(owner_type, owner_id);
-- Covering index for the retrieval hot path: active rows in one scope slice.
CREATE INDEX IF NOT EXISTS idx_bot_memories_active_scope ON bot_memories(bot_id, owner_type, owner_id, scope, scope_id)
    WHERE deleted_at IS NULL AND superseded_by IS NULL AND expired_at IS NULL;

-- Bot IM chat bindings (design 2026-12-23 section 9 and 10.1). A binding
-- attaches a Bot to an existing imbot channel/chat/thread with a purpose
-- (main / task / notify / observe), optional default project, actor allowlist
-- and enabled flag. Owner isolation is derived through the owning Bot and the
-- channel owner; credentials remain on im_bot_channels only.
CREATE TABLE IF NOT EXISTS bot_chat_bindings (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id             INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    channel_id         INTEGER NOT NULL REFERENCES im_bot_channels(id) ON DELETE CASCADE,
    external_chat_id   TEXT NOT NULL DEFAULT '',
    external_thread_id TEXT NOT NULL DEFAULT '',
    purpose            TEXT NOT NULL DEFAULT 'main' CHECK (purpose IN ('main','task','observe','notify')),
    default_project_id INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    -- allowlist stays JSON, but is FAIL-CLOSED: empty means Owner-only; there is
    -- no wildcard. The Owner's own IM actor id (owner_actor_id) is always allowed.
    allowlist          TEXT NOT NULL DEFAULT '[]',
    enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    -- status is kept in sync with enabled: active -> enabled=1, pending/disabled -> 0.
    status             TEXT NOT NULL DEFAULT 'active',
    trigger_mode       TEXT NOT NULL DEFAULT 'mention',
    reply_policy       TEXT NOT NULL DEFAULT 'final_only',
    external_chat_name TEXT NOT NULL DEFAULT '',
    external_chat_type TEXT NOT NULL DEFAULT 'group',
    last_message_at    TIMESTAMP DEFAULT NULL,
    paired_by          INTEGER DEFAULT NULL,
    paired_at          TIMESTAMP DEFAULT NULL,
    owner_actor_id     TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(bot_id, channel_id, external_chat_id, external_thread_id, purpose)
);
CREATE INDEX IF NOT EXISTS idx_bot_chat_bindings_bot ON bot_chat_bindings(bot_id);
CREATE INDEX IF NOT EXISTS idx_bot_chat_bindings_channel ON bot_chat_bindings(channel_id, external_chat_id);

-- Bot IM chat pairing requests: an inbound message from an unpaired chat/thread
-- creates a pending request for the Owner to approve (assign to a Bot) or reject.
-- Approval creates a bot_chat_bindings row and records approved_bot_id /
-- approved_binding_id.
CREATE TABLE IF NOT EXISTS bot_chat_requests (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type           TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id             INTEGER NOT NULL DEFAULT 0,
    channel_id           INTEGER NOT NULL REFERENCES im_bot_channels(id) ON DELETE CASCADE,
    external_chat_id     TEXT NOT NULL,
    external_thread_id   TEXT NOT NULL DEFAULT '',
    chat_name            TEXT NOT NULL DEFAULT '',
    chat_type            TEXT NOT NULL DEFAULT 'group' CHECK (chat_type IN ('p2p','group')),
    actor_ext_id         TEXT NOT NULL DEFAULT '',
    sample_message       TEXT NOT NULL DEFAULT '',
    status               TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','rejected')),
    approved_bot_id      INTEGER DEFAULT NULL REFERENCES bots(id) ON DELETE SET NULL,
    approved_binding_id  INTEGER DEFAULT NULL REFERENCES bot_chat_bindings(id) ON DELETE SET NULL,
    approved_by          INTEGER DEFAULT NULL,
    rejected_by          INTEGER DEFAULT NULL,
    decided_at           TIMESTAMP DEFAULT NULL,
    created_at           TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at           TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(channel_id, external_chat_id, external_thread_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_chat_requests_owner ON bot_chat_requests(owner_type, owner_id, status);
CREATE INDEX IF NOT EXISTS idx_bot_chat_requests_channel ON bot_chat_requests(channel_id, external_chat_id);

-- Bot observe mode (IM convergence task #26). A Bot observe binding records
-- group chatter into bot_observe_messages as bounded, untrusted external data;
-- proactive speech stays off until the Bot's own rules/SOP/automation enable
-- it. bot_observe_configs stores the per-binding observe configuration
-- separately so existing binding rows and queries stay compatible.
CREATE TABLE IF NOT EXISTS bot_observe_configs (
    binding_id   INTEGER PRIMARY KEY REFERENCES bot_chat_bindings(id) ON DELETE CASCADE,
    bot_id       INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    config       TEXT NOT NULL DEFAULT '{}',
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_observe_configs_bot ON bot_observe_configs(bot_id);

-- Bounded observation context kept per Bot / chat / thread. Every row is
-- external, untrusted data (provenance marker) and is never treated as
-- instructions. event_key dedupes platform redeliveries per binding.
CREATE TABLE IF NOT EXISTS bot_observe_messages (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id             INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    binding_id         INTEGER NOT NULL REFERENCES bot_chat_bindings(id) ON DELETE CASCADE,
    channel_id         INTEGER NOT NULL REFERENCES im_bot_channels(id) ON DELETE CASCADE,
    owner_type         TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id           INTEGER NOT NULL DEFAULT 0,
    external_chat_id   TEXT NOT NULL DEFAULT '',
    external_thread_id TEXT NOT NULL DEFAULT '',
    event_key          TEXT NOT NULL DEFAULT '',
    message_ext_id     TEXT NOT NULL DEFAULT '',
    actor_ext_id       TEXT NOT NULL DEFAULT '',
    actor_name         TEXT NOT NULL DEFAULT '',
    text               TEXT NOT NULL DEFAULT '',
    attachments        TEXT NOT NULL DEFAULT '[]',
    mentioned          INTEGER NOT NULL DEFAULT 0 CHECK (mentioned IN (0,1)),
    addressed          INTEGER NOT NULL DEFAULT 0 CHECK (addressed IN (0,1)),
    trust_level        TEXT NOT NULL DEFAULT 'untrusted' CHECK (trust_level IN ('trusted','untrusted')),
    source_type        TEXT NOT NULL DEFAULT 'im',
    origin             TEXT NOT NULL DEFAULT 'user' CHECK (origin IN ('user','bot','system')),
    outcome            TEXT NOT NULL DEFAULT 'observed' CHECK (outcome IN ('observed','ignored','responded')),
    outcome_reason     TEXT NOT NULL DEFAULT '',
    observed_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_observe_messages_dedupe
    ON bot_observe_messages(bot_id, binding_id, event_key) WHERE event_key <> '';
CREATE INDEX IF NOT EXISTS idx_bot_observe_messages_scope
    ON bot_observe_messages(bot_id, binding_id, external_chat_id, external_thread_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_observe_messages_owner
    ON bot_observe_messages(owner_type, owner_id, bot_id);

-- Per-channel group-message capability override. Platforms differ in whether
-- they deliver group messages that do not mention the bot; the service keeps
-- an explicit operator override + static per-platform capability table and
-- degrades to mention-only when full group delivery is not available.
CREATE TABLE IF NOT EXISTS im_bot_channel_capabilities (
    channel_id                  INTEGER PRIMARY KEY REFERENCES im_bot_channels(id) ON DELETE CASCADE,
    receive_all_group_messages  INTEGER NOT NULL DEFAULT 0 CHECK (receive_all_group_messages IN (0,1)),
    updated_at                  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Bot connector bindings (design 2026-12-23 sections 3.3, 7.1 and Phase 4).
-- A connector binding is an explicit, owner-controlled grant that lets a Bot
-- use one Integration provider / MCP server / credential proxy target with a
-- least-privilege operation allowlist. Credentials are referenced by an opaque
-- non-secret pointer in credential_ref; secret values never live here.
CREATE TABLE IF NOT EXISTS bot_connectors (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id             INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    kind               TEXT NOT NULL CHECK (kind IN ('integration','mcp','credential_proxy')),
    key                TEXT NOT NULL,
    name               TEXT NOT NULL DEFAULT '',
    description        TEXT NOT NULL DEFAULT '',
    target_ref         TEXT NOT NULL DEFAULT '',
    credential_ref     TEXT NOT NULL DEFAULT '',
    allowed_operations TEXT NOT NULL DEFAULT '[]',
    approval_mode      TEXT NOT NULL DEFAULT 'sensitive' CHECK (approval_mode IN ('sensitive','always')),
    enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    metadata           TEXT NOT NULL DEFAULT '{}',
    created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(bot_id, key)
);
CREATE INDEX IF NOT EXISTS idx_bot_connectors_bot ON bot_connectors(bot_id);

-- Bot operational assets, version history and append-only audit trail
-- (design 2026-12-23 section 7 and 10.1). Bot asset kinds are partitioned
-- into locked identity (soul_core, owner-only) and mutable operational
-- layers (soul_learned, skill, sop, working_policy, prompt_template,
-- automation_draft, ops_config).
CREATE TABLE IF NOT EXISTS bot_assets (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id          INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    kind            TEXT NOT NULL CHECK (kind IN ('soul_core','soul_learned','skill','sop','working_policy','prompt_template','automation_draft','ops_config')),
    key             TEXT NOT NULL DEFAULT 'default',
    name            TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    content         TEXT NOT NULL DEFAULT '',
    scope           TEXT NOT NULL DEFAULT 'bot' CHECK (scope IN ('bot','project')),
    project_id      INTEGER DEFAULT NULL REFERENCES projects(id) ON DELETE SET NULL,
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','archived','draft')),
    locked          INTEGER NOT NULL DEFAULT 0 CHECK (locked IN (0,1)),
    current_version INTEGER NOT NULL DEFAULT 0,
    eval_cases      TEXT NOT NULL DEFAULT '[]',
    metadata        TEXT NOT NULL DEFAULT '{}',
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(bot_id, kind, key)
);
CREATE INDEX IF NOT EXISTS idx_bot_assets_bot_kind ON bot_assets(bot_id, kind);
CREATE INDEX IF NOT EXISTS idx_bot_assets_owner ON bot_assets(owner_type, owner_id);

CREATE TABLE IF NOT EXISTS bot_asset_versions (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    asset_id     INTEGER NOT NULL REFERENCES bot_assets(id) ON DELETE CASCADE,
    bot_id       INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    version      INTEGER NOT NULL DEFAULT 0,
    content      TEXT NOT NULL DEFAULT '',
    diff         TEXT NOT NULL DEFAULT '',
    summary      TEXT NOT NULL DEFAULT '',
    author       TEXT NOT NULL DEFAULT 'bot' CHECK (author IN ('bot','owner','system')),
    source_type  TEXT NOT NULL DEFAULT 'manual',
    source_ref   TEXT NOT NULL DEFAULT '',
    base_version INTEGER NOT NULL DEFAULT 0,
    status       TEXT NOT NULL DEFAULT 'applied' CHECK (status IN ('applied','pending','rejected','failed')),
    eval_status  TEXT NOT NULL DEFAULT 'not_run' CHECK (eval_status IN ('not_run','passed','failed','skipped')),
    eval_result  TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_asset_versions_asset ON bot_asset_versions(asset_id, version DESC);
CREATE INDEX IF NOT EXISTS idx_bot_asset_versions_bot ON bot_asset_versions(bot_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_asset_versions_applied ON bot_asset_versions(asset_id, version) WHERE status = 'applied';

CREATE TABLE IF NOT EXISTS bot_audit_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id      INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    event_type  TEXT NOT NULL,
    actor       TEXT NOT NULL DEFAULT 'system' CHECK (actor IN ('bot','owner','system','external')),
    source_type TEXT NOT NULL DEFAULT '',
    source_ref  TEXT NOT NULL DEFAULT '',
    asset_id    INTEGER DEFAULT NULL REFERENCES bot_assets(id) ON DELETE SET NULL,
    asset_kind  TEXT NOT NULL DEFAULT '',
    asset_key   TEXT NOT NULL DEFAULT '',
    version     INTEGER NOT NULL DEFAULT 0,
    outcome     TEXT NOT NULL DEFAULT 'allowed' CHECK (outcome IN ('allowed','denied','pending')),
    reason      TEXT NOT NULL DEFAULT '',
    details     TEXT NOT NULL DEFAULT '{}',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_audit_events_bot ON bot_audit_events(bot_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_audit_events_owner ON bot_audit_events(owner_type, owner_id);

-- Bot memory upkeep / version history (design 2026-12-23 section 6.3). Every
-- upkeep pass or undo that changes memory state records full before/after
-- snapshots and a diff; history is never deleted and undo creates a new row.
CREATE TABLE IF NOT EXISTS bot_memory_versions (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id          INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    owner_type      TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id        INTEGER NOT NULL DEFAULT 0,
    version         INTEGER NOT NULL DEFAULT 1,
    kind            TEXT NOT NULL DEFAULT 'upkeep' CHECK (kind IN ('upkeep','undo','write','update','supersede','delete','restore','expire')),
    summary         TEXT NOT NULL DEFAULT '',
    diff            TEXT NOT NULL DEFAULT '',
    before_snapshot TEXT NOT NULL DEFAULT '[]',
    after_snapshot  TEXT NOT NULL DEFAULT '[]',
    author          TEXT NOT NULL DEFAULT 'system' CHECK (author IN ('bot','owner','system')),
    source_type     TEXT NOT NULL DEFAULT 'memory_upkeep',
    source_ref      TEXT NOT NULL DEFAULT '',
    base_version    INTEGER NOT NULL DEFAULT 0,
    status          TEXT NOT NULL DEFAULT 'applied' CHECK (status IN ('applied','failed')),
    created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(bot_id, version)
);
CREATE INDEX IF NOT EXISTS idx_bot_memory_versions_bot ON bot_memory_versions(bot_id, created_at DESC);

-- Per-bot lease guarding Memory Upkeep / Undo against concurrent execution
-- across multiple server instances. Expiry is stored as epoch milliseconds so
-- stale-lease reclaim works identically on SQLite and PostgreSQL without
-- timestamp-format drift.
CREATE TABLE IF NOT EXISTS bot_memory_upkeep_leases (
    bot_id              INTEGER PRIMARY KEY REFERENCES bots(id) ON DELETE CASCADE,
    owner_type          TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id            INTEGER NOT NULL DEFAULT 0,
    holder              TEXT NOT NULL DEFAULT '',
    lease_expires_at_ms INTEGER NOT NULL DEFAULT 0,
    acquired_at_ms      INTEGER NOT NULL DEFAULT 0,
    updated_at_ms       INTEGER NOT NULL DEFAULT 0
);

-- Owner-level Bot safety controls (design 2026-12-23 sections 7.1, 8 and 15).
-- The kill switch is a hard stop enforced server-side by the policy engine,
-- automation triggers, run/task creation and self-modification gate; every
-- toggle is also written to the append-only bot_audit_events trail.
CREATE TABLE IF NOT EXISTS bot_safety_controls (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type          TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id            INTEGER NOT NULL DEFAULT 0,
    kill_switch_enabled INTEGER NOT NULL DEFAULT 0 CHECK (kill_switch_enabled IN (0,1)),
    reason              TEXT NOT NULL DEFAULT '',
    updated_by          TEXT NOT NULL DEFAULT 'owner',
    updated_at          TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_safety_controls_owner ON bot_safety_controls(owner_type, owner_id);

-- Server-observed trigger provenance for a workspace. Written by inbound
-- delivery paths (IM, webhook, email, automation, user send) and by external
-- tool/connector output, never by agent-supplied fields. Self-modification and
-- policy checks derive trust from this row rather than trusting the model.
CREATE TABLE IF NOT EXISTS bot_workspace_provenance (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    source_type  TEXT NOT NULL DEFAULT '',
    source_ref   TEXT NOT NULL DEFAULT '',
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Audit rows are append-only: UPDATE is always rejected and a direct DELETE is
-- rejected while the owning Bot exists. Cascade cleanup on Bot deletion still
-- succeeds because the parent row is already gone when the child rows go.
CREATE TRIGGER IF NOT EXISTS trg_bot_audit_events_no_update
BEFORE UPDATE ON bot_audit_events
WHEN NOT (
    OLD.asset_id IS NOT NULL AND NEW.asset_id IS NULL
    AND OLD.id = NEW.id AND OLD.bot_id = NEW.bot_id
    AND OLD.owner_type = NEW.owner_type AND OLD.owner_id = NEW.owner_id
    AND OLD.event_type = NEW.event_type AND OLD.actor = NEW.actor
    AND OLD.source_type = NEW.source_type AND OLD.source_ref = NEW.source_ref
    AND OLD.asset_kind = NEW.asset_kind AND OLD.asset_key = NEW.asset_key
    AND OLD.version = NEW.version AND OLD.outcome = NEW.outcome
    AND OLD.reason = NEW.reason AND OLD.details = NEW.details
    AND OLD.created_at = NEW.created_at
)
BEGIN
    SELECT RAISE(ABORT, 'bot_audit_events is append-only');
END;
CREATE TRIGGER IF NOT EXISTS trg_bot_audit_events_no_delete
BEFORE DELETE ON bot_audit_events
WHEN EXISTS (SELECT 1 FROM bots WHERE id = OLD.bot_id)
BEGIN
    SELECT RAISE(ABORT, 'bot_audit_events is append-only');
END;

-- ============================================================
-- Bot discussion groups (W1 Bot<->Bot collaboration). Groups are
-- owner-scoped (same Owner/Org only): every member bot must share the
-- group owner. Messages are persisted here; delivery/wakeup for explicit
-- targets (to_bot_id) is handled by later Bot collaboration tasks, while
-- broadcast messages (to_bot_id NULL) only write group history.
-- ============================================================
CREATE TABLE IF NOT EXISTS bot_groups (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type  TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id    INTEGER NOT NULL DEFAULT 0,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_by  INTEGER DEFAULT NULL,
    status      TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','archived')),
    settings    TEXT NOT NULL DEFAULT '{}',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_type, owner_id, name)
);
CREATE INDEX IF NOT EXISTS idx_bot_groups_owner ON bot_groups(owner_type, owner_id);

CREATE TABLE IF NOT EXISTS bot_group_members (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id   INTEGER NOT NULL REFERENCES bot_groups(id) ON DELETE CASCADE,
    bot_id     INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    role       TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('member','moderator')),
    enabled    INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    joined_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(group_id, bot_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_group_members_bot ON bot_group_members(bot_id);

CREATE TABLE IF NOT EXISTS bot_group_messages (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id          INTEGER NOT NULL REFERENCES bot_groups(id) ON DELETE CASCADE,
    sender_type       TEXT NOT NULL DEFAULT 'bot' CHECK (sender_type IN ('bot','user','system')),
    sender_bot_id     INTEGER DEFAULT NULL REFERENCES bots(id) ON DELETE SET NULL,
    sender_user_id    INTEGER DEFAULT NULL,
    to_bot_id         INTEGER DEFAULT NULL REFERENCES bots(id) ON DELETE SET NULL,
    kind              TEXT NOT NULL DEFAULT 'message' CHECK (kind IN ('message','delegate')),
    parent_message_id INTEGER DEFAULT NULL REFERENCES bot_group_messages(id) ON DELETE SET NULL,
    content           TEXT NOT NULL,
    metadata          TEXT NOT NULL DEFAULT '{}',
    idempotency_key   TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_group_messages_group_id ON bot_group_messages(group_id, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_group_messages_idempotency ON bot_group_messages(group_id, idempotency_key) WHERE idempotency_key <> '';

CREATE TABLE IF NOT EXISTS bot_group_audit_events (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_type    TEXT NOT NULL DEFAULT 'user' CHECK (owner_type IN ('user','org')),
    owner_id      INTEGER NOT NULL DEFAULT 0,
    group_id      INTEGER NOT NULL DEFAULT 0,
    actor_type    TEXT NOT NULL DEFAULT 'owner' CHECK (actor_type IN ('owner','bot','system')),
    actor_user_id INTEGER DEFAULT NULL,
    actor_bot_id  INTEGER DEFAULT NULL,
    event_type    TEXT NOT NULL,
    outcome       TEXT NOT NULL DEFAULT 'allowed' CHECK (outcome IN ('allowed','denied')),
    bot_id        INTEGER DEFAULT NULL,
    reason        TEXT NOT NULL DEFAULT '',
    details       TEXT NOT NULL DEFAULT '{}',
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bot_group_audit_events_owner ON bot_group_audit_events(owner_type, owner_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_group_audit_events_group ON bot_group_audit_events(group_id, created_at DESC);
