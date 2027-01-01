import { AlertTriangle, Server, WifiOff } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { shortNodeName, type NodeRef } from '@/types/node';

interface NodeTagProps {
  node: NodeRef | null | undefined;
  variant?: 'bot' | 'task';
  showLocal?: boolean;
  onClick?: (nodeId: string) => void;
  className?: string;
  testId?: string;
}

export function NodeTag({
  node,
  variant = 'bot',
  showLocal = false,
  onClick,
  className,
  testId,
}: NodeTagProps) {
  const { t } = useTranslation('nodes');
  if (!node) return null;
  const isLocal = node.local || node.id === 'local';
  if (isLocal && !showLocal) return null;

  const offline = !node.online && !node.removed && !isLocal;
  const removed = node.removed;
  const visual = removed
    ? { icon: AlertTriangle, tone: 'border-warning/30 bg-warning/10 text-warning' }
    : offline
      ? { icon: WifiOff, tone: 'border-warning/30 bg-warning/10 text-warning' }
      : isLocal
        ? { icon: Server, tone: 'border-warm-border bg-warm-muted text-warm-text-muted' }
        : { icon: Server, tone: 'border-warm-border bg-warm-muted text-warm-text-muted' };
  const Icon = visual.icon;
  const label = removed
    ? t('sidebar.nodeRemoved')
    : offline
      ? t('sidebar.nodeOffline')
      : isLocal
        ? t('sidebar.nodeLocal')
        : shortNodeName(node.name);
  const title =
    variant === 'task'
      ? t('nodeTag.execNodeTitle', { name: node.name })
      : t('nodeTag.runNodeTitle', { name: node.name });

  const content = (
    <>
      <Icon className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
      <span className="max-w-20 truncate">{label}</span>
    </>
  );
  const classes = cn(
    'inline-flex shrink-0 items-center gap-0.5 rounded border px-1 py-px text-[10px] font-medium leading-tight',
    visual.tone,
    className,
  );

  if (onClick) {
    return (
      <button
        type="button"
        title={title}
        aria-label={title}
        data-testid={testId}
        data-node-id={node.id}
        data-node-status={node.status}
        onClick={(e) => {
          e.stopPropagation();
          e.preventDefault();
          onClick(node.id);
        }}
        className={cn(
          classes,
          'cursor-pointer transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
        )}
      >
        {content}
      </button>
    );
  }

  return (
    <span
      title={title}
      aria-label={title}
      data-testid={testId}
      data-node-id={node.id}
      data-node-status={node.status}
      className={classes}
    >
      {content}
    </span>
  );
}
