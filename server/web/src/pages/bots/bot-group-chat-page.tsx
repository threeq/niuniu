import { useMemo, useState } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import {
  ArrowLeft,
  MessagesSquare,
  Pencil,
  Plus,
  RefreshCw,
  Send,
  Trash2,
  UserMinus,
  Users,
} from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import { BotAvatar, BotStatusBadge } from '@/components/bots/bot-badge';
import { BotGroupDialog } from '@/components/bots/bot-group-dialog';
import { WorkspaceSidebar } from '@/pages/workspaces/workspace-sidebar';
import { useIsMobile } from '@/hooks/use-media-query';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { CollapsedSidebarRail } from '@/pages/workspaces/collapsed-sidebar-rail';
import {
  useAddBotGroupMember,
  useBotGroupMembers,
  useBotGroupMessages,
  useBotGroups,
  useBots,
  useDeleteBotGroup,
  useRemoveBotGroupMember,
  useRetryBotGroupDelivery,
  useSendBotGroupMessage,
} from '@/lib/hooks/use-bots';
import { cn } from '@/lib/utils';
import type { BotGroupMessage, BotGroupMember } from '@/types/bot';

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

function formatTime(value: string): string {
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}

interface MessageDeliveryView {
  bot_id: number;
  bot_name?: string;
  status: string;
  reason?: string;
  retry_count?: number;
}

function messageDeliveries(metadata: Record<string, unknown> | undefined): MessageDeliveryView[] {
  const raw = metadata?.deliveries;
  if (!Array.isArray(raw)) return [];
  return raw.filter(
    (d): d is MessageDeliveryView =>
      !!d &&
      typeof d === 'object' &&
      typeof (d as { bot_id?: unknown }).bot_id === 'number',
  );
}

interface BotGroupChatPageProps {
  groupId: string;
}

export function BotGroupChatPage({ groupId }: BotGroupChatPageProps) {
  // Keying by groupId resets composer/filter state when switching groups.
  return <BotGroupChatPageInner key={groupId} groupId={groupId} />;
}

function BotGroupChatPageInner({ groupId }: BotGroupChatPageProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const isMobile = useIsMobile();
  const isSidebarOpen = useWorkspacePanelStore((s) => s.isSidebarOpen);

  const groupsQuery = useBotGroups();
  const groups = useMemo(() => groupsQuery.data ?? [], [groupsQuery.data]);
  const group = useMemo(
    () => groups.find((g) => String(g.id) === String(groupId)) ?? null,
    [groups, groupId],
  );
  const ownerKey = group ? `${group.owner_type}:${group.owner_id}` : undefined;

  const membersQuery = useBotGroupMembers(groupId, ownerKey);
  const messagesQuery = useBotGroupMessages(groupId, ownerKey);
  const botsQuery = useBots();

  const addMember = useAddBotGroupMember(groupId, ownerKey);
  const removeMember = useRemoveBotGroupMember(groupId, ownerKey);
  const sendMessage = useSendBotGroupMessage(groupId, ownerKey);
  const retryDelivery = useRetryBotGroupDelivery(groupId, ownerKey);
  const deleteGroup = useDeleteBotGroup();

  const [membersOpen, setMembersOpen] = useState(true);
  const [editOpen, setEditOpen] = useState(false);
  const [confirmDeleteOpen, setConfirmDeleteOpen] = useState(false);
  const [memberToAdd, setMemberToAdd] = useState('');
  const [messageContent, setMessageContent] = useState('');
  const [messageTarget, setMessageTarget] = useState('');
  const [retryingMessageId, setRetryingMessageId] = useState<number | null>(null);

  const members = useMemo(() => membersQuery.data ?? [], [membersQuery.data]);
  const messages = useMemo(() => messagesQuery.data ?? [], [messagesQuery.data]);
  const memberBotIds = useMemo(() => new Set(members.map((m) => m.bot_id)), [members]);
  const candidateBots = useMemo(() => {
    if (!group) return [];
    return (botsQuery.data ?? []).filter(
      (b) =>
        b.owner_type === group.owner_type &&
        b.owner_id === group.owner_id &&
        b.status !== 'archived' &&
        !memberBotIds.has(b.id),
    );
  }, [botsQuery.data, group, memberBotIds]);

  const activeMemberToAdd = candidateBots.some((b) => String(b.id) === memberToAdd)
    ? memberToAdd
    : '';
  const activeMessageTarget = members.some((m) => String(m.bot_id) === messageTarget)
    ? messageTarget
    : '';

  const handleDelete = async () => {
    if (!group) return;
    try {
      await deleteGroup.mutateAsync({
        groupId: group.id,
        owner: `${group.owner_type}:${group.owner_id}`,
      });
      setConfirmDeleteOpen(false);
      toast.success(t('groups.deleteSuccess'));
      void navigate({ to: '/workspaces' });
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    }
  };

  const handleAddMember = async () => {
    if (!activeMemberToAdd) return;
    try {
      await addMember.mutateAsync({ botId: Number(activeMemberToAdd) });
      setMemberToAdd('');
      toast.success(t('groups.memberAdded'));
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    }
  };

  const handleRemoveMember = async (botId: number) => {
    try {
      await removeMember.mutateAsync(botId);
      toast.success(t('groups.memberRemoved'));
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    }
  };

  const handleSendMessage = async () => {
    const content = messageContent.trim();
    if (!content) return;
    try {
      await sendMessage.mutateAsync({
        content,
        ...(activeMessageTarget ? { to_bot_id: Number(activeMessageTarget) } : {}),
      });
      setMessageContent('');
      await messagesQuery.refetch();
      toast.success(t('groups.messageSent'));
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    }
  };

  const deliveryReasonText = (reason?: string): string => {
    if (!reason) return '';
    const key = `groups.deliveryReason.${reason}`;
    const translated = t(key);
    return translated === key ? reason : translated;
  };

  const handleRetryDelivery = async (messageId: number) => {
    setRetryingMessageId(messageId);
    try {
      const res = await retryDelivery.mutateAsync({ messageId });
      await messagesQuery.refetch();
      const stillFailed = (res?.deliveries ?? []).filter((d) => d.status !== 'delivered');
      if (stillFailed.length > 0) {
        const first = stillFailed[0];
        toast.error(
          t('groups.deliveryRetryFailed', {
            detail: deliveryReasonText(first.reason) || first.error || '',
          }),
        );
      } else {
        toast.success(t('groups.deliveryRetrySuccess'));
      }
    } catch (err) {
      toast.error(t('groups.deliveryRetryFailed', { detail: errorText(err) }));
    } finally {
      setRetryingMessageId(null);
    }
  };

  return (
    <div className="flex h-full min-h-0" data-testid="bot-group-chat-page">
      {!isMobile && (isSidebarOpen ? <WorkspaceSidebar /> : <CollapsedSidebarRail />)}

      <main className="flex min-h-0 min-w-0 flex-1 flex-col bg-warm-canvas">
        {groupsQuery.isLoading ? (
          <div className="flex flex-1 items-center justify-center text-sm text-warm-text-muted">
            {t('groups.loading')}
          </div>
        ) : groupsQuery.isError ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-2 text-sm text-destructive-text">
            <span>
              {t('groups.loadFailed')}: {errorText(groupsQuery.error)}
            </span>
            <Button type="button" size="sm" variant="outline" onClick={() => void groupsQuery.refetch()}>
              <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
              {t('groups.retry')}
            </Button>
          </div>
        ) : !group ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 text-sm text-warm-text-muted">
            <p className="font-medium text-warm-text">{t('groups.groupNotFound')}</p>
            <Button asChild size="sm" variant="outline">
              <Link to="/workspaces">
                <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
                {t('groups.backToConversations')}
              </Link>
            </Button>
          </div>
        ) : (
          <>
            <header
              className="shrink-0 border-b border-warm-border bg-warm-surface px-4 py-3 sm:px-6"
              data-testid="group-chat-header"
            >
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <Link
                    to="/workspaces"
                    className="inline-flex items-center gap-1 text-xs text-warm-text-muted transition-colors hover:text-warm-text"
                  >
                    <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('groups.backToConversations')}
                  </Link>
                  <div className="mt-1 flex flex-wrap items-center gap-2">
                    <MessagesSquare className="h-4 w-4 shrink-0 text-brand" aria-hidden="true" />
                    <h1 className="truncate text-base font-semibold text-warm-text">{group.name}</h1>
                    <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                      {t(`groups.status.${group.status}`)}
                    </span>
                    <span className="text-xs text-warm-text-muted">
                      {t('groups.memberCount', { count: members.length || group.member_count })}
                    </span>
                  </div>
                  {group.description && (
                    <p className="mt-1 text-sm text-warm-text-muted">{group.description}</p>
                  )}
                </div>
                <div className="flex items-center gap-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    aria-expanded={membersOpen}
                    onClick={() => setMembersOpen((v) => !v)}
                    data-testid="toggle-members-button"
                  >
                    <Users className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('groups.members')}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setEditOpen(true)}
                    data-testid="edit-group-button"
                  >
                    <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('groups.edit')}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="text-destructive-text"
                    onClick={() => setConfirmDeleteOpen(true)}
                    data-testid="delete-group-button"
                  >
                    <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('groups.delete')}
                  </Button>
                </div>
              </div>

              {confirmDeleteOpen && (
                <div
                  className="mt-3 flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 bg-destructive/5 p-3 text-sm text-destructive-text"
                  role="alertdialog"
                >
                  <span className="min-w-0 flex-1">
                    {t('groups.deleteConfirm', { name: group.name })}
                  </span>
                  <Button
                    type="button"
                    size="sm"
                    variant="destructive"
                    onClick={() => void handleDelete()}
                  >
                    {t('groups.deleteConfirmButton')}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => setConfirmDeleteOpen(false)}
                  >
                    {t('groups.cancel')}
                  </Button>
                </div>
              )}
            </header>

            <div className="min-h-0 flex-1 overflow-y-auto px-4 py-4 sm:px-6">
              <div className="mx-auto flex max-w-3xl flex-col gap-4">
                {membersOpen && (
                  <section
                    className="flex flex-col gap-2 rounded-md border border-warm-border bg-warm-surface p-3"
                    data-testid="group-members"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <h2 className="text-sm font-semibold text-warm-text">{t('groups.members')}</h2>
                      <span className="text-xs text-warm-text-muted">
                        {t('groups.memberCount', { count: members.length })}
                      </span>
                    </div>

                    {membersQuery.isError && (
                      <p className="text-sm text-destructive-text" role="alert">
                        {errorText(membersQuery.error)}
                      </p>
                    )}
                    {!membersQuery.isLoading && members.length === 0 && (
                      <p className="text-sm text-warm-text-muted">{t('groups.noMembers')}</p>
                    )}
                    <div className="flex flex-wrap gap-1.5">
                      {members.map((member) => (
                        <MemberChip
                          key={member.id}
                          member={member}
                          onRemove={() => void handleRemoveMember(member.bot_id)}
                          onTarget={
                            activeMessageTarget === String(member.bot_id)
                              ? undefined
                              : () => setMessageTarget(String(member.bot_id))
                          }
                        />
                      ))}
                    </div>

                    <div className="flex flex-wrap items-end gap-2">
                      <div className="min-w-0 flex-1">
                        <label htmlFor="bot-group-add-member" className="text-xs text-warm-text-muted">
                          {t('groups.onlySameOwnerHint')}
                        </label>
                        <select
                          id="bot-group-add-member"
                          aria-label={t('groups.selectBot')}
                          value={activeMemberToAdd}
                          onChange={(e) => setMemberToAdd(e.target.value)}
                          disabled={candidateBots.length === 0}
                          className="mt-1 w-full rounded-md border border-warm-border bg-warm-surface px-2 py-1.5 text-sm text-warm-text disabled:cursor-not-allowed disabled:opacity-50"
                        >
                          <option value="">
                            {candidateBots.length === 0
                              ? t('groups.noAvailableBots')
                              : t('groups.selectBot')}
                          </option>
                          {candidateBots.map((bot) => (
                            <option key={bot.id} value={String(bot.id)}>
                              {bot.name}
                            </option>
                          ))}
                        </select>
                      </div>
                      <Button
                        type="button"
                        size="sm"
                        disabled={!activeMemberToAdd || addMember.isPending}
                        onClick={() => void handleAddMember()}
                        data-testid="add-member-button"
                      >
                        <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                        {t('groups.addMember')}
                      </Button>
                    </div>
                  </section>
                )}

                <section className="flex flex-col gap-2" data-testid="group-messages">
                  {messagesQuery.isError && (
                    <p className="text-sm text-destructive-text" role="alert">
                      {errorText(messagesQuery.error)}
                    </p>
                  )}
                  {!messagesQuery.isLoading && messages.length === 0 && (
                    <p className="text-sm text-warm-text-muted">{t('groups.noMessages')}</p>
                  )}
                  <div className="flex flex-col gap-2">
                    {messages.map((msg) => (
                      <MessageCard
                        key={msg.id}
                        msg={msg}
                        retrying={retryingMessageId === msg.id}
                        deliveryReasonText={deliveryReasonText}
                        onRetry={() => void handleRetryDelivery(msg.id)}
                      />
                    ))}
                  </div>
                </section>
              </div>
            </div>

            <div
              className="shrink-0 border-t border-warm-border bg-warm-surface px-4 py-3 sm:px-6"
              data-testid="group-message-composer"
            >
              <div className="mx-auto flex max-w-3xl flex-col gap-2">
                <Textarea
                  id="bot-group-message-content"
                  aria-label={t('groups.messageInputLabel')}
                  value={messageContent}
                  placeholder={t('groups.messagePlaceholder')}
                  onChange={(e) => setMessageContent(e.target.value)}
                  rows={2}
                  data-testid="group-message-input"
                />
                {members.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1" data-testid="group-quick-mentions">
                    <span className="text-xs text-warm-text-muted">{t('groups.quickMentionLabel')}</span>
                    {members.map((member) => (
                      <button
                        key={member.bot_id}
                        type="button"
                        onClick={() => setMessageTarget(String(member.bot_id))}
                        aria-pressed={activeMessageTarget === String(member.bot_id)}
                        className={cn(
                          'rounded px-1.5 py-0.5 text-xs transition-colors',
                          activeMessageTarget === String(member.bot_id)
                            ? 'bg-brand-soft text-brand'
                            : 'text-warm-text-muted hover:bg-accent hover:text-foreground',
                        )}
                        data-testid={`quick-mention-${member.bot_id}`}
                      >
                        @{member.bot_name}
                      </button>
                    ))}
                  </div>
                )}
                <div className="flex flex-wrap items-end gap-2">
                  <div className="min-w-0 flex-1">
                    <label htmlFor="bot-group-message-target" className="text-xs text-warm-text-muted">
                      {t('groups.targetLabel')}
                    </label>
                    <select
                      id="bot-group-message-target"
                      aria-label={t('groups.targetLabel')}
                      value={activeMessageTarget}
                      onChange={(e) => setMessageTarget(e.target.value)}
                      className="mt-1 w-full rounded-md border border-warm-border bg-warm-surface px-2 py-1.5 text-sm text-warm-text"
                    >
                      <option value="">{t('groups.broadcastOption')}</option>
                      {members.map((member) => (
                        <option key={member.bot_id} value={String(member.bot_id)}>
                          {member.bot_name}
                        </option>
                      ))}
                    </select>
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    disabled={!messageContent.trim() || sendMessage.isPending}
                    onClick={() => void handleSendMessage()}
                    data-testid="send-group-message-button"
                  >
                    <Send className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('groups.send')}
                  </Button>
                </div>
              </div>
            </div>
          </>
        )}
      </main>

      {group && (
        <BotGroupDialog
          open={editOpen}
          onOpenChange={setEditOpen}
          group={group}
        />
      )}
    </div>
  );
}

function MemberChip({
  member,
  onRemove,
  onTarget,
}: {
  member: BotGroupMember;
  onRemove: () => void;
  onTarget?: () => void;
}) {
  const { t } = useTranslation('bots');
  return (
    <div
      className="flex items-center gap-1.5 rounded-md border border-warm-border px-1.5 py-1 text-xs"
      data-testid={`group-member-${member.bot_id}`}
    >
      <BotAvatar bot={{ name: member.bot_name, avatar: member.bot_avatar }} />
      <span className="truncate text-warm-text">{member.bot_name}</span>
      <BotStatusBadge status={member.bot_status} />
      <span className="rounded bg-muted px-1 py-px text-[10px] text-muted-foreground">
        {t(`groups.role.${member.role}`)}
      </span>
      {onTarget && (
        <button
          type="button"
          onClick={onTarget}
          className="rounded px-1 text-[10px] text-warm-text-muted transition-colors hover:bg-accent hover:text-foreground"
          title={t('groups.mentionBot', { name: member.bot_name })}
          aria-label={t('groups.mentionBot', { name: member.bot_name })}
          data-testid={`mention-member-${member.bot_id}`}
        >
          @
        </button>
      )}
      <Button
        type="button"
        size="icon"
        variant="ghost"
        className="h-5 w-5 text-destructive-text"
        aria-label={t('groups.removeMember', { name: member.bot_name })}
        onClick={onRemove}
      >
        <UserMinus className="h-3 w-3" aria-hidden="true" />
      </Button>
    </div>
  );
}

function MessageCard({
  msg,
  retrying,
  deliveryReasonText,
  onRetry,
}: {
  msg: BotGroupMessage;
  retrying: boolean;
  deliveryReasonText: (reason?: string) => string;
  onRetry: () => void;
}) {
  const { t } = useTranslation('bots');
  const failedDeliveries = messageDeliveries(msg.metadata).filter((d) => d.status !== 'delivered');
  const senderLabel =
    msg.sender_bot_name ||
    t(
      `groups.sender${
        msg.sender_type === 'bot' ? 'Bot' : msg.sender_type === 'user' ? 'User' : 'System'
      }`,
    );
  return (
    <div
      className="rounded-md border border-warm-border bg-warm-surface p-2 text-sm"
      data-testid={`group-message-${msg.id}`}
    >
      <div className="flex flex-wrap items-center gap-2 text-xs text-warm-text-muted">
        <span className="font-medium text-warm-text">{senderLabel}</span>
        <span>
          {msg.to_bot_id
            ? t('groups.toBot', { name: msg.to_bot_name || `#${msg.to_bot_id}` })
            : t('groups.broadcast')}
        </span>
        <span className="ml-auto">{formatTime(msg.created_at)}</span>
      </div>
      <p className="mt-1 whitespace-pre-wrap break-words text-warm-text">{msg.content}</p>
      {failedDeliveries.length > 0 && (
        <div
          className="mt-2 flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 bg-destructive/5 px-2 py-1.5 text-xs text-destructive-text"
          data-testid={`group-message-delivery-failed-${msg.id}`}
        >
          <span className="font-medium">{t('groups.deliveryFailed')}</span>
          {failedDeliveries.map((d) => (
            <span key={d.bot_id}>
              {t('groups.deliveryTargetFailed', {
                name: d.bot_name || `#${d.bot_id}`,
                reason: deliveryReasonText(d.reason),
              })}
              {d.retry_count && d.retry_count > 0
                ? ` · ${t('groups.deliveryRetryCount', { count: d.retry_count })}`
                : ''}
            </span>
          ))}
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="ml-auto"
            disabled={retrying}
            onClick={onRetry}
            data-testid={`retry-delivery-${msg.id}`}
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            {retrying ? t('groups.deliveryRetrying') : t('groups.deliveryRetry')}
          </Button>
        </div>
      )}
    </div>
  );
}

