import type { BotMemory } from '@/types/bot';

export type BotMemoryStatus = 'active' | 'expired' | 'deleted' | 'superseded';

export function botMemoryStatus(m: BotMemory, now: number): BotMemoryStatus {
  if (m.deleted_at) return 'deleted';
  if (m.superseded_by) return 'superseded';
  if (m.expired_at) return 'expired';
  if (m.expires_at && new Date(m.expires_at).getTime() <= now) return 'expired';
  return 'active';
}

export function statusClass(status: string): string {
  if (status === 'active') return 'bg-success/10 text-success';
  if (status === 'expired') return 'bg-warning/10 text-warning';
  if (status === 'deleted' || status === 'archived') return 'bg-destructive/10 text-destructive-text';
  if (status === 'read_only') return 'bg-info/10 text-info';
  return 'bg-muted text-muted-foreground';
}

export function formatDate(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString();
}

export function truncateText(text: string, max: number): string {
  const runes = Array.from(text);
  if (runes.length <= max) return text;
  return runes.slice(0, max).join('') + '…';
}
