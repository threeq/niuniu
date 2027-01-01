import { apiFetch, ApiError } from '@/lib/api';
import { botApi } from '@/lib/bot-api';
import {
  normalizeNode,
  normalizeNodeDiscovery,
  normalizeNodePairing,
  normalizeNodes,
  normalizeNodeWorkload,
  type NodeDiscoveryDevice,
  type NodeInfo,
  type NodePairingSession,
  type NodeWorkload,
  type NodeWorkloadTask,
} from '@/types/node';
import type { OwnerRef } from '@/types/org';

export interface NodeOwnerScope {
  type: 'user' | 'org';
  id: number;
}

export type NodeOwner = OwnerRef | NodeOwnerScope | null | undefined;

function ownerString(owner: NodeOwner): string | undefined {
  if (!owner) return undefined;
  if (typeof owner === 'string') return owner;
  if (!owner.type || !Number.isFinite(owner.id) || owner.id <= 0) return undefined;
  return `${owner.type}:${owner.id}`;
}

function ownerPayload(owner: NodeOwner): { type: 'user' | 'org'; id: number } | undefined {
  if (!owner || typeof owner === 'string') return undefined;
  if (!owner.type || !Number.isFinite(owner.id) || owner.id <= 0) return undefined;
  return { type: owner.type, id: owner.id };
}

export function toApiNodeId(nodeId: string | number | null | undefined): number {
  if (nodeId === null || nodeId === undefined) return 0;
  if (typeof nodeId === 'number') return Number.isFinite(nodeId) && nodeId > 0 ? Math.trunc(nodeId) : 0;
  const trimmed = nodeId.trim();
  if (!trimmed || trimmed === 'local' || trimmed === '0') return 0;
  const parsed = Number(trimmed);
  return Number.isFinite(parsed) && parsed > 0 ? Math.trunc(parsed) : 0;
}

export function extractPairingCode(input: string): string {
  const raw = input.trim();
  if (!raw) return '';
  try {
    if (raw.includes('://') || raw.includes('?')) {
      const query = raw.includes('?') ? raw.slice(raw.indexOf('?') + 1) : raw;
      const params = new URLSearchParams(query);
      const code = params.get('code') ?? params.get('pairing_code');
      if (code) return code.replace(/\s+/g, '').trim();
    }
  } catch {
    // fall through to raw parsing
  }
  const compact = raw.replace(/\s+/g, '');
  if (/^\d{6}$/.test(compact)) return compact;
  return compact;
}

function isMissingRoute(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 404 || err.status === 405);
}

async function postWithFallback<T>(
  paths: string[],
  body: unknown,
  params?: Record<string, string | undefined>,
): Promise<T> {
  let lastError: unknown;
  for (let i = 0; i < paths.length; i += 1) {
    try {
      return await apiFetch<T>(paths[i], {
        method: 'POST',
        body: JSON.stringify(body ?? {}),
        params,
        suppressError: true,
      });
    } catch (err) {
      lastError = err;
      if (i === paths.length - 1 || !isMissingRoute(err)) throw err;
    }
  }
  throw lastError;
}

function unwrapNodeResponse(raw: unknown): NodeInfo | null {
  if (!raw || typeof raw !== 'object') return null;
  const rec = raw as Record<string, unknown>;
  return normalizeNode(rec.node ?? rec.data ?? raw);
}

export const nodesApi = {
  list: async (owner?: NodeOwner): Promise<NodeInfo[]> => {
    const ownerKey = ownerString(owner);
    const raw = await apiFetch<unknown>('/nodes', {
      method: 'GET',
      params: ownerKey ? { owner: ownerKey } : undefined,
      suppressError: true,
    });
    return normalizeNodes(raw);
  },

  get: async (nodeId: string, owner?: NodeOwner): Promise<NodeInfo | null> => {
    const ownerKey = ownerString(owner);
    const raw = await apiFetch<unknown>(`/nodes/${encodeURIComponent(nodeId)}`, {
      method: 'GET',
      params: ownerKey ? { owner: ownerKey } : undefined,
      suppressError: true,
    });
    return unwrapNodeResponse(raw);
  },

  work: async (nodeId: string, owner?: NodeOwner): Promise<NodeWorkload> => {
    const ownerKey = ownerString(owner);
    try {
      const raw = await apiFetch<unknown>(`/nodes/${encodeURIComponent(nodeId)}/work`, {
        method: 'GET',
        params: ownerKey ? { owner: ownerKey } : undefined,
        suppressError: true,
      });
      return normalizeNodeWorkload(raw);
    } catch (err) {
      if (isMissingRoute(err)) return { bots: [], tasks: [] };
      throw err;
    }
  },

  discover: async (owner?: NodeOwner): Promise<NodeDiscoveryDevice[]> => {
    const ownerKey = ownerString(owner);
    try {
      const raw = await apiFetch<unknown>('/nodes/discover', {
        method: 'GET',
        params: ownerKey ? { owner: ownerKey } : undefined,
        suppressError: true,
      });
      return normalizeNodeDiscovery(raw);
    } catch (err) {
      if (isMissingRoute(err)) return [];
      throw err;
    }
  },

  startPairing: async (owner?: NodeOwner): Promise<NodePairingSession | null> => {
    const ownerRef = ownerPayload(owner);
    const raw = await postWithFallback<unknown>(
      ['/nodes/pairing/start', '/nodes/pair/start'],
      {
        ...(ownerRef ? { owner: ownerRef, owner_type: ownerRef.type, owner_id: ownerRef.id } : {}),
        ttl_seconds: 600,
      },
      ownerRef ? { owner: ownerString(ownerRef) } : undefined,
    );
    return normalizeNodePairing(raw);
  },

  completePairing: async (input: {
    code: string;
    owner?: NodeOwner;
  }): Promise<NodeInfo | null> => {
    const ownerRef = ownerPayload(input.owner);
    const code = extractPairingCode(input.code);
    const body = {
      code,
      ...(ownerRef ? { owner: ownerRef, owner_type: ownerRef.type, owner_id: ownerRef.id } : {}),
    };
    const params = ownerRef ? { owner: ownerString(ownerRef) } : undefined;
    const claimed = await postWithFallback<unknown>(
      ['/nodes/pairing/claim'],
      body,
      params,
    );
    const confirmed = await postWithFallback<unknown>(
      ['/nodes/pairing/confirm'],
      body,
      params,
    );
    return unwrapNodeResponse(confirmed) ?? unwrapNodeResponse(claimed);
  },

  pairDiscovered: async (
    device: NodeDiscoveryDevice,
    owner?: NodeOwner,
  ): Promise<NodeInfo | null> => {
    const ownerRef = ownerPayload(owner);
    const raw = await postWithFallback<unknown>(
      ['/nodes/discover/pair', '/nodes/discovery/pair'],
      {
        device_id: device.id,
        ...(ownerRef ? { owner: ownerRef, owner_type: ownerRef.type, owner_id: ownerRef.id } : {}),
      },
      ownerRef ? { owner: ownerString(ownerRef) } : undefined,
    );
    return unwrapNodeResponse(raw);
  },

  remove: async (nodeId: string, owner?: NodeOwner): Promise<void> => {
    const ownerKey = ownerString(owner);
    try {
      await apiFetch<void>(`/nodes/${encodeURIComponent(nodeId)}`, {
        method: 'DELETE',
        params: ownerKey ? { owner: ownerKey } : undefined,
        suppressError: true,
      });
    } catch (err) {
      if (!(err instanceof ApiError) || err.status !== 405) throw err;
      await apiFetch<void>(`/nodes/${encodeURIComponent(nodeId)}/remove`, {
        method: 'POST',
        body: JSON.stringify({}),
        params: ownerKey ? { owner: ownerKey } : undefined,
        suppressError: true,
      });
    }
  },

  reassignBotNode: async (
    botId: number | string,
    nodeId: string,
    owner?: NodeOwner,
  ): Promise<unknown> => {
    return botApi.update(botId, { node_id: toApiNodeId(nodeId) }, owner ?? undefined);
  },

  retryTaskOnNode: async (
    task: Pick<NodeWorkloadTask, 'id' | 'bot_id'>,
    nodeId?: string,
  ): Promise<unknown> => {
    if (task.id == null) throw new Error('Task id is required');
    if (task.bot_id != null) {
      return botApi.retryTask(task.bot_id, task.id);
    }
    return apiFetch<unknown>(`/sessions/${encodeURIComponent(String(task.id))}/retry`, {
      method: 'POST',
      body: JSON.stringify(nodeId ? { node_id: nodeId } : {}),
      suppressError: true,
    });
  },
};

