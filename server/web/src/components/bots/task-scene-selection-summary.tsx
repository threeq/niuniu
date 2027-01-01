import { useTranslation } from 'react-i18next';
import { Sparkles } from 'lucide-react';
import { cn } from '@/lib/utils';
import {
  taskSceneConfidencePercent,
  taskSceneItemLabel,
  taskSceneItemTooltip,
  taskSceneSelectionModeLabelKey,
  taskSceneSourceLabelKey,
} from '@/lib/task-scene-selection';
import { parseTaskSceneSelection, type TaskSceneSelection } from '@/types/bot';
import type { Session } from '@/types/api';

interface TaskSceneSelectionSummaryProps {
  session: Session;
  selection?: TaskSceneSelection | null;
  className?: string;
}

/**
 * Read-only summary of the scenes selected for a task, sourced from
 * metadata.scene_selection. Legacy tasks without the field render a quiet
 * fallback line instead of an error.
 */
export function TaskSceneSelectionSummary({
  session,
  selection: selectionOverride,
  className,
}: TaskSceneSelectionSummaryProps) {
  const { t } = useTranslation('bots');
  const selection =
    selectionOverride !== undefined
      ? selectionOverride
      : parseTaskSceneSelection(session.metadata?.scene_selection);

  return (
    <section
      className={cn('flex flex-col gap-1.5', className)}
      data-testid="task-scene-selection"
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <Sparkles className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <h3 className="text-xs font-semibold text-foreground">{t('task.sceneSelection')}</h3>
        {selection && (
          <span
            className="rounded bg-warm-muted px-1.5 py-px text-[10px] font-medium text-muted-foreground"
            data-testid="task-scene-selection-mode"
          >
            {t(taskSceneSelectionModeLabelKey(selection.mode))}
          </span>
        )}
      </div>

      {!selection ? (
        <p className="text-xs text-muted-foreground" data-testid="task-scene-selection-empty">
          {t('task.sceneSelectionEmpty')}
        </p>
      ) : selection.items.length === 0 ? (
        <p className="text-xs text-muted-foreground" data-testid="task-scene-selection-empty">
          {t('task.sceneSelectionNone')}
        </p>
      ) : (
        <ul className="flex flex-col gap-1.5">
          {selection.items.map((item) => {
            const percent = taskSceneConfidencePercent(item.confidence);
            const tooltip = taskSceneItemTooltip(item, t);
            return (
              <li
                key={item.scene_id}
                className="flex min-w-0 flex-col gap-0.5 rounded-md border border-warm-border bg-warm-surface px-2 py-1.5"
                data-testid={`task-scene-selection-item-${item.scene_id}`}
                title={tooltip}
              >
                <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                  <span className="min-w-0 truncate text-xs font-medium text-foreground">
                    {taskSceneItemLabel(item)}
                  </span>
                  <span
                    className={cn(
                      'shrink-0 rounded px-1.5 py-px text-[10px] font-medium',
                      item.source === 'default'
                        ? 'bg-warm-muted text-muted-foreground'
                        : item.source === 'explicit'
                          ? 'bg-brand-soft text-brand'
                          : 'bg-warm-muted text-foreground',
                    )}
                  >
                    {t(taskSceneSourceLabelKey(item.source))}
                  </span>
                  {percent !== null && (
                    <span className="shrink-0 text-[10px] tabular-nums text-muted-foreground">
                      {t('taskScene.confidence', { percent })}
                    </span>
                  )}
                </div>
                {item.reason && (
                  <span className="text-[11px] leading-snug text-muted-foreground">{item.reason}</span>
                )}
                {item.attach_error && (
                  <span className="text-[11px] leading-snug text-destructive-text">
                    {t('taskScene.attachFailed', { error: item.attach_error })}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
