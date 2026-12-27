import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';

const state = vi.hoisted(() => ({
  bots: [] as Bot[],
  listBots: vi.fn(),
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
    state.listBots.mockImplementation(() => Promise.resolve(state.bots));
  });

  it('renders a migration notice with links to Owner settings and Bot connections', async () => {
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

    // Config controls and the legacy read-only data list are gone.
    expect(screen.queryByText(/历史项目级 IM 数据/)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /新建渠道/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /自动配置|开始接入/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /批准/ })).not.toBeInTheDocument();
  });

  it('shows the no-bots hint when there are no Bots', async () => {
    render(wrap(<ProjectImBotPanel projectId={11} />));
    expect(await screen.findByText('还没有 Bot，请先在 Bot 设置中创建。')).toBeInTheDocument();
  });
});
