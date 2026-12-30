import { Link, useNavigate, useRouterState } from '@tanstack/react-router';
import {
  BarChart3,
  Bell,
  BookOpen,
  FolderKanban,
  GitBranch,
  Inbox,
  LogOut,
  MessageSquare,
  Settings,
  User,
  Zap,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { cn } from '@/lib/utils';
import { IME_BRAND_FOCUS_ID } from '@/lib/ime-caret-fix';
import { useWorkspaces } from '@/lib/hooks/use-workspaces';
import { useAuthStore } from '@/stores/auth-store';
import { usePermissionPendingTotal } from '@/stores/notification-ws-store';
import { listDashboards } from '@/lib/dashboards-api';
import { intakeApi } from '@/lib/intake-api';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { ThemeToggle } from './theme-toggle';

// Primary workspace loop only. Scenes and the agent registry moved into
// Settings (they are low-frequency configuration, not daily destinations).
const navLinks = [
  { to: '/workspaces', labelKey: 'menu.workspaces', icon: MessageSquare },
  { to: '/projects', labelKey: 'menu.projects', icon: FolderKanban },
  { to: '/intake', labelKey: 'menu.intake', icon: Inbox },
  { to: '/repositories', labelKey: 'menu.repositories', icon: GitBranch },
  { to: '/knowledge-bases', labelKey: 'menu.knowledgeBases', icon: BookOpen },
] as const;

function isPathActive(currentPath: string, to: string): boolean {
  return currentPath === to || currentPath.startsWith(to + '/');
}

function initialsOf(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return '';
  const parts = trimmed.split(/\s+/).filter(Boolean);
  if (parts.length > 1) {
    return parts
      .slice(0, 2)
      .map((p) => Array.from(p)[0] ?? '')
      .join('')
      .toUpperCase();
  }
  const chars = Array.from(trimmed);
  return (chars.length > 1 && /^[\x20-\x7e]+$/.test(trimmed)
    ? chars.slice(0, 2).join('')
    : chars.slice(0, 1).join('')
  ).toUpperCase();
}

const railItemClass = (active: boolean, tone: 'default' | 'info' = 'default') =>
  cn(
    'relative flex h-10 w-10 shrink-0 items-center justify-center rounded-md transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-warm-muted',
    tone === 'info'
      ? active
        ? 'bg-info/15 text-info'
        : 'text-info hover:bg-info/10'
      : active
        ? 'bg-brand-soft text-brand'
        : 'text-muted-foreground hover:bg-accent hover:text-foreground',
  );

export function GlobalRail() {
  const { t } = useTranslation('nav');
  const { t: tWs } = useTranslation('workspaces');
  const { t: tDash } = useTranslation('dashboards');
  const routerState = useRouterState();
  const currentPath = routerState.location.pathname;
  const { workspaces } = useWorkspaces();
  const { user, isAuthenticated, logout } = useAuthStore();
  const navigate = useNavigate();
  const pendingPermTotal = usePermissionPendingTotal();

  // The "数据看板" entry only appears once the user has pinned at least one
  // chart (i.e. has >=1 dashboard). The query is invalidated on pin, so the
  // entry surfaces immediately after the first pin. (plan task E5 step 2)
  const { data: dashboards } = useQuery({
    queryKey: ['dashboards'],
    queryFn: listDashboards,
    staleTime: 30_000,
  });
  const showDashboards = (dashboards?.length ?? 0) > 0;

  // Task-suggestion queue: the entry exists only while there is something to
  // review. Polling keeps it appearing on its own when a new message is filed;
  // accept/ignore/delete invalidate the count so it disappears immediately
  // once the queue is emptied.
  const { data: intakePending = 0 } = useQuery({
    queryKey: ['intake-pending-count'],
    queryFn: intakeApi.pendingCount,
    refetchInterval: 30_000,
    staleTime: 15_000,
  });
  const visibleNavLinks = navLinks.filter(
    (link) => link.to !== '/intake' || intakePending > 0,
  );

  function handleLogout() {
    const refreshToken = useAuthStore.getState().refreshToken;
    if (refreshToken) {
      fetch('/api/auth/logout', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refresh_token: refreshToken }),
      }).catch(() => {});
    }
    logout();
    navigate({ to: '/login' });
  }

  const activeStatuses = ['attention', 'needs_review', 'created', 'running'];
  const activeWorkspaces = (workspaces ?? []).filter((ws) =>
    activeStatuses.includes(ws.status)
  );
  const activeCount = activeWorkspaces.length;

  // Badge color priority: attention > needs_review > running > default
  // Each option bundles background + text color for WCAG AA compliance.
  // amber requires dark text (text-white on amber fails AA ~2:1).
  const badgeClass = activeWorkspaces.some((ws) => ws.status === 'attention')
    ? 'bg-red-500 text-white dark:bg-red-400 dark:text-white'
    : activeWorkspaces.some((ws) => ws.status === 'needs_review' || ws.status === 'created')
      ? 'bg-amber-500 text-neutral-950 dark:bg-amber-400 dark:text-neutral-950'
      : activeWorkspaces.some((ws) => ws.status === 'running')
        ? 'bg-emerald-500 text-white dark:bg-emerald-400 dark:text-neutral-950'
        : 'bg-emerald-500 text-white dark:bg-emerald-400 dark:text-neutral-950';

  const workspacesName = t('menu.workspaces');
  const workspacesTooltip =
    activeCount > 0 && pendingPermTotal > 0
      ? t('rail.tooltip.activeAndPending', {
          name: workspacesName,
          active: activeCount,
          pending: pendingPermTotal,
        })
      : activeCount > 0
        ? t('rail.tooltip.active', { name: workspacesName, count: activeCount })
        : pendingPermTotal > 0
          ? t('rail.tooltip.pending', { name: workspacesName, count: pendingPermTotal })
          : workspacesName;

  const intakeName = t('menu.intake');
  const intakeTooltip =
    intakePending > 0
      ? t('rail.tooltip.intake', { name: intakeName, count: intakePending })
      : intakeName;

  const displayName = user ? user.display_name || user.username : '';

  return (
    <aside
      data-testid="app-rail"
      className="flex w-12 shrink-0 flex-col items-center border-r border-warm-border bg-warm-muted"
    >
      <TooltipProvider delayDuration={150}>
        {/* tabIndex=-1: programmatically focusable only — the IME caret fix
            parks focus here on window reactivation (see lib/ime-caret-fix.ts). */}
        <div className="flex h-12 w-full shrink-0 items-center justify-center border-b border-warm-border">
          <Tooltip>
            <TooltipTrigger asChild>
              <Link
                to="/workspaces"
                aria-label={t('rail.home')}
                className="flex h-10 w-10 items-center justify-center rounded-md transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-warm-muted"
              >
                <span
                  id={IME_BRAND_FOCUS_ID}
                  tabIndex={-1}
                  className="flex items-center justify-center outline-none"
                >
                  <img src="/favicon.svg" alt="" aria-hidden className="h-6 w-6 dark:hidden" />
                  <img src="/favicon-dark.svg" alt="" aria-hidden className="hidden h-6 w-6 dark:block" />
                </span>
              </Link>
            </TooltipTrigger>
            <TooltipContent side="right" sideOffset={8} className="text-xs">
              {t('rail.home')}
            </TooltipContent>
          </Tooltip>
        </div>

        <nav
          aria-label={t('rail.navigation')}
          className="flex min-h-0 flex-1 flex-col items-center gap-1 overflow-y-auto px-1 py-2"
        >
          {visibleNavLinks.map(({ to, labelKey, icon: Icon }) => {
            const isActive = isPathActive(currentPath, to);
            const showBadge = to === '/workspaces' && activeCount > 0;
            const showPermBell = to === '/workspaces' && pendingPermTotal > 0;
            const showIntakeBadge = to === '/intake' && intakePending > 0;
            const tooltipText =
              to === '/workspaces'
                ? workspacesTooltip
                : to === '/intake'
                  ? intakeTooltip
                  : t(labelKey);
            return (
              <Tooltip key={to}>
                <TooltipTrigger asChild>
                  <Link
                    to={to}
                    aria-label={tooltipText}
                    aria-current={isActive ? 'page' : undefined}
                    className={railItemClass(isActive)}
                  >
                    <Icon className="h-5 w-5" aria-hidden />
                    {showBadge && (
                      <span
                        data-testid="rail-workspaces-count"
                        className={cn(
                          'absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full px-1 text-[10px] font-semibold tabular-nums',
                          badgeClass
                        )}
                      >
                        {activeCount}
                      </span>
                    )}
                    {showPermBell && (
                      <span
                        data-testid="rail-permission-pending"
                        className="absolute -bottom-0.5 right-0 flex h-4 items-center gap-0.5 rounded-full bg-amber-500 px-1 text-[10px] font-semibold tabular-nums text-neutral-950 dark:bg-amber-400 dark:text-neutral-950"
                        title={tWs('permission.indicator.pendingCount', { count: pendingPermTotal })}
                        aria-label={tWs('permission.indicator.pendingCount', { count: pendingPermTotal })}
                      >
                        <Bell className="h-2.5 w-2.5" aria-hidden />
                        {pendingPermTotal}
                      </span>
                    )}
                    {showIntakeBadge && (
                      <span
                        data-testid="rail-intake-count"
                        className="absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-red-500 px-1 text-[10px] font-semibold tabular-nums text-white dark:bg-red-400 dark:text-white"
                        title={t('menu.intakeBadge', { count: intakePending })}
                        aria-label={t('menu.intakeBadge', { count: intakePending })}
                      >
                        {intakePending}
                      </span>
                    )}
                  </Link>
                </TooltipTrigger>
                <TooltipContent side="right" sideOffset={8} className="text-xs">
                  {tooltipText}
                </TooltipContent>
              </Tooltip>
            );
          })}
          {showDashboards && (
            <Tooltip>
              <TooltipTrigger asChild>
                <Link
                  to="/dashboards"
                  aria-label={tDash('nav.dashboards')}
                  aria-current={
                    isPathActive(currentPath, '/dashboards') ? 'page' : undefined
                  }
                  className={railItemClass(isPathActive(currentPath, '/dashboards'))}
                >
                  <BarChart3 className="h-5 w-5" aria-hidden />
                </Link>
              </TooltipTrigger>
              <TooltipContent side="right" sideOffset={8} className="text-xs">
                {tDash('nav.dashboards')}
              </TooltipContent>
            </Tooltip>
          )}
        </nav>

        <div className="flex shrink-0 flex-col items-center gap-1 border-t border-warm-border px-1 py-2">
          <Tooltip>
            <TooltipTrigger asChild>
              <Link
                to="/schedules"
                aria-label={t('actions.autoAi')}
                aria-current={
                  isPathActive(currentPath, '/schedules') ? 'page' : undefined
                }
                className={railItemClass(isPathActive(currentPath, '/schedules'), 'info')}
              >
                <Zap className="h-5 w-5" aria-hidden />
              </Link>
            </TooltipTrigger>
            <TooltipContent side="right" sideOffset={8} className="text-xs">
              {t('actions.autoAi')}
            </TooltipContent>
          </Tooltip>
          <ThemeToggle tooltip={t('theme.toggle')} />
          <Tooltip>
            <TooltipTrigger asChild>
              <Link
                to="/settings"
                aria-label={t('actions.settings')}
                aria-current={
                  isPathActive(currentPath, '/settings') ? 'page' : undefined
                }
                className={railItemClass(isPathActive(currentPath, '/settings'))}
              >
                <Settings className="h-5 w-5" aria-hidden />
              </Link>
            </TooltipTrigger>
            <TooltipContent side="right" sideOffset={8} className="text-xs">
              {t('actions.settings')}
            </TooltipContent>
          </Tooltip>
          {isAuthenticated && user && (
            <DropdownMenu>
              <Tooltip>
                <TooltipTrigger asChild>
                  <DropdownMenuTrigger asChild>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={t('rail.account')}
                      className="h-10 w-10 rounded-md text-xs font-semibold text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-warm-muted"
                    >
                      {displayName ? (
                        <span aria-hidden>{initialsOf(displayName)}</span>
                      ) : (
                        <User className="h-5 w-5" aria-hidden />
                      )}
                    </Button>
                  </DropdownMenuTrigger>
                </TooltipTrigger>
                <TooltipContent side="right" sideOffset={8} className="text-xs">
                  {displayName || t('rail.account')}
                </TooltipContent>
              </Tooltip>
              <DropdownMenuContent side="right" align="end" className="min-w-[160px]">
                <DropdownMenuLabel className="truncate text-xs font-normal text-muted-foreground">
                  {displayName}
                </DropdownMenuLabel>
                <DropdownMenuSeparator />
                <DropdownMenuItem onClick={handleLogout}>
                  <LogOut className="mr-2 h-4 w-4" aria-hidden />
                  {t('actions.logout')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      </TooltipProvider>
    </aside>
  );
}
