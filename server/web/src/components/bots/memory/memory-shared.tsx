import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Lock, Pencil, RotateCcw, Save, Trash2, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';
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
import type {
  BotMemory,
  BotMemoryUpdateInput,
  MemoryLayerSummary,
} from '@/types/bot';
import { botMemoryStatus, formatDate, statusClass } from './memory-utils';

export function LayerBoundaryCard({ layer }: { layer?: MemoryLayerSummary }) {
  const { t } = useTranslation('bots');
  if (!layer) return null;
  return (
    <div
      className="flex flex-col gap-1.5 rounded-md border border-warm-border bg-warm-muted p-2 text-xs"
      data-testid={`memory-layer-meta-${layer.key}`}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="font-semibold text-foreground">
          {t(`memory.layer.${layer.key}`)}
        </span>
        <span className="rounded bg-muted px-1 py-px text-muted-foreground">
          {t('memory.layerMeta.count', { count: layer.count })}
        </span>
        {layer.updated_at && (
          <span className="text-muted-foreground">
            {t('memory.layerMeta.updatedAt', { time: formatDate(layer.updated_at) })}
          </span>
        )}
      </div>
      <p className="text-muted-foreground">{t(`memory.layerDesc.${layer.key}`)}</p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-2 gap-y-0.5">
        <dt className="text-muted-foreground">{t('memory.layerMeta.ownership')}</dt>
        <dd className="text-foreground">
          {t(`memory.ownership.${layer.ownership}`, { defaultValue: layer.ownership })}
        </dd>
        <dt className="text-muted-foreground">{t('memory.layerMeta.writer')}</dt>
        <dd className="break-all text-foreground">{layer.writer}</dd>
        <dt className="text-muted-foreground">{t('memory.layerMeta.loadTiming')}</dt>
        <dd className="text-foreground">
          {t(`memory.loadTiming.${layer.load_timing}`, { defaultValue: layer.load_timing })}
        </dd>
        <dt className="text-muted-foreground">{t('memory.layerMeta.scope')}</dt>
        <dd className="text-foreground">{layer.scope}</dd>
        <dt className="text-muted-foreground">{t('memory.layerMeta.injected')}</dt>
        <dd className="text-foreground">
          {layer.injected ? t('memory.layerMeta.injectedYes') : t('memory.layerMeta.injectedNo')}
        </dd>
      </dl>
      {layer.status_counts && Object.keys(layer.status_counts).length > 0 && (
        <div className="flex flex-wrap gap-1">
          {Object.entries(layer.status_counts).map(([st, count]) => (
            <span key={st} className={`rounded px-1 py-px ${statusClass(st)}`}>
              {t(`memory.status.${st}`, { defaultValue: st })} {count}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

interface BotMemoryItemProps {
  memory: BotMemory;
  now: number;
  onUpdate: (memoryId: number, input: BotMemoryUpdateInput) => Promise<void>;
  onDelete: (memoryId: number, confirm?: boolean) => Promise<void>;
  onRestore: (memoryId: number) => Promise<void>;
  showScope?: boolean;
}

export function BotMemoryItem({
  memory: m,
  now,
  onUpdate,
  onDelete,
  onRestore,
  showScope = true,
}: BotMemoryItemProps) {
  const { t } = useTranslation('bots');
  const [editing, setEditing] = useState(false);
  const [editContent, setEditContent] = useState(m.content);
  const [editKind, setEditKind] = useState(m.kind);
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);

  const status = botMemoryStatus(m, now);
  const isCore = m.kind === 'core';

  const startEdit = () => {
    setEditContent(m.content);
    setEditKind(m.kind);
    setEditing(true);
  };

  const saveEdit = async () => {
    if (!editContent.trim()) return;
    setSaving(true);
    try {
      await onUpdate(m.id, { content: editContent.trim(), kind: editKind.trim() || undefined });
      setEditing(false);
    } finally {
      setSaving(false);
    }
  };

  const requestDelete = () => {
    if (m.scope === 'user') {
      setConfirmDeleteId(m.id);
      return;
    }
    void onDelete(m.id, false);
  };

  return (
    <div
      className="flex flex-col gap-1 border-b pb-2 text-xs"
      data-testid={`bot-memory-item-${m.id}`}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        {showScope && (
          <span className="rounded bg-brand-soft px-1 py-px text-brand">
            {t(`memory.scope.${m.scope}`)}
            {m.scope !== 'bot' && m.scope_id > 0 ? ` #${m.scope_id}` : ''}
          </span>
        )}
        <span className="rounded bg-muted px-1 py-px text-muted-foreground">{m.kind}</span>
        <span className={`rounded px-1 py-px ${statusClass(status)}`}>
          {t(`memory.status.${status}`)}
        </span>
        <span className="flex-1" />
        {status === 'deleted' ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 gap-1 px-2 text-xs"
            aria-label={t('memory.restore')}
            onClick={() => void onRestore(m.id)}
          >
            <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
            {t('memory.restore')}
          </Button>
        ) : isCore ? (
          <Button
            type="button"
            size="icon"
            variant="ghost"
            disabled
            className="h-7 w-7 text-muted-foreground"
            aria-label={t('memory.coreProtected')}
            title={t('memory.coreProtected')}
          >
            <Lock className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        ) : (
          <>
            {!editing && (
              <Button
                type="button"
                size="icon"
                variant="ghost"
                className="h-7 w-7 text-muted-foreground"
                aria-label={t('memory.edit')}
                title={t('memory.edit')}
                onClick={startEdit}
              >
                <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            )}
            <Button
              type="button"
              size="icon"
              variant="ghost"
              className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
              aria-label={t('memory.delete')}
              onClick={requestDelete}
            >
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          </>
        )}
      </div>
      {editing ? (
        <div className="flex flex-col gap-1.5">
          <Input
            value={editKind}
            onChange={(e) => setEditKind(e.target.value)}
            aria-label={t('memory.editKind')}
            className="h-7 text-xs"
          />
          <Textarea
            value={editContent}
            onChange={(e) => setEditContent(e.target.value)}
            aria-label={t('memory.contentLabel')}
            className="min-h-16 text-xs"
          />
          <div className="flex gap-1.5">
            <Button
              type="button"
              size="sm"
              className="h-7 gap-1 px-2 text-xs"
              disabled={saving || !editContent.trim()}
              aria-label={t('memory.save')}
              onClick={() => void saveEdit()}
            >
              <Save className="h-3 w-3" aria-hidden="true" />
              {t('memory.save')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 gap-1 px-2 text-xs"
              aria-label={t('memory.cancel')}
              onClick={() => setEditing(false)}
            >
              <X className="h-3 w-3" aria-hidden="true" />
              {t('memory.cancel')}
            </Button>
          </div>
        </div>
      ) : (
        <p className="whitespace-pre-wrap text-foreground">{m.content}</p>
      )}
      <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-muted-foreground">
        <span>
          {t('memory.confidenceLabel')} {Math.round(m.confidence * 100)}%
        </span>
        <span>
          {t('memory.sourceLabel')}: {m.source_type}
        </span>
        {m.source_ref && <span>{m.source_ref}</span>}
        <span>v{m.version}</span>
        <span>{formatDate(m.updated_at)}</span>
        {m.expires_at && (
          <span>
            {t('memory.expiresAt')}: {formatDate(m.expires_at)}
          </span>
        )}
      </div>
      {isCore && (
        <span className="text-muted-foreground">{t('memory.coreProtectedHint')}</span>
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
                if (confirmDeleteId !== null) void onDelete(confirmDeleteId, true);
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
