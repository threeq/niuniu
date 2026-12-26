import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Brain, Eraser, Sparkles } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import { useResetBotMemoryLayer } from '@/lib/hooks/use-bots';
import type {
  BotMemoryLayersResponse,
  MemoryLayerSummary,
  MemoryResetTarget,
  NativeMemoryEntry,
  NativeProjectLayer,
} from '@/types/bot';
import { LayerBoundaryCard } from './memory-shared';
import { formatDate, statusClass } from './memory-utils';

function NativeEntry({ entry }: { entry: NativeMemoryEntry }) {
  const { t } = useTranslation('bots');
  return (
    <div
      className="flex flex-col gap-0.5 border-b pb-1.5 text-xs"
      data-testid={`native-memory-entry-${entry.layer}-${entry.id}`}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="font-medium text-foreground">{entry.title}</span>
        <span className="rounded bg-muted px-1 py-px text-muted-foreground">{entry.type}</span>
        {entry.domain && (
          <span className="rounded bg-muted px-1 py-px text-muted-foreground">{entry.domain}</span>
        )}
        <span className={`rounded px-1 py-px ${statusClass(entry.status)}`}>
          {t(`memory.status.${entry.status}`, { defaultValue: entry.status })}
        </span>
        <span className="rounded bg-brand-soft px-1 py-px text-brand">
          {entry.layer === 'user' ? t('memory.native.userShort') : t('memory.native.projectShort')}
        </span>
      </div>
      <p className="whitespace-pre-wrap text-foreground">{entry.content}</p>
      <div className="flex flex-wrap gap-x-2 text-muted-foreground">
        {entry.tags && entry.tags.length > 0 && (
          <span>
            {t('memory.native.tags')}: {entry.tags.join(', ')}
          </span>
        )}
        <span>
          {t('memory.native.lifecycle')}: {entry.lifecycle}
        </span>
        <span>{formatDate(entry.updated_at)}</span>
        {entry.expires_at && (
          <span>
            {t('memory.expiresAt')}: {formatDate(entry.expires_at)}
          </span>
        )}
      </div>
      <span className="break-all text-muted-foreground">{entry.path}</span>
    </div>
  );
}

interface PendingReset {
  target: MemoryResetTarget;
  workspaceId?: number;
  label: string;
  description: string;
}

export function BotMemoryNativeSection({
  botId,
  snapshot,
  layer,
}: {
  botId: number | string;
  snapshot: BotMemoryLayersResponse;
  layer?: MemoryLayerSummary;
}) {
  const { t } = useTranslation('bots');
  const resetLayer = useResetBotMemoryLayer(botId);
  const [pending, setPending] = useState<PendingReset | null>(null);

  const handleReset = async () => {
    if (!pending) return;
    try {
      const res = await resetLayer.mutateAsync({
        layer: 'agent_native',
        target: pending.target,
        workspace_id: pending.workspaceId,
        confirm: true,
      });
      toast.success(
        t('memory.native.resetDoneWithStats', {
          entries: res.removed_entries,
          files: res.removed_files,
          audit: res.audit_event_id ?? '—',
        }),
      );
      setPending(null);
    } catch (err) {
      toast.error(`${t('memory.native.resetFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const userLayer = snapshot.agent_native.user_layer;

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-native-section">
      <LayerBoundaryCard layer={layer} />

      <section
        className="flex flex-col gap-2 rounded-md border border-warm-border p-2 text-xs"
        data-testid="native-user-layer"
      >
        <div className="flex flex-wrap items-center gap-1.5">
          <Brain className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
          <span className="font-semibold text-foreground">{t('memory.native.userLayer')}</span>
          <span className="rounded bg-muted px-1 py-px text-muted-foreground">
            {userLayer.entries.length}
          </span>
          <span className="flex-1" />
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 gap-1 px-2 text-xs"
            onClick={() =>
              setPending({
                target: 'user',
                label: t('memory.native.userLayer'),
                description: t('memory.native.resetUserConfirmDesc'),
              })
            }
          >
            <Eraser className="h-3 w-3" aria-hidden="true" />
            {t('memory.native.resetUser')}
          </Button>
        </div>
        <span className="break-all text-muted-foreground">
          {t('memory.native.dir')}: {userLayer.dir || '—'}
        </span>
        {!userLayer.exists ? (
          <span className="text-muted-foreground">{t('memory.native.notExist')}</span>
        ) : userLayer.entries.length === 0 ? (
          <span className="text-muted-foreground">{t('memory.native.noEntries')}</span>
        ) : (
          <div className="flex flex-col gap-1.5">
            {userLayer.entries.map((e) => (
              <NativeEntry key={`${e.layer}-${e.id}`} entry={e} />
            ))}
          </div>
        )}
      </section>

      {snapshot.agent_native.project_layers.map((pl: NativeProjectLayer) => (
        <section
          key={pl.workspace_id}
          className="flex flex-col gap-2 rounded-md border border-warm-border p-2 text-xs"
          data-testid={`native-project-layer-${pl.workspace_id}`}
        >
          <div className="flex flex-wrap items-center gap-1.5">
            <Sparkles className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
            <span className="font-semibold text-foreground">
              {t('memory.native.projectLayer')} · {pl.workspace_name}
            </span>
            <span className="rounded bg-muted px-1 py-px text-muted-foreground">
              {pl.entries.length}
            </span>
            <span className="flex-1" />
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 gap-1 px-2 text-xs"
              onClick={() =>
                setPending({
                  target: 'project',
                  workspaceId: pl.workspace_id,
                  label: `${t('memory.native.projectLayer')} · ${pl.workspace_name}`,
                  description: t('memory.native.resetProjectConfirmDesc'),
                })
              }
            >
              <Eraser className="h-3 w-3" aria-hidden="true" />
              {t('memory.native.resetProject')}
            </Button>
          </div>
          <span className="break-all text-muted-foreground">
            {t('memory.native.dir')}: {pl.dir}
          </span>
          {!pl.exists ? (
            <span className="text-muted-foreground">{t('memory.native.notExist')}</span>
          ) : pl.entries.length === 0 ? (
            <span className="text-muted-foreground">{t('memory.native.noEntries')}</span>
          ) : (
            <div className="flex flex-col gap-1.5">
              {pl.entries.map((e) => (
                <NativeEntry key={`${e.layer}-${e.id}`} entry={e} />
              ))}
            </div>
          )}

          <div className="flex flex-col gap-1 border-t pt-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium text-foreground">
                {t('memory.native.impression')}
              </span>
              <span className="flex-1" />
              {pl.impression.exists && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-6 gap-1 px-2 text-xs"
                  onClick={() =>
                    setPending({
                      target: 'impression',
                      workspaceId: pl.workspace_id,
                      label: `${t('memory.native.impression')} · ${pl.workspace_name}`,
                      description: t('memory.native.resetImpressionConfirmDesc'),
                    })
                  }
                >
                  <Eraser className="h-3 w-3" aria-hidden="true" />
                  {t('memory.native.resetImpression')}
                </Button>
              )}
            </div>
            {pl.impression.exists ? (
              <>
                <pre className="whitespace-pre-wrap rounded bg-muted p-1.5 text-xs text-foreground">
                  {pl.impression.content}
                </pre>
                <span className="text-muted-foreground">
                  {formatDate(pl.impression.updated_at)} · {pl.impression.path}
                </span>
              </>
            ) : (
              <span className="text-muted-foreground">{t('memory.native.noImpression')}</span>
            )}
          </div>

          {pl.todos.length > 0 && (
            <div className="flex flex-col gap-1 border-t pt-2">
              <span className="font-medium text-foreground">{t('memory.session.todos')}</span>
              {pl.todos.map((todo, idx) => (
                <div key={`${todo.content}-${idx}`} className="flex items-center gap-1.5">
                  <span className={`rounded px-1 py-px ${statusClass(todo.status)}`}>
                    {t(`memory.status.${todo.status}`, { defaultValue: todo.status })}
                  </span>
                  <span className="text-foreground">{todo.active_form || todo.content}</span>
                </div>
              ))}
            </div>
          )}
        </section>
      ))}

      <AlertDialog open={pending !== null} onOpenChange={(open) => !open && setPending(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memory.native.resetConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {pending ? `${pending.label}: ${pending.description}` : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={resetLayer.isPending}>
              {t('common:actions.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={resetLayer.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleReset();
              }}
            >
              {resetLayer.isPending
                ? t('memory.native.resetting')
                : t('memory.native.resetConfirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
