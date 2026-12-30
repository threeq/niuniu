import { useMemo, useState } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import {
  AlarmClock,
  Archive,
  ArchiveRestore,
  Bot as BotIcon,
  CircleDot,
  Clapperboard,
  FolderTree,
  GitCompareArrows,
  Library,
  Loader2,
  MoreHorizontal,
  PanelLeftOpen,
  Pin,
  Play,
  Presentation,
  RotateCcw,
  Search,
  Share2,
  Sparkles,
  Square,
  Target,
  Trash2,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { cn } from '@/lib/utils';
import { useWorkspacePanelStore, type PanelId } from '@/stores/workspace-panel-store';
import { useConfigStore } from '@/stores/config-store';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { confirm } from '@/lib/confirm';
import { useExtractMemory, useExtractStatus } from '@/lib/hooks/use-memory';
import { useWorkspaceDiff } from '@/lib/hooks/use-workspace-diff';
import { useIsPinned, usePinnedWorkspacesStore } from '@/stores/pinned-workspaces-store';
import {
  archiveSession,
  deleteSession,
  retrySession,
  startSession,
  stopSession,
  restoreSession,
} from '@/lib/api';
import { WorkspaceDataButton } from './panels/workspace-data-drawer';
import { WorkspaceShareDialog } from '@/components/dialogs/workspace-share-dialog';
import type { Session } from '@/types/api';

interface WorkspaceToolbarProps {
  session: Session;
  /** Mobile only: opens the session list drawer. */
  onOpenWorkspaceList?: () => void;
  /** Opens the unified search dialog. */
  onOpenSearch: () => void;
}

const allPanelButtons: { id: PanelId; icon: React.ComponentType<{ className?: string }>; i18nKey: string }[] = [
  { id: 'files', icon: FolderTree, i18nKey: 'toolbar.panels.files' },
  { id: 'changes', icon: GitCompareArrows, i18nKey: 'toolbar.panels.changes' },
  { id: 'goal', icon: Target, i18nKey: 'toolbar.panels.goal' },
  { id: 'artifact', icon: Presentation, i18nKey: 'toolbar.panels.artifact' },
  { id: 'video', icon: Clapperboard, i18nKey: 'toolbar.panels.video' },
  { id: 'pinned', icon: Pin, i18nKey: 'toolbar.panels.pinned' },
  { id: 'kbs', icon: Library, i18nKey: 'toolbar.panels.kbs' },
  { id: 'schedules', icon: AlarmClock, i18nKey: 'toolbar.panels.schedules' },
];

export function WorkspaceToolbar({ session, onOpenSearch, onOpenWorkspaceList }: WorkspaceToolbarProps) {
  const { t } = useTranslation('sessions');
  const { t: tBots } = useTranslation('bots');
  const navigate = useNavigate();
  const qc = useQueryClient();
  const { togglePanel, isPanelOpen } = useWorkspacePanelStore();
  const personalMode = useConfigStore((s) => s.personalMode);
  const [shareOpen, setShareOpen] = useState(false);
  const sessionId = String(session.id);
  const numericId = Number(session.session_id ?? session.id);
  const isPinned = useIsPinned(numericId);
  const togglePin = usePinnedWorkspacesStore((s) => s.toggle);
  const extractMemory = useExtractMemory();
  const extractStatus = useExtractStatus(numericId);
  const isExtracting =
    (extractStatus.isSuccess && !!extractStatus.data?.data?.running) || extractMemory.isPending;
  const { totalFiles } = useWorkspaceDiff(sessionId);

  const isArchived = session.status === 'archived' || session.is_archived === 1;
  const isBotSession = session.bot_id != null && session.kind !== 'main';

  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ['session', sessionId] });
    qc.invalidateQueries({ queryKey: ['sessions'] });
    qc.invalidateQueries({ queryKey: ['sessions', 'archived'] });
    qc.invalidateQueries({ queryKey: ['bot-tasks'] });
    qc.invalidateQueries({ queryKey: ['bot-task'] });
  };

  const startMut = useMutation({
    mutationFn: () => startSession(sessionId),
    onSuccess: () => { invalidate(); toast.success(tBots('context.startSuccess')); },
    onError: (e: unknown) => toast.error(`${tBots('context.startFailed')}: ${e instanceof Error ? e.message : String(e)}`),
  });
  const stopMut = useMutation({
    mutationFn: () => stopSession(sessionId),
    onSuccess: () => { invalidate(); toast.success(tBots('context.taskUpdated')); },
    onError: (e: unknown) => toast.error(`${tBots('context.taskUpdateFailed')}: ${e instanceof Error ? e.message : String(e)}`),
  });
  const retryMut = useMutation({
    mutationFn: () => retrySession(sessionId),
    onSuccess: () => { invalidate(); toast.success(tBots('context.startSuccess')); },
    onError: (e: unknown) => toast.error(`${tBots('context.startFailed')}: ${e instanceof Error ? e.message : String(e)}`),
  });
  const archiveMut = useMutation({
    mutationFn: () => archiveSession(sessionId),
    onSuccess: () => { invalidate(); toast.success(t('toolbar.archived')); },
  });
  const restoreMut = useMutation({
    mutationFn: () => restoreSession(sessionId),
    onSuccess: () => { invalidate(); },
  });

  const busy =
    startMut.isPending || stopMut.isPending || retryMut.isPending || archiveMut.isPending || restoreMut.isPending;

  const canStart = isBotSession && !isArchived &&
    ['queued', 'failed', 'done', 'cancelled'].includes(session.status);
  const canStop = isBotSession && session.status === 'running';
  const canRetry = isBotSession && !isArchived && ['failed', 'cancelled'].includes(session.status);

  const handleDelete = async () => {
    const ok = await confirm({
      title: t('toolbar.deleteConfirmTitle'),
      description: t('toolbar.deleteConfirmDesc'),
      confirmText: t('common:actions.delete'),
      destructive: true,
    });
    if (!ok) return;
    try {
      await deleteSession(sessionId);
      invalidate();
      navigate({ to: '/sessions' });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    }
  };

  const panelButtons = useMemo(() => allPanelButtons, []);
  const toolbarBtn = 'h-9 px-2 gap-1 text-xs rounded-md font-normal md:h-7';

  return (
    <div
      className={cn(
        'flex shrink-0 flex-col border-b border-warm-border bg-warm-muted',
        'md:h-10 md:flex-row md:items-center md:justify-between md:gap-2 md:overflow-x-auto md:px-3',
        isArchived && 'border-l-2 border-l-warning/60',
      )}
    >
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
        <span className="flex items-center gap-1 shrink-0 text-xs font-mono tabular-nums">
          <span className="text-warm-text-muted">#{session.id}</span>
          {session.bot_id != null && (
            <span className="inline-flex items-center gap-0.5 rounded bg-brand-soft px-1 py-px text-[10px] font-medium text-brand">
              <BotIcon className="h-2.5 w-2.5" aria-hidden="true" />
              {tBots(`status.type.${session.kind}`, session.kind)}
            </span>
          )}
        </span>
        <span className="text-warm-text-muted/60">/</span>
        <span className="truncate text-sm font-medium text-warm-text">{session.title || session.name}</span>
        <span className="inline-flex shrink-0 items-center gap-1 rounded-sm bg-muted px-1.5 py-px text-[10px] font-medium text-muted-foreground">
          <CircleDot className="h-2.5 w-2.5" aria-hidden="true" />
          {t(`status.${session.status}`, session.status)}
        </span>
        {session.bot_id != null && session.kind !== 'main' && (
          <Link
            to="/sessions/$sessionId"
            params={{ sessionId }}
            className="hidden sm:inline-flex shrink-0 items-center gap-1 rounded-md bg-brand-soft px-1.5 py-0.5 text-[11px] font-medium text-brand hover:bg-brand/15"
            data-testid="bot-task-badge"
          >
            <BotIcon className="h-3 w-3" aria-hidden="true" />
            {tBots(`status.type.${session.kind}`, session.kind)}
          </Link>
        )}
        <Button
          type="button"
          variant="ghost"
          size="icon"
          onClick={() => togglePin(numericId)}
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
        {isArchived && (
          <span className="ml-2 inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] bg-warning/15 text-warning border border-warning/30 shrink-0">
            <Archive className="w-3 h-3" aria-hidden="true" />
            <span>{t('toolbar.archived')}</span>
          </span>
        )}
      </div>

      <div className="flex h-10 min-w-0 items-center justify-between gap-2 overflow-x-auto border-t border-warm-border/60 px-2 md:h-auto md:shrink-0 md:justify-end md:overflow-visible md:border-t-0 md:px-0">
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

        <div className="flex items-center gap-0.5">
          {!isArchived && (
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

          <WorkspaceDataButton
            workspaceId={numericId}
            className={cn(toolbarBtn, 'text-warm-text-muted')}
          />

          <Button
            variant="ghost"
            onClick={() => extractMemory.mutate(numericId)}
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

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                disabled={busy}
                aria-label={t('toolbar.actions')}
                title={t('toolbar.actions')}
                className={cn('h-9 w-9 text-warm-text-muted md:h-7 md:w-7')}
              >
                <MoreHorizontal className="w-3.5 h-3.5" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-40">
              {canStart && (
                <DropdownMenuItem className="gap-2" onSelect={() => startMut.mutate()}>
                  <Play className="h-3.5 w-3.5" aria-hidden="true" />
                  {tBots('context.startTask')}
                </DropdownMenuItem>
              )}
              {canStop && (
                <DropdownMenuItem className="gap-2" onSelect={() => stopMut.mutate()}>
                  <Square className="h-3.5 w-3.5" aria-hidden="true" />
                  {tBots('context.taskStatus')}
                </DropdownMenuItem>
              )}
              {canRetry && (
                <DropdownMenuItem className="gap-2" onSelect={() => retryMut.mutate()}>
                  <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('toolbar.retry')}
                </DropdownMenuItem>
              )}
              {!isArchived && session.kind !== 'main' && (
                <DropdownMenuItem className="gap-2" onSelect={() => archiveMut.mutate()}>
                  <Archive className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('toolbar.archive')}
                </DropdownMenuItem>
              )}
              {isArchived && (
                <DropdownMenuItem className="gap-2" onSelect={() => restoreMut.mutate()}>
                  <ArchiveRestore className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('toolbar.restore')}
                </DropdownMenuItem>
              )}
              {session.kind !== 'main' && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem
                    className="gap-2 text-destructive-text"
                    onSelect={() => void handleDelete()}
                  >
                    <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('toolbar.delete')}
                  </DropdownMenuItem>
                </>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      {!personalMode && (
        <WorkspaceShareDialog
          open={shareOpen}
          onOpenChange={setShareOpen}
          workspaceId={sessionId}
        />
      )}
    </div>
  );
}
