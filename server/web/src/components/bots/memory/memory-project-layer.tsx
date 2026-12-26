import { useDeferredValue, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Lock, Pencil, RotateCcw, Search, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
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
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  useBotMemories,
  useBotProjectMemoryContext,
  useDeleteBotMemory,
  useRestoreBotMemory,
} from '@/lib/hooks/use-bots';
import { memoryApi } from '@/lib/memory-api';
import type { Memory } from '@/types/api';
import type { BotMemory, BotMemoryProjectInfo } from '@/types/bot';
import {
  formatByteSize,
  formatMemoryTime,
  memoryStatus,
  memoryStatusClass,
} from './memory-utils';
import {
  LayerEmptyState,
  LayerLoading,
} from './memory-shared';

export function BotMemoryProjectLayer({
  botId,
  projects,
  workspaceId,
  injectedIds,
}: {
  botId: number | string;
  projects: BotMemoryProjectInfo[];
  workspaceId?: number;
  injectedIds: number[];
}) {
  const { t } = useTranslation('bots');
  const qc = useQueryClient();
  const defaultProject = projects.find((p) => p.is_default) ?? projects[0];
  const [selectedProjectId, setSelectedProjectId] = useState<string>(
    defaultProject ? String(defaultProject.project_id) : '',
  );
  const projectId = Number.parseInt(selectedProjectId, 10);
  const [search, setSearch] = useState('');
  const deferredSearch = useDeferredValue(search);
  const query = deferredSearch.trim().toLowerCase();
  const [showInactive, setShowInactive] = useState(false);
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'expired' | 'deleted' | 'superseded'>('all');
  const [now] = useState(() => Date.now());
  const includeInactive = showInactive || (statusFilter !== 'active' && statusFilter !== 'all');
  const injectedSet = useMemo(() => new Set(injectedIds), [injectedIds]);

  const {
    data: unifiedMemories,
    isLoading: unifiedLoading,
    isError: unifiedError,
  } = useQuery({
    queryKey: ['project-memories', projectId],
    queryFn: () => memoryApi.listForProject(projectId),
    enabled: Number.isFinite(projectId) && projectId > 0,
    retry: 1,
  });

  const {
    data: projectContext,
    isLoading: contextLoading,
  } = useBotProjectMemoryContext(botId, Number.isFinite(projectId) ? projectId : undefined, workspaceId);

  const { data: botMemories, isLoading: botMemoriesLoading } = useBotMemories(
    botId,
    useMemo(
      () => ({
        scope: 'project' as const,
        scope_id: Number.isFinite(projectId) && projectId > 0 ? projectId : undefined,
        q: deferredSearch.trim() || undefined,
        include_deleted: includeInactive,
        include_inactive: includeInactive,
        include_superseded: includeInactive,
      }),
      [projectId, deferredSearch, includeInactive],
    ),
  );

  const deleteBotMemory = useDeleteBotMemory(botId);
  const restoreBotMemory = useRestoreBotMemory(botId);

  const [editTarget, setEditTarget] = useState<Memory | null>(null);
  const [editTitle, setEditTitle] = useState('');
  const [editType, setEditType] = useState('');
  const [editContent, setEditContent] = useState('');
  const [confirmDelete, setConfirmDelete] = useState<Memory | null>(null);

  const updateUnified = useMutation({
    mutationFn: (memory: Memory) =>
      memoryApi.update(memory.id, {
        mem_type: editType.trim() || memory.mem_type,
        title: editTitle.trim() || memory.title,
        content: editContent,
        source_path: memory.source_path,
      }),
    onSuccess: () => {
      toast.success(t('memoryCenter.projectEditSaved'));
      setEditTarget(null);
      qc.invalidateQueries({ queryKey: ['project-memories', projectId] });
      qc.invalidateQueries({ queryKey: ['bot-memory-overview', String(botId)] });
    },
    onError: (err) => {
      toast.error(
        `${t('memoryCenter.projectEditFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    },
  });

  const removeUnified = useMutation({
    mutationFn: (memoryId: number) => memoryApi.delete(memoryId),
    onSuccess: () => {
      toast.success(t('memoryCenter.projectDeleted'));
      setConfirmDelete(null);
      qc.invalidateQueries({ queryKey: ['project-memories', projectId] });
      qc.invalidateQueries({ queryKey: ['bot-memory-overview', String(botId)] });
    },
    onError: (err) => {
      toast.error(
        `${t('memoryCenter.projectDeleteFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    },
  });

  const visibleUnified = useMemo(() => {
    const rows = unifiedMemories ?? [];
    if (!query) return rows;
    return rows.filter((m) => {
      const hay = `${m.title} ${m.content} ${m.mem_type} ${m.source}`.toLowerCase();
      return hay.includes(query);
    });
  }, [unifiedMemories, query]);

  const visibleBotMemories = useMemo(() => {
    const rows = botMemories ?? [];
    return rows.filter((m) => {
      const status = memoryStatus(m, now);
      if (!showInactive && statusFilter === 'all' && status !== 'active') return false;
      if (statusFilter !== 'all' && status !== statusFilter) return false;
      return true;
    });
  }, [botMemories, now, showInactive, statusFilter]);

  const openEdit = (memory: Memory) => {
    setEditTarget(memory);
    setEditTitle(memory.title);
    setEditType(memory.mem_type);
    setEditContent(memory.content);
  };

  if (projects.length === 0) {
    return (
      <LayerEmptyState
        testId="bot-memory-project-empty"
        title={t('memoryCenter.projectNoProjects')}
        hint={t('memoryCenter.reasonNoProject')}
      />
    );
  }

  const learnings = projectContext?.learnings_file;

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-project-layer">
      <div className="flex flex-wrap items-center gap-1.5">
        <Select value={selectedProjectId} onValueChange={setSelectedProjectId}>
          <SelectTrigger
            className="h-8 min-w-0 flex-1 text-xs"
            aria-label={t('memoryCenter.projectSelectLabel')}
          >
            <SelectValue placeholder={t('memoryCenter.projectSelectLabel')} />
          </SelectTrigger>
          <SelectContent>
            {projects.map((p) => (
              <SelectItem key={p.project_id} value={String(p.project_id)} className="text-xs">
                {p.project_name || `#${p.project_id}`}
                {p.is_default ? ` · ${t('overview.default')}` : ''}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={statusFilter}
          onValueChange={(v) => setStatusFilter(v as typeof statusFilter)}
        >
          <SelectTrigger
            className="h-8 w-28 shrink-0 text-xs"
            aria-label={t('memoryCenter.botStatusLabel')}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all" className="text-xs">{t('memoryCenter.botStatusAll')}</SelectItem>
            <SelectItem value="active" className="text-xs">{t('memory.status.active')}</SelectItem>
            <SelectItem value="expired" className="text-xs">{t('memory.status.expired')}</SelectItem>
            <SelectItem value="deleted" className="text-xs">{t('memory.status.deleted')}</SelectItem>
            <SelectItem value="superseded" className="text-xs">{t('memory.status.superseded')}</SelectItem>
          </SelectContent>
        </Select>
        <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Checkbox
            checked={showInactive}
            onCheckedChange={(v) => setShowInactive(v === true)}
          />
          {t('memory.showInactive')}
        </label>
      </div>

      <div className="relative">
        <Search
          className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
          aria-hidden="true"
        />
        <Input
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder={t('memoryCenter.projectSearchPlaceholder')}
          aria-label={t('memoryCenter.projectSearchLabel')}
          className="h-8 pl-7 text-xs"
        />
      </div>

      <section className="flex flex-col gap-1.5" data-testid="bot-memory-project-unified">
        <h4 className="flex items-center gap-1 text-xs font-semibold text-foreground">
          {t('memoryCenter.projectUnifiedTitle')}
          <span className="font-normal text-muted-foreground">
            {t('memoryCenter.projectUnifiedCount', { count: visibleUnified.length })}
          </span>
        </h4>
        {unifiedLoading ? (
          <LayerLoading label={t('memory.loading')} />
        ) : unifiedError ? (
          <LayerEmptyState title={t('memoryCenter.error')} />
        ) : visibleUnified.length === 0 ? (
          <LayerEmptyState
            title={t('memoryCenter.emptyProject')}
            hint={t('memoryCenter.emptyHintProject')}
          />
        ) : (
          <div className="flex flex-col gap-1.5">
            {visibleUnified.map((m) => (
              <div
                key={m.id}
                className="flex flex-col gap-1 border-b pb-2 text-xs"
                data-testid={`project-memory-item-${m.id}`}
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="rounded bg-muted px-1 py-px text-muted-foreground">
                    {m.mem_type}
                  </span>
                  <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                    {m.title}
                  </span>
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    className="h-7 w-7 text-muted-foreground"
                    aria-label={t('memoryCenter.projectEdit')}
                    onClick={() => openEdit(m)}
                  >
                    <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                  </Button>
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
                    aria-label={t('memory.delete')}
                    onClick={() => setConfirmDelete(m)}
                  >
                    <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                  </Button>
                </div>
                <p className="whitespace-pre-wrap text-foreground">{m.content}</p>
                <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-muted-foreground">
                  <span>
                    {t('memory.sourceLabel')}: {m.source || '—'}
                  </span>
                  {m.source_path && <span>{m.source_path}</span>}
                  <span>v{m.version}</span>
                  <span>{formatMemoryTime(m.updated_at)}</span>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="flex flex-col gap-1.5" data-testid="bot-memory-project-bot-scope">
        <h4 className="text-xs font-semibold text-foreground">
          {t('memoryCenter.projectBotTitle')}
        </h4>
        {botMemoriesLoading ? (
          <LayerLoading label={t('memory.loading')} />
        ) : visibleBotMemories.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t('memoryCenter.emptyProject')}</p>
        ) : (
          <div className="flex flex-col gap-1.5">
            {visibleBotMemories.map((m: BotMemory) => {
              const status = memoryStatus(m, now);
              const isCore = m.kind === 'core';
              return (
                <div
                  key={m.id}
                  className="flex flex-col gap-1 border-b pb-2 text-xs"
                  data-testid={`project-bot-memory-item-${m.id}`}
                >
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="rounded bg-muted px-1 py-px text-muted-foreground">
                      {m.kind}
                    </span>
                    <span className={`rounded px-1 py-px ${memoryStatusClass(status)}`}>
                      {t(`memory.status.${status}`)}
                    </span>
                    {injectedSet.has(m.id) && (
                      <span className="rounded bg-brand-soft px-1 py-px text-[11px] text-brand">
                        {t('memoryCenter.botInjectedBadge')}
                      </span>
                    )}
                    <span className="flex-1" />
                    {status === 'deleted' ? (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        className="h-7 w-7 text-muted-foreground"
                        aria-label={t('memory.restore')}
                        onClick={() => void restoreBotMemory.mutateAsync(m.id)}
                      >
                        <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    ) : isCore ? (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        disabled
                        className="h-7 w-7 text-muted-foreground"
                        aria-label={t('memory.coreProtected')}
                      >
                        <Lock className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    ) : (
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
                        aria-label={t('memory.delete')}
                        onClick={() =>
                          void deleteBotMemory.mutateAsync({ memoryId: m.id, confirm: false })
                        }
                      >
                        <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    )}
                  </div>
                  <p className="whitespace-pre-wrap text-foreground">{m.content}</p>
                  <div className="flex flex-wrap gap-x-2 gap-y-0.5 text-muted-foreground">
                    <span>
                      {t('memory.confidenceLabel')} {Math.round(m.confidence * 100)}%
                    </span>
                    <span>
                      {t('memory.sourceLabel')}: {m.source_type}
                    </span>
                    <span>{formatMemoryTime(m.updated_at)}</span>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      <section className="flex flex-col gap-1.5" data-testid="bot-memory-project-learnings">
        <h4 className="flex flex-wrap items-center gap-1.5 text-xs font-semibold text-foreground">
          {t('memoryCenter.projectLearningsTitle')}
          {learnings?.exists && (
            <span className="font-normal text-muted-foreground">
              {formatByteSize(learnings.size)}
              {learnings.updated_at ? ` · ${formatMemoryTime(learnings.updated_at)}` : ''}
            </span>
          )}
        </h4>
        {contextLoading ? (
          <LayerLoading label={t('memory.loading')} />
        ) : !learnings?.exists ? (
          <LayerEmptyState
            title={t('memoryCenter.projectLearningsMissing')}
            hint={projectContext?.storage_path}
          />
        ) : (
          <div className="flex flex-col gap-1">
            <code className="break-all font-mono text-[11px] text-muted-foreground">
              {learnings.path}
            </code>
            {learnings.truncated && (
              <p className="text-[11px] text-warning">{t('memoryCenter.projectLearningsTruncated')}</p>
            )}
            <pre className="max-h-56 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 text-xs text-foreground">
              {learnings.content}
            </pre>
          </div>
        )}
      </section>

      <Dialog
        open={editTarget !== null}
        onOpenChange={(open) => {
          if (!open) setEditTarget(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('memoryCenter.projectEditTitle')}</DialogTitle>
            <DialogDescription>{t('memoryCenter.projectEditDesc')}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-2">
            <Input
              value={editTitle}
              onChange={(e) => setEditTitle(e.target.value)}
              placeholder={t('memoryCenter.projectTitleLabel')}
              aria-label={t('memoryCenter.projectTitleLabel')}
              className="h-8 text-xs"
            />
            <Input
              value={editType}
              onChange={(e) => setEditType(e.target.value)}
              placeholder={t('memoryCenter.projectTypeLabel')}
              aria-label={t('memoryCenter.projectTypeLabel')}
              className="h-8 text-xs"
            />
            <Textarea
              value={editContent}
              onChange={(e) => setEditContent(e.target.value)}
              aria-label={t('memoryCenter.projectContentLabel')}
              className="min-h-24 text-xs"
            />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" size="sm" onClick={() => setEditTarget(null)}>
              {t('memoryCenter.cancel')}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!editTitle.trim() || updateUnified.isPending}
              onClick={() => {
                if (editTarget) updateUnified.mutate(editTarget);
              }}
            >
              {t('memoryCenter.botEditSave')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog
        open={confirmDelete !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmDelete(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('memoryCenter.projectDeleteConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t('memoryCenter.projectDeleteConfirmDesc')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('memoryCenter.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                if (confirmDelete) removeUnified.mutate(confirmDelete.id);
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
