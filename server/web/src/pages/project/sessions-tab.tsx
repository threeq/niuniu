import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Link } from '@tanstack/react-router';
import { Bot as BotIcon, Layers, Loader2, Inbox } from 'lucide-react';
import { getProjectSessions } from '@/lib/api';
import { Checkbox } from '@/components/ui/checkbox';
import { cn } from '@/lib/utils';
import { getStatusBadgeClass, getStatusDotClass, isStatusPulsing, formatTimeAgo } from '@/pages/sessions/workspace-sidebar-helpers';
import type { ProjectSessionGroup } from '@/types/api';

interface ProjectSessionsTabProps {
  projectId: number;
}

export function ProjectSessionsTab({ projectId }: ProjectSessionsTabProps) {
  const { t } = useTranslation('projects');
  const { t: tSessions } = useTranslation('sessions');
  const [includeArchived, setIncludeArchived] = useState(false);

  const { data, isLoading, isError, error, refetch } = useQuery({
    queryKey: ['project-sessions', String(projectId), includeArchived ? 'all' : 'active'],
    queryFn: () => getProjectSessions(projectId, { includeArchived }),
    refetchInterval: 15_000,
  });

  const groups: ProjectSessionGroup[] = data?.groups ?? [];

  return (
    <div className="mx-auto w-full max-w-5xl space-y-4 p-4 sm:p-6" data-testid="project-sessions-tab">
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">{t('detail.tabs.sessions')}</h2>
        <label className="flex items-center gap-1.5 text-xs text-muted-foreground cursor-pointer select-none">
          <Checkbox
            checked={includeArchived}
            onCheckedChange={(v) => setIncludeArchived(v === true)}
          />
          {tSessions('sidebar.showArchived')}
        </label>
      </div>

      {isLoading ? (
        <div className="flex items-center justify-center py-10 text-sm text-muted-foreground">
          <Loader2 className="mr-2 h-4 w-4 animate-spin" aria-hidden />
          {t('common:actions.loading')}
        </div>
      ) : isError ? (
        <div className="flex flex-col items-center justify-center gap-2 py-10 text-sm text-destructive-text" role="alert">
          <span>{t('detail.sessions.loadFailed', { message: error instanceof Error ? error.message : String(error) })}</span>
          <button
            type="button"
            className="rounded-md border border-warm-border px-2 py-1 text-xs text-foreground hover:bg-accent"
            onClick={() => void refetch()}
          >
            {t('common:actions.retry', { defaultValue: 'Retry' })}
          </button>
        </div>
      ) : groups.length === 0 ? (
        <div className="flex flex-col items-center justify-center gap-2 py-10 text-sm text-muted-foreground">
          <Inbox className="h-6 w-6" aria-hidden />
          {t('detail.sessions.empty')}
        </div>
      ) : (
        <div className="space-y-6">
          {groups.map((group) => (
            <section
              key={group.bot_id != null ? `bot:${group.bot_id}` : 'plain'}
              data-testid={`project-session-group-${group.bot_id ?? 'plain'}`}
            >
              <div className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
                {group.bot_id != null ? (
                  <BotIcon className="h-3.5 w-3.5 text-brand" aria-hidden />
                ) : (
                  <Layers className="h-3.5 w-3.5" aria-hidden />
                )}
                <span>{group.bot_id != null ? group.bot_name || `Bot #${group.bot_id}` : t('detail.sessions.noBotGroup')}</span>
                <span className="font-mono tabular-nums text-[11px]">{group.sessions.length}</span>
              </div>
              <div className="overflow-hidden rounded-lg border bg-card">
                {group.sessions.map((session) => (
                  <Link
                    key={session.id}
                    to="/sessions/$sessionId"
                    params={{ sessionId: String(session.id) }}
                    className="flex items-center gap-3 border-b px-3 py-2 text-sm transition-colors last:border-b-0 hover:bg-accent"
                  >
                    <span
                      className={cn(
                        'h-1.5 w-1.5 shrink-0 rounded-full',
                        getStatusDotClass(session.status),
                        isStatusPulsing(session.status) && 'animate-pulse',
                      )}
                    />
                    <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
                      #{session.id}
                    </span>
                    <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                      {session.title || session.name}
                    </span>
                    <span
                      className={cn(
                        'shrink-0 rounded-sm px-1 py-px text-[10px] font-semibold',
                        getStatusBadgeClass(session.status),
                      )}
                    >
                      {tSessions(`status.${session.status}`, session.status)}
                    </span>
                    <span className="shrink-0 text-[11px] text-muted-foreground">
                      {formatTimeAgo(session.last_activity_at || session.updated_at)}
                    </span>
                  </Link>
                ))}
              </div>
            </section>
          ))}
        </div>
      )}
    </div>
  );
}
