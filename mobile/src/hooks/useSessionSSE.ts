import { useEffect, useRef, useCallback, useState } from 'react';
import { AppState } from 'react-native';
import { sessionApi } from '../api/sessions';
import { useSessionChatStore } from '../stores/sessionChatStore';
import type { ChatAttachment } from '../api/types';

function parseAttachments(raw?: string): ChatAttachment[] | undefined {
  if (!raw) return undefined;
  try {
    const arr = JSON.parse(raw);
    if (Array.isArray(arr) && arr.length > 0) return arr as ChatAttachment[];
  } catch {
    /* ignore */
  }
  return undefined;
}

const POLL_INTERVAL_MS = 5000;
const INITIAL_FETCH_LIMIT = 20;

export interface UseSessionSSEResult {
  historyLoaded: boolean;
}

/**
 * Polls session transcript messages and agent status. Cursor is persisted in
 * `useSessionChatStore.lastSeenServerId[sessionId]` so revisits only fetch
 * what's new; cold starts fetch the latest INITIAL_FETCH_LIMIT messages.
 */
export function useSessionSSE(sessionId: string | undefined): UseSessionSSEResult {
  const intervalRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const lastSeenIdRef = useRef<string | null>(null);
  const inFlightRef = useRef(false);
  const [historyLoaded, setHistoryLoaded] = useState(false);

  const poll = useCallback(async () => {
    if (!sessionId) return;
    if (inFlightRef.current) return;
    inFlightRef.current = true;

    try {
      const statusRes = await sessionApi.getAgentStatus(sessionId);
      const store = useSessionChatStore.getState();
      store.setAgentStatus(sessionId, statusRes || 'idle');

      const cursor = lastSeenIdRef.current;
      const res = await sessionApi.listMessages(
        sessionId,
        cursor ? { after: cursor } : { limit: INITIAL_FETCH_LIMIT },
      );
      const messages = res?.messages ?? [];
      if (messages.length) {
        const existingServerIds = new Set(
          store
            .getMessages(sessionId)
            .map((m) => m.serverId)
            .filter((s): s is string => Boolean(s)),
        );
        for (const msg of messages) {
          if (existingServerIds.has(msg.id)) continue;
          if (msg.eventType === 'tool_use') {
            store.addToolUse(
              sessionId,
              {
                toolName: msg.toolName ?? 'tool',
                toolInput: msg.toolInput ?? '',
                messageId: msg.messageId,
              },
              msg.id,
            );
          } else if (msg.eventType === 'tool_result') {
            store.updateToolResult(
              sessionId,
              msg.messageId,
              msg.isError ? 'error' : 'success',
            );
          } else if (msg.role === 'assistant' && msg.content) {
            store.appendText(sessionId, msg.content, msg.id);
          } else if (msg.role === 'user' && msg.content) {
            const existing = store.getMessages(sessionId);
            const last = existing[existing.length - 1];
            if (last && last.role === 'user' && last.content === msg.content) continue;
            store.addUserMessage(
              sessionId,
              msg.content,
              parseAttachments(msg.attachments),
              msg.id,
            );
          }
        }
        const newCursor = messages[messages.length - 1].id;
        lastSeenIdRef.current = newCursor;
        store.setLastSeenServerId(sessionId, newCursor);
      }

      if (statusRes === 'idle' || statusRes === 'completed') {
        store.markDone(sessionId);
      }
    } catch {
      // Silently ignore poll errors — the next tick retries.
    } finally {
      inFlightRef.current = false;
      setHistoryLoaded(true);
    }
  }, [sessionId]);

  useEffect(() => {
    if (!sessionId) return;

    lastSeenIdRef.current =
      useSessionChatStore.getState().getLastSeenServerId(sessionId);
    inFlightRef.current = false;
    setHistoryLoaded(false);

    poll();
    intervalRef.current = setInterval(poll, POLL_INTERVAL_MS);

    const subscription = AppState.addEventListener('change', (state) => {
      if (state === 'active' && !intervalRef.current) {
        intervalRef.current = setInterval(poll, POLL_INTERVAL_MS);
      } else if (state !== 'active' && intervalRef.current) {
        clearInterval(intervalRef.current);
        intervalRef.current = null;
      }
    });

    return () => {
      if (intervalRef.current) {
        clearInterval(intervalRef.current);
        intervalRef.current = null;
      }
      subscription.remove();
    };
  }, [sessionId, poll]);

  return { historyLoaded };
}
