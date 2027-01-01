import React from 'react';
import { render, screen, fireEvent, within, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import { Toaster } from 'sonner';
import i18n from '@/i18n';

import type { Session, Project, ProjectSessionGroup } from '@/types/api';
import { usePinnedWorkspacesStore } from '@/stores/pinned-workspaces-store';
import { makeSession } from '@/test/session-fixture';

// --- mocks --------------------------------------------------------------

const mockRouter = vi.hoisted(() => ({
  params: {} as Record<string, string | undefined>,
  pathname: '/sessions',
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
        ? Object.entries(params).reduce(
            (acc, [k, v]) => acc.replace(`$${k}`, String(v)),
            to,
          )
        : to ?? '#';
    return (
      <a href={href} className={className}>
        {children}
      </a>
    );
  },
  useParams: () => mockRouter.params,
  useNavigate: () => mockRouter.navigate,
  useRouterState: ({ select }: { select?: (s: { location: { pathname: string } }) => unknown }) => {
    const state = { location: { pathname: mockRouter.pathname } };
    return select ? select(state) : state;
  },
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
    useBots: () => ({ data: [], isLoading: false }),
    useBotTasks: () => ({ data: [], isLoading: false }),
    useBotProjects: () => ({ data: [] }),
    useBotGroups: () => ({ data: [], isLoading: false, isError: false, error: null, refetch: vi.fn() }),
    useBotGroupMembership: () => ({ groupIdsByBot: new Map(), botIdsByGroup: new Map(), isLoading: false }),
    useCreateBotGroup: m,
    useUpdateBotGroup: m,
    useDeleteBotGroup: m,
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

const hoisted = vi.hoisted(() => ({
  sessions: [] as Session[],
  projectSessions: {} as Record<string, ProjectSessionGroup[]>,
  sessionsMock: null as null | ((opts: unknown) => unknown),
}));

vi.mock('@/lib/hooks/use-nodes', () => ({
  useNodes: () => ({ data: [], isLoading: false, isError: false, error: null, refetch: vi.fn() }),
}));

vi.mock('@/lib/hooks/use-sessions', () => ({
  useSessions: (opts: unknown) =>
    hoisted.sessionsMock
      ? hoisted.sessionsMock(opts)
      : {
          sessions: hoisted.sessions,
          isLoading: false,
          batchDeleteSessions: vi.fn(),
          isBatchDeleting: false,
        },
  useMarkSessionDone: () => ({ trigger: vi.fn(), pendingIds: new Set<string>() }),
  useSessionContentSearch: () => ({ contentMatchIds: new Set<string>(), isSearching: false }),
}));

let MOCK_PROJECTS: Project[] = [];
vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({ projects: MOCK_PROJECTS, isLoading: false }),
}));

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>();
  return {
    ...actual,
    getProjectSessions: (projectId: number | string) =>
      Promise.resolve({ groups: hoisted.projectSessions[String(projectId)] ?? [] }),
  };
});

vi.mock('@/stores/auth-store', () => ({
  useAuthStore: <T,>(selector?: (s: { user: { id: number } | null }) => T) => {
    const state = { user: { id: 42 } };
    return selector ? selector(state) : (state as unknown as T);
  },
}));

vi.mock('@/stores/org-store', () => ({
  useOrgStore: <T,>(selector?: (s: { myOrgs: unknown[] }) => T) => {
    const state = { myOrgs: [] };
    return selector ? selector(state) : (state as unknown as T);
  },
}));

// Records the latest props so tests can assert how the sidebar opened the
// dialog (e.g. a project-hero "+" shortcut preselecting its project).
const mockNewSessionDialogProps = vi.hoisted(() => ({
  current: null as Record<string, unknown> | null,
}));
vi.mock('@/components/dialogs/new-session-dialog', () => ({
  NewSessionDialog: (props: Record<string, unknown>) => {
    mockNewSessionDialogProps.current = props;
    return null;
  },
}));
vi.mock('@/components/dialogs/archived-workspaces-dialog', () => ({
  ArchivedWorkspacesDialog: () => null,
}));

vi.mock('./workspace-bg-tasks-row', () => ({
  WorkspaceBgTasksRow: () => null,
}));

const mockNotify = vi.hoisted(() => ({
  pending: {} as Record<number, Set<number>>,
}));
vi.mock('@/stores/notification-ws-store', () => ({
  usePermissionPendingByWorkspace: (id: number) => mockNotify.pending[id]?.size ?? 0,
  useNotificationWSStore: <T,>(
    selector?: (s: { permissionPendingByWorkspace: Record<number, Set<number>> }) => T,
  ) => {
    const state = { permissionPendingByWorkspace: mockNotify.pending };
    return selector ? selector(state) : (state as unknown as T);
  },
}));

// --- factories ----------------------------------------------------------

function makeWs(
  id: number,
  status: Session['status'],
  title: string,
  projectName: string,
  overrides: Partial<Session> = {},
): Session {
  return makeSession({
    id: String(id),
    session_id: id,
    title,
    name: title,
    path: `/tmp/ws-${id}`,
    status,
    project_name: projectName,
    project_owner_type: 'user',
    project_owner_id: 42,
    ...overrides,
  });
}

function makeProject(id: number, name: string, overrides: Partial<Project> = {}): Project {
  return {
    id,
    name,
    description: null,
    status: 'active',
    color: null,
    owner: { type: 'user', id: 42 },
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

function defaultFixture() {
  MOCK_PROJECTS = [makeProject(1, '钳子AI'), makeProject(2, 'PG migration')];
  hoisted.sessions = [
    makeWs(10, 'needs_review', 'low-id review', '钳子AI'),
    makeWs(50, 'needs_review', 'high-id review', '钳子AI'),
    makeWs(30, 'needs_review', 'mid-id review', 'PG migration'),
    makeWs(7, 'running', 'Running ws', '钳子AI'),
    makeWs(11, 'queued', 'Build feature', '钳子AI'),
    makeWs(5, 'queued', 'SQLite WAL 切换', 'PG migration'),
    makeWs(12, 'done', 'Old done ws', 'PG migration'),
  ];
  hoisted.projectSessions = {
    '1': [
      { bot_id: null, bot_name: null, sessions: [makeWs(11, 'queued', 'Build feature', '钳子AI')] },
    ],
    '2': [
      {
        bot_id: null,
        bot_name: null,
        sessions: [
          makeWs(5, 'queued', 'SQLite WAL 切换', 'PG migration'),
          makeWs(12, 'done', 'Old done ws', 'PG migration'),
        ],
      },
    ],
  };
}

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <Toaster />
        {ui}
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

async function importSidebar() {
  const mod = await import('./session-sidebar');
  return mod.SessionSidebar;
}

// --- suite --------------------------------------------------------------

describe('SessionSidebar', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
    mockNewSessionDialogProps.current = null;
    mockRouter.params = {};
    mockRouter.pathname = '/sessions';
    mockNotify.pending = {};
    hoisted.sessionsMock = null;
    usePinnedWorkspacesStore.setState({ uid: 0, pinnedIds: [] });
    defaultFixture();
  });

  it('renders priority zone only in "mine" scope', async () => {
    localStorage.setItem('workspaceSidebarScope', 'mine');
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    expect(screen.getByText(/需要我关注|Needs my attention/i)).toBeInTheDocument();
  });

  it('hides priority zone in "all" scope', async () => {
    localStorage.setItem('workspaceSidebarScope', 'all');
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    expect(screen.queryByText(/需要我关注|Needs my attention/i)).not.toBeInTheDocument();
  });

  it('shows the needs-authorization group above the pinned group', async () => {
    mockNotify.pending = { 30: new Set([101]) };
    usePinnedWorkspacesStore.setState({ uid: 42, pinnedIds: ['30'] });
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);

    const authZone = document.querySelector('[data-sidebar-zone="pending-auth"]');
    const pinnedZone = document.querySelector('[data-sidebar-zone="pinned"]');
    expect(authZone).not.toBeNull();
    expect(pinnedZone).not.toBeNull();
    expect(
      authZone!.compareDocumentPosition(pinnedZone!) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(screen.getByText(/需授权|Needs authorization/i)).toBeInTheDocument();
  });

  it('hides the needs-authorization group when nothing is pending', async () => {
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    expect(document.querySelector('[data-sidebar-zone="pending-auth"]')).toBeNull();
  });

  it('shows a pinned parent session with its child sessions nested, with expand/collapse', async () => {
    localStorage.setItem('workspaceSidebarScope', 'all');
    MOCK_PROJECTS = [makeProject(1, 'Epic project')];
    hoisted.sessions = [
      makeWs(60, 'running', 'Parent session', 'Epic project'),
      makeWs(61, 'queued', 'Child session', 'Epic project', { parent_session_id: 60 }),
    ];
    hoisted.projectSessions = { '1': [] };
    usePinnedWorkspacesStore.setState({ uid: 42, pinnedIds: ['60'] });

    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);

    const pinnedZone = document.querySelector('[data-sidebar-zone="pinned"]') as HTMLElement;
    expect(pinnedZone).not.toBeNull();
    expect(within(pinnedZone).getByText('Child session')).toBeInTheDocument();

    fireEvent.click(within(pinnedZone).getByRole('button', { name: '收起子任务' }));
    expect(within(pinnedZone).queryByText('Child session')).not.toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem('sidebarParentCollapse:u42') ?? '{}')).toEqual({
      '60': true,
    });
  });

  it('opens the new-session dialog pre-scoped to the project from its header "+" shortcut', async () => {
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    const btn = await screen.findByRole('button', {
      name: /在「钳子AI」新建会话|New session in 钳子AI/i,
    });
    fireEvent.click(btn);
    expect(mockNewSessionDialogProps.current?.open).toBe(true);
    expect(mockNewSessionDialogProps.current?.defaultProjectId).toBe('1');
  });

  it('does not render a standalone new-session button in the sidebar header', async () => {
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    expect(screen.queryByRole('button', { name: '新建会话' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '新建' })).not.toBeInTheDocument();
    expect(screen.queryByTitle('新建会话')).not.toBeInTheDocument();
  });

  it('does not render a standalone discussion-groups section at the sidebar bottom', async () => {
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    expect(screen.queryByTestId('bot-group-sidebar-section')).not.toBeInTheDocument();
    expect(screen.queryByRole('region', { name: '讨论组' })).not.toBeInTheDocument();
  });

  it('shows no-match state when search yields zero sessions', async () => {
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    await waitFor(() => expect(screen.getByText('Build feature')).toBeInTheDocument());
    fireEvent.change(screen.getByPlaceholderText(/搜索|Search/i), {
      target: { value: 'xyzxyzxyz' },
    });
    expect(await screen.findByText(/无匹配会话|No matching sessions/i)).toBeInTheDocument();
  });

  it('search filters project sessions (matched session visible, others hidden)', async () => {
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    // Active the project via search so both project sections expand.
    fireEvent.change(screen.getByPlaceholderText(/搜索|Search/i), {
      target: { value: 'SQLite' },
    });
    await waitFor(() => expect(screen.getAllByText(/SQLite WAL/).length).toBeGreaterThan(0));
    expect(screen.queryByText('Build feature')).not.toBeInTheDocument();
  });

  it("active session's project header auto-expands and lists its sessions", async () => {
    mockRouter.params = { sessionId: '11' };
    mockRouter.pathname = '/sessions/11';
    localStorage.setItem('workspaceSidebarScope', 'all');
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    await waitFor(() => expect(screen.getAllByText('Build feature').length).toBeGreaterThan(0));
  });

  it('expands a project to show Bot-grouped sessions and headerless plain sessions', async () => {
    localStorage.setItem('workspaceSidebarScope', 'all');
    hoisted.projectSessions = {
      '1': [
        {
          bot_id: 5,
          bot_name: '运营助手',
          sessions: [
            makeWs(70, 'running', 'Bot created session', '钳子AI', { bot_id: 5, kind: 'agent' }),
          ],
        },
        {
          bot_id: null,
          bot_name: null,
          sessions: [makeWs(11, 'queued', 'Build feature', '钳子AI')],
        },
      ],
      '2': [],
    };
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);

    fireEvent.click(screen.getByText('钳子AI'));
    await waitFor(() => expect(screen.getByText('Bot created session')).toBeInTheDocument());

    expect(screen.getByTestId('session-subgroup-1-5')).toHaveTextContent('运营助手');
    expect(screen.queryByTestId('session-subgroup-1-plain')).not.toBeInTheDocument();
    expect(screen.getByText('Build feature')).toBeInTheDocument();

    // Bot-grouped session links to the unified session page and shows the Bot kind badge.
    const row = screen.getByText('Bot created session').closest('a');
    expect(row).toHaveAttribute('href', '/sessions/70');
    expect(within(row as HTMLElement).getByTestId('bot-task-badge')).toBeInTheDocument();
  });

  it('collapses and re-expands a Bot subgroup and persists the state', async () => {
    localStorage.setItem('workspaceSidebarScope', 'all');
    hoisted.projectSessions = {
      '1': [
        {
          bot_id: 5,
          bot_name: '运营助手',
          sessions: [
            makeWs(70, 'running', 'Bot created session', '钳子AI', { bot_id: 5, kind: 'agent' }),
          ],
        },
        {
          bot_id: null,
          bot_name: null,
          sessions: [makeWs(11, 'queued', 'Build feature', '钳子AI')],
        },
      ],
      '2': [],
    };
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);

    fireEvent.click(screen.getByText('钳子AI'));
    await waitFor(() => expect(screen.getByText('Bot created session')).toBeInTheDocument());

    const subgroup = screen.getByTestId('session-subgroup-1-5');
    const toggle = within(subgroup).getByRole('button');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');

    fireEvent.click(toggle);
    await waitFor(() => expect(screen.queryByText('Bot created session')).not.toBeInTheDocument());
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    // Other subgroups stay expanded; state is persisted per project + group.
    expect(screen.getByText('Build feature')).toBeInTheDocument();
    const stored = JSON.parse(localStorage.getItem('sidebarSubgroupCollapse:u42') ?? '{}');
    expect(stored['user:42:1::bot:5']).toBe(true);

    fireEvent.click(toggle);
    await waitFor(() => expect(screen.getByText('Bot created session')).toBeInTheDocument());
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
  });

  it('keeps subgroup sessions visible while searching', async () => {
    localStorage.setItem('workspaceSidebarScope', 'all');
    localStorage.setItem(
      'sidebarSubgroupCollapse:u42',
      JSON.stringify({ 'user:42:1::bot:5': true }),
    );
    hoisted.projectSessions = {
      '1': [
        {
          bot_id: 5,
          bot_name: '运营助手',
          sessions: [
            makeWs(70, 'running', 'Bot created session', '钳子AI', { bot_id: 5, kind: 'agent' }),
          ],
        },
      ],
      '2': [],
    };
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);

    fireEvent.click(screen.getByText('钳子AI'));
    await waitFor(() => expect(screen.getByTestId('session-subgroup-1-5')).toBeInTheDocument());
    expect(screen.queryByText('Bot created session')).not.toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText(/搜索|Search/i), {
      target: { value: 'Bot created' },
    });
    await waitFor(() => expect(screen.getByText('Bot created session')).toBeInTheDocument());
  });

  it('hides sessions of a collapsed project', async () => {
    localStorage.setItem('workspaceSidebarScope', 'all');
    mockRouter.params = { sessionId: '11' };
    mockRouter.pathname = '/sessions/11';
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    await waitFor(() => expect(screen.getByText('Build feature')).toBeInTheDocument());
    expect(screen.queryByText('SQLite WAL 切换')).not.toBeInTheDocument();
  });

  it('toggles scope and persists choice to localStorage', async () => {
    const SessionSidebar = await importSidebar();
    renderWithProviders(<SessionSidebar />);
    expect(screen.getByText(/需要我关注|Needs my attention/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^全部$|^All$/ }));
    expect(localStorage.getItem('workspaceSidebarScope')).toBe('all');
    expect(screen.queryByText(/需要我关注|Needs my attention/i)).not.toBeInTheDocument();
  });
});
