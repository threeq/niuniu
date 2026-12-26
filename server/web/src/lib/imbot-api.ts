import { api, apiFetch } from '@/lib/api';
import type {
  ImBotChannel,
  ImBotChat,
  ImBotPendingChat,
  ImBotChannelType,
  ImBotConnectionMode,
  ImBotChannelStatus,
} from '@/types/imbot';
import { normalizeImBotPendingChat } from '@/types/imbot';

// REST wrapper for the Bot-first IM surface. Legacy project-scoped IM
// configuration is retired: only the two read-only project compatibility reads
// (`listChannels`, `listChats`) remain for the project settings migration hint.
// Owner-level channel connections live under /api/imbot/channels and per-chat
// bindings under /api/bots/:id/im/bindings.
export const imbotApi = {
  // Read-only compatibility (GET /api/projects/:id/imbot/channels).
  listChannels: (pid: number): Promise<ImBotChannel[]> =>
    api
      .get<{ items: ImBotChannel[] }>(`/projects/${pid}/imbot/channels`)
      .then((r) => r.items ?? []),

  // Read-only compatibility (GET /api/projects/:id/imbot/chats).
  listChats: (pid: number): Promise<ImBotChat[]> =>
    api
      .get<{ items: ImBotChat[] }>(`/projects/${pid}/imbot/chats`)
      .then((r) => r.items ?? []),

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
// Owner-level channel connections + chat requests (Bot-first contract).
// ---------------------------------------------------------------------------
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
  return apiFetch<T>(`/imbot/channels${suffix}`, {
    ...init,
    params: ownerParams(owner),
    suppressError: true,
  });
}

async function chatRequestRequest<T>(
  suffix: string,
  init: Omit<RequestInit, 'method'> & { method: string },
  owner?: string,
): Promise<T> {
  return apiFetch<T>(`/imbot/chat-requests${suffix}`, {
    ...init,
    params: ownerParams(owner),
    suppressError: true,
  });
}

export interface OwnerChannelCreateInput {
  channel_type: ImBotChannelType;
  name: string;
  connection_mode?: ImBotConnectionMode;
  webhook_secret?: string;
  credential?: Record<string, unknown>;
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

export interface OwnerOnboardingTokenResponse {
  id: number;
  token: string;
  url: string;
  scope: string;
  platform: string;
  channel_name: string;
  connection_mode: string;
  expires_at: string;
}

export const imbotOwnerApi = {
  // GET /api/imbot/channels — Owner-level channel connections; multiple
  // connections of the same type are allowed.
  listChannels: async (owner?: string): Promise<ImBotChannel[]> => {
    const raw = await ownerChannelRequest<unknown>('', { method: 'GET' }, owner);
    return itemsFromPayload<Record<string, unknown>>(
      raw as Record<string, unknown>[] | { items?: Record<string, unknown>[] },
    ).map((item) => normalizeOwnerChannel(item as Partial<ImBotChannel> & Record<string, unknown>));
  },

  createChannel: async (input: OwnerChannelCreateInput): Promise<ImBotChannel> => {
    const { owner, ...rest } = input;
    const raw = await ownerChannelRequest<Record<string, unknown>>(
      '',
      { method: 'POST', body: JSON.stringify(rest) },
      owner,
    );
    return normalizeOwnerChannel(raw as Partial<ImBotChannel> & Record<string, unknown>);
  },

  updateChannel: async (
    id: number,
    input: OwnerChannelUpdateInput,
  ): Promise<ImBotChannel> => {
    const { owner, ...rest } = input;
    const raw = await ownerChannelRequest<Record<string, unknown>>(
      `/${id}`,
      { method: 'PATCH', body: JSON.stringify(rest) },
      owner,
    );
    return normalizeOwnerChannel(raw as Partial<ImBotChannel> & Record<string, unknown>);
  },

  deleteChannel: async (id: number, owner?: string): Promise<void> => {
    await ownerChannelRequest<void>(`/${id}`, { method: 'DELETE' }, owner);
  },

  testChannel: async (id: number, owner?: string): Promise<{ ok: boolean }> =>
    ownerChannelRequest<{ ok: boolean }>(`/${id}/test`, { method: 'POST' }, owner),

  // POST /api/imbot/onboarding-tokens — Owner-scoped one-time credential entry
  // link (no project required). Returns the raw token/URL exactly once.
  createOnboardingToken: async (input: {
    platform: ImBotChannelType;
    channel_name: string;
    connection_mode?: ImBotConnectionMode;
    bot_id?: number;
    owner?: string;
  }): Promise<OwnerOnboardingTokenResponse> => {
    const { owner, ...body } = input;
    return apiFetch<OwnerOnboardingTokenResponse>(`/imbot/onboarding-tokens`, {
      method: 'POST',
      body: JSON.stringify(body),
      params: ownerParams(owner),
      suppressError: true,
    });
  },

  // GET /api/imbot/chat-requests
  listChatRequests: async (owner?: string): Promise<ImBotPendingChat[]> => {
    const raw = await chatRequestRequest<unknown>('', { method: 'GET' }, owner);
    return itemsFromPayload<ImBotPendingChat>(
      raw as ImBotPendingChat[] | { items?: ImBotPendingChat[] },
    ).map(normalizeImBotPendingChat);
  },

  // POST /api/imbot/chat-requests/:id/approve — approves the request and creates
  // a Bot binding.
  approveChatRequest: async (
    id: number,
    input: ChatRequestApproveInput,
  ): Promise<ChatRequestApproveResult> => {
    const { owner, ...body } = input;
    const raw = await apiFetch<Record<string, unknown>>(`/imbot/chat-requests/${id}/approve`, {
      method: 'POST',
      body: JSON.stringify(body),
      params: ownerParams(owner),
      suppressError: true,
    });
    return { chat: raw as unknown as ImBotChat, legacyFallback: false };
  },

  // POST /api/imbot/chat-requests/:id/reject
  rejectChatRequest: async (id: number, owner?: string): Promise<void> => {
    await chatRequestRequest<void>(`/${id}/reject`, { method: 'POST', body: JSON.stringify({}) }, owner);
  },
};
