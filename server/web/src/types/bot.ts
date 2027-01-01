import type { Session, SessionKind, SessionStatus, SessionProgressSummary } from './api';

export type BotStatus = 'active' | 'paused' | 'archived';

export type BotEnvProviderMode = 'inherit' | 'provider' | 'group' | 'none';

export interface BotSettings {
  template?: string;
  cli_type?: string;
  model?: string;
  env_provider_mode?: BotEnvProviderMode | string;
  env_provider_id?: number | null;
  env_provider_group?: string;
  permission_mode?: string;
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
  main_session_id: number | null;
  main_session_status?: SessionStatus | null;
  agent_status?: string | null;
  status: BotStatus;
  settings: BotSettings;
  /** Execution node for the Bot main conversation and default tasks. Empty / 'local' = local. */
  node_id?: string | number | null;
  node_name?: string | null;
  node_status?: string | null;
  node_removed?: boolean;
  node_kind?: string | null;
  node?: {
    id?: number | string;
    name?: string;
    status?: string;
    online?: boolean;
    removed?: boolean;
    last_seen?: string;
  } | null;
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

export interface BotTaskContract {
  goal?: string;
  context_refs?: unknown;
  constraints?: string[];
  acceptance?: string[];
  artifacts?: string[];
  parent_session_id?: number | null;
}

export type TaskSceneSelectionSource = 'default' | 'explicit' | 'rule' | 'llm' | string;

export interface TaskSceneSelectionItem {
  scene_id: number;
  slug?: string;
  name?: string;
  source: TaskSceneSelectionSource;
  reason?: string;
  confidence?: number;
  attached?: boolean;
  attach_error?: string;
}

export interface TaskSceneCandidate {
  scene_id: number;
  slug?: string;
  name?: string;
  description?: string;
  tags?: string[];
  score?: number;
  reason?: string;
}

/** Response of POST /api/bots/:id/tasks/scene-selection/preview and metadata.scene_selection. */
export interface TaskSceneSelection {
  mode: string;
  items: TaskSceneSelectionItem[];
  fallback_used?: boolean;
  fallback_reason?: string;
  summary?: string;
  candidates?: TaskSceneCandidate[];
}

export interface TaskSceneSelectionPreviewInput {
  title: string;
  description?: string;
  task_type?: SessionKind;
  project_id?: number;
  scene_ids?: number[];
  auto_scene_selection?: boolean;
}

function asFiniteNumber(value: unknown): number | undefined {
  if (typeof value === 'number' && Number.isFinite(value)) return value;
  if (typeof value === 'string' && value.trim() !== '' && Number.isFinite(Number(value))) {
    return Number(value);
  }
  return undefined;
}

/** Safely parse metadata.scene_selection; returns null for legacy/malformed tasks. */
export function parseTaskSceneSelection(raw: unknown): TaskSceneSelection | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const obj = raw as Record<string, unknown>;
  const rawItems = Array.isArray(obj.items) ? obj.items : [];
  const items: TaskSceneSelectionItem[] = [];
  for (const entry of rawItems) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) continue;
    const item = entry as Record<string, unknown>;
    const sceneId = asFiniteNumber(item.scene_id);
    if (sceneId === undefined || sceneId <= 0) continue;
    const source = typeof item.source === 'string' && item.source.trim() ? item.source.trim() : 'default';
    const confidence = asFiniteNumber(item.confidence);
    const out: TaskSceneSelectionItem = {
      scene_id: sceneId,
      source,
      ...(typeof item.slug === 'string' && item.slug ? { slug: item.slug } : {}),
      ...(typeof item.name === 'string' && item.name ? { name: item.name } : {}),
      ...(typeof item.reason === 'string' && item.reason ? { reason: item.reason } : {}),
      ...(confidence !== undefined ? { confidence } : {}),
      ...(typeof item.attached === 'boolean' ? { attached: item.attached } : {}),
      ...(typeof item.attach_error === 'string' && item.attach_error
        ? { attach_error: item.attach_error }
        : {}),
    };
    items.push(out);
  }
  const mode = typeof obj.mode === 'string' && obj.mode.trim() ? obj.mode.trim() : 'auto';
  return {
    mode,
    items,
    ...(typeof obj.fallback_used === 'boolean' ? { fallback_used: obj.fallback_used } : {}),
    ...(typeof obj.fallback_reason === 'string' && obj.fallback_reason
      ? { fallback_reason: obj.fallback_reason }
      : {}),
    ...(typeof obj.summary === 'string' && obj.summary ? { summary: obj.summary } : {}),
  };
}

export interface BotTaskMetadata {
  description?: string;
  instructions?: string;
  suggested_commands?: string[];
  task_contract?: BotTaskContract;
  task_result?: Record<string, unknown>;
  scene_selection?: TaskSceneSelection;
  [key: string]: unknown;
}

export type BotTaskMessageKind =
  | 'instruction'
  | 'progress'
  | 'question'
  | 'answer'
  | 'result'
  | 'status';

export type BotTaskMessageSenderRole = 'main' | 'session' | 'task' | 'system';

export interface BotTaskMessage {
  id: number;
  bot_id: number;
  owner_type: string;
  owner_id: number;
  session_id: number;
  run_id: number | null;
  kind: BotTaskMessageKind;
  sender_role: BotTaskMessageSenderRole;
  content: string;
  payload: Record<string, unknown>;
  message_id?: string | null;
  thread_id?: string | null;
  parent_message_id?: string | null;
  idempotency_key?: string;
  delivered_at?: string | null;
  read_at?: string | null;
  created_at: string;
}

export interface SessionDependencyView {
  id?: number;
  session_id: number;
  depends_on_session_id: number;
  on_failure: 'block' | 'continue' | string;
  status?: SessionStatus | string;
  title?: string;
}

export type SessionPlanProgress = SessionProgressSummary;

export interface SessionPlanNode {
  session_id: number;
  id: number;
  title: string;
  task_type: SessionKind;
  status: SessionStatus;
  auto_start: boolean;
  parent_session_id?: number | null;
  depends_on: SessionDependencyView[];
  depends_on_session_ids: number[];
  dependents: number[];
  dependencies_satisfied: boolean;
  ready: boolean;
  blocked: boolean;
  blocked_reason?: string;
  waiting_on?: number[];
  blocked_by?: number[];
  result?: unknown;
  latest_progress?: SessionPlanProgress | null;
  bot_run_id?: number | null;
  last_activity_at: string;
}

export interface SessionPlanStatus {
  bot_id: number;
  focus_session_id?: number | null;
  tasks: SessionPlanNode[];
  edges: SessionDependencyView[];
  ready_session_ids: number[];
  blocked_session_ids: number[];
  running_session_ids: number[];
  status_counts: Record<string, number>;
}

export interface SendBotTaskMessageInput {
  kind?: 'instruction' | 'answer';
  text: string;
  payload?: Record<string, unknown>;
  idempotency_key?: string;
}

export interface BotRun {
  id: number;
  bot_id: number;
  session_id: number | null;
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

export interface BotSessionStartResponse {
  session: Session;
  run: BotRun;
}

export interface BotSessionStopResponse {
  session: Session;
  stopped: boolean;
  cancelled_runs: number;
}

/** Response of GET /api/bots/:id/main (canonical session). */
export interface BotMainResponse {
  bot: Bot;
  session: Session;
  main_session_id: number;
}

/** Response of POST /api/bots/:id/main/open (enriched sidebar session shape). */
export interface BotMainOpenResponse {
  bot: Bot;
  workspace: Session;
  main_session_id: number;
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
  owner?: { type: 'user' | 'org'; id: number };
  node_id?: string | number | null;
}

export interface UpdateBotInput {
  name?: string;
  description?: string;
  avatar?: string;
  status?: BotStatus;
  settings?: BotSettings;
  default_project_id?: number | null;
  node_id?: string | number | null;
}

export interface CreateBotTaskInput {
  task_type?: SessionKind;
  kind?: SessionKind;
  title: string;
  project_id?: number;
  sandbox?: boolean;
  metadata?: BotTaskMetadata;
  goal_condition?: string;
  goal?: string;
  parent_session_id?: number | null;
  depends_on?: number[];
  auto_start?: boolean;
  scene_ids?: number[];
  auto_scene_selection?: boolean;
}

export interface UpdateBotTaskInput {
  title?: string;
  project_id?: number;
  status?: SessionStatus;
  metadata?: BotTaskMetadata;
}

export function parseBotSettings(raw: unknown): BotSettings {
  if (raw && typeof raw === 'object') return raw as BotSettings;
  return {};
}

/**
 * Resolve the form's provider binding value ('inherit' | 'none' | 'g:<group>' |
 * 'p:<id>') from Bot settings. Legacy settings without env_provider_mode infer
 * provider/group from populated fields, otherwise inherit.
 */
export function botProviderBindingFromSettings(settings: BotSettings): string {
  const rawMode =
    typeof settings.env_provider_mode === 'string'
      ? settings.env_provider_mode.trim().toLowerCase()
      : '';
  const groupName =
    typeof settings.env_provider_group === 'string' ? settings.env_provider_group.trim() : '';
  const providerId =
    typeof settings.env_provider_id === 'number' && settings.env_provider_id > 0
      ? settings.env_provider_id
      : 0;
  if (rawMode) {
    if (rawMode === 'none') return 'none';
    if (rawMode === 'group') return groupName ? `g:${groupName}` : 'inherit';
    if (rawMode === 'provider') return providerId > 0 ? `p:${providerId}` : 'inherit';
    return 'inherit';
  }
  return groupName ? `g:${groupName}` : providerId > 0 ? `p:${providerId}` : 'inherit';
}

/** Persisted settings fields for a form provider binding value. */
export function botProviderBindingFields(value: string): {
  env_provider_mode: BotEnvProviderMode;
  env_provider_id: number | null;
  env_provider_group: string;
} {
  if (value.startsWith('g:')) {
    return { env_provider_mode: 'group', env_provider_id: null, env_provider_group: value.slice(2) };
  }
  if (value.startsWith('p:')) {
    return {
      env_provider_mode: 'provider',
      env_provider_id: Number(value.slice(2)),
      env_provider_group: '',
    };
  }
  if (value === 'none') {
    return { env_provider_mode: 'none', env_provider_id: null, env_provider_group: '' };
  }
  return { env_provider_mode: 'inherit', env_provider_id: null, env_provider_group: '' };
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
  lease_skipped?: boolean;
  active: number;
  llm_used?: boolean;
  fallback?: boolean;
  llm_summary?: string;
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
  session_id?: number;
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
  task_type?: SessionKind;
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

export interface GlobalBotAutomation extends BotAutomation {
  bot_name: string;
  bot_status: BotStatus;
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
  session_id: number | null;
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
  session?: Session;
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

export type BotChatBindingPurpose = 'main' | 'task' | 'observe' | 'notify';
export type BotChatBindingTriggerMode = 'mention' | 'always' | 'observe';
export type BotChatBindingReplyPolicy = 'final_only' | 'progress_and_final' | 'none';
export type BotChatBindingStatus = 'pending' | 'active' | 'disabled';

export interface BotChatBinding {
  id: number;
  bot_id: number;
  channel_id: number;
  external_chat_id: string;
  external_thread_id: string;
  external_chat_name?: string;
  external_chat_type?: string;
  purpose: BotChatBindingPurpose;
  trigger_mode?: BotChatBindingTriggerMode;
  reply_policy?: BotChatBindingReplyPolicy;
  status?: BotChatBindingStatus;
  last_message_at?: string | null;
  default_project_id: number | null;
  allowlist: string[];
  owner_actor_id?: string;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface BotChatBindingInput {
  channel_id: number;
  external_chat_id?: string;
  external_thread_id?: string;
  external_chat_name?: string;
  external_chat_type?: string;
  purpose?: BotChatBindingPurpose;
  trigger_mode?: BotChatBindingTriggerMode;
  reply_policy?: BotChatBindingReplyPolicy;
  default_project_id?: number | null;
  allowlist?: string[];
  owner_actor_id?: string;
  enabled?: boolean;
  status?: BotChatBindingStatus;
}

export interface BotKnownActor {
  actor_ext_id: string;
  actor_name?: string;
  last_seen_at?: string | null;
  sources: string[];
  is_owner: boolean;
  allowed: boolean;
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
  session_id: number | null;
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
  session_id?: number | null;
  counts: BotMemoryCounts;
}

export interface BotMemoryWorkspaceInfo {
  id: number;
  name: string;
  is_main: boolean;
  session_id?: number | null;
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
  session_id?: number;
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
  session_id?: number;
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
  session_id: number;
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
  session_id?: number;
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
  session_id?: number;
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


export type BotGroupStatus = 'active' | 'archived';

export interface BotGroup {
  id: number;
  owner_type: string;
  owner_id: number;
  name: string;
  description: string;
  status: BotGroupStatus;
  settings: Record<string, unknown>;
  created_by: number | null;
  member_count: number;
  created_at: string;
  updated_at: string;
}

export interface BotGroupMember {
  id: number;
  group_id: number;
  bot_id: number;
  bot_name: string;
  bot_avatar: string;
  bot_status: BotStatus;
  owner_type: string;
  owner_id: number;
  role: 'member' | 'moderator';
  enabled: boolean;
  joined_at: string;
  created_at: string;
}

export interface BotGroupMessage {
  id: number;
  group_id: number;
  sender_type: 'bot' | 'user' | 'system';
  sender_bot_id: number | null;
  sender_bot_name: string;
  sender_user_id: number | null;
  to_bot_id: number | null;
  to_bot_name: string;
  kind: 'message' | 'delegate';
  parent_message_id: number | null;
  content: string;
  metadata: Record<string, unknown>;
  created_at: string;
}

export interface CreateBotGroupInput {
  name: string;
  description?: string;
  settings?: Record<string, unknown>;
  owner?: { type: string; id: number };
}

export interface UpdateBotGroupInput {
  name?: string;
  description?: string;
  status?: BotGroupStatus;
  settings?: Record<string, unknown>;
}

export interface SendBotGroupMessageInput {
  content: string;
  to_bot_id?: number;
  mentions?: number[];
}

export interface BotGroupMessageDelivery {
  bot_id: number;
  bot_name?: string;
  status: 'delivered' | 'skipped' | 'failed';
  reason?: string;
  session_id?: number;
  error?: string;
  retry_count?: number;
  last_retry_at?: string;
  at?: string;
}

export interface BotGroupMessageSendResult extends BotGroupMessage {
  broadcast: boolean;
  to_bot_ids: number[];
  deliveries: BotGroupMessageDelivery[];
}

export interface BotGroupRetryDeliveryResult {
  message_id: number;
  group_id: number;
  deliveries: BotGroupMessageDelivery[];
  retried: BotGroupMessageDelivery[];
  skipped_bot_ids?: number[];
}
