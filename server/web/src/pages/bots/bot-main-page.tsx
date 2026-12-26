import { useTranslation } from 'react-i18next';
import { WorkspacePage } from '@/pages/workspaces/workspace-page';
import { useBotMainWorkspace } from '@/lib/hooks/use-bots';

interface BotMainPageProps {
  botId: string;
}

export function BotMainPage({ botId }: BotMainPageProps) {
  const { t } = useTranslation('bots');
  const { data, isLoading, error } = useBotMainWorkspace(botId);

  if (isLoading) {
    return (
      <div className="flex h-full items-center justify-center text-sm text-muted-foreground">
        {t('sidebar.loading')}
      </div>
    );
  }

  if (!data || error) {
    return (
      <div className="flex h-full items-center justify-center text-sm text-muted-foreground">
        {t('task.notFound')}
      </div>
    );
  }

  return (
    <WorkspacePage
      workspaceId={String(data.workspace.id)}
      botContext={{ bot: data.bot, isMain: true }}
    />
  );
}
