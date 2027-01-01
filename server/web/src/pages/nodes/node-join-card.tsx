import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertCircle,
  CheckCircle2,
  Loader2,
  LogIn,
  RefreshCw,
  Unplug,
  WifiOff,
} from 'lucide-react';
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
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import type { NodeJoinStatus } from '@/types/node-join';

type JoinDisplayState =
  | 'loading'
  | 'idle'
  | 'waiting'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'disconnected'
  | 'error';

interface NodeJoinCardProps {
  status: NodeJoinStatus | null | undefined;
  loading?: boolean;
  queryError?: unknown;
  onJoin: () => void;
  onDisconnect: () => void;
  onLeave: () => void;
  onReconnect: () => void;
  onRetryStatus?: () => void;
}

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

function displayStateFor(
  status: NodeJoinStatus | null | undefined,
  loading: boolean,
  queryError: unknown,
): JoinDisplayState {
  if (!status) {
    if (loading) return 'loading';
    if (queryError) return 'error';
    return 'idle';
  }
  switch (status.state) {
    case 'discovering':
    case 'pairing':
      return 'waiting';
    case 'connecting':
      return 'connecting';
    case 'online':
      return 'connected';
    case 'reconnecting':
      return 'reconnecting';
    case 'disconnected':
      return status.paired ? 'disconnected' : 'idle';
    case 'error':
      return 'error';
    case 'idle':
      return 'idle';
    default:
      if (status.connected) return 'connected';
      return 'idle';
  }
}

function formatPairingCode(code: string): string {
  const compact = code.replace(/\s+/g, '');
  if (/^\d{6}$/.test(compact)) return `${compact.slice(0, 3)} ${compact.slice(3)}`;
  return code;
}

export function NodeJoinCard({
  status,
  loading = false,
  queryError,
  onJoin,
  onDisconnect,
  onLeave,
  onReconnect,
  onRetryStatus,
}: NodeJoinCardProps) {
  const { t } = useTranslation('nodes');
  const [confirm, setConfirm] = useState<'disconnect' | 'leave' | null>(null);

  const display = displayStateFor(status, loading, queryError);
  const serverUrl = status?.serverUrl || t('join.unknownServer');
  const errorDetail = status?.lastError || (queryError ? errorText(queryError) : '');
  const paired = status?.paired === true;

  const badgeTone: Record<Exclude<JoinDisplayState, 'loading'>, string> = {
    idle: 'border-warm-border bg-warm-muted text-warm-text-muted',
    waiting: 'border-info/30 bg-info/10 text-info',
    connecting: 'border-info/30 bg-info/10 text-info',
    connected: 'border-success/30 bg-success/10 text-success',
    reconnecting: 'border-warning/30 bg-warning/10 text-warning',
    disconnected: 'border-warm-border bg-warm-muted text-warm-text-muted',
    error: 'border-destructive/30 bg-destructive/10 text-destructive-text',
  };

  const BadgeIcon =
    display === 'connected'
      ? CheckCircle2
      : display === 'reconnecting' || display === 'disconnected'
        ? WifiOff
        : display === 'error'
          ? AlertCircle
          : display === 'waiting' || display === 'connecting'
            ? Loader2
            : LogIn;

  const showServer =
    !!status?.serverUrl &&
    (display === 'waiting' ||
      display === 'connecting' ||
      display === 'connected' ||
      display === 'reconnecting' ||
      display === 'disconnected' ||
      (display === 'error' && status?.paired));

  const description = (() => {
    switch (display) {
      case 'loading':
        return t('join.stateDesc.loading');
      case 'waiting':
        return status?.pairingCode
          ? t('join.stateDesc.waitingWithCode')
          : t('join.stateDesc.waiting');
      case 'connecting':
        return t('join.stateDesc.connecting', { url: serverUrl });
      case 'connected':
        return t('join.stateDesc.connected', { url: serverUrl });
      case 'reconnecting':
        return t('join.stateDesc.reconnecting', { url: serverUrl });
      case 'disconnected':
        return t('join.stateDesc.disconnected', { url: serverUrl });
      case 'error':
        return queryError && !status?.lastError
          ? t('join.stateDesc.unavailable', { detail: errorDetail })
          : t('join.stateDesc.error', { detail: errorDetail || t('join.unknownError') });
      default:
        return t('join.stateDesc.idle');
    }
  })();

  const badgeLabel = (() => {
    if (display === 'loading') return t('join.status.idle');
    return t(`join.status.${display}`);
  })();

  return (
    <section
      className="flex flex-col gap-3 rounded-lg border border-warm-border bg-warm-surface p-3.5"
      data-testid="node-join-card"
      data-state={display}
      aria-label={t('join.cardTitle')}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="flex min-w-0 items-start gap-2">
          <span className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-md border border-warm-border bg-warm-muted text-muted-foreground">
            {display === 'reconnecting' || display === 'disconnected' ? (
              <WifiOff className="h-3.5 w-3.5" aria-hidden="true" />
            ) : (
              <Unplug className="h-3.5 w-3.5" aria-hidden="true" />
            )}
          </span>
          <div className="min-w-0">
            <h2 className="text-sm font-semibold text-warm-text">{t('join.cardTitle')}</h2>
            <p className="mt-0.5 text-xs text-muted-foreground">{t('join.cardSubtitle')}</p>
          </div>
        </div>
        <span
          data-testid="node-join-status-badge"
          data-state={display}
          className={cn(
            'inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-px text-[11px] font-medium',
            display === 'loading'
              ? 'border-warm-border bg-warm-muted text-warm-text-muted'
              : badgeTone[display],
          )}
        >
          {display === 'loading' || display === 'waiting' || display === 'connecting' ? (
            <BadgeIcon className="h-3 w-3 animate-spin" aria-hidden="true" />
          ) : (
            <BadgeIcon className="h-3 w-3" aria-hidden="true" />
          )}
          {badgeLabel}
        </span>
      </div>

      <div className="flex flex-col gap-1.5 text-xs text-muted-foreground">
        <p data-testid="node-join-status-desc">{description}</p>
        {showServer && (
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px]">
            <span data-testid="node-join-server" className="inline-flex items-center gap-1">
              <span className="text-muted-foreground">{t('join.serverLabel')}:</span>
              <code className="rounded bg-warm-muted px-1 py-px font-medium text-foreground">
                {status?.serverUrl}
              </code>
            </span>
            {status?.name && (
              <span data-testid="node-join-local-name">
                {t('join.localNameLabel')}: {status.name}
              </span>
            )}
          </div>
        )}
        {display === 'waiting' && status?.pairingCode && (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]">
            <span className="text-muted-foreground">{t('join.pairingCodeLabel')}:</span>
            <code
              data-testid="node-join-card-code"
              className="rounded bg-brand-soft px-1.5 py-0.5 text-sm font-semibold tracking-widest text-brand"
            >
              {formatPairingCode(status.pairingCode)}
            </code>
          </div>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-2">
        {display === 'idle' && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 gap-1 px-2 text-xs"
            onClick={onJoin}
            data-testid="node-join-start-button"
          >
            <LogIn className="h-3 w-3" aria-hidden="true" />
            {t('join.startButton')}
          </Button>
        )}
        {display === 'disconnected' && (
          <Button
            type="button"
            size="sm"
            className="h-7 gap-1 px-2 text-xs"
            onClick={onReconnect}
            data-testid="node-join-reconnect-button"
          >
            <RefreshCw className="h-3 w-3" aria-hidden="true" />
            {t('join.reconnect')}
          </Button>
        )}
        {display === 'error' && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 gap-1 px-2 text-xs"
            onClick={queryError && !status ? (onRetryStatus ?? onJoin) : paired ? onReconnect : onJoin}
            data-testid="node-join-status-retry"
          >
            <RefreshCw className="h-3 w-3" aria-hidden="true" />
            {t('join.retry')}
          </Button>
        )}
        {(display === 'waiting' ||
          display === 'connecting' ||
          display === 'connected' ||
          display === 'reconnecting') && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 gap-1 px-2 text-xs"
            onClick={() => setConfirm('disconnect')}
            data-testid="node-join-disconnect-button"
          >
            <Unplug className="h-3 w-3" aria-hidden="true" />
            {t('join.disconnect')}
          </Button>
        )}
        {display !== 'idle' && display !== 'loading' && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 px-2 text-xs text-destructive-text hover:text-destructive-text"
            onClick={() => setConfirm('leave')}
            data-testid="node-join-leave-button"
          >
            {t('join.leave')}
          </Button>
        )}
      </div>

      <div className="flex items-start gap-2 rounded-md border border-warm-border bg-warm-muted/50 p-2.5 text-[11px] text-muted-foreground">
        <AlertCircle className="mt-0.5 h-3 w-3 shrink-0 text-info" aria-hidden="true" />
        <div className="flex flex-col gap-1">
          <span data-testid="node-join-local-note">{t('join.localControlPlaneNote')}</span>
          <span data-testid="node-join-separate-note">{t('join.separateFromPairedNodes')}</span>
        </div>
      </div>

      <AlertDialog
        open={confirm !== null}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
      >
        <AlertDialogContent data-testid="node-join-confirm-dialog">
          <AlertDialogHeader>
            <AlertDialogTitle>
              {confirm === 'leave'
                ? t('join.leaveConfirmTitle')
                : t('join.disconnectConfirmTitle')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirm === 'leave'
                ? t('join.leaveConfirmDesc', { url: serverUrl })
                : t('join.disconnectConfirmDesc', { url: serverUrl })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel data-testid="node-join-confirm-cancel">
              {t('join.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              className={
                confirm === 'leave'
                  ? 'bg-destructive text-destructive-foreground hover:bg-destructive/90'
                  : undefined
              }
              data-testid={
                confirm === 'leave' ? 'node-join-leave-confirm' : 'node-join-disconnect-confirm'
              }
              onClick={(e) => {
                e.preventDefault();
                const action = confirm;
                setConfirm(null);
                if (action === 'leave') onLeave();
                else if (action === 'disconnect') onDisconnect();
              }}
            >
              {confirm === 'leave' ? t('join.leaveConfirm') : t('join.disconnectConfirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}
