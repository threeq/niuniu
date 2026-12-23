import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { CheckCircle2, Plug, Plus, ShieldAlert, Trash2, Wrench, XCircle } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';
import { Switch } from '@/components/ui/switch';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { botBindingApi, botConnectorApi, botSkillApi } from '@/lib/bot-api';
import type {
  BotAsset,
  BotChatBinding,
  BotConnector,
  BotConnectorKind,
  BotSkillTestResult,
  BotSkillValidationResult,
} from '@/types/bot';

function errorText(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err);
}

export function BotConnectionsPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const qc = useQueryClient();

  const bindingsQ = useQuery({
    queryKey: ['bot-bindings', String(botId)],
    queryFn: () => botBindingApi.list(botId),
  });
  const connectorsQ = useQuery({
    queryKey: ['bot-connectors', String(botId)],
    queryFn: () => botConnectorApi.list(botId),
  });
  const skillsQ = useQuery({
    queryKey: ['bot-skills', String(botId)],
    queryFn: () => botSkillApi.list(botId),
  });

  const refresh = (key: string) => qc.invalidateQueries({ queryKey: [key, String(botId)] });

  // --- IM bindings form state ---
  const [channelId, setChannelId] = useState('');
  const [chatId, setChatId] = useState('');
  const [purpose, setPurpose] = useState('main');
  const createBinding = useMutation({
    mutationFn: () =>
      botBindingApi.create(botId, {
        channel_id: Number(channelId),
        external_chat_id: chatId,
        purpose,
      }),
    onSuccess: async () => {
      toast.success(t('connection.bindingCreated'));
      setChannelId('');
      setChatId('');
      await refresh('bot-bindings');
    },
    onError: (err) => toast.error(`${t('connection.saveFailed')}: ${errorText(err)}`),
  });
  const toggleBinding = useMutation({
    mutationFn: (b: BotChatBinding) => botBindingApi.update(botId, b.id, { enabled: !b.enabled }),
    onSuccess: () => refresh('bot-bindings'),
    onError: (err) => toast.error(errorText(err)),
  });
  const deleteBinding = useMutation({
    mutationFn: (id: number) => botBindingApi.remove(botId, id),
    onSuccess: () => refresh('bot-bindings'),
    onError: (err) => toast.error(errorText(err)),
  });

  // --- Connectors form state ---
  const [connKind, setConnKind] = useState<BotConnectorKind>('integration');
  const [connKey, setConnKey] = useState('');
  const [connTarget, setConnTarget] = useState('');
  const [connCredRef, setConnCredRef] = useState('');
  const [connOps, setConnOps] = useState('');
  const [connApproval, setConnApproval] = useState('sensitive');
  const createConnector = useMutation({
    mutationFn: () =>
      botConnectorApi.create(botId, {
        kind: connKind,
        key: connKey || undefined,
        target_ref: connTarget,
        credential_ref: connCredRef || undefined,
        allowed_operations: connOps
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
        approval_mode: connApproval,
      }),
    onSuccess: async () => {
      toast.success(t('connection.connectorCreated'));
      setConnKey('');
      setConnTarget('');
      setConnCredRef('');
      setConnOps('');
      await refresh('bot-connectors');
    },
    onError: (err) => toast.error(`${t('connection.saveFailed')}: ${errorText(err)}`),
  });
  const toggleConnector = useMutation({
    mutationFn: (c: BotConnector) =>
      c.enabled ? botConnectorApi.disable(botId, c.id) : botConnectorApi.enable(botId, c.id),
    onSuccess: () => refresh('bot-connectors'),
    onError: (err) => toast.error(errorText(err)),
  });
  const deleteConnector = useMutation({
    mutationFn: (id: number) => botConnectorApi.remove(botId, id),
    onSuccess: () => refresh('bot-connectors'),
    onError: (err) => toast.error(errorText(err)),
  });

  // --- Skills form state ---
  const [skillKey, setSkillKey] = useState('');
  const [skillScope, setSkillScope] = useState('bot');
  const [skillProjectId, setSkillProjectId] = useState('');
  const [skillContent, setSkillContent] = useState('');
  const [validationBySkill, setValidationBySkill] = useState<Record<number, BotSkillValidationResult>>({});
  const [testBySkill, setTestBySkill] = useState<Record<number, BotSkillTestResult>>({});
  const createSkill = useMutation({
    mutationFn: () =>
      botSkillApi.create(botId, {
        key: skillKey || undefined,
        content: skillContent,
        scope: skillScope,
        project_id: skillScope === 'project' && skillProjectId ? Number(skillProjectId) : undefined,
      }),
    onSuccess: async () => {
      toast.success(t('connection.skillCreated'));
      setSkillKey('');
      setSkillContent('');
      await refresh('bot-skills');
    },
    onError: (err) => toast.error(`${t('connection.saveFailed')}: ${errorText(err)}`),
  });
  const toggleSkill = useMutation({
    mutationFn: (s: BotAsset) =>
      s.status === 'active' ? botSkillApi.disable(botId, s.id) : botSkillApi.enable(botId, s.id),
    onSuccess: () => refresh('bot-skills'),
    onError: (err) => toast.error(errorText(err)),
  });
  const validateSkill = useMutation({
    mutationFn: (s: BotAsset) => botSkillApi.validate(botId, s.id),
    onSuccess: (res, s) => setValidationBySkill((prev) => ({ ...prev, [s.id]: res })),
    onError: (err) => toast.error(errorText(err)),
  });
  const testSkill = useMutation({
    mutationFn: (s: BotAsset) => botSkillApi.test(botId, s.id, {}),
    onSuccess: (res, s) => setTestBySkill((prev) => ({ ...prev, [s.id]: res })),
    onError: (err) => toast.error(errorText(err)),
  });

  const bindings = bindingsQ.data ?? [];
  const connectors = connectorsQ.data ?? [];
  const skills = skillsQ.data ?? [];

  return (
    <div className="flex flex-col gap-6" data-testid="bot-connections-panel">
      {/* IM bindings */}
      <section className="flex flex-col gap-2">
        <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
          <Plug className="h-3.5 w-3.5" aria-hidden="true" />
          {t('connection.imTitle')}
        </h4>
        <p className="text-xs text-muted-foreground">{t('connection.imDescription')}</p>
        {bindings.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('connection.noBindings')}</p>
        ) : (
          bindings.map((b) => (
            <div key={b.id} className="flex items-center gap-2 rounded-md border p-2 text-xs">
              <div className="min-w-0 flex-1">
                <div className="truncate text-foreground">
                  #{b.channel_id} · {b.external_chat_id || t('connection.wildcard')}
                </div>
                <div className="text-muted-foreground">
                  {t(`connection.purpose.${b.purpose}`)}
                </div>
              </div>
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
                aria-label={t('connection.delete')}
                onClick={() => deleteBinding.mutate(b.id)}
              >
                <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            </div>
          ))
        )}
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
          <Select value={purpose} onValueChange={setPurpose}>
            <SelectTrigger className="h-8 w-24 text-xs" aria-label={t('connection.purposeLabel')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="main">{t('connection.purpose.main')}</SelectItem>
              <SelectItem value="task">{t('connection.purpose.task')}</SelectItem>
              <SelectItem value="notify">{t('connection.purpose.notify')}</SelectItem>
            </SelectContent>
          </Select>
          <Button
            type="button"
            size="sm"
            className="h-8 gap-1 text-xs"
            disabled={!channelId || createBinding.isPending}
            onClick={() => createBinding.mutate()}
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            {t('connection.add')}
          </Button>
        </div>
      </section>

      {/* Connectors */}
      <section className="flex flex-col gap-2 border-t pt-4">
        <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
          <ShieldAlert className="h-3.5 w-3.5" aria-hidden="true" />
          {t('connection.connectorTitle')}
        </h4>
        <p className="text-xs text-muted-foreground">{t('connection.connectorDescription')}</p>
        {connectors.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('connection.noConnectors')}</p>
        ) : (
          connectors.map((c) => (
            <div key={c.id} className="flex flex-col gap-1 rounded-md border p-2 text-xs">
              <div className="flex items-center gap-2">
                <span className="font-medium text-foreground">{c.name || c.key}</span>
                <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                  {t(`connection.kind.${c.kind}`)}
                </span>
                <span className="min-w-0 flex-1 truncate text-muted-foreground">{c.target_ref}</span>
                <Switch
                  checked={c.enabled}
                  onCheckedChange={() => toggleConnector.mutate(c)}
                  aria-label={t('connection.toggle')}
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7"
                  aria-label={t('connection.delete')}
                  onClick={() => deleteConnector.mutate(c.id)}
                >
                  <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                </Button>
              </div>
              <div className="text-muted-foreground">
                {t('connection.operations')}: {c.allowed_operations.join(', ') || '—'}
              </div>
              {c.credential_ref && (
                <div className="truncate text-muted-foreground">
                  {t('connection.credentialRef')}: {c.credential_ref}
                </div>
              )}
            </div>
          ))
        )}
        <div className="flex flex-wrap gap-1.5">
          <Select value={connKind} onValueChange={(v) => setConnKind(v as BotConnectorKind)}>
            <SelectTrigger className="h-8 w-32 text-xs" aria-label={t('connection.kindLabel')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="integration">{t('connection.kind.integration')}</SelectItem>
              <SelectItem value="mcp">{t('connection.kind.mcp')}</SelectItem>
              <SelectItem value="credential_proxy">
                {t('connection.kind.credential_proxy')}
              </SelectItem>
            </SelectContent>
          </Select>
          <Input
            className="h-8 w-24 text-xs"
            placeholder={t('connection.key')}
            value={connKey}
            onChange={(e) => setConnKey(e.target.value)}
            aria-label={t('connection.key')}
          />
          <Input
            className="h-8 flex-1 text-xs"
            placeholder={t('connection.targetRef')}
            value={connTarget}
            onChange={(e) => setConnTarget(e.target.value)}
            aria-label={t('connection.targetRef')}
          />
          <Input
            className="h-8 w-full text-xs"
            placeholder={t('connection.operationsPlaceholder')}
            value={connOps}
            onChange={(e) => setConnOps(e.target.value)}
            aria-label={t('connection.operations')}
          />
          <Input
            className="h-8 flex-1 text-xs"
            placeholder={t('connection.credentialRefPlaceholder')}
            value={connCredRef}
            onChange={(e) => setConnCredRef(e.target.value)}
            aria-label={t('connection.credentialRef')}
          />
          <Select value={connApproval} onValueChange={setConnApproval}>
            <SelectTrigger className="h-8 w-32 text-xs" aria-label={t('connection.approvalMode')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="sensitive">{t('connection.approval.sensitive')}</SelectItem>
              <SelectItem value="always">{t('connection.approval.always')}</SelectItem>
            </SelectContent>
          </Select>
          <Button
            type="button"
            size="sm"
            className="h-8 gap-1 text-xs"
            disabled={!connTarget || !connOps || createConnector.isPending}
            onClick={() => createConnector.mutate()}
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            {t('connection.add')}
          </Button>
        </div>
      </section>

      {/* Skills */}
      <section className="flex flex-col gap-2 border-t pt-4">
        <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
          <Wrench className="h-3.5 w-3.5" aria-hidden="true" />
          {t('connection.skillTitle')}
        </h4>
        <p className="text-xs text-muted-foreground">{t('connection.skillDescription')}</p>
        {skills.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('connection.noSkills')}</p>
        ) : (
          skills.map((s) => {
            const validation = validationBySkill[s.id];
            const test = testBySkill[s.id];
            return (
              <div key={s.id} className="flex flex-col gap-1 rounded-md border p-2 text-xs">
                <div className="flex items-center gap-2">
                  <span className="font-medium text-foreground">{s.name || s.key}</span>
                  <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                    {t(`connection.scope.${s.scope}`)}
                  </span>
                  <span className="text-muted-foreground">v{s.current_version}</span>
                  <span className="min-w-0 flex-1" />
                  <Switch
                    checked={s.status === 'active'}
                    onCheckedChange={() => toggleSkill.mutate(s)}
                    aria-label={t('connection.toggle')}
                  />
                </div>
                <div className="flex flex-wrap gap-1.5">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-7 text-xs"
                    onClick={() => validateSkill.mutate(s)}
                  >
                    {t('connection.validate')}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-7 text-xs"
                    onClick={() => testSkill.mutate(s)}
                  >
                    {t('connection.test')}
                  </Button>
                </div>
                {validation && (
                  <div className="flex items-center gap-1 text-[11px]">
                    {validation.valid ? (
                      <CheckCircle2 className="h-3.5 w-3.5 text-success" aria-hidden="true" />
                    ) : (
                      <XCircle className="h-3.5 w-3.5 text-destructive-text" aria-hidden="true" />
                    )}
                    <span className="text-muted-foreground">
                      {validation.valid
                        ? t('connection.valid')
                        : validation.errors.join('; ')}
                    </span>
                  </div>
                )}
                {test && (
                  <div className="flex items-center gap-1 text-[11px]">
                    {test.passed ? (
                      <CheckCircle2 className="h-3.5 w-3.5 text-success" aria-hidden="true" />
                    ) : (
                      <XCircle className="h-3.5 w-3.5 text-destructive-text" aria-hidden="true" />
                    )}
                    <span className="text-muted-foreground">
                      {test.passed ? t('connection.testPassed') : t('connection.testFailed')}
                      {test.rendered ? `: ${test.rendered}` : ''}
                    </span>
                  </div>
                )}
              </div>
            );
          })
        )}
        <div className="flex flex-col gap-1.5">
          <div className="flex flex-wrap gap-1.5">
            <Input
              className="h-8 w-24 text-xs"
              placeholder={t('connection.skillKey')}
              value={skillKey}
              onChange={(e) => setSkillKey(e.target.value)}
              aria-label={t('connection.skillKey')}
            />
            <Select value={skillScope} onValueChange={setSkillScope}>
              <SelectTrigger className="h-8 w-28 text-xs" aria-label={t('connection.scopeLabel')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="bot">{t('connection.scope.bot')}</SelectItem>
                <SelectItem value="project">{t('connection.scope.project')}</SelectItem>
              </SelectContent>
            </Select>
            {skillScope === 'project' && (
              <Input
                className="h-8 w-28 text-xs"
                placeholder={t('connection.projectId')}
                value={skillProjectId}
                onChange={(e) => setSkillProjectId(e.target.value)}
                aria-label={t('connection.projectId')}
              />
            )}
          </div>
          <Textarea
            rows={3}
            className="text-xs"
            placeholder={t('connection.skillContent')}
            value={skillContent}
            onChange={(e) => setSkillContent(e.target.value)}
            aria-label={t('connection.skillContent')}
          />
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-8 w-fit gap-1 text-xs"
            disabled={!skillContent || createSkill.isPending}
            onClick={() => createSkill.mutate()}
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            {t('connection.createSkill')}
          </Button>
        </div>
      </section>
    </div>
  );
}
