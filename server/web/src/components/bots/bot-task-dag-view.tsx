import { useMemo } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, ArrowDown } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { useBotTaskPlan } from '@/lib/hooks/use-bots';
import { buildSessionRoute } from '@/lib/bot-utils';
import { BotTaskStatusBadge } from './bot-badge';
import type { SessionPlanNode } from '@/types/bot';

interface BotTaskDagViewProps {
  botId: number | string;
}

const LEGEND_ITEMS: { key: string; dot: string }[] = [
  { key: 'done', dot: 'bg-success' },
  { key: 'running', dot: 'bg-brand' },
  { key: 'blocked', dot: 'bg-warning' },
  { key: 'failed', dot: 'bg-destructive' },
  { key: 'pending', dot: 'bg-muted-foreground' },
];

function dependencyIds(node: SessionPlanNode): number[] {
  if (node.depends_on_session_ids && node.depends_on_session_ids.length > 0) {
    return node.depends_on_session_ids;
  }
  return (node.depends_on ?? []).map((dep) => dep.depends_on_session_id);
}

function assignLevels(tasks: SessionPlanNode[]): Map<number, number> {
  const byId = new Map<number, SessionPlanNode>();
  for (const task of tasks) byId.set(task.session_id, task);

  const levels = new Map<number, number>();
  const visiting = new Set<number>();

  const resolve = (id: number): number => {
    const cached = levels.get(id);
    if (cached !== undefined) return cached;
    const node = byId.get(id);
    if (!node) return 0;
    if (visiting.has(id)) return 0;
    visiting.add(id);
    const deps = dependencyIds(node).filter((depId) => byId.has(depId));
    const level =
      deps.length === 0 ? 0 : 1 + Math.max(...deps.map((depId) => resolve(depId)));
    visiting.delete(id);
    levels.set(id, level);
    return level;
  };

  for (const task of tasks) resolve(task.session_id);
  return levels;
}

export function BotTaskDagView({ botId }: BotTaskDagViewProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const { data: plan, isLoading } = useBotTaskPlan(botId);

  const tasks = useMemo(() => plan?.tasks ?? [], [plan]);
  const nodeById = useMemo(() => {
    const map = new Map<number, SessionPlanNode>();
    for (const task of tasks) map.set(task.session_id, task);
    return map;
  }, [tasks]);

  const levels = useMemo(() => {
    if (tasks.length === 0) return [] as SessionPlanNode[][];
    const levelMap = assignLevels(tasks);
    const maxLevel = Math.max(...Array.from(levelMap.values()));
    const groups: SessionPlanNode[][] = Array.from({ length: maxLevel + 1 }, () => []);
    for (const task of tasks) {
      const level = levelMap.get(task.session_id) ?? 0;
      groups[level].push(task);
    }
    for (const group of groups) {
      group.sort((a, b) => a.session_id - b.session_id);
    }
    return groups;
  }, [tasks]);

  if (isLoading) {
    return (
      <p className="p-1 text-xs text-muted-foreground" data-testid="bot-task-dag-view-loading">
        {t('dagView.loading')}
      </p>
    );
  }

  if (tasks.length === 0) {
    return (
      <div
        className="flex flex-col gap-1 p-1 text-xs text-muted-foreground"
        data-testid="bot-task-dag-view-empty"
      >
        <span className="font-medium text-foreground">{t('dagView.empty')}</span>
        <span>{t('dagView.emptyHint')}</span>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-3" data-testid="bot-task-dag-view">
      <div className="flex flex-col gap-1">
        {levels.map((group, index) => (
          <div key={index} className="flex flex-col gap-1.5">
            {index > 0 && (
              <div className="flex justify-center text-muted-foreground" aria-hidden="true">
                <ArrowDown className="h-3.5 w-3.5" />
              </div>
            )}
            <div className="flex flex-col gap-1.5" data-testid={`dag-level-${index}`}>
              {group.map((node) => {
                const depIds = dependencyIds(node).filter((id) => nodeById.has(id));
                const waitingIds = node.blocked_by?.length
                  ? node.blocked_by
                  : (node.waiting_on ?? []);
                const blocked =
                  node.blocked ||
                  Boolean(node.blocked_reason) ||
                  waitingIds.length > 0 ||
                  !node.dependencies_satisfied;
                const blockedReasonKey =
                  node.blocked_reason ||
                  (node.blocked_by && node.blocked_by.length > 0
                    ? 'upstream_failed'
                    : 'waiting_dependencies');
                return (
                  <Button
                    key={node.session_id}
                    type="button"
                    variant="ghost"
                    data-testid={`dag-node-${node.session_id}`}
                    aria-label={t('dagView.openSession', { id: node.session_id })}
                    onClick={() => navigate(buildSessionRoute(node.session_id))}
                    className={cn(
                      'flex h-auto w-full flex-col items-stretch justify-start gap-1 whitespace-normal rounded-md border px-2.5 py-2 text-left font-normal transition-colors hover:bg-warm-muted',
                      blocked
                        ? 'border-warning/50 bg-warning/10 hover:bg-warning/15'
                        : node.status === 'running'
                          ? 'border-brand/40 bg-brand-soft hover:bg-brand-soft'
                          : node.status === 'done'
                            ? 'border-success/40 bg-warm-surface'
                            : node.status === 'failed'
                              ? 'border-destructive/40 bg-warm-surface'
                              : 'border-warm-border bg-warm-surface',
                    )}
                  >
                    <span className="flex items-center gap-1.5">
                      <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
                        #{node.session_id}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                        {node.title}
                      </span>
                      <BotTaskStatusBadge status={node.status} />
                    </span>
                    {blocked && (
                      <span className="flex flex-wrap items-center gap-1 text-[11px] text-warning">
                        <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
                        {t(`dag.blockedReason.${blockedReasonKey}`, {
                          defaultValue: t('dag.blockedReason.blocked'),
                        })}
                      </span>
                    )}
                    {waitingIds.length > 0 && (
                      <span className="text-[11px] text-muted-foreground">
                        {t('taskPanel.waitingOn', {
                          ids: waitingIds.map((id) => `#${id}`).join(', '),
                        })}
                      </span>
                    )}
                    {depIds.length > 0 && (
                      <span className="flex flex-wrap items-center gap-1 text-[11px] text-muted-foreground">
                        <span>{t('taskPanel.dependsOn')}</span>
                        {depIds.map((depId) => (
                          <span
                            key={depId}
                            className="rounded bg-muted px-1 py-px font-mono tabular-nums"
                            title={nodeById.get(depId)?.title}
                          >
                            #{depId}
                          </span>
                        ))}
                      </span>
                    )}
                  </Button>
                );
              })}
            </div>
          </div>
        ))}
      </div>

      <div
        className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground"
        data-testid="bot-task-dag-legend"
      >
        {LEGEND_ITEMS.map(({ key, dot }) => (
          <span key={key} className="inline-flex items-center gap-1">
            <span
              className={cn('inline-block h-2 w-2 rounded-full', dot)}
              aria-hidden="true"
            />
            {t(`dagView.legend.${key}`)}
          </span>
        ))}
      </div>
      <p className="text-[11px] text-muted-foreground">{t('dagView.hint')}</p>
    </div>
  );
}
