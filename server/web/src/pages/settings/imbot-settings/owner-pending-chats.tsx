import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { UserCheck } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { ImAllowlistEditor } from '@/components/bots/im-allowlist-editor';
import {
  botConnectionErrorMessage,
  type ConnectionTranslate,
} from '@/components/bots/bot-connection-utils';
import { botBindingApi } from '@/lib/bot-api';
import { imbotOwnerApi } from '@/lib/imbot-api';
import type {
  Bot,
  BotChatBindingPurpose,
  BotChatBindingReplyPolicy,
  BotChatBindingTriggerMode,
} from '@/types/bot';
import type { ImBotChannel, ImBotPendingChat } from '@/types/imbot';
import type { Project } from '@/types/api';

const PURPOSES: BotChatBindingPurpose[] = ['main', 'task', 'observe', 'notify'];
const TRIGGER_MODES: BotChatBindingTriggerMode[] = ['mention', 'always', 'observe'];
const REPLY_POLICIES: BotChatBindingReplyPolicy[] = ['final_only', 'progress_and_final', 'none'];
const NO_PROJECT = '__none__';

interface Props {
  pending: ImBotPendingChat[];
  projects: Project[];
  bots: Bot[];
  channels?: ImBotChannel[];
}

// Owner-level pending chat requests: cross-Bot requests waiting for an owning
// Bot. Approving picks the Bot plus the binding policy (purpose, trigger mode,
// reply policy, default project, allowlist); rejecting drops the request.
export function OwnerPendingChats({ pending, projects, bots, channels = [] }: Props) {
  const { t } = useTranslation('settings');

  return (
    <div className="border border-warning/40 bg-warning/5 rounded-lg p-4 space-y-3">
      <p className="text-sm font-medium text-warm-text flex items-center gap-1.5">
        <UserCheck className="h-4 w-4 text-warning" aria-hidden="true" />
        {t('imbot.pendingTitle', { count: pending.length })}
      </p>
      <p className="text-xs text-warm-text-muted">{t('imbot.pendingHint')}</p>
      <div className="space-y-2">
        {pending.map((chat) => (
          <PendingRequestRow
            key={chat.id}
            chat={chat}
            projects={projects}
            bots={bots}
            channels={channels}
          />
        ))}
      </div>
      {bots.length === 0 && (
        <p className="text-xs text-destructive">{t('imbot.noBotsForRequest')}</p>
      )}
      {projects.length === 0 && (
        <p className="text-xs text-destructive">{t('imbot.noWritableProjects')}</p>
      )}
    </div>
  );
}

function PendingRequestRow({
  chat,
  projects,
  bots,
  channels,
}: {
  chat: ImBotPendingChat;
  projects: Project[];
  bots: Bot[];
  channels: ImBotChannel[];
}) {
  const { t } = useTranslation('settings');
  const { t: tBots } = useTranslation('bots');
  const qc = useQueryClient();
  const firstBot = bots[0];
  const initialBotId = firstBot ? String(firstBot.id) : '';
  const initialProjectId =
    firstBot?.default_project_id != null
      ? String(firstBot.default_project_id)
      : projects[0]
        ? String(projects[0].id)
        : NO_PROJECT;

  const [botId, setBotId] = useState(initialBotId);
  const [purpose, setPurpose] = useState<BotChatBindingPurpose>('main');
  const [triggerMode, setTriggerMode] = useState<BotChatBindingTriggerMode>('mention');
  const [replyPolicy, setReplyPolicy] = useState<BotChatBindingReplyPolicy>('final_only');
  const [projectId, setProjectId] = useState(initialProjectId);
  const [allowlist, setAllowlist] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);

  const invalidate = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: ['imbot-owner-chat-requests'] }),
      qc.invalidateQueries({ queryKey: ['bot-bindings'] }),
    ]);
  };

  const approve = useMutation({
    mutationFn: async () => {
      const selectedBotId = Number(botId);
      const defaultProjectId = projectId === NO_PROJECT ? null : Number(projectId);
      const externalChatId = chat.chat_ext_id || chat.external_chat_id || '';
      const externalChatName = chat.chat_name || chat.external_chat_name || '';
      const result = await imbotOwnerApi.approveChatRequest(chat.id, {
        bot_id: selectedBotId,
        purpose,
        trigger_mode: triggerMode,
        reply_policy: replyPolicy,
        default_project_id: defaultProjectId,
        allowlist,
        channel_id: chat.channel_id,
        external_chat_id: externalChatId,
        external_chat_name: externalChatName,
        external_chat_type: chat.external_chat_type,
        external_thread_id: chat.external_thread_id,
      });
      // Legacy servers approve a chat -> project pairing only; add the Bot chat
      // binding in a second step so both backends converge to the same state.
      if (result && (result as { legacyFallback?: boolean }).legacyFallback) {
        await botBindingApi.create(selectedBotId, {
          channel_id: chat.channel_id,
          external_chat_id: externalChatId,
          external_chat_name: externalChatName,
          external_chat_type: chat.external_chat_type,
          external_thread_id: chat.external_thread_id,
          purpose,
          trigger_mode: triggerMode,
          reply_policy: replyPolicy,
          default_project_id: defaultProjectId,
          allowlist,
          status: 'active',
          enabled: true,
        });
      }
      return result;
    },
    onSuccess: async () => {
      setError(null);
      await invalidate();
      toast.success(t('imbot.approveOk'));
    },
    onError: (e) => {
      const message = botConnectionErrorMessage(tBots as unknown as ConnectionTranslate, e);
      setError(message);
      toast.error(message);
    },
  });

  const reject = useMutation({
    mutationFn: () => imbotOwnerApi.rejectChatRequest(chat.id),
    onSuccess: async () => {
      setError(null);
      await invalidate();
      toast.success(t('imbot.rejectOk'));
    },
    onError: (e) => {
      const message = botConnectionErrorMessage(tBots as unknown as ConnectionTranslate, e);
      setError(message);
      toast.error(message);
    },
  });

  const channel = channels.find((c) => c.id === chat.channel_id);
  const channelLabel =
    channel?.name ?? chat.channel_name ?? (chat.channel_id ? `#${chat.channel_id}` : '');
  const chatLabel = chat.chat_name || chat.external_chat_name || chat.chat_ext_id;
  const chatExt = chat.chat_ext_id || chat.external_chat_id || '';
  const disabled = bots.length === 0 || projects.length === 0;

  return (
    <div
      className="flex flex-col gap-2 rounded-md border border-warm-border bg-warm-surface p-3"
      data-testid={`owner-pending-${chat.id}`}
    >
      <div className="flex items-center gap-2">
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm text-warm-text">{chatLabel}</p>
          <p className="truncate text-xs text-warm-text-muted">
            {chatExt}
            {channelLabel ? ` · ${channelLabel}` : ''}
          </p>
        </div>
      </div>

      <div className="grid gap-2 sm:grid-cols-2">
        <Select
          value={botId || undefined}
          onValueChange={(value) => {
            setBotId(value);
            const picked = bots.find((b) => String(b.id) === value);
            if (picked?.default_project_id != null) {
              setProjectId(String(picked.default_project_id));
            }
          }}
          disabled={bots.length === 0}
        >
          <SelectTrigger className="h-8 text-xs" aria-label={t('imbot.botSelectLabel')}>
            <SelectValue placeholder={t('imbot.botSelectPlaceholder')} />
          </SelectTrigger>
          <SelectContent>
            {bots.map((bot) => (
              <SelectItem key={bot.id} value={String(bot.id)}>
                {bot.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Select
          value={projectId}
          onValueChange={setProjectId}
          disabled={projects.length === 0}
        >
          <SelectTrigger className="h-8 text-xs" aria-label={t('imbot.projectSelectLabel')}>
            <SelectValue placeholder={t('imbot.projectSelectPlaceholder')} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={NO_PROJECT}>{t('imbot.boundNoProject')}</SelectItem>
            {projects.map((project) => (
              <SelectItem key={project.id} value={String(project.id)}>
                {project.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Select
          value={purpose}
          onValueChange={(value) => setPurpose(value as BotChatBindingPurpose)}
        >
          <SelectTrigger className="h-8 text-xs" aria-label={t('imbot.purposeLabel')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {PURPOSES.map((item) => (
              <SelectItem key={item} value={item}>
                {t(`imbot.purpose.${item}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Select
          value={triggerMode}
          onValueChange={(value) => setTriggerMode(value as BotChatBindingTriggerMode)}
        >
          <SelectTrigger className="h-8 text-xs" aria-label={t('imbot.triggerModeLabel')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {TRIGGER_MODES.map((item) => (
              <SelectItem key={item} value={item}>
                {t(`imbot.triggerMode.${item}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Select
          value={replyPolicy}
          onValueChange={(value) => setReplyPolicy(value as BotChatBindingReplyPolicy)}
        >
          <SelectTrigger className="h-8 text-xs" aria-label={t('imbot.replyPolicyLabel')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {REPLY_POLICIES.map((item) => (
              <SelectItem key={item} value={item}>
                {t(`imbot.replyPolicy.${item}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      {triggerMode === 'always' && (
        <p className="text-xs text-warning" role="note">
          {t('imbot.multiBotTriggerHint')}
        </p>
      )}

      <ImAllowlistEditor value={allowlist} onChange={setAllowlist} disabled={approve.isPending} />
      {error && (
        <p role="alert" className="text-xs text-destructive-text">
          {error}
        </p>
      )}

      <div className="flex items-center justify-end gap-1.5">
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={reject.isPending}
          onClick={() => reject.mutate()}
        >
          {t('imbot.reject')}
        </Button>
        <Button
          type="button"
          size="sm"
          disabled={disabled || !botId || approve.isPending}
          onClick={() => approve.mutate()}
        >
          {t('imbot.approve')}
        </Button>
      </div>
    </div>
  );
}
