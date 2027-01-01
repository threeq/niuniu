import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';
import { makeSession } from '@/test/session-fixture';

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn(),
}));

const railData = vi.hoisted(() => ({
  projects: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' }],
  tasks: [] as Session[],
  runs: [] as unknown[],
  assets: [] as unknown[],
  memories: [] as unknown[],
  automations: [] as unknown[],
  taskPlan: undefined as unknown,
}));

const noopMutation = () => ({ mutateAsync: vi.fn(), isPending: false });

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({ data: railData.projects }),
  useBotGroups: () => ({ data: [], isLoading: false, isError: false, error: null, refetch: vi.fn() }),
  useBotGroupsForBot: () => ({ data: [], isLoading: false, isError: false, error: null, refetch: vi.fn() }),
  useAddBotGroupMember: () => noopMutation(),
  useRemoveBotGroupMember: () => noopMutation(),
  useBotTasks: () => ({ data: railData.tasks }),
  useBotRuns: () => ({ data: railData.runs }),
  useResetBotMain: () => noopMutation(),
  useBotTaskMessages: () => ({ data: [], isLoading: false }),
  useBotTaskPlan: () => ({ data: railData.taskPlan, isLoading: false }),
  useSendBotTaskMessage: () => noopMutation(),
  useBotAssets: () => ({ data: railData.assets, isLoading: false }),
  useBotAssetVersions: () => ({ data: [], isLoading: false }),
  useBotPendingAssetVersions: () => ({ data: [] }),
  useBotAuditEvents: () => ({ data: [] }),
  useBotMemories: () => ({ data: railData.memories, isLoading: false }),
  useBotMemoryVersions: () => ({ data: [] }),
  useUpdateBotMemory: () => noopMutation(),
  useBotMemoryOverview: () => ({
    data: {
      bot_id: 1,
      generated_at: '2026-12-26T00:00:00Z',
      layers: [
        { key: 'bot', available: true, read_only: false, controllable: false, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 } },
        { key: 'project', available: true, read_only: false, controllable: false, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 } },
        { key: 'run', available: true, read_only: false, controllable: false, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 } },
        { key: 'session', available: true, read_only: true, controllable: true, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 } },
        { key: 'agent_native', available: true, read_only: true, controllable: true, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 } },
        { key: 'other', available: true, read_only: true, controllable: false, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 } },
      ],
      context: {
        session_id: 100,
        workspace_name: '主对话',
        workspace_path: '~/.niuniu/sessions/100',
        is_main: true,
        project_id: null,
        run_id: null,
        scopes: [],
        injected_memory_count: 0,
        injected_memory_ids: [],
        session_available: true,
        agent_native_available: true,
      },
      projects: [],
      runs: [],
      workspaces: [{ id: 100, name: '主对话', is_main: true }],
    },
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
    isFetching: false,
  }),
  useBotSessionMemory: () => ({ data: undefined, isLoading: false, isError: false }),
  useResetBotSessionMemory: () => noopMutation(),
  useBotAgentNativeMemory: () => ({ data: { query: '', layers: [], total: 0, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 }, read_only: true, controllable: true }, isLoading: false, isError: false }),
  useDeleteBotAgentNativeMemory: () => noopMutation(),
  useBotLocalMemory: () => ({ data: { is_main: true, available: true, sources: [], total: 0, counts: { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 } }, isLoading: false, isError: false }),
  useBotProjectMemoryContext: () => ({ data: undefined, isLoading: false }),
  useCreateBotAsset: () => noopMutation(),
  useUpdateBotAsset: () => noopMutation(),
  useRollbackBotAsset: () => noopMutation(),
  useApproveBotAssetVersion: () => noopMutation(),
  useRejectBotAssetVersion: () => noopMutation(),
  usePromoteBotAutomationDraft: () => noopMutation(),
  useCreateBotMemory: () => noopMutation(),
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

vi.mock('@/lib/memory-api', () => ({
  memoryApi: {
    listForProject: vi.fn().mockResolvedValue([]),
    update: vi.fn().mockResolvedValue({}),
    delete: vi.fn().mockResolvedValue(undefined),
  },
}));

vi.mock('./bot-form-dialog', () => ({
  BotFormDialog: () => null,
}));
vi.mock('@/components/schedules/schedule-overview-panel', () => ({
  ScheduleOverviewPanel: () => <div data-testid="schedule-overview-stub" />,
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
  main_session_id: 100,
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
    railData.taskPlan = undefined;
  });

  it('offers overview and navigation entries with a single automation entry', async () => {
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    for (const label of ['Bot 概览', '任务', '记忆', '自动化', '连接', '运行记录', '版本']) {
      expect(screen.getByRole('button', { name: label })).toBeInTheDocument();
    }
    expect(screen.queryByRole('button', { name: '定时任务' })).not.toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: '自动化' })).toHaveLength(1);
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
    await waitFor(() => expect(screen.getByText('暂无生效的 Bot 记忆。')).toBeInTheDocument());
  });

  it('opens the unified automation panel with rules and schedules tabs', async () => {
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: '自动化' }));
    await waitFor(() => expect(screen.getByTestId('bot-automation-center')).toBeInTheDocument());
    expect(screen.getByRole('tab', { name: '自动化规则' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByTestId('bot-automations-panel')).toBeInTheDocument();

    const schedulesTab = screen.getByRole('tab', { name: '定时任务' });
    fireEvent.mouseDown(schedulesTab);
    fireEvent.click(schedulesTab);
    await waitFor(() => expect(screen.getByTestId('schedule-overview-stub')).toBeInTheDocument());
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

  it('opens the automation rules from the unified automation panel', async () => {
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

  it('shows the task message timeline entry when a current task is present', async () => {
    const BotRightRail = await importRail();
    const task: Session = makeSession({ id: '9', session_id: 20, bot_id: 1, project_id: 3, kind: 'agent', title: '消息通道任务', name: '消息通道任务', status: 'running', source: 'bot', last_activity_at: '2026-12-20T00:00:00Z' });
    renderRail(<BotRightRail bot={bot} currentTask={task} />);
    fireEvent.click(screen.getByRole('button', { name: '消息' }));
    await waitFor(() => expect(screen.getByTestId('task-messages-panel')).toBeInTheDocument());
    expect(screen.getByText('暂无消息')).toBeInTheDocument();
  });

  it('lists tasks in the tasks panel', async () => {
    railData.tasks = [
      makeSession({ id: '5', bot_id: 1, project_id: 3, kind: 'agent', title: '生成周报草稿', name: '生成周报草稿', status: 'done', source: 'user', last_activity_at: '2026-12-20T00:00:00Z' }),
    ];
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain />);

    fireEvent.click(screen.getByRole('button', { name: '任务' }));
    await waitFor(() => expect(screen.getByText('生成周报草稿')).toBeInTheDocument());
    expect(screen.getByText('#5')).toBeInTheDocument();
  });

  it('renders grouped management entries in management mode and opens the original sheets', async () => {
    const BotRightRail = await importRail();
    renderRail(<BotRightRail bot={bot} isMain mode="management" />);

    expect(screen.getByText('概览')).toBeInTheDocument();
    expect(screen.getByText('自动化与集成')).toBeInTheDocument();
    expect(screen.getByText('运行与审计')).toBeInTheDocument();
    for (const label of ['Bot 概览', '讨论组', '记忆', '自动化', '连接', '运行记录', '版本', '统计', '评估', '安全审计']) {
      expect(screen.getByRole('button', { name: label })).toBeInTheDocument();
    }
    expect(screen.queryByRole('button', { name: '定时任务' })).not.toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: '自动化' })).toHaveLength(1);

    fireEvent.click(screen.getByRole('button', { name: '记忆' }));
    await waitFor(() => expect(screen.getByText('暂无生效的 Bot 记忆。')).toBeInTheDocument());
  });

  it('includes current-task entries in management mode when a task is present', async () => {
    const BotRightRail = await importRail();
    const task: Session = makeSession({ id: '9', session_id: 20, bot_id: 1, project_id: 3, kind: 'agent', title: '消息通道任务', name: '消息通道任务', status: 'running', source: 'bot', last_activity_at: '2026-12-20T00:00:00Z' });
    renderRail(<BotRightRail bot={bot} currentTask={task} mode="management" />);

    expect(screen.getByText('当前任务')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '消息' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '任务依赖' })).toBeInTheDocument();
  });

  it('opens the task dependency panel for the current task', async () => {
    railData.taskPlan = {
      bot_id: 1,
      tasks: [
        {
          session_id: 9,
          id: 9,
          title: '消息通道任务',
          task_type: 'agent',
          status: 'done',
          auto_start: false,
          depends_on: [],
          depends_on_session_ids: [],
          dependents: [],
          dependencies_satisfied: true,
          ready: false,
          blocked: false,
          last_activity_at: '2026-12-20T00:00:00Z',
        },
      ],
      edges: [],
      ready_session_ids: [],
      blocked_session_ids: [],
      running_session_ids: [],
      status_counts: {},
    };
    const BotRightRail = await importRail();
    const task: Session = makeSession({ id: '9', session_id: 20, bot_id: 1, project_id: 3, kind: 'agent', title: '消息通道任务', name: '消息通道任务', status: 'done', source: 'bot', last_activity_at: '2026-12-20T00:00:00Z' });
    renderRail(<BotRightRail bot={bot} currentTask={task} />);
    fireEvent.click(screen.getByRole('button', { name: '任务依赖' }));
    await waitFor(() => expect(screen.getByTestId('task-dag-empty')).toBeInTheDocument());
    expect(screen.getByText('暂无任务依赖')).toBeInTheDocument();
  });

  it('opens the task scene panel for an agent task', async () => {
    const BotRightRail = await importRail();
    const task: Session = makeSession({
      id: '9',
      session_id: 20,
      bot_id: 1,
      project_id: 3,
      kind: 'agent',
      title: '周报任务',
      name: '周报任务',
      status: 'running',
      source: 'bot',
      metadata: {
        scene_selection: {
          mode: 'auto',
          items: [
            {
              scene_id: 2,
              name: '运营周报助手',
              source: 'llm',
              reason: '任务要求写周报',
              confidence: 0.88,
            },
          ],
        },
      },
      last_activity_at: '2026-12-20T00:00:00Z',
    });
    renderRail(<BotRightRail bot={bot} currentTask={task} />);
    fireEvent.click(screen.getByRole('button', { name: '任务场景' }));
    await waitFor(() => expect(screen.getByTestId('task-scene-selection')).toBeInTheDocument());
    expect(screen.getByText('运营周报助手')).toBeInTheDocument();
    expect(screen.getByText('自动推荐')).toBeInTheDocument();
  });
});
