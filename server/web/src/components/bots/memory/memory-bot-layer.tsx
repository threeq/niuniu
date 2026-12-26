import { useDeferredValue, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Brain,
  History,
  Lock,
  Pencil,
  RefreshCw,
  RotateCcw,
  Search,
  Trash2,
} from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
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
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  useBotMemories,
  useBotMemoryVersions,
  useBotProjects,
  useBotRuns,
  useCreateBotMemory,
  useDeleteBotMemory,
  useRestoreBotMemory,
  useRunBotMemoryUpkeep,
  useUndoBotMemoryVersion,
  useUpdateBotMemory,
} from '@/lib/hooks/use-bots';
import { botMemoryApi } from '@/lib/bot-api';
import type {
  BotMemory,
  BotMemoryListParams,
  BotMemoryScope,
  BotMemoryUpkeepResult,
  BotMemoryVersion,
} from '@/types/bot';
import {
  formatMemoryTime,
  memoryStatus,
  memoryStatusClass,
} from './memory-utils';
import {
  LayerEmptyState,
  LayerError,
  LayerLoading,
} from './memory-shared';

const CREATE_SCOPES: BotMemoryScope[] = ['bot', 'user', 'project', 'run'];
type ScopeFilter = 'all' | 'bot' | 'user' | 'core';
type StatusFilter = 'all' | 'active' | 'expired' | 'deleted' | 'superseded';

function parseOptionalId(raw: string): number | undefined {
  const n = Number.parseInt(raw, 10);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

export function BotMemoryBotLayer({
  botId,
  injectedIds,
}: {
  botId: number | string;
  injectedIds: number[];
}) {
  const { t } = useTranslation('bots');
  const { data: projects } = useBotProjects(botId);
  const { data: runs } = useBotRuns(botId);
  const { data: versions } = useBotMemoryVersions(botId);

  const [scopeFilter, setScopeFilter] = useState<ScopeFilter>('all');
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');
  const [search, setSearch] = useState('');
  const deferredSearch = useDeferredValue(search);
  const [showInactive, setShowInactive] = useState(false);
  const [now] = useState(() => Date.now());
  const injectedSet = useMemo(() => new Set(injectedIds), [injectedIds]);

  const includeInactive = showInactive || (statusFilter !== 'active' && statusFilter !== 'all');

  const listParams = useMemo<BotMemoryListParams>(() => {
    const params: BotMemoryListParams = {};
    if (scopeFilter === 'bot' || scopeFilter === 'user') params.scope = scopeFilter;
    const q = deferredSearch.trim();
    if (q) params.q = q;
    if (includeInactive) {
      params.include_deleted = true;
      params.include_inactive = true;
      params.include_superseded = true;
    }
    return params;
  }, [scopeFilter, deferredSearch, includeInactive]);

  const { data: memories, isLoading, isError, refetch } = useBotMemories(botId, listParams);
  const createMemory = useCreateBotMemory(botId);
  const updateMemory = useUpdateBotMemory(botId);
  const deleteMemory = useDeleteBotMemory(botId);
  const restoreMemory = useRestoreBotMemory(botId);
  const runUpkeep = useRunBotMemoryUpkeep(botId);
  const undoVersion = useUndoBotMemoryVersion(botId);

  const [scope, setScope] = useState<BotMemoryScope>('bot');
  const [scopeId, setScopeId] = useState('');
  const [kind, setKind] = useState('');
  const [content, setContent] = useState('');
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);
  const [lastUpkeep, setLastUpkeep] = useState<BotMemoryUpkeepResult | null>(null);
  const [diffById, setDiffById] = useState<Record<number, string>>({});
  const [editTarget, setEditTarget] = useState<BotMemory | null>(null);
  const [editContent, setEditContent] = useState('');
  const [editKind, setEditKind] = useState('');

  const visible = useMemo(() => {
    const rows = memories ?? [];
    return rows.filter((m) => {
      const status = memoryStatus(m, now);
      if (scopeFilter === 'core' && m.kind !== 'core') return false;
      if (statusFilter === 'all') return true;
      return status === statusFilter;
    });
  }, [memories, now, scopeFilter, statusFilter]);

  const handleCreate = async () => {
    if (!content.trim()) return;
    const payload: {
      scope: BotMemoryScope;
      scope_id?: number;
      content: string;
      kind?: string;
    } = {
      scope,
      content: content.trim(),
      kind: kind.trim() || undefined,
    };
    if (scope !== 'bot') {
      const parsed = parseOptionalId(scopeId);
      if ((scope === 'project' || scope === 'run') && parsed === undefined) {
        toast.error(t('memory.scopeIdRequired'));
        return;
      }
      payload.scope_id = parsed;
    }
    try {
      const res = await createMemory.mutateAsync(payload);
      toast.success(res.deduplicated ? t('memory.createdDedup') : t('memory.created'));
      setContent('');
      setKind('');
    } catch (err) {
      toast.error(`${t('memory.createFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleDelete = async (memoryId: number, confirm = false) => {
    try {
      await deleteMemory.mutateAsync({ memoryId, confirm });
      toast.success(t('memory.deleted'));
    } catch (err) {
      toast.error(`${t('memory.deleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const requestDelete = (memoryId: number, memoryScope: BotMemoryScope) => {
    if (memoryScope === 'user') {
      setConfirmDeleteId(memoryId);
      return;
    }
    void handleDelete(memoryId, false);
  };

  const handleRestore = async (memoryId: number) => {
    try {
      await restoreMemory.mutateAsync(memoryId);
      toast.success(t('memory.restored'));
    } catch (err) {
      toast.error(`${t('memory.restoreFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const openEdit = (memory: BotMemory) => {
    setEditTarget(memory);
    setEditContent(memory.content);
    setEditKind(memory.kind);
  };

  const handleSaveEdit = async () => {
    if (!editTarget || !editContent.trim()) return;
    try {
      await updateMemory.mutateAsync({
        memoryId: editTarget.id,
        content: editContent.trim(),
        kind: editKind.trim() || undefined,
      });
      toast.success(t('memoryCenter.botEditSaved'));
      setEditTarget(null);
    } catch (err) {
      toast.error(`${t('memoryCenter.botEditFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleRunUpkeep = async () => {
    try {
      const res = await runUpkeep.mutateAsync();
      setLastUpkeep(res);
      toast.success(res.changed ? t('memory.upkeepDone') : t('memory.upkeepNoChange'));
    } catch (err) {
      toast.error(`${t('memory.upkeepFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleShowDiff = async (version: BotMemoryVersion) => {
    if (diffById[version.id] !== undefined) {
      setDiffById((prev) => {
        const next = { ...prev };
        delete next[version.id];
        return next;
      });
      return;
    }
    try {
      const res = await botMemoryApi.diffVersion(botId, version.id);
      setDiffById((prev) => ({ ...prev, [version.id]: res.diff || t('memory.noDiff') }));
    } catch (err) {
      toast.error(`${t('memory.diffFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleUndo = async (version: BotMemoryVersion) => {
    try {
      const res = await undoVersion.mutateAsync(version.id);
      toast.success(
        res.changed
          ? t('memory.undone', { version: res.version?.version ?? version.version })
          : t('memory.undoNoop'),
      );
    } catch (err) {
      toast.error(`${t('memory.undoFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const versionList = versions ?? [];

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-bot-layer">
      <div className="flex flex-col gap-2 rounded-md border p-2">
        <div className="flex items-center gap-1.5">
          <Select value={scope} onValueChange={(v) => setScope(v as BotMemoryScope)}>
            <SelectTrigger className="h-8 text-xs" aria-label={t('memory.scopeLabel')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {CREATE_SCOPES.map((s) => (
                <SelectItem key={s} value={s} className="text-xs">
                  {t(`memory.scope.${s}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Input
            value={kind}
            onChange={(e) => setKind(e.target.value)}
            placeholder={t('memory.kindPlaceholder')}
            aria-label={t('memory.kindLabel')}
            className="h-8 text-xs"
          />
        </div>

        {scope === 'project' && (
          <Select value={scopeId} onValueChange={setScopeId}>
            <SelectTrigger className="h-8 text-xs" aria-label={t('memory.scopeId.project')}>
              <SelectValue placeholder={t('memory.scopeIdPlaceholder')} />
            </SelectTrigger>
            <SelectContent>
              {(projects ?? []).map((p) => (
                <SelectItem key={p.project_id} value={String(p.project_id)} className="text-xs">
                  {p.project_name || `#${p.project_id}`}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}

        {scope === 'run' && (
          <Select value={scopeId} onValueChange={setScopeId}>
            <SelectTrigger className="h-8 text-xs" aria-label={t('memory.scopeId.run')}>
              <SelectValue placeholder={t('memory.scopeIdPlaceholder')} />
            </SelectTrigger>
            <SelectContent>
              {(runs ?? []).map((run) => (
                <SelectItem key={run.id} value={String(run.id)} className="text-xs">
                  #{run.id} · {run.input_summary || run.trigger_type}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}

        {scope === 'user' && (
          <Input
            value={scopeId}
            onChange={(e) => setScopeId(e.target.value)}
            inputMode="numeric"
            placeholder={t('memory.scopeId.userPlaceholder')}
            aria-label={t('memory.scopeId.user')}
            className="h-8 text-xs"
          />
        )}

        <Textarea
          value={content}
          onChange={(e) => setContent(e.target.value)}
          placeholder={t('memory.placeholder')}
          className="min-h-16 text-xs"
          aria-label={t('memory.contentLabel')}
        />
        <p className="text-[11px] text-muted-foreground">{t('memoryCenter.botCreateHint')}</p>
        <Button
          type="button"
          size="sm"
          className="h-8 gap-1 text-xs"
          disabled={!content.trim() || createMemory.isPending}
          onClick={() => void handleCreate()}
        >
          <Brain className="h-3.5 w-3.5" aria-hidden="true" />
          {t('memory.add')}
        </Button>
      </div>

      <div className="flex flex-col gap-2">
        <div className="flex items-center gap-1.5">
          <div className="relative min-w-0 flex-1">
            <Search
              className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
              aria-hidden="true"
            />
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t('memory.searchPlaceholder')}
              aria-label={t('memory.searchLabel')}
              className="h-8 pl-7 text-xs"
            />
          </div>
          <Select value={scopeFilter} onValueChange={(v) => setScopeFilter(v as ScopeFilter)}>
            <SelectTrigger
              className="h-8 w-24 shrink-0 text-xs"
              aria-label={t('memoryCenter.botFilterScope')}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all" className="text-xs">
                {t('memoryCenter.botFilterAll')}
              </SelectItem>
              <SelectItem value="bot" className="text-xs">
                {t('memory.scope.bot')}
              </SelectItem>
              <SelectItem value="user" className="text-xs">
                {t('memory.scope.user')}
              </SelectItem>
              <SelectItem value="core" className="text-xs">
                {t('memoryCenter.botFilterCore')}
              </SelectItem>
            </SelectContent>
          </Select>
          <Select value={statusFilter} onValueChange={(v) => setStatusFilter(v as StatusFilter)}>
            <SelectTrigger
              className="h-8 w-28 shrink-0 text-xs"
              aria-label={t('memoryCenter.botStatusLabel')}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all" className="text-xs">
                {t('memoryCenter.botStatusAll')}
              </SelectItem>
              <SelectItem value="active" className="text-xs">
                {t('memory.status.active')}
              </SelectItem>
              <SelectItem value="expired" className="text-xs">
                {t('memory.status.expired')}
              </SelectItem>
              <SelectItem value="deleted" className="text-xs">
                {t('memory.status.deleted')}
              </SelectItem>
              <SelectItem value="superseded" className="text-xs">
                {t('memory.status.superseded')}
              </SelectItem>
            </SelectContent>
          </Select>
        </div>
        <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Checkbox
            checked={showInactive}
            onCheckedChange={(v) => setShowInactive(v === true)}
          />
          {t('memory.showInactive')}
        </label>
      </div>

      {isLoading ? (
        <LayerLoading label={t('memory.loading')} />
      ) : isError ? (
        <LayerError
          message={t('memoryCenter.error')}
          onRetry={() => void refetch()}
          retryLabel={t('memoryCenter.retry')}
        />
      ) : visible.length === 0 ? (
        <LayerEmptyState
          testId="bot-memory-empty"
          title={(memories ?? []).length === 0 ? t('memoryCenter.emptyBot') : t('memoryCenter.noResults')}
          hint={(memories ?? []).length === 0 ? t('memoryCenter.emptyHintBot') : undefined}
        />
      ) : (
        <div className="flex flex-col gap-1.5" data-testid="bot-memory-list">
          <p className="text-xs text-muted-foreground">
            {t('memory.count', {
              total: visible.length,
              active: visible.filter((m) => memoryStatus(m, now) === 'active').length,
            })}
          </p>
          {visible.map((m) => {
            const status = memoryStatus(m, now);
            const isCore = m.kind === 'core';
            const injected = injectedSet.has(m.id);
            return (
              <div
                key={m.id}
                className="flex flex-col gap-1 border-b pb-2 text-xs"
                data-testid={`bot-memory-item-${m.id}`}
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="rounded bg-brand-soft px-1 py-px text-brand">
                    {t(`memory.scope.${m.scope}`)}
                    {m.scope !== 'bot' && m.scope_id > 0 ? ` #${m.scope_id}` : ''}
                  </span>
                  <span className="rounded bg-muted px-1 py-px text-muted-foreground">
                    {m.kind}
                  </span>
                  <span className={`rounded px-1 py-px ${memoryStatusClass(status)}`}>
                    {t(`memory.status.${status}`)}
                  </span>
                  {injected && (
                    <span
                      className="rounded bg-brand-soft px-1 py-px text-[11px] font-medium text-brand"
                      data-testid={`bot-memory-injected-${m.id}`}
                    >
                      {t('memoryCenter.botInjectedBadge')}
                    </span>
                  )}
                  <span className="flex-1" />
                  {status === 'deleted' ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-7 gap-1 px-2 text-xs"
                      disabled={restoreMemory.isPending}
                      aria-label={t('memory.restore')}
                      onClick={() => void handleRestore(m.id)}
                    >
                      <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('memory.restore')}
                    </Button>
                  ) : isCore ? (
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      disabled
                      className="h-7 w-7 text-muted-foreground"
                      aria-label={t('memory.coreProtected')}
                      title={t('memory.coreProtected')}
                    >
                      <Lock className="h-3.5 w-3.5" aria-hidden="true" />
                    </Button>
                  ) : (
                    <>
                      {status === 'active' && (
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          className="h-7 w-7 text-muted-foreground"
                          aria-label={t('memoryCenter.botEdit')}
                          onClick={() => openEdit(m)}
                        >
                          <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                        </Button>
                      )}
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
                        aria-label={t('memory.delete')}
                        onClick={() => requestDelete(m.id, m.scope)}
                      >
                        <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    </>
                  )}
                </div>
                <p className="whitespace-pre-wrap text-foreground">{m.content}</p>
                <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-muted-foreground">
                  <span>
                    {t('memory.confidenceLabel')} {Math.round(m.confidence * 100)}%
                  </span>
                  <span>
                    {t('memory.sourceLabel')}: {m.source_type}
                  </span>
                  {m.source_ref && <span>{m.source_ref}</span>}
                  <span>v{m.version}</span>
                  <span>{formatMemoryTime(m.updated_at)}</span>
                  {m.expires_at && (
                    <span>
                      {t('memory.expiresAt')}: {formatMemoryTime(m.expires_at)}
                    </span>
                  )}
                </div>
                {isCore && (
                  <span className="text-muted-foreground">{t('memory.coreProtectedHint')}</span>
                )}
              </div>
            );
          })}
        </div>
      )}

      <section className="flex flex-col gap-2 border-t pt-3" data-testid="bot-memory-upkeep">
        <div className="flex items-center gap-1.5">
          <h4 className="flex min-w-0 flex-1 items-center gap-1 text-xs font-semibold text-foreground">
            <History className="h-3.5 w-3.5" aria-hidden="true" />
            {t('memory.upkeepTitle')}
          </h4>
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 gap-1 px-2 text-xs"
            disabled={runUpkeep.isPending}
            onClick={() => void handleRunUpkeep()}
          >
            <RefreshCw className="h-3 w-3" aria-hidden="true" />
            {runUpkeep.isPending ? t('memory.upkeepRunning') : t('memory.runUpkeep')}
          </Button>
        </div>
        <p className="text-xs text-muted-foreground">{t('memory.upkeepDesc')}</p>
        {lastUpkeep && (
          <p className="rounded-md bg-muted p-2 text-xs text-foreground">
            {t('memory.upkeepSummary', {
              scanned: lastUpkeep.scanned,
              expired: lastUpkeep.expired,
              merged: lastUpkeep.merged,
              active: lastUpkeep.active,
            })}
          </p>
        )}
        {versionList.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('memory.versionsEmpty')}</p>
        ) : (
          <div className="flex flex-col gap-1.5">
            {versionList.map((v, index) => (
              <div
                key={v.id}
                className="flex flex-col gap-1 border-b pb-2 text-xs"
                data-testid={`bot-memory-version-${v.id}`}
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="font-mono tabular-nums text-muted-foreground">v{v.version}</span>
                  <span className="rounded bg-muted px-1 py-px text-muted-foreground">
                    {t(`memory.versionKind.${v.kind}`, { defaultValue: v.kind })}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-foreground">
                    {v.summary || '—'}
                  </span>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-6 px-2 text-xs"
                    onClick={() => void handleShowDiff(v)}
                  >
                    {diffById[v.id] !== undefined ? t('memory.hideDiff') : t('memory.viewDiff')}
                  </Button>
                  {index === 0 && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-6 gap-1 px-2 text-xs"
                      disabled={undoVersion.isPending}
                      onClick={() => void handleUndo(v)}
                    >
                      <RotateCcw className="h-3 w-3" aria-hidden="true" />
                      {t('memory.undo')}
                    </Button>
                  )}
                </div>
                <span className="text-muted-foreground">
                  {v.author} · {v.source_type} · {formatMemoryTime(v.created_at)}
                </span>
                {diffById[v.id] !== undefined && (
                  <pre className="max-h-32 overflow-auto whitespace-pre-wrap rounded bg-muted p-1 text-xs text-foreground">
                    {diffById[v.id]}
                  </pre>
                )}
              </div>
            ))}
          </div>
        )}
      </section>

      <Dialog
        open={editTarget !== null}
        onOpenChange={(open) => {
          if (!open) setEditTarget(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('memoryCenter.botEditTitle')}</DialogTitle>
            <DialogDescription>{t('memoryCenter.botCreateHint')}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-2">
            <Input
              value={editKind}
              onChange={(e) => setEditKind(e.target.value)}
              placeholder={t('memory.kindPlaceholder')}
              aria-label={t('memoryCenter.botEditKind')}
              className="h-8 text-xs"
            />
            <Textarea
              value={editContent}
              onChange={(e) => setEditContent(e.target.value)}
              aria-label={t('memoryCenter.botEditContent')}
              className="min-h-24 text-xs"
            />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" size="sm" onClick={() => setEditTarget(null)}>
              {t('memoryCenter.cancel')}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!editContent.trim() || updateMemory.isPending}
              onClick={() => void handleSaveEdit()}
            >
              {t('memoryCenter.botEditSave')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog
        open={confirmDeleteId !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmDeleteId(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memory.confirmDeleteTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('memory.confirmDeleteDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common:actions.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                if (confirmDeleteId !== null) void handleDelete(confirmDeleteId, true);
                setConfirmDeleteId(null);
              }}
            >
              {t('memory.delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
