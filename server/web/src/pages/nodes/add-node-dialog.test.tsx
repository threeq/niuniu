import { useState } from 'react';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { NodeInfo } from '@/types/node';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';

const mocks = vi.hoisted(() => ({
  completeAsync: vi.fn(),
  gatewayStatus: vi.fn(),
  startGateway: vi.fn(),
  stopGateway: vi.fn(),
  setGatewayWaiting: vi.fn(),
}));

vi.mock('@/lib/hooks/use-nodes', () => ({
  useCompleteNodePairing: () => ({ mutateAsync: mocks.completeAsync, isPending: false }),
}));

vi.mock('@/lib/nodes-api', () => ({
  nodesApi: {
    gatewayStatus: (...args: unknown[]) => mocks.gatewayStatus(...args),
    startGateway: (...args: unknown[]) => mocks.startGateway(...args),
    stopGateway: (...args: unknown[]) => mocks.stopGateway(...args),
    setGatewayWaiting: (...args: unknown[]) => mocks.setGatewayWaiting(...args),
  },
}));

const toastMock = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock('sonner', () => ({ toast: toastMock }));

import { AddNodeDialog } from './add-node-dialog';

function gateway(overrides: Record<string, unknown> = {}) {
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

function makeNode(overrides: Partial<NodeInfo> = {}): NodeInfo {
  return {
    id: '11',
    name: 'Ubuntu 工作站',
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
    os: 'Linux',
    arch: 'x86_64',
    version: '',
    fingerprint: '',
    capabilities: { clis: [], tools: [], gpu: false },
    bots: [],
    tasks: [],
    pairedAt: null,
    lastSeen: null,
    revokedAt: null,
    createdAt: null,
    raw: {},
    ...overrides,
  };
}

function Host({ onAdded }: { onAdded?: (node: NodeInfo | null) => void }) {
  const [open, setOpen] = useState(true);
  return (
    <I18nextProvider i18n={i18n}>
      <AddNodeDialog open={open} onOpenChange={setOpen} onAdded={onAdded} />
    </I18nextProvider>
  );
}

describe('AddNodeDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.setState({
      user: { id: 1, username: 'u1', display_name: 'User', role: 'member' },
      isAuthenticated: true,
    });
    useOrgStore.setState({ myOrgs: [] });
    mocks.gatewayStatus.mockResolvedValue(gateway());
    mocks.startGateway.mockResolvedValue(gateway());
    mocks.stopGateway.mockResolvedValue(gateway({ running: false, waiting: false }));
    mocks.setGatewayWaiting.mockResolvedValue(gateway());
    mocks.completeAsync.mockResolvedValue(makeNode());
  });

  it('starts the node gateway when it is not running and shows address, waiting state and desktop steps', async () => {
    mocks.gatewayStatus.mockResolvedValue(gateway({ running: false, port: 0, addresses: [], urls: [], waiting: false }));
    render(<Host />);
    const dialog = screen.getByTestId('add-node-dialog');

    await waitFor(() => expect(mocks.startGateway).toHaveBeenCalledWith(true));
    expect(mocks.setGatewayWaiting).not.toHaveBeenCalled();
    expect(await within(dialog).findByTestId('add-node-address-item-0')).toHaveTextContent(
      'http://192.168.1.10:47800',
    );
    expect(within(dialog).getByTestId('add-node-gateway-status')).toHaveAttribute('data-waiting', 'true');
    expect(within(dialog).getByTestId('add-node-mdns-status')).toHaveTextContent(
      '_niuniu-node-pair._tcp',
    );
    expect(within(dialog).getByText(/在另一台设备打开牛牛桌面版/)).toBeInTheDocument();
    expect(within(dialog).getByText(/另一台设备会显示 6 位配对码/)).toBeInTheDocument();
    expect(within(dialog).queryByRole('tab', { name: '附近节点' })).toBeNull();
  });

  it('enables waiting when gateway is already running, and does nothing when already waiting', async () => {
    mocks.gatewayStatus.mockResolvedValue(gateway({ waiting: false, mdns: false }));
    mocks.setGatewayWaiting.mockResolvedValue(gateway({ waiting: true, mdns: true }));
    render(<Host />);
    await waitFor(() => expect(mocks.setGatewayWaiting).toHaveBeenCalledWith(true));
    expect(mocks.startGateway).not.toHaveBeenCalled();
  });

  it('shows gateway start error with retry and recovers', async () => {
    mocks.gatewayStatus.mockRejectedValueOnce(new Error('gateway bind failed'));
    render(<Host />);
    const dialog = screen.getByTestId('add-node-dialog');
    expect(await within(dialog).findByTestId('add-node-gateway-error')).toHaveTextContent(
      '无法准备本机节点网关：gateway bind failed',
    );
    fireEvent.click(within(dialog).getByTestId('add-node-gateway-retry'));
    await waitFor(() => expect(within(dialog).queryByTestId('add-node-gateway-error')).toBeNull());
    expect(within(dialog).getByTestId('add-node-address-item-0')).toBeInTheDocument();
  });

  it('stops advertising waiting state when the dialog closes', async () => {
    render(<Host />);
    const dialog = screen.getByTestId('add-node-dialog');
    await within(dialog).findByTestId('add-node-address-item-0');
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }));
    await waitFor(() => expect(screen.queryByTestId('add-node-dialog')).toBeNull());
    expect(mocks.setGatewayWaiting).toHaveBeenCalledWith(false);
  });

  it('validates the pairing code and completes claim+confirm against the backend', async () => {
    const onAdded = vi.fn();
    mocks.completeAsync
      .mockRejectedValueOnce(new Error('invalid pairing code'))
      .mockResolvedValueOnce(makeNode({ bots: [{ id: 1, name: '已有 Bot' }] }));
    render(<Host onAdded={onAdded} />);
    const dialog = screen.getByTestId('add-node-dialog');
    fireEvent.click(within(dialog).getByTestId('add-node-tab-code'));
    expect(within(dialog).getByTestId('pairing-code-entry-hint')).toHaveTextContent(
      '在另一台设备点「作为节点加入」→ 显示 6 位配对码 → 在此输入',
    );
    fireEvent.click(within(dialog).getByTestId('add-node-complete-button'));
    expect(await within(dialog).findByText('请输入配对码或配对链接')).toBeInTheDocument();
    expect(mocks.completeAsync).not.toHaveBeenCalled();

    fireEvent.change(within(dialog).getByTestId('add-node-code-input'), {
      target: { value: '482913' },
    });
    fireEvent.click(within(dialog).getByTestId('add-node-complete-button'));
    expect(await within(dialog).findByText('配对失败：invalid pairing code')).toBeInTheDocument();

    fireEvent.click(within(dialog).getByTestId('add-node-complete-button'));
    await waitFor(() =>
      expect(mocks.completeAsync).toHaveBeenLastCalledWith({
        code: '482913',
        owner: { type: 'user', id: 1 },
      }),
    );
    await waitFor(() =>
      expect(toastMock.success).toHaveBeenCalledWith('已连接 Ubuntu 工作站，发现 1 个 Bot、0 个任务'),
    );
    expect(onAdded).toHaveBeenCalledWith(expect.objectContaining({ name: 'Ubuntu 工作站' }));
  });
});
