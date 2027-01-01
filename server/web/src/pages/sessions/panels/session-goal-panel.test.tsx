import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { makeSession } from '@/test/session-fixture';

const apiMocks = vi.hoisted(() => ({
  getSessionGoalCondition: vi.fn(),
  setSessionGoalCondition: vi.fn(),
  suggestSessionGoalCondition: vi.fn(),
  listSessionRuns: vi.fn(),
  listSessionEvents: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { toast } from 'sonner';
import { SessionGoalPanel } from './session-goal-panel';

function renderPanel(session = makeSession({
  id: '9',
  session_id: 9,
  title: 'Build',
  goal_condition: 'All tests pass',
  contract: { acceptance: ['tests green'] },
  project_id: 3,
  project_name: 'Demo',
  bot_id: 2,
})) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <SessionGoalPanel session={session} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('SessionGoalPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.getSessionGoalCondition.mockResolvedValue({ goal_condition: 'All tests pass' });
    apiMocks.setSessionGoalCondition.mockResolvedValue({ goal_condition: 'New goal' });
    apiMocks.suggestSessionGoalCondition.mockResolvedValue({ suggestion: 'Suggested goal' });
    apiMocks.listSessionRuns.mockResolvedValue({
      runs: [{ id: 5, bot_id: 2, status: 'done', trigger_type: 'manual', input_summary: 'run one' }],
    });
    apiMocks.listSessionEvents.mockResolvedValue([
      { id: 1, bot_id: 2, session_id: 9, run_id: null, kind: 'progress', sender_role: 'session', content: 'halfway', payload: {}, idempotency_key: '', created_at: '2026-12-20T00:00:00Z' },
    ]);
  });

  it('renders goal condition, contract, session details, runs and events', async () => {
    renderPanel();

    expect(screen.getByLabelText('目标条件')).toHaveValue('All tests pass');
    expect(screen.getByText(/acceptance/)).toBeInTheDocument();
    expect(await screen.findByText('run one')).toBeInTheDocument();
    expect(await screen.findByText('halfway')).toBeInTheDocument();
    expect(screen.getByTestId('session-goal-panel')).toHaveTextContent('Demo');
    expect(screen.getByTestId('session-goal-panel')).toHaveTextContent('#2');
  });

  it('saves an edited goal condition through the Session API', async () => {
    renderPanel();
    const textarea = screen.getByLabelText('目标条件');
    fireEvent.change(textarea, { target: { value: 'New goal' } });
    fireEvent.click(screen.getByRole('button', { name: /保存/ }));

    await waitFor(() => expect(apiMocks.setSessionGoalCondition).toHaveBeenCalledWith('9', 'New goal'));
  });

  it('fills the textarea with an AI suggestion', async () => {
    renderPanel();
    fireEvent.click(screen.getByRole('button', { name: /AI 建议/ }));
    await waitFor(() => expect(screen.getByLabelText('目标条件')).toHaveValue('Suggested goal'));
  });

  it('shows a friendly error when no model provider is configured', async () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    apiMocks.suggestSessionGoalCondition.mockRejectedValue(
      Object.assign(new Error('No model provider is configured'), {
        code: 'GOAL_SUGGEST_NOT_CONFIGURED',
      }),
    );
    renderPanel();
    fireEvent.click(screen.getByRole('button', { name: /AI 建议/ }));

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        '未配置可用的模型服务商。请先在「设置 → 订阅平台」配置并绑定模型服务商后重试。',
      ),
    );
    expect(screen.getByLabelText('目标条件')).toHaveValue('All tests pass');
    expect(errSpy).toHaveBeenCalled();
    errSpy.mockRestore();
  });

  it('hides raw CLI errors behind a generic friendly message and logs details', async () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const rawError = new Error(
      'niuniu-agent subprocess: exit status 1 (stderr: niuniu-agent: no model configured)',
    );
    apiMocks.suggestSessionGoalCondition.mockRejectedValue(rawError);
    renderPanel();
    fireEvent.click(screen.getByRole('button', { name: /AI 建议/ }));

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        'AI 建议生成失败，请检查会话的模型服务商配置后重试。',
      ),
    );
    const shownMessages = vi.mocked(toast.error).mock.calls.map(([message]) => String(message));
    expect(shownMessages.some((message) => message.includes('niuniu-agent'))).toBe(false);
    expect(shownMessages.some((message) => message.includes('exit status'))).toBe(false);
    expect(errSpy).toHaveBeenCalledWith(
      '[SessionGoalPanel] suggest goal condition failed',
      rawError,
    );
    errSpy.mockRestore();
  });

  it('disables editing when readOnly', () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <I18nextProvider i18n={i18n}>
          <SessionGoalPanel
            session={makeSession({ id: '9', session_id: 9, goal_condition: 'All tests pass' })}
            readOnly
          />
        </I18nextProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByLabelText('目标条件')).toBeDisabled();
  });
});
