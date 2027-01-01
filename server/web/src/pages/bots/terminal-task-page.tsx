import { Link } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Group, Panel, Separator } from 'react-resizable-panels';
import { ExternalLink, TerminalSquare } from 'lucide-react';
import { useIsMobile } from '@/hooks/use-media-query';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import { listSessionRuns } from '@/lib/api';
import { botTaskDisplaySource, taskInstructions, taskSuggestedCommands } from '@/lib/bot-utils';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { SessionSidebar } from '@/pages/sessions/session-sidebar';
import { CollapsedSidebarRail } from '@/pages/sessions/collapsed-sidebar-rail';
import { TerminalPanel } from '@/pages/sessions/panels/terminal-panel';
import { BotContextBar } from '@/components/bots/bot-context-bar';
import { BotRightRail } from '@/components/bots/bot-right-rail';
import { BotAvatar, BotTaskStatusBadge } from '@/components/bots/bot-badge';
import { TaskSceneSelectionSummary } from '@/components/bots/task-scene-selection-summary';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';

interface TerminalTaskPageProps {
  session: Session;
  bot?: Bot;
}

function TaskInfoPanel({ session }: { session: Session }) {
  const { t } = useTranslation('bots');
  const { projects } = useProjectsWithStats('active');
  const sessionId = String(session.id);
  const { data: runs } = useQuery({
    queryKey: ['session-runs', sessionId],
    queryFn: async () => (await listSessionRuns(sessionId)).runs ?? [],
    refetchInterval: 15_000,
  });
  const projectName = useMemo(() => {
    if (session.project_id == null) return null;
    const match = (projects ?? []).find((p) => p.id === session.project_id);
    return match?.name ?? session.project_name ?? `#${session.project_id}`;
  }, [projects, session.project_id, session.project_name]);
  const instructions = taskInstructions(session);
  const suggestedCommands = taskSuggestedCommands(session);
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
          <span>{t(`source.${botTaskDisplaySource(session)}`)}</span>
          {session.source_ref && (
            <span className="truncate text-[11px] text-muted-foreground">({session.source_ref})</span>
          )}
        </dd>

        <dt className="text-muted-foreground">{t('task.project')}</dt>
        <dd className="col-span-2 min-w-0 text-foreground">
          {session.project_id != null ? (
            <Link
              to="/projects/$id"
              params={{ id: String(session.project_id) }}
              className="inline-flex items-center gap-1 truncate text-brand hover:underline"
            >
              {projectName || `#${session.project_id}`}
              <ExternalLink className="h-3 w-3" aria-hidden="true" />
            </Link>
          ) : (
            <span className="text-muted-foreground">{t('task.noProject')}</span>
          )}
        </dd>

        <dt className="text-muted-foreground">{t('task.workspaceId')}</dt>
        <dd className="col-span-2 font-mono tabular-nums text-foreground">
          !{session.id}
        </dd>

        <dt className="text-muted-foreground">{t('task.createdAt')}</dt>
        <dd className="col-span-2 text-foreground">
          {new Date(session.created_at).toLocaleString()}
        </dd>
      </dl>

      <TaskSceneSelectionSummary session={session} className="mt-3 border-t pt-3" />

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

export function TerminalTaskPage({ session, bot }: TerminalTaskPageProps) {
  const { t } = useTranslation('bots');
  const isMobile = useIsMobile();
  const isSidebarOpen = useWorkspacePanelStore((s) => s.isSidebarOpen);
  const sessionId = String(session.id);

  const terminalSurface = (
    <TerminalPanel workspaceId={sessionId} />
  );

  return (
    <div className="flex h-full">
      {!isMobile && (isSidebarOpen ? <SessionSidebar /> : <CollapsedSidebarRail />)}

      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex h-10 shrink-0 items-center gap-2 border-b border-warm-border bg-warm-muted px-3">
          {bot ? (
            <Link
              to="/bots/$id"
              params={{ id: String(bot.id) }}
              className="flex min-w-0 items-center gap-1.5 rounded-md px-1 py-0.5 hover:bg-accent"
              title={t('sidebar.openBot')}
            >
              <BotAvatar bot={bot} className="h-4 w-4" />
              <span className="truncate text-xs font-medium text-foreground">{bot.name}</span>
            </Link>
          ) : (
            <TerminalSquare className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          )}
          <span className="text-muted-foreground/60">/</span>
          <span className="shrink-0 text-[11px] font-mono tabular-nums text-muted-foreground">#{session.id}</span>
          <span className="min-w-0 truncate text-sm font-medium text-foreground">{session.title || session.name}</span>
          <BotTaskStatusBadge status={session.status} />
        </div>

        {bot && <BotContextBar bot={bot} task={session} />}

        <div className="flex min-h-0 flex-1">
          {isMobile ? (
            <div className="flex min-w-0 flex-1 flex-col">
              <div className="min-h-0 flex-1">{terminalSurface}</div>
              <div className="max-h-64 min-h-0 border-t"><TaskInfoPanel session={session} /></div>
            </div>
          ) : (
            <Group orientation="horizontal" className="min-w-0 flex-1">
              <Panel id="terminal" defaultSize={70} minSize={40}>
                {terminalSurface}
              </Panel>
              <Separator id="sep-task-info" className="w-1 shrink-0 bg-border transition-colors hover:bg-brand/40" />
              <Panel id="task-info" defaultSize={30} minSize={20}>
                <TaskInfoPanel session={session} />
              </Panel>
            </Group>
          )}
          {!isMobile && bot && <BotRightRail bot={bot} currentTask={session} />}
        </div>
      </div>
    </div>
  );
}
