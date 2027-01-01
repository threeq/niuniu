import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertCircle,
  CheckCircle2,
  Clock,
  Copy,
  KeyRound,
  Loader2,
  Monitor,
  RefreshCw,
  Server,
} from 'lucide-react';
import { ApiError } from '@/lib/api';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { cn } from '@/lib/utils';
import type {
  NodeJoinDiscoveryResult,
  NodeJoinStatus,
} from '@/types/node-join';

interface JoinAsNodeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  status: NodeJoinStatus | null | undefined;
  onStart: (input: { server_url?: string; name?: string }) => Promise<NodeJoinStatus | null | undefined>;
  onCancel: () => Promise<unknown>;
  onDiscover: () => Promise<NodeJoinDiscoveryResult>;
  onRetryStatus?: () => void;
}

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

function formatPairingCode(code: string): string {
  const compact = code.replace(/\s+/g, '');
  if (/^\d{6}$/.test(compact)) return `${compact.slice(0, 3)} ${compact.slice(3)}`;
  return code;
}

function formatCountdown(totalSeconds: number): string {
  const safe = Math.max(0, totalSeconds);
  const minutes = Math.floor(safe / 60);
  const seconds = safe % 60;
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`;
}

export function JoinAsNodeDialog({
  open,
  onOpenChange,
  status,
  onStart,
  onCancel,
  onDiscover,
  onRetryStatus,
}: JoinAsNodeDialogProps) {
  const { t } = useTranslation('nodes');
  const [manualUrl, setManualUrl] = useState('');
  const [selectedUrl, setSelectedUrl] = useState('');
  const [discoverResult, setDiscoverResult] = useState<NodeJoinDiscoveryResult | null>(null);
  const [discoverLoading, setDiscoverLoading] = useState(false);
  const [discoverError, setDiscoverError] = useState<string | null>(null);
  const [startError, setStartError] = useState<string | null>(null);
  const [starting, setStarting] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [copied, setCopied] = useState(false);
  const [now, setNow] = useState(() => Date.now());

  const state = status?.state ?? 'idle';
  const paired = status?.paired === true;
  const view: 'entry' | 'waiting' | 'connecting' | 'connected' | 'reconnecting' = (() => {
    if (state === 'discovering' || state === 'pairing') return 'waiting';
    if (state === 'connecting') return paired ? 'connecting' : 'waiting';
    if (state === 'online') return 'connected';
    if (state === 'reconnecting') return 'reconnecting';
    return 'entry';
  })();
  const isDisconnected = state === 'disconnected' && paired;

  const statusRef = useRef(status);
  statusRef.current = status;
  const onDiscoverRef = useRef(onDiscover);
  onDiscoverRef.current = onDiscover;

  const runDiscover = useCallback(async () => {
    setDiscoverLoading(true);
    setDiscoverError(null);
    try {
      const result = await onDiscoverRef.current();
      setDiscoverResult(result);
      if (result.error) setDiscoverError(result.error);
    } catch (err) {
      setDiscoverResult({ controlPlanes: [], error: '' });
      setDiscoverError(errorText(err));
    } finally {
      setDiscoverLoading(false);
    }
  }, []);

  const wasOpenRef = useRef(false);
  const discoverAttemptedRef = useRef(false);
  useEffect(() => {
    if (open && !wasOpenRef.current) {
      const current = statusRef.current;
      const currentState = current?.state ?? 'idle';
      const prefill =
        current &&
        (currentState === 'disconnected' || currentState === 'error') &&
        current.serverUrl
          ? current.serverUrl
          : '';
      setManualUrl(prefill);
      setSelectedUrl('');
      setDiscoverResult(null);
      setDiscoverError(null);
      setStartError(null);
      setCopied(false);
      setNow(Date.now());
      discoverAttemptedRef.current = false;
    }
    wasOpenRef.current = open;
  }, [open]);

  useEffect(() => {
    if (!open || view !== 'entry' || discoverAttemptedRef.current) return;
    discoverAttemptedRef.current = true;
    void runDiscover();
  }, [open, view, runDiscover]);

  useEffect(() => {
    if (!open || view !== 'waiting') return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [open, view]);

  const expiresAtRaw = status?.pairingExpiresAt ?? '';
  const expiresAtMs = expiresAtRaw ? Date.parse(expiresAtRaw) : Number.NaN;
  const remainingSeconds = Number.isFinite(expiresAtMs)
    ? Math.max(0, Math.ceil((expiresAtMs - now) / 1000))
    : null;
  const expired = remainingSeconds !== null && remainingSeconds <= 0;

  const joinErrorMessage = (err: unknown): string => {
    if (err instanceof ApiError) {
      if (err.code === 'INVALID_SERVER_URL') return t('join.errorInvalidUrl');
      if (err.code === 'NO_CONTROL_PLANE_FOUND') return t('join.errorNoControlPlane');
      if (err.code === 'NODE_JOIN_UNAVAILABLE' || err.status === 404 || err.status === 405) {
        return t('join.errorUnavailable');
      }
    }
    return t('join.errorStartFailed', { detail: errorText(err) });
  };

  const handleStart = async () => {
    const targetUrl = (selectedUrl || manualUrl).trim();
    if (!targetUrl) {
      setStartError(t('join.errorRequired'));
      return;
    }
    setStartError(null);
    setStarting(true);
    try {
      await onStart({ server_url: targetUrl });
    } catch (err) {
      setStartError(joinErrorMessage(err));
    } finally {
      setStarting(false);
    }
  };

  const handleCancelPairing = async () => {
    setCancelling(true);
    try {
      await onCancel();
      discoverAttemptedRef.current = false;
      setStartError(null);
    } catch (err) {
      setStartError(joinErrorMessage(err));
    } finally {
      setCancelling(false);
    }
  };

  const handleCopy = async () => {
    const code = status?.pairingCode ?? '';
    if (!code) return;
    try {
      await navigator.clipboard?.writeText(code);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // clipboard unavailable — the code stays visible on screen
    }
  };

  const statusError =
    state === 'error' && status?.lastError ? status.lastError : state === 'error' ? '' : '';
  const errorMessage =
    startError ||
    (statusError
      ? t('join.errorStartFailed', { detail: statusError || t('join.unknownError') })
      : '');

  const discoveredPlanes = discoverResult?.controlPlanes ?? [];
  const activeUrl = selectedUrl || manualUrl.trim();
  const startLabel = isDisconnected ? t('join.reconnect') : t('join.startPairing');

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!starting) onOpenChange(next);
      }}
    >
      <DialogContent className="max-w-lg" data-testid="join-as-node-dialog">
        <DialogHeader>
          <DialogTitle>{t('join.wizardTitle')}</DialogTitle>
          <DialogDescription>{t('join.wizardDescription')}</DialogDescription>
        </DialogHeader>

        {view === 'entry' && (
          <div className="flex flex-col gap-3" data-testid="join-entry-panel">
            {isDisconnected && status?.serverUrl && (
              <div
                className="flex items-start gap-2 rounded-md border border-warm-border bg-warm-muted/50 p-2.5 text-xs text-muted-foreground"
                data-testid="join-reconnect-banner"
              >
                <RefreshCw className="mt-0.5 h-3.5 w-3.5 shrink-0 text-info" aria-hidden="true" />
                <div className="flex flex-col gap-0.5">
                  <span className="font-medium text-foreground">
                    {t('join.reconnectTitle', { url: status.serverUrl })}
                  </span>
                  <span>{t('join.reconnectHint')}</span>
                </div>
              </div>
            )}

            <div className="flex flex-col gap-2">
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium text-foreground">
                  {t('join.chooseDevice')}
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="h-7 gap-1 px-2 text-xs"
                  onClick={() => void runDiscover()}
                  disabled={discoverLoading}
                  data-testid="join-discover-refresh"
                >
                  <RefreshCw
                    className={cn('h-3 w-3', discoverLoading && 'animate-spin')}
                    aria-hidden="true"
                  />
                  {t('join.discoverRefresh')}
                </Button>
              </div>

              {discoverLoading && discoveredPlanes.length === 0 && (
                <div
                  className="flex items-center gap-2 rounded-md border border-dashed border-warm-border p-4 text-xs text-muted-foreground"
                  data-testid="join-discover-loading"
                >
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                  {t('join.discovering')}
                </div>
              )}

              {discoverError && (
                <div
                  className="rounded-md border border-warning/30 bg-warning/10 p-2 text-xs text-warning"
                  role="alert"
                  data-testid="join-discover-error"
                >
                  {t('join.discoverFailed', { detail: discoverError })}
                </div>
              )}

              {!discoverLoading && discoveredPlanes.length === 0 && (
                <div
                  className="rounded-md border border-dashed border-warm-border p-4 text-center"
                  data-testid="join-discover-empty"
                >
                  <Server className="mx-auto mb-1.5 h-5 w-5 text-muted-foreground" aria-hidden="true" />
                  <p className="text-xs font-medium text-foreground">{t('join.discoverEmpty')}</p>
                  <p className="mt-1 text-[11px] text-muted-foreground">
                    {t('join.discoverEmptyHint')}
                  </p>
                </div>
              )}

              {discoveredPlanes.length > 0 && (
                <div className="flex flex-col gap-1.5" data-testid="join-discover-list">
                  {discoveredPlanes.map((plane, index) => {
                    const url = plane.url;
                    const selected = selectedUrl === url;
                    const selectable = plane.waiting;
                    return (
                      <div
                        key={`${url}-${index}`}
                        data-testid={`join-discover-item-${index}`}
                        className={cn(
                          'flex items-center gap-2.5 rounded-md border p-2.5',
                          selected
                            ? 'border-brand bg-brand-soft/40'
                            : 'border-warm-border bg-warm-surface',
                        )}
                      >
                        <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-warm-border bg-warm-muted text-muted-foreground">
                          <Monitor className="h-4 w-4" aria-hidden="true" />
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="truncate text-sm font-medium text-foreground">
                              {plane.name || plane.address || url}
                            </span>
                            <span
                              className={cn(
                                'inline-flex items-center rounded-full border px-1.5 py-px text-[10px] font-medium',
                                selectable
                                  ? 'border-info/30 bg-info/10 text-info'
                                  : 'border-warm-border bg-warm-muted text-warm-text-muted',
                              )}
                            >
                              {selectable ? t('join.waitingBadge') : t('join.notWaitingBadge')}
                            </span>
                          </div>
                          <div className="truncate text-[11px] text-muted-foreground">
                            {url}
                            {plane.version ? ` · v${plane.version}` : ''}
                          </div>
                          {!selectable && (
                            <div className="mt-0.5 text-[11px] text-warning">
                              {t('join.notWaiting')}
                            </div>
                          )}
                        </div>
                        <Button
                          type="button"
                          variant={selected ? 'default' : 'outline'}
                          size="sm"
                          className="h-7 shrink-0 px-2 text-xs"
                          disabled={!selectable}
                          aria-pressed={selected}
                          data-testid={`join-discover-select-${index}`}
                          onClick={() => {
                            setStartError(null);
                            setSelectedUrl(selected ? '' : url);
                            if (!selected) setManualUrl('');
                          }}
                        >
                          {selected ? t('join.selected') : t('join.select')}
                        </Button>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="join-manual-url">{t('join.manualLabel')}</Label>
              <Input
                id="join-manual-url"
                data-testid="join-manual-input"
                value={manualUrl}
                onChange={(e) => {
                  setManualUrl(e.target.value);
                  setSelectedUrl('');
                  setStartError(null);
                }}
                placeholder={t('join.manualPlaceholder')}
                autoComplete="off"
              />
              <p className="text-[11px] text-muted-foreground">{t('join.manualHint')}</p>
            </div>

            {errorMessage && (
              <div
                className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 p-2.5 text-xs text-destructive-text"
                role="alert"
                data-testid="join-error"
              >
                <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span>{errorMessage}</span>
              </div>
            )}

            {status && state === 'error' && onRetryStatus && !status.paired && (
              <div className="flex justify-end">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="h-7 px-2 text-xs"
                  onClick={onRetryStatus}
                  data-testid="join-status-retry"
                >
                  {t('join.refreshStatus')}
                </Button>
              </div>
            )}
          </div>
        )}

        {(view === 'waiting' || view === 'connecting') && (
          <div className="flex flex-col gap-3" data-testid="join-waiting-panel">
            {view === 'connecting' ? (
              <div
                className="flex items-center justify-center gap-2 rounded-lg border border-warm-border bg-warm-muted/50 p-4 text-sm text-muted-foreground"
                data-testid="join-connecting-box"
              >
                <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
                {t('join.connectingStatus', { url: status?.serverUrl || activeUrl })}
              </div>
            ) : (
              <div className="rounded-lg border border-warm-border bg-warm-muted/50 p-4 text-center">
                <div className="text-[11px] text-muted-foreground">{t('join.pairingCodeLabel')}</div>
                {status?.pairingCode ? (
                  <div
                    className="mt-2 text-3xl font-semibold tracking-widest text-foreground"
                    data-testid="join-pairing-code"
                  >
                    {formatPairingCode(status.pairingCode)}
                  </div>
                ) : (
                  <div
                    className="mt-2 flex items-center justify-center gap-2 text-sm text-muted-foreground"
                    data-testid="join-code-pending"
                  >
                    <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
                    {t('join.startingStatus')}
                  </div>
                )}
                {status?.pairingCode && (
                  <div className="mt-3 flex flex-wrap items-center justify-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="h-7 gap-1 px-2 text-xs"
                      onClick={() => void handleCopy()}
                      data-testid="join-copy-code"
                    >
                      <Copy className="h-3 w-3" aria-hidden="true" />
                      {copied ? t('join.copied') : t('join.copyCode')}
                    </Button>
                    {remainingSeconds !== null && (
                      <span
                        className={cn(
                          'inline-flex items-center gap-1 text-xs',
                          expired ? 'text-destructive-text' : 'text-muted-foreground',
                        )}
                        data-testid="join-countdown"
                      >
                        <Clock className="h-3 w-3" aria-hidden="true" />
                        {expired
                          ? t('join.expired')
                          : t('join.expiresIn', { time: formatCountdown(remainingSeconds) })}
                      </span>
                    )}
                  </div>
                )}
              </div>
            )}

            <div className="flex flex-col gap-1.5 rounded-md border border-warm-border bg-warm-surface p-2.5 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">{t('join.localNameLabel')}</span>
                <span className="font-medium text-foreground" data-testid="join-local-name">
                  {status?.name || t('join.localNameDefault')}
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">{t('join.serverLabel')}</span>
                <code
                  className="truncate rounded bg-warm-muted px-1 py-px font-medium text-foreground"
                  data-testid="join-target-server"
                >
                  {status?.serverUrl || activeUrl}
                </code>
              </div>
            </div>

            <div
              className="flex items-start gap-2 rounded-md border border-info/30 bg-info/10 p-2.5 text-xs text-info"
              data-testid="join-waiting-status"
            >
              <Loader2 className="mt-0.5 h-3.5 w-3.5 shrink-0 animate-spin" aria-hidden="true" />
              <div className="flex flex-col gap-1">
                <span>
                  {view === 'connecting'
                    ? t('join.connectingHint')
                    : t('join.waitingConfirm')}
                </span>
                {view === 'waiting' && (
                  <span className="text-[11px] opacity-80">{t('join.pairingCodeHint')}</span>
                )}
              </div>
            </div>

            {view === 'waiting' && expired && (
              <div
                className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 p-2.5 text-xs text-destructive-text"
                role="alert"
                data-testid="join-expired"
              >
                <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span>{t('join.expiredHint')}</span>
              </div>
            )}
          </div>
        )}

        {view === 'connected' && (
          <div className="flex flex-col gap-3" data-testid="join-connected-panel">
            <div className="flex items-center gap-2 rounded-lg border border-success/30 bg-success/10 p-3 text-sm font-medium text-success">
              <CheckCircle2 className="h-4 w-4 shrink-0" aria-hidden="true" />
              {t('join.connectedTitle')}
            </div>
            <p className="text-xs text-muted-foreground" data-testid="join-connected-hint">
              {t('join.connectedHint')}
            </p>
            <div className="flex flex-col gap-1.5 rounded-md border border-warm-border bg-warm-surface p-2.5 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">{t('join.localNameLabel')}</span>
                <span className="font-medium text-foreground" data-testid="join-connected-name">
                  {status?.name || t('join.localNameDefault')}
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">{t('join.serverLabel')}</span>
                <code
                  className="truncate rounded bg-warm-muted px-1 py-px font-medium text-foreground"
                  data-testid="join-connected-server"
                >
                  {status?.serverUrl}
                </code>
              </div>
              {status?.nodeId ? (
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">{t('join.nodeIdLabel')}</span>
                  <span className="font-medium text-foreground">#{status.nodeId}</span>
                </div>
              ) : null}
            </div>
            <div className="flex items-start gap-2 rounded-md border border-warm-border bg-warm-muted/50 p-2.5 text-[11px] text-muted-foreground">
              <KeyRound className="mt-0.5 h-3 w-3 shrink-0" aria-hidden="true" />
              <span>{t('join.localControlPlaneNote')}</span>
            </div>
          </div>
        )}

        {view === 'reconnecting' && (
          <div className="flex flex-col gap-3" data-testid="join-reconnecting-panel">
            <div className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/10 p-2.5 text-xs text-warning">
              <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <div className="flex flex-col gap-1">
                <span>{t('join.stateDesc.reconnecting', { url: status?.serverUrl || activeUrl })}</span>
                {status?.lastError && (
                  <span className="text-[11px] opacity-80">{status.lastError}</span>
                )}
              </div>
            </div>
          </div>
        )}

        <DialogFooter>
          {view === 'entry' && (
            <>
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
                disabled={starting}
              >
                {t('join.cancel')}
              </Button>
              <Button
                type="button"
                onClick={() => void handleStart()}
                disabled={starting}
                data-testid="join-start-button"
              >
                {starting && <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />}
                {starting ? t('join.starting') : startLabel}
              </Button>
            </>
          )}
          {(view === 'waiting' || view === 'connecting') && (
            <Button
              type="button"
              variant="outline"
              onClick={() => void handleCancelPairing()}
              disabled={cancelling}
              data-testid="join-cancel-pairing-button"
            >
              {cancelling && <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />}
              {expired ? t('join.startOver') : t('join.cancelPairing')}
            </Button>
          )}
          {view === 'reconnecting' && (
            <>
              <Button
                type="button"
                variant="outline"
                onClick={() => void handleCancelPairing()}
                disabled={cancelling}
                data-testid="join-cancel-pairing-button"
              >
                {t('join.disconnect')}
              </Button>
              <Button type="button" onClick={() => onOpenChange(false)}>
                {t('join.close')}
              </Button>
            </>
          )}
          {view === 'connected' && (
            <Button
              type="button"
              onClick={() => onOpenChange(false)}
              data-testid="join-done-button"
            >
              {t('join.done')}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
