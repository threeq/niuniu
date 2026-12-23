import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { BarChart3, RefreshCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { useBotProjects, useBotStats } from '@/lib/hooks/use-bots';
import type { BotProjectStats, BotStatsParams, BotTokenStats } from '@/types/bot';

function formatPercent(rate: number): string {
  if (!Number.isFinite(rate)) return '0%';
  return `${(rate * 100).toFixed(1)}%`;
}

function formatCost(value: number): string {
  return `$${(Number.isFinite(value) ? value : 0).toFixed(4)}`;
}

function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '—';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`;
  return `${Math.floor(ms / 60_000)}m ${Math.round((ms % 60_000) / 1000)}s`;
}

function formatTokens(tokens: BotTokenStats): string {
  return tokens.total.toLocaleString();
}

function SummaryTile({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className="rounded-md border border-border bg-card p-2">
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="text-base font-semibold text-foreground">{value}</div>
      {hint && <div className="text-xs text-muted-foreground">{hint}</div>}
    </div>
  );
}

function ProjectRow({ project }: { project: BotProjectStats }) {
  const { t } = useTranslation('bots');
  return (
    <div className="flex flex-col gap-1 rounded-md border border-border p-2 text-xs">
      <div className="flex items-center justify-between gap-2">
        <span className="truncate font-medium text-foreground">{project.project_name}</span>
        <span className="text-muted-foreground">
          {t('observability.runsCount', { count: project.run_count })}
        </span>
      </div>
      <div className="grid grid-cols-2 gap-x-2 gap-y-1 text-muted-foreground">
        <span>
          {t('observability.successRate')}:{' '}
          <span className="text-foreground">{formatPercent(project.success_rate)}</span>
        </span>
        <span>
          {t('observability.cost')}:{' '}
          <span className="text-foreground">{formatCost(project.cost_usd)}</span>
        </span>
        <span>
          {t('observability.tokens')}:{' '}
          <span className="text-foreground">{formatTokens(project.tokens)}</span>
        </span>
        <span>
          {t('observability.avgDuration')}:{' '}
          <span className="text-foreground">{formatDuration(project.average_duration_ms)}</span>
        </span>
        <span>
          {t('observability.tasksCount', { count: project.task_count })}
        </span>
      </div>
      {project.failure_reasons.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {project.failure_reasons.slice(0, 3).map((fr) => (
            <span
              key={fr.reason}
              className="rounded bg-destructive/10 px-1.5 py-0.5 text-destructive-text"
            >
              {fr.reason} × {fr.count}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

export function BotStatsPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const { data: projects } = useBotProjects(botId);
  const [projectFilter, setProjectFilter] = useState<'all' | string>('all');

  const params = useMemo<BotStatsParams | undefined>(() => {
    if (projectFilter === 'all') return undefined;
    const id = Number.parseInt(projectFilter, 10);
    return Number.isFinite(id) && id > 0 ? { project_id: id } : undefined;
  }, [projectFilter]);

  const { data: stats, isLoading, refetch, isFetching } = useBotStats(botId, params);

  if (isLoading) {
    return <p className="text-xs text-muted-foreground">{t('observability.loading')}</p>;
  }
  if (!stats) {
    return <p className="text-xs text-muted-foreground">{t('observability.empty')}</p>;
  }

  return (
    <div className="flex flex-col gap-3" data-testid="bot-stats-panel">
      <div className="flex items-center justify-between gap-2">
        <Select value={projectFilter} onValueChange={setProjectFilter}>
          <SelectTrigger className="h-8 text-xs" aria-label={t('observability.projectFilter')}>
            <SelectValue placeholder={t('observability.allProjects')} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t('observability.allProjects')}</SelectItem>
            {(projects ?? []).map((p) => (
              <SelectItem key={p.project_id} value={String(p.project_id)}>
                {p.project_name || `#${p.project_id}`}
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

      <div className="grid grid-cols-2 gap-2">
        <SummaryTile
          label={t('observability.totalRuns')}
          value={String(stats.total_runs)}
          hint={t('observability.completedFailed', {
            completed: stats.completed_runs,
            failed: stats.failed_runs,
          })}
        />
        <SummaryTile label={t('observability.successRate')} value={formatPercent(stats.success_rate)} />
        <SummaryTile
          label={t('observability.avgDuration')}
          value={formatDuration(stats.duration.average_ms)}
          hint={t('observability.p95Duration', { value: formatDuration(stats.duration.p95_ms) })}
        />
        <SummaryTile
          label={t('observability.cost')}
          value={formatCost(stats.cost_usd)}
          hint={t('observability.avgCost', { value: formatCost(stats.average_cost_usd) })}
        />
        <SummaryTile
          label={t('observability.tokens')}
          value={formatTokens(stats.tokens)}
          hint={t('observability.tokenBreakdown', {
            input: stats.tokens.input,
            output: stats.tokens.output,
          })}
        />
        <SummaryTile
          label={t('observability.tasks')}
          value={String(stats.tasks.total)}
          hint={t('observability.taskSuccessRate', {
            value: formatPercent(stats.tasks.success_rate),
          })}
        />
      </div>

      <div className="flex flex-col gap-1">
        <h4 className="flex items-center gap-1 text-xs font-semibold text-foreground">
          <BarChart3 className="h-3.5 w-3.5" aria-hidden="true" />
          {t('observability.statusBreakdown')}
        </h4>
        <div className="flex flex-wrap gap-1 text-xs">
          {Object.entries(stats.status_counts).map(([status, count]) => (
            <span key={status} className="rounded bg-muted px-1.5 py-0.5 text-muted-foreground">
              {t(`status.run.${status}`, { defaultValue: status })}: {count}
            </span>
          ))}
        </div>
      </div>

      <div className="flex flex-col gap-1">
        <h4 className="text-xs font-semibold text-foreground">
          {t('observability.failureReasons')}
        </h4>
        {stats.failure_reasons.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('observability.noFailures')}</p>
        ) : (
          <ul className="flex flex-col gap-1">
            {stats.failure_reasons.map((fr) => (
              <li
                key={fr.reason}
                className="flex items-center justify-between gap-2 rounded-md border border-border px-2 py-1 text-xs"
              >
                <span className="min-w-0 flex-1 truncate text-foreground">{fr.reason}</span>
                <span className="text-muted-foreground">{fr.count}</span>
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className="flex flex-col gap-1">
        <h4 className="text-xs font-semibold text-foreground">
          {t('observability.byProject')}
        </h4>
        {stats.projects.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('observability.noProjects')}</p>
        ) : (
          <div className="flex flex-col gap-2">
            {stats.projects.map((p) => (
              <ProjectRow key={p.project_id} project={p} />
            ))}
          </div>
        )}
      </div>

      <div className="text-xs text-muted-foreground">
        {t('observability.generatedAt', {
          time: new Date(stats.generated_at).toLocaleString(),
        })}
      </div>
    </div>
  );
}
