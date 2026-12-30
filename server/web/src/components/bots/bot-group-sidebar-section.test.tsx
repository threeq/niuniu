import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { BotGroup } from '@/types/bot';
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
    title,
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
      <a href={href} className={className} title={title} {...rest}>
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
  groups: [] as BotGroup[],
  isLoading: false,
  isError: false,
  error: null as Error | null,
  refetch: vi.fn(),
  create: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotGroups: () => ({
    data: dataMock.groups,
    isLoading: dataMock.isLoading,
    isError: dataMock.isError,
    error: dataMock.error,
    refetch: dataMock.refetch,
  }),
  useCreateBotGroup: () => ({ mutateAsync: dataMock.create, isPending: false }),
  useUpdateBotGroup: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

function makeGroup(overrides: Partial<BotGroup> = {}): BotGroup {
  return {
    id: 1,
    owner_type: 'user',
    owner_id: 0,
    name: '运营协作组',
    description: '日常运营协作',
    status: 'active',
    settings: {},
    created_by: null,
    member_count: 2,
    created_at: '2026-12-29T00:00:00Z',
    updated_at: '2026-12-29T00:00:00Z',
    ...overrides,
  };
}

async function renderSection() {
  const { BotGroupSidebarSection } = await import('./bot-group-sidebar-section');
  return render(
    <I18nextProvider i18n={i18n}>
      <BotGroupSidebarSection />
    </I18nextProvider>,
  );
}

describe('BotGroupSidebarSection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    routerMock.pathname = '/workspaces';
    useAuthStore.setState({ user: null });
    useOrgStore.setState({ myOrgs: [] });
    dataMock.groups = [makeGroup()];
    dataMock.isLoading = false;
    dataMock.isError = false;
    dataMock.error = null;
    dataMock.refetch.mockResolvedValue({ data: dataMock.groups });
    dataMock.create.mockResolvedValue(makeGroup({ id: 7, name: '新讨论组' }));
  });

  it('lists groups with member counts and links to the group chat page', async () => {
    await renderSection();
    expect(screen.getByTestId('bot-group-sidebar-section')).toBeInTheDocument();
    const item = screen.getByTestId('group-sidebar-item-1');
    expect(item).toHaveTextContent('运营协作组');
    expect(item).toHaveTextContent('2 个成员');
    expect(item).toHaveAttribute('href', '/bot-groups/1');
  });

  it('highlights the active group when on its chat page', async () => {
    routerMock.pathname = '/bot-groups/1';
    await renderSection();
    const item = screen.getByTestId('group-sidebar-item-1');
    expect(item).toHaveAttribute('aria-current', 'page');
    expect(item).toHaveAttribute('data-active', 'true');
  });

  it('creates a group and navigates to its chat page', async () => {
    await renderSection();
    fireEvent.click(screen.getByTestId('sidebar-create-group-button'));
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '新讨论组' } });
    fireEvent.change(screen.getByLabelText('描述'), { target: { value: '协作说明' } });
    fireEvent.click(screen.getByTestId('save-group-button'));
    await waitFor(() =>
      expect(dataMock.create).toHaveBeenCalledWith({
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

  it('shows empty and error states', async () => {
    dataMock.groups = [];
    const { unmount } = await renderSection();
    expect(screen.getByText('还没有 Bot 讨论组')).toBeInTheDocument();
    unmount();

    dataMock.groups = [];
    dataMock.isError = true;
    dataMock.error = new Error('boom');
    await renderSection();
    expect(screen.getByText(/加载讨论组失败/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    expect(dataMock.refetch).toHaveBeenCalled();
  });
});
