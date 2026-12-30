import { useMemo, useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { AlertTriangle } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { useBotTaskPlan } from '@/lib/hooks/use-bots';
import { botTaskUpstreamSummary, buildSessionRoute } from '@/lib/bot-utils';
import { BotTaskStatusBadge } from './bot-badge';
import type { SessionDependencyView, SessionPlanNode } from '@/types/bot';

const SUMMARY_TRUNCATE_LENGTH = 160;

interface BotTaskDagPanelProps {
  botId: number | string;
  taskId: number | string;
}

function UpstreamSummary({ text, labelKey }: { text: string; labelKey: string }) {
  const { t } = useTranslation('bots');
  const [expanded, setExpanded] = useState(false);
  const needsTruncate = text.length > SUMMARY_TRUNCATE_LENGTH;
  const shown = needsTruncate && !expanded ? `${text.slice(0, SUMMARY_TRUNCATE_LENGTH)}…` : text;

  return (
    <div className="flex flex-col gap-0.5" data-testid="task-dag-result-summary">
      <span className="text-[11px] font-medium text-muted-foreground">{t(labelKey)}</span>
      <p
        className="whitespace-pre-wrap break-words text-[11px] leading-relaxed text-foreground"
        title={text}
      >
        {shown}
      </p>
      {needsTruncate && (
        <Button
          type="button"
          variant="link"
          size="sm"
          className="h-auto self-start p-0 text-[11px] text-brand"
          onClick={() => setExpanded((value) => !value)}
          aria-expanded={expanded}
        >
          {expanded ? t('dag.collapse') : t('dag.expand')}
        </Button>
      )}
    </div>
  );
}

function UpstreamDependencyCard({
  dep,
  upstream,
  blocking,
  onOpen,
}: {
  dep: SessionDependencyView;
  upstream?: SessionPlanNode;
  blocking: boolean;
  onOpen: (taskId: number) => void;
}) {
  const { t } = useTranslation('bots');
  const id = dep.depends_on_session_id;
  const title = dep.title || upstream?.title || `#${id}`;
  const status = dep.status ?? upstream?.status;
  const summary = botTaskUpstreamSummary(upstream);
  const summaryLabelKey = summary.kind === 'result' ? 'dag.resultSummary' : 'dag.latestProgress';

  return (
    <article
      className={cn(
        'flex flex-col gap-1 rounded-md border px-2 py-1.5',
        blocking ? 'border-warning/40 bg-warning/10' : 'border-warm-border bg-warm-surface',
      )}
      data-testid={`task-dag-upstream-${id}`}
    >
      <Button
        type="button"
        variant="ghost"
        className="h-auto w-full justify-start gap-1.5 px-1 py-0.5 text-left text-xs font-normal"
        onClick={() => onOpen(id)}
        aria-label={t('dag.openTask', { id })}
        title={title}
      >
        <span className="font-mono tabular-nums text-muted-foreground">#{id}</span>
        <span className="min-w-0 flex-1 truncate font-medium text-foreground">{title}</span>
        {status && <BotTaskStatusBadge status={status} />}
      </Button>
      <div className="flex flex-wrap items-center gap-1.5 px-1 text-[11px] text-muted-foreground">
        <span>
          {t('dag.onFailure')}:{' '}
          <span className="font-medium text-foreground">
            {t(`dag.onFailurePolicy.${dep.on_failure}`, { defaultValue: dep.on_failure })}
          </span>
        </span>
        {blocking && (
          <span className="rounded bg-warning/15 px-1 py-px text-[10px] font-medium text-warning">
            {t('dag.blockingUpstream')}
          </span>
        )}
      </div>
      {summary.text && (
        <div className="px-1">
          <UpstreamSummary text={summary.text} labelKey={summaryLabelKey} />
        </div>
      )}
    </article>
  );
}

export function BotTaskDagPanel({ botId, taskId }: BotTaskDagPanelProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const { data: plan, isLoading } = useBotTaskPlan(botId, taskId);

  const nodeById = useMemo(() => {
    const map = new Map<number, SessionPlanNode>();
    for (const item of plan?.tasks ?? []) map.set(item.session_id, item);
    return map;
  }, [plan]);

  const node = nodeById.get(Number(taskId));

  if (isLoading) {
    return (
      <p className="text-xs text-muted-foreground" data-testid="task-dag-loading">
        {t('dag.loading')}
      </p>
    );
  }

  if (!plan || !node) {
    return (
      <div className="flex flex-col gap-1 text-xs text-muted-foreground" data-testid="task-dag-empty">
        <span className="font-medium text-foreground">{t('dag.empty')}</span>
        <span>{t('dag.emptyHint')}</span>
      </div>
    );
  }

  const openTask = (targetTaskId: number) => {
    navigate(buildSessionRoute(targetTaskId));
  };

  const deps = node.depends_on ?? [];
  const blockedBy = node.blocked_by ?? [];
  const waitingOn = node.waiting_on ?? [];
  const blocked =
    node.blocked || Boolean(node.blocked_reason) || blockedBy.length > 0 || waitingOn.length > 0;
  const blockedReasonKey =
    node.blocked_reason || (blockedBy.length > 0 ? 'upstream_failed' : 'waiting_dependencies');
  const blockedTaskIds = blockedBy.length > 0 ? blockedBy : waitingOn;
  const blockedSet = new Set(blockedBy);
  const dependents = (node.dependents ?? [])
    .map((id) => nodeById.get(id))
    .filter((item): item is SessionPlanNode => Boolean(item));

  if (deps.length === 0 && dependents.length === 0 && !blocked) {
    return (
      <div className="flex flex-col gap-1 text-xs text-muted-foreground" data-testid="task-dag-empty">
        <span className="font-medium text-foreground">{t('dag.empty')}</span>
        <span>{t('dag.emptyHint')}</span>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-3" data-testid="task-dag-panel">
      {blocked && (
        <div
          className="flex flex-col gap-1.5 rounded-md border border-warning/40 bg-warning/10 px-2.5 py-2 text-xs"
          data-testid="task-dag-blocked"
        >
          <span className="flex items-center gap-1.5 font-medium text-warning">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {t(`dag.blockedReason.${blockedReasonKey}`, {
              defaultValue: t('dag.blockedReason.blocked'),
            })}
          </span>
          {blockedTaskIds.length > 0 && (
            <div className="flex flex-wrap items-center gap-1 text-[11px] text-muted-foreground">
              <span>{blockedBy.length > 0 ? t('dag.blockedBy') : t('dag.waitingOn')}</span>
              {blockedTaskIds.map((id) => {
                const title = nodeById.get(id)?.title;
                return (
                  <Button
                    key={id}
                    type="button"
                    variant="link"
                    size="sm"
                    className="h-auto p-0 text-[11px] font-medium text-brand"
                    onClick={() => openTask(id)}
                  >
                    #{id}
                    {title ? ` ${title}` : ''}
                  </Button>
                );
              })}
            </div>
          )}
        </div>
      )}

      <section className="flex flex-col gap-1.5" data-testid="task-dag-upstream">
        <h4 className="text-xs font-semibold text-foreground">{t('dag.upstream')}</h4>
        {deps.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('dag.noUpstream')}</p>
        ) : (
          deps.map((dep) => (
            <UpstreamDependencyCard
              key={dep.depends_on_session_id}
              dep={dep}
              upstream={nodeById.get(dep.depends_on_session_id)}
              blocking={blockedSet.has(dep.depends_on_session_id)}
              onOpen={openTask}
            />
          ))
        )}
      </section>

      <section className="flex flex-col gap-1.5" data-testid="task-dag-downstream">
        <h4 className="text-xs font-semibold text-foreground">{t('dag.downstream')}</h4>
        {dependents.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('dag.noDownstream')}</p>
        ) : (
          dependents.map((dep) => (
            <Button
              key={dep.session_id}
              type="button"
              variant="ghost"
              className="h-auto w-full justify-start gap-1.5 px-1.5 py-1 text-left text-xs font-normal"
              onClick={() => openTask(dep.session_id)}
              aria-label={t('dag.openTask', { id: dep.session_id })}
            >
              <span className="font-mono tabular-nums text-muted-foreground">#{dep.session_id}</span>
              <span className="min-w-0 flex-1 truncate text-foreground">{dep.title}</span>
              <BotTaskStatusBadge status={dep.status} />
            </Button>
          ))
        )}
      </section>
    </div>
  );
}
