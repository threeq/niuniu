import { useSessionChatStore, type ChatMessage } from '../sessionChatStore';

beforeEach(() => {
  useSessionChatStore.getState().clearMessages('s-1');
});

describe('sessionChatStore', () => {
  const sessionId = 's-1';

  describe('initial state', () => {
    it('returns empty messages for unknown session', () => {
      expect(useSessionChatStore.getState().getMessages('unknown')).toEqual([]);
    });

    it('returns idle agent status by default', () => {
      expect(useSessionChatStore.getState().getAgentStatus('unknown')).toBe('idle');
    });

    it('isTyping is false by default', () => {
      expect(useSessionChatStore.getState().isTyping(sessionId)).toBe(false);
    });
  });

  describe('appendText', () => {
    it('creates a new assistant message when none exists', () => {
      useSessionChatStore.getState().appendText(sessionId, 'Hello');
      const messages = useSessionChatStore.getState().getMessages(sessionId);
      expect(messages).toHaveLength(1);
      expect(messages[0].role).toBe('assistant');
      expect(messages[0].content).toBe('Hello');
    });

    it('appends to existing assistant message incrementally', () => {
      const store = useSessionChatStore.getState();
      store.appendText(sessionId, 'Hello ');
      store.appendText(sessionId, 'world');
      const messages = useSessionChatStore.getState().getMessages(sessionId);
      expect(messages).toHaveLength(1);
      expect(messages[0].content).toBe('Hello world');
    });

    it('sets typing indicator to true', () => {
      useSessionChatStore.getState().appendText(sessionId, 'typing...');
      expect(useSessionChatStore.getState().isTyping(sessionId)).toBe(true);
    });
  });

  describe('addToolUse', () => {
    it('inserts a tool_use message', () => {
      useSessionChatStore.getState().addToolUse(sessionId, {
        toolName: 'Read',
        toolInput: '{"path": "/foo/bar.ts"}',
        messageId: 'tool-1',
      });
      const messages = useSessionChatStore.getState().getMessages(sessionId);
      expect(messages).toHaveLength(1);
      expect(messages[0].type).toBe('tool_use');
      expect(messages[0].toolName).toBe('Read');
    });
  });

  describe('updateToolResult', () => {
    it('updates a tool_use message with result status', () => {
      const store = useSessionChatStore.getState();
      store.addToolUse(sessionId, {
        toolName: 'Read',
        toolInput: '{"path": "x.ts"}',
        messageId: 'tool-1',
      });
      store.updateToolResult(sessionId, 'tool-1', 'success');
      const messages = useSessionChatStore.getState().getMessages(sessionId);
      expect(messages[0].toolStatus).toBe('success');
    });

    it('does nothing for unknown messageId', () => {
      const store = useSessionChatStore.getState();
      store.addToolUse(sessionId, {
        toolName: 'Read',
        toolInput: '',
        messageId: 'tool-1',
      });
      store.updateToolResult(sessionId, 'unknown', 'error');
      const messages = useSessionChatStore.getState().getMessages(sessionId);
      expect(messages[0].toolStatus).toBeUndefined();
    });
  });

  describe('addUserMessage', () => {
    it('inserts a user message', () => {
      useSessionChatStore.getState().addUserMessage(sessionId, 'Fix the bug');
      const messages = useSessionChatStore.getState().getMessages(sessionId);
      expect(messages).toHaveLength(1);
      expect(messages[0].role).toBe('user');
      expect(messages[0].content).toBe('Fix the bug');
    });
  });

  describe('markDone', () => {
    it('sets typing to false and agent status to idle', () => {
      const store = useSessionChatStore.getState();
      store.appendText(sessionId, 'working...');
      store.setAgentStatus(sessionId, 'running');
      store.markDone(sessionId);
      expect(useSessionChatStore.getState().isTyping(sessionId)).toBe(false);
      expect(useSessionChatStore.getState().getAgentStatus(sessionId)).toBe('idle');
    });
  });

  describe('setAgentStatus', () => {
    it('updates agent status', () => {
      useSessionChatStore.getState().setAgentStatus(sessionId, 'running');
      expect(useSessionChatStore.getState().getAgentStatus(sessionId)).toBe('running');
    });
  });

  describe('setHistoryMessages', () => {
    it('prepends history messages before existing ones', () => {
      const store = useSessionChatStore.getState();
      store.addUserMessage(sessionId, 'latest');

      const history: ChatMessage[] = [
        {
          id: 'h1',
          role: 'user',
          type: 'text',
          content: 'old message',
          timestamp: '2026-01-01T00:00:00Z',
        },
        {
          id: 'h2',
          role: 'assistant',
          type: 'text',
          content: 'old reply',
          timestamp: '2026-01-01T00:01:00Z',
        },
      ];
      store.setHistoryMessages(sessionId, history);

      const messages = useSessionChatStore.getState().getMessages(sessionId);
      expect(messages).toHaveLength(3);
      expect(messages[0].content).toBe('old message');
      expect(messages[1].content).toBe('old reply');
      expect(messages[2].content).toBe('latest');
    });
  });

  describe('clearMessages', () => {
    it('removes all messages for a session', () => {
      const store = useSessionChatStore.getState();
      store.addUserMessage(sessionId, 'msg1');
      store.addUserMessage(sessionId, 'msg2');
      store.clearMessages(sessionId);
      expect(useSessionChatStore.getState().getMessages(sessionId)).toEqual([]);
    });

    it('does not affect other sessions', () => {
      const store = useSessionChatStore.getState();
      store.addUserMessage('s-1', 'msg for s1');
      store.addUserMessage('s-2', 'msg for s2');
      store.clearMessages('s-1');
      expect(useSessionChatStore.getState().getMessages('s-2')).toHaveLength(1);
    });
  });
});
