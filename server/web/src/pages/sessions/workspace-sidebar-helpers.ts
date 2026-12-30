import type { Session, SessionStatus } from '@/types/api';

// Source of truth for which session statuses qualify as "needs my attention".
// Order is the lifecycle progression: not started → review → running → urgent.
export const PRIORITY_KINDS = ['not_started', 'needs_review', 'running', 'attention'] as const;
export type PriorityKind = (typeof PRIORITY_KINDS)[number];

export function getStatusDotClass(status: SessionStatus | string): string {
  switch (status) {
    case 'running': return 'bg-success';
    case 'attention':
    case 'failed': return 'bg-destructive';
    case 'needs_review':
    case 'waiting_human':
    case 'blocked': return 'bg-warning';
    case 'queued':
    case 'done':
    case 'cancelled':
    case 'archived': return 'bg-muted-foreground/50';
    default: return 'bg-muted-foreground/50';
  }
}

export function getStatusBadgeClass(status: SessionStatus | string): string {
  switch (status) {
    case 'running': return 'bg-success/15 text-success';
    case 'attention':
    case 'failed': return 'bg-destructive/15 text-destructive';
    case 'needs_review':
    case 'waiting_human':
    case 'blocked': return 'bg-warning/15 text-warning';
    case 'queued': return 'bg-info/15 text-info';
    case 'done':
    case 'cancelled':
    case 'archived': return 'bg-muted text-muted-foreground';
    default: return 'bg-muted text-muted-foreground';
  }
}

export function isStatusPulsing(status: string): boolean {
  return status === 'running';
}

export function formatTimeAgo(dateStr: string): string {
  if (!dateStr) return '';
  const date = new Date(dateStr);
  const now = new Date();
  const diffMs = now.getTime() - date.getTime();
  const diffSec = Math.floor(diffMs / 1000);
  const diffMin = Math.floor(diffSec / 60);
  const diffHour = Math.floor(diffMin / 60);
  const diffDay = Math.floor(diffHour / 24);

  if (diffDay > 0) return `${diffDay}d ago`;
  if (diffHour > 0) return `${diffHour}h ago`;
  if (diffMin > 0) return `${diffMin}m ago`;
  return 'just now';
}

export function formatShortDate(dateStr: string): string {
  if (!dateStr) return '';
  const d = new Date(dateStr);
  if (Number.isNaN(d.getTime())) return '';
  const now = new Date();
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  if (d.getFullYear() === now.getFullYear()) return `${mm}-${dd}`;
  return `${d.getFullYear()}-${mm}-${dd}`;
}

export function formatDuration(startStr: string | undefined, endStr: string | undefined): string {
  if (!startStr || !endStr) return '';
  const start = new Date(startStr).getTime();
  const end = new Date(endStr).getTime();
  if (!Number.isFinite(start) || !Number.isFinite(end)) return '';
  const ms = end - start;
  if (ms <= 0) return '<1m';
  const min = Math.floor(ms / 60000);
  const hr = Math.floor(min / 60);
  const day = Math.floor(hr / 24);
  if (day > 0) return `${day}d`;
  if (hr > 0) return `${hr}h`;
  if (min > 0) return `${min}m`;
  return '<1m';
}

export function formatCompactCount(count: number): string {
  if (!Number.isFinite(count) || count <= 0) return '0';
  if (count > 999) return '999+';
  return String(count);
}

export function getPriorityKind(ws: Session): PriorityKind | null {
  switch (ws.status) {
    case 'attention': return 'attention';
    case 'needs_review': return 'needs_review';
    case 'running': return 'running';
    case 'queued': return 'not_started';
    default: return null;
  }
}
