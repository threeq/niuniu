import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { ImBotChannel, ImBotPendingChat } from '@/types/imbot';

const mock = vi.hoisted(() => ({
  channels: [] as ImBotChannel[],
  requests: [] as ImBotPendingChat[],
  bots: [] as Bot[],
  listChannels: vi.fn(),
  listChatRequests: vi.fn(),
  updateChannel: vi.fn(),
  deleteChannel: vi.fn(),
  testChannel: vi.fn(),
  createChannel: vi.fn(),
  listBots: vi.fn(),
  createBinding: vi.fn(),
  approveChatRequest: vi.fn(),
  rejectChatRequest: vi.fn(),
  confirm: vi.fn(),
}));

vi.mock('@/lib/imbot-api', () => ({
  imbotOwnerApi: {
    listChannels: mock.listChannels,
    listChatRequests: mock.listChatRequests,
    updateChannel: mock.updateChannel,
    deleteChannel: mock.deleteChannel,
    testChannel: mock.testChannel,
    createChannel: mock.createChannel,
    approveChatRequest: mock.approveChatRequest,
    rejectChatRequest: mock.rejectChatRequest,
  },
}));

vi.mock('@/lib/bot-api', () => ({
  botApi: { list: mock.listBots },
  botBindingApi: { create: mock.createBinding },
}));

vi.mock('@/lib/confirm', () => ({
  confirm: (...args: unknown[]) => mock.confirm(...args),
}));

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

vi.mock('./use-writable-projects', () => ({
  useWritableProjects: () => ({
    projects: [
      { id: 11, name: 'Alpha', description: null, status: 'active', created_at: '', updated_at: '' },
    ],
    isLoading: false,
  }),
}));

vi.mock('./add-bot-dialog', () => ({
  AddBotDialog: () => null,
}));

vi.mock('@/components/ui/select', () => ({
  Select: ({
    value,
    onValueChange,
    disabled,
    children,
  }: {
    value?: string;
    onValueChange?: (value: string) => void;
    disabled?: boolean;
    children?: React.ReactNode;
  }) => (
    <select
      value={value ?? ''}
      disabled={disabled}
      onChange={(e) => onValueChange?.(e.target.value)}
    >
      {children}
    </select>
  ),
  SelectTrigger: () => null,
  SelectValue: () => null,
  SelectContent: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectItem: ({ value, children }: { value: string; children?: React.ReactNode }) => (
    <option value={value}>{children}</option>
  ),
}));

import { ImBotSettings } from './index';

function makeChannel(overrides: Partial<ImBotChannel> = {}): ImBotChannel {
  return {
    id: 7,
    channel_type: 'lark',
    name: '团队飞书',
    connection_mode: 'stream',
    status: 'active',
    has_credential: true,
    online: true,
    online_status: 'online',
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

function makeBot(overrides: Partial<Bot> = {}): Bot {
  return {
    id: 1,
    owner_type: 'user',
    owner_id: 1,
    name: '运营助手',
    description: '',
    avatar: '',
    default_project_id: 11,
    main_workspace_id: null,
    status: 'active',
    settings: {},
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

function renderSettings() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <ImBotSettings />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('ImBotSettings', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mock.channels = [];
    mock.requests = [];
    mock.bots = [makeBot()];
    mock.listChannels.mockImplementation(() => Promise.resolve(mock.channels));
    mock.listChatRequests.mockImplementation(() => Promise.resolve(mock.requests));
    mock.listBots.mockImplementation(() => Promise.resolve(mock.bots));
    mock.updateChannel.mockImplementation((id: number, input: Partial<ImBotChannel>) =>
      Promise.resolve({ ...makeChannel(), id, ...input }),
    );
    mock.deleteChannel.mockResolvedValue(undefined);
    mock.testChannel.mockResolvedValue({ ok: true });
    mock.confirm.mockResolvedValue(true);
    mock.approveChatRequest.mockResolvedValue({ legacyFallback: false });
    mock.rejectChatRequest.mockResolvedValue(undefined);
    mock.createBinding.mockResolvedValue({});
  });

  it('lists Owner channel connections (same type allowed) with online status and pending requests', async () => {
    mock.channels = [
      makeChannel(),
      makeChannel({ id: 8, name: '备用飞书', online: false, online_status: 'offline', status: 'disabled' }),
    ];
    mock.requests = [
      {
        id: 5,
        channel_id: 7,
        chat_ext_id: 'oc_abc',
        chat_name: 'Design chat',
        status: 'pending',
        project_id: null,
      },
    ];
    renderSettings();

    expect(await screen.findByText('团队飞书')).toBeInTheDocument();
    expect(screen.getByText('备用飞书')).toBeInTheDocument();
    expect(screen.getByText('在线')).toBeInTheDocument();
    expect(screen.getByText('离线')).toBeInTheDocument();
    expect(screen.getByText('有 1 个会话请求待审批')).toBeInTheDocument();
    expect(screen.getByText('Design chat')).toBeInTheDocument();
    // No per-project chat assignment UI remains in Owner settings.
    expect(screen.queryByText(/改派/)).not.toBeInTheDocument();
    expect(screen.queryByText(/解除绑定/)).not.toBeInTheDocument();
  });

  it('enables/disables, tests, edits and deletes a channel connection', async () => {
    mock.channels = [makeChannel()];
    renderSettings();
    expect(await screen.findByText('团队飞书')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '停用' }));
    await waitFor(() =>
      expect(mock.updateChannel).toHaveBeenCalledWith(7, { status: 'disabled' }),
    );

    fireEvent.click(screen.getByRole('button', { name: '测试' }));
    await waitFor(() => expect(mock.testChannel).toHaveBeenCalledWith(7));

    fireEvent.click(screen.getByRole('button', { name: '编辑连接' }));
    fireEvent.change(screen.getByLabelText('连接名称'), { target: { value: '主飞书' } });
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'webhook' } });
    fireEvent.click(screen.getByTitle('保存'));
    await waitFor(() =>
      expect(mock.updateChannel).toHaveBeenCalledWith(7, {
        name: '主飞书',
        connection_mode: 'webhook',
      }),
    );

    fireEvent.click(screen.getByRole('button', { name: '删除' }));
    await waitFor(() => expect(mock.confirm).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(mock.deleteChannel).toHaveBeenCalledWith(7));
  });

  it('shows loading and error states for channel connections', async () => {
    mock.listChannels.mockRejectedValueOnce(new Error('boom'));
    renderSettings();
    expect(await screen.findByRole('alert')).toHaveTextContent('渠道连接加载失败。');
  });

  it('shows an empty state when there are no channel connections', async () => {
    renderSettings();
    expect(await screen.findByText('还没有渠道连接。新增一个即可接入 IM。')).toBeInTheDocument();
  });
});
