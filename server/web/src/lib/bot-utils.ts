import type { Bot, BotStatus, SessionPlanNode } from '@/types/bot';
import type { Session, SessionKind, SessionStatus } from '@/types/api';
import type { OwnerRef } from '@/types/org';

export const BOT_TASK_STATUSES: SessionStatus[] = [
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
];

export function botOwnerRef(bot: { owner_type: string; owner_id: number }): OwnerRef {
  return {
    type: bot.owner_type === 'org' ? 'org' : 'user',
    id: bot.owner_id,
  };
}

/** Filter a project list down to the projects owned by `owner`. */
export function projectsForOwner<T extends { owner?: OwnerRef }>(
  projects: readonly T[],
  owner: OwnerRef,
): T[] {
  if (!owner || owner.id <= 0) return [...projects];
  return projects.filter(
    (p) => !p.owner || (p.owner.type === owner.type && p.owner.id === owner.id),
  );
}

export type BotTaskTypeFilter = 'all' | SessionKind;
export type BotTaskStatusFilter = 'all' | SessionStatus;

export const BOT_TASK_TYPE_FILTERS: readonly BotTaskTypeFilter[] = ['all', 'agent', 'terminal'];
export const BOT_TASK_STATUS_FILTERS: readonly BotTaskStatusFilter[] = [
  'all',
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
];

export function sortTasksByRecentActivity(tasks: readonly Session[]): Session[] {
  return [...tasks].sort((a, b) => {
    const at = Date.parse(a.last_activity_at || a.updated_at || a.created_at);
    const bt = Date.parse(b.last_activity_at || b.updated_at || b.created_at);
    if (Number.isFinite(at) && Number.isFinite(bt) && at !== bt) return bt - at;
    return Number(b.id) - Number(a.id);
  });
}

export function filterBotTasks(
  tasks: readonly Session[],
  typeFilter: BotTaskTypeFilter,
  statusFilter: BotTaskStatusFilter | readonly BotTaskStatusFilter[],
): Session[] {
  const selected = Array.isArray(statusFilter) ? statusFilter : [statusFilter];
  const noStatusFilter = selected.length === 0 || selected.includes('all');
  return sortTasksByRecentActivity(
    tasks.filter(
      (task) =>
        task.kind !== 'main' &&
        (typeFilter === 'all' || task.kind === typeFilter) &&
        (noStatusFilter || selected.includes(task.status)),
    ),
  );
}

export type BotMainActivityState = 'running' | 'waiting_human' | 'waiting_tasks' | 'idle';

export interface BotMainActivity {
  state: BotMainActivityState;
  /** Active subtasks the main session is waiting on (running/queued/blocked). */
  waitingTaskCount: number;
  /** Subtasks waiting for human input/review/attention. */
  humanTaskCount: number;
  activeTaskCount: number;
}

const SUBTASK_HUMAN_STATUSES = new Set<string>([
  'waiting_human',
  'needs_review',
  'attention',
]);
const SUBTASK_WAITING_STATUSES = new Set<string>(['running', 'queued', 'blocked']);

/**
 * Derives the Bot main conversation activity priority:
 * main running > subtasks waiting for human > waiting subtasks > idle.
 * The main session's own needs_review/attention/waiting_human statuses are
 * normal post-turn states (not review tasks) and never count as waiting for
 * human review. Only active subtasks count; done/failed/cancelled/archived
 * tasks are ignored.
 */
export function deriveBotMainActivity(
  bot: Pick<Bot, 'main_session_status' | 'agent_status'>,
  tasks: readonly Session[] | null | undefined,
): BotMainActivity {
  const mainRunning = bot.main_session_status === 'running' || bot.agent_status === 'running';
  const subtasks = (tasks ?? []).filter(
    (task) => task.kind !== 'main' && task.status !== 'archived',
  );
  const waitingSubtasks = subtasks.filter((task) => SUBTASK_WAITING_STATUSES.has(task.status));
  const humanSubtasks = subtasks.filter((task) => SUBTASK_HUMAN_STATUSES.has(task.status));
  const waitingTaskCount = waitingSubtasks.length;
  const humanTaskCount = humanSubtasks.length;
  const activeTaskCount = waitingTaskCount + humanTaskCount;

  if (mainRunning) {
    return { state: 'running', waitingTaskCount, humanTaskCount, activeTaskCount };
  }
  if (humanTaskCount > 0) {
    return { state: 'waiting_human', waitingTaskCount, humanTaskCount, activeTaskCount };
  }
  if (waitingTaskCount > 0) {
    return { state: 'waiting_tasks', waitingTaskCount, humanTaskCount, activeTaskCount };
  }
  return { state: 'idle', waitingTaskCount: 0, humanTaskCount: 0, activeTaskCount: 0 };
}

export function botTaskStatusBadgeClass(status: string): string {
  switch (status) {
    case 'running':
      return 'bg-info/15 text-info';
    case 'needs_review':
      return 'bg-warning/15 text-warning';
    case 'waiting_human':
    case 'attention':
    case 'blocked':
      return 'bg-warning/15 text-warning';
    case 'done':
      return 'bg-success/15 text-success';
    case 'failed':
      return 'bg-destructive/15 text-destructive-text';
    case 'cancelled':
      return 'bg-muted text-muted-foreground line-through';
    case 'archived':
    case 'queued':
      return 'bg-muted text-muted-foreground';
    default:
      return 'bg-muted text-muted-foreground';
  }
}

export function botStatusBadgeClass(status: BotStatus | string): string {
  switch (status) {
    case 'active':
      return 'bg-success/15 text-success';
    case 'paused':
      return 'bg-warning/15 text-warning';
    default:
      return 'bg-muted text-muted-foreground';
  }
}

export function botTaskTypeBadgeClass(_type: string): string {
  // Task type is a neutral category marker; semantic status colors (info for
  // running, warning for waiting, success for done, ...) stay reserved for the
  // status badge so the two chips are never confused.
  return 'bg-warm-muted text-warm-text-muted border border-warm-border';
}

export type BotTemplateId = 'general' | 'ops' | 'support';

export interface BotTemplate {
  id: BotTemplateId;
  labelKey: string;
  descriptionKey: string;
  defaultSoulKey: string;
  defaultCliType: string;
}

export const BOT_TEMPLATES: readonly BotTemplate[] = [
  {
    id: 'general',
    labelKey: 'form.templates.general.label',
    descriptionKey: 'form.templates.general.description',
    defaultSoulKey: 'form.templates.general.soul',
    defaultCliType: 'claude',
  },
  {
    id: 'ops',
    labelKey: 'form.templates.ops.label',
    descriptionKey: 'form.templates.ops.description',
    defaultSoulKey: 'form.templates.ops.soul',
    defaultCliType: 'claude',
  },
  {
    id: 'support',
    labelKey: 'form.templates.support.label',
    descriptionKey: 'form.templates.support.description',
    defaultSoulKey: 'form.templates.support.soul',
    defaultCliType: 'claude',
  },
];

export function botTemplateById(id: string | undefined): BotTemplate {
  return BOT_TEMPLATES.find((tpl) => tpl.id === id) ?? BOT_TEMPLATES[0];
}

export function botTaskDisplaySource(task: Session): string {
  return task.source || 'user';
}

export function botInitials(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return 'B';
  return Array.from(trimmed)[0]?.toUpperCase() ?? 'B';
}

export function taskInstructions(task: Session): string {
  const meta = (task.metadata ?? {}) as Record<string, unknown>;
  const desc = typeof meta.description === 'string' ? meta.description : '';
  const instructions = typeof meta.instructions === 'string' ? meta.instructions : '';
  return desc || instructions || '';
}

export function taskSuggestedCommands(task: Session): string[] {
  const meta = (task.metadata ?? {}) as Record<string, unknown>;
  const raw = meta.suggested_commands;
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((item): item is string => typeof item === 'string')
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
}

export function buildSessionRoute(sessionId: number | string) {
  return { to: '/sessions/$sessionId', params: { sessionId: String(sessionId) } } as const;
}

type TranslateFn = (key: string, options?: Record<string, unknown>) => string;

export function formatBotTaskTimeAgo(iso: string | null | undefined, t: TranslateFn): string {
  if (!iso) return '';
  const then = Date.parse(iso);
  if (!Number.isFinite(then)) return '';
  // Clamp future timestamps (clock skew) to "just now" instead of negatives.
  const minutes = Math.floor(Math.max(0, Date.now() - then) / 60000);
  if (minutes < 1) return t('sidebar.time.justNow');
  if (minutes < 60) return t('sidebar.time.minutes', { count: minutes });
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return t('sidebar.time.hours', { count: hours });
  const days = Math.floor(hours / 24);
  if (days === 1) return t('sidebar.time.yesterday');
  if (days < 30) return t('sidebar.time.days', { count: days });
  return t('sidebar.time.months', { count: Math.floor(days / 30) });
}

function rawResultText(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') return value.trim();
  if (typeof value === 'number' || typeof value === 'boolean') return String(value);
  if (Array.isArray(value)) {
    return value.map(rawResultText).filter(Boolean).join('; ');
  }
  if (typeof value === 'object') {
    try {
      return JSON.stringify(value);
    } catch {
      return '';
    }
  }
  return '';
}

/** Extracts a human-readable summary from metadata.task_result or another result payload. */
export function botTaskResultSummary(result: unknown): string {
  if (result === null || result === undefined) return '';
  if (typeof result === 'string') return result.trim();
  if (typeof result !== 'object' || Array.isArray(result)) return rawResultText(result);
  const obj = result as Record<string, unknown>;
  for (const key of [
    'summary',
    'output',
    'result',
    'content',
    'message',
    'text',
    'error',
    'error_summary',
  ]) {
    const value = obj[key];
    if (typeof value === 'string' && value.trim()) return value.trim();
  }
  const text = rawResultText(obj);
  return text === '{}' || text === '[]' ? '' : text;
}

export interface BotTaskUpstreamSummary {
  text: string;
  kind: 'result' | 'progress' | null;
}

/** Resolves an upstream task summary: structured result first, then the latest progress/result message. */
export function botTaskUpstreamSummary(node: SessionPlanNode | undefined): BotTaskUpstreamSummary {
  if (!node) return { text: '', kind: null };
  const result = botTaskResultSummary(node.result);
  if (result) return { text: result, kind: 'result' };
  const progress = node.latest_progress;
  if (progress && typeof progress.content === 'string' && progress.content.trim()) {
    return {
      text: progress.content.trim(),
      kind: progress.kind === 'result' ? 'result' : 'progress',
    };
  }
  return { text: '', kind: null };
}
