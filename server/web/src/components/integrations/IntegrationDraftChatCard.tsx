// IntegrationDraftChatCard renders an integration draft INLINE in the chat, so
// the whole provider-line setup can be completed from the conversation: the
// agent drafts (draft_integration), the user reviews the system-rendered
// impact card here, confirms it, and publishes it — publishing stays the
// user's act (the agent can never publish), but no settings-page trip is
// needed. A publish made from a chat passes the workspace id, so the server
// binds the provider to the workspace's project and the agent can call it on
// the next turn.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ShieldAlert } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Label } from '@/components/ui/label';
import { IntegrationConfirmCard } from './IntegrationConfirmCard';
import {
  integrationDraftApi,
  type DraftOwnerScope,
} from '@/lib/integration-draft-api';
import type { DraftPublishResult, IntegrationDraftView } from '@/types/integration-draft';
import type { ConfirmDecisionBody } from '@/types/integration-confirm';

interface Props {
  draft: IntegrationDraftView;
  /** Workspace the conversation belongs to; its project receives the binding
   *  created after a successful provider publish. */
  workspaceId?: string;
}

function ownerOf(view: IntegrationDraftView): DraftOwnerScope | undefined {
  if (!view.owner_type || !view.owner_id) return undefined;
  return { owner_type: view.owner_type, owner_id: view.owner_id };
}

export function IntegrationDraftChatCard({ draft, workspaceId }: Props) {
  const { t } = useTranslation('integrationConfirm');
  // Local copy so confirm/publish transitions re-render without waiting for a
  // history reload; the API responses are authoritative.
  const [view, setView] = useState<IntegrationDraftView>(draft);
  const [wideningAcknowledged, setWideningAcknowledged] = useState(false);
  const [pending, setPending] = useState(false);
  const [feedback, setFeedback] = useState<{ tone: 'ok' | 'error'; text: string } | null>(null);
  const [binding, setBinding] = useState<DraftPublishResult['binding']>(undefined);

  const owner = ownerOf(view);

  const refresh = async () => {
    try {
      setView(await integrationDraftApi.get(view.id, owner));
    } catch {
      /* keep the local copy */
    }
  };

  const decide = async (body: ConfirmDecisionBody) => {
    setPending(true);
    setFeedback(null);
    try {
      const next = await integrationDraftApi.confirm(
        view.id,
        {
          decision: body.decision,
          acknowledged: body.acknowledged,
          second_confirmation: wideningAcknowledged,
        },
        owner,
      );
      setView(next);
      if (next.requires_second_confirmation) {
        setFeedback({ tone: 'error', text: t('draft.second.stillRequired') });
      }
    } catch (e: unknown) {
      setFeedback({ tone: 'error', text: e instanceof Error ? e.message : String(e) });
    } finally {
      setPending(false);
    }
  };

  const publish = async () => {
    setPending(true);
    setFeedback(null);
    try {
      const res = await integrationDraftApi.publish(view.id, {
        owner,
        workspace_id: workspaceId ? Number(workspaceId) : undefined,
      });
      setBinding(res.binding);
      setFeedback(
        res.published
          ? { tone: 'ok', text: t('draft.publishDone') }
          : { tone: 'error', text: res.verify?.detail || res.detail || t('draft.publishRolledBack') },
      );
      await refresh();
    } catch (e: unknown) {
      setFeedback({ tone: 'error', text: e instanceof Error ? e.message : String(e) });
    } finally {
      setPending(false);
    }
  };

  const canDecide = view.status === 'draft' || view.status === 'lint_failed';
  const needsSecond = Boolean(view.requires_second_confirmation);

  return (
    <div
      className="my-2 space-y-2 rounded-md border border-brand/30 bg-brand/[0.03] p-2 text-xs"
      data-testid="integration-draft-chat-card"
    >
      <div className="flex items-center gap-2">
        <ShieldAlert className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
        <span className="font-medium">{t('chat.title')}</span>
        <Badge variant="secondary">{t(`draft.status.${view.status}`)}</Badge>
        <span className="ml-auto truncate text-warm-text-muted">
          {view.kind === 'provider' ? 'provider' : 'data_source'}: {view.target_name}
        </span>
      </div>

      {canDecide && view.issues.length > 0 && (
        <ul className="space-y-1">
          {view.issues.map((iss) => (
            <li
              key={`${iss.severity}-${iss.path}-${iss.message}`}
              className={iss.severity === 'error' ? 'text-destructive' : 'text-warning'}
            >
              <code>{iss.path}</code> — {iss.message}
            </li>
          ))}
        </ul>
      )}

      {canDecide && needsSecond && (
        <div className="space-y-1.5 rounded-md border border-warning/40 p-2">
          <p className="font-medium text-warning">{t('draft.second.title')}</p>
          <p className="text-warm-text-muted">{t('draft.second.notice')}</p>
          <div className="flex items-center gap-2">
            <Checkbox
              id={`draft-chat-second-${view.id}`}
              checked={wideningAcknowledged}
              disabled={pending}
              onCheckedChange={(state) => setWideningAcknowledged(state === true)}
            />
            <Label htmlFor={`draft-chat-second-${view.id}`} className="text-xs font-normal">
              {t('draft.second.checkbox')}
            </Label>
          </div>
        </div>
      )}

      {canDecide &&
        (view.card ? (
          <IntegrationConfirmCard
            model={view.card}
            pending={pending || (needsSecond && !wideningAcknowledged)}
            confirmLabelKey="draft.confirmImpact"
            onDecide={decide}
          />
        ) : (
          <p className="text-warm-text-muted">{t('draft.noCard')}</p>
        ))}

      {view.status === 'confirmed' && (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={pending} onClick={publish}>
            {t('draft.publish')}
          </Button>
          <span className="text-warm-text-muted">{t('draft.publishHint')}</span>
        </div>
      )}

      {view.status === 'rejected' && <p className="text-warm-text-muted">{t('chat.rejected')}</p>}

      {binding?.project_id != null && (
        <p className="text-success">
          {t('chat.bindSuccess', { key: binding.source_key ?? '' })}
        </p>
      )}
      {binding?.error && (
        <p className="text-warning">{t('chat.bindError', { error: binding.error })}</p>
      )}
      {feedback && (
        <p className={feedback.tone === 'ok' ? 'text-success' : 'text-destructive'}>
          {feedback.text}
        </p>
      )}
    </div>
  );
}
