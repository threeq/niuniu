import React from 'react';
import { render, screen, fireEvent, within, waitFor, cleanup } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { NodeInfo } from '@/types/node';
import type { NodeGatewayStatus, NodeJoinStatus } from '@/types/node-join';
import { makeSession } from '@/test/session-fixture';
import { useAuthStore } from '@/stores/auth-store';
import { useConfigStore } from '@/stores/config-store';
import { useOrgStore } from '@/stores/org-store';

const mock = vi.hoisted(() => ({
  nodes: [] as NodeInfo[],
  bots: [] as Bot[],
  loading: false,
  error: null as Error | null,
  refetch: vi.fn(),
  removeAsync: vi.fn(),
  reassignAsync: vi.fn(),
  retryAsync: vi.fn(),
  startPairAsync: vi.fn(),
  completePairAsync: vi.fn(),
  orphanTasks: [] as import('@/types/api').Session[],
}));

const joinMock = vi.hoisted(() => ({
  status: null as import('@/types/node-join').NodeJoinStatus | null,
  loading: false,
  error: null as Error | null,
  refetch: vi.fn(),
  startAsync: vi.fn(),
  disconnectAsync: vi.fn(),
  leaveAsync: vi.fn(),
  discoverAsync: vi.fn(),
}));

const gatewayMock = vi.hoisted(() => ({
  status: vi.fn(),
  start: vi.fn(),
  stop: vi.fn(),
  waiting: vi.fn(),
}));

vi.mock('@/lib/hooks/use-nodes', () => ({
  useNodes: () => ({
    data: mock.error ? undefined : mock.nodes,
    isLoading: mock.loading,
    isError: !!mock.error,
    error: mock.error,
    refetch: mock.refetch,
  }),
  useRemoveNode: () => ({ mutateAsync: mock.removeAsync, isPending: false }),
  useReassignBotNode: () => ({ mutateAsync: mock.reassignAsync, isPending: false }),
  useRetryTaskOnNode: () => ({ mutateAsync: mock.retryAsync, isPending: false }),
  useStartNodePairing: () => ({ mutateAsync: mock.startPairAsync, isPending: false }),
  useCompleteNodePairing: () => ({ mutateAsync: mock.completePairAsync, isPending: false }),
  useStartNodeJoin: () => ({ mutateAsync: joinMock.startAsync, isPending: false }),
  useDisconnectNodeJoin: () => ({ mutateAsync: joinMock.disconnectAsync, isPending: false }),
  useLeaveNodeJoin: () => ({ mutateAsync: joinMock.leaveAsync, isPending: false }),
  useDiscoverControlPlanes: () => ({ mutateAsync: joinMock.discoverAsync, isPending: false }),
  useNodeWorkloads: () => new Map(),
  useBotNodeTasks: () => mock.orphanTasks,
}));

vi.mock('@/lib/hooks/use-node-join', () => ({
  useNodeJoinStatus: () => ({
    data: joinMock.status ?? undefined,
    isLoading: joinMock.loading,
    isError: !!joinMock.error,
    error: joinMock.error,
    refetch: joinMock.refetch,
  }),
}));

vi.mock('@/lib/nodes-api', () => ({
  nodesApi: {
    gatewayStatus: (...args: unknown[]) => gatewayMock.status(...args),
    startGateway: (...args: unknown[]) => gatewayMock.start(...args),
    stopGateway: (...args: unknown[]) => gatewayMock.stop(...args),
    setGatewayWaiting: (...args: unknown[]) => gatewayMock.waiting(...args),
  },
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBots: () => ({ data: mock.bots, isLoading: false }),
}));

const toastMock = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
}));
vi.mock('sonner', () => ({ toast: toastMock }));

import { NodesPage } from './nodes-page';

function makeNode(overrides: Partial<NodeInfo> & Pick<NodeInfo, 'id' | 'name'>): NodeInfo {
  return {
    kind: 'paired',
    status: 'online',
    online: true,
    local: false,
    removed: false,
    isDefault: false,
    ownerType: 'user',
    ownerId: 1,
    orgId: null,
    orgName: null,
    orgSlug: null,
    shared: false,
    os: 'macOS',
    arch: 'arm64',
    version: '1.0.0',
    fingerprint: 'fp-1',
    capabilities: { clis: ['Claude Code', 'Codex'], tools: [], gpu: false },
    bots: [],
    tasks: [],
    pairedAt: '2026-12-01T00:00:00Z',
    lastSeen: '2026-12-20T00:00:00Z',
    revokedAt: null,
    createdAt: '2026-11-01T00:00:00Z',
    raw: {},
    ...overrides,
  };
}

const localNode = makeNode({
  id: 'local',
  name: '本机',
  kind: 'local',
  local: true,
  isDefault: true,
  os: 'macOS',
  arch: 'arm64',
  capabilities: { clis: ['Claude Code', 'Codex', 'Qwen'], tools: [], gpu: false },
  bots: [
    { id: 1, name: '牛牛开发 Bot', status: 'active' },
    { id: 2, name: '日常助理', status: 'idle' },
  ],
  tasks: [
    { id: 245, title: '检查服务器磁盘占用并生成报告', status: 'running', bot_name: '牛牛开发 Bot' },
    { id: 250, title: '整理本周会议纪要', status: 'done', bot_name: '日常助理' },
  ],
  lastSeen: '2026-12-20T00:00:00Z',
});

const macMini = makeNode({
  id: 'mac-mini',
  name: 'Mac mini 工作室',
  os: 'macOS',
  arch: 'arm64',
  capabilities: { clis: ['Claude Code', 'Codex'], tools: [], gpu: false },
  bots: [{ id: 3, name: '设计助手', status: 'idle' }],
  tasks: [
    { id: 241, title: '整理本周设计交付物', status: 'done', bot_id: 3, bot_name: '设计助手' },
    { id: 242, title: '更新设计规范', status: 'running', bot_id: 3, bot_name: '设计助手' },
  ],
});

const linuxGpu = makeNode({
  id: 'linux-gpu',
  name: 'Linux GPU 服务器',
  os: 'Ubuntu',
  arch: 'x86_64',
  capabilities: { clis: ['Claude Code', 'Codex'], tools: [], gpu: true },
  bots: [],
  tasks: [
    { id: 246, title: '模型评测数据清洗', status: 'running', bot_id: 1, bot_name: '牛牛开发 Bot' },
  ],
});

const winDesktop = makeNode({
  id: 'win-desktop',
  name: 'Windows 台式机',
  status: 'offline',
  online: false,
  os: 'Windows',
  arch: 'x86_64',
  capabilities: { clis: ['Codex'], tools: [], gpu: false },
  bots: [{ id: 4, name: 'Windows 构建助手', status: 'offline' }],
  tasks: [
    { id: 247, title: '构建 Windows 安装包', status: 'running', bot_id: 1, bot_name: '牛牛开发 Bot' },
  ],
  lastSeen: '2026-12-19T22:00:00Z',
});

function renderPage(ui?: React.ReactElement) {
  return render(
    <I18nextProvider i18n={i18n}>{ui ?? <NodesPage />}</I18nextProvider>,
  );
}

function makeJoinStatus(overrides: Partial<NodeJoinStatus> = {}): NodeJoinStatus {
  return {
    state: 'idle',
    serverUrl: '',
    nodeId: 0,
    name: '',
    fingerprint: '',
    paired: false,
    connected: false,
    pairingCode: '',
    pairingUrl: '',
    pairingExpiresAt: null,
    pairedAt: null,
    lastError: '',
    updatedAt: '',
    ...overrides,
  };
}

function makeGatewayStatus(overrides: Partial<NodeGatewayStatus> = {}): NodeGatewayStatus {
  return {
    running: true,
    port: 47800,
    addresses: ['192.168.1.10'],
    urls: ['http://192.168.1.10:47800'],
    waiting: true,
    mdns: true,
    serviceName: '_niuniu-node-pair._tcp',
    lastError: '',
    updatedAt: '',
    ...overrides,
  };
}

describe('NodesPage', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mock.nodes = [localNode, macMini, linuxGpu, winDesktop];
    mock.bots = [];
    mock.loading = false;
    mock.error = null;
    mock.refetch.mockResolvedValue({ data: mock.nodes });
    mock.removeAsync.mockResolvedValue(undefined);
    mock.reassignAsync.mockResolvedValue({});
    mock.retryAsync.mockResolvedValue({});
    mock.orphanTasks = [];
    joinMock.status = makeJoinStatus();
    joinMock.loading = false;
    joinMock.error = null;
    joinMock.refetch.mockResolvedValue({});
    joinMock.startAsync.mockResolvedValue(
      makeJoinStatus({
        state: 'pairing',
        paired: false,
        serverUrl: 'http://192.168.1.20:47800',
        name: 'Studio Mac',
        pairingCode: '482913',
        pairingExpiresAt: new Date(Date.now() + 600_000).toISOString(),
      }),
    );
    joinMock.disconnectAsync.mockResolvedValue(makeJoinStatus());
    joinMock.leaveAsync.mockResolvedValue(makeJoinStatus());
    joinMock.discoverAsync.mockResolvedValue({ controlPlanes: [], error: '' });
    gatewayMock.status.mockResolvedValue(makeGatewayStatus());
    gatewayMock.start.mockResolvedValue(makeGatewayStatus());
    gatewayMock.waiting.mockResolvedValue(makeGatewayStatus());
    gatewayMock.stop.mockResolvedValue(makeGatewayStatus({ running: false, waiting: false }));
    useAuthStore.setState({
      user: { id: 1, username: 'u1', display_name: 'User', role: 'member' },
      isAuthenticated: true,
    });
    useOrgStore.setState({ myOrgs: [] });
    useConfigStore.setState({ authEnabled: false, personalMode: true, loaded: true });
  });

  it('renders summary, personal node cards, capabilities, offline state and running workloads', () => {
    renderPage();
    expect(screen.getByRole('heading', { name: '节点' })).toBeInTheDocument();
    expect(screen.getByTestId('nodes-mode-pill')).toHaveTextContent('个人版');
    expect(screen.getByTestId('nodes-summary-online')).toHaveTextContent('3 个节点在线');
    expect(screen.getByTestId('nodes-summary-offline')).toHaveTextContent('1 个离线');
    expect(screen.getByTestId('nodes-summary-total')).toHaveTextContent('4 个节点');
    expect(screen.getByTestId('nodes-summary-remote')).toHaveTextContent('2 个 Bot 运行在配对节点');
    expect(screen.getByTestId('nodes-summary-running')).toHaveTextContent(
      '1 个 Bot 运行中 · 3 个任务运行中',
    );

    const localCard = screen.getByTestId('node-card-local');
    expect(within(localCard).getByTestId('node-badge-local-local')).toHaveTextContent('本机');
    expect(within(localCard).getByTestId('node-badge-default-local')).toHaveTextContent(
      '默认运行位置',
    );
    expect(within(localCard).getByText('2 个 Bot')).toBeInTheDocument();
    expect(within(localCard).getByText('2 个任务')).toBeInTheDocument();

    const macCard = screen.getByTestId('node-card-mac-mini');
    expect(within(macCard).getByTestId('node-badge-paired-mac-mini')).toHaveTextContent('配对节点');
    expect(within(macCard).getByText('macOS · arm64')).toBeInTheDocument();
    expect(within(macCard).getByText('Claude Code · Codex')).toBeInTheDocument();

    const linuxCard = screen.getByTestId('node-card-linux-gpu');
    expect(within(linuxCard).getByText('GPU')).toBeInTheDocument();
    expect(within(linuxCard).getByText('0 个 Bot')).toBeInTheDocument();

    const winCard = screen.getByTestId('node-card-win-desktop');
    expect(within(winCard).getByTestId('node-badge-offline-win-desktop')).toHaveTextContent('离线');
    expect(within(winCard).getByText(/上次在线/)).toBeInTheDocument();
    expect(winCard).toHaveAttribute('data-status', 'offline');

    expect(screen.getByTestId('node-running-panel')).toBeInTheDocument();
    expect(screen.getByTestId('nodes-tip')).toHaveTextContent('默认很简单');
    expect(within(screen.getByTestId('node-list')).queryByText('节点页只')).toBeNull();
    expect(screen.queryByRole('button', { name: /新建 Bot/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /新建任务/ })).toBeNull();
  });

  it('opens node detail with bots/tasks and security info; local node cannot be removed', () => {
    renderPage();
    fireEvent.click(screen.getByTestId('node-more-local'));
    const sheet = screen.getByTestId('node-detail-sheet');
    expect(within(sheet).getByRole('heading', { name: '本机' })).toBeInTheDocument();
    expect(within(sheet).getByTestId('node-detail-basic')).toBeInTheDocument();
    expect(within(sheet).getByText('Claude Code · Codex · Qwen')).toBeInTheDocument();
    expect(within(sheet).getByText('牛牛开发 Bot')).toBeInTheDocument();
    expect(within(sheet).getByText('检查服务器磁盘占用并生成报告')).toBeInTheDocument();
    expect(within(sheet).getByText('设备指纹与安全信息')).toBeInTheDocument();
    expect(within(sheet).queryByTestId('node-remove-button')).not.toBeInTheDocument();

    fireEvent.click(within(sheet).getByText('设备指纹与安全信息'));
    expect(within(sheet).getByText('fp-1')).toBeInTheDocument();
  });

  it('shows offline notice in detail and removes node with impact confirm, then surfaces orphan work', async () => {
    mock.removeAsync.mockImplementation(async () => {
      mock.nodes = mock.nodes.filter((node) => node.id !== 'win-desktop');
    });
    renderPage();
    fireEvent.click(screen.getByTestId('node-card-win-desktop').querySelector('button')!);
    const sheet = screen.getByTestId('node-detail-sheet');
    expect(within(sheet).getByText(/节点当前离线/)).toBeInTheDocument();
    expect(within(sheet).getByText(/节点离线 · 等待重连/)).toBeInTheDocument();
    fireEvent.click(within(sheet).getByTestId('node-remove-button'));

    const dialog = await screen.findByTestId('remove-node-dialog');
    expect(within(dialog).getByText(/将移除「Windows 台式机」/)).toBeInTheDocument();
    expect(within(dialog).getByText(/1 个 Bot 将显示「节点已移除」/)).toBeInTheDocument();
    expect(within(dialog).getByText(/1 个任务将保留历史并标记中断/)).toBeInTheDocument();
    expect(within(dialog).getByText('不会自动迁移到其他节点')).toBeInTheDocument();
    expect(within(dialog).getByText('本地工作区文件不会被删除')).toBeInTheDocument();

    fireEvent.click(within(dialog).getByTestId('remove-node-confirm'));
    await waitFor(() =>
      expect(mock.removeAsync).toHaveBeenCalledWith({
        nodeId: 'win-desktop',
        owner: { type: 'user', id: 1 },
      }),
    );
    await waitFor(() => expect(screen.queryByTestId('node-card-win-desktop')).toBeNull());
    expect(toastMock.success).toHaveBeenCalledWith(
      '已移除节点「Windows 台式机」，其 Bot/任务已标记为节点已移除',
    );

    const orphan = await screen.findByTestId('node-orphan-panel');
    expect(within(orphan).getByText('节点已移除，以下内容需要处理')).toBeInTheDocument();
    expect(within(orphan).getByText('Windows 构建助手')).toBeInTheDocument();
    expect(within(orphan).getByText(/原运行节点：Windows 台式机/)).toBeInTheDocument();
    expect(within(orphan).getByText('构建 Windows 安装包')).toBeInTheDocument();
    expect(within(orphan).getByText(/已中断/)).toBeInTheDocument();
  });

  it('reassigns an orphaned bot to a new node and retries an orphaned task', async () => {
    const removedNode = makeNode({
      id: 'gone',
      name: '已移除节点',
      status: 'removed',
      online: false,
      removed: true,
      revokedAt: '2026-12-20T01:00:00Z',
      bots: [{ id: 9, name: '离线 Bot', status: 'offline' }],
      tasks: [{ id: 90, title: '中断的任务', status: 'failed', bot_id: 9, bot_name: '离线 Bot' }],
    });
    mock.nodes = [localNode, macMini, removedNode];
    renderPage();
    expect(screen.queryByTestId('node-card-gone')).toBeNull();
    const orphan = screen.getByTestId('node-orphan-panel');
    const reassignBtn = within(orphan).getByTestId('orphan-reassign-node:gone:bot:9:0');
    fireEvent.click(reassignBtn);
    const dialog = await screen.findByTestId('reassign-node-dialog');
    expect(within(dialog).getByText(/为「离线 Bot」指定新的运行节点/)).toBeInTheDocument();
    const select = within(dialog).getByTestId('reassign-node-select');
    fireEvent.change(select, { target: { value: 'mac-mini' } });
    fireEvent.click(within(dialog).getByTestId('reassign-node-confirm'));
    await waitFor(() =>
      expect(mock.reassignAsync).toHaveBeenCalledWith({ botId: 9, nodeId: 'mac-mini' }),
    );
    await waitFor(() =>
      expect(within(orphan).queryByText('离线 Bot')).not.toBeInTheDocument(),
    );

    const retryBtn = within(orphan).getByTestId('orphan-retry-node:gone:task:90:0');
    fireEvent.click(retryBtn);
    await waitFor(() =>
      expect(mock.retryAsync).toHaveBeenCalledWith({ task: { id: 90, bot_id: 9 } }),
    );
    await waitFor(() =>
      expect(within(orphan).queryByText('中断的任务')).not.toBeInTheDocument(),
    );
    expect(screen.queryByTestId('node-orphan-panel')).toBeNull();
  });

  it('shows team organization worker pool nodes with org badge, capabilities, workloads and removed state', () => {
    useConfigStore.setState({ authEnabled: true, personalMode: false, loaded: true });
    useOrgStore.setState({
      myOrgs: [
        {
          id: 10,
          slug: 'acme',
          name: 'Acme',
          description: '',
          created_at: '',
          updated_at: '',
          role: 'member',
        },
      ],
    });
    const orgWorkerA = makeNode({
      id: 'org-worker-a',
      name: 'Org Worker A',
      kind: 'team',
      ownerType: 'org',
      ownerId: 10,
      orgId: 10,
      orgName: null,
      shared: true,
      os: 'Linux',
      arch: 'x86_64',
      capabilities: { clis: ['Codex'], tools: [], gpu: true },
      bots: [{ id: 11, name: '组织构建 Bot', status: 'active' }],
      tasks: [{ id: 111, title: '组织任务', status: 'running', bot_id: 11, bot_name: '组织构建 Bot' }],
    });
    const orgWorkerB = makeNode({
      id: 'org-worker-b',
      name: 'Org Worker B',
      kind: 'team',
      status: 'offline',
      online: false,
      ownerType: 'org',
      ownerId: 10,
      orgId: 10,
      orgName: 'Acme',
      shared: true,
      os: 'Windows',
      arch: 'x86_64',
      capabilities: { clis: ['Claude Code'], tools: [], gpu: false },
      bots: [],
      tasks: [],
    });
    const orgWorkerRemoved = makeNode({
      id: 'org-worker-removed',
      name: 'Org Worker Removed',
      kind: 'team',
      status: 'removed',
      online: false,
      removed: true,
      ownerType: 'org',
      ownerId: 10,
      orgId: 10,
      orgName: 'Acme',
      shared: true,
      revokedAt: '2026-12-20T02:00:00Z',
      bots: [{ id: 12, name: '待处理组织 Bot', status: 'offline' }],
      tasks: [
        { id: 112, title: '待处理组织任务', status: 'failed', bot_id: 12, bot_name: '待处理组织 Bot' },
      ],
    });
    mock.nodes = [localNode, orgWorkerA, orgWorkerB, orgWorkerRemoved];
    renderPage();

    expect(screen.getByTestId('nodes-mode-pill')).toHaveTextContent('团队版');
    expect(screen.getByTestId('nodes-description')).toHaveTextContent('组织内共享节点协议');
    expect(screen.getByTestId('nodes-summary-team')).toHaveTextContent('组织共享节点协议');
    expect(screen.getByTestId('nodes-summary-team')).toHaveTextContent('2 个组织节点');
    expect(screen.getByTestId('nodes-summary-remote')).toHaveTextContent(
      '1 个 Bot 运行在远程节点',
    );

    const workerA = screen.getByTestId('node-card-org-worker-a');
    expect(within(workerA).getByTestId('node-badge-org-org-worker-a')).toHaveTextContent('组织节点');
    expect(within(workerA).getByText('组织：Acme')).toBeInTheDocument();
    expect(within(workerA).getByText('GPU')).toBeInTheDocument();
    expect(within(workerA).getByText('Codex')).toBeInTheDocument();
    expect(within(workerA).getByText('1 个 Bot')).toBeInTheDocument();
    expect(within(workerA).getByText('1 个任务')).toBeInTheDocument();

    const workerB = screen.getByTestId('node-card-org-worker-b');
    expect(within(workerB).getByTestId('node-badge-offline-org-worker-b')).toHaveTextContent(
      '离线',
    );
    expect(screen.queryByTestId('node-card-org-worker-removed')).toBeNull();

    const orphan = screen.getByTestId('node-orphan-panel');
    expect(within(orphan).getByText('待处理组织 Bot')).toBeInTheDocument();
    expect(within(orphan).getByText('待处理组织任务')).toBeInTheDocument();
    expect(screen.getByTestId('nodes-tip')).toHaveTextContent('团队与个人共用同一节点协议');

    fireEvent.click(screen.getByTestId('add-node-button'));
    expect(screen.getByTestId('add-node-owner')).toBeInTheDocument();
    expect(screen.getByRole('option', { name: '组织：Acme' })).toBeInTheDocument();
  });

  it('shows load error with retry action', () => {
    mock.nodes = [];
    mock.error = new Error('boom');
    renderPage();
    expect(screen.getByTestId('nodes-load-error')).toHaveTextContent('加载节点失败');
    fireEvent.click(within(screen.getByTestId('nodes-load-error')).getByRole('button', { name: '重试' }));
    expect(mock.refetch).toHaveBeenCalled();
  });

  it('shows this computer address and waiting state, then completes pairing via pairing code', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });
    mock.nodes = [localNode];
    mock.completePairAsync.mockResolvedValue(
      makeNode({
        id: 'linux-ws',
        name: 'Ubuntu 工作站',
        bots: [{ id: 5, name: '模型评测助手', status: 'idle' }],
        tasks: [{ id: 303, title: '跑评测集 v2', status: 'running', bot_id: 5 }],
      }),
    );

    renderPage();
    fireEvent.click(screen.getByTestId('add-node-button'));
    const dialog = await screen.findByTestId('add-node-dialog');
    expect(within(dialog).getByRole('tab', { name: '本机地址' })).toBeInTheDocument();
    expect(within(dialog).queryByRole('tab', { name: '附近节点' })).toBeNull();
    expect(within(dialog).queryByText('未发现附近的设备')).toBeNull();

    await waitFor(() => expect(gatewayMock.status).toHaveBeenCalled());
    const addressItem = await within(dialog).findByTestId('add-node-address-item-0');
    expect(within(addressItem).getByText('http://192.168.1.10:47800')).toBeInTheDocument();
    expect(within(dialog).getByTestId('add-node-gateway-status')).toHaveTextContent(
      '正在等待其他设备加入',
    );
    expect(within(dialog).getByTestId('add-node-mdns-status')).toHaveTextContent(
      '_niuniu-node-pair._tcp',
    );
    expect(within(dialog).getByText(/在另一台设备打开牛牛桌面版/)).toBeInTheDocument();

    fireEvent.click(within(dialog).getByTestId('add-node-address-copy-0'));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith('http://192.168.1.10:47800'),
    );
    await waitFor(() => expect(within(dialog).getByTestId('add-node-address-copy-0')).toHaveTextContent('已复制'));

    fireEvent.click(within(dialog).getByTestId('add-node-tab-code'));
    expect(within(dialog).getByTestId('pairing-code-entry-hint')).toHaveTextContent(
      '在另一台设备点「作为节点加入」→ 显示 6 位配对码 → 在此输入',
    );
    expect(within(dialog).getByText(/配对码显示在另一台设备上/)).toBeInTheDocument();
    expect(within(dialog).getByText(/仅可使用一次/)).toBeInTheDocument();
    expect(within(dialog).getByText(/在另一台设备打开牛牛桌面版/)).toBeInTheDocument();
    fireEvent.change(within(dialog).getByTestId('add-node-code-input'), {
      target: { value: '482 913' },
    });
    fireEvent.click(within(dialog).getByTestId('add-node-complete-button'));
    await waitFor(() =>
      expect(mock.completePairAsync).toHaveBeenCalledWith({
        code: '482 913',
        owner: { type: 'user', id: 1 },
      }),
    );
    await waitFor(() =>
      expect(toastMock.success).toHaveBeenCalledWith(
        '已连接 Ubuntu 工作站，发现 1 个 Bot、1 个任务',
      ),
    );
    await waitFor(() => expect(mock.refetch).toHaveBeenCalled());
    await waitFor(() => expect(gatewayMock.waiting).toHaveBeenCalledWith(false));
  });

  it('validates empty pairing code and surfaces claim/confirm errors', async () => {
    mock.nodes = [localNode];
    mock.completePairAsync
      .mockRejectedValueOnce(new Error('invalid pairing code'))
      .mockResolvedValueOnce(
        makeNode({
          id: 'paired-node',
          name: '配对节点',
          status: 'pending',
          online: false,
          bots: [{ id: 1, name: '已有 Bot' }],
          tasks: [],
        }),
      );
    renderPage();
    fireEvent.click(screen.getByTestId('add-node-button'));
    const dialog = await screen.findByTestId('add-node-dialog');
    fireEvent.click(within(dialog).getByTestId('add-node-tab-code'));
    fireEvent.click(within(dialog).getByTestId('add-node-complete-button'));
    expect(await within(dialog).findByText('请输入配对码或配对链接')).toBeInTheDocument();
    expect(mock.completePairAsync).not.toHaveBeenCalled();

    fireEvent.change(within(dialog).getByTestId('add-node-code-input'), {
      target: { value: 'niuniu://node-pair?code=111222' },
    });
    fireEvent.click(within(dialog).getByTestId('add-node-complete-button'));
    expect(await within(dialog).findByText('配对失败：invalid pairing code')).toBeInTheDocument();
    fireEvent.click(within(dialog).getByTestId('add-node-complete-button'));
    await waitFor(() =>
      expect(toastMock.success).toHaveBeenCalledWith('已连接 配对节点，发现 1 个 Bot、0 个任务'),
    );
  });

  it('detects removed-node bots and interrupted tasks from bot/session node metadata', async () => {
    useConfigStore.setState({ authEnabled: true, personalMode: false, loaded: true });
    mock.nodes = [localNode];
    mock.bots = [
      {
        id: 70,
        owner_type: 'user',
        owner_id: 1,
        name: '失联 Bot',
        description: '',
        avatar: '',
        default_project_id: null,
        main_session_id: 700,
        status: 'active',
        settings: {},
        node_id: 88,
        node: { id: 88, name: '旧节点', status: 'removed', online: false, removed: true },
        created_at: '',
        updated_at: '',
      } as Bot,
    ];
    mock.orphanTasks = [
      makeSession({
        id: '702',
        session_id: 702,
        bot_id: 70,
        kind: 'agent',
        title: '失联任务',
        status: 'failed',
        metadata: {
          execution_node: {
            node_id: 88,
            node_name: '旧节点',
            state: 'node_removed',
            wait_reason: 'node_removed',
          },
        },
      }),
    ];
    renderPage();
    const orphan = await screen.findByTestId('node-orphan-panel');
    expect(within(orphan).getByText('失联 Bot')).toBeInTheDocument();
    expect(within(orphan).getByText(/原运行节点：旧节点/)).toBeInTheDocument();
    expect(within(orphan).getByText('失联任务')).toBeInTheDocument();
    expect(within(orphan).getByText(/旧节点 · 失联 Bot · 已中断/)).toBeInTheDocument();
    expect(within(orphan).getByTestId('orphan-retry-bot:70:task:702')).toBeInTheDocument();
  });

  it('opens node detail when initialNodeId is provided', () => {
    renderPage(<NodesPage initialNodeId="mac-mini" />);
    const sheet = screen.getByTestId('node-detail-sheet');
    expect(within(sheet).getByText('Mac mini 工作室')).toBeInTheDocument();
  });

  it('hides the local join card in idle and loading states and keeps only the header entry', () => {
    renderPage();
    expect(screen.queryByTestId('node-join-card')).not.toBeInTheDocument();
    expect(screen.queryByTestId('node-join-start-button')).not.toBeInTheDocument();
    expect(screen.getAllByTestId('join-as-node-button')).toHaveLength(1);
    expect(screen.queryByText('本机作为节点加入')).not.toBeInTheDocument();
    expect(screen.queryByText(/本地控制面仍独立可用/)).not.toBeInTheDocument();

    cleanup();
    joinMock.status = null;
    joinMock.loading = true;
    renderPage();
    expect(screen.queryByTestId('node-join-card')).not.toBeInTheDocument();
    expect(screen.getAllByTestId('join-as-node-button')).toHaveLength(1);
    expect(screen.queryByText(/正在读取本机加入状态/)).not.toBeInTheDocument();

    cleanup();
    joinMock.loading = false;
    joinMock.status = makeJoinStatus({
      state: 'disconnected',
      paired: false,
      serverUrl: 'http://192.168.1.20:47800',
    });
    renderPage();
    expect(screen.queryByTestId('node-join-card')).not.toBeInTheDocument();
    expect(screen.getAllByTestId('join-as-node-button')).toHaveLength(1);
  });

  it('shows local join-as-node card states and does not mix joined state into paired node list', () => {
    joinMock.status = makeJoinStatus({
      state: 'online',
      paired: true,
      connected: true,
      serverUrl: 'http://192.168.1.20:47800',
      name: '我的 MacBook',
      nodeId: 12,
    });
    renderPage();
    const card = screen.getByTestId('node-join-card');
    expect(within(card).getByTestId('node-join-status-badge')).toHaveTextContent('已连接');
    expect(within(card).getByTestId('node-join-status-badge')).toHaveAttribute('data-state', 'connected');
    expect(within(card).getByTestId('node-join-server')).toHaveTextContent('http://192.168.1.20:47800');
    expect(within(card).getByTestId('node-join-local-note')).toHaveTextContent('本地控制面仍独立可用');
    expect(within(card).getByTestId('node-join-separate-note')).toHaveTextContent('相互独立');
    expect(within(card).getByTestId('node-join-disconnect-button')).toBeInTheDocument();
    expect(within(card).getByTestId('node-join-leave-button')).toBeInTheDocument();
    expect(within(card).queryByTestId('node-join-start-button')).not.toBeInTheDocument();
    expect(screen.getAllByTestId('join-as-node-button')).toHaveLength(1);
    expect(screen.getByTestId('nodes-summary-total')).toHaveTextContent('4 个节点');
    expect(screen.getByTestId('node-card-local')).toBeInTheDocument();
  });

  it('opens the join-as-node wizard from the header, lists discovered devices and starts pairing with the selected url', async () => {
    joinMock.discoverAsync.mockResolvedValue({
      controlPlanes: [
        {
          name: '工作室主机',
          host: 'studio.local',
          address: '192.168.1.20',
          port: 47800,
          url: 'http://192.168.1.20:47800',
          version: '1.2.0',
          hostname: 'studio',
          waiting: true,
        },
      ],
      error: '',
    });
    renderPage();
    expect(screen.queryByTestId('node-join-card')).not.toBeInTheDocument();
    expect(screen.getAllByTestId('join-as-node-button')).toHaveLength(1);
    fireEvent.click(screen.getByTestId('join-as-node-button'));
    const dialog = await screen.findByTestId('join-as-node-dialog');
    await waitFor(() => expect(joinMock.discoverAsync).toHaveBeenCalled());
    const item = await within(dialog).findByTestId('join-discover-item-0');
    expect(within(item).getByText('工作室主机')).toBeInTheDocument();
    expect(within(item).getByText(/http:\/\/192.168.1.20:47800/)).toBeInTheDocument();
    expect(within(item).getByText('等待加入')).toBeInTheDocument();
    fireEvent.click(within(item).getByTestId('join-discover-select-0'));
    fireEvent.click(within(dialog).getByTestId('join-start-button'));
    await waitFor(() =>
      expect(joinMock.startAsync).toHaveBeenCalledWith({
        server_url: 'http://192.168.1.20:47800',
      }),
    );
  });

  it('shows waiting status with pairing code and confirms before disconnecting or leaving', async () => {
    joinMock.status = makeJoinStatus({
      state: 'pairing',
      paired: false,
      serverUrl: 'http://192.168.1.20:47800',
      name: 'Studio Mac',
      pairingCode: '482913',
      pairingExpiresAt: new Date(Date.now() + 120_000).toISOString(),
    });
    renderPage();
    const card = screen.getByTestId('node-join-card');
    expect(within(card).getByTestId('node-join-status-badge')).toHaveTextContent('等待确认');
    expect(within(card).getByTestId('node-join-card-code')).toHaveTextContent('482 913');

    fireEvent.click(within(card).getByTestId('node-join-disconnect-button'));
    const confirm = await screen.findByTestId('node-join-confirm-dialog');
    expect(within(confirm).getByText('断开节点连接？')).toBeInTheDocument();
    fireEvent.click(within(confirm).getByTestId('node-join-disconnect-confirm'));
    await waitFor(() => expect(joinMock.disconnectAsync).toHaveBeenCalled());
    expect(toastMock.success).toHaveBeenCalledWith('已断开节点连接');

    fireEvent.click(within(card).getByTestId('node-join-leave-button'));
    const leaveConfirm = await screen.findByTestId('node-join-confirm-dialog');
    expect(within(leaveConfirm).getByText('退出加入并清除配对？')).toBeInTheDocument();
    fireEvent.click(within(leaveConfirm).getByTestId('node-join-leave-confirm'));
    await waitFor(() => expect(joinMock.leaveAsync).toHaveBeenCalled());
    expect(toastMock.success).toHaveBeenCalledWith('已退出节点加入并清除配对');
  });

  it('switches join status card between reconnecting, disconnected and error states with retry actions', async () => {
    joinMock.status = makeJoinStatus({
      state: 'reconnecting',
      paired: true,
      connected: false,
      serverUrl: 'http://192.168.1.20:47800',
      name: 'Studio Mac',
      lastError: 'connection reset',
    });
    const view = renderPage();
    expect(screen.getByTestId('node-join-status-badge')).toHaveTextContent('离线重连中');

    joinMock.status = makeJoinStatus({
      state: 'disconnected',
      paired: true,
      connected: false,
      serverUrl: 'http://192.168.1.20:47800',
      name: 'Studio Mac',
    });
    view.rerender(
      <I18nextProvider i18n={i18n}>
        <NodesPage />
      </I18nextProvider>,
    );
    expect(screen.getByTestId('node-join-status-badge')).toHaveTextContent('已断开');
    fireEvent.click(screen.getByTestId('node-join-reconnect-button'));
    await waitFor(() =>
      expect(joinMock.startAsync).toHaveBeenCalledWith({
        server_url: 'http://192.168.1.20:47800',
      }),
    );
    expect(toastMock.success).toHaveBeenCalledWith('已重新连接');

    joinMock.startAsync.mockClear();
    joinMock.status = makeJoinStatus({
      state: 'error',
      paired: true,
      connected: false,
      serverUrl: 'http://192.168.1.20:47800',
      lastError: 'dial tcp: connection refused',
    });
    view.rerender(
      <I18nextProvider i18n={i18n}>
        <NodesPage />
      </I18nextProvider>,
    );
    expect(screen.getByTestId('node-join-status-badge')).toHaveTextContent('出错');
    expect(screen.getByTestId('node-join-status-desc')).toHaveTextContent('dial tcp: connection refused');
    fireEvent.click(screen.getByTestId('node-join-status-retry'));
    await waitFor(() =>
      expect(joinMock.startAsync).toHaveBeenCalledWith({
        server_url: 'http://192.168.1.20:47800',
      }),
    );
  });

  it('opens the join wizard from an unpaired error retry action', async () => {
    joinMock.status = makeJoinStatus({
      state: 'error',
      paired: false,
      connected: false,
      lastError: 'pairing failed',
    });
    renderPage();
    const card = screen.getByTestId('node-join-card');
    expect(within(card).getByTestId('node-join-status-badge')).toHaveTextContent('出错');
    expect(within(card).getByTestId('node-join-status-desc')).toHaveTextContent('pairing failed');
    fireEvent.click(within(card).getByTestId('node-join-status-retry'));
    expect(await screen.findByTestId('join-as-node-dialog')).toBeInTheDocument();
    expect(joinMock.startAsync).not.toHaveBeenCalled();
    expect(joinMock.refetch).not.toHaveBeenCalled();
  });

  it('shows an issue error state and retries status when join status query fails', async () => {
    joinMock.status = null;
    joinMock.error = new Error('node join unavailable');
    renderPage();
    expect(screen.getByTestId('node-join-status-badge')).toHaveTextContent('出错');
    expect(screen.getByTestId('node-join-status-desc')).toHaveTextContent('node join unavailable');
    fireEvent.click(screen.getByTestId('node-join-status-retry'));
    expect(joinMock.refetch).toHaveBeenCalled();
  });
});
