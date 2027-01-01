import { useState } from 'react';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { ApiError } from '@/lib/api';
import type {
  NodeJoinControlPlane,
  NodeJoinDiscoveryResult,
  NodeJoinStatus,
} from '@/types/node-join';

import { JoinAsNodeDialog } from './join-as-node-dialog';

function makeStatus(overrides: Partial<NodeJoinStatus> = {}): NodeJoinStatus {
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

const studioPlane: NodeJoinControlPlane = {
  name: '工作室主机',
  host: 'studio.local',
  address: '192.168.1.20',
  port: 47800,
  url: 'http://192.168.1.20:47800',
  version: '1.2.0',
  hostname: 'studio',
  waiting: true,
};

const idlePlane: NodeJoinControlPlane = {
  name: '旧电脑',
  host: 'old.local',
  address: '192.168.1.30',
  port: 47800,
  url: 'http://192.168.1.30:47800',
  version: '1.0.0',
  hostname: 'old',
  waiting: false,
};

function Harness({
  initial,
  forced,
  onStart,
  onCancel,
  onDiscover,
}: {
  initial: NodeJoinStatus;
  forced?: NodeJoinStatus;
  onStart: (input: { server_url?: string; name?: string }) => Promise<NodeJoinStatus>;
  onCancel: () => Promise<NodeJoinStatus>;
  onDiscover: () => Promise<NodeJoinDiscoveryResult>;
}) {
  const [status, setStatus] = useState<NodeJoinStatus>(initial);
  return (
    <>
      {forced && (
        <button
          type="button"
          data-testid="harness-force-status"
          onClick={() => setStatus(forced)}
        />
      )}
      <I18nextProvider i18n={i18n}>
        <JoinAsNodeDialog
          open
          onOpenChange={() => undefined}
          status={status}
          onStart={async (input) => {
            const next = await onStart(input);
            setStatus(next);
            return next;
          }}
          onCancel={async () => {
            const next = await onCancel();
            setStatus(next);
            return next;
          }}
          onDiscover={onDiscover}
        />
      </I18nextProvider>
    </>
  );
}

const emptyDiscovery = { controlPlanes: [], error: '' };

describe('JoinAsNodeDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('lists discovered devices, starts pairing with the selected device, shows code and auto-switches to connected', async () => {
    const onDiscover = vi.fn().mockResolvedValue({
      controlPlanes: [studioPlane, idlePlane],
      error: '',
    });
    const pairingStatus = makeStatus({
      state: 'pairing',
      paired: false,
      serverUrl: studioPlane.url,
      name: 'My MacBook',
      pairingCode: '482913',
      pairingExpiresAt: new Date(Date.now() + 125_000).toISOString(),
    });
    const onlineStatus = makeStatus({
      state: 'online',
      paired: true,
      connected: true,
      serverUrl: studioPlane.url,
      name: 'My MacBook',
      nodeId: 21,
      pairedAt: '2027-01-02T00:00:00Z',
    });
    const onStart = vi.fn().mockResolvedValue(pairingStatus);
    const onCancel = vi.fn().mockResolvedValue(makeStatus());

    render(
      <Harness
        initial={makeStatus()}
        forced={onlineStatus}
        onStart={onStart}
        onCancel={onCancel}
        onDiscover={onDiscover}
      />,
    );

    await waitFor(() => expect(onDiscover).toHaveBeenCalledTimes(1));
    const plane = await screen.findByTestId('join-discover-item-0');
    expect(within(plane).getByText('工作室主机')).toBeInTheDocument();
    expect(within(plane).getByText('等待加入')).toBeInTheDocument();
    expect(within(plane).getByText(/http:\/\/192.168.1.20:47800/)).toBeInTheDocument();

    const idle = screen.getByTestId('join-discover-item-1');
    expect(within(idle).getByText('未在等待加入')).toBeInTheDocument();
    expect(within(idle).getByTestId('join-discover-select-1')).toBeDisabled();
    expect(within(idle).getByText(/请先在对方的「添加节点」中打开/)).toBeInTheDocument();

    fireEvent.click(within(plane).getByTestId('join-discover-select-0'));
    expect(within(plane).getByTestId('join-discover-select-0')).toHaveTextContent('已选择');
    fireEvent.click(screen.getByTestId('join-start-button'));
    await waitFor(() =>
      expect(onStart).toHaveBeenCalledWith({ server_url: 'http://192.168.1.20:47800' }),
    );

    const code = await screen.findByTestId('join-pairing-code');
    expect(code).toHaveTextContent('482 913');
    expect(screen.getByTestId('join-local-name')).toHaveTextContent('My MacBook');
    expect(screen.getByTestId('join-target-server')).toHaveTextContent('http://192.168.1.20:47800');
    expect(screen.getByTestId('join-waiting-status')).toHaveTextContent('等待对方设备输入配对码并确认');
    expect(screen.getByTestId('join-countdown')).toHaveTextContent(/有效期剩余 02:0\d/);

    fireEvent.click(screen.getByTestId('harness-force-status'));
    const connected = await screen.findByTestId('join-connected-panel');
    expect(within(connected).getByText('已作为节点连接')).toBeInTheDocument();
    expect(within(connected).getByTestId('join-connected-name')).toHaveTextContent('My MacBook');
    expect(within(connected).getByTestId('join-connected-server')).toHaveTextContent(studioPlane.url);
    expect(within(connected).getByText('#21')).toBeInTheDocument();
    expect(screen.getByTestId('join-done-button')).toBeInTheDocument();
  });

  it('supports manual control-plane address, readable validation errors and retry', async () => {
    const onDiscover = vi.fn().mockResolvedValue(emptyDiscovery);
    const onStart = vi
      .fn()
      .mockRejectedValueOnce(
        new ApiError(400, 'node join: invalid control plane URL', {
          error: { code: 'INVALID_SERVER_URL', message: 'node join: invalid control plane URL: missing host' },
        }),
      )
      .mockResolvedValueOnce(
        makeStatus({
          state: 'pairing',
          paired: false,
          serverUrl: 'http://192.168.1.20:47800',
          name: 'My MacBook',
          pairingCode: '482913',
          pairingExpiresAt: new Date(Date.now() + 600_000).toISOString(),
        }),
      );
    const onCancel = vi.fn().mockResolvedValue(makeStatus());

    render(
      <Harness
        initial={makeStatus()}
        onStart={onStart}
        onCancel={onCancel}
        onDiscover={onDiscover}
      />,
    );

    expect(await screen.findByTestId('join-discover-empty')).toHaveTextContent(
      '未发现等待加入的设备',
    );
    fireEvent.click(screen.getByTestId('join-start-button'));
    expect(await screen.findByTestId('join-error')).toHaveTextContent(
      '请选择附近设备或输入控制面地址',
    );
    expect(onStart).not.toHaveBeenCalled();

    fireEvent.change(screen.getByTestId('join-manual-input'), {
      target: { value: '192.168.1.20:47800' },
    });
    fireEvent.click(screen.getByTestId('join-start-button'));
    expect(await screen.findByTestId('join-error')).toHaveTextContent(
      '控制面地址格式无效，请输入类似 http://192.168.1.20:47800 的地址。',
    );

    fireEvent.change(screen.getByTestId('join-manual-input'), {
      target: { value: 'http://192.168.1.20:47800' },
    });
    fireEvent.click(screen.getByTestId('join-start-button'));
    await waitFor(() =>
      expect(onStart).toHaveBeenLastCalledWith({ server_url: 'http://192.168.1.20:47800' }),
    );
    expect(await screen.findByTestId('join-pairing-code')).toHaveTextContent('482 913');
  });

  it('maps discovery and unavailable backend errors to readable messages', async () => {
    const onDiscover = vi.fn().mockResolvedValue({
      controlPlanes: [],
      error: 'mdns browse failed',
    });
    const onStart = vi
      .fn()
      .mockRejectedValueOnce(
        new ApiError(404, 'not found', {
          error: { code: 'NO_CONTROL_PLANE_FOUND', message: 'no control plane' },
        }),
      )
      .mockRejectedValueOnce(
        new ApiError(404, 'not found', { error: { code: 'NODE_JOIN_UNAVAILABLE', message: 'x' } }),
      );
    const onCancel = vi.fn().mockResolvedValue(makeStatus());

    render(
      <Harness
        initial={makeStatus()}
        onStart={onStart}
        onCancel={onCancel}
        onDiscover={onDiscover}
      />,
    );

    expect(await screen.findByTestId('join-discover-error')).toHaveTextContent(
      '发现附近设备失败：mdns browse failed',
    );
    fireEvent.change(screen.getByTestId('join-manual-input'), {
      target: { value: 'http://192.168.1.20:47800' },
    });
    fireEvent.click(screen.getByTestId('join-start-button'));
    expect(await screen.findByTestId('join-error')).toHaveTextContent(
      '未在局域网内发现等待加入的设备，请确认对方已打开「添加节点」，或手动输入地址。',
    );
    fireEvent.click(screen.getByTestId('join-start-button'));
    expect(await screen.findByTestId('join-error')).toHaveTextContent(
      '当前后端不支持节点加入，请更新后重试。',
    );
  });

  it('shows expired code notice and cancels pairing back to the entry view', async () => {
    const onDiscover = vi.fn().mockResolvedValue({ controlPlanes: [studioPlane], error: '' });
    const onStart = vi.fn().mockResolvedValue(makeStatus());
    const onCancel = vi.fn().mockResolvedValue(makeStatus());

    const view = render(
      <Harness
        initial={makeStatus({
          state: 'pairing',
          paired: false,
          serverUrl: studioPlane.url,
          name: 'My MacBook',
          pairingCode: '482913',
          pairingExpiresAt: new Date(Date.now() - 5_000).toISOString(),
        })}
        onStart={onStart}
        onCancel={onCancel}
        onDiscover={onDiscover}
      />,
    );

    expect(screen.getByTestId('join-pairing-code')).toHaveTextContent('482 913');
    expect(screen.getByTestId('join-countdown')).toHaveTextContent('配对码已过期');
    expect(screen.getByTestId('join-expired')).toHaveTextContent('配对码已过期，请重新开始配对。');
    expect(screen.getByTestId('join-cancel-pairing-button')).toHaveTextContent('重新开始');
    expect(onDiscover).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId('join-cancel-pairing-button'));
    await waitFor(() => expect(onCancel).toHaveBeenCalledTimes(1));
    expect(await screen.findByTestId('join-entry-panel')).toBeInTheDocument();
    await waitFor(() => expect(onDiscover).toHaveBeenCalledTimes(1));
    expect(screen.getByTestId('join-discover-item-0')).toBeInTheDocument();
    view.unmount();
  });

  it('prefills the saved address for disconnected pairing and reconnects', async () => {
    const onDiscover = vi.fn().mockResolvedValue(emptyDiscovery);
    const onStart = vi.fn().mockResolvedValue(
      makeStatus({
        state: 'connecting',
        paired: true,
        connected: false,
        serverUrl: studioPlane.url,
        name: 'My MacBook',
      }),
    );
    const onCancel = vi.fn().mockResolvedValue(makeStatus());

    render(
      <Harness
        initial={makeStatus({
          state: 'disconnected',
          paired: true,
          connected: false,
          serverUrl: studioPlane.url,
          name: 'My MacBook',
        })}
        onStart={onStart}
        onCancel={onCancel}
        onDiscover={onDiscover}
      />,
    );

    expect(screen.getByTestId('join-reconnect-banner')).toHaveTextContent(
      '重新连接到 http://192.168.1.20:47800',
    );
    expect(screen.getByTestId('join-manual-input')).toHaveValue(studioPlane.url);
    const start = screen.getByTestId('join-start-button');
    expect(start).toHaveTextContent('重新连接');
    fireEvent.click(start);
    await waitFor(() => expect(onStart).toHaveBeenCalledWith({ server_url: studioPlane.url }));
    const connecting = await screen.findByTestId('join-connecting-box');
    expect(connecting).toHaveTextContent('正在连接控制面 http://192.168.1.20:47800…');
    expect(screen.getByTestId('join-waiting-status')).toHaveTextContent('配对已确认，正在与对方设备建立安全连接');
    expect(screen.queryByTestId('join-pairing-code')).toBeNull();
    expect(screen.getByTestId('join-local-name')).toHaveTextContent('My MacBook');
    expect(screen.getByTestId('join-target-server')).toHaveTextContent(studioPlane.url);
  });

  it('shows a status error from the backend in the entry view and keeps it retryable', async () => {
    const onDiscover = vi.fn().mockResolvedValue(emptyDiscovery);
    const onStart = vi.fn().mockResolvedValue(
      makeStatus({
        state: 'pairing',
        paired: false,
        serverUrl: studioPlane.url,
        name: 'My MacBook',
        pairingCode: '482913',
        pairingExpiresAt: new Date(Date.now() + 600_000).toISOString(),
      }),
    );
    const onCancel = vi.fn().mockResolvedValue(makeStatus());

    render(
      <Harness
        initial={makeStatus({
          state: 'error',
          paired: false,
          serverUrl: studioPlane.url,
          lastError: 'dial tcp 192.168.1.20:47800: connect: connection refused',
        })}
        onStart={onStart}
        onCancel={onCancel}
        onDiscover={onDiscover}
      />,
    );

    expect(screen.getByTestId('join-error')).toHaveTextContent(
      '启动配对失败：dial tcp 192.168.1.20:47800: connect: connection refused',
    );
    expect(screen.getByTestId('join-manual-input')).toHaveValue(studioPlane.url);
    fireEvent.click(screen.getByTestId('join-start-button'));
    await waitFor(() => expect(onStart).toHaveBeenCalledWith({ server_url: studioPlane.url }));
    expect(await screen.findByTestId('join-pairing-code')).toBeInTheDocument();
  });
});
