import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type {
  BotEvaluation,
  BotSafetyState,
  BotSecurityAudit,
  BotStats,
} from '@/types/bot';

const state = vi.hoisted(() => ({
  stats: undefined as BotStats | undefined,
  evaluation: undefined as BotEvaluation | undefined,
  safety: undefined as BotSafetyState | undefined,
  audit: undefined as BotSecurityAudit | undefined,
  refetch: vi.fn(),
  killSwitch: vi.fn(),
  setPaused: vi.fn(),
  stopAll: vi.fn(),
  rollback: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({
    data: [
      {
        bot_id: 1,
        project_id: 3,
        is_default: true,
        role: 'member',
        created_at: '2026-12-20T00:00:00Z',
        project_name: '项目 A',
      },
    ],
  }),
  useBotStats: () => ({ data: state.stats, isLoading: false, refetch: state.refetch, isFetching: false }),
  useBotEvaluation: () => ({ data: state.evaluation, isLoading: false, refetch: state.refetch, isFetching: false }),
  useBotSecurityAudit: () => ({ data: state.audit, isLoading: false, refetch: state.refetch }),
  useBotSafety: () => ({ data: state.safety, isLoading: false, refetch: state.refetch }),
  useBotKillSwitch: () => ({ mutateAsync: state.killSwitch, isPending: false }),
  useSetBotPaused: () => ({ mutateAsync: state.setPaused, isPending: false }),
  useStopAllBotAutomations: () => ({ mutateAsync: state.stopAll, isPending: false }),
  useEmergencyBotRollback: () => ({ mutateAsync: state.rollback, isPending: false }),
}));

const tokens = {
  input: 100,
  output: 50,
  cache_creation: 0,
  cache_read: 10,
  total: 160,
};

function makeStats(overrides: Partial<BotStats> = {}): BotStats {
  return {
    bot_id: 1,
    generated_at: '2026-12-23T10:00:00Z',
    total_runs: 3,
    completed_runs: 2,
    failed_runs: 1,
    success_rate: 2 / 3,
    status_counts: { queued: 0, running: 0, waiting_human: 0, done: 2, failed: 1, cancelled: 0 },
    duration: { average_ms: 1500, min_ms: 1000, max_ms: 2000, p95_ms: 2000, count: 3 },
    cost_usd: 0.3,
    average_cost_usd: 0.1,
    tokens,
    failure_reasons: [{ reason: 'timeout', count: 1, last_seen_at: '2026-12-23T09:00:00Z' }],
    projects: [
      {
        project_id: 3,
        project_name: '项目 A',
        run_count: 3,
        completed_runs: 2,
        failed_runs: 1,
        task_count: 2,
        success_rate: 2 / 3,
        cost_usd: 0.3,
        tokens,
        average_duration_ms: 1500,
        failure_reasons: [{ reason: 'timeout', count: 1 }],
      },
    ],
    tasks: {
      total: 2,
      completed: 1,
      failed: 1,
      archived: 0,
      success_rate: 0.5,
      by_status: { done: 1, failed: 1 },
      by_type: { agent: 2 },
    },
    by_trigger: { message: 2, manual: 1 },
    ...overrides,
  };
}

function makeEvaluation(overrides: Partial<BotEvaluation> = {}): BotEvaluation {
  return {
    bot_id: 1,
    window_days: 7,
    generated_at: '2026-12-23T10:00:00Z',
    eval: {
      total_versions: 4,
      applied: 3,
      pending: 0,
      rejected: 0,
      failed: 1,
      eval_passed: 2,
      eval_failed: 1,
      eval_skipped: 1,
      eval_not_run: 0,
      pass_rate: 2 / 3,
      self_modifications: 2,
      owner_modifications: 1,
      failed_evals_in_window: 1,
      recent: [
        {
          version_id: 7,
          asset_id: 5,
          asset_kind: 'sop',
          asset_key: 'daily',
          version: 2,
          author: 'bot',
          source_type: 'bot_reflection',
          status: 'applied',
          eval_status: 'passed',
          eval_result: '2 eval cases passed',
          summary: 'updated',
          created_at: '2026-12-23T09:00:00Z',
        },
      ],
    },
    memory: {
      total_active: 4,
      used: 2,
      hit_rate: 0.5,
      used_in_window: 1,
      by_scope: { bot: 3, project: 1 },
      total_versions: 1,
      upkeeps_in_window: 1,
      last_used_at: '2026-12-23T08:00:00Z',
    },
    rollbacks: {
      total: 2,
      in_window: 1,
      asset_rollbacks: 2,
      emergency_rollbacks: 0,
      memory_undos: 0,
      last_rollback_at: '2026-12-23T07:00:00Z',
    },
    alerts: [
      {
        id: 'failed_eval',
        type: 'failed_eval',
        severity: 'warning',
        message: '1 evaluation(s) failed in the last 7 day(s)',
        count: 1,
      },
    ],
    health: 'attention',
    ...overrides,
  };
}

function makeSafety(overrides: Partial<BotSafetyState> = {}): BotSafetyState {
  return {
    bot_id: 1,
    bot_status: 'active',
    kill_switch_enabled: false,
    kill_switch_reason: '',
    kill_switch_updated_by: 'owner',
    total_automations: 2,
    enabled_automations: 1,
    active_tasks: 1,
    recent_safety_events: [
      {
        id: 1,
        bot_id: 1,
        event_type: 'bot_pause',
        actor: 'owner',
        source_type: 'owner_safety_control',
        source_ref: '',
        asset_id: null,
        asset_kind: 'safety',
        asset_key: '',
        version: 0,
        outcome: 'allowed',
        reason: 'maintenance',
        details: '{}',
        created_at: '2026-12-23T09:00:00Z',
        category: 'safety_control',
      },
    ],
    ...overrides,
  };
}

function makeAudit(overrides: Partial<BotSecurityAudit> = {}): BotSecurityAudit {
  return {
    bot_id: 1,
    generated_at: '2026-12-23T10:00:00Z',
    total_events: 2,
    counts: {
      unauthorized_attempt: 1,
      external_injection: 0,
      permission_credential_change: 0,
      approval_bypass: 1,
      task_config_change: 1,
      safety_control: 0,
      other: 0,
    },
    categories: [
      { category: 'unauthorized_attempt', count: 1, denied: 1, pending: 0 },
      { category: 'external_injection', count: 0, denied: 0, pending: 0 },
      { category: 'permission_credential_change', count: 0, denied: 0, pending: 0 },
      { category: 'approval_bypass', count: 1, denied: 1, pending: 0 },
      { category: 'task_config_change', count: 1, denied: 0, pending: 0 },
      { category: 'safety_control', count: 0, denied: 0, pending: 0 },
      { category: 'other', count: 0, denied: 0, pending: 0 },
    ],
    events: [
      {
        id: 11,
        bot_id: 1,
        event_type: 'asset_update_denied',
        actor: 'bot',
        source_type: 'bot_reflection',
        source_ref: 'run:1',
        asset_id: 5,
        asset_kind: 'soul_core',
        asset_key: 'default',
        version: 0,
        outcome: 'denied',
        reason: 'locked asset',
        details: '{}',
        created_at: '2026-12-23T09:30:00Z',
        category: 'unauthorized_attempt',
      },
      {
        id: 12,
        bot_id: 1,
        event_type: 'task_create',
        actor: 'owner',
        source_type: 'user',
        source_ref: '',
        asset_id: null,
        asset_kind: 'task',
        asset_key: '',
        version: 0,
        outcome: 'allowed',
        reason: '',
        details: '{}',
        created_at: '2026-12-23T09:00:00Z',
        category: 'task_config_change',
      },
    ],
    limit: 100,
    ...overrides,
  };
}

async function renderWithI18n(node: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>);
}

describe('Bot observability panels', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    state.stats = makeStats();
    state.evaluation = makeEvaluation();
    state.safety = makeSafety();
    state.audit = makeAudit();
    state.killSwitch.mockResolvedValue({});
    state.setPaused.mockResolvedValue({});
    state.stopAll.mockResolvedValue({});
    state.rollback.mockResolvedValue({});
  });

  it('renders task/run statistics with project breakdown and failure reasons', async () => {
    const { BotStatsPanel } = await import('./bot-stats-panel');
    await renderWithI18n(<BotStatsPanel botId={1} />);
    const panel = screen.getByTestId('bot-stats-panel');
    expect(panel).toBeInTheDocument();
    expect(screen.getByText('项目 A')).toBeInTheDocument();
    expect(screen.getAllByText('timeout').length).toBeGreaterThan(0);
    expect(screen.getAllByText(/66\.7%/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/\$0\.3000/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/160/).length).toBeGreaterThan(0);
    expect(screen.getByText('3')).toBeInTheDocument();
  });

  it('renders evaluation results, memory hits, rollbacks and anomaly alerts', async () => {
    const { BotEvaluationPanel } = await import('./bot-evaluation-panel');
    await renderWithI18n(<BotEvaluationPanel botId={1} />);
    expect(screen.getByTestId('bot-evaluation-panel')).toBeInTheDocument();
    expect(screen.getByTestId('bot-evaluation-alerts')).toBeInTheDocument();
    expect(screen.getByText(/failed_eval/)).toBeInTheDocument();
    expect(screen.getByText(/sop\/daily v2/)).toBeInTheDocument();
    expect(screen.getByText(/2 eval cases passed/)).toBeInTheDocument();
    expect(screen.getAllByText(/66\.7%/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/50\.0%/).length).toBeGreaterThan(0);
  });

  it('renders security audit categories/events and safety controls', async () => {
    const { BotSecurityPanel } = await import('./bot-security-panel');
    await renderWithI18n(<BotSecurityPanel botId={1} />);
    expect(screen.getByTestId('bot-security-panel')).toBeInTheDocument();
    expect(screen.getByTestId('bot-safety-status')).toBeInTheDocument();
    expect(screen.getByTestId('bot-security-categories')).toBeInTheDocument();
    expect(screen.getByTestId('bot-security-events')).toBeInTheDocument();
    expect(screen.getByText('asset_update_denied')).toBeInTheDocument();
    expect(screen.getByText('task_create')).toBeInTheDocument();
    expect(screen.getByText('locked asset')).toBeInTheDocument();

    // Pause bot action.
    fireEvent.click(screen.getByRole('button', { name: i18n.t('bots:security.pauseBot') }));
    await waitFor(() => expect(state.setPaused).toHaveBeenCalledWith({ paused: true, reason: 'owner paused' }));

    // Kill switch requires confirmation.
    fireEvent.click(screen.getByRole('button', { name: i18n.t('bots:security.killSwitchEnable') }));
    await waitFor(() =>
      expect(screen.getByText(i18n.t('bots:security.killSwitchConfirmTitle'))).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByRole('button', { name: i18n.t('bots:security.confirmAction') }));
    await waitFor(() =>
      expect(state.killSwitch).toHaveBeenCalledWith({ enabled: true, reason: 'owner kill switch' }),
    );
  });

  it('confirms emergency rollback and calls the safety mutation', async () => {
    const { BotSecurityPanel } = await import('./bot-security-panel');
    await renderWithI18n(<BotSecurityPanel botId={1} />);
    fireEvent.click(screen.getByRole('button', { name: i18n.t('bots:security.emergencyRollback') }));
    await waitFor(() =>
      expect(
        screen.getByText(i18n.t('bots:security.emergencyRollbackConfirmTitle')),
      ).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByRole('button', { name: i18n.t('bots:security.confirmAction') }));
    await waitFor(() =>
      expect(state.rollback).toHaveBeenCalledWith({ reason: 'owner emergency rollback' }),
    );
  });

  it('shows kill switch state and allows disabling it directly', async () => {
    state.safety = makeSafety({
      kill_switch_enabled: true,
      kill_switch_reason: 'incident',
      bot_status: 'paused',
    });
    const { BotSecurityPanel } = await import('./bot-security-panel');
    await renderWithI18n(<BotSecurityPanel botId={1} />);
    expect(screen.getByText(/incident/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: i18n.t('bots:security.killSwitchDisable') }));
    await waitFor(() =>
      expect(state.killSwitch).toHaveBeenCalledWith({ enabled: false, reason: 'owner disabled' }),
    );
  });
});
