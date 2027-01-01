import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { SessionPlanStatus } from '@/types/bot';

const panelState = vi.hoisted(() => ({
  plan: undefined as SessionPlanStatus | undefined,
  planLoading: false,
}));

const navigateMock = vi.hoisted(() => vi.fn());

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotTaskPlan: () => ({ data: panelState.plan, isLoading: panelState.planLoading }),
}));

import { BotTasksPanel } from './bot-tasks-panel';

function renderPanel(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

function makePlan(): SessionPlanStatus {
  return {
    bot_id: 1,
    tasks: [
      {
        session_id: 10,
        id: 10,
        title: '规划任务',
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
      {
        session_id: 11,
        id: 11,
        title: '执行任务',
        task_type: 'agent',
        status: 'queued',
        auto_start: false,
        depends_on: [
          {
            id: 1,
            session_id: 11,
            depends_on_session_id: 10,
            on_failure: 'block',
            status: 'done',
            title: '规划任务',
          },
        ],
        depends_on_session_ids: [10],
        dependents: [],
        dependencies_satisfied: false,
        ready: false,
        blocked: true,
        blocked_reason: 'waiting_dependencies',
        waiting_on: [10],
        last_activity_at: '2026-12-20T00:00:00Z',
      },
    ],
    edges: [
      {
        id: 1,
        session_id: 11,
        depends_on_session_id: 10,
        on_failure: 'block',
      },
    ],
    ready_session_ids: [],
    blocked_session_ids: [11],
    running_session_ids: [],
    status_counts: {},
  };
}

describe('BotTasksPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    panelState.plan = undefined;
    panelState.planLoading = false;
  });

  it('renders the stage-grouped DAG view directly without task list / DAG tabs', () => {
    panelState.plan = makePlan();
    renderPanel(<BotTasksPanel botId={1} />);

    expect(screen.getByTestId('bot-tasks-panel')).toBeInTheDocument();
    expect(screen.getByTestId('bot-task-dag-view')).toBeInTheDocument();
    expect(screen.getByTestId('bot-task-dag-stages')).toBeInTheDocument();
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
    expect(screen.queryByRole('tab')).not.toBeInTheDocument();
    expect(screen.queryByTestId(/^bot-task-item-/)).not.toBeInTheDocument();

    expect(screen.getByTestId('dag-stage-title-0')).toHaveTextContent('阶段 1');
    expect(screen.getByTestId('dag-stage-title-1')).toHaveTextContent('阶段 2');
    expect(screen.getByTestId('dag-node-10')).toBeInTheDocument();
    expect(screen.getByTestId('dag-node-11')).toBeInTheDocument();
    expect(screen.getByTestId('dag-expand')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('dag-node-10'));
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '10' },
    });
  });

  it('shows the DAG empty state without an expand button when there are no tasks', () => {
    renderPanel(<BotTasksPanel botId={1} />);
    expect(screen.getByTestId('bot-task-dag-view-empty')).toBeInTheDocument();
    expect(screen.getByText('暂无任务依赖图')).toBeInTheDocument();
    expect(screen.queryByTestId('dag-expand')).not.toBeInTheDocument();
  });

  it('shows the DAG loading state', () => {
    panelState.planLoading = true;
    renderPanel(<BotTasksPanel botId={1} />);
    expect(screen.getByTestId('bot-task-dag-view-loading')).toBeInTheDocument();
  });
});
