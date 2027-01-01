import React from 'react';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useAuthStore } from '@/stores/auth-store';
import { useThemeStore } from '@/stores/theme-store';
import { IME_BRAND_FOCUS_ID } from '@/lib/ime-caret-fix';

const routerState = vi.hoisted(() => ({
  pathname: '/sessions',
  navigate: vi.fn(),
}));

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    className,
    ...rest
  }: {
    children?: React.ReactNode;
    to?: string;
    className?: string;
    [key: string]: unknown;
  }) => (
    <a href={to ?? '#'} className={className} {...rest}>
      {children}
    </a>
  ),
  useNavigate: () => routerState.navigate,
  useRouterState: () => ({ location: { pathname: routerState.pathname } }),
}));

const mockState = vi.hoisted(() => ({
  sessions: [] as Array<{ id: number; status: string }>,
  dashboards: [] as Array<{ id: number; name: string }>,
  pendingPermTotal: 0,
}));

vi.mock('@/lib/hooks/use-sessions', () => ({
  useSessions: () => ({ sessions: mockState.sessions }),
}));

const listDashboards = vi.hoisted(() =>
  vi.fn(() => Promise.resolve(mockState.dashboards)),
);
vi.mock('@/lib/dashboards-api', () => ({
  listDashboards,
}));

vi.mock('@/stores/notification-ws-store', () => ({
  usePermissionPendingTotal: () => mockState.pendingPermTotal,
}));

import { GlobalRail } from './global-rail';

function renderRail() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <GlobalRail />
    </QueryClientProvider>,
  );
}

async function settleQueries() {
  await waitFor(() => {
    expect(listDashboards).toHaveBeenCalled();
  });
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
}

beforeEach(() => {
  routerState.pathname = '/sessions';
  routerState.navigate.mockReset();
  mockState.sessions = [];
  mockState.dashboards = [];
  mockState.pendingPermTotal = 0;
  listDashboards.mockClear();
  useAuthStore.setState({
    accessToken: null,
    refreshToken: null,
    user: null,
    isAuthenticated: false,
  });
  useThemeStore.setState({ theme: 'system', systemTheme: 'light', resolvedTheme: 'light' });
  document.documentElement.className = '';
});

describe('<GlobalRail />', () => {
  it('replaces the top header with a fixed-width left icon rail', async () => {
    const { container } = renderRail();
    await settleQueries();

    expect(screen.getByTestId('app-rail')).toBeInTheDocument();
    expect(screen.getByTestId('app-rail').className).toContain('w-12');
    expect(container.querySelector('header')).toBeNull();
    expect(screen.queryByRole('banner')).toBeNull();
    // The old mobile hamburger + Sheet trigger is gone.
    expect(screen.queryByRole('button', { name: '菜单' })).toBeNull();
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('renders the Niuniu logo at the top as a focusable home link', async () => {
    renderRail();
    await settleQueries();

    const logoLink = screen.getByRole('link', { name: '牛牛首页' });
    expect(logoLink).toHaveAttribute('href', '/sessions');

    const brand = document.getElementById(IME_BRAND_FOCUS_ID);
    expect(brand).not.toBeNull();
    expect(brand).toHaveAttribute('tabindex', '-1');
    brand?.focus();
    expect(document.activeElement).toBe(brand);
  });

  it('renders icon-only navigation links for the primary destinations', async () => {
    renderRail();
    await settleQueries();

    for (const [name, href] of [
      ['会话', '/sessions'],
      ['项目', '/projects'],
      ['仓库', '/repositories'],
      ['知识库', '/knowledge-bases'],
      ['自动化', '/schedules'],
    ]) {
      const link = screen.getByRole('link', { name });
      expect(link).toHaveAttribute('href', href);
      // Icon-only: no visible text label inside the link.
      expect(link.textContent).toBe('');
    }
    expect(screen.queryByRole('link', { name: /任务建议/ })).toBeNull();
    expect(screen.queryByRole('link', { name: '数据看板' })).toBeNull();
  });

  it('shows the name tooltip on hover and on keyboard focus', async () => {
    const user = userEvent.setup();
    renderRail();
    await settleQueries();

    const projects = screen.getByRole('link', { name: '项目' });
    await user.hover(projects);
    expect(await screen.findByRole('tooltip')).toHaveTextContent('项目');
    await user.unhover(projects);

    const repositories = screen.getByRole('link', { name: '仓库' });
    act(() => {
      repositories.focus();
    });
    await waitFor(() =>
      expect(screen.getByRole('tooltip')).toHaveTextContent('仓库'),
    );
  });

  it('shows the new "自动化" label in the automation tooltip and aria-label', async () => {
    const user = userEvent.setup();
    renderRail();
    await settleQueries();

    const automation = screen.getByRole('link', { name: '自动化' });
    expect(automation).toHaveAttribute('aria-label', '自动化');
    expect(automation).toHaveAttribute('href', '/schedules');
    await user.hover(automation);
    expect(await screen.findByRole('tooltip')).toHaveTextContent('自动化');
  });

  it('highlights the active destination with aria-current and brand styling', async () => {
    routerState.pathname = '/projects/12';
    renderRail();
    await settleQueries();

    const projects = screen.getByRole('link', { name: '项目' });
    expect(projects).toHaveAttribute('aria-current', 'page');
    expect(projects.className).toContain('bg-brand-soft');
    expect(projects.className).toContain('text-brand');

    const workspaces = screen.getByRole('link', { name: '会话' });
    expect(workspaces).not.toHaveAttribute('aria-current');
  });

  it.each(['/sessions', '/sessions/123', '/bots/3', '/bot-groups/1'])(
    'marks the sessions entry active on %s',
    async (pathname) => {
      routerState.pathname = pathname;
      renderRail();
      await settleQueries();

      const sessions = screen.getByRole('link', { name: '会话' });
      expect(sessions).toHaveAttribute('aria-current', 'page');
      expect(sessions).toHaveAttribute('data-active', 'true');
      expect(sessions.className).toContain('bg-brand-soft');
      expect(sessions.className).toContain('text-brand');
      expect(sessions.className).toContain('ring-1');
      expect(sessions.className).toContain('ring-brand/30');
      expect(sessions.className).toContain('shadow-sm');
      expect(within(sessions).getByTestId('rail-active-indicator')).toBeInTheDocument();

      for (const name of ['项目', '仓库', '知识库']) {
        const link = screen.getByRole('link', { name });
        expect(link).not.toHaveAttribute('aria-current');
        expect(link).toHaveAttribute('data-active', 'false');
        expect(link.className).not.toContain('bg-brand-soft');
        expect(within(link).queryByTestId('rail-active-indicator')).toBeNull();
      }
    },
  );

  it.each(['/projects', '/projects/2', '/repositories', '/knowledge-bases', '/schedules'])(
    'does not mark the sessions entry active on %s',
    async (pathname) => {
      routerState.pathname = pathname;
      renderRail();
      await settleQueries();

      const sessions = screen.getByRole('link', { name: '会话' });
      expect(sessions).not.toHaveAttribute('aria-current');
      expect(sessions).toHaveAttribute('data-active', 'false');
      expect(sessions.className).not.toContain('bg-brand-soft');
      expect(sessions.className).not.toContain('ring-brand/30');
      expect(within(sessions).queryByTestId('rail-active-indicator')).toBeNull();
    },
  );

  it.each([
    ['/projects', '项目'],
    ['/projects/2', '项目'],
  ])('keeps the projects entry active on %s without activating sessions', async (pathname, name) => {
    routerState.pathname = pathname;
    renderRail();
    await settleQueries();

    const projects = screen.getByRole('link', { name });
    expect(projects).toHaveAttribute('aria-current', 'page');
    expect(projects).toHaveAttribute('data-active', 'true');
    expect(projects.className).toContain('ring-1');
    expect(within(projects).getByTestId('rail-active-indicator')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '会话' })).not.toHaveAttribute('aria-current');
  });

  it('shows dashboards only when at least one dashboard exists', async () => {
    renderRail();
    await settleQueries();
    expect(screen.queryByRole('link', { name: '数据看板' })).toBeNull();
  });

  it('shows the dashboards entry when dashboards exist', async () => {
    mockState.dashboards = [{ id: 1, name: 'Ops' }];
    renderRail();
    await settleQueries();

    const link = await screen.findByRole('link', { name: '数据看板' });
    expect(link).toHaveAttribute('href', '/dashboards');
  });

  it('no longer exposes an intake entry', async () => {
    renderRail();
    await settleQueries();
    expect(screen.queryByRole('link', { name: /任务建议/ })).toBeNull();
    expect(screen.queryByTestId('rail-intake-count')).toBeNull();
  });

  it('shows active / permission badges with full tooltip meaning', async () => {
    mockState.sessions = [
      { id: 1, status: 'running' },
      { id: 2, status: 'attention' },
      { id: 3, status: 'done' },
    ];
    mockState.pendingPermTotal = 2;
    const user = userEvent.setup();
    renderRail();
    await settleQueries();

    expect(screen.getByTestId('rail-workspaces-count')).toHaveTextContent('2');
    expect(screen.getByTestId('rail-permission-pending')).toHaveTextContent('2');

    const workspaces = screen.getByRole('link', {
      name: '会话（2 个进行中，2 个待审批）',
    });
    await user.hover(workspaces);
    expect(await screen.findByRole('tooltip')).toHaveTextContent(
      '会话（2 个进行中，2 个待审批）',
    );
    await user.unhover(workspaces);
  });

  it('keeps theme and settings reachable from the bottom section', async () => {
    const user = userEvent.setup();
    renderRail();
    await settleQueries();

    expect(screen.getByRole('link', { name: '设置' })).toHaveAttribute('href', '/settings');
    // Main-nav destinations are not duplicated in the footer.
    const nav = screen.getByRole('navigation', { name: '主导航' });
    expect(within(nav).getByRole('link', { name: '自动化' })).toHaveAttribute('href', '/schedules');

    await user.click(screen.getByRole('button', { name: '切换主题' }));
    await user.click(await screen.findByRole('menuitemradio', { name: /深色/ }));
    expect(useThemeStore.getState().theme).toBe('dark');
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });

  it('places the nodes entry last in the primary nav after automation', async () => {
    renderRail();
    await settleQueries();

    const nav = screen.getByRole('navigation', { name: '主导航' });
    const labels = within(nav)
      .getAllByRole('link')
      .map((link) => link.getAttribute('aria-label'));
    expect(labels).toEqual(['会话', '项目', '仓库', '知识库', '自动化', '节点']);
    expect(within(nav).getByRole('link', { name: '节点' })).toHaveAttribute('href', '/nodes');

    // The footer holds only utility entries (theme/settings/account).
    const rail = screen.getByTestId('app-rail');
    const footerLinks = within(rail)
      .getAllByRole('link')
      .filter((link) => !nav.contains(link));
    expect(footerLinks.map((l) => l.getAttribute('href'))).not.toContain('/schedules');
  });

  it('hides the account menu and logout when unauthenticated', async () => {
    renderRail();
    await settleQueries();

    expect(screen.queryByRole('button', { name: '账户' })).toBeNull();
    expect(screen.queryByText('退出登录')).toBeNull();
  });

  it('shows the account menu with username and logout when authenticated', async () => {
    useAuthStore.setState({
      accessToken: 'token',
      refreshToken: null,
      isAuthenticated: true,
      user: { id: 7, username: 'alice', display_name: 'Alice Smith', role: 'admin' },
    });
    const user = userEvent.setup();
    renderRail();
    await settleQueries();

    const account = screen.getByRole('button', { name: '账户' });
    expect(account).toHaveTextContent('AS');

    await user.click(account);
    const menu = await screen.findByRole('menu');
    expect(within(menu).getByText('Alice Smith')).toBeInTheDocument();

    await user.click(within(menu).getByRole('menuitem', { name: '退出登录' }));
    expect(useAuthStore.getState().isAuthenticated).toBe(false);
    expect(routerState.navigate).toHaveBeenCalledWith({ to: '/login' });
  });

  it('uses the same inactive style for automation as other nav entries', async () => {
    routerState.pathname = '/sessions';
    renderRail();
    await settleQueries();

    const automation = screen.getByRole('link', { name: '自动化' });
    const projects = screen.getByRole('link', { name: '项目' });
    expect(automation).not.toHaveAttribute('aria-current');
    expect(automation).toHaveAttribute('data-active', 'false');
    expect(automation.className).toBe(projects.className);
    expect(automation.className).toContain('text-muted-foreground');
    expect(automation.className).not.toContain('text-info');
  });

  it('marks the schedules entry active on /schedules with the default brand style', async () => {
    routerState.pathname = '/projects';
    const first = renderRail();
    await settleQueries();
    const activeProjectsClass = screen.getByRole('link', { name: '项目' }).className;
    first.unmount();

    routerState.pathname = '/schedules';
    renderRail();
    await settleQueries();

    const schedules = screen.getByRole('link', { name: '自动化' });
    expect(schedules).toHaveAttribute('aria-current', 'page');
    expect(schedules).toHaveAttribute('data-active', 'true');
    expect(schedules.className).toBe(activeProjectsClass);
    expect(schedules.className).toContain('bg-brand-soft');
    expect(schedules.className).toContain('text-brand');
    expect(schedules.className).toContain('ring-1');
    expect(schedules.className).toContain('ring-brand/30');
    expect(schedules.className).not.toContain('text-info');
    const indicator = within(schedules).getByTestId('rail-active-indicator');
    expect(indicator).toBeInTheDocument();
    expect(indicator.className).toContain('bg-brand');
    expect(indicator.className).not.toContain('bg-info');
  });
});
