import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { makeSession } from '@/test/session-fixture';
import type { Session } from '@/types/api';

const panelState = vi.hoisted(() => ({
  tasks: [] as Session[],
  tasksLoading: false,
  plan: undefined as unknown,
  planLoading: false,
}));

const navigateMock = vi.hoisted(() => vi.fn());

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotTasks: () => ({ data: panelState.tasks, isLoading: panelState.tasksLoading }),
  useBotTaskPlan: () => ({ data: panelState.plan, isLoading: panelState.planLoading }),
}));

import { BotTasksPanel } from './bot-tasks-panel';

function renderPanel(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotTasksPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    panelState.tasks = [];
    panelState.tasksLoading = false;
    panelState.plan = undefined;
    panelState.planLoading = false;
  });

  it('lists tasks with status and navigates to the session on click', () => {
    panelState.tasks = [
      makeSession({
        id: '5',
        bot_id: 1,
        project_id: 3,
        kind: 'agent',
        title: '生成周报草稿',
        name: '生成周报草稿',
        status: 'done',
        source: 'user',
        last_activity_at: '2026-12-20T00:00:00Z',
      }),
    ];
    renderPanel(<BotTasksPanel botId={1} />);

    expect(screen.getByRole('tab', { name: '任务列表' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByText('生成周报草稿')).toBeInTheDocument();
    expect(screen.getByText('#5')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('bot-task-item-5'));
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '5' },
    });
  });

  it('shows an empty state when there are no tasks', () => {
    renderPanel(<BotTasksPanel botId={1} />);
    expect(screen.getByTestId('bot-tasks-empty')).toBeInTheDocument();
    expect(screen.getByText('暂无任务')).toBeInTheDocument();
  });

  it('switches to the DAG view tab', () => {
    panelState.plan = {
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
      ],
      edges: [],
      ready_session_ids: [],
      blocked_session_ids: [],
      running_session_ids: [],
      status_counts: {},
    };
    renderPanel(<BotTasksPanel botId={1} />);

    fireEvent.click(screen.getByRole('tab', { name: 'DAG 视图' }));
    expect(screen.getByRole('tab', { name: 'DAG 视图' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByTestId('bot-task-dag-view')).toBeInTheDocument();
    expect(screen.getByTestId('dag-node-10')).toBeInTheDocument();
  });
});
