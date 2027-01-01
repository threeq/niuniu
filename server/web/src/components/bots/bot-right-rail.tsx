import { useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import {
  Activity,
  BarChart3,
  Bot as BotIcon,
  Brain,
  CalendarClock,
  FlaskConical,
  GitBranch,
  ListTodo,
  MessageSquare,
  MessagesSquare,
  Plug,
  RefreshCw,
  ShieldAlert,
  Sparkles,
  SquarePen,
  Workflow,
} from 'lucide-react';
import { toast } from 'sonner';
import { cn } from '@/lib/utils';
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
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet';
import {
  useBotProjects,
  useBotRuns,
  useBotTasks,
  useResetBotMain,
} from '@/lib/hooks/use-bots';
import { botTaskDisplaySource, botTemplateById, sortTasksByRecentActivity } from '@/lib/bot-utils';
import { parseBotSettings, type Bot } from '@/types/bot';
import type { Session, SessionKind } from '@/types/api';
import {
  BotAvatar,
  BotStatusBadge,
  BotTaskChangesBadge,
  BotTaskStatusBadge,
  BotTaskTypeBadge,
} from './bot-badge';
import { BotFormDialog } from './bot-form-dialog';
import { BotAssetsPanel } from './bot-assets-panel';
import { BotConnectionsPanel } from './bot-connections-panel';
import { BotMemoryPanel } from './bot-memory-panel';
import { BotAutomationCenter } from './bot-automation-center';
import { BotStatsPanel } from './bot-stats-panel';
import { BotEvaluationPanel } from './bot-evaluation-panel';
import { BotSecurityPanel } from './bot-security-panel';
import { CreateBotTaskDialog } from './create-bot-task-dialog';
import { BotTaskMessagesPanel } from './bot-task-messages-panel';
import { BotTaskDagPanel } from './bot-task-dag-panel';
import { TaskSceneSelectionSummary } from './task-scene-selection-summary';
import { BotGroupsManager } from './bot-groups-manager';
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip';

type RailPanel =
  | 'overview'
  | 'groups'
  | 'tasks'
  | 'messages'
  | 'dependencies'
  | 'scene'
  | 'memory'
  | 'automation'
  | 'connections'
  | 'runs'
  | 'versions'
  | 'stats'
  | 'evaluation'
  | 'security'
  | null;

interface BotRightRailProps {
  bot: Bot;
  isMain?: boolean;
  currentTask?: Session;
  className?: string;
  /** Render without the outer w-10 rail chrome so it can sit inside a shared right rail. */
  embedded?: boolean;
  /**
   * `rail` (default): compact icon rail.
   * `management`: grouped menu used inside the Bot management side panel.
   */
  mode?: 'rail' | 'management';
}

export function BotRightRail({
  bot,
  isMain = false,
  currentTask,
  className,
  embedded = false,
  mode = 'rail',
}: BotRightRailProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const [panel, setPanel] = useState<RailPanel>(null);
  const [editOpen, setEditOpen] = useState(false);
  const [resetOpen, setResetOpen] = useState(false);
  const [createTaskType, setCreateTaskType] = useState<SessionKind | null>(null);

  const { data: projects } = useBotProjects(bot.id);
  const { data: tasks } = useBotTasks(bot.id);
  const { data: runs } = useBotRuns(bot.id);
  const resetMain = useResetBotMain(bot.id);
  const settings = parseBotSettings(bot.settings);
  const template = botTemplateById(settings.template);

  const sortedTasks = sortTasksByRecentActivity(tasks ?? []);
  const sortedRuns = [...(runs ?? [])].sort((a, b) => b.id - a.id);
  // Terminal tasks already show the scene summary inside TaskInfoPanel; only
  // agent tasks surface it through the rail to avoid duplicating it.
  const showTaskScene = !!currentTask && currentTask.kind !== 'terminal';

  const handleReset = async () => {
    try {
      await resetMain.mutateAsync();
      toast.success(t('context.resetSuccess'));
      setResetOpen(false);
      setPanel(null);
    } catch (err) {
      toast.error(`${t('context.resetFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const railButtonClass = cn(
    'h-8 w-8 rounded-md text-warm-text-muted hover:bg-warm-muted hover:text-warm-text',
  );

  const navItems: Array<{
    id: Exclude<RailPanel, null>;
    icon: React.ComponentType<{ className?: string }>;
    labelKey: string;
  }> = [
    { id: 'overview', icon: BotIcon, labelKey: 'rail.overview' },
    { id: 'groups', icon: MessagesSquare, labelKey: 'rail.groups' },
    { id: 'tasks', icon: ListTodo, labelKey: 'rail.tasks' },
    ...(currentTask
      ? [
          { id: 'messages' as const, icon: MessageSquare, labelKey: 'rail.messages' },
          { id: 'dependencies' as const, icon: Workflow, labelKey: 'rail.dependencies' },
          ...(showTaskScene
            ? [{ id: 'scene' as const, icon: Sparkles, labelKey: 'rail.scene' }]
            : []),
        ]
      : []),
    { id: 'memory', icon: Brain, labelKey: 'rail.memory' },
    { id: 'automation', icon: CalendarClock, labelKey: 'rail.automation' },
    { id: 'connections', icon: Plug, labelKey: 'rail.connections' },
    { id: 'runs', icon: Activity, labelKey: 'rail.runs' },
    { id: 'versions', icon: GitBranch, labelKey: 'rail.versions' },
    { id: 'stats', icon: BarChart3, labelKey: 'rail.stats' },
    { id: 'evaluation', icon: FlaskConical, labelKey: 'rail.evaluation' },
    { id: 'security', icon: ShieldAlert, labelKey: 'rail.security' },
  ];

  const navItemById = new Map(navItems.map((item) => [item.id, item]));
  const pickItems = (ids: Array<Exclude<RailPanel, null>>) =>
    ids
      .map((id) => navItemById.get(id))
      .filter((item): item is (typeof navItems)[number] => Boolean(item));
  const managementGroups: Array<{
    labelKey: string;
    items: typeof navItems;
  }> = [
    {
      labelKey: 'rail.managementGroups.overview',
      items: pickItems(['overview', 'groups', 'memory']),
    },
    ...(currentTask
      ? [
          {
            labelKey: 'rail.managementGroups.currentTask',
            items: pickItems(showTaskScene ? ['messages', 'dependencies', 'scene'] : ['messages', 'dependencies']),
          },
        ]
      : []),
    {
      labelKey: 'rail.managementGroups.integration',
      items: pickItems(['automation', 'connections']),
    },
    {
      labelKey: 'rail.managementGroups.runtime',
      items: pickItems(['runs', 'versions', 'stats', 'evaluation', 'security']),
    },
  ];

  return (
    <TooltipProvider delayDuration={150}>
      <>
      {mode === 'management' ? (
        <div
          className={cn('flex flex-col gap-3 p-2', className)}
          data-testid="bot-right-rail"
          data-mode="management"
        >
          {managementGroups.map((group) => (
            <div key={group.labelKey} className="flex flex-col gap-0.5">
              <div className="px-1.5 pb-0.5 text-[10px] font-medium text-muted-foreground">
                {t(group.labelKey)}
              </div>
              {group.items.map(({ id, icon: Icon, labelKey }) => (
                <Button
                  key={id}
                  type="button"
                  variant="ghost"
                  aria-label={t(labelKey)}
                  aria-pressed={panel === id}
                  className={cn(
                    'h-8 w-full justify-start gap-2 px-1.5 text-xs font-normal text-warm-text hover:bg-warm-muted',
                    panel === id && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand',
                  )}
                  onClick={() => setPanel(id)}
                >
                  <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  <span className="truncate">{t(labelKey)}</span>
                </Button>
              ))}
            </div>
          ))}
        </div>
      ) : (
        <div
          className={cn(
            embedded
              ? 'flex flex-col items-center gap-1'
              : 'flex w-10 shrink-0 flex-col items-center gap-1 border-l border-warm-border bg-warm-muted py-2',
            className,
          )}
          data-testid="bot-right-rail"
        >
          {navItems.map(({ id, icon: Icon, labelKey }) => (
            <Tooltip key={id}>
              <TooltipTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label={t(labelKey)}
                  aria-pressed={panel === id}
                  className={cn(railButtonClass, panel === id && 'bg-brand-soft text-brand')}
                  onClick={() => setPanel(id)}
                >
                  <Icon className="h-4 w-4" aria-hidden="true" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="left" className="text-xs">
                {t(labelKey)}
              </TooltipContent>
            </Tooltip>
          ))}
        </div>
      )}

      <Sheet open={panel === 'overview'} onOpenChange={(open) => setPanel(open ? 'overview' : null)}>
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle className="flex items-center gap-2">
              <BotAvatar bot={bot} />
              <span className="truncate">{bot.name}</span>
              <BotStatusBadge status={bot.status} />
            </SheetTitle>
            <SheetDescription>
              {bot.description || t('overview.description')}
            </SheetDescription>
          </SheetHeader>
          <div className="mt-4 flex flex-col gap-4">
            <div className="flex flex-wrap gap-2">
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-8 gap-1 text-xs"
                onClick={() => setEditOpen(true)}
              >
                <SquarePen className="h-3.5 w-3.5" aria-hidden="true" />
                {t('overview.edit')}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-8 text-xs"
                onClick={() => {
                  setPanel(null);
                  setCreateTaskType('agent');
                }}
              >
                {t('overview.createAgentTask')}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-8 text-xs"
                onClick={() => {
                  setPanel(null);
                  setCreateTaskType('terminal');
                }}
              >
                {t('overview.createTerminalTask')}
              </Button>
              {isMain && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-8 gap-1 text-xs"
                  onClick={() => setResetOpen(true)}
                >
                  <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('overview.resetMain')}
                </Button>
              )}
            </div>

            <dl className="grid grid-cols-3 gap-x-2 gap-y-2 text-xs">
              <dt className="text-muted-foreground">{t('overview.status')}</dt>
              <dd className="col-span-2">
                <BotStatusBadge status={bot.status} />
              </dd>
              <dt className="text-muted-foreground">{t('overview.template')}</dt>
              <dd className="col-span-2 text-foreground">{t(template.labelKey)}</dd>
              <dt className="text-muted-foreground">{t('overview.cliType')}</dt>
              <dd className="col-span-2 text-foreground">{settings.cli_type || 'claude'}</dd>
              <dt className="text-muted-foreground">{t('overview.model')}</dt>
              <dd className="col-span-2 truncate text-foreground">
                {settings.model || '—'}
              </dd>
              <dt className="text-muted-foreground">{t('overview.projects')}</dt>
              <dd className="col-span-2 flex flex-col gap-1">
                {!projects || projects.length === 0 ? (
                  <span className="text-muted-foreground">{t('overview.noProjects')}</span>
                ) : (
                  projects.map((p) => (
                    <span key={p.project_id} className="flex items-center gap-1 text-foreground">
                      <span className="truncate">{p.project_name || `#${p.project_id}`}</span>
                      {(p.is_default || p.project_id === bot.default_project_id) && (
                        <span className="rounded bg-brand-soft px-1 py-px text-[10px] text-brand">
                          {t('overview.default')}
                        </span>
                      )}
                    </span>
                  ))
                )}
              </dd>
              <dt className="text-muted-foreground">{t('overview.soul')}</dt>
              <dd className="col-span-2 whitespace-pre-wrap text-foreground">
                {settings.soul || <span className="text-muted-foreground">{t('overview.noSoul')}</span>}
              </dd>
            </dl>

            <div className="flex flex-col gap-2 border-t pt-3">
              <h4 className="text-xs font-semibold text-foreground">{t('overview.tasks')}</h4>
              {sortedTasks.length === 0 ? (
                <p className="text-xs text-muted-foreground">{t('overview.noTasks')}</p>
              ) : (
                sortedTasks.slice(0, 8).map((task) => (
                  <button
                    key={task.id}
                    type="button"
                    onClick={() => {
                      setPanel(null);
                      navigate({
                        to: '/sessions/$sessionId',
                        params: { sessionId: String(task.id) },
                      });
                    }}
                    className="flex items-center gap-1.5 rounded-md px-1 py-1 text-left text-xs hover:bg-accent"
                  >
                    <BotTaskTypeBadge type={task.kind} />
                    <span className="shrink-0 text-[11px] font-medium tabular-nums text-muted-foreground">
                      #{task.id}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-foreground">{task.title}</span>
                    <BotTaskChangesBadge count={task.changes_count} />
                    <BotTaskStatusBadge status={task.status} />
                  </button>
                ))
              )}
            </div>

            <div className="flex flex-col gap-2 border-t pt-3">
              <h4 className="text-xs font-semibold text-foreground">{t('overview.runs')}</h4>
              {sortedRuns.length === 0 ? (
                <p className="text-xs text-muted-foreground">{t('overview.noRuns')}</p>
              ) : (
                sortedRuns.slice(0, 8).map((run) => (
                  <div key={run.id} className="flex items-center gap-2 text-xs">
                    <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
                    <span className="min-w-0 flex-1 truncate text-foreground">
                      {run.input_summary || run.trigger_type}
                    </span>
                    <span className="text-muted-foreground">{run.status}</span>
                  </div>
                ))
              )}
            </div>
          </div>
        </SheetContent>
      </Sheet>

      <Sheet open={panel === 'tasks'} onOpenChange={(open) => setPanel(open ? 'tasks' : null)}>
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.tasks')}</SheetTitle>
            <SheetDescription>{t('overview.tasks')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4 flex flex-col gap-1">
            {sortedTasks.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('overview.noTasks')}</p>
            ) : (
              sortedTasks.map((task) => (
                <button
                  key={task.id}
                  type="button"
                  onClick={() => {
                    setPanel(null);
                    navigate({
                      to: '/sessions/$sessionId',
                      params: { sessionId: String(task.id) },
                    });
                  }}
                  className="flex flex-col gap-0.5 rounded-md px-2 py-1.5 text-left hover:bg-accent"
                >
                  <span className="flex items-center gap-1.5">
                    <BotTaskTypeBadge type={task.kind} />
                    <span className="shrink-0 text-xs font-medium tabular-nums text-muted-foreground">
                      #{task.id}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-sm text-foreground">
                      {task.title}
                    </span>
                    <BotTaskChangesBadge count={task.changes_count} />
                    <BotTaskStatusBadge status={task.status} />
                  </span>
                  <span className="text-[11px] text-muted-foreground">
                    {t(`source.${botTaskDisplaySource(task)}`)} · {new Date(task.last_activity_at ?? task.updated_at).toLocaleString()}
                  </span>
                </button>
              ))
            )}
          </div>
        </SheetContent>
      </Sheet>

      <Sheet open={panel === 'messages'} onOpenChange={(open) => setPanel(open ? 'messages' : null)}>
        <SheetContent side="right" className="flex w-full flex-col gap-3 overflow-hidden sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.messages')}</SheetTitle>
            <SheetDescription>{currentTask?.title ?? ''}</SheetDescription>
          </SheetHeader>
          {currentTask && (
            <div className="min-h-0 flex-1">
              <BotTaskMessagesPanel
                botId={bot.id}
                taskId={currentTask.id}
                taskStatus={currentTask.status}
              />
            </div>
          )}
        </SheetContent>
      </Sheet>

      <Sheet open={panel === 'dependencies'} onOpenChange={(open) => setPanel(open ? 'dependencies' : null)}>
        <SheetContent side="right" className="flex w-full flex-col gap-3 overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.dependencies')}</SheetTitle>
            <SheetDescription>{currentTask?.title ?? ''}</SheetDescription>
          </SheetHeader>
          {currentTask && (
            <BotTaskDagPanel botId={bot.id} taskId={currentTask.id} />
          )}
        </SheetContent>
      </Sheet>

      <Sheet open={panel === 'scene'} onOpenChange={(open) => setPanel(open ? 'scene' : null)}>
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.scene')}</SheetTitle>
            <SheetDescription>{currentTask?.title ?? ''}</SheetDescription>
          </SheetHeader>
          {currentTask && (
            <TaskSceneSelectionSummary session={currentTask} className="mt-4" />
          )}
        </SheetContent>
      </Sheet>

      <Sheet open={panel === 'runs'} onOpenChange={(open) => setPanel(open ? 'runs' : null)}>
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.runs')}</SheetTitle>
            <SheetDescription>{t('overview.runs')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4 flex flex-col gap-2">
            {sortedRuns.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('overview.noRuns')}</p>
            ) : (
              sortedRuns.map((run) => (
                <div key={run.id} className="flex flex-col gap-0.5 border-b pb-2 text-xs">
                  <span className="flex items-center gap-2">
                    <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
                    <span className="min-w-0 flex-1 truncate text-foreground">
                      {run.input_summary || run.trigger_type}
                    </span>
                    <span className="text-muted-foreground">{run.status}</span>
                  </span>
                  <span className="text-[11px] text-muted-foreground">
                    {new Date(run.created_at).toLocaleString()}
                  </span>
                </div>
              ))
            )}
          </div>
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'groups'}
        onOpenChange={(open) => setPanel(open ? 'groups' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('groups.title')}</SheetTitle>
            <SheetDescription>{t('groups.description')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4">
            <BotGroupsManager bot={bot} />
          </div>
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'memory'}
        onOpenChange={(open) => setPanel(open ? 'memory' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-2xl">
          <SheetHeader>
            <SheetTitle>{t('rail.memory')}</SheetTitle>
            <SheetDescription>{t('memoryCenter.description')}</SheetDescription>
          </SheetHeader>
          <BotMemoryPanel botId={bot.id} />
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'versions'}
        onOpenChange={(open) => setPanel(open ? 'versions' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-lg">
          <SheetHeader>
            <SheetTitle>{t('rail.versions')}</SheetTitle>
            <SheetDescription>{t('asset.description')}</SheetDescription>
          </SheetHeader>
          <BotAssetsPanel botId={bot.id} />
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'automation'}
        onOpenChange={(open) => setPanel(open ? 'automation' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-lg">
          <SheetHeader>
            <SheetTitle>{t('rail.automation')}</SheetTitle>
            <SheetDescription>{t('automationCenter.description')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4">
            <BotAutomationCenter
              botId={bot.id}
              onLocateItem={(item) => {
                setPanel(null);
                if (item.source === 'project_system' && item.project_id != null) {
                  navigate({
                    to: '/projects/$id',
                    params: { id: String(item.project_id) },
                  });
                } else if (item.session_id != null) {
                  navigate({
                    to: '/sessions/$sessionId',
                    params: { sessionId: String(item.session_id) },
                  });
                }
              }}
            />
          </div>
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'stats'}
        onOpenChange={(open) => setPanel(open ? 'stats' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.stats')}</SheetTitle>
            <SheetDescription>{t('observability.description')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4">
            <BotStatsPanel botId={bot.id} />
          </div>
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'evaluation'}
        onOpenChange={(open) => setPanel(open ? 'evaluation' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.evaluation')}</SheetTitle>
            <SheetDescription>{t('evaluation.description')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4">
            <BotEvaluationPanel botId={bot.id} />
          </div>
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'security'}
        onOpenChange={(open) => setPanel(open ? 'security' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.security')}</SheetTitle>
            <SheetDescription>{t('security.description')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4">
            <BotSecurityPanel botId={bot.id} />
          </div>
        </SheetContent>
      </Sheet>

      <Sheet
        open={panel === 'connections'}
        onOpenChange={(open) => setPanel(open ? 'connections' : null)}
      >
        <SheetContent side="right" className="w-full overflow-y-auto sm:w-4/5 sm:max-w-md">
          <SheetHeader>
            <SheetTitle>{t('rail.connections')}</SheetTitle>
            <SheetDescription>{t('connection.description')}</SheetDescription>
          </SheetHeader>
          <div className="mt-4">
            <BotConnectionsPanel botId={bot.id} />
          </div>
        </SheetContent>
      </Sheet>

      <BotFormDialog open={editOpen} onOpenChange={setEditOpen} bot={bot} />

      {createTaskType && (
        <CreateBotTaskDialog
          open={!!createTaskType}
          onOpenChange={(open) => {
            if (!open) setCreateTaskType(null);
          }}
          bot={bot}
          initialType={createTaskType}
          onCreated={(task) =>
            navigate({
              to: '/sessions/$sessionId',
              params: { sessionId: String(task.id) },
            })
          }
        />
      )}

      <AlertDialog open={resetOpen} onOpenChange={setResetOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('context.resetConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('context.resetConfirmDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={resetMain.isPending}>
              {t('common:actions.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={resetMain.isPending}
              onClick={(e) => {
                e.preventDefault();
                void handleReset();
              }}
            >
              {t('context.resetConfirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      </>
    </TooltipProvider>
  );
}