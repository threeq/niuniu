import { api, apiFetch, ApiError } from '@/lib/api';
import type {
  ImBotChannel,
  ImBotChat,
  ImBotBot,
  ImBotPendingChat,
  ImBotChannelType,
  ImBotConnectionMode,
  ImBotChannelStatus,
  CreateImBotChannelBody,
  UpdateImBotChannelBody,
} from '@/types/imbot';
import { normalizeImBotPendingChat } from '@/types/imbot';

// REST wrapper for the project-scoped IM Bot endpoints. Every path is prefixed
// with /projects/${pid}/imbot/... (api.ts already prepends /api).
export const imbotApi = {
  listChannels: (pid: number): Promise<ImBotChannel[]> =>
    api
      .get<{ items: ImBotChannel[] }>(`/projects/${pid}/imbot/channels`)
      .then((r) => r.items ?? []),

  createChannel: (pid: number, body: CreateImBotChannelBody): Promise<ImBotChannel> =>
    api.post<ImBotChannel>(`/projects/${pid}/imbot/channels`, body),

  updateChannel: (pid: number, id: number, body: UpdateImBotChannelBody): Promise<ImBotChannel> =>
    api.patch<ImBotChannel>(`/projects/${pid}/imbot/channels/${id}`, body),

  deleteChannel: (pid: number, id: number): Promise<void> =>
    api.delete<void>(`/projects/${pid}/imbot/channels/${id}`),

  testChannel: (pid: number, id: number): Promise<{ ok: boolean }> =>
    api.post<{ ok: boolean }>(`/projects/${pid}/imbot/channels/${id}/test`),

  addChat: (pid: number, channelId: number, chatExtId: string, chatName: string): Promise<ImBotChat> =>
    api.post<ImBotChat>(`/projects/${pid}/imbot/channels/${channelId}/chats`, {
      chat_ext_id: chatExtId,
      chat_name: chatName,
    }),

  listChats: (pid: number): Promise<ImBotChat[]> =>
    api
      .get<{ items: ImBotChat[] }>(`/projects/${pid}/imbot/chats`)
      .then((r) => r.items ?? []),

  approveChat: (pid: number, chatId: number): Promise<ImBotChat> =>
    api.post<ImBotChat>(`/projects/${pid}/imbot/chats/${chatId}/approve`),

  patchChat: (
    pid: number,
    chatId: number,
    body: {
      bind_mode?: string;
      agent_mode?: string;
      intake_mode?: string;
      pinned_issue_id?: number | null;
      active_issue_id?: number | null;
      status?: string;
    },
  ): Promise<ImBotChat> => api.patch<ImBotChat>(`/projects/${pid}/imbot/chats/${chatId}`, body),

  deleteChat: (pid: number, chatId: number): Promise<void> =>
    api.delete<void>(`/projects/${pid}/imbot/chats/${chatId}`),

  // Minimal issue list for the third-layer "pin a chat to a task" picker
  // (GET /api/projects/:id/issues returns the full issue objects; we only use
  // id + title). Kept here so the imbot UI has a single import surface.
  listProjectIssues: (pid: number): Promise<{ id: number; title: string }[]> =>
    api.get<{ id: number; title: string }[]>(`/projects/${pid}/issues`),

  // Onboarding: start an AI-guided channel setup conversation. Returns the
  // issue and workspace IDs for the guidance session.
  // POST /api/projects/:pid/imbot/onboarding → 201 { issue_id, workspace_id }
  startOnboarding: (pid: number): Promise<{ issue_id: number; workspace_id: number }> =>
    api.post<{ issue_id: number; workspace_id: number }>(`/projects/${pid}/imbot/onboarding`),

  // WeChat direct connect: mint a one-time QR-onboarding link for a project and
  // return its root-relative path, so the settings UI can jump straight to the
  // scan page (same secure token flow the assistant uses, without the chat step).
  // POST /api/projects/:pid/imbot/wechat-link → { url }
  issueWechatLink: (pid: number, name?: string): Promise<{ url: string }> =>
    api.post<{ url: string }>(`/projects/${pid}/imbot/wechat-link`, name ? { name } : {}),

  // Onboarding info — public, token-authed (not project-scoped).
  // GET /api/imbot/onboarding/:token/info → 200 { platform, channel_name, connection_mode }
  // 410 = token invalid/expired/used.
  getOnboardingInfo: (token: string): Promise<{ platform: string; channel_name: string; connection_mode: string }> =>
    api.get<{ platform: string; channel_name: string; connection_mode: string }>(
      `/imbot/onboarding/${token}/info`,
    ),

  // Onboarding credential submission — public, token-authed (not project-scoped).
  // POST /api/imbot/onboarding/:token/credential → 200 { ok, channel_id }
  // 410 = token invalid/expired; 400 = validation error.
  submitOnboardingCredential: (
    token: string,
    body: Record<string, string>,
  ): Promise<{ ok: boolean; channel_id: number }> =>
    api.post<{ ok: boolean; channel_id: number }>(`/imbot/onboarding/${token}/credential`, body),

  // WeChat 微信ClawBot QR connect — public, token-authed. Start the QR handshake
  // and long-poll its status. The confirmed poll creates the channel server-side.
  // POST /api/imbot/onboarding/:token/wechat/login/start → { qrcode_img_content }
  wechatLoginStart: (token: string): Promise<{ qrcode_img_content: string }> =>
    api.post<{ qrcode_img_content: string }>(`/imbot/onboarding/${token}/wechat/login/start`),

  // POST /api/imbot/onboarding/:token/wechat/login/poll { verify_code? }
  // → { status, channel_id? }. status is one of the iLink states; "confirmed"
  // means the channel was created (channel_id set), "expired" means restart.
  wechatLoginPoll: (
    token: string,
    verifyCode?: string,
  ): Promise<{ status: string; channel_id?: number }> =>
    api.post<{ status: string; channel_id?: number }>(
      `/imbot/onboarding/${token}/wechat/login/poll`,
      verifyCode ? { verify_code: verifyCode } : {},
    ),
};

// ---------------------------------------------------------------------------
// Owner-level channel connections + chat requests.
//
// The Bot-first contract introduced /api/imbot/channels and
// /api/imbot/chat-requests; older servers only expose the equivalent
// /api/imbot/bots and /api/imbot/pending-chats routes. Each group detects once
// which route answers and keeps using it, so the UI works against both.
// ---------------------------------------------------------------------------
type OwnerChannelRouteStyle = 'channels' | 'bots';
type ChatRequestRouteStyle = 'requests' | 'legacy';

let ownerChannelRouteStyle: OwnerChannelRouteStyle | null = null;
let chatRequestRouteStyle: ChatRequestRouteStyle | null = null;

function isMissingRouteError(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 404 || err.status === 405);
}

function ownerParams(owner?: string): Record<string, string> | undefined {
  return owner ? { owner } : undefined;
}

function normalizeOwnerChannel(raw: Partial<ImBotChannel> & Record<string, unknown>): ImBotChannel {
  const status = (raw.status === 'disabled' ? 'disabled' : 'active') as ImBotChannelStatus;
  const rawOnline = typeof raw.online === 'boolean' ? raw.online : undefined;
  const rawOnlineStatus = raw.online_status;
  const onlineStatus =
    rawOnlineStatus === 'online' || rawOnlineStatus === 'offline' || rawOnlineStatus === 'unknown'
      ? rawOnlineStatus
      : rawOnline !== undefined
        ? rawOnline
          ? 'online'
          : 'offline'
        : status === 'active' && raw.has_credential !== false
          ? 'online'
          : 'offline';
  const online = rawOnline ?? onlineStatus === 'online';
  return {
    id: Number(raw.id ?? 0),
    channel_type: (raw.channel_type ?? 'lark') as ImBotChannelType,
    name: raw.name ?? '',
    connection_mode: (raw.connection_mode === 'webhook' ? 'webhook' : 'stream') as ImBotConnectionMode,
    status,
    has_credential: raw.has_credential !== false,
    created_at: raw.created_at ?? '',
    updated_at: raw.updated_at ?? '',
    owner_type: typeof raw.owner_type === 'string' ? raw.owner_type : raw.owner?.type,
    owner_id:
      typeof raw.owner_id === 'number'
        ? raw.owner_id
        : raw.owner?.id !== undefined
          ? raw.owner.id
          : undefined,
    owner: raw.owner,
    online,
    online_status: onlineStatus,
    last_checked_at:
      typeof raw.last_checked_at === 'string' ? raw.last_checked_at : null,
  };
}

function itemsFromPayload<T>(
  payload:
    | T[]
    | { items?: T[]; channels?: T[]; requests?: T[]; chat_requests?: T[]; data?: T[] }
    | null
    | undefined,
): T[] {
  if (Array.isArray(payload)) return payload;
  return (
    payload?.items ??
    payload?.channels ??
    payload?.requests ??
    payload?.chat_requests ??
    payload?.data ??
    []
  );
}

async function ownerChannelRequest<T>(
  suffix: string,
  init: Omit<RequestInit, 'method'> & { method: string },
  owner?: string,
): Promise<T> {
  const attempt = (style: OwnerChannelRouteStyle) =>
    apiFetch<T>(`/imbot/${style === 'channels' ? 'channels' : 'bots'}${suffix}`, {
      ...init,
      params: ownerParams(owner),
      suppressError: true,
    });

  if (ownerChannelRouteStyle) {
    try {
      return await attempt(ownerChannelRouteStyle);
    } catch (err) {
      if (ownerChannelRouteStyle !== 'channels' || !isMissingRouteError(err)) throw err;
      ownerChannelRouteStyle = 'bots';
      return attempt('bots');
    }
  }
  try {
    const result = await attempt('channels');
    ownerChannelRouteStyle = 'channels';
    return result;
  } catch (err) {
    if (!isMissingRouteError(err)) throw err;
    ownerChannelRouteStyle = 'bots';
    return attempt('bots');
  }
}

async function chatRequestRequest<T>(
  suffix: string,
  init: Omit<RequestInit, 'method'> & { method: string },
  owner?: string,
): Promise<T> {
  const attempt = (style: ChatRequestRouteStyle) =>
    style === 'requests'
      ? apiFetch<T>(`/imbot/chat-requests${suffix}`, {
          ...init,
          params: ownerParams(owner),
          suppressError: true,
        })
      : legacyChatRequestRequest<T>(suffix, init, owner);

  if (chatRequestRouteStyle) {
    try {
      return await attempt(chatRequestRouteStyle);
    } catch (err) {
      if (chatRequestRouteStyle !== 'requests' || !isMissingRouteError(err)) throw err;
      chatRequestRouteStyle = 'legacy';
      return attempt('legacy');
    }
  }
  try {
    const result = await attempt('requests');
    chatRequestRouteStyle = 'requests';
    return result;
  } catch (err) {
    if (!isMissingRouteError(err)) throw err;
    chatRequestRouteStyle = 'legacy';
    return attempt('legacy');
  }
}

// Legacy fallback adapts the new chat-request paths onto the old pending-chat
// / chats endpoints so the same UI still works against the older backend.
function legacyChatRequestRequest<T>(
  suffix: string,
  init: Omit<RequestInit, 'method'> & { method: string },
  owner?: string,
): Promise<T> {
  const isList = suffix === '' && init.method === 'GET';
  if (isList) {
    return apiFetch<T>(`/imbot/pending-chats`, {
      ...init,
      params: ownerParams(owner),
      suppressError: true,
    });
  }
  const approveMatch = /^\/(\d+)\/approve$/.exec(suffix);
  if (approveMatch) {
    const body = init.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
    return apiFetch<T>(`/imbot/chats/${approveMatch[1]}/approve`, {
      method: 'POST',
      body: JSON.stringify({ project_id: body.default_project_id ?? body.project_id }),
      suppressError: true,
    });
  }
  const rejectMatch = /^\/(\d+)\/reject$/.exec(suffix);
  if (rejectMatch) {
    return apiFetch<T>(`/imbot/chats/${rejectMatch[1]}`, {
      method: 'DELETE',
      suppressError: true,
    });
  }
  return apiFetch<T>(`/imbot/chat-requests${suffix}`, { ...init, suppressError: true });
}

export interface OwnerChannelCreateInput {
  channel_type: ImBotChannelType;
  name: string;
  connection_mode?: ImBotConnectionMode;
  webhook_secret?: string;
  credential?: Record<string, unknown>;
  project_id?: number;
  owner?: string;
}

export interface OwnerChannelUpdateInput {
  name?: string;
  connection_mode?: ImBotConnectionMode;
  webhook_secret?: string;
  status?: ImBotChannelStatus;
  credential?: Record<string, unknown>;
  owner?: string;
}

export interface ChatRequestApproveInput {
  bot_id?: number;
  purpose?: string;
  trigger_mode?: string;
  reply_policy?: string;
  default_project_id?: number | null;
  allowlist?: string[];
  channel_id?: number;
  external_chat_id?: string;
  external_chat_name?: string;
  external_chat_type?: string;
  external_thread_id?: string;
  owner?: string;
}

export interface ChatRequestApproveResult {
  chat?: ImBotChat;
  legacyFallback: boolean;
}

// ---------------------------------------------------------------------------
// Owner-level "shared bot" REST wrapper (design 2026-07-08). These endpoints are
// NOT project-scoped: they list/route across every bot the current owner owns.
// (api.ts already prepends /api.)
// ---------------------------------------------------------------------------
export const imbotOwnerApi = {
  // GET /api/imbot/channels (new) → legacy GET /api/imbot/bots. Owner-level
  // channel connections; supports multiple connections of the same type.
  listChannels: async (owner?: string): Promise<ImBotChannel[]> => {
    const raw = await ownerChannelRequest<unknown>('', { method: 'GET' }, owner);
    return itemsFromPayload<Record<string, unknown>>(
      raw as Record<string, unknown>[] | { items?: Record<string, unknown>[] },
    ).map((item) => normalizeOwnerChannel(item as Partial<ImBotChannel> & Record<string, unknown>));
  },

  createChannel: async (input: OwnerChannelCreateInput): Promise<ImBotChannel> => {
    const { owner, project_id, ...rest } = input;
    const raw = await ownerChannelRequest<Record<string, unknown>>(
      '',
      {
        method: 'POST',
        body: JSON.stringify(project_id != null ? { ...rest, project_id } : rest),
      },
      owner,
    );
    return normalizeOwnerChannel(raw as Partial<ImBotChannel> & Record<string, unknown>);
  },

  updateChannel: async (
    id: number,
    input: OwnerChannelUpdateInput,
  ): Promise<ImBotChannel> => {
    const { owner, ...rest } = input;
    const attempt = (style: OwnerChannelRouteStyle) =>
      apiFetch<Record<string, unknown>>(
        `/imbot/${style === 'channels' ? 'channels' : 'bots'}/${id}`,
        {
          method: style === 'channels' ? 'PATCH' : 'PUT',
          body: JSON.stringify(rest),
          params: ownerParams(owner),
          suppressError: true,
        },
      );
    let raw: Record<string, unknown>;
    if (ownerChannelRouteStyle === 'channels') {
      try {
        raw = await attempt('channels');
      } catch (err) {
        if (!isMissingRouteError(err)) throw err;
        ownerChannelRouteStyle = 'bots';
        raw = await attempt('bots');
      }
    } else if (ownerChannelRouteStyle === 'bots') {
      raw = await attempt('bots');
    } else {
      try {
        raw = await attempt('channels');
        ownerChannelRouteStyle = 'channels';
      } catch (err) {
        if (!isMissingRouteError(err)) throw err;
        ownerChannelRouteStyle = 'bots';
        raw = await attempt('bots');
      }
    }
    return normalizeOwnerChannel(raw as Partial<ImBotChannel> & Record<string, unknown>);
  },

  deleteChannel: async (id: number, owner?: string): Promise<void> => {
    await ownerChannelRequest<void>(`/${id}`, { method: 'DELETE' }, owner);
  },

  testChannel: async (id: number, owner?: string): Promise<{ ok: boolean }> =>
    ownerChannelRequest<{ ok: boolean }>(`/${id}/test`, { method: 'POST' }, owner),

  // GET /api/imbot/chat-requests (new) → legacy GET /api/imbot/pending-chats.
  listChatRequests: async (owner?: string): Promise<ImBotPendingChat[]> => {
    const raw = await chatRequestRequest<unknown>('', { method: 'GET' }, owner);
    return itemsFromPayload<ImBotPendingChat>(
      raw as ImBotPendingChat[] | { items?: ImBotPendingChat[] },
    ).map(normalizeImBotPendingChat);
  },

  // POST /api/imbot/chat-requests/:id/approve (new) → legacy
  // POST /api/imbot/chats/:id/approve { project_id }.
  approveChatRequest: async (
    id: number,
    input: ChatRequestApproveInput,
  ): Promise<ChatRequestApproveResult> => {
    const { owner, ...body } = input;
    const beforeStyle = chatRequestRouteStyle;
    const attemptNew = () =>
      apiFetch<ImBotChat>(`/imbot/chat-requests/${id}/approve`, {
        method: 'POST',
        body: JSON.stringify(body),
        params: ownerParams(owner),
        suppressError: true,
      });
    const attemptLegacy = () =>
      apiFetch<ImBotChat>(`/imbot/chats/${id}/approve`, {
        method: 'POST',
        body: JSON.stringify({ project_id: body.default_project_id }),
        suppressError: true,
      });

    let usedLegacy = chatRequestRouteStyle === 'legacy';
    let chat: ImBotChat | undefined;
    if (chatRequestRouteStyle === 'requests') {
      try {
        chat = await attemptNew();
      } catch (err) {
        if (!isMissingRouteError(err)) throw err;
        chatRequestRouteStyle = 'legacy';
        usedLegacy = true;
        chat = await attemptLegacy();
      }
    } else if (chatRequestRouteStyle === 'legacy') {
      chat = await attemptLegacy();
    } else {
      try {
        chat = await attemptNew();
        chatRequestRouteStyle = 'requests';
      } catch (err) {
        if (!isMissingRouteError(err)) throw err;
        chatRequestRouteStyle = 'legacy';
        usedLegacy = true;
        chat = await attemptLegacy();
      }
    }
    // Any fallback into legacy (including a style already detected) must be
    // reported so callers can create the Bot binding that the old endpoint does
    // not know about.
    if (beforeStyle === 'legacy') usedLegacy = true;
    return { chat, legacyFallback: usedLegacy };
  },

  // POST /api/imbot/chat-requests/:id/reject (new) → legacy DELETE
  // /api/imbot/chats/:id.
  rejectChatRequest: async (id: number, owner?: string): Promise<void> => {
    await chatRequestRequest<void>(`/${id}/reject`, { method: 'POST', body: JSON.stringify({}) }, owner);
  },

  // GET /api/imbot/bots → the bots visible to the caller. With no ?owner= the
  // backend aggregates by role (global admin: every owner; org admin: personal +
  // administered orgs; member: personal only) and stamps each bot with its owner,
  // so the settings page can group them. Pass owner ("user:<id>" / "org:<slug|id>")
  // only to scope to exactly one owner, e.g. from an org detail view.
  listBots: (owner?: string): Promise<ImBotBot[]> =>
    api
      .get<{ items: ImBotBot[] }>(`/imbot/bots`, owner ? { params: { owner } } : undefined)
      .then((r) => r.items ?? []),

  // PUT /api/imbot/bots/:id → update a bot; here used to rename it. Only the
  // name is sent; the backend preserves every other field (incl. the webhook
  // secret) on empty (see service.UpdateChannel preserve-on-empty contract).
  updateBot: (id: number, name: string): Promise<ImBotBot> =>
    api.put<ImBotBot>(`/imbot/bots/${id}`, { name }),

  // POST /api/imbot/bots/:id/test → probe connectivity for one bot.
  testBot: (id: number): Promise<{ ok: boolean }> =>
    api.post<{ ok: boolean }>(`/imbot/bots/${id}/test`),

  // GET /api/imbot/pending-chats → chats awaiting approval + routing, same
  // role-based scope as listBots.
  listPendingChats: (owner?: string): Promise<ImBotPendingChat[]> =>
    api
      .get<{ items: ImBotPendingChat[] }>(
        `/imbot/pending-chats`,
        owner ? { params: { owner } } : undefined,
      )
      .then((r) => (r.items ?? []).map(normalizeImBotPendingChat)),

  // POST /api/imbot/chats/:chatid/approve { project_id } → approve + route to a project.
  approveChat: (chatId: number, projectId: number): Promise<ImBotChat> =>
    api.post<ImBotChat>(`/imbot/chats/${chatId}/approve`, { project_id: projectId }),

  // POST /api/imbot/chats/:chatid/reassign { project_id } → move an active chat to another project.
  reassignChat: (chatId: number, projectId: number): Promise<ImBotChat> =>
    api.post<ImBotChat>(`/imbot/chats/${chatId}/reassign`, { project_id: projectId }),

  // GET /api/imbot/chats → active chat->project bindings, same scope as listBots.
  listChats: (owner?: string): Promise<ImBotPendingChat[]> =>
    api
      .get<{ items: ImBotPendingChat[] }>(
        `/imbot/chats`,
        owner ? { params: { owner } } : undefined,
      )
      .then((r) => (r.items ?? []).map(normalizeImBotPendingChat)),

  // PATCH /api/imbot/chats/:chatid → owner-level routing edit (bind mode / pinned
  // issue / agent mode). The project-scoped imbotApi.patchChat needs a project in
  // the path; this one derives authorization from the chat's own bot instead, so it
  // works from the cross-owner settings page.
  patchChatOwner: (
    chatId: number,
    body: { bind_mode?: string; agent_mode?: string; pinned_issue_id?: number | null },
  ): Promise<ImBotChat> => api.patch<ImBotChat>(`/imbot/chats/${chatId}`, body),

  // DELETE /api/imbot/chats/:chatid → remove a chat->project binding (unpair).
  deleteChat: (chatId: number): Promise<void> => api.delete<void>(`/imbot/chats/${chatId}`),
};
