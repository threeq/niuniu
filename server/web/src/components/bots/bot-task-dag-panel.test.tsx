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

import { BotTaskDagPanel } from './bot-task-dag-panel';

function makeNode(overrides: Partial<SessionPlanNode> = {}): SessionPlanNode {
  return {
    session_id: 20,
    id: 20,
    title: '当前任务',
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

function renderPanel(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotTaskDagPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    dagState.plan = undefined;
    dagState.isLoading = false;
  });

  it('shows an empty state when the task has no dependencies', () => {
    dagState.plan = makePlan([makeNode({ session_id: 20, id: 20 })]);
    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);
    expect(screen.getByTestId('task-dag-empty')).toBeInTheDocument();
    expect(screen.getByText('暂无任务依赖')).toBeInTheDocument();
    expect(screen.getByText('该任务没有上游或下游依赖。')).toBeInTheDocument();
  });

  it('lists upstream dependencies with id, title, status, policy and result summary', () => {
    const upstream = makeNode({
      session_id: 10,
      id: 10,
      title: '上游构建',
      status: 'done',
      result: { summary: '构建成功，产物已生成' },
    });
    const current = makeNode({
      session_id: 20,
      id: 20,
      title: '下游发布',
      status: 'queued',
      depends_on: [
        {
          id: 1,
          session_id: 20,
          depends_on_session_id: 10,
          on_failure: 'block',
          status: 'done',
          title: '上游构建',
        },
      ],
      depends_on_session_ids: [10],
    });
    dagState.plan = makePlan([upstream, current]);

    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);

    const upstreamSection = screen.getByTestId('task-dag-upstream');
    expect(within(upstreamSection).getByText('上游依赖')).toBeInTheDocument();
    expect(within(upstreamSection).getByText('上游构建')).toBeInTheDocument();
    expect(within(upstreamSection).getByText('#10')).toBeInTheDocument();
    expect(within(upstreamSection).getByText('已完成')).toBeInTheDocument();
    expect(within(upstreamSection).getByText('阻塞下游')).toBeInTheDocument();
    expect(within(upstreamSection).getByText('结果摘要')).toBeInTheDocument();
    expect(within(upstreamSection).getByText('构建成功，产物已生成')).toBeInTheDocument();
    expect(within(upstreamSection).queryByText('阻塞中')).not.toBeInTheDocument();
  });

  it('navigates to the upstream task page when an upstream task is clicked', () => {
    const upstream = makeNode({ session_id: 10, id: 10, title: '上游构建', status: 'running' });
    const current = makeNode({
      session_id: 20,
      id: 20,
      title: '下游发布',
      depends_on: [
        {
          session_id: 20,
          depends_on_session_id: 10,
          on_failure: 'continue',
          status: 'running',
          title: '上游构建',
        },
      ],
      depends_on_session_ids: [10],
      dependencies_satisfied: false,
      blocked: true,
      blocked_reason: 'waiting_dependencies',
      waiting_on: [10],
    });
    dagState.plan = makePlan([upstream, current]);

    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);
    fireEvent.click(screen.getByRole('button', { name: '打开任务 #10' }));

    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '10' },
    });
  });

  it('shows the blocked reason and blocking upstream when an upstream failed', () => {
    const upstream = makeNode({
      session_id: 10,
      id: 10,
      title: '上游构建',
      status: 'failed',
      latest_progress: {
        id: 2,
        kind: 'progress',
        sender_role: 'task',
        content: '编译失败：缺少依赖',
        created_at: '2026-12-29T00:00:00Z',
      },
    });
    const current = makeNode({
      session_id: 20,
      id: 20,
      title: '下游发布',
      status: 'blocked',
      depends_on: [
        {
          session_id: 20,
          depends_on_session_id: 10,
          on_failure: 'block',
          status: 'failed',
          title: '上游构建',
        },
      ],
      depends_on_session_ids: [10],
      dependencies_satisfied: false,
      blocked: true,
      blocked_reason: 'upstream_failed',
      blocked_by: [10],
    });
    dagState.plan = makePlan([upstream, current]);

    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);

    const blocked = screen.getByTestId('task-dag-blocked');
    expect(within(blocked).getByText('已阻塞：上游任务失败')).toBeInTheDocument();
    expect(within(blocked).getByText('阻塞上游：')).toBeInTheDocument();
    expect(within(blocked).getByRole('button', { name: /#10/ })).toBeInTheDocument();

    const card = screen.getByTestId('task-dag-upstream-10');
    expect(within(card).getByText('阻塞中')).toBeInTheDocument();
    expect(within(card).getByText('失败')).toBeInTheDocument();
    expect(within(card).getByText('最新进度')).toBeInTheDocument();
    expect(within(card).getByText('编译失败：缺少依赖')).toBeInTheDocument();
  });

  it('shows waiting_on upstream when dependencies are still pending', () => {
    const upstream = makeNode({ session_id: 10, id: 10, title: '上游构建', status: 'running' });
    const current = makeNode({
      session_id: 20,
      id: 20,
      title: '下游发布',
      status: 'queued',
      depends_on: [
        {
          session_id: 20,
          depends_on_session_id: 10,
          on_failure: 'block',
          status: 'running',
          title: '上游构建',
        },
      ],
      depends_on_session_ids: [10],
      dependencies_satisfied: false,
      blocked: true,
      blocked_reason: 'waiting_dependencies',
      waiting_on: [10],
    });
    dagState.plan = makePlan([upstream, current]);

    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);

    const blocked = screen.getByTestId('task-dag-blocked');
    expect(within(blocked).getByText('正在等待上游依赖完成')).toBeInTheDocument();
    expect(within(blocked).getByText('等待上游：')).toBeInTheDocument();
    expect(within(blocked).getByRole('button', { name: /#10 上游构建/ })).toBeInTheDocument();
  });

  it('truncates long result summaries and expands them on demand', () => {
    const longText = '结果'.repeat(100);
    const upstream = makeNode({
      session_id: 10,
      id: 10,
      title: '上游构建',
      status: 'done',
      latest_progress: {
        id: 3,
        kind: 'result',
        sender_role: 'task',
        content: longText,
        created_at: '2026-12-29T00:00:00Z',
      },
    });
    const current = makeNode({
      session_id: 20,
      id: 20,
      title: '下游发布',
      status: 'queued',
      depends_on: [
        {
          session_id: 20,
          depends_on_session_id: 10,
          on_failure: 'block',
          status: 'done',
          title: '上游构建',
        },
      ],
      depends_on_session_ids: [10],
    });
    dagState.plan = makePlan([upstream, current]);

    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);

    const summary = within(screen.getByTestId('task-dag-upstream-10')).getByTestId(
      'task-dag-result-summary',
    );
    expect(within(summary).getByText('结果摘要')).toBeInTheDocument();
    expect(within(summary).getByText(`结果`.repeat(80) + '…')).toBeInTheDocument();
    expect(within(summary).queryByText(longText)).not.toBeInTheDocument();

    fireEvent.click(within(summary).getByRole('button', { name: '展开' }));
    expect(within(summary).getByText(longText)).toBeInTheDocument();
    expect(summary.querySelector('p')).toHaveAttribute('title', longText);
    fireEvent.click(within(summary).getByRole('button', { name: '收起' }));
    expect(within(summary).queryByText(longText)).not.toBeInTheDocument();
  });

  it('lists downstream tasks derived from dependents and navigates on click', () => {
    const current = makeNode({
      session_id: 20,
      id: 20,
      title: '当前任务',
      status: 'running',
      dependents: [30],
    });
    const downstream = makeNode({
      session_id: 30,
      id: 30,
      title: '下游发布',
      status: 'queued',
    });
    dagState.plan = makePlan([current, downstream]);

    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);

    const downstreamSection = screen.getByTestId('task-dag-downstream');
    expect(within(downstreamSection).getByText('下游任务')).toBeInTheDocument();
    expect(within(downstreamSection).getByText('下游发布')).toBeInTheDocument();
    expect(within(downstreamSection).getByText('待处理')).toBeInTheDocument();

    fireEvent.click(within(downstreamSection).getByRole('button', { name: '打开任务 #30' }));
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '30' },
    });
  });

  it('shows a loading state while dependencies are loading', () => {
    dagState.isLoading = true;
    renderPanel(<BotTaskDagPanel botId={1} taskId={20} />);
    expect(screen.getByTestId('task-dag-loading')).toBeInTheDocument();
  });
});
