import { useMutation, useQueries, useQueryClient } from '@tanstack/react-query';
import { nodeJoinApi, nodesApi, type NodeOwner } from '@/lib/nodes-api';
import type { NodeInfo, NodeWorkload, NodeWorkloadTask } from '@/types/node';
import { botApi, botOwnerKey } from '@/lib/bot-api';
import { useOrgStore } from '@/stores/org-store';
import type { Session } from '@/types/api';

function nodeOwnerKey(owner?: NodeOwner): string {
  return botOwnerKey(owner) ?? 'all';
}

export function useNodes(owner?: NodeOwner, options: { enabled?: boolean } = {}) {
  const myOrgs = useOrgStore((state) => state.myOrgs);
  const owners: NodeOwner[] = owner
    ? [owner]
    : [undefined, ...myOrgs.map((org) => ({ type: 'org' as const, id: org.id }))];
  const queries = useQueries({
    queries: owners.map((ownerScope) => ({
      queryKey: ['nodes', nodeOwnerKey(ownerScope)],
      queryFn: () => nodesApi.list(ownerScope),
      retry: 1,
      refetchInterval: 30_000,
      enabled: options.enabled !== false,
    })),
  });
  const hasData = queries.some((query) => query.isSuccess);
  const allErrored = queries.length > 0 && queries.every((query) => query.isError);
  const firstError = queries.find((query) => query.error)?.error ?? null;
  const data = hasData
    ? queries.flatMap((query) => query.data ?? []).filter(
        (node, index, arr) => arr.findIndex((other) => other.id === node.id) === index,
      )
    : undefined;
  const refetch = async () => {
    const results = await Promise.all(queries.map((query) => query.refetch()));
    return results[0];
  };
  return {
    data,
    isLoading: queries.some((query) => query.isLoading),
    isError: allErrored,
    error: firstError,
    refetch,
  };
}

function nodeWorkOwner(node: NodeInfo, fallbackUserId: number): NodeOwner {
  if (node.ownerType === 'org') {
    const id = node.orgId ?? node.ownerId;
    return id ? { type: 'org', id } : undefined;
  }
  const id = node.ownerId ?? fallbackUserId;
  return id > 0 ? { type: 'user', id } : undefined;
}

export function useNodeWorkloads(
  nodes: readonly NodeInfo[] | undefined,
  fallbackUserId: number,
): Map<string, NodeWorkload> {
  const targets = (nodes ?? []).filter(
    (node) => !node.local && !node.removed && /^\d+$/.test(node.id),
  );
  const results = useQueries({
    queries: targets.map((node) => ({
      queryKey: ['node-work', node.id],
      queryFn: () => nodesApi.work(node.id, nodeWorkOwner(node, fallbackUserId)),
      retry: 1,
      refetchInterval: 15_000,
      staleTime: 10_000,
    })),
  });
  const map = new Map<string, NodeWorkload>();
  results.forEach((result, index) => {
    const data = result.data as NodeWorkload | undefined;
    if (data) map.set(targets[index].id, data);
  });
  return map;
}

export function useStartNodePairing() {
  return useMutation({
    mutationFn: (owner?: NodeOwner) => nodesApi.startPairing(owner),
  });
}

export function useCompleteNodePairing() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { code: string; owner?: NodeOwner }) => nodesApi.completePairing(input),
    onSuccess: () => invalidateNodeRelated(qc),
  });
}

export function useDisconnectNodeJoin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => nodeJoinApi.disconnect(),
    onSuccess: (status) => {
      if (status) qc.setQueryData(['node-join', 'status'], status);
      void qc.invalidateQueries({ queryKey: ['node-join'] });
      void invalidateNodeJoinRelated(qc);
    },
  });
}

export function useLeaveNodeJoin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => nodeJoinApi.leave(),
    onSuccess: (status) => {
      if (status) qc.setQueryData(['node-join', 'status'], status);
      void qc.invalidateQueries({ queryKey: ['node-join'] });
      void invalidateNodeJoinRelated(qc);
    },
  });
}

export function useStartNodeJoin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { server_url?: string; name?: string }) => nodeJoinApi.start(input),
    onSuccess: (status) => {
      if (status) qc.setQueryData(['node-join', 'status'], status);
      void qc.invalidateQueries({ queryKey: ['node-join'] });
      void invalidateNodeJoinRelated(qc);
    },
  });
}

export function useDiscoverControlPlanes() {
  return useMutation({
    mutationFn: () => nodeJoinApi.discover(),
  });
}

function invalidateNodeRelated(qc: ReturnType<typeof useQueryClient>) {
  qc.invalidateQueries({ queryKey: ['nodes'] });
  qc.invalidateQueries({ queryKey: ['node-work'] });
  qc.invalidateQueries({ queryKey: ['bots'] });
  qc.invalidateQueries({ queryKey: ['bot-tasks'] });
  qc.invalidateQueries({ queryKey: ['sessions'] });
  qc.invalidateQueries({ queryKey: ['project-sessions'] });
}

export function invalidateNodeJoinRelated(qc: ReturnType<typeof useQueryClient>) {
  qc.invalidateQueries({ queryKey: ['nodes'] });
  qc.invalidateQueries({ queryKey: ['node-work'] });
  qc.invalidateQueries({ queryKey: ['bots'] });
  qc.invalidateQueries({ queryKey: ['bot-tasks'] });
  qc.invalidateQueries({ queryKey: ['sessions'] });
}

export function useRemoveNode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { nodeId: string; owner?: NodeOwner }) =>
      nodesApi.remove(input.nodeId, input.owner),
    onSuccess: () => invalidateNodeRelated(qc),
  });
}

export function useReassignBotNode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { botId: number | string; nodeId: string; owner?: NodeOwner }) =>
      nodesApi.reassignBotNode(input.botId, input.nodeId, input.owner),
    onSuccess: () => invalidateNodeRelated(qc),
  });
}

export function useRetryTaskOnNode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: {
      task: Pick<NodeWorkloadTask, 'id' | 'bot_id'>;
      nodeId?: string;
    }) => nodesApi.retryTaskOnNode(input.task, input.nodeId),
    onSuccess: () => invalidateNodeRelated(qc),
  });
}

export function useBotNodeTasks(botIds: readonly (number | string)[]): Session[] {
  const ids = Array.from(new Set(botIds.map((id) => String(id))));
  const results = useQueries({
    queries: ids.map((id) => ({
      queryKey: ['bot-tasks', id, 'node-orphan'],
      queryFn: () => botApi.listTasks(id, true),
      staleTime: 15_000,
    })),
  });
  return results.flatMap((result) => (result.data as Session[] | undefined) ?? []);
}
