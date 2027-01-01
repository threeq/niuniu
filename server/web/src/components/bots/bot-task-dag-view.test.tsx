import React from 'react';
import { render, screen, fireEvent, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { SessionDependencyView, SessionPlanNode, SessionPlanStatus } from '@/types/bot';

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

function makeEdge(
  sessionId: number,
  dependsOnSessionId: number,
  onFailure = 'block',
): SessionDependencyView {
  return {
    session_id: sessionId,
    depends_on_session_id: dependsOnSessionId,
    on_failure: onFailure,
  };
}

function makePlan(tasks: SessionPlanNode[], edges: SessionDependencyView[] = []): SessionPlanStatus {
  return {
    bot_id: 1,
    tasks,
    edges,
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

    expect(screen.getByTestId('dag-stage-title-0')).toHaveTextContent('阶段 1');
    expect(screen.getByTestId('dag-stage-title-1')).toHaveTextContent('阶段 2');
    expect(screen.getByTestId('dag-stage-title-2')).toHaveTextContent('阶段 3');
    expect(screen.getByTestId('dag-stage-meta-0')).toHaveTextContent('无前置依赖，可立即开始');
    expect(screen.getByTestId('dag-stage-meta-1')).toHaveTextContent('等待前序阶段完成后开始');
    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('3 个任务 · 3 个阶段');
    expect(screen.queryByTestId('bot-task-dag-graph')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-edges')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-zoom-in')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-task-dag-scroll')).not.toBeInTheDocument();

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

  it('shows stage groups in the sidebar and renders the SVG graph only after expanding', () => {
    const first = makeNode({ session_id: 101, id: 101, title: '需求分析', status: 'done' });
    const second = makeNode({ session_id: 102, id: 102, title: '数据准备', status: 'done' });
    const join = makeNode({ session_id: 103, id: 103, title: '汇总输出', status: 'queued' });
    dagState.plan = makePlan(
      [join, second, first],
      [makeEdge(103, 101), makeEdge(103, 102)],
    );

    renderView(<BotTaskDagView botId={1} />);

    const level0 = screen.getByTestId('dag-level-0');
    expect(level0).toContainElement(screen.getByTestId('dag-node-101'));
    expect(level0).toContainElement(screen.getByTestId('dag-node-102'));
    expect(screen.getByTestId('dag-level-1')).toContainElement(screen.getByTestId('dag-node-103'));
    expect(screen.getByTestId('dag-stage-title-0')).toHaveTextContent('阶段 1');
    expect(screen.getByTestId('dag-stage-meta-0')).toHaveTextContent('2 个任务可并行');
    expect(screen.getByTestId('dag-stage-title-1')).toHaveTextContent('阶段 2');
    expect(screen.getByTestId('dag-stage-meta-1')).toHaveTextContent('等待前序阶段完成后开始');

    // Sidebar stays a list: no graph canvas, edges, zoom controls or horizontal scroll.
    expect(screen.queryByTestId('bot-task-dag-graph')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-edges')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-zoom-in')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-task-dag-scroll')).not.toBeInTheDocument();

    const expandButton = screen.getByTestId('dag-expand');
    expect(expandButton).toHaveTextContent('图形显示');
    expect(expandButton).toHaveAttribute('aria-label', '图形显示');
    expect(expandButton).toHaveAttribute('title', '图形显示');

    fireEvent.click(expandButton);
    const dialog = screen.getByRole('dialog');

    expect(within(dialog).getByTestId('dag-level-0')).toContainElement(
      within(dialog).getByTestId('dag-node-101'),
    );
    expect(within(dialog).getByTestId('dag-level-0')).toContainElement(
      within(dialog).getByTestId('dag-node-102'),
    );
    expect(within(dialog).getByTestId('dag-level-1')).toContainElement(
      within(dialog).getByTestId('dag-node-103'),
    );

    const edgeA = within(dialog).getByTestId('dag-edge-101-103');
    const edgeB = within(dialog).getByTestId('dag-edge-102-103');
    expect(edgeA.tagName.toLowerCase()).toBe('path');
    expect(edgeA.getAttribute('d')).toMatch(/^M /);
    expect(edgeA.getAttribute('marker-end')).toContain('url(#dag-arrow');
    expect(edgeA.getAttribute('marker-end')).not.toContain('-active');
    expect(edgeB.getAttribute('marker-end')).toContain('url(#dag-arrow');

    expect(screen.queryByTestId('bot-task-dag-no-dependencies')).not.toBeInTheDocument();
  });

  it('keeps edge direction from upstream to downstream and styles continue edges as dashed', () => {
    const upstream = makeNode({ session_id: 201, id: 201, title: '上游', status: 'done' });
    const downstream = makeNode({ session_id: 202, id: 202, title: '下游', status: 'queued' });
    dagState.plan = makePlan([upstream, downstream], [makeEdge(202, 201, 'continue')]);

    renderView(<BotTaskDagView botId={1} />);

    expect(screen.getByTestId('dag-level-0')).toContainElement(screen.getByTestId('dag-node-201'));
    expect(screen.getByTestId('dag-level-1')).toContainElement(screen.getByTestId('dag-node-202'));

    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');

    const edge = within(dialog).getByTestId('dag-edge-201-202');
    expect(edge.getAttribute('stroke-dasharray')).toBe('5 4');
    // Downstream node sits in the next level below its upstream.
    expect(within(dialog).getByTestId('dag-level-0')).toContainElement(
      within(dialog).getByTestId('dag-node-201'),
    );
    expect(within(dialog).getByTestId('dag-level-1')).toContainElement(
      within(dialog).getByTestId('dag-node-202'),
    );
  });

  it('shows an explicit no-dependency message and independent nodes without fake edges', () => {
    dagState.plan = makePlan([
      makeNode({ session_id: 301, id: 301, title: '独立任务 A', status: 'done' }),
      makeNode({ session_id: 302, id: 302, title: '独立任务 B', status: 'running' }),
    ]);

    renderView(<BotTaskDagView botId={1} />);

    const notice = screen.getByTestId('bot-task-dag-no-dependencies');
    expect(notice).toHaveTextContent('当前任务没有依赖关系');
    expect(screen.getByTestId('dag-node-301')).toBeInTheDocument();
    expect(screen.getByTestId('dag-node-302')).toBeInTheDocument();
    expect(screen.getByTestId('dag-level-0')).toContainElement(screen.getByTestId('dag-node-301'));
    expect(screen.getByTestId('dag-level-0')).toContainElement(screen.getByTestId('dag-node-302'));
    expect(screen.getByTestId('dag-stage-title-0')).toHaveTextContent('阶段 1');
    expect(screen.getByTestId('dag-stage-meta-0')).toHaveTextContent('2 个任务可并行');
    expect(screen.queryByTestId('dag-edges')).not.toBeInTheDocument();
    expect(screen.queryAllByTestId(/^dag-edge-/)).toHaveLength(0);

    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByTestId('dag-node-301')).toBeInTheDocument();
    expect(within(dialog).getByTestId('dag-node-302')).toBeInTheDocument();
    expect(within(dialog).queryAllByTestId(/^dag-edge-/)).toHaveLength(0);
  });

  it('highlights the upstream/downstream chain on hover and focus inside the expanded graph', () => {
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 401, id: 401, title: '上游', status: 'done' }),
        makeNode({ session_id: 402, id: 402, title: '中间', status: 'running' }),
        makeNode({ session_id: 403, id: 403, title: '下游', status: 'queued' }),
        makeNode({ session_id: 404, id: 404, title: '无关任务', status: 'queued' }),
      ],
      [makeEdge(402, 401), makeEdge(403, 402)],
    );

    renderView(<BotTaskDagView botId={1} />);
    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');

    fireEvent.mouseEnter(within(dialog).getByTestId('dag-node-402'));

    expect(within(dialog).getByTestId('dag-node-401')).toHaveAttribute('data-highlighted', 'true');
    expect(within(dialog).getByTestId('dag-node-402')).toHaveAttribute('data-highlighted', 'true');
    expect(within(dialog).getByTestId('dag-node-403')).toHaveAttribute('data-highlighted', 'true');
    expect(within(dialog).getByTestId('dag-node-404')).toHaveAttribute('data-dimmed', 'true');
    expect(within(dialog).getByTestId('dag-edge-401-402')).toHaveAttribute(
      'data-highlighted',
      'true',
    );
    expect(within(dialog).getByTestId('dag-edge-402-403')).toHaveAttribute(
      'data-highlighted',
      'true',
    );

    fireEvent.mouseLeave(within(dialog).getByTestId('dag-node-402'));
    expect(within(dialog).getByTestId('dag-node-404')).not.toHaveAttribute('data-dimmed');

    fireEvent.focus(within(dialog).getByTestId('dag-node-401'));
    expect(within(dialog).getByTestId('dag-node-402')).toHaveAttribute('data-highlighted', 'true');
    expect(within(dialog).getByTestId('dag-node-403')).toHaveAttribute('data-highlighted', 'true');
    // 404 is unrelated to the 401 chain.
    expect(within(dialog).getByTestId('dag-node-404')).toHaveAttribute('data-dimmed', 'true');
  });

  it('renders the status-count legend at the top and removes the bottom hint', () => {
    const plan = makePlan([
      makeNode({ session_id: 901, id: 901, title: '已完成任务', status: 'done' }),
      makeNode({ session_id: 902, id: 902, title: '运行中任务', status: 'running' }),
      makeNode({ session_id: 903, id: 903, title: '阻塞状态任务', status: 'blocked' }),
      makeNode({
        session_id: 904,
        id: 904,
        title: '等待依赖任务',
        status: 'queued',
        blocked: true,
        blocked_reason: 'waiting_dependencies',
      }),
      makeNode({ session_id: 905, id: 905, title: '失败任务', status: 'failed' }),
      makeNode({ session_id: 906, id: 906, title: '排队任务', status: 'queued' }),
      makeNode({ session_id: 907, id: 907, title: '待审阅任务', status: 'needs_review' }),
      makeNode({ session_id: 908, id: 908, title: '待人工任务', status: 'waiting_human' }),
      makeNode({ session_id: 909, id: 909, title: '需关注任务', status: 'attention' }),
      makeNode({ session_id: 910, id: 910, title: '已取消任务', status: 'cancelled' }),
      makeNode({ session_id: 911, id: 911, title: '已归档任务', status: 'archived' }),
    ]);
    dagState.plan = plan;

    renderView(<BotTaskDagView botId={1} />);

    const summary = screen.getByTestId('bot-task-dag-summary');
    const expand = screen.getByTestId('dag-expand');
    const legend = screen.getByTestId('bot-task-dag-legend');
    const stages = screen.getByTestId('bot-task-dag-stages');

    // Legend sits below the summary/Graph view row and above the stage list.
    expect(summary.compareDocumentPosition(legend) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(expand.compareDocumentPosition(legend) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(legend.compareDocumentPosition(stages) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getAllByTestId('bot-task-dag-legend')).toHaveLength(1);

    const expectedCounts = { done: 1, running: 1, blocked: 2, failed: 1, pending: 6 };
    const expectedLabels = {
      done: '已完成',
      running: '运行中',
      blocked: '等待依赖',
      failed: '失败',
      pending: '待处理',
    };
    let total = 0;
    for (const key of ['done', 'running', 'blocked', 'failed', 'pending'] as const) {
      const item = within(legend).getByTestId(`bot-task-dag-legend-${key}`);
      expect(item.tagName).toBe('BUTTON');
      expect(item).toHaveAttribute('aria-pressed', 'false');
      expect(within(item).getByText(expectedLabels[key])).toBeInTheDocument();
      const countEl = within(item).getByTestId(`bot-task-dag-legend-count-${key}`);
      expect(countEl).toHaveTextContent(String(expectedCounts[key]));
      total += Number(countEl.textContent);
      expect(item).toHaveAttribute('aria-label', expect.stringContaining(expectedLabels[key]));
      expect(item.getAttribute('aria-label')).toContain(String(expectedCounts[key]));
      expect(item).toHaveAttribute('title', expect.stringContaining(expectedLabels[key]));
      expect(item.getAttribute('title')).toContain(String(expectedCounts[key]));
    }
    // Cancelled/archived tasks fall into pending, so counts sum to task total.
    expect(total).toBe(11);
    expect(total).toBe(plan.tasks.length);

    expect(
      screen.queryByText(
        '按依赖阶段从前到后分组展示，点击任务可进入对应会话；点击「图形显示」查看依赖连线图。',
      ),
    ).not.toBeInTheDocument();
  });

  it('provides a tooltip with node details', () => {
    dagState.plan = makePlan([
      makeNode({ session_id: 500, id: 500, title: '构建镜像', status: 'done' }),
      makeNode({
        session_id: 501,
        id: 501,
        title: '部署服务',
        status: 'queued',
        depends_on_session_ids: [500],
        depends_on: [{ id: 1, session_id: 501, depends_on_session_id: 500, on_failure: 'block' }],
      }),
    ], [makeEdge(501, 500)]);

    renderView(<BotTaskDagView botId={1} />);

    const node = screen.getByTestId('dag-node-501');
    expect(node.getAttribute('title')).toContain('#501 部署服务');
    expect(node.getAttribute('title')).toContain('依赖: #500');
  });

  it('zooms the graph with the toolbar controls inside the expanded dialog', () => {
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 601, id: 601, title: 'A', status: 'done' }),
        makeNode({ session_id: 602, id: 602, title: 'B', status: 'queued' }),
      ],
      [makeEdge(602, 601)],
    );

    renderView(<BotTaskDagView botId={1} />);
    expect(screen.queryByTestId('dag-zoom-in')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');

    const wrap = within(dialog).getByTestId('bot-task-dag-graph-wrap');
    expect(wrap).toHaveAttribute('data-zoom', '1');
    expect(within(dialog).getByTestId('dag-zoom-level')).toHaveTextContent('100%');

    fireEvent.click(within(dialog).getByTestId('dag-zoom-in'));
    expect(wrap).toHaveAttribute('data-zoom', '1.25');
    expect(within(dialog).getByTestId('dag-zoom-level')).toHaveTextContent('125%');
    expect(wrap.style.transform).toBe('scale(1.25)');

    fireEvent.click(within(dialog).getByTestId('dag-zoom-reset'));
    expect(wrap).toHaveAttribute('data-zoom', '1');

    fireEvent.click(within(dialog).getByTestId('dag-zoom-out'));
    expect(wrap).toHaveAttribute('data-zoom', '0.75');
  });

  it('opens the graph in a fullscreen dialog without a duplicate expand button', () => {
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 701, id: 701, title: '上游', status: 'done' }),
        makeNode({ session_id: 702, id: 702, title: '下游', status: 'queued' }),
      ],
      [makeEdge(702, 701)],
    );

    renderView(<BotTaskDagView botId={1} />);
    expect(screen.queryByTestId('bot-task-dag-graph')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('dag-expand'));

    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByText('任务依赖图')).toBeInTheDocument();
    expect(within(dialog).getByTestId('dag-node-701')).toBeInTheDocument();
    expect(within(dialog).getByTestId('dag-node-702')).toBeInTheDocument();
    expect(within(dialog).getByTestId('dag-edge-701-702')).toBeInTheDocument();
    expect(within(dialog).getByTestId('dag-zoom-in')).toBeInTheDocument();
    expect(within(dialog).getByTestId('dag-zoom-reset')).toBeInTheDocument();
    expect(within(dialog).getByTestId('bot-task-dag-scroll')).toBeInTheDocument();
    expect(within(dialog).queryByTestId('dag-expand')).not.toBeInTheDocument();

    fireEvent.click(within(dialog).getByTestId('dag-node-702'));
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '702' },
    });
  });

  it('navigates to the session when a stage-list task is clicked', () => {
    dagState.plan = makePlan([makeNode({ session_id: 88, id: 88, title: '目标任务', status: 'done' })]);
    renderView(<BotTaskDagView botId={1} />);

    fireEvent.click(screen.getByTestId('dag-node-88'));
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sessions/$sessionId',
      params: { sessionId: '88' },
    });
  });

  it('fills the card with type, updated time, progress/status hint and caps dependency chips', () => {
    const parents = [1, 2, 3, 4, 5].map((id) =>
      makeNode({ session_id: 100 + id, id: 100 + id, title: `上游 ${id}`, status: 'done' }),
    );
    const child = makeNode({
      session_id: 200,
      id: 200,
      title: '汇总任务',
      status: 'running',
      depends_on_session_ids: [101, 102, 103, 104, 105],
      depends_on: [101, 102, 103, 104, 105].map((depId) => ({
        id: depId,
        session_id: 200,
        depends_on_session_id: depId,
        on_failure: 'block',
      })),
      latest_progress: {
        id: 1,
        kind: 'agent_message',
        sender_role: 'agent',
        content: '正在汇总全部上游结果',
        created_at: '2026-12-30T00:00:00Z',
      },
      last_activity_at: '2026-12-30T08:30:00Z',
    });
    dagState.plan = makePlan([...parents, child]);

    renderView(<BotTaskDagView botId={1} />);

    const childCard = screen.getByTestId('dag-node-200');
    expect(within(childCard).getByText('Agent')).toBeInTheDocument();
    expect(within(childCard).getByTestId('dag-node-updated-200')).toHaveTextContent('更新于');
    expect(within(childCard).getByTestId('dag-node-progress-200')).toHaveTextContent(
      '正在汇总全部上游结果',
    );
    // Only the first three dependency chips render; the rest collapse into +N.
    expect(within(childCard).getByText('#101')).toBeInTheDocument();
    expect(within(childCard).getByText('#103')).toBeInTheDocument();
    expect(within(childCard).queryByText('#104')).not.toBeInTheDocument();
    expect(within(childCard).getByTestId('dag-node-deps-more-200')).toHaveTextContent('+2');
    expect(within(childCard).getByTestId('dag-node-deps-more-200')).toHaveAttribute(
      'title',
      expect.stringContaining('#104'),
    );

    const plainCard = screen.getByTestId('dag-node-101');
    expect(within(plainCard).getByText('暂无进度更新')).toBeInTheDocument();

    // In the expanded graph, cards without dependencies are compact while cards
    // with dependency chips are taller enough to fit every content row.
    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');
    const plainHeight = parseFloat(within(dialog).getByTestId('dag-node-101').style.height);
    const depsHeight = parseFloat(within(dialog).getByTestId('dag-node-200').style.height);
    expect(plainHeight).toBeLessThan(depsHeight);
    expect(plainHeight).toBeGreaterThanOrEqual(88);
    expect(depsHeight).toBeGreaterThanOrEqual(116);
  });

  it('sizes dependency + progress cards to fit all four rows without vertical clipping', () => {
    const upstream = makeNode({
      session_id: 140,
      id: 140,
      title: '上游任务',
      status: 'done',
    });
    const downstream = makeNode({
      session_id: 141,
      id: 141,
      title: '带进度的依赖任务',
      status: 'running',
      depends_on_session_ids: [140],
      depends_on: [{ id: 1, session_id: 141, depends_on_session_id: 140, on_failure: 'block' }],
      latest_progress: {
        id: 1,
        kind: 'agent_message',
        sender_role: 'agent',
        content: '正在处理一条非常非常长的进度信息，这一行应该单行省略显示而不是被卡片高度竖向裁切',
        created_at: '2026-12-30T00:00:00Z',
      },
      last_activity_at: '2026-12-30T08:30:00Z',
    });
    dagState.plan = makePlan([upstream, downstream], [makeEdge(141, 140)]);

    renderView(<BotTaskDagView botId={1} />);
    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');

    const card = within(dialog).getByTestId('dag-node-141');
    const cardHeight = parseFloat(card.style.height);
    // Four rows: title (20) + meta (24) + info (20) + deps (24) + gaps (3*4)
    // + vertical padding (2*8) = 116.
    expect(cardHeight).toBeGreaterThanOrEqual(116);
    expect(card.className).not.toContain('overflow-hidden');

    const progress = within(card).getByTestId('dag-node-progress-141');
    expect(progress).toHaveClass('truncate');
    expect(progress).toHaveClass('h-5');
    expect(within(card).getByTestId('dag-node-updated-141')).toBeInTheDocument();
    expect(within(card).getByText('#140')).toBeInTheDocument();

    const level = within(dialog).getByTestId('dag-level-1');
    expect(parseFloat(level.style.height)).toBe(cardHeight);

    // Edge starts at the upstream card's bottom and ends at the downstream
    // card's top, using the content-driven heights from the layout.
    const edge = within(dialog).getByTestId('dag-edge-140-141');
    const downstreamTop = parseFloat(level.style.top);
    expect(edge.getAttribute('d')?.trim().endsWith(String(downstreamTop))).toBe(true);

    const graphHeight = parseFloat(within(dialog).getByTestId('bot-task-dag-graph').style.height);
    // PADDING(16) + upstream 88 + V_GAP(44) + downstream 116 + PADDING(16) = 280.
    expect(graphHeight).toBeGreaterThanOrEqual(280);
  });

  it('aligns downstream nodes under their parents and keeps chains vertically aligned in the graph', () => {
    const first = makeNode({ session_id: 301, id: 301, title: '分支 A', status: 'done' });
    const second = makeNode({ session_id: 302, id: 302, title: '分支 B', status: 'done' });
    const third = makeNode({ session_id: 303, id: 303, title: '分支 C', status: 'done' });
    const fourth = makeNode({ session_id: 304, id: 304, title: '分支 D', status: 'done' });
    const join = makeNode({
      session_id: 310,
      id: 310,
      title: '合并节点',
      status: 'queued',
      depends_on_session_ids: [301, 302],
    });
    const tail = makeNode({
      session_id: 311,
      id: 311,
      title: '收尾节点',
      status: 'queued',
      depends_on_session_ids: [310],
    });
    dagState.plan = makePlan(
      [first, second, third, fourth, join, tail],
      [makeEdge(310, 301), makeEdge(310, 302), makeEdge(311, 310)],
    );

    renderView(<BotTaskDagView botId={1} />);

    // Sidebar stages follow dependency order.
    expect(screen.getByTestId('dag-level-0')).toContainElement(screen.getByTestId('dag-node-301'));
    expect(screen.getByTestId('dag-level-0')).toContainElement(screen.getByTestId('dag-node-304'));
    expect(screen.getByTestId('dag-level-1')).toContainElement(screen.getByTestId('dag-node-310'));
    expect(screen.getByTestId('dag-level-2')).toContainElement(screen.getByTestId('dag-node-311'));

    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');

    const xOf = (id: number) =>
      parseFloat(within(dialog).getByTestId(`dag-node-${id}`).style.left);
    const width = 208;
    const parentCenter = (xOf(301) + width / 2 + xOf(302) + width / 2) / 2;
    const joinCenter = xOf(310) + width / 2;
    // The join node sits under its two parents rather than centered across the
    // whole level-0 row (which includes unrelated branches C and D).
    expect(Math.abs(joinCenter - parentCenter)).toBeLessThanOrEqual(1);
    // Single-parent chain lines up vertically for a straight edge.
    expect(xOf(311)).toBe(xOf(310));
  });

  it('collapses and expands a stage from its header while keeping title and metadata visible', () => {
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 901, id: 901, title: '需求分析', status: 'done' }),
        makeNode({
          session_id: 902,
          id: 902,
          title: '接口联调',
          status: 'running',
          depends_on_session_ids: [901],
        }),
      ],
      [makeEdge(902, 901)],
    );

    renderView(<BotTaskDagView botId={1} />);

    const toggle = screen.getByTestId('dag-stage-toggle-0');
    expect(toggle.tagName).toBe('BUTTON');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(toggle).toHaveAttribute('aria-label', '折叠阶段 1');
    expect(toggle).toHaveAttribute('aria-controls');
    expect(screen.getByTestId('dag-stage-panel-0')).toBeInTheDocument();
    expect(screen.getByTestId('dag-node-901')).toBeInTheDocument();

    fireEvent.click(toggle);

    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveAttribute('aria-label', '展开阶段 1');
    // Stage header title and metadata stay visible; cards inside are hidden.
    expect(screen.getByTestId('dag-stage-title-0')).toHaveTextContent('阶段 1');
    expect(screen.getByTestId('dag-stage-meta-0')).toHaveTextContent('1 个任务');
    expect(screen.getByTestId('dag-stage-meta-0')).toHaveTextContent('无前置依赖，可立即开始');
    expect(screen.queryByTestId('dag-stage-panel-0')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-901')).not.toBeInTheDocument();
    // Other stages remain expanded.
    expect(screen.getByTestId('dag-stage-toggle-1')).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('dag-node-902')).toBeInTheDocument();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(toggle).toHaveAttribute('aria-label', '折叠阶段 1');
    expect(screen.getByTestId('dag-node-901')).toBeInTheDocument();
  });

  it('keeps collapsed stage state across data refreshes and expands new stages by default', () => {
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 911, id: 911, title: '第一阶段任务', status: 'done' }),
        makeNode({
          session_id: 912,
          id: 912,
          title: '第二阶段任务',
          status: 'running',
          depends_on_session_ids: [911],
        }),
      ],
      [makeEdge(912, 911)],
    );

    const view = renderView(<BotTaskDagView botId={1} />);
    fireEvent.click(screen.getByTestId('dag-stage-toggle-0'));
    expect(screen.getByTestId('dag-stage-toggle-0')).toHaveAttribute('aria-expanded', 'false');

    // Refresh with the same data keeps the collapsed state.
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 911, id: 911, title: '第一阶段任务', status: 'done' }),
        makeNode({
          session_id: 912,
          id: 912,
          title: '第二阶段任务',
          status: 'running',
          depends_on_session_ids: [911],
        }),
      ],
      [makeEdge(912, 911)],
    );
    view.rerender(
      <I18nextProvider i18n={i18n}>
        <BotTaskDagView botId={1} />
      </I18nextProvider>,
    );
    expect(screen.getByTestId('dag-stage-toggle-0')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('dag-node-911')).not.toBeInTheDocument();

    // A newly added stage defaults to expanded while the existing stage stays collapsed.
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 911, id: 911, title: '第一阶段任务', status: 'done' }),
        makeNode({
          session_id: 912,
          id: 912,
          title: '第二阶段任务',
          status: 'running',
          depends_on_session_ids: [911],
        }),
        makeNode({
          session_id: 913,
          id: 913,
          title: '第三阶段任务',
          status: 'queued',
          depends_on_session_ids: [912],
        }),
      ],
      [makeEdge(912, 911), makeEdge(913, 912)],
    );
    view.rerender(
      <I18nextProvider i18n={i18n}>
        <BotTaskDagView botId={1} />
      </I18nextProvider>,
    );
    expect(screen.getByTestId('dag-stage-toggle-0')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByTestId('dag-stage-toggle-1')).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('dag-stage-toggle-2')).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('dag-node-912')).toBeInTheDocument();
    expect(screen.getByTestId('dag-node-913')).toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-911')).not.toBeInTheDocument();
  });

  it('filters tasks by clicking legend buttons, switches states and toggles off while counts stay global', () => {
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 1001, id: 1001, title: '已完成任务', status: 'done' }),
        makeNode({
          session_id: 1002,
          id: 1002,
          title: '运行中任务',
          status: 'running',
          depends_on_session_ids: [1001],
        }),
        makeNode({
          session_id: 1003,
          id: 1003,
          title: '等待依赖任务',
          status: 'queued',
          blocked: true,
          blocked_reason: 'waiting_dependencies',
          depends_on_session_ids: [1002],
        }),
        makeNode({ session_id: 1004, id: 1004, title: '失败任务', status: 'failed' }),
        makeNode({ session_id: 1005, id: 1005, title: '待处理任务', status: 'queued' }),
      ],
      [makeEdge(1002, 1001), makeEdge(1003, 1002)],
    );

    renderView(<BotTaskDagView botId={1} />);

    const legend = screen.getByTestId('bot-task-dag-legend');
    const legendDone = within(legend).getByTestId('bot-task-dag-legend-done');
    const legendRunning = within(legend).getByTestId('bot-task-dag-legend-running');
    const legendBlocked = within(legend).getByTestId('bot-task-dag-legend-blocked');
    const counts = () => ({
      done: within(legend).getByTestId('bot-task-dag-legend-count-done').textContent,
      running: within(legend).getByTestId('bot-task-dag-legend-count-running').textContent,
      blocked: within(legend).getByTestId('bot-task-dag-legend-count-blocked').textContent,
      failed: within(legend).getByTestId('bot-task-dag-legend-count-failed').textContent,
      pending: within(legend).getByTestId('bot-task-dag-legend-count-pending').textContent,
    });

    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('5 个任务 · 3 个阶段');
    expect(screen.getByTestId('dag-stage-title-2')).toHaveTextContent('阶段 3');

    // Filter to done.
    fireEvent.click(legendDone);
    expect(legendDone).toHaveAttribute('aria-pressed', 'true');
    expect(legendRunning).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByTestId('dag-node-1001')).toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1002')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1003')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1004')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1005')).not.toBeInTheDocument();
    expect(screen.getByTestId('dag-stage-title-0')).toBeInTheDocument();
    expect(screen.queryByTestId('dag-stage-title-1')).not.toBeInTheDocument();
    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('已完成：1 / 5 个任务 · 1 个阶段');
    // Counts always reflect all tasks, not the filtered subset.
    expect(counts()).toEqual({ done: '1', running: '1', blocked: '1', failed: '1', pending: '1' });

    // Switch directly to running.
    fireEvent.click(legendRunning);
    expect(legendDone).toHaveAttribute('aria-pressed', 'false');
    expect(legendRunning).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('dag-node-1002')).toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1001')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1003')).not.toBeInTheDocument();
    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('运行中：1 / 5 个任务');
    expect(counts()).toEqual({ done: '1', running: '1', blocked: '1', failed: '1', pending: '1' });

    // Clicking the active status again clears the filter and restores all tasks.
    fireEvent.click(legendRunning);
    expect(legendRunning).toHaveAttribute('aria-pressed', 'false');
    for (const id of [1001, 1002, 1003, 1004, 1005]) {
      expect(screen.getByTestId(`dag-node-${id}`)).toBeInTheDocument();
    }
    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('5 个任务 · 3 个阶段');
    expect(screen.getByTestId('dag-stage-title-2')).toHaveTextContent('阶段 3');

    // Filtered layout is also used by the Graph view dialog.
    fireEvent.click(legendBlocked);
    expect(legendBlocked).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('dag-node-1003')).toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1002')).not.toBeInTheDocument();
    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('等待依赖：1 / 5 个任务');

    fireEvent.click(screen.getByTestId('dag-expand'));
    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByTestId('dag-node-1003')).toBeInTheDocument();
    expect(within(dialog).queryByTestId('dag-node-1002')).not.toBeInTheDocument();
    // The edge to the filtered-out upstream task is dropped from the graph.
    expect(within(dialog).queryAllByTestId(/^dag-edge-/)).toHaveLength(0);
  });

  it('shows a clearable empty state when the selected status has no tasks', () => {
    dagState.plan = makePlan([
      makeNode({ session_id: 1101, id: 1101, title: '已完成任务', status: 'done' }),
      makeNode({ session_id: 1102, id: 1102, title: '待处理任务', status: 'queued' }),
    ]);

    renderView(<BotTaskDagView botId={1} />);

    const legend = screen.getByTestId('bot-task-dag-legend');
    const failedButton = within(legend).getByTestId('bot-task-dag-legend-failed');
    expect(within(legend).getByTestId('bot-task-dag-legend-count-failed')).toHaveTextContent('0');

    fireEvent.click(failedButton);
    expect(failedButton).toHaveAttribute('aria-pressed', 'true');
    const empty = screen.getByTestId('bot-task-dag-filter-empty');
    expect(empty).toHaveTextContent('当前筛选条件下没有任务');
    expect(screen.queryByTestId('bot-task-dag-stages')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-node-1101')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dag-expand')).not.toBeInTheDocument();
    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('失败：0 / 2 个任务 · 0 个阶段');
    // Legend counts still reflect all tasks while the empty state is shown.
    expect(within(legend).getByTestId('bot-task-dag-legend-count-done')).toHaveTextContent('1');
    expect(within(legend).getByTestId('bot-task-dag-legend-count-pending')).toHaveTextContent('1');

    fireEvent.click(screen.getByTestId('bot-task-dag-clear-filter'));
    expect(failedButton).toHaveAttribute('aria-pressed', 'false');
    expect(screen.queryByTestId('bot-task-dag-filter-empty')).not.toBeInTheDocument();
    expect(screen.getByTestId('dag-node-1101')).toBeInTheDocument();
    expect(screen.getByTestId('dag-node-1102')).toBeInTheDocument();
    expect(screen.getByTestId('bot-task-dag-summary')).toHaveTextContent('2 个任务 · 1 个阶段');

    // Clicking the zero-count legend button again also toggles the filter off.
    fireEvent.click(failedButton);
    expect(screen.getByTestId('bot-task-dag-filter-empty')).toBeInTheDocument();
    fireEvent.click(failedButton);
    expect(screen.queryByTestId('bot-task-dag-filter-empty')).not.toBeInTheDocument();
    expect(screen.getByTestId('dag-node-1101')).toBeInTheDocument();
  });

  it('preserves collapsed stage state across status filters', () => {
    dagState.plan = makePlan(
      [
        makeNode({ session_id: 1201, id: 1201, title: '上游任务', status: 'done' }),
        makeNode({
          session_id: 1202,
          id: 1202,
          title: '下游任务',
          status: 'running',
          depends_on_session_ids: [1201],
        }),
      ],
      [makeEdge(1202, 1201)],
    );

    renderView(<BotTaskDagView botId={1} />);
    fireEvent.click(screen.getByTestId('dag-stage-toggle-0'));
    expect(screen.getByTestId('dag-stage-toggle-0')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('dag-node-1201')).not.toBeInTheDocument();

    const legend = screen.getByTestId('bot-task-dag-legend');
    fireEvent.click(within(legend).getByTestId('bot-task-dag-legend-running'));
    expect(screen.getByTestId('dag-stage-toggle-0')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('dag-node-1202')).not.toBeInTheDocument();

    fireEvent.click(within(legend).getByTestId('bot-task-dag-legend-running'));
    expect(screen.getByTestId('dag-stage-toggle-0')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('dag-node-1201')).not.toBeInTheDocument();
    // Stage 1 is still expanded, so the downstream task remains visible.
    expect(screen.getByTestId('dag-node-1202')).toBeInTheDocument();
  });
});
