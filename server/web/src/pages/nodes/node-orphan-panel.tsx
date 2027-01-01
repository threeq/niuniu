import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, Bot as BotIcon, ListTodo, Loader2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Label } from '@/components/ui/label';
import {
  ensureLocalNode,
  sortNodes,
  type NodeInfo,
} from '@/types/node';
import type { OrphanBotEntry, OrphanTaskEntry } from './node-helpers';

interface NodeOrphanPanelProps {
  bots: readonly OrphanBotEntry[];
  tasks: readonly OrphanTaskEntry[];
  nodes: readonly NodeInfo[];
  reassigningKey?: string | null;
  retryingKey?: string | null;
  onReassign: (entry: OrphanBotEntry, nodeId: string) => Promise<boolean>;
  onRetry: (entry: OrphanTaskEntry) => Promise<boolean>;
}

export function NodeOrphanPanel({
  bots,
  tasks,
  nodes,
  reassigningKey,
  retryingKey,
  onReassign,
  onRetry,
}: NodeOrphanPanelProps) {
  const { t } = useTranslation('nodes');
  const [target, setTarget] = useState<OrphanBotEntry | null>(null);
  const [selectedNodeId, setSelectedNodeId] = useState('');
  const availableNodes = sortNodes(ensureLocalNode([...nodes], t('card.local'))).filter(
    (node) => node.online && node.status !== 'removed',
  );

  useEffect(() => {
    if (!target) return;
    const preferred =
      availableNodes.find((node) => !node.local) ?? availableNodes[0];
    setSelectedNodeId(preferred?.id ?? '');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [target]);

  if (bots.length === 0 && tasks.length === 0) return null;
  const reassigningTarget = !!target && reassigningKey === target.key;

  return (
    <section
      className="rounded-lg border border-warning/30 bg-warning/5 p-3"
      data-testid="node-orphan-panel"
      aria-label={t('orphan.title')}
    >
      <div className="flex items-center gap-1.5 text-sm font-semibold text-warning">
        <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
        {t('orphan.title')}
      </div>
      <p className="mt-1 text-xs text-muted-foreground">{t('orphan.description')}</p>

      <div className="mt-3 flex flex-col gap-1.5">
        {bots.map((entry) => (
          <div
            key={entry.key}
            data-testid={`orphan-bot-${entry.key}`}
            className="flex flex-wrap items-center gap-2 rounded-md border border-warm-border bg-warm-surface px-2.5 py-2 text-xs"
          >
            <BotIcon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            <div className="min-w-0 flex-1">
              <div className="truncate font-medium text-foreground">{entry.name}</div>
              <div className="truncate text-[11px] text-muted-foreground">
                {t('orphan.originalBotNode', { name: entry.nodeName })}
              </div>
            </div>
            <span className="inline-flex shrink-0 items-center rounded-md border border-warning/30 bg-warning/10 px-1.5 py-px text-[10px] font-medium text-warning">
              {t('orphan.removedBadge')}
            </span>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 shrink-0 px-2 text-xs"
              disabled={entry.botId === undefined || reassigningKey != null}
              onClick={() => setTarget(entry)}
              data-testid={`orphan-reassign-${entry.key}`}
            >
              {t('orphan.reassign')}
            </Button>
          </div>
        ))}
        {tasks.map((entry) => {
          const busy = retryingKey === entry.key;
          return (
            <div
              key={entry.key}
              data-testid={`orphan-task-${entry.key}`}
              className="flex flex-wrap items-center gap-2 rounded-md border border-warm-border bg-warm-surface px-2.5 py-2 text-xs"
            >
              <ListTodo className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
              <div className="min-w-0 flex-1">
                <div className="truncate font-medium text-foreground">{entry.title}</div>
                <div className="truncate text-[11px] text-muted-foreground">
                  {t('orphan.originalTaskNode', {
                    name: entry.nodeName,
                    bot: entry.botName ? `${entry.botName} · ` : '',
                  })}
                </div>
              </div>
              <span className="inline-flex shrink-0 items-center rounded-md border border-warning/30 bg-warning/10 px-1.5 py-px text-[10px] font-medium text-warning">
                {t('orphan.removedBadge')}
              </span>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 shrink-0 px-2 text-xs"
                disabled={entry.taskId === undefined || retryingKey != null}
                onClick={() => void onRetry(entry)}
                data-testid={`orphan-retry-${entry.key}`}
              >
                {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                {busy ? t('orphan.retrying') : t('orphan.retry')}
              </Button>
            </div>
          );
        })}
      </div>

      <Dialog
        open={!!target}
        onOpenChange={(next) => {
          if (!next && !reassigningTarget) setTarget(null);
        }}
      >
        <DialogContent data-testid="reassign-node-dialog">
          <DialogHeader>
            <DialogTitle>
              {t('orphan.selectNodeTitle', { name: target?.name ?? '' })}
            </DialogTitle>
            <DialogDescription>{t('orphan.selectNodeDescription')}</DialogDescription>
          </DialogHeader>
          {availableNodes.length === 0 ? (
            <p className="text-xs text-warning">{t('orphan.noOnlineNodes')}</p>
          ) : (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="reassign-node-select">{t('orphan.selectNodeLabel')}</Label>
              <select
                id="reassign-node-select"
                data-testid="reassign-node-select"
                value={selectedNodeId}
                onChange={(e) => setSelectedNodeId(e.target.value)}
                className="h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
              >
                {availableNodes.map((node) => (
                  <option key={node.id} value={node.id}>
                    {node.name}
                    {node.local ? t('form.runNodeLocalSuffix') : ''}
                  </option>
                ))}
              </select>
            </div>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={reassigningTarget}
              onClick={() => setTarget(null)}
            >
              {t('orphan.cancel')}
            </Button>
            <Button
              type="button"
              disabled={
                reassigningTarget ||
                !selectedNodeId ||
                availableNodes.length === 0 ||
                !target
              }
              data-testid="reassign-node-confirm"
              onClick={async () => {
                if (!target || !selectedNodeId) return;
                const ok = await onReassign(target, selectedNodeId);
                if (ok) setTarget(null);
              }}
            >
              {reassigningTarget && (
                <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
              )}
              {reassigningTarget ? t('orphan.reassigning') : t('orphan.confirmReassign')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}
