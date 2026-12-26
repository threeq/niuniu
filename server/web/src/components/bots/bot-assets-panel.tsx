import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertTriangle,
  GitBranch,
  History,
  Lock,
  Rocket,
  RotateCcw,
  Save,
  ShieldAlert,
} from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  useApproveBotAssetVersion,
  useBotAssetVersions,
  useBotAssets,
  useBotAuditEvents,
  useBotPendingAssetVersions,
  useCreateBotAsset,
  usePromoteBotAutomationDraft,
  useRejectBotAssetVersion,
  useRollbackBotAsset,
  useUpdateBotAsset,
} from '@/lib/hooks/use-bots';
import { botAssetApi } from '@/lib/bot-api';
import type { BotAsset, BotAssetKind } from '@/types/bot';

const ASSET_KINDS: BotAssetKind[] = [
  'soul_learned',
  'skill',
  'sop',
  'working_policy',
  'prompt_template',
  'automation_draft',
  'ops_config',
  'soul_core',
];

function outcomeClass(outcome: string): string {
  if (outcome === 'denied') return 'bg-destructive/10 text-destructive-text';
  if (outcome === 'pending') return 'bg-warning/10 text-warning';
  return 'bg-success/10 text-success';
}

function versionStatusClass(status: string): string {
  if (status === 'applied') return 'bg-success/10 text-success';
  if (status === 'pending') return 'bg-warning/10 text-warning';
  if (status === 'failed' || status === 'rejected') return 'bg-destructive/10 text-destructive-text';
  return 'bg-muted text-muted-foreground';
}

function evalStatusClass(status: string): string {
  if (status === 'passed') return 'bg-success/10 text-success';
  if (status === 'failed') return 'bg-destructive/10 text-destructive-text';
  return 'bg-muted text-muted-foreground';
}

function formatDetails(raw: string): string {
  if (!raw) return '';
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

export function BotAssetsPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const { data: assets, isLoading } = useBotAssets(botId);
  const { data: pending } = useBotPendingAssetVersions(botId);
  const { data: audit } = useBotAuditEvents(botId);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [draft, setDraft] = useState('');
  const [diffById, setDiffById] = useState<Record<number, string>>({});
  const [newKind, setNewKind] = useState<BotAssetKind>('soul_learned');
  const [newKey, setNewKey] = useState('');
  const [newContent, setNewContent] = useState('');
  const [showCreate, setShowCreate] = useState(false);

  const createAsset = useCreateBotAsset(botId);
  const updateAsset = useUpdateBotAsset(botId);
  const rollbackAsset = useRollbackBotAsset(botId);
  const approveVersion = useApproveBotAssetVersion(botId);
  const rejectVersion = useRejectBotAssetVersion(botId);
  const promoteDraft = usePromoteBotAutomationDraft(botId);
  const versionsQuery = useBotAssetVersions(botId, selectedId ?? undefined);

  const selected = useMemo(
    () => (assets ?? []).find((a) => a.id === selectedId) ?? null,
    [assets, selectedId],
  );

  const selectAsset = (asset: BotAsset) => {
    setSelectedId(asset.id);
    setDraft(asset.content);
  };

  const handleSave = async () => {
    if (!selected) return;
    try {
      await updateAsset.mutateAsync({
        assetId: selected.id,
        content: draft,
        base_version: selected.current_version,
      });
      toast.success(t('asset.saved'));
    } catch (err) {
      toast.error(`${t('asset.saveFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleRollback = async (asset: BotAsset, version: number) => {
    try {
      await rollbackAsset.mutateAsync({ assetId: asset.id, version });
      toast.success(t('asset.rolledBack', { version }));
      setDiffById({});
    } catch (err) {
      toast.error(`${t('asset.rollbackFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handlePromoteDraft = async (asset: BotAsset) => {
    try {
      const res = await promoteDraft.mutateAsync(asset.id);
      toast.success(
        t('asset.promoted', { id: res.automation.id, name: res.automation.name }),
      );
    } catch (err) {
      toast.error(`${t('asset.promoteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleShowDiff = async (asset: BotAsset, version: number) => {
    if (diffById[version] !== undefined) {
      setDiffById((prev) => {
        const next = { ...prev };
        delete next[version];
        return next;
      });
      return;
    }
    try {
      const res = await botAssetApi.diff(botId, asset.id, version - 1, version);
      setDiffById((prev) => ({ ...prev, [version]: res.diff || t('asset.noDiff') }));
    } catch (err) {
      toast.error(`${t('asset.diffFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleCreate = async () => {
    try {
      const res = await createAsset.mutateAsync({
        kind: newKind,
        key: newKey || 'default',
        content: newContent,
      });
      toast.success(t('asset.created'));
      setNewKey('');
      setNewContent('');
      setShowCreate(false);
      if (res.asset) setSelectedId(res.asset.id);
    } catch (err) {
      toast.error(`${t('asset.createFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleApprove = async (versionId: number) => {
    try {
      await approveVersion.mutateAsync(versionId);
      toast.success(t('asset.approved'));
    } catch (err) {
      toast.error(`${t('asset.approveFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleReject = async (versionId: number) => {
    try {
      await rejectVersion.mutateAsync({ versionId, reason: t('asset.rejectedReason') });
      toast.success(t('asset.rejected'));
    } catch (err) {
      toast.error(`${t('asset.rejectFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  return (
    <div className="flex flex-col gap-4" data-testid="bot-assets-panel">
      {(pending ?? []).length > 0 && (
        <section className="flex flex-col gap-2 rounded-md border border-warning/40 bg-warning/5 p-2">
          <h4 className="flex items-center gap-1 text-xs font-semibold text-foreground">
            <ShieldAlert className="h-3.5 w-3.5" aria-hidden="true" />
            {t('asset.pendingTitle')}
          </h4>
          {(pending ?? []).map((v) => (
            <div key={v.id} className="flex flex-col gap-1 border-t pt-2 text-xs">
              <span className="font-medium text-foreground">
                {v.summary || `v${v.version}`}
              </span>
              <span className="text-muted-foreground">
                {t('asset.source', { source: v.source_type })} · {v.source_ref || '—'} ·{' '}
                {new Date(v.created_at).toLocaleString()}
              </span>
              <pre className="max-h-24 overflow-auto whitespace-pre-wrap rounded bg-muted p-1 text-xs text-foreground">
                {v.diff || v.content}
              </pre>
              <div className="flex gap-1">
                <Button
                  type="button"
                  size="sm"
                  className="h-7 text-xs"
                  disabled={approveVersion.isPending}
                  onClick={() => void handleApprove(v.id)}
                >
                  {t('asset.approve')}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-7 text-xs"
                  disabled={rejectVersion.isPending}
                  onClick={() => void handleReject(v.id)}
                >
                  {t('asset.reject')}
                </Button>
              </div>
            </div>
          ))}
        </section>
      )}

      <section className="flex flex-col gap-2">
        <div className="flex items-center justify-between">
          <h4 className="text-xs font-semibold text-foreground">{t('asset.title')}</h4>
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 text-xs"
            onClick={() => setShowCreate((v) => !v)}
          >
            {t('asset.new')}
          </Button>
        </div>

        {showCreate && (
          <div className="flex flex-col gap-2 rounded-md border p-2">
            <Select value={newKind} onValueChange={(v) => setNewKind(v as BotAssetKind)}>
              <SelectTrigger className="h-8 text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {ASSET_KINDS.map((kind) => (
                  <SelectItem key={kind} value={kind} className="text-xs">
                    {t(`asset.kindLabel.${kind}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Input
              value={newKey}
              onChange={(e) => setNewKey(e.target.value)}
              placeholder={t('asset.keyPlaceholder')}
              className="h-8 text-xs"
            />
            <Textarea
              value={newContent}
              onChange={(e) => setNewContent(e.target.value)}
              placeholder={t('asset.contentPlaceholder')}
              className="min-h-20 text-xs"
            />
            <Button
              type="button"
              size="sm"
              className="h-7 text-xs"
              disabled={!newContent.trim() || createAsset.isPending}
              onClick={() => void handleCreate()}
            >
              {t('asset.create')}
            </Button>
          </div>
        )}

        {isLoading ? (
          <p className="text-xs text-muted-foreground">{t('asset.loading')}</p>
        ) : (assets ?? []).length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('asset.empty')}</p>
        ) : (
          <div className="flex flex-col gap-1">
            {(assets ?? []).map((asset) => (
              <Button
                key={asset.id}
                type="button"
                variant="ghost"
                onClick={() => selectAsset(asset)}
                className={`h-auto w-full justify-start gap-1.5 rounded-md px-2 py-1.5 text-left text-xs font-normal ${
                  selectedId === asset.id ? 'bg-brand-soft text-brand' : ''
                }`}
              >
                {asset.locked ? (
                  <Lock className="h-3 w-3 shrink-0" aria-hidden="true" />
                ) : (
                  <GitBranch className="h-3 w-3 shrink-0" aria-hidden="true" />
                )}
                <span className="min-w-0 flex-1 truncate">
                  {t(`asset.kindLabel.${asset.kind}`)} · {asset.key}
                </span>
                <span className="shrink-0 font-mono tabular-nums text-muted-foreground">
                  v{asset.current_version}
                </span>
              </Button>
            ))}
          </div>
        )}
      </section>

      {selected && (
        <section className="flex flex-col gap-2 border-t pt-3">
          <div className="flex items-center gap-1 text-xs">
            <h4 className="min-w-0 flex-1 truncate font-semibold text-foreground">
              {t(`asset.kindLabel.${selected.kind}`)} · {selected.key}
            </h4>
            {selected.locked && (
              <span className="inline-flex items-center gap-0.5 rounded bg-muted px-1 py-px text-xs text-muted-foreground">
                <Lock className="h-2.5 w-2.5" aria-hidden="true" />
                {t('asset.locked')}
              </span>
            )}
            <span className="font-mono text-xs text-muted-foreground">
              v{selected.current_version}
            </span>
          </div>
          <Textarea
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            className="min-h-28 text-xs"
            aria-label={t('asset.contentLabel')}
          />
          <div className="flex gap-1">
            <Button
              type="button"
              size="sm"
              className="h-7 gap-1 text-xs"
              disabled={!draft.trim() || draft === selected.content || updateAsset.isPending}
              onClick={() => void handleSave()}
            >
              <Save className="h-3.5 w-3.5" aria-hidden="true" />
              {t('asset.save')}
            </Button>
            {selected.kind === 'automation_draft' && selected.status === 'active' && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 text-xs"
                disabled={promoteDraft.isPending}
                onClick={() => void handlePromoteDraft(selected)}
              >
                <Rocket className="h-3.5 w-3.5" aria-hidden="true" />
                {t('asset.promoteAutomation')}
              </Button>
            )}
          </div>

          <div className="flex flex-col gap-1.5">
            <h5 className="flex items-center gap-1 text-xs font-semibold text-foreground">
              <History className="h-3.5 w-3.5" aria-hidden="true" />
              {t('asset.versions')}
            </h5>
            {(versionsQuery.data ?? []).map((v) => (
              <div
                key={v.id}
                className="flex flex-col gap-1 border-b pb-2 text-xs"
                data-testid={`bot-asset-version-${v.id}`}
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="font-mono tabular-nums text-muted-foreground">
                    v{v.version}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-foreground">
                    {v.summary || '—'}
                  </span>
                  <span
                    className={`rounded px-1 py-px text-xs ${versionStatusClass(v.status)}`}
                  >
                    {t(`asset.versionStatus.${v.status}`, { defaultValue: v.status })}
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-muted-foreground">
                  <span>
                    {t('asset.authorLabel')}: {v.author}
                  </span>
                  <span>
                    {t('asset.sourceLabel')}: {v.source_type}
                  </span>
                  {v.source_ref && <span>{v.source_ref}</span>}
                  <span>{new Date(v.created_at).toLocaleString()}</span>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <span
                    className={`rounded px-1 py-px text-xs ${evalStatusClass(v.eval_status)}`}
                  >
                    {t('asset.evalLabel')}:{' '}
                    {t(`asset.evalStatus.${v.eval_status}`, { defaultValue: v.eval_status })}
                  </span>
                  {v.eval_result && (
                    <span className="min-w-0 flex-1 truncate text-muted-foreground">
                      {v.eval_result}
                    </span>
                  )}
                </div>
                {(v.status === 'failed' || v.eval_status === 'failed') && (
                  <p className="flex items-center gap-1 rounded bg-destructive/10 p-1 text-xs text-destructive-text">
                    <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
                    {t('asset.evalFailedHint')}
                  </p>
                )}
                <div className="flex flex-wrap items-center gap-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-6 px-2 text-xs"
                    onClick={() => void handleShowDiff(selected, v.version)}
                  >
                    {diffById[v.version] !== undefined ? t('asset.hideDiff') : t('asset.viewDiff')}
                  </Button>
                  {v.status === 'applied' && v.version !== selected.current_version && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-6 gap-1 px-2 text-xs"
                      disabled={rollbackAsset.isPending}
                      onClick={() => void handleRollback(selected, v.version)}
                    >
                      <RotateCcw className="h-3 w-3" aria-hidden="true" />
                      {t('asset.rollback')}
                    </Button>
                  )}
                </div>
                {diffById[v.version] !== undefined && (
                  <pre className="max-h-32 overflow-auto whitespace-pre-wrap rounded bg-muted p-1 text-xs text-foreground">
                    {diffById[v.version]}
                  </pre>
                )}
              </div>
            ))}
          </div>
        </section>
      )}

      <section className="flex flex-col gap-2 border-t pt-3" data-testid="bot-audit-log">
        <h4 className="text-xs font-semibold text-foreground">{t('asset.auditTitle')}</h4>
        {(audit ?? []).length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('asset.auditEmpty')}</p>
        ) : (
          <div className="flex flex-col gap-1.5">
            {(audit ?? []).slice(0, 20).map((ev) => {
              const details = formatDetails(ev.details);
              return (
                <div
                  key={ev.id}
                  className="flex flex-col gap-0.5 border-b pb-1.5 text-xs"
                  data-testid={`bot-audit-event-${ev.id}`}
                >
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                      {t(`asset.eventType.${ev.event_type}`, { defaultValue: ev.event_type })}
                    </span>
                    <span className={`rounded px-1 py-px text-xs ${outcomeClass(ev.outcome)}`}>
                      {t(`asset.outcome.${ev.outcome}`, { defaultValue: ev.outcome })}
                    </span>
                  </div>
                  <span className="text-muted-foreground">
                    {t('asset.authorLabel')}: {ev.actor} · {t('asset.sourceLabel')}:{' '}
                    {ev.source_type}
                    {ev.source_ref ? ` · ${ev.source_ref}` : ''}
                  </span>
                  {(ev.asset_kind || ev.asset_key || ev.version > 0) && (
                    <span className="text-muted-foreground">
                      {ev.asset_kind || '—'} · {ev.asset_key || '—'}
                      {ev.version > 0 ? ` · v${ev.version}` : ''}
                    </span>
                  )}
                  {ev.reason && <span className="text-muted-foreground">{ev.reason}</span>}
                  <span className="text-muted-foreground">
                    {new Date(ev.created_at).toLocaleString()}
                  </span>
                  {details && (
                    <pre className="max-h-24 overflow-auto whitespace-pre-wrap rounded bg-muted p-1 text-xs text-foreground">
                      {details}
                    </pre>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>
    </div>
  );
}
