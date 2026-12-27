// IM Bot remote channel types (Epic #555). Mirrors the Go DTOs in
// internal/service/imbot.go. Credentials are write-only: they are never
// returned by the API (only `has_credential` flags whether one is stored).

import type { OwnerRef } from './org';

export type ImBotChannelType = 'lark' | 'dingtalk' | 'telegram' | 'wework' | 'wechat';
export type ImBotConnectionMode = 'stream' | 'webhook';
export type ImBotChannelStatus = 'active' | 'disabled';
export type ImBotChatStatus = 'pending' | 'active' | 'disabled';
export type ImBotBindMode = 'project' | 'workspace';
// Agent-employee initiative level (issue #664). 'command' only acts when the bot
// is addressed (@mention / DM / slash command); 'observe' additionally records the
// chat and periodically analyzes it, proactively reporting or starting work.
export type ImBotAgentMode = 'command' | 'observe';

// Per-chat intake mode (design §6.9). 'inherit' follows the project's im_bot
// source setting; the other three override it for this chat only.
// Two modes only. Legacy values (inherit/off/observe) can still arrive from an
// un-migrated row and are normalized in the UI.
export type ImBotIntakeMode = 'respond' | 'auto' | 'inherit' | 'off' | 'observe';

export interface ImBotChannel {
  id: number;
  channel_type: ImBotChannelType;
  name: string;
  connection_mode: ImBotConnectionMode;
  status: ImBotChannelStatus;
  has_credential: boolean;
  created_at: string;
  updated_at: string;
  // Owner-level connection fields (owner is stamped by the owner endpoints so
  // the settings page can group connections across owners).
  owner_type?: string;
  owner_id?: number;
  owner?: OwnerRef;
  online?: boolean;
  online_status?: ImBotOnlineStatus;
  last_checked_at?: string | null;
}

export type ImBotOnlineStatus = 'online' | 'offline' | 'unknown';

export interface ImBotChat {
  id: number;
  channel_id: number;
  chat_ext_id: string;
  chat_name: string;
  bind_mode: ImBotBindMode;
  agent_mode: ImBotAgentMode;
  intake_mode: ImBotIntakeMode;
  pinned_issue_id: number | null;
  active_issue_id: number | null;
  status: ImBotChatStatus;
  paired_by: number | null;
  created_at: string;
  updated_at: string;
}

export interface CreateImBotChannelBody {
  channel_type: ImBotChannelType;
  name: string;
  connection_mode?: ImBotConnectionMode;
  webhook_secret?: string;
  credential?: Record<string, unknown>;
}

export interface UpdateImBotChannelBody {
  name?: string;
  connection_mode?: ImBotConnectionMode;
  webhook_secret?: string;
  status?: ImBotChannelStatus;
  credential?: Record<string, unknown>;
}

// ---------------------------------------------------------------------------
// Owner-level "shared bot" model (design 2026-07-08). A bot = one credential =
// one connection, owned by the owner (user/org) and bound to no project. All of
// the owner's projects are peers; routing lives on the chat (see project_id on
// ImBotPendingChat). The `im_bot_channels` table is reused (UI name "IM 机器人"
// != DB name).
// ---------------------------------------------------------------------------

export interface ImBotBot {
  id: number;
  name: string;
  channel_type: ImBotChannelType;
  connection_mode: ImBotConnectionMode;
  status: ImBotChannelStatus;
  has_credential: boolean;
  // Owning user/org, stamped by the backend so the settings page can group bots
  // when the caller sees several owners (org admin / global admin).
  owner?: OwnerRef;
}

// Owner-level chat DTO: awaiting approval, or already routed to a project. The
// backend returns the full chat row for both, so the routing fields are present
// too — the bound-chats UI needs them to show and edit the routing mode. They stay
// optional because a pending chat has no meaningful routing yet.
export interface ImBotPendingChat {
  id: number;
  channel_id: number;
  chat_ext_id: string;
  chat_name: string;
  status: ImBotChatStatus;
  // Nullable DTO contract: null while pending, set once routed to a project.
  project_id: number | null;
  bind_mode?: ImBotBindMode;
  agent_mode?: ImBotAgentMode;
  intake_mode?: ImBotIntakeMode;
  pinned_issue_id?: number | null;
  // Bot-first chat request fields (new contract). Legacy payloads omit them.
  bot_id?: number | null;
  external_chat_id?: string;
  external_chat_name?: string;
  external_chat_type?: string;
  external_thread_id?: string;
  actor_ext_id?: string;
  channel_name?: string;
  channel_type?: ImBotChannelType;
  last_message_at?: string | null;
  created_at?: string;
}

// Normalize a raw owner-level pending chat DTO: accepts either the legacy
// chat shape (channel_id/chat_ext_id/chat_name) or the Bot-first chat request
// shape (external_chat_id/external_chat_name) and fills the shared fields.
export function normalizeImBotPendingChat(raw: ImBotPendingChat): ImBotPendingChat {
  const externalChatId = raw.external_chat_id ?? raw.chat_ext_id ?? '';
  const externalChatName = raw.external_chat_name ?? raw.chat_name ?? '';
  return {
    ...raw,
    channel_id: Number(raw.channel_id ?? 0),
    status: raw.status ?? 'pending',
    project_id: raw.project_id ?? null,
    bot_id: raw.bot_id ?? null,
    chat_ext_id: raw.chat_ext_id ?? externalChatId,
    chat_name: raw.chat_name ?? externalChatName,
    external_chat_id: externalChatId,
    external_chat_name: externalChatName,
  };
}
