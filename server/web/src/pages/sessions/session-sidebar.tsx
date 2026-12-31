import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useParams, useRouterState } from '@tanstack/react-router';
import { Plus, Search, Archive, LayoutDashboard, Inbox, PanelLeftClose, Loader2, ListChecks, Trash2, MoreHorizontal } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useQueries } from '@tanstack/react-query';
import { toast } from 'sonner';
import { cn } from '@/lib/utils';
import { useSessions, useMarkSessionDone, useSessionContentSearch } from '@/lib/hooks/use-sessions';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import { getProjectSessions } from '@/lib/api';
import { NewSessionDialog } from '@/components/dialogs/new-session-dialog';
import { ArchivedWorkspacesDialog } from '@/components/dialogs/archived-workspaces-dialog';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Checkbox } from '@/components/ui/checkbox';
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
import { useAuthStore } from '@/stores/auth-store';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { usePinnedWorkspacesStore } from '@/stores/pinned-workspaces-store';
import type { Session, Project } from '@/types/api';
import { PinnedZone } from './workspace-sidebar-pinned-zone';
import { PendingAuthZone } from './workspace-sidebar-pending-auth-zone';
import { PriorityZone } from './workspace-sidebar-priority-zone';
import { SessionVirtualList } from './workspace-sidebar-virtual-list';
import { buildDescendantMap } from './workspace-tree';
import type { SidebarSessionGroup } from './workspace-sidebar-rows';
import { BotSidebarSection } from '@/components/bots/bot-sidebar-section';

const SCOPE_STORAGE_KEY = 'workspaceSidebarScope';

const subgroupStorageKey = (projKey: string, groupKey: string) => `${projKey}::${groupKey}`;

const MIN_SIDEBAR_WIDTH = 200;
const MAX_SIDEBAR_WIDTH = 480;

export function SessionSidebar() {
  const { t } = useTranslation('sessions');
  const navigate = useNavigate();
  const sidebarWidth = useWorkspacePanelStore((s) => s.sidebarWidth);
  const setSidebarWidth = useWorkspacePanelStore((s) => s.setSidebarWidth);
  const toggleSidebar = useWorkspacePanelStore((s) => s.toggleSidebar);

  const dragStateRef = useRef<{ startX: number; startWidth: number } | null>(null);
  const [isDragging, setIsDragging] = useState(false);
  const handleResizeMouseDown = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      e.preventDefault();
      dragStateRef.current = { startX: e.clientX, startWidth: sidebarWidth };
      setIsDragging(true);
    },
    [sidebarWidth]
  );
  useEffect(() => {
    if (!isDragging) return;
    const onMove = (e: MouseEvent) => {
      const s = dragStateRef.current;
      if (!s) return;
      setSidebarWidth(s.startWidth + (e.clientX - s.startX));
    };
    const onUp = () => {
      dragStateRef.current = null;
      setIsDragging(false);
    };
    document.addEventListener('mousemove', onMove);
    document.addEventListener('mouseup', onUp);
    const prevCursor = document.body.style.cursor;
    const prevSelect = document.body.style.userSelect;
    document.body.style.cursor = 'col-resize';
    document.body.style.userSelect = 'none';
    return () => {
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
      document.body.style.cursor = prevCursor;
      document.body.style.userSelect = prevSelect;
    };
  }, [isDragging, setSidebarWidth]);

  // ====== 1. State: scope, search ======
  const [scope, setScope] = useState<'mine' | 'all'>(() => {
    try {
      const saved = localStorage.getItem(SCOPE_STORAGE_KEY);
      return saved === 'all' || saved === 'mine' ? saved : 'mine';
    } catch {
      return 'mine';
    }
  });
  const setScopePersist = useCallback((v: 'mine' | 'all') => {
    setScope(v);
    try {
      localStorage.setItem(SCOPE_STORAGE_KEY, v);
    } catch {
      /* private mode / quota — in-memory state still works */
    }
  }, []);

  const [search, setSearch] = useState('');
  const [debouncedSearch, setDebouncedSearch] = useState('');
  useEffect(() => {
    const id = setTimeout(() => setDebouncedSearch(search), 250);
    return () => clearTimeout(id);
  }, [search]);
  const { contentMatchIds, isSearching } = useSessionContentSearch(debouncedSearch);
  const [newSessionOpen, setNewSessionOpen] = useState(false);
  // Project pre-selected for the new-session dialog (set by a project header's
  // "+" shortcut; undefined = the dialog's own project picker).
  const [newSessionProjectId, setNewSessionProjectId] = useState<string | undefined>(undefined);
  const openNewSession = useCallback((projectId?: string) => {
    setNewSessionProjectId(projectId);
    setNewSessionOpen(true);
  }, []);
  const [archivedOpen, setArchivedOpen] = useState(false);
  const [selectMode, setSelectMode] = useState(false);

  // ====== 2. Data hooks ======
  const { sessions, isLoading, batchDeleteSessions, isBatchDeleting } = useSessions({
    createdBy: scope === 'mine' ? 'me' : 'all',
  });
  const { projects } = useProjectsWithStats('active,hidden');
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const loadPinnedForUser = usePinnedWorkspacesStore((s) => s.loadForUser);
  useEffect(() => {
    loadPinnedForUser(currentUserId);
  }, [currentUserId, loadPinnedForUser]);
  const { trigger: handleMarkDone, pendingIds } = useMarkSessionDone(scope);

  const params = useParams({ strict: false });
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const activeSessionId = pathname.startsWith('/sessions/')
    ? (params as Record<string, string | undefined>).sessionId
    : undefined;

  // ====== 3. Project sessions (GET /api/projects/:id/sessions grouped by Bot) ======
  const projectList = useMemo(
    () =>
      [...(projects ?? [])].sort((a, b) => a.name.localeCompare(b.name)),
    [projects],
  );
  const projectSessionQueries = useQueries({
    queries: projectList.map((p) => ({
      queryKey: ['project-sessions', String(p.id)],
      queryFn: () => getProjectSessions(p.id),
      staleTime: 15_000,
    })),
  });
  const projectSessionsLoaded = projectSessionQueries.some((q) => q.isSuccess);

  const projectEntries = useMemo(() => {
    return projectList.map((project, idx) => {
      const data = projectSessionQueries[idx]?.data;
      const ot = project.owner?.type ?? 'user';
      const oid = project.owner?.id ?? 0;
      const projKey = `${ot}:${oid}:${project.id}`;
      const groups: SidebarSessionGroup[] = (data?.groups ?? []).map((g) => ({
        key: g.bot_id != null ? `bot:${g.bot_id}` : 'plain',
        label:
          g.bot_id != null
            ? g.bot_name || `Bot #${g.bot_id}`
            : t('sidebar.noBotGroup'),
        botId: g.bot_id,
        sessions: g.sessions,
      }));
      // Bot groups first, plain (no-Bot) group last.
      groups.sort((a, b) => Number(b.botId != null) - Number(a.botId != null));
      return { projKey, project, groups };
    });
  }, [projectList, projectSessionQueries, t]);

  const query = search.trim().toLowerCase();
  const matchesSession = useCallback(
    (s: Session, projectName?: string) => {
      if (!query) return true;
      const title = (s.title || s.name || '').toLowerCase();
      if (title.includes(query)) return true;
      if (String(s.id).includes(query) || String(s.session_id).includes(query)) return true;
      if (contentMatchIds.has(String(s.id))) return true;
      if (projectName && projectName.toLowerCase().includes(query)) return true;
      return false;
    },
    [query, contentMatchIds],
  );

  const filteredProjectEntries = useMemo(() => {
    return projectEntries
      .map((entry) => {
        if (!query) return entry;
        const projectMatches = entry.project.name.toLowerCase().includes(query);
        const groups = entry.groups
          .map((g) => ({
            ...g,
            sessions: g.sessions.filter((s) =>
              projectMatches ||
              matchesSession(s, entry.project.name) ||
              g.label.toLowerCase().includes(query),
            ),
          }))
          .filter((g) => g.sessions.length > 0);
        return { ...entry, groups };
      })
      .filter((entry) => !query || entry.groups.length > 0);
  }, [projectEntries, query, matchesSession]);

  const groupsByProject = useMemo(() => {
    const m = new Map<string, SidebarSessionGroup[]>();
    for (const entry of filteredProjectEntries) m.set(entry.projKey, entry.groups);
    return m;
  }, [filteredProjectEntries]);

  const projectByKey = useMemo(() => {
    const m = new Map<string, Project>();
    for (const entry of projectEntries) m.set(entry.projKey, entry.project);
    return m;
  }, [projectEntries]);

  const getProjectForKey = useCallback(
    (projKey: string): Project => {
      const project = projectByKey.get(projKey);
      if (project) return project;
      return { id: -1, name: '(unknown)', description: null, status: 'active', color: null, created_at: '', updated_at: '' };
    },
    [projectByKey],
  );

  const orderedProjectKeys = useMemo(
    () => filteredProjectEntries.map((e) => e.projKey),
    [filteredProjectEntries],
  );

  // ====== 4. Top-level sessions (priority / pinned / pending-auth / batch) ======
  const filteredSessions = useMemo(() => {
    const list = sessions ?? [];
    return list.filter((s) => matchesSession(s, s.project_name));
  }, [sessions, matchesSession]);

  const projectKeyForWs = useCallback((ws: Session): string => {
    const ot = ws.project_owner_type ?? 'user';
    const oid = ws.project_owner_id ?? 0;
    if (!ws.project_name) return 'orphan:unknown';
    return `${ot}:${oid}:${ws.project_name}`;
  }, []);
  const projectsByKey = useMemo(() => {
    const m = new Map<string, Project>();
    for (const p of projects ?? []) {
      const ot = p.owner?.type ?? 'user';
      const oid = p.owner?.id ?? 0;
      m.set(`${ot}:${oid}:${p.name}`, p);
    }
    return m;
  }, [projects]);

  // ====== 5. Expansion state ======
  const storageNs = `u${currentUserId}`;
  const [projectExpansion, setProjectExpansion] = useState<Record<string, boolean>>(() => {
    try {
      const raw = localStorage.getItem(`sidebarProjectCollapse:${storageNs}`);
      return raw ? JSON.parse(raw) : {};
    } catch {
      return {};
    }
  });

  const activeProjectKey = useMemo(() => {
    if (!activeSessionId) return undefined;
    for (const entry of projectEntries) {
      for (const g of entry.groups) {
        if (g.sessions.some((s) => String(s.id) === String(activeSessionId))) {
          return entry.projKey;
        }
      }
    }
    return undefined;
  }, [projectEntries, activeSessionId]);

  const [parentCollapse, setParentCollapse] = useState<Record<string, boolean>>(() => {
    try {
      const raw = localStorage.getItem(`sidebarParentCollapse:${storageNs}`);
      return raw ? JSON.parse(raw) : {};
    } catch {
      return {};
    }
  });
  const isParentCollapsed = useCallback(
    (parentId: string) => !!parentCollapse[parentId],
    [parentCollapse]
  );
  const toggleParentCollapse = useCallback(
    (parentId: string) => {
      setParentCollapse((prev) => {
        const next = { ...prev, [parentId]: !prev[parentId] };
        try {
          localStorage.setItem(`sidebarParentCollapse:${storageNs}`, JSON.stringify(next));
        } catch {
          /* ignore */
        }
        return next;
      });
    },
    [storageNs]
  );

  const [subgroupCollapse, setSubgroupCollapse] = useState<Record<string, boolean>>(() => {
    try {
      const raw = localStorage.getItem(`sidebarSubgroupCollapse:${storageNs}`);
      return raw ? JSON.parse(raw) : {};
    } catch {
      return {};
    }
  });
  const isSubgroupCollapsed = useCallback(
    (projKey: string, groupKey: string) => {
      if (selectMode || query) return false;
      return !!subgroupCollapse[subgroupStorageKey(projKey, groupKey)];
    },
    [selectMode, query, subgroupCollapse]
  );
  const toggleSubgroupCollapse = useCallback(
    (projKey: string, groupKey: string) => {
      const k = subgroupStorageKey(projKey, groupKey);
      setSubgroupCollapse((prev) => {
        const next = { ...prev, [k]: !prev[k] };
        try {
          localStorage.setItem(`sidebarSubgroupCollapse:${storageNs}`, JSON.stringify(next));
        } catch {
          /* ignore */
        }
        return next;
      });
    },
    [storageNs]
  );

  const isProjectExpanded = useCallback(
    (projKey: string) => {
      if (selectMode) return true;
      if (query) return (groupsByProject.get(projKey) ?? []).length > 0;
      if (projKey in projectExpansion) return projectExpansion[projKey];
      return activeProjectKey === projKey && activeProjectKey !== undefined;
    },
    [selectMode, query, groupsByProject, projectExpansion, activeProjectKey]
  );

  const toggleProject = useCallback(
    (projKey: string) => {
      setProjectExpansion((prev) => {
        const curr = prev[projKey] ?? activeProjectKey === projKey;
        const next = { ...prev, [projKey]: !curr };
        try {
          localStorage.setItem(`sidebarProjectCollapse:${storageNs}`, JSON.stringify(next));
        } catch {
          /* ignore */
        }
        return next;
      });
    },
    [storageNs, activeProjectKey]
  );

  // ====== 6. Batch select / delete ======
  const [selected, setSelected] = useState<Set<number>>(() => new Set());
  const [force, setForce] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);

  const allProjectSessions = useMemo(() => {
    const out: Session[] = [];
    for (const entry of filteredProjectEntries) {
      for (const g of entry.groups) out.push(...g.sessions);
    }
    return out;
  }, [filteredProjectEntries]);

  const descendantMap = useMemo(() => buildDescendantMap(allProjectSessions), [allProjectSessions]);

  const exitSelect = useCallback(() => {
    setSelectMode(false);
    setSelected(new Set());
    setForce(false);
  }, []);

  const toggleSelect = useCallback(
    (id: string) => {
      const n = Number(id);
      setSelected((prev) => {
        const next = new Set(prev);
        const willSelect = !prev.has(n);
        const group = [n, ...(descendantMap.get(id) ?? []).map(Number)];
        for (const g of group) {
          if (willSelect) next.add(g);
          else next.delete(g);
        }
        return next;
      });
    },
    [descendantMap]
  );

  const handleBatchDelete = useCallback(async () => {
    try {
      const result = await batchDeleteSessions({
        ids: Array.from(selected).map(String),
        force,
      });
      if (result.accepted.length > 0) {
        toast.success(t('overview.batch.deleteStarted', { count: result.accepted.length }));
      }
      const changeSkips = result.skipped.filter((s) => s.reason === 'has_changes').length;
      if (changeSkips > 0) {
        toast.warning(t('overview.batch.skippedChanges', { count: changeSkips }));
      }
      const otherSkips = result.skipped.length - changeSkips;
      if (otherSkips > 0) {
        toast.message(t('overview.batch.skippedOther', { count: otherSkips }));
      }
      setConfirmOpen(false);
      exitSelect();
    } catch (e) {
      toast.error(
        t('overview.batch.deleteFailed', {
          message: e instanceof Error ? e.message : String(e),
        })
      );
    }
  }, [batchDeleteSessions, selected, force, t, exitSelect]);

  const scrollRef = useRef<HTMLDivElement>(null);

  // ====== 7. Render ======
  return (
    <aside
      className="relative border-r border-warm-border bg-warm-muted flex flex-col h-full shrink-0"
      style={{ width: sidebarWidth }}
    >
      <div className="flex h-10 shrink-0 items-center justify-between px-3 border-b">
        <span className="text-sm font-semibold text-foreground">{t('sidebar.title')}</span>
        <div className="flex items-center gap-1 text-muted-foreground">
          <button
            type="button"
            onClick={() => (selectMode ? exitSelect() : setSelectMode(true))}
            className={cn(
              'p-0.5 rounded transition-colors',
              selectMode
                ? 'bg-accent text-foreground'
                : 'hover:bg-accent hover:text-foreground'
            )}
            aria-pressed={selectMode}
            aria-label={t(selectMode ? 'overview.batch.exit' : 'overview.batch.enter')}
            title={t(selectMode ? 'overview.batch.exit' : 'overview.batch.enter')}
          >
            <ListChecks className="w-4 h-4" />
          </button>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className="p-0.5 rounded transition-colors hover:bg-accent hover:text-foreground"
                aria-label={t('common:actions.more')}
                title={t('common:actions.more')}
              >
                <MoreHorizontal className="w-4 h-4" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-44">
              <DropdownMenuItem
                className="gap-2"
                onSelect={() => navigate({ to: '/sessions/overview' })}
              >
                <LayoutDashboard className="w-4 h-4" />
                {t('sidebar.kanbanOverview')}
              </DropdownMenuItem>
              <DropdownMenuItem className="gap-2" onSelect={() => setArchivedOpen(true)}>
                <Archive className="w-4 h-4" />
                {t('sidebar.archived')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <button
            type="button"
            onClick={toggleSidebar}
            className="p-0.5 rounded hover:bg-accent hover:text-foreground transition-colors"
            aria-label={t('sidebar.collapse.fold')}
            title={t('sidebar.collapse.fold')}
          >
            <PanelLeftClose className="w-4 h-4" />
          </button>
        </div>
      </div>

      <div className="px-3 py-2 flex items-center gap-2 border-b">
        <div className="inline-flex shrink-0 bg-background border rounded-md p-0.5 text-[11px]">
          <button
            type="button"
            onClick={() => setScopePersist('mine')}
            className={cn(
              'px-2 py-1 rounded transition-colors',
              scope === 'mine' ? 'bg-accent text-foreground' : 'text-muted-foreground'
            )}
          >
            {t('sidebar.scope.mine')}
          </button>
          <button
            type="button"
            onClick={() => setScopePersist('all')}
            className={cn(
              'px-2 py-1 rounded transition-colors',
              scope === 'all' ? 'bg-accent text-foreground' : 'text-muted-foreground'
            )}
          >
            {t('sidebar.scope.all')}
          </button>
        </div>
        <div className="relative flex-1 min-w-0">
          <Search className="absolute left-2 top-1/2 -translate-y-1/2 w-3.5 h-3.5 text-muted-foreground" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t('sidebar.searchPlaceholder')}
            className="w-full bg-background border rounded-md text-xs pl-7 pr-7 py-1
                       placeholder:text-muted-foreground outline-none"
          />
          {isSearching && (
            <Loader2
              className="absolute right-2 top-1/2 -translate-y-1/2 w-3.5 h-3.5
                         text-muted-foreground animate-spin"
              aria-label={t('sidebar.search.searching')}
            />
          )}
        </div>
      </div>

      {selectMode && (
        <div className="px-3 py-2 border-b bg-muted/30 flex items-center justify-between gap-2">
          <span className="text-xs text-muted-foreground tabular-nums shrink-0">
            {t('overview.batch.selectedCount', { count: selected.size })}
          </span>
          <div className="flex items-center gap-2 min-w-0">
            <label className="flex items-center gap-1.5 text-[11px] text-muted-foreground cursor-pointer select-none">
              <Checkbox checked={force} onCheckedChange={(v) => setForce(v === true)} />
              {t('overview.batch.forceLabel')}
            </label>
            <Button
              variant="destructive"
              size="sm"
              className="h-7 px-2 text-xs gap-1 shrink-0"
              disabled={selected.size === 0 || isBatchDeleting}
              onClick={() => setConfirmOpen(true)}
            >
              <Trash2 className="w-3.5 h-3.5" aria-hidden />
              {t('overview.batch.deleteSelected', { count: selected.size })}
            </Button>
          </div>
        </div>
      )}

      <div ref={scrollRef} className="flex-1 min-h-0 overflow-y-auto">
        {!selectMode && (
          <>
            <PendingAuthZone
              workspaces={filteredSessions}
              projectsByKey={projectsByKey}
              projectKeyForWs={projectKeyForWs}
              activeWorkspaceId={activeSessionId}
            />
            <PinnedZone
              workspaces={filteredSessions}
              projectsByKey={projectsByKey}
              projectKeyForWs={projectKeyForWs}
              activeWorkspaceId={activeSessionId}
              isParentCollapsed={isParentCollapsed}
              onToggleParentCollapse={toggleParentCollapse}
            />
          </>
        )}

        {scope === 'mine' && !selectMode && (
          <PriorityZone
            workspaces={filteredSessions.filter((ws) => ws.status !== 'done' && ws.status !== 'archived')}
            projectsByKey={projectsByKey}
            projectKeyForWs={projectKeyForWs}
            activeWorkspaceId={activeSessionId}
            onMarkDone={handleMarkDone}
            pendingIds={pendingIds}
          />
        )}

        {!selectMode && <BotSidebarSection search={search} />}

        {isLoading ? (
          <div className="px-3 py-4 text-xs text-muted-foreground text-center">
            {t('common:actions.loading')}
          </div>
        ) : orderedProjectKeys.length === 0 ? (
          <div className="flex flex-col items-center justify-center px-4 py-10 text-center text-muted-foreground">
            <Inbox className="w-8 h-8 mb-2" />
            <span className="text-xs font-medium">
              {isSearching
                ? t('sidebar.search.searching')
                : search
                  ? t('sidebar.search.noMatch')
                  : projectSessionsLoaded && allProjectSessions.length === 0
                    ? t('sidebar.empty.noProjects')
                    : t('sidebar.empty.noProjects')}
            </span>
            {!search.trim() && !isSearching && (
              <>
                <p className="mt-1 text-[11px] leading-relaxed">
                  {t('sidebar.empty.startHint')}
                </p>
                <Button
                  type="button"
                  size="sm"
                  className="mt-3 gap-1"
                  onClick={() => openNewSession()}
                >
                  <Plus className="w-3.5 h-3.5" aria-hidden />
                  {t('sidebar.newWorkspace')}
                </Button>
              </>
            )}
          </div>
        ) : (
          <SessionVirtualList
            scrollRef={scrollRef}
            orderedProjectKeys={orderedProjectKeys}
            groupsByProject={groupsByProject}
            getProject={getProjectForKey}
            activeSessionId={activeSessionId}
            selectMode={selectMode}
            selectedIds={selected}
            onToggleSelect={toggleSelect}
            isProjectExpanded={isProjectExpanded}
            onToggleProjectExpand={toggleProject}
            onNewSessionInProject={(p) => openNewSession(String(p.id))}
            isParentCollapsed={isParentCollapsed}
            onToggleParentCollapse={toggleParentCollapse}
            isSubgroupCollapsed={isSubgroupCollapsed}
            onToggleSubgroupCollapse={toggleSubgroupCollapse}
          />
        )}
      </div>

      <NewSessionDialog
        open={newSessionOpen}
        onOpenChange={(o) => {
          setNewSessionOpen(o);
          if (!o) setNewSessionProjectId(undefined);
        }}
        defaultProjectId={newSessionProjectId}
        onCreated={(id) => navigate({ to: '/sessions/$sessionId', params: { sessionId: id } })}
      />
      <ArchivedWorkspacesDialog open={archivedOpen} onOpenChange={setArchivedOpen} />

      <AlertDialog
        open={confirmOpen}
        onOpenChange={(o) => {
          if (isBatchDeleting) return;
          setConfirmOpen(o);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t('overview.batch.confirmTitle', { count: selected.size })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {force
                ? t('overview.batch.confirmDescForce')
                : t('overview.batch.confirmDesc')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={isBatchDeleting}>
              {t('common:actions.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={isBatchDeleting}
              onClick={(e) => {
                e.preventDefault();
                void handleBatchDelete();
              }}
            >
              {isBatchDeleting
                ? t('common:actions.deleting')
                : t('overview.batch.confirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <div
        role="separator"
        aria-orientation="vertical"
        aria-label={t('sidebar.resize.handle')}
        aria-valuemin={MIN_SIDEBAR_WIDTH}
        aria-valuemax={MAX_SIDEBAR_WIDTH}
        aria-valuenow={sidebarWidth}
        onMouseDown={handleResizeMouseDown}
        className={cn(
          'absolute top-0 right-0 h-full w-1.5 -mr-0.5 cursor-col-resize',
          'hover:bg-info/30 active:bg-info/40 transition-colors',
          isDragging && 'bg-info/40'
        )}
      />
    </aside>
  );
}
