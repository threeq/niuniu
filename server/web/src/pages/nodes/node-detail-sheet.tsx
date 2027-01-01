import { AlertTriangle, Bot as BotIcon, ListTodo, ShieldCheck, WifiOff } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet';
import { cn } from '@/lib/utils';
import {
  isOrgNode,
  nodeCliLabels,
  nodeOsLabel,
  type NodeInfo,
} from '@/types/node';
import { formatNodeTime } from './node-helpers';

interface NodeDetailSheetProps {
  node: NodeInfo | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onRemove: (node: NodeInfo) => void;
}

function InfoRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-start justify-between gap-4 py-1 text-xs">
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <span className="min-w-0 break-all text-right text-foreground">{value}</span>
    </div>
  );
}

export function NodeDetailSheet({ node, open, onOpenChange, onRemove }: NodeDetailSheetProps) {
  const { t } = useTranslation('nodes');
  const { t: tBots } = useTranslation('bots');
  if (!node) return null;

  const orgNode = isOrgNode(node);
  const clis = nodeCliLabels(node);
  const statusLabel = node.removed
    ? t('status.removed')
    : node.online
      ? t('status.online')
      : node.status === 'pending'
        ? t('status.pending')
        : t('status.offline');
  const ownerLabel =
    node.ownerType === 'org'
      ? node.orgName ?? t('detail.org')
      : t('detail.personalOwner');
  const botStatusLabel = (status?: string) => {
    if (!status) return '';
    if (node.removed) return t('detail.removedBotSub');
    if (!node.online) return t('detail.offlineBotSub');
    return tBots(`status.bot.${status}`, { defaultValue: status });
  };
  const taskStatusLabel = (status?: string) => {
    if (!status) return '';
    if (node.removed) return t('status.removed');
    if (!node.online) return t('card.offline');
    return tBots(`status.task.${status}`, { defaultValue: status });
  };

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        className="w-full overflow-y-auto bg-warm-surface sm:max-w-md"
        data-testid="node-detail-sheet"
      >
        <SheetHeader className="space-y-1 text-left">
          <div className="flex flex-wrap items-center gap-2 pr-6">
            <SheetTitle className="text-base">{node.name}</SheetTitle>
            <span
              data-testid="node-detail-status"
              className={cn(
                'inline-flex items-center rounded-md border px-1.5 py-px text-[10px] font-medium',
                node.online
                  ? 'border-success/30 bg-success/10 text-success'
                  : 'border-warning/30 bg-warning/10 text-warning',
              )}
            >
              {statusLabel}
            </span>
            {orgNode && (
              <span className="inline-flex items-center rounded-md border border-info/30 bg-info/10 px-1.5 py-px text-[10px] font-medium text-info">
                {t('card.org')}
              </span>
            )}
          </div>
          <SheetDescription className="text-xs">
            {[nodeOsLabel(node), node.local ? t('card.local') : orgNode ? t('card.org') : t('card.paired')]
              .filter(Boolean)
              .join(' · ')}
          </SheetDescription>
        </SheetHeader>

        <div className="mt-4 flex flex-col gap-5">
          {!node.online && !node.removed && (
            <div className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/10 p-2.5 text-xs text-warning">
              <WifiOff className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <span>{t('detail.offlineNotice')}</span>
            </div>
          )}
          {node.removed && (
            <div className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/10 p-2.5 text-xs text-warning">
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <span>{t('detail.removedNotice')}</span>
            </div>
          )}

          <section data-testid="node-detail-basic">
            <h3 className="mb-1 text-xs font-semibold text-foreground">
              {t('detail.basicInfo')}
            </h3>
            <InfoRow
              label={t('detail.runLocation')}
              value={node.isDefault ? t('detail.defaultRunLocation') : t('detail.nonDefault')}
            />
            <InfoRow label={t('detail.os')} value={nodeOsLabel(node) || t('detail.notAvailable')} />
            <InfoRow
              label={t('detail.clis')}
              value={clis.length > 0 ? clis.join(' · ') : t('detail.noClis')}
            />
            <InfoRow
              label={t('detail.lastHeartbeat')}
              value={node.lastSeen ? formatNodeTime(node.lastSeen, t) : t('detail.notAvailable')}
            />
            {orgNode && (
              <InfoRow
                label={t('detail.org')}
                value={node.orgName ?? t('detail.notAvailable')}
              />
            )}
          </section>

          <details
            className="rounded-md border border-warm-border bg-warm-muted/40 p-2.5"
            data-testid="node-detail-security"
          >
            <summary className="flex cursor-pointer items-center gap-1.5 text-xs font-medium text-foreground">
              <ShieldCheck className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
              {t('detail.security')}
            </summary>
            <div className="mt-2">
              <InfoRow
                label={t('detail.fingerprint')}
                value={node.fingerprint || t('detail.noFingerprint')}
              />
              <InfoRow
                label={t('detail.version')}
                value={node.version || t('detail.notAvailable')}
              />
              <InfoRow
                label={t('detail.kind')}
                value={t(`kind.${node.kind}`, { defaultValue: node.kind })}
              />
              <InfoRow label={t('detail.owner')} value={ownerLabel} />
              <InfoRow
                label={t('detail.pairedAt')}
                value={node.pairedAt ? formatNodeTime(node.pairedAt, t) : t('detail.notAvailable')}
              />
            </div>
          </details>

          <section data-testid="node-detail-bots">
            <h3 className="mb-1.5 text-xs font-semibold text-foreground">
              {t('detail.botsTitle')}
            </h3>
            {node.bots.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('detail.noBots')}</p>
            ) : (
              <div className="flex flex-col gap-1.5">
                {node.bots.map((bot, index) => (
                  <div
                    key={`${bot.id ?? bot.name}-${index}`}
                    className="flex items-center gap-2 rounded-md border border-warm-border bg-warm-surface px-2 py-1.5 text-xs"
                  >
                    <BotIcon className="h-3.5 w-3.5 shrink-0 text-brand" aria-hidden="true" />
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-medium text-foreground">{bot.name}</div>
                      <div className="truncate text-[11px] text-muted-foreground">
                        {botStatusLabel(bot.status) || t('detail.offlineBotSub')}
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            )}
            <p className="mt-1.5 text-[11px] text-muted-foreground">{t('detail.botsHint')}</p>
          </section>

          <section data-testid="node-detail-tasks">
            <h3 className="mb-1.5 text-xs font-semibold text-foreground">
              {t('detail.tasksTitle')}
            </h3>
            {node.tasks.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('detail.noTasks')}</p>
            ) : (
              <div className="flex flex-col gap-1.5">
                {node.tasks.map((task, index) => (
                  <div
                    key={`${task.id ?? task.title}-${index}`}
                    className="flex items-center gap-2 rounded-md border border-warm-border bg-warm-surface px-2 py-1.5 text-xs"
                  >
                    <ListTodo className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-medium text-foreground">{task.title}</div>
                      <div className="truncate text-[11px] text-muted-foreground">
                        {[
                          task.bot_name ? t('detail.botPrefix', { name: task.bot_name }) : '',
                          node.removed
                            ? t('detail.removedTaskSub')
                            : node.online
                              ? taskStatusLabel(task.status)
                              : t('detail.offlineTaskSub'),
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </section>

          {!node.local && (
            <div className="border-t border-warm-border pt-3">
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="text-destructive-text hover:text-destructive-text"
                onClick={() => onRemove(node)}
                data-testid="node-remove-button"
              >
                {t('detail.remove')}
              </Button>
              <p className="mt-1.5 text-[11px] text-muted-foreground">{t('detail.removeHint')}</p>
            </div>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}
