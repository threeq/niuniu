import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, FlaskConical, RefreshCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { useBotEvaluation } from '@/lib/hooks/use-bots';

function formatPercent(rate: number): string {
  if (!Number.isFinite(rate)) return '0%';
  return `${(rate * 100).toFixed(1)}%`;
}

function formatTime(value: string | null | undefined): string {
  if (!value) return '—';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}

function evalStatusClass(status: string): string {
  switch (status) {
    case 'passed':
      return 'bg-success/15 text-success';
    case 'failed':
      return 'bg-destructive/15 text-destructive-text';
    case 'skipped':
      return 'bg-muted text-muted-foreground';
    default:
      return 'bg-info/15 text-info';
  }
}

function severityClass(severity: string): string {
  switch (severity) {
    case 'critical':
      return 'bg-destructive/15 text-destructive-text';
    case 'warning':
      return 'bg-warning/15 text-warning';
    default:
      return 'bg-info/15 text-info';
  }
}

function healthClass(health: string): string {
  switch (health) {
    case 'critical':
      return 'bg-destructive/15 text-destructive-text';
    case 'attention':
      return 'bg-warning/15 text-warning';
    default:
      return 'bg-success/15 text-success';
  }
}

function Metric({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-md border border-border bg-card p-2">
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="text-base font-semibold text-foreground">{value}</div>
    </div>
  );
}

const WINDOW_OPTIONS = [1, 7, 30, 90] as const;

export function BotEvaluationPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const [windowDays, setWindowDays] = useState<number>(7);
  const { data: evaluation, isLoading, refetch, isFetching } = useBotEvaluation(botId, windowDays);

  if (isLoading) {
    return <p className="text-xs text-muted-foreground">{t('observability.loading')}</p>;
  }
  if (!evaluation) {
    return <p className="text-xs text-muted-foreground">{t('observability.empty')}</p>;
  }

  const { eval: evalSummary, memory, rollbacks, alerts } = evaluation;

  return (
    <div className="flex flex-col gap-3" data-testid="bot-evaluation-panel">
      <div className="flex items-center justify-between gap-2">
        <Select value={String(windowDays)} onValueChange={(v) => setWindowDays(Number(v))}>
          <SelectTrigger className="h-8 text-xs" aria-label={t('evaluation.window')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {WINDOW_OPTIONS.map((days) => (
              <SelectItem key={days} value={String(days)}>
                {t('evaluation.windowDays', { count: days })}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-8 w-8"
          aria-label={t('observability.refresh')}
          onClick={() => void refetch()}
          disabled={isFetching}
        >
          <RefreshCw className="h-4 w-4" aria-hidden="true" />
        </Button>
      </div>

      <div className="flex items-center justify-between gap-2 rounded-md border border-border p-2">
        <span className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
          <FlaskConical className="h-3.5 w-3.5" aria-hidden="true" />
          {t('evaluation.health')}
        </span>
        <span className={`rounded px-1.5 py-0.5 text-xs ${healthClass(evaluation.health)}`}>
          {t(`evaluation.healthStatus.${evaluation.health}`, { defaultValue: evaluation.health })}
        </span>
      </div>

      {alerts.length > 0 && (
        <div className="flex flex-col gap-1" data-testid="bot-evaluation-alerts">
          <h4 className="flex items-center gap-1 text-xs font-semibold text-foreground">
            <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
            {t('evaluation.alerts')}
          </h4>
          {alerts.map((alert) => (
            <div
              key={alert.id}
              className="flex flex-col gap-0.5 rounded-md border border-border p-2 text-xs"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="min-w-0 flex-1 font-medium text-foreground">{alert.type}</span>
                <span className={`rounded px-1.5 py-0.5 ${severityClass(alert.severity)}`}>
                  {t(`evaluation.severity.${alert.severity}`, { defaultValue: alert.severity })}
                </span>
              </div>
              <span className="text-muted-foreground">{alert.message}</span>
            </div>
          ))}
        </div>
      )}

      <div className="flex flex-col gap-1">
        <h4 className="text-xs font-semibold text-foreground">{t('evaluation.evalResults')}</h4>
        <div className="grid grid-cols-2 gap-2">
          <Metric label={t('evaluation.evalPassed')} value={String(evalSummary.eval_passed)} />
          <Metric label={t('evaluation.evalFailed')} value={String(evalSummary.eval_failed)} />
          <Metric label={t('evaluation.passRate')} value={formatPercent(evalSummary.pass_rate)} />
          <Metric
            label={t('evaluation.versions')}
            value={String(evalSummary.total_versions)}
          />
          <Metric
            label={t('evaluation.selfModifications')}
            value={String(evalSummary.self_modifications)}
          />
          <Metric
            label={t('evaluation.ownerModifications')}
            value={String(evalSummary.owner_modifications)}
          />
        </div>
        <div className="flex flex-wrap gap-1 text-xs text-muted-foreground">
          <span className="rounded bg-muted px-1.5 py-0.5">
            {t('evaluation.applied')}: {evalSummary.applied}
          </span>
          <span className="rounded bg-muted px-1.5 py-0.5">
            {t('evaluation.pending')}: {evalSummary.pending}
          </span>
          <span className="rounded bg-muted px-1.5 py-0.5">
            {t('evaluation.failed')}: {evalSummary.failed}
          </span>
          <span className="rounded bg-muted px-1.5 py-0.5">
            {t('evaluation.skipped')}: {evalSummary.eval_skipped}
          </span>
        </div>
      </div>

      <div className="flex flex-col gap-1">
        <h4 className="text-xs font-semibold text-foreground">{t('evaluation.memoryHits')}</h4>
        <div className="grid grid-cols-2 gap-2">
          <Metric label={t('evaluation.memoryActive')} value={String(memory.total_active)} />
          <Metric label={t('evaluation.memoryUsed')} value={String(memory.used)} />
          <Metric label={t('evaluation.memoryHitRate')} value={formatPercent(memory.hit_rate)} />
          <Metric
            label={t('evaluation.memoryUsedInWindow')}
            value={String(memory.used_in_window)}
          />
        </div>
        <div className="flex flex-wrap gap-1 text-xs text-muted-foreground">
          {Object.entries(memory.by_scope).map(([scope, count]) => (
            <span key={scope} className="rounded bg-muted px-1.5 py-0.5">
              {t(`memory.scope.${scope}`, { defaultValue: scope })}: {count}
            </span>
          ))}
          <span className="text-muted-foreground">
            {t('evaluation.lastUsed', { time: formatTime(memory.last_used_at) })}
          </span>
        </div>
      </div>

      <div className="flex flex-col gap-1">
        <h4 className="text-xs font-semibold text-foreground">{t('evaluation.rollbacks')}</h4>
        <div className="grid grid-cols-2 gap-2">
          <Metric label={t('evaluation.rollbackTotal')} value={String(rollbacks.total)} />
          <Metric label={t('evaluation.rollbackInWindow')} value={String(rollbacks.in_window)} />
          <Metric label={t('evaluation.assetRollbacks')} value={String(rollbacks.asset_rollbacks)} />
          <Metric
            label={t('evaluation.emergencyRollbacks')}
            value={String(rollbacks.emergency_rollbacks)}
          />
        </div>
      </div>

      <div className="flex flex-col gap-1">
        <h4 className="text-xs font-semibold text-foreground">{t('evaluation.recentEvals')}</h4>
        {evalSummary.recent.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('evaluation.noEvalResults')}</p>
        ) : (
          <ul className="flex flex-col gap-1">
            {evalSummary.recent.map((v) => (
              <li
                key={v.version_id}
                className="flex flex-col gap-0.5 rounded-md border border-border p-2 text-xs"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="min-w-0 flex-1 truncate text-foreground">
                    {v.asset_kind}/{v.asset_key} v{v.version}
                  </span>
                  <span className={`rounded px-1.5 py-0.5 ${evalStatusClass(v.eval_status)}`}>
                    {t(`evaluation.evalStatus.${v.eval_status}`, { defaultValue: v.eval_status })}
                  </span>
                </div>
                {v.eval_result && <span className="text-muted-foreground">{v.eval_result}</span>}
                <span className="text-muted-foreground">
                  {v.author} · {formatTime(v.created_at)}
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}
