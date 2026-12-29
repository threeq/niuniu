import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  MessagesSquare,
  Pencil,
  Plus,
  RefreshCw,
  Send,
  Trash2,
  UserMinus,
} from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { OwnerPicker } from '@/components/shared/owner-picker';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import {
  useAddBotGroupMember,
  useBotGroupMembers,
  useBotGroupMessages,
  useBotGroups,
  useBots,
  useCreateBotGroup,
  useDeleteBotGroup,
  useRemoveBotGroupMember,
  useRetryBotGroupDelivery,
  useSendBotGroupMessage,
  useUpdateBotGroup,
} from '@/lib/hooks/use-bots';
import type { BotGroup } from '@/types/bot';
import type { OwnerRef } from '@/types/org';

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

export function BotGroupsSettings() {
  const { t } = useTranslation('bots');
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const groupsQuery = useBotGroups();
  const botsQuery = useBots();
  const groups = useMemo(() => groupsQuery.data ?? [], [groupsQuery.data]);

  const [selectedId, setSelectedId] = useState<number | null>(null);
  const selected = useMemo(
    () => groups.find((g) => g.id === selectedId) ?? groups[0] ?? null,
    [groups, selectedId],
  );
  const ownerKey = selected ? `${selected.owner_type}:${selected.owner_id}` : undefined;

  const membersQuery = useBotGroupMembers(selected?.id, ownerKey);
  const messagesQuery = useBotGroupMessages(selected?.id, ownerKey);
  const createGroup = useCreateBotGroup();
  const updateGroup = useUpdateBotGroup(selected?.id ?? '', ownerKey);
  const deleteGroup = useDeleteBotGroup();
  const addMember = useAddBotGroupMember(selected?.id ?? '', ownerKey);
  const removeMember = useRemoveBotGroupMember(selected?.id ?? '', ownerKey);
  const sendMessage = useSendBotGroupMessage(selected?.id ?? '', ownerKey);
  const retryDelivery = useRetryBotGroupDelivery(selected?.id ?? '', ownerKey);

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<BotGroup | null>(null);
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: currentUserId });
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);
  const [memberToAdd, setMemberToAdd] = useState('');
  const [messageContent, setMessageContent] = useState('');
  const [messageTarget, setMessageTarget] = useState('');
  const [retryingMessageId, setRetryingMessageId] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!dialogOpen) return;
    if (editing) {
      setName(editing.name);
      setDescription(editing.description ?? '');
    } else {
      setName('');
      setDescription('');
      setOwner({ type: 'user', id: currentUserId });
    }
  }, [dialogOpen, editing, currentUserId]);

  const members = useMemo(() => membersQuery.data ?? [], [membersQuery.data]);
  const memberBotIds = useMemo(() => new Set(members.map((m) => m.bot_id)), [members]);
  const candidateBots = useMemo(() => {
    if (!selected) return [];
    return (botsQuery.data ?? []).filter(
      (b) =>
        b.owner_type === selected.owner_type &&
        b.owner_id === selected.owner_id &&
        b.status !== 'archived' &&
        !memberBotIds.has(b.id),
    );
  }, [botsQuery.data, selected, memberBotIds]);

  useEffect(() => {
    if (memberToAdd && !candidateBots.some((b) => String(b.id) === memberToAdd)) {
      setMemberToAdd('');
    }
  }, [candidateBots, memberToAdd]);

  useEffect(() => {
    setMessageContent('');
    setMessageTarget('');
  }, [selectedId]);

  useEffect(() => {
    if (messageTarget && !members.some((m) => String(m.bot_id) === messageTarget)) {
      setMessageTarget('');
    }
  }, [members, messageTarget]);

  const openCreate = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = () => {
    if (!selected) return;
    setEditing(selected);
    setDialogOpen(true);
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      if (editing) {
        await updateGroup.mutateAsync({ name: name.trim(), description: description.trim() });
        toast.success(t('groups.updateSuccess'));
      } else {
        const created = await createGroup.mutateAsync({
          name: name.trim(),
          description: description.trim(),
          owner: myOrgs.length > 0 ? owner : undefined,
        });
        setSelectedId(created.id);
        toast.success(t('groups.createSuccess'));
      }
      setDialogOpen(false);
      setEditing(null);
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (group: BotGroup) => {
    try {
      await deleteGroup.mutateAsync({
        groupId: group.id,
        owner: `${group.owner_type}:${group.owner_id}`,
      });
      setConfirmDeleteId(null);
      setSelectedId(null);
      toast.success(t('groups.deleteSuccess'));
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    }
  };

  const handleAddMember = async () => {
    if (!memberToAdd) return;
    try {
      await addMember.mutateAsync({ botId: Number(memberToAdd) });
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
        ...(messageTarget ? { to_bot_id: Number(messageTarget) } : {}),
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
    <div className="flex flex-col gap-4" data-testid="bot-groups-settings">
      <div className="rounded-md border border-warm-border bg-warm-surface p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h3 className="flex items-center gap-2 text-base font-semibold text-warm-text">
              <MessagesSquare className="h-4 w-4" aria-hidden="true" />
              {t('groups.title')}
            </h3>
            <p className="mt-1 text-sm text-warm-text-muted">{t('groups.description')}</p>
          </div>
          <Button type="button" size="sm" onClick={openCreate} data-testid="create-group-button">
            <Plus className="h-4 w-4" aria-hidden="true" />
            {t('groups.create')}
          </Button>
        </div>
      </div>

      {groupsQuery.isLoading && (
        <p className="text-sm text-warm-text-muted">{t('groups.loading')}</p>
      )}

      {groupsQuery.isError && (
        <div className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 bg-destructive/5 p-3 text-sm text-destructive-text" role="alert">
          <span>{t('groups.loadFailed')}: {errorText(groupsQuery.error)}</span>
          <Button type="button" size="sm" variant="outline" onClick={() => void groupsQuery.refetch()}>
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            {t('groups.retry')}
          </Button>
        </div>
      )}

      {!groupsQuery.isLoading && !groupsQuery.isError && groups.length === 0 && (
        <div className="rounded-md border border-dashed border-warm-border p-6 text-center text-sm text-warm-text-muted">
          <p className="font-medium text-warm-text">{t('groups.empty')}</p>
          <p className="mt-1">{t('groups.emptyHint')}</p>
          <Button type="button" size="sm" className="mt-3" onClick={openCreate}>
            <Plus className="h-4 w-4" aria-hidden="true" />
            {t('groups.create')}
          </Button>
        </div>
      )}

      {groups.length > 0 && (
        <div className="flex flex-col gap-4 md:flex-row">
          <div
            className="flex shrink-0 flex-col gap-1 md:w-60"
            role="list"
            aria-label={t('groups.title')}
            data-testid="group-list"
          >
            {groups.map((group) => (
              <Button
                key={group.id}
                type="button"
                variant={selected?.id === group.id ? 'secondary' : 'ghost'}
                className="h-auto w-full justify-between gap-2 px-2 py-2 text-left text-sm"
                onClick={() => {
                  setSelectedId(group.id);
                  setConfirmDeleteId(null);
                }}
                data-testid={`group-item-${group.id}`}
              >
                <span className="min-w-0 truncate">{group.name}</span>
                <span className="shrink-0 text-xs text-warm-text-muted">
                  {t('groups.memberCount', { count: group.member_count })}
                </span>
              </Button>
            ))}
          </div>

          <div className="min-w-0 flex-1 rounded-md border border-warm-border bg-warm-surface p-3" data-testid="group-detail">
            {!selected && (
              <p className="text-sm text-warm-text-muted">{t('groups.selectGroup')}</p>
            )}
            {selected && (
              <div className="flex flex-col gap-4">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <h4 className="truncate text-base font-semibold text-warm-text">{selected.name}</h4>
                      <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                        {t(`groups.status.${selected.status}`)}
                      </span>
                    </div>
                    {selected.description && (
                      <p className="mt-1 text-sm text-warm-text-muted">{selected.description}</p>
                    )}
                  </div>
                  <div className="flex items-center gap-1">
                    <Button type="button" size="sm" variant="ghost" onClick={openEdit}>
                      <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('groups.edit')}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="text-destructive-text"
                      onClick={() => setConfirmDeleteId(selected.id)}
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('groups.delete')}
                    </Button>
                  </div>
                </div>

                {confirmDeleteId === selected.id && (
                  <div className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 bg-destructive/5 p-3 text-sm text-destructive-text" role="alertdialog">
                    <span className="min-w-0 flex-1">
                      {t('groups.deleteConfirm', { name: selected.name })}
                    </span>
                    <Button
                      type="button"
                      size="sm"
                      variant="destructive"
                      onClick={() => void handleDelete(selected)}
                    >
                      {t('groups.deleteConfirmButton')}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => setConfirmDeleteId(null)}
                    >
                      {t('groups.cancel')}
                    </Button>
                  </div>
                )}

                <section className="flex flex-col gap-2" data-testid="group-members">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h5 className="text-sm font-semibold text-warm-text">
                      {t('groups.members')}
                    </h5>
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
                  <div className="flex flex-col gap-1">
                    {members.map((member) => (
                      <div
                        key={member.id}
                        className="flex items-center justify-between gap-2 rounded-md border border-warm-border px-2 py-1.5 text-sm"
                        data-testid={`group-member-${member.bot_id}`}
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <span className="truncate text-warm-text">{member.bot_name}</span>
                          <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                            {t(`groups.role.${member.role}`)}
                          </span>
                        </div>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="text-destructive-text"
                          aria-label={t('groups.removeMember', { name: member.bot_name })}
                          onClick={() => void handleRemoveMember(member.bot_id)}
                        >
                          <UserMinus className="h-3.5 w-3.5" aria-hidden="true" />
                        </Button>
                      </div>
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
                        value={memberToAdd}
                        onChange={(e) => setMemberToAdd(e.target.value)}
                        disabled={candidateBots.length === 0}
                        className="mt-1 w-full rounded-md border border-warm-border bg-warm-surface px-2 py-1.5 text-sm text-warm-text disabled:cursor-not-allowed disabled:opacity-50"
                      >
                        <option value="">
                          {candidateBots.length === 0 ? t('groups.noAvailableBots') : t('groups.selectBot')}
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
                      disabled={!memberToAdd || addMember.isPending}
                      onClick={() => void handleAddMember()}
                      data-testid="add-member-button"
                    >
                      <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('groups.addMember')}
                    </Button>
                  </div>
                </section>

                <section className="flex flex-col gap-2" data-testid="group-messages">
                  <h5 className="text-sm font-semibold text-warm-text">{t('groups.messages')}</h5>
                  {messagesQuery.isError && (
                    <p className="text-sm text-destructive-text" role="alert">
                      {errorText(messagesQuery.error)}
                    </p>
                  )}
                  {!messagesQuery.isLoading && (messagesQuery.data ?? []).length === 0 && (
                    <p className="text-sm text-warm-text-muted">{t('groups.noMessages')}</p>
                  )}
                  <div className="flex max-h-80 flex-col gap-2 overflow-auto">
                    {(messagesQuery.data ?? []).map((msg) => {
                      const failedDeliveries = messageDeliveries(msg.metadata).filter(
                        (d) => d.status !== 'delivered',
                      );
                      const retrying = retryingMessageId === msg.id;
                      return (
                        <div
                          key={msg.id}
                          className="rounded-md border border-warm-border p-2 text-sm"
                          data-testid={`group-message-${msg.id}`}
                        >
                          <div className="flex flex-wrap items-center gap-2 text-xs text-warm-text-muted">
                            <span className="font-medium text-warm-text">
                              {msg.sender_bot_name || t(`groups.sender${msg.sender_type === 'bot' ? 'Bot' : msg.sender_type === 'user' ? 'User' : 'System'}`)}
                            </span>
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
                                onClick={() => void handleRetryDelivery(msg.id)}
                                data-testid={`retry-delivery-${msg.id}`}
                              >
                                <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                                {retrying ? t('groups.deliveryRetrying') : t('groups.deliveryRetry')}
                              </Button>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                  <div className="flex flex-col gap-2 border-t border-warm-border pt-2" data-testid="group-message-composer">
                    <div>
                      <label htmlFor="bot-group-message-content" className="text-xs text-warm-text-muted">
                        {t('groups.messageInputLabel')}
                      </label>
                      <Textarea
                        id="bot-group-message-content"
                        aria-label={t('groups.messageInputLabel')}
                        value={messageContent}
                        placeholder={t('groups.messagePlaceholder')}
                        onChange={(e) => setMessageContent(e.target.value)}
                        rows={2}
                        className="mt-1"
                        data-testid="group-message-input"
                      />
                    </div>
                    <div className="flex flex-wrap items-end gap-2">
                      <div className="min-w-0 flex-1">
                        <label htmlFor="bot-group-message-target" className="text-xs text-warm-text-muted">
                          {t('groups.targetLabel')}
                        </label>
                        <select
                          id="bot-group-message-target"
                          aria-label={t('groups.targetLabel')}
                          value={messageTarget}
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
                </section>
              </div>
            )}
          </div>
        </div>
      )}

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{editing ? t('groups.editTitle') : t('groups.createTitle')}</DialogTitle>
            <DialogDescription>{t('groups.description')}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-3">
            {!editing && myOrgs.length > 0 && (
              <OwnerPicker value={owner} onChange={setOwner} userId={currentUserId} autoSelectDefault={false} />
            )}
            <div className="flex flex-col gap-1">
              <Label htmlFor="bot-group-name">{t('groups.name')}</Label>
              <Input
                id="bot-group-name"
                value={name}
                placeholder={t('groups.namePlaceholder')}
                onChange={(e) => setName(e.target.value)}
                maxLength={100}
              />
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="bot-group-description">{t('groups.descriptionLabel')}</Label>
              <Textarea
                id="bot-group-description"
                value={description}
                placeholder={t('groups.descriptionPlaceholder')}
                onChange={(e) => setDescription(e.target.value)}
                rows={3}
              />
            </div>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setDialogOpen(false)}>
              {t('groups.cancel')}
            </Button>
            <Button
              type="button"
              disabled={!name.trim() || saving}
              onClick={() => void handleSave()}
              data-testid="save-group-button"
            >
              {t('groups.save')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
