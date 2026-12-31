import { useMemo, useRef, useState, type FocusEvent, type MouseEvent, type ReactNode } from 'react';
import { useNavigate, useRouterState } from '@tanstack/react-router';
import {
  Check,
  Circle,
  CircleDashed,
  CircleSlash,
  Clock,
  Folder,
  House,
  Loader2,
  MinusCircle,
  PanelLeftOpen,
  XCircle,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { useBots } from '@/lib/hooks/use-bots';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import { useSessions } from '@/lib/hooks/use-sessions';
import { BotAvatar } from '@/components/bots/bot-badge';
import { getProjectColorStyles } from '@/lib/project-color';
import { sortTasksByRecentActivity } from '@/lib/bot-utils';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import type { Project, Session } from '@/types/api';

type HoveredEntry = { kind: 'bot'; id: number } | { kind: 'project'; id: number };

function isInside(container: Node | null | undefined, target: EventTarget | null): boolean {
  return !!container && target instanceof Node && container.contains(target);
}

function SessionStatusIcon({ status }: { status: string }) {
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
    >
      {icon}
    </span>
  );
}

function CollapsedSessionRow({ session, onOpen }: { session: Session; onOpen: () => void }) {
  const title = session.title || session.name || `#${session.id}`;
  return (
    <button
      type="button"
      onClick={onOpen}
      data-testid={`collapsed-session-row-${session.id}`}
      title={`#${session.id} ${title}`}
      className="flex w-full items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-xs transition-colors hover:bg-accent"
    >
      <SessionStatusIcon status={session.status} />
      <span className="shrink-0 text-[11px] font-medium tabular-nums text-muted-foreground">
        #{session.id}
      </span>
      <span className="min-w-0 flex-1 truncate text-foreground">{title}</span>
    </button>
  );
}

function groupSessions(
  sessions: readonly Session[],
  key: (session: Session) => number | null,
): Map<number, Session[]> {
  const map = new Map<number, Session[]>();
  for (const session of sessions) {
    if (session.kind === 'main') continue;
    const id = key(session);
    if (id == null) continue;
    const list = map.get(id);
    if (list) list.push(session);
    else map.set(id, [session]);
  }
  for (const [id, list] of map) map.set(id, sortTasksByRecentActivity(list));
  return map;
}

/** Narrow rail shown when the session sidebar is collapsed. Lists every Bot
 *  and project icon; hovering or focusing an icon opens its task list on the
 *  right without forcing the user to reopen the full sidebar. */
export function CollapsedSidebarRail() {
  const { t } = useTranslation('sessions');
  const { t: tBots } = useTranslation('bots');
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const toggleSidebar = useWorkspacePanelStore((s) => s.toggleSidebar);
  const { data: bots } = useBots();
  const { projects } = useProjectsWithStats('active,hidden');
  const { sessions } = useSessions();

  const [hovered, setHovered] = useState<HoveredEntry | null>(null);
  const [popoverTop, setPopoverTop] = useState(0);
  const railRef = useRef<HTMLDivElement>(null);
  const popoverRef = useRef<HTMLDivElement>(null);
  const activeItemRef = useRef<HTMLDivElement>(null);

  const botList = useMemo(() => bots ?? [], [bots]);
  const projectList = useMemo(
    () => [...(projects ?? [])].sort((a, b) => a.name.localeCompare(b.name)),
    [projects],
  );

  const activeBotId = useMemo(() => {
    const m = pathname.match(/^\/bots\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const activeProjectId = useMemo(() => {
    const m = pathname.match(/^\/projects\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const sessionsByBot = useMemo(
    () => groupSessions(sessions ?? [], (s) => s.bot_id),
    [sessions],
  );
  const sessionsByProject = useMemo(
    () => groupSessions(sessions ?? [], (s) => s.project_id),
    [sessions],
  );

  const hoveredBot =
    hovered?.kind === 'bot' ? botList.find((b) => b.id === hovered.id) ?? null : null;
  const hoveredProject: Project | null =
    hovered?.kind === 'project' ? projectList.find((p) => p.id === hovered.id) ?? null : null;

  const closePopover = () => {
    activeItemRef.current = null;
    setHovered(null);
  };

  const openPopover = (entry: HoveredEntry, item: HTMLDivElement | null) => {
    if (!item) return;
    activeItemRef.current = item;
    const rail = railRef.current;
    if (rail) {
      const railRect = rail.getBoundingClientRect();
      const itemRect = item.getBoundingClientRect();
      setPopoverTop(Math.max(0, itemRect.top - railRect.top));
    }
    setHovered(entry);
  };

  const itemHandlers = (entry: HoveredEntry) => ({
    onMouseEnter: (e: MouseEvent<HTMLDivElement>) => openPopover(entry, e.currentTarget),
    onMouseLeave: (e: MouseEvent<HTMLDivElement>) => {
      if (isInside(popoverRef.current, e.relatedTarget)) return;
      closePopover();
    },
    onFocus: (e: FocusEvent<HTMLDivElement>) => openPopover(entry, e.currentTarget),
    onBlur: (e: FocusEvent<HTMLDivElement>) => {
      if (
        isInside(popoverRef.current, e.relatedTarget) ||
        isInside(e.currentTarget, e.relatedTarget)
      ) {
        return;
      }
      closePopover();
    },
  });

  const handlePopoverMouseLeave = (e: MouseEvent<HTMLDivElement>) => {
    if (isInside(activeItemRef.current, e.relatedTarget)) return;
    closePopover();
  };

  const goBot = (id: number) => {
    closePopover();
    navigate({ to: '/bots/$id', params: { id: String(id) } });
  };

  const goProject = (id: number) => {
    closePopover();
    navigate({ to: '/projects/$id', params: { id: String(id) } });
  };

  const goSession = (session: Session) => {
    closePopover();
    navigate({ to: '/sessions/$sessionId', params: { sessionId: String(session.id) } });
  };

  const botSessions = hoveredBot ? sessionsByBot.get(hoveredBot.id) ?? [] : [];
  const projectSessions = hoveredProject ? sessionsByProject.get(hoveredProject.id) ?? [] : [];
  const hoveredProjectStyles = getProjectColorStyles(hoveredProject?.color);

  return (
    <div
      ref={railRef}
      data-testid="collapsed-sidebar-rail"
      className="relative flex w-9 shrink-0 flex-col items-center gap-1 border-r border-warm-border bg-warm-muted py-2"
    >
      <button
        type="button"
        onClick={toggleSidebar}
        aria-label={t('sidebar.collapse.expand')}
        title={t('sidebar.collapse.expand')}
        className="grid h-7 w-7 shrink-0 place-items-center rounded text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
      >
        <PanelLeftOpen className="w-4 h-4" />
      </button>

      <div
        data-testid="collapsed-sidebar-icons"
        className="flex min-h-0 w-full flex-1 flex-col items-center gap-1 overflow-y-auto py-1"
      >
        {botList.map((bot) => {
          const isActive = activeBotId === String(bot.id);
          return (
            <div
              key={`bot-${bot.id}`}
              data-testid={`collapsed-bot-item-${bot.id}`}
              className="relative flex w-full shrink-0 items-center justify-center"
              {...itemHandlers({ kind: 'bot', id: bot.id })}
            >
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={() => goBot(bot.id)}
                aria-label={bot.name}
                title={bot.name}
                aria-current={isActive ? 'page' : undefined}
                data-active={isActive ? 'true' : undefined}
                data-testid={`collapsed-bot-entry-${bot.id}`}
                className={cn(
                  'h-7 w-7 shrink-0 rounded',
                  isActive
                    ? 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
                    : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                )}
              >
                <BotAvatar bot={bot} className="h-5 w-5" />
              </Button>
            </div>
          );
        })}

        {botList.length > 0 && projectList.length > 0 && (
          <div
            className="my-0.5 h-px w-5 shrink-0 bg-border"
            aria-hidden="true"
            data-testid="collapsed-sidebar-divider"
          />
        )}

        {projectList.map((project) => {
          const isActive = activeProjectId === String(project.id);
          const pcs = getProjectColorStyles(project.color);
          return (
            <div
              key={`project-${project.id}`}
              data-testid={`collapsed-project-item-${project.id}`}
              className="relative flex w-full shrink-0 items-center justify-center"
              {...itemHandlers({ kind: 'project', id: project.id })}
            >
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={() => goProject(project.id)}
                aria-label={project.name}
                title={project.name}
                aria-current={isActive ? 'page' : undefined}
                data-active={isActive ? 'true' : undefined}
                data-testid={`collapsed-project-entry-${project.id}`}
                className={cn(
                  'h-7 w-7 shrink-0 rounded',
                  isActive ? 'bg-brand-soft hover:bg-brand-soft' : 'hover:bg-accent',
                )}
              >
                <Folder className={cn('h-4 w-4', pcs.text)} aria-hidden="true" />
              </Button>
            </div>
          );
        })}
      </div>

      {hoveredBot && (
        <div
          ref={popoverRef}
          role="dialog"
          aria-label={hoveredBot.name}
          data-testid={`collapsed-bot-popover-${hoveredBot.id}`}
          onMouseLeave={handlePopoverMouseLeave}
          style={{ top: popoverTop }}
          className="absolute left-full top-0 z-50 w-56 max-h-[70vh] overflow-y-auto rounded-md border border-warm-border bg-popover p-2 shadow-lg"
        >
          <div className="mb-1 flex items-center gap-1.5 px-1">
            <BotAvatar bot={hoveredBot} className="h-5 w-5" />
            <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
              {hoveredBot.name}
            </span>
          </div>
          <button
            type="button"
            onClick={() => goBot(hoveredBot.id)}
            data-testid="collapsed-bot-main-entry"
            className="flex w-full items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-xs text-foreground transition-colors hover:bg-accent"
          >
            <House className="h-3 w-3 shrink-0" aria-hidden="true" />
            <span className="truncate">{tBots('sidebar.mainConversation')}</span>
          </button>
          {botSessions.length === 0 ? (
            <p className="px-1.5 py-1 text-[11px] text-muted-foreground">
              {tBots('sidebar.noTasks')}
            </p>
          ) : (
            <div className="mt-1 flex flex-col gap-0.5">
              {botSessions.map((session) => (
                <CollapsedSessionRow
                  key={session.id}
                  session={session}
                  onOpen={() => goSession(session)}
                />
              ))}
            </div>
          )}
        </div>
      )}

      {hoveredProject && (
        <div
          ref={popoverRef}
          role="dialog"
          aria-label={hoveredProject.name}
          data-testid={`collapsed-project-popover-${hoveredProject.id}`}
          onMouseLeave={handlePopoverMouseLeave}
          style={{ top: popoverTop }}
          className="absolute left-full top-0 z-50 w-56 max-h-[70vh] overflow-y-auto rounded-md border border-warm-border bg-popover p-2 shadow-lg"
        >
          <div className="mb-1 flex items-center gap-1.5 px-1">
            <Folder
              className={cn('h-3.5 w-3.5 shrink-0', hoveredProjectStyles.text)}
              aria-hidden="true"
            />
            <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
              {hoveredProject.name}
            </span>
          </div>
          {projectSessions.length === 0 ? (
            <p className="px-1.5 py-1 text-[11px] text-muted-foreground">
              {tBots('sidebar.noTasks')}
            </p>
          ) : (
            <div className="flex flex-col gap-0.5">
              {projectSessions.map((session) => (
                <CollapsedSessionRow
                  key={session.id}
                  session={session}
                  onOpen={() => goSession(session)}
                />
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
