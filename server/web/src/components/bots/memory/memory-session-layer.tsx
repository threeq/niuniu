import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { CheckCircle2, Circle, Clock, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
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
  useBotSessionMemory,
  useResetBotSessionMemory,
} from '@/lib/hooks/use-bots';
import type { BotSessionResetTarget } from '@/types/bot';
import {
  formatByteSize,
  formatMemoryTime,
} from './memory-utils';
import {
  LayerEmptyState,
  LayerLoading,
} from './memory-shared';

const RESET_TARGETS: BotSessionResetTarget[] = ['state', 'impression', 'history', 'todos'];

interface TodoItem {
  content: string;
  status: string;
}

function normalizeTodos(value: unknown): TodoItem[] {
  if (!value) return [];
  if (Array.isArray(value)) {
    return value.filter(
      (item): item is TodoItem =>
        typeof item === 'object' &&
        item !== null &&
        typeof (item as TodoItem).content === 'string',
    );
  }
  if (typeof value === 'object' && value !== null) {
    const nested = (value as { todos?: unknown }).todos;
    if (Array.isArray(nested)) return normalizeTodos(nested);
  }
  return [];
}

export function BotMemorySessionLayer({
  botId,
  workspaceId,
}: {
  botId: number | string;
  workspaceId?: number;
}) {
  const { t } = useTranslation('bots');
  const { data, isLoading, isError } = useBotSessionMemory(botId, workspaceId);
  const resetSession = useResetBotSessionMemory(botId);
  const [resetOpen, setResetOpen] = useState(false);
  const [targets, setTargets] = useState<Record<BotSessionResetTarget, boolean>>({
    state: true,
    impression: true,
    history: true,
    todos: true,
  });

  const todos = useMemo(() => normalizeTodos(data?.todos), [data?.todos]);

  const toggleTarget = (key: BotSessionResetTarget, checked: boolean) => {
    setTargets((prev) => ({ ...prev, [key]: checked }));
  };

  const handleReset = async () => {
    const selected = RESET_TARGETS.filter((key) => targets[key]);
    if (selected.length === 0) {
      toast.error(t('memoryCenter.sessionResetNoTarget'));
      return;
    }
    try {
      await resetSession.mutateAsync({
        workspace_id: workspaceId,
        targets: selected,
        confirm: true,
      });
      toast.success(t('memoryCenter.sessionResetDone'));
      setResetOpen(false);
    } catch (err) {
      toast.error(
        `${t('memoryCenter.sessionResetFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    }
  };

  if (isLoading) return <LayerLoading label={t('memory.loading')} />;
  if (isError || !data) return <LayerEmptyState title={t('memoryCenter.error')} />;
  if (!data.available) {
    return (
      <LayerEmptyState
        testId="bot-memory-session-empty"
        title={
          data.reason === 'no_workspace'
            ? t('memoryCenter.reasonNoWorkspace')
            : t('memoryCenter.reasonUnavailable')
        }
      />
    );
  }

  const hasAnything =
    Boolean(data.session_state) ||
    Boolean(data.session_state_text) ||
    Boolean(data.impression.trim()) ||
    Boolean(data.todos) ||
    Boolean(data.todos_text) ||
    data.history.length > 0;

  const stateContent = data.session_state
    ? JSON.stringify(data.session_state, null, 2)
    : data.session_state_text ?? '';

  const todoRaw = data.todos ? JSON.stringify(data.todos) : data.todos_text ?? '';

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-session-layer">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-col gap-0.5 text-[11px] text-muted-foreground">
          <span>
            {t('memoryCenter.workspace')}: {data.workspace_name || `#${data.workspace_id}`}
          </span>
          {data.updated_at && (
            <span>{t('memoryCenter.sessionUpdatedAt', { time: formatMemoryTime(data.updated_at) })}</span>
          )}
        </div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-7 gap-1 px-2 text-xs"
          onClick={() => setResetOpen(true)}
          disabled={!data.workspace_id}
        >
          <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
          {t('memoryCenter.sessionReset')}
        </Button>
      </div>

      {!hasAnything ? (
        <LayerEmptyState
          testId="bot-memory-session-empty"
          title={t('memoryCenter.emptySession')}
          hint={t('memoryCenter.emptyHintSession')}
        />
      ) : (
        <>
          <section className="flex flex-col gap-1.5" data-testid="session-state-section">
            <h4 className="text-xs font-semibold text-foreground">
              {t('memoryCenter.sessionStateTitle')}
            </h4>
            {stateContent ? (
              <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 text-[11px] text-foreground">
                {stateContent}
              </pre>
            ) : (
              <p className="text-xs text-muted-foreground">{t('memoryCenter.sessionNoState')}</p>
            )}
          </section>

          <section className="flex flex-col gap-1.5" data-testid="session-impression-section">
            <h4 className="text-xs font-semibold text-foreground">
              {t('memoryCenter.sessionImpressionTitle')}
            </h4>
            {data.impression.trim() ? (
              <>
                <pre className="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 text-[11px] text-foreground">
                  {data.impression}
                </pre>
                {data.impression_truncated && (
                  <p className="text-[11px] text-warning">{t('memoryCenter.sessionTruncated')}</p>
                )}
              </>
            ) : (
              <p className="text-xs text-muted-foreground">{t('memoryCenter.sessionNoImpression')}</p>
            )}
          </section>

          <section className="flex flex-col gap-1.5" data-testid="session-todos-section">
            <h4 className="text-xs font-semibold text-foreground">
              {t('memoryCenter.sessionTodosTitle')}
            </h4>
            {todos.length > 0 ? (
              <ul className="flex flex-col gap-1 text-xs">
                {todos.map((todo, index) => {
                  const done = todo.status === 'completed';
                  const inProgress = todo.status === 'in_progress';
                  return (
                    <li key={`${todo.content}-${index}`} className="flex items-start gap-1.5">
                      {done ? (
                        <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-success" aria-hidden="true" />
                      ) : inProgress ? (
                        <Clock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
                      ) : (
                        <Circle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                      )}
                      <span className={done ? 'text-muted-foreground line-through' : 'text-foreground'}>
                        {todo.content}
                      </span>
                      <span className="ml-auto text-[11px] text-muted-foreground">
                        {done
                          ? t('memoryCenter.todoStatusCompleted')
                          : inProgress
                            ? t('memoryCenter.todoStatusInProgress')
                            : t('memoryCenter.todoStatusPending')}
                      </span>
                    </li>
                  );
                })}
              </ul>
            ) : todoRaw ? (
              <pre className="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 text-[11px] text-foreground">
                {todoRaw}
              </pre>
            ) : (
              <p className="text-xs text-muted-foreground">{t('memoryCenter.sessionNoTodos')}</p>
            )}
          </section>

          <section className="flex flex-col gap-1.5" data-testid="session-history-section">
            <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
              {t('memoryCenter.sessionHistoryTitle')}
              <span className="font-normal text-muted-foreground">
                {t('memoryCenter.sessionHistoryCount', { count: data.history_total })}
              </span>
            </h4>
            {data.history.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('memoryCenter.sessionNoHistory')}</p>
            ) : (
              <div className="flex flex-col gap-1">
                {data.history.map((entry) => (
                  <details
                    key={entry.name}
                    className="rounded border border-warm-border bg-warm-muted/40 p-1.5 text-xs"
                  >
                    <summary className="flex cursor-pointer flex-wrap items-center gap-1.5 text-foreground">
                      <span className="min-w-0 flex-1 truncate font-mono text-[11px]">{entry.name}</span>
                      <span className="text-[11px] text-muted-foreground">
                        {formatByteSize(entry.size)}
                      </span>
                      <span className="text-[11px] text-muted-foreground">
                        {formatMemoryTime(entry.updated_at)}
                      </span>
                    </summary>
                    <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted p-1.5 text-[11px] text-foreground">
                      {entry.preview || '—'}
                    </pre>
                    {entry.truncated && (
                      <p className="mt-1 text-[11px] text-warning">{t('memoryCenter.sessionTruncated')}</p>
                    )}
                  </details>
                ))}
              </div>
            )}
          </section>
        </>
      )}

      <AlertDialog open={resetOpen} onOpenChange={setResetOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memoryCenter.sessionResetTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('memoryCenter.sessionResetDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <div className="flex flex-col gap-2">
            {RESET_TARGETS.map((key) => (
              <label key={key} className="flex items-center gap-2 text-xs text-foreground">
                <Checkbox
                  checked={targets[key]}
                  onCheckedChange={(v) => toggleTarget(key, v === true)}
                />
                {t(`memoryCenter.sessionResetTarget${key.charAt(0).toUpperCase()}${key.slice(1)}`)}
              </label>
            ))}
            <p className="text-[11px] text-muted-foreground">
              {t('memoryCenter.sessionResetAuditHint')}
            </p>
          </div>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('memoryCenter.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              disabled={resetSession.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleReset();
              }}
            >
              {t('memoryCenter.sessionResetConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
