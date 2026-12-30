import { useMemo, useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import {
  CalendarClock,
  History,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-react';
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
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Switch } from '@/components/ui/switch';
import {
  useBotAutomationRuns,
  useBotAutomations,
  useDeleteBotAutomation,
  useSetBotAutomationEnabled,
  useTriggerBotAutomation,
} from '@/lib/hooks/use-bots';
import { BotAutomationDialog } from './bot-automation-dialog';
import { automationActionSummary, automationScheduleSummary, automationTriggerSummary } from '@/lib/bot-automation-utils';
import type { BotAutomation, BotAutomationRun } from '@/types/bot';

interface BotAutomationsPanelProps {
  botId: number | string;
}

function runStatusClass(status: string): string {
  switch (status) {
    case 'success':
      return 'bg-success/15 text-success';
    case 'failed':
      return 'bg-destructive/15 text-destructive-text';
    case 'blocked':
    case 'rate_limited':
    case 'concurrency_limited':
    case 'budget_exceeded':
      return 'bg-warning/15 text-warning';
    case 'running':
      return 'bg-info/15 text-info';
    case 'queued':
      return 'bg-brand-soft text-brand';
    default:
      return 'bg-muted text-muted-foreground';
  }
}

function automationErrorText(err: unknown): string {
  const message = err instanceof Error ? err.message : String(err);
  if (err && typeof err === 'object' && 'body' in err) {
    const body = (err as { body?: unknown }).body as
      | { error?: { details?: { hint?: unknown; run?: { hint?: unknown; error?: unknown } } } }
      | undefined;
    const hint = body?.error?.details?.hint ?? body?.error?.details?.run?.hint;
    if (typeof hint === 'string' && hint && !message.includes(hint)) {
      return `${message} (${hint})`;
    }
  }
  return message;
}

function formatTime(value: string | null | undefined, never: string): string {
  if (!value) return never;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}

function RunDetails({ run, onOpenTask }: { run: BotAutomationRun; onOpenTask: (taskId: number) => void }) {
  const { t } = useTranslation('bots');
  let detailsText = '';
  try {
    detailsText = JSON.stringify(run.details ?? {}, null, 2);
  } catch {
    detailsText = String(run.details);
  }
  return (
    <div className="flex flex-col gap-1 rounded-md border p-2 text-xs" data-testid={`automation-run-${run.id}`}>
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
        <span className={`rounded px-1.5 py-0.5 text-[11px] font-medium ${runStatusClass(run.status)}`}>
          {t(`automation.runStatus.${run.status}`)}
        </span>
        <span className="text-muted-foreground">
          {t(`automation.triggerType.${run.trigger_type}`)}
          {run.trigger_ref ? ` · ${run.trigger_ref}` : ''}
        </span>
        <span className="ml-auto text-muted-foreground">
          {formatTime(run.created_at, t('automation.never'))}
        </span>
      </div>
      {run.error && (
        <p className="text-destructive-text">
          <span className="font-medium">{t('automation.run.error')}: </span>
          {run.error}
        </p>
      )}
      {run.hint && (
        <p className="text-warning">
          <span className="font-medium">{t('automation.run.hint')}: </span>
          {run.hint}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
        {run.cost_usd > 0 && (
          <span>
            {t('automation.run.cost')}: ${run.cost_usd.toFixed(4)}
          </span>
        )}
        {run.source_ref && <span>{t('automation.run.sourceRef', { ref: run.source_ref })}</span>}
        {run.session_id != null && (
          <Button
            type="button"
            variant="link"
            size="sm"
            className="h-auto p-0 text-xs"
            onClick={() => onOpenTask(run.session_id as number)}
          >
            {t('automation.run.taskLink', { id: run.session_id })}
          </Button>
        )}
      </div>
      {detailsText !== '{}' && (
        <details>
          <summary className="cursor-pointer text-muted-foreground">{t('automation.run.details')}</summary>
          <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted p-1.5 text-[11px]">
            {detailsText}
          </pre>
        </details>
      )}
    </div>
  );
}

export function BotAutomationsPanel({ botId }: BotAutomationsPanelProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const qc = useQueryClient();
  const { data: automations, isLoading } = useBotAutomations(botId);
  const enableMutation = useSetBotAutomationEnabled(botId);
  const deleteMutation = useDeleteBotAutomation(botId);
  const triggerMutation = useTriggerBotAutomation(botId);

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<BotAutomation | null>(null);
  const [historyAuto, setHistoryAuto] = useState<BotAutomation | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<BotAutomation | null>(null);
  const [runningId, setRunningId] = useState<number | null>(null);
  const [togglingId, setTogglingId] = useState<number | null>(null);

  const runsQuery = useBotAutomationRuns(botId, historyAuto?.id, { enabled: historyAuto != null });

  const sorted = useMemo(
    () => [...(automations ?? [])].sort((a, b) => b.id - a.id),
    [automations],
  );
  const sortedRuns = useMemo(
    () => [...(runsQuery.data ?? [])].sort((a, b) => b.id - a.id),
    [runsQuery.data],
  );

  const handleToggle = async (auto: BotAutomation, enabled: boolean) => {
    setTogglingId(auto.id);
    try {
      await enableMutation.mutateAsync({ automationId: auto.id, enabled });
      toast.success(enabled ? t('automation.enabledToast') : t('automation.disabledToast'));
    } catch (err) {
      toast.error(`${t('automation.toggleFailed')}: ${automationErrorText(err)}`);
    } finally {
      setTogglingId(null);
    }
  };

  const handleRunNow = async (auto: BotAutomation) => {
    setRunningId(auto.id);
    try {
      await triggerMutation.mutateAsync({ automationId: auto.id });
      toast.success(t('automation.triggered'));
    } catch (err) {
      toast.error(`${t('automation.triggerFailed')}: ${automationErrorText(err)}`);
      await qc.invalidateQueries({ queryKey: ['bot-automation-runs', String(botId)] });
      setHistoryAuto(auto);
    } finally {
      setRunningId(null);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await deleteMutation.mutateAsync(deleteTarget.id);
      toast.success(t('automation.deleted'));
      setDeleteTarget(null);
      if (historyAuto?.id === deleteTarget.id) setHistoryAuto(null);
    } catch (err) {
      toast.error(`${t('automation.deleteFailed')}: ${automationErrorText(err)}`);
    }
  };

  const openCreate = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (auto: BotAutomation) => {
    setEditing(auto);
    setDialogOpen(true);
  };

  const openTask = (taskId: number) => {
    navigate({
      to: '/bots/$id/tasks/$taskId',
      params: { id: String(botId), taskId: String(taskId) },
    });
  };

  return (
    <div className="flex flex-col gap-3" data-testid="bot-automations-panel">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs text-muted-foreground">
          {t('automation.title')} · {(automations ?? []).length}
        </span>
        <Button type="button" size="sm" className="h-8 gap-1 text-xs" onClick={openCreate}>
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          {t('automation.new')}
        </Button>
      </div>

      {isLoading && (
        <p className="text-xs text-muted-foreground">{t('automation.loading')}</p>
      )}

      {!isLoading && sorted.length === 0 && (
        <div className="flex flex-col items-start gap-1 rounded-md border border-dashed p-4">
          <p className="flex items-center gap-1.5 text-sm font-medium">
            <CalendarClock className="h-4 w-4" aria-hidden="true" />
            {t('automation.empty')}
          </p>
          <p className="text-xs text-muted-foreground">{t('automation.emptyHint')}</p>
        </div>
      )}

      {sorted.map((auto) => (
        <section
          key={auto.id}
          className="flex flex-col gap-2 rounded-md border p-3"
          data-testid={`automation-card-${auto.id}`}
        >
          <div className="flex items-start gap-2">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <h4 className="truncate text-sm font-medium text-foreground">{auto.name}</h4>
                <span
                  className={`rounded px-1.5 py-0.5 text-[11px] font-medium ${
                    auto.enabled
                      ? 'bg-success/15 text-success'
                      : 'bg-muted text-muted-foreground'
                  }`}
                >
                  {auto.enabled ? t('automation.enabledBadge') : t('automation.disabledBadge')}
                </span>
              </div>
              <p className="mt-1 text-xs text-foreground">{automationActionSummary(auto, t)}</p>
              <p className="text-[11px] text-muted-foreground">
                {automationScheduleSummary(auto, t)} · {automationTriggerSummary(auto, t)}
              </p>
            </div>
            <Switch
              checked={auto.enabled}
              disabled={togglingId === auto.id}
              onCheckedChange={(checked) => void handleToggle(auto, checked)}
              aria-label={t('automation.toggleLabel', { name: auto.name })}
            />
          </div>

          <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
            <span>
              {t('automation.lastRun')}: {formatTime(auto.last_run_at, t('automation.never'))}
            </span>
            <span>
              {t('automation.nextRun')}: {formatTime(auto.next_run_at, t('automation.never'))}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 gap-1 text-xs"
              disabled={runningId === auto.id || !auto.enabled}
              aria-label={t('automation.runNow')}
              onClick={() => void handleRunNow(auto)}
            >
              <Play className="h-3 w-3" aria-hidden="true" />
              {runningId === auto.id ? t('automation.runningNow') : t('automation.runNow')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 gap-1 text-xs"
              aria-label={t('automation.history')}
              onClick={() => setHistoryAuto(auto)}
            >
              <History className="h-3 w-3" aria-hidden="true" />
              {t('automation.history')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 gap-1 text-xs"
              aria-label={t('automation.edit')}
              onClick={() => openEdit(auto)}
            >
              <Pencil className="h-3 w-3" aria-hidden="true" />
              {t('automation.edit')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 gap-1 text-xs text-destructive-text"
              aria-label={t('automation.delete')}
              onClick={() => setDeleteTarget(auto)}
            >
              <Trash2 className="h-3 w-3" aria-hidden="true" />
              {t('automation.delete')}
            </Button>
          </div>
        </section>
      ))}

      <BotAutomationDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        botId={botId}
        automation={editing}
      />

      <Dialog open={historyAuto != null} onOpenChange={(open) => !open && setHistoryAuto(null)}>
        <DialogContent className="max-h-screen overflow-y-auto sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>
              {historyAuto ? t('automation.historyTitle', { name: historyAuto.name }) : t('automation.history')}
            </DialogTitle>
            <DialogDescription>{t('automation.description')}</DialogDescription>
          </DialogHeader>
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs text-muted-foreground">
              {t('automation.history')} · {sortedRuns.length}
            </span>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 gap-1 text-xs"
              onClick={() => void runsQuery.refetch()}
            >
              <RefreshCw className="h-3 w-3" aria-hidden="true" />
              {t('automation.refresh')}
            </Button>
          </div>
          <div className="flex flex-col gap-2">
            {runsQuery.isLoading && (
              <p className="text-xs text-muted-foreground">{t('automation.historyLoading')}</p>
            )}
            {!runsQuery.isLoading && sortedRuns.length === 0 && (
              <p className="text-xs text-muted-foreground">{t('automation.historyEmpty')}</p>
            )}
            {sortedRuns.map((run) => (
              <RunDetails key={run.id} run={run} onOpenTask={openTask} />
            ))}
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setHistoryAuto(null)}>
              {t('automation.cancel')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog open={deleteTarget != null} onOpenChange={(open) => !open && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('automation.deleteConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('automation.deleteConfirmDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteMutation.isPending}>
              {t('automation.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={deleteMutation.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleDelete();
              }}
            >
              {deleteMutation.isPending ? t('automation.saving') : t('automation.deleteConfirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
