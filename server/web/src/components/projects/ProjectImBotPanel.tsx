import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { Bot, ExternalLink, Info } from 'lucide-react';
import { botApi } from '@/lib/bot-api';

interface Props {
  projectId: number;
}

// Project settings no longer configures IM: channel connections belong to the
// Owner (Settings -> IM connections) and chat bindings belong to each Bot's
// Connections / IM page. Legacy project-level IM data is migrated and cleaned
// up automatically at startup; this panel only points at the Bot-first flow.
export function ProjectImBotPanel(_props: Props) {
  const { t } = useTranslation('projects');

  const botsQ = useQuery({
    queryKey: ['bots'],
    queryFn: () => botApi.list(undefined, { scope: 'all' }),
    retry: false,
  });

  const bots = botsQ.data ?? [];

  return (
    <div className="border rounded-lg p-4 space-y-4" data-testid="project-im-migrated">
      <div className="flex flex-col gap-2">
        <h3 className="text-sm font-semibold text-warm-text flex items-center gap-2">
          <Bot className="h-4 w-4 text-warm-text-muted" aria-hidden="true" />
          {t('imbot.deprecatedTitle')}
        </h3>
        <p className="text-xs text-warm-text-muted">{t('imbot.deprecatedDescription')}</p>
        <div className="flex flex-wrap items-center gap-3">
          <Link
            to="/settings"
            search={{ tab: 'imbot' }}
            className="inline-flex items-center gap-1 text-xs text-brand hover:underline"
          >
            <ExternalLink className="h-3 w-3" aria-hidden="true" />
            {t('imbot.manageConnectionsLink')}
          </Link>
          <Link
            to="/settings"
            search={{ tab: 'bots' }}
            className="inline-flex items-center gap-1 text-xs text-brand hover:underline"
          >
            <ExternalLink className="h-3 w-3" aria-hidden="true" />
            {t('imbot.manageBotsLink')}
          </Link>
        </div>
      </div>

      <div className="rounded-md border border-warm-border bg-warm-muted/50 p-3 space-y-2">
        <p className="text-xs font-medium text-warm-text flex items-center gap-1.5">
          <Info className="h-3.5 w-3.5 text-info" aria-hidden="true" />
          {t('imbot.openBotConnection')}
        </p>
        {bots.length === 0 ? (
          <p className="text-xs text-warm-text-muted">{t('imbot.noBotsHint')}</p>
        ) : (
          <div className="flex flex-wrap gap-2">
            {bots.map((bot) => (
              <Link
                key={bot.id}
                to="/bots/$id"
                params={{ id: String(bot.id) }}
                className="inline-flex items-center gap-1.5 rounded-md border border-warm-border bg-warm-surface px-2 py-1 text-xs text-warm-text hover:bg-warm-muted"
              >
                <Bot className="h-3.5 w-3.5 text-warm-text-muted" aria-hidden="true" />
                <span className="max-w-48 truncate">{bot.name}</span>
              </Link>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
