import { useMemo, useState } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { Bot as BotIcon, Pencil, Play, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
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
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import {
  useBotProjects,
  useDeleteBotTask,
  useStartBotTask,
  useStopBotTask,
  useUpdateBot,
  useUpdateBotTask,
} from '@/lib/hooks/use-bots';
import { parseBotSettings, type Bot } from '@/types/bot';
import type { Session, SessionStatus } from '@/types/api';
import { botOwnerRef, projectsForOwner } from '@/lib/bot-utils';
import {
  BotAvatar,
  BotTaskChangesBadge,
  BotTaskStatusBadge,
  BotTaskTypeBadge,
} from './bot-badge';
import { BotFormDialog } from './bot-form-dialog';

interface BotContextBarProps {
  bot: Bot;
  isMain?: boolean;
  task?: Session;
}

const TASK_STATUSES: SessionStatus[] = [
  'queued',
  'running',
  'needs_review',
  'waiting_human',
  'attention',
  'blocked',
  'done',
  'failed',
  'cancelled',
  'archived',
];

export function BotContextBar({ bot, isMain = false, task }: BotContextBarProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const [editOpen, setEditOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const { data: botProjects } = useBotProjects(bot.id);
  const { projects: allProjects } = useProjectsWithStats('active');
  const updateTask = useUpdateBotTask(bot.id, task?.id ?? '');
  const startTask = useStartBotTask(bot.id, task?.id ?? '');
  const stopTask = useStopBotTask(bot.id, task?.id ?? '');
  const deleteTask = useDeleteBotTask(bot.id);
  const updateBot = useUpdateBot(bot.id);
  const settings = parseBotSettings(bot.settings);
  const contextProjectId =
    typeof settings.context_project_id === 'number' ? settings.context_project_id : null;

  const projectOptions = useMemo(() => {
    const map = new Map<number, string>();
    projectsForOwner(allProjects ?? [], botOwnerRef(bot)).forEach((p) => map.set(p.id, p.name));
    (botProjects ?? []).forEach((bp) => {
      if (!map.has(bp.project_id)) map.set(bp.project_id, bp.project_name || `#${bp.project_id}`);
    });
    return Array.from(map.entries()).map(([id, name]) => ({ id, name }));
  }, [allProjects, botProjects, bot]);

  const contextProjectOptions = useMemo(() => {
    if (botProjects && botProjects.length > 0) {
      return botProjects.map((bp) => ({
        id: bp.project_id,
        name: bp.project_name || `#${bp.project_id}`,
      }));
    }
    return projectOptions;
  }, [botProjects, projectOptions]);

  const activeContextProjectId =
    contextProjectId !== null && contextProjectOptions.some((p) => p.id === contextProjectId)
      ? contextProjectId
      : null;

  const handleStatusChange = async (status: SessionStatus) => {
    if (!task) return;
    try {
      if (status === 'cancelled') {
        await stopTask.mutateAsync();
      } else {
        await updateTask.mutateAsync({ status });
      }
      toast.success(t('context.taskUpdated'));
    } catch (err) {
      toast.error(`${t('context.taskUpdateFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleProjectChange = async (value: string) => {
    if (!task) return;
    try {
      await updateTask.mutateAsync({ project_id: Number(value) });
      toast.success(t('context.taskUpdated'));
    } catch (err) {
      toast.error(`${t('context.taskUpdateFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleContextProjectChange = async (value: string) => {
    try {
      await updateBot.mutateAsync({
        settings: {
          ...settings,
          context_project_id: value === 'none' ? null : Number(value),
        },
      });
      toast.success(t('context.currentProjectUpdated'));
    } catch (err) {
      toast.error(
        `${t('context.currentProjectUpdateFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    }
  };

  const handleDelete = async () => {
    if (!task) return;
    try {
      await deleteTask.mutateAsync(task.id);
      toast.success(t('context.taskDeleted'));
      setDeleteOpen(false);
      navigate({ to: '/bots/$id', params: { id: String(bot.id) } });
    } catch (err) {
      toast.error(`${t('context.taskDeleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const canStartTask =
    !!task &&
    task.kind === 'agent' &&
    (task.status === 'queued' ||
      task.status === 'failed' ||
      task.status === 'done' ||
      task.status === 'cancelled');
  const busy =
    updateTask.isPending || startTask.isPending || stopTask.isPending || deleteTask.isPending;

  const handleStartTask = async () => {
    if (!task) return;
    try {
      await startTask.mutateAsync();
      toast.success(t('context.startSuccess'));
    } catch (err) {
      toast.error(`${t('context.startFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  return (
    <>
      <div
        className="flex min-h-9 shrink-0 flex-wrap items-center gap-2 border-b border-warm-border bg-warm-surface px-3 py-1.5"
        data-testid="bot-context-bar"
      >
        <Link
          to="/bots/$id"
          params={{ id: String(bot.id) }}
          className="flex min-w-0 items-center gap-1.5 rounded-md px-1 py-0.5 text-xs font-medium text-brand hover:bg-brand-soft"
          title={t('sidebar.openBot')}
        >
          <BotAvatar bot={bot} className="h-4 w-4" />
          <span className="truncate max-w-40">{bot.name}</span>
        </Link>
        <span className="text-muted-foreground/60">/</span>

        {isMain || !task ? (
          <>
            <span className="flex items-center gap-1 text-xs font-medium text-foreground">
              <BotIcon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
              {t('context.mainConversation')}
            </span>
            <label className="flex items-center gap-1 text-[11px] text-muted-foreground">
              {t('context.currentProject')}
              <Select
                value={activeContextProjectId !== null ? String(activeContextProjectId) : 'none'}
                onValueChange={(v) => void handleContextProjectChange(v)}
                disabled={updateBot.isPending || contextProjectOptions.length === 0}
              >
                <SelectTrigger className="h-7 w-36 text-xs" aria-label={t('context.currentProject')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="none">{t('context.noProject')}</SelectItem>
                  {contextProjectOptions.map((p) => (
                    <SelectItem key={p.id} value={String(p.id)}>
                      {p.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </label>
            <span className="ml-auto">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-7 gap-1 px-2 text-xs"
                onClick={() => setEditOpen(true)}
              >
                <Pencil className="h-3 w-3" aria-hidden="true" />
                {t('context.editBot')}
              </Button>
            </span>
          </>
        ) : (
          <>
            <span className="flex min-w-0 items-center gap-1.5">
              <BotTaskTypeBadge type={task.kind} />
              <span className="shrink-0 text-[11px] font-medium tabular-nums text-muted-foreground">
                #{task.id}
              </span>
              <span className="min-w-0 truncate text-xs font-medium text-foreground">
                {task.title}
              </span>
              <BotTaskStatusBadge status={task.status} />
              <BotTaskChangesBadge count={task.changes_count} />
            </span>
            <span className="ml-auto flex flex-wrap items-center gap-1.5">
              <label className="flex items-center gap-1 text-[11px] text-muted-foreground">
                {t('context.project')}
                <Select
                  value={task.project_id != null ? String(task.project_id) : 'none'}
                  onValueChange={handleProjectChange}
                  disabled={busy || projectOptions.length === 0}
                >
                  <SelectTrigger className="h-7 w-36 text-xs" aria-label={t('context.project')}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {task.project_id == null && (
                      <SelectItem value="none">{t('context.noProject')}</SelectItem>
                    )}
                    {projectOptions.map((p) => (
                      <SelectItem key={p.id} value={String(p.id)}>
                        {p.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </label>
              {canStartTask && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-7 gap-1 px-2 text-xs"
                  disabled={busy}
                  onClick={() => void handleStartTask()}
                >
                  <Play className="h-3 w-3" aria-hidden="true" />
                  {t('context.startTask')}
                </Button>
              )}
              <Select
                value={task.status}
                onValueChange={(v) => void handleStatusChange(v as SessionStatus)}
                disabled={busy}
              >
                <SelectTrigger className="h-7 w-32 text-xs" aria-label={t('context.taskStatus')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {TASK_STATUSES.map((status) => (
                    <SelectItem key={status} value={status}>
                      {t(`status.task.${status}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
                aria-label={t('context.deleteTask')}
                title={t('context.deleteTask')}
                disabled={busy}
                onClick={() => setDeleteOpen(true)}
              >
                <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            </span>
          </>
        )}
      </div>

      <BotFormDialog open={editOpen} onOpenChange={setEditOpen} bot={bot} />

      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('context.deleteTaskConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('context.deleteTaskConfirmDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteTask.isPending}>
              {t('common:actions.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={deleteTask.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleDelete();
              }}
            >
              {t('context.deleteTaskConfirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
