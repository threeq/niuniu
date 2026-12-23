import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot, BotTask } from '@/types/bot';

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn(),
}));

const railData = vi.hoisted(() => ({
  projects: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' }],
  tasks: [] as BotTask[],
  runs: [] as unknown[],
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({ data: railData.projects }),
  useBotTasks: () => ({ data: railData.tasks }),
  useBotRuns: () => ({ data: railData.runs }),
  useResetBotMain: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock('./bot-form-dialog', () => ({
  BotFormDialog: () => null,
}));
vi.mock('./create-bot-task-dialog', () => ({
  CreateBotTaskDialog: () => null,
}));

const bot: Bot = {
  id: 1,
  owner_type: 'user',
  owner_id: 1,
  name: '运营助手',
  description: '负责日常运营',
  avatar: '',
  default_project_id: 3,
  main_workspace_id: 100,
  status: 'active',
  settings: { template: 'ops', cli_type: 'claude', model: 'sonnet', soul: '你是运营助手' },
  created_at: '',
  updated_at: '',
};

async function importRail() {
  const mod = await import('./bot-right-rail');
  return mod.BotRightRail;
}

function renderRail(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotRightRail', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    railData.tasks = [];
    railData.runs = [];
  });

  it('offers overview and placeholder navigation entries', async () => {
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    for (const label of ['Bot 概览', '任务', '记忆', '自动化', '连接', '运行记录', '版本']) {
      expect(screen.getByRole('button', { name: label })).toBeInTheDocument();
    }
  });

  it('opens the overview with identity, template, model, projects and SOUL', async () => {
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: 'Bot 概览' }));
    await waitFor(() => expect(screen.getByText('项目 A')).toBeInTheDocument());
    expect(screen.getByText('负责日常运营')).toBeInTheDocument();
    expect(screen.getByText('运营 Bot')).toBeInTheDocument();
    expect(screen.getByText('sonnet')).toBeInTheDocument();
    expect(screen.getByText('你是运营助手')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '重置主对话上下文' })).toBeInTheDocument();
  });

  it('shows a placeholder for phase-2 memory navigation', async () => {
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: '记忆' }));
    await waitFor(() =>
      expect(screen.getByText('记忆管理将在 Phase 2 开放。')).toBeInTheDocument(),
    );
  });

  it('lists tasks in the tasks panel', async () => {
    railData.tasks = [
      {
        id: 5,
        bot_id: 1,
        owner_type: 'user',
        owner_id: 1,
        project_id: 3,
        issue_id: null,
        workspace_id: 20,
        task_type: 'agent',
        title: '生成周报草稿',
        status: 'done',
        source: 'user',
        source_ref: '',
        created_by: 1,
        bot_run_id: null,
        last_activity_at: '2026-12-20T00:00:00Z',
        archived_at: null,
        metadata: {},
        created_at: '2026-12-20T00:00:00Z',
        updated_at: '2026-12-20T00:00:00Z',
      },
    ];
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: '任务' }));
    await waitFor(() => expect(screen.getByText('生成周报草稿')).toBeInTheDocument());
  });
});
