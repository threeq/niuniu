import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { BotAutomation, BotAutomationRun } from '@/types/bot';

const navigateMock = vi.hoisted(() => vi.fn());
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}));

const state = vi.hoisted(() => ({
  automations: [] as BotAutomation[],
  runs: {} as Record<string, BotAutomationRun[]>,
  refetch: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  remove: vi.fn(),
  setEnabled: vi.fn(),
  trigger: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotAutomations: () => ({ data: state.automations, isLoading: false }),
  useBotAutomationRuns: (_botId: unknown, automationId: unknown) => ({
    data: state.runs[String(automationId)] ?? [],
    isLoading: false,
    refetch: state.refetch,
  }),
  useCreateBotAutomation: () => ({ mutateAsync: state.create, isPending: false }),
  useUpdateBotAutomation: () => ({ mutateAsync: state.update, isPending: false }),
  useDeleteBotAutomation: () => ({ mutateAsync: state.remove, isPending: false }),
  useSetBotAutomationEnabled: () => ({ mutateAsync: state.setEnabled, isPending: false }),
  useTriggerBotAutomation: () => ({ mutateAsync: state.trigger, isPending: false }),
  useBotProjects: () => ({
    data: [
      { bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' },
    ],
  }),
}));

function makeAutomation(overrides: Partial<BotAutomation> = {}): BotAutomation {
  return {
    id: 5,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 0,
    project_id: 3,
    name: '每日巡检',
    schedule_spec: { type: 'daily', time: '09:00' },
    trigger_spec: { type: 'event', events: ['issue.created'] },
    action_spec: { type: 'create_task', task_type: 'agent', title: '巡检任务' },
    enabled: true,
    last_run_at: null,
    next_run_at: null,
    version: 1,
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeRun(overrides: Partial<BotAutomationRun> = {}): BotAutomationRun {
  return {
    id: 11,
    automation_id: 5,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 0,
    project_id: 3,
    session_id: null,
    trigger_type: 'manual',
    trigger_ref: 'manual',
    idempotency_key: '',
    status: 'success',
    error: '',
    hint: '',
    cost_usd: 0,
    source_ref: 'automation_run:11',
    details: { action_type: 'create_task' },
    started_at: '2026-12-20T00:00:00Z',
    finished_at: '2026-12-20T00:00:01Z',
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:01Z',
    ...overrides,
  };
}

async function renderPanel(botId: number | string = 1) {
  const { BotAutomationsPanel } = await import('./bot-automations-panel');
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <BotAutomationsPanel botId={botId} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('BotAutomationsPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    state.automations = [];
    state.runs = {};
    state.refetch.mockResolvedValue({ data: [] });
    state.create.mockReset().mockResolvedValue(makeAutomation());
    state.update.mockReset().mockResolvedValue(makeAutomation());
    state.remove.mockReset().mockResolvedValue(undefined);
    state.setEnabled.mockReset().mockResolvedValue(makeAutomation());
    state.trigger.mockReset().mockResolvedValue({ run: makeRun(), deduplicated: false });
  });

  it('lists automations with trigger, schedule and action summaries', async () => {
    state.automations = [makeAutomation()];
    await renderPanel();
    expect(screen.getByText('每日巡检')).toBeInTheDocument();
    expect(screen.getByText('Agent 任务：巡检任务')).toBeInTheDocument();
    expect(screen.getByText(/每天 09:00/)).toBeInTheDocument();
    expect(screen.getByText(/issue.created/)).toBeInTheDocument();
  });

  it('toggles an automation on and off', async () => {
    state.automations = [makeAutomation()];
    await renderPanel();
    fireEvent.click(screen.getByRole('switch', { name: '切换 每日巡检 的启停状态' }));
    await waitFor(() =>
      expect(state.setEnabled).toHaveBeenCalledWith({ automationId: 5, enabled: false }),
    );
  });

  it('runs an automation and shows the failed run error and hint in history', async () => {
    state.automations = [makeAutomation()];
    state.trigger.mockRejectedValue(
      Object.assign(new Error('automation run failed'), {
        body: { error: { details: { hint: 'bind a project to this automation or to the bot' } } },
      }),
    );
    state.runs['5'] = [
      makeRun({
        id: 12,
        status: 'failed',
        error: 'the server returned 500',
        hint: 'bind a project to this automation or to the bot',
        trigger_type: 'schedule',
        trigger_ref: 'schedule:slot-1',
      }),
    ];
    await renderPanel();

    fireEvent.click(screen.getAllByRole('button', { name: '立即运行' })[0]);
    await waitFor(() => expect(state.trigger).toHaveBeenCalledWith({ automationId: 5 }));
    await waitFor(() =>
      expect(screen.getByText(/bind a project to this automation or to the bot/)).toBeInTheDocument(),
    );
    expect(screen.getByText(/the server returned 500/)).toBeInTheDocument();
    expect(screen.getByText('执行记录 · 每日巡检')).toBeInTheDocument();
  });

  it('shows run history details and opens the generated task', async () => {
    state.automations = [makeAutomation()];
    state.runs['5'] = [
      makeRun({ id: 13, session_id: 42, status: 'success' }),
      makeRun({ id: 14, status: 'blocked', hint: 'no project resolved' }),
    ];
    await renderPanel();

    fireEvent.click(screen.getByRole('button', { name: '执行记录' }));
    await waitFor(() => expect(screen.getByText('#13')).toBeInTheDocument());
    expect(screen.getByText('已阻断')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '打开任务 #42' }));
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/bots/$id/tasks/$taskId',
      params: { id: '1', taskId: '42' },
    });
  });

  it('creates a new automation from the dialog', async () => {
    await renderPanel();
    fireEvent.click(screen.getByRole('button', { name: '新建自动化' }));
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '新自动化' } });
    fireEvent.change(screen.getByLabelText('标题'), { target: { value: '自动任务' } });
    fireEvent.click(screen.getByRole('button', { name: '创建' }));
    await waitFor(() =>
      expect(state.create).toHaveBeenCalledWith(
        expect.objectContaining({
          name: '新自动化',
          enabled: true,
          schedule_spec: {},
          trigger_spec: {},
          action_spec: expect.objectContaining({
            type: 'create_task',
            task_type: 'agent',
            title: '自动任务',
          }),
        }),
      ),
    );
  });

  it('edits an automation and sends the updated payload', async () => {
    state.automations = [
      makeAutomation({
        action_spec: { type: 'send_im_notification', message: '旧通知', channel_id: 7 },
      }),
    ];
    await renderPanel();
    fireEvent.click(screen.getByRole('button', { name: '编辑自动化' }));
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '改名后的自动化' } });
    fireEvent.change(screen.getByLabelText('消息内容'), { target: { value: '新通知' } });
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() =>
      expect(state.update).toHaveBeenCalledWith({
        automationId: 5,
        input: expect.objectContaining({
          name: '改名后的自动化',
          action_spec: expect.objectContaining({
            type: 'send_im_notification',
            message: '新通知',
            channel_id: 7,
          }),
        }),
      }),
    );
  });

  it('confirms and deletes an automation', async () => {
    state.automations = [makeAutomation()];
    await renderPanel();
    fireEvent.click(screen.getByRole('button', { name: '删除自动化' }));
    await waitFor(() => expect(screen.getByText('删除这个自动化？')).toBeInTheDocument());
    fireEvent.click(screen.getAllByRole('button', { name: '删除' }).at(-1)!);
    await waitFor(() => expect(state.remove).toHaveBeenCalledWith(5));
  });
});

describe('buildBotAutomationPayload', () => {
  const base = {
    name: '测试',
    projectId: '3',
    enabled: true,
    scheduleType: 'none',
    scheduleTime: '09:00',
    scheduleInterval: '1',
    scheduleMinute: '',
    scheduleWeekdays: [1],
    scheduleCron: '',
    scheduleRRule: '',
    scheduleTimezone: '',
    eventType: 'none',
    eventCategories: [],
    eventEvents: '',
    actionType: 'create_task' as const,
    taskType: 'agent' as const,
    title: '',
    description: '',
    prompt: '',
    message: '',
    channelId: '',
    chatId: '',
    skillKey: '',
    connector: '',
    operation: '',
    inputJson: '',
    assetKind: 'automation_draft',
    assetKey: 'default',
    content: '',
    summary: '',
    maxRunsPerHour: '',
    maxRunsPerDay: '',
    maxConcurrency: '',
    maxCostUsd: '',
    monthlyBudgetUsd: '',
  };

  it('builds schedule, event and limit specs', async () => {
    const { buildBotAutomationPayload } = await import('@/lib/bot-automation-utils');
    const payload = buildBotAutomationPayload({
      ...base,
      scheduleType: 'weekly',
      scheduleTime: '08:30',
      scheduleWeekdays: [1, 3, 5],
      scheduleTimezone: 'Asia/Shanghai',
      eventType: 'event',
      eventCategories: ['issue'],
      eventEvents: 'issue.created, git.push',
      maxRunsPerHour: '5',
      maxConcurrency: '2',
      monthlyBudgetUsd: '10',
    });
    expect(payload.schedule_spec).toEqual({
      type: 'weekly',
      time: '08:30',
      weekdays: [1, 3, 5],
      timezone: 'Asia/Shanghai',
    });
    expect(payload.trigger_spec).toEqual({
      type: 'event',
      categories: ['issue'],
      events: ['issue.created', 'git.push'],
    });
    expect(payload.action_spec.limits).toEqual({
      max_runs_per_hour: 5,
      max_concurrency: 2,
      monthly_budget_usd: 10,
    });
    expect(payload.project_id).toBe(3);
  });

  it('builds every action kind', async () => {
    const { buildBotAutomationPayload } = await import('@/lib/bot-automation-utils');
    const main = buildBotAutomationPayload({ ...base, actionType: 'send_main_message', message: '汇总' });
    expect(main.action_spec).toEqual({ type: 'send_main_message', message: '汇总' });

    const im = buildBotAutomationPayload({
      ...base,
      actionType: 'send_im_approval',
      title: '审批',
      message: '是否发布？',
      channelId: '2',
      chatId: '9',
    });
    expect(im.action_spec).toEqual({
      type: 'send_im_approval',
      title: '审批',
      message: '是否发布？',
      channel_id: 2,
      chat_id: 9,
    });

    const skill = buildBotAutomationPayload({
      ...base,
      actionType: 'call_skill',
      skillKey: 'daily-report',
      inputJson: '{"date":"2026-12-24"}',
    });
    expect(skill.action_spec).toEqual({
      type: 'call_skill',
      skill_key: 'daily-report',
      input: { date: '2026-12-24' },
    });

    const connector = buildBotAutomationPayload({
      ...base,
      actionType: 'call_connector',
      connector: 'github',
      operation: 'listIssues',
      inputJson: '{"state":"open"}',
    });
    expect(connector.action_spec).toEqual({
      type: 'call_connector',
      connector: 'github',
      operation: 'listIssues',
      input: { state: 'open' },
    });

    const draft = buildBotAutomationPayload({
      ...base,
      actionType: 'update_ops_draft',
      assetKind: 'ops_config',
      assetKey: 'weekly',
      content: '草稿内容',
      summary: '摘要',
    });
    expect(draft.action_spec).toEqual({
      type: 'update_ops_draft',
      asset_kind: 'ops_config',
      asset_key: 'weekly',
      content: '草稿内容',
      summary: '摘要',
    });
  });

  it('rejects non-object input JSON', async () => {
    const { buildBotAutomationPayload } = await import('@/lib/bot-automation-utils');
    expect(() =>
      buildBotAutomationPayload({ ...base, actionType: 'call_skill', skillKey: 'x', inputJson: '[1,2]' }),
    ).toThrow();
  });
});
