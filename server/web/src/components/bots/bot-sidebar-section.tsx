import { useEffect, useMemo, useState, type ReactNode } from 'react';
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
  Search,
  Terminal,
  X,
  XCircle,
} from 'lucide-react';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useBotGroupMembership, useBotGroups, useBotTasks, useBots } from '@/lib/hooks/use-bots';
import { groupByOwner } from '@/lib/owner-group';
import { OwnerGroupSection } from '@/components/shared/owner-group-section';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import {
  BOT_TASK_STATUS_FILTERS,
  BOT_TASK_TYPE_FILTERS,
  botOwnerRef,
  filterBotTasks,
  formatBotTaskTimeAgo,
  type BotTaskStatusFilter,
  type BotTaskTypeFilter,
} from '@/lib/bot-utils';
import { BotAvatar } from './bot-badge';
import { BotFormDialog } from './bot-form-dialog';
import { BotGroupsDialog } from './bot-groups-dialog';
import { CreateBotTaskDialog } from './create-bot-task-dialog';
import type { Bot, BotGroup, BotTaskType } from '@/types/bot';

interface BotTaskFilterState {
  typeFilter: BotTaskTypeFilter;
  statusFilters: BotTaskStatusFilter[];
  includeArchived: boolean;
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
    includeArchived: false,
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
    const legacy = (parsed as { statusFilter?: unknown }).statusFilter;
    const rawList = Array.isArray(parsed.statusFilters)
      ? parsed.statusFilters
      : typeof legacy === 'string' && legacy !== 'all'
        ? [legacy]
        : [];
    let statusFilters = rawList.filter(
      (s): s is BotTaskStatusFilter =>
        typeof s === 'string' &&
        (BOT_TASK_STATUS_FILTERS as readonly string[]).includes(s) &&
        s !== 'all',
    );
    if (Array.isArray(parsed.statusFilters) || typeof legacy === 'string') {
      statusFilters = statusFilters.filter((s) => s !== 'archived');
      if (rawList.includes('archived')) statusFilters.push('archived' as BotTaskStatusFilter);
    }
    const includeArchived = parsed.includeArchived === true || statusFilters.includes('archived');
    if (!includeArchived) statusFilters = statusFilters.filter((s) => s !== 'archived');
    const searchQuery = typeof parsed.searchQuery === 'string' ? parsed.searchQuery : '';
    return { typeFilter, statusFilters, includeArchived, searchQuery };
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

interface BotSidebarSectionProps {
  search?: string;
}

export function BotSidebarSection({ search = '' }: BotSidebarSectionProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const { data: bots, isLoading } = useBots();
  const { data: allGroupsData } = useBotGroups();
  const allGroups = useMemo(() => allGroupsData ?? [], [allGroupsData]);
  const membership = useBotGroupMembership(allGroupsData);
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const [sectionCollapsed, setSectionCollapsed] = useState(false);
  const [botExpansion, setBotExpansion] = useState<Record<string, boolean>>({});
  const [createOpen, setCreateOpen] = useState(false);
  const [editBot, setEditBot] = useState<Bot | null>(null);
  const [groupsBot, setGroupsBot] = useState<Bot | null>(null);
  const [selectedGroupIds, setSelectedGroupIds] = useState<number[]>([]);
  const [createTaskState, setCreateTaskState] = useState<{ bot: Bot; type: BotTaskType } | null>(null);

  const activeBotId = useMemo(() => {
    const m = pathname.match(/^\/bots\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const groupsById = useMemo(() => new Map(allGroups.map((g) => [g.id, g])), [allGroups]);
  const groupsForBot = (botId: number): BotGroup[] =>
    (membership.groupIdsByBot.get(botId) ?? [])
      .map((id) => groupsById.get(id))
      .filter((g): g is BotGroup => !!g);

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

  const list = bots ?? [];
  const query = search.trim().toLowerCase();
  const groupFilteredList =
    activeGroupIds.length === 0
      ? list
      : list.filter((bot) =>
          (membership.groupIdsByBot.get(bot.id) ?? []).some((id) =>
            activeGroupIds.includes(id),
          ),
        );
  const visibleBots = query
    ? groupFilteredList.filter(
        (bot) =>
          bot.name.toLowerCase().includes(query) ||
          (bot.description ?? '').toLowerCase().includes(query),
      )
    : groupFilteredList;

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

  const isBotExpanded = (botId: number) => {
    const key = String(botId);
    if (key in botExpansion) return botExpansion[key];
    // Search active → keep matching bots expanded so matches stay visible.
    if (query) return true;
    // Default: only the active bot's group is expanded, matching the project
    // sidebar's smart default (the first bot is not auto-expanded on first open).
    return activeBotId === key;
  };

  const toggleBot = (botId: number) => {
    setBotExpansion((prev) => {
      const key = String(botId);
      const current = key in prev ? prev[key] : query ? true : activeBotId === key;
      return { ...prev, [key]: !current };
    });
  };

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
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-6 w-6 shrink-0"
            aria-label={t('sidebar.newBot')}
            title={t('sidebar.newBot')}
            onClick={() => setCreateOpen(true)}
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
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
                  {group.items.map(({ bot }) => (
                    <BotSidebarItem
                      key={bot.id}
                      bot={bot}
                      expanded={isBotExpanded(bot.id)}
                      activeBotId={activeBotId}
                      currentPathname={pathname}
                      search={search}
                      onToggle={() => toggleBot(bot.id)}
                      onEdit={() => setEditBot(bot)}
                      onNewTask={(type) => setCreateTaskState({ bot, type })}
                      groups={groupsForBot(bot.id)}
                      onManageGroups={() => setGroupsBot(bot)}
                    />
                  ))}
                </OwnerGroupSection>
              ))}
            </div>
          ) : (
            visibleBots.map((bot) => (
              <BotSidebarItem
                key={bot.id}
                bot={bot}
                expanded={isBotExpanded(bot.id)}
                activeBotId={activeBotId}
                currentPathname={pathname}
                search={search}
                onToggle={() => toggleBot(bot.id)}
                onEdit={() => setEditBot(bot)}
                onNewTask={(type) => setCreateTaskState({ bot, type })}
                groups={groupsForBot(bot.id)}
                onManageGroups={() => setGroupsBot(bot)}
              />
            ))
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
              to: '/bots/$id/tasks/$taskId',
              params: { id: String(createTaskState.bot.id), taskId: String(task.id) },
            })
          }
        />
      )}
    </section>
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
    case 'waiting_human':
      icon = <Clock className="h-3 w-3 shrink-0 text-warning" aria-hidden="true" />;
      break;
    case 'blocked':
      icon = <CircleSlash className="h-3 w-3 shrink-0 text-warning" aria-hidden="true" />;
      break;
    case 'failed':
      icon = <XCircle className="h-3 w-3 shrink-0 text-destructive-text" aria-hidden="true" />;
      break;
    case 'cancelled':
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

interface BotSidebarItemProps {
  bot: Bot;
  expanded: boolean;
  activeBotId: string | null;
  currentPathname: string;
  search: string;
  groups: BotGroup[];
  onToggle: () => void;
  onEdit: () => void;
  onManageGroups: () => void;
  onNewTask: (type: BotTaskType) => void;
}

function BotSidebarItem({
  bot,
  expanded,
  activeBotId,
  currentPathname,
  search,
  groups,
  onToggle,
  onEdit,
  onManageGroups,
  onNewTask,
}: BotSidebarItemProps) {
  const { t } = useTranslation('bots');
  const initialFilters = useMemo(() => loadBotTaskFilters(bot.id), [bot.id]);
  const [typeFilter, setTypeFilter] = useState<BotTaskTypeFilter>(initialFilters.typeFilter);
  const [statusFilters, setStatusFilters] = useState<BotTaskStatusFilter[]>(
    initialFilters.statusFilters,
  );
  const [includeArchived, setIncludeArchived] = useState(initialFilters.includeArchived);
  const [searchQuery, setSearchQuery] = useState(initialFilters.searchQuery);
  const [showAllTasks, setShowAllTasks] = useState(false);
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  useEffect(() => {
    saveBotTaskFilters(bot.id, { typeFilter, statusFilters, includeArchived, searchQuery });
  }, [bot.id, typeFilter, statusFilters, includeArchived, searchQuery]);
  const { data: tasks } = useBotTasks(bot.id, { includeArchived });

  const query = search.trim().toLowerCase();
  const localQuery = searchQuery.trim().toLowerCase();
  const filteredTasks = useMemo(() => {
    const list = filterBotTasks(tasks ?? [], typeFilter, statusFilters);
    return list.filter((task) => {
      const title = task.title.toLowerCase();
      if (localQuery && !title.includes(localQuery)) return false;
      if (query && !title.includes(query)) return false;
      return true;
    });
  }, [tasks, typeFilter, statusFilters, localQuery, query]);

  const isBotActive = activeBotId === String(bot.id);
  const isMainActive = currentPathname === `/bots/${bot.id}`;
  const activeTaskId = useMemo(() => {
    const match = currentPathname.match(new RegExp(`^/bots/${bot.id}/tasks/(\\d+)`));
    return match ? match[1] : null;
  }, [currentPathname, bot.id]);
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
  const totalTasks = (tasks ?? []).filter((task) => task.status !== 'archived').length;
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
    setIncludeArchived((prev) => {
      if (prev) {
        setStatusFilters((current) => current.filter((s) => s !== 'archived'));
      }
      return !prev;
    });
  };

  const filterButtonClass = (active: boolean) =>
    cn(
      'shrink-0 whitespace-nowrap rounded px-1 py-0.5 text-[10px] font-medium leading-none transition-colors',
      active
        ? 'bg-brand-soft text-brand'
        : 'text-muted-foreground hover:bg-accent hover:text-foreground',
    );

  const statusOptions: BotTaskStatusFilter[] = [
    ...BOT_TASK_STATUS_FILTERS.filter((s): s is Exclude<BotTaskStatusFilter, 'all'> => s !== 'all'),
    ...(includeArchived ? (['archived'] as const) : []),
  ];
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
          <span className="flex items-center gap-1">
            <span
              className={cn(
                'min-w-0 flex-1 truncate text-sm font-medium',
                isBotActive ? 'text-brand' : 'text-foreground',
              )}
            >
              {bot.name}
            </span>
            {groups.length > 0 && (
              <span
                className="inline-flex shrink-0 items-center gap-0.5 rounded bg-brand-soft px-1 py-px text-[10px] font-medium leading-none text-brand"
                title={groups.map((g) => g.name).join(', ')}
                data-testid={`bot-groups-badge-${bot.id}`}
              >
                <MessagesSquare className="h-2.5 w-2.5" aria-hidden="true" />
                <span className="tabular-nums">{groups.length}</span>
              </span>
            )}
          </span>
          {subtitle && (
            <span className="block truncate text-[11px] text-muted-foreground">{subtitle}</span>
          )}
        </Link>
        <div
          className={cn(
            'flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity duration-150 group-hover/botrow:opacity-100 group-focus-within/botrow:opacity-100',
            (menuOpen || filtersOpen) && 'opacity-100',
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
            onClick={() => setFiltersOpen((v) => !v)}
            aria-label={t('sidebar.searchFilter')}
            title={t('sidebar.searchFilter')}
            aria-expanded={filtersOpen}
            aria-pressed={filtersOpen}
            className={cn(
              'h-7 w-7 shrink-0 text-muted-foreground hover:text-foreground',
              filtersOpen && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand',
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
                {t(includeArchived ? 'sidebar.hideArchived' : 'sidebar.showArchived')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      {expanded && (
        <div className="ml-3 mt-0.5 flex flex-col gap-0.5 border-l border-warm-border pl-2">
          <Link
            to="/bots/$id"
            params={{ id: String(bot.id) }}
            aria-current={isMainActive ? 'page' : undefined}
            className={cn(
              'flex items-center gap-1.5 rounded-md px-2 py-1 text-xs font-medium transition-colors',
              isMainActive
                ? 'bg-brand-soft text-brand'
                : 'text-foreground hover:bg-accent',
            )}
          >
            <House className="h-3 w-3 shrink-0" aria-hidden="true" />
            <span className="truncate">{t('sidebar.mainConversation')}</span>
          </Link>

          {filtersOpen && (
            <div
              className="flex flex-col gap-1 rounded-md border border-warm-border bg-warm-muted p-1.5"
              data-testid={`bot-task-filters-${bot.id}`}
            >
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

              <div className="flex items-center gap-1">
                <div
                  className="flex min-w-0 flex-1 items-center gap-0.5"
                  role="group"
                  aria-label={t('sidebar.filterType')}
                >
                  {BOT_TASK_TYPE_FILTERS.map((type) => (
                    <button
                      key={type}
                      type="button"
                      onClick={() => setTypeFilter(type)}
                      aria-pressed={typeFilter === type}
                      className={filterButtonClass(typeFilter === type)}
                    >
                      {type === 'all'
                        ? t('sidebar.filterAllCount', { count: totalTasks })
                        : t(`status.type.${type}`)}
                    </button>
                  ))}
                </div>

                <div className="w-20 shrink-0">
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <button
                        type="button"
                        aria-label={t('sidebar.filterStatus')}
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
                        >
                          {t(`status.task.${status}`)}
                        </DropdownMenuCheckboxItem>
                      ))}
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              </div>

              <button
                type="button"
                onClick={toggleIncludeArchived}
                aria-pressed={includeArchived}
                className={cn(
                  'flex items-center gap-1 self-start rounded px-1 py-0.5 text-[10px] font-medium transition-colors',
                  includeArchived
                    ? 'bg-accent text-foreground'
                    : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                )}
              >
                <Archive className="h-3 w-3" aria-hidden="true" />
                <span>{t(includeArchived ? 'sidebar.hideArchived' : 'sidebar.showArchived')}</span>
              </button>
            </div>
          )}

          {filteredTasks.length === 0 ? (
            <p className="px-2 py-1 text-[11px] text-muted-foreground">{t('sidebar.noTasks')}</p>
          ) : (
            visibleTasks.map((task) => {
              const taskActive = currentPathname === `/bots/${bot.id}/tasks/${task.id}` || activeTaskId === String(task.id);
              return (
                <Link
                  key={task.id}
                  to="/bots/$id/tasks/$taskId"
                  params={{ id: String(bot.id), taskId: String(task.id) }}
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
                  {task.task_type === 'terminal' && (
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
