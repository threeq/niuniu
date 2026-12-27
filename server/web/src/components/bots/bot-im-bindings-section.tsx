import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Copy, ExternalLink, Pencil, Plug, Plus, Trash2, UserCheck, Users } from 'lucide-react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { botApi, botBindingApi } from '@/lib/bot-api';
import { copyTextToClipboard } from '@/lib/copy-to-clipboard';
import { imbotOwnerApi } from '@/lib/imbot-api';
import type {
  BotChatBinding,
  BotChatBindingPurpose,
  BotChatBindingReplyPolicy,
  BotChatBindingStatus,
  BotChatBindingTriggerMode,
  BotKnownActor,
} from '@/types/bot';
import type { ImBotChannel, ImBotPendingChat } from '@/types/imbot';
import { ConnectionErrorAlert } from './bot-connection-shared';
import {
  botConnectionErrorMessage,
  formatRelativeTime,
  isForbiddenError,
  parseOptionalPositiveId,
  type ConnectionTranslate,
} from './bot-connection-utils';
import { ImAllowlistEditor } from './im-allowlist-editor';

function knownActorSuggestions(actors: BotKnownActor[] | undefined) {
  if (!actors || actors.length === 0) return undefined;
  return actors.map((actor) => ({
    id: actor.actor_ext_id,
    label: actor.actor_name || undefined,
  }));
}

function BindingKnownActorsPanel({
  botId,
  botIdStr,
  binding,
  pending,
  onSetOwner,
  onAddAllowlist,
  onRemoveAllowlist,
}: {
  botId: number | string;
  botIdStr: string;
  binding: BotChatBinding;
  pending: boolean;
  onSetOwner: (actorId: string) => void;
  onAddAllowlist: (actorId: string) => void;
  onRemoveAllowlist: (actorId: string) => void;
}) {
  const { t, i18n } = useTranslation('bots');
  const translate = t as unknown as ConnectionTranslate;
  const [copying, setCopying] = useState<string | null>(null);
  const q = useQuery({
    queryKey: ['bot-known-actors', botIdStr, 'binding', binding.id],
    queryFn: () => botBindingApi.knownActors(botId, binding.id),
    retry: false,
  });

  const copyActor = (actorId: string) => {
    setCopying(actorId);
    void copyTextToClipboard(actorId)
      .then((ok) => {
        if (ok) toast.success(t('connection.copied'));
        else toast.error(t('connection.copyFailed'));
      })
      .finally(() => setCopying(null));
  };

  return (
    <div
      className="flex flex-col gap-1.5 rounded border bg-muted/30 p-2"
      data-testid={`known-actors-${binding.id}`}
    >
      <p className="flex items-center gap-1.5 text-xs font-medium text-foreground">
        <Users className="h-3.5 w-3.5" aria-hidden="true" />
        {t('connection.knownActors')}
      </p>
      {q.isLoading ? (
        <p className="text-xs text-muted-foreground">{t('connection.loading')}</p>
      ) : q.isError ? (
        <ConnectionErrorAlert message={botConnectionErrorMessage(translate, q.error)} />
      ) : (q.data ?? []).length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('connection.knownActorsEmpty')}</p>
      ) : (
        <div className="flex flex-col gap-1">
          {(q.data ?? []).map((actor) => {
            const actorId = actor.actor_ext_id;
            const lastSeen = actor.last_seen_at
              ? formatRelativeTime(actor.last_seen_at, i18n.language)
              : t('connection.never');
            const sources = actor.sources?.length
              ? actor.sources
              : [];
            return (
              <div
                key={actorId}
                className="flex flex-col gap-1 rounded border bg-card p-1.5"
                data-testid={`known-actor-${actorId}`}
              >
                <div className="flex items-center gap-1.5">
                  <div className="min-w-0 flex-1">
                    {actor.actor_name && (
                      <span className="block truncate text-xs font-medium text-foreground">
                        {actor.actor_name}
                      </span>
                    )}
                    <span className="flex items-center gap-1 text-xs text-muted-foreground">
                      <span className="truncate font-mono">{actorId}</span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        className="h-5 w-5 shrink-0"
                        disabled={copying === actorId}
                        aria-label={t('connection.copyActorId')}
                        onClick={() => copyActor(actorId)}
                      >
                        <Copy className="h-3 w-3" aria-hidden="true" />
                      </Button>
                    </span>
                  </div>
                  <Badge
                    variant={
                      actor.is_owner ? 'default' : actor.allowed ? 'secondary' : 'outline'
                    }
                  >
                    {actor.is_owner
                      ? t('connection.knownActorOwner')
                      : actor.allowed
                        ? t('connection.knownActorAllowed')
                        : t('connection.knownActorUnauthorized')}
                  </Badge>
                </div>
                <div className="flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
                  {sources.map((source) => (
                    <Badge
                      key={source}
                      variant="outline"
                      className={
                        source === 'audit_denied' ? 'border-destructive/40 text-destructive-text' : undefined
                      }
                    >
                      {t(`connection.source.${source}`, { defaultValue: source })}
                    </Badge>
                  ))}
                  <span>
                    {t('connection.lastActive')}: {lastSeen}
                  </span>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {!actor.is_owner && (
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      className="h-6 text-xs"
                      disabled={pending}
                      onClick={() => onSetOwner(actorId)}
                    >
                      {t('connection.knownActorSetOwner')}
                    </Button>
                  )}
                  {!actor.allowed && (
                    <Button
                      type="button"
                      size="sm"
                      className="h-6 text-xs"
                      disabled={pending}
                      onClick={() => onAddAllowlist(actorId)}
                    >
                      {t('connection.knownActorAddToAllowlist')}
                    </Button>
                  )}
                  {actor.allowed && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-6 text-xs"
                      disabled={pending}
                      onClick={() => onRemoveAllowlist(actorId)}
                    >
                      {t('connection.knownActorRemoveFromAllowlist')}
                    </Button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

const PURPOSES: BotChatBindingPurpose[] = ['main', 'task', 'observe', 'notify'];
const TRIGGER_MODES: BotChatBindingTriggerMode[] = ['mention', 'always', 'observe'];
const REPLY_POLICIES: BotChatBindingReplyPolicy[] = ['final_only', 'progress_and_final', 'none'];
const NO_PROJECT = '__none__';
const ALL_CHATS = '__all__';

function bindingStatusOf(binding: BotChatBinding): BotChatBindingStatus {
  if (binding.status) return binding.status;
  return binding.enabled ? 'active' : 'disabled';
}

function channelOnline(channel: ImBotChannel): boolean {
  return channel.online ?? channel.online_status === 'online';
}

function parseProjectSelection(raw: string): { ok: boolean; value: number | null } {
  if (!raw || raw === NO_PROJECT) return { ok: true, value: null };
  return parseOptionalPositiveId(raw);
}

export function BotImBindingsSection({ botId }: { botId: number | string }) {
  const { t, i18n } = useTranslation('bots');
  const translate = t as unknown as ConnectionTranslate;
  const qc = useQueryClient();
  const botIdStr = String(botId);
  const numericBotId = Number(botId);

  const botQ = useQuery({
    queryKey: ['bots', botIdStr],
    queryFn: () => botApi.get(botId),
    retry: false,
  });
  const ownerParam =
    botQ.data?.owner_type && botQ.data.owner_id != null
      ? `${botQ.data.owner_type}:${botQ.data.owner_id}`
      : undefined;

  const channelsQ = useQuery({
    queryKey: ['imbot-owner-channels', ownerParam ?? 'all'],
    queryFn: () => imbotOwnerApi.listChannels(ownerParam),
  });
  const bindingsQ = useQuery({
    queryKey: ['bot-bindings', botIdStr],
    queryFn: () => botBindingApi.list(botId),
  });
  const projectsQ = useQuery({
    queryKey: ['bot-projects', botIdStr],
    queryFn: () => botApi.listProjects(botId),
    retry: false,
  });
  const requestsQ = useQuery({
    queryKey: ['imbot-owner-chat-requests', ownerParam ?? 'all'],
    queryFn: () => imbotOwnerApi.listChatRequests(ownerParam),
  });

  const channels = useMemo(() => {
    const list = channelsQ.data ?? [];
    if (!ownerParam) return list;
    const [ownerType, ownerIdRaw] = ownerParam.split(':');
    const ownerId = Number(ownerIdRaw);
    return list.filter((channel) => {
      const type = channel.owner?.type ?? channel.owner_type;
      const id = channel.owner?.id ?? channel.owner_id;
      if (type && type !== ownerType) return false;
      if (type && type === ownerType && id != null && Number.isSafeInteger(ownerId) && ownerId > 0) {
        return id === ownerId;
      }
      return true;
    });
  }, [channelsQ.data, ownerParam]);
  const bindings = useMemo(() => bindingsQ.data ?? [], [bindingsQ.data]);
  const requests = useMemo(() => requestsQ.data ?? [], [requestsQ.data]);

  const projectOptions = useMemo(() => {
    const fromBot = (projectsQ.data ?? []).map((p) => ({
      id: p.project_id,
      name: p.project_name || `#${p.project_id}`,
    }));
    if (fromBot.length > 0) return fromBot;
    const fallback = botQ.data?.default_project_id;
    return fallback ? [{ id: fallback, name: `#${fallback}` }] : [];
  }, [projectsQ.data, botQ.data]);

  const channelIds = useMemo(() => new Set(channels.map((c) => c.id)), [channels]);
  const pendingRequests = useMemo(
    () =>
      requests.filter((r) => {
        if (r.status && r.status !== 'pending') return false;
        if (r.bot_id != null) return r.bot_id === numericBotId;
        if (r.channel_id != null && channelIds.size > 0) return channelIds.has(r.channel_id);
        return true;
      }),
    [requests, channelIds, numericBotId],
  );

  const [channelId, setChannelId] = useState('');
  const [chatTarget, setChatTarget] = useState(ALL_CHATS);
  const [purpose, setPurpose] = useState<BotChatBindingPurpose>('main');
  const [triggerMode, setTriggerMode] = useState<BotChatBindingTriggerMode>('mention');
  const [replyPolicy, setReplyPolicy] = useState<BotChatBindingReplyPolicy>('final_only');
  const [defaultProjectId, setDefaultProjectId] = useState(NO_PROJECT);
  const [allowlist, setAllowlist] = useState<string[]>([]);
  const [formError, setFormError] = useState<string | null>(null);
  const [sectionError, setSectionError] = useState<string | null>(null);
  const [showCreateForm, setShowCreateForm] = useState(false);
  const [expandedKnownId, setExpandedKnownId] = useState<number | null>(null);

  const [editingId, setEditingId] = useState<number | null>(null);
  const [editPurpose, setEditPurpose] = useState<BotChatBindingPurpose>('main');
  const [editTriggerMode, setEditTriggerMode] = useState<BotChatBindingTriggerMode>('mention');
  const [editReplyPolicy, setEditReplyPolicy] = useState<BotChatBindingReplyPolicy>('final_only');
  const [editDefaultProject, setEditDefaultProject] = useState(NO_PROJECT);
  const [editAllowlist, setEditAllowlist] = useState<string[]>([]);
  const [editError, setEditError] = useState<string | null>(null);

  const [approvingId, setApprovingId] = useState<number | null>(null);
  const [approvePurpose, setApprovePurpose] = useState<BotChatBindingPurpose>('main');
  const [approveTriggerMode, setApproveTriggerMode] = useState<BotChatBindingTriggerMode>('mention');
  const [approveReplyPolicy, setApproveReplyPolicy] =
    useState<BotChatBindingReplyPolicy>('final_only');
  const [approveDefaultProject, setApproveDefaultProject] = useState(NO_PROJECT);
  const [approveAllowlist, setApproveAllowlist] = useState<string[]>([]);
  const [approveError, setApproveError] = useState<string | null>(null);

  const fail = (err: unknown, setter: (message: string) => void) => {
    const message = botConnectionErrorMessage(translate, err);
    setter(message);
    toast.error(message);
  };

  const invalidateAll = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: ['bot-bindings', botIdStr] }),
      qc.invalidateQueries({ queryKey: ['imbot-owner-chat-requests'] }),
    ]);
  };

  const createBinding = useMutation({
    mutationFn: (input: Parameters<typeof botBindingApi.create>[1]) =>
      botBindingApi.create(botId, input),
    onSuccess: async () => {
      toast.success(t('connection.bindingCreated'));
      setShowCreateForm(false);
      setChannelId('');
      setChatTarget(ALL_CHATS);
      setPurpose('main');
      setTriggerMode('mention');
      setReplyPolicy('final_only');
      setDefaultProjectId(NO_PROJECT);
      setAllowlist([]);
      setFormError(null);
      await invalidateAll();
    },
    onError: (err) => fail(err, setFormError),
  });

  const updateActorAccess = useMutation({
    mutationFn: ({
      bindingId,
      input,
    }: {
      bindingId: number;
      input: Parameters<typeof botBindingApi.update>[2];
    }) => botBindingApi.update(botId, bindingId, input),
    onSuccess: async (_row, vars) => {
      toast.success(t('connection.bindingUpdated'));
      setSectionError(null);
      await invalidateAll();
      await qc.invalidateQueries({ queryKey: ['bot-known-actors', botIdStr, 'binding', vars.bindingId] });
      await qc.invalidateQueries({ queryKey: ['bot-known-actors', botIdStr, 'channel'] });
    },
    onError: (err) => fail(err, setSectionError),
  });

  const collapseCreateForm = () => {
    setShowCreateForm(false);
    setFormError(null);
  };

  const setBindingOwner = (binding: BotChatBinding, actorId: string) => {
    updateActorAccess.mutate({
      bindingId: binding.id,
      input: { owner_actor_id: actorId },
    });
  };

  const addBindingAllowlist = (binding: BotChatBinding, actorId: string) => {
    const next = Array.from(new Set([...binding.allowlist, actorId]));
    if (editingId === binding.id) setEditAllowlist(next);
    updateActorAccess.mutate({ bindingId: binding.id, input: { allowlist: next } });
  };

  const removeBindingAllowlist = (binding: BotChatBinding, actorId: string) => {
    const next = binding.allowlist.filter((entry) => entry !== actorId);
    if (editingId === binding.id) setEditAllowlist(next);
    updateActorAccess.mutate({ bindingId: binding.id, input: { allowlist: next } });
  };

  const editKnownActorsQ = useQuery({
    queryKey: ['bot-known-actors', botIdStr, 'binding', editingId],
    queryFn: () => botBindingApi.knownActors(botId, editingId as number),
    enabled: editingId != null,
    retry: false,
  });
  const createChatExtId = chatTarget !== ALL_CHATS ? chatTarget : '';
  const createKnownActorsQ = useQuery({
    queryKey: ['bot-known-actors', botIdStr, 'channel', channelId, createChatExtId],
    queryFn: () =>
      botBindingApi.knownChannelActors(botId, {
        channelId: Number(channelId),
        chatExtId: createChatExtId,
      }),
    enabled: showCreateForm && Number(channelId) > 0,
    retry: false,
  });
  const approvingRequest = useMemo(
    () => (approvingId != null ? pendingRequests.find((r) => r.id === approvingId) : undefined),
    [approvingId, pendingRequests],
  );
  const approveChatExtId =
    approvingRequest?.chat_ext_id || approvingRequest?.external_chat_id || '';
  const approveKnownActorsQ = useQuery({
    queryKey: [
      'bot-known-actors',
      botIdStr,
      'channel',
      approvingRequest?.channel_id ?? 0,
      approveChatExtId,
    ],
    queryFn: () =>
      botBindingApi.knownChannelActors(botId, {
        channelId: approvingRequest?.channel_id ?? 0,
        chatExtId: approveChatExtId,
      }),
    enabled: approvingRequest != null && (approvingRequest.channel_id ?? 0) > 0,
    retry: false,
  });

  const updateBinding = useMutation({
    mutationFn: ({ id, input }: { id: number; input: Parameters<typeof botBindingApi.update>[2] }) =>
      botBindingApi.update(botId, id, input),
    onSuccess: async () => {
      toast.success(t('connection.bindingUpdated'));
      setEditingId(null);
      setEditError(null);
      await invalidateAll();
    },
    onError: (err) => fail(err, setEditError),
  });

  const toggleBinding = useMutation({
    mutationFn: (binding: BotChatBinding) => {
      const nextEnabled = bindingStatusOf(binding) !== 'active';
      return botBindingApi.update(botId, binding.id, {
        status: nextEnabled ? 'active' : 'disabled',
        enabled: nextEnabled,
      });
    },
    onSuccess: async () => {
      setSectionError(null);
      await invalidateAll();
    },
    onError: (err) => fail(err, setSectionError),
  });

  const deleteBinding = useMutation({
    mutationFn: (id: number) => botBindingApi.remove(botId, id),
    onSuccess: async () => {
      toast.success(t('connection.bindingDeleted'));
      setSectionError(null);
      await invalidateAll();
    },
    onError: (err) => fail(err, setSectionError),
  });

  const approveRequest = useMutation({
    mutationFn: async (vars: {
      req: ImBotPendingChat;
      projectId: number | null;
      purpose: BotChatBindingPurpose;
      triggerMode: BotChatBindingTriggerMode;
      replyPolicy: BotChatBindingReplyPolicy;
      allowlist: string[];
    }) => {
      const externalChatId = vars.req.chat_ext_id || vars.req.external_chat_id || '';
      const externalChatName = vars.req.chat_name || vars.req.external_chat_name || '';
      const result = await imbotOwnerApi.approveChatRequest(vars.req.id, {
        bot_id: numericBotId,
        purpose: vars.purpose,
        trigger_mode: vars.triggerMode,
        reply_policy: vars.replyPolicy,
        default_project_id: vars.projectId,
        allowlist: vars.allowlist,
        channel_id: vars.req.channel_id,
        external_chat_id: externalChatId,
        external_chat_name: externalChatName,
        external_chat_type: vars.req.external_chat_type,
        external_thread_id: vars.req.external_thread_id,
      });
      // Older servers only approve the chat -> project route. Add the Bot chat
      // binding in a second step so the Bot-first state matches the new API.
      if (result && (result as { legacyFallback?: boolean }).legacyFallback) {
        await botBindingApi.create(botId, {
          channel_id: vars.req.channel_id,
          external_chat_id: externalChatId,
          external_chat_name: externalChatName,
          external_chat_type: vars.req.external_chat_type,
          external_thread_id: vars.req.external_thread_id,
          purpose: vars.purpose,
          trigger_mode: vars.triggerMode,
          reply_policy: vars.replyPolicy,
          default_project_id: vars.projectId,
          allowlist: vars.allowlist,
          status: 'active',
          enabled: true,
        });
      }
      return result;
    },
    onSuccess: async () => {
      toast.success(t('connection.approveOk'));
      setApprovingId(null);
      setApproveError(null);
      await invalidateAll();
    },
    onError: (err) => fail(err, setApproveError),
  });

  const rejectRequest = useMutation({
    mutationFn: (id: number) => imbotOwnerApi.rejectChatRequest(id),
    onSuccess: async () => {
      toast.success(t('connection.rejectOk'));
      setSectionError(null);
      await invalidateAll();
    },
    onError: (err) => fail(err, setSectionError),
  });

  const knownChats = useMemo(() => {
    if (!channelId) return [];
    const map = new Map<string, { id: string; name: string }>();
    for (const binding of bindings) {
      if (String(binding.channel_id) !== channelId) continue;
      if (!binding.external_chat_id) continue;
      map.set(binding.external_chat_id, {
        id: binding.external_chat_id,
        name: binding.external_chat_name || binding.external_chat_id,
      });
    }
    for (const req of pendingRequests) {
      if (String(req.channel_id) !== channelId) continue;
      const ext = req.chat_ext_id || req.external_chat_id || '';
      if (!ext) continue;
      map.set(ext, {
        id: ext,
        name: req.chat_name || req.external_chat_name || ext,
      });
    }
    return Array.from(map.values());
  }, [bindings, pendingRequests, channelId]);

  const channelById = useMemo(() => {
    const map = new Map<number, ImBotChannel>();
    for (const channel of channels) map.set(channel.id, channel);
    return map;
  }, [channels]);

  const projectName = (id: number | null | undefined) => {
    if (id == null) return t('connection.defaultProjectNone');
    return projectOptions.find((p) => p.id === id)?.name ?? `#${id}`;
  };

  const channelName = (id: number) => {
    const channel = channelById.get(id);
    if (!channel) return `#${id}`;
    return `${channel.name} · ${t(`connection.channelType.${channel.channel_type}`)}`;
  };

  const startEdit = (binding: BotChatBinding) => {
    setEditingId(binding.id);
    setEditPurpose(binding.purpose);
    setEditTriggerMode(binding.trigger_mode ?? 'mention');
    setEditReplyPolicy(binding.reply_policy ?? 'final_only');
    setEditDefaultProject(
      binding.default_project_id ? String(binding.default_project_id) : NO_PROJECT,
    );
    setEditAllowlist(binding.allowlist);
    setEditError(null);
  };

  const submitCreate = () => {
    const channel = parseOptionalPositiveId(channelId);
    if (!channel.ok || channel.value == null) {
      setFormError(t('connection.error.channelRequired'));
      return;
    }
    const project = parseProjectSelection(defaultProjectId);
    if (!project.ok) {
      setFormError(t('connection.error.invalidProject'));
      return;
    }
    const selectedChat =
      chatTarget !== ALL_CHATS ? knownChats.find((c) => c.id === chatTarget) : undefined;
    setFormError(null);
    createBinding.mutate({
      channel_id: channel.value,
      external_chat_id: selectedChat?.id ?? '',
      external_chat_name: selectedChat?.name ?? '',
      purpose,
      trigger_mode: triggerMode,
      reply_policy: replyPolicy,
      default_project_id: project.value,
      allowlist,
      status: 'active',
      enabled: true,
    });
  };

  const submitEdit = (binding: BotChatBinding) => {
    const project = parseProjectSelection(editDefaultProject);
    if (!project.ok) {
      setEditError(t('connection.error.invalidProject'));
      return;
    }
    setEditError(null);
    updateBinding.mutate({
      id: binding.id,
      input: {
        purpose: editPurpose,
        trigger_mode: editTriggerMode,
        reply_policy: editReplyPolicy,
        default_project_id: project.value,
        allowlist: editAllowlist,
      },
    });
  };

  const startApprove = (req: ImBotPendingChat) => {
    setApprovingId(req.id);
    setApprovePurpose('main');
    setApproveTriggerMode('mention');
    setApproveReplyPolicy('final_only');
    const fallbackProject =
      botQ.data?.default_project_id ?? projectOptions[0]?.id ?? null;
    setApproveDefaultProject(fallbackProject != null ? String(fallbackProject) : NO_PROJECT);
    setApproveAllowlist([]);
    setApproveError(null);
  };

  const submitApprove = (req: ImBotPendingChat) => {
    const project = parseProjectSelection(approveDefaultProject);
    if (!project.ok) {
      setApproveError(t('connection.error.invalidProject'));
      return;
    }
    setApproveError(null);
    approveRequest.mutate({
      req,
      projectId: project.value,
      purpose: approvePurpose,
      triggerMode: approveTriggerMode,
      replyPolicy: approveReplyPolicy,
      allowlist: approveAllowlist,
    });
  };

  const forbidden = isForbiddenError(bindingsQ.error) || isForbiddenError(channelsQ.error);
  const triggerHint =
    triggerMode === 'always' || editTriggerMode === 'always' || approveTriggerMode === 'always';

  return (
    <section className="flex flex-col gap-2" data-testid="bot-im-bindings">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
            <Plug className="h-3.5 w-3.5" aria-hidden="true" />
            {t('connection.imTitle')}
          </h4>
          <p className="text-xs text-muted-foreground">{t('connection.imDescription')}</p>
        </div>
        <a
          href="/settings?tab=imbot"
          className="inline-flex shrink-0 items-center gap-1 text-xs text-brand hover:underline"
        >
          <ExternalLink className="h-3 w-3" aria-hidden="true" />
          {t('connection.manageChannels')}
        </a>
      </div>

      {forbidden ? (
        <ConnectionErrorAlert message={t('connection.noPermission')} />
      ) : (
        <>
          {bindingsQ.isError && (
            <ConnectionErrorAlert
              message={botConnectionErrorMessage(translate, bindingsQ.error)}
            />
          )}
          {channelsQ.isError && (
            <ConnectionErrorAlert
              message={botConnectionErrorMessage(translate, channelsQ.error)}
            />
          )}
          {sectionError && <ConnectionErrorAlert message={sectionError} />}

          {pendingRequests.length > 0 && (
            <div className="flex flex-col gap-2 rounded-md border border-warning/40 bg-warning/5 p-2">
              <p className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <UserCheck className="h-3.5 w-3.5 text-warning" aria-hidden="true" />
                {t('connection.pendingTitle', { count: pendingRequests.length })}
              </p>
              <p className="text-xs text-muted-foreground">{t('connection.pendingHint')}</p>
              {pendingRequests.map((req) => {
                const chatLabel = req.chat_name || req.external_chat_name || req.chat_ext_id;
                const chatExt = req.chat_ext_id || req.external_chat_id || '';
                const open = approvingId === req.id;
                return (
                  <div
                    key={req.id}
                    className="flex flex-col gap-1.5 rounded border bg-card p-2 text-xs"
                    data-testid={`pending-request-${req.id}`}
                  >
                    <div className="flex items-center gap-2">
                      <div className="min-w-0 flex-1">
                        <p className="truncate text-sm text-foreground">{chatLabel}</p>
                        <p className="truncate text-muted-foreground">
                          {chatExt}
                          {req.channel_id ? ` · ${channelName(req.channel_id)}` : ''}
                        </p>
                        {req.actor_ext_id ? (
                          <p
                            className="flex items-center gap-1 truncate text-muted-foreground"
                            data-testid={`pending-actor-${req.id}`}
                          >
                            <span>{t('connection.actorId')}:</span>
                            <span className="truncate font-mono">{req.actor_ext_id}</span>
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon"
                              className="h-5 w-5 shrink-0"
                              aria-label={t('connection.copyActorId')}
                              onClick={() => {
                                void copyTextToClipboard(req.actor_ext_id as string).then((ok) => {
                                  if (ok) toast.success(t('connection.copied'));
                                  else toast.error(t('connection.copyFailed'));
                                });
                              }}
                            >
                              <Copy className="h-3 w-3" aria-hidden="true" />
                            </Button>
                          </p>
                        ) : null}
                      </div>
                      <Button
                        type="button"
                        size="sm"
                        className="h-7 text-xs"
                        onClick={() => (open ? setApprovingId(null) : startApprove(req))}
                      >
                        {open ? t('connection.cancel') : t('connection.approve')}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 text-xs"
                        disabled={rejectRequest.isPending}
                        onClick={() => rejectRequest.mutate(req.id)}
                      >
                        {t('connection.reject')}
                      </Button>
                    </div>
                    {open && (
                      <div className="flex flex-col gap-1.5 border-t pt-1.5">
                        <div className="flex flex-wrap gap-1.5">
                          <Select
                            value={approvePurpose}
                            onValueChange={(v) => setApprovePurpose(v as BotChatBindingPurpose)}
                          >
                            <SelectTrigger
                              className="h-8 w-28 text-xs"
                              aria-label={t('connection.purposeLabel')}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {PURPOSES.map((p) => (
                                <SelectItem key={p} value={p}>
                                  {t(`connection.purpose.${p}`)}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                          <Select
                            value={approveTriggerMode}
                            onValueChange={(v) =>
                              setApproveTriggerMode(v as BotChatBindingTriggerMode)
                            }
                          >
                            <SelectTrigger
                              className="h-8 w-28 text-xs"
                              aria-label={t('connection.triggerModeLabel')}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {TRIGGER_MODES.map((m) => (
                                <SelectItem key={m} value={m}>
                                  {t(`connection.triggerMode.${m}`)}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                          <Select
                            value={approveReplyPolicy}
                            onValueChange={(v) =>
                              setApproveReplyPolicy(v as BotChatBindingReplyPolicy)
                            }
                          >
                            <SelectTrigger
                              className="h-8 w-32 text-xs"
                              aria-label={t('connection.replyPolicyLabel')}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {REPLY_POLICIES.map((p) => (
                                <SelectItem key={p} value={p}>
                                  {t(`connection.replyPolicy.${p}`)}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                          <Select
                            value={approveDefaultProject}
                            onValueChange={setApproveDefaultProject}
                          >
                            <SelectTrigger
                              className="h-8 w-36 text-xs"
                              aria-label={t('connection.defaultProject')}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              <SelectItem value={NO_PROJECT}>
                                {t('connection.defaultProjectNone')}
                              </SelectItem>
                              {projectOptions.map((p) => (
                                <SelectItem key={p.id} value={String(p.id)}>
                                  {p.name}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </div>
                        {req.actor_ext_id && (
                          <p className="text-xs text-muted-foreground">
                            {t('connection.approveOwnerHint', { actor: req.actor_ext_id })}
                          </p>
                        )}
                        <ImAllowlistEditor
                          value={approveAllowlist}
                          onChange={setApproveAllowlist}
                          disabled={approveRequest.isPending}
                          suggestions={knownActorSuggestions(approveKnownActorsQ.data)}
                        />
                        {approveError && <ConnectionErrorAlert message={approveError} />}
                        <div className="flex gap-1.5">
                          <Button
                            type="button"
                            size="sm"
                            className="h-7 text-xs"
                            disabled={approveRequest.isPending}
                            onClick={() => submitApprove(req)}
                          >
                            {t('connection.approveConfirm')}
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="secondary"
                            className="h-7 text-xs"
                            onClick={() => setApprovingId(null)}
                          >
                            {t('connection.cancel')}
                          </Button>
                        </div>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {bindingsQ.isLoading ? (
            <p className="text-xs text-muted-foreground">{t('connection.loading')}</p>
          ) : bindings.length === 0 ? (
            <p className="text-xs text-muted-foreground">{t('connection.noBindings')}</p>
          ) : (
            bindings.map((b) => {
              const status = bindingStatusOf(b);
              const chatLabel =
                b.external_chat_name || b.external_chat_id || t('connection.wildcard');
              const threadLabel = b.external_thread_id
                ? ` · ${t('connection.threadSuffix', { id: b.external_thread_id })}`
                : '';
              const lastActive = b.last_message_at
                ? formatRelativeTime(b.last_message_at, i18n.language)
                : t('connection.never');
              return (
                <div
                  key={b.id}
                  className="flex flex-col gap-1.5 rounded-md border p-2 text-xs"
                  data-testid={`binding-${b.id}`}
                >
                  <div className="flex items-center gap-2">
                    <div className="min-w-0 flex-1">
                      <span className="block truncate font-medium text-foreground">
                        {chatLabel}
                        {threadLabel}
                      </span>
                      <span className="block truncate text-muted-foreground">
                        {channelName(b.channel_id)}
                      </span>
                    </div>
                    <Badge variant={status === 'active' ? 'default' : status === 'pending' ? 'secondary' : 'outline'}>
                      {t(`connection.bindingStatus.${status}`)}
                    </Badge>
                    <Switch
                      checked={status === 'active'}
                      onCheckedChange={() => toggleBinding.mutate(b)}
                      aria-label={t('connection.toggle')}
                    />
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="h-7 gap-1 px-1.5 text-xs"
                      aria-expanded={expandedKnownId === b.id}
                      onClick={() =>
                        setExpandedKnownId(expandedKnownId === b.id ? null : b.id)
                      }
                    >
                      <Users className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('connection.knownActors')}
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="h-7 w-7"
                      aria-label={t('connection.edit')}
                      onClick={() => startEdit(b)}
                    >
                      <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="h-7 w-7"
                      aria-label={t('connection.delete')}
                      onClick={() => deleteBinding.mutate(b.id)}
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                    </Button>
                  </div>

                  {editingId === b.id ? (
                    <div className="flex flex-col gap-1.5">
                      <div className="flex flex-wrap gap-1.5">
                        <Select
                          value={editPurpose}
                          onValueChange={(v) => setEditPurpose(v as BotChatBindingPurpose)}
                        >
                          <SelectTrigger
                            className="h-8 w-28 text-xs"
                            aria-label={t('connection.purposeLabel')}
                          >
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {PURPOSES.map((p) => (
                              <SelectItem key={p} value={p}>
                                {t(`connection.purpose.${p}`)}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        <Select
                          value={editTriggerMode}
                          onValueChange={(v) =>
                            setEditTriggerMode(v as BotChatBindingTriggerMode)
                          }
                        >
                          <SelectTrigger
                            className="h-8 w-28 text-xs"
                            aria-label={t('connection.triggerModeLabel')}
                          >
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {TRIGGER_MODES.map((m) => (
                              <SelectItem key={m} value={m}>
                                {t(`connection.triggerMode.${m}`)}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        <Select
                          value={editReplyPolicy}
                          onValueChange={(v) =>
                            setEditReplyPolicy(v as BotChatBindingReplyPolicy)
                          }
                        >
                          <SelectTrigger
                            className="h-8 w-32 text-xs"
                            aria-label={t('connection.replyPolicyLabel')}
                          >
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {REPLY_POLICIES.map((p) => (
                              <SelectItem key={p} value={p}>
                                {t(`connection.replyPolicy.${p}`)}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        <Select
                          value={editDefaultProject}
                          onValueChange={setEditDefaultProject}
                        >
                          <SelectTrigger
                            className="h-8 w-36 text-xs"
                            aria-label={t('connection.defaultProject')}
                          >
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            <SelectItem value={NO_PROJECT}>
                              {t('connection.defaultProjectNone')}
                            </SelectItem>
                            {projectOptions.map((p) => (
                              <SelectItem key={p.id} value={String(p.id)}>
                                {p.name}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </div>
                      <ImAllowlistEditor
                        value={editAllowlist}
                        onChange={setEditAllowlist}
                        disabled={updateBinding.isPending}
                        suggestions={knownActorSuggestions(editKnownActorsQ.data)}
                      />
                      {editError && <ConnectionErrorAlert message={editError} />}
                      <div className="flex gap-1.5">
                        <Button
                          type="button"
                          size="sm"
                          className="h-7 text-xs"
                          disabled={updateBinding.isPending}
                          onClick={() => submitEdit(b)}
                        >
                          {t('connection.save')}
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="secondary"
                          className="h-7 text-xs"
                          onClick={() => setEditingId(null)}
                        >
                          {t('connection.cancel')}
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-muted-foreground">
                      <span>{t(`connection.purpose.${b.purpose}`)}</span>
                      <span>
                        {t('connection.triggerModeLabel')}:{' '}
                        {t(`connection.triggerMode.${b.trigger_mode ?? 'mention'}`)}
                      </span>
                      <span>
                        {t('connection.replyPolicyLabel')}:{' '}
                        {t(`connection.replyPolicy.${b.reply_policy ?? 'final_only'}`)}
                      </span>
                      <span>
                        {t('connection.defaultProject')}: {projectName(b.default_project_id)}
                      </span>
                      <span>
                        {t('connection.allowlist')}:{' '}
                        {b.allowlist.length > 0
                          ? `${b.allowlist.join(', ')} (${t('connection.allowlistCount', { count: b.allowlist.length })})`
                          : t('connection.allowlistEmpty')}
                      </span>
                      <span>
                        {t('connection.lastActive')}: {lastActive}
                      </span>
                    </div>
                  )}

                  {expandedKnownId === b.id && (
                    <BindingKnownActorsPanel
                      botId={botId}
                      botIdStr={botIdStr}
                      binding={b}
                      pending={updateActorAccess.isPending}
                      onSetOwner={(actorId) => setBindingOwner(b, actorId)}
                      onAddAllowlist={(actorId) => addBindingAllowlist(b, actorId)}
                      onRemoveAllowlist={(actorId) => removeBindingAllowlist(b, actorId)}
                    />
                  )}
                </div>
              );
            })
          )}

          {!showCreateForm ? (
            <div>
              <Button
                type="button"
                size="sm"
                variant="secondary"
                className="h-8 gap-1 text-xs"
                aria-expanded={false}
                onClick={() => setShowCreateForm(true)}
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                {t('connection.newBinding')}
              </Button>
            </div>
          ) : (
          <div
            className="flex flex-col gap-1.5 rounded-md border border-dashed p-2"
            data-testid="new-binding-form"
          >
            <div className="flex items-center justify-between gap-2">
              <p className="text-xs font-medium text-foreground">{t('connection.newBinding')}</p>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                className="h-7 text-xs"
                onClick={collapseCreateForm}
              >
                {t('connection.cancel')}
              </Button>
            </div>
            {channelsQ.isLoading ? (
              <p className="text-xs text-muted-foreground">{t('connection.loading')}</p>
            ) : channels.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('connection.noChannels')}</p>
            ) : (
              <>
                <div className="flex flex-wrap gap-1.5">
                  <Select
                    value={channelId || undefined}
                    onValueChange={(v) => {
                      setChannelId(v);
                      setChatTarget(ALL_CHATS);
                    }}
                  >
                    <SelectTrigger
                      className="h-8 min-w-40 flex-1 text-xs"
                      aria-label={t('connection.channelLabel')}
                    >
                      <SelectValue placeholder={t('connection.channelPlaceholder')} />
                    </SelectTrigger>
                    <SelectContent>
                      {channels.map((channel) => (
                        <SelectItem key={channel.id} value={String(channel.id)}>
                          {channel.name} · {t(`connection.channelType.${channel.channel_type}`)} ·{' '}
                          {channelOnline(channel) ? t('connection.online') : t('connection.offline')}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <Select value={chatTarget} onValueChange={setChatTarget}>
                    <SelectTrigger
                      className="h-8 min-w-36 flex-1 text-xs"
                      aria-label={t('connection.chatLabel')}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={ALL_CHATS}>{t('connection.wildcard')}</SelectItem>
                      {knownChats.map((chat) => (
                        <SelectItem key={chat.id} value={chat.id}>
                          {chat.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                {channelId && knownChats.length === 0 && (
                  <p className="text-xs text-muted-foreground">{t('connection.noKnownChats')}</p>
                )}
                <div className="flex flex-wrap gap-1.5">
                  <Select
                    value={purpose}
                    onValueChange={(v) => setPurpose(v as BotChatBindingPurpose)}
                  >
                    <SelectTrigger
                      className="h-8 w-28 text-xs"
                      aria-label={t('connection.purposeLabel')}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {PURPOSES.map((p) => (
                        <SelectItem key={p} value={p}>
                          {t(`connection.purpose.${p}`)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <Select
                    value={triggerMode}
                    onValueChange={(v) => setTriggerMode(v as BotChatBindingTriggerMode)}
                  >
                    <SelectTrigger
                      className="h-8 w-28 text-xs"
                      aria-label={t('connection.triggerModeLabel')}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {TRIGGER_MODES.map((m) => (
                        <SelectItem key={m} value={m}>
                          {t(`connection.triggerMode.${m}`)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <Select
                    value={replyPolicy}
                    onValueChange={(v) => setReplyPolicy(v as BotChatBindingReplyPolicy)}
                  >
                    <SelectTrigger
                      className="h-8 w-32 text-xs"
                      aria-label={t('connection.replyPolicyLabel')}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {REPLY_POLICIES.map((p) => (
                        <SelectItem key={p} value={p}>
                          {t(`connection.replyPolicy.${p}`)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <Select value={defaultProjectId} onValueChange={setDefaultProjectId}>
                    <SelectTrigger
                      className="h-8 w-36 text-xs"
                      aria-label={t('connection.defaultProject')}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={NO_PROJECT}>
                        {t('connection.defaultProjectNone')}
                      </SelectItem>
                      {projectOptions.map((p) => (
                        <SelectItem key={p.id} value={String(p.id)}>
                          {p.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                {triggerHint && (
                  <p className="text-xs text-warning" role="note">
                    {t('connection.multiBotTriggerHint')}
                  </p>
                )}
                <ImAllowlistEditor
                  value={allowlist}
                  onChange={setAllowlist}
                  disabled={createBinding.isPending}
                  suggestions={knownActorSuggestions(createKnownActorsQ.data)}
                />
                {formError && <ConnectionErrorAlert message={formError} />}
                <div className="flex justify-end">
                  <Button
                    type="button"
                    size="sm"
                    variant="secondary"
                    className="h-8 gap-1 text-xs"
                    disabled={!channelId || createBinding.isPending}
                    onClick={submitCreate}
                  >
                    <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('connection.add')}
                  </Button>
                </div>
              </>
            )}
          </div>
          )}
        </>
      )}
    </section>
  );
}
