import { create } from 'zustand';
import type { ChatAttachment } from '../api/types';

export interface ChatMessage {
  id: string;
  role: 'user' | 'assistant' | 'system';
  type: 'text' | 'tool_use' | 'tool_result' | 'thinking';
  content: string;
  timestamp: string;
  toolName?: string;
  toolInput?: string;
  toolStatus?: 'success' | 'error';
  messageId?: string;
  attachments?: ChatAttachment[];
  // Server-side session_messages.id of the first server message that created
  // this bubble. Absent for optimistic inserts until the next poll reconciles.
  serverId?: string;
}

interface SessionChatState {
  /** Messages keyed by session ID */
  messages: Record<string, ChatMessage[]>;
  /** Agent status keyed by session ID */
  agentStatus: Record<string, string>;
  /** Typing indicator keyed by session ID */
  typing: Record<string, boolean>;
  /** Cursor: newest server message id ingested for each session. */
  lastSeenServerId: Record<string, string>;

  getMessages: (sessionId: string) => ChatMessage[];
  getAgentStatus: (sessionId: string) => string;
  isTyping: (sessionId: string) => boolean;
  getLastSeenServerId: (sessionId: string) => string | null;

  appendText: (sessionId: string, text: string, serverId?: string) => void;
  addUserMessage: (sessionId: string, content: string, attachments?: ChatAttachment[], serverId?: string) => void;
  addToolUse: (sessionId: string, tool: { toolName: string; toolInput: string; messageId: string }, serverId?: string) => void;
  updateToolResult: (sessionId: string, messageId: string, status: 'success' | 'error') => void;
  markDone: (sessionId: string) => void;
  setAgentStatus: (sessionId: string, status: string) => void;
  setHistoryMessages: (sessionId: string, history: ChatMessage[]) => void;
  setLastSeenServerId: (sessionId: string, id: string) => void;
  clearMessages: (sessionId: string) => void;
}

let msgIdCounter = 0;
function nextId(): string {
  return `msg_${Date.now()}_${++msgIdCounter}`;
}

export const useSessionChatStore = create<SessionChatState>()((set, get) => ({
  messages: {},
  agentStatus: {},
  typing: {},
  lastSeenServerId: {},

  getMessages: (sessionId) => get().messages[sessionId] ?? [],

  getAgentStatus: (sessionId) => get().agentStatus[sessionId] ?? 'idle',

  isTyping: (sessionId) => get().typing[sessionId] ?? false,

  getLastSeenServerId: (sessionId) => get().lastSeenServerId[sessionId] ?? null,

  appendText: (sessionId, text, serverId) => {
    set((state) => {
      const existing = state.messages[sessionId] ?? [];
      const last = existing[existing.length - 1];
      const canAppend = last && last.role === 'assistant' && last.type === 'text';

      const msgs = canAppend
        ? [...existing.slice(0, -1), { ...last, content: last.content + text }]
        : [
            ...existing,
            {
              id: nextId(),
              role: 'assistant' as const,
              type: 'text' as const,
              content: text,
              timestamp: new Date().toISOString(),
              ...(serverId ? { serverId } : {}),
            },
          ];

      return {
        messages: { ...state.messages, [sessionId]: msgs },
        typing: { ...state.typing, [sessionId]: true },
      };
    });
  },

  addUserMessage: (sessionId, content, attachments, serverId) => {
    set((state) => ({
      messages: {
        ...state.messages,
        [sessionId]: [
          ...(state.messages[sessionId] ?? []),
          {
            id: nextId(),
            role: 'user',
            type: 'text',
            content,
            timestamp: new Date().toISOString(),
            ...(attachments && attachments.length > 0 ? { attachments } : {}),
            ...(serverId ? { serverId } : {}),
          },
        ],
      },
    }));
  },

  addToolUse: (sessionId, tool, serverId) => {
    set((state) => ({
      messages: {
        ...state.messages,
        [sessionId]: [
          ...(state.messages[sessionId] ?? []),
          {
            id: nextId(),
            role: 'assistant',
            type: 'tool_use',
            content: '',
            timestamp: new Date().toISOString(),
            toolName: tool.toolName,
            toolInput: tool.toolInput,
            messageId: tool.messageId,
            ...(serverId ? { serverId } : {}),
          },
        ],
      },
    }));
  },

  updateToolResult: (sessionId, messageId, status) => {
    set((state) => ({
      messages: {
        ...state.messages,
        [sessionId]: (state.messages[sessionId] ?? []).map((msg) =>
          msg.messageId === messageId ? { ...msg, toolStatus: status } : msg,
        ),
      },
    }));
  },

  markDone: (sessionId) => {
    set((state) => ({
      typing: { ...state.typing, [sessionId]: false },
      agentStatus: { ...state.agentStatus, [sessionId]: 'idle' },
    }));
  },

  setAgentStatus: (sessionId, status) => {
    set((state) => ({
      agentStatus: { ...state.agentStatus, [sessionId]: status },
    }));
  },

  setHistoryMessages: (sessionId, history) => {
    set((state) => ({
      messages: {
        ...state.messages,
        [sessionId]: [...history, ...(state.messages[sessionId] ?? [])],
      },
    }));
  },

  setLastSeenServerId: (sessionId, id) => {
    set((state) => ({
      lastSeenServerId: { ...state.lastSeenServerId, [sessionId]: id },
    }));
  },

  clearMessages: (sessionId) => {
    set((state) => {
      const { [sessionId]: _m, ...messages } = state.messages;
      const { [sessionId]: _t, ...typing } = state.typing;
      const { [sessionId]: _a, ...agentStatus } = state.agentStatus;
      const { [sessionId]: _c, ...lastSeenServerId } = state.lastSeenServerId;
      return { messages, typing, agentStatus, lastSeenServerId };
    });
  },
}));
