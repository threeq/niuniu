import { useDeferredValue, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Activity, Lock, Monitor, RotateCcw, Search, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  useBotMemories,
  useDeleteBotMemory,
  useRestoreBotMemory,
} from '@/lib/hooks/use-bots';
import type { BotMemory, BotMemoryRunInfo } from '@/types/bot';
import { cn } from '@/lib/utils';
import {
  formatMemoryTime,
  memoryStatus,
  memoryStatusClass,
} from './memory-utils';
import {
  LayerEmptyState,
  LayerLoading,
} from './memory-shared';

function runStatusClass(status: string): string {
  switch (status) {
    case 'running':
      return 'bg-brand-soft text-brand';
    case 'done':
      return 'bg-success/10 text-success';
    case 'failed':
      return 'bg-destructive/10 text-destructive-text';
    case 'waiting_human':
      return 'bg-warning/10 text-warning';
    default:
      return 'bg-muted text-muted-foreground';
  }
}

export function BotMemoryRunLayer({
  botId,
  runs,
  injectedIds,
  onOpenWorkspaceSession,
}: {
  botId: number | string;
  runs: BotMemoryRunInfo[];
  injectedIds: number[];
  onOpenWorkspaceSession?: (workspaceId: number) => void;
}) {
  const { t } = useTranslation('bots');
  const defaultRunId = useMemo(() => {
    const running = runs.find((r) => r.status === 'running');
    return running?.id ?? runs[0]?.id ?? null;
  }, [runs]);
  const [selectedRunId, setSelectedRunId] = useState<number | null>(null);
  const activeRunId =
    selectedRunId !== null && runs.some((r) => r.id === selectedRunId)
      ? selectedRunId
      : defaultRunId;
  const selectedRun = runs.find((r) => r.id === activeRunId) ?? null;
  const [search, setSearch] = useState('');
  const deferredSearch = useDeferredValue(search);
  const [showInactive, setShowInactive] = useState(false);
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'expired' | 'deleted' | 'superseded'>('all');
  const [now] = useState(() => Date.now());
  const includeInactive = showInactive || (statusFilter !== 'active' && statusFilter !== 'all');
  const injectedSet = useMemo(() => new Set(injectedIds), [injectedIds]);

  const { data: memories, isLoading } = useBotMemories(
    botId,
    useMemo(
      () => ({
        scope: 'run' as const,
        scope_id: activeRunId ?? undefined,
        q: deferredSearch.trim() || undefined,
        include_deleted: includeInactive,
        include_inactive: includeInactive,
        include_superseded: includeInactive,
      }),
      [activeRunId, deferredSearch, includeInactive],
    ),
  );
  const deleteMemory = useDeleteBotMemory(botId);
  const restoreMemory = useRestoreBotMemory(botId);

  const visible = useMemo(() => {
    const rows = memories ?? [];
    return rows.filter((m) => {
      const status = memoryStatus(m, now);
      if (!showInactive && statusFilter === 'all' && status !== 'active') return false;
      if (statusFilter !== 'all' && status !== statusFilter) return false;
      return true;
    });
  }, [memories, now, showInactive, statusFilter]);

  const handleDelete = async (m: BotMemory) => {
    try {
      await deleteMemory.mutateAsync({ memoryId: m.id, confirm: false });
      toast.success(t('memory.deleted'));
    } catch (err) {
      toast.error(`${t('memory.deleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleRestore = async (m: BotMemory) => {
    try {
      await restoreMemory.mutateAsync(m.id);
      toast.success(t('memory.restored'));
    } catch (err) {
      toast.error(`${t('memory.restoreFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  if (runs.length === 0) {
    return (
      <LayerEmptyState
        testId="bot-memory-run-empty"
        title={t('memoryCenter.emptyRun')}
        hint={t('memoryCenter.emptyHintRun')}
      />
    );
  }

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-run-layer">
      <div className="flex flex-col gap-1.5" data-testid="bot-memory-run-list">
        {runs.map((run) => {
          const running = run.status === 'running';
          const selected = run.id === activeRunId;
          return (
            <button
              key={run.id}
              type="button"
              aria-pressed={selected}
              onClick={() => setSelectedRunId(run.id)}
              className={cn(
                'flex flex-col gap-1 rounded-md border p-2 text-left text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
                selected ? 'border-brand bg-brand-soft' : 'border-warm-border hover:bg-warm-muted',
              )}
              data-testid={`bot-memory-run-${run.id}`}
            >
              <span className="flex flex-wrap items-center gap-1.5">
                <Activity className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
                <span className={cn('rounded px-1.5 py-px text-[11px] font-medium', runStatusClass(run.status))}>
                  {running ? t('memoryCenter.runRunning') : run.status}
                </span>
                <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                  {run.task_title || run.input_summary || run.trigger_type}
                </span>
                <span className="text-[11px] text-muted-foreground">
                  {t('memoryCenter.activeCount', { count: run.counts.active })}
                </span>
              </span>
              <span className="flex flex-wrap gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground">
                {run.project_name && <span>{run.project_name}</span>}
                <span>{run.trigger_type}</span>
                <span>{formatMemoryTime(run.created_at)}</span>
              </span>
            </button>
          );
        })}
      </div>

      {selectedRun && (
        <div className="flex flex-col gap-2 rounded-md border p-2 text-xs" data-testid="bot-memory-run-detail">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-semibold text-foreground">
              {t('memoryCenter.runTask')}: {selectedRun.task_title || t('memoryCenter.runNoTask')}
            </span>
            {selectedRun.task_status && (
              <span className="text-muted-foreground">
                {t('memoryCenter.runTaskStatus', { status: selectedRun.task_status })}
              </span>
            )}
          </div>
          <dl className="grid grid-cols-2 gap-x-2 gap-y-1 text-[11px]">
            <dt className="text-muted-foreground">{t('memoryCenter.runStatus')}</dt>
            <dd className="text-foreground">{selectedRun.status}</dd>
            <dt className="text-muted-foreground">{t('memoryCenter.runProject')}</dt>
            <dd className="text-foreground">{selectedRun.project_name || `#${selectedRun.project_id}`}</dd>
            <dt className="text-muted-foreground">{t('memoryCenter.runTrigger')}</dt>
            <dd className="text-foreground">
              {selectedRun.trigger_type}
              {selectedRun.trigger_ref ? ` · ${selectedRun.trigger_ref}` : ''}
            </dd>
            <dt className="text-muted-foreground">{t('memoryCenter.runStarted')}</dt>
            <dd className="text-foreground">{formatMemoryTime(selectedRun.started_at)}</dd>
            <dt className="text-muted-foreground">{t('memoryCenter.runFinished')}</dt>
            <dd className="text-foreground">{formatMemoryTime(selectedRun.finished_at)}</dd>
          </dl>
          {selectedRun.input_summary && (
            <div>
              <span className="text-[11px] text-muted-foreground">{t('memoryCenter.runInput')}</span>
              <p className="whitespace-pre-wrap text-foreground">{selectedRun.input_summary}</p>
            </div>
          )}
          {selectedRun.output_summary && (
            <div>
              <span className="text-[11px] text-muted-foreground">{t('memoryCenter.runOutput')}</span>
              <p className="whitespace-pre-wrap text-foreground">{selectedRun.output_summary}</p>
            </div>
          )}
          {selectedRun.error && (
            <div>
              <span className="text-[11px] text-destructive-text">{t('memoryCenter.runError')}</span>
              <p className="whitespace-pre-wrap text-destructive-text">{selectedRun.error}</p>
            </div>
          )}
          {selectedRun.workspace_id && (
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[11px] text-muted-foreground">
                {t('memoryCenter.runWorkspace')}: #{selectedRun.workspace_id}
              </span>
              {onOpenWorkspaceSession && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-7 gap-1 px-2 text-xs"
                  onClick={() => onOpenWorkspaceSession(selectedRun.workspace_id!)}
                >
                  <Monitor className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('memoryCenter.runOpenSession')}
                </Button>
              )}
            </div>
          )}
        </div>
      )}

      <section className="flex flex-col gap-2" data-testid="bot-memory-run-memories">
        <h4 className="text-xs font-semibold text-foreground">{t('memoryCenter.runMemoriesTitle')}</h4>
        <div className="relative">
          <Search
            className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
            aria-hidden="true"
          />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t('memoryCenter.runSearchPlaceholder')}
            aria-label={t('memoryCenter.runSearchPlaceholder')}
            className="h-8 pl-7 text-xs"
          />
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Select
            value={statusFilter}
            onValueChange={(v) => setStatusFilter(v as typeof statusFilter)}
          >
            <SelectTrigger
              className="h-8 w-28 shrink-0 text-xs"
              aria-label={t('memoryCenter.botStatusLabel')}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all" className="text-xs">{t('memoryCenter.botStatusAll')}</SelectItem>
              <SelectItem value="active" className="text-xs">{t('memory.status.active')}</SelectItem>
              <SelectItem value="expired" className="text-xs">{t('memory.status.expired')}</SelectItem>
              <SelectItem value="deleted" className="text-xs">{t('memory.status.deleted')}</SelectItem>
              <SelectItem value="superseded" className="text-xs">{t('memory.status.superseded')}</SelectItem>
            </SelectContent>
          </Select>
          <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <Checkbox checked={showInactive} onCheckedChange={(v) => setShowInactive(v === true)} />
            {t('memory.showInactive')}
          </label>
        </div>
        {isLoading ? (
          <LayerLoading label={t('memory.loading')} />
        ) : visible.length === 0 ? (
          <LayerEmptyState
            title={(memories ?? []).length === 0 ? t('memoryCenter.emptyRun') : t('memoryCenter.noResults')}
          />
        ) : (
          <div className="flex flex-col gap-1.5">
            {visible.map((m) => {
              const status = memoryStatus(m, now);
              const isCore = m.kind === 'core';
              return (
                <div
                  key={m.id}
                  className="flex flex-col gap-1 border-b pb-2 text-xs"
                  data-testid={`run-memory-item-${m.id}`}
                >
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="rounded bg-muted px-1 py-px text-muted-foreground">{m.kind}</span>
                    <span className={`rounded px-1 py-px ${memoryStatusClass(status)}`}>
                      {t(`memory.status.${status}`)}
                    </span>
                    {injectedSet.has(m.id) && (
                      <span className="rounded bg-brand-soft px-1 py-px text-[11px] text-brand">
                        {t('memoryCenter.botInjectedBadge')}
                      </span>
                    )}
                    <span className="flex-1" />
                    {status === 'deleted' ? (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        className="h-7 w-7 text-muted-foreground"
                        aria-label={t('memory.restore')}
                        onClick={() => void handleRestore(m)}
                      >
                        <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    ) : isCore ? (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        disabled
                        className="h-7 w-7 text-muted-foreground"
                        aria-label={t('memory.coreProtected')}
                      >
                        <Lock className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    ) : (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
                        aria-label={t('memory.delete')}
                        onClick={() => void handleDelete(m)}
                      >
                        <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    )}
                  </div>
                  <p className="whitespace-pre-wrap text-foreground">{m.content}</p>
                  <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-muted-foreground">
                    <span>
                      {t('memory.confidenceLabel')} {Math.round(m.confidence * 100)}%
                    </span>
                    <span>
                      {t('memory.sourceLabel')}: {m.source_type}
                    </span>
                    <span>{formatMemoryTime(m.updated_at)}</span>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>
    </div>
  );
}
