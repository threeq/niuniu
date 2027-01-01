import { api, apiFetch, ApiError } from '@/lib/api';
import type {
  Bot,
  BotAsset,
  BotAutomation,
  BotAutomationDraftPromotion,
  BotAutomationRun,
  BotChatBinding,
  BotGroup,
  BotGroupMember,
  BotGroupMessage,
  BotGroupMessageSendResult,
  BotGroupRetryDeliveryResult,
  CreateBotGroupInput,
  SendBotGroupMessageInput,
  UpdateBotGroupInput,
  BotChatBindingInput,
  BotKnownActor,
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
  BotMainResetResponse,
  BotProject,
  BotRun,
  BotTaskMessage,
  TaskSceneSelection,
  TaskSceneSelectionPreviewInput,
  SessionPlanStatus,
  BotSessionStartResponse,
  BotSessionStopResponse,
  BotMainResponse,
  SessionDependencyView,
  CreateBotInput,
  SendBotTaskMessageInput,
  CreateBotTaskInput,
  UpdateBotAutomationInput,
  UpdateBotInput,
  UpdateBotTaskInput,
} from '@/types/bot';
import type { OwnerRef } from '@/types/org';
import type { Session } from '@/types/api';
import { parseTaskSceneSelection } from '@/types/bot';
import { normalizeSession, normalizeSessions } from './session';

/** Owner scope accepted by Bot APIs: "org:12", {type,id}, or omitted. */
export type BotOwner = string | Pick<OwnerRef, 'type' | 'id'> | null | undefined;

export function botOwnerKey(owner: BotOwner): string | undefined {
  if (!owner) return undefined;
  if (typeof owner === 'string') {
    const trimmed = owner.trim();
    return trimmed.length > 0 ? trimmed : undefined;
  }
  if (!owner.type || !Number.isFinite(owner.id) || owner.id <= 0) return undefined;
  return `${owner.type}:${owner.id}`;
}

// Bots returned by list/create/get/update are cached by id so subresource
// calls made through hooks that only know the bot id can still attach the
// right ?owner= scope. The backend independently resolves the owner from the
// bot id when the param is absent, so a cache miss is safe.
const botOwnerCache = new Map<string, string>();

export function rememberBotOwner(
  bot: Pick<Bot, 'id' | 'owner_type' | 'owner_id'> | null | undefined,
): void {
  if (!bot || !bot.owner_type || bot.owner_id == null) return;
  botOwnerCache.set(String(bot.id), `${bot.owner_type}:${bot.owner_id}`);
}

export function rememberBotOwners(bots: readonly Bot[] | null | undefined): void {
  if (!bots) return;
  for (const bot of bots) rememberBotOwner(bot);
}

export function getBotOwnerKey(botId: number | string, owner?: BotOwner): string | undefined {
  return botOwnerKey(owner) ?? botOwnerCache.get(String(botId));
}

export function clearBotOwnerCache(): void {
  botOwnerCache.clear();
}

function ownerParams(
  botId: number | string,
  owner?: BotOwner,
): Record<string, string> | undefined {
  const key = getBotOwnerKey(botId, owner);
  return key ? { owner: key } : undefined;
}

function mergeParams(
  params: Record<string, string | number | boolean | undefined> | undefined,
  botId: number | string,
  owner?: BotOwner,
): Record<string, string | number | boolean | undefined> | undefined {
  const key = getBotOwnerKey(botId, owner);
  if (!key) return params;
  return { ...(params ?? {}), owner: key };
}

function ownerQs(botId: number | string, owner?: BotOwner): string {
  const key = getBotOwnerKey(botId, owner);
  return key ? `?owner=${encodeURIComponent(key)}` : '';
}

export const botApi = {
  list: async (owner?: BotOwner, options?: { scope?: 'all'; status?: string }) => {
    const params: Record<string, string | undefined> = {};
    const key = botOwnerKey(owner);
    if (key) params.owner = key;
    if (options?.scope) params.scope = options.scope;
    if (options?.status) params.status = options.status;
    const bots = await api.get<Bot[]>('/bots', {
      params: Object.keys(params).length > 0 ? params : undefined,
    });
    rememberBotOwners(bots);
    return bots;
  },
  get: async (botId: number | string, owner?: BotOwner) => {
    const bot = await api.get<Bot>(`/bots/${botId}`, { params: ownerParams(botId, owner) });
    rememberBotOwner(bot);
    return bot;
  },
  create: async (input: CreateBotInput, owner?: BotOwner) => {
    const ownerRef =
      typeof owner === 'object' && owner && owner.type && owner.id > 0
        ? { type: owner.type, id: owner.id }
        : undefined;
    const payload = ownerRef && !input.owner ? { ...input, owner: ownerRef } : input;
    const bot = await api.post<Bot>('/bots', payload);
    rememberBotOwner(bot);
    return bot;
  },
  update: async (botId: number | string, input: UpdateBotInput, owner?: BotOwner) => {
    const bot = await api.patch<Bot>(`/bots/${botId}${ownerQs(botId, owner)}`, input);
    rememberBotOwner(bot);
    return bot;
  },
  remove: (botId: number | string, owner?: BotOwner) =>
    api.delete<void>(`/bots/${botId}${ownerQs(botId, owner)}`),

  // Canonical main-conversation entry: GET /api/bots/:id/main resolves (and
  // lazily provisions) the Bot's kind=main session.
  getMain: async (botId: number | string, owner?: BotOwner): Promise<BotMainResponse> => {
    const res = await api.get<{ bot: Bot; session: unknown; main_session_id: number }>(
      `/bots/${botId}/main`,
      { params: ownerParams(botId, owner) },
    );
    rememberBotOwner(res.bot);
    return { ...res, session: normalizeSession(res.session) };
  },
  openMain: async (botId: number | string, owner?: BotOwner) => {
    const res = await api.get<{ bot: Bot; session: unknown; main_session_id: number }>(
      `/bots/${botId}/main`,
      { params: ownerParams(botId, owner) },
    );
    rememberBotOwner(res.bot);
    return { bot: res.bot, workspace: normalizeSession(res.session), main_session_id: res.main_session_id };
  },
  resetMain: async (botId: number | string, owner?: BotOwner) => {
    const res = await api.post<Omit<BotMainResetResponse, 'workspace'> & { workspace: unknown }>(
      `/bots/${botId}/main/reset${ownerQs(botId, owner)}`,
      {},
    );
    rememberBotOwner(res.bot);
    return { ...res, workspace: normalizeSession(res.workspace) };
  },

  listProjects: (botId: number | string, owner?: BotOwner) =>
    api.get<BotProject[]>(`/bots/${botId}/projects`, { params: ownerParams(botId, owner) }),
  addProject: (botId: number | string, projectId: number, isDefault = false, owner?: BotOwner) =>
    api.post<BotProject>(`/bots/${botId}/projects${ownerQs(botId, owner)}`, {
      project_id: projectId,
      is_default: isDefault,
    }),
  removeProject: (botId: number | string, projectId: number, owner?: BotOwner) =>
    api.delete<void>(`/bots/${botId}/projects/${projectId}${ownerQs(botId, owner)}`),
  setDefaultProject: (botId: number | string, projectId: number, owner?: BotOwner) =>
    api.post<Bot>(`/bots/${botId}/projects/${projectId}/default${ownerQs(botId, owner)}`, {}),

  // Bot sessions (kind=agent|terminal, kind=main excluded). Unified Session API.
  listTasks: async (
    botId: number | string,
    includeArchived = false,
    owner?: BotOwner,
    opts?: { kind?: string; status?: string },
  ): Promise<Session[]> => {
    const params = mergeParams(
      {
        ...(includeArchived ? { include_archived: 1 } : {}),
        ...(opts?.kind ? { kind: opts.kind } : {}),
        ...(opts?.status ? { status: opts.status } : {}),
      },
      botId,
      owner,
    );
    const res = await api.get<unknown[]>(`/bots/${botId}/sessions`, { params });
    return normalizeSessions(res);
  },
  getTask: async (botId: number | string, taskId: number | string, owner?: BotOwner): Promise<Session> => {
    const res = await api.get<unknown>(`/bots/${botId}/sessions/${taskId}`, {
      params: ownerParams(botId, owner),
    });
    return normalizeSession(res);
  },
  createTask: async (botId: number | string, input: CreateBotTaskInput, owner?: BotOwner): Promise<Session> => {
    const payload = {
      ...input,
      task_type: input.task_type ?? input.kind,
    };
    const res = await apiFetch<unknown>(`/bots/${botId}/sessions`, {
      method: 'POST',
      body: JSON.stringify(payload),
      suppressError: true,
      params: ownerParams(botId, owner),
    });
    return normalizeSession(res);
  },
  previewTaskSceneSelection: async (
    botId: number | string,
    input: TaskSceneSelectionPreviewInput,
    owner?: BotOwner,
  ): Promise<TaskSceneSelection> => {
    const res = await apiFetch<unknown>(`/bots/${botId}/tasks/scene-selection/preview`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    });
    return parseTaskSceneSelection(res) ?? { mode: 'auto', items: [] };
  },
  updateTask: async (
    botId: number | string,
    taskId: number | string,
    input: UpdateBotTaskInput,
    owner?: BotOwner,
  ): Promise<Session> => {
    const res = await apiFetch<unknown>(`/bots/${botId}/sessions/${taskId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    });
    return normalizeSession(res);
  },
  deleteTask: (botId: number | string, taskId: number | string, owner?: BotOwner) =>
    api.delete<void>(`/bots/${botId}/sessions/${taskId}${ownerQs(botId, owner)}`),
  archiveTask: async (botId: number | string, taskId: number | string, owner?: BotOwner): Promise<Session> => {
    const res = await api.post<unknown>(`/bots/${botId}/sessions/${taskId}/archive${ownerQs(botId, owner)}`, {});
    return normalizeSession(res);
  },
  restoreTask: async (botId: number | string, taskId: number | string, owner?: BotOwner): Promise<Session> => {
    const res = await api.post<unknown>(`/bots/${botId}/sessions/${taskId}/restore${ownerQs(botId, owner)}`, {});
    return normalizeSession(res);
  },
  startTask: async (
    botId: number | string,
    taskId: number | string,
    owner?: BotOwner,
  ): Promise<BotSessionStartResponse> => {
    const res = await api.post<{ task?: unknown; session?: unknown; run: BotRun }>(
      `/bots/${botId}/sessions/${taskId}/start${ownerQs(botId, owner)}`,
      {},
    );
    return { session: normalizeSession(res.session ?? res.task), run: res.run };
  },
  stopTask: async (
    botId: number | string,
    taskId: number | string,
    owner?: BotOwner,
  ): Promise<BotSessionStopResponse> => {
    const res = await api.post<{ task?: unknown; session?: unknown; stopped: boolean; cancelled_runs: number }>(
      `/bots/${botId}/sessions/${taskId}/stop${ownerQs(botId, owner)}`,
      {},
    );
    return { session: normalizeSession(res.session ?? res.task), stopped: res.stopped, cancelled_runs: res.cancelled_runs };
  },
  retryTask: async (
    botId: number | string,
    taskId: number | string,
    owner?: BotOwner,
  ): Promise<BotSessionStartResponse> => {
    const res = await api.post<{ task?: unknown; session?: unknown; run?: BotRun }>(
      `/bots/${botId}/sessions/${taskId}/retry${ownerQs(botId, owner)}`,
      {},
    );
    return { session: normalizeSession(res.session ?? res.task), run: res.run as BotRun };
  },
  cancelSubtree: (botId: number | string, taskId: number | string, owner?: BotOwner) =>
    api.post<{ cancelled_session_ids?: number[]; cancelled?: number[] }>(
      `/bots/${botId}/sessions/${taskId}/cancel-subtree${ownerQs(botId, owner)}`,
      {},
    ),
  updateDependencies: async (
    botId: number | string,
    taskId: number | string,
    body: { depends_on?: number[]; on_failure?: string },
    owner?: BotOwner,
  ): Promise<{ session: Session; depends_on: SessionDependencyView[] }> => {
    const res = await api.post<{ session?: unknown; task?: unknown; depends_on: SessionDependencyView[] }>(
      `/bots/${botId}/sessions/${taskId}/dependencies${ownerQs(botId, owner)}`,
      body,
    );
    return { session: normalizeSession(res.session ?? res.task), depends_on: res.depends_on ?? [] };
  },
  getTaskPlan: (
    botId: number | string,
    sessionId?: number | string,
    owner?: BotOwner,
  ) =>
    api.get<SessionPlanStatus>(`/bots/${botId}/plan`, {
      params: mergeParams(
        sessionId !== undefined && sessionId !== '' ? { session_id: sessionId } : undefined,
        botId,
        owner,
      ),
    }),
  listTaskMessages: (
    botId: number | string,
    sessionId: number | string,
    sinceId?: number,
    owner?: BotOwner,
  ) =>
    api.get<BotTaskMessage[]>(`/bots/${botId}/sessions/${sessionId}/messages`, {
      params: mergeParams(sinceId ? { since_id: sinceId } : undefined, botId, owner),
    }),
  sendTaskMessage: (
    botId: number | string,
    sessionId: number | string,
    input: SendBotTaskMessageInput,
    owner?: BotOwner,
  ) =>
    apiFetch<BotTaskMessage>(`/bots/${botId}/sessions/${sessionId}/messages`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  listTaskRuns: (botId: number | string, sessionId: number | string, owner?: BotOwner) =>
    api.get<BotRun[]>(`/bots/${botId}/sessions/${sessionId}/runs`, {
      params: ownerParams(botId, owner),
    }),
  listRuns: (botId: number | string, sessionId?: number | string, owner?: BotOwner) =>
    api.get<BotRun[]>(`/bots/${botId}/runs`, {
      params: mergeParams(
        sessionId !== undefined ? { session_id: sessionId } : undefined,
        botId,
        owner,
      ),
    }),
};

export const botAssetApi = {
  list: (botId: number | string, owner?: BotOwner) =>
    api.get<BotAsset[]>(`/bots/${botId}/assets`, { params: ownerParams(botId, owner) }),
  get: (botId: number | string, assetId: number, owner?: BotOwner) =>
    api.get<BotAsset>(`/bots/${botId}/assets/${assetId}`, { params: ownerParams(botId, owner) }),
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
    owner?: BotOwner,
  ) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/assets`, {
      method: 'POST',
      body: JSON.stringify(input),
      params: ownerParams(botId, owner),
    }),
  update: (
    botId: number | string,
    assetId: number,
    input: { content: string; summary?: string; base_version?: number },
    owner?: BotOwner,
  ) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/assets/${assetId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      params: ownerParams(botId, owner),
    }),
  listVersions: (botId: number | string, assetId: number, owner?: BotOwner) =>
    api.get<BotAssetVersion[]>(`/bots/${botId}/assets/${assetId}/versions`, {
      params: ownerParams(botId, owner),
    }),
  diff: (botId: number | string, assetId: number, from: number, to: number, owner?: BotOwner) =>
    api.get<BotAssetDiffResponse>(`/bots/${botId}/assets/${assetId}/diff`, {
      params: mergeParams({ from, to }, botId, owner),
    }),
  rollback: (
    botId: number | string,
    assetId: number,
    version: number,
    summary?: string,
    owner?: BotOwner,
  ) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/assets/${assetId}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ version, summary }),
      params: ownerParams(botId, owner),
    }),
  promoteAutomation: (botId: number | string, assetId: number, owner?: BotOwner) =>
    api.post<BotAutomationDraftPromotion>(
      `/bots/${botId}/assets/${assetId}/promote-automation${ownerQs(botId, owner)}`,
      {},
    ),
  listPending: (botId: number | string, owner?: BotOwner) =>
    api.get<BotAssetVersion[]>(`/bots/${botId}/asset-versions/pending`, {
      params: ownerParams(botId, owner),
    }),
  approve: (botId: number | string, versionId: number, owner?: BotOwner) =>
    api.post<BotAssetModifyResponse>(
      `/bots/${botId}/asset-versions/${versionId}/approve${ownerQs(botId, owner)}`,
      {},
    ),
  reject: (botId: number | string, versionId: number, reason?: string, owner?: BotOwner) =>
    api.post<BotAssetVersion>(`/bots/${botId}/asset-versions/${versionId}/reject${ownerQs(botId, owner)}`, {
      reason,
    }),
  listAudit: (botId: number | string, limit = 100, owner?: BotOwner) =>
    api.get<BotAuditEvent[]>(`/bots/${botId}/audit-events`, {
      params: mergeParams({ limit }, botId, owner),
    }),
};

function memoryParams(
  params?: BotMemoryHubParams,
  botId?: number | string,
  owner?: BotOwner,
) {
  const query: Record<string, string | number | boolean | undefined> = {};
  if (params?.session_id !== undefined) query.session_id = params.session_id;
  if (params?.project_id !== undefined) query.project_id = params.project_id;
  if (params?.run_id !== undefined) query.run_id = params.run_id;
  if (params?.q) query.q = params.q;
  if (botId !== undefined) {
    const key = getBotOwnerKey(botId, owner);
    if (key) query.owner = key;
  }
  return Object.keys(query).length > 0 ? query : undefined;
}

export const botMemoryApi = {
  list: (botId: number | string, params?: BotMemoryListParams, owner?: BotOwner) => {
    const query: Record<string, string | number | boolean | undefined> = {};
    if (params?.scope) query.scope = params.scope;
    if (params?.scope_id !== undefined) query.scope_id = params.scope_id;
    if (params?.q) query.q = params.q;
    if (params?.include_inactive !== undefined) query.include_inactive = params.include_inactive;
    if (params?.include_deleted !== undefined) query.include_deleted = params.include_deleted;
    if (params?.include_superseded !== undefined) query.include_superseded = params.include_superseded;
    if (params?.limit !== undefined) query.limit = params.limit;
    const key = getBotOwnerKey(botId, owner);
    if (key) query.owner = key;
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
    owner?: BotOwner,
  ) =>
    apiFetch<BotMemoryWriteResponse>(`/bots/${botId}/memories`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  update: (botId: number | string, memoryId: number, input: UpdateBotMemoryInput, owner?: BotOwner) =>
    apiFetch<BotMemory>(`/bots/${botId}/memories/${memoryId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  remove: (botId: number | string, memoryId: number, confirm = false, owner?: BotOwner) => {
    const query = new URLSearchParams();
    if (confirm) query.set('confirm', '1');
    const key = getBotOwnerKey(botId, owner);
    if (key) query.set('owner', key);
    const qs = query.toString();
    return api.delete<void>(
      `/bots/${botId}/memories/${memoryId}${qs ? `?${qs}` : ''}`,
    );
  },
  restore: (botId: number | string, memoryId: number, owner?: BotOwner) =>
    api.post<BotMemory>(
      `/bots/${botId}/memories/${memoryId}/restore${ownerQs(botId, owner)}`,
      {},
    ),
  runUpkeep: (botId: number | string, owner?: BotOwner) =>
    api.post<BotMemoryUpkeepResult>(
      `/bots/${botId}/memory-upkeep/run${ownerQs(botId, owner)}`,
      {},
    ),
  listVersions: (botId: number | string, owner?: BotOwner) =>
    api.get<BotMemoryVersion[]>(`/bots/${botId}/memory-versions`, {
      params: ownerParams(botId, owner),
    }),
  getVersion: (botId: number | string, versionId: number, owner?: BotOwner) =>
    api.get<BotMemoryVersion>(`/bots/${botId}/memory-versions/${versionId}`, {
      params: ownerParams(botId, owner),
    }),
  diffVersion: (botId: number | string, versionId: number, owner?: BotOwner) =>
    api.get<BotMemoryVersionDiff>(`/bots/${botId}/memory-versions/${versionId}/diff`, {
      params: ownerParams(botId, owner),
    }),
  undoVersion: (botId: number | string, versionId: number, owner?: BotOwner) =>
    api.post<BotMemoryUpkeepResult>(
      `/bots/${botId}/memory-versions/${versionId}/undo${ownerQs(botId, owner)}`,
      {},
    ),

  // Layered memory center (issue #20).
  overview: (botId: number | string, params?: BotMemoryHubParams, owner?: BotOwner) =>
    api.get<BotMemoryOverview>(`/bots/${botId}/memory/overview`, {
      params: memoryParams(params, botId, owner),
    }),
  session: (botId: number | string, workspaceId?: number, owner?: BotOwner) =>
    api.get<BotSessionMemory>(`/bots/${botId}/memory/session`, {
      params: mergeParams(
        workspaceId !== undefined ? { session_id: workspaceId } : undefined,
        botId,
        owner,
      ),
    }),
  resetSession: (
    botId: number | string,
    input: { session_id?: number; targets: string[]; confirm: boolean },
    owner?: BotOwner,
  ) =>
    apiFetch<BotSessionResetResult>(`/bots/${botId}/memory/session/reset`, {
      method: 'POST',
      body: JSON.stringify({
        session_id: input.session_id,
        targets: input.targets,
        confirm: input.confirm,
      }),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  agentNative: (botId: number | string, params?: BotMemoryHubParams, owner?: BotOwner) =>
    api.get<BotAgentNativeMemory>(`/bots/${botId}/memory/agent-native`, {
      params: memoryParams(params, botId, owner),
    }),
  deleteAgentNative: (
    botId: number | string,
    input: { session_id?: number; layer: 'user' | 'project'; id: string; confirm: boolean },
    owner?: BotOwner,
  ) =>
    apiFetch<DeleteBotAgentMemoryResult>(`/bots/${botId}/memory/agent-native/delete`, {
      method: 'POST',
      body: JSON.stringify({
        session_id: input.session_id,
        layer: input.layer,
        id: input.id,
        confirm: input.confirm,
      }),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  local: (botId: number | string, params?: BotMemoryHubParams, owner?: BotOwner) =>
    api.get<BotLocalMemory>(`/bots/${botId}/memory/local`, {
      params: memoryParams(params, botId, owner),
    }),
  projectContext: (
    botId: number | string,
    params?: { project_id?: number; session_id?: number },
    owner?: BotOwner,
  ) => {
    const query: Record<string, string | number | boolean | undefined> = {};
    if (params?.project_id !== undefined) query.project_id = params.project_id;
    if (params?.session_id !== undefined) query.session_id = params.session_id;
    const key = getBotOwnerKey(botId, owner);
    if (key) query.owner = key;
    return api.get<BotProjectMemoryContext>(`/bots/${botId}/memory/project`, {
      params: Object.keys(query).length > 0 ? query : undefined,
    });
  },
};

export const botAutomationApi = {
  list: (botId: number | string, owner?: BotOwner) =>
    api.get<BotAutomation[]>(`/bots/${botId}/automations`, { params: ownerParams(botId, owner) }),
  get: (botId: number | string, automationId: number | string, owner?: BotOwner) =>
    api.get<BotAutomation>(`/bots/${botId}/automations/${automationId}`, {
      params: ownerParams(botId, owner),
    }),
  create: (botId: number | string, input: CreateBotAutomationInput, owner?: BotOwner) =>
    apiFetch<BotAutomation>(`/bots/${botId}/automations`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  update: (
    botId: number | string,
    automationId: number | string,
    input: UpdateBotAutomationInput,
    owner?: BotOwner,
  ) =>
    apiFetch<BotAutomation>(`/bots/${botId}/automations/${automationId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  remove: (botId: number | string, automationId: number | string, owner?: BotOwner) =>
    api.delete<void>(`/bots/${botId}/automations/${automationId}${ownerQs(botId, owner)}`),
  enable: (botId: number | string, automationId: number | string, owner?: BotOwner) =>
    api.post<BotAutomation>(
      `/bots/${botId}/automations/${automationId}/enable${ownerQs(botId, owner)}`,
      {},
    ),
  disable: (botId: number | string, automationId: number | string, owner?: BotOwner) =>
    api.post<BotAutomation>(
      `/bots/${botId}/automations/${automationId}/disable${ownerQs(botId, owner)}`,
      {},
    ),
  trigger: (
    botId: number | string,
    automationId: number | string,
    input?: Record<string, unknown>,
    owner?: BotOwner,
  ) =>
    apiFetch<BotAutomationTriggerResponse>(`/bots/${botId}/automations/${automationId}/trigger`, {
      method: 'POST',
      body: JSON.stringify(input ?? {}),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  listRuns: (botId: number | string, automationId: number | string, owner?: BotOwner) =>
    api.get<BotAutomationRun[]>(`/bots/${botId}/automations/${automationId}/runs`, {
      params: ownerParams(botId, owner),
    }),
  getRun: (
    botId: number | string,
    automationId: number | string,
    runId: number | string,
    owner?: BotOwner,
  ) =>
    api.get<BotAutomationRun>(`/bots/${botId}/automations/${automationId}/runs/${runId}`, {
      params: ownerParams(botId, owner),
    }),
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
    owner_actor_id: raw.owner_actor_id ?? '',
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
  owner?: BotOwner,
): Promise<T> {
  const urlFor = (style: 'im' | 'legacy') =>
    `/bots/${botId}/${style === 'im' ? 'im/' : ''}bindings${suffix}`;
  const params = ownerParams(botId, owner);
  const attempt = (style: 'im' | 'legacy') =>
    apiFetch<T>(urlFor(style), { ...init, params, suppressError: true });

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

function normalizeBotKnownActor(raw: Partial<BotKnownActor>): BotKnownActor {
  return {
    actor_ext_id: raw.actor_ext_id ?? '',
    actor_name: raw.actor_name ?? '',
    last_seen_at: raw.last_seen_at ?? null,
    sources: Array.isArray(raw.sources)
      ? raw.sources.filter((v): v is string => typeof v === 'string')
      : [],
    is_owner: Boolean(raw.is_owner),
    allowed: Boolean(raw.allowed),
  };
}

function normalizeBotKnownActorsPayload(
  raw: BotKnownActor[] | { items?: BotKnownActor[] } | null | undefined,
): BotKnownActor[] {
  const items = Array.isArray(raw) ? raw : (raw?.items ?? []);
  return items.map((item) => normalizeBotKnownActor(item));
}

export const botBindingApi = {
  list: async (botId: number | string, owner?: BotOwner): Promise<BotChatBinding[]> => {
    const raw = await botBindingRequest<
      BotChatBinding[] | { items?: BotChatBinding[] }
    >(botId, { method: 'GET' }, '', owner);
    const items = Array.isArray(raw) ? raw : (raw?.items ?? []);
    return items.map((item) => normalizeBotChatBinding(item));
  },
  create: async (
    botId: number | string,
    input: BotChatBindingInput,
    owner?: BotOwner,
  ): Promise<BotChatBinding> => {
    const raw = await botBindingRequest<BotChatBinding>(
      botId,
      { method: 'POST', body: JSON.stringify(serializeBotChatBindingInput(input)) },
      '',
      owner,
    );
    return normalizeBotChatBinding(raw);
  },
  update: async (
    botId: number | string,
    bindingId: number,
    input: Partial<BotChatBindingInput>,
    owner?: BotOwner,
  ): Promise<BotChatBinding> => {
    const raw = await botBindingRequest<BotChatBinding>(
      botId,
      { method: 'PATCH', body: JSON.stringify(serializeBotChatBindingInput(input)) },
      `/${bindingId}`,
      owner,
    );
    return normalizeBotChatBinding(raw);
  },
  remove: (botId: number | string, bindingId: number, owner?: BotOwner): Promise<void> =>
    botBindingRequest<void>(botId, { method: 'DELETE' }, `/${bindingId}`, owner),
  knownActors: async (
    botId: number | string,
    bindingId: number,
    owner?: BotOwner,
  ): Promise<BotKnownActor[]> => {
    const raw = await botBindingRequest<BotKnownActor[] | { items?: BotKnownActor[] }>(
      botId,
      { method: 'GET' },
      `/${bindingId}/known-actors`,
      owner,
    );
    return normalizeBotKnownActorsPayload(raw);
  },
  knownChannelActors: async (
    botId: number | string,
    filter: { channelId: number; chatExtId?: string; threadExtId?: string },
    owner?: BotOwner,
  ): Promise<BotKnownActor[]> => {
    const params = mergeParams(
      {
        channel_id: filter.channelId,
        chat_ext_id: filter.chatExtId || undefined,
        thread_ext_id: filter.threadExtId || undefined,
      },
      botId,
      owner,
    );
    const raw = await apiFetch<BotKnownActor[] | { items?: BotKnownActor[] }>(
      `/bots/${botId}/im/known-actors`,
      { method: 'GET', params, suppressError: true },
    );
    return normalizeBotKnownActorsPayload(raw);
  },
};

export const botConnectorApi = {
  list: (botId: number | string, owner?: BotOwner) =>
    api.get<BotConnector[]>(`/bots/${botId}/connectors`, { params: ownerParams(botId, owner) }),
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
    owner?: BotOwner,
  ) =>
    apiFetch<BotConnector>(`/bots/${botId}/connectors`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  update: (botId: number | string, connectorId: number, input: Partial<BotConnector>, owner?: BotOwner) =>
    apiFetch<BotConnector>(`/bots/${botId}/connectors/${connectorId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  remove: (botId: number | string, connectorId: number, owner?: BotOwner) =>
    api.delete<void>(`/bots/${botId}/connectors/${connectorId}${ownerQs(botId, owner)}`),
  enable: (botId: number | string, connectorId: number, owner?: BotOwner) =>
    api.post<BotConnector>(
      `/bots/${botId}/connectors/${connectorId}/enable${ownerQs(botId, owner)}`,
      {},
    ),
  disable: (botId: number | string, connectorId: number, owner?: BotOwner) =>
    api.post<BotConnector>(
      `/bots/${botId}/connectors/${connectorId}/disable${ownerQs(botId, owner)}`,
      {},
    ),
  call: (
    botId: number | string,
    input: {
      connector: string;
      operation: string;
      input?: Record<string, unknown>;
      source_type?: string;
    },
    owner?: BotOwner,
  ) =>
    apiFetch<{ status: string; decision: { allowed: boolean; approval_request_id?: number } }>(
      `/bots/${botId}/connector-call`,
      {
        method: 'POST',
        body: JSON.stringify(input),
        suppressError: true,
        params: ownerParams(botId, owner),
      },
    ),
};

export const botSkillApi = {
  list: (
    botId: number | string,
    params?: { scope?: string; project_id?: number; status?: string },
    owner?: BotOwner,
  ) =>
    api.get<BotAsset[]>(`/bots/${botId}/skills`, {
      params: mergeParams(
        Object.keys(params ?? {}).length > 0 ? params : undefined,
        botId,
        owner,
      ),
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
    owner?: BotOwner,
  ) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/skills`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  update: (
    botId: number | string,
    skillId: number,
    input: { content: string; summary?: string; base_version?: number },
    owner?: BotOwner,
  ) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/skills/${skillId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  validate: (botId: number | string, skillId: number, content?: string, owner?: BotOwner) =>
    apiFetch<BotSkillValidationResult>(`/bots/${botId}/skills/${skillId}/validate`, {
      method: 'POST',
      body: JSON.stringify(content != null ? { content } : {}),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  test: (
    botId: number | string,
    skillId: number,
    input?: Record<string, unknown>,
    owner?: BotOwner,
  ) =>
    apiFetch<BotSkillTestResult>(`/bots/${botId}/skills/${skillId}/test`, {
      method: 'POST',
      body: JSON.stringify({ input }),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
  enable: (botId: number | string, skillId: number, owner?: BotOwner) =>
    api.post<BotAsset>(`/bots/${botId}/skills/${skillId}/enable${ownerQs(botId, owner)}`, {}),
  disable: (botId: number | string, skillId: number, owner?: BotOwner) =>
    api.post<BotAsset>(`/bots/${botId}/skills/${skillId}/disable${ownerQs(botId, owner)}`, {}),
  listVersions: (botId: number | string, skillId: number, owner?: BotOwner) =>
    api.get<BotAssetVersion[]>(`/bots/${botId}/skills/${skillId}/versions`, {
      params: ownerParams(botId, owner),
    }),
  rollback: (botId: number | string, skillId: number, version: number, owner?: BotOwner) =>
    apiFetch<BotAssetModifyResponse>(`/bots/${botId}/skills/${skillId}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ version }),
      suppressError: true,
      params: ownerParams(botId, owner),
    }),
};

export const botObservabilityApi = {
  stats: (botId: number | string, params?: BotStatsParams, owner?: BotOwner) => {
    const query: Record<string, string | number | undefined> = {};
    if (params?.project_id !== undefined) query.project_id = params.project_id;
    if (params?.since) query.since = params.since;
    if (params?.until) query.until = params.until;
    return api.get<BotStats>(`/bots/${botId}/stats`, {
      params: mergeParams(
        Object.keys(query).length > 0 ? query : undefined,
        botId,
        owner,
      ),
    });
  },
  evaluation: (botId: number | string, windowDays = 7, owner?: BotOwner) =>
    api.get<BotEvaluation>(`/bots/${botId}/evaluation`, {
      params: mergeParams({ window_days: windowDays }, botId, owner),
    }),
  securityAudit: (botId: number | string, params?: BotSecurityAuditParams, owner?: BotOwner) => {
    const query: Record<string, string | number | undefined> = {};
    if (params?.category) query.category = params.category;
    if (params?.outcome) query.outcome = params.outcome;
    if (params?.event_type) query.event_type = params.event_type;
    if (params?.source_type) query.source_type = params.source_type;
    if (params?.since) query.since = params.since;
    if (params?.until) query.until = params.until;
    if (params?.limit !== undefined) query.limit = params.limit;
    return api.get<BotSecurityAudit>(`/bots/${botId}/security-audit`, {
      params: mergeParams(
        Object.keys(query).length > 0 ? query : undefined,
        botId,
        owner,
      ),
    });
  },
};

export const botSafetyApi = {
  state: (botId: number | string, owner?: BotOwner) =>
    api.get<BotSafetyState>(`/bots/${botId}/safety`, { params: ownerParams(botId, owner) }),
  setKillSwitch: (botId: number | string, enabled: boolean, reason?: string, owner?: BotOwner) =>
    api.post<BotKillSwitchResponse>(`/bots/${botId}/kill-switch${ownerQs(botId, owner)}`, {
      enabled,
      reason,
    }),
  pause: (botId: number | string, reason?: string, owner?: BotOwner) =>
    api.post<BotSafetyActionResponse>(`/bots/${botId}/pause${ownerQs(botId, owner)}`, { reason }),
  resume: (botId: number | string, reason?: string, owner?: BotOwner) =>
    api.post<BotSafetyActionResponse>(`/bots/${botId}/resume${ownerQs(botId, owner)}`, { reason }),
  stopAllAutomations: (botId: number | string, reason?: string, owner?: BotOwner) =>
    api.post<BotStopAllAutomationsResponse>(
      `/bots/${botId}/automations/stop-all${ownerQs(botId, owner)}`,
      { reason },
    ),
  emergencyRollback: (botId: number | string, input?: BotEmergencyRollbackInput, owner?: BotOwner) =>
    api.post<BotEmergencyRollbackResult>(
      `/bots/${botId}/emergency-rollback${ownerQs(botId, owner)}`,
      input ?? {},
    ),
};

function groupOwnerQs(owner?: string): string {
  return owner ? `?owner=${encodeURIComponent(owner)}` : '';
}

export const botGroupApi = {
  list: (options?: { scope?: 'all'; status?: string; owner?: string }) => {
    const params: Record<string, string | undefined> = {};
    if (options?.scope) params.scope = options.scope;
    if (options?.status) params.status = options.status;
    if (options?.owner) params.owner = options.owner;
    return api.get<BotGroup[]>('/bot-groups', {
      params: Object.keys(params).length > 0 ? params : undefined,
    });
  },
  get: (groupId: number | string, owner?: string) =>
    api.get<BotGroup>(`/bot-groups/${groupId}${groupOwnerQs(owner)}`),
  listForBot: (botId: number | string, owner?: string) =>
    api.get<BotGroup[]>(`/bots/${botId}/groups${groupOwnerQs(owner)}`),
  create: (input: CreateBotGroupInput) => api.post<BotGroup>('/bot-groups', input),
  update: (groupId: number | string, input: UpdateBotGroupInput, owner?: string) =>
    api.patch<BotGroup>(`/bot-groups/${groupId}${groupOwnerQs(owner)}`, input),
  remove: (groupId: number | string, owner?: string) =>
    api.delete<void>(`/bot-groups/${groupId}${groupOwnerQs(owner)}`),
  listMembers: (groupId: number | string, owner?: string) =>
    api.get<BotGroupMember[]>(`/bot-groups/${groupId}/members`, {
      params: owner ? { owner } : undefined,
    }),
  addMember: (groupId: number | string, botId: number, owner?: string, role: 'member' | 'moderator' = 'member') =>
    api.post<BotGroupMember>(`/bot-groups/${groupId}/members${groupOwnerQs(owner)}`, {
      bot_id: botId,
      role,
    }),
  removeMember: (groupId: number | string, botId: number, owner?: string) =>
    api.delete<void>(`/bot-groups/${groupId}/members/${botId}${groupOwnerQs(owner)}`),
  listMessages: (
    groupId: number | string,
    owner?: string,
    options?: { limit?: number; before_id?: number },
  ) => {
    const params: Record<string, string | number | undefined> = {};
    if (owner) params.owner = owner;
    if (options?.limit !== undefined) params.limit = options.limit;
    if (options?.before_id !== undefined) params.before_id = options.before_id;
    return api.get<BotGroupMessage[]>(`/bot-groups/${groupId}/messages`, {
      params: Object.keys(params).length > 0 ? params : undefined,
    });
  },
  sendMessage: (groupId: number | string, input: SendBotGroupMessageInput, owner?: string) =>
    api.post<BotGroupMessageSendResult>(
      `/bot-groups/${groupId}/messages${groupOwnerQs(owner)}`,
      input,
    ),
  retryDelivery: (
    groupId: number | string,
    messageId: number | string,
    targetBotId?: number,
    owner?: string,
  ) =>
    api.post<BotGroupRetryDeliveryResult>(
      `/bot-groups/${groupId}/messages/${messageId}/retry${groupOwnerQs(owner)}`,
      targetBotId ? { target_bot_id: targetBotId } : {},
    ),
};
