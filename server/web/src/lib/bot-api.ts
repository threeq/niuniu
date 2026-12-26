import { api, apiFetch, ApiError } from '@/lib/api';
import type {
  Bot,
  BotAsset,
  BotAutomation,
  BotAutomationDraftPromotion,
  BotAutomationRun,
  BotChatBinding,
  BotChatBindingInput,
  BotConnector,
  BotConnectorKind,
  BotSkillTestResult,
  BotSkillValidationResult,
  BotAutomationTriggerResponse,
  CreateBotAutomationInput,
  BotAssetDiffResponse,
  BotAssetEvalCase,
  BotAssetKind,
  BotAssetModifyResponse,
  BotAssetVersion,
  BotAuditEvent,
  BotEmergencyRollbackInput,
  BotEmergencyRollbackResult,
  BotEvaluation,
  BotKillSwitchResponse,
  BotSafetyActionResponse,
  BotSafetyState,
  BotSecurityAudit,
  BotSecurityAuditParams,
  BotStats,
  BotStatsParams,
  BotStopAllAutomationsResponse,
  BotMemory,
  BotMemoryListParams,
  BotMemoryScope,
  BotMemoryUpkeepResult,
  BotMemoryVersion,
  BotMemoryVersionDiff,
  UpdateBotMemoryInput,
  BotMemoryWriteResponse,
  BotMemoryHubParams,
  BotMemoryOverview,
  BotSessionMemory,
  BotSessionResetResult,
  BotAgentNativeMemory,
  BotLocalMemory,
  BotProjectMemoryContext,
  DeleteBotAgentMemoryResult,
  BotMainOpenResponse,
  BotMainResetResponse,
  BotProject,
  BotRun,
  BotTask,
  CreateBotInput,
  CreateBotTaskInput,
  UpdateBotAutomationInput,
  UpdateBotInput,
  UpdateBotTaskInput,
} from '@/types/bot';

export const botApi = {
  list: () => api.get<Bot[]>('/bots'),
  get: (botId: number | string) => api.get<Bot>(`/bots/${botId}`),
  create: (input: CreateBotInput) => api.post<Bot>('/bots', input),
  update: (botId: number | string, input: UpdateBotInput) =>
    api.patch<Bot>(`/bots/${botId}`, input),
  remove: (botId: number | string) => api.delete<void>(`/bots/${botId}`),

  openMain: (botId: number | string) =>
    api.post<BotMainOpenResponse>(`/bots/${botId}/main/open`, {}),
  resetMain: (botId: number | string) =>
    api.post<BotMainResetResponse>(`/bots/${botId}/main/reset`, {}),

  listProjects: (botId: number | string) =>
    api.get<BotProject[]>(`/bots/${botId}/projects`),
  addProject: (botId: number | string, projectId: number, isDefault = false) =>
    api.post<BotProject>(`/bots/${botId}/projects`, {
      project_id: projectId,
      is_default: isDefault,
    }),
  removeProject: (botId: number | string, projectId: number) =>
    api.delete<void>(`/bots/${botId}/projects/${projectId}`),
  setDefaultProject: (botId: number | string, projectId: number) =>
    api.post<Bot>(`/bots/${botId}/projects/${projectId}/default`, {}),

  listTasks: (botId: number | string, includeArchived = false) =>
    api.get<BotTask[]>(`/bots/${botId}/tasks`, {
      params: includeArchived ? { include_archived: 1 } : undefined,
    }),
  getTask: (botId: number | string, taskId: number | string) =>
    api.get<BotTask>(`/bots/${botId}/tasks/${taskId}`),
  createTask: (botId: number | string, input: CreateBotTaskInput) =>
    apiFetch<BotTask>(`/bots/${botId}/tasks`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  updateTask: (botId: number | string, taskId: number | string, input: UpdateBotTaskInput) =>
    apiFetch<BotTask>(`/bots/${botId}/tasks/${taskId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  deleteTask: (botId: number | string, taskId: number | string) =>
    api.delete<void>(`/bots/${botId}/tasks/${taskId}`),
  archiveTask: (botId: number | string, taskId: number | string) =>
    api.post<BotTask>(`/bots/${botId}/tasks/${taskId}/archive`, {}),
  restoreTask: (botId: number | string, taskId: number | string) =>
    api.post<BotTask>(`/bots/${botId}/tasks/${taskId}/restore`, {}),
  startTask: (botId: number | string, taskId: number | string) =>
    api.post<{ task: BotTask; run: BotRun }>(`/bots/${botId}/tasks/${taskId}/start`, {}),

  listRuns: (botId: number | string, taskId?: number | string) =>
    api.get<BotRun[]>(`/bots/${botId}/runs`, {
      params: taskId !== undefined ? { task_id: taskId } : undefined,
    }),
};

export const botAssetApi = {
  list: (botId: number | string) => api.get<BotAsset[]>(`/bots/${botId}/assets`),
  get: (botId: number | string, assetId: number) =>
    api.get<BotAsset>(`/bots/${botId}/assets/${assetId}`),
  create: (
    botId: number | string,
    input: {
      kind: BotAssetKind;
      key?: string;
      name?: string;
      description?: string;
      content: string;
      eval_cases?: BotAssetEvalCase[];
      source_ref?: string;
    },
  ) => api.post<BotAssetModifyResponse>(`/bots/${botId}/assets`, input),
  update: (
    botId: number | string,
    assetId: number,
    input: { content: string; summary?: string; base_version?: number },
  ) => api.patch<BotAssetModifyResponse>(`/bots/${botId}/assets/${assetId}`, input),
  listVersions: (botId: number | string, assetId: number) =>
    api.get<BotAssetVersion[]>(`/bots/${botId}/assets/${assetId}/versions`),
  diff: (botId: number | string, assetId: number, from: number, to: number) =>
    api.get<BotAssetDiffResponse>(`/bots/${botId}/assets/${assetId}/diff`, {
      params: { from, to },
    }),
  rollback: (botId: number | string, assetId: number, version: number, summary?: string) =>
    api.post<BotAssetModifyResponse>(`/bots/${botId}/assets/${assetId}/rollback`, {
      version,
      summary,
    }),
  promoteAutomation: (botId: number | string, assetId: number) =>
    api.post<BotAutomationDraftPromotion>(`/bots/${botId}/assets/${assetId}/promote-automation`, {}),
  listPending: (botId: number | string) =>
    api.get<BotAssetVersion[]>(`/bots/${botId}/asset-versions/pending`),
  approve: (botId: number | string, versionId: number) =>
    api.post<BotAssetModifyResponse>(`/bots/${botId}/asset-versions/${versionId}/approve`, {}),
  reject: (botId: number | string, versionId: number, reason?: string) =>
    api.post<BotAssetVersion>(`/bots/${botId}/asset-versions/${versionId}/reject`, { reason }),
  listAudit: (botId: number | string, limit = 100) =>
    api.get<BotAuditEvent[]>(`/bots/${botId}/audit-events`, { params: { limit } }),
};

function memoryParams(params?: BotMemoryHubParams) {
  const query: Record<string, string | number | boolean | undefined> = {};
  if (params?.workspace_id !== undefined) query.workspace_id = params.workspace_id;
  if (params?.project_id !== undefined) query.project_id = params.project_id;
  if (params?.run_id !== undefined) query.run_id = params.run_id;
  if (params?.q) query.q = params.q;
  return Object.keys(query).length > 0 ? query : undefined;
}

export const botMemoryApi = {
  list: (botId: number | string, params?: BotMemoryListParams) => {
    const query: Record<string, string | number | boolean | undefined> = {};
    if (params?.scope) query.scope = params.scope;
    if (params?.scope_id !== undefined) query.scope_id = params.scope_id;
    if (params?.q) query.q = params.q;
    if (params?.include_inactive !== undefined) query.include_inactive = params.include_inactive;
    if (params?.include_deleted !== undefined) query.include_deleted = params.include_deleted;
    if (params?.include_superseded !== undefined) query.include_superseded = params.include_superseded;
    if (params?.limit !== undefined) query.limit = params.limit;
    return api.get<BotMemory[]>(`/bots/${botId}/memories`, {
      params: Object.keys(query).length > 0 ? query : undefined,
    });
  },
  create: (
    botId: number | string,
    input: {
      scope: BotMemoryScope;
      scope_id?: number;
      content: string;
      kind?: string;
      confidence?: number;
    },
  ) =>
    apiFetch<BotMemoryWriteResponse>(`/bots/${botId}/memories`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  update: (botId: number | string, memoryId: number, input: UpdateBotMemoryInput) =>
    apiFetch<BotMemory>(`/bots/${botId}/memories/${memoryId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  remove: (botId: number | string, memoryId: number, confirm = false) =>
    api.delete<void>(`/bots/${botId}/memories/${memoryId}${confirm ? '?confirm=1' : ''}`),
  restore: (botId: number | string, memoryId: number) =>
    api.post<BotMemory>(`/bots/${botId}/memories/${memoryId}/restore`, {}),
  runUpkeep: (botId: number | string) =>
    api.post<BotMemoryUpkeepResult>(`/bots/${botId}/memory-upkeep/run`, {}),
  listVersions: (botId: number | string) =>
    api.get<BotMemoryVersion[]>(`/bots/${botId}/memory-versions`),
  getVersion: (botId: number | string, versionId: number) =>
    api.get<BotMemoryVersion>(`/bots/${botId}/memory-versions/${versionId}`),
  diffVersion: (botId: number | string, versionId: number) =>
    api.get<BotMemoryVersionDiff>(`/bots/${botId}/memory-versions/${versionId}/diff`),
  undoVersion: (botId: number | string, versionId: number) =>
    api.post<BotMemoryUpkeepResult>(`/bots/${botId}/memory-versions/${versionId}/undo`, {}),

  // Layered memory center (issue #20).
  overview: (botId: number | string, params?: BotMemoryHubParams) =>
    api.get<BotMemoryOverview>(`/bots/${botId}/memory/overview`, {
      params: memoryParams(params),
    }),
  session: (botId: number | string, workspaceId?: number) =>
    api.get<BotSessionMemory>(`/bots/${botId}/memory/session`, {
      params: workspaceId !== undefined ? { workspace_id: workspaceId } : undefined,
    }),
  resetSession: (
    botId: number | string,
    input: { workspace_id?: number; targets: string[]; confirm: boolean },
  ) =>
    apiFetch<BotSessionResetResult>(`/bots/${botId}/memory/session/reset`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  agentNative: (botId: number | string, params?: BotMemoryHubParams) =>
    api.get<BotAgentNativeMemory>(`/bots/${botId}/memory/agent-native`, {
      params: memoryParams(params),
    }),
  deleteAgentNative: (
    botId: number | string,
    input: { workspace_id?: number; layer: 'user' | 'project'; id: string; confirm: boolean },
  ) =>
    apiFetch<DeleteBotAgentMemoryResult>(`/bots/${botId}/memory/agent-native/delete`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  local: (botId: number | string, params?: BotMemoryHubParams) =>
    api.get<BotLocalMemory>(`/bots/${botId}/memory/local`, {
      params: memoryParams(params),
    }),
  projectContext: (botId: number | string, params?: { project_id?: number; workspace_id?: number }) => {
    const query: Record<string, string | number | boolean | undefined> = {};
    if (params?.project_id !== undefined) query.project_id = params.project_id;
    if (params?.workspace_id !== undefined) query.workspace_id = params.workspace_id;
    return api.get<BotProjectMemoryContext>(`/bots/${botId}/memory/project`, {
      params: Object.keys(query).length > 0 ? query : undefined,
    });
  },
};

export const botAutomationApi = {
  list: (botId: number | string) => api.get<BotAutomation[]>(`/bots/${botId}/automations`),
  get: (botId: number | string, automationId: number | string) =>
    api.get<BotAutomation>(`/bots/${botId}/automations/${automationId}`),
  create: (botId: number | string, input: CreateBotAutomationInput) =>
    apiFetch<BotAutomation>(`/bots/${botId}/automations`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  update: (botId: number | string, automationId: number | string, input: UpdateBotAutomationInput) =>
    apiFetch<BotAutomation>(`/bots/${botId}/automations/${automationId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  remove: (botId: number | string, automationId: number | string) =>
    api.delete<void>(`/bots/${botId}/automations/${automationId}`),
  enable: (botId: number | string, automationId: number | string) =>
    api.post<BotAutomation>(`/bots/${botId}/automations/${automationId}/enable`, {}),
  disable: (botId: number | string, automationId: number | string) =>
    api.post<BotAutomation>(`/bots/${botId}/automations/${automationId}/disable`, {}),
  trigger: (botId: number | string, automationId: number | string, input?: Record<string, unknown>) =>
    apiFetch<BotAutomationTriggerResponse>(`/bots/${botId}/automations/${automationId}/trigger`, {
      method: 'POST',
      body: JSON.stringify(input ?? {}),
      suppressError: true,
    }),
  listRuns: (botId: number | string, automationId: number | string) =>
    api.get<BotAutomationRun[]>(`/bots/${botId}/automations/${automationId}/runs`),
  getRun: (botId: number | string, automationId: number | string, runId: number | string) =>
    api.get<BotAutomationRun>(`/bots/${botId}/automations/${automationId}/runs/${runId}`),
};


// The Bot-first binding contract lives at /api/bots/:id/im/bindings; older
// servers only expose /api/bots/:id/bindings. Detect once per session and stick
// with whichever route answers, so neither deployment needs a rebuild.
let botBindingRouteStyle: 'im' | 'legacy' | null = null;

function isMissingRouteError(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 404 || err.status === 405);
}

function normalizeBotChatBinding(raw: Partial<BotChatBinding> & {
  allowlist?: unknown;
  enabled?: boolean;
  status?: string;
  trigger_mode?: string;
  reply_policy?: string;
}): BotChatBinding {
  const allowlist = Array.isArray(raw.allowlist)
    ? raw.allowlist.filter((v): v is string => typeof v === 'string')
    : [];
  const rawStatus = raw.status;
  const status = (
    rawStatus === 'pending' || rawStatus === 'disabled' || rawStatus === 'active'
      ? rawStatus
      : raw.enabled === false
        ? 'disabled'
        : 'active'
  ) as BotChatBinding['status'];
  const enabled = raw.enabled ?? status === 'active';
  const rawPurpose = raw.purpose ?? 'main';
  const purpose = (
    rawPurpose === 'main' || rawPurpose === 'task' || rawPurpose === 'observe' || rawPurpose === 'notify'
      ? rawPurpose
      : 'main'
  ) as BotChatBinding['purpose'];
  const triggerMode = (
    raw.trigger_mode === 'mention' || raw.trigger_mode === 'always' || raw.trigger_mode === 'observe'
      ? raw.trigger_mode
      : 'mention'
  ) as NonNullable<BotChatBinding['trigger_mode']>;
  const replyPolicy = (
    raw.reply_policy === 'final_only' ||
    raw.reply_policy === 'progress_and_final' ||
    raw.reply_policy === 'none'
      ? raw.reply_policy
      : 'final_only'
  ) as NonNullable<BotChatBinding['reply_policy']>;
  return {
    id: Number(raw.id ?? 0),
    bot_id: Number(raw.bot_id ?? 0),
    channel_id: Number(raw.channel_id ?? 0),
    external_chat_id: raw.external_chat_id ?? '',
    external_thread_id: raw.external_thread_id ?? '',
    external_chat_name: raw.external_chat_name ?? raw.external_chat_id ?? '',
    external_chat_type: raw.external_chat_type ?? '',
    purpose,
    trigger_mode: triggerMode,
    reply_policy: replyPolicy,
    status,
    last_message_at: raw.last_message_at ?? null,
    default_project_id: raw.default_project_id ?? null,
    allowlist,
    enabled,
    created_at: raw.created_at ?? '',
    updated_at: raw.updated_at ?? '',
  };
}

function serializeBotChatBindingInput(input: Partial<BotChatBindingInput>): Record<string, unknown> {
  const { allowlist, ...rest } = input;
  const out: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(rest)) {
    if (value !== undefined) out[key] = value;
  }
  if (allowlist !== undefined) out.allowlist = allowlist;
  // Send both legacy `enabled` and new `status` so either server persists the
  // toggle; both decode the extra field as a no-op.
  if (out.status === undefined && typeof out.enabled === 'boolean') {
    out.status = out.enabled ? 'active' : 'disabled';
  }
  if (out.enabled === undefined && typeof out.status === 'string') {
    out.enabled = out.status === 'active';
  }
  return out;
}

async function botBindingRequest<T>(
  botId: number | string,
  init: RequestInit & { method: string },
  suffix = '',
): Promise<T> {
  const urlFor = (style: 'im' | 'legacy') =>
    `/bots/${botId}/${style === 'im' ? 'im/' : ''}bindings${suffix}`;
  const attempt = (style: 'im' | 'legacy') =>
    apiFetch<T>(urlFor(style), { ...init, suppressError: true });

  if (botBindingRouteStyle) {
    try {
      return await attempt(botBindingRouteStyle);
    } catch (err) {
      if (botBindingRouteStyle !== 'im' || !isMissingRouteError(err)) throw err;
      botBindingRouteStyle = 'legacy';
      return attempt('legacy');
    }
  }
  try {
    const result = await attempt('im');
    botBindingRouteStyle = 'im';
    return result;
  } catch (err) {
    if (!isMissingRouteError(err)) throw err;
    botBindingRouteStyle = 'legacy';
    return attempt('legacy');
  }
}

export const botBindingApi = {
  list: async (botId: number | string): Promise<BotChatBinding[]> => {
    const raw = await botBindingRequest<
      BotChatBinding[] | { items?: BotChatBinding[] }
    >(botId, { method: 'GET' });
    const items = Array.isArray(raw) ? raw : (raw?.items ?? []);
    return items.map((item) => normalizeBotChatBinding(item));
  },
  create: async (botId: number | string, input: BotChatBindingInput): Promise<BotChatBinding> => {
    const raw = await botBindingRequest<BotChatBinding>(botId, {
      method: 'POST',
      body: JSON.stringify(serializeBotChatBindingInput(input)),
    });
    return normalizeBotChatBinding(raw);
  },
  update: async (
    botId: number | string,
    bindingId: number,
    input: Partial<BotChatBindingInput>,
  ): Promise<BotChatBinding> => {
    const raw = await botBindingRequest<BotChatBinding>(botId, {
      method: 'PATCH',
      body: JSON.stringify(serializeBotChatBindingInput(input)),
    }, `/${bindingId}`);
    return normalizeBotChatBinding(raw);
  },
  remove: (botId: number | string, bindingId: number): Promise<void> =>
    botBindingRequest<void>(botId, { method: 'DELETE' }, `/${bindingId}`),
};

export const botConnectorApi = {
  list: (botId: number | string) => api.get<BotConnector[]>(`/bots/${botId}/connectors`),
  create: (
    botId: number | string,
    input: {
      kind: BotConnectorKind;
      key?: string;
      name?: string;
      description?: string;
      target_ref: string;
      credential_ref?: string;
      allowed_operations: string[];
      approval_mode?: string;
      enabled?: boolean;
    },
  ) =>
    apiFetch<BotConnector>(`/bots/${botId}/connectors`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  update: (botId: number | string, connectorId: number, input: Partial<BotConnector>) =>
    apiFetch<BotConnector>(`/bots/${botId}/connectors/${connectorId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  remove: (botId: number | string, connectorId: number) =>
    api.delete<void>(`/bots/${botId}/connectors/${connectorId}`),
  enable: (botId: number | string, connectorId: number) =>
    api.post<BotConnector>(`/bots/${botId}/connectors/${connectorId}/enable`, {}),
  disable: (botId: number | string, connectorId: number) =>
    api.post<BotConnector>(`/bots/${botId}/connectors/${connectorId}/disable`, {}),
  call: (
    botId: number | string,
    input: {
      connector: string;
      operation: string;
      input?: Record<string, unknown>;
      source_type?: string;
    },
  ) =>
    apiFetch<{ status: string; decision: { allowed: boolean; approval_request_id?: number } }>(
      `/bots/${botId}/connector-call`,
      { method: 'POST', body: JSON.stringify(input), suppressError: true },
    ),
};

export const botSkillApi = {
  list: (botId: number | string, params?: { scope?: string; project_id?: number; status?: string }) =>
    api.get<BotAsset[]>(`/bots/${botId}/skills`, {
      params: Object.keys(params ?? {}).length > 0 ? params : undefined,
    }),
  create: (
    botId: number | string,
    input: {
      key?: string;
      name?: string;
      description?: string;
      content: string;
      scope?: string;
      project_id?: number | null;
      eval_cases?: BotAssetEvalCase[];
      enabled?: boolean;
    },
  ) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/skills`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  update: (
    botId: number | string,
    skillId: number,
    input: { content: string; summary?: string; base_version?: number },
  ) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/skills/${skillId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  validate: (botId: number | string, skillId: number, content?: string) =>
    apiFetch<BotSkillValidationResult>(`/bots/${botId}/skills/${skillId}/validate`, {
      method: 'POST',
      body: JSON.stringify(content != null ? { content } : {}),
      suppressError: true,
    }),
  test: (botId: number | string, skillId: number, input?: Record<string, unknown>) =>
    apiFetch<BotSkillTestResult>(`/bots/${botId}/skills/${skillId}/test`, {
      method: 'POST',
      body: JSON.stringify({ input }),
      suppressError: true,
    }),
  enable: (botId: number | string, skillId: number) =>
    api.post<BotAsset>(`/bots/${botId}/skills/${skillId}/enable`, {}),
  disable: (botId: number | string, skillId: number) =>
    api.post<BotAsset>(`/bots/${botId}/skills/${skillId}/disable`, {}),
  listVersions: (botId: number | string, skillId: number) =>
    api.get<BotAssetVersion[]>(`/bots/${botId}/skills/${skillId}/versions`),
  rollback: (botId: number | string, skillId: number, version: number) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/skills/${skillId}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ version }),
      suppressError: true,
    }),
};

export const botObservabilityApi = {
  stats: (botId: number | string, params?: BotStatsParams) => {
    const query: Record<string, string | number | undefined> = {};
    if (params?.project_id !== undefined) query.project_id = params.project_id;
    if (params?.since) query.since = params.since;
    if (params?.until) query.until = params.until;
    return api.get<BotStats>(`/bots/${botId}/stats`, {
      params: Object.keys(query).length > 0 ? query : undefined,
    });
  },
  evaluation: (botId: number | string, windowDays = 7) =>
    api.get<BotEvaluation>(`/bots/${botId}/evaluation`, {
      params: { window_days: windowDays },
    }),
  securityAudit: (botId: number | string, params?: BotSecurityAuditParams) => {
    const query: Record<string, string | number | undefined> = {};
    if (params?.category) query.category = params.category;
    if (params?.outcome) query.outcome = params.outcome;
    if (params?.event_type) query.event_type = params.event_type;
    if (params?.source_type) query.source_type = params.source_type;
    if (params?.since) query.since = params.since;
    if (params?.until) query.until = params.until;
    if (params?.limit !== undefined) query.limit = params.limit;
    return api.get<BotSecurityAudit>(`/bots/${botId}/security-audit`, {
      params: Object.keys(query).length > 0 ? query : undefined,
    });
  },
};

export const botSafetyApi = {
  state: (botId: number | string) => api.get<BotSafetyState>(`/bots/${botId}/safety`),
  setKillSwitch: (botId: number | string, enabled: boolean, reason?: string) =>
    api.post<BotKillSwitchResponse>(`/bots/${botId}/kill-switch`, { enabled, reason }),
  pause: (botId: number | string, reason?: string) =>
    api.post<BotSafetyActionResponse>(`/bots/${botId}/pause`, { reason }),
  resume: (botId: number | string, reason?: string) =>
    api.post<BotSafetyActionResponse>(`/bots/${botId}/resume`, { reason }),
  stopAllAutomations: (botId: number | string, reason?: string) =>
    api.post<BotStopAllAutomationsResponse>(`/bots/${botId}/automations/stop-all`, { reason }),
  emergencyRollback: (botId: number | string, input?: BotEmergencyRollbackInput) =>
    api.post<BotEmergencyRollbackResult>(`/bots/${botId}/emergency-rollback`, input ?? {}),
};
