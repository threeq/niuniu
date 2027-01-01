import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import type { NodeJoinStatus } from '@/types/node-join';

const apiMock = vi.hoisted(() => ({ status: vi.fn() }));

vi.mock('@/lib/nodes-api', () => ({
  nodeJoinApi: { status: () => apiMock.status() },
  nodesApi: {},
}));

import { useNodeJoinStatus } from './use-node-join';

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

describe('useNodeJoinStatus', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('polls status and refreshes nodes/bots/tasks/sessions once pairing completes', async () => {
    apiMock.status
      .mockResolvedValueOnce(
        makeStatus({
          state: 'pairing',
          serverUrl: 'http://192.168.1.20:47800',
          pairingCode: '482913',
        }),
      )
      .mockResolvedValue(
        makeStatus({
          state: 'online',
          paired: true,
          connected: true,
          serverUrl: 'http://192.168.1.20:47800',
          nodeId: 12,
        }),
      );

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    const invalidateSpy = vi.spyOn(qc, 'invalidateQueries');
    const wrapper = ({ children }: { children: React.ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result, unmount } = renderHook(() => useNodeJoinStatus(), { wrapper });

    await waitFor(() => expect(result.current.data?.state).toBe('online'), { timeout: 8000 });
    const keys = invalidateSpy.mock.calls.map((call) => call[0]?.queryKey?.[0]);
    expect(keys).toContain('nodes');
    expect(keys).toContain('bots');
    expect(keys).toContain('bot-tasks');
    expect(keys).toContain('sessions');
    unmount();
  });

  it('stops polling after a missing backend route errors', async () => {
    apiMock.status.mockRejectedValue(new Error('404'));
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    const wrapper = ({ children }: { children: React.ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result, unmount } = renderHook(() => useNodeJoinStatus(), { wrapper });
    await waitFor(() => expect(result.current.isError).toBe(true), { timeout: 8000 });
    expect(apiMock.status).toHaveBeenCalledTimes(1);
    unmount();
  });
});
