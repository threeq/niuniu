import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Cpu, KeyRound, Loader2, Monitor, RefreshCw, Server, ShieldCheck } from 'lucide-react';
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
import {
  useCompleteNodePairing,
  usePairDiscoveredNode,
} from '@/lib/hooks/use-nodes';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import type { OwnerRef } from '@/types/org';
import type { NodeDiscoveryDevice, NodeInfo } from '@/types/node';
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
  const [tab, setTab] = useState<'nearby' | 'code'>('nearby');
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: currentUserId });

  const [devices, setDevices] = useState<NodeDiscoveryDevice[]>([]);
  const [discovering, setDiscovering] = useState(false);
  const [discoverError, setDiscoverError] = useState<string | null>(null);
  const [pairingDeviceId, setPairingDeviceId] = useState<string | null>(null);

  const [codeInput, setCodeInput] = useState('');
  const [codeError, setCodeError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const completePairing = useCompleteNodePairing();
  const pairDiscovered = usePairDiscoveredNode();
  const completePairingAsync = completePairing.mutateAsync;
  const pairDiscoveredAsync = pairDiscovered.mutateAsync;

  const ownerKey = `${owner.type}:${owner.id}`;
  const scope = owner.id > 0 ? owner : undefined;

  useEffect(() => {
    if (!open) return;
    setTab('nearby');
    setCodeInput('');
    setCodeError(null);
    setDiscoverError(null);
    setDevices([]);
  }, [open]);

  useEffect(() => {
    if (open && currentUserId > 0 && owner.type === 'user' && owner.id === 0) {
      setOwner({ type: 'user', id: currentUserId });
    }
  }, [open, currentUserId, owner]);

  const loadDevices = useCallback(async () => {
    setDiscovering(true);
    setDiscoverError(null);
    try {
      const list = await nodesApi.discover(scope);
      setDevices(list);
    } catch (err) {
      setDiscoverError(errorText(err));
      setDevices([]);
    } finally {
      setDiscovering(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ownerKey]);

  useEffect(() => {
    if (!open || tab !== 'nearby') return;
    void loadDevices();
  }, [open, tab, loadDevices]);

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

  const handlePairDevice = async (device: NodeDiscoveryDevice) => {
    setDiscoverError(null);
    setPairingDeviceId(device.id);
    try {
      const node = await pairDiscoveredAsync({ device, owner: scope });
      announceConnected(node ?? { ...emptyNode(device) });
      onAdded?.(node);
      onOpenChange(false);
    } catch (err) {
      setDiscoverError(errorText(err));
    } finally {
      setPairingDeviceId(null);
    }
  };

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
          {(['nearby', 'code'] as const).map((key) => (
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
              {t(key === 'nearby' ? 'add.tabNearby' : 'add.tabCode')}
            </button>
          ))}
        </div>

        {tab === 'nearby' && (
          <div className="flex flex-col gap-3" data-testid="add-node-nearby">
            <div className="flex items-center justify-between">
              <span className="text-xs text-muted-foreground">
                {discovering ? t('add.discovering') : t('add.tabNearby')}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-7 gap-1 px-2 text-xs"
                onClick={() => void loadDevices()}
                disabled={discovering}
              >
                <RefreshCw
                  className={cn('h-3 w-3', discovering && 'animate-spin')}
                  aria-hidden="true"
                />
                {t('add.refreshDiscover')}
              </Button>
            </div>

            {discoverError && (
              <div
                className="rounded-md border border-destructive/30 bg-destructive/10 p-2 text-xs text-destructive-text"
                role="alert"
              >
                {t('add.discoverFailed', { detail: discoverError })}
              </div>
            )}

            {devices.length === 0 ? (
              <div className="rounded-md border border-dashed border-warm-border p-6 text-center">
                <Server className="mx-auto mb-2 h-5 w-5 text-muted-foreground" aria-hidden="true" />
                <p className="text-xs font-medium text-foreground">{t('add.nearbyEmpty')}</p>
                <p className="mt-1 text-[11px] text-muted-foreground">{t('add.nearbyHint')}</p>
              </div>
            ) : (
              <div className="flex flex-col gap-2" data-testid="add-node-discover-list">
                {devices.map((device) => {
                  const busy = pairingDeviceId === device.id;
                  const meta = [device.os, device.arch, device.clis.join(' · '), device.address]
                    .filter(Boolean)
                    .join(' · ');
                  return (
                    <div
                      key={device.id}
                      data-testid={`add-node-discover-item-${device.id}`}
                      className="flex items-center gap-3 rounded-md border border-warm-border bg-warm-surface p-2.5"
                    >
                      <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-warm-border bg-warm-muted text-muted-foreground">
                        <Monitor className="h-4 w-4" aria-hidden="true" />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span className="truncate text-sm font-medium text-foreground">
                            {device.name}
                          </span>
                          {device.gpu && (
                            <span className="inline-flex items-center gap-0.5 rounded border border-warm-border bg-warm-muted px-1 py-px text-[10px] text-warm-text-muted">
                              <Cpu className="h-2.5 w-2.5" aria-hidden="true" />
                              {t('card.gpu')}
                            </span>
                          )}
                        </div>
                        {meta && (
                          <div className="truncate text-[11px] text-muted-foreground">{meta}</div>
                        )}
                        {(device.bots.length > 0 || device.tasks.length > 0) && (
                          <div className="mt-0.5 text-[11px] text-info">
                            {t('add.discoveredSummary', {
                              bots: device.bots.length,
                              tasks: device.tasks.length,
                            })}
                          </div>
                        )}
                      </div>
                      <Button
                        type="button"
                        size="sm"
                        className="h-7 shrink-0 px-2 text-xs"
                        disabled={busy || pairingDeviceId !== null}
                        onClick={() => void handlePairDevice(device)}
                        data-testid={`add-node-pair-${device.id}`}
                      >
                        {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                        {busy ? t('add.pairing') : t('add.pair')}
                      </Button>
                    </div>
                  );
                })}
              </div>
            )}

            <div className="flex items-start gap-2 rounded-md border border-warm-border bg-warm-muted/50 p-2.5 text-[11px] text-muted-foreground">
              <ShieldCheck className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <span>{t('add.nearbyNotice')}</span>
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
            disabled={submitting || pairingDeviceId !== null}
          >
            {t('add.cancel')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function emptyNode(device: NodeDiscoveryDevice): NodeInfo {
  return {
    id: device.id,
    name: device.name,
    kind: 'paired',
    status: 'online',
    online: true,
    local: false,
    removed: false,
    isDefault: false,
    ownerType: device.ownerType ?? 'user',
    ownerId: device.ownerId ?? null,
    orgId: null,
    orgName: device.orgName ?? null,
    orgSlug: null,
    shared: device.ownerType === 'org',
    os: device.os,
    arch: device.arch,
    version: '',
    fingerprint: '',
    capabilities: { clis: device.clis, tools: [], gpu: device.gpu },
    bots: device.bots,
    tasks: device.tasks,
    pairedAt: null,
    lastSeen: null,
    revokedAt: null,
    createdAt: null,
    raw: {},
  };
}
