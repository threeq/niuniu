import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot, BotTask } from '@/types/bot';

interface MainResult {
  data?: { bot: Bot; workspace: { id: number } };
  isLoading: boolean;
  error?: unknown;
}

const dataMock = vi.hoisted(() => ({
  main: { isLoading: false } as MainResult,
  bot: { isLoading: false } as { data?: Bot; isLoading: boolean },
  task: { isLoading: false } as { data?: BotTask; isLoading: boolean },
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotMainWorkspace: () => dataMock.main,
  useBot: () => dataMock.bot,
  useBotTask: () => dataMock.task,
}));

vi.mock('@/pages/workspaces/workspace-page', () => ({
  WorkspacePage: ({
    workspaceId,
    botContext,
  }: {
    workspaceId: string;
    botContext?: { bot: Bot; isMain?: boolean; task?: BotTask };
  }) => (
    <div data-testid="workspace-page">
      <span data-testid="workspace-id">{workspaceId}</span>
      <span data-testid="bot-id">{botContext?.bot.id}</span>
      <span data-testid="is-main">{String(Boolean(botContext?.isMain))}</span>
      <span data-testid="task-id">{botContext?.task?.id ?? ''}</span>
    </div>
  ),
}));

vi.mock('./terminal-task-page', () => ({
  TerminalTaskPage: ({ bot, task }: { bot: Bot; task: BotTask }) => (
    <div data-testid="terminal-task-page">
      {bot.id}:{task.id}
    </div>
  ),
}));

const bot: Bot = {
  id: 1,
  owner_type: 'user',
  owner_id: 1,
  name: '运营助手',
  description: '',
  avatar: '',
  default_project_id: 3,
  main_workspace_id: 100,
  status: 'active',
  settings: {},
  created_at: '2026-12-20T00:00:00Z',
  updated_at: '2026-12-20T00:00:00Z',
};

function makeTask(overrides: Partial<BotTask> = {}): BotTask {
  return {
    id: 7,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 1,
    project_id: 3,
    issue_id: null,
    workspace_id: 42,
    task_type: 'agent',
    title: '修复登录页构建失败',
    status: 'running',
    source: 'bot',
    source_ref: 'main:msg-1',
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

function renderWithI18n(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

async function importMainPage() {
  return (await import('./bot-main-page')).BotMainPage;
}

async function importTaskPage() {
  return (await import('./bot-task-page')).BotTaskPage;
}

describe('Bot pages', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    dataMock.main = { isLoading: false };
    dataMock.bot = { isLoading: false };
    dataMock.task = { isLoading: false };
  });

  it('opens the fixed main conversation workspace when a Bot is clicked', async () => {
    dataMock.main = {
      data: { bot, workspace: { id: 100 } },
      isLoading: false,
    };
    const BotMainPage = await importMainPage();
    renderWithI18n(<BotMainPage botId="1" />);

    expect(screen.getByTestId('workspace-page')).toBeInTheDocument();
    expect(screen.getByTestId('workspace-id')).toHaveTextContent('100');
    expect(screen.getByTestId('bot-id')).toHaveTextContent('1');
    expect(screen.getByTestId('is-main')).toHaveTextContent('true');
    expect(screen.getByTestId('task-id')).toHaveTextContent('');
  });

  it('opens an Agent task in the shared conversation workspace UI', async () => {
    dataMock.bot = { data: bot, isLoading: false };
    dataMock.task = { data: makeTask(), isLoading: false };
    const BotTaskPage = await importTaskPage();
    renderWithI18n(<BotTaskPage botId="1" taskId="7" />);

    expect(screen.getByTestId('workspace-page')).toBeInTheDocument();
    expect(screen.getByTestId('workspace-id')).toHaveTextContent('42');
    expect(screen.getByTestId('bot-id')).toHaveTextContent('1');
    expect(screen.getByTestId('is-main')).toHaveTextContent('false');
    expect(screen.getByTestId('task-id')).toHaveTextContent('7');
    expect(screen.queryByTestId('terminal-task-page')).not.toBeInTheDocument();
  });

  it('opens a Terminal task in the terminal-first page', async () => {
    dataMock.bot = { data: bot, isLoading: false };
    dataMock.task = {
      data: makeTask({ id: 8, task_type: 'terminal', workspace_id: 43 }),
      isLoading: false,
    };
    const BotTaskPage = await importTaskPage();
    renderWithI18n(<BotTaskPage botId="1" taskId="8" />);

    expect(screen.getByTestId('terminal-task-page')).toHaveTextContent('1:8');
    expect(screen.queryByTestId('workspace-page')).not.toBeInTheDocument();
  });

  it('shows a clear state when an Agent task has no workspace yet', async () => {
    dataMock.bot = { data: bot, isLoading: false };
    dataMock.task = { data: makeTask({ workspace_id: null }), isLoading: false };
    const BotTaskPage = await importTaskPage();
    renderWithI18n(<BotTaskPage botId="1" taskId="7" />);

    expect(screen.queryByTestId('workspace-page')).not.toBeInTheDocument();
    expect(
      screen.getByText(i18n.t('task.noWorkspace', { ns: 'bots' })),
    ).toBeInTheDocument();
  });
});
