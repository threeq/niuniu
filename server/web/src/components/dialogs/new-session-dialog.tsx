import { useState, useEffect, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Package } from 'lucide-react';
import { api, ApiError } from '@/lib/api';
import type { Project } from '@/types/api';
import type { OwnerRef } from '@/types/org';
import { useAuthStore } from '@/stores/auth-store';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { ProjectRepositoriesField } from '@/components/shared/project-repositories-field';
import { DEFAULT_CLI_TYPE, cliTypeForArrowKey, isCliType, type CliType } from '@/lib/cli-types';
import { useAvailableCliTypes } from '@/lib/hooks/use-cli-availability';
import {
  createProjectWithRepositories,
  emptyRepositorySelection,
  formatRepositoryFailure,
  useSelectableRepositories,
  type RepositorySelection,
} from '@/lib/project-repositories';
import { toast } from 'sonner';

const NEW_PROJECT_VALUE = '__new__';

interface NewSessionDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  defaultSessionName?: string;
  /** Preselects a project when opened from a project header shortcut. */
  defaultProjectId?: string;
  /** Called after a successful create with the new session id. */
  onCreated?: (sessionId: string) => void;
}

/**
 * Create-session dialog (unified Session model). A session is bound to a
 * project (or Bot), inherits the project's default repositories/scenes/provider
 * server-side, and the user still chooses the agent CLI.
 */
export function NewSessionDialog({ open, onOpenChange, defaultSessionName, defaultProjectId, onCreated }: NewSessionDialogProps) {
  const { t } = useTranslation('sessions');
  const { t: tProjects } = useTranslation('projects');
  const { t: tRepos } = useTranslation('repositories');
  const [projectId, setProjectId] = useState<string>(defaultProjectId || '');
  const [creatingProject, setCreatingProject] = useState(false);
  const [newProjectName, setNewProjectName] = useState('');
  const [repoSelection, setRepoSelection] = useState<RepositorySelection>(() => emptyRepositorySelection());
  const [sessionName, setSessionName] = useState(defaultSessionName || '');
  const [cliType, setCliType] = useState<CliType>(DEFAULT_CLI_TYPE);
  const availableCliTypes = useAvailableCliTypes();
  useEffect(() => {
    if (!availableCliTypes.includes(cliType)) {
      setCliType(availableCliTypes[0] ?? DEFAULT_CLI_TYPE);
    }
  }, [availableCliTypes, cliType]);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const queryClient = useQueryClient();
  const currentUser = useAuthStore((s) => s.user);
  const userId = currentUser?.id ?? 0;
  const newProjectOwner = useMemo<OwnerRef | undefined>(
    () => (userId > 0 ? { type: 'user', id: userId } : undefined),
    [userId],
  );
  const { data: selectableRepos = [], isLoading: reposLoading } = useSelectableRepositories(
    newProjectOwner,
    open && creatingProject,
  );

  const { data: projects = [] } = useQuery({
    queryKey: ['projects', 'active'],
    queryFn: () => api.get<Project[]>('/projects', { params: { status: 'active' } }),
    enabled: open,
  });

  const { data: projectDefaults } = useQuery({
    queryKey: ['session-project-defaults', projectId],
    queryFn: () => api.getProjectSessionDefaults(projectId),
    enabled: open && !!projectId,
    staleTime: Infinity,
  });

  useEffect(() => {
    if (!open || !projectId) return;
    const def = projectDefaults?.default_cli_type;
    if (def && isCliType(def)) setCliType(def);
  }, [open, projectId, projectDefaults?.default_cli_type]);

  // Opened from a project header shortcut: land on that project directly.
  useEffect(() => {
    if (open && defaultProjectId) setProjectId(defaultProjectId);
  }, [open, defaultProjectId]);

  useEffect(() => {
    if (!open) {
      setProjectId(defaultProjectId || '');
      setCreatingProject(false);
      setNewProjectName('');
      setRepoSelection(emptyRepositorySelection());
      setSessionName(defaultSessionName || '');
      setCliType(DEFAULT_CLI_TYPE);
    }
  }, [open, defaultSessionName, defaultProjectId]);

  const handleProjectSelectChange = (value: string) => {
    if (value === NEW_PROJECT_VALUE) {
      setCreatingProject(true);
      setProjectId('');
      return;
    }
    setCreatingProject(false);
    setNewProjectName('');
    setRepoSelection(emptyRepositorySelection());
    setProjectId(value);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!projectId && !creatingProject) {
      toast.warning(t('dialogs.newWorkspace.projectRequired'));
      return;
    }
    if (creatingProject && !newProjectName.trim()) {
      toast.warning(t('dialogs.newWorkspace.newProjectNameRequired'));
      return;
    }
    if (!sessionName.trim()) {
      toast.warning(t('dialogs.newWorkspace.nameRequired'));
      return;
    }
    setIsSubmitting(true);
    let resolvedProjectId = projectId;
    try {
      if (creatingProject) {
        let created;
        try {
          created = await createProjectWithRepositories({
            project: {
              name: newProjectName.trim(),
              ...(cliType !== DEFAULT_CLI_TYPE ? { default_cli_type: cliType } : {}),
              ...(newProjectOwner ? { owner: newProjectOwner } : {}),
            },
            selection: repoSelection,
            repositories: selectableRepos,
            owner: newProjectOwner,
          });
        } catch (err) {
          if (err instanceof ApiError && err.code === 'PROJECT_NAME_TAKEN') {
            toast.error(tProjects('newProject.nameExists', { name: newProjectName.trim() }));
          } else {
            console.error('Failed to create project:', err);
            toast.error(t('dialogs.newWorkspace.createProjectFailed'));
          }
          return;
        }
        resolvedProjectId = String(created.project.id);
        queryClient.setQueryData<Project[]>(['projects', 'active'], (prev) =>
          prev && prev.some((p) => p.id === created.project.id) ? prev : [...(prev ?? []), created.project],
        );
        queryClient.invalidateQueries({ queryKey: ['projects'] });
        queryClient.invalidateQueries({ queryKey: ['repositories'] });
        queryClient.invalidateQueries({ queryKey: ['project-repos', resolvedProjectId] });
        if (created.failures.length > 0) {
          const details = created.failures
            .map((f) => `${f.name}: ${formatRepositoryFailure(f, tRepos)}`)
            .join('\n');
          toast.warning(tProjects('projectRepos.partialFailure', { details }));
        }
        setCreatingProject(false);
        setNewProjectName('');
        setRepoSelection(emptyRepositorySelection());
        setProjectId(resolvedProjectId);
      }

      const result = await api.createSession({
        title: sessionName.trim(),
        project_id: Number(resolvedProjectId),
        cli_type: cliType,
        repos: [],
      });
      queryClient.invalidateQueries({ queryKey: ['sessions'] });
      queryClient.invalidateQueries({ queryKey: ['project-sessions'] });
      queryClient.invalidateQueries({ queryKey: ['projects'] });
      if (result.errors && result.errors.length > 0) {
        const lines = result.errors.map((e) => `repo#${e.repository_id}: ${e.error}`);
        toast.warning(t('dialogs.newWorkspace.partialSuccess', { lines: lines.join('\n') }));
      }
      onOpenChange(false);
      onCreated?.(String(result.session.id));
    } catch (error) {
      console.error('Failed to create session:', error);
      toast.error(t('dialogs.newWorkspace.createFailed'));
    } finally {
      setIsSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[600px] max-h-[85vh]">
        <DialogHeader>
          <DialogTitle>{t('dialogs.newWorkspace.title')}</DialogTitle>
          <DialogDescription>{t('dialogs.newWorkspace.description')}</DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit}>
          <div className="grid gap-4 py-4">
            <div className="grid gap-2">
              <Label id="cliTypeLabel" className="text-sm font-medium">
                {t('dialogs.newWorkspace.cliType.label')}
              </Label>
              <div
                role="radiogroup"
                aria-labelledby="cliTypeLabel"
                className="grid grid-cols-3 gap-2"
                onKeyDown={(e) => {
                  const next = cliTypeForArrowKey(cliType, e.key, availableCliTypes);
                  if (!next) return;
                  e.preventDefault();
                  setCliType(next);
                }}
              >
                {availableCliTypes.map((opt) => (
                  <Button
                    key={opt}
                    type="button"
                    role="radio"
                    aria-checked={cliType === opt}
                    tabIndex={cliType === opt ? 0 : -1}
                    variant={cliType === opt ? 'default' : 'outline'}
                    size="sm"
                    onClick={() => setCliType(opt)}
                    disabled={isSubmitting}
                    className="w-full min-w-0 truncate"
                  >
                    {t(`dialogs.newWorkspace.cliType.${opt}`)}
                  </Button>
                ))}
              </div>
              <p className="text-xs text-muted-foreground">
                {t(`dialogs.newWorkspace.cliType.${cliType}Hint`)}
              </p>
            </div>

            <div className="grid gap-2">
              <label htmlFor="projectSelect" className="text-sm font-medium">
                {t('dialogs.newWorkspace.project')}
              </label>
              <select
                id="projectSelect"
                value={creatingProject ? NEW_PROJECT_VALUE : projectId}
                onChange={(e) => handleProjectSelectChange(e.target.value)}
                disabled={isSubmitting}
                className="h-9 rounded-md border border-input bg-background px-3 py-1 text-sm ring-offset-background focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50"
              >
                <option value="">
                  {projects.length === 0
                    ? t('dialogs.newWorkspace.noProject')
                    : t('dialogs.newWorkspace.selectProject')}
                </option>
                {projects.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
                <option value={NEW_PROJECT_VALUE}>
                  {t('dialogs.newWorkspace.createNewProject')}
                </option>
              </select>
            </div>

            {creatingProject && (
              <div className="grid gap-3 rounded-md border border-border p-3">
                <div className="grid gap-2">
                  <label htmlFor="newProjectName" className="text-sm font-medium">
                    {t('dialogs.newWorkspace.newProjectName')} <span className="text-destructive">*</span>
                  </label>
                  <Input
                    id="newProjectName"
                    value={newProjectName}
                    onChange={(e) => setNewProjectName(e.target.value)}
                    placeholder={t('dialogs.newWorkspace.newProjectNamePlaceholder')}
                    disabled={isSubmitting}
                  />
                </div>
                <ProjectRepositoriesField
                  repositories={selectableRepos}
                  isLoading={reposLoading}
                  value={repoSelection}
                  onChange={setRepoSelection}
                  disabled={isSubmitting}
                />
                <p className="text-xs text-muted-foreground">
                  {t('dialogs.newWorkspace.newProjectHint')}
                </p>
              </div>
            )}

            <div className="grid gap-2">
              <label htmlFor="sessionName" className="text-sm font-medium">
                {t('dialogs.newWorkspace.name')}
              </label>
              <Input
                id="sessionName"
                value={sessionName}
                onChange={(e) => setSessionName(e.target.value)}
                placeholder={t('dialogs.newWorkspace.namePlaceholder')}
                disabled={isSubmitting}
              />
            </div>

            {projectId && (
              <div className="rounded-md border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
                <div className="flex items-center gap-1.5 font-medium text-foreground">
                  <Package className="h-3.5 w-3.5" />
                  {t('dialogs.newWorkspace.inheritTitle')}
                </div>
                <div className="mt-1">
                  {projectDefaults === undefined
                    ? t('dialogs.newWorkspace.loadingDefaults')
                    : projectDefaults.repos.length === 0
                      ? t('dialogs.newWorkspace.inheritNoRepos')
                      : t('dialogs.newWorkspace.inheritRepos', {
                          count: projectDefaults.repos.length,
                          names: projectDefaults.repos.map((r) => r.repository.name).join(', '),
                        })}
                </div>
              </div>
            )}
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={isSubmitting}
            >
              {t('common:actions.cancel')}
            </Button>
            <Button type="submit" disabled={isSubmitting || (!projectId && !creatingProject)}>
              {isSubmitting ? t('dialogs.newWorkspace.submitting') : t('dialogs.newWorkspace.submit')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
