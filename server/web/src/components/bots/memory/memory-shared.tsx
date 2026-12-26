import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, Lock, RefreshCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { layerReasonKey } from './memory-utils';
import { cn } from '@/lib/utils';
import type { BotMemoryCounts, BotMemoryLayerKey } from '@/types/bot';

export function LayerCounts({
  counts,
  className,
}: {
  counts: BotMemoryCounts;
  className?: string;
}) {
  const { t } = useTranslation('bots');
  const chips: Array<{ key: string; label: string; className: string }> = [];
  if (counts.active > 0) {
    chips.push({
      key: 'active',
      label: t('memoryCenter.activeCount', { count: counts.active }),
      className: 'bg-success/10 text-success',
    });
  }
  if (counts.expired > 0) {
    chips.push({
      key: 'expired',
      label: t('memoryCenter.expiredCount', { count: counts.expired }),
      className: 'bg-warning/10 text-warning',
    });
  }
  if (counts.deleted > 0) {
    chips.push({
      key: 'deleted',
      label: t('memoryCenter.deletedCount', { count: counts.deleted }),
      className: 'bg-destructive/10 text-destructive-text',
    });
  }
  if (counts.superseded > 0) {
    chips.push({
      key: 'superseded',
      label: t('memoryCenter.supersededCount', { count: counts.superseded }),
      className: 'bg-muted text-muted-foreground',
    });
  }
  if ((counts.closed ?? 0) > 0) {
    chips.push({
      key: 'closed',
      label: t('memoryCenter.closedCount', { count: counts.closed }),
      className: 'bg-muted text-muted-foreground',
    });
  }
  if (chips.length === 0) {
    chips.push({
      key: 'total',
      label: t('memoryCenter.totalCount', { count: counts.total }),
      className: 'bg-muted text-muted-foreground',
    });
  }
  return (
    <div className={cn('flex flex-wrap items-center gap-1', className)}>
      {chips.map((chip) => (
        <span
          key={chip.key}
          className={cn('rounded px-1.5 py-px text-[11px] font-medium', chip.className)}
        >
          {chip.label}
        </span>
      ))}
    </div>
  );
}

export function StoragePaths({ paths }: { paths?: string[] }) {
  const { t } = useTranslation('bots');
  const list = (paths ?? []).filter(Boolean);
  if (list.length === 0) return null;
  const unique = Array.from(new Set(list));
  return (
    <div className="flex flex-col gap-1 rounded-md bg-muted/60 p-2 text-[11px] text-muted-foreground">
      <span className="font-medium text-foreground">{t('memoryCenter.storagePath')}</span>
      {unique.map((p) => (
        <code key={p} className="break-all font-mono text-[11px] text-muted-foreground">
          {p}
        </code>
      ))}
    </div>
  );
}

export function LayerEmptyState({
  title,
  hint,
  testId,
}: {
  title: string;
  hint?: string;
  testId?: string;
}) {
  return (
    <div className="rounded-md border border-dashed p-3 text-xs" data-testid={testId}>
      <p className="text-muted-foreground">{title}</p>
      {hint && <p className="mt-1 text-[11px] text-muted-foreground">{hint}</p>}
    </div>
  );
}

export function LayerLoading({ label }: { label: string }) {
  return (
    <div className="flex items-center gap-2 rounded-md border border-dashed p-3 text-xs text-muted-foreground">
      <RefreshCw className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
      <span>{label}</span>
    </div>
  );
}

export function LayerError({
  message,
  onRetry,
  retryLabel,
}: {
  message: string;
  onRetry: () => void;
  retryLabel: string;
}) {
  return (
    <div className="flex items-center justify-between gap-2 rounded-md border border-destructive/40 bg-destructive/5 p-3 text-xs">
      <span className="text-destructive-text">{message}</span>
      <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={onRetry}>
        {retryLabel}
      </Button>
    </div>
  );
}

interface MemoryLayerSectionProps {
  layerKey: BotMemoryLayerKey;
  title: string;
  description: string;
  meta: string;
  icon: ReactNode;
  counts?: BotMemoryCounts;
  readOnly?: boolean;
  controllable?: boolean;
  available?: boolean;
  reason?: string;
  storagePaths?: string[];
  expanded: boolean;
  onToggle: () => void;
  children: ReactNode;
}

export function MemoryLayerSection({
  layerKey,
  title,
  description,
  meta,
  icon,
  counts,
  readOnly,
  controllable,
  available = true,
  reason,
  storagePaths,
  expanded,
  onToggle,
  children,
}: MemoryLayerSectionProps) {
  const { t } = useTranslation('bots');
  const headerId = `memory-layer-header-${layerKey}`;
  const bodyId = `memory-layer-body-${layerKey}`;
  return (
    <section
      className="rounded-lg border border-warm-border bg-warm-surface"
      data-testid={`memory-layer-${layerKey}`}
    >
      <button
        id={headerId}
        type="button"
        aria-expanded={expanded}
        aria-controls={bodyId}
        onClick={onToggle}
        className="flex w-full items-start gap-2 rounded-t-lg p-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {expanded ? (
          <ChevronDown className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        ) : (
          <ChevronRight className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        )}
        <span className="mt-0.5 shrink-0 text-brand" aria-hidden="true">
          {icon}
        </span>
        <span className="min-w-0 flex-1">
          <span className="flex flex-wrap items-center gap-1.5">
            <span className="text-sm font-semibold text-foreground">{title}</span>
            {readOnly && (
              <span className="inline-flex items-center gap-0.5 rounded bg-muted px-1.5 py-px text-[11px] text-muted-foreground">
                <Lock className="h-3 w-3" aria-hidden="true" />
                {t('memoryCenter.readOnly')}
              </span>
            )}
            {controllable && (
              <span className="rounded bg-warning/10 px-1.5 py-px text-[11px] text-warning">
                {t('memoryCenter.controlled')}
              </span>
            )}
            {!available && (
              <span className="rounded bg-muted px-1.5 py-px text-[11px] text-muted-foreground">
                {t('memoryCenter.reasonUnavailable')}
              </span>
            )}
          </span>
          <span className="mt-1 block text-xs text-muted-foreground">{description}</span>
          <span className="mt-0.5 block text-[11px] text-muted-foreground">{meta}</span>
          {counts && <LayerCounts counts={counts} className="mt-1.5" />}
        </span>
      </button>
      {expanded && (
        <div
          id={bodyId}
          role="region"
          aria-labelledby={headerId}
          className="flex flex-col gap-3 border-t border-warm-border p-3"
        >
          {!available ? (
            <LayerEmptyState title={t(layerReasonKey(reason))} />
          ) : (
            <>
              <StoragePaths paths={storagePaths} />
              {children}
            </>
          )}
        </div>
      )}
    </section>
  );
}
