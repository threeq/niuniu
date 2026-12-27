import { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useRouterState } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import {
  Archive,
  Bot as BotIcon,
  ChevronDown,
  ChevronRight,
  MessagesSquare,
  Pencil,
  Plus,
} from 'lucide-react';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useBotTasks, useBots } from '@/lib/hooks/use-bots';
import { groupByOwner } from '@/lib/owner-group';
import { OwnerGroupSection } from '@/components/shared/owner-group-section';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import {
  BOT_TASK_STATUS_FILTERS,
  BOT_TASK_TYPE_FILTERS,
  botOwnerRef,
  filterBotTasks,
  type BotTaskStatusFilter,
  type BotTaskTypeFilter,
} from '@/lib/bot-utils';
import { BotAvatar, BotStatusBadge, BotTaskChangesBadge, BotTaskStatusBadge, BotTaskTypeBadge } from './bot-badge';
import { BotFormDialog } from './bot-form-dialog';
import { CreateBotTaskDialog } from './create-bot-task-dialog';
import type { Bot, BotTaskType } from '@/types/bot';

interface BotTaskFilterState {
  typeFilter: BotTaskTypeFilter;
  statusFilters: BotTaskStatusFilter[];
  includeArchived: boolean;
}

function botTaskFilterStorageKey(botId: number): string {
  return `niuniu.botSidebarTaskFilters.v1:${botId}`;
}

function loadBotTaskFilters(botId: number): BotTaskFilterState {
  const fallback: BotTaskFilterState = {
    typeFilter: 'all',
    statusFilters: [],
    includeArchived: false,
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
    return { typeFilter, statusFilters, includeArchived };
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
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const [sectionCollapsed, setSectionCollapsed] = useState(false);
  const [botExpansion, setBotExpansion] = useState<Record<string, boolean>>({});
  const [createOpen, setCreateOpen] = useState(false);
  const [editBot, setEditBot] = useState<Bot | null>(null);
  const [createTaskState, setCreateTaskState] = useState<{ bot: Bot; type: BotTaskType } | null>(null);

  const activeBotId = useMemo(() => {
    const m = pathname.match(/^\/bots\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const list = bots ?? [];
  const query = search.trim().toLowerCase();
  const visibleBots = query
    ? list.filter(
        (bot) =>
          bot.name.toLowerCase().includes(query) ||
          (bot.description ?? '').toLowerCase().includes(query),
      )
    : list;

  const ownerGroups = useMemo(
    () =>
      myOrgs.length === 0
        ? null
        : groupByOwner(
            visibleBots.map((bot) => ({ bot, owner: botOwnerRef(bot) })),
            currentUserId,
            myOrgs,
          ),
    [visibleBots, currentUserId, myOrgs],
  );

  const isBotExpanded = (botId: number) => {
    const key = String(botId);
    if (key in botExpansion) return botExpansion[key];
    return true;
  };

  const toggleBot = (botId: number) => {
    setBotExpansion((prev) => {
      const key = String(botId);
      const current = key in prev ? prev[key] : true;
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

interface BotSidebarItemProps {
  bot: Bot;
  expanded: boolean;
  activeBotId: string | null;
  currentPathname: string;
  search: string;
  onToggle: () => void;
  onEdit: () => void;
  onNewTask: (type: BotTaskType) => void;
}

function BotSidebarItem({
  bot,
  expanded,
  activeBotId,
  currentPathname,
  search,
  onToggle,
  onEdit,
  onNewTask,
}: BotSidebarItemProps) {
  const { t } = useTranslation('bots');
  const initialFilters = useMemo(() => loadBotTaskFilters(bot.id), [bot.id]);
  const [typeFilter, setTypeFilter] = useState<BotTaskTypeFilter>(initialFilters.typeFilter);
  const [statusFilters, setStatusFilters] = useState<BotTaskStatusFilter[]>(
    initialFilters.statusFilters,
  );
  const [includeArchived, setIncludeArchived] = useState(initialFilters.includeArchived);
  useEffect(() => {
    saveBotTaskFilters(bot.id, { typeFilter, statusFilters, includeArchived });
  }, [bot.id, typeFilter, statusFilters, includeArchived]);
  const { data: tasks } = useBotTasks(bot.id, { includeArchived });

  const query = search.trim().toLowerCase();
  const filteredTasks = useMemo(() => {
    const list = filterBotTasks(tasks ?? [], typeFilter, statusFilters);
    if (!query) return list;
    return list.filter((task) => task.title.toLowerCase().includes(query));
  }, [tasks, typeFilter, statusFilters, query]);

  const isMainActive = currentPathname === `/bots/${bot.id}`;
  const totalTasks = (tasks ?? []).filter((task) => task.status !== 'archived').length;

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
      <div className="group flex items-center gap-1 rounded-md px-1 py-1 transition-colors hover:bg-accent">
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={expanded}
          aria-label={t(expanded ? 'sidebar.collapse' : 'sidebar.expand')}
          className="shrink-0 rounded p-0.5 text-muted-foreground hover:text-foreground"
        >
          {expanded ? (
            <ChevronDown className="h-3 w-3" aria-hidden="true" />
          ) : (
            <ChevronRight className="h-3 w-3" aria-hidden="true" />
          )}
        </button>
        <BotAvatar bot={bot} />
        <Link
          to="/bots/$id"
          params={{ id: String(bot.id) }}
          className={cn(
            'min-w-0 flex-1 truncate text-sm font-medium',
            activeBotId === String(bot.id) ? 'text-brand' : 'text-foreground',
          )}
          title={bot.name}
        >
          {bot.name}
        </Link>
        {bot.status !== 'active' && <BotStatusBadge status={bot.status} />}
        {expanded && (
          <Link
            to="/bots/$id"
            params={{ id: String(bot.id) }}
            className={cn(
              'flex shrink-0 items-center gap-1 whitespace-nowrap rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors',
              isMainActive
                ? 'bg-brand-soft text-brand'
                : 'text-muted-foreground hover:bg-accent hover:text-foreground',
            )}
          >
            <MessagesSquare className="h-3 w-3 shrink-0" aria-hidden="true" />
            <span>{t('sidebar.mainConversation')}</span>
          </Link>
        )}
        <button
          type="button"
          onClick={() => {
            setIncludeArchived((prev) => {
              if (prev) {
                setStatusFilters((current) => current.filter((s) => s !== 'archived'));
              }
              return !prev;
            });
          }}
          aria-pressed={includeArchived}
          aria-label={t(includeArchived ? 'sidebar.hideArchived' : 'sidebar.showArchived')}
          title={t(includeArchived ? 'sidebar.hideArchived' : 'sidebar.showArchived')}
          className={cn(
            'shrink-0 rounded p-0.5 transition-colors',
            includeArchived
              ? 'bg-accent text-foreground'
              : 'text-muted-foreground hover:bg-accent hover:text-foreground',
          )}
        >
          <Archive className="h-3 w-3" aria-hidden="true" />
        </button>
        <button
          type="button"
          onClick={() => onNewTask('agent')}
          aria-label={t('sidebar.newTask')}
          title={t('sidebar.newTask')}
          className="shrink-0 rounded p-0.5 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
        >
          <Plus className="h-3 w-3" aria-hidden="true" />
        </button>
        <button
          type="button"
          onClick={onEdit}
          aria-label={t('sidebar.editBot')}
          title={t('sidebar.editBot')}
          className="shrink-0 rounded p-0.5 text-muted-foreground transition-colors hover:text-foreground"
        >
          <Pencil className="h-3 w-3" aria-hidden="true" />
        </button>
      </div>

      {expanded && (
        <div className="mt-1 flex flex-col gap-1">
          <div className="ml-3 flex flex-col gap-1 border-l border-warm-border pl-2.5">
            <div className="flex items-center gap-1 px-1.5">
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

            {filteredTasks.length === 0 ? (
              <p className="px-2 py-1 text-[11px] text-muted-foreground">{t('sidebar.noTasks')}</p>
            ) : (
              <div className="flex flex-col gap-0.5">
                {filteredTasks.map((task) => (
                  <Link
                    key={task.id}
                    to="/bots/$id/tasks/$taskId"
                    params={{ id: String(bot.id), taskId: String(task.id) }}
                    className={cn(
                      'flex flex-col gap-0.5 rounded-md px-2 py-1 transition-colors hover:bg-accent',
                      currentPathname === `/bots/${bot.id}/tasks/${task.id}` && 'bg-accent',
                    )}
                  >
                    <span className="flex min-w-0 items-center gap-1">
                      <BotTaskTypeBadge type={task.task_type} />
                      <span className="min-w-0 flex-1 truncate text-xs text-foreground">
                        {task.title}
                      </span>
                    </span>
                    <span className="flex items-center gap-1 pl-0.5">
                      <BotTaskStatusBadge status={task.status} />
                      <BotTaskChangesBadge count={task.changes_count} />
                      <span className="truncate text-[10px] text-muted-foreground">
                        {new Date(task.last_activity_at).toLocaleDateString()}
                      </span>
                    </span>
                  </Link>
                ))}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
