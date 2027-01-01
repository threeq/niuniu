import { useEffect, useRef } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { nodeJoinApi } from '@/lib/nodes-api';
import { invalidateNodeJoinRelated } from '@/lib/hooks/use-nodes';
import { isNodeJoinActiveState } from '@/types/node-join';

export function useNodeJoinStatus(options: { enabled?: boolean } = {}) {
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: ['node-join', 'status'],
    queryFn: () => nodeJoinApi.status(),
    enabled: options.enabled !== false,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: (q) => {
      if (q.state.status === 'error') return false;
      const data = q.state.data;
      if (!data) return 3000;
      if (isNodeJoinActiveState(data.state)) return 1000;
      if (data.state === 'pairing') return 1000;
      return 5000;
    },
  });

  const prevPairedRef = useRef<boolean | null>(null);
  const prevOnlineRef = useRef<boolean | null>(null);
  const data = query.data;
  useEffect(() => {
    if (!data) return;
    const paired = data.paired;
    const online = data.connected || data.state === 'online';
    const wasPaired = prevPairedRef.current;
    const wasOnline = prevOnlineRef.current;
    prevPairedRef.current = paired;
    prevOnlineRef.current = online;
    if ((wasPaired === false && paired) || (wasOnline === false && online)) {
      void invalidateNodeJoinRelated(qc);
    }
  }, [data, qc]);

  return query;
}
