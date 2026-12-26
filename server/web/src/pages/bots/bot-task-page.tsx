import { useTranslation } from 'react-i18next';
import { WorkspacePage } from '@/pages/workspaces/workspace-page';
import { useBot, useBotTask } from '@/lib/hooks/use-bots';
import { TerminalTaskPage } from './terminal-task-page';

interface BotTaskPageProps {
  botId: string;
  taskId: string;
}

export function BotTaskPage({ botId, taskId }: BotTaskPageProps) {
  const { t } = useTranslation('bots');
  const { data: bot, isLoading: botLoading } = useBot(botId);
  const { data: task, isLoading: taskLoading } = useBotTask(botId, taskId);

  if (botLoading || taskLoading) {
    return (
      <div className="flex h-full items-center justify-center text-sm text-muted-foreground">
        {t('task.loading')}
      </div>
    );
  }

  if (!bot || !task) {
    return (
      <div className="flex h-full items-center justify-center text-sm text-muted-foreground">
        {t('task.notFound')}
      </div>
    );
  }

  if (task.task_type === 'terminal') {
    return <TerminalTaskPage bot={bot} task={task} />;
  }

  if (task.workspace_id == null) {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-1 text-sm text-muted-foreground">
        <span className="font-medium text-foreground">{t('task.noWorkspace')}</span>
        <span className="text-xs">{t('task.noWorkspaceHint')}</span>
      </div>
    );
  }

  return (
    <WorkspacePage
      workspaceId={String(task.workspace_id)}
      botContext={{ bot, task }}
    />
  );
}
