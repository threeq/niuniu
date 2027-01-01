import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { Link, useNavigate, useRouterState } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import {
  Archive,
  Bot as BotIcon,
  Check,
  ChevronDown,
  ChevronRight,
  Circle,
  CircleDashed,
  CircleSlash,
  Clock,
  Filter,
  House,
  Loader2,
  MessagesSquare,
  MinusCircle,
  MoreHorizontal,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Terminal,
  Trash2,
  Users,
  X,
  XCircle,
} from 'lucide-react';
import { toast } from 'sonner';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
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
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  useBotGroupMembership,
  useBotGroups,
  useBotTasks,
  useBots,
  useDeleteBotGroup,
} from '@/lib/hooks/use-bots';
import { groupByOwner } from '@/lib/owner-group';
import { OwnerGroupSection } from '@/components/shared/owner-group-section';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import {
  BOT_TASK_STATUS_FILTERS,
  BOT_TASK_TYPE_FILTERS,
  botOwnerRef,
  deriveBotMainActivity,
  filterBotTasks,
  formatBotTaskTimeAgo,
  type BotTaskStatusFilter,
  type BotTaskTypeFilter,
} from '@/lib/bot-utils';
import { NodeTag } from '@/components/nodes/node-tag';
import { useNodes } from '@/lib/hooks/use-nodes';
import {
  buildNodesById,
  ensureLocalNode,
  extractBotNode,
  extractSessionNode,
  isNodeRemoved,
  nodeRefFromNodeInfo,
  sortNodes,
  type NodeInfo,
  type NodeRef,
} from '@/types/node';
import { BotAvatar } from './bot-badge';
import { BotFormDialog } from './bot-form-dialog';
import { BotGroupDialog } from './bot-group-dialog';
import { BotGroupsDialog } from './bot-groups-dialog';
import { CreateBotTaskDialog } from './create-bot-task-dialog';
import type { Bot, BotGroup } from '@/types/bot';
import type { Session, SessionKind } from '@/types/api';

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

interface BotTaskFilterState {
  typeFilter: BotTaskTypeFilter;
  statusFilters: BotTaskStatusFilter[];
  searchQuery: string;
}

const BOT_SIDEBAR_TASK_LIMIT = 5;

function botTaskFilterStorageKey(botId: number): string {
  return `niuniu.botSidebarTaskFilters.v1:${botId}`;
}

function loadBotTaskFilters(botId: number): BotTaskFilterState {
  const fallback: BotTaskFilterState = {
    typeFilter: 'all',
    statusFilters: [],
    searchQuery: '',
  };
  if (typeof window === 'undefined') return fallback;
  try {
    const raw = window.localStorage.getItem(botTaskFilterStorageKey(botId));
    if (!raw) return fallback;
    const parsed = JSON.parse(raw) as Partial<BotTaskFilterState> | null;
    if (!parsed || typeof parsed !== 'object') return fallback;
    const typeFilter = (BOT_TASK_TYPE_FILTERS as readonly string[]).includes(parsed.typeFilter ?? '')
      ? (parsed.typeFilter as BotTaskTypeFilter)
      : 'all';
    // Backward-compatible with the old single-string statusFilter shape.
    // The legacy includeArchived flag is ignored: archived visibility is derived
    // from the archived status filter or an active search keyword.
    const legacy = (parsed as { statusFilter?: unknown }).statusFilter;
    const rawList = Array.isArray(parsed.statusFilters)
      ? parsed.statusFilters
      : typeof legacy === 'string' && legacy !== 'all'
        ? [legacy]
        : [];
    const statusFilters = Array.from(
      new Set(
        rawList.filter(
          (s): s is BotTaskStatusFilter =>
            typeof s === 'string' &&
            (BOT_TASK_STATUS_FILTERS as readonly string[]).includes(s) &&
            s !== 'all',
        ),
      ),
    );
    const searchQuery = typeof parsed.searchQuery === 'string' ? parsed.searchQuery : '';
    return { typeFilter, statusFilters, searchQuery };
  } catch {
    return fallback;
  }
}

function saveBotTaskFilters(botId: number, state: BotTaskFilterState): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(botTaskFilterStorageKey(botId), JSON.stringify(state));
  } catch {
    // ignore storage quota / privacy-mode failures
  }
}


function resolveTaskNodeId(
  task: Session,
  nodesById: Map<string, NodeInfo>,
  localNodeId: string,
): string {
  const ref = extractSessionNode(task, nodesById);
  if (!ref || ref.local || ref.id === 'local') return localNodeId;
  return ref.id;
}

interface BotSidebarSectionProps {
  search?: string;
}

export function BotSidebarSection({ search = '' }: BotSidebarSectionProps) {
  const { t } = useTranslation('bots');
  const { t: tNodes } = useTranslation('nodes');
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const { data: bots, isLoading } = useBots();
  const { data: nodesData } = useNodes();
  const groupsQuery = useBotGroups();
  const allGroupsData = groupsQuery.data;
  const allGroups = useMemo(() => allGroupsData ?? [], [allGroupsData]);
  const membership = useBotGroupMembership(allGroupsData);
  const deleteGroup = useDeleteBotGroup();
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const [sectionCollapsed, setSectionCollapsed] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [editBot, setEditBot] = useState<Bot | null>(null);
  const [groupsBot, setGroupsBot] = useState<Bot | null>(null);
  const [createGroupOpen, setCreateGroupOpen] = useState(false);
  const [editGroup, setEditGroup] = useState<BotGroup | null>(null);
  const [deleteGroupTarget, setDeleteGroupTarget] = useState<BotGroup | null>(null);
  const [selectedGroupIds, setSelectedGroupIds] = useState<number[]>([]);
  const [createTaskState, setCreateTaskState] = useState<{ bot: Bot; type: SessionKind } | null>(null);
  const [selectedNodeId, setSelectedNodeId] = useState<string>('all');
  const [reportedVisibleState, setReportedVisibleState] = useState<{
    key: string;
    map: Record<number, boolean>;
  }>({ key: '', map: {} });

  const activeBotId = useMemo(() => {
    const m = pathname.match(/^\/bots\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const activeGroupId = useMemo(() => {
    const m = pathname.match(/^\/bot-groups\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const groupsById = useMemo(() => new Map(allGroups.map((g) => [g.id, g])), [allGroups]);
  const botsById = useMemo(() => new Map((bots ?? []).map((b) => [b.id, b])), [bots]);
  const membersForGroup = (groupId: number): Bot[] =>
    (membership.botIdsByGroup.get(groupId) ?? [])
      .map((id) => botsById.get(id))
      .filter((b): b is Bot => !!b);

  const handleDeleteGroup = async () => {
    if (!deleteGroupTarget) return;
    const target = deleteGroupTarget;
    try {
      await deleteGroup.mutateAsync({
        groupId: target.id,
        owner: `${target.owner_type}:${target.owner_id}`,
      });
      toast.success(t('groups.deleteSuccess'));
      setDeleteGroupTarget(null);
      if (activeGroupId === String(target.id)) {
        void navigate({ to: '/sessions' });
      }
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    }
  };

  // Ignore filter selections for groups that no longer exist (e.g. deleted elsewhere).
  const activeGroupIds = useMemo(
    () => selectedGroupIds.filter((id) => groupsById.has(id)),
    [selectedGroupIds, groupsById],
  );

  const toggleGroupFilter = (groupId: number, checked: boolean) => {
    setSelectedGroupIds((prev) => {
      const next = new Set(prev);
      if (checked) next.add(groupId);
      else next.delete(groupId);
      return Array.from(next);
    });
  };

  const list = useMemo(() => bots ?? [], [bots]);
  const query = search.trim().toLowerCase();
  const localNodeName = tNodes('card.local');
  const nodesWithLocal = useMemo(
    () => sortNodes(ensureLocalNode(nodesData ?? [], localNodeName)),
    [nodesData, localNodeName],
  );
  const nodesById = useMemo(() => buildNodesById(nodesWithLocal), [nodesWithLocal]);
  const localNode = useMemo(
    () => nodesWithLocal.find((node) => node.local || node.isDefault) ?? null,
    [nodesWithLocal],
  );
  const activeNodes = useMemo(
    () => nodesWithLocal.filter((node) => !isNodeRemoved(node)),
    [nodesWithLocal],
  );
  const filterNodeOptions = useMemo(() => {
    const map = new Map<string, NodeRef>();
    for (const node of nodesWithLocal) {
      map.set(node.id, nodeRefFromNodeInfo(node));
    }
    for (const bot of list) {
      const ref = extractBotNode(bot, nodesById);
      if (ref && !map.has(ref.id)) map.set(ref.id, ref);
    }
    return Array.from(map.values()).sort((a, b) => {
      if (a.local !== b.local) return a.local ? -1 : 1;
      if (a.online !== b.online) return a.online ? -1 : 1;
      return a.name.localeCompare(b.name);
    });
  }, [nodesWithLocal, list, nodesById]);
  const activeNodeFilter = filterNodeOptions.some((node) => node.id === selectedNodeId)
    ? selectedNodeId
    : 'all';
  const localNodeId = localNode?.id ?? 'local';
  const hasRemoteNode =
    activeNodes.some((node) => !node.local) ||
    list.some((bot) => {
      const ref = extractBotNode(bot, nodesById);
      return !!ref && !ref.local;
    });
  const showNodeFilter = filterNodeOptions.length > 1 || hasRemoteNode;
  const showLocalNodeTags = activeNodes.length > 1 || activeNodes.some((node) => !node.local);
  const handleOpenNode = (nodeId: string) => {
    void navigate({ to: '/nodes', search: { node: nodeId } });
  };

  const visibilityKey = `${query}|${activeNodeFilter}`;
  const reportedVisible =
    reportedVisibleState.key === visibilityKey ? reportedVisibleState.map : {};

  const groupFilteredList =
    activeGroupIds.length === 0
      ? list
      : list.filter((bot) =>
          (membership.groupIdsByBot.get(bot.id) ?? []).some((id) =>
            activeGroupIds.includes(id),
          ),
        );
  const flatFilterMode = query.length > 0 || activeNodeFilter !== 'all';
  const nameMatchesQuery = (bot: Bot) =>
    !query ||
    bot.name.toLowerCase().includes(query) ||
    (bot.description ?? '').toLowerCase().includes(query);
  const homeMatchesNode = (bot: Bot, filterId: string) => {
    if (filterId === 'all') return true;
    const ref = extractBotNode(bot, nodesById);
    if (!ref || ref.local || ref.id === 'local') return filterId === localNodeId;
    return ref.id === filterId;
  };
  const visibleBots = flatFilterMode
    ? groupFilteredList.filter(
        (bot) =>
          (nameMatchesQuery(bot) && homeMatchesNode(bot, activeNodeFilter)) ||
          reportedVisible[bot.id] === true,
      )
    : groupFilteredList;
  const reportBotVisibility = useCallback(
    (botId: number, visible: boolean) => {
      setReportedVisibleState((prev) => {
        const base = prev.key === visibilityKey ? prev.map : {};
        if (prev.key === visibilityKey && base[botId] === visible) return prev;
        return { key: visibilityKey, map: { ...base, [botId]: visible } };
      });
    },
    [visibilityKey],
  );

  // Discussion groups render as sibling conversation rows. Search filters them
  // by name/description; the bot group filter only narrows the Bot list so the
  // group rows stay reachable for navigation and management.
  const visibleGroups = query
    ? allGroups.filter(
        (group) =>
          group.name.toLowerCase().includes(query) ||
          (group.description ?? '').toLowerCase().includes(query),
      )
    : allGroups;

  const ownerGroups = useMemo(() => {
    if (myOrgs.length === 0) return null;
    const groups = groupByOwner(
      visibleBots.map((bot) => ({ bot, owner: botOwnerRef(bot) })),
      currentUserId,
      myOrgs,
    );
    // Single-owner / personal-only result needs no extra group header.
    return groups.length > 1 ? groups : null;
  }, [visibleBots, currentUserId, myOrgs]);

  const activeSessionId = useMemo(() => {
    const m = pathname.match(/^\/sessions\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const renderBotItem = (bot: Bot) => (
    <BotSidebarItem
      key={bot.id}
      bot={bot}
      activeBotId={activeBotId}
      activeSessionId={activeSessionId}
      currentPathname={pathname}
      search={search}
      nodeFilter={activeNodeFilter}
      nodesById={nodesById}
      localNode={localNode}
      showLocalNodeTags={showLocalNodeTags}
      onNodeTagClick={handleOpenNode}
      onVisibilityChange={reportBotVisibility}
      onEdit={() => setEditBot(bot)}
      onNewTask={(type) => setCreateTaskState({ bot, type })}
      onManageGroups={() => setGroupsBot(bot)}
    />
  );

  return (
    <section
      className="px-3 py-2 border-b border-warm-border"
      data-testid="bot-sidebar-section"
      aria-label={t('sidebar.sectionTitle')}
    >
      <div className="group flex items-center justify-between py-1">
        <button
          type="button"
          onClick={() => setSectionCollapsed((v) => !v)}
          aria-expanded={!sectionCollapsed}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
        >
          {sectionCollapsed ? (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          ) : (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          )}
          <BotIcon className="h-3.5 w-3.5 shrink-0 text-brand" aria-hidden="true" />
          <span className="text-xs font-semibold text-foreground">
            {t('sidebar.sectionTitle')}
          </span>
          <span className="text-[11px] font-mono tabular-nums text-muted-foreground">
            {list.length}
          </span>
        </button>
        <div className="flex shrink-0 items-center gap-0.5">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className={cn(
                  'h-6 w-6 shrink-0',
                  activeGroupIds.length > 0 && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand',
                )}
                aria-label={t('groups.filterByGroup')}
                title={t('groups.filterByGroup')}
                data-testid="bot-group-filter-trigger"
              >
                <Filter className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-40 p-1">
              <DropdownMenuLabel className="px-2 py-1 text-[10px] font-medium text-muted-foreground">
                {t('groups.filterByGroup')}
              </DropdownMenuLabel>
              <DropdownMenuItem
                className="py-1 pl-2 pr-2 text-[11px]"
                onSelect={() => setSelectedGroupIds([])}
                data-testid="bot-group-filter-all"
              >
                {t('groups.filterAllGroups')}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              {allGroups.length === 0 ? (
                <DropdownMenuItem disabled className="py-1 pl-2 pr-2 text-[11px]">
                  {t('groups.empty')}
                </DropdownMenuItem>
              ) : (
                allGroups.map((group) => (
                  <DropdownMenuCheckboxItem
                    key={group.id}
                    checked={activeGroupIds.includes(group.id)}
                    onCheckedChange={(checked) => toggleGroupFilter(group.id, checked === true)}
                    onSelect={(e) => e.preventDefault()}
                    className="py-1 pl-6 pr-2 text-[11px]"
                    data-testid={`bot-group-filter-item-${group.id}`}
                  >
                    {group.name}
                  </DropdownMenuCheckboxItem>
                ))
              )}
            </DropdownMenuContent>
          </DropdownMenu>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-6 w-6 shrink-0"
                aria-label={t('sidebar.createMenu')}
                title={t('sidebar.createMenu')}
                data-testid="bot-sidebar-create-menu-trigger"
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-40 p-1">
              <DropdownMenuItem
                className="gap-2 py-1 text-xs"
                onSelect={() => setCreateOpen(true)}
                data-testid="bot-sidebar-new-bot"
              >
                <BotIcon className="h-3 w-3" aria-hidden="true" />
                {t('sidebar.newBot')}
              </DropdownMenuItem>
              <DropdownMenuItem
                className="gap-2 py-1 text-xs"
                onSelect={() => setCreateGroupOpen(true)}
                data-testid="bot-sidebar-new-group"
              >
                <MessagesSquare className="h-3 w-3" aria-hidden="true" />
                {t('groups.newDiscussionGroup')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      {activeGroupIds.length > 0 && (
        <div
          className="mb-1 flex flex-wrap items-center gap-1 px-1"
          data-testid="bot-group-filter-active"
        >
          <span className="text-[11px] text-muted-foreground">
            {t('groups.filterActiveLabel')}
          </span>
          {activeGroupIds.map((id) => {
            const group = groupsById.get(id);
            if (!group) return null;
            return (
              <span
                key={id}
                className="inline-flex items-center gap-0.5 rounded bg-brand-soft px-1 py-px text-[10px] font-medium text-brand"
              >
                {group.name}
              </span>
            );
          })}
          <button
            type="button"
            onClick={() => setSelectedGroupIds([])}
            aria-label={t('groups.clearGroupFilter')}
            title={t('groups.clearGroupFilter')}
            className="rounded p-0.5 text-muted-foreground transition-colors hover:text-foreground"
            data-testid="bot-group-filter-clear"
          >
            <X className="h-3 w-3" aria-hidden="true" />
          </button>
        </div>
      )}

      {showNodeFilter && (
        <div className="mb-1 flex items-center gap-1.5 px-1">
          <label htmlFor="bot-sidebar-node-filter" className="sr-only">
            {tNodes('sidebar.filterLabel')}
          </label>
          <select
            id="bot-sidebar-node-filter"
            data-testid="bot-node-filter"
            aria-label={tNodes('sidebar.filterLabel')}
            value={activeNodeFilter}
            onChange={(e) => setSelectedNodeId(e.target.value)}
            className="h-6 w-full rounded-md border border-warm-border bg-background px-1.5 text-[11px] text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <option value="all">
              {tNodes('sidebar.filterAll', { count: filterNodeOptions.length })}
            </option>
            {filterNodeOptions.map((node) => (
              <option key={node.id} value={node.id}>
                {node.name}
                {node.removed
                  ? ` · ${tNodes('sidebar.nodeRemoved')}`
                  : !node.online
                    ? ` · ${tNodes('sidebar.nodeOffline')}`
                    : ''}
              </option>
            ))}
          </select>
        </div>
      )}

      {!sectionCollapsed && (
        <div className="mt-1 flex flex-col gap-0.5">
          {isLoading ? (
            <p className="px-1 py-2 text-xs text-muted-foreground">{t('sidebar.loading')}</p>
          ) : list.length === 0 ? (
            <div className="flex flex-col items-start gap-1.5 px-1 py-2">
              <p className="text-xs font-medium text-muted-foreground">{t('sidebar.empty')}</p>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {t('sidebar.emptyHint')}
              </p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 px-2 text-xs"
                onClick={() => setCreateOpen(true)}
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                {t('sidebar.createFirst')}
              </Button>
            </div>
          ) : flatFilterMode ? (
            <div className="flex flex-col gap-0.5">
              {visibleBots.length === 0 && (
                <p className="px-1 py-2 text-xs text-muted-foreground">
                  {t('sidebar.noMatch')}
                </p>
              )}
              {groupFilteredList.map((bot) => renderBotItem(bot))}
            </div>
          ) : visibleBots.length === 0 ? (
            <p className="px-1 py-2 text-xs text-muted-foreground">{t('sidebar.noMatch')}</p>
          ) : ownerGroups ? (
            <div className="flex flex-col gap-0.5">
              {ownerGroups.map((group) => (
                <OwnerGroupSection
                  key={group.key}
                  ownerKey={group.key}
                  label={group.label || t('common:ownerFilter.personal')}
                  icon={group.ownerType}
                  count={group.items.length}
                  storageKey={`bots:${group.key}`}
                >
                  {group.items.map(({ bot }) => renderBotItem(bot))}
                </OwnerGroupSection>
              ))}
            </div>
          ) : (
            visibleBots.map((bot) => renderBotItem(bot))
          )}
          {groupsQuery.isError && (
            <div
              className="flex flex-col items-start gap-1 px-1 py-1.5"
              role="alert"
              data-testid="bot-group-rows-error"
            >
              <p className="text-[11px] text-destructive-text">
                {t('groups.loadFailed')}: {errorText(groupsQuery.error)}
              </p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-6 gap-1 px-2 text-[11px]"
                onClick={() => void groupsQuery.refetch()}
              >
                <RefreshCw className="h-3 w-3" aria-hidden="true" />
                {t('groups.retry')}
              </Button>
            </div>
          )}
          {visibleGroups.length > 0 && (
            <div
              className="flex flex-col gap-0.5"
              data-testid="bot-group-rows"
              aria-label={t('groups.sidebarTitle')}
            >
              {visibleGroups.map((group) => (
                <BotGroupSidebarRow
                  key={group.id}
                  group={group}
                  active={activeGroupId === String(group.id)}
                  members={membersForGroup(group.id)}
                  onManage={() =>
                    void navigate({
                      to: '/bot-groups/$groupId',
                      params: { groupId: String(group.id) },
                    })
                  }
                  onEdit={() => setEditGroup(group)}
                  onDelete={() => setDeleteGroupTarget(group)}
                />
              ))}
            </div>
          )}
        </div>
      )}

      <BotFormDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        onSaved={(bot) => navigate({ to: '/bots/$id', params: { id: String(bot.id) } })}
      />
      <BotFormDialog
        open={!!editBot}
        onOpenChange={(open) => {
          if (!open) setEditBot(null);
        }}
        bot={editBot}
      />
      <BotGroupsDialog
        bot={groupsBot}
        onOpenChange={(open) => {
          if (!open) setGroupsBot(null);
        }}
      />
      <BotGroupDialog
        open={createGroupOpen}
        onOpenChange={setCreateGroupOpen}
        onSaved={(group) =>
          navigate({ to: '/bot-groups/$groupId', params: { groupId: String(group.id) } })
        }
      />
      <BotGroupDialog
        open={!!editGroup}
        onOpenChange={(open) => {
          if (!open) setEditGroup(null);
        }}
        group={editGroup}
      />
      <AlertDialog
        open={!!deleteGroupTarget}
        onOpenChange={(open) => {
          if (!open && !deleteGroup.isPending) setDeleteGroupTarget(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('groups.delete')}</AlertDialogTitle>
            <AlertDialogDescription>
              {deleteGroupTarget
                ? t('groups.deleteConfirm', { name: deleteGroupTarget.name })
                : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteGroup.isPending}>
              {t('groups.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={deleteGroup.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleDeleteGroup();
              }}
              data-testid="confirm-delete-group-button"
            >
              {t('groups.deleteConfirmButton')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      {createTaskState && (
        <CreateBotTaskDialog
          open={!!createTaskState}
          onOpenChange={(open) => {
            if (!open) setCreateTaskState(null);
          }}
          bot={createTaskState.bot}
          initialType={createTaskState.type}
          onCreated={(task) =>
            navigate({
              to: '/sessions/$sessionId',
              params: { sessionId: String(task.id) },
            })
          }
        />
      )}
    </section>
  );
}

interface BotGroupSidebarRowProps {
  group: BotGroup;
  active: boolean;
  members: Bot[];
  onManage: () => void;
  onEdit: () => void;
  onDelete: () => void;
}

function BotGroupSidebarRow({
  group,
  active,
  members,
  onManage,
  onEdit,
  onDelete,
}: BotGroupSidebarRowProps) {
  const { t } = useTranslation('bots');
  const [menuOpen, setMenuOpen] = useState(false);
  const memberNames = members.map((bot) => bot.name).join(', ');
  const title = memberNames ? `${group.name} · ${memberNames}` : group.description || group.name;

  return (
    <div
      className={cn(
        'group/grouprow relative flex items-center gap-1 rounded-md px-1 py-1 transition-colors',
        active ? 'bg-brand-soft hover:bg-brand-soft' : 'hover:bg-accent',
      )}
      data-testid={`group-row-${group.id}`}
      data-active={active ? 'true' : undefined}
    >
      {active && (
        <span
          className="absolute inset-y-1 left-0 w-0.5 rounded-full bg-brand"
          aria-hidden="true"
          data-testid={`group-row-accent-${group.id}`}
        />
      )}
      <Link
        to="/bot-groups/$groupId"
        params={{ groupId: String(group.id) }}
        aria-current={active ? 'page' : undefined}
        data-active={active ? 'true' : undefined}
        data-testid={`group-sidebar-item-${group.id}`}
        title={title}
        className="flex min-w-0 flex-1 items-center gap-1.5"
      >
        {members.length > 0 ? (
          <span className="inline-flex shrink-0 -space-x-1">
            {members.slice(0, 2).map((bot) => (
              <BotAvatar key={bot.id} bot={bot} className="ring-1 ring-warm-surface" />
            ))}
          </span>
        ) : (
          <span className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-warm-muted text-muted-foreground">
            <MessagesSquare className="h-3 w-3" aria-hidden="true" />
          </span>
        )}
        <span
          className={cn(
            'min-w-0 flex-1 truncate text-sm font-medium',
            active ? 'text-brand' : 'text-foreground',
          )}
        >
          {group.name}
        </span>
        <span
          className="shrink-0 whitespace-nowrap text-[11px] tabular-nums text-muted-foreground"
          data-testid={`group-member-count-${group.id}`}
        >
          {t('groups.botCount', { count: group.member_count })}
        </span>
      </Link>
      <div
        className={cn(
          'flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity duration-150 group-hover/grouprow:opacity-100 group-focus-within/grouprow:opacity-100',
          menuOpen && 'opacity-100',
        )}
        data-testid={`group-row-actions-${group.id}`}
      >
        <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={t('groups.groupMenu')}
              title={t('groups.groupMenu')}
              className="h-6 w-6 shrink-0 text-muted-foreground hover:text-foreground"
              data-testid={`group-menu-${group.id}`}
            >
              <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-40 p-1">
            <DropdownMenuItem
              className="gap-2 py-1 text-xs"
              onSelect={onManage}
              data-testid={`group-menu-manage-${group.id}`}
            >
              <Users className="h-3 w-3" aria-hidden="true" />
              {t('groups.manageMembers')}
            </DropdownMenuItem>
            <DropdownMenuItem
              className="gap-2 py-1 text-xs"
              onSelect={onEdit}
              data-testid={`group-menu-edit-${group.id}`}
            >
              <Pencil className="h-3 w-3" aria-hidden="true" />
              {t('groups.edit')}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              className="gap-2 py-1 text-xs text-destructive-text"
              onSelect={onDelete}
              data-testid={`group-menu-delete-${group.id}`}
            >
              <Trash2 className="h-3 w-3" aria-hidden="true" />
              {t('groups.delete')}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </div>
  );
}

function BotAvatarWithStatus({ bot }: { bot: Bot }) {
  const dotClass =
    bot.status === 'active'
      ? 'bg-success'
      : bot.status === 'paused'
        ? 'bg-warning'
        : 'bg-muted-foreground';
  return (
    <span className="relative inline-flex shrink-0">
      <BotAvatar bot={bot} />
      <span
        className={cn(
          'absolute -bottom-0.5 -right-0.5 h-1.5 w-1.5 rounded-full ring-1 ring-warm-surface',
          dotClass,
        )}
        aria-hidden="true"
        data-testid={`bot-status-dot-${bot.id}`}
        data-status={bot.status}
      />
    </span>
  );
}

function BotTaskStatusIcon({ status }: { status: string }) {
  const { t } = useTranslation('bots');
  const label = t(`status.task.${status}`, { defaultValue: status });
  let icon: ReactNode;
  switch (status) {
    case 'running':
      icon = <Loader2 className="h-3 w-3 shrink-0 animate-spin text-info" aria-hidden="true" />;
      break;
    case 'done':
      icon = <Check className="h-3 w-3 shrink-0 text-success" aria-hidden="true" />;
      break;
    case 'needs_review':
      icon = <Clock className="h-3 w-3 shrink-0 text-warning" aria-hidden="true" />;
      break;
    case 'waiting_human':
    case 'attention':
      icon = <Clock className="h-3 w-3 shrink-0 text-warning" aria-hidden="true" />;
      break;
    case 'blocked':
      icon = <CircleSlash className="h-3 w-3 shrink-0 text-warning" aria-hidden="true" />;
      break;
    case 'failed':
      icon = <XCircle className="h-3 w-3 shrink-0 text-destructive-text" aria-hidden="true" />;
      break;
    case 'cancelled':
    case 'archived':
      icon = <MinusCircle className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />;
      break;
    case 'queued':
      icon = <Circle className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />;
      break;
    default:
      icon = <CircleDashed className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />;
  }
  return (
    <span
      role="img"
      aria-label={label}
      title={label}
      className="inline-flex shrink-0 items-center"
      data-testid={`task-status-icon-${status}`}
    >
      {icon}
    </span>
  );
}

function BotTaskChangesIndicator({ count }: { count?: number }) {
  const { t } = useTranslation('bots');
  if (!count || count <= 0) return null;
  const label = t('task.changes', { count });
  return (
    <span
      className="inline-flex shrink-0 items-center gap-0.5 text-[10px] font-medium text-warning"
      title={label}
      aria-label={label}
      data-testid="bot-task-changes"
    >
      <span className="h-1.5 w-1.5 rounded-full bg-warning" aria-hidden="true" />
      <span className="tabular-nums leading-none">{count}</span>
    </span>
  );
}

function BotMainActivityStatus({
  botId,
  activity,
}: {
  botId: number;
  activity: ReturnType<typeof deriveBotMainActivity>;
}) {
  const { t } = useTranslation('bots');
  if (activity.state === 'idle') return null;
  const stateKey =
    activity.state === 'waiting_human'
      ? 'waitingHuman'
      : activity.state === 'waiting_tasks'
        ? 'waitingTasks'
        : activity.state;
  const label = t(`sidebar.mainStatus.${stateKey}`);
  const title =
    activity.state === 'waiting_tasks'
      ? t('sidebar.mainStatus.waitingTasksTitle', { count: activity.waitingTaskCount })
      : activity.state === 'waiting_human' && activity.humanTaskCount > 0
        ? t('sidebar.mainStatus.waitingHumanTitle', { count: activity.humanTaskCount })
        : label;
  let icon: ReactNode;
  let toneClass: string;
  switch (activity.state) {
    case 'running':
      icon = <Loader2 className="h-3 w-3 shrink-0 animate-spin" aria-hidden="true" />;
      toneClass = 'text-info';
      break;
    case 'waiting_human':
      icon = <Clock className="h-3 w-3 shrink-0" aria-hidden="true" />;
      toneClass = 'text-warning';
      break;
    default:
      icon = <CircleDashed className="h-3 w-3 shrink-0" aria-hidden="true" />;
      toneClass = 'text-info';
  }
  return (
    <span
      role="img"
      aria-label={title}
      title={title}
      data-testid={`bot-main-status-${botId}`}
      data-state={activity.state}
      className={cn(
        'inline-flex min-w-0 shrink items-center gap-0.5 rounded px-0.5 text-[10px] font-medium leading-none',
        toneClass,
      )}
    >
      {icon}
      <span className="truncate">{label}</span>
    </span>
  );
}

interface BotSidebarItemProps {
  bot: Bot;
  activeBotId: string | null;
  activeSessionId: string | null;
  currentPathname: string;
  search: string;
  nodeFilter: string;
  nodesById: Map<string, NodeInfo>;
  localNode: NodeInfo | null;
  showLocalNodeTags: boolean;
  onNodeTagClick: (nodeId: string) => void;
  onVisibilityChange?: (botId: number, visible: boolean) => void;
  onEdit: () => void;
  onManageGroups: () => void;
  onNewTask: (type: SessionKind) => void;
}

function BotSidebarItem({
  bot,
  activeBotId,
  activeSessionId,
  currentPathname,
  search,
  nodeFilter,
  nodesById,
  localNode,
  showLocalNodeTags,
  onNodeTagClick,
  onVisibilityChange,
  onEdit,
  onManageGroups,
  onNewTask,
}: BotSidebarItemProps) {
  const { t } = useTranslation('bots');
  const { t: tNodes } = useTranslation('nodes');
  const initialFilters = useMemo(() => loadBotTaskFilters(bot.id), [bot.id]);
  const [typeFilter, setTypeFilter] = useState<BotTaskTypeFilter>(initialFilters.typeFilter);
  const [statusFilters, setStatusFilters] = useState<BotTaskStatusFilter[]>(
    initialFilters.statusFilters,
  );
  const [searchQuery, setSearchQuery] = useState(initialFilters.searchQuery);
  const [showAllTasks, setShowAllTasks] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  useEffect(() => {
    saveBotTaskFilters(bot.id, { typeFilter, statusFilters, searchQuery });
  }, [bot.id, typeFilter, statusFilters, searchQuery]);
  const query = search.trim().toLowerCase();
  const localQuery = searchQuery.trim().toLowerCase();
  // Archived tasks are included automatically when the user filters by the
  // archived status or searches, without needing a separate toggle.
  const includeArchived =
    statusFilters.includes('archived') || localQuery.length > 0 || query.length > 0;
  const { data: tasks } = useBotTasks(bot.id, { includeArchived });
  const mainActivity = useMemo(() => deriveBotMainActivity(bot, tasks), [bot, tasks]);
  const [expandedOverride, setExpandedOverride] = useState<boolean | null>(null);
  const activeTaskId = useMemo(() => {
    const match = currentPathname.match(/^\/sessions\/(\d+)/);
    const target = match ? match[1] : null;
    if (!target) return null;
    return (tasks ?? []).some((task) => String(task.id) === target) ? target : null;
  }, [currentPathname, tasks]);
  const autoExpanded =
    activeBotId === String(bot.id) || (!!activeSessionId && activeTaskId === activeSessionId);
  const expanded = expandedOverride ?? autoExpanded;
  const onToggle = () => setExpandedOverride(!expanded);

  const localNodeId = localNode?.id ?? 'local';
  const localNodeRef = useMemo(
    () => (localNode ? nodeRefFromNodeInfo(localNode) : null),
    [localNode],
  );
  const botNodeRef = useMemo(() => {
    const ref = extractBotNode(bot, nodesById);
    if (ref) {
      if (localNode && (ref.local || ref.id === 'local')) {
        return { ...ref, id: localNode.id, name: localNode.name };
      }
      return ref;
    }
    return localNodeRef;
  }, [bot, nodesById, localNode, localNodeRef]);
  const homeNodeId = botNodeRef
    ? botNodeRef.local || botNodeRef.id === 'local'
      ? localNodeId
      : botNodeRef.id
    : localNodeId;
  const homeMatchesNodeFilter = nodeFilter === 'all' || homeNodeId === nodeFilter;

  const filteredTasks = useMemo(() => {
    const list = filterBotTasks(tasks ?? [], typeFilter, statusFilters);
    return list.filter((task) => {
      const title = task.title.toLowerCase();
      if (localQuery && !title.includes(localQuery)) return false;
      if (query && !title.includes(query)) return false;
      if (
        nodeFilter !== 'all' &&
        resolveTaskNodeId(task, nodesById, localNodeId) !== nodeFilter
      ) {
        return false;
      }
      return true;
    });
  }, [tasks, typeFilter, statusFilters, localQuery, query, nodeFilter, nodesById, localNodeId]);

  const nodeIdsForBot = useMemo(() => {
    const ids = new Set<string>();
    for (const task of tasks ?? []) {
      if (task.kind === 'main') continue;
      ids.add(resolveTaskNodeId(task, nodesById, localNodeId));
    }
    return ids;
  }, [tasks, nodesById, localNodeId]);
  const crossNode = nodeIdsForBot.size > 1;
  const hasTasksOnNode =
    nodeFilter === 'all' ||
    (tasks ?? []).some(
      (task) => task.kind !== 'main' && resolveTaskNodeId(task, nodesById, localNodeId) === nodeFilter,
    );
  const nameMatchesQuery =
    !query ||
    bot.name.toLowerCase().includes(query) ||
    (bot.description ?? '').toLowerCase().includes(query);
  const searchMatches = !query || nameMatchesQuery || filteredTasks.length > 0;
  const nodeMatches = homeMatchesNodeFilter || hasTasksOnNode;
  const itemVisible = searchMatches && nodeMatches;

  useEffect(() => {
    onVisibilityChange?.(bot.id, itemVisible);
  }, [bot.id, itemVisible, onVisibilityChange]);

  const isBotActive =
    activeBotId === String(bot.id) || (!!activeSessionId && activeTaskId === activeSessionId);
  const isMainActive = currentPathname === `/bots/${bot.id}`;
  const limitTasks =
    !showAllTasks && !query && !localQuery && filteredTasks.length > BOT_SIDEBAR_TASK_LIMIT;
  const visibleTasks = useMemo(() => {
    if (!limitTasks) return filteredTasks;
    const head = filteredTasks.slice(0, BOT_SIDEBAR_TASK_LIMIT);
    if (activeTaskId && !head.some((task) => String(task.id) === activeTaskId)) {
      const activeTask = filteredTasks.find((task) => String(task.id) === activeTaskId);
      if (activeTask) return [...head, activeTask];
    }
    return head;
  }, [filteredTasks, limitTasks, activeTaskId]);
  const hiddenTaskCount = filteredTasks.length - visibleTasks.length;
  const canCollapseTasks = !query && !localQuery && filteredTasks.length > BOT_SIDEBAR_TASK_LIMIT;
  if (!itemVisible) return null;
  const activeTaskCount = (tasks ?? []).filter(
    (task) =>
      task.status === 'queued' ||
      task.status === 'running' ||
      task.status === 'waiting_human' ||
      task.status === 'blocked',
  ).length;
  const subtitle =
    bot.status !== 'active'
      ? t(`status.bot.${bot.status}`, { defaultValue: bot.status })
      : activeTaskCount > 0
        ? t('sidebar.activeTasks', { count: activeTaskCount })
        : bot.description.trim();

  const toggleIncludeArchived = () => {
    setStatusFilters((prev) =>
      prev.includes('archived') ? prev.filter((s) => s !== 'archived') : [...prev, 'archived'],
    );
  };

  const filterButtonClass = (active: boolean) =>
    cn(
      'shrink-0 whitespace-nowrap rounded px-0.5 py-0.5 text-[10px] font-medium leading-none transition-colors',
      active
        ? 'bg-brand-soft text-brand'
        : 'text-muted-foreground hover:bg-accent hover:text-foreground',
    );

  const statusOptions: BotTaskStatusFilter[] = BOT_TASK_STATUS_FILTERS.filter(
    (s): s is Exclude<BotTaskStatusFilter, 'all'> => s !== 'all',
  );
  const toggleStatusFilter = (status: BotTaskStatusFilter, checked: boolean) => {
    setStatusFilters((prev) => {
      const next = new Set(prev);
      if (checked) next.add(status);
      else next.delete(status);
      return Array.from(next);
    });
  };
  const statusTriggerLabel =
    statusFilters.length === 0
      ? t('sidebar.filterStatusAll')
      : statusFilters.length === 1
        ? t(`status.task.${statusFilters[0]}`)
        : `${t(`status.task.${statusFilters[0]}`)} +${statusFilters.length - 1}`;
  const archivedSelected = statusFilters.includes('archived');

  return (
    <div className="rounded-md" data-testid={`bot-item-${bot.id}`}>
      <div
        className={cn(
          'group/botrow relative flex items-center gap-1 rounded-md px-1 py-1 transition-colors',
          isBotActive ? 'bg-brand-soft hover:bg-brand-soft' : 'hover:bg-accent',
        )}
        data-testid={`bot-row-${bot.id}`}
        data-active={isBotActive ? 'true' : undefined}
      >
        {isBotActive && (
          <span
            className="absolute inset-y-1 left-0 w-0.5 rounded-full bg-brand"
            aria-hidden="true"
            data-testid={`bot-row-accent-${bot.id}`}
          />
        )}
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={expanded}
          aria-label={t(expanded ? 'sidebar.collapse' : 'sidebar.expand')}
          className="shrink-0 rounded p-0.5 text-muted-foreground transition-colors hover:text-foreground"
        >
          {expanded ? (
            <ChevronDown className="h-3 w-3" aria-hidden="true" />
          ) : (
            <ChevronRight className="h-3 w-3" aria-hidden="true" />
          )}
        </button>
        <BotAvatarWithStatus bot={bot} />
        <Link
          to="/bots/$id"
          params={{ id: String(bot.id) }}
          className="min-w-0 flex-1"
          title={bot.name}
          aria-current={isBotActive ? 'true' : undefined}
        >
          <span
            className={cn(
              'block truncate text-sm font-medium',
              isBotActive ? 'text-brand' : 'text-foreground',
            )}
          >
            {bot.name}
          </span>
          {subtitle && (
            <span className="block truncate text-[11px] text-muted-foreground">{subtitle}</span>
          )}
        </Link>
        <NodeTag
          node={botNodeRef}
          variant="bot"
          showLocal={showLocalNodeTags}
          onClick={onNodeTagClick}
          testId={`bot-node-tag-${bot.id}`}
        />
        <div
          className={cn(
            'flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity duration-150 group-hover/botrow:opacity-100 group-focus-within/botrow:opacity-100',
            (menuOpen || searchOpen) && 'opacity-100',
          )}
          data-testid={`bot-row-actions-${bot.id}`}
        >
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => onNewTask('agent')}
            aria-label={t('sidebar.newTask')}
            title={t('sidebar.newTask')}
            className="h-7 w-7 shrink-0 text-muted-foreground hover:text-foreground"
          >
            <Plus className="h-4 w-4" aria-hidden="true" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => setSearchOpen((v) => !v)}
            aria-label={t('sidebar.searchTasks')}
            title={t('sidebar.searchTasks')}
            aria-expanded={searchOpen}
            aria-pressed={searchOpen}
            className={cn(
              'h-7 w-7 shrink-0 text-muted-foreground hover:text-foreground',
              searchOpen && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand',
            )}
          >
            <Search className="h-4 w-4" aria-hidden="true" />
          </Button>
          <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t('sidebar.botMenu')}
                title={t('sidebar.botMenu')}
                className="h-7 w-7 shrink-0 text-muted-foreground hover:text-foreground"
              >
                <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-40 p-1">
              <DropdownMenuItem className="gap-2 py-1 text-xs" onSelect={onEdit}>
                <Pencil className="h-3 w-3" aria-hidden="true" />
                {t('sidebar.editBot')}
              </DropdownMenuItem>
              <DropdownMenuItem
                className="gap-2 py-1 text-xs"
                onSelect={onManageGroups}
                data-testid={`bot-menu-groups-${bot.id}`}
              >
                <MessagesSquare className="h-3 w-3" aria-hidden="true" />
                {t('groups.menuItem')}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem className="gap-2 py-1 text-xs" onSelect={toggleIncludeArchived}>
                <Archive className="h-3 w-3" aria-hidden="true" />
                {t(archivedSelected ? 'sidebar.hideArchived' : 'sidebar.showArchived')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      {expanded && (
        <div className="ml-3 mt-0.5 flex flex-col gap-0.5 border-l border-warm-border pl-2">
          {crossNode && (
            <div
              className="px-1.5 py-0.5 text-[10px] text-info"
              data-testid={`bot-cross-node-hint-${bot.id}`}
            >
              {tNodes('sidebar.crossNodeHint', { count: nodeIdsForBot.size })}
            </div>
          )}
          <div
            className="flex flex-col gap-1 px-0.5 py-0.5"
            data-testid={`bot-task-filters-${bot.id}`}
          >
            {searchOpen && (
              <div className="relative">
                <Search
                  className="pointer-events-none absolute left-1.5 top-1/2 h-3 w-3 -translate-y-1/2 text-muted-foreground"
                  aria-hidden="true"
                />
                <Input
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder={t('sidebar.searchTasksPlaceholder')}
                  aria-label={t('sidebar.searchTasks')}
                  className="h-6 bg-warm-surface pl-6 pr-6 text-[11px]"
                />
                {searchQuery && (
                  <button
                    type="button"
                    onClick={() => setSearchQuery('')}
                    aria-label={t('sidebar.clearSearch')}
                    title={t('sidebar.clearSearch')}
                    className="absolute right-1 top-1/2 -translate-y-1/2 rounded p-0.5 text-muted-foreground transition-colors hover:text-foreground"
                  >
                    <X className="h-3 w-3" aria-hidden="true" />
                  </button>
                )}
              </div>
            )}

            <div
              className={cn(
                'flex min-w-0 items-center gap-1 rounded-md transition-colors',
                isMainActive && 'bg-brand-soft',
              )}
              data-testid={`bot-main-conversation-row-${bot.id}`}
              data-active={isMainActive ? 'true' : undefined}
            >
              <Link
                to="/bots/$id"
                params={{ id: String(bot.id) }}
                aria-current={isMainActive ? 'page' : undefined}
                className={cn(
                  'flex min-h-6 min-w-0 flex-1 items-center gap-1 rounded-md px-1 py-1 text-xs font-medium transition-colors',
                  isMainActive ? 'text-brand' : 'text-foreground hover:bg-accent',
                )}
              >
                <House className="h-3 w-3 shrink-0" aria-hidden="true" />
                <span className="truncate">{t('sidebar.mainConversation')}</span>
                <BotMainActivityStatus botId={bot.id} activity={mainActivity} />
              </Link>

              <div className="flex shrink-0 items-center overflow-x-auto">
                <div className="flex shrink-0 items-center gap-0.5">
                  <div
                    className="flex min-w-0 items-center gap-0.5"
                    role="group"
                    aria-label={t('sidebar.filterType')}
                  >
                    {BOT_TASK_TYPE_FILTERS.filter((type) => type !== 'all').map((type) => {
                      const typeLabel = t(`status.type.${type}`);
                      return (
                        <button
                          key={type}
                          type="button"
                          onClick={() => setTypeFilter((prev) => (prev === type ? 'all' : type))}
                          aria-pressed={typeFilter === type}
                          aria-label={typeLabel}
                          title={typeLabel}
                          data-testid={`bot-task-type-filter-${type}`}
                          className={cn(
                            filterButtonClass(typeFilter === type),
                            'inline-flex items-center justify-center',
                          )}
                        >
                          {type === 'agent' ? (
                            <BotIcon className="h-3 w-3 shrink-0" aria-hidden="true" />
                          ) : (
                            <Terminal className="h-3 w-3 shrink-0" aria-hidden="true" />
                          )}
                        </button>
                      );
                    })}
                  </div>

                  <div className="w-14 shrink-0">
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <button
                          type="button"
                          aria-label={t('sidebar.filterStatus')}
                          data-testid={`bot-task-status-trigger-${bot.id}`}
                          className="flex h-5 w-full items-center justify-between gap-0.5 rounded-md border border-border bg-background px-1 text-[10px] leading-none shadow-sm hover:bg-accent"
                        >
                          <span className="min-w-0 truncate">{statusTriggerLabel}</span>
                          <ChevronDown className="h-3 w-3 shrink-0 opacity-60" aria-hidden="true" />
                        </button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="min-w-32 p-1">
                        <DropdownMenuLabel className="px-2 py-1 text-[10px] font-medium text-muted-foreground">
                          {t('sidebar.filterStatus')}
                        </DropdownMenuLabel>
                        <DropdownMenuItem
                          className="py-1 pl-2 pr-2 text-[11px]"
                          onSelect={() => setStatusFilters([])}
                          data-testid={`bot-task-status-item-${bot.id}-all`}
                        >
                          {t('sidebar.filterStatusAll')}
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        {statusOptions.map((status) => (
                          <DropdownMenuCheckboxItem
                            key={status}
                            checked={statusFilters.includes(status)}
                            onCheckedChange={(checked) => toggleStatusFilter(status, checked === true)}
                            onSelect={(e) => e.preventDefault()}
                            className="py-1 pl-6 pr-2 text-[11px]"
                            data-testid={`bot-task-status-item-${bot.id}-${status}`}
                          >
                            {t(`status.task.${status}`)}
                          </DropdownMenuCheckboxItem>
                        ))}
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </div>
                </div>
              </div>
            </div>
          </div>

          {filteredTasks.length === 0 ? (
            <p className="px-2 py-1 text-[11px] text-muted-foreground">{t('sidebar.noTasks')}</p>
          ) : (
            visibleTasks.map((task) => {
              const taskActive = currentPathname === `/sessions/${task.id}`;
              return (
                <Link
                  key={task.id}
                  to="/sessions/$sessionId"
                  params={{ sessionId: String(task.id) }}
                  aria-current={taskActive ? 'page' : undefined}
                  data-active={taskActive ? 'true' : undefined}
                  data-testid={`bot-task-row-${task.id}`}
                  title={`#${task.id} ${task.title}`}
                  className={cn(
                    'relative flex items-center gap-1.5 rounded-md px-2 py-1 transition-colors',
                    taskActive
                      ? 'bg-brand-soft font-medium text-brand hover:bg-brand-soft'
                      : 'hover:bg-accent',
                  )}
                >
                  {taskActive && (
                    <span
                      className="absolute inset-y-1 left-0 w-0.5 rounded-full bg-brand"
                      aria-hidden="true"
                      data-testid={`bot-task-accent-${task.id}`}
                    />
                  )}
                  <BotTaskStatusIcon status={task.status} />
                  {task.kind === 'terminal' && (
                    <span
                      role="img"
                      aria-label={t('status.type.terminal')}
                      title={t('status.type.terminal')}
                      className="inline-flex shrink-0 items-center text-muted-foreground"
                    >
                      <Terminal className="h-3 w-3" aria-hidden="true" />
                    </span>
                  )}
                  <span
                    className={cn(
                      'shrink-0 text-[11px] font-medium tabular-nums',
                      taskActive ? 'text-brand' : 'text-muted-foreground',
                    )}
                    data-testid={`bot-task-id-${task.id}`}
                  >
                    #{task.id}
                  </span>
                  <span
                    className={cn(
                      'min-w-0 flex-1 truncate text-xs',
                      taskActive ? 'text-brand' : 'text-foreground',
                    )}
                  >
                    {task.title}
                  </span>
                  <NodeTag
                    node={
                      (() => {
                        const ref = extractSessionNode(task, nodesById);
                        if (!ref) return localNodeRef;
                        if (localNode && (ref.local || ref.id === 'local')) {
                          return { ...ref, id: localNode.id, name: localNode.name };
                        }
                        return ref;
                      })()
                    }
                    variant="task"
                    showLocal={showLocalNodeTags}
                    onClick={onNodeTagClick}
                    testId={`bot-task-node-${task.id}`}
                  />
                  <BotTaskChangesIndicator count={task.changes_count} />
                  <span className="shrink-0 whitespace-nowrap text-[11px] tabular-nums text-muted-foreground">
                    {formatBotTaskTimeAgo(task.last_activity_at, t)}
                  </span>
                </Link>
              );
            })
          )}
          {canCollapseTasks && (
            <button
              type="button"
              onClick={() => setShowAllTasks((v) => !v)}
              aria-expanded={showAllTasks}
              className="flex items-center gap-1.5 rounded-md px-2 py-1 text-left text-[11px] font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
            >
              {showAllTasks
                ? t('sidebar.showFewerTasks')
                : t('sidebar.showMoreTasks', { count: hiddenTaskCount })}
            </button>
          )}
        </div>
      )}
    </div>
  );
}
