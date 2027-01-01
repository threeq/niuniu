import type { Bot } from './bot';
import type { Session } from './api';

export type NodeStatus = 'pending' | 'online' | 'offline' | 'removed' | string;
export type NodeKind = 'local' | 'paired' | 'team' | 'cloud' | string;

export interface NodeCapabilities {
  clis: string[];
  tools: string[];
  gpu: boolean;
  raw?: Record<string, unknown>;
}

export interface NodeWorkloadBot {
  id?: number;
  name: string;
  status?: string;
  owner_type?: string;
  owner_id?: number;
}

export interface NodeWorkloadTask {
  id?: number;
  title: string;
  status?: string;
  bot_id?: number | null;
  bot_name?: string | null;
  node_id?: string | null;
  node_name?: string | null;
}

export interface NodeInfo {
  id: string;
  name: string;
  kind: NodeKind;
  status: NodeStatus;
  online: boolean;
  local: boolean;
  removed: boolean;
  isDefault: boolean;
  ownerType: 'user' | 'org';
  ownerId: number | null;
  orgId: number | null;
  orgName: string | null;
  orgSlug: string | null;
  shared: boolean;
  os: string;
  arch: string;
  version: string;
  fingerprint: string;
  capabilities: NodeCapabilities;
  bots: NodeWorkloadBot[];
  tasks: NodeWorkloadTask[];
  pairedAt: string | null;
  lastSeen: string | null;
  revokedAt: string | null;
  createdAt: string | null;
  raw: Record<string, unknown>;
}

export interface NodeRef {
  id: string;
  name: string;
  status: NodeStatus;
  online: boolean;
  removed: boolean;
  local: boolean;
  kind: NodeKind;
  ownerType: 'user' | 'org';
  ownerId: number | null;
  orgName: string | null;
}

export interface NodePairingSession {
  id?: string;
  code: string;
  link?: string | null;
  ttlSeconds: number;
  expiresAt?: string | null;
}

export interface NodeDiscoveryDevice {
  id: string;
  name: string;
  os: string;
  arch: string;
  clis: string[];
  gpu: boolean;
  bots: NodeWorkloadBot[];
  tasks: NodeWorkloadTask[];
  address?: string | null;
  ownerType?: 'user' | 'org';
  ownerId?: number | null;
  orgName?: string | null;
}

type RawRecord = Record<string, unknown>;

function asRecord(value: unknown): RawRecord | null {
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    return value as RawRecord;
  }
  return null;
}

function parseJsonRecord(value: unknown): RawRecord | null {
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (!trimmed) return null;
    try {
      return asRecord(JSON.parse(trimmed));
    } catch {
      return null;
    }
  }
  return asRecord(value);
}

function asString(value: unknown): string {
  if (typeof value === 'string') return value.trim();
  if (typeof value === 'number' && Number.isFinite(value)) return String(value);
  return '';
}

function asNumber(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value)) return value;
  if (typeof value === 'string' && value.trim() !== '' && Number.isFinite(Number(value))) {
    return Number(value);
  }
  return null;
}

function asBool(value: unknown): boolean | null {
  if (typeof value === 'boolean') return value;
  if (typeof value === 'number') return value !== 0;
  if (typeof value === 'string') {
    const lower = value.trim().toLowerCase();
    if (['true', '1', 'yes', 'on'].includes(lower)) return true;
    if (['false', '0', 'no', 'off', ''].includes(lower)) return false;
  }
  return null;
}

function pickString(...values: unknown[]): string {
  for (const value of values) {
    const s = asString(value);
    if (s) return s;
  }
  return '';
}

function pickNumber(...values: unknown[]): number | null {
  for (const value of values) {
    const n = asNumber(value);
    if (n !== null) return n;
  }
  return null;
}

function normalizeStringList(value: unknown): string[] {
  if (value == null) return [];
  if (typeof value === 'string') {
    return value
      .split(/[,·|]/)
      .map((part) => part.trim())
      .filter(Boolean);
  }
  if (Array.isArray(value)) {
    const out: string[] = [];
    for (const item of value) {
      if (typeof item === 'string') {
        const s = item.trim();
        if (s) out.push(s);
      } else if (asRecord(item)) {
        const rec = item as RawRecord;
        if (asBool(rec.available) === false) continue;
        const label = pickString(
          rec.name,
          rec.label,
          rec.id,
          rec.slug,
          rec.cli,
          rec.cli_type,
          rec.type,
        );
        if (label) out.push(label);
      }
    }
    return Array.from(new Set(out));
  }
  const rec = asRecord(value);
  if (rec) {
    return Object.entries(rec)
      .filter(([, v]) => v !== false && v !== null && v !== undefined && v !== 0 && v !== '')
      .map(([k]) => k);
  }
  return [];
}

export function normalizeNodeCapabilities(value: unknown): NodeCapabilities {
  const rec = parseJsonRecord(value) ?? {};
  const clisRaw =
    rec.clis ?? rec.cli ?? rec.cli_types ?? rec.available_clis ?? rec.agents ?? rec.installed_clis;
  const toolsRaw =
    rec.tools ?? rec.toolchains ?? rec.available_tools ?? rec.skills ?? rec.installed_tools;
  const gpuRaw = rec.gpu ?? rec.has_gpu ?? rec.gpu_available ?? rec.gpus;
  let gpu = asBool(gpuRaw) === true;
  if (!gpu && Array.isArray(gpuRaw) && gpuRaw.length > 0) gpu = true;
  if (!gpu && asRecord(gpuRaw)) gpu = Object.keys(gpuRaw as RawRecord).length > 0;
  if (!gpu && typeof gpuRaw === 'number' && gpuRaw > 0) gpu = true;
  return {
    clis: normalizeStringList(clisRaw),
    tools: normalizeStringList(toolsRaw),
    gpu,
    raw: rec,
  };
}

function normalizeWorkloadBot(input: unknown): NodeWorkloadBot | null {
  if (typeof input === 'string') {
    const name = input.trim();
    return name ? { name } : null;
  }
  const rec = asRecord(input);
  if (!rec) return null;
  const name = pickString(rec.name, rec.title, rec.bot_name, rec.label);
  const id = pickNumber(rec.id, rec.bot_id);
  if (!name && id === null) return null;
  return {
    ...(id !== null ? { id } : {}),
    name: name || `Bot #${id}`,
    ...(asString(rec.status) ? { status: asString(rec.status) } : {}),
    ...(asString(rec.owner_type) ? { owner_type: asString(rec.owner_type) } : {}),
    ...(pickNumber(rec.owner_id) !== null ? { owner_id: pickNumber(rec.owner_id)! } : {}),
  };
}

function normalizeWorkloadTask(input: unknown): NodeWorkloadTask | null {
  if (typeof input === 'string') {
    const title = input.trim();
    return title ? { title } : null;
  }
  const rec = asRecord(input);
  if (!rec) return null;
  const id = pickNumber(rec.id, rec.session_id, rec.task_id);
  const title = pickString(rec.title, rec.name, rec.task_title, rec.label);
  if (!title && id === null) return null;
  return {
    ...(id !== null ? { id } : {}),
    title: title || `#${id}`,
    ...(asString(rec.status) ? { status: asString(rec.status) } : {}),
    ...(pickNumber(rec.bot_id) !== null ? { bot_id: pickNumber(rec.bot_id) } : {}),
    ...(asString(rec.bot_name) ? { bot_name: asString(rec.bot_name) } : {}),
    ...(asString(rec.node_id) ? { node_id: asString(rec.node_id) } : {}),
    ...(asString(rec.node_name) ? { node_name: asString(rec.node_name) } : {}),
  };
}

function normalizeWorkloadList<T>(value: unknown, normalizer: (input: unknown) => T | null): T[] {
  if (!Array.isArray(value)) return [];
  return value.map(normalizer).filter((item): item is T => item !== null);
}

export interface NodeWorkload {
  bots: NodeWorkloadBot[];
  tasks: NodeWorkloadTask[];
}

export function normalizeNodeWorkload(input: unknown): NodeWorkload {
  const rec = asRecord(input) ?? {};
  return {
    bots: normalizeWorkloadList(rec.bots ?? rec.bot_summaries, normalizeWorkloadBot),
    tasks: normalizeWorkloadList(
      rec.tasks ?? rec.sessions ?? rec.session_summaries,
      normalizeWorkloadTask,
    ),
  };
}

export function mergeNodeWorkload(
  node: NodeInfo,
  workload?: NodeWorkload | null,
): NodeInfo {
  if (!workload || (workload.bots.length === 0 && workload.tasks.length === 0)) return node;
  const bots = [...node.bots];
  for (const bot of workload.bots) {
    const exists = bots.some(
      (entry) =>
        (entry.id !== undefined && bot.id !== undefined && entry.id === bot.id) ||
        (entry.id === undefined && bot.id === undefined && entry.name === bot.name),
    );
    if (!exists) bots.push(bot);
  }
  const tasks = [...node.tasks];
  for (const task of workload.tasks) {
    if (task.id !== undefined && tasks.some((entry) => entry.id === task.id)) continue;
    const botName =
      task.bot_name ??
      (task.bot_id !== undefined
        ? bots.find((bot) => bot.id === task.bot_id)?.name ?? null
        : null);
    tasks.push({
      ...task,
      ...(botName ? { bot_name: botName } : {}),
      node_id: task.node_id ?? node.id,
      node_name: task.node_name ?? node.name,
    });
  }
  return { ...node, bots, tasks };
}

export function normalizeNode(input: unknown): NodeInfo | null {
  const rec = asRecord(input);
  if (!rec) return null;
  const inventory = parseJsonRecord(rec.inventory) ?? {};
  const rawId = pickString(rec.id, rec.node_id);
  const rawKind = pickString(rec.kind, rec.type, rec.node_kind).toLowerCase();
  const localFlag = asBool(rec.local ?? rec.is_local) === true;
  const kind: NodeKind = rawKind || (localFlag ? 'local' : 'paired');
  const local = localFlag || kind === 'local';
  const id = rawId || (local ? 'local' : '');
  if (!id) return null;

  const revokedAt = pickString(rec.revoked_at, rec.removed_at) || null;
  const rawStatus = pickString(rec.status, rec.node_status).toLowerCase();
  const removed = rawStatus === 'removed' || !!revokedAt;
  const explicitOnline = asBool(rec.online);
  let status: NodeStatus = rawStatus || (explicitOnline === true ? 'online' : local ? 'online' : 'offline');
  if (removed) status = 'removed';
  const online = !removed && status !== 'offline' && status !== 'pending' && (status === 'online' || explicitOnline === true);
  if (!removed) status = online ? 'online' : status === 'pending' ? 'pending' : 'offline';

  const caps = normalizeNodeCapabilities(rec.capabilities);
  const os = pickString(rec.os, rec.os_name, caps.raw?.os);
  const arch = pickString(rec.arch, rec.architecture, caps.raw?.arch);
  const ownerRec = asRecord(rec.owner);
  const orgRec = asRecord(rec.org) ?? asRecord(rec.organization);
  const ownerType: 'user' | 'org' =
    pickString(rec.owner_type, ownerRec?.type).toLowerCase() === 'org' ? 'org' : 'user';
  const ownerId = pickNumber(rec.owner_id, ownerRec?.id);
  const orgId = pickNumber(
    rec.org_id,
    rec.organization_id,
    orgRec?.id,
    ownerType === 'org' ? ownerId : null,
  );
  const orgName =
    pickString(rec.org_name, rec.organization_name, orgRec?.name, ownerRec?.name) || null;
  const orgSlug = pickString(rec.org_slug, orgRec?.slug) || null;
  const shared =
    asBool(rec.shared ?? rec.is_shared ?? rec.org_shared) === true ||
    ownerType === 'org' ||
    orgId !== null;

  const botsRaw = rec.bots ?? inventory.bots ?? inventory.bot_summaries ?? inventory.bot_list;
  const tasksRaw =
    rec.tasks ?? inventory.tasks ?? inventory.task_summaries ?? inventory.session_summaries;

  return {
    id,
    name: pickString(rec.name, rec.hostname, rec.node_name) || (local ? 'Local' : `Node ${id}`),
    kind,
    status,
    online,
    local,
    removed,
    isDefault: asBool(rec.is_default ?? rec.default) === true || local,
    ownerType,
    ownerId,
    orgId,
    orgName,
    orgSlug,
    shared,
    os,
    arch,
    version: pickString(rec.version, rec.agent_version, caps.raw?.version),
    fingerprint: pickString(
      rec.fingerprint,
      rec.identity_fingerprint,
      rec.public_key_fingerprint,
    ),
    capabilities: caps,
    bots: normalizeWorkloadList(botsRaw, normalizeWorkloadBot),
    tasks: normalizeWorkloadList(tasksRaw, normalizeWorkloadTask),
    pairedAt: pickString(rec.paired_at) || null,
    lastSeen: pickString(rec.last_seen, rec.last_seen_at, rec.last_heartbeat_at) || null,
    revokedAt,
    createdAt: pickString(rec.created_at, rec.created) || null,
    raw: rec,
  };
}

export function normalizeNodes(input: unknown): NodeInfo[] {
  if (Array.isArray(input)) {
    return input.map(normalizeNode).filter((n): n is NodeInfo => n !== null);
  }
  const rec = asRecord(input);
  if (!rec) return [];
  const list = rec.nodes ?? rec.items ?? rec.data;
  if (Array.isArray(list)) {
    return list.map(normalizeNode).filter((n): n is NodeInfo => n !== null);
  }
  return [];
}

export function normalizeNodeDiscovery(input: unknown): NodeDiscoveryDevice[] {
  const list = Array.isArray(input)
    ? input
    : (() => {
        const rec = asRecord(input);
        const raw = rec?.devices ?? rec?.items ?? rec?.nodes;
        return Array.isArray(raw) ? raw : [];
      })();
  const out: NodeDiscoveryDevice[] = [];
  for (const item of list) {
    const rec = asRecord(item);
    if (!rec) continue;
    const id = pickString(rec.id, rec.node_id, rec.device_id, rec.fingerprint, rec.pairing_code);
    if (!id) continue;
    const caps = normalizeNodeCapabilities(rec.capabilities);
    const inventory = parseJsonRecord(rec.inventory) ?? {};
    const ownerRec = asRecord(rec.owner);
    const ownerType = pickString(rec.owner_type, ownerRec?.type).toLowerCase() === 'org' ? 'org' : 'user';
    out.push({
      id,
      name: pickString(rec.name, rec.hostname, rec.device_name) || id,
      os: pickString(rec.os, rec.os_name, caps.raw?.os),
      arch: pickString(rec.arch, rec.architecture, caps.raw?.arch),
      clis: normalizeStringList(rec.clis) .length
        ? normalizeStringList(rec.clis)
        : caps.clis,
      gpu: asBool(rec.gpu) === true || caps.gpu,
      bots: normalizeWorkloadList(
        rec.bots ?? inventory.bots ?? inventory.bot_summaries,
        normalizeWorkloadBot,
      ),
      tasks: normalizeWorkloadList(
        rec.tasks ?? inventory.tasks ?? inventory.task_summaries,
        normalizeWorkloadTask,
      ),
      address: pickString(rec.address, rec.host, rec.addr) || null,
      ownerType,
      ownerId: pickNumber(rec.owner_id, ownerRec?.id),
      orgName: pickString(rec.org_name, ownerRec?.name) || null,
    });
  }
  return out;
}

export function normalizeNodePairing(input: unknown): NodePairingSession | null {
  const rec = asRecord(input);
  if (!rec) return null;
  const code = pickString(rec.code, rec.pairing_code, rec.pair_code);
  if (!code) return null;
  const ttlSeconds =
    pickNumber(rec.ttl_seconds, rec.ttl, rec.expires_in) ??
    (asString(rec.expires_at) ? Math.max(0, Math.round((Date.parse(asString(rec.expires_at)) - Date.now()) / 1000)) : 600);
  return {
    ...(asString(rec.id) ? { id: asString(rec.id) } : {}),
    code,
    link: pickString(rec.link, rec.pairing_link, rec.url) || null,
    ttlSeconds,
    expiresAt: pickString(rec.expires_at) || null,
  };
}

export function fallbackLocalNode(name = 'Local'): NodeInfo {
  return {
    id: 'local',
    name,
    kind: 'local',
    status: 'online',
    online: true,
    local: true,
    removed: false,
    isDefault: true,
    ownerType: 'user',
    ownerId: null,
    orgId: null,
    orgName: null,
    orgSlug: null,
    shared: false,
    os: '',
    arch: '',
    version: '',
    fingerprint: '',
    capabilities: { clis: [], tools: [], gpu: false },
    bots: [],
    tasks: [],
    pairedAt: null,
    lastSeen: null,
    revokedAt: null,
    createdAt: null,
    raw: {},
  };
}

export function ensureLocalNode(nodes: readonly NodeInfo[], localName = 'Local'): NodeInfo[] {
  if (nodes.some((node) => node.local || node.isDefault)) return [...nodes];
  return [fallbackLocalNode(localName), ...nodes];
}

export function isNodeRemoved(
  node: Pick<NodeInfo, 'status' | 'revokedAt'> & { removed?: boolean },
): boolean {
  return node.removed === true || node.status === 'removed' || !!node.revokedAt;
}

export function isOrgNode(node: Pick<NodeInfo, 'ownerType' | 'orgId' | 'orgName' | 'shared' | 'kind'>): boolean {
  return (
    node.ownerType === 'org' ||
    node.orgId !== null ||
    !!node.orgName ||
    node.shared ||
    node.kind === 'team'
  );
}

export function nodeOsLabel(node: Pick<NodeInfo, 'os' | 'arch'>): string {
  const os = node.os.trim();
  const arch = node.arch.trim();
  if (os && arch && !os.toLowerCase().includes(arch.toLowerCase())) return `${os} · ${arch}`;
  return os || arch;
}

export function nodeCliLabels(node: Pick<NodeInfo, 'capabilities'>): string[] {
  if (node.capabilities.clis.length > 0) return node.capabilities.clis;
  return node.capabilities.tools;
}

export function sortNodes(nodes: readonly NodeInfo[]): NodeInfo[] {
  return [...nodes].sort((a, b) => {
    if (a.local !== b.local) return a.local ? -1 : 1;
    if (a.online !== b.online) return a.online ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
}

function nodeRefFromNode(node: NodeInfo, overrides?: Partial<NodeRef>): NodeRef {
  return {
    id: node.id,
    name: node.name,
    status: node.status,
    online: node.online,
    removed: isNodeRemoved(node),
    local: node.local,
    kind: node.kind,
    ownerType: node.ownerType,
    ownerId: node.ownerId,
    orgName: node.orgName,
    ...overrides,
  };
}

function resolveNodeRef(
  input: {
    id?: string;
    name?: string;
    status?: string;
    kind?: string;
    ownerType?: string;
    ownerId?: number | null;
    orgName?: string | null;
    removed?: boolean;
  },
  nodesById?: Map<string, NodeInfo>,
): NodeRef | null {
  const rawId = input.id?.trim() ?? '';
  const node = rawId ? nodesById?.get(rawId) : undefined;
  if (!rawId && !input.name && !input.status && !input.removed) return null;

  const id = rawId || node?.id || '';
  const kind = input.kind || node?.kind || (id === 'local' ? 'local' : 'paired');
  const local = kind === 'local' || id === 'local' || node?.local === true;
  const rawStatus = (input.status || node?.status || '').toLowerCase();
  const missing = rawStatus === 'missing';
  const removed =
    input.removed === true ||
    rawStatus === 'removed' ||
    missing ||
    (node ? isNodeRemoved(node) : false);
  const status: NodeStatus = removed
    ? 'removed'
    : rawStatus || (node ? node.status : local ? 'online' : 'online');
  const online =
    !removed &&
    (node ? node.online : status !== 'offline' && status !== 'pending' && status !== 'missing');
  const ownerType: 'user' | 'org' =
    input.ownerType === 'org' || node?.ownerType === 'org' ? 'org' : 'user';
  return {
    id: id || 'local',
    name: input.name || node?.name || (local ? 'Local' : id),
    status: status === 'online' && !online && rawStatus !== 'online' ? 'offline' : status,
    online,
    removed,
    local,
    kind,
    ownerType,
    ownerId: input.ownerId ?? node?.ownerId ?? null,
    orgName: input.orgName ?? node?.orgName ?? null,
  };
}

export function extractBotNode(
  bot: Pick<
    Bot,
    'node_id' | 'node_name' | 'node_status' | 'node_removed' | 'node_kind' | 'node' | 'settings' | 'owner_type' | 'owner_id'
  >,
  nodesById?: Map<string, NodeInfo>,
): NodeRef | null {
  const settingsNode = bot.settings && typeof bot.settings === 'object' ? bot.settings.node_id : undefined;
  const rawId = bot.node_id ?? bot.node?.id ?? settingsNode;
  const id =
    rawId === null || rawId === undefined ? '' : String(rawId).trim();
  const nodeName = bot.node_name ?? bot.node?.name ?? '';
  const nodeStatus = bot.node_status ?? bot.node?.status ?? '';
  const nodeRemoved = bot.node_removed === true || bot.node?.removed === true;
  const hasExplicitInfo = !!id || !!nodeName || !!nodeStatus || nodeRemoved;
  if (!hasExplicitInfo) return null;
  const normalizedId = id === '0' || id === '' ? 'local' : id;
  const ref = resolveNodeRef(
    {
      id: normalizedId,
      name: nodeName || undefined,
      status: nodeStatus || undefined,
      kind: bot.node_kind ?? undefined,
      ownerType: bot.owner_type,
      ownerId: bot.owner_id,
      removed: nodeRemoved,
    },
    nodesById,
  );
  if (ref && bot.node?.online === true && !ref.removed) {
    ref.online = true;
    if (ref.status === 'offline' || ref.status === 'pending') ref.status = 'online';
  }
  return ref;
}

export function extractSessionNode(
  session: Pick<
    Session,
    'node_id' | 'node_name' | 'node_status' | 'node_removed' | 'node_kind' | 'metadata'
  >,
  nodesById?: Map<string, NodeInfo>,
): NodeRef | null {
  const metadata = asRecord(session.metadata) ?? {};
  const metaNode =
    asRecord(metadata.execution_node) ?? asRecord(metadata.node) ?? asRecord(metadata.runtime_node);
  const rawId =
    session.node_id ??
    metaNode?.node_id ??
    metaNode?.id ??
    metadata.node_id;
  const id = rawId === null || rawId === undefined ? '' : String(rawId).trim();
  const name = session.node_name ?? pickString(metaNode?.node_name, metaNode?.name, metadata.node_name);
  const state = pickString(metaNode?.state, metadata.execution_state);
  const waitReason = pickString(metaNode?.wait_reason, metadata.wait_reason);
  const metaRemoved =
    asBool(metaNode?.removed ?? metadata.node_removed) === true ||
    state === 'node_removed' ||
    waitReason === 'node_removed';
  const metaOffline = state === 'waiting_reconnect' || waitReason === 'waiting_reconnect';
  let status = session.node_status ?? pickString(metaNode?.status, metadata.node_status);
  if (!status && metaRemoved) status = 'removed';
  if (!status && metaOffline) status = 'offline';
  const removed = session.node_removed === true || metaRemoved;
  const hasExplicitInfo = !!id || !!name || !!status || removed;
  if (!hasExplicitInfo) return null;
  return resolveNodeRef(
    {
      id: id === '0' || id === '' ? 'local' : id,
      name: name || undefined,
      status: status || undefined,
      kind: session.node_kind ?? (pickString(metaNode?.kind, metadata.node_kind) || undefined),
      removed,
    },
    nodesById,
  );
}

export function isLocalNodeRef(
  ref: NodeRef | null,
  localNode?: Pick<NodeInfo, 'id' | 'local'> | null,
): boolean {
  if (!ref) return true;
  if (ref.local) return true;
  if (ref.id === 'local') return true;
  return !!localNode && (localNode.local || ref.id === localNode.id);
}

export function nodeRefFromNodeInfo(node: NodeInfo): NodeRef {
  return nodeRefFromNode(node);
}

export function shortNodeName(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return '';
  const dot = trimmed.indexOf(' · ');
  if (dot > 0) return trimmed.slice(0, dot);
  return trimmed;
}

export function buildNodesById(nodes: readonly NodeInfo[] | undefined): Map<string, NodeInfo> {
  const map = new Map<string, NodeInfo>();
  for (const node of nodes ?? []) map.set(node.id, node);
  return map;
}

export function sameOwner(
  node: Pick<NodeInfo, 'ownerType' | 'ownerId' | 'orgId' | 'local'>,
  owner: { type: 'user' | 'org'; id: number },
): boolean {
  if (owner.type === 'org') {
    return node.ownerType === 'org' && (node.ownerId === owner.id || node.orgId === owner.id);
  }
  if (node.ownerType === 'org') return false;
  return node.ownerId === null || node.ownerId === owner.id || node.local;
}
