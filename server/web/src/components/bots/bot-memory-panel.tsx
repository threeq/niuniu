import { useDeferredValue, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Brain,
  Check,
  History,
  Lock,
  Pencil,
  RefreshCw,
  RotateCcw,
  Search,
  Trash2,
  X,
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

const MEMORY_SCOPES: BotMemoryScope[] = ['bot', 'project', 'user', 'run'];

type ScopeFilter = 'all' | BotMemoryScope;

function memoryStatus(
  m: BotMemory,
  now: number,
): 'active' | 'expired' | 'deleted' | 'superseded' {
  if (m.deleted_at) return 'deleted';
  if (m.superseded_by) return 'superseded';
  if (m.expired_at) return 'expired';
  if (m.expires_at && new Date(m.expires_at).getTime() <= now) return 'expired';
  return 'active';
}

function statusClass(status: 'active' | 'expired' | 'deleted' | 'superseded'): string {
  if (status === 'active') return 'bg-success/10 text-success';
  if (status === 'expired') return 'bg-warning/10 text-warning';
  if (status === 'deleted') return 'bg-destructive/10 text-destructive-text';
  return 'bg-muted text-muted-foreground';
}

function parseOptionalId(raw: string): number | undefined {
  const n = Number.parseInt(raw, 10);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

export function BotMemoryPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const { data: projects } = useBotProjects(botId);
  const { data: runs } = useBotRuns(botId);
  const { data: versions, refetch: refetchVersions } = useBotMemoryVersions(botId);

  const [scopeFilter, setScopeFilter] = useState<ScopeFilter>('all');
  const [search, setSearch] = useState('');
  const deferredSearch = useDeferredValue(search);
  const [showInactive, setShowInactive] = useState(false);

  const listParams = useMemo<BotMemoryListParams>(() => {
    const params: BotMemoryListParams = {};
    if (scopeFilter !== 'all') params.scope = scopeFilter;
    const q = deferredSearch.trim();
    if (q) params.q = q;
    if (showInactive) {
      params.include_deleted = true;
      params.include_inactive = true;
      params.include_superseded = true;
    }
    return params;
  }, [scopeFilter, deferredSearch, showInactive]);

  const {
    data: memories,
    isLoading,
    isFetching,
    refetch: refetchMemories,
  } = useBotMemories(botId, listParams);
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
  const [editingId, setEditingId] = useState<number | null>(null);
  const [editContent, setEditContent] = useState('');
  const [editKind, setEditKind] = useState('');

  const [now] = useState(() => Date.now());
  const visible = memories ?? [];
  const activeCount = visible.filter((m) => memoryStatus(m, now) === 'active').length;

  const handleCreate = async () => {
    if (!content.trim()) return;
    if (scope !== 'bot') {
      const parsed = parseOptionalId(scopeId);
      if (scope === 'project' && parsed === undefined) {
        toast.error(t('memory.scopeIdRequired'));
        return;
      }
      if (scope === 'run' && parsed === undefined) {
        toast.error(t('memory.scopeIdRequired'));
        return;
      }
      try {
        const res = await createMemory.mutateAsync({
          scope,
          scope_id: parsed,
          content: content.trim(),
          kind: kind.trim() || undefined,
        });
        toast.success(res.deduplicated ? t('memory.createdDedup') : t('memory.created'));
        setContent('');
        setKind('');
      } catch (err) {
        toast.error(`${t('memory.createFailed')}: ${err instanceof Error ? err.message : String(err)}`);
      }
      return;
    }
    try {
      const res = await createMemory.mutateAsync({
        scope,
        content: content.trim(),
        kind: kind.trim() || undefined,
      });
      toast.success(res.deduplicated ? t('memory.createdDedup') : t('memory.created'));
      setContent('');
      setKind('');
    } catch (err) {
      toast.error(`${t('memory.createFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const startEdit = (m: BotMemory) => {
    setEditingId(m.id);
    setEditContent(m.content);
    setEditKind(m.kind);
  };

  const cancelEdit = () => {
    setEditingId(null);
    setEditContent('');
    setEditKind('');
  };

  const handleSaveEdit = async (memoryId: number) => {
    const content = editContent.trim();
    if (!content) return;
    try {
      await updateMemory.mutateAsync({
        memoryId,
        input: { content, kind: editKind.trim() || undefined },
      });
      toast.success(t('memory.updated'));
      cancelEdit();
    } catch (err) {
      toast.error(`${t('memory.updateFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleRefresh = () => {
    void refetchMemories();
    void refetchVersions();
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
    <div className="flex flex-col gap-4" data-testid="bot-memory-panel">
      <div className="flex flex-col gap-2 rounded-md border p-2">
        <Select value={scope} onValueChange={(v) => setScope(v as BotMemoryScope)}>
          <SelectTrigger className="h-8 text-xs" aria-label={t('memory.scopeLabel')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {MEMORY_SCOPES.map((s) => (
              <SelectItem key={s} value={s} className="text-xs">
                {t(`memory.scope.${s}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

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

        <Input
          value={kind}
          onChange={(e) => setKind(e.target.value)}
          placeholder={t('memory.kindPlaceholder')}
          aria-label={t('memory.kindLabel')}
          className="h-8 text-xs"
        />
        <Textarea
          value={content}
          onChange={(e) => setContent(e.target.value)}
          placeholder={t('memory.placeholder')}
          className="min-h-16 text-xs"
          aria-label={t('memory.contentLabel')}
        />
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
              aria-label={t('memory.filterScopeLabel')}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all" className="text-xs">
                {t('memory.allScopes')}
              </SelectItem>
              {MEMORY_SCOPES.map((s) => (
                <SelectItem key={s} value={s} className="text-xs">
                  {t(`memory.scope.${s}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button
            type="button"
            size="icon"
            variant="outline"
            className="h-8 w-8 shrink-0"
            disabled={isFetching}
            aria-label={t('memory.refresh')}
            title={t('memory.refresh')}
            onClick={handleRefresh}
          >
            <RefreshCw className={`h-3.5 w-3.5 ${isFetching ? 'animate-spin' : ''}`} aria-hidden="true" />
          </Button>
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
        <p className="text-xs text-muted-foreground">{t('memory.loading')}</p>
      ) : visible.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('memory.empty')}</p>
      ) : (
        <div className="flex flex-col gap-1.5" data-testid="bot-memory-list">
          <p className="text-xs text-muted-foreground">
            {t('memory.count', { total: visible.length, active: activeCount })}
          </p>
          {visible.map((m) => {
            const status = memoryStatus(m, now);
            const isCore = m.kind === 'core';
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
                  <span className={`rounded px-1 py-px ${statusClass(status)}`}>
                    {t(`memory.status.${status}`)}
                  </span>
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
                      {status === 'active' && editingId !== m.id && (
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          className="h-7 w-7 text-muted-foreground"
                          aria-label={t('memory.edit')}
                          onClick={() => startEdit(m)}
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
                {editingId === m.id ? (
                  <div className="flex flex-col gap-1.5">
                    <Textarea
                      value={editContent}
                      onChange={(e) => setEditContent(e.target.value)}
                      className="min-h-16 text-xs"
                      aria-label={t('memory.editContent')}
                    />
                    <Input
                      value={editKind}
                      onChange={(e) => setEditKind(e.target.value)}
                      placeholder={t('memory.kindPlaceholder')}
                      aria-label={t('memory.editKind')}
                      className="h-8 text-xs"
                    />
                    <div className="flex items-center gap-1.5">
                      <Button
                        type="button"
                        size="sm"
                        className="h-7 gap-1 px-2 text-xs"
                        disabled={!editContent.trim() || updateMemory.isPending}
                        onClick={() => void handleSaveEdit(m.id)}
                      >
                        <Check className="h-3.5 w-3.5" aria-hidden="true" />
                        {t('memory.save')}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="h-7 gap-1 px-2 text-xs"
                        onClick={cancelEdit}
                      >
                        <X className="h-3.5 w-3.5" aria-hidden="true" />
                        {t('memory.cancel')}
                      </Button>
                    </div>
                  </div>
                ) : (
                  <p className="whitespace-pre-wrap text-foreground">{m.content}</p>
                )}
                <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-muted-foreground">
                  <span>
                    {t('memory.confidenceLabel')}{' '}
                    {Math.round(m.confidence * 100)}%
                  </span>
                  <span>{t('memory.sourceLabel')}: {m.source_type}</span>
                  {m.source_ref && <span>{m.source_ref}</span>}
                  <span>v{m.version}</span>
                  <span>{new Date(m.updated_at).toLocaleString()}</span>
                  {m.expires_at && (
                    <span>
                      {t('memory.expiresAt')}: {new Date(m.expires_at).toLocaleString()}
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
                  {v.author} · {v.source_type} · {new Date(v.created_at).toLocaleString()}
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
