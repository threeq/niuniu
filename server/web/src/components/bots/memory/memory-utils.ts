import type { BotMemory } from '@/types/bot';

export function memoryStatus(
  m: BotMemory,
  now: number,
): 'active' | 'expired' | 'deleted' | 'superseded' {
  if (m.deleted_at) return 'deleted';
  if (m.superseded_by) return 'superseded';
  if (m.expired_at) return 'expired';
  if (m.expires_at && new Date(m.expires_at).getTime() <= now) return 'expired';
  return 'active';
}

export function memoryStatusClass(
  status: 'active' | 'expired' | 'deleted' | 'superseded',
): string {
  if (status === 'active') return 'bg-success/10 text-success';
  if (status === 'expired') return 'bg-warning/10 text-warning';
  if (status === 'deleted') return 'bg-destructive/10 text-destructive-text';
  return 'bg-muted text-muted-foreground';
}

export function formatMemoryTime(value?: string | null): string {
  if (!value) return '—';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}

export function formatByteSize(size: number): string {
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`;
  return `${(size / (1024 * 1024)).toFixed(1)} MB`;
}

export function layerReasonKey(reason?: string): string {
  switch (reason) {
    case 'no_workspace':
      return 'memoryCenter.reasonNoWorkspace';
    case 'no_project':
      return 'memoryCenter.reasonNoProject';
    case 'path_not_allowed':
      return 'memoryCenter.reasonPathNotAllowed';
    default:
      return 'memoryCenter.reasonUnavailable';
  }
}
