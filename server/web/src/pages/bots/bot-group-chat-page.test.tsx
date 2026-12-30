import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { toast } from 'sonner';
import i18n from '@/i18n';
import type { Bot, BotGroup, BotGroupMember, BotGroupMessage } from '@/types/bot';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';

const routerMock = vi.hoisted(() => ({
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
  useRouterState: () => ({ location: { pathname: '/bot-groups/1' } }),
}));

vi.mock('@/pages/workspaces/workspace-sidebar', () => ({
  WorkspaceSidebar: () => <div data-testid="workspace-sidebar" />,
}));
vi.mock('@/pages/workspaces/collapsed-sidebar-rail', () => ({
  CollapsedSidebarRail: () => <div data-testid="collapsed-sidebar-rail" />,
}));
vi.mock('@/hooks/use-media-query', () => ({
  useIsMobile: () => false,
}));

const state = vi.hoisted(() => ({
  groups: [] as BotGroup[],
  bots: [] as Bot[],
  members: {} as Record<string, BotGroupMember[]>,
  messages: {} as Record<string, BotGroupMessage[]>,
  isLoading: false,
  groupsError: null as Error | null,
  refetch: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  remove: vi.fn(),
  addMember: vi.fn(),
  removeMember: vi.fn(),
  sendMessage: vi.fn(),
  retryDelivery: vi.fn(),
  refetchMessages: vi.fn(),
}));

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotGroups: () => ({
    data: state.groups,
    isLoading: state.isLoading,
    isError: !!state.groupsError,
    error: state.groupsError,
    refetch: state.refetch,
  }),
  useBots: () => ({ data: state.bots, isLoading: false }),
  useBotGroupMembers: (groupId: unknown) => ({
    data: state.members[String(groupId)] ?? [],
    isLoading: false,
    isError: false,
    error: null,
  }),
  useBotGroupMessages: (groupId: unknown) => ({
    data: state.messages[String(groupId)] ?? [],
    isLoading: false,
    isError: false,
    error: null,
    refetch: state.refetchMessages,
  }),
  useCreateBotGroup: () => ({ mutateAsync: state.create, isPending: false }),
  useUpdateBotGroup: () => ({ mutateAsync: state.update, isPending: false }),
  useDeleteBotGroup: () => ({ mutateAsync: state.remove, isPending: false }),
  useAddBotGroupMember: () => ({ mutateAsync: state.addMember, isPending: false }),
  useRemoveBotGroupMember: () => ({ mutateAsync: state.removeMember, isPending: false }),
  useSendBotGroupMessage: () => ({ mutateAsync: state.sendMessage, isPending: false }),
  useRetryBotGroupDelivery: () => ({ mutateAsync: state.retryDelivery, isPending: false }),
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
    member_count: 1,
    created_at: '2026-12-29T00:00:00Z',
    updated_at: '2026-12-29T00:00:00Z',
    ...overrides,
  };
}

function makeBot(overrides: Partial<Bot> = {}): Bot {
  return {
    id: 1,
    owner_type: 'user',
    owner_id: 0,
    name: '运营助手',
    description: '',
    avatar: '',
    default_project_id: null,
    main_workspace_id: null,
    status: 'active',
    settings: {},
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

function makeMember(overrides: Partial<BotGroupMember> = {}): BotGroupMember {
  return {
    id: 10,
    group_id: 1,
    bot_id: 1,
    bot_name: '运营助手',
    bot_avatar: '',
    bot_status: 'active',
    owner_type: 'user',
    owner_id: 0,
    role: 'member',
    enabled: true,
    joined_at: '',
    created_at: '',
    ...overrides,
  };
}

function makeMessage(overrides: Partial<BotGroupMessage> = {}): BotGroupMessage {
  return {
    id: 100,
    group_id: 1,
    sender_type: 'bot',
    sender_bot_id: 1,
    sender_bot_name: '运营助手',
    sender_user_id: null,
    to_bot_id: null,
    to_bot_name: '',
    kind: 'message',
    parent_message_id: null,
    content: '大家好，同步一下进度',
    metadata: {},
    created_at: '2026-12-29T01:02:03Z',
    ...overrides,
  };
}

async function renderPage(groupId = '1') {
  const { BotGroupChatPage } = await import('./bot-group-chat-page');
  return render(
    <I18nextProvider i18n={i18n}>
      <BotGroupChatPage groupId={groupId} />
    </I18nextProvider>,
  );
}

describe('BotGroupChatPage', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.setState({ user: null });
    useOrgStore.setState({ myOrgs: [] });
    routerMock.navigate.mockResolvedValue(undefined);
    state.groups = [makeGroup()];
    state.bots = [
      makeBot({ id: 1, name: '运营助手' }),
      makeBot({ id: 2, name: '客服助手' }),
      makeBot({ id: 3, name: '外部 Bot', owner_type: 'user', owner_id: 9 }),
      makeBot({ id: 4, name: '归档 Bot', status: 'archived' }),
    ];
    state.members = {
      '1': [makeMember()],
    };
    state.messages = {
      '1': [
        makeMessage(),
        makeMessage({
          id: 101,
          sender_bot_name: '运营助手',
          to_bot_id: 2,
          to_bot_name: '客服助手',
          content: '请协助处理',
          kind: 'delegate',
        }),
      ],
    };
    state.isLoading = false;
    state.groupsError = null;
    state.refetch.mockResolvedValue({ data: state.groups });
    state.create.mockResolvedValue(makeGroup({ id: 7, name: '新讨论组' }));
    state.update.mockResolvedValue(makeGroup({ name: '已更新组' }));
    state.remove.mockResolvedValue(undefined);
    state.addMember.mockResolvedValue(makeMember({ id: 11, bot_id: 2, bot_name: '客服助手' }));
    state.removeMember.mockResolvedValue(undefined);
    state.sendMessage.mockResolvedValue(
      makeMessage({
        id: 102,
        sender_type: 'user',
        sender_bot_id: null,
        sender_bot_name: '',
        sender_user_id: 1,
        content: 'Owner 消息',
      }),
    );
    state.refetchMessages.mockResolvedValue({ data: state.messages['1'] });
    state.retryDelivery.mockResolvedValue({
      message_id: 103,
      group_id: 1,
      deliveries: [{ bot_id: 2, bot_name: '客服助手', status: 'delivered' }],
      retried: [{ bot_id: 2, bot_name: '客服助手', status: 'delivered' }],
    });
  });

  it('shows the group header, members and read-only messages, and only offers same-owner active bots', async () => {
    await renderPage();
    const header = screen.getByTestId('group-chat-header');
    expect(header).toHaveTextContent('运营协作组');
    expect(header).toHaveTextContent('日常运营协作');
    expect(header).toHaveTextContent('1 个成员');
    expect(screen.getByTestId('group-member-1')).toHaveTextContent('运营助手');
    expect(screen.getByTestId('group-message-100')).toHaveTextContent('大家好，同步一下进度');
    expect(screen.getByTestId('group-message-100')).toHaveTextContent('组内广播');
    expect(screen.getByTestId('group-message-101')).toHaveTextContent('发送给 客服助手');

    const select = screen.getByLabelText('选择同 Owner 的 Bot') as HTMLSelectElement;
    const optionNames = Array.from(select.options).map((o) => o.textContent);
    expect(optionNames).toContain('客服助手');
    expect(optionNames).not.toContain('外部 Bot');
    expect(optionNames).not.toContain('归档 Bot');
  });

  it('adds and removes members', async () => {
    await renderPage();
    const select = screen.getByLabelText('选择同 Owner 的 Bot');
    fireEvent.change(select, { target: { value: '2' } });
    fireEvent.click(screen.getByTestId('add-member-button'));
    await waitFor(() => expect(state.addMember).toHaveBeenCalledWith({ botId: 2 }));

    fireEvent.click(screen.getByRole('button', { name: '移除 运营助手' }));
    await waitFor(() => expect(state.removeMember).toHaveBeenCalledWith(1));
  });

  it('toggles the members section from the header', async () => {
    await renderPage();
    expect(screen.getByTestId('group-members')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('toggle-members-button'));
    expect(screen.queryByTestId('group-members')).not.toBeInTheDocument();
  });

  it('edits and deletes the group', async () => {
    await renderPage();
    fireEvent.click(screen.getByTestId('edit-group-button'));
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '已更新组' } });
    fireEvent.click(screen.getByTestId('save-group-button'));
    await waitFor(() =>
      expect(state.update).toHaveBeenCalledWith({ name: '已更新组', description: '日常运营协作' }),
    );

    fireEvent.click(screen.getByTestId('delete-group-button'));
    fireEvent.click(screen.getByRole('button', { name: '确认删除' }));
    await waitFor(() =>
      expect(state.remove).toHaveBeenCalledWith({ groupId: 1, owner: 'user:0' }),
    );
    await waitFor(() =>
      expect(routerMock.navigate).toHaveBeenCalledWith({ to: '/workspaces' }),
    );
  });

  it('shows a not-found state for unknown/deleted groups', async () => {
    state.groups = [];
    await renderPage();
    expect(screen.getByText('讨论组不存在或已被删除。')).toBeInTheDocument();
  });

  it('sends a broadcast message without waking a bot and refreshes messages', async () => {
    await renderPage();
    const input = screen.getByTestId('group-message-input');
    const sendButton = screen.getByTestId('send-group-message-button');
    expect(sendButton).toBeDisabled();

    fireEvent.change(input, { target: { value: '  Owner 消息  ' } });
    expect(sendButton).not.toBeDisabled();
    fireEvent.click(sendButton);

    await waitFor(() => expect(state.sendMessage).toHaveBeenCalledWith({ content: 'Owner 消息' }));
    expect(state.refetchMessages).toHaveBeenCalled();
    await waitFor(() => expect(input).toHaveValue(''));
  });

  it('sends a targeted message to a selected member bot', async () => {
    state.members = {
      '1': [makeMember(), makeMember({ id: 12, bot_id: 2, bot_name: '客服助手' })],
    };
    await renderPage();
    const targetSelect = screen.getByLabelText('发送目标') as HTMLSelectElement;
    const optionNames = Array.from(targetSelect.options).map((o) => o.textContent);
    expect(optionNames).toContain('仅记录（不唤醒 Bot）');
    expect(optionNames).toContain('客服助手');
    expect(optionNames).not.toContain('外部 Bot');

    fireEvent.change(screen.getByTestId('group-message-input'), { target: { value: '请处理' } });
    fireEvent.change(targetSelect, { target: { value: '2' } });
    fireEvent.click(screen.getByTestId('send-group-message-button'));

    await waitFor(() =>
      expect(state.sendMessage).toHaveBeenCalledWith({ content: '请处理', to_bot_id: 2 }),
    );
    expect(state.refetchMessages).toHaveBeenCalled();
  });

  it('selects a target bot via quick @ mention', async () => {
    state.members = {
      '1': [makeMember(), makeMember({ id: 12, bot_id: 2, bot_name: '客服助手' })],
    };
    await renderPage();
    fireEvent.click(screen.getByTestId('quick-mention-2'));
    const targetSelect = screen.getByLabelText('发送目标') as HTMLSelectElement;
    expect(targetSelect).toHaveValue('2');

    fireEvent.change(screen.getByTestId('group-message-input'), { target: { value: '请处理' } });
    fireEvent.click(screen.getByTestId('send-group-message-button'));
    await waitFor(() =>
      expect(state.sendMessage).toHaveBeenCalledWith({ content: '请处理', to_bot_id: 2 }),
    );
  });

  it('keeps the composer when sending fails', async () => {
    state.sendMessage.mockRejectedValueOnce(new Error('network'));
    await renderPage();
    const input = screen.getByTestId('group-message-input');
    fireEvent.change(input, { target: { value: '会失败的消息' } });
    fireEvent.click(screen.getByTestId('send-group-message-button'));

    await waitFor(() => expect(state.sendMessage).toHaveBeenCalled());
    expect(state.refetchMessages).not.toHaveBeenCalled();
    expect(input).toHaveValue('会失败的消息');
  });

  it('shows failed delivery reason and retries delivery from the message list', async () => {
    state.messages = {
      '1': [
        makeMessage(),
        makeMessage({
          id: 103,
          to_bot_id: 2,
          to_bot_name: '客服助手',
          content: '请协助处理',
          metadata: {
            deliveries: [
              {
                bot_id: 2,
                bot_name: '客服助手',
                status: 'failed',
                reason: 'delivery_failed',
                retry_count: 1,
              },
            ],
          },
        }),
      ],
    };
    await renderPage();
    expect(screen.queryByTestId('group-message-delivery-failed-100')).not.toBeInTheDocument();
    const failedBox = screen.getByTestId('group-message-delivery-failed-103');
    expect(failedBox).toHaveTextContent('投递失败');
    expect(failedBox).toHaveTextContent('客服助手：投递失败');
    expect(failedBox).toHaveTextContent('已重试 1 次');

    fireEvent.click(screen.getByTestId('retry-delivery-103'));
    await waitFor(() => expect(state.retryDelivery).toHaveBeenCalledWith({ messageId: 103 }));
    expect(state.refetchMessages).toHaveBeenCalled();
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
  });

  it('shows failure feedback when retrying delivery fails', async () => {
    state.messages = {
      '1': [
        makeMessage({
          id: 103,
          to_bot_id: 2,
          to_bot_name: '客服助手',
          metadata: {
            deliveries: [
              { bot_id: 2, bot_name: '客服助手', status: 'skipped', reason: 'target_paused' },
            ],
          },
        }),
      ],
    };
    state.retryDelivery.mockRejectedValueOnce(new Error('target bot is paused'));
    await renderPage();
    const failedBox = screen.getByTestId('group-message-delivery-failed-103');
    expect(failedBox).toHaveTextContent('目标 Bot 已暂停');

    fireEvent.click(screen.getByTestId('retry-delivery-103'));
    await waitFor(() => expect(state.retryDelivery).toHaveBeenCalledWith({ messageId: 103 }));
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith('重试投递失败：target bot is paused'),
    );
    expect(screen.getByTestId('retry-delivery-103')).not.toBeDisabled();
  });

  it('keeps the failure marker and reports when retry still fails', async () => {
    state.messages = {
      '1': [
        makeMessage({
          id: 103,
          to_bot_id: 2,
          to_bot_name: '客服助手',
          metadata: {
            deliveries: [
              { bot_id: 2, bot_name: '客服助手', status: 'failed', reason: 'delivery_failed' },
            ],
          },
        }),
      ],
    };
    state.retryDelivery.mockResolvedValueOnce({
      message_id: 103,
      group_id: 1,
      deliveries: [{ bot_id: 2, bot_name: '客服助手', status: 'failed', reason: 'delivery_failed', retry_count: 1 }],
      retried: [{ bot_id: 2, bot_name: '客服助手', status: 'failed', reason: 'delivery_failed', retry_count: 1 }],
    });
    await renderPage();
    fireEvent.click(screen.getByTestId('retry-delivery-103'));
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith('重试投递失败：投递失败'),
    );
    expect(state.refetchMessages).toHaveBeenCalled();
  });
});
