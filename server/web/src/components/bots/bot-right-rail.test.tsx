import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { Bot, BotTask } from '@/types/bot';

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn(),
}));

const railData = vi.hoisted(() => ({
  projects: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' }],
  tasks: [] as BotTask[],
  runs: [] as unknown[],
  assets: [] as unknown[],
  memories: [] as unknown[],
  automations: [] as unknown[],
}));

const noopMutation = () => ({ mutateAsync: vi.fn(), isPending: false });

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({ data: railData.projects }),
  useBotTasks: () => ({ data: railData.tasks }),
  useBotRuns: () => ({ data: railData.runs }),
  useResetBotMain: () => noopMutation(),
  useBotAssets: () => ({ data: railData.assets, isLoading: false }),
  useBotAssetVersions: () => ({ data: [], isLoading: false }),
  useBotPendingAssetVersions: () => ({ data: [] }),
  useBotAuditEvents: () => ({ data: [] }),
  useBotMemories: () => ({ data: railData.memories, isLoading: false }),
  useBotMemoryLayers: () => ({
    data: {
      bot_id: 1,
      generated_at: '2026-12-20T00:00:00Z',
      layers: [],
      bot_memories: [],
      project_memories: [],
      learnings_files: [],
      runs: [],
      sessions: [],
      agent_native: {
        user_layer: { dir: '', exists: false, entries: [] },
        project_layers: [],
      },
      other_engines: [],
    },
    isLoading: false,
    isFetching: false,
    refetch: vi.fn(),
    dataUpdatedAt: Date.parse('2026-12-20T00:00:00Z'),
  }),
  useBotMemoryVersions: () => ({ data: [], refetch: vi.fn() }),
  useUpdateBotMemory: () => noopMutation(),
  useResetBotMemoryLayer: () => noopMutation(),
  useUpdateBotProjectMemory: () => noopMutation(),
  useDeleteBotProjectMemory: () => noopMutation(),
  useRestoreBotProjectMemory: () => noopMutation(),
  useRollbackBotProjectMemory: () => noopMutation(),
  useCreateBotAsset: () => noopMutation(),
  useUpdateBotAsset: () => noopMutation(),
  useRollbackBotAsset: () => noopMutation(),
  useApproveBotAssetVersion: () => noopMutation(),
  useRejectBotAssetVersion: () => noopMutation(),
  useCreateBotMemory: () => noopMutation(),
  useUpdateBotMemory: () => noopMutation(),
  useDeleteBotMemory: () => noopMutation(),
  useRestoreBotMemory: () => noopMutation(),
  useRunBotMemoryUpkeep: () => noopMutation(),
  useUndoBotMemoryVersion: () => noopMutation(),
  useBotAutomations: () => ({ data: railData.automations, isLoading: false }),
  useBotAutomationRuns: () => ({ data: [], isLoading: false, refetch: vi.fn() }),
  useCreateBotAutomation: () => noopMutation(),
  useUpdateBotAutomation: () => noopMutation(),
  useDeleteBotAutomation: () => noopMutation(),
  useSetBotAutomationEnabled: () => noopMutation(),
  useTriggerBotAutomation: () => noopMutation(),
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
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>{ui}</I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('BotRightRail', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    railData.tasks = [];
    railData.runs = [];
    railData.assets = [];
    railData.memories = [];
    railData.automations = [];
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

  it('opens the memory panel', async () => {
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: '记忆' }));
    await waitFor(() => expect(screen.getByText('暂无生效记忆。')).toBeInTheDocument());
  });

  it('opens the operational asset panel with versions and audit log', async () => {
    railData.assets = [
      {
        id: 7,
        bot_id: 1,
        owner_type: 'user',
        owner_id: 1,
        kind: 'soul_learned',
        key: 'default',
        name: 'default',
        description: '',
        content: '回答保持简洁',
        scope: 'bot',
        project_id: null,
        status: 'active',
        locked: false,
        current_version: 2,
        eval_cases: [],
        created_at: '',
        updated_at: '',
      },
    ];
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: '版本' }));
    await waitFor(() => expect(screen.getByText('运营层资产')).toBeInTheDocument());
    expect(screen.getByText('SOUL-learned · default')).toBeInTheDocument();
    expect(screen.getByText('自修改日志')).toBeInTheDocument();
  });

  it('opens the automation panel from the right rail', async () => {
    railData.automations = [
      {
        id: 5,
        bot_id: 1,
        owner_type: 'user',
        owner_id: 1,
        project_id: 3,
        name: '每日巡检',
        schedule_spec: { type: 'daily', time: '09:00' },
        trigger_spec: {},
        action_spec: { type: 'create_task', task_type: 'agent', title: '巡检' },
        enabled: true,
        last_run_at: null,
        next_run_at: null,
        version: 1,
        created_at: '',
        updated_at: '',
      },
    ];
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: '自动化' }));
    await waitFor(() => expect(screen.getByTestId('bot-automations-panel')).toBeInTheDocument());
    expect(screen.getByText('每日巡检')).toBeInTheDocument();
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
