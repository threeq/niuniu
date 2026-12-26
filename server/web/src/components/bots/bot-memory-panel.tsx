import { useDeferredValue, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Brain, History, RefreshCw, RotateCcw, Search } from 'lucide-react';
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  useBotMemoryLayers,
  useBotMemoryVersions,
  useBotProjects,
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
  BotMemoryLayerKey,
  BotMemoryScope,
  BotMemoryUpkeepResult,
  BotMemoryVersion,
} from '@/types/bot';
import { BotMemoryItem, LayerBoundaryCard } from './memory/memory-shared';
import { botMemoryStatus, formatDate } from './memory/memory-utils';
import { BotMemoryProjectSection } from './memory/bot-memory-project-section';
import { BotMemoryRunSection } from './memory/bot-memory-run-section';
import { BotMemorySessionSection } from './memory/bot-memory-session-section';
import { BotMemoryNativeSection } from './memory/bot-memory-native-section';
import { BotMemoryOtherSection } from './memory/bot-memory-other-section';

const MEMORY_SCOPES: BotMemoryScope[] = ['bot', 'project', 'user', 'run'];

const LAYER_TABS: BotMemoryLayerKey[] = [
  'bot',
  'project',
  'run',
  'session',
  'agent_native',
  'other_engine',
];

type ScopeFilter = 'all' | 'bot' | 'user';

function parseOptionalId(raw: string): number | undefined {
  const n = Number.parseInt(raw, 10);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

export function BotMemoryPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const { data: projects } = useBotProjects(botId);
  const { data: versions, refetch: refetchVersions } = useBotMemoryVersions(botId);

  const [search, setSearch] = useState('');
  const deferredSearch = useDeferredValue(search);
  const [tab, setTab] = useState<BotMemoryLayerKey>('bot');
  const [scopeFilter, setScopeFilter] = useState<ScopeFilter>('all');

  const {
    data: snapshot,
    isLoading,
    isFetching,
    refetch,
    dataUpdatedAt,
  } = useBotMemoryLayers(botId, deferredSearch);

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
  const [lastUpkeep, setLastUpkeep] = useState<BotMemoryUpkeepResult | null>(null);
  const [diffById, setDiffById] = useState<Record<number, string>>({});
  const [now] = useState(() => Date.now());

  const layersByKey = useMemo(() => {
    const map = new Map<BotMemoryLayerKey, NonNullable<typeof snapshot>['layers'][number]>();
    (snapshot?.layers ?? []).forEach((l) => map.set(l.key, l));
    return map;
  }, [snapshot]);

  const botLayerMemories = useMemo(() => {
    const rows = snapshot?.bot_memories ?? [];
    return rows.filter((m) => {
      if (m.scope !== 'bot' && m.scope !== 'user') return false;
      if (scopeFilter !== 'all' && m.scope !== scopeFilter) return false;
      return true;
    });
  }, [snapshot, scopeFilter]);

  const activeBotCount = botLayerMemories.filter(
    (m) => botMemoryStatus(m, now) === 'active',
  ).length;

  const runOptions = snapshot?.runs ?? [];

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

  const handleUpdate = async (memoryId: number, input: Parameters<typeof updateMemory.mutateAsync>[0]['input']) => {
    try {
      await updateMemory.mutateAsync({ memoryId, input });
      toast.success(t('memory.saved'));
    } catch (err) {
      toast.error(`${t('memory.saveFailed')}: ${err instanceof Error ? err.message : String(err)}`);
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
      void refetchVersions();
    } catch (err) {
      toast.error(`${t('memory.undoFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const versionList = versions ?? [];

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-panel">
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
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-8 gap-1 px-2 text-xs"
          disabled={isFetching}
          onClick={() => void refetch()}
        >
          <RefreshCw
            className={`h-3 w-3 ${isFetching ? 'animate-spin' : ''}`}
            aria-hidden="true"
          />
          {t('memory.refresh')}
        </Button>
      </div>
      <p className="text-[11px] text-muted-foreground">
        {dataUpdatedAt > 0
          ? t('memory.updatedAtLabel', { time: formatDate(new Date(dataUpdatedAt).toISOString()) })
          : t('memory.description')}
      </p>

      {isLoading || !snapshot ? (
        <p className="text-xs text-muted-foreground">{t('memory.loading')}</p>
      ) : (
        <Tabs value={tab} onValueChange={(v) => setTab(v as BotMemoryLayerKey)}>
          <TabsList className="flex w-full flex-wrap justify-start gap-0.5">
            {LAYER_TABS.map((key) => {
              const layer = layersByKey.get(key);
              return (
                <TabsTrigger
                  key={key}
                  value={key}
                  className="px-2 py-1 text-xs"
                  data-testid={`memory-tab-${key}`}
                >
                  <span>{t(`memory.layer.${key}`)}</span>
                  <span className="ml-1 rounded bg-muted px-1 py-px text-[10px] font-normal text-muted-foreground">
                    {layer?.count ?? 0}
                  </span>
                </TabsTrigger>
              );
            })}
          </TabsList>

          <TabsContent value="bot" className="flex flex-col gap-3">
            <LayerBoundaryCard layer={layersByKey.get('bot')} />
            <div className="flex flex-col gap-2 rounded-md border border-warm-border p-2">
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
                    {runOptions.map((run) => (
                      <SelectItem key={run.run_id} value={String(run.run_id)} className="text-xs">
                        #{run.run_id} · {run.input_summary || run.trigger_type}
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

            <div className="flex items-center justify-end">
              <Select value={scopeFilter} onValueChange={(v) => setScopeFilter(v as ScopeFilter)}>
                <SelectTrigger
                  className="h-7 w-28 text-xs"
                  aria-label={t('memory.filterScopeLabel')}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all" className="text-xs">
                    {t('memory.allScopes')}
                  </SelectItem>
                  <SelectItem value="bot" className="text-xs">
                    {t('memory.scope.bot')}
                  </SelectItem>
                  <SelectItem value="user" className="text-xs">
                    {t('memory.scope.user')}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>

            {botLayerMemories.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('memory.empty')}</p>
            ) : (
              <div className="flex flex-col gap-1.5" data-testid="bot-memory-list">
                <p className="text-xs text-muted-foreground">
                  {t('memory.count', { total: botLayerMemories.length, active: activeBotCount })}
                </p>
                {botLayerMemories.map((m: BotMemory) => (
                  <BotMemoryItem
                    key={m.id}
                    memory={m}
                    now={now}
                    onUpdate={handleUpdate}
                    onDelete={handleDelete}
                    onRestore={handleRestore}
                    showScope
                  />
                ))}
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
                        <span className="font-mono tabular-nums text-muted-foreground">
                          v{v.version}
                        </span>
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
                        {v.author} · {v.source_type} · {formatDate(v.created_at)}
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
          </TabsContent>

          <TabsContent value="project">
            <BotMemoryProjectSection
              botId={botId}
              snapshot={snapshot}
              layer={layersByKey.get('project')}
              now={now}
            />
          </TabsContent>

          <TabsContent value="run">
            <BotMemoryRunSection
              botId={botId}
              snapshot={snapshot}
              layer={layersByKey.get('run')}
              now={now}
            />
          </TabsContent>

          <TabsContent value="session">
            <BotMemorySessionSection
              botId={botId}
              snapshot={snapshot}
              layer={layersByKey.get('session')}
            />
          </TabsContent>

          <TabsContent value="agent_native">
            <BotMemoryNativeSection
              botId={botId}
              snapshot={snapshot}
              layer={layersByKey.get('agent_native')}
            />
          </TabsContent>

          <TabsContent value="other_engine">
            <BotMemoryOtherSection
              snapshot={snapshot}
              layer={layersByKey.get('other_engine')}
            />
          </TabsContent>
        </Tabs>
      )}
    </div>
  );
}
