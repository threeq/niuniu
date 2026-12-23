import { AlertCircle } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';

export function ConnectionStatusBadge({ enabled }: { enabled: boolean }) {
  const { t } = useTranslation('bots');
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center rounded px-1.5 py-px text-[10px] font-medium',
        enabled ? 'bg-success/15 text-success' : 'bg-muted text-muted-foreground',
      )}
    >
      {enabled ? t('connection.status.enabled') : t('connection.status.disabled')}
    </span>
  );
}

export function ConnectionErrorAlert({ message }: { message: string }) {
  return (
    <p
      role="alert"
      className="flex items-start gap-1.5 rounded bg-destructive/10 p-1.5 text-xs text-destructive-text"
    >
      <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 break-words">{message}</span>
    </p>
  );
}
