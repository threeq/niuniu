import { Bot as BotIcon, Clock, ListTodo } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import type { NodeInfo } from '@/types/node';
import { isRunningBotStatus, isRunningTaskStatus } from './node-helpers';

interface NodeRunningPanelProps {
  nodes: readonly NodeInfo[];
  onOpenNode: (nodeId: string) => void;
}

export function NodeRunningPanel({ nodes, onOpenNode }: NodeRunningPanelProps) {
  const { t } = useTranslation('nodes');
  const allBots = nodes.flatMap((node) =>
    node.bots.map((bot, index) => ({
      key: `${node.id}:bot:${bot.id ?? bot.name}:${index}`,
      bot,
      node,
    })),
  );
  const allTasks = nodes.flatMap((node) =>
    node.tasks.map((task, index) => ({
      key: `${node.id}:task:${task.id ?? task.title}:${index}`,
      task,
      node,
    })),
  );
  const runningBots = allBots.filter(({ bot }) => isRunningBotStatus(bot.status));
  const runningTasks = allTasks.filter(({ task }) => isRunningTaskStatus(task.status));

  return (
    <section
      className="rounded-lg border border-warm-border bg-warm-surface p-3"
      data-testid="node-running-panel"
    >
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <Clock className="h-3.5 w-3.5 text-brand" aria-hidden="true" />
        <h2 className="text-sm font-semibold text-foreground">{t('running.title')}</h2>
        <span className="text-[11px] text-muted-foreground">
          {t('running.count', { bots: allBots.length, tasks: allTasks.length })}
        </span>
      </div>
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
        <div>
          <div className="mb-1 text-[11px] font-medium text-muted-foreground">
            {t('running.botsColumn', { running: runningBots.length, total: allBots.length })}
          </div>
          {allBots.length === 0 ? (
            <p className="py-1.5 text-[11px] text-muted-foreground">{t('running.noBots')}</p>
          ) : (
            <div className="flex flex-col gap-1">
              {allBots.slice(0, 5).map(({ key, bot, node }) => (
                <button
                  key={key}
                  type="button"
                  onClick={() => onOpenNode(node.id)}
                  data-testid={`node-running-bot-${key}`}
                  className="flex w-full items-center gap-2 rounded-md px-1.5 py-1 text-left transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <span
                    className={cn(
                      'h-1.5 w-1.5 shrink-0 rounded-full',
                      !node.online
                        ? 'bg-warning'
                        : isRunningBotStatus(bot.status)
                          ? 'bg-brand'
                          : 'bg-success',
                    )}
                    aria-hidden="true"
                  />
                  <span className="flex min-w-0 flex-1 items-center gap-1.5">
                    <BotIcon className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-xs font-medium text-foreground">
                        {bot.name}
                      </span>
                      <span className="flex items-center gap-1 text-[11px] text-muted-foreground">
                        <span className="truncate">{node.name}</span>
                        {bot.status && <span>· {bot.status}</span>}
                      </span>
                    </span>
                  </span>
                  <span
                    className={cn(
                      'shrink-0 whitespace-nowrap text-[11px]',
                      !node.online
                        ? 'text-warning'
                        : isRunningBotStatus(bot.status)
                          ? 'text-brand'
                          : 'text-muted-foreground',
                    )}
                  >
                    {!node.online
                      ? t('running.offline')
                      : isRunningBotStatus(bot.status)
                        ? t('running.running')
                        : t('running.idle')}
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
        <div>
          <div className="mb-1 text-[11px] font-medium text-muted-foreground">
            {t('running.tasksColumn', { running: runningTasks.length, total: allTasks.length })}
          </div>
          {allTasks.length === 0 ? (
            <p className="py-1.5 text-[11px] text-muted-foreground">{t('running.noTasks')}</p>
          ) : (
            <div className="flex flex-col gap-1">
              {allTasks.slice(0, 5).map(({ key, task, node }) => (
                <button
                  key={key}
                  type="button"
                  onClick={() => onOpenNode(node.id)}
                  data-testid={`node-running-task-${key}`}
                  className="flex w-full items-center gap-2 rounded-md px-1.5 py-1 text-left transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <span
                    className={cn(
                      'h-1.5 w-1.5 shrink-0 rounded-full',
                      !node.online
                        ? 'bg-warning'
                        : isRunningTaskStatus(task.status)
                          ? 'bg-brand'
                          : 'bg-muted-foreground',
                    )}
                    aria-hidden="true"
                  />
                  <span className="flex min-w-0 flex-1 items-center gap-1.5">
                    <ListTodo
                      className="h-3 w-3 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-xs font-medium text-foreground">
                        {task.title}
                      </span>
                      <span className="flex items-center gap-1 text-[11px] text-muted-foreground">
                        <span className="truncate">{node.name}</span>
                        {task.bot_name && <span>· {task.bot_name}</span>}
                        {task.status && <span>· {task.status}</span>}
                      </span>
                    </span>
                  </span>
                  <span
                    className={cn(
                      'shrink-0 whitespace-nowrap text-[11px]',
                      !node.online ? 'text-warning' : 'text-muted-foreground',
                    )}
                  >
                    {!node.online ? t('running.offline') : (task.status || '')}
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
