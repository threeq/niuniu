import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Lightbulb, Save, Target } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import {
  getSessionGoalCondition,
  listSessionEvents,
  listSessionRuns,
  setSessionGoalCondition,
  suggestSessionGoalCondition,
} from '@/lib/api';
import type { Session } from '@/types/api';

interface SessionGoalPanelProps {
  session: Session;
  readOnly?: boolean;
}

export function SessionGoalPanel({ session, readOnly = false }: SessionGoalPanelProps) {
  const { t } = useTranslation('sessions');
  const qc = useQueryClient();
  const sessionId = String(session.id);
  const [editedGoal, setEditedGoal] = useState<string | null>(null);

  const { data: goalRes } = useQuery({
    queryKey: ['session-goal-condition', sessionId],
    queryFn: () => getSessionGoalCondition(sessionId),
    staleTime: 30_000,
  });

  const serverGoal =
    goalRes && typeof goalRes.goal_condition === 'string'
      ? goalRes.goal_condition
      : session.goal_condition ?? '';
  const goal = editedGoal ?? serverGoal;
  const setGoal = setEditedGoal;

  const { data: runs = [] } = useQuery({
    queryKey: ['session-runs', sessionId],
    queryFn: async () => (await listSessionRuns(sessionId)).runs ?? [],
    refetchInterval: 15_000,
  });

  const { data: events = [] } = useQuery({
    queryKey: ['session-events', sessionId],
    queryFn: () => listSessionEvents(sessionId, { limit: 100 }),
    refetchInterval: 15_000,
  });

  const saveMut = useMutation({
    mutationFn: () => setSessionGoalCondition(sessionId, goal),
    onSuccess: () => {
      toast.success(t('goal.saved'));
      qc.invalidateQueries({ queryKey: ['session', sessionId] });
      qc.invalidateQueries({ queryKey: ['session-goal-condition', sessionId] });
      qc.invalidateQueries({ queryKey: ['sessions'] });
    },
    onError: (e: unknown) =>
      toast.error(t('goal.saveFailed', { message: e instanceof Error ? e.message : String(e) })),
  });

  const suggestMut = useMutation({
    mutationFn: () => suggestSessionGoalCondition(sessionId),
    onSuccess: (res) => {
      if (res.suggestion) setGoal(res.suggestion);
    },
    onError: (e: unknown) => {
      // Keep raw backend/CLI details in the console log only; users get a
      // localized, actionable toast.
      console.error('[SessionGoalPanel] suggest goal condition failed', e);
      const code =
        e && typeof e === 'object' && 'code' in e
          ? String((e as { code?: unknown }).code ?? '')
          : '';
      toast.error(
        code === 'GOAL_SUGGEST_NOT_CONFIGURED'
          ? t('goal.suggestNotConfigured')
          : t('goal.suggestFailedGeneric'),
      );
    },
  });

  const contractText =
    session.contract != null && typeof session.contract === 'object' && Object.keys(session.contract as object).length > 0
      ? JSON.stringify(session.contract, null, 2)
      : '';

  return (
    <div className="flex h-full flex-col gap-4 overflow-y-auto p-3" data-testid="session-goal-panel">
      <section className="flex flex-col gap-1.5">
        <h3 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
          <Target className="h-3.5 w-3.5 text-brand" aria-hidden="true" />
          {t('goal.title')}
        </h3>
        <Textarea
          value={goal}
          onChange={(e) => setGoal(e.target.value)}
          placeholder={t('goal.placeholder')}
          disabled={readOnly}
          rows={4}
          className="text-xs"
          aria-label={t('goal.title')}
        />
        {!readOnly && (
          <div className="flex items-center gap-2">
            <Button
              type="button"
              size="sm"
              className="h-8 gap-1 text-xs"
              disabled={saveMut.isPending || goal === serverGoal}
              onClick={() => saveMut.mutate()}
            >
              <Save className="h-3.5 w-3.5" aria-hidden="true" />
              {t('common:actions.save')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-8 gap-1 text-xs"
              disabled={suggestMut.isPending}
              onClick={() => suggestMut.mutate()}
            >
              <Lightbulb className="h-3.5 w-3.5" aria-hidden="true" />
              {t('goal.suggest')}
            </Button>
          </div>
        )}
      </section>

      <section className="flex flex-col gap-1.5 border-t border-warm-border pt-3">
        <h3 className="text-xs font-semibold text-foreground">{t('goal.details')}</h3>
        <dl className="grid grid-cols-3 gap-x-2 gap-y-1.5 text-[11px]">
          <dt className="text-muted-foreground">{t('goal.kind')}</dt>
          <dd className="col-span-2 text-foreground">{session.kind}</dd>
          <dt className="text-muted-foreground">{t('goal.status')}</dt>
          <dd className="col-span-2 text-foreground">
            {t(`status.${session.status}`, session.status)}
            {session.status_reason ? ` · ${session.status_reason}` : ''}
          </dd>
          <dt className="text-muted-foreground">{t('goal.source')}</dt>
          <dd className="col-span-2 truncate text-foreground">{session.source}</dd>
          <dt className="text-muted-foreground">{t('goal.project')}</dt>
          <dd className="col-span-2 text-foreground">
            {session.project_id != null
              ? session.project_name || `#${session.project_id}`
              : '—'}
          </dd>
          <dt className="text-muted-foreground">{t('goal.bot')}</dt>
          <dd className="col-span-2 text-foreground">
            {session.bot_id != null ? `#${session.bot_id}` : '—'}
          </dd>
        </dl>
      </section>

      {contractText && (
        <section className="flex flex-col gap-1.5 border-t border-warm-border pt-3">
          <h3 className="text-xs font-semibold text-foreground">{t('goal.contract')}</h3>
          <pre className="overflow-x-auto rounded-md border border-warm-border bg-warm-muted p-2 text-[11px] leading-relaxed text-foreground">
            {contractText}
          </pre>
        </section>
      )}

      <section className="flex flex-col gap-1.5 border-t border-warm-border pt-3" data-testid="session-runs">
        <h3 className="text-xs font-semibold text-foreground">{t('goal.runs')}</h3>
        {runs.length === 0 ? (
          <p className="text-[11px] text-muted-foreground">{t('goal.noRuns')}</p>
        ) : (
          <ul className="flex flex-col gap-1">
            {[...runs].sort((a, b) => b.id - a.id).slice(0, 20).map((run) => (
              <li key={run.id} className="flex items-center gap-2 text-[11px]">
                <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
                <span className="min-w-0 flex-1 truncate text-foreground">
                  {run.input_summary || run.trigger_type}
                </span>
                <span className="text-muted-foreground">{run.status}</span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="flex flex-col gap-1.5 border-t border-warm-border pt-3" data-testid="session-events">
        <h3 className="text-xs font-semibold text-foreground">{t('goal.events')}</h3>
        {events.length === 0 ? (
          <p className="text-[11px] text-muted-foreground">{t('goal.noEvents')}</p>
        ) : (
          <ul className="flex flex-col gap-1.5">
            {[...events].slice(-50).map((ev) => (
              <li key={ev.id} className="rounded-md border border-warm-border bg-warm-surface px-2 py-1.5 text-[11px]">
                <div className="flex items-center gap-1.5 text-muted-foreground">
                  <span className="rounded bg-muted px-1 text-[10px] font-medium">{ev.kind}</span>
                  <span>{ev.sender_role}</span>
                  <span className="ml-auto">{new Date(ev.created_at).toLocaleString()}</span>
                </div>
                <p className="mt-1 whitespace-pre-wrap break-words text-foreground">{ev.content}</p>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
