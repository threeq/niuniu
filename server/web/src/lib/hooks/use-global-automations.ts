import { useQuery } from '@tanstack/react-query';
import { api } from '@/lib/api';
import { rememberBotOwner } from '@/lib/bot-api';
import type { GlobalBotAutomation } from '@/types/bot';
import type { ScheduleOverview } from '@/types/schedule-overview';
import { scheduleOverviewQueryKey } from './use-schedule-overview';

export const GLOBAL_AUTOMATIONS_KEY = 'global-automations';

export function globalAutomationsQueryKey(owner?: string) {
  return [GLOBAL_AUTOMATIONS_KEY, owner ?? 'all'] as const;
}

export function globalScheduleOverviewQueryKey(owner?: string) {
  return scheduleOverviewQueryKey('global', 'global', owner);
}

export function useGlobalAutomations(
  owner?: string,
  options: { enabled?: boolean } = {},
) {
  return useQuery({
    queryKey: globalAutomationsQueryKey(owner),
    queryFn: async () => {
      const rows = await api.get<GlobalBotAutomation[]>('/automations', {
        params: owner ? { owner } : undefined,
      });
      for (const row of rows) {
        rememberBotOwner({
          id: row.bot_id,
          owner_type: row.owner_type,
          owner_id: row.owner_id,
        });
      }
      return rows;
    },
    enabled: options.enabled !== false,
    retry: 1,
    refetchInterval: 30_000,
  });
}

export function useGlobalScheduleOverview(owner?: string) {
  return useQuery({
    queryKey: globalScheduleOverviewQueryKey(owner),
    queryFn: () =>
      api.get<ScheduleOverview>('/schedules/overview', {
        params: owner ? { owner } : undefined,
      }),
    retry: 1,
    refetchInterval: 15_000,
    refetchOnWindowFocus: true,
  });
}
