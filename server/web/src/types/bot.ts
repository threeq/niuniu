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
  soul?: string;
  language?: string;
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
  created_at: string;
  updated_at: string;
}

export interface BotTaskMetadata {
  description?: string;
  instructions?: string;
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
  scanned: number;
  expired: number;
  merged: number;
  restored: number;
  active: number;
  summary: string;
  version?: BotMemoryVersion;
  audit_event?: BotAuditEvent;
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
