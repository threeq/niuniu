import { useMemo, useState } from 'react';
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
import { useBotProjects, useBotTasks, useCreateBotTask } from '@/lib/hooks/use-bots';
import { BotTaskStatusBadge } from './bot-badge';
import type { Bot } from '@/types/bot';
import type { Session, SessionKind } from '@/types/api';

interface CreateBotTaskDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bot: Bot;
  initialType?: SessionKind;
  onCreated?: (task: Session) => void;
}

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

  const selectedProject = projectId === 'auto' ? null : Number(projectId);
  const needsProject = taskType === 'agent' && selectedProject === null && !bot.default_project_id;
  const canSubmit = !!title.trim() && !needsProject && !createTask.isPending;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    try {
      const task = await createTask.mutateAsync({
        task_type: taskType,
        title: title.trim(),
        project_id: selectedProject ?? undefined,
        sandbox: taskType === 'terminal' && sandbox && selectedProject === null ? true : undefined,
        metadata: description.trim() ? { description: description.trim() } : undefined,
        depends_on: dependsOn.length > 0 ? dependsOn : undefined,
      });
      toast.success(t('taskCreate.success'));
      setDependsOn([]);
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
