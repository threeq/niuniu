import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';

const spies = vi.hoisted(() => ({
  createAsync: vi.fn(),
  updateAsync: vi.fn(),
  addProjectAsync: vi.fn(),
  removeProjectAsync: vi.fn(),
  setDefaultAsync: vi.fn(),
  deleteAsync: vi.fn(),
}));

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({
    projects: [
      { id: 1, name: '项目 A' },
      { id: 2, name: '项目 B' },
    ],
    isLoading: false,
  }),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({ data: [] }),
  useCreateBot: () => ({ mutateAsync: spies.createAsync, isPending: false }),
  useUpdateBot: () => ({ mutateAsync: spies.updateAsync, isPending: false }),
  useDeleteBot: () => ({ mutateAsync: spies.deleteAsync, isPending: false }),
  useAddBotProject: () => ({ mutateAsync: spies.addProjectAsync, isPending: false }),
  useRemoveBotProject: () => ({ mutateAsync: spies.removeProjectAsync, isPending: false }),
  useSetBotDefaultProject: () => ({ mutateAsync: spies.setDefaultAsync, isPending: false }),
}));

async function importDialog() {
  const mod = await import('./bot-form-dialog');
  return mod.BotFormDialog;
}

function renderDialog(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotFormDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    spies.createAsync.mockResolvedValue({
      id: 9,
      owner_type: 'user',
      owner_id: 1,
      name: '运营助手',
      description: '',
      avatar: '',
      default_project_id: 1,
      main_workspace_id: 99,
      status: 'active',
      settings: {},
      created_at: '',
      updated_at: '',
    } satisfies Bot);
  });

  it('creates a bot with template, project, engine, model and initial SOUL', async () => {
    const BotFormDialog = await importDialog();
    const onOpenChange = vi.fn();
    renderDialog(<BotFormDialog open onOpenChange={onOpenChange} />);

    expect(screen.getByRole('heading', { name: '创建 Bot' })).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '运营助手' } });
    fireEvent.change(screen.getByLabelText('模型'), { target: { value: 'claude-sonnet' } });
    fireEvent.click(screen.getByRole('checkbox', { name: '项目 A' }));
    fireEvent.change(screen.getByLabelText('初始 SOUL'), { target: { value: '自定义 SOUL' } });
    fireEvent.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(spies.createAsync).toHaveBeenCalledTimes(1));
    expect(spies.createAsync).toHaveBeenCalledWith({
      name: '运营助手',
      description: '',
      status: 'active',
      settings: {
        template: 'general',
        cli_type: 'claude',
        model: 'claude-sonnet',
        soul: '自定义 SOUL',
      },
      project_ids: [1],
      default_project_id: 1,
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it('prefills an existing bot for editing and saves updates', async () => {
    const BotFormDialog = await importDialog();
    const bot: Bot = {
      id: 5,
      owner_type: 'user',
      owner_id: 1,
      name: '旧 Bot',
      description: '旧简介',
      avatar: '',
      default_project_id: null,
      main_workspace_id: 50,
      status: 'active',
      settings: { template: 'ops', cli_type: 'codex', model: 'gpt-5', soul: '旧 SOUL' },
      created_at: '',
      updated_at: '',
    };
    spies.updateAsync.mockResolvedValue(bot);
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} bot={bot} />);

    expect(screen.getByRole('heading', { name: '编辑 Bot' })).toBeInTheDocument();
    expect(screen.getByLabelText('名称')).toHaveValue('旧 Bot');
    expect(screen.getByLabelText('初始 SOUL')).toHaveValue('旧 SOUL');
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '新 Bot' } });
    fireEvent.click(screen.getByRole('button', { name: '保存' }));

    await waitFor(() => expect(spies.updateAsync).toHaveBeenCalledTimes(1));
    expect(spies.updateAsync).toHaveBeenCalledWith({
      name: '新 Bot',
      description: '旧简介',
      status: 'active',
      settings: {
        template: 'ops',
        cli_type: 'codex',
        model: 'gpt-5',
        soul: '旧 SOUL',
      },
      default_project_id: null,
    });
  });
});
