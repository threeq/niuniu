export type BotStatus = 'active' | 'paused' | 'archived';

export type BotTaskType = 'agent' | 'terminal';

export type BotTaskStatus =
  | 'queued'
  | 'running'
  | 'waiting_human'
  | 'done'
  | 'failed'
  | 'archived';

export type BotTaskSource = 'user' | 'bot' | 'automation' | 'im';

export interface BotSettings {
  template?: string;
  cli_type?: string;
  model?: string;
  env_provider_id?: number | null;
  env_provider_group?: string;
  soul?: string;
  language?: string;
  /** Project selected as the main conversation's current context (design §4.2). */
  context_project_id?: number | null;
  [key: string]: unknown;
}

export interface Bot {
  id: number;
  owner_type: string;
  owner_id: number;
  name: string;
  description: string;
  avatar: string;
  default_project_id: number | null;
  main_workspace_id: number | null;
  status: BotStatus;
  settings: BotSettings;
  created_at: string;
  updated_at: string;
}

export interface BotProject {
  bot_id: number;
  project_id: number;
  is_default: boolean;
  role: string;
  created_at: string;
  project_name?: string;
  project_description?: string;
  project_status?: string;
}

export interface BotTask {
  id: number;
  bot_id: number;
  owner_type: string;
  owner_id: number;
  project_id: number | null;
  issue_id: number | null;
  workspace_id: number | null;
  task_type: BotTaskType;
  title: string;
  status: BotTaskStatus;
  source: BotTaskSource;
  source_ref: string;
  created_by: number | null;
  bot_run_id: number | null;
  last_activity_at: string;
  archived_at: string | null;
  metadata: BotTaskMetadata;
  /** Aggregated uncommitted changes across all worktrees of the task workspace. */
  changes_count?: number;
  ahead_count?: number;
  created_at: string;
  updated_at: string;
}

export interface BotTaskMetadata {
  description?: string;
  instructions?: string;
  suggested_commands?: string[];
  [key: string]: unknown;
}

export interface BotRun {
  id: number;
  bot_id: number;
  task_id: number | null;
  project_id: number;
  trigger_type: string;
  trigger_ref: string;
  status: string;
  started_at: string | null;
  finished_at: string | null;
  input_summary: string;
  output_summary: string;
  error: string;
  cost_usd: number;
  input_tokens: number;
  output_tokens: number;
  cache_creation_tokens: number;
  cache_read_tokens: number;
  asset_version_digest: string;
  trace_id: string;
  created_at: string;
  updated_at: string;
}

/** Shape returned by GET /workspaces/:id — only the fields the Bot pages need. */
export interface BotWorkspaceRef {
  id: string;
  name: string;
  path: string;
  status: string;
  issue_id?: string | null;
  project_name?: string;
}

export interface BotMainOpenResponse {
  bot: Bot;
  workspace: BotWorkspaceRef;
  main_workspace_id: number;
}

export interface BotMainResetResponse extends BotMainOpenResponse {
  previous_session_id?: string;
  session_reset: boolean;
  history_preserved: boolean;
}

export interface CreateBotInput {
  name: string;
  description?: string;
  avatar?: string;
  default_project_id?: number;
  status?: BotStatus;
  settings?: BotSettings;
  project_ids?: number[];
}

export interface UpdateBotInput {
  name?: string;
  description?: string;
  avatar?: string;
  status?: BotStatus;
  settings?: BotSettings;
  default_project_id?: number | null;
}

export interface CreateBotTaskInput {
  task_type: BotTaskType;
  title: string;
  project_id?: number;
  sandbox?: boolean;
  metadata?: BotTaskMetadata;
}

export interface UpdateBotTaskInput {
  title?: string;
  project_id?: number;
  status?: BotTaskStatus;
  metadata?: BotTaskMetadata;
}

export function parseBotSettings(raw: unknown): BotSettings {
  if (raw && typeof raw === 'object') return raw as BotSettings;
  return {};
}

export const BOT_SETTING_KEYS = ['template', 'cli_type', 'model', 'soul', 'language'] as const;

export type BotAssetKind =
  | 'soul_core'
  | 'soul_learned'
  | 'skill'
  | 'sop'
  | 'working_policy'
  | 'prompt_template'
  | 'automation_draft'
  | 'ops_config';

export interface BotAssetEvalCase {
  input?: string;
  expect_contains?: string[];
  must_not_contain?: string[];
}

export interface BotAsset {
  id: number;
  bot_id: number;
  owner_type: string;
  owner_id: number;
  kind: BotAssetKind;
  key: string;
  name: string;
  description: string;
  content: string;
  scope: string;
  project_id: number | null;
  status: string;
  enabled?: boolean;
  locked: boolean;
  current_version: number;
  eval_cases: BotAssetEvalCase[];
  created_at: string;
  updated_at: string;
}

export interface BotAssetVersion {
  id: number;
  asset_id: number;
  bot_id: number;
  version: number;
  content: string;
  diff: string;
  summary: string;
  author: string;
  source_type: string;
  source_ref: string;
  base_version: number;
  status: string;
  eval_status: string;
  eval_result: string;
  created_at: string;
}

export interface BotAuditEvent {
  id: number;
  bot_id: number;
  owner_type: string;
  owner_id: number;
  event_type: string;
  actor: string;
  source_type: string;
  source_ref: string;
  asset_id: number | null;
  asset_kind: string;
  asset_key: string;
  version: number;
  outcome: string;
  reason: string;
  details: string;
  created_at: string;
}

export interface BotAssetModifyResponse {
  asset?: BotAsset;
  version: BotAssetVersion;
  pending: boolean;
  audit_event: BotAuditEvent;
}

export interface BotAssetDiffResponse {
  asset_id: number;
  from_version: number;
  to_version: number;
  from_content: string;
  to_content: string;
  diff: string;
}

export type BotMemoryScope = 'bot' | 'project' | 'user' | 'run';

export interface BotMemory {
  id: number;
  bot_id: number;
  owner_type: string;
  owner_id: number;
  scope: BotMemoryScope;
  scope_id: number;
  kind: string;
  content: string;
  confidence: number;
  source_type: string;
  source_ref: string;
  credential_ref: string;
  version: number;
  superseded_by: number | null;
  expires_at: string | null;
  expired_at: string | null;
  last_used_at: string | null;
  deleted_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface BotMemoryWriteResponse {
  memory: BotMemory;
  deduplicated: boolean;
  superseded_id?: number;
  version?: BotMemoryVersion;
  audit_event?: BotAuditEvent;
}

export interface UpdateBotMemoryInput {
  kind?: string;
  content?: string;
  confidence?: number;
  source_type?: string;
  source_ref?: string;
  credential_ref?: string;
  expires_at?: string | null;
  clear_expiry?: boolean;
}

export interface BotMemoryListParams {
  scope?: BotMemoryScope;
  scope_id?: number;
  q?: string;
  include_inactive?: boolean;
  include_deleted?: boolean;
  include_superseded?: boolean;
  limit?: number;
}

export interface BotMemorySnapshotEntry {
  id: number;
  scope: BotMemoryScope;
  scope_id: number;
  kind: string;
  content: string;
  confidence: number;
  version: number;
  superseded_by?: number | null;
  expires_at?: string | null;
  expired_at?: string | null;
  deleted_at?: string | null;
}

export interface BotMemoryVersion {
  id: number;
  bot_id: number;
  version: number;
  kind: string;
  summary: string;
  diff: string;
  before_snapshot: BotMemorySnapshotEntry[];
  after_snapshot: BotMemorySnapshotEntry[];
  author: string;
  source_type: string;
  source_ref: string;
  base_version: number;
  status: string;
  created_at: string;
}

export interface BotMemoryVersionDiff {
  version_id: number;
  version: number;
  kind: string;
  summary: string;
  diff: string;
  before_snapshot: BotMemorySnapshotEntry[];
  after_snapshot: BotMemorySnapshotEntry[];
}

export interface BotMemoryUpkeepResult {
  changed: boolean;
  skipped?: boolean;
  scanned: number;
  expired: number;
  run_expired?: number;
  merged: number;
  semantic_merged?: number;
  summarized?: number;
  conflicts?: number;
  decayed?: number;
  cleaned?: number;
  restored: number;
  skipped?: number;
  active: number;
  llm_used?: boolean;
  fallback?: boolean;
  llm_summary?: string;
  summary: string;
  version?: BotMemoryVersion;
  audit_event?: BotAuditEvent;
}

export interface BotMemoryUpdateInput {
  kind?: string;
  content?: string;
  confidence?: number;
  source_type?: string;
  source_ref?: string;
  expires_at?: string;
  clear_expiry?: boolean;
}

export type BotMemoryLayerKey =
  | 'bot'
  | 'project'
  | 'run'
  | 'session'
  | 'agent_native'
  | 'other_engine';

export interface MemoryLayerSummary {
  key: BotMemoryLayerKey;
  scope: string;
  count: number;
  active_count: number;
  status_counts: Record<string, number>;
  updated_at?: string | null;
  ownership: string;
  writer: string;
  load_timing: string;
  injected: boolean;
  editable: boolean;
  clearable: boolean;
}

export interface ProjectMemoryEntry {
  id: number;
  owner_type: string;
  owner_id: number;
  project_id: number | null;
  project_name: string;
  workspace_id: number | null;
  mem_type: string;
  title: string;
  content: string;
  source: string;
  source_path: string;
  version: number;
  superseded_by: number | null;
  pending_review: boolean;
  stale_reason: string;
  status: string;
  deleted_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface LearningsFile {
  workspace_id: number;
  workspace_name: string;
  workspace_path: string;
  project_id?: number;
  path: string;
  exists: boolean;
  content: string;
  size: number;
  updated_at?: string | null;
}

export interface TodoStep {
  content: string;
  status: string;
  active_form?: string;
}

export interface WorkspaceTaskStep {
  agent_task_id: string;
  subject: string;
  description: string;
  status: string;
  active_form?: string;
  updated_at?: string | null;
}

export interface RunMemoryContext {
  run_id: number;
  status: string;
  trigger_type: string;
  trigger_ref: string;
  task_id?: number | null;
  task_title?: string;
  task_status?: string;
  project_id: number;
  project_name?: string;
  workspace_id?: number | null;
  workspace_name?: string;
  input_summary: string;
  output_summary: string;
  error: string;
  cost_usd: number;
  input_tokens: number;
  output_tokens: number;
  started_at?: string | null;
  finished_at?: string | null;
  created_at: string;
  updated_at: string;
  trace_id?: string;
  memory_ids: number[];
  memories: BotMemory[];
  todos: TodoStep[];
  steps: WorkspaceTaskStep[];
}

export interface DbSessionSnapshot {
  session_id: string;
  last_user_msg: string;
  last_context_tokens: number;
  snapshot_at?: string | null;
  repo_states?: string;
}

export interface CompactStateFile {
  path: string;
  exists: boolean;
  updated_at?: string | null;
  goal?: string;
  constraints?: string[];
  key_decisions?: string[];
  dead_ends?: string[];
  files_touched?: string[];
  open_items?: string[];
  compactions: number;
  raw?: string;
}

export interface HistoryEntry {
  file: string;
  at?: number;
  role: string;
  text: string;
  updated_at?: string | null;
}

export interface SessionSnapshot {
  id: string;
  saved_at?: string | null;
  updated_at?: string | null;
  message_count: number;
  preview?: string;
  path: string;
}

export interface SessionMessage {
  id: string;
  role: string;
  event_type: string;
  content: string;
  tool_name?: string;
  created_at?: string | null;
}

export interface ImpressionFile {
  path: string;
  exists: boolean;
  content: string;
  updated_at?: string | null;
}

export interface SessionMemoryContext {
  workspace_id: number;
  workspace_name: string;
  workspace_path: string;
  is_main: boolean;
  project_id?: number | null;
  cli_type: string;
  session_id?: string;
  agent_status?: string;
  session_status?: string;
  state_dir: string;
  session_state: CompactStateFile;
  db_snapshots: DbSessionSnapshot[];
  history: HistoryEntry[];
  history_total: number;
  snapshots: SessionSnapshot[];
  snapshots_total: number;
  messages: SessionMessage[];
  messages_total: number;
  impression: ImpressionFile;
  todos: TodoStep[];
}

export interface NativeMemoryEntry {
  id: string;
  title: string;
  type: string;
  domain?: string;
  tags?: string[];
  content: string;
  lifecycle: string;
  status: string;
  expires_at?: string | null;
  created_at?: string | null;
  updated_at?: string | null;
  layer: string;
  path: string;
  source: string;
}

export interface NativeMemoryLayer {
  dir: string;
  exists: boolean;
  entries: NativeMemoryEntry[];
  updated_at?: string | null;
}

export interface NativeProjectLayer {
  workspace_id: number;
  workspace_name: string;
  workspace_path: string;
  dir: string;
  exists: boolean;
  entries: NativeMemoryEntry[];
  updated_at?: string | null;
  impression: ImpressionFile;
  todos: TodoStep[];
}

export interface AgentNativeContext {
  user_layer: NativeMemoryLayer;
  project_layers: NativeProjectLayer[];
}

export interface OtherEngineEntry {
  name: string;
  title: string;
  description?: string;
  type?: string;
  content: string;
  updated_at?: string | null;
  path: string;
}

export interface OtherEngineMemory {
  engine: string;
  workspace_id: number;
  workspace_name: string;
  workspace_path: string;
  path: string;
  dirs: string[];
  exists: boolean;
  entries: OtherEngineEntry[];
  updated_at?: string | null;
}

export interface BotMemoryLayersResponse {
  bot_id: number;
  generated_at: string;
  layers: MemoryLayerSummary[];
  bot_memories: BotMemory[];
  project_memories: ProjectMemoryEntry[];
  learnings_files: LearningsFile[];
  runs: RunMemoryContext[];
  sessions: SessionMemoryContext[];
  agent_native: AgentNativeContext;
  other_engines: OtherEngineMemory[];
}

export type MemoryResetLayer = 'session' | 'agent_native';

export type MemoryResetTarget =
  | 'all'
  | 'state'
  | 'history'
  | 'snapshots'
  | 'messages'
  | 'todos'
  | 'project'
  | 'user'
  | 'impression';

export interface BotMemoryLayerResetInput {
  layer: MemoryResetLayer;
  target: MemoryResetTarget;
  workspace_id?: number;
  confirm: boolean;
}

export interface BotMemoryLayerResetResult {
  layer: MemoryResetLayer;
  target: MemoryResetTarget;
  workspace_ids: number[];
  removed_files: number;
  removed_rows: number;
  removed_entries: number;
  audit_event_id?: number;
}

export type BotAutomationTriggerType = 'manual' | 'schedule' | 'event' | 'webhook';

export type BotAutomationScheduleType =
  | ''
  | 'hourly'
  | 'daily'
  | 'weekdays'
  | 'weekly'
  | 'cron'
  | 'rrule';

export interface BotScheduleSpec {
  type?: BotAutomationScheduleType;
  interval?: number;
  minute?: number;
  time?: string;
  weekdays?: number[];
  cron?: string;
  rrule?: string;
  timezone?: string;
  [key: string]: unknown;
}

export interface BotTriggerSpec {
  type?: '' | 'event' | 'webhook' | 'manual' | 'all';
  events?: string[];
  categories?: string[];
  project_id?: number;
  workspace_id?: number;
  [key: string]: unknown;
}

export type BotAutomationActionType =
  | 'create_task'
  | 'send_main_message'
  | 'send_im_notification'
  | 'send_im_approval'
  | 'call_skill'
  | 'call_connector'
  | 'update_ops_draft';

export interface BotAutomationLimits {
  max_runs_per_hour?: number;
  max_runs_per_day?: number;
  max_concurrency?: number;
  monthly_budget_usd?: number;
  max_cost_usd?: number;
}

export interface BotActionSpec {
  type: BotAutomationActionType;
  task_type?: BotTaskType;
  title?: string;
  description?: string;
  prompt?: string;
  instructions?: string;
  message?: string;
  channel_id?: number;
  chat_id?: number;
  skill_key?: string;
  connector?: string;
  operation?: string;
  input?: Record<string, unknown>;
  asset_kind?: string;
  asset_key?: string;
  content?: string;
  summary?: string;
  base_version?: number;
  metadata?: Record<string, unknown>;
  estimated_cost_usd?: number;
  limits?: BotAutomationLimits;
  [key: string]: unknown;
}

export interface BotAutomation {
  id: number;
  bot_id: number;
  owner_type: string;
  owner_id: number;
  project_id: number | null;
  name: string;
  schedule_spec: BotScheduleSpec;
  trigger_spec: BotTriggerSpec;
  action_spec: BotActionSpec;
  enabled: boolean;
  last_run_at: string | null;
  next_run_at: string | null;
  version: number;
  created_at: string;
  updated_at: string;
}

export type BotAutomationRunStatus =
  | 'queued'
  | 'running'
  | 'waiting_human'
  | 'success'
  | 'failed'
  | 'blocked'
  | 'skipped'
  | 'rate_limited'
  | 'concurrency_limited'
  | 'budget_exceeded';

export interface BotAutomationRun {
  id: number;
  automation_id: number;
  bot_id: number;
  owner_type: string;
  owner_id: number;
  project_id: number | null;
  task_id: number | null;
  trigger_type: BotAutomationTriggerType;
  trigger_ref: string;
  idempotency_key: string;
  status: BotAutomationRunStatus;
  error: string;
  hint: string;
  cost_usd: number;
  source_ref: string;
  details: Record<string, unknown>;
  approval_request_id?: number | null;
  resume_context?: Record<string, unknown> | null;
  started_at: string | null;
  finished_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface BotAutomationTriggerResponse {
  run: BotAutomationRun;
  task?: BotTask;
  deduplicated: boolean;
}

export interface BotAutomationDraftPromotion {
  automation: BotAutomation;
  draft: BotAsset;
  created: boolean;
  draft_version: number;
}

export interface CreateBotAutomationInput {
  name: string;
  project_id?: number | null;
  schedule_spec?: BotScheduleSpec;
  trigger_spec?: BotTriggerSpec;
  action_spec: BotActionSpec;
  enabled?: boolean;
}

export interface UpdateBotAutomationInput {
  name?: string;
  project_id?: number | null;
  schedule_spec?: BotScheduleSpec;
  trigger_spec?: BotTriggerSpec;
  action_spec?: BotActionSpec;
  enabled?: boolean;
}


export type BotConnectorKind = 'integration' | 'mcp' | 'credential_proxy';

export interface BotConnector {
  id: number;
  bot_id: number;
  kind: BotConnectorKind;
  key: string;
  name: string;
  description: string;
  target_ref: string;
  credential_ref: string;
  allowed_operations: string[];
  approval_mode: string;
  enabled: boolean;
  metadata: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export type BotChatBindingPurpose = 'main' | 'task' | 'notify';

export interface BotChatBinding {
  id: number;
  bot_id: number;
  channel_id: number;
  external_chat_id: string;
  external_thread_id: string;
  purpose: BotChatBindingPurpose;
  default_project_id: number | null;
  allowlist: string[];
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface BotSkillValidationResult {
  valid: boolean;
  errors: string[];
  warnings: string[];
  content_bytes: number;
}

export interface BotSkillTestResult {
  passed: boolean;
  validation: BotSkillValidationResult;
  eval_status: string;
  eval_result: string;
  case_count: number;
  rendered?: string;
  skill_id: number;
  skill_key: string;
  skill_version: number;
  audit_event_id: number;
}

export interface BotTokenStats {
  input: number;
  output: number;
  cache_creation: number;
  cache_read: number;
  total: number;
}

export interface BotRunStatusCounts {
  queued: number;
  running: number;
  waiting_human: number;
  done: number;
  failed: number;
  cancelled: number;
}

export interface BotDurationStats {
  average_ms: number;
  min_ms: number;
  max_ms: number;
  p95_ms: number;
  count: number;
}

export interface BotFailureReason {
  reason: string;
  count: number;
  last_seen_at?: string | null;
}

export interface BotProjectStats {
  project_id: number;
  project_name: string;
  run_count: number;
  completed_runs: number;
  failed_runs: number;
  task_count: number;
  success_rate: number;
  cost_usd: number;
  tokens: BotTokenStats;
  average_duration_ms: number;
  failure_reasons: BotFailureReason[];
}

export interface BotTaskStats {
  total: number;
  completed: number;
  failed: number;
  archived: number;
  success_rate: number;
  by_status: Record<string, number>;
  by_type: Record<string, number>;
}

export interface BotStats {
  bot_id: number;
  generated_at: string;
  total_runs: number;
  completed_runs: number;
  failed_runs: number;
  success_rate: number;
  status_counts: BotRunStatusCounts;
  duration: BotDurationStats;
  cost_usd: number;
  average_cost_usd: number;
  tokens: BotTokenStats;
  failure_reasons: BotFailureReason[];
  projects: BotProjectStats[];
  tasks: BotTaskStats;
  by_trigger: Record<string, number>;
  project_id?: number | null;
  since?: string | null;
  until?: string | null;
}

export interface BotEvalVersionSummary {
  version_id: number;
  asset_id: number;
  asset_kind: string;
  asset_key: string;
  version: number;
  author: string;
  source_type: string;
  status: string;
  eval_status: string;
  eval_result: string;
  summary: string;
  created_at: string;
}

export interface BotEvalSummary {
  total_versions: number;
  applied: number;
  pending: number;
  rejected: number;
  failed: number;
  eval_passed: number;
  eval_failed: number;
  eval_skipped: number;
  eval_not_run: number;
  pass_rate: number;
  self_modifications: number;
  owner_modifications: number;
  failed_evals_in_window: number;
  recent: BotEvalVersionSummary[];
}

export interface BotMemoryHitStats {
  total_active: number;
  used: number;
  hit_rate: number;
  used_in_window: number;
  recall_events_in_window?: number;
  recalled_in_window?: number;
  injection_events_in_window?: number;
  injected_in_window?: number;
  injection_rate?: number;
  avg_recall_latency_ms?: number;
  max_recall_latency_ms?: number;
  slow_recalls_in_window?: number;
  recall_latency_budget_ms?: number;
  by_scope: Record<string, number>;
  total_versions: number;
  upkeeps_in_window: number;
  last_used_at?: string | null;
}

export interface BotRollbackStats {
  total: number;
  in_window: number;
  asset_rollbacks: number;
  emergency_rollbacks: number;
  memory_undos: number;
  last_rollback_at?: string | null;
}

export interface BotAnomalyAlert {
  id: string;
  type: string;
  severity: 'info' | 'warning' | 'critical' | string;
  message: string;
  count: number;
  details?: Record<string, unknown>;
  first_seen_at?: string | null;
  last_seen_at?: string | null;
}

export interface BotEvaluation {
  bot_id: number;
  window_days: number;
  generated_at: string;
  eval: BotEvalSummary;
  memory: BotMemoryHitStats;
  rollbacks: BotRollbackStats;
  alerts: BotAnomalyAlert[];
  health: 'healthy' | 'attention' | 'critical' | string;
}

export type BotAuditCategory =
  | 'unauthorized_attempt'
  | 'external_injection'
  | 'permission_credential_change'
  | 'approval_bypass'
  | 'task_config_change'
  | 'safety_control'
  | 'other';

export interface BotAuditEventView {
  id: number;
  bot_id: number;
  event_type: string;
  actor: string;
  source_type: string;
  source_ref: string;
  asset_id: number | null;
  asset_kind: string;
  asset_key: string;
  version: number;
  outcome: string;
  reason: string;
  details: string;
  created_at: string;
  category?: BotAuditCategory | string;
}

export interface BotSecurityAuditCategorySummary {
  category: BotAuditCategory | string;
  count: number;
  denied: number;
  pending: number;
  last_seen_at?: string | null;
}

export interface BotSecurityAudit {
  bot_id: number;
  generated_at: string;
  total_events: number;
  counts: Record<string, number>;
  categories: BotSecurityAuditCategorySummary[];
  events: BotAuditEventView[];
  limit: number;
}

export interface BotSafetyControl {
  owner_type: string;
  owner_id: number;
  kill_switch_enabled: boolean;
  reason: string;
  updated_by: string;
  updated_at: string;
}

export interface BotSafetyState {
  bot_id: number;
  bot_status: BotStatus | string;
  kill_switch_enabled: boolean;
  kill_switch_reason: string;
  kill_switch_updated_at?: string | null;
  kill_switch_updated_by: string;
  total_automations: number;
  enabled_automations: number;
  active_tasks: number;
  recent_safety_events: BotAuditEventView[];
}

export interface BotKillSwitchResponse {
  control: BotSafetyControl;
  state: BotSafetyState;
  audit_events: BotAuditEvent[];
}

export interface BotSafetyActionResponse {
  bot: Bot;
  audit_event: BotAuditEvent;
}

export interface BotStopAllAutomationsResponse {
  disabled_count: number;
  automation_ids: number[];
  audit_event: BotAuditEvent;
}

export interface BotEmergencyRollbackItem {
  asset_id: number;
  asset_kind: string;
  asset_key: string;
  from_version: number;
  to_version: number;
  new_version: number;
  summary: string;
}

export interface BotEmergencyRollbackSkip {
  asset_id: number;
  asset_kind: string;
  asset_key: string;
  reason: string;
}

export interface BotEmergencyRollbackResult {
  bot_id: number;
  rolled_back: BotEmergencyRollbackItem[];
  skipped: BotEmergencyRollbackSkip[];
  automations_stopped: number;
  bot_paused: boolean;
  audit_event_ids: number[];
  reason: string;
}

export interface BotStatsParams {
  project_id?: number;
  since?: string;
  until?: string;
}

export interface BotSecurityAuditParams {
  category?: string;
  outcome?: string;
  event_type?: string;
  source_type?: string;
  since?: string;
  until?: string;
  limit?: number;
}

export interface BotEmergencyRollbackInput {
  asset_id?: number;
  version?: number;
  reason?: string;
}

// --- Layered memory center (issue #20) ---

export type BotMemoryLayerKey = 'bot' | 'project' | 'run' | 'session' | 'agent_native' | 'other';

export interface BotMemoryCounts {
  active: number;
  expired: number;
  deleted: number;
  superseded: number;
  closed?: number;
  total: number;
}

export interface BotMemoryLayerInfo {
  key: BotMemoryLayerKey;
  available: boolean;
  read_only: boolean;
  controllable: boolean;
  counts: BotMemoryCounts;
  reason?: string;
  storage_paths?: string[];
}

export interface BotMemoryContextInfo {
  workspace_id: number | null;
  workspace_name: string;
  workspace_path: string;
  is_main: boolean;
  project_id: number | null;
  run_id: number | null;
  scopes: Array<{ scope: BotMemoryScope; scope_id: number }>;
  injected_memory_count: number;
  injected_memory_ids: number[];
  session_available: boolean;
  agent_native_available: boolean;
}

export interface BotMemoryProjectInfo {
  project_id: number;
  project_name: string;
  is_default: boolean;
  unified_memory_count: number;
  bot_memory_count: number;
}

export interface BotMemoryRunInfo {
  id: number;
  task_id: number | null;
  task_title: string;
  task_status: string;
  project_id: number;
  project_name: string;
  status: string;
  trigger_type: string;
  trigger_ref: string;
  input_summary: string;
  output_summary: string;
  error: string;
  started_at?: string | null;
  finished_at?: string | null;
  created_at: string;
  updated_at: string;
  workspace_id?: number | null;
  counts: BotMemoryCounts;
}

export interface BotMemoryWorkspaceInfo {
  id: number;
  name: string;
  is_main: boolean;
  task_id?: number | null;
  task_title?: string;
  project_id?: number | null;
  path?: string;
  session_dir?: string;
}

export interface BotMemoryOverview {
  bot_id: number;
  generated_at: string;
  layers: BotMemoryLayerInfo[];
  context: BotMemoryContextInfo;
  projects: BotMemoryProjectInfo[];
  runs: BotMemoryRunInfo[];
  workspaces: BotMemoryWorkspaceInfo[];
}

export interface BotMemoryHubParams {
  workspace_id?: number;
  project_id?: number;
  run_id?: number;
  q?: string;
}

export interface BotSessionFileInfo {
  key: string;
  path: string;
  exists: boolean;
  size: number;
  updated_at?: string | null;
}

export interface BotSessionHistoryEntry {
  name: string;
  size: number;
  updated_at?: string | null;
  preview: string;
  truncated: boolean;
}

export interface BotSessionMemory {
  workspace_id?: number;
  workspace_name?: string;
  workspace_path?: string;
  is_main: boolean;
  available: boolean;
  reason?: string;
  storage_path?: string;
  session_state?: unknown;
  session_state_text?: string;
  session_state_updated_at?: string | null;
  impression: string;
  impression_updated_at?: string | null;
  impression_truncated?: boolean;
  todos?: unknown;
  todos_text?: string;
  todos_updated_at?: string | null;
  history: BotSessionHistoryEntry[];
  history_total: number;
  files: BotSessionFileInfo[];
  updated_at?: string | null;
  counts: BotMemoryCounts;
}

export type BotSessionResetTarget = 'state' | 'impression' | 'history' | 'todos';

export interface BotSessionResetResult {
  workspace_id: number;
  targets: string[];
  cleared: string[];
  audit_event_id?: number;
}

export interface BotAgentMemoryEntry {
  id: string;
  file: string;
  layer: 'user' | 'project';
  title: string;
  type: string;
  domain: string;
  tags: string[];
  lifecycle: string;
  effective_lifecycle: string;
  active: boolean;
  expires_at?: string | null;
  created_at?: string | null;
  updated_at?: string | null;
  content: string;
  storage_path: string;
}

export interface BotAgentMemoryLayer {
  layer: 'user' | 'project';
  storage_path: string;
  available: boolean;
  reason?: string;
  counts: BotMemoryCounts;
  entries: BotAgentMemoryEntry[];
}

export interface BotAgentNativeMemory {
  query?: string;
  layers: BotAgentMemoryLayer[];
  total: number;
  counts: BotMemoryCounts;
  read_only: boolean;
  controllable: boolean;
}

export interface BotLocalMemoryEntry {
  name: string;
  storage_path: string;
  size: number;
  updated_at?: string | null;
  preview: string;
  truncated: boolean;
}

export interface BotLocalMemorySource {
  key: string;
  storage_path: string;
  available: boolean;
  included_in_context: boolean;
  managed_by_niuniu: boolean;
  read_only: boolean;
  entry_count: number;
  entries: BotLocalMemoryEntry[];
}

export interface BotLocalMemory {
  workspace_id?: number;
  workspace_name?: string;
  is_main: boolean;
  available: boolean;
  reason?: string;
  sources: BotLocalMemorySource[];
  total: number;
  counts: BotMemoryCounts;
}

export interface BotMemoryFileInfo {
  exists: boolean;
  path: string;
  size: number;
  updated_at?: string | null;
  content?: string;
  truncated?: boolean;
}

export interface BotProjectMemoryContext {
  project_id: number;
  project_name: string;
  available: boolean;
  reason?: string;
  workspace_id?: number;
  workspace_name?: string;
  is_main: boolean;
  storage_path?: string;
  learnings_file: BotMemoryFileInfo;
}

export interface DeleteBotAgentMemoryResult {
  deleted: boolean;
  layer: string;
  id: string;
  audit_event_id?: number;
}

export interface UpdateBotMemoryInput {
  kind?: string;
  content?: string;
  confidence?: number;
  source_type?: string;
  source_ref?: string;
  expires_at?: string;
  clear_expiry?: boolean;
}
