import { useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { useBotTasks } from '@/lib/hooks/use-bots';
import {
  botTaskDisplaySource,
  buildSessionRoute,
  sortTasksByRecentActivity,
} from '@/lib/bot-utils';
import {
  BotTaskChangesBadge,
  BotTaskStatusBadge,
  BotTaskTypeBadge,
} from './bot-badge';
import { BotTaskDagView } from './bot-task-dag-view';
import type { Session } from '@/types/api';

interface BotTasksPanelProps {
  botId: number | string;
}

type TaskTab = 'list' | 'dag';

function TaskList({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const { data: tasks, isLoading } = useBotTasks(botId);

  if (isLoading) {
    return (
      <p className="p-1 text-xs text-muted-foreground" data-testid="bot-tasks-loading">
        {t('taskPanel.loading')}
      </p>
    );
  }

  const sorted = sortTasksByRecentActivity(tasks ?? []);
  if (sorted.length === 0) {
    return (
      <div
        className="flex flex-col gap-1 p-1 text-xs text-muted-foreground"
        data-testid="bot-tasks-empty"
      >
        <span className="font-medium text-foreground">{t('taskPanel.empty')}</span>
        <span>{t('taskPanel.emptyHint')}</span>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-1" data-testid="bot-tasks-list">
      {sorted.map((task: Session) => (
        <Button
          key={task.id}
          type="button"
          variant="ghost"
          data-testid={`bot-task-item-${task.id}`}
          aria-label={t('taskPanel.openTask', { id: task.id })}
          onClick={() => navigate(buildSessionRoute(task.id))}
          className="flex h-auto w-full flex-col items-stretch justify-start gap-0.5 whitespace-normal rounded-md border border-warm-border bg-warm-surface px-2 py-1.5 text-left font-normal hover:bg-warm-muted"
        >
          <span className="flex items-center gap-1.5">
            <BotTaskTypeBadge type={task.kind} />
            <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
              #{task.id}
            </span>
            <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
              {task.title}
            </span>
            <BotTaskChangesBadge count={task.changes_count} />
            <BotTaskStatusBadge status={task.status} />
          </span>
          <span className="truncate text-[11px] text-muted-foreground">
            {t(`source.${botTaskDisplaySource(task)}`)} ·{' '}
            {t('taskPanel.updatedAt', {
              time: new Date(task.last_activity_at ?? task.updated_at).toLocaleString(),
            })}
          </span>
        </Button>
      ))}
    </div>
  );
}

export function BotTasksPanel({ botId }: BotTasksPanelProps) {
  const { t } = useTranslation('bots');
  const [tab, setTab] = useState<TaskTab>('list');

  const tabClass = (active: boolean) =>
    cn(
      'h-7 px-2.5 text-xs rounded-md',
      active
        ? 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
        : 'text-muted-foreground hover:bg-warm-muted hover:text-foreground',
    );

  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="bot-tasks-panel">
      <div
        role="tablist"
        className="flex shrink-0 items-center gap-1 border-b border-warm-border px-2 py-1.5"
      >
        <Button
          type="button"
          role="tab"
          variant="ghost"
          aria-selected={tab === 'list'}
          className={tabClass(tab === 'list')}
          onClick={() => setTab('list')}
        >
          {t('taskPanel.tabs.list')}
        </Button>
        <Button
          type="button"
          role="tab"
          variant="ghost"
          aria-selected={tab === 'dag'}
          className={tabClass(tab === 'dag')}
          onClick={() => setTab('dag')}
        >
          {t('taskPanel.tabs.dag')}
        </Button>
      </div>
      <div role="tabpanel" className="min-h-0 flex-1 overflow-y-auto p-2">
        {tab === 'list' ? <TaskList botId={botId} /> : <BotTaskDagView botId={botId} />}
      </div>
    </div>
  );
}
