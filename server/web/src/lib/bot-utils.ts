import type { BotStatus, BotTask, BotTaskStatus, BotTaskType } from '@/types/bot';
import type { OwnerRef } from '@/types/org';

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

export type BotTaskTypeFilter = 'all' | BotTaskType;
export type BotTaskStatusFilter = 'all' | BotTaskStatus;

export const BOT_TASK_TYPE_FILTERS: readonly BotTaskTypeFilter[] = ['all', 'agent', 'terminal'];
export const BOT_TASK_STATUS_FILTERS: readonly BotTaskStatusFilter[] = [
  'all',
  'queued',
  'running',
  'waiting_human',
  'blocked',
  'done',
  'failed',
  'cancelled',
];

export function sortTasksByRecentActivity(tasks: readonly BotTask[]): BotTask[] {
  return [...tasks].sort((a, b) => {
    const at = Date.parse(a.last_activity_at || a.updated_at || a.created_at);
    const bt = Date.parse(b.last_activity_at || b.updated_at || b.created_at);
    if (Number.isFinite(at) && Number.isFinite(bt) && at !== bt) return bt - at;
    return b.id - a.id;
  });
}

export function filterBotTasks(
  tasks: readonly BotTask[],
  typeFilter: BotTaskTypeFilter,
  statusFilter: BotTaskStatusFilter | readonly BotTaskStatusFilter[],
): BotTask[] {
  const selected = Array.isArray(statusFilter) ? statusFilter : [statusFilter];
  const noStatusFilter = selected.length === 0 || selected.includes('all');
  return sortTasksByRecentActivity(
    tasks.filter(
      (task) =>
        (typeFilter === 'all' || task.task_type === typeFilter) &&
        (noStatusFilter || selected.includes(task.status)),
    ),
  );
}

export function botTaskStatusBadgeClass(status: string): string {
  switch (status) {
    case 'running':
      return 'bg-info/15 text-info';
    case 'waiting_human':
    case 'blocked':
      return 'bg-warning/15 text-warning';
    case 'done':
      return 'bg-success/15 text-success';
    case 'failed':
      return 'bg-destructive/15 text-destructive-text';
    case 'cancelled':
      return 'bg-muted text-muted-foreground line-through';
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

export function botTaskDisplaySource(task: BotTask): string {
  return task.source || 'user';
}

export function botInitials(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return 'B';
  return Array.from(trimmed)[0]?.toUpperCase() ?? 'B';
}

export function taskInstructions(task: BotTask): string {
  const meta = task.metadata ?? {};
  const desc = typeof meta.description === 'string' ? meta.description : '';
  const instructions = typeof meta.instructions === 'string' ? meta.instructions : '';
  return desc || instructions || '';
}

export function taskSuggestedCommands(task: BotTask): string[] {
  const meta = task.metadata ?? {};
  const raw = meta.suggested_commands;
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((item): item is string => typeof item === 'string')
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
}

export function buildBotTaskRoute(botId: number | string, taskId: number | string) {
  return { to: '/bots/$id/tasks/$taskId', params: { id: String(botId), taskId: String(taskId) } } as const;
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
