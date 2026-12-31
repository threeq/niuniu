import { useQuery } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { api, apiFetch } from '@/lib/api';
import type { Project, Repository } from '@/types/api';
import type { OwnerRef } from '@/types/org';
import { deriveRepositoryName, type RepositoryAddressType } from '@/lib/repository-address';

export interface NewRepositoryDraft {
  id: string;
  address: string;
  name: string;
  autoInit: boolean;
  isRemote: boolean;
}

export interface RepositorySelection {
  existingIds: number[];
  newRepos: NewRepositoryDraft[];
}

export function emptyRepositorySelection(): RepositorySelection {
  return { existingIds: [], newRepos: [] };
}

export interface RepositoryBindingFailure {
  name: string;
  error: string;
}

export interface CreateProjectWithRepositoriesInput {
  project: {
    name: string;
    description?: string;
    owner?: OwnerRef;
    scene_ids?: number[];
    default_cli_type?: string;
  };
  selection: RepositorySelection;
  repositories: Repository[];
  owner?: OwnerRef;
}

export interface CreateProjectWithRepositoriesResult {
  project: Project;
  failures: RepositoryBindingFailure[];
}

function ownerFilter(owner?: OwnerRef): { type: 'user' | 'org'; id?: number; slug?: string } | undefined {
  if (!owner || owner.id <= 0) return undefined;
  return owner.type === 'org'
    ? { type: 'org', id: owner.id, slug: owner.slug }
    : { type: 'user', id: owner.id };
}

/** Repositories available to link to a project owned by `owner`. */
export function useSelectableRepositories(owner: OwnerRef | undefined, enabled: boolean) {
  const filter = ownerFilter(owner);
  return useQuery({
    queryKey: ['repositories', 'selectable', filter?.type ?? 'all', filter?.id ?? '', filter?.slug ?? ''],
    queryFn: () => api.listRepositories(filter ? { owner: filter } : undefined),
    enabled,
  });
}

function errorMessage(error: unknown): string {
  if (error instanceof Error && error.message) return error.message;
  return typeof error === 'string' ? error : String(error);
}

/**
 * Create a project, then link the selected existing repositories and create +
 * link any new repositories. The project is created first so a name clash
 * fails before any repository is cloned/initialized. Repository failures are
 * collected rather than thrown, so the project still succeeds and the user can
 * fix individual links from project settings.
 */
export async function createProjectWithRepositories(
  input: CreateProjectWithRepositoriesInput,
): Promise<CreateProjectWithRepositoriesResult> {
  const { project: projectInput, selection, repositories, owner } = input;
  const body: Record<string, unknown> = { name: projectInput.name.trim() };
  if (projectInput.description !== undefined) body.description = projectInput.description;
  if (projectInput.owner && projectInput.owner.id > 0) body.owner = projectInput.owner;
  if (projectInput.scene_ids && projectInput.scene_ids.length > 0) body.scene_ids = projectInput.scene_ids;
  if (projectInput.default_cli_type) body.default_cli_type = projectInput.default_cli_type;

  const project = await apiFetch<Project>('/projects', {
    method: 'POST',
    body: JSON.stringify(body),
    suppressError: true,
  });

  const failures: RepositoryBindingFailure[] = [];
  const bindRepository = async (repo: Repository) => {
    try {
      await apiFetch(`/projects/${project.id}/repositories`, {
        method: 'POST',
        body: JSON.stringify({
          repository_id: repo.id,
          default_branch: repo.default_branch || 'main',
        }),
        suppressError: true,
      });
    } catch (err) {
      failures.push({ name: repo.name, error: errorMessage(err) });
    }
  };

  for (const repo of repositories) {
    if (!selection.existingIds.includes(repo.id)) continue;
    await bindRepository(repo);
  }

  for (const draft of selection.newRepos) {
    let repo: Repository;
    try {
      const repoBody: Parameters<typeof api.createRepository>[0] = {
        ...(draft.name.trim() ? { name: draft.name.trim() } : {}),
        ...(owner && owner.id > 0 ? { owner: { type: owner.type, id: owner.id } } : {}),
        ...(draft.isRemote
          ? { remote_url: draft.address.trim() }
          : { path: draft.address.trim(), auto_init: draft.autoInit }),
      };
      repo = await api.createRepository(repoBody);
    } catch (err) {
      const fallbackName =
        draft.name.trim() ||
        deriveRepositoryName(draft.address, (draft.isRemote ? 'remote' : 'local') as RepositoryAddressType) ||
        draft.address.trim();
      failures.push({ name: fallbackName, error: errorMessage(err) });
      continue;
    }
    await bindRepository(repo);
  }

  return { project, failures };
}

/** Map raw repository create/bind errors to a localized message. */
export function formatRepositoryFailure(failure: RepositoryBindingFailure, tRepos: TFunction): string {
  const raw = failure.error;
  if (!raw) return tRepos('dialogs.create.errorToast');
  if (raw.startsWith('GIT_IDENTITY_MISSING')) return tRepos('dialogs.create.errors.gitIdentityMissing');
  if (raw.startsWith('GIT_INITIAL_COMMIT_FAILED')) {
    const detail = raw.replace(/^GIT_INITIAL_COMMIT_FAILED:\s*/, '');
    return tRepos('dialogs.create.errors.initialCommitFailed', { detail });
  }
  if (raw.includes('CLONE_FAILED')) return tRepos('dialogs.create.errors.cloneFailed');
  if (raw.includes('NOT_A_GIT_REPO')) return tRepos('dialogs.create.errors.notGitRepo');
  if (raw.includes('PATH_CREATION_FAILED')) return tRepos('dialogs.create.errors.pathCreationFailed');
  if (raw.includes('GIT_INIT_FAILED')) return tRepos('dialogs.create.errors.gitInitFailed');
  if (raw.includes('REPO_NAME_EXISTS')) return tRepos('dialogs.create.errors.repoNameExists');
  return raw;
}
