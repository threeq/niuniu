import { useQuery, type QueryClient } from '@tanstack/react-query';
import { api } from '@/lib/api';
import type { ScheduleOverview } from '@/types/schedule-overview';

export const SCHEDULE_OVERVIEW_KEY = 'schedule-overview';

export function scheduleOverviewQueryKey(scope: 'bot' | 'workspace', id: number | string | undefined) {
  return [SCHEDULE_OVERVIEW_KEY, scope, String(id ?? '')] as const;
}

export function invalidateScheduleOverview(qc: QueryClient) {
  qc.invalidateQueries({ queryKey: [SCHEDULE_OVERVIEW_KEY] });
}

export function useScheduleOverview(
  scope: 'bot' | 'workspace',
  id: number | string | undefined,
) {
  const enabled = id !== undefined && id !== '' && id !== 0 && id !== '0';
  return useQuery({
    queryKey: scheduleOverviewQueryKey(scope, id),
    queryFn: () =>
      scope === 'bot'
        ? api.get<ScheduleOverview>(`/bots/${id}/schedules/overview`)
        : api.get<ScheduleOverview>(`/workspaces/${id}/schedules/overview`),
    enabled,
    retry: 1,
    // Live scheduler state: keep the panel fresh even when changes happen
    // outside this window (MCP-managed tasks, agent-created timelines, etc.).
    refetchInterval: 15_000,
    refetchOnWindowFocus: true,
  });
}
