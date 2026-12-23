import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot, BotTask } from '@/types/bot';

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
        ? Object.entries(params).reduce((acc, [k, v]) => acc.replace(`$${k}`, String(v)), to)
        : to ?? '#';
    return (
      <a href={href} className={className}>
        {children}
      </a>
    );
  },
  useNavigate: () => vi.fn(),
}));

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({ projects: [{ id: 3, name: '项目 A' }], isLoading: false }),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({
    data: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' }],
  }),
  useUpdateBotTask: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDeleteBotTask: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock('./bot-form-dialog', () => ({
  BotFormDialog: () => null,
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
  created_at: '',
  updated_at: '',
};

const task: BotTask = {
  id: 9,
  bot_id: 1,
  owner_type: 'user',
  owner_id: 1,
  project_id: 3,
  issue_id: null,
  workspace_id: 33,
  task_type: 'agent',
  title: '修复登录页构建失败',
  status: 'running',
  source: 'bot',
  source_ref: '',
  created_by: 1,
  bot_run_id: null,
  last_activity_at: '2026-12-20T00:00:00Z',
  archived_at: null,
  metadata: {},
  created_at: '2026-12-20T00:00:00Z',
  updated_at: '2026-12-20T00:00:00Z',
};

async function importBar() {
  const mod = await import('./bot-context-bar');
  return mod.BotContextBar;
}

function renderBar(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotContextBar', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('shows bot identity, task context and project selector for a task', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} />);

    expect(screen.getByRole('link', { name: /运营助手/ })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByText('修复登录页构建失败')).toBeInTheDocument();
    expect(screen.getByText('Agent')).toBeInTheDocument();
    expect(screen.getByText('关联项目')).toBeInTheDocument();
    expect(screen.getByText('项目 A')).toBeInTheDocument();
  });

  it('shows main conversation label and edit bot action for the main page', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} isMain />);

    expect(screen.getByText('主对话')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /编辑 Bot/ })).toBeInTheDocument();
  });

  it('asks for confirmation before deleting a task', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} />);

    fireEvent.click(screen.getByRole('button', { name: '删除任务' }));
    expect(await screen.findByText('删除这个任务？')).toBeInTheDocument();
  });
});
