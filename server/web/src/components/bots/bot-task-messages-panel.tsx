import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { MessageSquare } from 'lucide-react';
import { toast } from 'sonner';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { useBotTaskMessages, useSendBotTaskMessage } from '@/lib/hooks/use-bots';
import type { BotTaskMessageKind } from '@/types/bot';
import type { SessionStatus } from '@/types/api';

const KIND_BADGE_CLASS: Record<BotTaskMessageKind, string> = {
  instruction: 'bg-brand-soft text-brand',
  answer: 'bg-brand-soft text-brand',
  progress: 'bg-info/15 text-info',
  question: 'bg-warning/15 text-warning',
  result: 'bg-success/15 text-success',
  status: 'bg-muted text-muted-foreground',
};

const CLOSED_STATUSES = new Set<SessionStatus>(['done', 'failed', 'cancelled', 'archived']);

interface BotTaskMessagesPanelProps {
  botId: number | string;
  taskId: number | string;
  taskStatus?: SessionStatus;
}

export function BotTaskMessagesPanel({ botId, taskId, taskStatus }: BotTaskMessagesPanelProps) {
  const { t } = useTranslation('bots');
  const { data: messages, isLoading } = useBotTaskMessages(botId, taskId);
  const send = useSendBotTaskMessage(botId, taskId);
  const [text, setText] = useState('');
  const [kindOverride, setKindOverride] = useState<'instruction' | 'answer' | ''>('');
  const closed = taskStatus ? CLOSED_STATUSES.has(taskStatus) : false;

  const sorted = useMemo(
    () => [...(messages ?? [])].sort((a, b) => a.id - b.id),
    [messages],
  );

  const pendingQuestion = useMemo(() => {
    for (let i = sorted.length - 1; i >= 0; i -= 1) {
      const m = sorted[i];
      if (m.kind === 'answer' || m.kind === 'instruction') break;
      if (m.kind === 'question') return m;
    }
    return null;
  }, [sorted]);

  const kind = kindOverride || (pendingQuestion ? 'answer' : 'instruction');

  const handleSend = async () => {
    const trimmed = text.trim();
    if (!trimmed || send.isPending || closed) return;
    try {
      await send.mutateAsync({ kind, text: trimmed });
      setText('');
      setKindOverride('');
    } catch (err) {
      toast.error(`${t('messages.sendFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col gap-3" data-testid="task-messages-panel">
      <div
        className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto"
        data-testid="task-messages-timeline"
      >
        {isLoading ? (
          <p className="text-xs text-muted-foreground">{t('messages.loading')}</p>
        ) : sorted.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('messages.empty')}</p>
        ) : (
          sorted.map((m) => (
            <article
              key={m.id}
              className={cn(
                'flex flex-col gap-1 rounded-md border border-warm-border px-2 py-1.5',
                m.kind === 'status' ? 'bg-warm-muted' : 'bg-warm-surface',
              )}
              data-message-kind={m.kind}
              data-testid={`task-message-${m.id}`}
            >
              <div className="flex items-center gap-1.5 text-[11px]">
                <span
                  className={cn(
                    'inline-flex shrink-0 items-center rounded px-1.5 py-px text-[10px] font-medium',
                    KIND_BADGE_CLASS[m.kind],
                  )}
                >
                  {t(`messages.kind.${m.kind}`)}
                </span>
                <span className="text-muted-foreground">{t(`messages.sender.${m.sender_role}`)}</span>
                <span className="ml-auto text-muted-foreground">
                  {new Date(m.created_at).toLocaleString()}
                </span>
              </div>
              <p className="whitespace-pre-wrap break-words text-xs leading-relaxed text-foreground">
                {m.content}
              </p>
            </article>
          ))
        )}
      </div>

      {closed ? (
        <p className="border-t border-warm-border pt-3 text-xs text-muted-foreground">
          {t('messages.closedHint')}
        </p>
      ) : (
        <form
          className="flex flex-col gap-2 border-t border-warm-border pt-3"
          onSubmit={(e) => {
            e.preventDefault();
            void handleSend();
          }}
        >
          {pendingQuestion && (
            <p className="text-[11px] text-warning">{t('messages.pendingQuestionHint')}</p>
          )}
          <div className="flex items-center gap-2">
            <Select
              value={kind}
              onValueChange={(v) => setKindOverride(v as 'instruction' | 'answer')}
            >
              <SelectTrigger className="h-8 w-28 text-xs" aria-label={t('messages.kindLabel')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="instruction">{t('messages.kind.instruction')}</SelectItem>
                <SelectItem value="answer">{t('messages.kind.answer')}</SelectItem>
              </SelectContent>
            </Select>
            <span className="text-[11px] text-muted-foreground">{t('messages.hint')}</span>
          </div>
          <Textarea
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={
              pendingQuestion
                ? t('messages.answerPlaceholder')
                : t('messages.instructionPlaceholder')
            }
            className="min-h-16 text-xs"
            rows={3}
          />
          <div className="flex justify-end">
            <Button
              type="submit"
              size="sm"
              className="h-8 gap-1 text-xs"
              disabled={!text.trim() || send.isPending || closed}
            >
              <MessageSquare className="h-3.5 w-3.5" aria-hidden="true" />
              {t('messages.send')}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}
