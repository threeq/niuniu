import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { Bot, ExternalLink, History, Info } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { botApi } from '@/lib/bot-api';
import { imbotApi } from '@/lib/imbot-api';
import type { OwnerRef } from '@/types/org';

interface Props {
  projectId: number;
  projectOwner?: OwnerRef;
}

const TYPE_KEY: Record<string, string> = {
  lark: 'imbot.typeLark',
  dingtalk: 'imbot.typeDingtalk',
  telegram: 'imbot.typeTelegram',
  wework: 'imbot.typeWework',
  wechat: 'imbot.typeWechat',
};

// Project settings no longer configures IM: channel connections belong to the
// Owner (Settings -> IM connections) and chat bindings belong to each Bot's
// Connections / IM page. This panel is a read-only pointer plus a legacy data
// view for projects that still have old project-scoped channels/chats.
export function ProjectImBotPanel({ projectId }: Props) {
  const { t } = useTranslation('projects');

  const botsQ = useQuery({
    queryKey: ['bots'],
    queryFn: () => botApi.list(undefined, { scope: 'all' }),
    retry: false,
  });

  // Legacy project-scoped data is shown read-only for migration reference.
  const legacyChannelsQ = useQuery({
    queryKey: ['imbot-legacy-channels', projectId],
    queryFn: () => imbotApi.listChannels(projectId),
    retry: false,
  });
  const legacyChatsQ = useQuery({
    queryKey: ['imbot-legacy-chats', projectId],
    queryFn: () => imbotApi.listChats(projectId),
    retry: false,
  });

  const bots = botsQ.data ?? [];
  const legacyChannels = legacyChannelsQ.data ?? [];
  const legacyChats = legacyChatsQ.data ?? [];
  const legacyLoading = legacyChannelsQ.isLoading || legacyChatsQ.isLoading;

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

      <div className="space-y-2">
        <p className="text-xs font-medium text-warm-text flex items-center gap-1.5">
          <History className="h-3.5 w-3.5 text-warm-text-muted" aria-hidden="true" />
          {t('imbot.legacyTitle')}
        </p>
        <p className="text-xs text-warm-text-muted">{t('imbot.legacyHint')}</p>
        {legacyLoading ? (
          <p className="text-xs text-warm-text-muted">{t('imbot.loading')}</p>
        ) : legacyChannels.length === 0 && legacyChats.length === 0 ? (
          <p className="text-xs text-warm-text-muted">{t('imbot.legacyEmpty')}</p>
        ) : (
          <div className="space-y-2">
            {legacyChannels.map((channel) => (
              <div
                key={`channel-${channel.id}`}
                className="flex items-center justify-between gap-2 rounded-md border border-warm-border px-3 py-2"
              >
                <div className="min-w-0">
                  <p className="truncate text-sm text-warm-text">{channel.name}</p>
                  <p className="text-xs text-warm-text-muted">
                    {TYPE_KEY[channel.channel_type]
                      ? t(TYPE_KEY[channel.channel_type])
                      : channel.channel_type}
                  </p>
                </div>
                <Badge variant={channel.status === 'active' ? 'default' : 'outline'}>
                  {channel.status === 'active' ? t('imbot.statusActive') : t('imbot.statusDisabled')}
                </Badge>
              </div>
            ))}
            {legacyChats.map((chat) => (
              <div
                key={`chat-${chat.id}`}
                className="flex items-center justify-between gap-2 rounded-md border border-warm-border px-3 py-2"
              >
                <div className="min-w-0">
                  <p className="truncate text-sm text-warm-text">
                    {chat.chat_name || chat.chat_ext_id}
                  </p>
                  <p className="truncate text-xs text-warm-text-muted">{chat.chat_ext_id}</p>
                </div>
                <Badge variant={chat.status === 'active' ? 'default' : 'outline'}>
                  {chat.status === 'pending'
                    ? t('imbot.legacyPending')
                    : chat.status === 'active'
                      ? t('imbot.statusActive')
                      : t('imbot.statusDisabled')}
                </Badge>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
