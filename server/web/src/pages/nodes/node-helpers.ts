import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';
import {
  extractBotNode,
  extractSessionNode,
  isNodeRemoved,
  type NodeInfo,
  type NodeRef,
  type NodeWorkloadTask,
} from '@/types/node';

type TranslateFn = (key: string, options?: Record<string, unknown>) => string;

export function formatNodeTime(
  iso: string | null | undefined,
  t: TranslateFn,
): string {
  if (!iso) return '';
  const then = Date.parse(iso);
  if (!Number.isFinite(then)) return iso;
  const minutes = Math.floor(Math.max(0, Date.now() - then) / 60000);
  if (minutes < 1) return t('time.justNow');
  if (minutes < 60) return t('time.minutes', { count: minutes });
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return t('time.hours', { count: hours });
  const days = Math.floor(hours / 24);
  if (days === 1) return t('time.yesterday');
  if (days < 30) return t('time.days', { count: days });
  return t('time.months', { count: Math.floor(days / 30) });
}

export function isRunningBotStatus(status: string | undefined | null): boolean {
  if (!status) return false;
  const s = status.toLowerCase();
  return s.includes('run') || s.includes('busy') || s === 'active';
}

export function isRunningTaskStatus(status: string | undefined | null): boolean {
  if (!status) return false;
  const s = status.toLowerCase();
  return s === 'running' || s.includes('run');
}

export function localNodeIdOf(nodes: readonly NodeInfo[]): string {
  return nodes.find((node) => node.local || node.isDefault)?.id ?? 'local';
}

export function enrichNodesWithBots(
  nodes: readonly NodeInfo[],
  bots: readonly Bot[] | undefined,
  nodesById: Map<string, NodeInfo>,
): NodeInfo[] {
  if (!bots || bots.length === 0) return [...nodes];
  const localId = localNodeIdOf(nodes);
  const extraBots = new Map<string, Array<{ bot: Bot; ref: NodeRef | null }>>();
  for (const bot of bots) {
    const ref = extractBotNode(bot, nodesById);
    if (ref?.removed) continue;
    const targetId = ref?.local ? localId : ref?.id || localId;
    if (!nodesById.has(targetId) && targetId !== localId) continue;
    const list = extraBots.get(targetId) ?? [];
    list.push({ bot, ref });
    extraBots.set(targetId, list);
  }
  return nodes.map((node) => {
    const extras = extraBots.get(node.id);
    if (!extras || extras.length === 0) return node;
    const botsOut = [...node.bots];
    let changed = false;
    for (const { bot } of extras) {
      const exists = botsOut.some(
        (entry) =>
          (entry.id !== undefined && entry.id === bot.id) ||
          (entry.id === undefined && entry.name === bot.name),
      );
      if (!exists) {
        botsOut.push({
          id: bot.id,
          name: bot.name,
          status: bot.status,
          owner_type: bot.owner_type,
          owner_id: bot.owner_id,
        });
        changed = true;
      }
    }
    return changed ? { ...node, bots: botsOut } : node;
  });
}

export function enrichNodesWithTasks(
  nodes: readonly NodeInfo[],
  sessions: readonly Session[],
  bots: readonly Bot[] | undefined,
  nodesById: Map<string, NodeInfo>,
): NodeInfo[] {
  if (sessions.length === 0) return [...nodes];
  const localId = localNodeIdOf(nodes);
  const botNames = new Map((bots ?? []).map((bot) => [bot.id, bot.name]));
  const extras = new Map<string, NodeWorkloadTask[]>();
  for (const session of sessions) {
    if (session.kind === 'main' || session.status === 'archived') continue;
    if (!session.session_id && !session.title) continue;
    const ref = extractSessionNode(session, nodesById);
    if (ref?.removed) continue;
    const targetId = !ref || ref.local || ref.id === 'local' ? localId : ref.id;
    const target = nodesById.get(targetId) ?? (targetId === localId ? nodes.find((n) => n.id === localId) : undefined);
    if (!target || target.removed) continue;
    const list = extras.get(targetId) ?? [];
    list.push({
      id: session.session_id,
      title: session.title || `#${session.session_id}`,
      ...(session.status ? { status: session.status } : {}),
      ...(session.bot_id != null ? { bot_id: session.bot_id } : {}),
      ...(session.bot_id != null && botNames.has(session.bot_id)
        ? { bot_name: botNames.get(session.bot_id)! }
        : {}),
      node_id: target.id,
      node_name: target.name,
    });
    extras.set(targetId, list);
  }
  return nodes.map((node) => {
    const incoming = extras.get(node.id);
    if (!incoming || incoming.length === 0) return node;
    const tasks = [...node.tasks];
    for (const task of incoming) {
      if (task.id !== undefined && tasks.some((entry) => entry.id === task.id)) continue;
      tasks.push(task);
    }
    return { ...node, tasks };
  });
}

export interface OrphanBotEntry {
  key: string;
  botId?: number;
  name: string;
  nodeId?: string;
  nodeName: string;
}

export interface OrphanTaskEntry {
  key: string;
  taskId?: number;
  botId?: number | null;
  botName?: string | null;
  title: string;
  nodeId?: string;
  nodeName: string;
}

export interface BuildOrphanOptions {
  removedNodes: readonly NodeInfo[];
  snapshots: readonly NodeInfo[];
  bots: readonly Bot[] | undefined;
  nodesById: Map<string, NodeInfo>;
  resolvedKeys: ReadonlySet<string>;
  unknownNodeName: string;
}

export function buildOrphanWorkloads(options: BuildOrphanOptions): {
  bots: OrphanBotEntry[];
  tasks: OrphanTaskEntry[];
} {
  const { removedNodes, snapshots, bots, nodesById, resolvedKeys, unknownNodeName } = options;
  const nodeById = new Map<string, NodeInfo>();
  for (const node of [...removedNodes, ...snapshots]) {
    if (!isNodeRemoved(node)) continue;
    if (!nodeById.has(node.id)) nodeById.set(node.id, node);
  }

  const orphanBots: OrphanBotEntry[] = [];
  const orphanTasks: OrphanTaskEntry[] = [];
  const seenBotIds = new Set<number>();

  for (const node of nodeById.values()) {
    node.bots.forEach((bot, index) => {
      const key = `node:${node.id}:bot:${bot.id ?? bot.name}:${index}`;
      if (resolvedKeys.has(key)) return;
      if (bot.id !== undefined) seenBotIds.add(bot.id);
      orphanBots.push({
        key,
        botId: bot.id,
        name: bot.name,
        nodeId: node.id,
        nodeName: node.name || unknownNodeName,
      });
    });
    node.tasks.forEach((task, index) => {
      const key = `node:${node.id}:task:${task.id ?? task.title}:${index}`;
      if (resolvedKeys.has(key)) return;
      orphanTasks.push({
        key,
        taskId: task.id,
        botId: task.bot_id ?? null,
        botName: task.bot_name ?? null,
        title: task.title,
        nodeId: node.id,
        nodeName: node.name || unknownNodeName,
      });
    });
  }

  for (const bot of bots ?? []) {
    const ref = extractBotNode(bot, nodesById);
    if (!ref?.removed) continue;
    if (seenBotIds.has(bot.id)) continue;
    const key = `bot:${bot.id}`;
    if (resolvedKeys.has(key)) continue;
    orphanBots.push({
      key,
      botId: bot.id,
      name: bot.name,
      nodeId: ref.id,
      nodeName: ref.name || unknownNodeName,
    });
  }

  const dedupedBots = orphanBots.filter((entry, index, arr) => {
    if (entry.botId === undefined) return true;
    return arr.findIndex((other) => other.botId === entry.botId) === index;
  });

  return { bots: dedupedBots, tasks: orphanTasks };
}
