import { useTranslation } from 'react-i18next';
import { Ban } from 'lucide-react';
import type {
  BotMemoryLayersResponse,
  MemoryLayerSummary,
} from '@/types/bot';
import { LayerBoundaryCard } from './memory-shared';
import { formatDate, statusClass } from './memory-utils';

export function BotMemoryOtherSection({
  snapshot,
  layer,
}: {
  snapshot: BotMemoryLayersResponse;
  layer?: MemoryLayerSummary;
}) {
  const { t } = useTranslation('bots');
  const anyDetected = snapshot.other_engines.some((o) => o.exists);

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-other-section">
      <LayerBoundaryCard layer={layer} />

      <div className="flex items-start gap-1.5 rounded-md border border-warm-border bg-warm-muted p-2 text-xs text-muted-foreground">
        <Ban className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>{t('memory.other.excluded')}</span>
      </div>

      {snapshot.other_engines.map((oe) => (
        <section
          key={`${oe.engine}-${oe.workspace_id}`}
          className="flex flex-col gap-1.5 rounded-md border border-warm-border p-2 text-xs"
          data-testid={`other-engine-${oe.engine}-${oe.workspace_id}`}
        >
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-semibold text-foreground">
              {t('memory.other.claudeTitle')} · {oe.workspace_name}
            </span>
            <span className={`rounded px-1 py-px ${oe.exists ? statusClass('read_only') : statusClass('archived')}`}>
              {oe.exists ? t('memory.other.detected') : t('memory.other.notDetectedShort')}
            </span>
          </div>
          <span className="break-all text-muted-foreground">{oe.path || '—'}</span>
          {!oe.exists ? (
            <span className="text-muted-foreground">{t('memory.other.notDetected')}</span>
          ) : oe.entries.length === 0 ? (
            <span className="text-muted-foreground">{t('memory.emptyLayer')}</span>
          ) : (
            <div className="flex flex-col gap-1.5">
              {oe.entries.map((e) => (
                <div
                  key={`${e.path}`}
                  className="flex flex-col gap-0.5 border-b pb-1.5"
                  data-testid={`other-engine-entry-${e.name}`}
                >
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="font-medium text-foreground">{e.title}</span>
                    {e.type && (
                      <span className="rounded bg-muted px-1 py-px text-muted-foreground">
                        {e.type}
                      </span>
                    )}
                    <span className="text-muted-foreground">{formatDate(e.updated_at)}</span>
                  </div>
                  {e.description && <p className="text-foreground">{e.description}</p>}
                  <p className="whitespace-pre-wrap text-foreground">{e.content}</p>
                  <span className="break-all text-muted-foreground">{e.path}</span>
                </div>
              ))}
            </div>
          )}
        </section>
      ))}

      {!anyDetected && (
        <p className="text-xs text-muted-foreground">{t('memory.other.noneDetected')}</p>
      )}
    </div>
  );
}
