import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { FileText, History, Pencil, RotateCcw, Save, Trash2, X } from 'lucide-react';
import { toast } from 'sonner';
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
import { memoryApi } from '@/lib/memory-api';
import {
  useDeleteBotMemory,
  useDeleteBotProjectMemory,
  useRestoreBotMemory,
  useRestoreBotProjectMemory,
  useRollbackBotProjectMemory,
  useUpdateBotMemory,
  useUpdateBotProjectMemory,
} from '@/lib/hooks/use-bots';
import type { MemoryVersion } from '@/types/api';
import type {
  BotMemory,
  BotMemoryLayersResponse,
  MemoryLayerSummary,
  ProjectMemoryEntry,
} from '@/types/bot';
import { BotMemoryItem, LayerBoundaryCard } from './memory-shared';
import { formatDate, statusClass } from './memory-utils';

function ProjectMemoryItem({
  entry,
  onUpdate,
  onDelete,
  onRestore,
  onRollback,
}: {
  entry: ProjectMemoryEntry;
  onUpdate: (
    id: number,
    input: { mem_type: string; title: string; content: string; source_path?: string },
  ) => Promise<void>;
  onDelete: (id: number) => Promise<void>;
  onRestore: (id: number) => Promise<void>;
  onRollback: (id: number, version: number) => Promise<void>;
}) {
  const { t } = useTranslation('bots');
  const [editing, setEditing] = useState(false);
  const [title, setTitle] = useState(entry.title);
  const [content, setContent] = useState(entry.content);
  const [memType, setMemType] = useState(entry.mem_type);
  const [saving, setSaving] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [versions, setVersions] = useState<MemoryVersion[] | null>(null);
  const [loadingVersions, setLoadingVersions] = useState(false);

  const isDeleted = entry.status === 'archived' || entry.status === 'deleted';

  const handleSave = async () => {
    if (!title.trim()) return;
    setSaving(true);
    try {
      await onUpdate(entry.id, {
        mem_type: memType,
        title: title.trim(),
        content,
        source_path: entry.source_path,
      });
      setEditing(false);
    } finally {
      setSaving(false);
    }
  };

  const toggleVersions = async () => {
    if (versions !== null) {
      setVersions(null);
      return;
    }
    setLoadingVersions(true);
    try {
      const rows = await memoryApi.versions(entry.id);
      setVersions(rows);
    } catch (err) {
      toast.error(
        `${t('memory.project.versionsFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    } finally {
      setLoadingVersions(false);
    }
  };

  return (
    <div
      className="flex flex-col gap-1 border-b pb-2 text-xs"
      data-testid={`project-memory-item-${entry.id}`}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="rounded bg-brand-soft px-1 py-px text-brand">{entry.project_name}</span>
        <span className="rounded bg-muted px-1 py-px text-muted-foreground">{entry.mem_type}</span>
        <span className={`rounded px-1 py-px ${statusClass(entry.status)}`}>
          {t(`memory.status.${entry.status}`, { defaultValue: entry.status })}
        </span>
        <span className="flex-1" />
        {isDeleted ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 gap-1 px-2 text-xs"
            aria-label={t('memory.project.restore')}
            onClick={() => void onRestore(entry.id)}
          >
            <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
            {t('memory.project.restore')}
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
                onClick={() => {
                  setTitle(entry.title);
                  setContent(entry.content);
                  setMemType(entry.mem_type);
                  setEditing(true);
                }}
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
              onClick={() => setConfirmDelete(true)}
            >
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          </>
        )}
      </div>

      {editing ? (
        <div className="flex flex-col gap-1.5">
          <Input
            value={memType}
            onChange={(e) => setMemType(e.target.value)}
            aria-label={t('memory.editKind')}
            className="h-7 text-xs"
          />
          <Input
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            aria-label={t('memory.project.editTitle')}
            className="h-7 text-xs"
          />
          <Textarea
            value={content}
            onChange={(e) => setContent(e.target.value)}
            aria-label={t('memory.contentLabel')}
            className="min-h-16 text-xs"
          />
          <div className="flex gap-1.5">
            <Button
              type="button"
              size="sm"
              className="h-7 gap-1 px-2 text-xs"
              disabled={saving || !title.trim()}
              aria-label={t('memory.save')}
              onClick={() => void handleSave()}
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
        <>
          <p className="font-medium text-foreground">{entry.title}</p>
          <p className="whitespace-pre-wrap text-foreground">{entry.content}</p>
        </>
      )}

      <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-muted-foreground">
        <span>
          {t('memory.sourceLabel')}: {entry.source}
        </span>
        {entry.source_path && <span>{entry.source_path}</span>}
        <span>v{entry.version}</span>
        <span>{formatDate(entry.updated_at)}</span>
      </div>

      <div className="flex items-center gap-1.5">
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="h-6 gap-1 px-2 text-xs"
          disabled={loadingVersions}
          onClick={() => void toggleVersions()}
        >
          <History className="h-3 w-3" aria-hidden="true" />
          {t('memory.project.versions')}
        </Button>
      </div>
      {versions !== null && (
        <div className="flex flex-col gap-1 rounded-md bg-muted p-1.5" data-testid={`project-memory-versions-${entry.id}`}>
          {versions.length === 0 ? (
            <span className="text-muted-foreground">{t('memory.project.noVersions')}</span>
          ) : (
            versions.map((v) => (
              <div key={v.id} className="flex items-center gap-1.5 text-xs">
                <span className="font-mono tabular-nums text-muted-foreground">v{v.version}</span>
                <span className="min-w-0 flex-1 truncate text-foreground">{v.title}</span>
                <span className="text-muted-foreground">{formatDate(v.created_at)}</span>
                {v.version !== entry.version && !isDeleted && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-6 gap-1 px-1.5 text-xs"
                    onClick={() => void onRollback(entry.id, v.version)}
                  >
                    <RotateCcw className="h-3 w-3" aria-hidden="true" />
                    {t('memory.project.rollback')}
                  </Button>
                )}
              </div>
            ))
          )}
        </div>
      )}

      <AlertDialog open={confirmDelete} onOpenChange={setConfirmDelete}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memory.project.confirmDeleteTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('memory.project.confirmDeleteDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common:actions.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                setConfirmDelete(false);
                void onDelete(entry.id);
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

export function BotMemoryProjectSection({
  botId,
  snapshot,
  layer,
  now,
}: {
  botId: number | string;
  snapshot: BotMemoryLayersResponse;
  layer?: MemoryLayerSummary;
  now: number;
}) {
  const { t } = useTranslation('bots');
  const updateProject = useUpdateBotProjectMemory(botId);
  const deleteProject = useDeleteBotProjectMemory(botId);
  const restoreProject = useRestoreBotProjectMemory(botId);
  const rollbackProject = useRollbackBotProjectMemory(botId);
  const updateBotMemory = useUpdateBotMemory(botId);
  const deleteBotMemory = useDeleteBotMemory(botId);
  const restoreBotMemory = useRestoreBotMemory(botId);
  const [expandedFile, setExpandedFile] = useState<string | null>(null);

  const botProjectMemories = snapshot.bot_memories.filter((m) => m.scope === 'project');

  const handleUpdateProject = async (
    id: number,
    input: { mem_type: string; title: string; content: string; source_path?: string },
  ) => {
    try {
      await updateProject.mutateAsync({ id, ...input });
      toast.success(t('memory.saved'));
    } catch (err) {
      toast.error(`${t('memory.saveFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleDeleteProject = async (id: number) => {
    try {
      await deleteProject.mutateAsync(id);
      toast.success(t('memory.project.deleted'));
    } catch (err) {
      toast.error(`${t('memory.project.deleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleRestoreProject = async (id: number) => {
    try {
      await restoreProject.mutateAsync(id);
      toast.success(t('memory.project.restored'));
    } catch (err) {
      toast.error(`${t('memory.project.restoreFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleRollbackProject = async (id: number, version: number) => {
    try {
      await rollbackProject.mutateAsync({ id, version });
      toast.success(t('memory.project.rolledBack', { version }));
    } catch (err) {
      toast.error(`${t('memory.project.rollbackFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleUpdateBotMemory = async (memoryId: number, input: Parameters<typeof updateBotMemory.mutateAsync>[0]['input']) => {
    try {
      await updateBotMemory.mutateAsync({ memoryId, input });
      toast.success(t('memory.saved'));
    } catch (err) {
      toast.error(`${t('memory.saveFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleDeleteBotMemory = async (memoryId: number, confirm = false) => {
    try {
      await deleteBotMemory.mutateAsync({ memoryId, confirm });
      toast.success(t('memory.deleted'));
    } catch (err) {
      toast.error(`${t('memory.deleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const handleRestoreBotMemory = async (memoryId: number) => {
    try {
      await restoreBotMemory.mutateAsync(memoryId);
      toast.success(t('memory.restored'));
    } catch (err) {
      toast.error(`${t('memory.restoreFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-project-section">
      <LayerBoundaryCard layer={layer} />

      <section className="flex flex-col gap-2">
        <h4 className="flex items-center gap-1 text-xs font-semibold text-foreground">
          <FileText className="h-3.5 w-3.5" aria-hidden="true" />
          {t('memory.project.unifiedTitle')}
        </h4>
        {snapshot.project_memories.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('memory.emptyLayer')}</p>
        ) : (
          <div className="flex flex-col gap-1.5" data-testid="project-memory-list">
            {snapshot.project_memories.map((entry) => (
              <ProjectMemoryItem
                key={entry.id}
                entry={entry}
                onUpdate={handleUpdateProject}
                onDelete={handleDeleteProject}
                onRestore={handleRestoreProject}
                onRollback={handleRollbackProject}
              />
            ))}
          </div>
        )}
      </section>

      <section className="flex flex-col gap-2 border-t pt-3">
        <h4 className="text-xs font-semibold text-foreground">
          {t('memory.project.projectScopeTitle')}
        </h4>
        {botProjectMemories.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('memory.emptyLayer')}</p>
        ) : (
          <div className="flex flex-col gap-1.5">
            {botProjectMemories.map((m: BotMemory) => (
              <BotMemoryItem
                key={m.id}
                memory={m}
                now={now}
                onUpdate={handleUpdateBotMemory}
                onDelete={handleDeleteBotMemory}
                onRestore={handleRestoreBotMemory}
                showScope
              />
            ))}
          </div>
        )}
      </section>

      <section className="flex flex-col gap-2 border-t pt-3" data-testid="learnings-files">
        <h4 className="flex items-center gap-1 text-xs font-semibold text-foreground">
          <FileText className="h-3.5 w-3.5" aria-hidden="true" />
          {t('memory.project.learningsTitle')}
        </h4>
        <p className="text-xs text-muted-foreground">{t('memory.project.learningsDesc')}</p>
        {snapshot.learnings_files.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('memory.emptyLayer')}</p>
        ) : (
          snapshot.learnings_files.map((f) => {
            const expanded = expandedFile === f.path;
            return (
              <div
                key={`${f.workspace_id}-${f.path}`}
                className="flex flex-col gap-1 border-b pb-2 text-xs"
                data-testid={`learnings-file-${f.workspace_id}`}
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                    {f.workspace_name}
                  </span>
                  <span className={`rounded px-1 py-px ${f.exists ? statusClass('active') : statusClass('archived')}`}>
                    {f.exists ? t('memory.project.generated') : t('memory.project.notGenerated')}
                  </span>
                </div>
                <span className="break-all text-muted-foreground">{f.path}</span>
                {f.exists && (
                  <>
                    <div className="flex flex-wrap gap-x-2 text-muted-foreground">
                      <span>{formatDate(f.updated_at)}</span>
                      <span>{t('memory.project.fileSize', { size: f.size })}</span>
                    </div>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-6 w-fit px-2 text-xs"
                      onClick={() => setExpandedFile(expanded ? null : f.path)}
                    >
                      {expanded ? t('memory.project.hideContent') : t('memory.project.viewContent')}
                    </Button>
                    {expanded && (
                      <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded bg-muted p-1.5 text-xs text-foreground">
                        {f.content}
                      </pre>
                    )}
                  </>
                )}
              </div>
            );
          })
        )}
      </section>
    </div>
  );
}
