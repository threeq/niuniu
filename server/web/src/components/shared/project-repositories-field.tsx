import { useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Loader2, Plus, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { ScrollArea } from '@/components/ui/scroll-area';
import type { Repository } from '@/types/api';
import { detectRepositoryAddressType, deriveRepositoryName } from '@/lib/repository-address';
import type { NewRepositoryDraft, RepositorySelection } from '@/lib/project-repositories';

let draftSeq = 0;

interface ProjectRepositoriesFieldProps {
  repositories: Repository[];
  isLoading?: boolean;
  value: RepositorySelection;
  onChange: (next: RepositorySelection) => void;
  disabled?: boolean;
}

/**
 * Shared picker used by project creation dialogs: choose from existing
 * repositories and/or stage new ones (local path or remote URL). The parent
 * owns the selection state and performs creation + linking on submit.
 */
export function ProjectRepositoriesField({
  repositories,
  isLoading = false,
  value,
  onChange,
  disabled = false,
}: ProjectRepositoriesFieldProps) {
  const { t: tProjects } = useTranslation('projects');
  const { t: tRepos } = useTranslation('repositories');
  const { t: tCommon } = useTranslation('common');
  const baseId = useId();

  const [adding, setAdding] = useState(false);
  const [address, setAddress] = useState('');
  const [name, setName] = useState('');
  const [autoInit, setAutoInit] = useState(true);

  const detectedType = useMemo(() => detectRepositoryAddressType(address), [address]);
  const isRemote = detectedType === 'remote';
  const derivedName = useMemo(() => deriveRepositoryName(address, detectedType), [address, detectedType]);

  const resetAddForm = () => {
    setAddress('');
    setName('');
    setAutoInit(true);
    setAdding(false);
  };

  const handleAddDraft = () => {
    const trimmed = address.trim();
    if (!trimmed || disabled) return;
    const draft: NewRepositoryDraft = {
      id: `repo-draft-${++draftSeq}`,
      address: trimmed,
      name: name.trim() || deriveRepositoryName(trimmed, detectedType),
      autoInit,
      isRemote,
    };
    onChange({ ...value, newRepos: [...value.newRepos, draft] });
    resetAddForm();
  };

  const handleRemoveDraft = (draftId: string) => {
    onChange({ ...value, newRepos: value.newRepos.filter((r) => r.id !== draftId) });
  };

  const toggleExisting = (repoId: number, checked: boolean) => {
    const nextIds = checked
      ? [...value.existingIds.filter((id) => id !== repoId), repoId]
      : value.existingIds.filter((id) => id !== repoId);
    onChange({ ...value, existingIds: nextIds });
  };

  const handleInputKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      handleAddDraft();
    }
  };

  return (
    <div className="grid gap-2">
      <div className="text-sm font-medium">{tProjects('projectRepos.label')}</div>
      <p className="text-xs text-muted-foreground">{tProjects('projectRepos.hint')}</p>

      {isLoading ? (
        <div className="flex items-center gap-2 text-xs text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
          {tProjects('projectRepos.loading')}
        </div>
      ) : repositories.length === 0 ? (
        <p className="text-xs text-muted-foreground">{tProjects('projectRepos.noExisting')}</p>
      ) : (
        <ScrollArea className="h-32 w-full rounded-md border border-border">
          <div className="flex flex-col gap-1 p-1">
            {repositories.map((repo) => {
              const checkboxId = `${baseId}-repo-${repo.id}`;
              return (
                <div
                  key={repo.id}
                  className="flex items-center gap-2 rounded px-2 py-1.5 text-sm hover:bg-muted/50"
                >
                  <Checkbox
                    id={checkboxId}
                    checked={value.existingIds.includes(repo.id)}
                    onCheckedChange={(checked) => toggleExisting(repo.id, checked === true)}
                    disabled={disabled}
                  />
                  <label
                    htmlFor={checkboxId}
                    className="min-w-0 flex-1 truncate cursor-pointer"
                    title={repo.git_remote || repo.path}
                  >
                    {repo.name}
                  </label>
                  <span className="hidden max-w-xs shrink-0 truncate text-xs text-muted-foreground sm:inline">
                    {repo.path}
                  </span>
                </div>
              );
            })}
          </div>
        </ScrollArea>
      )}

      {value.newRepos.length > 0 && (
        <div className="flex flex-col gap-1">
          {value.newRepos.map((draft) => (
            <div
              key={draft.id}
              className="flex items-center justify-between gap-2 rounded-md border border-border px-2 py-1.5 text-sm"
            >
              <div className="flex min-w-0 items-center gap-2">
                <span className="truncate">{draft.name || draft.address}</span>
                <span className="shrink-0 rounded-full border bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">
                  {draft.isRemote
                    ? tRepos('dialogs.create.detectedRemote')
                    : tRepos('dialogs.create.detectedLocal')}
                </span>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-7 w-7 shrink-0"
                onClick={() => handleRemoveDraft(draft.id)}
                disabled={disabled}
                aria-label={tProjects('projectRepos.removeNew')}
                title={tProjects('projectRepos.removeNew')}
              >
                <X className="h-3.5 w-3.5" />
              </Button>
            </div>
          ))}
        </div>
      )}

      {adding ? (
        <div className="grid gap-3 rounded-md border border-border p-3">
          <div className="grid gap-2">
            <label htmlFor={`${baseId}-new-address`} className="text-sm font-medium">
              {tProjects('projectRepos.addressLabel')} <span className="text-destructive">*</span>
            </label>
            <Input
              id={`${baseId}-new-address`}
              value={address}
              onChange={(e) => setAddress(e.target.value)}
              onKeyDown={handleInputKeyDown}
              placeholder={tProjects('projectRepos.addressPlaceholder')}
              disabled={disabled}
            />
            <div className="flex items-center gap-2">
              <span className="rounded-full border bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">
                {isRemote ? tRepos('dialogs.create.detectedRemote') : tRepos('dialogs.create.detectedLocal')}
              </span>
              <span className="text-xs text-muted-foreground">
                {isRemote
                  ? tRepos('dialogs.create.detectedRemoteHint')
                  : tRepos('dialogs.create.detectedLocalHint')}
              </span>
            </div>
          </div>
          <div className="grid gap-2">
            <label htmlFor={`${baseId}-new-name`} className="text-sm font-medium">
              {tProjects('projectRepos.nameLabel')}
            </label>
            <Input
              id={`${baseId}-new-name`}
              value={name}
              onChange={(e) => setName(e.target.value)}
              onKeyDown={handleInputKeyDown}
              placeholder={
                derivedName ||
                (isRemote
                  ? tRepos('dialogs.create.namePlaceholderRemote')
                  : tRepos('dialogs.create.namePlaceholderLocal'))
              }
              disabled={disabled}
            />
          </div>
          {!isRemote && (
            <div className="flex items-center gap-2">
              <Checkbox
                id={`${baseId}-new-auto-init`}
                checked={autoInit}
                onCheckedChange={(checked) => setAutoInit(checked === true)}
                disabled={disabled}
              />
              <label htmlFor={`${baseId}-new-auto-init`} className="text-sm font-medium cursor-pointer">
                {tRepos('dialogs.create.autoInit')}
              </label>
            </div>
          )}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" size="sm" onClick={resetAddForm} disabled={disabled}>
              {tCommon('actions.cancel')}
            </Button>
            <Button
              type="button"
              size="sm"
              onClick={handleAddDraft}
              disabled={disabled || !address.trim()}
            >
              {tProjects('projectRepos.add')}
            </Button>
          </div>
        </div>
      ) : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="w-fit"
          onClick={() => setAdding(true)}
          disabled={disabled}
        >
          <Plus className="mr-1 h-4 w-4" />
          {tProjects('projectRepos.addNew')}
        </Button>
      )}
    </div>
  );
}
