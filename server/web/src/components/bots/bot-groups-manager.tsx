import { useMemo, useState } from 'react';
import { Link } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { LogIn, LogOut, MessagesSquare, RefreshCw } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import {
  useAddBotGroupMember,
  useBotGroups,
  useBotGroupsForBot,
  useRemoveBotGroupMember,
} from '@/lib/hooks/use-bots';
import type { Bot, BotGroup } from '@/types/bot';

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

function BotGroupManageRow({
  bot,
  group,
  joined,
}: {
  bot: Bot;
  group: BotGroup;
  joined: boolean;
}) {
  const { t } = useTranslation('bots');
  const ownerKey = `${bot.owner_type}:${bot.owner_id}`;
  const addMember = useAddBotGroupMember(group.id, ownerKey);
  const removeMember = useRemoveBotGroupMember(group.id, ownerKey);
  const pending = addMember.isPending || removeMember.isPending;

  const handleToggle = async () => {
    try {
      if (joined) {
        await removeMember.mutateAsync(bot.id);
        toast.success(t('groups.leftGroup'));
      } else {
        await addMember.mutateAsync({ botId: bot.id });
        toast.success(t('groups.joinedGroup'));
      }
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    }
  };

  return (
    <div
      className="flex items-center justify-between gap-2 rounded-md border border-warm-border px-2 py-1.5 text-sm"
      data-testid={`bot-group-manage-row-${group.id}`}
    >
      <div className="min-w-0">
        {joined ? (
          <Link
            to="/bot-groups/$groupId"
            params={{ groupId: String(group.id) }}
            className="block truncate font-medium text-warm-text hover:text-brand"
          >
            {group.name}
          </Link>
        ) : (
          <span className="block truncate text-warm-text">{group.name}</span>
        )}
        <span className="block text-xs text-warm-text-muted">
          {t('groups.memberCount', { count: group.member_count })}
        </span>
      </div>
      <Button
        type="button"
        size="sm"
        variant={joined ? 'ghost' : 'outline'}
        className={joined ? 'shrink-0 gap-1 text-destructive-text' : 'shrink-0 gap-1'}
        disabled={pending}
        onClick={() => void handleToggle()}
        data-testid={`bot-group-${joined ? 'leave' : 'join'}-${group.id}`}
      >
        {joined ? (
          <LogOut className="h-3.5 w-3.5" aria-hidden="true" />
        ) : (
          <LogIn className="h-3.5 w-3.5" aria-hidden="true" />
        )}
        {joined ? t('groups.leaveGroup') : t('groups.joinGroup')}
      </Button>
    </div>
  );
}

interface BotGroupsManagerProps {
  bot: Bot;
}

export function BotGroupsManager({ bot }: BotGroupsManagerProps) {
  const { t } = useTranslation('bots');
  const groupsQuery = useBotGroups();
  const botGroupsQuery = useBotGroupsForBot(bot.id);
  const [showJoinable, setShowJoinable] = useState(false);

  const joinedGroups = useMemo(() => botGroupsQuery.data ?? [], [botGroupsQuery.data]);
  const joinedIds = useMemo(() => new Set(joinedGroups.map((g) => g.id)), [joinedGroups]);
  const joinableGroups = useMemo(
    () =>
      (groupsQuery.data ?? []).filter(
        (g) =>
          g.owner_type === bot.owner_type &&
          g.owner_id === bot.owner_id &&
          g.status !== 'archived' &&
          !joinedIds.has(g.id),
      ),
    [groupsQuery.data, bot.owner_type, bot.owner_id, joinedIds],
  );

  return (
    <div className="flex flex-col gap-3" data-testid="bot-groups-manager">
      {botGroupsQuery.isError && (
        <div className="flex items-center gap-2 text-sm text-destructive-text" role="alert">
          <span>{errorText(botGroupsQuery.error)}</span>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => void botGroupsQuery.refetch()}
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            {t('groups.retry')}
          </Button>
        </div>
      )}

      {botGroupsQuery.isLoading ? (
        <p className="text-sm text-warm-text-muted">{t('groups.loading')}</p>
      ) : joinedGroups.length === 0 ? (
        <p className="text-sm text-warm-text-muted">{t('groups.botGroupsEmpty')}</p>
      ) : (
        <div className="flex flex-col gap-1">
          {joinedGroups.map((group) => (
            <BotGroupManageRow key={group.id} bot={bot} group={group} joined />
          ))}
        </div>
      )}

      <div className="flex flex-col gap-2 border-t border-warm-border pt-3">
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-8 w-fit gap-1"
          aria-expanded={showJoinable}
          onClick={() => setShowJoinable((v) => !v)}
          data-testid="bot-groups-toggle-joinable"
        >
          <MessagesSquare className="h-3.5 w-3.5" aria-hidden="true" />
          {t('groups.joinOtherGroup')}
        </Button>
        {showJoinable &&
          (joinableGroups.length === 0 ? (
            <p className="text-sm text-warm-text-muted">{t('groups.noJoinableGroups')}</p>
          ) : (
            <div className="flex flex-col gap-1" data-testid="bot-groups-joinable-list">
              {joinableGroups.map((group) => (
                <BotGroupManageRow key={group.id} bot={bot} group={group} joined={false} />
              ))}
            </div>
          ))}
      </div>
    </div>
  );
}
