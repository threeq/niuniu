import type { ReactNode } from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const apiState = vi.hoisted(() => ({ get: vi.fn() }));
const rememberBotOwner = vi.hoisted(() => vi.fn());

vi.mock('@/lib/api', () => ({ api: apiState }));
vi.mock('@/lib/bot-api', () => ({ rememberBotOwner }));

import {
  useGlobalAutomations,
  useGlobalScheduleOverview,
  globalAutomationsQueryKey,
  globalScheduleOverviewQueryKey,
} from './use-global-automations';

function wrapper({ children }: { children: ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe('global automation hooks', () => {
  it('useGlobalAutomations fetches /automations and remembers Bot owners', async () => {
    apiState.get.mockResolvedValue([
      { id: 1, bot_id: 7, owner_type: 'org', owner_id: 10, name: 'rule' },
    ]);
    const { result } = renderHook(() => useGlobalAutomations(undefined), { wrapper });

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(apiState.get).toHaveBeenCalledWith('/automations', { params: undefined });
    expect(rememberBotOwner).toHaveBeenCalledWith({ id: 7, owner_type: 'org', owner_id: 10 });
    expect(result.current.data).toHaveLength(1);
  });

  it('useGlobalAutomations passes the owner scope', async () => {
    apiState.get.mockResolvedValue([]);
    const { result } = renderHook(() => useGlobalAutomations('org:10'), { wrapper });

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(apiState.get).toHaveBeenCalledWith('/automations', { params: { owner: 'org:10' } });
  });

  it('useGlobalAutomations skips fetching when disabled', () => {
    renderHook(() => useGlobalAutomations(undefined, { enabled: false }), { wrapper });
    expect(apiState.get).not.toHaveBeenCalled();
  });

  it('useGlobalScheduleOverview fetches /schedules/overview with owner scope', async () => {
    apiState.get.mockResolvedValue({ groups: [], items: [], stats: {} });
    const { result } = renderHook(() => useGlobalScheduleOverview('user:3'), { wrapper });

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(apiState.get).toHaveBeenCalledWith('/schedules/overview', {
      params: { owner: 'user:3' },
    });
  });

  it('builds stable query keys per owner', () => {
    expect(globalAutomationsQueryKey()).toEqual(['global-automations', 'all']);
    expect(globalAutomationsQueryKey('org:10')).toEqual(['global-automations', 'org:10']);
    expect(globalScheduleOverviewQueryKey()).toEqual(['schedule-overview', 'global', 'global']);
    expect(globalScheduleOverviewQueryKey('org:10')).toEqual([
      'schedule-overview',
      'global',
      'global',
      'org:10',
    ]);
  });
});
