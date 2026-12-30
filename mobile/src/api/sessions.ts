import { api } from './client';
import type {
  AgentMessage,
  AgentMessagesResponse,
  AttachmentUploadResponse,
  Bot,
  BotGroup,
  BotGroupMember,
  BotGroupMessage,
  BotMainResponse,
  BotProject,
  ProjectSessionGroup,
  ProjectSessionsResponse,
  Session,
  SessionAgentTask,
  SessionEvent,
  SessionKind,
  SessionQueueItem,
  SessionRun,
  SessionStatus,
} from './types';

export const SESSION_KINDS: readonly SessionKind[] = ['main', 'agent', 'terminal'];

export const SESSION_STATUSES: readonly SessionStatus[] = [
  'queued',
  'running',
  'needs_review',
  'waiting_human',
  'attention',
  'blocked',
  'done',
  'failed',
  'cancelled',
  'archived',
];

type Raw = Record<string, unknown>;

function asRecord(value: unknown): Raw | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? (value as Raw)
    : null;
}

function str(value: unknown, fallback = ''): string {
  return typeof value === 'string' ? value : fallback;
}

function num(value: unknown, fallback = 0): number {
  if (typeof value === 'number' && Number.isFinite(value)) return value;
  if (typeof value === 'string' && value.trim() !== '' && Number.isFinite(Number(value))) {
    return Number(value);
  }
  return fallback;
}

function nullableNum(value: unknown): number | null {
  if (value === null || value === undefined || value === '') return null;
  const n = num(value, Number.NaN);
  return Number.isFinite(n) ? n : null;
}

/**
 * Normalizes a Session payload from any unified Session endpoint into the
 * single mobile `Session` shape. The backend returns two compatible shapes:
 * canonical SessionResponse (numeric `id`) and the enriched sidebar
 * WorkspaceResponse (string `id` + numeric `session_id`). Bot task endpoints
 * carry `task_type` for kind.
 */
export function normalizeSession(input: unknown): Session {
  const raw = asRecord(input) ?? {};
  const sessionId = num(raw.session_id ?? raw.id);
  const id = str(raw.id) || String(sessionId);
  const runtime = asRecord(raw.runtime) ?? {};
  const title = str(raw.title) || str(raw.name);
  const name = str(raw.name) || str(raw.title);
  const kindRaw = str(raw.kind) || str(raw.task_type) || 'agent';
  const kind: SessionKind = (SESSION_KINDS as readonly string[]).includes(kindRaw)
    ? (kindRaw as SessionKind)
    : 'agent';
  const statusRaw = str(raw.status) || 'queued';
  const status = (SESSION_STATUSES as readonly string[]).includes(statusRaw)
    ? (statusRaw as SessionStatus)
    : (statusRaw as SessionStatus);
  const metadata = asRecord(raw.metadata);
  const contract = raw.contract ?? metadata?.task_contract;
  const result = asRecord(raw.result) ?? asRecord(metadata?.task_result);
  return {
    ...(raw as Partial<Session>),
    id,
    session_id: sessionId,
    kind,
    title,
    name,
    project_id: nullableNum(raw.project_id),
    project_name: (raw.project_name as string | null | undefined) ?? null,
    bot_id: nullableNum(raw.bot_id),
    bot_name: (raw.bot_name as string | null | undefined) ?? null,
    parent_session_id: nullableNum(raw.parent_session_id ?? raw.parent_task_id),
    status,
    status_reason: str(raw.status_reason),
    source: str(raw.source, 'user'),
    source_ref: str(raw.source_ref),
    goal_condition: str(raw.goal_condition),
    contract: contract ?? undefined,
    metadata: metadata ?? null,
    workspace_owned: num(raw.workspace_owned),
    auto_start: num(raw.auto_start),
    path: str(raw.path),
    cli_type: str(raw.cli_type, 'claude'),
    runtime: {
      agent_status: str(runtime.agent_status) || str(raw.agent_status),
      agent_session_id: str(runtime.agent_session_id),
      runtime_status: str(runtime.runtime_status),
    },
    agent_status: str(raw.agent_status) || str(runtime.agent_status),
    is_studio: num(raw.is_studio),
    is_archived: raw.status === 'archived' || raw.is_archived === 1 ? 1 : num(raw.is_archived),
    archived_at: (raw.archived_at as string | null | undefined) ?? null,
    changes_count: num(raw.changes_count),
    ahead_count: num(raw.ahead_count),
    result: result ?? raw.result,
    created_at: str(raw.created_at),
    updated_at: str(raw.updated_at),
    last_activity_at: raw.last_activity_at ? str(raw.last_activity_at) : undefined,
  } as Session;
}

export function normalizeSessions(input: unknown): Session[] {
  return Array.isArray(input) ? input.map(normalizeSession) : [];
}

export function isSessionArchived(session: Pick<Session, 'status' | 'is_archived'>): boolean {
  return session.status === 'archived' || session.is_archived === 1;
}

export function isTerminalSessionStatus(status: SessionStatus | string): boolean {
  return status === 'done' || status === 'failed' || status === 'cancelled';
}

function normalizeMessage(raw: Raw): AgentMessage {
  return {
    ...(raw as unknown as AgentMessage),
    sessionId: num(raw.sessionId ?? raw.session_id ?? raw.workspaceId),
  };
}

function normalizeGroup(raw: Raw): ProjectSessionGroup {
  return {
    bot_id: nullableNum(raw.bot_id),
    bot_name: (raw.bot_name as string | null | undefined) ?? null,
    sessions: normalizeSessions(raw.sessions),
  };
}

function normalizeRun(raw: Raw): SessionRun {
  return {
    ...(raw as unknown as SessionRun),
    session_id: nullableNum(raw.session_id ?? raw.task_id),
  };
}

export interface CreateSessionRequest {
  title: string;
  project_id?: number;
  bot_id?: number;
  kind?: SessionKind;
  goal_condition?: string;
  repo_ids?: Array<{ repo_id: number; branch: string }>;
  no_repo?: boolean;
  auto_start?: boolean;
}

export interface ListMessagesOptions {
  limit?: number;
  before?: string;
  after?: string;
}

export const sessionApi = {
  list: async (): Promise<Session[]> => normalizeSessions(await api.get('/sessions')),

  get: async (id: string | number): Promise<Session> =>
    normalizeSession(await api.get(`/sessions/${id}`)),

  create: async (body: CreateSessionRequest): Promise<Session> => {
    const res = await api.post<{ session?: unknown } & Raw>('/sessions', {
      title: body.title,
      project_id: body.project_id,
      bot_id: body.bot_id,
      kind: body.kind ?? 'agent',
      goal_condition: body.goal_condition,
      repos: body.repo_ids ?? [],
      no_repo: body.no_repo ?? false,
      auto_start: body.auto_start,
    });
    return normalizeSession(res?.session ?? res);
  },

  update: async (
    id: string | number,
    body: { title?: string; goal_condition?: string },
  ): Promise<Session> =>
    normalizeSession(await api.patch(`/sessions/${id}`, body)),

  delete: async (id: string | number, opts?: { force?: boolean }): Promise<void> => {
    await api.delete(`/sessions/${id}${opts?.force ? '?force=true' : ''}`);
  },

  archive: async (id: string | number): Promise<void> => {
    await api.post(`/sessions/${id}/archive`);
  },

  restore: async (id: string | number): Promise<Session> =>
    normalizeSession(await api.post(`/sessions/${id}/restore`)),

  start: async (id: string | number): Promise<Session> => {
    const res = await api.post<{ session?: unknown }>(`/sessions/${id}/start`);
    return normalizeSession(res?.session);
  },

  stop: async (id: string | number): Promise<Session> => {
    const res = await api.post<{ session?: unknown }>(`/sessions/${id}/stop`);
    return normalizeSession(res?.session);
  },

  retry: async (id: string | number): Promise<Session> => {
    const res = await api.post<{ session?: unknown }>(`/sessions/${id}/retry`);
    return normalizeSession(res?.session);
  },

  listEvents: async (id: string | number, opts?: { since_id?: number; limit?: number }): Promise<SessionEvent[]> => {
    const params = new URLSearchParams();
    if (opts?.since_id) params.set('since_id', String(opts.since_id));
    if (opts?.limit) params.set('limit', String(opts.limit));
    const qs = params.toString();
    const res = await api.get<{ events?: SessionEvent[] }>(`/sessions/${id}/events${qs ? `?${qs}` : ''}`);
    return res?.events ?? [];
  },

  listRuns: async (id: string | number): Promise<SessionRun[]> => {
    const res = await api.get<{ runs?: Raw[] }>(`/sessions/${id}/runs`);
    return (res?.runs ?? []).map(normalizeRun);
  },

  getGoalCondition: async (id: string | number): Promise<string> => {
    const res = await api.get<{ goal_condition?: string }>(`/sessions/${id}/goal-condition`);
    return res?.goal_condition ?? '';
  },

  setGoalCondition: async (id: string | number, goalCondition: string): Promise<string> => {
    const res = await api.put<{ goal_condition?: string }>(`/sessions/${id}/goal-condition`, {
      goal_condition: goalCondition,
    });
    return res?.goal_condition ?? '';
  },

  // Transcript messages (server still exposes legacy workspaceId in response,
  // normalized to sessionId here).
  listMessages: async (
    id: string | number,
    opts?: ListMessagesOptions,
  ): Promise<AgentMessagesResponse> => {
    const params = new URLSearchParams();
    if (opts?.limit) params.set('limit', String(opts.limit));
    if (opts?.before) params.set('before', opts.before);
    if (opts?.after) params.set('after', opts.after);
    const qs = params.toString();
    const res = await api.get<{ messages?: Raw[]; hasMore?: boolean }>(
      `/sessions/${id}/messages${qs ? `?${qs}` : ''}`,
    );
    return {
      messages: (res?.messages ?? []).map(normalizeMessage),
      hasMore: Boolean(res?.hasMore),
    };
  },

  sendMessage: async (
    id: string | number,
    body: { content: string; attachments?: Array<Omit<import('./types').ChatAttachment, 'localUri'>> },
  ): Promise<void> => {
    await api.post(`/sessions/${id}/messages`, body);
  },

  getAgentStatus: async (id: string | number): Promise<string> => {
    const res = await api.get<{ status?: string }>(`/sessions/${id}/agent/status`);
    return res?.status ?? 'idle';
  },

  clearConversation: async (id: string | number): Promise<void> => {
    await api.post(`/sessions/${id}/session/clear`);
  },

  uploadAttachment: async (id: string | number, formData: FormData): Promise<AttachmentUploadResponse> => {
    const { apiUpload } = await import('./client');
    return apiUpload<AttachmentUploadResponse>(`/sessions/${id}/attachments`, formData);
  },

  listQueue: async (id: string | number): Promise<SessionQueueItem[]> =>
    (await api.get<SessionQueueItem[]>(`/sessions/${id}/queue`)) ?? [],

  listTasks: async (id: string | number): Promise<SessionAgentTask[]> => {
    const res = await api.get<{ tasks?: SessionAgentTask[] }>(`/sessions/${id}/workspace-tasks`);
    return res?.tasks ?? [];
  },

  // Project-scoped session groups (Bot name groups + no-Bot group; excludes main).
  listProjectSessions: async (
    projectId: string | number,
    opts?: { includeArchived?: boolean },
  ): Promise<ProjectSessionsResponse> => {
    const qs = opts?.includeArchived ? '?include_archived=1' : '';
    const res = await api.get<{ groups?: Raw[] }>(`/projects/${projectId}/sessions${qs}`);
    return { groups: (res?.groups ?? []).map(normalizeGroup) };
  },

  // Bot-scoped sessions (excludes kind=main).
  listBotSessions: async (
    botId: string | number,
    opts?: { includeArchived?: boolean; kind?: string; status?: string },
  ): Promise<Session[]> => {
    const params = new URLSearchParams();
    if (opts?.includeArchived) params.set('include_archived', '1');
    if (opts?.kind) params.set('kind', opts.kind);
    if (opts?.status) params.set('status', opts.status);
    const qs = params.toString();
    return normalizeSessions(
      await api.get(`/bots/${botId}/sessions${qs ? `?${qs}` : ''}`),
    );
  },

  getBotMain: async (botId: string | number): Promise<BotMainResponse> => {
    const res = await api.get<Raw>(`/bots/${botId}/main`);
    return {
      bot: res.bot as Bot,
      session: normalizeSession(res.session),
      main_session_id: num(res.main_session_id),
    };
  },

  listBots: async (): Promise<Bot[]> => (await api.get<Bot[]>('/bots')) ?? [],

  getBot: async (botId: string | number): Promise<Bot> => api.get<Bot>(`/bots/${botId}`),

  listBotProjects: async (botId: string | number): Promise<BotProject[]> =>
    (await api.get<BotProject[]>(`/bots/${botId}/projects`)) ?? [],

  listBotGroups: async (botId: string | number): Promise<BotGroup[]> =>
    (await api.get<BotGroup[]>(`/bots/${botId}/groups`)) ?? [],

  getBotGroup: async (groupId: string | number): Promise<BotGroup> =>
    api.get<BotGroup>(`/bot-groups/${groupId}`),

  listBotGroupMembers: async (groupId: string | number): Promise<BotGroupMember[]> =>
    (await api.get<BotGroupMember[]>(`/bot-groups/${groupId}/members`)) ?? [],

  listBotGroupMessages: async (groupId: string | number): Promise<BotGroupMessage[]> =>
    (await api.get<BotGroupMessage[]>(`/bot-groups/${groupId}/messages`)) ?? [],

  sendBotGroupMessage: async (
    groupId: string | number,
    body: { content: string; to_bot_id?: number },
  ): Promise<BotGroupMessage> =>
    api.post<BotGroupMessage>(`/bot-groups/${groupId}/messages`, body),
};
