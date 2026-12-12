import { useQuery } from '@tanstack/react-query';
import { checkpointApi } from '@/lib/api';
import type { CheckpointListResponse } from '@/types/api';

/** Shared checkpoint-list query: the Changes panel decides tab visibility from
 *  it and the timeline body renders it, both reading the same cached request. */
export function useWorkspaceCheckpoints(workspaceId: string) {
  return useQuery<CheckpointListResponse>({
    queryKey: ['workspace-checkpoints', workspaceId],
    queryFn: () => checkpointApi.timeline(workspaceId),
    staleTime: 15_000,
  });
}
