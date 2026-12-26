import React from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { ImBotChannel, ImBotChat } from '@/types/imbot';

const state = vi.hoisted(() => ({
  bots: [] as Bot[],
  channels: [] as ImBotChannel[],
  chats: [] as ImBotChat[],
  listBots: vi.fn(),
  listChannels: vi.fn(),
  listChats: vi.fn(),
}));

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    to,
    params,
    search,
    children,
    ...rest
  }: {
    to: string;
    params?: { id?: string };
    search?: { tab?: string };
    children?: React.ReactNode;
  }) => {
    let href = to;
    if (params?.id) href = `/bots/${params.id}`;
    if (search?.tab) href = `${to}?tab=${search.tab}`;
    return (
      <a href={href} {...rest}>
        {children}
      </a>
    );
  },
}));

vi.mock('@/lib/bot-api', () => ({
  botApi: {
    list: state.listBots,
  },
}));

vi.mock('@/lib/imbot-api', () => ({
  imbotApi: {
    listChannels: state.listChannels,
    listChats: state.listChats,
  },
}));

import { ProjectImBotPanel } from './ProjectImBotPanel';

function makeBot(overrides: Partial<Bot> = {}): Bot {
  return {
    id: 2,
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

function makeChannel(overrides: Partial<ImBotChannel> = {}): ImBotChannel {
  return {
    id: 3,
    channel_type: 'lark',
    name: '旧飞书渠道',
    connection_mode: 'stream',
    status: 'active',
    has_credential: true,
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

function makeChat(overrides: Partial<ImBotChat> = {}): ImBotChat {
  return {
    id: 4,
    channel_id: 3,
    chat_ext_id: 'oc_old',
    chat_name: '旧群',
    bind_mode: 'project',
    agent_mode: 'command',
    intake_mode: 'respond',
    pinned_issue_id: null,
    active_issue_id: null,
    status: 'pending',
    paired_by: null,
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>{ui}</I18nextProvider>
    </QueryClientProvider>
  );
}

describe('ProjectImBotPanel', () => {
  beforeEach(() => {
    state.bots = [];
    state.channels = [];
    state.chats = [];
    state.listBots.mockImplementation(() => Promise.resolve(state.bots));
    state.listChannels.mockImplementation(() => Promise.resolve(state.channels));
    state.listChats.mockImplementation(() => Promise.resolve(state.chats));
  });

  it('renders a read-only migration notice with links to Owner settings and Bot connections', async () => {
    state.bots = [makeBot()];
    render(wrap(<ProjectImBotPanel projectId={11} />));

    expect(screen.getByTestId('project-im-migrated')).toBeInTheDocument();
    expect(screen.getByText('IM 配置已迁移')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /管理渠道连接/ })).toHaveAttribute(
      'href',
      '/settings?tab=imbot',
    );
    const botLink = await screen.findByRole('link', { name: /运营助手/ });
    expect(botLink).toHaveAttribute('href', '/bots/2');

    // Config controls from the old project-level UI are gone.
    expect(screen.queryByRole('button', { name: /新建渠道/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /自动配置|开始接入/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /批准/ })).not.toBeInTheDocument();
  });

  it('shows legacy project-level IM data read-only', async () => {
    state.channels = [makeChannel()];
    state.chats = [makeChat()];
    render(wrap(<ProjectImBotPanel projectId={11} />));

    expect(await screen.findByText('旧飞书渠道')).toBeInTheDocument();
    expect(screen.getByText('旧群')).toBeInTheDocument();
    expect(screen.getByText('待审批')).toBeInTheDocument();
    expect(screen.getByText('历史项目级 IM 数据（只读）')).toBeInTheDocument();
  });

  it('shows an empty legacy-data hint when there is no old data', async () => {
    render(wrap(<ProjectImBotPanel projectId={11} />));
    await waitFor(() =>
      expect(screen.getByText('没有历史项目级 IM 数据。')).toBeInTheDocument(),
    );
    expect(screen.getByText('还没有 Bot，请先在 Bot 设置中创建。')).toBeInTheDocument();
  });
});
