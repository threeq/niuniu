import { useMemo, useState } from 'react';
import { Link } from '@tanstack/react-router';
import { AlarmClock, Bot as BotIcon, FolderTree, GitCompareArrows, CircleDot, Archive, Sparkles, Pin, Presentation, Clapperboard, Loader2, Library, Search, Share2, PanelLeftOpen } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { useWorkspacePanelStore, type PanelId } from '@/stores/workspace-panel-store';
import { useConfigStore } from '@/stores/config-store';
import { Button } from '@/components/ui/button';
import { useExtractMemory, useExtractStatus } from '@/lib/hooks/use-memory';
import { useWorkspaceDiff } from '@/lib/hooks/use-workspace-diff';
import { useIsPinned, usePinnedWorkspacesStore } from '@/stores/pinned-workspaces-store';
import { WorkspaceDataButton } from './panels/workspace-data-drawer';
import { WorkspaceShareDialog } from '@/components/dialogs/workspace-share-dialog';
import type { Workspace } from '@/types/api';

interface WorkspaceToolbarProps {
  workspace: Workspace;
  /** Mobile only: opens the workspace list drawer (the fixed rail is hidden
   *  below md, so phones need an explicit entry point). */
  onOpenWorkspaceList?: () => void;
  /** Opens the unified search dialog; the dialog itself lives on the page so
   *  its keyboard shortcut works regardless of toolbar mount state. */
  onOpenSearch: () => void;
}

// Panel view toggles. `chat` is intentionally absent: it is the always-open
// centre column (togglePanel('chat') is a no-op), so a permanently-disabled
// button was pure noise. Each remaining entry is an independent on/off toggle —
// several panels can be open at once — grouped visually into one segmented set.
const allPanelButtons: { id: PanelId; icon: React.ComponentType<{ className?: string }>; i18nKey: string }[] = [
  { id: 'files', icon: FolderTree, i18nKey: 'toolbar.panels.files' },
  { id: 'changes', icon: GitCompareArrows, i18nKey: 'toolbar.panels.changes' },
  { id: 'artifact', icon: Presentation, i18nKey: 'toolbar.panels.artifact' },
  { id: 'video', icon: Clapperboard, i18nKey: 'toolbar.panels.video' },
  { id: 'issue', icon: CircleDot, i18nKey: 'toolbar.panels.issue' },
  { id: 'pinned', icon: Pin, i18nKey: 'toolbar.panels.pinned' },
  { id: 'kbs', icon: Library, i18nKey: 'toolbar.panels.kbs' },
  { id: 'schedules', icon: AlarmClock, i18nKey: 'toolbar.panels.schedules' },
];

export function WorkspaceToolbar({ workspace, onOpenSearch, onOpenWorkspaceList }: WorkspaceToolbarProps) {
  const { t } = useTranslation('workspaces');
  const { t: tBots } = useTranslation('bots');
  const { togglePanel, isPanelOpen } = useWorkspacePanelStore();
  const personalMode = useConfigStore((s) => s.personalMode);
  const [shareOpen, setShareOpen] = useState(false);
  const workspaceId = Number(workspace.id);
  // Same per-user pin as the sidebar cards: the header toggle and the sidebar
  // stay in sync (server-backed, cross-device).
  const isPinned = useIsPinned(workspaceId);
  const togglePin = usePinnedWorkspacesStore((s) => s.toggle);
  const extractMemory = useExtractMemory();
  const extractStatus = useExtractStatus(workspaceId);
  // Spinner shows while the async extraction is running on the server (survives
  // reloads) or during the brief kickoff request. Gated on isSuccess so an
  // errored status poll can't leave the spinner stuck on.
  const isExtracting =
    (extractStatus.isSuccess && !!extractStatus.data?.data?.running) || extractMemory.isPending;
  // Same diff query the chat input badge reads: a red dot on the "变更" toggle
  // tells the user there is something to review even while the panel is closed.
  const { totalFiles } = useWorkspaceDiff(String(workspace.id));

  const panelButtons = useMemo(
    () => allPanelButtons.filter((btn) => btn.id !== 'issue' || !!workspace.issue_id),
    [workspace.issue_id]
  );

  // Phones get a 36px control (inside the 40px action row) for touch;
  // md+ restores the compact 28px header buttons.
  const toolbarBtn = 'h-9 px-2 gap-1 text-xs rounded-md font-normal md:h-7';

  return (
    <div
      className={cn(
        // Phones: two rows — identity first (so the workspace name is never
        // pushed off-screen by the action icons), then a horizontally
        // scrollable action row. md+ keeps the original single 40px row.
        'flex shrink-0 flex-col border-b border-warm-border bg-warm-muted',
        'md:h-10 md:flex-row md:items-center md:justify-between md:gap-2 md:overflow-x-auto md:px-3',
        workspace.is_archived === 1 && 'border-l-2 border-l-warning/60',
      )}
    >
      {/* Breadcrumb — `#` always means the issue (business identity), `!` the
          workspace (runtime identity). When the workspace is linked to an issue
          the issue `#<id>` is the primary id (matches what IM/kanban show) and
          the workspace `!<id>` trails as the secondary technical id; an issue-less
          workspace shows only `!<id>`. */}
      <div className="flex h-10 min-w-0 items-center gap-1.5 px-2 md:h-auto md:px-0">
        {onOpenWorkspaceList && (
          <Button
            variant="ghost"
            size="icon"
            onClick={onOpenWorkspaceList}
            className="h-9 w-9 shrink-0 md:hidden"
            aria-label={t('sidebar.collapse.expand')}
            title={t('sidebar.collapse.expand')}
          >
            <PanelLeftOpen className="h-4 w-4" aria-hidden="true" />
          </Button>
        )}
        {workspace.issue_id ? (
          <span className="flex items-center gap-1 shrink-0 text-xs font-mono tabular-nums">
            <span className="text-warm-text-muted">#{workspace.issue_id}</span>
            <span className="text-warm-text-muted/60">!{workspace.id}</span>
          </span>
        ) : (
          <span className="truncate text-xs font-mono tabular-nums text-warm-text-muted">
            !{workspace.id}
          </span>
        )}
        <span className="text-warm-text-muted/60">/</span>
        <span className="truncate text-sm font-medium text-warm-text">{workspace.name}</span>
        {workspace.bot_id != null && workspace.bot_task_id != null && (
          <Link
            to="/bots/$id/tasks/$taskId"
            params={{ id: String(workspace.bot_id), taskId: String(workspace.bot_task_id) }}
            className="inline-flex shrink-0 items-center gap-1 rounded-md bg-brand-soft px-1.5 py-0.5 text-[11px] font-medium text-brand hover:bg-brand/15"
            data-testid="bot-task-badge"
          >
            <BotIcon className="h-3 w-3" aria-hidden="true" />
            {workspace.bot_task_type
              ? tBots('status.type.' + workspace.bot_task_type)
              : tBots('sidebar.sectionTitle')}
          </Link>
        )}
        <Button
          type="button"
          variant="ghost"
          size="icon"
          onClick={() => togglePin(workspaceId)}
          aria-pressed={isPinned}
          aria-label={t(isPinned ? 'sidebar.pinned.unpin' : 'sidebar.pinned.pin')}
          title={t(isPinned ? 'sidebar.pinned.unpin' : 'sidebar.pinned.pin')}
          className={cn(
            'h-9 w-9 shrink-0 rounded-md md:h-7 md:w-7',
            isPinned
              ? 'text-brand hover:bg-brand-soft hover:text-brand'
              : 'text-warm-text-muted hover:bg-warm-muted hover:text-warm-text',
          )}
        >
          <Pin className={cn('h-3.5 w-3.5', isPinned && 'fill-brand')} aria-hidden="true" />
        </Button>
        {workspace.is_archived === 1 && (
          <span className="ml-2 inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] bg-warning/15 text-warning border border-warning/30 shrink-0">
            <Archive className="w-3 h-3" aria-hidden="true" />
            <span>{t('toolbar.archived')}</span>
          </span>
        )}
      </div>

      {/* Action groups: a unified panel-toggle set on the left, secondary
          actions on the right — split by their own container edges instead of a
          loose flat row of equal-weight buttons. */}
      <div className="flex h-10 min-w-0 items-center justify-between gap-2 overflow-x-auto border-t border-warm-border/60 px-2 md:h-auto md:shrink-0 md:justify-end md:overflow-visible md:border-t-0 md:px-0">
        {/* Panel toggles — one bordered group of independent on/off toggles.
            Several can be active at once (openPanels is a set). */}
        <div className="inline-flex items-center gap-0.5 rounded-lg border border-warm-border bg-warm-surface p-0.5">
          {panelButtons.map(({ id, icon: Icon, i18nKey }) => {
            const isOpen = isPanelOpen(id);
            const label = t(i18nKey);
            const showChangesDot = id === 'changes' && totalFiles > 0;
            return (
              <Button
                key={id}
                variant="ghost"
                onClick={() => togglePanel(id)}
                aria-label={label}
                aria-pressed={isOpen}
                title={label}
                className={cn(
                  toolbarBtn,
                  isOpen
                    ? 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
                    : 'text-warm-text-muted hover:bg-warm-muted hover:text-warm-text',
                )}
              >
                <span className="relative inline-flex shrink-0">
                  <Icon className="w-3.5 h-3.5" aria-hidden="true" />
                  {showChangesDot && (
                    <span
                      data-testid="changes-indicator"
                      aria-hidden="true"
                      className="absolute -right-1 -top-1 h-1.5 w-1.5 rounded-full bg-destructive"
                    />
                  )}
                </span>
                <span className="hidden sm:inline">{label}</span>
              </Button>
            );
          })}
        </div>

        {/* Secondary actions: search + pinned-charts drawer + extract learnings. */}
        <div className="flex items-center gap-0.5">
          {/* Unified search — file names AND file contents in one panel. Also
              reachable via Ctrl/Cmd+Shift+F and Ctrl/Cmd+P. Hidden for archived
              workspaces, whose working tree no longer exists to search. */}
          {workspace.is_archived !== 1 && (
            <Button
              variant="ghost"
              onClick={onOpenSearch}
              aria-label={t('search.open')}
              title={t('search.openHint')}
              className={cn(toolbarBtn, 'text-warm-text-muted')}
            >
              <Search className="w-3.5 h-3.5" aria-hidden="true" />
              <span className="hidden sm:inline">{t('search.open')}</span>
            </Button>
          )}

          {/* Pinned-charts entry — appears only when this workspace has any. */}
          <WorkspaceDataButton
            workspaceId={Number(workspace.id)}
            className={cn(toolbarBtn, 'text-warm-text-muted')}
          />

          {/* Extract learnings button */}
          <Button
            variant="ghost"
            onClick={() => extractMemory.mutate(workspaceId)}
            disabled={isExtracting}
            aria-label={t('toolbar.extractLearnings')}
            title={t('toolbar.extractLearnings')}
            className={cn(toolbarBtn, 'text-warm-text-muted')}
          >
            {isExtracting ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <Sparkles className="w-3.5 h-3.5" aria-hidden="true" />
            )}
            <span className="hidden sm:inline">{t('toolbar.extractLearnings')}</span>
          </Button>

          {/* 分享（团队版专属）：个人版（personalMode）不渲染。 */}
          {!personalMode && (
            <Button
              variant="ghost"
              onClick={() => setShareOpen(true)}
              aria-label={t('share.toolbarButton')}
              title={t('share.toolbarButton')}
              className={cn(toolbarBtn, 'text-warm-text-muted')}
            >
              <Share2 className="w-3.5 h-3.5" aria-hidden="true" />
              <span className="hidden sm:inline">{t('share.toolbarButton')}</span>
            </Button>
          )}
        </div>
      </div>

      {!personalMode && (
        <WorkspaceShareDialog
          open={shareOpen}
          onOpenChange={setShareOpen}
          workspaceId={workspace.id}
        />
      )}
    </div>
  );
}
