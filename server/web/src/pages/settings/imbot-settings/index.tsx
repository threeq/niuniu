import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { Plug, Plus } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { botApi } from '@/lib/bot-api';
import { imbotOwnerApi } from '@/lib/imbot-api';
import { computeOwnerGrouping } from '@/lib/hooks/use-owner-grouping';
import { OwnerGroupSection } from '@/components/shared/owner-group-section';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import { useWritableProjects } from './use-writable-projects';
import { BotRow } from './bot-row';
import { OwnerPendingChats } from './owner-pending-chats';
import { AddBotDialog } from './add-bot-dialog';

// Owner-level "IM connections" settings page: channel connections live here
// (owner-scoped, any number of connections per platform), while per-chat
// bindings live under each Bot's Connections / IM page. Pending chat requests
// are collected across Bots here so the owner can pick the owning Bot or reject.
export function ImBotSettings() {
  const { t } = useTranslation('settings');
  const [addOpen, setAddOpen] = useState(false);
  const { projects, isLoading: projectsLoading } = useWritableProjects();
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);

  const { data: channels = [], isLoading: channelsLoading, isError } = useQuery({
    queryKey: ['imbot-owner-channels', 'all'],
    queryFn: () => imbotOwnerApi.listChannels(),
  });

  const { data: pending = [] } = useQuery({
    queryKey: ['imbot-owner-chat-requests', 'all'],
    queryFn: () => imbotOwnerApi.listChatRequests(),
  });

  const { data: bots = [] } = useQuery({
    queryKey: ['bots'],
    queryFn: () => botApi.list(undefined, { scope: 'all' }),
  });

  // Org labels come from the caller's own org list, which does not cover a
  // global admin viewing someone else's org. The backend already stamps
  // owner.name on every connection, so fold those names in as extra label
  // sources — otherwise those groups would render as "Org #41".
  const orgsForLabels = useMemo(() => {
    const merged = new Map(myOrgs.map((o) => [o.id, { id: o.id, name: o.name }]));
    for (const c of channels) {
      if (c.owner?.type === 'org' && c.owner.name && !merged.has(c.owner.id)) {
        merged.set(c.owner.id, { id: c.owner.id, name: c.owner.name });
      }
    }
    return Array.from(merged.values());
  }, [myOrgs, channels]);

  const grouping = useMemo(
    () => computeOwnerGrouping(channels, currentUserId, orgsForLabels),
    [channels, currentUserId, orgsForLabels],
  );

  const renderChannel = (channel: (typeof channels)[number]) => (
    <BotRow key={channel.id} bot={channel} />
  );

  return (
    <div className="space-y-6 py-2">
      <div className="flex items-start justify-between gap-4">
        <div className="flex-1 min-w-0">
          <h2 className="text-lg font-semibold text-warm-text flex items-center gap-2">
            <Plug className="h-5 w-5 text-warm-text-muted" aria-hidden="true" />
            {t('imbot.title')}
          </h2>
          <p className="text-sm text-warm-text-muted mt-1">{t('imbot.description')}</p>
        </div>
        <Button type="button" size="sm" onClick={() => setAddOpen(true)}>
          <Plus className="h-4 w-4 mr-1" aria-hidden="true" />
          {t('imbot.addChannel')}
        </Button>
      </div>

      {pending.length > 0 && (
        <OwnerPendingChats
          pending={pending}
          projects={projects}
          bots={bots}
          channels={channels}
        />
      )}

      <div className="space-y-3">
        <h3 className="text-sm font-medium text-warm-text">{t('imbot.channelsTitle')}</h3>
        {channelsLoading || projectsLoading ? (
          <p className="text-sm text-warm-text-muted text-center py-4">{t('imbot.loading')}</p>
        ) : isError ? (
          <p role="alert" className="text-sm text-destructive-text text-center py-4">
            {t('imbot.loadError')}
          </p>
        ) : channels.length === 0 ? (
          <p className="text-sm text-warm-text-muted text-center py-6">{t('imbot.noChannels')}</p>
        ) : grouping.mode === 'flat' ? (
          <div className="space-y-3">{grouping.items.map(renderChannel)}</div>
        ) : (
          <div className="space-y-2">
            {grouping.groups.map((g) => (
              <OwnerGroupSection
                key={g.key}
                ownerKey={g.key}
                label={g.label}
                icon={g.icon}
                count={g.items.length}
                storageKey={`imbot-settings:${g.key}`}
              >
                <div className="space-y-3 pt-1">{g.items.map(renderChannel)}</div>
              </OwnerGroupSection>
            ))}
          </div>
        )}
        <p className="text-xs text-warm-text-muted">{t('imbot.manageBotBindingsHint')}</p>
      </div>

      <AddBotDialog open={addOpen} onOpenChange={setAddOpen} />
    </div>
  );
}
