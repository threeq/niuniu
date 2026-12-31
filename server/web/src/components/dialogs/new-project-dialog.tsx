import { useState, useEffect, useId } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { Loader2 } from 'lucide-react';
import { ApiError, sceneApi } from '@/lib/api';
import { useAuthStore } from '@/stores/auth-store';
import { OwnerPicker } from '@/components/shared/owner-picker';
import { ProjectRepositoriesField } from '@/components/shared/project-repositories-field';
import type { OwnerRef } from '@/types/org';
import type { Project } from '@/types/api';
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
import { Checkbox } from '@/components/ui/checkbox';
import { ScrollArea } from '@/components/ui/scroll-area';
import { DEFAULT_CLI_TYPE, type CliType } from '@/lib/cli-types';
import { useAvailableCliTypes } from '@/lib/hooks/use-cli-availability';
import {
  createProjectWithRepositories,
  emptyRepositorySelection,
  formatRepositoryFailure,
  useSelectableRepositories,
  type RepositorySelection,
} from '@/lib/project-repositories';

interface NewProjectDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (project: Project) => void;
}

export function NewProjectDialog({ open, onOpenChange, onCreated }: NewProjectDialogProps) {
  const { t } = useTranslation('projects');
  const { t: tRepos } = useTranslation('repositories');
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  // Project default agent CLI — pre-selected when creating workspaces under this
  // project. Default Claude.
  const [defaultCliType, setDefaultCliType] = useState<CliType>(DEFAULT_CLI_TYPE);
  const availableCliTypes = useAvailableCliTypes();
  // A selected engine that is not installed here must not linger invisibly.
  useEffect(() => {
    if (!availableCliTypes.includes(defaultCliType)) {
      setDefaultCliType(availableCliTypes[0] ?? DEFAULT_CLI_TYPE);
    }
  }, [availableCliTypes, defaultCliType]);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const currentUser = useAuthStore((s) => s.user);
  const userId = currentUser?.id ?? 0;
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: userId });
  const [repoSelection, setRepoSelection] = useState<RepositorySelection>(() => emptyRepositorySelection());
  const [selectedSceneIds, setSelectedSceneIds] = useState<number[]>([]);
  const baseId = useId();
  const queryClient = useQueryClient();
  const { data: selectableRepos = [], isLoading: reposLoading } = useSelectableRepositories(owner, open);
  const {
    data: scenes = [],
    isLoading: scenesLoading,
    isError: scenesError,
  } = useQuery({
    queryKey: ['scenes'],
    queryFn: () => sceneApi.list(),
    enabled: open,
  });

  const toggleScene = (sceneId: number, checked: boolean) => {
    setSelectedSceneIds((prev) =>
      checked
        ? [...prev.filter((id) => id !== sceneId), sceneId]
        : prev.filter((id) => id !== sceneId),
    );
  };

  const handleOwnerChange = (next: OwnerRef) => {
    setOwner(next);
    setRepoSelection((prev) => ({ existingIds: [], newRepos: prev.newRepos }));
  };

  const resetForm = () => {
    setName('');
    setDescription('');
    setDefaultCliType(DEFAULT_CLI_TYPE);
    setOwner({ type: 'user', id: userId });
    setRepoSelection(emptyRepositorySelection());
    setSelectedSceneIds([]);
    setError(null);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;

    setIsSubmitting(true);
    setError(null);
    try {
      // Personal-edition note: when the SPA can't resolve a real caller id
      // (no token + no /api/auth/me bootstrap), `userId` falls back to 0.
      // Sending `owner: {type:'user', id:0}` makes EnsureOwnerWritable reject
      // because 0 != the IdentityResolver-supplied caller id. The helper omits
      // `owner` (and lets the handler default to the caller) when id <= 0.
      const { project, failures } = await createProjectWithRepositories({
        project: {
          name,
          description,
          ...(owner.id > 0 ? { owner } : {}),
          ...(defaultCliType !== DEFAULT_CLI_TYPE ? { default_cli_type: defaultCliType } : {}),
          ...(selectedSceneIds.length > 0 ? { scene_ids: selectedSceneIds } : {}),
        },
        selection: repoSelection,
        repositories: selectableRepos,
        owner,
      });
      queryClient.invalidateQueries({ queryKey: ['projects'] });
      queryClient.invalidateQueries({ queryKey: ['repositories'] });
      queryClient.invalidateQueries({ queryKey: ['project-repos', String(project.id)] });
      if (failures.length > 0) {
        const details = failures
          .map((f) => `${f.name}: ${formatRepositoryFailure(f, tRepos)}`)
          .join('\n');
        toast.warning(t('projectRepos.partialFailure', { details }));
      }
      resetForm();
      onOpenChange(false);
      onCreated?.(project);
    } catch (err) {
      console.error('Failed to create project:', err);
      // Surface a clear, localized message. A duplicate name carries the stable
      // PROJECT_NAME_TAKEN code — name the conflicting project so the user knows
      // exactly which name clashed (the user is the owner, so it's one of theirs).
      if (err instanceof ApiError && err.code === 'PROJECT_NAME_TAKEN') {
        setError(t('newProject.nameExists', { name: name.trim() }));
      } else {
        setError(t('newProject.createFailed'));
      }
    } finally {
      setIsSubmitting(false);
    }
  };

  const handleOpenChange = (newOpen: boolean) => {
    if (!newOpen) {
      resetForm();
    }
    onOpenChange(newOpen);
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t('newProject.title')}</DialogTitle>
          <DialogDescription>
            {t('newProject.description')}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit}>
          <div className="grid gap-4 py-4">
            <OwnerPicker value={owner} onChange={handleOwnerChange} userId={userId} />
            <div className="grid gap-2">
              <label htmlFor="new-project-name" className="text-sm font-medium">
                {t('newProject.nameLabel')} <span className="text-destructive">*</span>
              </label>
              <Input
                id="new-project-name"
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  if (error) setError(null);
                }}
                placeholder={t('newProject.namePlaceholder')}
                disabled={isSubmitting}
              />
            </div>
            <div className="grid gap-2">
              <label htmlFor="new-project-description" className="text-sm font-medium">
                {t('newProject.descriptionLabel')}
              </label>
              <Input
                id="new-project-description"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder={t('newProject.descriptionPlaceholder')}
                disabled={isSubmitting}
              />
            </div>
            <div className="grid gap-2">
              <label htmlFor="new-project-default-agent" className="text-sm font-medium">
                {t('newProject.defaultAgentLabel')}
              </label>
              <select
                id="new-project-default-agent"
                value={defaultCliType}
                onChange={(e) => setDefaultCliType(e.target.value as CliType)}
                disabled={isSubmitting}
                className="h-9 rounded-md border border-input bg-background px-3 py-1 text-sm"
              >
                {availableCliTypes.map((opt) => (
                  <option key={opt} value={opt}>{t(`cliType.${opt}`)}</option>
                ))}
              </select>
            </div>
            <div className="grid gap-2">
              <div className="text-sm font-medium">{t('newProject.defaultScenesLabel')}</div>
              <p className="text-xs text-muted-foreground">{t('newProject.defaultScenesHint')}</p>
              {scenesLoading ? (
                <div className="flex items-center gap-2 text-xs text-muted-foreground">
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  {t('newProject.defaultScenesLoading')}
                </div>
              ) : scenesError ? (
                <p role="status" className="text-xs text-destructive">
                  {t('newProject.defaultScenesLoadFailed')}
                </p>
              ) : scenes.length === 0 ? (
                <p className="text-xs text-muted-foreground">{t('newProject.defaultScenesEmpty')}</p>
              ) : (
                <ScrollArea className="h-32 w-full rounded-md border border-border">
                  <div className="flex flex-col gap-1 p-1">
                    {scenes.map((scene) => {
                      const checkboxId = `${baseId}-scene-${scene.id}`;
                      return (
                        <div
                          key={scene.id}
                          className="flex items-center gap-2 rounded px-2 py-1.5 text-sm hover:bg-muted/50"
                        >
                          <Checkbox
                            id={checkboxId}
                            checked={selectedSceneIds.includes(scene.id)}
                            onCheckedChange={(checked) => toggleScene(scene.id, checked === true)}
                            disabled={isSubmitting}
                          />
                          <label
                            htmlFor={checkboxId}
                            className="min-w-0 flex-1 truncate cursor-pointer"
                            title={scene.description || scene.slug}
                          >
                            {scene.display_name}
                          </label>
                          <span className="hidden max-w-xs shrink-0 truncate text-xs text-muted-foreground sm:inline">
                            {scene.slug}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                </ScrollArea>
              )}
            </div>
            <ProjectRepositoriesField
              repositories={selectableRepos}
              isLoading={reposLoading}
              value={repoSelection}
              onChange={setRepoSelection}
              disabled={isSubmitting}
            />
          </div>
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => handleOpenChange(false)}
              disabled={isSubmitting}
            >
              {t('newProject.cancel')}
            </Button>
            <Button type="submit" disabled={isSubmitting || !name.trim()}>
              {isSubmitting ? t('newProject.creating') : t('newProject.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
