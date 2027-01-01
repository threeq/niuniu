import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertCircle, Info, Loader2, LogIn, Plus, RefreshCw } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { useBots } from '@/lib/hooks/use-bots';
import {
  useBotNodeTasks,
  useDiscoverControlPlanes,
  useDisconnectNodeJoin,
  useLeaveNodeJoin,
  useNodes,
  useNodeWorkloads,
  useReassignBotNode,
  useRemoveNode,
  useRetryTaskOnNode,
  useStartNodeJoin,
} from '@/lib/hooks/use-nodes';
import { useNodeJoinStatus } from '@/lib/hooks/use-node-join';
import { useAuthStore } from '@/stores/auth-store';
import { useConfigStore } from '@/stores/config-store';
import { useOrgStore } from '@/stores/org-store';
import { cn } from '@/lib/utils';
import {
  buildNodesById,
  ensureLocalNode,
  extractSessionNode,
  isNodeRemoved,
  isOrgNode,
  mergeNodeWorkload,
  sortNodes,
  type NodeInfo,
} from '@/types/node';
import { AddNodeDialog } from './add-node-dialog';
import { JoinAsNodeDialog } from './join-as-node-dialog';
import { NodeCard } from './node-card';
import { NodeDetailSheet } from './node-detail-sheet';
import { NodeJoinCard } from './node-join-card';
import {
  buildOrphanWorkloads,
  enrichNodesWithBots,
  enrichNodesWithTasks,
  isRunningBotStatus,
  isRunningTaskStatus,
  type OrphanBotEntry,
  type OrphanTaskEntry,
} from './node-helpers';
import { NodeOrphanPanel } from './node-orphan-panel';
import { NodeRunningPanel } from './node-running-panel';
import { RemoveNodeDialog } from './remove-node-dialog';

interface NodesPageProps {
  initialNodeId?: string;
}

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

function ownerScopeForNode(node: NodeInfo, userId: number) {
  if (node.ownerType === 'org') {
    const id = node.orgId ?? node.ownerId;
    return id ? { type: 'org' as const, id } : undefined;
  }
  const id = node.ownerId ?? userId;
  return id > 0 ? { type: 'user' as const, id } : undefined;
}

export function NodesPage({ initialNodeId }: NodesPageProps) {
  const { t } = useTranslation('nodes');
  const personalMode = useConfigStore((s) => s.personalMode);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const nodesQuery = useNodes();
  const { data: botsData } = useBots();
  const removeNode = useRemoveNode();
  const reassignBotNode = useReassignBotNode();
  const retryTask = useRetryTaskOnNode();
  const joinStatusQuery = useNodeJoinStatus();
  const startJoin = useStartNodeJoin();
  const disconnectJoin = useDisconnectNodeJoin();
  const leaveJoin = useLeaveNodeJoin();
  const discoverPlanes = useDiscoverControlPlanes();
  const startJoinAsync = startJoin.mutateAsync;
  const disconnectJoinAsync = disconnectJoin.mutateAsync;
  const leaveJoinAsync = leaveJoin.mutateAsync;
  const discoverPlanesAsync = discoverPlanes.mutateAsync;
  const joinStatusRefetch = joinStatusQuery.refetch;

  const [addOpen, setAddOpen] = useState(false);
  const [joinOpen, setJoinOpen] = useState(false);
  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(
    initialNodeId ?? null,
  );
  const [removeTarget, setRemoveTarget] = useState<NodeInfo | null>(null);
  const [removing, setRemoving] = useState(false);
  const [removedSnapshots, setRemovedSnapshots] = useState<NodeInfo[]>([]);
  const [resolvedKeys, setResolvedKeys] = useState<Set<string>>(new Set());
  const [reassigningKey, setReassigningKey] = useState<string | null>(null);
  const [retryingKey, setRetryingKey] = useState<string | null>(null);

  useEffect(() => {
    if (initialNodeId) setSelectedNodeId(initialNodeId);
  }, [initialNodeId]);

  const localName = t('card.local');
  const nodesWithLocal = useMemo(() => {
    const withLocal = ensureLocalNode(nodesQuery.data ?? [], localName);
    const enriched = withLocal.map((node) => {
      if (node.ownerType !== 'org' || node.orgName) return node;
      const orgId = node.orgId ?? node.ownerId;
      const org = myOrgs.find((entry) => entry.id === orgId);
      if (!org) return node;
      return { ...node, orgId: org.id, orgName: org.name, orgSlug: org.slug };
    });
    return sortNodes(enriched);
  }, [nodesQuery.data, localName, myOrgs]);

  const allKnownNodes = useMemo(() => {
    const map = new Map<string, NodeInfo>();
    for (const node of nodesWithLocal) map.set(node.id, node);
    for (const node of removedSnapshots) {
      if (!map.has(node.id)) map.set(node.id, node);
    }
    return Array.from(map.values());
  }, [nodesWithLocal, removedSnapshots]);
  const nodesById = useMemo(() => buildNodesById(allKnownNodes), [allKnownNodes]);

  const activeNodesRaw = useMemo(
    () => nodesWithLocal.filter((node) => !isNodeRemoved(node)),
    [nodesWithLocal],
  );
  const removedNodes = useMemo(
    () => nodesWithLocal.filter((node) => isNodeRemoved(node)),
    [nodesWithLocal],
  );
  const nodeWorkloads = useNodeWorkloads(activeNodesRaw, currentUserId);
  const allBotIds = useMemo(() => (botsData ?? []).map((bot) => bot.id), [botsData]);
  const botSessions = useBotNodeTasks(allBotIds);
  const activeNodes = useMemo(() => {
    const withWorkload = activeNodesRaw.map((node) =>
      mergeNodeWorkload(node, nodeWorkloads.get(node.id)),
    );
    const withBots = enrichNodesWithBots(withWorkload, botsData, nodesById);
    return enrichNodesWithTasks(withBots, botSessions, botsData, nodesById);
  }, [activeNodesRaw, nodeWorkloads, botsData, nodesById, botSessions]);

  const hasOrgNodes = activeNodes.some(isOrgNode);
  const teamMode = !personalMode || hasOrgNodes || myOrgs.length > 0;
  const orgNodeCount = activeNodes.filter(isOrgNode).length;

  const selectedNode = useMemo(
    () => activeNodes.find((node) => node.id === selectedNodeId) ?? null,
    [activeNodes, selectedNodeId],
  );

  const orphan = useMemo(() => {
    const base = buildOrphanWorkloads({
      removedNodes,
      snapshots: removedSnapshots,
      bots: botsData,
      nodesById,
      resolvedKeys,
      unknownNodeName: t('orphan.unknownNode'),
    });
    const botNames = new Map((botsData ?? []).map((bot) => [bot.id, bot.name]));
    const tasks = [...base.tasks];
    for (const session of botSessions) {
      if (session.kind === 'main' || session.status === 'archived') continue;
      const ref = extractSessionNode(session, nodesById);
      if (!ref?.removed) continue;
      if (tasks.some((entry) => entry.taskId === session.session_id)) continue;
      const key = `bot:${session.bot_id ?? 0}:task:${session.session_id}`;
      if (resolvedKeys.has(key)) continue;
      tasks.push({
        key,
        taskId: session.session_id,
        botId: session.bot_id ?? null,
        botName: session.bot_id != null ? (botNames.get(session.bot_id) ?? null) : null,
        title: session.title,
        nodeId: ref.id,
        nodeName: ref.name || t('orphan.unknownNode'),
      });
    }
    return { bots: base.bots, tasks };
  }, [
    removedNodes,
    removedSnapshots,
    botsData,
    nodesById,
    resolvedKeys,
    t,
    botSessions,
  ]);

  const summary = useMemo(() => {
    const online = activeNodes.filter((node) => node.online).length;
    const offline = activeNodes.length - online;
    const remoteNodes = activeNodes.filter((node) => !node.local);
    const remoteBots = remoteNodes.reduce((sum, node) => sum + node.bots.length, 0);
    let runningBots = 0;
    let runningTasks = 0;
    for (const node of activeNodes) {
      if (!node.online) continue;
      runningBots += node.bots.filter((bot) => isRunningBotStatus(bot.status)).length;
      runningTasks += node.tasks.filter((task) => isRunningTaskStatus(task.status)).length;
    }
    return { online, offline, remoteBots, runningBots, runningTasks };
  }, [activeNodes]);

  const handleRemove = async (node: NodeInfo) => {
    setRemoving(true);
    try {
      await removeNode.mutateAsync({
        nodeId: node.id,
        owner: ownerScopeForNode(node, currentUserId),
      });
      const snapshot = activeNodes.find((entry) => entry.id === node.id) ?? node;
      setRemovedSnapshots((prev) => [
        ...prev.filter((entry) => entry.id !== snapshot.id),
        { ...snapshot, status: 'removed', online: false, removed: true },
      ]);
      setResolvedKeys(new Set());
      toast.success(t('remove.success', { name: node.name }));
      setRemoveTarget(null);
      setSelectedNodeId(null);
    } catch (err) {
      toast.error(t('remove.failed', { detail: errorText(err) }));
    } finally {
      setRemoving(false);
    }
  };

  const handleReassign = async (entry: OrphanBotEntry, nodeId: string): Promise<boolean> => {
    if (entry.botId === undefined) return false;
    setReassigningKey(entry.key);
    try {
      await reassignBotNode.mutateAsync({ botId: entry.botId, nodeId });
      const target = allKnownNodes.find((node) => node.id === nodeId);
      setResolvedKeys((prev) => new Set(prev).add(entry.key));
      toast.success(
        t('orphan.reassignSuccess', {
          name: entry.name,
          node: target?.name ?? nodeId,
        }),
      );
      return true;
    } catch (err) {
      toast.error(t('orphan.reassignFailed', { detail: errorText(err) }));
      return false;
    } finally {
      setReassigningKey(null);
    }
  };

  const handleRetryTask = async (entry: OrphanTaskEntry): Promise<boolean> => {
    if (entry.taskId === undefined) return false;
    setRetryingKey(entry.key);
    try {
      await retryTask.mutateAsync({
        task: { id: entry.taskId, bot_id: entry.botId ?? null },
      });
      setResolvedKeys((prev) => new Set(prev).add(entry.key));
      toast.success(t('orphan.retrySuccess', { name: entry.title }));
      return true;
    } catch (err) {
      toast.error(t('orphan.retryFailed', { detail: errorText(err) }));
      return false;
    } finally {
      setRetryingKey(null);
    }
  };

  const isLoading = nodesQuery.isLoading && !nodesQuery.data;
  const loadError = nodesQuery.isError && !nodesQuery.data;
  const showEmptyHint = activeNodes.every((node) => node.local);

  const handleJoinStart = (input: { server_url?: string; name?: string }) =>
    startJoinAsync(input);

  const handleJoinDisconnect = async () => {
    try {
      await disconnectJoinAsync();
      toast.success(t('join.disconnectSuccess'));
      void joinStatusRefetch();
    } catch (err) {
      toast.error(t('join.disconnectFailed', { detail: errorText(err) }));
    }
  };

  const handleJoinLeave = async () => {
    try {
      await leaveJoinAsync();
      toast.success(t('join.leaveSuccess'));
      void joinStatusRefetch();
    } catch (err) {
      toast.error(t('join.leaveFailed', { detail: errorText(err) }));
    }
  };

  const handleJoinReconnect = async () => {
    const serverUrl = joinStatusQuery.data?.serverUrl;
    if (!serverUrl) {
      setJoinOpen(true);
      return;
    }
    try {
      await startJoinAsync({ server_url: serverUrl });
      toast.success(t('join.reconnectSuccess'));
    } catch (err) {
      toast.error(t('join.reconnectFailed', { detail: errorText(err) }));
    }
  };

  const handleJoinDiscover = async () => {
    try {
      return await discoverPlanesAsync();
    } catch (err) {
      return { controlPlanes: [], error: errorText(err) };
    }
  };

  const handleJoinCancel = async () => {
    await disconnectJoinAsync();
    void joinStatusRefetch();
  };

  return (
    <div className="h-full overflow-y-auto bg-warm-canvas">
      <div className="mx-auto flex w-full max-w-4xl flex-col gap-4 p-6">
        <header className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="text-xl font-semibold text-warm-text">{t('page.title')}</h1>
              <span
                data-testid="nodes-mode-pill"
                className={cn(
                  'inline-flex items-center rounded-full border px-2 py-px text-[10px] font-medium',
                  teamMode
                    ? 'border-info/30 bg-info/10 text-info'
                    : 'border-warm-border bg-warm-muted text-warm-text-muted',
                )}
              >
                {teamMode ? t('page.modeTeam') : t('page.modePersonal')}
              </span>
            </div>
            <p
              className="mt-1 max-w-2xl text-sm text-muted-foreground"
              data-testid="nodes-description"
            >
              {teamMode ? t('page.descriptionTeam') : t('page.descriptionPersonal')}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="outline"
              onClick={() => setJoinOpen(true)}
              data-testid="join-as-node-button"
            >
              <LogIn className="h-4 w-4" aria-hidden="true" />
              {t('join.button')}
            </Button>
            <Button
              type="button"
              onClick={() => setAddOpen(true)}
              data-testid="add-node-button"
            >
              <Plus className="h-4 w-4" aria-hidden="true" />
              {t('page.addNode')}
            </Button>
          </div>
        </header>

        <div
          className="flex flex-wrap items-center gap-x-4 gap-y-1.5 rounded-lg border border-warm-border bg-warm-surface px-3 py-2 text-xs text-muted-foreground"
          data-testid="nodes-summary"
        >
          <span data-testid="nodes-summary-online" className="inline-flex items-center gap-1.5">
            <span className="h-1.5 w-1.5 rounded-full bg-success" aria-hidden="true" />
            {t('summary.online', { count: summary.online })}
          </span>
          {summary.offline > 0 && (
            <span data-testid="nodes-summary-offline" className="inline-flex items-center gap-1.5">
              <span className="h-1.5 w-1.5 rounded-full bg-warning" aria-hidden="true" />
              {t('summary.offline', { count: summary.offline })}
            </span>
          )}
          <span data-testid="nodes-summary-total">
            {t('summary.total', { count: activeNodes.length })}
          </span>
          <span data-testid="nodes-summary-remote">
            {t(hasOrgNodes ? 'summary.remoteBotsOrg' : 'summary.remoteBots', {
              count: summary.remoteBots,
            })}
          </span>
          <span data-testid="nodes-summary-running" className="inline-flex items-center gap-1.5">
            <span className="h-1.5 w-1.5 rounded-full bg-brand" aria-hidden="true" />
            {t('summary.running', {
              count: summary.runningBots,
              tasks: summary.runningTasks,
            })}
          </span>
          {teamMode && (
            <span
              data-testid="nodes-summary-team"
              className="inline-flex items-center gap-1.5 text-info"
            >
              {t('summary.teamShared')}
              {orgNodeCount > 0 ? ` · ${t('summary.orgPool', { count: orgNodeCount })}` : ''}
            </span>
          )}
        </div>

        <NodeJoinCard
          status={joinStatusQuery.data}
          loading={joinStatusQuery.isLoading}
          queryError={joinStatusQuery.isError ? joinStatusQuery.error : null}
          onJoin={() => setJoinOpen(true)}
          onDisconnect={() => void handleJoinDisconnect()}
          onLeave={() => void handleJoinLeave()}
          onReconnect={() => void handleJoinReconnect()}
          onRetryStatus={() => void joinStatusRefetch()}
        />

        {isLoading && (
          <div className="flex items-center justify-center gap-2 py-10 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
            {t('page.loading')}
          </div>
        )}

        {loadError && (
          <div
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/30 bg-destructive/10 p-3 text-xs text-destructive-text"
            role="alert"
            data-testid="nodes-load-error"
          >
            <span className="inline-flex items-center gap-1.5">
              <AlertCircle className="h-3.5 w-3.5" aria-hidden="true" />
              {t('page.loadFailed')}
              {': '}
              {errorText(nodesQuery.error)}
            </span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-7 gap-1 px-2 text-xs"
              onClick={() => void nodesQuery.refetch()}
            >
              <RefreshCw className="h-3 w-3" aria-hidden="true" />
              {t('page.retry')}
            </Button>
          </div>
        )}

        {!isLoading && !loadError && (
          <div className="flex flex-col gap-2" data-testid="node-list">
            {activeNodes.map((node) => (
              <NodeCard key={node.id} node={node} onOpen={setSelectedNodeId} />
            ))}
            {showEmptyHint && (
              <div
                className="rounded-lg border border-dashed border-warm-border p-4 text-center"
                data-testid="nodes-empty-hint"
              >
                <p className="text-xs font-medium text-foreground">{t('page.empty')}</p>
                <p className="mt-1 text-[11px] text-muted-foreground">{t('page.emptyHint')}</p>
              </div>
            )}
          </div>
        )}

        <NodeOrphanPanel
          bots={orphan.bots}
          tasks={orphan.tasks}
          nodes={activeNodes}
          reassigningKey={reassigningKey}
          retryingKey={retryingKey}
          onReassign={handleReassign}
          onRetry={handleRetryTask}
        />

        <NodeRunningPanel nodes={activeNodes} onOpenNode={setSelectedNodeId} />

        <div
          className="flex items-start gap-2 rounded-lg border border-warm-border bg-warm-surface p-3 text-xs text-muted-foreground"
          data-testid="nodes-tip"
        >
          <Info className="mt-0.5 h-3.5 w-3.5 shrink-0 text-info" aria-hidden="true" />
          <span>{teamMode ? t('tip.team') : t('tip.personal')}</span>
        </div>
      </div>

      <AddNodeDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        onAdded={() => {
          setResolvedKeys(new Set());
          void nodesQuery.refetch();
        }}
      />

      <JoinAsNodeDialog
        open={joinOpen}
        onOpenChange={setJoinOpen}
        status={joinStatusQuery.data}
        onStart={handleJoinStart}
        onCancel={handleJoinCancel}
        onDiscover={handleJoinDiscover}
        onRetryStatus={() => void joinStatusRefetch()}
      />

      <NodeDetailSheet
        node={selectedNode}
        open={!!selectedNode}
        onOpenChange={(open) => {
          if (!open) setSelectedNodeId(null);
        }}
        onRemove={(node) => {
          setSelectedNodeId(null);
          setRemoveTarget(node);
        }}
      />

      <RemoveNodeDialog
        node={removeTarget}
        open={!!removeTarget}
        removing={removing}
        onOpenChange={(open) => {
          if (!open) setRemoveTarget(null);
        }}
        onConfirm={(node) => void handleRemove(node)}
      />
    </div>
  );
}
