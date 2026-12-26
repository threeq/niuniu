import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  Brain,
  Cpu,
  FileText,
  Folder,
  History,
  Lock,
  RefreshCw,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { useBotMemoryOverview } from '@/lib/hooks/use-bots';
import type { BotMemoryLayerKey } from '@/types/bot';
import { BotMemoryBotLayer } from './memory/memory-bot-layer';
import { BotMemoryProjectLayer } from './memory/memory-project-layer';
import { BotMemoryRunLayer } from './memory/memory-run-layer';
import { BotMemorySessionLayer } from './memory/memory-session-layer';
import { BotMemoryAgentLayer } from './memory/memory-agent-layer';
import { BotMemoryOtherLayer } from './memory/memory-other-layer';
import {
  LayerCounts,
  LayerError,
  LayerLoading,
  MemoryLayerSection,
} from './memory/memory-shared';

const LAYER_ORDER: BotMemoryLayerKey[] = [
  'bot',
  'project',
  'run',
  'session',
  'agent_native',
  'other',
];

const LAYER_META: Record<
  BotMemoryLayerKey,
  {
    titleKey: string;
    descKey: string;
    metaKey: string;
    icon: ReactNode;
  }
> = {
  bot: {
    titleKey: 'memoryCenter.layerBot',
    descKey: 'memoryCenter.layerBotDesc',
    metaKey: 'memoryCenter.layerBotMeta',
    icon: <Brain className="h-4 w-4" />,
  },
  project: {
    titleKey: 'memoryCenter.layerProject',
    descKey: 'memoryCenter.layerProjectDesc',
    metaKey: 'memoryCenter.layerProjectMeta',
    icon: <Folder className="h-4 w-4" />,
  },
  run: {
    titleKey: 'memoryCenter.layerRun',
    descKey: 'memoryCenter.layerRunDesc',
    metaKey: 'memoryCenter.layerRunMeta',
    icon: <Activity className="h-4 w-4" />,
  },
  session: {
    titleKey: 'memoryCenter.layerSession',
    descKey: 'memoryCenter.layerSessionDesc',
    metaKey: 'memoryCenter.layerSessionMeta',
    icon: <History className="h-4 w-4" />,
  },
  agent_native: {
    titleKey: 'memoryCenter.layerAgentNative',
    descKey: 'memoryCenter.layerAgentNativeDesc',
    metaKey: 'memoryCenter.layerAgentNativeMeta',
    icon: <Cpu className="h-4 w-4" />,
  },
  other: {
    titleKey: 'memoryCenter.layerOther',
    descKey: 'memoryCenter.layerOtherDesc',
    metaKey: 'memoryCenter.layerOtherMeta',
    icon: <FileText className="h-4 w-4" />,
  },
};

function defaultExpanded(): Record<BotMemoryLayerKey, boolean> {
  return {
    bot: true,
    project: true,
    run: true,
    session: true,
    agent_native: true,
    other: true,
  };
}

export function BotMemoryPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const qc = useQueryClient();
  const [selectedWorkspaceId, setSelectedWorkspaceId] = useState<number | undefined>(undefined);
  const [expanded, setExpanded] = useState<Record<BotMemoryLayerKey, boolean>>(defaultExpanded);

  const overviewParams = useMemo(
    () => (selectedWorkspaceId !== undefined ? { workspace_id: selectedWorkspaceId } : undefined),
    [selectedWorkspaceId],
  );
  const { data: overview, isLoading, isError, refetch, isFetching } = useBotMemoryOverview(
    botId,
    overviewParams,
  );

  const layerByKey = useMemo(() => {
    const map: Partial<Record<BotMemoryLayerKey, NonNullable<typeof overview>['layers'][number]>> = {};
    for (const layer of overview?.layers ?? []) {
      map[layer.key] = layer;
    }
    return map;
  }, [overview]);

  const toggleLayer = (key: BotMemoryLayerKey) => {
    setExpanded((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  const expandLayer = (key: BotMemoryLayerKey) => {
    setExpanded((prev) => (prev[key] ? prev : { ...prev, [key]: true }));
  };

  const handleRefresh = () => {
    void refetch();
    qc.invalidateQueries({ queryKey: ['bot-memory-overview', String(botId)] });
    qc.invalidateQueries({ queryKey: ['bot-memory-session', String(botId)] });
    qc.invalidateQueries({ queryKey: ['bot-memory-agent', String(botId)] });
    qc.invalidateQueries({ queryKey: ['bot-memory-local', String(botId)] });
    qc.invalidateQueries({ queryKey: ['bot-memory-project', String(botId)] });
    qc.invalidateQueries({ queryKey: ['bot-memories', String(botId)] });
  };

  const handleOpenWorkspaceSession = (workspaceId: number) => {
    setSelectedWorkspaceId(workspaceId);
    expandLayer('session');
  };

  if (isLoading && !overview) {
    return (
      <div className="flex flex-col gap-3" data-testid="bot-memory-panel">
        <LayerLoading label={t('memoryCenter.loading')} />
      </div>
    );
  }
  if (isError || !overview) {
    return (
      <div className="flex flex-col gap-3" data-testid="bot-memory-panel">
        <LayerError
          message={t('memoryCenter.error')}
          onRetry={() => void refetch()}
          retryLabel={t('memoryCenter.retry')}
        />
      </div>
    );
  }

  const injectedIds = overview.context.injected_memory_ids ?? [];
  const workspaces = overview.workspaces ?? [];
  const selectedWorkspaceValue =
    selectedWorkspaceId !== undefined
      ? String(selectedWorkspaceId)
      : overview.context.workspace_id !== null
        ? String(overview.context.workspace_id)
        : '';

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-panel">
      <div className="flex flex-col gap-2 rounded-lg border border-warm-border bg-warm-muted/40 p-3">
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-foreground">{t('memoryCenter.overview')}</h3>
            <p className="mt-0.5 text-xs text-muted-foreground">{t('memoryCenter.description')}</p>
          </div>
          <Button
            type="button"
            size="icon"
            variant="ghost"
            className="h-7 w-7 shrink-0 text-muted-foreground"
            aria-label={t('memoryCenter.refresh')}
            title={t('memoryCenter.refresh')}
            onClick={handleRefresh}
          >
            <RefreshCw className={isFetching ? 'h-3.5 w-3.5 animate-spin' : 'h-3.5 w-3.5'} aria-hidden="true" />
          </Button>
        </div>

        <div className="flex flex-wrap items-center gap-2 text-xs">
          {workspaces.length > 0 || selectedWorkspaceValue ? (
            <>
              <span className="text-muted-foreground">{t('memoryCenter.workspace')}</span>
              <Select
                value={selectedWorkspaceValue}
                onValueChange={(v) => setSelectedWorkspaceId(Number.parseInt(v, 10))}
              >
                <SelectTrigger
                  className="h-8 min-w-0 flex-1 text-xs"
                  aria-label={t('memoryCenter.workspace')}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {workspaces.length === 0 && selectedWorkspaceValue ? (
                    <SelectItem value={selectedWorkspaceValue} className="text-xs">
                      {overview.context.workspace_name}
                    </SelectItem>
                  ) : (
                    workspaces.map((ws) => (
                      <SelectItem key={ws.id} value={String(ws.id)} className="text-xs">
                        {ws.is_main
                          ? t('memoryCenter.workspaceMain', { name: ws.name })
                          : ws.task_title
                            ? `${ws.name} · ${ws.task_title}`
                            : ws.name}
                      </SelectItem>
                    ))
                  )}
                </SelectContent>
              </Select>
            </>
          ) : (
            <span className="text-muted-foreground">{t('memoryCenter.reasonNoWorkspace')}</span>
          )}
        </div>

        <div
          className="flex items-center justify-between gap-2 rounded-md bg-brand-soft px-2.5 py-2 text-xs"
          data-testid="bot-memory-injected-summary"
        >
          <div className="min-w-0">
            <p className="font-medium text-brand">
              {t('memoryCenter.injected', { count: overview.context.injected_memory_count })}
            </p>
            <p className="text-[11px] text-muted-foreground">{t('memoryCenter.injectedHint')}</p>
          </div>
          <span className="shrink-0 rounded bg-brand/10 px-1.5 py-px font-mono text-[11px] tabular-nums text-brand">
            {overview.context.injected_memory_count}
          </span>
        </div>

        <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-3" data-testid="bot-memory-overview-grid">
          {LAYER_ORDER.map((key) => {
            const info = layerByKey[key];
            const meta = LAYER_META[key];
            if (!info) return null;
            return (
              <button
                key={key}
                type="button"
                data-testid={`memory-overview-layer-${key}`}
                onClick={() => toggleLayer(key)}
                className="flex flex-col gap-1 rounded-md border border-warm-border bg-warm-surface p-2 text-left text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <span className="flex items-center gap-1.5">
                  <span className="text-brand" aria-hidden="true">
                    {meta.icon}
                  </span>
                  <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                    {t(meta.titleKey)}
                  </span>
                  {info.read_only && (
                    <Lock className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
                  )}
                </span>
                {info.available ? (
                  <LayerCounts counts={info.counts} />
                ) : (
                  <span className="text-[11px] text-muted-foreground">
                    {t('memoryCenter.reasonUnavailable')}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </div>

      {LAYER_ORDER.map((key) => {
        const info = layerByKey[key];
        const meta = LAYER_META[key];
        if (!info) return null;
        return (
          <MemoryLayerSection
            key={key}
            layerKey={key}
            title={t(meta.titleKey)}
            description={t(meta.descKey)}
            meta={t(meta.metaKey)}
            icon={meta.icon}
            counts={info.counts}
            readOnly={info.read_only}
            controllable={info.controllable}
            available={info.available}
            reason={info.reason}
            storagePaths={info.storage_paths}
            expanded={expanded[key]}
            onToggle={() => toggleLayer(key)}
          >
            {key === 'bot' && <BotMemoryBotLayer botId={botId} injectedIds={injectedIds} />}
            {key === 'project' && (
              <BotMemoryProjectLayer
                botId={botId}
                projects={overview.projects ?? []}
                workspaceId={selectedWorkspaceId}
                injectedIds={injectedIds}
              />
            )}
            {key === 'run' && (
              <BotMemoryRunLayer
                botId={botId}
                runs={overview.runs ?? []}
                injectedIds={injectedIds}
                onOpenWorkspaceSession={handleOpenWorkspaceSession}
              />
            )}
            {key === 'session' && (
              <BotMemorySessionLayer botId={botId} workspaceId={selectedWorkspaceId} />
            )}
            {key === 'agent_native' && (
              <BotMemoryAgentLayer botId={botId} workspaceId={selectedWorkspaceId} />
            )}
            {key === 'other' && (
              <BotMemoryOtherLayer botId={botId} workspaceId={selectedWorkspaceId} />
            )}
          </MemoryLayerSection>
        );
      })}
    </div>
  );
}
