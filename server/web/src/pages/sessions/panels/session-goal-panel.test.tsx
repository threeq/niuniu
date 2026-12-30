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
