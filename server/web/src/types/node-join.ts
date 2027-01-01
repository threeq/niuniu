export type NodeJoinState =
  | 'idle'
  | 'discovering'
  | 'pairing'
  | 'connecting'
  | 'online'
  | 'reconnecting'
  | 'disconnected'
  | 'error'
  | string;

export interface NodeJoinStatus {
  state: NodeJoinState;
  serverUrl: string;
  nodeId: number;
  name: string;
  fingerprint: string;
  paired: boolean;
  connected: boolean;
  pairingCode: string;
  pairingUrl: string;
  pairingExpiresAt: string | null;
  pairedAt: string | null;
  lastError: string;
  updatedAt: string;
}

export interface NodeJoinControlPlane {
  name: string;
  host: string;
  address: string;
  port: number;
  url: string;
  version: string;
  hostname: string;
  waiting: boolean;
}

export interface NodeJoinDiscoveryResult {
  controlPlanes: NodeJoinControlPlane[];
  error: string;
}

export interface NodeGatewayStatus {
  running: boolean;
  port: number;
  addresses: string[];
  urls: string[];
  waiting: boolean;
  mdns: boolean;
  serviceName: string;
  lastError: string;
  updatedAt: string;
}

type RawRecord = Record<string, unknown>;

function asRecord(value: unknown): RawRecord | null {
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    return value as RawRecord;
  }
  return null;
}

function asString(value: unknown): string {
  if (typeof value === 'string') return value.trim();
  if (typeof value === 'number' && Number.isFinite(value)) return String(value);
  return '';
}

function asNumber(value: unknown): number {
  if (typeof value === 'number' && Number.isFinite(value)) return value;
  if (typeof value === 'string' && value.trim() !== '' && Number.isFinite(Number(value))) {
    return Number(value);
  }
  return 0;
}

function asBool(value: unknown): boolean {
  if (typeof value === 'boolean') return value;
  if (typeof value === 'number') return value !== 0;
  if (typeof value === 'string') {
    return ['true', '1', 'yes', 'on'].includes(value.trim().toLowerCase());
  }
  return false;
}

function asStringList(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  const out: string[] = [];
  for (const item of value) {
    const s = asString(item);
    if (s) out.push(s);
  }
  return out;
}

export function normalizeNodeJoinStatus(input: unknown): NodeJoinStatus | null {
  const rec = asRecord(input);
  if (!rec) return null;
  const pairingExpiresAt = asString(rec.pairing_expires_at) || null;
  const pairedAt = asString(rec.paired_at) || null;
  return {
    state: asString(rec.state) || 'idle',
    serverUrl: asString(rec.server_url),
    nodeId: asNumber(rec.node_id),
    name: asString(rec.name),
    fingerprint: asString(rec.fingerprint),
    paired: asBool(rec.paired),
    connected: asBool(rec.connected),
    pairingCode: asString(rec.pairing_code),
    pairingUrl: asString(rec.pairing_url),
    pairingExpiresAt,
    pairedAt,
    lastError: asString(rec.last_error),
    updatedAt: asString(rec.updated_at),
  };
}

function normalizeControlPlane(input: unknown): NodeJoinControlPlane | null {
  const rec = asRecord(input);
  if (!rec) return null;
  const address = asString(rec.address);
  const port = asNumber(rec.port);
  const rawUrl = asString(rec.url);
  const fallbackUrl = address && port > 0 ? `http://${address}:${port}` : '';
  const url = rawUrl || fallbackUrl;
  if (!url) return null;
  return {
    name: asString(rec.name),
    host: asString(rec.host),
    address,
    port,
    url,
    version: asString(rec.version),
    hostname: asString(rec.hostname),
    waiting: rec.waiting === undefined ? true : asBool(rec.waiting),
  };
}

export function normalizeNodeJoinDiscovery(input: unknown): NodeJoinDiscoveryResult {
  const rec = asRecord(input);
  const list = Array.isArray(input)
    ? input
    : (() => {
        const raw = rec?.control_planes ?? rec?.controlPlanes ?? rec?.items;
        return Array.isArray(raw) ? raw : [];
      })();
  const controlPlanes: NodeJoinControlPlane[] = [];
  for (const item of list) {
    const cp = normalizeControlPlane(item);
    if (cp) controlPlanes.push(cp);
  }
  return {
    controlPlanes,
    error: rec ? asString(rec.error) : '',
  };
}

export function normalizeNodeGatewayStatus(input: unknown): NodeGatewayStatus {
  const rec = asRecord(input) ?? {};
  return {
    running: asBool(rec.running),
    port: asNumber(rec.port),
    addresses: asStringList(rec.addresses),
    urls: asStringList(rec.urls),
    waiting: asBool(rec.waiting),
    mdns: asBool(rec.mdns),
    serviceName: asString(rec.service_name),
    lastError: asString(rec.last_error),
    updatedAt: asString(rec.updated_at),
  };
}

export function isNodeJoinActiveState(state: NodeJoinState): boolean {
  return (
    state === 'discovering' ||
    state === 'pairing' ||
    state === 'connecting' ||
    state === 'reconnecting'
  );
}

export function isNodeJoinConnected(status: Pick<NodeJoinStatus, 'state' | 'paired' | 'connected'> | null | undefined): boolean {
  if (!status) return false;
  return status.state === 'online' || (status.paired && status.connected);
}
