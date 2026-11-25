// ConnectionChatCard renders a `propose_connection` result inline in the chat.
// The user completes the whole setup from here with two actions: open the
// one-time credential link and paste the token, then click 允许并连接. The server
// runs credential -> org grant -> project binding -> publish/probe; this card
// only polls the resulting state and reports it.

import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  CheckCircle2,
  ExternalLink,
  KeyRound,
  Plug,
  RefreshCw,
  ShieldAlert,
} from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { connectionsApi } from '@/lib/connections-api';
import type {
  ConnectionApproveResult,
  ConnectionStartResult,
  ConnectionState,
} from '@/types/connection';

interface Props {
  card: ConnectionStartResult;
  /** Called once when the connection reaches connected (settings refreshes its list). */
  onConnected?: () => void;
}

const POLL_MS = 4000;

export function ConnectionChatCard({ card, onConnected }: Props) {
  const { t } = useTranslation('integrationConfirm');
  const [state, setState] = useState<ConnectionState | null>(null);
  const [result, setResult] = useState<ConnectionApproveResult | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const stoppedRef = useRef(false);

  const needsAdmin = Boolean(card.needs_admin);
  const blocked = Boolean(card.detail) && !card.credential_url;
  const connected = Boolean(result?.connected) || Boolean(state?.connected);
  const notifiedRef = useRef(false);

  useEffect(() => {
    if (connected && !notifiedRef.current) {
      notifiedRef.current = true;
      onConnected?.();
    }
  }, [connected, onConnected]);

  const poll = async () => {
    try {
      const next = await connectionsApi.state({
        workspace_id: card.workspace_id,
        project_id: card.project_id,
        provider: card.provider,
        alias: card.credential_alias,
      });
      setState(next);
      if (next.connected) stoppedRef.current = true;
    } catch {
      /* transient; the manual refresh button retries */
    }
  };

  useEffect(() => {
    if (needsAdmin || blocked || connected) return;
    // The user leaves this tab to open the credential link; re-check as soon as
    // they come back instead of waiting for the next tick.
    const onFocus = () => void poll();
    window.addEventListener('focus', onFocus);
    void poll();
    const timer = window.setInterval(() => {
      if (stoppedRef.current) {
        window.clearInterval(timer);
        return;
      }
      void poll();
    }, POLL_MS);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener('focus', onFocus);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- poll is stable enough; keyed by the card identity
  }, [card.provider, card.credential_alias, needsAdmin, blocked, connected]);

  const approve = async () => {
    setPending(true);
    setError(null);
    try {
      const res = await connectionsApi.approve({
        workspace_id: card.workspace_id,
        project_id: card.project_id,
        provider: card.provider,
        alias: card.credential_alias,
        draft_id: card.draft_id,
        source_key: card.credential_alias,
      });
      setResult(res);
      if (res.connected) stoppedRef.current = true;
      else setError([res.detail, res.next_action].filter(Boolean).join(' — '));
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  };

  // Only a submitted token unlocks approve: the link being offered is not proof
  // it was redeemed (approving early would just surface a server-side error).
  const credentialReady = Boolean(state?.credential_present);
  const statusText = connected
    ? t('connectionChat.statusConnected')
    : needsAdmin
      ? t('connectionChat.statusAdmin')
      : state?.credential_present
        ? t('connectionChat.statusReady')
        : t('connectionChat.statusAwaiting');

  return (
    <div
      className="my-2 space-y-2 rounded-md border border-brand/30 bg-brand/[0.03] p-2 text-xs"
      data-testid="connection-chat-card"
    >
      <div className="flex items-center gap-2">
        <Plug className="h-3.5 w-3.5 shrink-0 text-brand" aria-hidden="true" />
        <span className="font-medium">{t('connectionChat.title')}</span>
        <Badge variant={connected ? 'default' : 'secondary'}>{statusText}</Badge>
        <span className="ml-auto truncate text-warm-text-muted">
          {card.service_label || card.provider}
        </span>
      </div>

      {card.operations.length > 0 && (
        <div className="space-y-0.5">
          <p className="text-warm-text-muted">{t('connectionChat.opsTitle')}</p>
          <ul className="max-h-32 overflow-y-auto font-mono text-[11px] text-warm-text-muted">
            {card.operations.map((op) => (
              <li key={`${op.method}-${op.path}`} className="truncate">
                <span className="text-success">{op.method}</span> {op.path}
              </li>
            ))}
          </ul>
        </div>
      )}

      {needsAdmin && (
        <p className="flex items-start gap-1.5 text-warning">
          <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          {t('connectionChat.adminRequired')}
        </p>
      )}

      {card.detail && !needsAdmin && <p className="text-destructive">{card.detail}</p>}

      {!needsAdmin && !blocked && !connected && (
        <div className="flex flex-wrap items-center gap-2">
          {card.credential_url && (
            <Button size="sm" variant="outline" asChild>
              <a href={card.credential_url} target="_blank" rel="noreferrer">
                <KeyRound className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
                {t('connectionChat.fillToken')}
                <ExternalLink className="ml-1 h-3 w-3" aria-hidden="true" />
              </a>
            </Button>
          )}
          <Button
            size="sm"
            onClick={approve}
            disabled={pending || !credentialReady}
          >
            {t('connectionChat.approve')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={() => void poll()}
            disabled={pending}
            title={t('connectionChat.refresh')}
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
          <span className="text-warm-text-muted">{t('connectionChat.approveHint')}</span>
        </div>
      )}

      {connected && (
        <p className="flex items-center gap-1.5 text-success">
          <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
          {t('connectionChat.connected', { service: card.service_label || card.provider })}
        </p>
      )}

      {error && <p className="text-destructive">{error}</p>}
      {!error && result && !result.connected && result.detail && (
        <p className="text-destructive">{result.detail}</p>
      )}
    </div>
  );
}
