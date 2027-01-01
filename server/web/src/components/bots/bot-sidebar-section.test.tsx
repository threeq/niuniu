import React from 'react';
import { render, screen, fireEvent, within, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';
import { makeSession } from '@/test/session-fixture';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';

const routerMock = vi.hoisted(() => ({
  pathname: '/sessions',
  navigate: vi.fn(),
  linkClicks: [] as string[],
}));

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    params,
    className,
    title,
    onClick,
    ...rest
  }: {
    children: React.ReactNode;
    to?: string;
    params?: Record<string, string | number>;
    className?: string;
    title?: string;
  } & React.AnchorHTMLAttributes<HTMLAnchorElement>) => {
    const href =
      to && params
        ? Object.entries(params).reduce((acc, [k, v]) => acc.replace(`$${k}`, String(v)), to)
        : to ?? '#';
    return (
      <a
        href={href}
        className={className}
        title={title}
        onClick={(e) => {
          onClick?.(e);
          if (e.defaultPrevented) return;
          e.preventDefault();
          routerMock.linkClicks.push(href);
        }}
        {...rest}
      >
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

const nodeDataMock = vi.hoisted(() => ({
  nodes: [] as import('@/types/node').NodeInfo[],
}));

vi.mock('@/lib/hooks/use-nodes', () => ({
  useNodes: () => ({
    data: nodeDataMock.nodes,
    isLoading: false,
    isError: false,
    error: null,
    refetch: vi.fn(),
  }),
}));

const dataMock = vi.hoisted(() => ({
  bots: [] as Bot[],
  tasksByBot: {} as Record<string, Session[]>,
  includeArchivedByBot: {} as Record<string, boolean>,
  groups: [] as import('@/types/bot').BotGroup[],
  botGroups: {} as Record<string, import('@/types/bot').BotGroup[]>,
  groupMembers: {} as Record<string, import('@/types/bot').BotGroupMember[]>,
  addMember: vi.fn(),
  removeMember: vi.fn(),
  createGroup: vi.fn(),
  deleteGroup: vi.fn(),
  isError: false,
  error: null as Error | null,
  refetch: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => {
  const m = () => ({ mutateAsync: vi.fn(), isPending: false });
  const preview = {
    mutate: vi.fn(),
    reset: vi.fn(),
    isPending: false,
    isError: false,
    data: undefined,
  };
  return {
    usePreviewBotTaskSceneSelection: () => preview,
    useAccessibleScenes: () => ({ data: [], isLoading: false, isError: false }),
    useBots: () => ({ data: dataMock.bots, isLoading: false }),
    useBotTasks: (
      botId: number | string,
      options: { includeArchived?: boolean } = {},
    ) => {
      const key = String(botId);
      dataMock.includeArchivedByBot[key] = options.includeArchived === true;
      const all = dataMock.tasksByBot[key] ?? [];
      return {
        data: options.includeArchived ? all : all.filter((task) => task.status !== 'archived'),
        isLoading: false,
      };
    },
    useBotProjects: () => ({ data: [] }),
    useBotGroups: () => ({
      data: dataMock.groups,
      isLoading: false,
      isError: dataMock.isError,
      error: dataMock.error,
      refetch: dataMock.refetch,
    }),
    useBotGroupsForBot: (botId: number | string | undefined) => ({
      data: dataMock.botGroups[String(botId)] ?? [],
      isLoading: false,
      isError: false,
      error: null,
      refetch: vi.fn(),
    }),
    useBotGroupMembership: (groups: Array<{ id: number }> | undefined) => {
      const groupIdsByBot = new Map<number, number[]>();
      const botIdsByGroup = new Map<number, number[]>();
      for (const group of groups ?? []) {
        const members = dataMock.groupMembers[String(group.id)] ?? [];
        botIdsByGroup.set(group.id, members.map((mb) => mb.bot_id));
        for (const mb of members) {
          const prev = groupIdsByBot.get(mb.bot_id);
          if (prev) prev.push(group.id);
          else groupIdsByBot.set(mb.bot_id, [group.id]);
        }
      }
      return { groupIdsByBot, botIdsByGroup, isLoading: false };
    },
    useAddBotGroupMember: () => ({ mutateAsync: dataMock.addMember, isPending: false }),
    useRemoveBotGroupMember: () => ({ mutateAsync: dataMock.removeMember, isPending: false }),
    useCreateBotGroup: () => ({ mutateAsync: dataMock.createGroup, isPending: false }),
    useUpdateBotGroup: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useDeleteBotGroup: () => ({ mutateAsync: dataMock.deleteGroup, isPending: false }),
    useBotGroupMembers: () => ({ data: [], isLoading: false }),
    useBotGroupMessages: () => ({ data: [], isLoading: false }),
    useSendBotGroupMessage: m,
    useRetryBotGroupDelivery: m,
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
    main_session_id: 100 + id,
    status: 'active',
    settings: {},
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeTask(id: number, title: string, overrides: Partial<Session> = {}): Session {
  return makeSession({
    id: String(id),
    session_id: 10 + id,
    bot_id: 1,
    project_id: null,
    kind: 'agent',
    title,
    name: title,
    status: 'queued',
    source: 'user',
    created_by: 1,
    last_activity_at: '2026-12-20T00:00:00Z',
    ...overrides,
  });
}

async function importSection() {
  const mod = await import('./bot-sidebar-section');
  return mod.BotSidebarSection;
}

function renderSection(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

async function openBotMenu(bot: HTMLElement) {
  const user = userEvent.setup();
  const trigger = within(bot).getByRole('button', { name: 'Bot 操作' });
  await user.click(trigger);
  return screen.findByRole('menu');
}

function getSearchToggle(bot: HTMLElement) {
  return within(bot).getByRole('button', { name: '搜索任务' });
}

function getFilters(bot: HTMLElement) {
  return within(bot).getByTestId(/bot-task-filters-/);
}

async function openFilters(bot: HTMLElement) {
  return getFilters(bot);
}

describe('BotSidebarSection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    routerMock.linkClicks = [];
    window.localStorage.clear();
    useAuthStore.setState({ user: null });
    useOrgStore.setState({ myOrgs: [] });
    nodeDataMock.nodes = [];
    dataMock.groups = [];
    dataMock.botGroups = {};
    dataMock.groupMembers = {};
    dataMock.includeArchivedByBot = {};
    dataMock.isError = false;
    dataMock.error = null;
    dataMock.refetch.mockResolvedValue({ data: dataMock.groups });
    dataMock.createGroup.mockResolvedValue(makeGroup(7, '新讨论组'));
    dataMock.deleteGroup.mockResolvedValue(undefined);
    // Active bot 1 is expanded by default so existing task-list assertions
    // exercise the expanded group.
    routerMock.pathname = '/bots/1';
    dataMock.bots = [
      makeBot(1, '运营助手'),
      makeBot(2, '客服 Bot'),
    ];
    dataMock.tasksByBot = {
      '1': [
        makeTask(11, 'older-agent', { last_activity_at: '2026-12-01T00:00:00Z' }),
        makeTask(12, 'recent-terminal', {
          kind: 'terminal',
          status: 'running',
          last_activity_at: '2026-12-10T00:00:00Z',
        }),
        makeTask(13, 'newest-agent', { last_activity_at: '2026-12-05T00:00:00Z' }),
      ],
      '2': [],
    };
  });

  it('renders the bot group with main conversation pinned before the sorted single-line task list', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    expect(screen.getByTestId('bot-sidebar-section')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /运营助手/ })).toHaveAttribute('href', '/bots/1');
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /主对话/ })).toHaveAttribute('href', '/bots/1');
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toHaveAttribute(
      'href',
      '/sessions/13',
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

  it('shows the task id next to the title with the full title in the hover hint', async () => {
    routerMock.pathname = '/sessions/13';
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');

    const activeRow = within(bot1).getByTestId('bot-task-row-13');
    expect(within(activeRow).getByTestId('bot-task-id-13')).toHaveTextContent('#13');
    expect(within(activeRow).getByTestId('bot-task-id-13').className).toContain('shrink-0');
    expect(activeRow).toHaveTextContent('newest-agent');
    expect(activeRow).toHaveAttribute('title', '#13 newest-agent');
    expect(activeRow).toHaveAttribute('aria-current', 'page');

    const otherRow = within(bot1).getByTestId('bot-task-row-12');
    expect(within(otherRow).getByTestId('bot-task-id-12')).toHaveTextContent('#12');
    expect(otherRow).toHaveTextContent('recent-terminal');
    expect(otherRow).toHaveAttribute('title', '#12 recent-terminal');
    expect(otherRow).toHaveAttribute('href', '/sessions/12');
  });

  it('shows concise bot row subtitle and status dot', async () => {
    dataMock.bots = [
      makeBot(1, '运营助手', { description: '负责日常运营的任务助理' }),
      makeBot(2, '暂停的 Bot', { status: 'paused' }),
      makeBot(3, '有任务的 Bot'),
    ];
    dataMock.tasksByBot = {
      '1': [],
      '2': [],
      '3': [makeTask(31, 'active-task', { status: 'running' })],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    expect(screen.getByText('负责日常运营的任务助理')).toBeInTheDocument();
    expect(screen.getByText('已暂停')).toBeInTheDocument();
    expect(screen.getByText('1 个工作')).toBeInTheDocument();
    expect(screen.getByTestId('bot-status-dot-2')).toHaveAttribute('data-status', 'paused');
    expect(screen.getByTestId('bot-status-dot-1')).toHaveAttribute('data-status', 'active');
  });

  it('keeps row actions directly on the bot row with enlarged click targets and reveals them on hover/focus-within', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');

    const newTask = within(bot1).getByRole('button', { name: '新建任务' });
    const searchToggle = getSearchToggle(bot1);
    const menuButton = within(bot1).getByRole('button', { name: 'Bot 操作' });
    expect(newTask).toBeInTheDocument();
    const actions = within(bot1).getByTestId('bot-row-actions-1');
    expect(actions.className).toContain('opacity-0');
    expect(actions.className).toContain('group-hover/botrow:opacity-100');
    expect(actions.className).toContain('group-focus-within/botrow:opacity-100');
    expect(actions).toContainElement(newTask);
    expect(actions).toContainElement(searchToggle);
    expect(actions).toContainElement(menuButton);

    for (const button of [newTask, searchToggle, menuButton]) {
      expect(button.className).toContain('h-7');
      expect(button.className).toContain('w-7');
      expect(button.querySelector('svg')).toHaveClass('h-4', 'w-4');
    }

    fireEvent.click(newTask);
    expect(screen.getByRole('heading', { name: '新建任务' })).toBeInTheDocument();
  });

  it('shows compact type/status filters inline with the main conversation row and toggles only the search input from the search button', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');

    // Type and status filters are always visible once the bot is expanded,
    // without opening any bordered search panel.
    const filters = within(bot1).getByTestId('bot-task-filters-1');
    const terminalFilter = within(filters).getByTestId('bot-task-type-filter-terminal');
    expect(terminalFilter).toHaveAccessibleName('Terminal');
    expect(terminalFilter).toHaveAttribute('title', 'Terminal');
    expect(terminalFilter.querySelector('svg')).toHaveClass('lucide-terminal');
    expect(terminalFilter).toHaveTextContent('');
    const agentFilter = within(filters).getByTestId('bot-task-type-filter-agent');
    expect(agentFilter).toHaveAccessibleName('Agent');
    expect(agentFilter).toHaveAttribute('title', 'Agent');
    expect(agentFilter.querySelector('svg')).toHaveClass('lucide-bot');
    expect(agentFilter).toHaveTextContent('');
    expect(within(filters).queryByRole('button', { name: '全部' })).not.toBeInTheDocument();
    expect(within(filters).getByTestId('bot-task-status-trigger-1')).toBeInTheDocument();
    expect(within(filters).queryByRole('textbox', { name: '搜索任务' })).not.toBeInTheDocument();
    expect(filters.className).not.toContain('border');

    // The main conversation link and the filters share a single row, with no
    // separate filter row above it consuming extra vertical space.
    const mainRow = within(filters).getByTestId('bot-main-conversation-row-1');
    expect(filters.children).toHaveLength(1);
    expect(filters.firstElementChild).toBe(mainRow);
    expect(mainRow.className).toContain('flex');
    expect(mainRow.className).toContain('items-center');
    expect(within(mainRow).getByRole('link', { name: /主对话/ })).toHaveAttribute('href', '/bots/1');
    expect(within(mainRow).queryByRole('button', { name: '全部' })).not.toBeInTheDocument();
    expect(within(mainRow).getByTestId('bot-task-type-filter-agent')).toBeInTheDocument();
    expect(within(mainRow).getByTestId('bot-task-type-filter-terminal')).toBeInTheDocument();
    expect(within(mainRow).getByTestId('bot-task-status-trigger-1')).toBeInTheDocument();

    const searchToggle = getSearchToggle(bot1);
    expect(searchToggle).toHaveAttribute('aria-expanded', 'false');

    fireEvent.click(searchToggle);
    const searchInput = await within(filters).findByRole('textbox', { name: '搜索任务' });
    // The search input expands above the main row and isn't part of it.
    expect(filters.children).toHaveLength(2);
    expect(filters.lastElementChild).toBe(mainRow);
    expect(mainRow.contains(searchInput)).toBe(false);
    expect(
      mainRow.compareDocumentPosition(searchInput) & Node.DOCUMENT_POSITION_PRECEDING,
    ).toBeTruthy();
    expect(within(filters).getByTestId('bot-task-type-filter-terminal')).toBeInTheDocument();
    expect(within(filters).getByTestId('bot-task-status-trigger-1')).toBeInTheDocument();
    expect(
      within(filters).queryByRole('button', { name: /已归档任务/ }),
    ).not.toBeInTheDocument();

    // Active search toggle stays highlighted/visible and only hides the input on second click.
    expect(searchToggle).toHaveAttribute('aria-expanded', 'true');
    expect(searchToggle.className).toContain('bg-brand-soft');
    expect(searchToggle.className).toContain('text-brand');
    expect(within(bot1).getByTestId('bot-row-actions-1').className).toContain('opacity-100');

    fireEvent.click(searchToggle);
    expect(within(filters).queryByRole('textbox', { name: '搜索任务' })).not.toBeInTheDocument();
    expect(filters.children).toHaveLength(1);
    expect(within(filters).getByTestId('bot-task-type-filter-terminal')).toBeInTheDocument();
    expect(searchToggle).toHaveAttribute('aria-expanded', 'false');
    expect(searchToggle.className).not.toContain('bg-brand-soft');

    const menu = await openBotMenu(bot1);
    // New task and search live directly on the row, never duplicated in the overflow menu.
    expect(within(menu).queryByRole('menuitem', { name: '新建任务' })).not.toBeInTheDocument();
    expect(within(menu).queryByRole('menuitem', { name: /搜索任务/ })).not.toBeInTheDocument();
    expect(within(menu).getByRole('menuitem', { name: '编辑 Bot' })).toBeInTheDocument();
    expect(within(menu).getByRole('menuitem', { name: '显示已归档任务' })).toBeInTheDocument();
  });

  it('makes the whole main conversation row clickable while filters stay independent', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    const mainRow = within(bot1).getByTestId('bot-main-conversation-row-1');
    const mainLink = within(mainRow).getByRole('link', { name: /主对话/ });
    const agentFilter = within(mainRow).getByTestId('bot-task-type-filter-agent');
    const terminalFilter = within(mainRow).getByTestId('bot-task-type-filter-terminal');
    const statusTrigger = within(mainRow).getByTestId('bot-task-status-trigger-1');

    // The active highlight covers the entire row (link + filter controls), not
    // just the link text region.
    expect(mainRow.className).toContain('bg-brand-soft');
    expect(mainRow.className).toContain('rounded-md');
    expect(mainRow.className).toContain('transition-colors');
    expect(mainRow).toHaveAttribute('data-active', 'true');
    expect(mainRow).toContainElement(agentFilter);
    expect(mainRow).toContainElement(statusTrigger);

    // The link grows to fill all space left of the filters, keeps its active
    // text styling, but no longer paints a partial background of its own.
    expect(mainLink.className).toContain('flex-1');
    expect(mainLink.className).toContain('min-w-0');
    expect(mainLink.className).not.toContain('shrink-0');
    expect(mainLink.className).toContain('text-brand');
    expect(mainLink.className).not.toContain('bg-brand-soft');
    expect(mainLink).toHaveAttribute('aria-current', 'page');

    // Filters are non-growing siblings placed after the link, never inside it.
    const filtersContainer = mainLink.nextElementSibling as HTMLElement;
    expect(filtersContainer).toBeTruthy();
    expect(filtersContainer.className).toContain('shrink-0');
    expect(filtersContainer.className).not.toContain('flex-1');
    expect(mainLink.contains(agentFilter)).toBe(false);
    expect(mainLink.contains(terminalFilter)).toBe(false);
    expect(mainLink.contains(statusTrigger)).toBe(false);

    // Clicking the link (covering the row's blank space) navigates to the main conversation.
    fireEvent.click(mainLink);
    expect(routerMock.linkClicks).toEqual(['/bots/1']);

    // Clicking filter controls keeps them independent and never triggers navigation.
    fireEvent.click(agentFilter);
    expect(agentFilter).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(terminalFilter);
    expect(terminalFilter).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(statusTrigger);
    expect(routerMock.linkClicks).toEqual(['/bots/1']);
  });

  it('shows the main conversation activity status and keeps the row clickable with independent filters', async () => {
    dataMock.bots = [
      makeBot(1, '运行中 Bot', { main_session_status: 'running' }),
      makeBot(2, '待子任务 Bot', { main_session_status: 'needs_review' }),
      makeBot(3, '待人工审核 Bot', { main_session_status: 'needs_review' }),
      makeBot(4, '空闲 Bot', { main_session_status: 'needs_review' }),
      makeBot(5, '静置 Bot', { main_session_status: 'attention' }),
      makeBot(6, 'Agent 运行中 Bot', {
        main_session_status: 'needs_review',
        agent_status: 'running',
      }),
    ];
    dataMock.tasksByBot = {
      '1': [makeTask(11, 'waiting-human', { status: 'waiting_human' })],
      '2': [makeTask(21, 'running-task', { status: 'running' })],
      '3': [
        makeTask(31, 'waiting-human-task', { status: 'waiting_human' }),
        makeTask(32, 'attention-task', { status: 'attention' }),
      ],
      '4': [],
      '5': [
        makeTask(51, 'done-task', { status: 'done' }),
        makeTask(52, 'failed-task', { status: 'failed' }),
        makeTask(53, 'cancelled-task', { status: 'cancelled' }),
        makeTask(54, 'archived-task', { status: 'archived' }),
      ],
      '6': [],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const bot1 = screen.getByTestId('bot-item-1');
    const runningStatus = within(bot1).getByTestId('bot-main-status-1');
    expect(runningStatus).toHaveTextContent('运行中');
    expect(runningStatus).toHaveAttribute('data-state', 'running');
    expect(runningStatus).toHaveAttribute('aria-label', '运行中');
    expect(runningStatus).toHaveAttribute('title', '运行中');
    expect(runningStatus.className).toContain('text-info');
    expect(runningStatus.querySelector('svg')).toHaveClass('animate-spin');

    // Running main session still wins over a waiting-human subtask, the
    // whole-row link stays clickable and filter clicks do not navigate.
    const mainLink = within(bot1).getByRole('link', { name: /主对话/ });
    expect(mainLink).toHaveAttribute('href', '/bots/1');
    expect(mainLink).toContainElement(runningStatus);
    fireEvent.click(within(bot1).getByTestId('bot-task-type-filter-agent'));
    expect(routerMock.linkClicks).toEqual([]);
    fireEvent.click(mainLink);
    expect(routerMock.linkClicks).toEqual(['/bots/1']);

    // Main session needs_review (normal post-turn state) + running subtask shows
    // waiting subtasks rather than falsely reporting waiting for human review.
    const bot2 = screen.getByTestId('bot-item-2');
    fireEvent.click(within(bot2).getByRole('button', { name: '展开 Bot' }));
    const waitingStatus = within(bot2).getByTestId('bot-main-status-2');
    expect(waitingStatus).toHaveTextContent('等待子任务');
    expect(waitingStatus).toHaveAttribute('data-state', 'waiting_tasks');
    expect(waitingStatus).toHaveAttribute('aria-label', '等待 1 个子任务');
    expect(waitingStatus).toHaveAttribute('title', '等待 1 个子任务');
    expect(waitingStatus.className).toContain('text-info');
    expect(waitingStatus.querySelector('svg')).toHaveClass('lucide-circle-dashed');

    // Subtasks waiting for human review are the only source of waiting_human.
    const bot3 = screen.getByTestId('bot-item-3');
    fireEvent.click(within(bot3).getByRole('button', { name: '展开 Bot' }));
    const humanStatus = within(bot3).getByTestId('bot-main-status-3');
    expect(humanStatus).toHaveTextContent('等待人工审核');
    expect(humanStatus).toHaveAttribute('data-state', 'waiting_human');
    expect(humanStatus).toHaveAttribute('aria-label', '2 个任务等待人工审核');
    expect(humanStatus).toHaveAttribute('title', '2 个任务等待人工审核');
    expect(humanStatus.className).toContain('text-warning');
    expect(humanStatus.querySelector('svg')).toHaveClass('lucide-clock');

    // Main session needs_review/attention alone stays idle (hidden).
    for (const id of [4, 5]) {
      const bot = screen.getByTestId(`bot-item-${id}`);
      fireEvent.click(within(bot).getByRole('button', { name: '展开 Bot' }));
      expect(within(bot).queryByTestId(`bot-main-status-${id}`)).not.toBeInTheDocument();
      expect(within(bot).getByRole('link', { name: /主对话/ })).toHaveAttribute(
        'href',
        `/bots/${id}`,
      );
    }

    // agent_status running marks the main session as running.
    const bot6 = screen.getByTestId('bot-item-6');
    fireEvent.click(within(bot6).getByRole('button', { name: '展开 Bot' }));
    const agentRunningStatus = within(bot6).getByTestId('bot-main-status-6');
    expect(agentRunningStatus).toHaveTextContent('运行中');
    expect(agentRunningStatus).toHaveAttribute('data-state', 'running');
  });

  it('filters tasks by type and local search from the always-visible filter row', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    const filters = await openFilters(bot1);

    expect(within(bot1).getByRole('link', { name: /older-agent/ })).toBeInTheDocument();
    const terminalFilter = within(filters).getByTestId('bot-task-type-filter-terminal');
    fireEvent.click(terminalFilter);
    expect(terminalFilter).toHaveAttribute('aria-pressed', 'true');
    expect(within(bot1).queryByRole('link', { name: /older-agent/ })).not.toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /newest-agent/ })).not.toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /recent-terminal/ })).toBeInTheDocument();

    // Clicking the selected type again clears the type filter and restores all tasks.
    fireEvent.click(terminalFilter);
    expect(terminalFilter).toHaveAttribute('aria-pressed', 'false');
    expect(within(bot1).getByRole('link', { name: /older-agent/ })).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /recent-terminal/ })).toBeInTheDocument();

    const agentFilter = within(filters).getByTestId('bot-task-type-filter-agent');
    fireEvent.click(agentFilter);
    expect(agentFilter).toHaveAttribute('aria-pressed', 'true');
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /recent-terminal/ })).not.toBeInTheDocument();

    fireEvent.click(agentFilter);
    expect(agentFilter).toHaveAttribute('aria-pressed', 'false');
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /recent-terminal/ })).toBeInTheDocument();

    fireEvent.click(getSearchToggle(bot1));
    const search = await within(filters).findByRole('textbox', { name: '搜索任务' });
    fireEvent.change(search, { target: { value: 'newest' } });
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /older-agent/ })).not.toBeInTheDocument();

    fireEvent.click(within(filters).getByRole('button', { name: '清空搜索' }));
    expect(search).toHaveValue('');
    expect(within(bot1).getByRole('link', { name: /older-agent/ })).toBeInTheDocument();
  });

  it('shows compact status icons: spinner while running, check when done', async () => {
    dataMock.tasksByBot = {
      '1': [
        makeTask(21, 'running-task', { status: 'running' }),
        makeTask(22, 'done-task', { status: 'done' }),
        makeTask(23, 'waiting-task', { status: 'waiting_human' }),
        makeTask(24, 'failed-task', { status: 'failed' }),
      ],
      '2': [],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');

    const runningRow = within(bot1).getByRole('link', { name: /running-task/ });
    const runningIcon = within(runningRow).getByTestId('task-status-icon-running');
    expect(runningIcon).toHaveAttribute('aria-label', '运行中');
    expect(runningIcon.querySelector('svg')).toHaveClass('animate-spin');

    const doneRow = within(bot1).getByRole('link', { name: /done-task/ });
    const doneIcon = within(doneRow).getByTestId('task-status-icon-done');
    expect(doneIcon).toHaveAttribute('aria-label', '已完成');
    expect(doneIcon.querySelector('svg')).toHaveClass('lucide-check');

    expect(within(bot1).getByTestId('task-status-icon-waiting_human')).toHaveAttribute(
      'aria-label',
      '待人工处理',
    );
    expect(within(bot1).getByTestId('task-status-icon-failed')).toHaveAttribute('aria-label', '失败');
  });

  it('shows a lightweight git changes indicator only for tasks with changes', async () => {
    dataMock.tasksByBot = {
      '1': [
        makeTask(21, 'dirty-task', { kind: 'agent', status: 'running', changes_count: 4, ahead_count: 2 }),
        makeTask(22, 'clean-task', { kind: 'agent', status: 'queued', changes_count: 0 }),
      ],
      '2': [],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const bot1 = screen.getByTestId('bot-item-1');
    const dirtyLink = within(bot1).getByRole('link', { name: /dirty-task/ });
    const badge = within(dirtyLink).getByTestId('bot-task-changes');
    expect(badge).toHaveAttribute('title', '4 个未提交代码变更');
    expect(badge).toHaveTextContent('4');
    const cleanLink = within(bot1).getByRole('link', { name: /clean-task/ });
    expect(within(cleanLink).queryByTestId('bot-task-changes')).not.toBeInTheDocument();
  });

  it('shows relative time and a terminal type icon on single-line task rows', async () => {
    const twoHoursAgo = new Date(Date.now() - 2 * 60 * 60 * 1000).toISOString();
    const yesterday = new Date(Date.now() - 26 * 60 * 60 * 1000).toISOString();
    dataMock.tasksByBot = {
      '1': [
        makeTask(21, 'terminal-task', {
          kind: 'terminal',
          status: 'done',
          last_activity_at: twoHoursAgo,
        }),
        makeTask(22, 'agent-task', { last_activity_at: yesterday }),
      ],
      '2': [],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');

    const terminalRow = within(bot1).getByRole('link', { name: /terminal-task/ });
    expect(within(terminalRow).getByText('2 小时前')).toBeInTheDocument();
    expect(within(terminalRow).getByRole('img', { name: 'Terminal' })).toBeInTheDocument();
    // No permanent text status/type badge or long date.
    expect(within(terminalRow).queryByText('已完成')).not.toBeInTheDocument();

    const agentRow = within(bot1).getByRole('link', { name: /agent-task/ });
    expect(within(agentRow).getByText('昨天')).toBeInTheDocument();
    expect(within(agentRow).queryByRole('img', { name: 'Terminal' })).not.toBeInTheDocument();
  });

  it('highlights the active bot row, main conversation, and active task', async () => {
    routerMock.pathname = '/sessions/13';
    const BotSidebarSection = await importSection();
    const { unmount } = renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');

    const activeRow = within(bot1).getByTestId('bot-row-1');
    expect(activeRow.className).toContain('bg-brand-soft');
    expect(activeRow).toHaveAttribute('data-active', 'true');
    expect(within(bot1).getByTestId('bot-row-accent-1')).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /运营助手/ })).toHaveAttribute(
      'aria-current',
      'true',
    );
    const inactiveRow = screen.getByTestId('bot-row-2');
    expect(inactiveRow.className).not.toContain('bg-brand-soft');
    expect(screen.getByRole('link', { name: /客服 Bot/ })).not.toHaveAttribute('aria-current');

    const mainLink = within(bot1).getByRole('link', { name: /主对话/ });
    const mainRow = within(bot1).getByTestId('bot-main-conversation-row-1');
    expect(mainLink.className).not.toContain('bg-brand-soft');
    expect(mainRow.className).not.toContain('bg-brand-soft');
    expect(mainRow).not.toHaveAttribute('data-active');

    const taskLink = within(bot1).getByRole('link', { name: /newest-agent/ });
    expect(taskLink.className).toContain('bg-brand-soft');
    expect(taskLink.className).toContain('text-brand');
    expect(taskLink).toHaveAttribute('aria-current', 'page');
    expect(within(bot1).getByTestId('bot-task-accent-13')).toBeInTheDocument();
    const inactiveTaskLink = within(bot1).getByRole('link', { name: /older-agent/ });
    expect(inactiveTaskLink.className).not.toContain('bg-brand-soft');
    expect(inactiveTaskLink).not.toHaveAttribute('aria-current');
    unmount();

    routerMock.pathname = '/bots/1';
    renderSection(<BotSidebarSection />);
    const freshBot1 = screen.getByTestId('bot-item-1');
    expect(within(freshBot1).getByTestId('bot-row-1').className).toContain('bg-brand-soft');
    const freshMainRow = within(freshBot1).getByTestId('bot-main-conversation-row-1');
    expect(freshMainRow.className).toContain('bg-brand-soft');
    expect(freshMainRow).toHaveAttribute('data-active', 'true');
    const freshMainLink = within(freshBot1).getByRole('link', { name: /主对话/ });
    expect(freshMainLink.className).toContain('text-brand');
    expect(freshMainLink.className).not.toContain('bg-brand-soft');
  });

  it('collapses and expands a bot group', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /主对话/ })).toBeInTheDocument();
    fireEvent.click(within(bot1).getByRole('button', { name: '收起 Bot' }));
    expect(within(bot1).queryByRole('link', { name: /主对话/ })).not.toBeInTheDocument();
  });

  it('expands only the active bot by default and never auto-expands the first bot', async () => {
    routerMock.pathname = '/sessions';
    const BotSidebarSection = await importSection();
    const { unmount } = renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).queryByRole('link', { name: /主对话/ })).not.toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /newest-agent/ })).not.toBeInTheDocument();
    expect(within(screen.getByTestId('bot-item-2')).queryByRole('link', { name: /主对话/ })).not.toBeInTheDocument();

    // Manual toggle still expands the first bot.
    fireEvent.click(within(bot1).getByRole('button', { name: '展开 Bot' }));
    expect(within(bot1).getByRole('link', { name: /主对话/ })).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toBeInTheDocument();
    unmount();

    // Opening the second bot expands only that bot; the first stays collapsed.
    routerMock.pathname = '/bots/2';
    renderSection(<BotSidebarSection />);
    const collapsedBot1 = screen.getByTestId('bot-item-1');
    const bot2 = screen.getByTestId('bot-item-2');
    expect(within(collapsedBot1).queryByRole('link', { name: /主对话/ })).not.toBeInTheDocument();
    expect(within(bot2).getByRole('link', { name: /主对话/ })).toBeInTheDocument();
  });

  it('caps the visible task list with a show-more toggle and keeps the active task visible', async () => {
    dataMock.tasksByBot['1'] = Array.from({ length: 8 }, (_, i) =>
      makeTask(100 + i, `task-${100 + i}`, {
        status: 'done',
        last_activity_at: `2026-12-${String(10 + i).padStart(2, '0')}T00:00:00Z`,
      }),
    );
    const BotSidebarSection = await importSection();
    const { unmount } = renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');

    // 5 most recent tasks visible, 3 hidden.
    expect(within(bot1).getByRole('link', { name: /task-107/ })).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /task-103/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /task-102/ })).not.toBeInTheDocument();
    const toggle = within(bot1).getByRole('button', { name: '显示更多（剩余 3 个）' });
    fireEvent.click(toggle);
    expect(within(bot1).getByRole('link', { name: /task-100/ })).toBeInTheDocument();
    fireEvent.click(within(bot1).getByRole('button', { name: '收起任务' }));
    expect(within(bot1).queryByRole('link', { name: /task-100/ })).not.toBeInTheDocument();
    unmount();

    // The opened task stays visible even when it is outside the top 5.
    routerMock.pathname = '/sessions/100';
    renderSection(<BotSidebarSection />);
    const activeBot = screen.getByTestId('bot-item-1');
    const activeTaskLink = within(activeBot).getByRole('link', { name: /task-100/ });
    expect(activeTaskLink).toHaveAttribute('aria-current', 'page');
    expect(activeTaskLink.className).toContain('bg-brand-soft');
    expect(within(activeBot).getByRole('button', { name: '显示更多（剩余 2 个）' })).toBeInTheDocument();
  });

  it('persists the selected type/status filters per Bot', async () => {
    const BotSidebarSection = await importSection();
    const user = userEvent.setup();
    const first = renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    const filters = await openFilters(bot1);
    fireEvent.click(within(filters).getByTestId('bot-task-type-filter-terminal'));
    await user.click(within(bot1).getByTestId('bot-task-status-trigger-1'));
    await user.click(await screen.findByTestId('bot-task-status-item-1-archived'));
    expect(within(bot1).getByTestId('bot-task-status-trigger-1')).toHaveTextContent('已归档');
    first.unmount();

    renderSection(<BotSidebarSection />);
    const remounted = screen.getByTestId('bot-item-1');
    const remountedFilters = await openFilters(remounted);
    expect(within(remountedFilters).getByTestId('bot-task-type-filter-terminal')).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    expect(within(remounted).getByTestId('bot-task-status-trigger-1')).toHaveTextContent('已归档');

    const menu = await openBotMenu(remounted);
    // Menu reflects the same archived selection as the status filter.
    expect(within(menu).getByRole('menuitem', { name: '隐藏已归档任务' })).toBeInTheDocument();
  });

  it('toggles the archived status filter from the overflow menu', async () => {
    dataMock.tasksByBot['1'] = [
      makeTask(31, 'active-task', { status: 'done' }),
      makeTask(32, 'old-archived', { status: 'archived' }),
    ];
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).queryByRole('link', { name: /old-archived/ })).not.toBeInTheDocument();
    expect(dataMock.includeArchivedByBot['1']).toBe(false);

    const menu = await openBotMenu(bot1);
    fireEvent.click(within(menu).getByRole('menuitem', { name: '显示已归档任务' }));

    expect(dataMock.includeArchivedByBot['1']).toBe(true);
    expect(within(bot1).getByTestId('bot-task-status-trigger-1')).toHaveTextContent('已归档');
    expect(within(bot1).getByRole('link', { name: /old-archived/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /active-task/ })).not.toBeInTheDocument();

    const reopened = await openBotMenu(bot1);
    expect(within(reopened).getByRole('menuitem', { name: '隐藏已归档任务' })).toBeInTheDocument();
    fireEvent.click(within(reopened).getByRole('menuitem', { name: '隐藏已归档任务' }));
    expect(dataMock.includeArchivedByBot['1']).toBe(false);
    expect(within(bot1).queryByRole('link', { name: /old-archived/ })).not.toBeInTheDocument();
  });

  it('includes archived tasks automatically when filtering by archived status or searching', async () => {
    dataMock.tasksByBot['1'] = [
      makeTask(31, 'active-task', { status: 'done' }),
      makeTask(32, 'archived-report', { status: 'archived' }),
    ];
    const BotSidebarSection = await importSection();
    const user = userEvent.setup();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    const filters = getFilters(bot1);

    expect(dataMock.includeArchivedByBot['1']).toBe(false);
    expect(within(bot1).queryByRole('link', { name: /archived-report/ })).not.toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /active-task/ })).toBeInTheDocument();

    // Typing a search keyword fetches archived tasks without any extra toggle.
    fireEvent.click(getSearchToggle(bot1));
    const search = await within(filters).findByRole('textbox', { name: '搜索任务' });
    fireEvent.change(search, { target: { value: 'archived' } });
    expect(dataMock.includeArchivedByBot['1']).toBe(true);
    expect(within(bot1).getByRole('link', { name: /archived-report/ })).toBeInTheDocument();
    fireEvent.click(within(filters).getByRole('button', { name: '清空搜索' }));
    expect(dataMock.includeArchivedByBot['1']).toBe(false);
    expect(within(bot1).queryByRole('link', { name: /archived-report/ })).not.toBeInTheDocument();

    // Selecting the archived status shows archived tasks directly.
    await user.click(within(bot1).getByTestId('bot-task-status-trigger-1'));
    await user.click(await screen.findByTestId('bot-task-status-item-1-archived'));
    await user.keyboard('{Escape}');
    expect(dataMock.includeArchivedByBot['1']).toBe(true);
    expect(within(bot1).getByRole('link', { name: /archived-report/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /active-task/ })).not.toBeInTheDocument();

    // Clearing the status filter returns to the normal non-archived list.
    await user.click(within(bot1).getByTestId('bot-task-status-trigger-1'));
    await user.click(await screen.findByTestId('bot-task-status-item-1-all'));
    expect(dataMock.includeArchivedByBot['1']).toBe(false);
    expect(within(bot1).getByRole('link', { name: /active-task/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /archived-report/ })).not.toBeInTheDocument();
  });

  it('includes archived tasks when the global search prop matches them', async () => {
    dataMock.bots = [makeBot(1, 'report 助手')];
    dataMock.tasksByBot = {
      '1': [
        makeTask(31, 'report-active', { status: 'done' }),
        makeTask(32, 'report-archived', { status: 'archived' }),
      ],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection search="report" />);
    const bot1 = screen.getByTestId('bot-item-1');
    expect(dataMock.includeArchivedByBot['1']).toBe(true);
    expect(within(bot1).getByRole('link', { name: /report-active/ })).toBeInTheDocument();
    expect(within(bot1).getByRole('link', { name: /report-archived/ })).toBeInTheDocument();
  });

  it('ignores legacy persisted includeArchived and accepts legacy archived status shapes', async () => {
    dataMock.tasksByBot['1'] = [
      makeTask(31, 'active-task', { status: 'done' }),
      makeTask(32, 'archived-report', { status: 'archived' }),
    ];
    window.localStorage.setItem(
      'niuniu.botSidebarTaskFilters.v1:1',
      JSON.stringify({
        typeFilter: 'all',
        statusFilters: ['running'],
        includeArchived: true,
        searchQuery: '',
      }),
    );
    const BotSidebarSection = await importSection();
    const first = renderSection(<BotSidebarSection />);
    let bot1 = screen.getByTestId('bot-item-1');
    expect(dataMock.includeArchivedByBot['1']).toBe(false);
    expect(within(bot1).getByTestId('bot-task-status-trigger-1')).toHaveTextContent('运行中');
    expect(within(bot1).queryByRole('link', { name: /archived-report/ })).not.toBeInTheDocument();
    first.unmount();

    // Old single-string statusFilter shape pointing at archived still works.
    window.localStorage.setItem(
      'niuniu.botSidebarTaskFilters.v1:1',
      JSON.stringify({ typeFilter: 'all', statusFilter: 'archived' }),
    );
    renderSection(<BotSidebarSection />);
    bot1 = screen.getByTestId('bot-item-1');
    expect(dataMock.includeArchivedByBot['1']).toBe(true);
    expect(within(bot1).getByTestId('bot-task-status-trigger-1')).toHaveTextContent('已归档');
    expect(within(bot1).getByRole('link', { name: /archived-report/ })).toBeInTheDocument();
  });

  it('opens the edit bot dialog from the overflow menu', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const bot1 = screen.getByTestId('bot-item-1');
    const menu = await openBotMenu(bot1);
    fireEvent.click(within(menu).getByRole('menuitem', { name: '编辑 Bot' }));
    expect(await screen.findByRole('heading', { name: '编辑 Bot：运营助手' })).toBeInTheDocument();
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

  it('applies the parent search prop to bots and task titles', async () => {
    const BotSidebarSection = await importSection();
    const { unmount } = renderSection(<BotSidebarSection search="客服" />);
    expect(screen.getByRole('link', { name: /客服 Bot/ })).toBeInTheDocument();
    expect(screen.queryByTestId('bot-item-1')).not.toBeInTheDocument();
    unmount();

    dataMock.bots = [
      makeBot(1, 'agent 运营助手'),
      makeBot(2, '客服 Bot'),
    ];
    renderSection(<BotSidebarSection search="agent" />);
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /newest-agent/ })).toBeInTheDocument();
    expect(within(bot1).queryByRole('link', { name: /recent-terminal/ })).not.toBeInTheDocument();
  });

  it('groups personal and shared organization bots by owner, but skips headers for a single owner', async () => {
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
    const { unmount } = renderSection(<BotSidebarSection />);

    expect(screen.getByText('个人')).toBeInTheDocument();
    expect(screen.getByText('Acme')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /个人 Bot/ })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByRole('link', { name: /组织 Bot/ })).toHaveAttribute('href', '/bots/3');
    unmount();

    // Personal-only bots need no owner group header even when the user belongs to an org.
    dataMock.bots = [makeBot(1, '个人 Bot', { owner_type: 'user', owner_id: 1 })];
    renderSection(<BotSidebarSection />);
    expect(screen.queryByText('个人')).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: /个人 Bot/ })).toHaveAttribute('href', '/bots/1');
  });

  it('shows the empty state with a create action when there are no bots', async () => {
    dataMock.bots = [];
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    expect(screen.getByText('还没有 Bot')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '创建 Bot' }));
    expect(screen.getByRole('heading', { name: '创建 Bot' })).toBeInTheDocument();
  });

  it('opens the create menu with new bot and new discussion group actions', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const user = userEvent.setup();
    await user.click(screen.getByTestId('bot-sidebar-create-menu-trigger'));
    const menu = await screen.findByRole('menu');
    expect(within(menu).getByRole('menuitem', { name: '新建 Bot' })).toBeInTheDocument();
    expect(within(menu).getByRole('menuitem', { name: '新建讨论组' })).toBeInTheDocument();

    await user.click(within(menu).getByRole('menuitem', { name: '新建 Bot' }));
    expect(await screen.findByRole('heading', { name: '创建 Bot' })).toBeInTheDocument();
  });

  it('creates a discussion group from the create menu and navigates to its chat page', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const user = userEvent.setup();
    await user.click(screen.getByTestId('bot-sidebar-create-menu-trigger'));
    await user.click(await screen.findByRole('menuitem', { name: '新建讨论组' }));
    expect(await screen.findByRole('heading', { name: '新建 Bot 讨论组' })).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '新讨论组' } });
    fireEvent.change(screen.getByLabelText('描述'), { target: { value: '协作说明' } });
    fireEvent.click(screen.getByTestId('save-group-button'));
    await waitFor(() =>
      expect(dataMock.createGroup).toHaveBeenCalledWith({
        name: '新讨论组',
        description: '协作说明',
        owner: undefined,
      }),
    );
    await waitFor(() =>
      expect(routerMock.navigate).toHaveBeenCalledWith({
        to: '/bot-groups/$groupId',
        params: { groupId: '7' },
      }),
    );
  });

  it('does not show a discussion-group badge on bot rows', async () => {
    dataMock.groups = [makeGroup(1, '运营组'), makeGroup(2, '客服组')];
    dataMock.groupMembers = {
      '1': [makeGroupMember(1, 1)],
      '2': [makeGroupMember(2, 1), makeGroupMember(3, 2, 2)],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    expect(screen.queryByTestId('bot-groups-badge-1')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-groups-badge-2')).not.toBeInTheDocument();
    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).queryByText('2')).not.toBeInTheDocument();
  });

  it('renders discussion groups as sibling conversation rows with member avatars and bot counts', async () => {
    dataMock.groups = [
      makeGroup(1, '运营组', { member_count: 2 }),
      makeGroup(2, '客服组', { member_count: 1 }),
    ];
    dataMock.groupMembers = {
      '1': [makeGroupMember(1, 1, 1), makeGroupMember(2, 1, 2)],
      '2': [makeGroupMember(3, 2, 2)],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const rows = screen.getByTestId('bot-group-rows');
    expect(rows).toBeInTheDocument();
    const item = screen.getByTestId('group-sidebar-item-1');
    expect(within(rows).getByText('运营组')).toBeInTheDocument();
    expect(within(item).getByTestId('group-member-count-1')).toHaveTextContent('2 个 Bot');
    expect(item).toHaveAttribute('href', '/bot-groups/1');
    expect(item).toHaveAttribute('title', '运营组 · 运营助手, 客服 Bot');
    expect(item.textContent).not.toContain('个成员');
    expect(screen.getByTestId('group-sidebar-item-2')).toHaveTextContent('1 个 Bot');
    expect(screen.getByTestId('group-sidebar-item-2')).toHaveAttribute('href', '/bot-groups/2');
  });

  it('highlights the active discussion group row when on its chat page', async () => {
    dataMock.groups = [makeGroup(1, '运营组'), makeGroup(2, '客服组')];
    routerMock.pathname = '/bot-groups/1';
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const activeRow = screen.getByTestId('group-row-1');
    expect(activeRow.className).toContain('bg-brand-soft');
    expect(activeRow).toHaveAttribute('data-active', 'true');
    expect(screen.getByTestId('group-row-accent-1')).toBeInTheDocument();
    expect(screen.getByTestId('group-sidebar-item-1')).toHaveAttribute('aria-current', 'page');
    expect(screen.getByTestId('group-sidebar-item-1').className).not.toContain('font-medium');
    const inactiveRow = screen.getByTestId('group-row-2');
    expect(inactiveRow.className).not.toContain('bg-brand-soft');
    expect(screen.getByTestId('group-sidebar-item-2')).not.toHaveAttribute('aria-current');
  });

  it('opens the hover menu to manage, edit, and delete a discussion group', async () => {
    dataMock.groups = [makeGroup(1, '运营组', { member_count: 2 })];
    dataMock.groupMembers = { '1': [makeGroupMember(1, 1, 1)] };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const user = userEvent.setup();

    const actions = screen.getByTestId('group-row-actions-1');
    expect(actions.className).toContain('opacity-0');
    expect(actions.className).toContain('group-hover/grouprow:opacity-100');

    await user.click(screen.getByTestId('group-menu-1'));
    const menu = await screen.findByRole('menu');
    expect(within(menu).getByRole('menuitem', { name: '管理成员' })).toBeInTheDocument();
    expect(within(menu).getByRole('menuitem', { name: '编辑' })).toBeInTheDocument();
    expect(within(menu).getByRole('menuitem', { name: '删除' })).toBeInTheDocument();

    await user.click(within(menu).getByRole('menuitem', { name: '管理成员' }));
    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/bot-groups/$groupId',
      params: { groupId: '1' },
    });

    await user.click(screen.getByTestId('group-menu-1'));
    await user.click(await screen.findByRole('menuitem', { name: '编辑' }));
    expect(await screen.findByRole('heading', { name: '编辑 Bot 讨论组' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '取消' }));

    await user.click(screen.getByTestId('group-menu-1'));
    await user.click(await screen.findByRole('menuitem', { name: '删除' }));
    const dialog = await screen.findByRole('alertdialog');
    expect(dialog).toHaveTextContent('确认删除讨论组「运营组」？');
    await user.click(screen.getByTestId('confirm-delete-group-button'));
    await waitFor(() =>
      expect(dataMock.deleteGroup).toHaveBeenCalledWith({ groupId: 1, owner: 'user:1' }),
    );
  });

  it('does not render an empty discussion-group block when there are no groups', async () => {
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    expect(screen.queryByTestId('bot-group-rows')).not.toBeInTheDocument();
    expect(screen.queryByText('还没有 Bot 讨论组')).not.toBeInTheDocument();
  });

  it('filters discussion group rows by search but keeps them visible under a group filter', async () => {
    dataMock.groups = [makeGroup(1, '运营组'), makeGroup(2, '客服组')];
    dataMock.groupMembers = {
      '1': [makeGroupMember(1, 1, 1)],
      '2': [makeGroupMember(2, 2, 2)],
    };
    const BotSidebarSection = await importSection();
    const { unmount } = renderSection(<BotSidebarSection search="客服" />);
    expect(screen.getByTestId('group-sidebar-item-2')).toBeInTheDocument();
    expect(screen.queryByTestId('group-sidebar-item-1')).not.toBeInTheDocument();
    unmount();

    renderSection(<BotSidebarSection />);
    const user = userEvent.setup();
    await user.click(screen.getByTestId('bot-group-filter-trigger'));
    await user.click(await screen.findByTestId('bot-group-filter-item-1'));
    expect(screen.queryByTestId('bot-item-2')).not.toBeInTheDocument();
    expect(screen.getByTestId('group-sidebar-item-1')).toBeInTheDocument();
    expect(screen.getByTestId('group-sidebar-item-2')).toBeInTheDocument();
  });

  it('shows a compact error with retry when discussion groups fail to load', async () => {
    dataMock.isError = true;
    dataMock.error = new Error('boom');
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    expect(screen.getByTestId('bot-group-rows-error')).toHaveTextContent('加载讨论组失败');
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    expect(dataMock.refetch).toHaveBeenCalled();
  });

  it('filters bots by discussion group and clears the filter', async () => {
    dataMock.groups = [makeGroup(1, '运营组'), makeGroup(2, '客服组')];
    dataMock.groupMembers = {
      '1': [makeGroupMember(1, 1)],
      '2': [makeGroupMember(2, 2)],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const user = userEvent.setup();

    await user.click(screen.getByTestId('bot-group-filter-trigger'));
    await user.click(await screen.findByTestId('bot-group-filter-item-1'));

    expect(screen.getByTestId('bot-group-filter-active')).toHaveTextContent('运营组');
    expect(screen.getByTestId('bot-item-1')).toBeInTheDocument();
    expect(screen.queryByTestId('bot-item-2')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('bot-group-filter-clear'));
    await waitFor(() =>
      expect(screen.queryByTestId('bot-group-filter-active')).not.toBeInTheDocument(),
    );
    expect(screen.getByTestId('bot-item-2')).toBeInTheDocument();
  });

  it('combines the discussion-group filter with the search query', async () => {
    dataMock.groups = [makeGroup(1, '运营组')];
    dataMock.groupMembers = {
      '1': [makeGroupMember(1, 1)],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection search="客服" />);
    const user = userEvent.setup();

    await user.click(screen.getByTestId('bot-group-filter-trigger'));
    await user.click(await screen.findByTestId('bot-group-filter-item-1'));
    // Bot 1 matches the group but not the search text; bot 2 matches search but not the group.
    expect(screen.queryByTestId('bot-item-1')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-item-2')).not.toBeInTheDocument();
  });

  it('manages a bot discussion-group membership from the overflow menu', async () => {
    dataMock.groups = [makeGroup(1, '运营组'), makeGroup(2, '客服组')];
    dataMock.botGroups = {
      '1': [makeGroup(1, '运营组')],
    };
    dataMock.groupMembers = {
      '1': [makeGroupMember(1, 1)],
      '2': [],
    };
    dataMock.addMember.mockResolvedValue({});
    dataMock.removeMember.mockResolvedValue(undefined);
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);
    const user = userEvent.setup();

    const bot1 = screen.getByTestId('bot-item-1');
    const menu = await openBotMenu(bot1);
    await user.click(within(menu).getByTestId('bot-menu-groups-1'));

    expect(await screen.findByTestId('bot-groups-manager')).toBeInTheDocument();
    expect(screen.getByTestId('bot-group-manage-row-1')).toHaveTextContent('运营组');

    await user.click(screen.getByTestId('bot-group-leave-1'));
    await waitFor(() => expect(dataMock.removeMember).toHaveBeenCalledWith(1));

    await user.click(screen.getByTestId('bot-groups-toggle-joinable'));
    expect(await screen.findByTestId('bot-group-join-2')).toBeInTheDocument();
    await user.click(screen.getByTestId('bot-group-join-2'));
    await waitFor(() => expect(dataMock.addMember).toHaveBeenCalledWith({ botId: 1 }));
  });
});

function makeGroup(id: number, name: string, overrides: Partial<import('@/types/bot').BotGroup> = {}) {
  return {
    id,
    owner_type: 'user',
    owner_id: 1,
    name,
    description: '',
    status: 'active' as const,
    settings: {},
    created_by: null,
    member_count: 1,
    ...overrides,
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
  };
}

function makeGroupMember(id: number, groupId: number, botId = 1) {
  return {
    id,
    group_id: groupId,
    bot_id: botId,
    bot_name: `Bot ${botId}`,
    bot_avatar: '',
    bot_status: 'active' as const,
    owner_type: 'user',
    owner_id: 1,
    role: 'member' as const,
    enabled: true,
    joined_at: '',
    created_at: '',
  };
}

function makeNode(
  overrides: Partial<import('@/types/node').NodeInfo> &
    Pick<import('@/types/node').NodeInfo, 'id' | 'name'>,
): import('@/types/node').NodeInfo {
  return {
    kind: 'paired',
    status: 'online',
    online: true,
    local: false,
    removed: false,
    isDefault: false,
    ownerType: 'user',
    ownerId: 1,
    orgId: null,
    orgName: null,
    orgSlug: null,
    shared: false,
    os: 'macOS',
    arch: 'arm64',
    version: '',
    fingerprint: '',
    capabilities: { clis: ['Claude Code'], tools: [], gpu: false },
    bots: [],
    tasks: [],
    pairedAt: null,
    lastSeen: null,
    revokedAt: null,
    createdAt: null,
    raw: {},
    ...overrides,
  };
}

describe('BotSidebarSection multi-node', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    routerMock.pathname = '/bots/1';
    routerMock.linkClicks = [];
    window.localStorage.clear();
    useAuthStore.setState({ user: { id: 1, username: 'u1', display_name: 'User', role: 'member' } });
    useOrgStore.setState({ myOrgs: [] });
    dataMock.groups = [];
    dataMock.botGroups = {};
    dataMock.groupMembers = {};
    dataMock.includeArchivedByBot = {};
    dataMock.isError = false;
    dataMock.error = null;
    nodeDataMock.nodes = [];
  });

  it('shows node tags on bots and tasks, cross-node hint, and filters by node', async () => {
    nodeDataMock.nodes = [
      makeNode({ id: 'local', name: '本机', kind: 'local', local: true, isDefault: true }),
      makeNode({ id: 'mac-mini', name: 'Mac mini 工作室' }),
      makeNode({
        id: 'win-desktop',
        name: 'Windows 台式机',
        status: 'offline',
        online: false,
      }),
    ];
    dataMock.bots = [
      makeBot(1, '开发 Bot', {
        node_id: 'mac-mini',
        node_name: 'Mac mini 工作室',
        node_status: 'online',
      }),
      makeBot(2, '本地 Bot'),
    ];
    dataMock.tasksByBot = {
      '1': [
        makeTask(11, 'mac 任务', { node_id: 'mac-mini', node_name: 'Mac mini 工作室' }),
        makeTask(12, '本机任务'),
      ],
      '2': [makeTask(21, '本地任务')],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByTestId('bot-node-tag-1')).toHaveTextContent('Mac mini 工作室');
    expect(within(bot1).getByTestId('bot-node-tag-1')).toHaveAttribute('data-node-id', 'mac-mini');
    expect(within(bot1).getByTestId('bot-node-tag-1')).toHaveAttribute(
      'title',
      '运行节点：Mac mini 工作室',
    );
    const bot2 = screen.getByTestId('bot-item-2');
    expect(within(bot2).getByTestId('bot-node-tag-2')).toHaveTextContent('本机');

    expect(within(bot1).getByTestId('bot-task-node-11')).toHaveTextContent('Mac mini 工作室');
    expect(within(bot1).getByTestId('bot-task-node-11')).toHaveAttribute(
      'title',
      '执行节点：Mac mini 工作室',
    );
    expect(within(bot1).getByTestId('bot-task-node-12')).toHaveTextContent('本机');
    expect(within(bot1).getByTestId('bot-cross-node-hint-1')).toHaveTextContent(
      '该 Bot 的任务分布在 2 个节点',
    );

    const filter = screen.getByTestId('bot-node-filter');
    expect(filter).toHaveValue('all');
    expect(within(filter).getByRole('option', { name: '全部节点（3）' })).toBeInTheDocument();
    expect(filter).toHaveTextContent('Windows 台式机 · 节点离线');
    expect(filter.querySelector('option[value="win-desktop"]')).not.toBeNull();

    fireEvent.click(within(bot1).getByTestId('bot-node-tag-1'));
    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/nodes',
      search: { node: 'mac-mini' },
    });

    fireEvent.change(filter, { target: { value: 'mac-mini' } });
    await waitFor(() => {
      const currentBot1 = screen.getByTestId('bot-item-1');
      expect(within(currentBot1).getByTestId('bot-task-row-11')).toBeInTheDocument();
      expect(within(currentBot1).queryByTestId('bot-task-row-12')).not.toBeInTheDocument();
    });
    await waitFor(() => expect(screen.queryByTestId('bot-item-2')).not.toBeInTheDocument());

    fireEvent.change(filter, { target: { value: 'win-desktop' } });
    await waitFor(() => {
      expect(screen.queryByTestId('bot-item-1')).not.toBeInTheDocument();
      expect(screen.queryByTestId('bot-item-2')).not.toBeInTheDocument();
    });
    expect(screen.getByText('无匹配任务')).toBeInTheDocument();

    fireEvent.change(filter, { target: { value: 'all' } });
    await waitFor(() => expect(screen.getByTestId('bot-item-1')).toBeInTheDocument());
    expect(screen.getByTestId('bot-item-2')).toBeInTheDocument();
  });

  it('shows offline and removed node status on bot and task tags without hiding history', async () => {
    nodeDataMock.nodes = [
      makeNode({ id: 'local', name: '本机', kind: 'local', local: true, isDefault: true }),
      makeNode({
        id: 'mac-mini',
        name: 'Mac mini 工作室',
        status: 'offline',
        online: false,
        lastSeen: '2026-12-19T20:00:00Z',
      }),
      makeNode({
        id: 'gone-node',
        name: '旧节点',
        status: 'removed',
        online: false,
        removed: true,
        revokedAt: '2026-12-19T21:00:00Z',
      }),
    ];
    dataMock.bots = [
      makeBot(1, '离线节点 Bot', {
        node_id: 'mac-mini',
        node_name: 'Mac mini 工作室',
        node_status: 'offline',
      }),
      makeBot(2, '已移除节点 Bot', {
        node_id: 'gone-node',
        node_name: '旧节点',
        node_status: 'removed',
        node_removed: true,
      }),
    ];
    dataMock.tasksByBot = {
      '1': [
        makeTask(11, '离线节点任务', {
          node_id: 'mac-mini',
          node_name: 'Mac mini 工作室',
          node_status: 'offline',
        }),
      ],
      '2': [
        makeTask(21, '已移除节点任务', {
          node_id: 'gone-node',
          node_name: '旧节点',
          node_status: 'removed',
        }),
      ],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByTestId('bot-node-tag-1')).toHaveTextContent('节点离线');
    expect(within(bot1).getByTestId('bot-node-tag-1')).toHaveAttribute('data-node-status', 'offline');
    expect(within(bot1).getByTestId('bot-task-node-11')).toHaveTextContent('节点离线');
    expect(within(bot1).getByTestId('bot-task-row-11')).toBeInTheDocument();

    fireEvent.click(within(screen.getByTestId('bot-item-2')).getByRole('button', { name: '展开 Bot' }));
    const bot2 = screen.getByTestId('bot-item-2');
    expect(within(bot2).getByTestId('bot-node-tag-2')).toHaveTextContent('节点已移除');
    expect(within(bot2).getByTestId('bot-task-node-21')).toHaveTextContent('节点已移除');
    expect(within(bot2).getByTestId('bot-task-row-21')).toBeInTheDocument();
  });

  it('supports team organization worker pool nodes in the node filter and tags', async () => {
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
    nodeDataMock.nodes = [
      makeNode({ id: 'local', name: '本机', kind: 'local', local: true, isDefault: true }),
      makeNode({
        id: 'org-worker-a',
        name: 'Org Worker A',
        kind: 'team',
        ownerType: 'org',
        ownerId: 10,
        orgId: 10,
        orgName: 'Acme',
        shared: true,
      }),
      makeNode({
        id: 'org-worker-b',
        name: 'Org Worker B',
        kind: 'team',
        ownerType: 'org',
        ownerId: 10,
        orgId: 10,
        orgName: 'Acme',
        shared: true,
        status: 'offline',
        online: false,
      }),
    ];
    dataMock.bots = [
      makeBot(1, '组织 Bot', {
        owner_type: 'org',
        owner_id: 10,
        node_id: 'org-worker-a',
        node_name: 'Org Worker A',
        node_status: 'online',
      }),
    ];
    dataMock.tasksByBot = {
      '1': [
        makeTask(11, '组织 worker 任务', {
          node_id: 'org-worker-a',
          node_name: 'Org Worker A',
        }),
      ],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByTestId('bot-node-tag-1')).toHaveTextContent('Org Worker A');
    expect(within(bot1).getByTestId('bot-task-node-11')).toHaveTextContent('Org Worker A');
    const filter = screen.getByTestId('bot-node-filter');
    expect(filter.querySelector('option[value="org-worker-a"]')).not.toBeNull();
    expect(filter).toHaveTextContent('Org Worker A');
    expect(filter).toHaveTextContent('Org Worker B · 节点离线');
    expect(filter.querySelector('option[value="org-worker-b"]')).not.toBeNull();

    fireEvent.change(filter, { target: { value: 'org-worker-b' } });
    await waitFor(() => expect(screen.queryByTestId('bot-item-1')).not.toBeInTheDocument());
    expect(screen.getByText('无匹配任务')).toBeInTheDocument();
  });

  it('keeps single-machine legacy data clean without node filter or redundant local tags', async () => {
    nodeDataMock.nodes = [];
    dataMock.bots = [makeBot(1, '旧 Bot')];
    dataMock.tasksByBot = { '1': [makeTask(11, '旧任务')] };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection />);

    expect(screen.queryByTestId('bot-node-filter')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-node-tag-1')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-task-node-11')).not.toBeInTheDocument();
    expect(screen.getByTestId('bot-item-1')).toBeInTheDocument();
  });

  it('matches task titles in global search even when the bot name does not match', async () => {
    nodeDataMock.nodes = [];
    dataMock.bots = [makeBot(1, '未命名 Bot'), makeBot(2, '其他 Bot')];
    dataMock.tasksByBot = {
      '1': [makeTask(11, 'deploy-release-pipeline')],
      '2': [makeTask(21, 'unrelated-task')],
    };
    const BotSidebarSection = await importSection();
    renderSection(<BotSidebarSection search="deploy" />);

    const bot1 = screen.getByTestId('bot-item-1');
    expect(within(bot1).getByRole('link', { name: /deploy-release-pipeline/ })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByTestId('bot-item-2')).not.toBeInTheDocument());
    await waitFor(() => expect(screen.queryByText('无匹配任务')).not.toBeInTheDocument());
  });
});
