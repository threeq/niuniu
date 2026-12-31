import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from '@tanstack/react-router';
import {
  Bot as BotIcon,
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
import { Switch } from '@/components/ui/switch';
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
import { BotAutomationDialog } from '@/components/bots/bot-automation-dialog';
import { useBots, useBotAutomationRuns, useDeleteBotAutomation, useSetBotAutomationEnabled, useTriggerBotAutomation } from '@/lib/hooks/use-bots';
import { useGlobalAutomations } from '@/lib/hooks/use-global-automations';
import {
  automationActionSummary,
  automationScheduleSummary,
  automationTriggerSummary,
} from '@/lib/bot-automation-utils';
import { cn } from '@/lib/utils';
import type { GlobalBotAutomation } from '@/types/bot';

type EnabledFilter = 'all' | 'enabled' | 'disabled';

interface GlobalAutomationsPanelProps {
  /** Serialized owner scope ("user:1" / "org:10"); undefined = all accessible. */
  owner?: string;
}

function formatTime(value: string | null | undefined, never: string): string {
  if (!value) return never;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}

function automationErrorText(err: unknown): string {
  const message = err instanceof Error ? err.message : String(err);
  if (err && typeof err === 'object' && 'body' in err) {
    const body = (err as { body?: unknown }).body as
      | { error?: { details?: { hint?: unknown; run?: { hint?: unknown } } } }
      | undefined;
    const hint = body?.error?.details?.hint ?? body?.error?.details?.run?.hint;
    if (typeof hint === 'string' && hint && !message.includes(hint)) {
      return `${message} (${hint})`;
    }
  }
  return message;
}

function ownerMatches(owner: string | undefined, ownerType: string, ownerId: number): boolean {
  if (!owner) return true;
  const [type, rawId] = owner.split(':');
  return type === ownerType && rawId === String(ownerId);
}

function GlobalAutomationCard({ auto }: { auto: GlobalBotAutomation }) {
  const { t } = useTranslation('schedules');
  const { t: tBots } = useTranslation('bots');
  const enableMutation = useSetBotAutomationEnabled(auto.bot_id);
  const triggerMutation = useTriggerBotAutomation(auto.bot_id);
  const deleteMutation = useDeleteBotAutomation(auto.bot_id);

  const [editOpen, setEditOpen] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [running, setRunning] = useState(false);
  const [toggling, setToggling] = useState(false);

  const runsQuery = useBotAutomationRuns(auto.bot_id, auto.id, { enabled: historyOpen });
  const runs = useMemo(
    () => [...(runsQuery.data ?? [])].sort((a, b) => b.id - a.id),
    [runsQuery.data],
  );

  const handleToggle = async (enabled: boolean) => {
    setToggling(true);
    try {
      await enableMutation.mutateAsync({ automationId: auto.id, enabled });
      toast.success(enabled ? tBots('automation.enabledToast') : tBots('automation.disabledToast'));
    } catch (err) {
      toast.error(`${tBots('automation.toggleFailed')}: ${automationErrorText(err)}`);
    } finally {
      setToggling(false);
    }
  };

  const handleRunNow = async () => {
    setRunning(true);
    try {
      await triggerMutation.mutateAsync({ automationId: auto.id });
      toast.success(tBots('automation.triggered'));
    } catch (err) {
      toast.error(`${tBots('automation.triggerFailed')}: ${automationErrorText(err)}`);
      setHistoryOpen(true);
    } finally {
      setRunning(false);
    }
  };

  const handleDelete = async () => {
    try {
      await deleteMutation.mutateAsync(auto.id);
      toast.success(tBots('automation.deleted'));
      setDeleteOpen(false);
    } catch (err) {
      toast.error(`${tBots('automation.deleteFailed')}: ${automationErrorText(err)}`);
    }
  };

  return (
    <article
      className="flex flex-col gap-2 rounded-lg border border-border bg-card p-3"
      data-testid={`global-automation-card-${auto.id}`}
    >
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <h3 className="truncate text-sm font-medium text-foreground">{auto.name}</h3>
            <Link
              to="/bots/$id"
              params={{ id: String(auto.bot_id) }}
              className="inline-flex max-w-full items-center gap-1 rounded-md bg-brand-soft px-2 py-0.5 text-[11px] font-medium text-brand hover:underline"
              data-testid={`global-automation-bot-${auto.id}`}
            >
              <BotIcon className="h-3 w-3 shrink-0" aria-hidden="true" />
              <span className="truncate">{auto.bot_name || `#${auto.bot_id}`}</span>
            </Link>
            <span
              className={cn(
                'rounded px-1.5 py-0.5 text-[11px] font-medium',
                auto.enabled ? 'bg-success/15 text-success' : 'bg-muted text-muted-foreground',
              )}
            >
              {auto.enabled ? tBots('automation.enabledBadge') : tBots('automation.disabledBadge')}
            </span>
          </div>
          <p className="mt-1 text-xs text-foreground">{automationActionSummary(auto, tBots)}</p>
          <p className="text-[11px] text-muted-foreground">
            {automationScheduleSummary(auto, tBots)} · {automationTriggerSummary(auto, tBots)}
          </p>
        </div>
        <Switch
          checked={auto.enabled}
          disabled={toggling}
          onCheckedChange={(checked) => void handleToggle(checked)}
          aria-label={tBots('automation.toggleLabel', { name: auto.name })}
        />
      </div>

      <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
        <span>
          {tBots('automation.lastRun')}: {formatTime(auto.last_run_at, tBots('automation.never'))}
        </span>
        <span>
          {tBots('automation.nextRun')}: {formatTime(auto.next_run_at, tBots('automation.never'))}
        </span>
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-7 gap-1 text-xs"
          disabled={running || !auto.enabled}
          aria-label={t('global.rules.runNow')}
          onClick={() => void handleRunNow()}
        >
          <Play className="h-3 w-3" aria-hidden="true" />
          {running ? t('global.rules.runningNow') : t('global.rules.runNow')}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="h-7 gap-1 text-xs"
          aria-label={t('global.rules.history')}
          onClick={() => setHistoryOpen(true)}
        >
          <History className="h-3 w-3" aria-hidden="true" />
          {t('global.rules.history')}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="h-7 gap-1 text-xs"
          aria-label={t('global.rules.edit')}
          onClick={() => setEditOpen(true)}
        >
          <Pencil className="h-3 w-3" aria-hidden="true" />
          {t('global.rules.edit')}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="h-7 gap-1 text-xs text-destructive-text"
          aria-label={t('global.rules.delete')}
          onClick={() => setDeleteOpen(true)}
        >
          <Trash2 className="h-3 w-3" aria-hidden="true" />
          {t('global.rules.delete')}
        </Button>
      </div>

      {editOpen && (
        <BotAutomationDialog
          open={editOpen}
          onOpenChange={setEditOpen}
          botId={auto.bot_id}
          automation={auto}
        />
      )}

      <Dialog open={historyOpen} onOpenChange={setHistoryOpen}>
        <DialogContent className="max-h-screen overflow-y-auto sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>{t('global.rules.historyTitle', { name: auto.name })}</DialogTitle>
            <DialogDescription>{auto.bot_name}</DialogDescription>
          </DialogHeader>
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs text-muted-foreground">
              {t('global.rules.history')} · {runs.length}
            </span>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 gap-1 text-xs"
              onClick={() => void runsQuery.refetch()}
            >
              <RefreshCw className="h-3 w-3" aria-hidden="true" />
              {tBots('automation.refresh')}
            </Button>
          </div>
          <div className="flex flex-col gap-2">
            {runsQuery.isLoading && (
              <p className="text-xs text-muted-foreground">{tBots('automation.historyLoading')}</p>
            )}
            {!runsQuery.isLoading && runs.length === 0 && (
              <p className="text-xs text-muted-foreground">{tBots('automation.historyEmpty')}</p>
            )}
            {runs.map((run) => (
              <div
                key={run.id}
                className="flex flex-col gap-1 rounded-md border p-2 text-xs"
                data-testid={`global-automation-run-${run.id}`}
              >
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
                  <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] font-medium">
                    {tBots(`automation.runStatus.${run.status}`, { defaultValue: run.status })}
                  </span>
                  <span className="text-muted-foreground">
                    {tBots(`automation.triggerType.${run.trigger_type}`, {
                      defaultValue: run.trigger_type,
                    })}
                  </span>
                  <span className="ml-auto text-muted-foreground">
                    {formatTime(run.created_at, tBots('automation.never'))}
                  </span>
                </div>
                {run.error && <p className="text-destructive-text">{run.error}</p>}
                {run.hint && <p className="text-warning">{run.hint}</p>}
              </div>
            ))}
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setHistoryOpen(false)}>
              {tBots('automation.cancel')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{tBots('automation.deleteConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{tBots('automation.deleteConfirmDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteMutation.isPending}>
              {tBots('automation.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={deleteMutation.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleDelete();
              }}
            >
              {deleteMutation.isPending
                ? tBots('automation.saving')
                : tBots('automation.deleteConfirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </article>
  );
}

export function GlobalAutomationsPanel({ owner }: GlobalAutomationsPanelProps) {
  const { t } = useTranslation('schedules');
  const { data, isLoading, isError, error, refetch, isFetching } = useGlobalAutomations(owner);
  const { data: bots = [], isLoading: botsLoading } = useBots();

  const [filter, setFilter] = useState<EnabledFilter>('all');
  const [pickerOpen, setPickerOpen] = useState(false);
  const [dialogBotId, setDialogBotId] = useState<number | null>(null);
  const [dialogOpen, setDialogOpen] = useState(false);

  const automations = useMemo(
    () => [...(data ?? [])].sort((a, b) => b.id - a.id),
    [data],
  );
  const enabledCount = automations.filter((a) => a.enabled).length;
  const disabledCount = automations.length - enabledCount;
  const filtered = useMemo(() => {
    if (filter === 'enabled') return automations.filter((a) => a.enabled);
    if (filter === 'disabled') return automations.filter((a) => !a.enabled);
    return automations;
  }, [automations, filter]);

  const pickableBots = useMemo(
    () => bots.filter((b) => ownerMatches(owner, b.owner_type, b.owner_id)),
    [bots, owner],
  );

  const selectBot = (botId: number) => {
    setPickerOpen(false);
    setDialogBotId(botId);
    setDialogOpen(true);
  };

  return (
    <div className="flex flex-col gap-4" data-testid="global-automations-panel">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1">
          {(
            [
              ['all', t('global.rules.filterAll', { count: automations.length })],
              ['enabled', t('global.rules.filterEnabled', { count: enabledCount })],
              ['disabled', t('global.rules.filterDisabled', { count: disabledCount })],
            ] as [EnabledFilter, string][]
          ).map(([key, label]) => (
            <Button
              key={key}
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => setFilter(key)}
              className={cn(
                'h-7 px-2.5 text-xs',
                filter === key
                  ? 'bg-info/10 text-info hover:bg-info/15 hover:text-info'
                  : 'text-muted-foreground',
              )}
            >
              {label}
            </Button>
          ))}
        </div>
        <div className="flex items-center gap-2">
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-8 w-8 text-muted-foreground"
            aria-label={t('global.refresh')}
            title={t('global.refresh')}
            disabled={isFetching}
            onClick={() => void refetch()}
          >
            <RefreshCw className={cn('h-3.5 w-3.5', isFetching && 'animate-spin')} aria-hidden="true" />
          </Button>
          <Button
            type="button"
            size="sm"
            className="h-8 gap-1 text-xs"
            onClick={() => setPickerOpen(true)}
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            {t('global.rules.new')}
          </Button>
        </div>
      </div>

      {isLoading && (
        <p className="text-xs text-muted-foreground" data-testid="global-automations-loading">
          {t('global.rules.loading')}
        </p>
      )}

      {isError && (
        <div
          className="flex flex-col items-start gap-2 rounded-md border border-destructive/30 bg-destructive/5 p-3 text-xs"
          data-testid="global-automations-error"
        >
          <p className="text-destructive-text">
            {t('global.rules.loadFailed')}: {error instanceof Error ? error.message : String(error)}
          </p>
          <Button type="button" variant="outline" size="sm" className="h-7 text-xs" onClick={() => void refetch()}>
            {t('global.retry')}
          </Button>
        </div>
      )}

      {!isLoading && !isError && filtered.length === 0 && (
        <div
          className="flex flex-col items-center gap-1 rounded-md border border-dashed p-8 text-center"
          data-testid="global-automations-empty"
        >
          <CalendarClock className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
          <p className="text-sm font-medium text-foreground">
            {automations.length === 0 ? t('global.rules.empty') : t('global.rules.emptyFiltered')}
          </p>
          <p className="text-xs text-muted-foreground">{t('global.rules.emptyHint')}</p>
        </div>
      )}

      {!isLoading && !isError && filtered.length > 0 && (
        <div className="flex flex-col gap-2">
          {filtered.map((auto) => (
            <GlobalAutomationCard key={auto.id} auto={auto} />
          ))}
        </div>
      )}

      <Dialog open={pickerOpen} onOpenChange={setPickerOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t('global.rules.pickBotTitle')}</DialogTitle>
            <DialogDescription>{t('global.rules.pickBotDesc')}</DialogDescription>
          </DialogHeader>
          {botsLoading ? (
            <p className="text-xs text-muted-foreground">{t('global.rules.botsLoading')}</p>
          ) : pickableBots.length === 0 ? (
            <p className="text-xs text-muted-foreground">{t('global.rules.noBots')}</p>
          ) : (
            <div className="flex max-h-72 flex-col gap-1 overflow-y-auto">
              {pickableBots.map((bot) => (
                <Button
                  key={bot.id}
                  type="button"
                  variant="outline"
                  className="justify-start gap-2"
                  data-testid={`pick-bot-${bot.id}`}
                  onClick={() => selectBot(bot.id)}
                >
                  <BotIcon className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
                  <span className="truncate">{bot.name}</span>
                </Button>
              ))}
            </div>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setPickerOpen(false)}>
              {t('global.cancel')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {dialogBotId != null && (
        <BotAutomationDialog
          open={dialogOpen}
          onOpenChange={(open) => {
            setDialogOpen(open);
            if (!open) setDialogBotId(null);
          }}
          botId={dialogBotId}
        />
      )}
    </div>
  );
}
