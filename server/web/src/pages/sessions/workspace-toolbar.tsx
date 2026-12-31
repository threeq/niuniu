import { useMemo, useState } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import {
  AlarmClock,
  Archive,
  ArchiveRestore,
  Bot as BotIcon,
  CalendarClock,
  ChevronDown,
  CircleDot,
  Clapperboard,
  FolderGit2,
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
  SquarePen,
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
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { confirm } from '@/lib/confirm';
import { useExtractMemory, useExtractStatus } from '@/lib/hooks/use-memory';
import { useWorkspaceDiff } from '@/lib/hooks/use-workspace-diff';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import {
  useBotProjects,
  useDeleteBotTask,
  useStartBotTask,
  useStopBotTask,
  useUpdateBotTask,
} from '@/lib/hooks/use-bots';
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
import { BotFormDialog } from '@/components/bots/bot-form-dialog';
import { BotContextBar } from '@/components/bots/bot-context-bar';
import { BotAutomationCenter } from '@/components/bots/bot-automation-center';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet';
import { BotTaskChangesBadge, BotTaskStatusBadge } from '@/components/bots/bot-badge';
import { BOT_TASK_STATUSES, botOwnerRef, projectsForOwner } from '@/lib/bot-utils';
import type { Bot } from '@/types/bot';
import type { Session, SessionStatus } from '@/types/api';

export interface WorkspaceToolbarBotContext {
  bot: Bot;
  isMain?: boolean;
  task?: Session;
}

interface WorkspaceToolbarProps {
  session: Session;
  /** Mobile only: opens the session list drawer. */
  onOpenWorkspaceList?: () => void;
  /** Opens the unified search dialog. */
  onOpenSearch: () => void;
  /** Bot session context — merged into the single-line title bar. */
  botContext?: WorkspaceToolbarBotContext;
}

const constantPanelButtons: {
  id: PanelId;
  icon: React.ComponentType<{ className?: string }>;
  i18nKey: string;
}[] = [
  { id: 'files', icon: FolderTree, i18nKey: 'toolbar.panels.files' },
  { id: 'changes', icon: GitCompareArrows, i18nKey: 'toolbar.panels.changes' },
];

const morePanelButtons: {
  id: PanelId;
  icon: React.ComponentType<{ className?: string }>;
  i18nKey: string;
}[] = [
  { id: 'goal', icon: Target, i18nKey: 'toolbar.panels.goal' },
  { id: 'artifact', icon: Presentation, i18nKey: 'toolbar.panels.artifact' },
  { id: 'video', icon: Clapperboard, i18nKey: 'toolbar.panels.video' },
  { id: 'pinned', icon: Pin, i18nKey: 'toolbar.panels.pinned' },
  { id: 'kbs', icon: Library, i18nKey: 'toolbar.panels.kbs' },
];

export function WorkspaceToolbar({
  session,
  onOpenSearch,
  onOpenWorkspaceList,
  botContext,
}: WorkspaceToolbarProps) {
  const { t } = useTranslation('sessions');
  const { t: tBots } = useTranslation('bots');
  const navigate = useNavigate();
  const qc = useQueryClient();
  const { togglePanel, isPanelOpen } = useWorkspacePanelStore();
  const personalMode = useConfigStore((s) => s.personalMode);
  const [shareOpen, setShareOpen] = useState(false);
  const [editBotOpen, setEditBotOpen] = useState(false);
  const [automationOpen, setAutomationOpen] = useState(false);
  const [deleteTaskOpen, setDeleteTaskOpen] = useState(false);
  const sessionId = String(session.id);
  const numericId = Number(session.session_id ?? session.id);
  const isPinned = useIsPinned(numericId);
  const togglePin = usePinnedWorkspacesStore((s) => s.toggle);
  const extractMemory = useExtractMemory();
  const extractStatus = useExtractStatus(numericId);
  const isExtracting =
    (extractStatus.isSuccess && !!extractStatus.data?.data?.running) || extractMemory.isPending;
  const { totalFiles } = useWorkspaceDiff(sessionId);

  const bot = botContext?.bot;
  const task = botContext?.task;
  const { data: botProjects } = useBotProjects(bot?.id);
  const { projects: allProjects } = useProjectsWithStats('active');
  const updateBotTask = useUpdateBotTask(bot?.id ?? '', task?.id ?? '');
  const startBotTask = useStartBotTask(bot?.id ?? '', task?.id ?? '');
  const stopBotTask = useStopBotTask(bot?.id ?? '', task?.id ?? '');
  const deleteBotTask = useDeleteBotTask(bot?.id ?? '');

  const botProjectOptions = useMemo(() => {
    if (!bot) return [];
    const map = new Map<number, string>();
    projectsForOwner(allProjects ?? [], botOwnerRef(bot)).forEach((p) => map.set(p.id, p.name));
    (botProjects ?? []).forEach((bp) => {
      if (!map.has(bp.project_id)) map.set(bp.project_id, bp.project_name || `#${bp.project_id}`);
    });
    return Array.from(map.entries()).map(([id, name]) => ({ id, name }));
  }, [allProjects, botProjects, bot]);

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
  const canStartBotTask =
    !!task &&
    task.kind === 'agent' &&
    ['queued', 'failed', 'done', 'cancelled'].includes(task.status);
  const botTaskBusy =
    updateBotTask.isPending || startBotTask.isPending || stopBotTask.isPending || deleteBotTask.isPending;

  const handleTaskStatusChange = async (status: SessionStatus) => {
    if (!task) return;
    try {
      if (status === 'cancelled') {
        await stopBotTask.mutateAsync();
      } else {
        await updateBotTask.mutateAsync({ status });
      }
      invalidate();
      toast.success(tBots('context.taskUpdated'));
    } catch (err) {
      toast.error(`${tBots('context.taskUpdateFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleTaskProjectChange = async (projectId: number) => {
    if (!task) return;
    try {
      await updateBotTask.mutateAsync({ project_id: projectId });
      invalidate();
      toast.success(tBots('context.taskUpdated'));
    } catch (err) {
      toast.error(`${tBots('context.taskUpdateFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleStartBotTask = async () => {
    if (!task) return;
    try {
      await startBotTask.mutateAsync();
      invalidate();
      toast.success(tBots('context.startSuccess'));
    } catch (err) {
      toast.error(`${tBots('context.startFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleDeleteBotTask = async () => {
    if (!task || !bot) return;
    try {
      await deleteBotTask.mutateAsync(task.id);
      toast.success(tBots('context.taskDeleted'));
      setDeleteTaskOpen(false);
      navigate({ to: '/bots/$id', params: { id: String(bot.id) } });
    } catch (err) {
      toast.error(`${tBots('context.taskDeleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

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
          {session.bot_id != null && !botContext && (
            <span className="inline-flex items-center gap-0.5 rounded bg-brand-soft px-1 py-px text-[10px] font-medium text-brand">
              <BotIcon className="h-2.5 w-2.5" aria-hidden="true" />
              {tBots(`status.type.${session.kind}`, session.kind)}
            </span>
          )}
        </span>
        {botContext ? (
          <>
            <BotContextBar
              bot={botContext.bot}
              isMain={botContext.isMain}
              task={botContext.task}
              inline
            />
            {task ? (
              <span className="flex shrink-0 items-center gap-1">
                <BotTaskStatusBadge status={task.status} />
                <BotTaskChangesBadge count={task.changes_count} />
              </span>
            ) : (
              <span className="inline-flex shrink-0 items-center gap-1 rounded-sm bg-muted px-1.5 py-px text-[10px] font-medium text-muted-foreground">
                <CircleDot className="h-2.5 w-2.5" aria-hidden="true" />
                {t(`status.${session.status}`, session.status)}
              </span>
            )}
          </>
        ) : (
          <>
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
          </>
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
          {constantPanelButtons.map(({ id, icon: Icon, i18nKey }) => {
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
          {!isArchived && (
            <Button
              variant="ghost"
              onClick={onOpenSearch}
              aria-label={t('search.open')}
              title={t('search.openHint')}
              className={cn(toolbarBtn, 'text-warm-text-muted hover:bg-warm-muted hover:text-warm-text')}
            >
              <Search className="w-3.5 h-3.5" aria-hidden="true" />
              <span className="hidden sm:inline">{t('search.open')}</span>
            </Button>
          )}
          <span className="mx-1 h-4 w-px shrink-0 bg-warm-border" aria-hidden="true" />
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                aria-label={t('toolbar.more')}
                title={t('toolbar.more')}
                className={cn(toolbarBtn, 'text-warm-text-muted hover:bg-warm-muted hover:text-warm-text')}
              >
                <MoreHorizontal className="w-3.5 h-3.5" aria-hidden="true" />
                <span className="hidden sm:inline">{t('toolbar.more')}</span>
                <ChevronDown className="hidden h-3 w-3 sm:inline" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="max-h-[70vh] w-56 overflow-y-auto">
              {botContext && (
                <>
                  <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                    {tBots('context.bot')}
                  </DropdownMenuLabel>
                  <DropdownMenuItem className="gap-2" onSelect={() => setEditBotOpen(true)}>
                    <SquarePen className="h-3.5 w-3.5" aria-hidden="true" />
                    {tBots('context.editBot')}
                  </DropdownMenuItem>
                  {task && bot && (
                    <>
                      <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                        {tBots('context.task')}
                      </DropdownMenuLabel>
                      {canStartBotTask && (
                        <DropdownMenuItem
                          className="gap-2"
                          disabled={botTaskBusy}
                          onSelect={() => void handleStartBotTask()}
                        >
                          <Play className="h-3.5 w-3.5" aria-hidden="true" />
                          {tBots('context.startTask')}
                        </DropdownMenuItem>
                      )}
                      <DropdownMenuSub>
                        <DropdownMenuSubTrigger className="gap-2" disabled={botTaskBusy}>
                          <CircleDot className="h-3.5 w-3.5" aria-hidden="true" />
                          {tBots('context.taskStatus')}
                        </DropdownMenuSubTrigger>
                        <DropdownMenuSubContent>
                          {BOT_TASK_STATUSES.map((status) => (
                            <DropdownMenuItem
                              key={status}
                              disabled={botTaskBusy}
                              onSelect={() => void handleTaskStatusChange(status)}
                            >
                              {tBots(`status.task.${status}`)}
                            </DropdownMenuItem>
                          ))}
                        </DropdownMenuSubContent>
                      </DropdownMenuSub>
                      {botProjectOptions.length > 0 && (
                        <DropdownMenuSub>
                          <DropdownMenuSubTrigger className="gap-2" disabled={botTaskBusy}>
                            <FolderGit2 className="h-3.5 w-3.5" aria-hidden="true" />
                            {tBots('context.project')}
                          </DropdownMenuSubTrigger>
                          <DropdownMenuSubContent>
                            {botProjectOptions.map((p) => (
                              <DropdownMenuItem
                                key={p.id}
                                disabled={botTaskBusy}
                                onSelect={() => void handleTaskProjectChange(p.id)}
                              >
                                {p.name}
                              </DropdownMenuItem>
                            ))}
                          </DropdownMenuSubContent>
                        </DropdownMenuSub>
                      )}
                      <DropdownMenuItem
                        className="gap-2 text-destructive-text"
                        disabled={botTaskBusy}
                        onSelect={() => setDeleteTaskOpen(true)}
                      >
                        <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                        {tBots('context.deleteTask')}
                      </DropdownMenuItem>
                    </>
                  )}
                  <DropdownMenuSeparator />
                </>
              )}

              <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                {t('toolbar.groups.content')}
              </DropdownMenuLabel>
              {morePanelButtons.map(({ id, icon: Icon, i18nKey }) => {
                const isOpen = isPanelOpen(id);
                return (
                  <DropdownMenuItem
                    key={id}
                    className={cn('gap-2', isOpen && 'bg-brand-soft text-brand')}
                    onSelect={() => togglePanel(id)}
                  >
                    <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                    {t(i18nKey)}
                  </DropdownMenuItem>
                );
              })}

              <DropdownMenuSeparator />
              <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                {t('toolbar.groups.automation')}
              </DropdownMenuLabel>
              {botContext ? (
                <DropdownMenuItem
                  className="gap-2"
                  data-testid="more-automation-entry"
                  onSelect={() => setAutomationOpen(true)}
                >
                  <CalendarClock className="h-3.5 w-3.5" aria-hidden="true" />
                  {tBots('rail.automation')}
                </DropdownMenuItem>
              ) : (
                <DropdownMenuItem
                  className={cn('gap-2', isPanelOpen('schedules') && 'bg-brand-soft text-brand')}
                  data-testid="more-schedules-entry"
                  onSelect={() => togglePanel('schedules')}
                >
                  <AlarmClock className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('toolbar.panels.schedules')}
                </DropdownMenuItem>
              )}

              <DropdownMenuSeparator />
              <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                {t('toolbar.groups.other')}
              </DropdownMenuLabel>
              <WorkspaceDataButton workspaceId={numericId} asMenuItem />
              <DropdownMenuItem
                className="gap-2"
                disabled={isExtracting}
                onSelect={(e) => {
                  e.preventDefault();
                  extractMemory.mutate(numericId);
                }}
              >
                {isExtracting ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                ) : (
                  <Sparkles className="h-3.5 w-3.5" aria-hidden="true" />
                )}
                {t('toolbar.extractLearnings')}
              </DropdownMenuItem>
              {!personalMode && (
                <DropdownMenuItem
                  className="gap-2"
                  onSelect={() => setShareOpen(true)}
                >
                  <Share2 className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('share.toolbarButton')}
                </DropdownMenuItem>
              )}

              {(canStart || canStop || canRetry || session.kind !== 'main' || isArchived) && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                    {t('toolbar.groups.lifecycle')}
                  </DropdownMenuLabel>
                  {canStart && (
                    <DropdownMenuItem className="gap-2" disabled={busy} onSelect={() => startMut.mutate()}>
                      <Play className="h-3.5 w-3.5" aria-hidden="true" />
                      {tBots('context.startTask')}
                    </DropdownMenuItem>
                  )}
                  {canStop && (
                    <DropdownMenuItem className="gap-2" disabled={busy} onSelect={() => stopMut.mutate()}>
                      <Square className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('toolbar.stop')}
                    </DropdownMenuItem>
                  )}
                  {canRetry && (
                    <DropdownMenuItem className="gap-2" disabled={busy} onSelect={() => retryMut.mutate()}>
                      <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('toolbar.retry')}
                    </DropdownMenuItem>
                  )}
                  {!isArchived && session.kind !== 'main' && (
                    <DropdownMenuItem className="gap-2" disabled={busy} onSelect={() => archiveMut.mutate()}>
                      <Archive className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('toolbar.archive')}
                    </DropdownMenuItem>
                  )}
                  {isArchived && (
                    <DropdownMenuItem className="gap-2" disabled={busy} onSelect={() => restoreMut.mutate()}>
                      <ArchiveRestore className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('toolbar.restore')}
                    </DropdownMenuItem>
                  )}
                  {session.kind !== 'main' && (
                    <DropdownMenuItem
                      className="gap-2 text-destructive-text"
                      onSelect={() => void handleDelete()}
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('toolbar.delete')}
                    </DropdownMenuItem>
                  )}
                </>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      {botContext && (
        <BotFormDialog
          open={editBotOpen}
          onOpenChange={setEditBotOpen}
          bot={botContext.bot}
        />
      )}

      {botContext && (
        <Sheet open={automationOpen} onOpenChange={setAutomationOpen}>
          <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-lg">
            <SheetHeader>
              <SheetTitle>{tBots('rail.automation')}</SheetTitle>
              <SheetDescription>{tBots('automationCenter.description')}</SheetDescription>
            </SheetHeader>
            <div className="mt-4">
              <BotAutomationCenter botId={botContext.bot.id} initialTab="schedules" />
            </div>
          </SheetContent>
        </Sheet>
      )}

      {!personalMode && (
        <WorkspaceShareDialog
          open={shareOpen}
          onOpenChange={setShareOpen}
          workspaceId={sessionId}
        />
      )}

      {task && bot && (
        <AlertDialog open={deleteTaskOpen} onOpenChange={setDeleteTaskOpen}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{tBots('context.deleteTaskConfirmTitle')}</AlertDialogTitle>
              <AlertDialogDescription>{tBots('context.deleteTaskConfirmDesc')}</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel disabled={deleteBotTask.isPending}>
                {t('common:actions.cancel')}
              </AlertDialogCancel>
              <AlertDialogAction
                className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                disabled={deleteBotTask.isPending}
                onClick={(e) => {
                  e.preventDefault();
                  void handleDeleteBotTask();
                }}
              >
                {tBots('context.deleteTaskConfirmAction')}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </div>
  );
}
