import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Group, Panel, Separator } from 'react-resizable-panels';
import { useTranslation } from 'react-i18next';
import { ChevronLeft, LayoutGrid, ListTodo, TerminalSquare, X } from 'lucide-react';
import { getSession } from '@/lib/api';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet';
import { useIsMobile } from '@/hooks/use-media-query';
import type { Session } from '@/types/api';
import { useWorkspacePanelStore, type PanelId } from '@/stores/workspace-panel-store';
import { useAgentSSEStore } from '@/stores/agent-sse-store';
import { useAppStore } from '@/stores/app';
import { useRunSSE } from '@/hooks/use-run-sse';
import { WorkspaceToolbar } from './workspace-toolbar';
import { SessionSidebar } from './session-sidebar';
import { CollapsedSidebarRail } from './collapsed-sidebar-rail';
import { ChatPanel } from './panels/chat-panel';
import { TerminalPanel } from './panels/terminal-panel';
import { FileTreePanel } from './panels/file-tree-panel';
import { ChangesPanel } from './panels/changes-panel';
import { SessionGoalPanel } from './panels/session-goal-panel';
import { PinnedMessagesPanel } from './panels/pinned-messages-panel';
import { ArtifactPanelContainer } from './panels/artifact-panel-container';
import { WorkspaceKBsPanel } from './panels/workspace-kbs-panel';
import { VideoProductPanel } from './panels/video-product-panel';
import { ContentViewerPanel } from './panels/content-viewer-panel';
import { ScheduleOverviewPanel } from '@/components/schedules/schedule-overview-panel';
import { WorkspaceSearchDialog } from './panels/workspace-search-dialog';
import { useWorkspaceSearchShortcut } from '@/lib/hooks/use-workspace-search-shortcut';
import { ArchivedPlaceholder } from './panels/archived-placeholder';
import { WorkspaceProjectionBanner } from './panels/workspace-projection-banner';
import { StudioDraftBanner } from './panels/studio-draft-banner';
import { LocalRunnerBar } from './local-runner/local-runner-bar';
import { useDesktopRunnerAvailable } from '@/lib/desktop-runner-context';
import type { Bot } from '@/types/bot';
import { useBot } from '@/lib/hooks/use-bots';
import { BotRightRail } from '@/components/bots/bot-right-rail';
import { BotTasksPanel } from '@/components/bots/bot-tasks-panel';
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip';
import { TerminalTaskPage } from '@/pages/bots/terminal-task-page';
import { isSessionArchived } from '@/lib/session';

export interface BotSessionContext {
  bot: Bot;
  isMain?: boolean;
  task?: Session;
}

interface SessionPageProps {
  sessionId: string;
  botContext?: BotSessionContext;
}

const FILESYSTEM_PANELS = new Set<PanelId>(['files', 'changes', 'terminal', 'artifact', 'video']);

function PanelContent({
  panelId,
  sessionId,
  session,
  isArchived,
}: {
  panelId: PanelId;
  sessionId: string;
  session: Session;
  isArchived: boolean;
}) {
  const openContentViewer = useWorkspacePanelStore((s) => s.openContentViewer);
  if (isArchived && FILESYSTEM_PANELS.has(panelId)) {
    return <ArchivedPlaceholder />;
  }
  switch (panelId) {
    case 'files':
      return <FileTreePanel workspaceId={sessionId} />;
    case 'changes':
      return <ChangesPanel workspaceId={sessionId} />;
    case 'terminal':
      return <TerminalPanel workspaceId={sessionId} />;
    case 'goal':
      return <SessionGoalPanel session={session} readOnly={isArchived} />;
    case 'pinned':
      return <PinnedMessagesPanel workspaceId={sessionId} />;
    case 'artifact':
      return <ArtifactPanelContainer workspaceId={sessionId} />;
    case 'kbs':
      return <WorkspaceKBsPanel workspaceId={sessionId} />;
    case 'video':
      return <VideoProductPanel workspaceId={sessionId} />;
    case 'schedules':
      return (
        <div className="h-full overflow-y-auto p-3">
          <ScheduleOverviewPanel
            scope="workspace"
            workspaceId={sessionId}
            onLocateItem={(item) => {
              if (item.source === 'agent_native' && item.storage_path && item.session_id != null) {
                openContentViewer(String(item.session_id), {
                  kind: 'file',
                  path: item.storage_path,
                  title: item.storage_path,
                });
              }
            }}
          />
        </div>
      );
    default:
      return null;
  }
}

export function SessionPage({ sessionId, botContext }: SessionPageProps) {
  const { t } = useTranslation('sessions');
  const { t: tBots } = useTranslation('bots');
  const { openPanels, isSidebarOpen, togglePanel, isPanelOpen } = useWorkspacePanelStore();
  const isMobile = useIsMobile();
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const [botSidePanel, setBotSidePanel] = useState<'tasks' | 'management' | null>(null);
  const contentViewer = useWorkspacePanelStore((s) => s.contentViewer[sessionId] ?? null);
  const { open: searchOpen, setOpen: setSearchOpen } = useWorkspaceSearchShortcut();

  const { data: session, isLoading } = useQuery({
    queryKey: ['session', sessionId],
    queryFn: () => getSession(sessionId),
    retry: 1,
  });

  const effectiveBotId = session?.bot_id ?? botContext?.bot.id ?? undefined;
  const { data: fetchedBot } = useBot(
    botContext?.bot ? undefined : effectiveBotId,
  );

  const isArchived = session ? isSessionArchived(session) : false;
  const projectId = session?.project_id ?? 0;
  const sessionLoaded = !!session;

  useEffect(() => {
    if (!sessionLoaded || isArchived) return;
    const store = useAgentSSEStore.getState();
    store.addWorkspace(sessionId);
    return () => {
      store.removeWorkspace(sessionId);
    };
  }, [sessionId, sessionLoaded, isArchived]);

  useRunSSE({ workspaceId: Number(sessionId), projectId });

  const runnerAvailable = useDesktopRunnerAvailable();

  const setLastOpenedWorkspace = useAppStore((s) => s.setLastOpenedWorkspace);
  useEffect(() => {
    if (!session || isSessionArchived(session)) return;
    setLastOpenedWorkspace(sessionId);
  }, [sessionId, session, setLastOpenedWorkspace]);

  if (isLoading) {
    return (
      <div className="flex items-center justify-center h-full text-muted-foreground text-sm">
        {t('common:actions.loading')}
      </div>
    );
  }

  if (!session) {
    return (
      <div className="flex items-center justify-center h-full text-muted-foreground text-sm">
        {t('detail.notFound')}
      </div>
    );
  }

  const resolvedBot = botContext?.bot ?? fetchedBot ?? undefined;
  const resolvedContext: BotSessionContext | undefined = resolvedBot
    ? {
        bot: resolvedBot,
        isMain: session.kind === 'main',
        task: session.kind === 'main' ? undefined : session,
      }
    : botContext;

  if (session.kind === 'terminal') {
    return <TerminalTaskPage session={session} bot={resolvedBot} />;
  }

  const sidePanels = openPanels.filter((p) => p !== 'chat');
  const viewer = isArchived ? null : contentViewer;
  const hasViewer = !!viewer;
  const hasSide = sidePanels.length > 0;
  const activeSidePanel = sidePanels.length > 0 ? sidePanels[sidePanels.length - 1] : null;

  const railButtonClass = (active: boolean) =>
    cn(
      'h-8 w-8 rounded-md text-warm-text-muted hover:bg-warm-muted hover:text-warm-text',
      active && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand',
    );

  return (
    <div className="flex h-full">
      {!isMobile &&
        (isSidebarOpen ? <SessionSidebar /> : <CollapsedSidebarRail />)}

      <div className="flex flex-col flex-1 min-w-0">
        <WorkspaceToolbar
          session={session}
          onOpenSearch={() => setSearchOpen(true)}
          onOpenWorkspaceList={isMobile ? () => setMobileListOpen(true) : undefined}
          botContext={resolvedContext}
        />

        {!isArchived && (
          <div className="px-3 pt-2 shrink-0 empty:hidden">
            <WorkspaceProjectionBanner workspaceId={Number(sessionId)} />
          </div>
        )}

        {!isArchived && session.is_studio === 1 && (
          <div className="px-3 pt-2 shrink-0 empty:hidden">
            <StudioDraftBanner workspaceId={sessionId} />
          </div>
        )}

        <div className="flex flex-1 min-h-0">
          <div className="flex-1 min-w-0">
            {isMobile ? (
              viewer ? (
                <ContentViewerPanel workspaceId={sessionId} target={viewer} />
              ) : activeSidePanel ? (
                <div className="flex h-full flex-col">
                  <div className="flex h-10 shrink-0 items-center gap-1 border-b border-warm-border bg-warm-muted px-2">
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8"
                      onClick={() => togglePanel(activeSidePanel)}
                      aria-label={t('common:actions.back')}
                      title={t('common:actions.back')}
                    >
                      <ChevronLeft className="h-4 w-4" aria-hidden="true" />
                    </Button>
                    <span className="truncate text-sm font-medium text-warm-text">
                      {t(`toolbar.panels.${activeSidePanel}`)}
                    </span>
                  </div>
                  <div className="min-h-0 flex-1">
                    <PanelContent
                      panelId={activeSidePanel}
                      sessionId={sessionId}
                      session={session}
                      isArchived={isArchived}
                    />
                  </div>
                </div>
              ) : (
                <ChatPanel key={sessionId} workspace={session} readOnly={isArchived} />
              )
            ) : !hasViewer && !hasSide ? (
              <ChatPanel key={sessionId} workspace={session} readOnly={isArchived} />
            ) : (
              <Group orientation="horizontal" className="h-full">
                <Panel id="chat" defaultSize={hasViewer ? 42 : 76} minSize={30}>
                  <ChatPanel key={sessionId} workspace={session} readOnly={isArchived} />
                </Panel>

                {hasViewer && (
                  <>
                    <Separator
                      id="sep-viewer"
                      className="w-1 shrink-0 bg-border transition-colors hover:bg-brand/40"
                    />
                    <Panel id="viewer" defaultSize={hasSide ? 46 : 58} minSize={30}>
                      <ContentViewerPanel workspaceId={sessionId} target={viewer} />
                    </Panel>
                  </>
                )}

                {hasSide && (
                  <>
                    <Separator
                      id="sep-side"
                      className="w-1 shrink-0 bg-border transition-colors hover:bg-brand/40"
                    />
                    <Panel id="side" defaultSize={22} minSize={14}>
                      <Group orientation="vertical" className="h-full">
                        {sidePanels.map((panelId, index) => (
                          <React.Fragment key={panelId}>
                            {index > 0 && (
                              <Separator
                                id={`sep-${panelId}`}
                                className="h-1 shrink-0 bg-border transition-colors hover:bg-brand/40"
                              />
                            )}
                            <Panel
                              id={panelId}
                              defaultSize={Math.floor(100 / sidePanels.length)}
                              minSize={10}
                            >
                              <PanelContent
                                panelId={panelId}
                                sessionId={sessionId}
                                session={session}
                                isArchived={isArchived}
                              />
                            </Panel>
                          </React.Fragment>
                        ))}
                      </Group>
                    </Panel>
                  </>
                )}
              </Group>
            )}
          </div>

          {!isMobile && botSidePanel && resolvedContext && (
            <aside
              className="flex w-80 shrink-0 flex-col border-l border-warm-border bg-warm-surface"
              data-testid="bot-side-panel"
            >
              <div className="flex h-10 shrink-0 items-center justify-between border-b border-warm-border px-3">
                <span className="text-xs font-semibold text-foreground">
                  {tBots(botSidePanel === 'tasks' ? 'rail.tasks' : 'rail.management')}
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7"
                  onClick={() => setBotSidePanel(null)}
                  aria-label={t('common:actions.close')}
                  title={t('common:actions.close')}
                >
                  <X className="h-3.5 w-3.5" aria-hidden="true" />
                </Button>
              </div>
              <div className="min-h-0 flex-1 overflow-y-auto">
                {botSidePanel === 'tasks' ? (
                  <BotTasksPanel botId={resolvedContext.bot.id} />
                ) : (
                  <BotRightRail
                    bot={resolvedContext.bot}
                    isMain={resolvedContext.isMain}
                    currentTask={resolvedContext.task}
                    mode="management"
                  />
                )}
              </div>
            </aside>
          )}

          {(!isMobile || resolvedContext) && (
            <aside
              className="flex w-10 shrink-0 flex-col items-center gap-1 overflow-y-auto border-l border-warm-border bg-warm-muted py-2"
              data-testid="session-right-rail"
            >
              <TooltipProvider delayDuration={150}>
                {!isArchived && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label={t('sideToolbar.terminal')}
                        aria-pressed={isPanelOpen('terminal')}
                        onClick={() => togglePanel('terminal')}
                        className={railButtonClass(isPanelOpen('terminal'))}
                      >
                        <TerminalSquare className="h-4 w-4" aria-hidden="true" />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent side="left" className="text-xs">
                      {t('sideToolbar.terminal')}
                    </TooltipContent>
                  </Tooltip>
                )}
                {resolvedContext && (
                  <>
                    {!isArchived && (
                      <div className="my-1 h-px w-6 shrink-0 bg-warm-border" aria-hidden="true" />
                    )}
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          aria-label={tBots('rail.tasks')}
                          aria-pressed={botSidePanel === 'tasks'}
                          onClick={() =>
                            setBotSidePanel((current) => (current === 'tasks' ? null : 'tasks'))
                          }
                          className={railButtonClass(botSidePanel === 'tasks')}
                        >
                          <ListTodo className="h-4 w-4" aria-hidden="true" />
                        </Button>
                      </TooltipTrigger>
                      <TooltipContent side="left" className="text-xs">
                        {tBots('rail.tasks')}
                      </TooltipContent>
                    </Tooltip>
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          aria-label={tBots('rail.management')}
                          aria-pressed={botSidePanel === 'management'}
                          onClick={() =>
                            setBotSidePanel((current) =>
                              current === 'management' ? null : 'management',
                            )
                          }
                          className={railButtonClass(botSidePanel === 'management')}
                        >
                          <LayoutGrid className="h-4 w-4" aria-hidden="true" />
                        </Button>
                      </TooltipTrigger>
                      <TooltipContent side="left" className="text-xs">
                        {tBots('rail.management')}
                      </TooltipContent>
                    </Tooltip>
                  </>
                )}
              </TooltipProvider>
            </aside>
          )}
        </div>

        {runnerAvailable && !isArchived && (
          <div className="flex h-8 shrink-0 border-t border-warm-border bg-warm-muted">
            <LocalRunnerBar workspaceId={sessionId} workspaceName={session.title || session.name} />
          </div>
        )}
      </div>

      {!isArchived && (
        <WorkspaceSearchDialog
          workspaceId={sessionId}
          open={searchOpen}
          onOpenChange={setSearchOpen}
        />
      )}

      {isMobile && resolvedContext && (
        <Sheet
          open={botSidePanel !== null}
          onOpenChange={(open) => {
            if (!open) setBotSidePanel(null);
          }}
        >
          <SheetContent side="right" className="flex w-4/5 max-w-sm flex-col gap-0 p-0">
            <SheetTitle className="sr-only">
              {tBots(botSidePanel === 'management' ? 'rail.management' : 'rail.tasks')}
            </SheetTitle>
            <div className="flex h-10 shrink-0 items-center justify-between border-b border-warm-border px-3">
              <span className="text-xs font-semibold text-foreground">
                {tBots(botSidePanel === 'management' ? 'rail.management' : 'rail.tasks')}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-7 w-7"
                onClick={() => setBotSidePanel(null)}
                aria-label={t('common:actions.close')}
                title={t('common:actions.close')}
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto">
              {botSidePanel === 'tasks' ? (
                <BotTasksPanel botId={resolvedContext.bot.id} />
              ) : (
                <BotRightRail
                  bot={resolvedContext.bot}
                  isMain={resolvedContext.isMain}
                  currentTask={resolvedContext.task}
                  mode="management"
                />
              )}
            </div>
          </SheetContent>
        </Sheet>
      )}

      {isMobile && (
        <Sheet open={mobileListOpen} onOpenChange={setMobileListOpen}>
          <SheetContent side="left" className="w-4/5 max-w-xs gap-0 p-0">
            <SheetTitle className="sr-only">{t('sidebar.title')}</SheetTitle>
            <div
              className="flex h-full flex-col overflow-hidden"
              onClickCapture={(e) => {
                if ((e.target as HTMLElement).closest('a')) setMobileListOpen(false);
              }}
            >
              <SessionSidebar />
            </div>
          </SheetContent>
        </Sheet>
      )}
    </div>
  );
}
