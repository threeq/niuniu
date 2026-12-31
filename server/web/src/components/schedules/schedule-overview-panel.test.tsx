import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { ScheduleOverview, ScheduleOverviewItem } from '@/types/schedule-overview';

const apiState = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn().mockResolvedValue(undefined),
  delete: vi.fn().mockResolvedValue(undefined),
}));

vi.mock('@/lib/api', () => ({ api: apiState }));

const botState = vi.hoisted(() => ({
  automations: [] as Array<{ id: number; name: string }>,
  runs: [] as Array<{ id: number; status: string; trigger_type: string; created_at: string; error?: string }>,
  setEnabled: vi.fn(),
  trigger: vi.fn(),
  remove: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotAutomations: (botId: unknown) => ({ data: botId ? botState.automations : undefined }),
  useBotAutomationRuns: (_botId: unknown, _autoId: unknown, opts?: { enabled?: boolean }) => ({
    data: opts?.enabled === false ? [] : botState.runs,
    isLoading: false,
  }),
  useSetBotAutomationEnabled: () => ({ mutate: botState.setEnabled, isPending: false }),
  useTriggerBotAutomation: () => ({ mutate: botState.trigger, isPending: false }),
  useDeleteBotAutomation: () => ({ mutate: botState.remove, isPending: false }),
}));

vi.mock('@/lib/confirm', () => ({ confirm: vi.fn().mockResolvedValue(true) }));

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

vi.mock('@/pages/schedules/schedule-form-dialog', () => ({
  ScheduleFormDialog: ({ schedule }: { schedule?: { id: number } }) => (
    <div data-testid="schedule-form-dialog">edit-{schedule?.id}</div>
  ),
}));

vi.mock('@/pages/schedules/schedule-history-drawer', () => ({
  ScheduleHistoryDrawer: ({ schedule }: { schedule?: { id: number } | null }) => (
    <div data-testid="schedule-history-drawer">history-{schedule?.id}</div>
  ),
}));

vi.mock('@/components/bots/bot-automation-dialog', () => ({
  BotAutomationDialog: ({ automation }: { automation?: { id: number } | null }) => (
    <div data-testid="bot-automation-dialog">auto-edit-{automation?.id}</div>
  ),
}));

function makeItem(overrides: Partial<ScheduleOverviewItem> = {}): ScheduleOverviewItem {
  return {
    key: 'workspace_schedule:1',
    source: 'workspace_schedule',
    source_id: '1',
    name: '工作日早报',
    description: '生成早报',
    schedule_kind: 'cron',
    expression: '0 9 * * 1-5',
    enabled: true,
    status: 'active',
    next_run_at: '2026-12-27T09:00:00Z',
    last_run_at: '2026-12-26T09:00:00Z',
    last_run_status: 'success',
    trigger_kind: 'schedule',
    action_kind: 'agent_message',
    session_id: 42,
    workspace_name: '主工作区',
    project_id: 5,
    project_name: '运营项目',
    capabilities: {
      can_toggle: true,
      can_edit: true,
      can_trigger: true,
      can_delete: true,
      can_view_history: true,
      can_pause: false,
      can_resume: false,
      read_only: false,
      manageable_by: 'workspace',
    },
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeOverview(items: ScheduleOverviewItem[], scope: 'bot' | 'workspace' = 'workspace'): ScheduleOverview {
  const bySource = new Map<string, ScheduleOverviewItem[]>();
  for (const item of items) {
    const list = bySource.get(item.source) ?? [];
    list.push(item);
    bySource.set(item.source, list);
  }
  const order = ['bot_automation', 'workspace_schedule', 'managed_task', 'agent_native', 'project_system'];
  const groups = order
    .filter((source) => bySource.has(source))
    .map((source) => ({
      source: source as ScheduleOverviewItem['source'],
      count: bySource.get(source)!.length,
      items: bySource.get(source)!,
    }));
  return {
    generated_at: '2026-12-26T12:00:00Z',
    scope,
    bot_id: scope === 'bot' ? 7 : undefined,
    session_id: scope === 'workspace' ? 42 : undefined,
    stats: {
      total: items.length,
      enabled: items.filter((i) => i.enabled).length,
      upcoming: items.filter((i) => i.enabled && i.next_run_at).length,
      failed: items.filter((i) => i.status === 'failed').length,
    },
    groups,
    items,
  };
}

async function renderPanel(props: ComponentProps<typeof import('./schedule-overview-panel').ScheduleOverviewPanel>) {
  const { ScheduleOverviewPanel } = await import('./schedule-overview-panel');
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <ScheduleOverviewPanel {...props} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('ScheduleOverviewPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiState.post.mockResolvedValue(undefined);
    apiState.delete.mockResolvedValue(undefined);
    botState.automations = [];
    botState.runs = [];
    botState.setEnabled.mockReset();
    botState.trigger.mockReset();
    botState.remove.mockReset();
  });

  it('renders stats, grouped sources, read-only badges and locates native files', async () => {
    const items = [
      makeItem(),
      makeItem({
        key: 'managed_task:2',
        source: 'managed_task',
        source_id: '2',
        name: '周报汇总',
        expression: '0 9 * * 1',
        schedule_kind: 'cron',
      }),
      makeItem({
        key: 'agent_native:claude:42:.claude/scheduled_tasks.json:nightly:0',
        source: 'agent_native',
        source_id: 'nightly',
        name: '夜间检查',
        schedule_kind: 'cron',
        expression: '0 2 * * *',
        engine: 'claude',
        storage_path: '.claude/scheduled_tasks.json',
        agent_session_id: 'sess-1',
        capabilities: {
          can_toggle: false,
          can_edit: false,
          can_trigger: false,
          can_delete: false,
          can_view_history: false,
          can_pause: false,
          can_resume: false,
          read_only: true,
          manageable_by: 'engine',
          read_only_reason: 'engine_managed',
        },
      }),
      makeItem({
        key: 'project_system:memory_maintenance:5',
        source: 'project_system',
        source_id: 'project:5:memory_maintenance',
        kind: 'memory_maintenance',
        name: 'Memory maintenance',
        schedule_kind: 'cron',
        expression: '33 3 * * *',
        capabilities: {
          can_toggle: false,
          can_edit: false,
          can_trigger: false,
          can_delete: false,
          can_view_history: false,
          can_pause: false,
          can_resume: false,
          read_only: true,
          manageable_by: 'project',
          read_only_reason: 'managed_in_project_settings',
        },
      }),
    ];
    const overview = makeOverview(items);
    apiState.get.mockResolvedValue(overview);
    const onLocate = vi.fn();

    await renderPanel({ scope: 'workspace', workspaceId: 42, onLocateItem: onLocate });

    await waitFor(() => expect(screen.getByTestId('schedule-stat-total')).toHaveTextContent('4'));
    expect(screen.getByTestId('schedule-stat-enabled')).toHaveTextContent('4');
    expect(screen.getByTestId('schedule-stat-upcoming')).toHaveTextContent('4');
    expect(screen.getByTestId('schedule-stat-failed')).toHaveTextContent('0');

    expect(screen.getByTestId('schedule-group-workspace_schedule')).toBeInTheDocument();
    expect(screen.getByTestId('schedule-group-managed_task')).toBeInTheDocument();
    expect(screen.getByTestId('schedule-group-agent_native')).toBeInTheDocument();
    expect(screen.getByTestId('schedule-group-project_system')).toBeInTheDocument();
    expect(screen.getByText('当前工作区日程')).toBeInTheDocument();
    expect(screen.getByText('项目与系统')).toBeInTheDocument();

    const wsCard = screen.getByTestId('schedule-item-workspace_schedule:1');
    expect(within(wsCard).getByText('工作日早报')).toBeInTheDocument();
    expect(within(wsCard).getByText('0 9 * * 1-5')).toBeInTheDocument();
    expect(within(wsCard).getByText(/主工作区/)).toBeInTheDocument();
    expect(within(wsCard).getByText(/运营项目/)).toBeInTheDocument();
    expect(within(wsCard).getByRole('switch')).toHaveAttribute('aria-checked', 'true');

    const nativeCard = screen.getByTestId('schedule-item-agent_native:claude:42:.claude/scheduled_tasks.json:nightly:0');
    expect(within(nativeCard).getByText('只读')).toBeInTheDocument();
    expect(within(nativeCard).getByText('.claude/scheduled_tasks.json')).toBeInTheDocument();
    expect(within(nativeCard).getByText('sess-1')).toBeInTheDocument();
    expect(within(nativeCard).queryByRole('switch')).not.toBeInTheDocument();

    fireEvent.click(within(nativeCard).getByRole('button', { name: '定位来源' }));
    expect(onLocate).toHaveBeenCalledWith(items[2]);

    const sysCard = screen.getByTestId('schedule-item-project_system:memory_maintenance:5');
    expect(within(sysCard).getByText('项目 Memory 维护')).toBeInTheDocument();
    expect(within(sysCard).getByText('在项目设置中管理，当前仅可查看')).toBeInTheDocument();
  });

  it('toggles, triggers, edits, shows history and refreshes the overview for workspace schedules', async () => {
    const item = makeItem();
    apiState.get.mockResolvedValue(makeOverview([item]));

    await renderPanel({ scope: 'workspace', workspaceId: 42 });
    await waitFor(() => expect(screen.getByTestId('schedule-item-workspace_schedule:1')).toBeInTheDocument());
    const card = screen.getByTestId('schedule-item-workspace_schedule:1');
    const initialGets = apiState.get.mock.calls.length;

    fireEvent.click(within(card).getByRole('switch'));
    await waitFor(() =>
      expect(apiState.post).toHaveBeenCalledWith('/sessions/42/schedules/1/toggle', { enabled: false }),
    );
    await waitFor(() =>
      expect(apiState.get.mock.calls.length).toBeGreaterThan(initialGets),
    );

    fireEvent.click(within(card).getByRole('button', { name: '立即触发' }));
    await waitFor(() => expect(apiState.post).toHaveBeenCalledWith('/sessions/42/schedules/1/trigger'));

    fireEvent.click(within(card).getByRole('button', { name: '编辑' }));
    expect(screen.getByTestId('schedule-form-dialog')).toHaveTextContent('edit-1');

    fireEvent.click(within(card).getByRole('button', { name: '运行历史' }));
    expect(screen.getByTestId('schedule-history-drawer')).toHaveTextContent('history-1');
  });

  it('drives bot automation actions and shows run history', async () => {
    const autoItem = makeItem({
      key: 'bot_automation:11',
      source: 'bot_automation',
      source_id: '11',
      name: '每日巡检',
      schedule_kind: 'daily',
      expression: '0 9 * * *',
      description: '巡检任务说明',
      action_type: 'create_task',
      action_summary: 'create_task · 巡检任务',
      session_id: undefined,
      workspace_name: undefined,
      capabilities: {
        can_toggle: true,
        can_edit: true,
        can_trigger: true,
        can_delete: true,
        can_view_history: true,
        can_pause: false,
        can_resume: false,
        read_only: false,
        manageable_by: 'bot',
      },
    });
    apiState.get.mockResolvedValue(makeOverview([autoItem], 'bot'));
    botState.automations = [{ id: 11, name: '每日巡检' }];
    botState.runs = [
      { id: 3, status: 'failed', trigger_type: 'schedule', created_at: '2026-12-26T09:00:00Z', error: 'boom' },
    ];

    await renderPanel({ scope: 'bot', botId: 7 });
    await waitFor(() => expect(screen.getByTestId('schedule-item-bot_automation:11')).toBeInTheDocument());
    const card = screen.getByTestId('schedule-item-bot_automation:11');

    expect(within(card).getByText('create_task · 巡检任务')).toBeInTheDocument();

    fireEvent.click(within(card).getByRole('switch'));
    expect(botState.setEnabled).toHaveBeenCalledWith(
      { automationId: 11, enabled: false },
      expect.objectContaining({ onSuccess: expect.any(Function), onError: expect.any(Function) }),
    );

    fireEvent.click(within(card).getByRole('button', { name: '立即触发' }));
    expect(botState.trigger).toHaveBeenCalledWith(
      { automationId: 11 },
      expect.objectContaining({ onSuccess: expect.any(Function), onError: expect.any(Function) }),
    );

    fireEvent.click(within(card).getByRole('button', { name: '运行历史' }));
    const runs = screen.getByTestId('bot-automation-runs');
    expect(within(runs).getByText('#3')).toBeInTheDocument();
    expect(within(runs).getByText('失败')).toBeInTheDocument();
    expect(within(runs).getByText('boom')).toBeInTheDocument();

    fireEvent.click(within(card).getByRole('button', { name: '编辑' }));
    expect(screen.getByTestId('bot-automation-dialog')).toHaveTextContent('auto-edit-11');

    fireEvent.click(within(card).getByRole('button', { name: '删除' }));
    await waitFor(() =>
      expect(botState.remove).toHaveBeenCalledWith(
        11,
        expect.objectContaining({ onSuccess: expect.any(Function), onError: expect.any(Function) }),
      ),
    );
  });

  it('locates bot automation items through the open-automation handler', async () => {
    const autoItem = makeItem({
      key: 'bot_automation:11',
      source: 'bot_automation',
      source_id: '11',
      name: '每日巡检',
      schedule_kind: 'daily',
      expression: '0 9 * * *',
      capabilities: {
        can_toggle: true,
        can_edit: true,
        can_trigger: true,
        can_delete: true,
        can_view_history: true,
        can_pause: false,
        can_resume: false,
        read_only: false,
        manageable_by: 'bot',
      },
    });
    apiState.get.mockResolvedValue(makeOverview([autoItem], 'bot'));
    botState.automations = [{ id: 11, name: '每日巡检' }];
    const onOpenAutomation = vi.fn();

    await renderPanel({ scope: 'bot', botId: 7, onOpenAutomation });
    await waitFor(() => expect(screen.getByTestId('schedule-item-bot_automation:11')).toBeInTheDocument());
    const card = screen.getByTestId('schedule-item-bot_automation:11');

    fireEvent.click(within(card).getByRole('button', { name: '定位来源' }));
    expect(onOpenAutomation).toHaveBeenCalledWith(expect.objectContaining({ source: 'bot_automation', source_id: '11' }));
  });

  it('allows managing bot automations surfaced inside a workspace overview', async () => {
    const autoItem = makeItem({
      key: 'bot_automation:21',
      source: 'bot_automation',
      source_id: '21',
      name: '工作区自动化',
      schedule_kind: 'daily',
      expression: '0 8 * * *',
      session_id: 42,
      bot_id: 7,
      capabilities: {
        can_toggle: true,
        can_edit: true,
        can_trigger: true,
        can_delete: true,
        can_view_history: true,
        can_pause: false,
        can_resume: false,
        read_only: false,
        manageable_by: 'bot',
      },
    });
    apiState.get.mockResolvedValue(makeOverview([autoItem]));
    botState.runs = [];

    await renderPanel({ scope: 'workspace', workspaceId: 42 });
    await waitFor(() => expect(screen.getByTestId('schedule-item-bot_automation:21')).toBeInTheDocument());
    const card = screen.getByTestId('schedule-item-bot_automation:21');

    fireEvent.click(within(card).getByRole('switch'));
    expect(botState.setEnabled).toHaveBeenCalledWith(
      { automationId: 21, enabled: false },
      expect.objectContaining({ onSuccess: expect.any(Function) }),
    );
  });

  it('shows failure details and the empty state', async () => {
    const failed = makeItem({
      status: 'failed',
      last_run_status: 'failed',
      last_error: 'target project missing',
    });
    apiState.get.mockResolvedValue(makeOverview([failed]));
    await renderPanel({ scope: 'workspace', workspaceId: 42 });
    await waitFor(() => expect(screen.getByTestId('schedule-stat-failed')).toHaveTextContent('1'));
    expect(screen.getByText('target project missing')).toBeInTheDocument();

    apiState.get.mockResolvedValue(makeOverview([]));
    const { unmount } = await renderPanel({ scope: 'workspace', workspaceId: 43 });
    await waitFor(() => expect(screen.getByTestId('schedule-overview-empty')).toBeInTheDocument());
    unmount();
  });

  it('shows an error state with retry', async () => {
    apiState.get
      .mockRejectedValueOnce(new Error('boom'))
      .mockRejectedValueOnce(new Error('boom'))
      .mockResolvedValue(makeOverview([]));
    await renderPanel({ scope: 'workspace', workspaceId: 42 });
    await waitFor(() => expect(screen.getByTestId('schedule-overview-error')).toBeInTheDocument(), { timeout: 4000 });
    expect(screen.getByTestId('schedule-overview-error')).toHaveTextContent('boom');
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    await waitFor(() => expect(screen.getByTestId('schedule-overview-empty')).toBeInTheDocument());
  });
});
