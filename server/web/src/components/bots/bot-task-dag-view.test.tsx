import React from 'react';
import { render, screen, fireEvent, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { SessionPlanNode, SessionPlanStatus } from '@/types/bot';

const dagState = vi.hoisted(() => ({
  plan: undefined as SessionPlanStatus | undefined,
  isLoading: false,
}));

const navigateMock = vi.hoisted(() => vi.fn());

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotTaskPlan: () => ({ data: dagState.plan, isLoading: dagState.isLoading }),
}));

import { BotTaskDagView } from './bot-task-dag-view';

function makeNode(overrides: Partial<SessionPlanNode> = {}): SessionPlanNode {
  return {
    session_id: 10,
    id: 10,
    title: '任务',
    task_type: 'agent',
    status: 'queued',
    auto_start: false,
    depends_on: [],
    depends_on_session_ids: [],
    dependents: [],
    dependencies_satisfied: true,
    ready: false,
    blocked: false,
    last_activity_at: '2026-12-29T00:00:00Z',
    ...overrides,
  };
}

function makePlan(tasks: SessionPlanNode[]): SessionPlanStatus {
  return {
    bot_id: 1,
    tasks,
    edges: [],
    ready_session_ids: [],
    blocked_session_ids: [],
    running_session_ids: [],
    status_counts: {},
  };
}

function renderView(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotTaskDagView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    dagState.plan = undefined;
    dagState.isLoading = false;
  });

  it('shows a loading state', () => {
    dagState.isLoading = true;
    renderView(<BotTaskDagView botId={1} />);
    expect(screen.getByTestId('bot-task-dag-view-loading')).toBeInTheDocument();
  });

  it('shows an empty state when the Bot has no planned tasks', () => {
    dagState.plan = makePlan([]);
    renderView(<BotTaskDagView botId={1} />);
    expect(screen.getByTestId('bot-task-dag-view-empty')).toBeInTheDocument();
    expect(screen.getByText('暂无任务依赖图')).toBeInTheDocument();
  });

  it('renders nodes by dependency level with edges, status and blocked info', () => {
    const root = makeNode({ session_id: 124, id: 124, title: '意图识别', status: 'done' });
    const running = makeNode({
      session_id: 125,
      id: 125,
      title: '接口联调',
      status: 'running',
      depends_on_session_ids: [124],
      depends_on: [{ id: 1, session_id: 125, depends_on_session_id: 124, on_failure: 'block', status: 'done', title: '意图识别' }],
    });
    const blocked = makeNode({
      session_id: 127,
      id: 127,
      title: '发布验证',
      status: 'queued',
      depends_on_session_ids: [125],
      depends_on: [{ id: 2, session_id: 127, depends_on_session_id: 125, on_failure: 'block', status: 'running', title: '接口联调' }],
      dependencies_satisfied: false,
      blocked: true,
      waiting_on: [125],
      blocked_reason: 'waiting_dependencies',
    });
    dagState.plan = makePlan([root, running, blocked]);

    renderView(<BotTaskDagView botId={1} />);

    expect(screen.getByTestId('dag-level-0')).toContainElement(screen.getByTestId('dag-node-124'));
    expect(screen.getByTestId('dag-level-1')).toContainElement(screen.getByTestId('dag-node-125'));
    expect(screen.getByTestId('dag-level-2')).toContainElement(screen.getByTestId('dag-node-127'));

    const runningNode = screen.getByTestId('dag-node-125');
    expect(within(runningNode).getByText('#125')).toBeInTheDocument();
    expect(within(runningNode).getByText('接口联调')).toBeInTheDocument();
    expect(within(runningNode).getByText('运行中')).toBeInTheDocument();
    expect(within(runningNode).getByText('#124')).toBeInTheDocument();

    const blockedNode = screen.getByTestId('dag-node-127');
    expect(within(blockedNode).getByText('正在等待上游依赖完成')).toBeInTheDocument();
    expect(within(blockedNode).getByText('等待 #125')).toBeInTheDocument();

    const legend = screen.getByTestId('bot-task-dag-legend');
    for (const label of ['已完成', '运行中', '等待依赖', '失败', '待处理']) {
      expect(within(legend).getByText(label)).toBeInTheDocument();
    }
  });

  it('navigates to the session when a node is clicked', () => {
    dagState.plan = makePlan([makeNode({ session_id: 88, id: 88, title: '目标任务', status: 'done' })]);
    renderView(<BotTaskDagView botId={1} />);

    fireEvent.click(screen.getByTestId('dag-node-88'));
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '88' },
    });
  });
});
