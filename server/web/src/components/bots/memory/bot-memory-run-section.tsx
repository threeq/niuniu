import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import {
  useDeleteBotMemory,
  useRestoreBotMemory,
  useUpdateBotMemory,
} from '@/lib/hooks/use-bots';
import type {
  BotMemoryLayersResponse,
  MemoryLayerSummary,
} from '@/types/bot';
import { BotMemoryItem, LayerBoundaryCard } from './memory-shared';
import { formatDate } from './memory-utils';

function runStatusClass(status: string): string {
  if (status === 'running') return 'bg-success/10 text-success';
  if (status === 'queued' || status === 'waiting_human') return 'bg-warning/10 text-warning';
  if (status === 'failed' || status === 'cancelled') return 'bg-destructive/10 text-destructive-text';
  return 'bg-muted text-muted-foreground';
}

function stepStatusClass(status: string): string {
  if (status === 'completed') return 'bg-success/10 text-success';
  if (status === 'in_progress') return 'bg-info/10 text-info';
  if (status === 'interrupted') return 'bg-warning/10 text-warning';
  return 'bg-muted text-muted-foreground';
}

export function BotMemoryRunSection({
  botId,
  snapshot,
  layer,
  now,
}: {
  botId: number | string;
  snapshot: BotMemoryLayersResponse;
  layer?: MemoryLayerSummary;
  now: number;
}) {
  const { t } = useTranslation('bots');
  const updateMemory = useUpdateBotMemory(botId);
  const deleteMemory = useDeleteBotMemory(botId);
  const restoreMemory = useRestoreBotMemory(botId);

  const handleUpdate = async (memoryId: number, input: Parameters<typeof updateMemory.mutateAsync>[0]['input']) => {
    try {
      await updateMemory.mutateAsync({ memoryId, input });
      toast.success(t('memory.saved'));
    } catch (err) {
      toast.error(`${t('memory.saveFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };
  const handleDelete = async (memoryId: number, confirm = false) => {
    try {
      await deleteMemory.mutateAsync({ memoryId, confirm });
      toast.success(t('memory.deleted'));
    } catch (err) {
      toast.error(`${t('memory.deleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };
  const handleRestore = async (memoryId: number) => {
    try {
      await restoreMemory.mutateAsync(memoryId);
      toast.success(t('memory.restored'));
    } catch (err) {
      toast.error(`${t('memory.restoreFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const attachedIDs = new Set<number>();
  snapshot.runs.forEach((r) => r.memory_ids.forEach((id) => attachedIDs.add(id)));
  const orphanRunMemories = snapshot.bot_memories.filter(
    (m) => m.scope === 'run' && !attachedIDs.has(m.id),
  );

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-run-section">
      <LayerBoundaryCard layer={layer} />

      {snapshot.runs.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('memory.run.noRuns')}</p>
      ) : (
        snapshot.runs.map((rc) => (
          <section
            key={rc.run_id}
            className="flex flex-col gap-1.5 rounded-md border border-warm-border p-2 text-xs"
            data-testid={`run-memory-context-${rc.run_id}`}
          >
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-semibold text-foreground">
                {t('memory.run.runLabel', { id: rc.run_id })}
              </span>
              <span className={`rounded px-1 py-px ${runStatusClass(rc.status)}`}>{rc.status}</span>
              <span className="rounded bg-muted px-1 py-px text-muted-foreground">
                {rc.trigger_type}
              </span>
              {rc.project_name && (
                <span className="rounded bg-brand-soft px-1 py-px text-brand">{rc.project_name}</span>
              )}
              <span className="text-muted-foreground">{formatDate(rc.updated_at)}</span>
            </div>

            {rc.task_title && (
              <div className="flex flex-wrap gap-1 text-foreground">
                <span className="text-muted-foreground">{t('memory.run.task')}:</span>
                <span>{rc.task_id ? `#${rc.task_id} · ` : ''}{rc.task_title}</span>
                {rc.task_status && (
                  <span className={`rounded px-1 py-px ${runStatusClass(rc.task_status)}`}>
                    {rc.task_status}
                  </span>
                )}
              </div>
            )}
            {rc.workspace_name && (
              <div className="text-muted-foreground">
                {t('memory.run.workspace')}: {rc.workspace_name}
                {rc.workspace_id ? ` (#${rc.workspace_id})` : ''}
              </div>
            )}
            {rc.input_summary && (
              <div className="whitespace-pre-wrap text-foreground">
                <span className="text-muted-foreground">{t('memory.run.input')}: </span>
                {rc.input_summary}
              </div>
            )}
            {rc.output_summary && (
              <div className="whitespace-pre-wrap text-foreground">
                <span className="text-muted-foreground">{t('memory.run.output')}: </span>
                {rc.output_summary}
              </div>
            )}
            {rc.error && (
              <div className="whitespace-pre-wrap text-destructive-text">
                <span className="text-muted-foreground">{t('memory.run.error')}: </span>
                {rc.error}
              </div>
            )}
            <div className="flex flex-wrap gap-x-2 text-muted-foreground">
              <span>{t('memory.run.tokens', { input: rc.input_tokens, output: rc.output_tokens })}</span>
              <span>{t('memory.run.cost', { cost: rc.cost_usd })}</span>
              {rc.started_at && (
                <span>{t('memory.run.startedAt')}: {formatDate(rc.started_at)}</span>
              )}
              {rc.finished_at && (
                <span>{t('memory.run.finishedAt')}: {formatDate(rc.finished_at)}</span>
              )}
            </div>

            <div className="flex flex-col gap-1.5 border-t pt-2">
              <span className="font-medium text-foreground">{t('memory.run.memories')}</span>
              {rc.memories.length === 0 ? (
                <span className="text-muted-foreground">{t('memory.run.noMemories')}</span>
              ) : (
                rc.memories.map((m) => (
                  <BotMemoryItem
                    key={m.id}
                    memory={m}
                    now={now}
                    onUpdate={handleUpdate}
                    onDelete={handleDelete}
                    onRestore={handleRestore}
                    showScope={false}
                  />
                ))
              )}
            </div>

            <div className="flex flex-col gap-1 border-t pt-2">
              <span className="font-medium text-foreground">{t('memory.run.currentSteps')}</span>
              {rc.steps.length === 0 && rc.todos.length === 0 ? (
                <span className="text-muted-foreground">{t('memory.run.noSteps')}</span>
              ) : (
                <>
                  {rc.steps.length > 0 && (
                    <div className="flex flex-col gap-0.5">
                      <span className="text-muted-foreground">{t('memory.run.workspaceSteps')}</span>
                      {rc.steps.map((s) => (
                        <div key={s.agent_task_id} className="flex items-center gap-1.5">
                          <span className={`rounded px-1 py-px ${stepStatusClass(s.status)}`}>
                            {s.status}
                          </span>
                          <span className="text-foreground">{s.subject}</span>
                        </div>
                      ))}
                    </div>
                  )}
                  {rc.todos.map((todo, idx) => (
                    <div key={`${todo.content}-${idx}`} className="flex items-center gap-1.5">
                      <span className={`rounded px-1 py-px ${stepStatusClass(todo.status)}`}>
                        {todo.status}
                      </span>
                      <span className="text-foreground">{todo.active_form || todo.content}</span>
                    </div>
                  ))}
                </>
              )}
            </div>
          </section>
        ))
      )}

      {orphanRunMemories.length > 0 && (
        <section className="flex flex-col gap-1.5 border-t pt-3" data-testid="orphan-run-memories">
          <h4 className="text-xs font-semibold text-foreground">{t('memory.run.orphanMemories')}</h4>
          {orphanRunMemories.map((m) => (
            <BotMemoryItem
              key={m.id}
              memory={m}
              now={now}
              onUpdate={handleUpdate}
              onDelete={handleDelete}
              onRestore={handleRestore}
              showScope
            />
          ))}
        </section>
      )}
    </div>
  );
}
