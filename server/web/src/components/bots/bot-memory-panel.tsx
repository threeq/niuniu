import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Brain, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import { useBotMemories, useCreateBotMemory, useDeleteBotMemory } from '@/lib/hooks/use-bots';
import type { BotMemoryScope } from '@/types/bot';

const MEMORY_SCOPES: BotMemoryScope[] = ['bot', 'project', 'user', 'run'];

export function BotMemoryPanel({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const { data: memories, isLoading } = useBotMemories(botId);
  const createMemory = useCreateBotMemory(botId);
  const deleteMemory = useDeleteBotMemory(botId);
  const [scope, setScope] = useState<BotMemoryScope>('bot');
  const [content, setContent] = useState('');
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);

  const handleCreate = async () => {
    if (!content.trim()) return;
    try {
      await createMemory.mutateAsync({ scope, content: content.trim() });
      toast.success(t('memory.created'));
      setContent('');
    } catch (err) {
      toast.error(`${t('memory.createFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleDelete = async (memoryId: number, confirm = false) => {
    try {
      await deleteMemory.mutateAsync({ memoryId, confirm });
      toast.success(t('memory.deleted'));
    } catch (err) {
      toast.error(`${t('memory.deleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const requestDelete = (memoryId: number, memoryScope: BotMemoryScope) => {
    if (memoryScope === 'user') {
      setConfirmDeleteId(memoryId);
      return;
    }
    void handleDelete(memoryId, false);
  };

  const active = (memories ?? []).filter(
    (m) => !m.deleted_at && !m.superseded_by && !m.expired_at,
  );

  return (
    <div className="mt-4 flex flex-col gap-3" data-testid="bot-memory-panel">
      <div className="flex flex-col gap-2 rounded-md border p-2">
        <Select value={scope} onValueChange={(v) => setScope(v as BotMemoryScope)}>
          <SelectTrigger className="h-8 text-xs">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {MEMORY_SCOPES.map((s) => (
              <SelectItem key={s} value={s} className="text-xs">
                {t(`memory.scope.${s}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Textarea
          value={content}
          onChange={(e) => setContent(e.target.value)}
          placeholder={t('memory.placeholder')}
          className="min-h-16 text-xs"
          aria-label={t('memory.contentLabel')}
        />
        <Button
          type="button"
          size="sm"
          className="h-7 gap-1 text-xs"
          disabled={!content.trim() || createMemory.isPending}
          onClick={() => void handleCreate()}
        >
          <Brain className="h-3.5 w-3.5" aria-hidden="true" />
          {t('memory.add')}
        </Button>
      </div>

      {isLoading ? (
        <p className="text-xs text-muted-foreground">{t('memory.loading')}</p>
      ) : active.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('memory.empty')}</p>
      ) : (
        <div className="flex flex-col gap-1.5">
          {active.map((m) => (
            <div key={m.id} className="flex flex-col gap-1 border-b pb-1.5 text-xs">
              <div className="flex items-center gap-1.5">
                <span className="rounded bg-brand-soft px-1 py-px text-[10px] text-brand">
                  {t(`memory.scope.${m.scope}`)}
                </span>
                <span className="text-[10px] text-muted-foreground">{m.source_type}</span>
                <span className="flex-1" />
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  className="h-6 w-6 text-muted-foreground hover:text-destructive"
                  aria-label={t('memory.delete')}
                  onClick={() => requestDelete(m.id, m.scope)}
                >
                  <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                </Button>
              </div>
              <p className="whitespace-pre-wrap text-foreground">{m.content}</p>
              <span className="text-[10px] text-muted-foreground">
                {new Date(m.updated_at).toLocaleString()}
              </span>
            </div>
          ))}
        </div>
      )}

      <AlertDialog
        open={confirmDeleteId !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmDeleteId(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memory.confirmDeleteTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('memory.confirmDeleteDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common:actions.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                if (confirmDeleteId !== null) void handleDelete(confirmDeleteId, true);
                setConfirmDeleteId(null);
              }}
            >
              {t('memory.delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
