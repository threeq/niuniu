import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Check, Pencil, Plug, PlugZap, Trash2, Wifi, X } from 'lucide-react';
import { toast } from 'sonner';
import { confirm } from '@/lib/confirm';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { imbotOwnerApi } from '@/lib/imbot-api';
import type { ImBotChannel, ImBotConnectionMode } from '@/types/imbot';

interface Props {
  bot: ImBotChannel;
}

const TYPE_KEY: Record<string, string> = {
  lark: 'imbot.typeLark',
  dingtalk: 'imbot.typeDingtalk',
  telegram: 'imbot.typeTelegram',
  wework: 'imbot.typeWework',
  wechat: 'imbot.typeWechat',
};

// One Owner-level channel connection: name / platform / connection mode /
// online status + edit, enable/disable, connectivity test and delete. The same
// platform can hold many connections, so the name is editable to keep them
// apart. Chat bindings live under each Bot's Connections / IM page.
export function BotRow({ bot }: Props) {
  const { t } = useTranslation('settings');
  const qc = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(bot.name);
  const [draftMode, setDraftMode] = useState<ImBotConnectionMode>(bot.connection_mode);

  const invalidate = () =>
    qc.invalidateQueries({ queryKey: ['imbot-owner-channels'] });

  const test = useMutation({
    mutationFn: () => imbotOwnerApi.testChannel(bot.id),
    onSuccess: () => toast.success(t('imbot.testOk')),
    onError: (e) =>
      toast.error(t('imbot.testFailed', { message: e instanceof Error ? e.message : String(e) })),
  });

  const update = useMutation({
    mutationFn: (input: Parameters<typeof imbotOwnerApi.updateChannel>[1]) =>
      imbotOwnerApi.updateChannel(bot.id, input),
    onSuccess: () => {
      invalidate();
      setEditing(false);
      toast.success(t('imbot.renameOk'));
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : String(e)),
  });

  const toggle = useMutation({
    mutationFn: (nextActive: boolean) =>
      imbotOwnerApi.updateChannel(bot.id, { status: nextActive ? 'active' : 'disabled' }),
    onSuccess: () => {
      invalidate();
      toast.success(t('imbot.toggleOk'));
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : String(e)),
  });

  const remove = useMutation({
    mutationFn: () => imbotOwnerApi.deleteChannel(bot.id),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['imbot-owner-channels'] });
      qc.invalidateQueries({ queryKey: ['imbot-owner-chat-requests'] });
      toast.success(t('imbot.deleteOk'));
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : String(e)),
  });

  const startEdit = () => {
    setDraft(bot.name);
    setDraftMode(bot.connection_mode);
    setEditing(true);
  };

  const submitEdit = () => {
    const name = draft.trim();
    if (!name) return;
    if (name === bot.name && draftMode === bot.connection_mode) {
      setEditing(false);
      return;
    }
    update.mutate({ name, connection_mode: draftMode });
  };

  const active = bot.status === 'active';
  const online = bot.online ?? bot.online_status === 'online';
  const typeLabel = TYPE_KEY[bot.channel_type] ? t(TYPE_KEY[bot.channel_type]) : bot.channel_type;

  return (
    <div className="border border-warm-border rounded-md p-3 space-y-3">
      <div className="flex items-center gap-3">
        {active && online ? (
          <PlugZap className="h-4 w-4 text-success flex-shrink-0" aria-hidden="true" />
        ) : (
          <Plug className="h-4 w-4 text-warm-text-muted flex-shrink-0" aria-hidden="true" />
        )}
        <div className="flex-1 min-w-0">
          {editing ? (
            <div className="flex flex-wrap items-center gap-1.5">
              <Input
                autoFocus
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') submitEdit();
                  if (e.key === 'Escape') setEditing(false);
                }}
                className="h-7 max-w-56"
                aria-label={t('imbot.renameLabel')}
              />
              <Select
                value={draftMode}
                onValueChange={(value) => setDraftMode(value as ImBotConnectionMode)}
              >
                <SelectTrigger
                  className="h-7 w-32 text-xs"
                  aria-label={t('imbot.connectionMode')}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="stream">{t('imbot.modeStream')}</SelectItem>
                  <SelectItem value="webhook">{t('imbot.modeWebhook')}</SelectItem>
                </SelectContent>
              </Select>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-7 w-7"
                disabled={update.isPending}
                onClick={submitEdit}
                title={t('imbot.renameSave')}
              >
                <Check className="h-4 w-4" aria-hidden="true" />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-7 w-7"
                disabled={update.isPending}
                onClick={() => setEditing(false)}
                title={t('imbot.cancel')}
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </Button>
            </div>
          ) : (
            <p className="text-sm font-medium text-warm-text truncate flex items-center gap-1.5">
              <span className="truncate">{bot.name}</span>
              <span className="text-warm-text-muted font-normal">{typeLabel}</span>
            </p>
          )}
          <div className="flex flex-wrap items-center gap-2 mt-0.5">
            <Badge variant="secondary" className="gap-1">
              <Wifi className="h-3 w-3" aria-hidden="true" />
              {bot.connection_mode === 'stream' ? t('imbot.modeStream') : t('imbot.modeWebhook')}
            </Badge>
            <Badge variant={active ? 'default' : 'outline'}>
              {active ? t('imbot.statusActive') : t('imbot.statusDisabled')}
            </Badge>
            <Badge variant="secondary">
              {online ? t('imbot.online') : t('imbot.offline')}
            </Badge>
            {!bot.has_credential && (
              <Badge variant="outline">{t('imbot.noCredential')}</Badge>
            )}
          </div>
        </div>
        <div className="flex items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={test.isPending}
            onClick={() => test.mutate()}
          >
            {t('imbot.test')}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={toggle.isPending}
            onClick={() => toggle.mutate(!active)}
          >
            {active ? t('imbot.disable') : t('imbot.enable')}
          </Button>
          {!editing && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              className="h-7 w-7"
              aria-label={t('imbot.editChannel')}
              title={t('imbot.editChannel')}
              onClick={startEdit}
            >
              <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-7 w-7 text-destructive-text hover:text-destructive-text"
            aria-label={t('imbot.deleteChannel')}
            title={t('imbot.deleteChannel')}
            disabled={remove.isPending}
            onClick={async () => {
              if (await confirm(t('imbot.deleteChannelConfirm', { name: bot.name }))) {
                remove.mutate();
              }
            }}
          >
            <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        </div>
      </div>
    </div>
  );
}
