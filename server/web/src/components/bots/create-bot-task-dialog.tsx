import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Loader2 } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import {
  useAccessibleScenes,
  useBotProjects,
  useBotTasks,
  useCreateBotTask,
  usePreviewBotTaskSceneSelection,
} from '@/lib/hooks/use-bots';
import { BotTaskStatusBadge } from './bot-badge';
import {
  taskSceneConfidencePercent,
  taskSceneItemLabel,
  taskSceneItemTooltip,
  taskSceneSourceLabelKey,
} from '@/lib/task-scene-selection';
import type { Bot, TaskSceneSelectionItem } from '@/types/bot';
import type { Session, SessionKind } from '@/types/api';

interface CreateBotTaskDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bot: Bot;
  initialType?: SessionKind;
  onCreated?: (task: Session) => void;
}

type SceneSelectionMode = 'auto' | 'manual';

const PREVIEW_DEBOUNCE_MS = 350;

export function CreateBotTaskDialog({
  open,
  onOpenChange,
  bot,
  initialType = 'agent',
  onCreated,
}: CreateBotTaskDialogProps) {
  const { t } = useTranslation('bots');
  const { projects: allProjects } = useProjectsWithStats('active');
  const { data: botProjects } = useBotProjects(open ? bot.id : undefined);
  const { data: botTasks } = useBotTasks(open ? bot.id : undefined);
  const createTask = useCreateBotTask(bot.id);
  const previewSceneSelection = usePreviewBotTaskSceneSelection(bot.id);

  const [taskType, setTaskType] = useState<SessionKind>(initialType);
  const [title, setTitle] = useState('');
  const [projectId, setProjectId] = useState<string>(() => {
    if (bot.default_project_id !== null && bot.default_project_id !== undefined) {
      return String(bot.default_project_id);
    }
    return 'auto';
  });
  const [sandbox, setSandbox] = useState(false);
  const [description, setDescription] = useState('');
  const [dependsOn, setDependsOn] = useState<number[]>([]);
  const [sceneMode, setSceneMode] = useState<SceneSelectionMode>('auto');
  const [selectedSceneIds, setSelectedSceneIds] = useState<number[]>([]);
  const [sceneSearch, setSceneSearch] = useState('');

  const selectedProject = projectId === 'auto' ? null : Number(projectId);
  const needsProject = taskType === 'agent' && selectedProject === null && !bot.default_project_id;

  const { data: accessibleScenes, isLoading: scenesLoading, isError: scenesError } = useAccessibleScenes(
    open && sceneMode === 'manual',
  );

  const { mutate: runScenePreview, isPending: previewLoading, isError: previewError, data: previewData } =
    previewSceneSelection;

  useEffect(() => {
    if (!open || sceneMode !== 'auto') return;
    const trimmedTitle = title.trim();
    const trimmedDescription = description.trim();
    const timer = window.setTimeout(() => {
      runScenePreview({
        title: trimmedTitle,
        description: trimmedDescription || undefined,
        task_type: taskType,
        project_id: selectedProject ?? undefined,
        auto_scene_selection: true,
      });
    }, PREVIEW_DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [open, sceneMode, title, description, taskType, selectedProject, runScenePreview]);

  const previewItems = previewData?.items ?? [];

  const filteredScenes = useMemo(() => {
    const query = sceneSearch.trim().toLowerCase();
    return (accessibleScenes ?? [])
      .filter((scene) => scene.enabled !== false)
      .filter((scene) => {
        if (!query) return true;
        return [scene.display_name, scene.slug, scene.description, ...(scene.tags ?? [])]
          .filter((value): value is string => typeof value === 'string')
          .some((value) => value.toLowerCase().includes(query));
      });
  }, [accessibleScenes, sceneSearch]);

  const projectOptions = useMemo(() => {
    if (botProjects && botProjects.length > 0) {
      return botProjects.map((bp) => ({ id: bp.project_id, name: bp.project_name || `#${bp.project_id}` }));
    }
    return (allProjects ?? []).map((p) => ({ id: p.id, name: p.name }));
  }, [botProjects, allProjects]);

  const dependencyOptions = useMemo(
    () =>
      (botTasks ?? [])
        .filter((task) => task.kind === 'agent' || task.kind === 'terminal')
        .map((task) => ({
          id: task.session_id ?? Number(task.id),
          title: task.title || task.name,
          status: task.status,
        }))
        .filter((task) => Number.isFinite(task.id) && task.id > 0),
    [botTasks],
  );

  const toggleDependency = (id: number, checked: boolean) => {
    setDependsOn((prev) => {
      if (checked) return prev.includes(id) ? prev : [...prev, id];
      return prev.filter((item) => item !== id);
    });
  };

  const toggleScene = (id: number, checked: boolean) => {
    setSelectedSceneIds((prev) => {
      if (checked) return prev.includes(id) ? prev : [...prev, id];
      return prev.filter((item) => item !== id);
    });
  };

  const canSubmit = !!title.trim() && !needsProject && !createTask.isPending;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    try {
      const scenePayload =
        sceneMode === 'manual'
          ? { scene_ids: selectedSceneIds, auto_scene_selection: false }
          : { auto_scene_selection: true };
      const task = await createTask.mutateAsync({
        task_type: taskType,
        title: title.trim(),
        project_id: selectedProject ?? undefined,
        sandbox: taskType === 'terminal' && sandbox && selectedProject === null ? true : undefined,
        metadata: description.trim() ? { description: description.trim() } : undefined,
        depends_on: dependsOn.length > 0 ? dependsOn : undefined,
        ...scenePayload,
      });
      toast.success(t('taskCreate.success'));
      setDependsOn([]);
      setSceneMode('auto');
      setSelectedSceneIds([]);
      setSceneSearch('');
      previewSceneSelection.reset?.();
      onCreated?.(task);
      onOpenChange(false);
    } catch (err) {
      const code = (err as { code?: string })?.code;
      const msg = code === 'PROJECT_CLARIFICATION_REQUIRED'
        ? t('taskCreate.clarification')
        : `${t('taskCreate.failed')}: ${err instanceof Error ? err.message : String(err)}`;
      toast.error(msg);
    }
  };

  const typeButtonClass = (active: boolean) =>
    active
      ? 'border-brand bg-brand-soft text-brand'
      : 'border-warm-border bg-background text-muted-foreground hover:text-foreground';

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>{t('taskCreate.title')}</DialogTitle>
          <DialogDescription>{t('taskCreate.description')}</DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label>{t('taskCreate.taskType')}</Label>
            <div className="grid grid-cols-2 gap-2">
              {(['agent', 'terminal'] as const).map((type) => (
                <Button
                  key={type}
                  type="button"
                  variant="outline"
                  onClick={() => setTaskType(type)}
                  aria-pressed={taskType === type}
                  className={`h-auto flex-col items-start gap-0.5 whitespace-normal px-3 py-2 text-left text-sm font-normal ${typeButtonClass(taskType === type)}`}
                >
                  <span className="font-medium">
                    {t(type === 'agent' ? 'taskCreate.typeAgent' : 'taskCreate.typeTerminal')}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {t(type === 'agent' ? 'taskCreate.typeAgentHint' : 'taskCreate.typeTerminalHint')}
                  </span>
                </Button>
              ))}
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="bot-task-title">{t('taskCreate.titleLabel')}</Label>
            <Input
              id="bot-task-title"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder={t('taskCreate.titlePlaceholder')}
              required
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="bot-task-project">{t('taskCreate.project')}</Label>
            <Select
              value={projectId}
              onValueChange={setProjectId}
              disabled={taskType === 'terminal' && sandbox}
            >
              <SelectTrigger id="bot-task-project">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="auto">{t('taskCreate.projectAuto')}</SelectItem>
                {projectOptions.map((p) => (
                  <SelectItem key={p.id} value={String(p.id)}>
                    {p.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {projectOptions.length === 0 && (
              <p className="text-xs text-muted-foreground">{t('taskCreate.noProjectAvailable')}</p>
            )}
          </div>

          {taskType === 'terminal' && selectedProject === null && (
            <label className="flex cursor-pointer items-center gap-2 text-sm">
              <Checkbox checked={sandbox} onCheckedChange={(v) => setSandbox(v === true)} />
              {t('taskCreate.sandbox')}
            </label>
          )}

          {needsProject && (
            <p className="text-xs text-destructive-text">{t('taskCreate.clarification')}</p>
          )}

          <div className="flex flex-col gap-1.5">
            <Label>{t('taskCreate.dependenciesLabel')}</Label>
            {dependencyOptions.length === 0 ? (
              <p
                className="text-xs text-muted-foreground"
                data-testid="create-task-dependencies-empty"
              >
                {t('taskCreate.dependenciesEmpty')}
              </p>
            ) : (
              <div
                className="flex max-h-40 flex-col gap-1 overflow-y-auto rounded-md border border-warm-border bg-warm-surface p-1.5"
                data-testid="create-task-dependencies"
              >
                {dependencyOptions.map((task) => (
                  <label
                    key={task.id}
                    className="flex cursor-pointer items-center gap-2 rounded px-1 py-0.5 text-xs hover:bg-warm-muted"
                  >
                    <Checkbox
                      checked={dependsOn.includes(task.id)}
                      onCheckedChange={(v) => toggleDependency(task.id, v === true)}
                      data-testid={`create-task-dependency-${task.id}`}
                    />
                    <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
                      #{task.id}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-foreground">{task.title}</span>
                    <BotTaskStatusBadge status={task.status} />
                  </label>
                ))}
              </div>
            )}
            <p className="text-xs text-muted-foreground">{t('taskCreate.dependenciesHint')}</p>
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="bot-task-description">{t('taskCreate.descriptionLabel')}</Label>
            <Textarea
              id="bot-task-description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t('taskCreate.descriptionPlaceholder')}
              rows={3}
            />
          </div>

          <div className="flex flex-col gap-2" data-testid="create-task-scene-section">
            <Label>{t('taskCreate.sceneLabel')}</Label>
            <div
              role="group"
              aria-label={t('taskCreate.sceneLabel')}
              className="grid grid-cols-2 gap-2"
            >
              {(['auto', 'manual'] as const).map((mode) => (
                <Button
                  key={mode}
                  type="button"
                  variant="outline"
                  data-testid={`task-scene-mode-${mode}`}
                  aria-pressed={sceneMode === mode}
                  onClick={() => setSceneMode(mode)}
                  className={`h-auto flex-col items-start gap-0.5 whitespace-normal px-3 py-2 text-left text-sm font-normal ${typeButtonClass(sceneMode === mode)}`}
                >
                  <span className="font-medium">
                    {t(mode === 'auto' ? 'taskCreate.sceneModeAuto' : 'taskCreate.sceneModeManual')}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {t(mode === 'auto' ? 'taskCreate.sceneModeAutoHint' : 'taskCreate.sceneModeManualHint')}
                  </span>
                </Button>
              ))}
            </div>

            {sceneMode === 'auto' ? (
              <div
                className="flex flex-col gap-1.5 rounded-md border border-warm-border bg-warm-surface p-2"
                data-testid="task-scene-preview"
              >
                {previewLoading ? (
                  <p
                    className="flex items-center gap-1.5 text-xs text-muted-foreground"
                    data-testid="task-scene-preview-loading"
                  >
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                    {t('taskCreate.scenePreviewLoading')}
                  </p>
                ) : previewError ? (
                  <p
                    className="text-xs text-muted-foreground"
                    data-testid="task-scene-preview-fallback"
                  >
                    {t('taskCreate.scenePreviewFallback')}
                  </p>
                ) : previewItems.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {previewItems.map((item) => (
                      <PreviewSceneChip key={item.scene_id} item={item} />
                    ))}
                  </div>
                ) : (
                  <p
                    className="text-xs text-muted-foreground"
                    data-testid="task-scene-preview-empty"
                  >
                    {t('taskCreate.scenePreviewEmpty')}
                  </p>
                )}
              </div>
            ) : (
              <div className="flex flex-col gap-1.5" data-testid="task-scene-manual">
                <Input
                  value={sceneSearch}
                  onChange={(e) => setSceneSearch(e.target.value)}
                  placeholder={t('taskCreate.sceneSearchPlaceholder')}
                  aria-label={t('taskCreate.sceneSearchPlaceholder')}
                />
                {scenesLoading ? (
                  <p
                    className="flex items-center gap-1.5 text-xs text-muted-foreground"
                    data-testid="task-scene-list-loading"
                  >
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                    {t('taskCreate.sceneListLoading')}
                  </p>
                ) : scenesError ? (
                  <p className="text-xs text-muted-foreground" data-testid="task-scene-list-failed">
                    {t('taskCreate.sceneListFailed')}
                  </p>
                ) : filteredScenes.length === 0 ? (
                  <p className="text-xs text-muted-foreground" data-testid="task-scene-list-empty">
                    {t(sceneSearch.trim() ? 'taskCreate.sceneListNoMatch' : 'taskCreate.sceneListEmpty')}
                  </p>
                ) : (
                  <div
                    className="flex max-h-40 flex-col gap-1 overflow-y-auto rounded-md border border-warm-border bg-warm-surface p-1.5"
                    data-testid="task-scene-list"
                  >
                    {filteredScenes.map((scene) => (
                      <label
                        key={scene.id}
                        className="flex cursor-pointer items-start gap-2 rounded px-1 py-0.5 text-xs hover:bg-warm-muted"
                      >
                        <Checkbox
                          checked={selectedSceneIds.includes(scene.id)}
                          onCheckedChange={(v) => toggleScene(scene.id, v === true)}
                          data-testid={`task-scene-option-${scene.id}`}
                        />
                        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                          <span className="truncate font-medium text-foreground">
                            {scene.display_name}
                          </span>
                          {scene.description && (
                            <span className="line-clamp-2 text-[11px] leading-snug text-muted-foreground">
                              {scene.description}
                            </span>
                          )}
                        </span>
                      </label>
                    ))}
                  </div>
                )}
                <p className="text-[11px] text-muted-foreground" data-testid="task-scene-manual-hint">
                  {t('taskCreate.sceneSelectedCount', { count: selectedSceneIds.length })} ·{' '}
                  {t('taskCreate.sceneManualProjectDefaultNote')}
                </p>
              </div>
            )}
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={createTask.isPending}
            >
              {t('common:actions.cancel')}
            </Button>
            <Button type="submit" disabled={!canSubmit}>
              {createTask.isPending && <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />}
              {t('taskCreate.submit')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function PreviewSceneChip({ item }: { item: TaskSceneSelectionItem }) {
  const { t } = useTranslation('bots');
  const percent = taskSceneConfidencePercent(item.confidence);
  const tooltip = taskSceneItemTooltip(item, t);
  return (
    <span
      className="inline-flex max-w-full items-center gap-1 rounded-md border border-warm-border bg-warm-muted px-2 py-1 text-xs"
      data-testid={`task-scene-preview-item-${item.scene_id}`}
      title={tooltip}
      aria-label={`${taskSceneItemLabel(item)} · ${t(taskSceneSourceLabelKey(item.source))} · ${tooltip}`}
    >
      <span className="truncate font-medium text-foreground">{taskSceneItemLabel(item)}</span>
      <span className="shrink-0 rounded bg-background px-1 py-px text-[10px] font-medium text-muted-foreground">
        {t(taskSceneSourceLabelKey(item.source))}
      </span>
      {percent !== null && (
        <span className="shrink-0 text-[10px] tabular-nums text-muted-foreground">{percent}%</span>
      )}
    </span>
  );
}
