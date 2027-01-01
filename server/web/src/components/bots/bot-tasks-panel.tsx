import { BotTaskDagView } from './bot-task-dag-view';

interface BotTasksPanelProps {
  botId: number | string;
}

export function BotTasksPanel({ botId }: BotTasksPanelProps) {
  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="bot-tasks-panel">
      <div className="min-h-0 flex-1 overflow-y-auto p-2">
        <BotTaskDagView botId={botId} />
      </div>
    </div>
  );
}
