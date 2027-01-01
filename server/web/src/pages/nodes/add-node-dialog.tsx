import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertCircle,
  Check,
  Copy,
  KeyRound,
  Loader2,
  Monitor,
  RefreshCw,
  ShieldCheck,
  Wifi,
} from 'lucide-react';
import { toast } from 'sonner';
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
import { nodesApi } from '@/lib/nodes-api';
import { useCompleteNodePairing } from '@/lib/hooks/use-nodes';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import type { OwnerRef } from '@/types/org';
import type { NodeInfo } from '@/types/node';
import type { NodeGatewayStatus } from '@/types/node-join';
import { cn } from '@/lib/utils';

interface AddNodeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onAdded?: (node: NodeInfo | null) => void;
}

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

export function AddNodeDialog({ open, onOpenChange, onAdded }: AddNodeDialogProps) {
  const { t } = useTranslation('nodes');
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const [tab, setTab] = useState<'address' | 'code'>('address');
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: currentUserId });

  const [gateway, setGateway] = useState<NodeGatewayStatus | null>(null);
  const [gatewayLoading, setGatewayLoading] = useState(false);
  const [gatewayError, setGatewayError] = useState<string | null>(null);
  const [copiedUrl, setCopiedUrl] = useState<string | null>(null);

  const [codeInput, setCodeInput] = useState('');
  const [codeError, setCodeError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const completePairing = useCompleteNodePairing();
  const completePairingAsync = completePairing.mutateAsync;

  const scope = owner.id > 0 ? owner : undefined;
  const openRef = useRef(open);
  openRef.current = open;

  const ensureGateway = useCallback(async () => {
    setGatewayLoading(true);
    setGatewayError(null);
    try {
      const current = await nodesApi.gatewayStatus();
      let next: NodeGatewayStatus;
      if (!current.running) {
        next = await nodesApi.startGateway(true);
      } else if (!current.waiting) {
        next = await nodesApi.setGatewayWaiting(true);
      } else {
        next = current;
      }
      setGateway(next);
      if (!openRef.current && next.running && next.waiting) {
        void nodesApi.setGatewayWaiting(false).catch(() => undefined);
      }
    } catch (err) {
      setGatewayError(errorText(err));
    } finally {
      setGatewayLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!open) return;
    setTab('address');
    setCodeInput('');
    setCodeError(null);
    setGateway(null);
    setGatewayError(null);
    setCopiedUrl(null);
    void ensureGateway();
  }, [open, ensureGateway]);

  const wasOpenRef = useRef(false);
  useEffect(() => {
    if (wasOpenRef.current && !open) {
      void nodesApi.setGatewayWaiting(false).catch(() => undefined);
    }
    wasOpenRef.current = open;
  }, [open]);

  useEffect(() => {
    if (open && currentUserId > 0 && owner.type === 'user' && owner.id === 0) {
      setOwner({ type: 'user', id: currentUserId });
    }
  }, [open, currentUserId, owner]);

  const announceConnected = (node: NodeInfo | null) => {
    if (!node) {
      toast.success(t('add.pairSuccessNoWorkload', { name: t('card.paired') }));
      return;
    }
    const bots = node.bots.length;
    const tasks = node.tasks.length;
    if (bots + tasks > 0) {
      toast.success(t('add.pairSuccess', { name: node.name, bots, tasks }));
    } else {
      toast.success(t('add.pairSuccessNoWorkload', { name: node.name }));
    }
  };

  const handleComplete = async () => {
    const code = codeInput.trim();
    if (!code) {
      setCodeError(t('add.codeRequired'));
      return;
    }
    setCodeError(null);
    setSubmitting(true);
    try {
      const node = await completePairingAsync({ code, owner: scope });
      announceConnected(node);
      onAdded?.(node);
      onOpenChange(false);
    } catch (err) {
      setCodeError(t('add.completeFailed', { detail: errorText(err) }));
    } finally {
      setSubmitting(false);
    }
  };

  const handleCopyAddress = async (url: string) => {
    try {
      await navigator.clipboard?.writeText(url);
      setCopiedUrl(url);
      window.setTimeout(() => setCopiedUrl((prev) => (prev === url ? null : prev)), 1500);
    } catch {
      // clipboard unavailable — the address stays visible on screen
    }
  };

  const urls = gateway?.urls?.length ? gateway.urls : (gateway?.addresses ?? []);
  const gatewayWaiting = !!gateway?.running && gateway.waiting;
  const serviceName = gateway?.serviceName || '_niuniu-node-pair._tcp';

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-lg" data-testid="add-node-dialog">
        <DialogHeader>
          <DialogTitle>{t('add.title')}</DialogTitle>
          <DialogDescription>{t('add.description')}</DialogDescription>
        </DialogHeader>

        {myOrgs.length > 0 && (
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="add-node-owner">{t('add.owner')}</Label>
            <select
              id="add-node-owner"
              data-testid="add-node-owner"
              value={`${owner.type}:${owner.id}`}
              onChange={(e) => {
                const [type, idStr] = e.target.value.split(':');
                setOwner({ type: type as 'user' | 'org', id: Number(idStr) });
              }}
              className="h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            >
              <option value={`user:${currentUserId}`}>{t('add.ownerPersonal')}</option>
              {myOrgs.map((org) => (
                <option key={org.id} value={`org:${org.id}`}>
                  {t('add.ownerOrg', { name: org.name })}
                </option>
              ))}
            </select>
            <p className="text-xs text-muted-foreground">{t('add.ownerHint')}</p>
          </div>
        )}

        <div role="tablist" className="flex items-center gap-1 rounded-md bg-warm-muted p-1">
          {(['address', 'code'] as const).map((key) => (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={tab === key}
              data-testid={`add-node-tab-${key}`}
              onClick={() => setTab(key)}
              className={cn(
                'flex-1 rounded px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
                tab === key
                  ? 'bg-warm-surface text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {t(key === 'address' ? 'add.tabAddress' : 'add.tabCode')}
            </button>
          ))}
        </div>

        {tab === 'address' && (
          <div className="flex flex-col gap-3" data-testid="add-node-address-panel">
            <div className="flex items-center justify-between">
              <span className="text-xs text-muted-foreground">{t('add.addressPanelTitle')}</span>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-7 gap-1 px-2 text-xs"
                onClick={() => void ensureGateway()}
                disabled={gatewayLoading}
                data-testid="add-node-gateway-refresh"
              >
                <RefreshCw
                  className={cn('h-3 w-3', gatewayLoading && 'animate-spin')}
                  aria-hidden="true"
                />
                {t('add.refreshAddress')}
              </Button>
            </div>

            {gatewayLoading && !gateway && (
              <div
                className="flex items-center gap-2 rounded-md border border-dashed border-warm-border p-4 text-xs text-muted-foreground"
                data-testid="add-node-gateway-loading"
              >
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                {t('add.addressLoading')}
              </div>
            )}

            {gatewayError && (
              <div
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-destructive/30 bg-destructive/10 p-2.5 text-xs text-destructive-text"
                role="alert"
                data-testid="add-node-gateway-error"
              >
                <span className="inline-flex items-start gap-1.5">
                  <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  {t('add.addressFailed', { detail: gatewayError })}
                </span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-7 px-2 text-xs"
                  onClick={() => void ensureGateway()}
                  data-testid="add-node-gateway-retry"
                >
                  {t('add.addressRetry')}
                </Button>
              </div>
            )}

            {gateway && (
              <div className="flex flex-col gap-2.5" data-testid="add-node-address-content">
                <div
                  className={cn(
                    'flex items-center gap-2 rounded-md border px-2.5 py-2 text-xs font-medium',
                    gatewayWaiting
                      ? 'border-info/30 bg-info/10 text-info'
                      : 'border-warm-border bg-warm-muted text-warm-text-muted',
                  )}
                  data-testid="add-node-gateway-status"
                  data-waiting={gatewayWaiting ? 'true' : 'false'}
                >
                  {gatewayWaiting ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                  ) : (
                    <AlertCircle className="h-3.5 w-3.5" aria-hidden="true" />
                  )}
                  {gatewayWaiting ? t('add.addressWaiting') : t('add.addressNotWaiting')}
                </div>

                <div className="flex flex-col gap-1.5">
                  <span className="text-[11px] text-muted-foreground">{t('add.addressHint')}</span>
                  {urls.length === 0 ? (
                    <div
                      className="rounded-md border border-dashed border-warm-border p-3 text-center text-xs text-muted-foreground"
                      data-testid="add-node-address-empty"
                    >
                      {t('add.addressEmpty')}
                    </div>
                  ) : (
                    <div className="flex flex-col gap-1.5" data-testid="add-node-address-list">
                      {urls.map((url, index) => (
                        <div
                          key={`${url}-${index}`}
                          data-testid={`add-node-address-item-${index}`}
                          className="flex items-center gap-2 rounded-md border border-warm-border bg-warm-muted/50 px-2.5 py-2"
                        >
                          <Monitor
                            className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                            aria-hidden="true"
                          />
                          <code
                            className="min-w-0 flex-1 truncate text-xs font-medium text-foreground"
                            data-testid={`add-node-address-value-${index}`}
                          >
                            {url}
                          </code>
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            className="h-7 shrink-0 gap-1 px-2 text-xs"
                            onClick={() => void handleCopyAddress(url)}
                            data-testid={`add-node-address-copy-${index}`}
                          >
                            {copiedUrl === url ? (
                              <Check className="h-3 w-3" aria-hidden="true" />
                            ) : (
                              <Copy className="h-3 w-3" aria-hidden="true" />
                            )}
                            {copiedUrl === url ? t('add.copied') : t('add.copy')}
                          </Button>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                <div
                  className="flex items-start gap-2 rounded-md border border-warm-border bg-warm-surface p-2.5 text-[11px] text-muted-foreground"
                  data-testid="add-node-mdns-status"
                >
                  <Wifi className="mt-0.5 h-3 w-3 shrink-0 text-info" aria-hidden="true" />
                  <span>
                    {gateway.mdns
                      ? t('add.addressMdnsOn', { service: serviceName })
                      : t('add.addressMdnsOff')}
                  </span>
                </div>

                {gateway.lastError && (
                  <div
                    className="rounded-md border border-warning/30 bg-warning/10 p-2 text-xs text-warning"
                    role="alert"
                  >
                    {gateway.lastError}
                  </div>
                )}
              </div>
            )}

            <div className="flex flex-col gap-1.5">
              {[1, 2, 3].map((step) => (
                <div key={step} className="flex items-start gap-2 text-xs text-foreground">
                  <span className="flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-brand-soft text-[10px] font-semibold text-brand">
                    {step}
                  </span>
                  <span>{t(`add.addressStep${step}`)}</span>
                </div>
              ))}
            </div>

            <div className="flex items-start gap-2 rounded-md border border-warm-border bg-warm-muted/50 p-2.5 text-[11px] text-muted-foreground">
              <ShieldCheck className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <span>{t('add.addressNote')}</span>
            </div>
          </div>
        )}

        {tab === 'code' && (
          <div className="flex flex-col gap-3" data-testid="add-node-code-panel">
            <div className="rounded-lg border border-warm-border bg-warm-muted/50 p-4 text-center">
              <div className="text-[11px] text-muted-foreground">{t('add.codeLabel')}</div>
              <div
                className="mt-2 flex items-center justify-center gap-2 text-sm font-medium text-foreground"
                data-testid="pairing-code-entry-hint"
              >
                <KeyRound className="h-4 w-4 text-brand" aria-hidden="true" />
                {t('add.codeDeviceHint')}
              </div>
              <div className="mt-1 text-[11px] text-muted-foreground">{t('add.codeHint')}</div>
            </div>

            {[1, 2, 3].map((step) => (
              <div key={step} className="flex items-start gap-2 text-xs text-foreground">
                <span className="flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-brand-soft text-[10px] font-semibold text-brand">
                  {step}
                </span>
                <span>{t(`add.step${step}`)}</span>
              </div>
            ))}

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="add-node-code-input">{t('add.inputLabel')}</Label>
              <Input
                id="add-node-code-input"
                data-testid="add-node-code-input"
                value={codeInput}
                onChange={(e) => {
                  setCodeInput(e.target.value);
                  setCodeError(null);
                }}
                placeholder={t('add.inputPlaceholder')}
              />
              {codeError && (
                <p className="text-xs text-destructive-text" role="alert">
                  {codeError}
                </p>
              )}
            </div>

            <Button
              type="button"
              className="w-full"
              disabled={submitting}
              onClick={() => void handleComplete()}
              data-testid="add-node-complete-button"
            >
              {submitting && <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />}
              {submitting ? t('add.completing') : t('add.complete')}
            </Button>
          </div>
        )}

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={submitting}
          >
            {t('add.cancel')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
