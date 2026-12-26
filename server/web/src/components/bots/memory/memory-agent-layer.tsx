import { useDeferredValue, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Search, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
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
import {
  useBotAgentNativeMemory,
  useDeleteBotAgentNativeMemory,
} from '@/lib/hooks/use-bots';
import type { BotAgentMemoryEntry } from '@/types/bot';
import {
  formatMemoryTime,
  layerReasonKey,
} from './memory-utils';
import {
  LayerEmptyState,
  LayerLoading,
  LayerCounts,
} from './memory-shared';

function lifecycleClass(lifecycle: string): string {
  if (lifecycle === 'open') return 'bg-success/10 text-success';
  if (lifecycle === 'expired') return 'bg-warning/10 text-warning';
  if (lifecycle === 'deprecated') return 'bg-muted text-muted-foreground';
  return 'bg-muted text-muted-foreground';
}

export function BotMemoryAgentLayer({
  botId,
  workspaceId,
}: {
  botId: number | string;
  workspaceId?: number;
}) {
  const { t } = useTranslation('bots');
  const [search, setSearch] = useState('');
  const deferredSearch = useDeferredValue(search);
  const [lifecycleFilter, setLifecycleFilter] = useState('all');
  const { data, isLoading, isError } = useBotAgentNativeMemory(botId, {
    workspace_id: workspaceId,
    q: deferredSearch.trim() || undefined,
  });
  const deleteEntry = useDeleteBotAgentNativeMemory(botId);
  const [confirmEntry, setConfirmEntry] = useState<BotAgentMemoryEntry | null>(null);

  const handleDelete = async () => {
    if (!confirmEntry) return;
    try {
      await deleteEntry.mutateAsync({
        workspace_id: workspaceId,
        layer: confirmEntry.layer,
        id: confirmEntry.id,
        confirm: true,
      });
      toast.success(t('memoryCenter.agentDeleted'));
      setConfirmEntry(null);
    } catch (err) {
      toast.error(
        `${t('memoryCenter.agentDeleteFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    }
  };

  if (isLoading) return <LayerLoading label={t('memory.loading')} />;
  if (isError || !data) return <LayerEmptyState title={t('memoryCenter.error')} />;

  const visibleLayers = data.layers.map((layer) => ({
    ...layer,
    entries:
      lifecycleFilter === 'all'
        ? layer.entries
        : layer.entries.filter((e) => e.effective_lifecycle === lifecycleFilter),
  }));
  const visibleTotal = visibleLayers.reduce((sum, layer) => sum + layer.entries.length, 0);

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-agent-layer">
      <div className="flex items-center gap-1.5">
        <div className="relative min-w-0 flex-1">
          <Search
            className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
            aria-hidden="true"
          />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t('memoryCenter.agentSearchPlaceholder')}
            aria-label={t('memoryCenter.agentSearchLabel')}
            className="h-8 pl-7 text-xs"
          />
        </div>
        <Select value={lifecycleFilter} onValueChange={setLifecycleFilter}>
          <SelectTrigger
            className="h-8 w-28 shrink-0 text-xs"
            aria-label={t('memoryCenter.agentLifecycle')}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all" className="text-xs">{t('memoryCenter.botStatusAll')}</SelectItem>
            <SelectItem value="open" className="text-xs">open</SelectItem>
            <SelectItem value="expired" className="text-xs">expired</SelectItem>
            <SelectItem value="deprecated" className="text-xs">deprecated</SelectItem>
            <SelectItem value="done" className="text-xs">done</SelectItem>
            <SelectItem value="cancelled" className="text-xs">cancelled</SelectItem>
          </SelectContent>
        </Select>
      </div>
      <p className="text-[11px] text-muted-foreground">{t('memoryCenter.agentReadOnlyHint')}</p>

      {visibleTotal === 0 ? (
        <LayerEmptyState
          testId="bot-memory-agent-empty"
          title={
            deferredSearch.trim() || lifecycleFilter !== 'all'
              ? t('memoryCenter.noResults')
              : t('memoryCenter.emptyAgent')
          }
          hint={
            deferredSearch.trim() || lifecycleFilter !== 'all'
              ? undefined
              : t('memoryCenter.emptyHintAgent')
          }
        />
      ) : (
        visibleLayers.map((layer) => (
          <section
            key={layer.layer}
            className="flex flex-col gap-1.5"
            data-testid={`agent-native-layer-${layer.layer}`}
          >
            <div className="flex flex-col gap-0.5">
              <h4 className="text-xs font-semibold text-foreground">
                {layer.layer === 'user'
                  ? t('memoryCenter.agentLayerUser')
                  : t('memoryCenter.agentLayerProject')}
              </h4>
              <code className="break-all font-mono text-[11px] text-muted-foreground">
                {layer.storage_path}
              </code>
              <LayerCounts counts={layer.counts} />
            </div>
            {!layer.available ? (
              <p className="text-xs text-muted-foreground">{t(layerReasonKey(layer.reason))}</p>
            ) : layer.entries.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('memoryCenter.emptyAgent')}</p>
            ) : (
              <div className="flex flex-col gap-1.5">
                {layer.entries.map((entry) => (
                  <div
                    key={`${entry.layer}-${entry.id}`}
                    className="flex flex-col gap-1 border-b pb-2 text-xs"
                    data-testid={`agent-memory-item-${entry.layer}-${entry.id}`}
                  >
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                        {entry.title}
                      </span>
                      <span className={`rounded px-1 py-px text-[11px] ${lifecycleClass(entry.effective_lifecycle)}`}>
                        {entry.effective_lifecycle}
                      </span>
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
                        aria-label={t('memoryCenter.agentDelete')}
                        onClick={() => setConfirmEntry(entry)}
                      >
                        <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    </div>
                    <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground">
                      {entry.type && (
                        <span>
                          {t('memoryCenter.agentType')}: {entry.type}
                        </span>
                      )}
                      {entry.domain && (
                        <span>
                          {t('memoryCenter.agentDomain')}: {entry.domain}
                        </span>
                      )}
                      <span>
                        {t('memoryCenter.agentLifecycle')}: {entry.lifecycle}
                      </span>
                      <span>
                        {t('memoryCenter.agentUpdated')}: {formatMemoryTime(entry.updated_at)}
                      </span>
                    </div>
                    {entry.tags.length > 0 && (
                      <div className="flex flex-wrap gap-1">
                        {entry.tags.map((tag) => (
                          <span
                            key={tag}
                            className="rounded bg-muted px-1 py-px text-[11px] text-muted-foreground"
                          >
                            {tag}
                          </span>
                        ))}
                      </div>
                    )}
                    <p className="whitespace-pre-wrap text-foreground">{entry.content}</p>
                    <code className="break-all font-mono text-[11px] text-muted-foreground">
                      {entry.storage_path}
                    </code>
                  </div>
                ))}
              </div>
            )}
          </section>
        ))
      )}

      <AlertDialog
        open={confirmEntry !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmEntry(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memoryCenter.agentDeleteTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('memoryCenter.agentDeleteDesc', { storage: confirmEntry?.storage_path ?? '' })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('memoryCenter.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleteEntry.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleDelete();
              }}
            >
              {t('memoryCenter.agentDelete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
