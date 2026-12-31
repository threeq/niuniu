import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { AnchorHTMLAttributes, ReactNode } from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';

const routerMock = vi.hoisted(() => ({
  linkClicks: [] as string[],
  navigate: vi.fn(),
}));

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    params,
    className,
    ...rest
  }: {
    children: ReactNode;
    to?: string;
    params?: Record<string, string | number>;
    className?: string;
  } & AnchorHTMLAttributes<HTMLAnchorElement>) => {
    const href =
      to && params
        ? Object.entries(params).reduce((acc, [k, v]) => acc.replace(`$${k}`, String(v)), to)
        : to ?? '#';
    return (
      <a
        href={href}
        className={className}
        onClick={(e) => {
          e.preventDefault();
          routerMock.linkClicks.push(href);
        }}
        {...rest}
      >
        {children}
      </a>
    );
  },
  useNavigate: () => routerMock.navigate,
}));

const state = vi.hoisted(() => ({
  automations: [] as Array<Record<string, unknown>>,
  automationsLoading: false,
  automationsError: null as unknown,
  refetch: vi.fn(),
  bots: [] as Array<Record<string, unknown>>,
  botsLoading: false,
  runs: [] as Array<Record<string, unknown>>,
  setEnabled: vi.fn(),
  trigger: vi.fn(),
  remove: vi.fn(),
  ownersSeen: [] as Array<string | undefined>,
  overviewProps: null as Record<string, unknown> | null,
}));

vi.mock('@/lib/hooks/use-global-automations', () => ({
  useGlobalAutomations: (owner?: string) => {
    state.ownersSeen.push(owner);
    return {
      data: state.automations,
      isLoading: state.automationsLoading,
      isError: state.automationsError != null,
      error: state.automationsError,
      refetch: state.refetch,
      isFetching: false,
    };
  },
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBots: () => ({ data: state.bots, isLoading: state.botsLoading }),
  useBotAutomationRuns: (_botId: unknown, _autoId: unknown, opts?: { enabled?: boolean }) => ({
    data: opts?.enabled === false ? [] : state.runs,
    isLoading: false,
    refetch: vi.fn(),
  }),
  useSetBotAutomationEnabled: () => ({ mutateAsync: state.setEnabled, isPending: false }),
  useTriggerBotAutomation: () => ({ mutateAsync: state.trigger, isPending: false }),
  useDeleteBotAutomation: () => ({ mutateAsync: state.remove, isPending: false }),
}));

vi.mock('@/components/bots/bot-automation-dialog', () => ({
  BotAutomationDialog: ({
    open,
    botId,
    onOpenChange,
  }: {
    open: boolean;
    botId: number | string;
    automation?: unknown;
    onOpenChange: (open: boolean) => void;
  }) =>
    open ? (
      <div data-testid="bot-automation-dialog" data-bot-id={String(botId)}>
        dialog-bot-{String(botId)}
        <button type="button" onClick={() => onOpenChange(false)}>
          close-dialog
        </button>
      </div>
    ) : null,
}));

vi.mock('@/components/schedules/schedule-overview-panel', () => ({
  ScheduleOverviewPanel: (props: Record<string, unknown>) => {
    state.overviewProps = props;
    return (
      <div data-testid="global-schedule-overview-panel" data-scope={String(props.scope)}>
        <button
          type="button"
          onClick={() => (props.onOpenAutomation as (() => void) | undefined)?.()}
        >
          locate-automation
        </button>
      </div>
    );
  },
}));

vi.mock('@/components/shared/owner-filter', () => ({
  OwnerFilter: ({
    onChange,
  }: {
    value: unknown;
    onChange: (v: Array<{ type: 'user' | 'org'; id: number }> | 'all') => void;
    userId: number;
  }) => (
    <div data-testid="owner-filter">
      <button type="button" onClick={() => onChange('all')}>
        filter-all
      </button>
      <button type="button" onClick={() => onChange([{ type: 'org', id: 10 }])}>
        filter-org-10
      </button>
    </div>
  ),
}));

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { SchedulesPage } from './index';

function makeAuto(overrides: Record<string, unknown> = {}) {
  return {
    id: 1,
    bot_id: 7,
    bot_name: '运营助手',
    bot_status: 'active',
    owner_type: 'user',
    owner_id: 1,
    project_id: null,
    name: '每日巡检',
    schedule_spec: { type: 'daily', time: '09:00' },
    trigger_spec: {},
    action_spec: { type: 'create_task', title: '巡检任务', task_type: 'agent' },
    enabled: true,
    last_run_at: '2026-12-30T09:00:00Z',
    next_run_at: '2026-12-31T09:00:00Z',
    version: 1,
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <SchedulesPage />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  routerMock.linkClicks = [];
  state.automations = [];
  state.automationsLoading = false;
  state.automationsError = null;
  state.bots = [
    { id: 7, name: '运营助手', owner_type: 'user', owner_id: 1 },
    { id: 8, name: '组织助手', owner_type: 'org', owner_id: 10 },
  ];
  state.botsLoading = false;
  state.runs = [];
  state.setEnabled.mockResolvedValue(undefined);
  state.trigger.mockResolvedValue(undefined);
  state.remove.mockResolvedValue(undefined);
  state.ownersSeen = [];
  state.overviewProps = null;
});

describe('SchedulesPage — global automation center', () => {
  it('renders header, owner filter and both tabs with the rules tab active', async () => {
    renderPage();
    expect(screen.getByRole('heading', { name: '自动化中心' })).toBeInTheDocument();
    expect(screen.getByTestId('owner-filter')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: '自动化规则' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('tab', { name: '定时任务' })).toBeInTheDocument();
  });

  it('lists automations across Bots with bot name, summaries and times', () => {
    state.automations = [
      makeAuto(),
      makeAuto({
        id: 2,
        bot_id: 8,
        bot_name: '组织助手',
        name: '事件响应',
        enabled: false,
        schedule_spec: {},
        trigger_spec: { type: 'event', events: ['issue.created'] },
        action_spec: { type: 'send_main_message', message: '收到' },
      }),
    ];
    renderPage();

    const card1 = screen.getByTestId('global-automation-card-1');
    expect(within(card1).getByText('每日巡检')).toBeInTheDocument();
    const botLink1 = screen.getByTestId('global-automation-bot-1');
    expect(botLink1).toHaveTextContent('运营助手');
    expect(botLink1).toHaveAttribute('href', '/bots/7');
    expect(within(card1).getByText('已启用')).toBeInTheDocument();
    expect(within(card1).getByText(/每天.*09:00/)).toBeInTheDocument();

    const card2 = screen.getByTestId('global-automation-card-2');
    const botLink2 = screen.getByTestId('global-automation-bot-2');
    expect(botLink2).toHaveTextContent('组织助手');
    expect(botLink2).toHaveAttribute('href', '/bots/8');
    expect(within(card2).getByText('已停用')).toBeInTheDocument();
    expect(within(card2).getByText(/issue\.created/)).toBeInTheDocument();
    // Run-now is disabled for disabled rules.
    expect(within(card2).getByRole('button', { name: '立即运行' })).toBeDisabled();
  });

  it('filters by enabled state', async () => {
    state.automations = [
      makeAuto(),
      makeAuto({ id: 2, name: '停用规则', enabled: false, bot_id: 8, bot_name: '组织助手' }),
    ];
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole('button', { name: '已停用 (1)' }));
    expect(screen.queryByTestId('global-automation-card-1')).toBeNull();
    expect(screen.getByTestId('global-automation-card-2')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '已启用 (1)' }));
    expect(screen.getByTestId('global-automation-card-1')).toBeInTheDocument();
  });

  it('passes the owner filter through to the global automations hook and schedule overview', async () => {
    const user = userEvent.setup();
    renderPage();
    expect(state.ownersSeen).toContain(undefined);

    state.ownersSeen = [];
    await user.click(screen.getByRole('button', { name: 'filter-org-10' }));
    await waitFor(() => expect(state.ownersSeen).toContain('org:10'));

    await user.click(screen.getByRole('tab', { name: '定时任务' }));
    await waitFor(() => expect(state.overviewProps?.scope).toBe('global'));
    expect(state.overviewProps?.owner).toBe('org:10');
  });

  it('supports toggle, run now, history, edit and delete on a rule', async () => {
    state.automations = [makeAuto()];
    state.runs = [
      {
        id: 99,
        status: 'success',
        trigger_type: 'schedule',
        created_at: '2026-12-30T09:00:00Z',
        error: '',
        hint: '',
      },
    ];
    const user = userEvent.setup();
    renderPage();

    const card = screen.getByTestId('global-automation-card-1');

    await user.click(within(card).getByRole('switch'));
    await waitFor(() =>
      expect(state.setEnabled).toHaveBeenCalledWith({ automationId: 1, enabled: false }),
    );

    await user.click(within(card).getByRole('button', { name: '立即运行' }));
    await waitFor(() => expect(state.trigger).toHaveBeenCalledWith({ automationId: 1 }));

    await user.click(within(card).getByRole('button', { name: '执行记录' }));
    const historyDialog = await screen.findByRole('dialog');
    await waitFor(() => expect(within(historyDialog).getByTestId('global-automation-run-99')).toBeInTheDocument());
    await user.click(within(historyDialog).getByRole('button', { name: '取消' }));

    await user.click(within(card).getByRole('button', { name: '编辑' }));
    expect(await screen.findByTestId('bot-automation-dialog')).toHaveAttribute('data-bot-id', '7');

    await user.click(within(card).getByRole('button', { name: '删除' }));
    const confirmDialog = await screen.findByRole('alertdialog');
    await user.click(within(confirmDialog).getByRole('button', { name: '删除' }));
    await waitFor(() => expect(state.remove).toHaveBeenCalledWith(1));
  });

  it('creates a new rule by picking a target Bot first', async () => {
    state.automations = [];
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole('button', { name: '新建自动化' }));
    const picker = await screen.findByRole('dialog');
    expect(within(picker).getByText('运营助手')).toBeInTheDocument();
    expect(within(picker).getByText('组织助手')).toBeInTheDocument();

    await user.click(within(picker).getByTestId('pick-bot-8'));
    const dialog = await screen.findByTestId('bot-automation-dialog');
    expect(dialog).toHaveAttribute('data-bot-id', '8');
  });

  it('shows empty and error states', async () => {
    const user = userEvent.setup();
    const { rerender } = renderPage();
    expect(screen.getByTestId('global-automations-empty')).toHaveTextContent('暂无自动化规则');

    state.automationsError = new Error('boom');
    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <I18nextProvider i18n={i18n}>
          <SchedulesPage />
        </I18nextProvider>
      </QueryClientProvider>,
    );
    expect(await screen.findByTestId('global-automations-error')).toHaveTextContent('boom');
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(state.refetch).toHaveBeenCalled();
  });

  it('switches to the schedules tab and back via automation locate', async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole('tab', { name: '定时任务' }));
    const panel = await screen.findByTestId('global-schedule-overview-panel');
    expect(panel).toHaveAttribute('data-scope', 'global');
    expect(screen.getByRole('tab', { name: '定时任务' })).toHaveAttribute('aria-selected', 'true');

    await user.click(within(panel).getByRole('button', { name: 'locate-automation' }));
    expect(screen.getByRole('tab', { name: '自动化规则' })).toHaveAttribute('aria-selected', 'true');
  });
});
