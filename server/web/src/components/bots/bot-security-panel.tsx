import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertOctagon, Pause, Play, RefreshCw, ShieldAlert, Square } from 'lucide-react';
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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  useBotKillSwitch,
  useBotSafety,
  useBotSecurityAudit,
  useEmergencyBotRollback,
  useSetBotPaused,
  useStopAllBotAutomations,
} from '@/lib/hooks/use-bots';
import type { BotAuditCategory, BotSecurityAuditParams } from '@/types/bot';

const AUDIT_CATEGORIES: BotAuditCategory[] = [
  'unauthorized_attempt',
  'external_injection',
  'permission_credential_change',
  'approval_bypass',
  'task_config_change',
  'safety_control',
  'other',
];

function formatTime(value: string | null | undefined): string {
  if (!value) return '—';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}

function outcomeClass(outcome: string): string {
  switch (outcome) {
    case 'denied':
      return 'bg-destructive/15 text-destructive-text';
    case 'pending':
      return 'bg-warning/15 text-warning';
    default:
      return 'bg-success/15 text-success';
  }
}

function categoryClass(category: string): string {
  switch (category) {
    case 'unauthorized_attempt':
    case 'approval_bypass':
    case 'external_injection':
      return 'bg-destructive/10 text-destructive-text';
    case 'permission_credential_change':
      return 'bg-warning/10 text-warning';
    default:
      return 'bg-muted text-muted-foreground';
  }
}

type ConfirmAction = 'kill' | 'stopAutomations' | 'emergencyRollback' | null;

export function BotSecurityPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const { data: safety, isLoading: safetyLoading, refetch: refetchSafety } = useBotSafety(botId);

  const [category, setCategory] = useState<'all' | string>('all');
  const [outcome, setOutcome] = useState<'all' | string>('all');
  const auditParams = useMemo<BotSecurityAuditParams>(() => {
    const params: BotSecurityAuditParams = {};
    if (category !== 'all') params.category = category;
    if (outcome !== 'all') params.outcome = outcome;
    return params;
  }, [category, outcome]);

  const { data: audit, isLoading: auditLoading, refetch: refetchAudit } =
    useBotSecurityAudit(botId, auditParams);
  const setKillSwitch = useBotKillSwitch(botId);
  const setPaused = useSetBotPaused(botId);
  const stopAll = useStopAllBotAutomations(botId);
  const emergencyRollback = useEmergencyBotRollback(botId);
  const [confirm, setConfirm] = useState<ConfirmAction>(null);

  const busy =
    setKillSwitch.isPending || setPaused.isPending || stopAll.isPending || emergencyRollback.isPending;

  const run = async (fn: () => Promise<unknown>, successKey: string) => {
    try {
      await fn();
      toast.success(t(successKey));
      setConfirm(null);
    } catch (err) {
      toast.error(`${t('security.actionFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  if (safetyLoading) {
    return <p className="text-xs text-muted-foreground">{t('observability.loading')}</p>;
  }

  const killOn = safety?.kill_switch_enabled ?? false;
  const paused = safety?.bot_status === 'paused';

  return (
    <div className="flex flex-col gap-3" data-testid="bot-security-panel">
      <div className="flex flex-col gap-2 rounded-md border border-border p-2">
        <div className="flex items-center justify-between gap-2">
          <h4 className="flex items-center gap-1 text-xs font-semibold text-foreground">
            <ShieldAlert className="h-3.5 w-3.5" aria-hidden="true" />
            {t('security.safetyTitle')}
          </h4>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-8 w-8"
            aria-label={t('observability.refresh')}
            onClick={() => void refetchSafety()}
          >
            <RefreshCw className="h-4 w-4" aria-hidden="true" />
          </Button>
        </div>

        <div className="flex flex-wrap items-center gap-1 text-xs">
          <span
            className={`rounded px-1.5 py-0.5 ${
              paused ? 'bg-warning/15 text-warning' : 'bg-success/15 text-success'
            }`}
            data-testid="bot-safety-status"
          >
            {t(`status.bot.${safety?.bot_status ?? 'active'}`, {
              defaultValue: safety?.bot_status,
            })}
          </span>
          <span
            className={`rounded px-1.5 py-0.5 ${
              killOn
                ? 'bg-destructive/15 text-destructive-text'
                : 'bg-muted text-muted-foreground'
            }`}
            data-testid="bot-kill-switch-badge"
          >
            {killOn ? t('security.killSwitchOn') : t('security.killSwitchOff')}
          </span>
          <span className="text-muted-foreground">
            {t('security.automationsEnabled', {
              enabled: safety?.enabled_automations ?? 0,
              total: safety?.total_automations ?? 0,
            })}
          </span>
          <span className="text-muted-foreground">
            {t('security.activeTasks', { count: safety?.active_tasks ?? 0 })}
          </span>
        </div>

        {killOn && safety?.kill_switch_reason && (
          <p className="text-xs text-destructive-text">
            {t('security.killSwitchReason', { reason: safety.kill_switch_reason })}
          </p>
        )}

        <div className="grid grid-cols-2 gap-2">
          <Button
            type="button"
            size="sm"
            variant={killOn ? 'outline' : 'destructive'}
            className="h-8 gap-1 text-xs"
            disabled={busy}
            onClick={() => {
              if (killOn) {
                void run(() => setKillSwitch.mutateAsync({ enabled: false, reason: 'owner disabled' }),
                  'security.killSwitchDisableSuccess');
              } else {
                setConfirm('kill');
              }
            }}
          >
            <AlertOctagon className="h-3.5 w-3.5" aria-hidden="true" />
            {killOn ? t('security.killSwitchDisable') : t('security.killSwitchEnable')}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-8 gap-1 text-xs"
            disabled={busy}
            onClick={() =>
              void run(
                () => setPaused.mutateAsync({ paused: !paused, reason: paused ? 'owner resumed' : 'owner paused' }),
                paused ? 'security.resumeSuccess' : 'security.pauseSuccess',
              )
            }
          >
            {paused ? (
              <Play className="h-3.5 w-3.5" aria-hidden="true" />
            ) : (
              <Pause className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            {paused ? t('security.resumeBot') : t('security.pauseBot')}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-8 gap-1 text-xs"
            disabled={busy || (safety?.enabled_automations ?? 0) === 0}
            onClick={() => setConfirm('stopAutomations')}
          >
            <Square className="h-3.5 w-3.5" aria-hidden="true" />
            {t('security.stopAllAutomations')}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="destructive"
            className="h-8 gap-1 text-xs"
            disabled={busy}
            onClick={() => setConfirm('emergencyRollback')}
          >
            <AlertOctagon className="h-3.5 w-3.5" aria-hidden="true" />
            {t('security.emergencyRollback')}
          </Button>
        </div>

        {(safety?.recent_safety_events?.length ?? 0) > 0 && (
          <div className="flex flex-col gap-1 border-t border-border pt-2">
            <h5 className="text-xs font-semibold text-foreground">{t('security.recentActions')}</h5>
            {safety?.recent_safety_events.slice(0, 5).map((ev) => (
              <div key={ev.id} className="flex items-center justify-between gap-2 text-xs">
                <span className="min-w-0 flex-1 truncate text-foreground">{ev.event_type}</span>
                <span className="text-muted-foreground">{formatTime(ev.created_at)}</span>
              </div>
            ))}
          </div>
        )}
      </div>

      <div className="flex flex-col gap-2">
        <div className="flex items-center justify-between gap-2">
          <h4 className="text-xs font-semibold text-foreground">{t('security.auditTitle')}</h4>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-8 w-8"
            aria-label={t('observability.refresh')}
            onClick={() => void refetchAudit()}
          >
            <RefreshCw className="h-4 w-4" aria-hidden="true" />
          </Button>
        </div>

        <div className="grid grid-cols-2 gap-2">
          <Select value={category} onValueChange={setCategory}>
            <SelectTrigger className="h-8 text-xs" aria-label={t('security.categoryFilter')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t('security.allCategories')}</SelectItem>
              {AUDIT_CATEGORIES.map((cat) => (
                <SelectItem key={cat} value={cat}>
                  {t(`security.categories.${cat}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select value={outcome} onValueChange={setOutcome}>
            <SelectTrigger className="h-8 text-xs" aria-label={t('security.outcomeFilter')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t('security.allOutcomes')}</SelectItem>
              <SelectItem value="allowed">{t('security.outcome.allowed')}</SelectItem>
              <SelectItem value="denied">{t('security.outcome.denied')}</SelectItem>
              <SelectItem value="pending">{t('security.outcome.pending')}</SelectItem>
            </SelectContent>
          </Select>
        </div>

        {audit && (
          <div className="grid grid-cols-2 gap-1" data-testid="bot-security-categories">
            {audit.categories.map((summary) => (
              <div
                key={summary.category}
                className="flex items-center justify-between gap-1 rounded-md border border-border px-2 py-1 text-xs"
              >
                <span className={`truncate rounded px-1 py-0.5 ${categoryClass(summary.category)}`}>
                  {t(`security.categories.${summary.category}`)}
                </span>
                <span className="text-muted-foreground">{summary.count}</span>
              </div>
            ))}
          </div>
        )}

        {auditLoading ? (
          <p className="text-xs text-muted-foreground">{t('observability.loading')}</p>
        ) : !audit || audit.events.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('security.noEvents')}</p>
        ) : (
          <ul className="flex flex-col gap-1" data-testid="bot-security-events">
            {audit.events.map((ev) => (
              <li
                key={ev.id}
                className="flex flex-col gap-0.5 rounded-md border border-border p-2 text-xs"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                    {ev.event_type}
                  </span>
                  <span className={`rounded px-1.5 py-0.5 ${outcomeClass(ev.outcome)}`}>
                    {t(`security.outcome.${ev.outcome}`, { defaultValue: ev.outcome })}
                  </span>
                </div>
                <div className="flex flex-wrap gap-1 text-muted-foreground">
                  {ev.category && (
                    <span className={`rounded px-1 py-0.5 ${categoryClass(ev.category)}`}>
                      {t(`security.categories.${ev.category}`, { defaultValue: ev.category })}
                    </span>
                  )}
                  <span>{ev.actor}</span>
                  {ev.source_type && <span>· {ev.source_type}</span>}
                  <span>· {formatTime(ev.created_at)}</span>
                </div>
                {ev.reason && <span className="text-muted-foreground">{ev.reason}</span>}
              </li>
            ))}
          </ul>
        )}
      </div>

      <AlertDialog open={confirm !== null} onOpenChange={(open) => setConfirm(open ? confirm : null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {confirm === 'kill' && t('security.killSwitchConfirmTitle')}
              {confirm === 'stopAutomations' && t('security.stopAutomationsConfirmTitle')}
              {confirm === 'emergencyRollback' && t('security.emergencyRollbackConfirmTitle')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirm === 'kill' && t('security.killSwitchConfirmDesc')}
              {confirm === 'stopAutomations' && t('security.stopAutomationsConfirmDesc')}
              {confirm === 'emergencyRollback' && t('security.emergencyRollbackConfirmDesc')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>{t('common:actions.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              disabled={busy}
              onClick={(e) => {
                e.preventDefault();
                if (confirm === 'kill') {
                  void run(
                    () => setKillSwitch.mutateAsync({ enabled: true, reason: 'owner kill switch' }),
                    'security.killSwitchEnableSuccess',
                  );
                } else if (confirm === 'stopAutomations') {
                  void run(() => stopAll.mutateAsync('owner stopped automations'), 'security.stopAutomationsSuccess');
                } else if (confirm === 'emergencyRollback') {
                  void run(
                    () => emergencyRollback.mutateAsync({ reason: 'owner emergency rollback' }),
                    'security.emergencyRollbackSuccess',
                  );
                }
              }}
            >
              {t('security.confirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
