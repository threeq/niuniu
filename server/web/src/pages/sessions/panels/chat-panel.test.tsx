import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import { http, HttpResponse } from 'msw';
import i18n from '@/i18n';
import { server } from '@/mocks/server-node';
import { makeSession } from '@/test/session-fixture';
import type { AgentMessageRecord } from '@/types/api';

vi.mock('@/lib/hooks/use-workspace-diff', () => ({
  useWorkspaceDiff: () => ({ totalFiles: 0, totalAdditions: 0, totalDeletions: 0 }),
}));
vi.mock('./chat-input', () => ({
  ChatInput: () => <div data-testid="chat-input" />,
}));
vi.mock('./queue-list', () => ({ QueueList: () => null }));

import { ChatPanel } from './chat-panel';

function record(
  overrides: Partial<AgentMessageRecord> & Pick<AgentMessageRecord, 'id' | 'messageId' | 'role' | 'eventType' | 'content'>,
): AgentMessageRecord {
  return {
    workspaceId: 42,
    createdAt: 1718900000000,
    ...overrides,
  };
}

describe('ChatPanel progressive disclosure', () => {
  it('renders collapsed process while permission and ask-user cards stay visible', async () => {
    const now = Date.now();
    const records: AgentMessageRecord[] = [
      record({
        id: 'u1',
        messageId: 'u1',
        role: 'user',
        eventType: 'text',
        content: '帮我检查项目',
      }),
      record({
        id: 'th1',
        messageId: 'm1',
        role: 'assistant',
        eventType: 'thinking',
        content: '先分析目录',
      }),
      record({
        id: 't1',
        messageId: 'm1',
        role: 'assistant',
        eventType: 'tool_use',
        content: '',
        toolName: 'Bash',
        toolInput: JSON.stringify({ command: 'ls' }),
        toolUseId: 'tu1',
      }),
      record({
        id: 'r1',
        messageId: 'm1',
        role: 'user',
        eventType: 'tool_result',
        content: 'file list',
        toolUseId: 'tu1',
      }),
      record({
        id: 'mid1',
        messageId: 'm1',
        role: 'assistant',
        eventType: 'text',
        content: '正在查看代码',
      }),
      record({
        id: 'f1',
        messageId: 'm1',
        role: 'assistant',
        eventType: 'text',
        content: '检查完成，一切正常。',
      }),
    ];

    server.use(
      http.get('/api/sessions/42/messages', () =>
        HttpResponse.json({ messages: records, hasMore: false }),
      ),
      http.get('/api/sessions/42/session', () =>
        HttpResponse.json({ sessionId: null, status: 'idle' }),
      ),
      http.get('/api/sessions/42/permission-requests', () =>
        HttpResponse.json({
          requests: [
            {
              id: 7,
              session_id: 42,
              agent_session_id: 'a1',
              tool_name: 'Bash',
              tool_input: { command: 'ls' },
              requested_at: now,
              expires_at: now + 60_000,
              status: 'pending',
            },
          ],
        }),
      ),
      http.get('/api/sessions/42/ask-user-requests', () =>
        HttpResponse.json({
          requests: [
            {
              id: 8,
              session_id: 42,
              agent_session_id: 'a1',
              questions: [
                {
                  question: '要继续吗？',
                  multiSelect: false,
                  options: [{ label: '继续' }, { label: '停止' }],
                },
              ],
              requested_at: now,
              expires_at: now + 60_000,
              status: 'pending',
            },
          ],
        }),
      ),
      http.get('/api/sessions/42/workspace-tasks', () =>
        HttpResponse.json({ tasks: [] }),
      ),
      http.get('/api/sessions/42/pinned-messages', () =>
        HttpResponse.json({ pins: [] }),
      ),
    );

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <I18nextProvider i18n={i18n}>
          <ChatPanel workspace={makeSession({ id: '42' })} />
        </I18nextProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByText('检查完成，一切正常。')).toBeInTheDocument();
    // Process is collapsed by default.
    const toggle = screen.getByTestId('turn-process-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('正在查看代码')).not.toBeInTheDocument();

    // Permission + ask-user cards remain visible regardless of the process state.
    const permissionCard = document.querySelector('[data-permission-card="pending"]');
    expect(permissionCard).not.toBeNull();
    expect(permissionCard).toHaveTextContent('Bash');
    expect(screen.getByText('要继续吗？')).toBeInTheDocument();

    // Expanding the turn reveals the process content.
    fireEvent.click(toggle);
    await waitFor(() =>
      expect(screen.getByText('正在查看代码')).toBeInTheDocument(),
    );
    expect(screen.getByText('先分析目录')).toBeInTheDocument();
  });
});
