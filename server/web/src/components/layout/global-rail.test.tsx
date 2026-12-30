import React from 'react';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useAuthStore } from '@/stores/auth-store';
import { useThemeStore } from '@/stores/theme-store';
import { IME_BRAND_FOCUS_ID } from '@/lib/ime-caret-fix';

const routerState = vi.hoisted(() => ({
  pathname: '/workspaces',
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
  workspaces: [] as Array<{ id: number; status: string }>,
  dashboards: [] as Array<{ id: number; name: string }>,
  intakePending: 0,
  pendingPermTotal: 0,
}));

vi.mock('@/lib/hooks/use-workspaces', () => ({
  useWorkspaces: () => ({ workspaces: mockState.workspaces }),
}));

const listDashboards = vi.hoisted(() =>
  vi.fn(() => Promise.resolve(mockState.dashboards)),
);
const pendingCount = vi.hoisted(() => vi.fn(() => Promise.resolve(mockState.intakePending)));

vi.mock('@/lib/dashboards-api', () => ({
  listDashboards,
}));

vi.mock('@/lib/intake-api', () => ({
  intakeApi: { pendingCount },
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
    expect(pendingCount).toHaveBeenCalled();
  });
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
}

beforeEach(() => {
  routerState.pathname = '/workspaces';
  routerState.navigate.mockReset();
  mockState.workspaces = [];
  mockState.dashboards = [];
  mockState.intakePending = 0;
  mockState.pendingPermTotal = 0;
  listDashboards.mockClear();
  pendingCount.mockClear();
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
    expect(logoLink).toHaveAttribute('href', '/workspaces');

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
      ['会话', '/workspaces'],
      ['项目', '/projects'],
      ['仓库', '/repositories'],
      ['知识库', '/knowledge-bases'],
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

  it('shows the intake entry only while there are pending suggestions', async () => {
    renderRail();
    await settleQueries();
    expect(screen.queryByRole('link', { name: /任务建议/ })).toBeNull();
  });

  it('shows active / permission badges and intake count with full tooltip meaning', async () => {
    mockState.workspaces = [
      { id: 1, status: 'running' },
      { id: 2, status: 'attention' },
      { id: 3, status: 'done' },
    ];
    mockState.pendingPermTotal = 2;
    mockState.intakePending = 3;
    const user = userEvent.setup();
    renderRail();
    await settleQueries();

    expect(screen.getByTestId('rail-workspaces-count')).toHaveTextContent('2');
    expect(screen.getByTestId('rail-permission-pending')).toHaveTextContent('2');
    expect(screen.getByTestId('rail-intake-count')).toHaveTextContent('3');

    const workspaces = screen.getByRole('link', {
      name: '会话（2 个进行中，2 个待审批）',
    });
    await user.hover(workspaces);
    expect(await screen.findByRole('tooltip')).toHaveTextContent(
      '会话（2 个进行中，2 个待审批）',
    );
    await user.unhover(workspaces);

    const intake = screen.getByRole('link', { name: '任务建议（3 条待确认）' });
    expect(intake).toHaveAttribute('href', '/intake');
  });

  it('keeps schedules, theme and settings reachable from the bottom section', async () => {
    const user = userEvent.setup();
    renderRail();
    await settleQueries();

    expect(screen.getByRole('link', { name: '自动AI' })).toHaveAttribute('href', '/schedules');
    expect(screen.getByRole('link', { name: '设置' })).toHaveAttribute('href', '/settings');

    await user.click(screen.getByRole('button', { name: '切换主题' }));
    await user.click(await screen.findByRole('menuitemradio', { name: /深色/ }));
    expect(useThemeStore.getState().theme).toBe('dark');
    expect(document.documentElement.classList.contains('dark')).toBe(true);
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

  it('marks the schedules entry active on /schedules', async () => {
    routerState.pathname = '/schedules';
    renderRail();
    await settleQueries();

    const schedules = screen.getByRole('link', { name: '自动AI' });
    expect(schedules).toHaveAttribute('aria-current', 'page');
    expect(schedules.className).toContain('text-info');
  });
});
