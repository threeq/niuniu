import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ProjectDetailPage } from './project-detail-page';
import * as apiModule from '@/lib/api';

vi.mock('../project/sessions-tab', () => ({
  ProjectSessionsTab: () => <div data-testid="sessions-tab" />,
}));

vi.mock('../project/memory-tab', () => ({
  ProjectMemoryTab: () => <div data-testid="memory-tab" />,
}));

vi.mock('../project/settings-tab', () => ({
  ProjectSettingsTab: ({ initialSection }: { initialSection?: string }) => (
    <div data-testid="settings-tab" data-section={initialSection ?? ''} />
  ),
}));

function withQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

describe('ProjectDetailPage', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(apiModule.api, 'get').mockResolvedValue({
      id: 1,
      name: 'Demo',
      owner: { type: 'user', id: 1 },
    } as any);
  });

  it('exposes 会话, 资源与配置 and 记忆 tabs and defaults to 会话', async () => {
    render(withQuery(<ProjectDetailPage projectId="1" />));

    expect(await screen.findByTestId('sessions-tab')).toBeInTheDocument();
    expect(screen.queryByTestId('settings-tab')).not.toBeInTheDocument();
    expect(screen.queryByTestId('memory-tab')).not.toBeInTheDocument();

    const tabs = screen.getAllByRole('button');
    expect(tabs.map((b) => b.textContent)).toEqual(['会话', '资源与配置', '记忆']);
    expect(screen.queryByRole('button', { name: '看板' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '经验库' })).not.toBeInTheDocument();
  });

  it('redirects the legacy ?tab=kanban deep link to the default 会话 tab', async () => {
    render(withQuery(<ProjectDetailPage projectId="1" initialTab="kanban" />));

    expect(await screen.findByTestId('sessions-tab')).toBeInTheDocument();
    expect(screen.queryByTestId('settings-tab')).not.toBeInTheDocument();
  });

  it('opens the 记忆 tab for ?tab=memory and switches between tabs', async () => {
    const user = userEvent.setup();
    render(withQuery(<ProjectDetailPage projectId="1" initialTab="memory" />));

    expect(await screen.findByTestId('memory-tab')).toBeInTheDocument();
    expect(screen.queryByTestId('settings-tab')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '会话' }));
    expect(await screen.findByTestId('sessions-tab')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '资源与配置' }));
    expect(await screen.findByTestId('settings-tab')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '记忆' }));
    expect(await screen.findByTestId('memory-tab')).toBeInTheDocument();
  });

  it('forwards the settings deep-link section to ProjectSettingsTab', async () => {
    render(withQuery(<ProjectDetailPage projectId="1" initialSettingsSection="board" />));
    await waitFor(() =>
      expect(screen.getByTestId('settings-tab')).toHaveAttribute('data-section', 'board'),
    );
  });
});
