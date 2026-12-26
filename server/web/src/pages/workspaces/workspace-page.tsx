import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Group, Panel, Separator } from 'react-resizable-panels';
import { useTranslation } from 'react-i18next';
import { ChevronLeft } from 'lucide-react';
import { api } from '@/lib/api';
import { Button } from '@/components/ui/button';
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet';
import { useIsMobile } from '@/hooks/use-media-query';
import type { Workspace, Issue } from '@/types/api';
import { useWorkspacePanelStore, type PanelId } from '@/stores/workspace-panel-store';
import { useAgentSSEStore } from '@/stores/agent-sse-store';
import { useAppStore } from '@/stores/app';
import { useRunSSE } from '@/hooks/use-run-sse';
import { WorkspaceToolbar } from './workspace-toolbar';
import { WorkspaceSidebar } from './workspace-sidebar';
import { CollapsedSidebarRail } from './collapsed-sidebar-rail';
import { WorkspaceQuickActions } from './workspace-quick-actions';
import { ChatPanel } from './panels/chat-panel';
import { TerminalPanel } from './panels/terminal-panel';
import { FileTreePanel } from './panels/file-tree-panel';
import { ChangesPanel } from './panels/changes-panel';
import { IssuePanel } from './panels/issue-panel';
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
import type { Bot, BotTask } from '@/types/bot';
import { BotContextBar } from '@/components/bots/bot-context-bar';
import { BotRightRail } from '@/components/bots/bot-right-rail';

export interface BotWorkspaceContext {
  bot: Bot;
  isMain?: boolean;
  task?: BotTask;
}

interface WorkspacePageProps {
  workspaceId: string;
  botContext?: BotWorkspaceContext;
}

const FILESYSTEM_PANELS = new Set<PanelId>(['files', 'changes', 'terminal', 'artifact', 'video']);

function PanelContent({ panelId, workspaceId, workspace, isArchived }: { panelId: PanelId; workspaceId: string; workspace: Workspace; isArchived: boolean }) {
  const openContentViewer = useWorkspacePanelStore((s) => s.openContentViewer);
  if (isArchived && FILESYSTEM_PANELS.has(panelId)) {
    return <ArchivedPlaceholder />;
  }
  switch (panelId) {
    case 'files':
      return <FileTreePanel workspaceId={workspaceId} />;
    case 'changes':
      return <ChangesPanel workspaceId={workspaceId} />;
    case 'terminal':
      return <TerminalPanel workspaceId={workspaceId} />;
    case 'issue':
      return <IssuePanel workspace={workspace} readOnly={isArchived} />;
    case 'pinned':
      return <PinnedMessagesPanel workspaceId={workspaceId} />;
    case 'artifact':
      return <ArtifactPanelContainer workspaceId={workspaceId} />;
    case 'kbs':
      return <WorkspaceKBsPanel workspaceId={workspaceId} />;
    case 'video':
      return <VideoProductPanel workspaceId={workspaceId} />;
    case 'schedules':
      return (
        <div className="h-full overflow-y-auto p-3">
          <ScheduleOverviewPanel
            scope="workspace"
            workspaceId={workspaceId}
            onLocateItem={(item) => {
              if (item.source === 'agent_native' && item.storage_path && item.workspace_id != null) {
                openContentViewer(String(item.workspace_id), {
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

export function WorkspacePage({ workspaceId, botContext }: WorkspacePageProps) {
  const { t } = useTranslation('workspaces');
  const { t: tBots } = useTranslation('bots');
  const { openPanels, isSidebarOpen, togglePanel } = useWorkspacePanelStore();
  const isMobile = useIsMobile();
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const contentViewer = useWorkspacePanelStore((s) => s.contentViewer[workspaceId] ?? null);
  // Unified search (file names + contents). Lives on the page, not the toolbar,
  // so the Ctrl/Cmd+Shift+F and Ctrl/Cmd+P shortcuts work anywhere in the page.
  const { open: searchOpen, setOpen: setSearchOpen } = useWorkspaceSearchShortcut();

  const { data: workspace, isLoading } = useQuery({
    queryKey: ['workspace', workspaceId],
    // Fix 5: api.get<T> returns T directly (apiFetch returns JSON.parse(text) as T)
    queryFn: () => api.get<Workspace>(`/workspaces/${workspaceId}`),
    retry: 1,
  });

  const isArchived = workspace?.is_archived === 1;
  const issueId = workspace?.issue_id ?? null;
  const workspaceLoaded = !!workspace;

  // Fetch the linked issue to get project_id for SSE invalidation routing.
  // If the workspace has no issue (issueId is null), project_id stays 0 and
  // useRunSSE will skip project-scoped query invalidations gracefully.
  const { data: linkedIssue } = useQuery({
    queryKey: ['issue', issueId],
    queryFn: () => api.get<Issue>(`/issues/${issueId}`),
    enabled: !!issueId && !isArchived,
    staleTime: 60_000,
  });
  const projectId = linkedIssue?.project_id ?? 0;

  useEffect(() => {
    if (!workspaceLoaded || isArchived) return;
    const store = useAgentSSEStore.getState();
    store.addWorkspace(workspaceId);
    return () => {
      store.removeWorkspace(workspaceId);
    };
  }, [workspaceId, workspaceLoaded, isArchived]);

  // Subscribe to Phase 2 harness SSE events and route them to TanStack Query cache.
  useRunSSE({ workspaceId: Number(workspaceId), projectId });

  // #526·子A: the bottom local-runner entry shows only on the desktop app's
  // remote connection (or the dev bypass). The desktop injects the signal
  // AFTER first paint (Windows drops the document-created inject, so it lands
  // via a post-navigation ExecJS), so this must be reactive — a one-shot read
  // would race the injection and hide the entry forever. Declared before the
  // early returns below to keep hook order stable.
  const runnerAvailable = useDesktopRunnerAvailable();

  const setLastOpenedWorkspace = useAppStore((s) => s.setLastOpenedWorkspace);
  useEffect(() => {
    if (!workspace || workspace.is_archived === 1) return;
    setLastOpenedWorkspace(workspaceId);
  }, [workspaceId, workspace, setLastOpenedWorkspace]);

  if (isLoading) {
    return (
      <div className="flex items-center justify-center h-full text-muted-foreground text-sm">
        {t('common:actions.loading')}
      </div>
    );
  }

  if (!workspace) {
    return (
      <div className="flex items-center justify-center h-full text-muted-foreground text-sm">
        {t('detail.notFound')}
      </div>
    );
  }

  const sidePanels = openPanels.filter(
    (p) => p !== 'chat' && (p !== 'issue' || !!workspace.issue_id)
  );

  // Central content viewer (file / diff / diagram). Archived workspaces have no
  // live filesystem to read, so the viewer is suppressed there.
  const viewer = isArchived ? null : contentViewer;
  const hasViewer = !!viewer;
  const hasSide = sidePanels.length > 0;
  // Phones show one surface at a time; the most recently opened side panel wins.
  const activeSidePanel = sidePanels.length > 0 ? sidePanels[sidePanels.length - 1] : null;

  return (
    <div className="flex h-full">
      {/* On phones the workspace list is reachable from the global menu, so the
          fixed rail is hidden to give the chat the full width. */}
      {!isMobile &&
        (isSidebarOpen ? <WorkspaceSidebar /> : <CollapsedSidebarRail />)}

      <div className="flex flex-col flex-1 min-w-0">
        <WorkspaceToolbar
          workspace={workspace}
          onOpenSearch={() => setSearchOpen(true)}
          onOpenWorkspaceList={isMobile ? () => setMobileListOpen(true) : undefined}
        />

        {botContext && (
          <BotContextBar
            bot={botContext.bot}
            isMain={botContext.isMain}
            task={botContext.task}
          />
        )}

        {/* empty:hidden collapses the wrapper (and its pt-2) when the banner
            renders null — otherwise a dead 8px band sits atop the chat flow. */}
        {!isArchived && (
          <div className="px-3 pt-2 shrink-0 empty:hidden">
            <WorkspaceProjectionBanner workspaceId={Number(workspaceId)} />
          </div>
        )}

        {/* Studio delivery hint (#238): drafts live in the workspace; the
            user's original directory only changes on "deliver". Studio-only. */}
        {!isArchived && workspace.is_studio === 1 && (
          <div className="px-3 pt-2 shrink-0 empty:hidden">
            <StudioDraftBanner workspaceId={workspaceId} />
          </div>
        )}

        <div className="flex flex-1 min-h-0">
          <div className="flex-1 min-w-0">
            {isMobile ? (
              // Phones cannot host a multi-column IDE: show one surface at a
              // time, with a back bar returning to the chat.
              viewer ? (
                <ContentViewerPanel workspaceId={workspaceId} target={viewer} />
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
                      workspaceId={workspaceId}
                      workspace={workspace}
                      isArchived={isArchived}
                    />
                  </div>
                </div>
              ) : (
                <ChatPanel key={workspaceId} workspace={workspace} readOnly={isArchived} />
              )
            ) : !hasViewer && !hasSide ? (
              <ChatPanel key={workspaceId} workspace={workspace} readOnly={isArchived} />
            ) : (
              // Stable per-panel `id`s are required so react-resizable-panels
              // correctly re-associates each panel's size when the viewer/side
              // panels are toggled in and out — without them the library
              // mis-maps sizes and can squash the chat to a sliver. The chat has
              // no maxSize so it stays freely draggable via the wider handles.
              // Chat is the primary workspace: it dominates by default and only
              // yields space when the content viewer opens (so the user can
              // review/comment on content and keep chatting side by side). The
              // right-hand list panels (files/changes/…) are just pickers, so
              // they stay a narrow column. Stable `id`s are required so v4
              // re-associates sizes correctly as panels toggle in/out.
              <Group orientation="horizontal" className="h-full">
                <Panel id="chat" defaultSize={hasViewer ? 42 : 76} minSize={30}>
                  <ChatPanel key={workspaceId} workspace={workspace} readOnly={isArchived} />
                </Panel>

                {/* Central content viewer — between chat and the right panels.
                    This is where reviewing / editing / commenting happens, so it
                    takes the main content space when open. */}
                {hasViewer && (
                  <>
                    <Separator
                      id="sep-viewer"
                      className="w-1 shrink-0 bg-border transition-colors hover:bg-brand/40"
                    />
                    <Panel id="viewer" defaultSize={hasSide ? 46 : 58} minSize={30}>
                      <ContentViewerPanel workspaceId={workspaceId} target={viewer} />
                    </Panel>
                  </>
                )}

                {/* Right-side toggled panels (files list, changes list, …) —
                    navigation pickers, kept to a narrow column. */}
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
                              <PanelContent panelId={panelId} workspaceId={workspaceId} workspace={workspace} isArchived={isArchived} />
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

          {(!isMobile || botContext) && (
            <aside
              className="flex w-10 shrink-0 flex-col items-center gap-1 overflow-y-auto border-l border-warm-border bg-warm-muted py-2"
              data-testid="workspace-right-rail"
            >
              {!isMobile && !isArchived && (
                <div
                  className="flex flex-col items-center gap-1"
                  role="group"
                  aria-label={t('sideToolbar.groupSession')}
                >
                  <span className="text-[10px] font-medium leading-none text-warm-text-muted">
                    {t('sideToolbar.groupSession')}
                  </span>
                  <WorkspaceQuickActions workspace={workspace} embedded />
                </div>
              )}
              {botContext && (
                <>
                  {!isMobile && !isArchived && (
                    <div className="my-1 h-px w-6 shrink-0 bg-warm-border" aria-hidden="true" />
                  )}
                  <div
                    className="flex flex-col items-center gap-1"
                    role="group"
                    aria-label={tBots('rail.groupBot')}
                  >
                    <span className="text-[10px] font-medium leading-none text-warm-text-muted">
                      {tBots('rail.groupBot')}
                    </span>
                    <BotRightRail
                      bot={botContext.bot}
                      isMain={botContext.isMain}
                      currentTask={botContext.task}
                      embedded
                    />
                  </div>
                </>
              )}
            </aside>
          )}
        </div>

        {/* #526·子A: per-workspace local executor entry. Desktop-remote only. */}
        {runnerAvailable && !isArchived && (
          <div className="flex h-8 shrink-0 border-t border-warm-border bg-warm-muted">
            <LocalRunnerBar workspaceId={workspaceId} workspaceName={workspace.name} />
          </div>
        )}
      </div>

      {/* Unified search over file names + file contents (#685). Archived
          workspaces have no working tree left to search, so the entry point is
          withheld there — same rule as the other filesystem panels. */}
      {!isArchived && (
        <WorkspaceSearchDialog
          workspaceId={workspaceId}
          open={searchOpen}
          onOpenChange={setSearchOpen}
        />
      )}

      {/* Mobile workspace switcher: the fixed rail is hidden below md, so the
          list opens as a drawer from the toolbar button. */}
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
              <WorkspaceSidebar />
            </div>
          </SheetContent>
        </Sheet>
      )}
    </div>
  );
}
