import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';

const routerMock = vi.hoisted(() => ({
  pathname: '/workspaces',
  navigate: vi.fn(),
}));

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => routerMock.navigate,
  useRouterState: ({
    select,
  }: {
    select?: (s: { location: { pathname: string } }) => unknown;
  }) => {
    const state = { location: { pathname: routerMock.pathname } };
    return select ? select(state) : state;
  },
}));

const botsMock = vi.hoisted(() => ({
  bots: [] as Bot[],
  isLoading: false,
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBots: () => ({ data: botsMock.bots, isLoading: botsMock.isLoading }),
}));

function makeBot(id: number, name: string, overrides: Partial<Bot> = {}): Bot {
  return {
    id,
    owner_type: 'user',
    owner_id: 1,
    name,
    description: '',
    avatar: '',
    default_project_id: null,
    main_workspace_id: 100 + id,
    status: 'active',
    settings: {},
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

async function importRail() {
  const mod = await import('./collapsed-sidebar-rail');
  return mod.CollapsedSidebarRail;
}

function renderRail(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('CollapsedSidebarRail', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    routerMock.pathname = '/workspaces';
    botsMock.bots = [];
    botsMock.isLoading = false;
    useWorkspacePanelStore.setState({ isSidebarOpen: false });
  });

  it('removes the new-session button and keeps the expand button working', async () => {
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    expect(screen.queryByRole('button', { name: '新建会话' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '新建' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '展开侧边栏' }));
    expect(useWorkspacePanelStore.getState().isSidebarOpen).toBe(true);
  });

  it('navigates to the first active bot main conversation from the bot entry', async () => {
    botsMock.bots = [
      makeBot(1, '暂停 Bot', { status: 'paused' }),
      makeBot(2, '运营助手', { status: 'active' }),
    ];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    const entry = screen.getByTestId('collapsed-bot-entry');
    expect(entry).toHaveAttribute('aria-label', 'Bot 入口');
    expect(entry).toHaveAttribute('title', '运营助手');
    fireEvent.click(entry);
    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/bots/$id',
      params: { id: '2' },
    });
  });

  it('prefers the active bot from the current bots route', async () => {
    routerMock.pathname = '/bots/3/tasks/9';
    botsMock.bots = [
      makeBot(1, '运营助手'),
      makeBot(3, '客服 Bot'),
    ];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    const entry = screen.getByTestId('collapsed-bot-entry');
    expect(entry).toHaveAttribute('title', '客服 Bot');
    fireEvent.click(entry);
    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/bots/$id',
      params: { id: '3' },
    });
  });

  it('expands the sidebar when no bots are available', async () => {
    botsMock.bots = [];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    const entry = screen.getByTestId('collapsed-bot-entry');
    expect(entry).toHaveAttribute('aria-label', 'Bot 入口');
    fireEvent.click(entry);
    expect(routerMock.navigate).not.toHaveBeenCalled();
    expect(useWorkspacePanelStore.getState().isSidebarOpen).toBe(true);
  });
});
