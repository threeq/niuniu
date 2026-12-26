import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Pencil, Plug, Plus, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { botBindingApi } from '@/lib/bot-api';
import type { BotChatBinding, BotChatBindingPurpose } from '@/types/bot';
import { ConnectionErrorAlert, ConnectionStatusBadge } from './bot-connection-shared';
import {
  botConnectionErrorMessage,
  parseListInput,
  parseOptionalPositiveId,
  type ConnectionTranslate,
} from './bot-connection-utils';

const PURPOSES: BotChatBindingPurpose[] = ['main', 'task', 'notify'];

function defaultProjectText(t: ConnectionTranslate, projectId: number | null): string {
  return projectId ? `#${projectId}` : t('connection.defaultProjectNone');
}

export function BotImBindingsSection({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const translate = t as unknown as ConnectionTranslate;
  const qc = useQueryClient();
  const queryKey = ['bot-bindings', String(botId)];

  const bindingsQ = useQuery({
    queryKey,
    queryFn: () => botBindingApi.list(botId),
  });

  const [channelId, setChannelId] = useState('');
  const [chatId, setChatId] = useState('');
  const [purpose, setPurpose] = useState<BotChatBindingPurpose>('main');
  const [defaultProjectId, setDefaultProjectId] = useState('');
  const [allowlist, setAllowlist] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const [sectionError, setSectionError] = useState<string | null>(null);

  const [editingId, setEditingId] = useState<number | null>(null);
  const [editPurpose, setEditPurpose] = useState<BotChatBindingPurpose>('main');
  const [editDefaultProject, setEditDefaultProject] = useState('');
  const [editAllowlist, setEditAllowlist] = useState('');
  const [editError, setEditError] = useState<string | null>(null);

  const fail = (err: unknown, setter: (message: string) => void) => {
    const message = botConnectionErrorMessage(translate, err);
    setter(message);
    toast.error(message);
  };

  const createBinding = useMutation({
    mutationFn: (input: Parameters<typeof botBindingApi.create>[1]) =>
      botBindingApi.create(botId, input),
    onSuccess: async () => {
      toast.success(t('connection.bindingCreated'));
      setChannelId('');
      setChatId('');
      setDefaultProjectId('');
      setAllowlist('');
      setFormError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setFormError),
  });

  const updateBinding = useMutation({
    mutationFn: ({ id, input }: { id: number; input: Partial<BotChatBinding> }) =>
      botBindingApi.update(botId, id, input),
    onSuccess: async () => {
      toast.success(t('connection.bindingUpdated'));
      setEditingId(null);
      setEditError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setEditError),
  });

  const toggleBinding = useMutation({
    mutationFn: (binding: BotChatBinding) =>
      botBindingApi.update(botId, binding.id, { enabled: !binding.enabled }),
    onSuccess: async () => {
      setSectionError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setSectionError),
  });

  const deleteBinding = useMutation({
    mutationFn: (id: number) => botBindingApi.remove(botId, id),
    onSuccess: async () => {
      toast.success(t('connection.bindingDeleted'));
      setSectionError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setSectionError),
  });

  const startEdit = (binding: BotChatBinding) => {
    setEditingId(binding.id);
    setEditPurpose(binding.purpose);
    setEditDefaultProject(binding.default_project_id ? String(binding.default_project_id) : '');
    setEditAllowlist(binding.allowlist.join(', '));
    setEditError(null);
  };

  const submitCreate = () => {
    const channel = parseOptionalPositiveId(channelId);
    if (!channel.ok || channel.value == null) {
      setFormError(t('connection.error.channelRequired'));
      return;
    }
    const project = parseOptionalPositiveId(defaultProjectId);
    if (!project.ok) {
      setFormError(t('connection.error.invalidProject'));
      return;
    }
    setFormError(null);
    createBinding.mutate({
      channel_id: channel.value,
      external_chat_id: chatId.trim(),
      purpose,
      default_project_id: project.value,
      allowlist: parseListInput(allowlist),
    });
  };

  const submitEdit = (binding: BotChatBinding) => {
    const project = parseOptionalPositiveId(editDefaultProject);
    if (!project.ok) {
      setEditError(t('connection.error.invalidProject'));
      return;
    }
    setEditError(null);
    updateBinding.mutate({
      id: binding.id,
      input: {
        purpose: editPurpose,
        default_project_id: project.value,
        allowlist: parseListInput(editAllowlist),
      },
    });
  };

  const bindings = bindingsQ.data ?? [];

  return (
    <section className="flex flex-col gap-2" data-testid="bot-im-bindings">
      <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
        <Plug className="h-3.5 w-3.5" aria-hidden="true" />
        {t('connection.imTitle')}
      </h4>
      <p className="text-xs text-muted-foreground">{t('connection.imDescription')}</p>
      {bindingsQ.isError && (
        <ConnectionErrorAlert message={botConnectionErrorMessage(translate, bindingsQ.error)} />
      )}
      {sectionError && <ConnectionErrorAlert message={sectionError} />}
      {bindings.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('connection.noBindings')}</p>
      ) : (
        bindings.map((b) => (
          <div
            key={b.id}
            className="flex flex-col gap-1.5 rounded-md border p-2 text-xs"
            data-testid={`binding-${b.id}`}
          >
            <div className="flex items-center gap-2">
              <span className="min-w-0 flex-1 truncate font-mono text-foreground">
                #{b.channel_id} · {b.external_chat_id || t('connection.wildcard')}
              </span>
              <ConnectionStatusBadge enabled={b.enabled} />
              <Switch
                checked={b.enabled}
                onCheckedChange={() => toggleBinding.mutate(b)}
                aria-label={t('connection.toggle')}
              />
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
                  <Input
                    className="h-8 w-28 text-xs"
                    placeholder={t('connection.defaultProjectPlaceholder')}
                    value={editDefaultProject}
                    onChange={(e) => setEditDefaultProject(e.target.value)}
                    aria-label={t('connection.defaultProject')}
                  />
                </div>
                <Input
                  className="h-8 text-xs"
                  placeholder={t('connection.allowlistPlaceholder')}
                  value={editAllowlist}
                  onChange={(e) => setEditAllowlist(e.target.value)}
                  aria-label={t('connection.allowlist')}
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
                  {t('connection.defaultProject')}: {defaultProjectText(translate, b.default_project_id)}
                </span>
                <span>
                  {t('connection.allowlist')}:{' '}
                  {b.allowlist.length > 0
                    ? b.allowlist.join(', ')
                    : t('connection.allowlistAnyone')}
                </span>
              </div>
            )}
          </div>
        ))
      )}

      <div className="flex flex-col gap-1.5 rounded-md border border-dashed p-2">
        <div className="flex flex-wrap gap-1.5">
          <Input
            className="h-8 w-20 text-xs"
            placeholder={t('connection.channelId')}
            value={channelId}
            onChange={(e) => setChannelId(e.target.value)}
            aria-label={t('connection.channelId')}
          />
          <Input
            className="h-8 flex-1 text-xs"
            placeholder={t('connection.chatId')}
            value={chatId}
            onChange={(e) => setChatId(e.target.value)}
            aria-label={t('connection.chatId')}
          />
          <Select value={purpose} onValueChange={(v) => setPurpose(v as BotChatBindingPurpose)}>
            <SelectTrigger className="h-8 w-24 text-xs" aria-label={t('connection.purposeLabel')}>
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
        </div>
        <div className="flex flex-wrap gap-1.5">
          <Input
            className="h-8 w-28 text-xs"
            placeholder={t('connection.defaultProjectPlaceholder')}
            value={defaultProjectId}
            onChange={(e) => setDefaultProjectId(e.target.value)}
            aria-label={t('connection.defaultProject')}
          />
          <Input
            className="h-8 flex-1 text-xs"
            placeholder={t('connection.allowlistPlaceholder')}
            value={allowlist}
            onChange={(e) => setAllowlist(e.target.value)}
            aria-label={t('connection.allowlist')}
          />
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
        {formError && <ConnectionErrorAlert message={formError} />}
      </div>
    </section>
  );
}
