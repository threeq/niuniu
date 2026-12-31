import { useQuery, type QueryClient } from '@tanstack/react-query';
import { api } from '@/lib/api';
import { getBotOwnerKey } from '@/lib/bot-api';
import type { ScheduleOverview } from '@/types/schedule-overview';

export const SCHEDULE_OVERVIEW_KEY = 'schedule-overview';

export type ScheduleOverviewScope = 'bot' | 'workspace' | 'global';

export function scheduleOverviewQueryKey(
  scope: ScheduleOverviewScope,
  id: number | string | undefined,
  owner?: string,
) {
  return [SCHEDULE_OVERVIEW_KEY, scope, String(id ?? ''), ...(owner ? [owner] : [])] as const;
}

export function invalidateScheduleOverview(qc: QueryClient) {
  qc.invalidateQueries({ queryKey: [SCHEDULE_OVERVIEW_KEY] });
}

export function useScheduleOverview(
  scope: ScheduleOverviewScope,
  id: number | string | undefined,
  owner?: string,
) {
  const hasId = id !== undefined && id !== '' && id !== 0 && id !== '0';
  const enabled = scope === 'global' ? true : hasId;
  const botOwner = scope === 'bot' && id !== undefined ? getBotOwnerKey(id) : undefined;
  return useQuery({
    queryKey: scheduleOverviewQueryKey(scope, id, scope === 'global' ? owner : undefined),
    queryFn: () => {
      if (scope === 'global') {
        return api.get<ScheduleOverview>('/schedules/overview', {
          params: owner ? { owner } : undefined,
        });
      }
      return scope === 'bot'
        ? api.get<ScheduleOverview>(`/bots/${id}/schedules/overview`, {
            params: botOwner ? { owner: botOwner } : undefined,
          })
        : api.get<ScheduleOverview>(`/sessions/${id}/schedules/overview`);
    },
    enabled,
    retry: 1,
    // Live scheduler state: keep the panel fresh even when changes happen
    // outside this window (MCP-managed tasks, agent-created timelines, etc.).
    refetchInterval: 15_000,
    refetchOnWindowFocus: true,
  });
}
