import type { Session, SessionKind, SessionStatus } from '@/types/api'

export const SESSION_KINDS: readonly SessionKind[] = ['main', 'agent', 'terminal']

export const SESSION_STATUSES: readonly SessionStatus[] = [
  'queued',
  'running',
  'needs_review',
  'waiting_human',
  'attention',
  'blocked',
  'done',
  'failed',
  'cancelled',
  'archived',
]

export const ACTIVE_SESSION_STATUSES: readonly SessionStatus[] = [
  'queued',
  'running',
  'needs_review',
  'waiting_human',
  'attention',
  'blocked',
]

type RawSession = Record<string, unknown>

function asRecord(value: unknown): RawSession | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? (value as RawSession)
    : null
}

function str(value: unknown, fallback = ''): string {
  return typeof value === 'string' ? value : fallback
}

function num(value: unknown, fallback = 0): number {
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (typeof value === 'string' && value.trim() !== '' && Number.isFinite(Number(value))) {
    return Number(value)
  }
  return fallback
}

function nullableNum(value: unknown): number | null {
  if (value === null || value === undefined || value === '') return null
  const n = num(value, Number.NaN)
  return Number.isFinite(n) ? n : null
}

/**
 * Normalizes a Session payload from any unified Session endpoint into the
 * single frontend `Session` shape. The backend returns two compatible shapes:
 * canonical SessionResponse (numeric `id`) and the enriched sidebar
 * WorkspaceResponse (string `id` + numeric `session_id`); Bot task endpoints
 * still carry `task_type` for kind.
 */
export function normalizeSession(input: unknown): Session {
  const raw = asRecord(input) ?? {}
  const sessionId = num(raw.session_id ?? raw.id)
  const id = str(raw.id) || String(sessionId)
  const runtime = asRecord(raw.runtime) ?? {}
  const title = str(raw.title) || str(raw.name)
  const name = str(raw.name) || str(raw.title)
  const kind = (str(raw.kind) || str(raw.task_type) || 'agent') as SessionKind
  const status = (str(raw.status) || 'queued') as SessionStatus
  const autoStartRaw = raw.auto_start
  const autoStart = typeof autoStartRaw === 'boolean' ? (autoStartRaw ? 1 : 0) : num(autoStartRaw)
  const metadata = asRecord(raw.metadata)
  const contract = raw.contract ?? metadata?.task_contract
  const result = asRecord(raw.result) ?? asRecord(metadata?.task_result)
  return {
    ...(raw as Partial<Session>),
    id,
    session_id: sessionId,
    kind,
    title,
    name,
    project_id: nullableNum(raw.project_id),
    bot_id: nullableNum(raw.bot_id),
    parent_session_id: nullableNum(raw.parent_session_id ?? raw.parent_task_id),
    status,
    status_reason: str(raw.status_reason),
    source: str(raw.source, 'user'),
    source_ref: str(raw.source_ref),
    goal_condition: str(raw.goal_condition),
    contract: contract ?? undefined,
    metadata: metadata ?? null,
    workspace_owned: num(raw.workspace_owned),
    auto_start: autoStart,
    path: str(raw.path),
    runtime: {
      agent_status: str(runtime.agent_status) || str(raw.agent_status),
      agent_session_id: str(runtime.agent_session_id),
      runtime_status: str(runtime.runtime_status),
    },
    cli_type: (str(raw.cli_type) || 'claude') as Session['cli_type'],
    is_studio: num(raw.is_studio),
    agent_status: str(raw.agent_status) || str(runtime.agent_status),
    changes_count: num(raw.changes_count),
    ahead_count: num(raw.ahead_count),
    result: result ?? null,
    created_at: str(raw.created_at),
    updated_at: str(raw.updated_at),
    last_activity_at: raw.last_activity_at ? str(raw.last_activity_at) : undefined,
  }
}

export function normalizeSessions(input: unknown): Session[] {
  return Array.isArray(input) ? input.map(normalizeSession) : []
}

export function sessionNumericId(session: Pick<Session, 'id' | 'session_id'> | number | string): number {
  if (typeof session === 'number') return session
  if (typeof session === 'string') return Number(session)
  if (typeof session.session_id === 'number' && Number.isFinite(session.session_id) && session.session_id > 0) {
    return session.session_id
  }
  return Number(session.id)
}

export function isSessionArchived(session: Pick<Session, 'status' | 'is_archived'>): boolean {
  return session.status === 'archived' || session.is_archived === 1
}

export function isTerminalSessionStatus(status: SessionStatus | string): boolean {
  return status === 'done' || status === 'failed' || status === 'cancelled'
}
