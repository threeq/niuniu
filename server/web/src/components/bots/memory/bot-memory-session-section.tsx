import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Eraser, MessageSquare } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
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
import { useResetBotMemoryLayer } from '@/lib/hooks/use-bots';
import type {
  BotMemoryLayersResponse,
  MemoryLayerSummary,
  MemoryResetTarget,
  SessionMemoryContext,
} from '@/types/bot';
import { LayerBoundaryCard } from './memory-shared';
import { formatDate, statusClass } from './memory-utils';

const SESSION_RESET_TARGETS: MemoryResetTarget[] = [
  'all',
  'state',
  'history',
  'snapshots',
  'messages',
  'todos',
];

function BulletList({ items }: { items?: string[] }) {
  if (!items || items.length === 0) return null;
  return (
    <ul className="ml-4 list-disc text-foreground">
      {items.map((item, idx) => (
        <li key={`${item}-${idx}`}>{item}</li>
      ))}
    </ul>
  );
}

function SessionWorkspaceCard({
  botId,
  session,
}: {
  botId: number | string;
  session: SessionMemoryContext;
}) {
  const { t } = useTranslation('bots');
  const resetLayer = useResetBotMemoryLayer(botId);
  const [target, setTarget] = useState<MemoryResetTarget>('all');
  const [confirmOpen, setConfirmOpen] = useState(false);

  const handleReset = async () => {
    try {
      const res = await resetLayer.mutateAsync({
        layer: 'session',
        target,
        workspace_id: session.workspace_id,
        confirm: true,
      });
      toast.success(
        t('memory.session.resetDoneWithStats', {
          files: res.removed_files,
          rows: res.removed_rows,
          audit: res.audit_event_id ?? '—',
        }),
      );
      setConfirmOpen(false);
    } catch (err) {
      toast.error(`${t('memory.session.resetFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const compact = session.session_state;
  const hasCompactContent =
    compact.exists &&
    (compact.goal ||
      (compact.constraints && compact.constraints.length > 0) ||
      (compact.key_decisions && compact.key_decisions.length > 0) ||
      (compact.dead_ends && compact.dead_ends.length > 0) ||
      (compact.files_touched && compact.files_touched.length > 0) ||
      (compact.open_items && compact.open_items.length > 0) ||
      compact.raw);

  return (
    <section
      className="flex flex-col gap-2 rounded-md border border-warm-border p-2 text-xs"
      data-testid={`session-memory-workspace-${session.workspace_id}`}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="font-semibold text-foreground">{session.workspace_name}</span>
        <span className="rounded bg-brand-soft px-1 py-px text-brand">
          {session.is_main ? t('memory.session.mainWorkspace') : t('memory.session.taskWorkspace')}
        </span>
        <span className="rounded bg-muted px-1 py-px text-muted-foreground">{session.cli_type}</span>
        {session.session_status && (
          <span className={`rounded px-1 py-px ${statusClass('active')}`}>{session.session_status}</span>
        )}
        <span className="flex-1" />
        <span className="text-muted-foreground">#{session.workspace_id}</span>
      </div>
      <div className="flex flex-col gap-0.5 text-muted-foreground">
        <span className="break-all">{session.workspace_path}</span>
        <span className="break-all">
          {t('memory.session.stateDir')}: {session.state_dir}
        </span>
        {session.session_id && (
          <span>
            {t('memory.session.sessionId')}: {session.session_id}
          </span>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-1.5 border-t pt-2">
        <Select value={target} onValueChange={(v) => setTarget(v as MemoryResetTarget)}>
          <SelectTrigger
            className="h-7 w-36 text-xs"
            aria-label={t('memory.session.resetTarget')}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {SESSION_RESET_TARGETS.map((item) => (
              <SelectItem key={item} value={item} className="text-xs">
                {t(`memory.session.resetTargets.${item}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-7 gap-1 px-2 text-xs"
          onClick={() => setConfirmOpen(true)}
        >
          <Eraser className="h-3 w-3" aria-hidden="true" />
          {t('memory.session.resetTitle')}
        </Button>
      </div>

      <div className="flex flex-col gap-1 border-t pt-2">
        <h5 className="font-medium text-foreground">{t('memory.session.dbSnapshots')}</h5>
        {session.db_snapshots.length === 0 ? (
          <span className="text-muted-foreground">{t('memory.session.noDbSnapshots')}</span>
        ) : (
          session.db_snapshots.map((s) => (
            <div key={s.session_id} className="flex flex-col gap-0.5 rounded bg-muted p-1.5">
              <div className="flex flex-wrap gap-x-2 text-muted-foreground">
                <span>{t('memory.session.sessionId')}: {s.session_id}</span>
                <span>
                  {t('memory.session.contextTokens')}: {s.last_context_tokens}
                </span>
                <span>{formatDate(s.snapshot_at)}</span>
              </div>
              {s.last_user_msg && (
                <span className="whitespace-pre-wrap text-foreground">{s.last_user_msg}</span>
              )}
            </div>
          ))
        )}
      </div>

      <div className="flex flex-col gap-1 border-t pt-2" data-testid="session-compact-state">
        <h5 className="flex items-center gap-1 font-medium text-foreground">
          <MessageSquare className="h-3 w-3" aria-hidden="true" />
          {t('memory.session.compactState')}
        </h5>
        {!hasCompactContent ? (
          <span className="text-muted-foreground">{t('memory.session.noCompactState')}</span>
        ) : (
          <div className="flex flex-col gap-0.5">
            {compact.updated_at && (
              <span className="text-muted-foreground">
                {t('memory.session.snapshotAt')}: {formatDate(compact.updated_at)}
              </span>
            )}
            {compact.exists && (
              <span className="text-muted-foreground">
                {t('memory.session.compactions')}: {compact.compactions}
              </span>
            )}
            {compact.goal && (
              <div>
                <span className="text-muted-foreground">{t('memory.session.goal')}: </span>
                <span className="text-foreground">{compact.goal}</span>
              </div>
            )}
            {compact.constraints && compact.constraints.length > 0 && (
              <div>
                <span className="text-muted-foreground">{t('memory.session.constraints')}:</span>
                <BulletList items={compact.constraints} />
              </div>
            )}
            {compact.key_decisions && compact.key_decisions.length > 0 && (
              <div>
                <span className="text-muted-foreground">{t('memory.session.keyDecisions')}:</span>
                <BulletList items={compact.key_decisions} />
              </div>
            )}
            {compact.dead_ends && compact.dead_ends.length > 0 && (
              <div>
                <span className="text-muted-foreground">{t('memory.session.deadEnds')}:</span>
                <BulletList items={compact.dead_ends} />
              </div>
            )}
            {compact.files_touched && compact.files_touched.length > 0 && (
              <div>
                <span className="text-muted-foreground">{t('memory.session.filesTouched')}:</span>
                <BulletList items={compact.files_touched} />
              </div>
            )}
            {compact.open_items && compact.open_items.length > 0 && (
              <div>
                <span className="text-muted-foreground">{t('memory.session.openItems')}:</span>
                <BulletList items={compact.open_items} />
              </div>
            )}
            {compact.raw && (
              <pre className="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted p-1.5 text-xs text-foreground">
                {compact.raw}
              </pre>
            )}
          </div>
        )}
      </div>

      <div className="flex flex-col gap-1 border-t pt-2" data-testid="session-history-archive">
        <h5 className="font-medium text-foreground">{t('memory.session.history')}</h5>
        <span className="text-muted-foreground">
          {t('memory.session.historyTotal', { count: session.history_total })}
        </span>
        {session.history.length === 0 ? (
          <span className="text-muted-foreground">{t('memory.session.noHistory')}</span>
        ) : (
          session.history.map((h) => (
            <div key={h.file} className="flex flex-col gap-0.5 rounded bg-muted p-1.5">
              <div className="flex flex-wrap gap-x-2 text-muted-foreground">
                <span>{h.role}</span>
                <span>{h.file}</span>
                <span>{formatDate(h.updated_at)}</span>
              </div>
              <span className="whitespace-pre-wrap text-foreground">{h.text}</span>
            </div>
          ))
        )}
      </div>

      <div className="flex flex-col gap-1 border-t pt-2" data-testid="session-snapshots">
        <h5 className="font-medium text-foreground">{t('memory.session.snapshots')}</h5>
        <span className="text-muted-foreground">
          {t('memory.session.snapshotsTotal', { count: session.snapshots_total })}
        </span>
        {session.snapshots.length === 0 ? (
          <span className="text-muted-foreground">{t('memory.session.noSnapshots')}</span>
        ) : (
          session.snapshots.map((s) => (
            <div key={s.id} className="flex flex-col gap-0.5 rounded bg-muted p-1.5">
              <div className="flex flex-wrap gap-x-2 text-muted-foreground">
                <span>{s.id}</span>
                <span>{t('memory.session.messageCount', { count: s.message_count })}</span>
                <span>{formatDate(s.saved_at || s.updated_at)}</span>
              </div>
              {s.preview && (
                <span className="whitespace-pre-wrap text-foreground">{s.preview}</span>
              )}
            </div>
          ))
        )}
      </div>

      <div className="flex flex-col gap-1 border-t pt-2" data-testid="session-messages">
        <h5 className="font-medium text-foreground">
          {t('memory.session.messages')}
          <span className="ml-1 font-normal text-muted-foreground">
            ({t('memory.session.messagesTotal', { count: session.messages_total })})
          </span>
        </h5>
        {session.messages.length === 0 ? (
          <span className="text-muted-foreground">{t('memory.session.noMessages')}</span>
        ) : (
          session.messages.map((m) => (
            <div key={m.id} className="flex flex-col gap-0.5 rounded bg-muted p-1.5">
              <div className="flex flex-wrap gap-x-2 text-muted-foreground">
                <span>{m.role}</span>
                <span>{m.event_type}</span>
                {m.tool_name && <span>{m.tool_name}</span>}
                <span>{formatDate(m.created_at)}</span>
              </div>
              <span className="whitespace-pre-wrap text-foreground">{m.content}</span>
            </div>
          ))
        )}
      </div>

      <div className="flex flex-col gap-1 border-t pt-2">
        <h5 className="font-medium text-foreground">{t('memory.session.todos')}</h5>
        {session.todos.length === 0 ? (
          <span className="text-muted-foreground">{t('memory.session.noTodos')}</span>
        ) : (
          session.todos.map((todo, idx) => (
            <div key={`${todo.content}-${idx}`} className="flex items-center gap-1.5">
              <span className={`rounded px-1 py-px ${statusClass(todo.status)}`}>
                {t(`memory.status.${todo.status}`, { defaultValue: todo.status })}
              </span>
              <span className="text-foreground">{todo.active_form || todo.content}</span>
            </div>
          ))
        )}
      </div>

      <AlertDialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memory.session.resetConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('memory.session.resetConfirmDesc', {
                target: t(`memory.session.resetTargets.${target}`),
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={resetLayer.isPending}>
              {t('common:actions.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={resetLayer.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleReset();
              }}
            >
              {resetLayer.isPending
                ? t('memory.session.resetting')
                : t('memory.session.resetConfirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}

export function BotMemorySessionSection({
  botId,
  snapshot,
  layer,
}: {
  botId: number | string;
  snapshot: BotMemoryLayersResponse;
  layer?: MemoryLayerSummary;
}) {
  const { t } = useTranslation('bots');
  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-session-section">
      <LayerBoundaryCard layer={layer} />
      {snapshot.sessions.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('memory.emptyLayer')}</p>
      ) : (
        snapshot.sessions.map((s) => (
          <SessionWorkspaceCard key={s.workspace_id} botId={botId} session={s} />
        ))
      )}
    </div>
  );
}
