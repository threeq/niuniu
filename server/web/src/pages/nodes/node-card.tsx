import { Cloud, Cpu, Monitor, MoreHorizontal, Server } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { isOrgNode, nodeCliLabels, nodeOsLabel, type NodeInfo } from '@/types/node';
import { formatNodeTime } from './node-helpers';

interface NodeCardProps {
  node: NodeInfo;
  onOpen: (nodeId: string) => void;
}

const badgeBase =
  'inline-flex shrink-0 items-center rounded-md border px-1.5 py-px text-[10px] font-medium leading-tight';

function NodeIcon({ node }: { node: NodeInfo }) {
  const Icon = node.kind === 'cloud' ? Cloud : node.local ? Monitor : Server;
  return (
    <span
      className={cn(
        'flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-warm-border bg-warm-muted',
        node.online ? 'text-brand' : 'text-muted-foreground',
      )}
      aria-hidden="true"
    >
      <Icon className="h-4 w-4" />
    </span>
  );
}

export function NodeCard({ node, onOpen }: NodeCardProps) {
  const { t } = useTranslation('nodes');
  const orgNode = isOrgNode(node);
  const clis = nodeCliLabels(node);
  const osLabel = nodeOsLabel(node);
  const statusText = node.online
    ? t('card.online')
    : node.lastSeen
      ? t('card.lastSeen', { time: formatNodeTime(node.lastSeen, t) })
      : t('card.neverSeen');
  const badges: Array<{ key: string; label: string; className: string }> = [];
  if (orgNode) {
    badges.push({
      key: 'org',
      label: t('card.org'),
      className: 'border-info/30 bg-info/10 text-info',
    });
  }
  if (node.local) {
    badges.push({
      key: 'local',
      label: t('card.local'),
      className: 'border-transparent bg-brand-soft text-brand',
    });
  }
  if (node.isDefault) {
    badges.push({
      key: 'default',
      label: t('card.default'),
      className: 'border-warm-border bg-warm-muted text-warm-text-muted',
    });
  }
  if (!node.local && !orgNode) {
    badges.push({
      key: 'paired',
      label: t('card.paired'),
      className: 'border-warm-border bg-warm-muted text-warm-text-muted',
    });
  }
  if (!node.online) {
    badges.push({
      key: 'offline',
      label: t('card.offline'),
      className: 'border-warning/30 bg-warning/10 text-warning',
    });
  }

  return (
    <article
      data-testid={`node-card-${node.id}`}
      data-status={node.status}
      className={cn(
        'flex items-stretch gap-3 rounded-lg border border-warm-border bg-warm-surface p-3 transition-colors hover:border-brand/40',
        !node.online && 'opacity-80',
      )}
    >
      <button
        type="button"
        onClick={() => onOpen(node.id)}
        aria-label={`${node.name} · ${t('card.viewDetail')}`}
        className="flex min-w-0 flex-1 items-start gap-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-md"
      >
        <NodeIcon node={node} />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <span className="truncate text-sm font-semibold text-warm-text">{node.name}</span>
            {badges.map((badge) => (
              <span
                key={badge.key}
                data-testid={`node-badge-${badge.key}-${node.id}`}
                className={cn(badgeBase, badge.className)}
              >
                {badge.label}
              </span>
            ))}
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
            {osLabel && <span>{osLabel}</span>}
            {osLabel && clis.length > 0 && <span aria-hidden="true">·</span>}
            {clis.length > 0 && <span>{clis.join(' · ')}</span>}
            {node.capabilities.gpu && (
              <span className="inline-flex items-center gap-0.5 rounded border border-warm-border bg-warm-muted px-1 py-px text-[10px] font-medium text-warm-text-muted">
                <Cpu className="h-2.5 w-2.5" aria-hidden="true" />
                {t('card.gpu')}
              </span>
            )}
            {(osLabel || clis.length > 0) && <span aria-hidden="true">·</span>}
            <span className={cn(!node.online && 'text-warning')}>{statusText}</span>
          </div>
          {orgNode && node.orgName && (
            <div className="mt-1 truncate text-[11px] text-info">
              {t('card.orgLabel', { name: node.orgName })}
            </div>
          )}
        </div>
      </button>
      <div className="flex shrink-0 items-center gap-2">
        <div className="text-right text-[11px] leading-4 text-muted-foreground">
          <div className="font-medium text-warm-text">
            {t('card.botCount', { count: node.bots.length })}
          </div>
          <div>{t('card.taskCount', { count: node.tasks.length })}</div>
        </div>
        <button
          type="button"
          onClick={() => onOpen(node.id)}
          title={t('card.viewDetail')}
          aria-label={t('card.viewDetail')}
          data-testid={`node-more-${node.id}`}
          className="flex h-8 w-8 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
        </button>
      </div>
    </article>
  );
}
