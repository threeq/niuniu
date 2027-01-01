import { describe, it, expect } from 'vitest';
import {
  buildNodesById,
  ensureLocalNode,
  extractBotNode,
  extractSessionNode,
  fallbackLocalNode,
  isOrgNode,
  mergeNodeWorkload,
  normalizeNode,
  normalizeNodes,
  normalizeNodePairing,
  normalizeNodeWorkload,
} from '@/types/node';
import { makeSession } from '@/test/session-fixture';
import type { Bot } from '@/types/bot';
import { extractPairingCode, toApiNodeId } from '@/lib/nodes-api';
import { enrichNodesWithTasks } from './node-helpers';

describe('node model normalization', () => {
  it('normalizes backend node rows with stringified capabilities, inventory and owner fields', () => {
    const node = normalizeNode({
      id: 12,
      owner_type: 'user',
      owner_id: 2,
      name: 'Mac mini 工作室',
      kind: 'paired',
      status: 'offline',
      os: 'macOS',
      arch: 'arm64',
      version: '1.2.3',
      fingerprint: 'fp-abc',
      capabilities: JSON.stringify({ clis: ['claude', 'codex'], tools: ['git'], gpu: true }),
      inventory: JSON.stringify({
        bots: [{ id: 1, name: '设计助手', status: 'idle' }],
        tasks: [{ session_id: 9, title: '更新设计规范', status: 'running', bot_name: '设计助手' }],
      }),
      last_seen: '2026-12-20T00:00:00Z',
    });
    expect(node).toMatchObject({
      id: '12',
      name: 'Mac mini 工作室',
      kind: 'paired',
      status: 'offline',
      online: false,
      local: false,
      removed: false,
      ownerType: 'user',
      ownerId: 2,
      orgId: null,
      shared: false,
      os: 'macOS',
      arch: 'arm64',
      version: '1.2.3',
      fingerprint: 'fp-abc',
      capabilities: { clis: ['claude', 'codex'], tools: ['git'], gpu: true },
      bots: [{ id: 1, name: '设计助手', status: 'idle' }],
      tasks: [
        { id: 9, title: '更新设计规范', status: 'running', bot_name: '设计助手' },
      ],
    });
    expect(node!.lastSeen).toBe('2026-12-20T00:00:00Z');
  });

  it('normalizes team org worker nodes and flags organization ownership', () => {
    const rows = normalizeNodes({
      nodes: [
        {
          id: 21,
          owner_type: 'org',
          owner_id: 10,
          org_name: 'Acme',
          kind: 'team',
          status: 'online',
          name: 'Org Worker A',
          capabilities: { clis: ['codex'], gpu: false },
          inventory: { bots: [{ bot_id: 5, name: '组织 Bot' }], tasks: [] },
        },
      ],
    });
    expect(rows).toHaveLength(1);
    const node = rows[0];
    expect(isOrgNode(node)).toBe(true);
    expect(node).toMatchObject({
      id: '21',
      kind: 'team',
      online: true,
      ownerType: 'org',
      orgId: 10,
      orgName: 'Acme',
      shared: true,
      capabilities: { clis: ['codex'], gpu: false },
      bots: [{ id: 5, name: '组织 Bot' }],
    });
  });

  it('flags removed nodes and keeps inventory for orphan handling', () => {
    const node = normalizeNode({
      id: 30,
      owner_type: 'user',
      owner_id: 1,
      kind: 'paired',
      status: 'removed',
      revoked_at: '2026-12-20T01:00:00Z',
      name: '旧节点',
      inventory: {
        bots: [{ id: 7, name: '离线 Bot' }],
        tasks: [{ id: 77, title: '中断任务', bot_id: 7 }],
      },
    });
    expect(node).toMatchObject({
      status: 'removed',
      online: false,
      removed: true,
      revokedAt: '2026-12-20T01:00:00Z',
    });
    expect(node?.bots).toHaveLength(1);
    expect(node?.tasks).toHaveLength(1);
  });

  it('normalizes local nodes, pairing sessions and synthesizes a local fallback', () => {
    const local = normalizeNode({ id: 1, kind: 'local', name: '本机', status: 'online' });
    expect(local).toMatchObject({ local: true, isDefault: true, online: true });
    const withLocal = ensureLocalNode([local!]);
    expect(withLocal).toHaveLength(1);
    const withFallback = ensureLocalNode([]);
    expect(withFallback).toHaveLength(1);
    expect(withFallback[0]).toMatchObject({ id: 'local', local: true, isDefault: true, online: true });
    expect(
      normalizeNodePairing({
        id: 'pair-1',
        pairing_code: '123456',
        ttl_seconds: 300,
        pairing_link: 'niuniu://pair?code=123456',
      }),
    ).toEqual({
      id: 'pair-1',
      code: '123456',
      ttlSeconds: 300,
      link: 'niuniu://pair?code=123456',
      expiresAt: null,
    });
    expect(normalizeNodes([{ id: 2, name: 'B' }])).toHaveLength(1);
  });

  it('extracts bot and session node refs, including offline/removed states and legacy nulls', () => {
    const nodes = normalizeNodes([
      { id: 10, kind: 'paired', name: 'Mac mini 工作室', status: 'offline' },
      { id: 11, kind: 'paired', name: '旧节点', status: 'removed', revoked_at: '2026-12-20T00:00:00Z' },
    ]);
    const byId = buildNodesById(nodes);
    const bot: Bot = {
      id: 1,
      owner_type: 'user',
      owner_id: 1,
      name: '开发 Bot',
      description: '',
      avatar: '',
      default_project_id: null,
      main_session_id: 1,
      status: 'active',
      settings: {},
      node_id: 10,
      created_at: '',
      updated_at: '',
    };
    const ref = extractBotNode(bot, byId);
    expect(ref).toMatchObject({
      id: '10',
      name: 'Mac mini 工作室',
      online: false,
      status: 'offline',
      removed: false,
    });
    expect(extractBotNode({ ...bot, node_id: undefined, node_name: undefined, node_status: undefined }, byId)).toBeNull();

    const removedRef = extractBotNode(
      { ...bot, node_id: 11, node_status: 'removed', node_removed: true },
      byId,
    );
    expect(removedRef).toMatchObject({ id: '11', removed: true, online: false, status: 'removed' });

    const session = makeSession({
      node_id: '10',
      node_name: 'Mac mini 工作室',
      node_status: 'offline',
    });
    expect(extractSessionNode(session, byId)).toMatchObject({
      id: '10',
      name: 'Mac mini 工作室',
      status: 'offline',
      online: false,
    });
    expect(extractSessionNode(makeSession(), byId)).toBeNull();
    expect(
      extractSessionNode(
        makeSession({ metadata: { execution_node: { id: '11', name: '旧节点', status: 'removed' } } }),
        byId,
      ),
    ).toMatchObject({ id: '11', removed: true, status: 'removed' });
  });
});


describe('node model backend contract alignment', () => {
  it('normalizes probed capabilities, filtering unavailable CLIs and reading GPUs', () => {
    const node = normalizeNode({
      id: 4,
      name: 'GPU Box',
      kind: 'paired',
      status: 'online',
      online: true,
      capabilities: {
        os: 'Linux',
        arch: 'x86_64',
        version: '2.0.0',
        clis: [
          { name: 'claude', available: true },
          { name: 'codex', available: false },
        ],
        toolchains: ['git', 'docker'],
        gpus: [{ vendor: 'nvidia', name: 'RTX 4090' }],
      },
      inventory: '{"bot_count":0,"task_count":0,"bots":[],"tasks":[]}',
    });
    expect(node).toMatchObject({
      os: 'Linux',
      arch: 'x86_64',
      version: '2.0.0',
      capabilities: { clis: ['claude'], tools: ['git', 'docker'], gpu: true },
    });
  });

  it('reads backend execution_node metadata states for interrupted and waiting tasks', () => {
    const removedTask = makeSession({
      metadata: {
        execution_node: {
          node_id: 88,
          node_name: '旧节点',
          state: 'node_removed',
          wait_reason: 'node_removed',
        },
      },
    });
    expect(extractSessionNode(removedTask)).toMatchObject({
      id: '88',
      name: '旧节点',
      status: 'removed',
      removed: true,
      online: false,
    });

    const waitingTask = makeSession({
      node_id: '88',
      metadata: {
        execution_node: { node_id: 88, node_name: 'Mac mini', state: 'waiting_reconnect' },
      },
    });
    expect(extractSessionNode(waitingTask)).toMatchObject({
      id: '88',
      name: 'Mac mini',
      status: 'offline',
      removed: false,
      online: false,
    });

    const localTask = makeSession({ node_id: '0' });
    expect(extractSessionNode(localTask)).toMatchObject({ local: true, id: 'local' });
  });

  it('reads BotNodeInfo returned with the bot payload', () => {
    const bot: Bot = {
      id: 2,
      owner_type: 'user',
      owner_id: 1,
      name: '被移除节点 Bot',
      description: '',
      avatar: '',
      default_project_id: null,
      main_session_id: 2,
      status: 'active',
      settings: {},
      node_id: 88,
      node: { id: 88, name: '旧节点', status: 'removed', online: false, removed: true },
      created_at: '',
      updated_at: '',
    };
    expect(extractBotNode(bot)).toMatchObject({
      id: '88',
      name: '旧节点',
      status: 'removed',
      removed: true,
      online: false,
    });
    expect(
      extractBotNode({
        ...bot,
        node_id: 99,
        node: { id: 99, name: '在线节点', status: 'online', online: true, removed: false },
      }),
    ).toMatchObject({ id: '99', name: '在线节点', status: 'online', online: true });
  });

  it('merges /api/nodes/:id/work workloads into node tasks and bots', () => {
    const node = normalizeNode({ id: 7, name: 'worker-1', owner_type: 'user', owner_id: 1 })!;
    const workload = normalizeNodeWorkload({
      node_id: 7,
      bots: [{ id: 3, name: '设计助手', status: 'idle', owner_type: 'user', owner_id: 1 }],
      sessions: [
        { session_id: 22, bot_id: 3, title: '运行中任务', status: 'running', kind: 'agent', node_id: 7 },
      ],
    });
    const merged = mergeNodeWorkload(node, workload);
    expect(merged.bots).toEqual([
      { id: 3, name: '设计助手', status: 'idle', owner_type: 'user', owner_id: 1 },
    ]);
    expect(merged.tasks).toEqual([
      {
        id: 22,
        title: '运行中任务',
        status: 'running',
        bot_id: 3,
        bot_name: '设计助手',
        node_id: '7',
        node_name: 'worker-1',
      },
    ]);
  });

  it('attaches local bot sessions to the local node and skips main/archived sessions', () => {
    const local = fallbackLocalNode('本机');
    const nodes = [local];
    const nodesById = buildNodesById(nodes);
    const bot = {
      id: 3,
      name: '设计助手',
      owner_type: 'user',
      owner_id: 1,
    } as Bot;
    const sessions = [
      makeSession({ session_id: 31, bot_id: 3, title: '本地任务', status: 'running', kind: 'agent' }),
      makeSession({ session_id: 32, bot_id: 3, title: '主会话', status: 'running', kind: 'main' }),
      makeSession({ session_id: 33, bot_id: 3, title: '已归档', status: 'archived', kind: 'agent' }),
    ];
    const enriched = enrichNodesWithTasks(nodes, sessions, [bot], nodesById);
    expect(enriched[0].tasks).toEqual([
      {
        id: 31,
        title: '本地任务',
        status: 'running',
        bot_id: 3,
        bot_name: '设计助手',
        node_id: 'local',
        node_name: '本机',
      },
    ]);
  });

  it('converts node ids and pairing links for backend API calls', () => {
    expect(toApiNodeId('12')).toBe(12);
    expect(toApiNodeId('local')).toBe(0);
    expect(toApiNodeId('')).toBe(0);
    expect(toApiNodeId('abc')).toBe(0);
    expect(extractPairingCode('niuniu://node-pair?code=482913')).toBe('482913');
    expect(extractPairingCode('482 913')).toBe('482913');
    expect(extractPairingCode(' 123456 ')).toBe('123456');
  });
});
