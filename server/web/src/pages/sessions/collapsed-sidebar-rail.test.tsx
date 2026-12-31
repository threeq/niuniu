import React from 'react';
import { render, screen, fireEvent, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { Project, Session } from '@/types/api';
import { makeSession } from '@/test/session-fixture';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';

const routerMock = vi.hoisted(() => ({
  pathname: '/sessions',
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

const projectsMock = vi.hoisted(() => ({
  projects: [] as Project[],
  isLoading: false,
}));

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({
    projects: projectsMock.projects,
    isLoading: projectsMock.isLoading,
  }),
}));

const sessionsMock = vi.hoisted(() => ({
  sessions: [] as Session[],
}));

vi.mock('@/lib/hooks/use-sessions', () => ({
  useSessions: () => ({ sessions: sessionsMock.sessions, isLoading: false }),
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
    main_session_id: 100 + id,
    status: 'active',
    settings: {},
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeProject(id: number, name: string, overrides: Partial<Project> = {}): Project {
  return {
    id,
    name,
    description: null,
    status: 'active',
    color: null,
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
    routerMock.pathname = '/sessions';
    botsMock.bots = [];
    botsMock.isLoading = false;
    projectsMock.projects = [];
    projectsMock.isLoading = false;
    sessionsMock.sessions = [];
    useWorkspacePanelStore.setState({ isSidebarOpen: false });
  });

  it('keeps the expand button working without a new-session button', async () => {
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    expect(screen.queryByRole('button', { name: '新建会话' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '新建' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '展开侧边栏' }));
    expect(useWorkspacePanelStore.getState().isSidebarOpen).toBe(true);
  });

  it('renders all bot and project icons and highlights active routes', async () => {
    routerMock.pathname = '/bots/3';
    botsMock.bots = [makeBot(1, '运营助手'), makeBot(3, '客服 Bot')];
    projectsMock.projects = [
      makeProject(2, 'Beta 项目', { color: 'emerald' }),
      makeProject(1, 'Alpha 项目', { color: 'amber' }),
    ];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    const bot1 = screen.getByTestId('collapsed-bot-entry-1');
    const bot3 = screen.getByTestId('collapsed-bot-entry-3');
    const project1 = screen.getByTestId('collapsed-project-entry-1');
    const project2 = screen.getByTestId('collapsed-project-entry-2');

    expect(bot1).toHaveAttribute('aria-label', '运营助手');
    expect(bot3).toHaveAttribute('aria-label', '客服 Bot');
    expect(bot3).toHaveAttribute('data-active', 'true');
    expect(bot1).not.toHaveAttribute('data-active');
    expect(project1).toHaveAttribute('aria-label', 'Alpha 项目');
    expect(project2).toHaveAttribute('aria-label', 'Beta 项目');
    expect(screen.getByTestId('collapsed-sidebar-divider')).toBeInTheDocument();

    // Projects are listed alphabetically.
    const icons = screen.getByTestId('collapsed-sidebar-icons');
    const projectButtons = within(icons)
      .getAllByTestId(/^collapsed-project-entry-/)
      .map((el) => el.getAttribute('aria-label'));
    expect(projectButtons).toEqual(['Alpha 项目', 'Beta 项目']);

    // Active project route highlights the matching project icon.
    expect(project1).not.toHaveAttribute('data-active');
  });

  it('highlights the project matching the current project route', async () => {
    routerMock.pathname = '/projects/2';
    projectsMock.projects = [makeProject(1, 'Alpha 项目'), makeProject(2, 'Beta 项目')];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    expect(screen.getByTestId('collapsed-project-entry-2')).toHaveAttribute('data-active', 'true');
    expect(screen.getByTestId('collapsed-project-entry-1')).not.toHaveAttribute('data-active');
  });

  it('navigates to a bot page and a project page when icons are clicked', async () => {
    botsMock.bots = [makeBot(1, '运营助手'), makeBot(2, '客服 Bot')];
    projectsMock.projects = [makeProject(7, '钳子AI')];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    fireEvent.click(screen.getByTestId('collapsed-bot-entry-2'));
    expect(routerMock.navigate).toHaveBeenCalledWith({ to: '/bots/$id', params: { id: '2' } });

    fireEvent.click(screen.getByTestId('collapsed-project-entry-7'));
    expect(routerMock.navigate).toHaveBeenCalledWith({ to: '/projects/$id', params: { id: '7' } });
  });

  it('opens the bot task list on hover and navigates when a task is clicked', async () => {
    botsMock.bots = [makeBot(1, '运营助手'), makeBot(2, '客服 Bot')];
    sessionsMock.sessions = [
      makeSession({
        id: '10',
        session_id: 10,
        bot_id: 1,
        title: '旧任务',
        status: 'done',
        last_activity_at: '2026-12-20T01:00:00Z',
      }),
      makeSession({
        id: '11',
        session_id: 11,
        bot_id: 1,
        title: '新任务',
        status: 'running',
        last_activity_at: '2026-12-20T05:00:00Z',
      }),
      makeSession({
        id: '20',
        session_id: 20,
        bot_id: 2,
        title: '其他 Bot 的任务',
        status: 'queued',
        last_activity_at: '2026-12-20T06:00:00Z',
      }),
      makeSession({
        id: '30',
        session_id: 30,
        bot_id: 1,
        project_id: 5,
        kind: 'main',
        title: '主对话',
      }),
    ];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    expect(screen.queryByTestId('collapsed-bot-popover-1')).not.toBeInTheDocument();

    fireEvent.mouseEnter(screen.getByTestId('collapsed-bot-item-1'));

    const popover = screen.getByTestId('collapsed-bot-popover-1');
    expect(popover).toHaveTextContent('运营助手');
    expect(popover).toHaveTextContent('主对话');
    expect(within(popover).getByTestId('collapsed-session-row-11')).toBeInTheDocument();
    expect(within(popover).getByTestId('collapsed-session-row-10')).toBeInTheDocument();
    expect(within(popover).queryByTestId('collapsed-session-row-20')).not.toBeInTheDocument();
    expect(within(popover).queryByTestId('collapsed-session-row-30')).not.toBeInTheDocument();

    // Sorted by recent activity.
    const rows = within(popover)
      .getAllByTestId(/^collapsed-session-row-/)
      .map((el) => el.getAttribute('data-testid'));
    expect(rows).toEqual(['collapsed-session-row-11', 'collapsed-session-row-10']);

    fireEvent.click(within(popover).getByTestId('collapsed-session-row-11'));
    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '11' },
    });
    expect(screen.queryByTestId('collapsed-bot-popover-1')).not.toBeInTheDocument();
  });

  it('shows the main conversation entry and an empty state for bots without tasks', async () => {
    botsMock.bots = [makeBot(4, '空闲 Bot')];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    fireEvent.mouseEnter(screen.getByTestId('collapsed-bot-item-4'));
    const popover = screen.getByTestId('collapsed-bot-popover-4');
    expect(popover).toHaveTextContent('暂无任务');

    fireEvent.click(within(popover).getByTestId('collapsed-bot-main-entry'));
    expect(routerMock.navigate).toHaveBeenCalledWith({ to: '/bots/$id', params: { id: '4' } });
  });

  it('opens the bot popover on keyboard focus and closes on blur', async () => {
    botsMock.bots = [makeBot(1, '运营助手')];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    const entry = screen.getByTestId('collapsed-bot-entry-1');
    fireEvent.focus(entry);
    expect(screen.getByTestId('collapsed-bot-popover-1')).toBeInTheDocument();

    fireEvent.blur(entry);
    expect(screen.queryByTestId('collapsed-bot-popover-1')).not.toBeInTheDocument();
  });

  it('opens the project task list on hover and navigates when a task is clicked', async () => {
    projectsMock.projects = [makeProject(1, '钳子AI', { color: 'emerald' }), makeProject(2, 'PG migration')];
    sessionsMock.sessions = [
      makeSession({
        id: '40',
        session_id: 40,
        project_id: 1,
        title: '项目任务 A',
        status: 'needs_review',
        last_activity_at: '2026-12-20T02:00:00Z',
      }),
      makeSession({
        id: '41',
        session_id: 41,
        project_id: 2,
        title: '别的项目任务',
        status: 'done',
        last_activity_at: '2026-12-20T03:00:00Z',
      }),
    ];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    fireEvent.mouseEnter(screen.getByTestId('collapsed-project-item-1'));
    const popover = screen.getByTestId('collapsed-project-popover-1');
    expect(popover).toHaveTextContent('钳子AI');
    expect(within(popover).getByTestId('collapsed-session-row-40')).toBeInTheDocument();
    expect(within(popover).queryByTestId('collapsed-session-row-41')).not.toBeInTheDocument();

    fireEvent.click(within(popover).getByTestId('collapsed-session-row-40'));
    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '40' },
    });
    expect(screen.queryByTestId('collapsed-project-popover-1')).not.toBeInTheDocument();
  });

  it('keeps the popover open while moving into it and closes when leaving', async () => {
    botsMock.bots = [makeBot(1, '运营助手')];
    sessionsMock.sessions = [
      makeSession({ id: '10', session_id: 10, bot_id: 1, title: '任务', status: 'running' }),
    ];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    const item = screen.getByTestId('collapsed-bot-item-1');
    fireEvent.mouseEnter(item);
    const popover = screen.getByTestId('collapsed-bot-popover-1');

    // Pointer moves from the icon into the popover: mouseleave carries the
    // popover element as relatedTarget, so the popover must stay open.
    fireEvent.mouseLeave(item, { relatedTarget: popover });
    expect(screen.getByTestId('collapsed-bot-popover-1')).toBeInTheDocument();

    fireEvent.mouseLeave(item);
    expect(screen.queryByTestId('collapsed-bot-popover-1')).not.toBeInTheDocument();
  });

  it('closes the popover when the pointer leaves it', async () => {
    botsMock.bots = [makeBot(1, '运营助手')];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    fireEvent.mouseEnter(screen.getByTestId('collapsed-bot-item-1'));
    const popover = screen.getByTestId('collapsed-bot-popover-1');

    fireEvent.mouseLeave(popover, { relatedTarget: document.body });
    expect(screen.queryByTestId('collapsed-bot-popover-1')).not.toBeInTheDocument();
  });

  it('switches popovers when moving between icons', async () => {
    botsMock.bots = [makeBot(1, '运营助手'), makeBot(2, '客服 Bot')];
    projectsMock.projects = [makeProject(7, '钳子AI')];
    const CollapsedSidebarRail = await importRail();
    renderRail(<CollapsedSidebarRail />);

    fireEvent.mouseEnter(screen.getByTestId('collapsed-bot-item-1'));
    expect(screen.getByTestId('collapsed-bot-popover-1')).toBeInTheDocument();

    fireEvent.mouseLeave(screen.getByTestId('collapsed-bot-item-1'));
    fireEvent.mouseEnter(screen.getByTestId('collapsed-project-item-7'));
    expect(screen.queryByTestId('collapsed-bot-popover-1')).not.toBeInTheDocument();
    expect(screen.getByTestId('collapsed-project-popover-7')).toBeInTheDocument();
  });
});
