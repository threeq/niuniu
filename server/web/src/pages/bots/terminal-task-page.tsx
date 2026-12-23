import { Link } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { useMemo } from 'react';
import { Group, Panel, Separator } from 'react-resizable-panels';
import { ExternalLink, TerminalSquare } from 'lucide-react';
import { useIsMobile } from '@/hooks/use-media-query';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import { useBotRuns } from '@/lib/hooks/use-bots';
import { botTaskDisplaySource, taskInstructions, taskSuggestedCommands } from '@/lib/bot-utils';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { WorkspaceSidebar } from '@/pages/workspaces/workspace-sidebar';
import { CollapsedSidebarRail } from '@/pages/workspaces/collapsed-sidebar-rail';
import { TerminalPanel } from '@/pages/workspaces/panels/terminal-panel';
import { BotContextBar } from '@/components/bots/bot-context-bar';
import { BotRightRail } from '@/components/bots/bot-right-rail';
import { BotAvatar, BotTaskStatusBadge } from '@/components/bots/bot-badge';
import type { Bot, BotTask } from '@/types/bot';

interface TerminalTaskPageProps {
  bot: Bot;
  task: BotTask;
}

function TaskInfoPanel({ bot, task }: { bot: Bot; task: BotTask }) {
  const { t } = useTranslation('bots');
  const { projects } = useProjectsWithStats('active');
  const { data: runs } = useBotRuns(bot.id, task.id);
  const projectName = useMemo(() => {
    if (task.project_id == null) return null;
    const match = (projects ?? []).find((p) => p.id === task.project_id);
    return match?.name ?? `#${task.project_id}`;
  }, [projects, task.project_id]);
  const instructions = taskInstructions(task);
  const suggestedCommands = taskSuggestedCommands(task);
  const sortedRuns = [...(runs ?? [])].sort((a, b) => b.id - a.id);

  return (
    <div className="flex h-full flex-col overflow-y-auto p-3" data-testid="terminal-task-info">
      <section className="flex flex-col gap-1">
        <h3 className="text-xs font-semibold text-foreground">{t('task.description')}</h3>
        <p className="whitespace-pre-wrap text-xs leading-relaxed text-muted-foreground">
          {instructions || t('task.noDescription')}
        </p>
      </section>

      {suggestedCommands.length > 0 && (
        <section className="mt-3 flex flex-col gap-1 border-t pt-3">
          <h3 className="text-xs font-semibold text-foreground">{t('task.suggestedCommands')}</h3>
          <p className="text-[11px] text-muted-foreground">{t('task.suggestedCommandsHint')}</p>
          <div className="flex flex-col gap-1">
            {suggestedCommands.map((cmd, index) => (
              <code
                key={`${index}-${cmd}`}
                className="block overflow-x-auto rounded-md border border-warm-border bg-warm-muted px-2 py-1 font-mono text-xs text-foreground"
              >
                {cmd}
              </code>
            ))}
          </div>
        </section>
      )}

      <dl className="mt-3 grid grid-cols-3 gap-x-2 gap-y-2 border-t pt-3 text-xs">
        <dt className="text-muted-foreground">{t('task.source')}</dt>
        <dd className="col-span-2 flex min-w-0 items-center gap-1 text-foreground">
          <span>{t(`source.${botTaskDisplaySource(task)}`)}</span>
          {task.source_ref && (
            <span className="truncate text-[11px] text-muted-foreground">({task.source_ref})</span>
          )}
        </dd>

        <dt className="text-muted-foreground">{t('task.project')}</dt>
        <dd className="col-span-2 min-w-0 text-foreground">
          {task.project_id != null ? (
            <Link
              to="/projects/$id"
              params={{ id: String(task.project_id) }}
              className="inline-flex items-center gap-1 truncate text-brand hover:underline"
            >
              {projectName || `#${task.project_id}`}
              <ExternalLink className="h-3 w-3" aria-hidden="true" />
            </Link>
          ) : (
            <span className="text-muted-foreground">{t('task.noProject')}</span>
          )}
        </dd>

        <dt className="text-muted-foreground">{t('task.workspaceId')}</dt>
        <dd className="col-span-2 font-mono tabular-nums text-foreground">
          {task.workspace_id != null ? `!${task.workspace_id}` : '—'}
        </dd>

        <dt className="text-muted-foreground">{t('task.createdAt')}</dt>
        <dd className="col-span-2 text-foreground">
          {new Date(task.created_at).toLocaleString()}
        </dd>
      </dl>

      <section className="mt-3 flex flex-col gap-1 border-t pt-3">
        <h3 className="text-xs font-semibold text-foreground">{t('task.runs')}</h3>
        {sortedRuns.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('task.noRuns')}</p>
        ) : (
          <div className="flex flex-col gap-1">
            {sortedRuns.map((run) => (
              <div key={run.id} className="flex items-center gap-2 text-xs">
                <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
                <span className="min-w-0 flex-1 truncate text-foreground">
                  {run.input_summary || run.trigger_type}
                </span>
                <span className="text-muted-foreground">{run.status}</span>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}

export function TerminalTaskPage({ bot, task }: TerminalTaskPageProps) {
  const { t } = useTranslation('bots');
  const isMobile = useIsMobile();
  const isSidebarOpen = useWorkspacePanelStore((s) => s.isSidebarOpen);
  const workspaceId = task.workspace_id != null ? String(task.workspace_id) : null;

  const terminalSurface = workspaceId ? (
    <TerminalPanel workspaceId={workspaceId} />
  ) : (
    <div className="flex h-full flex-col items-center justify-center gap-1 text-sm text-muted-foreground">
      <TerminalSquare className="h-5 w-5" aria-hidden="true" />
      <span className="font-medium text-foreground">{t('task.noWorkspace')}</span>
      <span className="text-xs">{t('task.noWorkspaceHint')}</span>
    </div>
  );

  return (
    <div className="flex h-full">
      {!isMobile && (isSidebarOpen ? <WorkspaceSidebar /> : <CollapsedSidebarRail />)}

      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex h-10 shrink-0 items-center gap-2 border-b border-warm-border bg-warm-muted px-3">
          <Link
            to="/bots/$id"
            params={{ id: String(bot.id) }}
            className="flex min-w-0 items-center gap-1.5 rounded-md px-1 py-0.5 hover:bg-accent"
            title={t('sidebar.openBot')}
          >
            <BotAvatar bot={bot} className="h-4 w-4" />
            <span className="truncate text-xs font-medium text-foreground">{bot.name}</span>
          </Link>
          <span className="text-muted-foreground/60">/</span>
          <span className="min-w-0 truncate text-sm font-medium text-foreground">{task.title}</span>
          <BotTaskStatusBadge status={task.status} />
        </div>

        <BotContextBar bot={bot} task={task} />

        <div className="flex min-h-0 flex-1">
          {isMobile ? (
            <div className="flex min-w-0 flex-1 flex-col">
              <div className="min-h-0 flex-1">{terminalSurface}</div>
              <div className="max-h-64 min-h-0 border-t"><TaskInfoPanel bot={bot} task={task} /></div>
            </div>
          ) : (
            <Group orientation="horizontal" className="min-w-0 flex-1">
              <Panel id="terminal" defaultSize={70} minSize={40}>
                {terminalSurface}
              </Panel>
              <Separator id="sep-task-info" className="w-1 shrink-0 bg-border transition-colors hover:bg-brand/40" />
              <Panel id="task-info" defaultSize={30} minSize={20}>
                <TaskInfoPanel bot={bot} task={task} />
              </Panel>
            </Group>
          )}
          {!isMobile && <BotRightRail bot={bot} currentTask={task} />}
        </div>
      </div>
    </div>
  );
}
