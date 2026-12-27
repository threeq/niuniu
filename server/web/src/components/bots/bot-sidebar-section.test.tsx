import React from 'react';
import { render, screen, fireEvent, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot, BotTask } from '@/types/bot';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';

const routerMock = vi.hoisted(() => ({
  pathname: '/workspaces',
  navigate: vi.fn(),
}));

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

const dataMock = vi.hoisted(() => ({
  bots: [] as Bot[],
  tasksByBot: {} as Record<string, BotTask[]>,
}));

vi.mock('@/lib/hooks/use-bots', () => {
  const m = () => ({ mutateAsync: vi.fn(), isPending: false });
  return {
    useBots: () => ({ data: dataMock.bots, isLoading: false }),
    useBotTasks: (botId: number | string) => ({
      data: dataMock.tasksByBot[String(botId)] ?? [],
      isLoading: false,
    }),
    useBotProjects: () => ({ data: [] }),
    useCreateBot: m,
    useUpdateBot: m,
    useDeleteBot: m,
    useAddBotProject: m,
    useRemoveBotProject: m,
    useSetBotDefaultProject: m,
    useCreateBotTask: m,
    useUpdateBotTask: m,
    useDeleteBotTask: m,
  };
});

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({ projects: [], isLoading: false }),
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

function makeTask(id: number, title: string, overrides: Partial<BotTask> = {}): BotTask {
  return {
    id,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 1,
    project_id: null,
    issue_id: null,
    workspace_id: 10 + id,
    task_type: 'agent',
    title,
    status: 'queued',
    source: 'user',
    source_ref: '',
    created_by: 1,
    bot_run_id: null,
    last_activity_at: '2026-12-20T00:00:00Z',
    archived_at: null,
    metadata: {},
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

async function importSection() {
  const mod = await import('./bot-sidebar-section');
  return mod.BotSidebarSection;
}

function renderSection(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotSidebarSection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.clear();
    useAuthStore.setState({ user: null });
    useOrgStore.setState({ myOrgs: [] });
    routerMock.pathname = '/workspaces';
    dataMock.bots = [
      makeBot(1, '运营助手'),
      makeBot(2, '客服 Bot'),
    ];
    dataMock.tasksByBot = {
      '1': [
        makeTask(11, 'older-agent', { last_activity_at: '2026-12-01T00:00:00Z' }),
        makeTask(12, 'recent-terminal', {
          task_type: 'terminal',
          status: 'running',
          last_activity_at: '2026-12-10T00:00:00Z',
        }),
        makeTask(13, 'newest-agent', { last_activity_at: '2026-12-05T00:00:00Z' }),
      ],
      '2': [],
    };
  });

  it('renders the bot group with main conversation pinned before the sorted task list', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    expect(screen.getByTestId('bot-sidebar-section')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '运营助手' })).toHaveAttribute('href', '/bots/1');
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /主对话/ })).toHaveAttribute('href', '/bots/1');
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toHaveAttribute(
      'href',
      '/bots/1/tasks/13',
    );

    const html = document.body.innerHTML;
    const mainIdx = html.indexOf('主对话');
    const newestIdx = html.indexOf('newest-agent');
    const recentIdx = html.indexOf('recent-terminal');
    const olderIdx = html.indexOf('older-agent');
    expect(mainIdx).toBeGreaterThan(-1);
    // Recent-activity order: recent-terminal (Dec 10) → newest-agent (Dec 5) → older-agent (Dec 1).
    expect(recentIdx).toBeGreaterThan(mainIdx);
    expect(newestIdx).toBeGreaterThan(recentIdx);
    expect(olderIdx).toBeGreaterThan(newestIdx);
  });

  it('filters tasks by type using the all/agent/terminal toggle', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /older-agent/ })).toBeInTheDocument();
    fireEvent.click(within(bot1).getByRole('button', { name: 'Terminal' }));
    expect(within(bot1).queryByRole('link', { name: /older-agent/ })).not.toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /newest-agent/ })).not.toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /recent-terminal/ })).toBeInTheDocument();

    fireEvent.click(within(bot1).getByRole('button', { name: /^全部/ }));
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toBeInTheDocument();
  });

  it('opens the create-session dialog from the new bot button', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    fireEvent.click(screen.getByRole('button', { name: '新建 Bot' }));
    expect(screen.getByRole('heading', { name: '创建 Bot' })).toBeInTheDocument();
  });

  it('opens the task creation dialog from a bot task header', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    fireEvent.click(screen.getAllByRole('button', { name: '新建任务' })[0]);
    expect(screen.getByRole('heading', { name: '新建任务' })).toBeInTheDocument();
  });

  it('collapses and expands a bot group', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /主对话/ })).toBeInTheDocument();
    fireEvent.click(within(bot1).getByRole('button', { name: '收起 Bot' }));
    expect(within(bot1).queryByRole('link', { name: /主对话/ })).not.toBeInTheDocument();
  });

  it('shows one aggregated code-change badge per task when the workspace has changes', async () => {
    dataMock.tasksByBot = {
      '1': [
        makeTask(21, 'dirty-task', { task_type: 'agent', status: 'running', changes_count: 4, ahead_count: 2 }),
        makeTask(22, 'clean-task', { task_type: 'agent', status: 'queued', changes_count: 0 }),
      ],
      '2': [],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const bot1 = screen.getByTestId('bot-item-1');
    const dirtyLink = within(bot1).getByRole('link', { name: /dirty-task/ });
    const badge = within(dirtyLink).getByTestId('bot-task-changes');
    expect(badge).toHaveAttribute('title', '4 个未提交代码变更');
    expect(badge).toHaveTextContent('4 变更');
    expect(within(dirtyLink).getByText('运行中')).toBeInTheDocument();
    // A clean task shows no change indicator.
    const cleanLink = within(bot1).getByRole('link', { name: /clean-task/ });
    expect(within(cleanLink).queryByTestId('bot-task-changes')).not.toBeInTheDocument();
  });

  it('persists the selected type/status/archived filters per Bot', async () => {
    const BotSidebarSection = await importSection();
    const first = renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    fireEvent.click(within(bot1).getByRole('button', { name: 'Terminal' }));
    fireEvent.click(within(bot1).getByRole('button', { name: /^显示已归档任务/ }));
    first.unmount();

    renderSection(<BotSidebarSection />);
    const remounted = screen.getByTestId('bot-item-1');
    expect(within(remounted).getByRole('button', { name: 'Terminal' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    expect(within(remounted).getByRole('button', { name: /^隐藏已归档任务/ })).toBeInTheDocument();
  });

  it('combines multiple persisted status filters', async () => {
    window.localStorage.setItem(
      'niuniu.botSidebarTaskFilters.v1:1',
      JSON.stringify({ typeFilter: 'all', statusFilters: ['running', 'done'], includeArchived: false }),
    );
    dataMock.tasksByBot['1'] = [
      makeTask(21, 'done-task', { status: 'done' }),
      makeTask(22, 'running-task', { status: 'running' }),
      makeTask(23, 'queued-task', { status: 'queued' }),
    ];
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /running-task/ })).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /done-task/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /queued-task/ })).not.toBeInTheDocument();
  });

  it('groups personal and shared organization bots by owner', async () => {
    useAuthStore.setState({
      user: { id: 1, username: 'u1', display_name: 'User 1', role: 'member' },
    });
    useOrgStore.setState({
      myOrgs: [
        {
          id: 10,
          slug: 'acme',
          name: 'Acme',
          description: '',
          created_at: '',
          updated_at: '',
          role: 'member',
        },
      ],
    });
    dataMock.bots = [
      makeBot(1, '个人 Bot', { owner_type: 'user', owner_id: 1 }),
      makeBot(3, '组织 Bot', { owner_type: 'org', owner_id: 10 }),
    ];
    dataMock.tasksByBot = { '1': [], '3': [] };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    expect(screen.getByText('个人')).toBeInTheDocument();
    expect(screen.getByText('Acme')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '个人 Bot' })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByRole('link', { name: '组织 Bot' })).toHaveAttribute('href', '/bots/3');
  });

  it('shows the empty state with a create action when there are no bots', async () => {
    dataMock.bots = [];
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    expect(screen.getByText('还没有 Bot')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '创建 Bot' }));
    expect(screen.getByRole('heading', { name: '创建 Bot' })).toBeInTheDocument();
  });
});
