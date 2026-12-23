import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Pencil, Plus, ShieldAlert, Trash2 } from 'lucide-react';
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
import { botConnectorApi } from '@/lib/bot-api';
import type { BotConnector, BotConnectorKind } from '@/types/bot';
import { ConnectionErrorAlert, ConnectionStatusBadge } from './bot-connection-shared';
import {
  botConnectionErrorMessage,
  displayCredentialReference,
  isCredentialReference,
  parseListInput,
  type ConnectionTranslate,
} from './bot-connection-utils';

const KINDS: BotConnectorKind[] = ['integration', 'mcp', 'credential_proxy'];
const APPROVAL_MODES = ['sensitive', 'always'];

interface ConnectorFormState {
  kind: BotConnectorKind;
  key: string;
  targetRef: string;
  credentialRef: string;
  operations: string;
  approvalMode: string;
}

const EMPTY_FORM: ConnectorFormState = {
  kind: 'integration',
  key: '',
  targetRef: '',
  credentialRef: '',
  operations: '',
  approvalMode: 'sensitive',
};

function validateConnectorForm(
  t: ConnectionTranslate,
  form: ConnectorFormState,
): { ok: true; value: { target_ref: string; credential_ref: string; allowed_operations: string[] } } | { ok: false; message: string } {
  const targetRef = form.targetRef.trim();
  if (!targetRef) return { ok: false, message: t('connection.error.targetRequired') };
  const operations = parseListInput(form.operations);
  if (operations.length === 0) return { ok: false, message: t('connection.operationsRequired') };
  const credentialRef = form.credentialRef.trim();
  if (credentialRef && !isCredentialReference(credentialRef)) {
    return { ok: false, message: t('connection.error.credentialRefFormat') };
  }
  if (form.kind === 'credential_proxy' && !credentialRef) {
    return { ok: false, message: t('connection.credentialRefRequired') };
  }
  return { ok: true, value: { target_ref: targetRef, credential_ref: credentialRef, allowed_operations: operations } };
}

function CredentialReference({ value }: { value: string }) {
  const { t } = useTranslation('bots');
  if (!value.trim()) {
    return <span className="text-muted-foreground">{t('connection.noCredentialRef')}</span>;
  }
  const shown = displayCredentialReference(value);
  if (shown.masked) {
    return <span className="text-muted-foreground">{t('connection.maskedSecret')}</span>;
  }
  return <span className="break-all font-mono text-muted-foreground">{shown.text}</span>;
}

export function BotConnectorGrantsSection({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const translate = t as unknown as ConnectionTranslate;
  const qc = useQueryClient();
  const queryKey = ['bot-connectors', String(botId)];

  const connectorsQ = useQuery({
    queryKey,
    queryFn: () => botConnectorApi.list(botId),
  });

  const [form, setForm] = useState<ConnectorFormState>(EMPTY_FORM);
  const [formError, setFormError] = useState<string | null>(null);
  const [sectionError, setSectionError] = useState<string | null>(null);

  const [editingId, setEditingId] = useState<number | null>(null);
  const [editForm, setEditForm] = useState<ConnectorFormState>(EMPTY_FORM);
  const [editError, setEditError] = useState<string | null>(null);

  const fail = (err: unknown, setter: (message: string) => void) => {
    const message = botConnectionErrorMessage(translate, err);
    setter(message);
    toast.error(message);
  };

  const createConnector = useMutation({
    mutationFn: (input: Parameters<typeof botConnectorApi.create>[1]) =>
      botConnectorApi.create(botId, input),
    onSuccess: async () => {
      toast.success(t('connection.connectorCreated'));
      setForm(EMPTY_FORM);
      setFormError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setFormError),
  });

  const updateConnector = useMutation({
    mutationFn: ({ id, input }: { id: number; input: Partial<BotConnector> }) =>
      botConnectorApi.update(botId, id, input),
    onSuccess: async () => {
      toast.success(t('connection.connectorUpdated'));
      setEditingId(null);
      setEditError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setEditError),
  });

  const toggleConnector = useMutation({
    mutationFn: (connector: BotConnector) =>
      connector.enabled
        ? botConnectorApi.disable(botId, connector.id)
        : botConnectorApi.enable(botId, connector.id),
    onSuccess: async () => {
      setSectionError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setSectionError),
  });

  const deleteConnector = useMutation({
    mutationFn: (id: number) => botConnectorApi.remove(botId, id),
    onSuccess: async () => {
      toast.success(t('connection.connectorDeleted'));
      setSectionError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err, setSectionError),
  });

  const startEdit = (connector: BotConnector) => {
    setEditingId(connector.id);
    setEditForm({
      kind: connector.kind,
      key: connector.key,
      targetRef: connector.target_ref,
      credentialRef: connector.credential_ref,
      operations: connector.allowed_operations.join(', '),
      approvalMode: connector.approval_mode || 'sensitive',
    });
    setEditError(null);
  };

  const submitCreate = () => {
    const validated = validateConnectorForm(translate, form);
    if (!validated.ok) {
      setFormError(validated.message);
      return;
    }
    setFormError(null);
    createConnector.mutate({
      kind: form.kind,
      key: form.key.trim() || undefined,
      target_ref: validated.value.target_ref,
      credential_ref: validated.value.credential_ref || undefined,
      allowed_operations: validated.value.allowed_operations,
      approval_mode: form.approvalMode,
    });
  };

  const submitEdit = (connector: BotConnector) => {
    const validated = validateConnectorForm(translate, editForm);
    if (!validated.ok) {
      setEditError(validated.message);
      return;
    }
    setEditError(null);
    updateConnector.mutate({
      id: connector.id,
      input: {
        target_ref: validated.value.target_ref,
        credential_ref: validated.value.credential_ref,
        allowed_operations: validated.value.allowed_operations,
        approval_mode: editForm.approvalMode,
      },
    });
  };

  const connectors = connectorsQ.data ?? [];

  return (
    <section className="flex flex-col gap-2 border-t pt-4" data-testid="bot-connector-grants">
      <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
        <ShieldAlert className="h-3.5 w-3.5" aria-hidden="true" />
        {t('connection.connectorTitle')}
      </h4>
      <p className="text-xs text-muted-foreground">{t('connection.connectorDescription')}</p>
      <p className="text-xs text-muted-foreground">{t('connection.secretNeverStored')}</p>
      {connectorsQ.isError && (
        <ConnectionErrorAlert message={botConnectionErrorMessage(translate, connectorsQ.error)} />
      )}
      {sectionError && <ConnectionErrorAlert message={sectionError} />}
      {connectors.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('connection.noConnectors')}</p>
      ) : (
        connectors.map((c) => (
          <div
            key={c.id}
            className="flex flex-col gap-1 rounded-md border p-2 text-xs"
            data-testid={`connector-${c.id}`}
          >
            <div className="flex items-center gap-2">
              <span className="truncate font-medium text-foreground">{c.name || c.key}</span>
              <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                {t(`connection.kind.${c.kind}`)}
              </span>
              <ConnectionStatusBadge enabled={c.enabled} />
              <span className="min-w-0 flex-1" />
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
                aria-label={t('connection.edit')}
                onClick={() => startEdit(c)}
              >
                <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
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
            {editingId === c.id ? (
              <div className="flex flex-col gap-1.5">
                <Input
                  className="h-8 text-xs"
                  placeholder={t('connection.targetRef')}
                  value={editForm.targetRef}
                  onChange={(e) => setEditForm((prev) => ({ ...prev, targetRef: e.target.value }))}
                  aria-label={t('connection.targetRef')}
                />
                <Input
                  className="h-8 text-xs"
                  placeholder={t('connection.credentialRefPlaceholder')}
                  value={editForm.credentialRef}
                  onChange={(e) =>
                    setEditForm((prev) => ({ ...prev, credentialRef: e.target.value }))
                  }
                  aria-label={t('connection.credentialRef')}
                />
                <Input
                  className="h-8 text-xs"
                  placeholder={t('connection.operationsPlaceholder')}
                  value={editForm.operations}
                  onChange={(e) => setEditForm((prev) => ({ ...prev, operations: e.target.value }))}
                  aria-label={t('connection.operations')}
                />
                <Select
                  value={editForm.approvalMode}
                  onValueChange={(v) => setEditForm((prev) => ({ ...prev, approvalMode: v }))}
                >
                  <SelectTrigger
                    className="h-8 w-36 text-xs"
                    aria-label={t('connection.approvalMode')}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {APPROVAL_MODES.map((mode) => (
                      <SelectItem key={mode} value={mode}>
                        {t(`connection.approval.${mode}`)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {editError && <ConnectionErrorAlert message={editError} />}
                <div className="flex gap-1.5">
                  <Button
                    type="button"
                    size="sm"
                    className="h-7 text-xs"
                    disabled={updateConnector.isPending}
                    onClick={() => submitEdit(c)}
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
              <>
                <div className="break-all text-muted-foreground">
                  <span className="font-mono text-foreground">{c.target_ref}</span>
                </div>
                <div className="text-muted-foreground">
                  {t('connection.operations')}:{' '}
                  {c.allowed_operations.length > 0
                    ? c.allowed_operations.join(', ')
                    : t('connection.noOperations')}
                </div>
                <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-muted-foreground">
                  <span>
                    {t('connection.approvalMode')}:{' '}
                    {t(`connection.approval.${c.approval_mode}`, {
                      defaultValue: c.approval_mode,
                    })}
                  </span>
                  <span className="min-w-0">
                    {t('connection.credentialRef')}: <CredentialReference value={c.credential_ref} />
                  </span>
                </div>
              </>
            )}
          </div>
        ))
      )}

      <div className="flex flex-col gap-1.5 rounded-md border border-dashed p-2">
        <div className="flex flex-wrap gap-1.5">
          <Select
            value={form.kind}
            onValueChange={(v) => setForm((prev) => ({ ...prev, kind: v as BotConnectorKind }))}
          >
            <SelectTrigger className="h-8 w-32 text-xs" aria-label={t('connection.kindLabel')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {KINDS.map((kind) => (
                <SelectItem key={kind} value={kind}>
                  {t(`connection.kind.${kind}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Input
            className="h-8 w-24 text-xs"
            placeholder={t('connection.key')}
            value={form.key}
            onChange={(e) => setForm((prev) => ({ ...prev, key: e.target.value }))}
            aria-label={t('connection.key')}
          />
          <Input
            className="h-8 flex-1 text-xs"
            placeholder={t('connection.targetRef')}
            value={form.targetRef}
            onChange={(e) => setForm((prev) => ({ ...prev, targetRef: e.target.value }))}
            aria-label={t('connection.targetRef')}
          />
        </div>
        <Input
          className="h-8 text-xs"
          placeholder={t('connection.operationsPlaceholder')}
          value={form.operations}
          onChange={(e) => setForm((prev) => ({ ...prev, operations: e.target.value }))}
          aria-label={t('connection.operations')}
        />
        <Input
          className="h-8 text-xs"
          placeholder={t('connection.credentialRefPlaceholder')}
          value={form.credentialRef}
          onChange={(e) => setForm((prev) => ({ ...prev, credentialRef: e.target.value }))}
          aria-label={t('connection.credentialRef')}
        />
        <p className="text-[11px] text-muted-foreground">{t('connection.credentialRefHint')}</p>
        <div className="flex flex-wrap items-center gap-1.5">
          <Select
            value={form.approvalMode}
            onValueChange={(v) => setForm((prev) => ({ ...prev, approvalMode: v }))}
          >
            <SelectTrigger className="h-8 w-36 text-xs" aria-label={t('connection.approvalMode')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {APPROVAL_MODES.map((mode) => (
                <SelectItem key={mode} value={mode}>
                  {t(`connection.approval.${mode}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button
            type="button"
            size="sm"
            variant="secondary"
            className="h-8 gap-1 text-xs"
            disabled={createConnector.isPending}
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
