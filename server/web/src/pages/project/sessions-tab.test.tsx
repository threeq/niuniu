import React from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { makeSession } from '@/test/session-fixture';

const apiMocks = vi.hoisted(() => ({ getProjectSessions: vi.fn() }));

vi.mock('@/lib/api', () => ({ getProjectSessions: apiMocks.getProjectSessions }));

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    params,
    className,
  }: {
    children: React.ReactNode;
    to?: string;
    params?: Record<string, string | number>;
    className?: string;
  }) => {
    const href =
      to && params
        ? Object.entries(params).reduce((acc, [k, v]) => acc.replace(`$${k}`, String(v)), to)
        : to ?? '#';
    return (
      <a href={href} className={className}>
        {children}
      </a>
    );
  },
}));

import { ProjectSessionsTab } from './sessions-tab';

function renderTab(projectId = 7) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <ProjectSessionsTab projectId={projectId} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('ProjectSessionsTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('groups project sessions by Bot name and a no-Bot plain group, linking to /sessions/:id', async () => {
    apiMocks.getProjectSessions.mockResolvedValue({
      groups: [
        {
          bot_id: 5,
          bot_name: '运营助手',
          sessions: [
            makeSession({ id: '70', session_id: 70, bot_id: 5, kind: 'agent', title: 'Bot task', status: 'running' }),
          ],
        },
        {
          bot_id: null,
          bot_name: null,
          sessions: [
            makeSession({ id: '11', session_id: 11, title: 'Plain session', status: 'queued' }),
          ],
        },
      ],
    });
    renderTab(7);

    await waitFor(() => expect(screen.getByText('Bot task')).toBeInTheDocument());
    expect(apiMocks.getProjectSessions).toHaveBeenCalledWith(7, { includeArchived: false });
    expect(screen.getByTestId('project-session-group-5')).toHaveTextContent('运营助手');
    expect(screen.getByTestId('project-session-group-plain')).toHaveTextContent('普通会话');
    expect(screen.getByText('Plain session').closest('a')).toHaveAttribute('href', '/sessions/11');
    expect(screen.getByText('Bot task').closest('a')).toHaveAttribute('href', '/sessions/70');
  });

  it('shows an empty state when the project has no sessions', async () => {
    apiMocks.getProjectSessions.mockResolvedValue({ groups: [] });
    renderTab(7);
    expect(await screen.findByText(/还没有会话|No sessions/i)).toBeInTheDocument();
  });

  it('shows an error state for a cross-owner 403 response', async () => {
    apiMocks.getProjectSessions.mockRejectedValue(new Error('forbidden'));
    renderTab(9);
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/加载会话失败|Failed to load sessions/);
  });
});
