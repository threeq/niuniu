import { toast } from 'sonner'
import i18n from '@/i18n'
import {
  getAccessToken,
  logoutAndRedirect,
  refreshAccessToken,
  isAccessTokenNearExpiry,
} from '@/stores/auth-store'
import type {
  LoginAttempt,
  Repository,
  Session,
  SessionComment,
  CreateSessionCommentInput,
  SessionEvent,
  ProjectSessionsResponse,
  CreateSessionRequest,
  CreateSessionResponse,
  CreateWorkspaceResponse,
  CreateWorkspaceFromDirectoryRequest,
  AddRepositoryRequest,
  Worktree,
  CreateWorktreeInput,
  RepositoryDetail,
  WorkspaceTreeResponse,
  GitStatus,
  WorktreeGroup,
  EnvPreset,
  CreateEnvPresetData,
  EnvAccount,
  CreateEnvAccountData,
  EnvProvider,
  CreateEnvProviderData,
  EnvProviderOnboardingData,
  EnvOnboardingResult,
  GitLogEntry,
  CommitDetail,
  SystemDepsInfo,
  InstallStartResponse,
  AuthUser,
  CreateUserRequest,
  UpdateUserRequest,
  UserResourceType,
  UserResourcesResponse,
  PurgeUserResponse,
  SearchUsersResponse,
  AddMemberRequest,
  SessionOverview,
  BatchDeleteWorkspacesResult,
  ServerSetting,
  MCPDetectResult,
  WorkspaceMCPState,
  CheckpointListResponse,
  CheckpointRevertResponse,
  CheckpointDeleteResponse,
  Scene,
  SceneLayer,
  ApplyResult,
  PluginInstallResult,
  RankedScene,
  ProjectDefaultScene,
  CreateSceneRequest,
  UpdateSceneRequest,
  SkillInfo,
  SkillTargetRequest,
  SkillActionResult,
  MfaPolicy,
  WorkspaceFileHit,
  WorkspaceShare,
  WorkspaceShareCreateResponse,
  ContentSearchResponse,
  ContentSearchOptions,
  CapabilityModuleListResponse,
  CapabilityBackend,
  CapabilityBackendListResponse,
  SaveCapabilityBackendData,
  VideoProduct,
  VideoProjectResponse,
  SaveVideoProductBody,
  CreateVideoChangeBody,
  VideoChange,
} from '../types/api'
import { normalizeSession, normalizeSessions } from './session'
import type { Org, OrgMember, OrgAuditEntry, User, OwnerRef } from '../types/org'
import type {
  PermissionRequest,
  PermissionAllowlistEntry,
  DecideBody,
} from '../types/permission'
import type {
  AskUserRequest,
  AskUserDecideBody,
} from '../types/ask-user'
// Type-only (erased at runtime, so no cycle with use-file-diff -> api): reuse the
// git.FileDiff shape for the checkpoint diff response.
import type { GitFileDiff } from './hooks/use-file-diff'
import type { CliType } from './cli-types'

const API_BASE = '/api'

export class ApiError extends Error {
  status: number;
  body: unknown;
  /** Seconds until the client may retry (present on 423 / 429 responses). */
  retry_after?: number;
  /** Backend error code (e.g. "ACCOUNT_LOCKED", "IP_LOCKED"). */
  code?: string;

  constructor(status: number, message: string, body: unknown) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.body = body;
    // Extract error metadata from the backend envelope
    const errorBody = body as { error?: { code?: string; retry_after?: number } } | null;
    if (errorBody?.error) {
      if (errorBody.error.code !== undefined) {
        this.code = errorBody.error.code;
      }
      if (typeof errorBody.error.retry_after === 'number') {
        this.retry_after = errorBody.error.retry_after;
      }
    }
  }
}

export async function apiFetch<T>(
  endpoint: string,
  options?: RequestInit & {
    params?: Record<string, string | number | boolean | undefined>;
    suppressError?: boolean;
  }
): Promise<T> {
  let url = `${API_BASE}${endpoint}`

  // Add query params if provided
  if (options?.params) {
    const searchParams = new URLSearchParams()
    for (const [key, value] of Object.entries(options.params)) {
      if (value !== undefined) {
        searchParams.append(key, String(value))
      }
    }
    const queryString = searchParams.toString()
    if (queryString) {
      url += `?${queryString}`
    }
  }

  try {
    // Proactively refresh tokens that are within 30s of `exp` so we don't
    // emit a doomed request that comes back 401, gets transparently retried
    // here, but still leaves a red error in the browser console (Chrome
    // logs every 4xx response regardless of JS-side recovery).
    if (isAccessTokenNearExpiry()) {
      await refreshAccessToken();
    }

    const token = getAccessToken();
    const authHeaders: Record<string, string> = {};
    if (token) {
      authHeaders['Authorization'] = `Bearer ${token}`;
    }

    let response = await fetch(url, {
      ...options,
      // headers must come AFTER ...options: options carries its own `headers`
      // key, so spreading it last would clobber the merged auth headers and
      // strip the Authorization bearer (any caller passing custom headers would
      // then 401). Compute the merged set last so it always wins.
      headers: {
        'Content-Type': 'application/json',
        // Forward the user's UI language so server-side flows (e.g. workspace
        // CLAUDE.md generation) can default the agent to the user's language.
        'X-Niuniu-Language': i18n.language,
        ...authHeaders,
        ...options?.headers,
      },
    })

    // On 401, try refreshing the token once
    if (response.status === 401 && token) {
      const newToken = await refreshAccessToken();
      if (newToken) {
        response = await fetch(url, {
          ...options,
          // headers last — see the note on the initial fetch above.
          headers: {
            'Content-Type': 'application/json',
            'X-Niuniu-Language': i18n.language,
            'Authorization': `Bearer ${newToken}`,
            ...options?.headers,
          },
        });
      }
    }

    // If still 401 after refresh AND we had a token to begin with, force
    // logout. When the request was sent unauthenticated (no token) we just
    // throw — the caller (e.g. a route guard) decides what to do. Without
    // this guard, an unauthenticated /api/auth/me on the login page would
    // redirect to /login, which reloads the SPA and fires the same call,
    // looping until the user manually clears localStorage.
    if (response.status === 401) {
      if (token) {
        logoutAndRedirect();
      }
      throw new ApiError(401, 'Session expired', {});
    }

    if (!response.ok) {
      const errorData = await response.json().catch(() => ({
        message: `HTTP ${response.status}: ${response.statusText}`,
      }))
      // `error` comes in two shapes across backends: an envelope object
      // ({error: {code, message}}) or a plain string ({error: "dial tcp ..."})
      // — e.g. data-source verify returns the raw ping error as a string.
      const rawError: unknown = errorData?.error
      const errorMessage =
        (typeof rawError === 'object' && rawError !== null
          ? (rawError as { message?: string }).message
          : undefined) ||
        (typeof rawError === 'string' ? rawError : undefined) ||
        errorData?.message ||
        `HTTP ${response.status}`

      // License gate: when the server reports the deployment license is
      // expired or seat-full, refresh the license store so the banner/UX
      // updates immediately. Lazy import avoids a circular dependency
      // (license-store imports apiFetch from this module).
      const licenseCode = (errorData as { error?: { code?: string } })?.error?.code
      if (licenseCode === 'LICENSE_EXPIRED' || licenseCode === 'LICENSE_SEAT_EXCEEDED') {
        void import('@/stores/license-store').then((m) => m.useLicenseStore.getState().fetch())
      }

      // Mandatory two-factor enrollment: the server refused the write because
      // the caller still owes enrollment. Refresh the policy store so the
      // blocking enrollment gate appears immediately — otherwise a tab that was
      // already open when the policy took effect would show only a toast, with
      // no path to fixing it. Lazy import mirrors the license branch above.
      if (licenseCode === 'MFA_SETUP_REQUIRED') {
        void import('@/stores/mfa-policy-store').then((m) =>
          m.useMfaPolicyStore.getState().fetch(),
        )
      }

      // 404 is suppressed: it typically indicates a benign race where a
      // stale subscriber (e.g. ['issues', deletedColumnId] or
      // ['issue-checklists', deletedIssueId]) refetches just after a
      // successful delete and hits a now-gone resource. The thrown
      // ApiError still propagates so callers that care can branch on
      // status; route-level "not found" UIs already handle their own
      // missing-resource state without this global toast.
      if (!options?.suppressError && response.status !== 404) {
        toast.error('API Error', {
          description: errorMessage,
        })
      }

      throw new ApiError(response.status, errorMessage, errorData)
    }

    // Handle empty responses (204 No Content, etc.)
    const text = await response.text()
    if (!text) {
      return {} as T
    }
    return JSON.parse(text) as T
  } catch (error) {
    if (error instanceof TypeError && error.message.includes('Failed to fetch')) {
      const errorMessage = i18n.t('common:errors.networkError')

      // Show toast notification for network errors
      toast.error('Network Error', {
        description: errorMessage,
      })

      throw new Error(errorMessage)
    }

    // Re-throw other errors
    throw error
  }
}

// Helper functions for common HTTP methods
export const api = {
  get: <T>(
    endpoint: string,
    options?: {
      params?: Record<string, string | number | boolean | undefined>;
      suppressError?: boolean;
    }
  ) => apiFetch<T>(endpoint, { method: 'GET', ...options }),
  post: <T>(endpoint: string, data?: unknown) =>
    apiFetch<T>(endpoint, {
      method: 'POST',
      body: data ? JSON.stringify(data) : undefined,
    }),
  put: <T>(endpoint: string, data?: unknown) =>
    apiFetch<T>(endpoint, {
      method: 'PUT',
      body: data ? JSON.stringify(data) : undefined,
    }),
  delete: <T>(endpoint: string) =>
    apiFetch<T>(endpoint, { method: 'DELETE' }),
  patch: <T>(endpoint: string, data?: unknown) =>
    apiFetch<T>(endpoint, {
      method: 'PATCH',
      body: data ? JSON.stringify(data) : undefined,
    }),

  // Auth / current user
  getMe: (): Promise<User> =>
    api.get<User>('/auth/me'),

  // Login history — requires auth; returns the calling user's login attempts
  getLoginHistory: (): Promise<{ items: LoginAttempt[] }> =>
    api.get<{ items: LoginAttempt[] }>('/auth/login-history'),

  // MFA (Multi-Factor Authentication) — TOTP-based two-step verification
  setupMFA: (): Promise<{ provisioning_uri: string; qr_data_uri: string; secret: string }> =>
    api.post<{ provisioning_uri: string; qr_data_uri: string; secret: string }>('/auth/mfa/setup'),

  enableMFA: (code: string): Promise<{ backup_codes: string[] }> =>
    api.post<{ backup_codes: string[] }>('/auth/mfa/enable', { code }),

  verifyMFA: (mfaToken: string, code: string, trustDevice?: boolean): Promise<{ access_token: string; refresh_token: string; expires_in: number }> =>
    api.post<{ access_token: string; refresh_token: string; expires_in: number }>('/auth/mfa/verify', {
      mfa_token: mfaToken,
      code,
      trust_device: trustDevice ?? false,
    }),

  getMFAStatus: (): Promise<{ enabled: boolean; backup_codes_remain: number; trusted_device_count: number }> =>
    api.get<{ enabled: boolean; backup_codes_remain: number; trusted_device_count: number }>('/auth/mfa/status'),

  /** Mandatory-enrollment policy for the current user (drives the enrollment gate). */
  getMFAPolicy: (): Promise<MfaPolicy> => api.get<MfaPolicy>('/auth/mfa/policy'),

  disableMFA: (code: string): Promise<{ message: string }> =>
    api.post<{ message: string }>('/auth/mfa/disable', { code }),

  regenerateBackupCodes: (code: string): Promise<{ backup_codes: string[] }> =>
    api.post<{ backup_codes: string[] }>('/auth/mfa/backup-codes/regenerate', { code }),

  // Orgs — /api/me/orgs returns user's orgs with their role
  listMyOrgs: (): Promise<Org[]> =>
    api.get<Org[]>('/me/orgs'),

  // Orgs — /api/orgs returns orgs for the calling user
  listOrgs: (): Promise<Org[]> =>
    api.get<Org[]>('/orgs'),

  // Orgs — /api/orgs/all returns every org (global admin only); role is the
  // caller's own membership role, empty string when not a member.
  listAllOrgs: (): Promise<Org[]> =>
    api.get<Org[]>('/orgs/all'),

  getOrg: (id: number): Promise<Org> =>
    api.get<Org>(`/orgs/${id}`),

  createOrg: (body: { name: string; slug?: string; description?: string }): Promise<Org> =>
    api.post<Org>('/orgs', body),

  updateOrg: (id: number, body: { name?: string; description?: string; slug?: string }): Promise<Org> =>
    api.patch<Org>(`/orgs/${id}`, body),

  deleteOrg: (id: number): Promise<void> =>
    api.delete(`/orgs/${id}`),

  listMembers: (orgID: number): Promise<OrgMember[]> =>
    api.get<OrgMember[]>(`/orgs/${orgID}/members`),

  searchUsers: (orgID: number, q: string): Promise<SearchUsersResponse> =>
    api.get<SearchUsersResponse>('/users/search', {
      params: { org_id: orgID, q },
    }),

  // suppressError so 409 ALREADY_MEMBER or other conflicts surface only via
  // the page's targeted toast — apiFetch's generic "API Error" toast would
  // otherwise stack on top.
  addMember: (orgID: number, body: AddMemberRequest): Promise<{ message: string }> =>
    apiFetch<{ message: string }>(`/orgs/${orgID}/members`, {
      method: 'POST',
      body: JSON.stringify(body),
      suppressError: true,
    }),

  // suppressError so 409 or other conflicts surface only via the page's
  // targeted toast — apiFetch's generic "API Error" toast would otherwise
  // stack on top.
  updateMemberRole: (orgID: number, userID: number, role: string): Promise<OrgMember> =>
    apiFetch<OrgMember>(`/orgs/${orgID}/members/${userID}`, {
      method: 'PATCH',
      body: JSON.stringify({ role }),
      suppressError: true,
    }),

  // suppressError so 409 or other conflicts surface only via the page's
  // targeted toast — apiFetch's generic "API Error" toast would otherwise
  // stack on top.
  removeMember: (orgID: number, userID: number): Promise<void> =>
    apiFetch(`/orgs/${orgID}/members/${userID}`, {
      method: 'DELETE',
      suppressError: true,
    }),

  transferOwnership: (orgID: number, targetUserID: number): Promise<void> =>
    api.post(`/orgs/${orgID}/transfer-ownership`, { target_user_id: targetUserID }),

  listAuditLog: (orgID: number, limit?: number, offset?: number): Promise<OrgAuditEntry[]> =>
    api.get<OrgAuditEntry[]>(`/orgs/${orgID}/audit-log`, {
      params: { limit, offset },
    }),

  // Sessions (unified Session model)
  createSession: async (data: CreateSessionRequest): Promise<CreateSessionResponse> => {
    const res = await api.post<CreateSessionResponse>('/sessions', data)
    return { ...res, session: normalizeSession(res.session) }
  },

  createWorkspaceFromDirectory: (data: CreateWorkspaceFromDirectoryRequest) =>
    api.post<CreateWorkspaceResponse>('/sessions/from-directory', data),

  addSessionRepository: (sessionId: string, data: AddRepositoryRequest) =>
    api.post(`/sessions/${sessionId}/repositories`, data),

  getProjectSessionDefaults: (projectId: string | number) =>
    api.get<{ repos: { repository: Repository; branches: string[]; preferred_branch: string }[]; default_cli_type?: CliType }>(
      `/sessions/project-defaults?project_id=${encodeURIComponent(String(projectId))}`
    ),

  // Repositories
  listRepositories: (opts?: { owner?: { type: 'user' | 'org'; id?: number; slug?: string } }): Promise<Repository[]> => {
    if (!opts?.owner) return api.get<Repository[]>('/repositories');
    const o = opts.owner;
    const ownerStr = o.type === 'org'
      ? `org:${o.slug ?? o.id ?? ''}`
      : `user:${o.id ?? ''}`;
    return api.get<Repository[]>(`/repositories?owner=${encodeURIComponent(ownerStr)}`);
  },

  // Register a local directory as a repository (auto-init'd if not yet a git
  // repo). suppressError lets callers map ApiError.code to an inline message
  // instead of the generic toast (e.g. the workspace dialog's directory source).
  createRepository: (data: {
    path?: string;
    remote_url?: string;
    name?: string;
    auto_init?: boolean;
    owner?: { type: 'user' | 'org'; id: number };
  }): Promise<Repository> =>
    apiFetch<Repository>('/repositories', {
      method: 'POST',
      body: JSON.stringify(data),
      suppressError: true,
    }),

  getRepositoryBranches: (repoId: string): Promise<string[]> =>
    api.get<{ branches: string[] }>(`/repositories/${repoId}/branches`).then(r => r.branches),

  getRepositoryDetail: (repoId: string): Promise<RepositoryDetail> =>
    api.get<RepositoryDetail>(`/repositories/${repoId}/detail`),

  // Project ↔ repository (incremental)
  listProjectRepositories: (projectId: string | number): Promise<import('@/types/api').ProjectRepositoryBinding[]> =>
    api.get(`/projects/${projectId}/repositories`),

  addProjectRepository: (projectId: string | number, body: { repository_id: number; default_branch: string }): Promise<import('@/types/api').ProjectRepositoryBinding> =>
    api.post(`/projects/${projectId}/repositories`, body),

  removeProjectRepository: (projectId: string | number, repoId: string | number): Promise<void> =>
    api.delete(`/projects/${projectId}/repositories/${repoId}`),

  updateProjectRepositoryBranch: (projectId: string | number, repoId: string | number, defaultBranch: string): Promise<import('@/types/api').ProjectRepositoryBinding> =>
    api.patch(`/projects/${projectId}/repositories/${repoId}`, { default_branch: defaultBranch }),

  // Worktrees
  getWorktrees: (workspaceId?: number, repoId?: number): Promise<Worktree[]> =>
    api.get<Worktree[]>('/worktrees', { params: { session_id: workspaceId, repo_id: repoId } }),

  createWorktree: (data: CreateWorktreeInput): Promise<Worktree> =>
    api.post<Worktree>('/worktrees', data),

  deleteWorktree: (id: number): Promise<void> =>
    api.delete(`/worktrees/${id}`),

  getWorktreeTree: (id: number, path?: string): Promise<WorkspaceTreeResponse> =>
    api.get<WorkspaceTreeResponse>(`/worktrees/${id}/tree`, { params: { path } }),

  getWorktreeGitStatus: (id: number): Promise<GitStatus> =>
    api.get<GitStatus>(`/worktrees/${id}/git/status`),

  // Workspace trees
  getWorkspaceMainTree: (workspaceId: string, path?: string): Promise<WorkspaceTreeResponse> =>
    api.get<WorkspaceTreeResponse>(`/sessions/${workspaceId}/tree/main`, { params: { path } }),

  getWorkspaceWorktreeTree: (workspaceId: string, name: string, path?: string): Promise<WorkspaceTreeResponse> =>
    api.get<WorkspaceTreeResponse>(`/sessions/${workspaceId}/tree/worktrees/${name}`, { params: { path } }),

  getWorkspaceWorktreeGitStatus: (workspaceId: string, name: string): Promise<GitStatus> =>
    api.get<GitStatus>(`/sessions/${workspaceId}/tree/worktrees/${name}`, { params: { type: 'git-status' } }),

  getWorkspaceTreeGroups: (workspaceId: string): Promise<WorktreeGroup[]> =>
    api.get<WorktreeGroup[]>(`/sessions/${workspaceId}/tree/groups`),

  getWorktreeCommits: (workspaceId: string, name: string): Promise<GitLogEntry[]> =>
    api.get<GitLogEntry[]>(`/sessions/${workspaceId}/worktrees/${name}/commits`),

  getWorkspaceRepoBranches: (workspaceId: string, repoId: string): Promise<{ branches: string[]; current_branch: string }> =>
    api.get<{ branches: string[]; current_branch: string }>(`/sessions/${workspaceId}/repositories/${repoId}/git/branches`),

  getWorktreeCommitDetail: (workspaceId: string, name: string, hash: string): Promise<CommitDetail> =>
    api.get<CommitDetail>(`/sessions/${workspaceId}/worktrees/${name}/commits/${hash}`),

  getWorktreeCommitDiff: (workspaceId: string, name: string, hash: string): Promise<GitFileDiff[]> =>
    api.get<GitFileDiff[]>(`/sessions/${workspaceId}/worktrees/${name}/commits/${hash}/diff`),

  // Agent control
  stopAgent: (sessionId: string) =>
    api.delete(`/sessions/${sessionId}/session`),

  // Session review comments (line-level diff comments)
  listSessionComments: (sessionId: string): Promise<SessionComment[]> =>
    api.get<SessionComment[]>(`/sessions/${sessionId}/comments`),
  createSessionComment: (
    sessionId: string,
    data: CreateSessionCommentInput,
  ): Promise<SessionComment> =>
    api.post<SessionComment>(`/sessions/${sessionId}/comments`, data),
  sendCommentToAgent: (commentId: number): Promise<void> =>
    api.post<void>(`/comments/${commentId}/send-to-agent`),
  setCommentResolved: (
    commentId: number,
    data: { resolved: boolean; by?: string },
  ): Promise<SessionComment> =>
    api.patch<SessionComment>(`/comments/${commentId}/resolved`, data),

  // Per-session env provider binding
  setSessionEnvProvider: (sessionId: string, providerId: number | null, groupName?: string): Promise<{ env_provider_id: number | null; env_provider_group: string }> =>
    api.put(`/sessions/${sessionId}/env-provider`, groupName ? { env_provider_group: groupName } : { env_provider_id: providerId }),

  // Env presets
  listEnvPresets: (): Promise<EnvPreset[]> =>
    api.get<EnvPreset[]>('/env-presets'),
  createEnvPreset: (data: CreateEnvPresetData): Promise<EnvPreset> =>
    api.post<EnvPreset>('/env-presets', data),
  updateEnvPreset: (id: number, data: CreateEnvPresetData): Promise<void> =>
    api.put(`/env-presets/${id}`, data),
  deleteEnvPreset: (id: number): Promise<void> =>
    api.delete(`/env-presets/${id}`),

  // Env accounts (subscription-platform credentials referenced by presets)
  listEnvAccounts: (): Promise<EnvAccount[]> =>
    api.get<EnvAccount[]>('/env-accounts'),
  createEnvAccount: (data: CreateEnvAccountData): Promise<EnvAccount> =>
    api.post<EnvAccount>('/env-accounts', data),
  updateEnvAccount: (id: number, data: CreateEnvAccountData): Promise<void> =>
    api.put(`/env-accounts/${id}`, data),
  deleteEnvAccount: (id: number): Promise<void> =>
    api.delete(`/env-accounts/${id}`),

  // Env providers (unified subscription-platform configs → per-agent env)
  listEnvProviders: (): Promise<EnvProvider[]> =>
    api.get<EnvProvider[]>('/env-providers'),
  createEnvProvider: (data: CreateEnvProviderData): Promise<EnvProvider> =>
    api.post<EnvProvider>('/env-providers', data),
  updateEnvProvider: (id: number, data: CreateEnvProviderData): Promise<void> =>
    api.put(`/env-providers/${id}`, data),
  deleteEnvProvider: (id: number): Promise<void> =>
    api.delete(`/env-providers/${id}`),
  clearProviderCooldown: (id: number): Promise<void> =>
    api.delete(`/env-providers/${id}/cooldown`),
  setProviderEnabled: (id: number, enabled: boolean): Promise<void> =>
    api.post(`/env-providers/${id}/enabled`, { enabled }),
  reorderProviders: (groupName: string, orderedIds: number[]): Promise<void> =>
    api.post('/env-providers/reorder', { group_name: groupName, ordered_ids: orderedIds }),
  onboardEnvProvider: (data: EnvProviderOnboardingData): Promise<EnvOnboardingResult> =>
    api.post<EnvOnboardingResult>('/env-providers/onboarding', data),
  getProviderEnv: (id: number, cliType?: string): Promise<Record<string, string>> =>
    api.get<Record<string, string>>(`/env-providers/${id}/env`, { params: cliType ? { cli_type: cliType } : {} }),
  // Project default provider binding (inherited by new workspaces): a specific
  // provider or a provider GROUP.
  setProjectEnvProvider: (projectId: string, providerId: number | null, groupName?: string): Promise<unknown> =>
    api.put(`/projects/${projectId}/env-provider`, groupName ? { env_provider_group: groupName } : { env_provider_id: providerId }),

  // Capability configuration — third-party generation-service accounts bound per
  // capability module (Settings → 能力配置). Independent of env_providers: this
  // domain injects NN_CAP_* env into capability-module tool processes. Frozen
  // contract §1.1 of docs/superpowers/plans/2026-09-27-video-creation-implementation.md;
  // the server never echoes a plaintext api_key.
  listCapabilityModules: (): Promise<CapabilityModuleListResponse> =>
    api.get<CapabilityModuleListResponse>('/capability-modules'),
  listCapabilityBackends: (module: string): Promise<CapabilityBackendListResponse> =>
    api.get<CapabilityBackendListResponse>('/capability-backends', { params: { module } }),
  createCapabilityBackend: (data: SaveCapabilityBackendData): Promise<CapabilityBackend> =>
    api.post<CapabilityBackend>('/capability-backends', data),
  updateCapabilityBackend: (id: number, data: SaveCapabilityBackendData): Promise<CapabilityBackend> =>
    api.put<CapabilityBackend>(`/capability-backends/${id}`, data),
  deleteCapabilityBackend: (id: number): Promise<void> =>
    api.delete(`/capability-backends/${id}`),

  // Attachments
  uploadAttachment: async (workspaceId: string, file: File): Promise<{ name: string; path: string; size: number; mimeType: string; originalSize?: number; optimized?: boolean }> => {
    const formData = new FormData();
    formData.append('file', file);
    const uploadHeaders: Record<string, string> = {};
    const uploadToken = getAccessToken();
    if (uploadToken) {
      uploadHeaders['Authorization'] = `Bearer ${uploadToken}`;
    }
    const response = await fetch(`${API_BASE}/sessions/${workspaceId}/attachments`, {
      method: 'POST',
      headers: uploadHeaders,
      body: formData,
    });
    if (!response.ok) {
      const err = await response.json().catch(() => ({ message: `HTTP ${response.status}` }));
      throw new ApiError(response.status, err?.error?.message || err?.message || 'Upload failed', err);
    }
    return response.json();
  },

  deleteAttachment: (workspaceId: string, name: string) =>
    api.delete(`/sessions/${workspaceId}/attachments/${encodeURIComponent(name)}`),

  // Write a text file into a worktree so it lands in the git working tree and
  // shows up (diffable) in the Changes panel. Used by the embedded-canvas
  // bridge to persist editor source files (e.g. `.excalidraw`). Returns the
  // workspace-root-relative path of the written file.
  writeWorktreeFile: (
    workspaceId: string,
    worktreeName: string,
    path: string,
    content: string,
  ): Promise<{ path: string }> =>
    api.put<{ path: string }>(
      `/sessions/${workspaceId}/worktrees/${encodeURIComponent(worktreeName)}/file`,
      { path, content },
    ),

  // File-NAME search. `limit` is optional: the chat "@ file" popup wants a short
  // list, the dedicated search panel wants more (backend ceiling is 300).
  searchWorkspaceFiles: (workspaceId: string, query: string, limit?: number) =>
    api.get<{ files: WorkspaceFileHit[] }>(
      `/sessions/${workspaceId}/files`,
      { params: limit ? { q: query, limit: String(limit) } : { q: query } }
    ),

  // Smart resolution of an agent-emitted file reference (repo-relative path,
  // missing middle segments, bare filename…) to a real workspace-relative
  // path. suppressError: the caller falls back to opening the ref as-is when
  // this fails — a global toast would just duplicate the viewer's own 404.
  resolveWorkspaceFile: (workspaceId: string, ref: string) =>
    api.get<{ path: string; strategy: string; candidates: string[] }>(
      `/sessions/${workspaceId}/resolve-file`,
      { params: { ref }, suppressError: true },
    ),

  // Workspace shares（团队版）— 时效+密码的只读外链管理。
  createWorkspaceShare: (workspaceId: string, password: string, expiresAt: string, allowChat: boolean) =>
    api.post<WorkspaceShareCreateResponse>(`/sessions/${workspaceId}/shares`, {
      password,
      expiresAt,
      allowChat,
    }),

  listWorkspaceShares: (workspaceId: string) =>
    api.get<{ shares: WorkspaceShare[] }>(`/sessions/${workspaceId}/shares`),

  patchWorkspaceShare: (workspaceId: string, shareId: number, allowChat: boolean) =>
    api.patch<void>(`/sessions/${workspaceId}/shares/${shareId}`, { allowChat }),

  revokeWorkspaceShare: (workspaceId: string, shareId: number) =>
    api.delete<void>(`/sessions/${workspaceId}/shares/${shareId}`),

  // File-CONTENT (grep) search. Errors are surfaced to the caller rather than
  // swallowed: a failed content search must not look like "no matches".
  // suppressError keeps the global toast away — the search panel renders the
  // failure inline, including the 501 "no search engine on this host" case.
  searchWorkspaceContent: (
    workspaceId: string,
    query: string,
    opts: ContentSearchOptions = {},
  ): Promise<ContentSearchResponse> => {
    const params: Record<string, string> = { q: query }
    if (opts.caseSensitive) params.case = '1'
    if (opts.wholeWord) params.word = '1'
    if (opts.regex) params.regex = '1'
    const qs = new URLSearchParams(params).toString()
    return apiFetch<ContentSearchResponse>(
      `/sessions/${workspaceId}/search/content?${qs}`,
      { suppressError: true },
    )
  },

  // System deps
  getSystemDeps: (): Promise<SystemDepsInfo> =>
    api.get<SystemDepsInfo>('/system-deps'),

  // suppressError so 409/403 responses surface only via the page's targeted
  // toast — apiFetch's generic "API Error" toast would otherwise stack on top.
  startSystemDepsInstall: (name: string): Promise<InstallStartResponse> =>
    apiFetch<InstallStartResponse>('/system-deps/install', {
      method: 'POST',
      body: JSON.stringify({ name }),
      suppressError: true,
    }),

  // suppressError so the calling component (GitIdentityPanel) can show its
  // own targeted toast based on the error code rather than the global toast.
  // On rejection, apiFetch throws an ApiError whose `.body` is the raw JSON
  // from the backend. Callers extract the error code via:
  //   catch (err) { if (err instanceof ApiError) { const code = (err.body as any)?.error?.code } }
  // For INVALID_GIT_IDENTITY the backend returns:
  //   400 { "error": { "code": "INVALID_GIT_IDENTITY", "message": "..." } }
  setGitIdentity: (name: string, email: string): Promise<void> =>
    apiFetch<void>('/system-deps/git-identity', {
      method: 'POST',
      body: JSON.stringify({ name, email }),
      suppressError: true,
    }),

  systemDepsInstallStreamUrl: (jobID: string): string => {
    const tok = getAccessToken();
    const params = new URLSearchParams({ id: jobID });
    if (tok) params.set('token', tok);
    return `/api/system-deps/install/stream?${params.toString()}`;
  },
};

// Mutations pass suppressError so the users-settings dialogs can show the
// backend's friendly classified message (e.g. "username already exists",
// "cannot remove last admin") without the global "API Error: ..." prefix.
//
// Do NOT pass `headers` in options to apiFetch: the wrapper's `...options`
// spread at the end of its fetch() call would re-apply options.headers AFTER
// the Authorization-merged headers, dropping the Authorization header
// entirely. The result is a 401 + forced /login redirect on every mutation.
// apiFetch already sets Content-Type=application/json by default, so the
// explicit headers were redundant anyway.
export const authUsersApi = {
  list: () => apiFetch<AuthUser[]>('/auth/users'),
  create: (body: CreateUserRequest) =>
    apiFetch<AuthUser>('/auth/users', {
      method: 'POST',
      body: JSON.stringify(body),
      suppressError: true,
    }),
  update: (id: number, body: UpdateUserRequest) =>
    apiFetch<AuthUser>(`/auth/users/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
      suppressError: true,
    }),
  resetPassword: (id: number, password: string) =>
    apiFetch<{ message: string }>(`/auth/users/${id}/password`, {
      method: 'POST',
      body: JSON.stringify({ password }),
      suppressError: true,
    }),
  delete: (id: number) =>
    apiFetch<{ message: string }>(`/auth/users/${id}`, {
      method: 'DELETE',
      suppressError: true,
    }),
  // Admin-only: enumerate a user's personal resources for the manage-resources
  // dialog. Handler: server/internal/api/admin_user.go.
  getResources: (id: number) =>
    apiFetch<UserResourcesResponse>(`/auth/users/${id}/resources`),
  // Delete a single personal resource (project|workspace|repository).
  // suppressError so the dialog surfaces failures via its own targeted toast.
  deleteResource: (id: number, type: UserResourceType, resourceId: number) =>
    apiFetch<{ message: string }>(
      `/auth/users/${id}/resources/${type}/${resourceId}`,
      { method: 'DELETE', suppressError: true },
    ),
  // Cascade-delete the account plus every personal resource. On a guard failure
  // the server returns 409 with a machine reason (self / last_admin /
  // last_owner_of_org:<slug>); suppressError so the dialog translates it.
  purge: (id: number) =>
    apiFetch<PurgeUserResponse>(`/auth/users/${id}/purge`, {
      method: 'POST',
      suppressError: true,
    }),
}

// Permission-prompt helpers — back the in-chat allow/deny dialog and the
// allowlist settings panel. Backend handlers in
// server/internal/api/permission.go; routes wired in
// server/internal/server/router.go.
//
// REST envelopes: list endpoints return `{ requests: [...] }` and
// `{ entries: [...] }`. apiFetch returns the parsed body directly (no axios
// `r.data` wrapper), so these helpers unwrap the field for the caller.

export async function listPermissionRequests(
  workspaceId: number,
): Promise<PermissionRequest[]> {
  const r = await api.get<{ requests: PermissionRequest[] }>(
    `/sessions/${workspaceId}/permission-requests`,
    { params: { status: 'pending' } },
  );
  return r.requests ?? [];
}

export async function decidePermission(
  requestId: number,
  body: DecideBody,
): Promise<{ ok: boolean }> {
  return api.post<{ ok: boolean }>(
    `/agent-permission-decisions/${requestId}`,
    body,
  );
}

export async function listPermissionAllowlist(
  workspaceId: number,
): Promise<PermissionAllowlistEntry[]> {
  const r = await api.get<{ entries: PermissionAllowlistEntry[] }>(
    `/sessions/${workspaceId}/permission-allowlist`,
  );
  return r.entries ?? [];
}

export async function deletePermissionAllowlistEntry(
  entryId: number,
): Promise<void> {
  await api.delete<void>(`/permission-allowlist/${entryId}`);
}

// ============================================================
// Ask-user-question (niuniu_ask_user_question MCP tool)
// ============================================================

export async function listAskUserRequests(
  workspaceId: number,
): Promise<AskUserRequest[]> {
  const r = await api.get<{ requests: AskUserRequest[] }>(
    `/sessions/${workspaceId}/ask-user-requests`,
  );
  return r.requests ?? [];
}

export async function decideAskUser(
  requestId: number,
  body: AskUserDecideBody,
): Promise<{ ok: boolean }> {
  return api.post<{ ok: boolean }>(
    `/agent-ask-user-decisions/${requestId}`,
    body,
  );
}

export async function getSessionOverview(owner?: string): Promise<SessionOverview> {
  return api.get<SessionOverview>('/sessions/overview', {
    params: owner ? { owner } : undefined,
  })
}

export async function listSessionOverviewCreators(
  ownerFilter?: string,
): Promise<{ data: { id: number; username: string; display_name: string }[] }> {
  const path = ownerFilter
    ? `/sessions/overview/creators?owner=${encodeURIComponent(ownerFilter)}`
    : '/sessions/overview/creators';
  return api.get<{ data: { id: number; username: string; display_name: string }[] }>(path);
}

export type MarkSessionDoneResponse = {
  status: string;
  warnings?: string[];
};

export async function markSessionDone(
  id: number | string,
): Promise<MarkSessionDoneResponse> {
  return apiFetch<MarkSessionDoneResponse>(`/sessions/${id}/mark-done`, {
    method: 'POST',
    suppressError: true,
  });
}

export async function unmarkSessionDone(
  id: number | string,
  previousStatus: string,
): Promise<{ status: string }> {
  return apiFetch<{ status: string }>(`/sessions/${id}/unmark-done`, {
    method: 'POST',
    body: JSON.stringify({ previous_status: previousStatus }),
    suppressError: true,
  });
}

// Per-user session pins (sidebar 置顶 zone, server-backed for cross-device
// sync). pin/unpin are idempotent and return 204.
export async function pinWorkspace(id: number | string): Promise<void> {
  await apiFetch<void>(`/sessions/${id}/pin`, { method: 'PUT' });
}

export async function unpinWorkspace(id: number | string): Promise<void> {
  await apiFetch<void>(`/sessions/${id}/pin`, { method: 'DELETE' });
}

export async function listPinnedWorkspaces(): Promise<number[]> {
  const res = await apiFetch<{ session_ids: number[] | null }>('/sessions/pins');
  return res.session_ids ?? [];
}

export async function batchDeleteWorkspaces(
  ids: Array<number | string>,
  force: boolean,
): Promise<BatchDeleteWorkspacesResult> {
  return apiFetch<BatchDeleteWorkspacesResult>('/sessions/batch-delete', {
    method: 'POST',
    body: JSON.stringify({
      session_ids: ids.map((id) => Number(id)),
      force,
    }),
  });
}

// ---------------------------------------------------------------------------
// Unified Session lifecycle / DAG / messages / goal-condition endpoints.
// ---------------------------------------------------------------------------

export async function getSession(sessionId: string | number): Promise<Session> {
  return normalizeSession(await api.get<unknown>(`/sessions/${sessionId}`));
}

export async function updateSession(
  sessionId: string | number,
  data: {
    title?: string;
    goal_condition?: string;
    contract?: unknown;
    metadata?: Record<string, unknown>;
    parent_session_id?: number | null;
    auto_start?: boolean;
  },
): Promise<Session> {
  return normalizeSession(await api.patch<unknown>(`/sessions/${sessionId}`, data));
}

export async function deleteSession(
  sessionId: string | number,
  opts?: { force?: boolean },
): Promise<void> {
  await apiFetch<void>(`/sessions/${sessionId}`, {
    method: 'DELETE',
    params: opts?.force ? { force: true } : undefined,
  });
}

export async function archiveSession(sessionId: string | number): Promise<void> {
  await apiFetch<void>(`/sessions/${sessionId}/archive`, { method: 'POST' });
}

export async function restoreSession(sessionId: string | number): Promise<Session> {
  return normalizeSession(
    await apiFetch<unknown>(`/sessions/${sessionId}/restore`, { method: 'POST' }),
  );
}

export async function listSessionEvents(
  sessionId: string | number,
  opts?: { sinceId?: number; limit?: number },
): Promise<SessionEvent[]> {
  const params: Record<string, number> = {};
  if (opts?.sinceId) params.since_id = opts.sinceId;
  if (opts?.limit) params.limit = opts.limit;
  const res = await api.get<{ events: SessionEvent[] }>(`/sessions/${sessionId}/events`, {
    params: Object.keys(params).length ? params : undefined,
  });
  return res.events ?? [];
}

export async function listSessionRuns(sessionId: string | number): Promise<{ runs: import('../types/bot').BotRun[] }> {
  return api.get<{ runs: import('../types/bot').BotRun[] }>(`/sessions/${sessionId}/runs`);
}

export async function startSession(
  sessionId: string | number,
): Promise<{ session: Session; run?: import('../types/bot').BotRun }> {
  const res = await api.post<{ session: unknown; run?: import('../types/bot').BotRun }>(
    `/sessions/${sessionId}/start`,
    {},
  );
  return { ...res, session: normalizeSession(res.session) };
}

export async function stopSession(
  sessionId: string | number,
): Promise<{ session: Session; stopped: boolean; cancelled_runs: number }> {
  const res = await api.post<{ session: unknown; stopped: boolean; cancelled_runs: number }>(
    `/sessions/${sessionId}/stop`,
    {},
  );
  return { ...res, session: normalizeSession(res.session) };
}

export async function retrySession(
  sessionId: string | number,
): Promise<{ session: Session; run?: import('../types/bot').BotRun }> {
  const res = await api.post<{ session: unknown; run?: import('../types/bot').BotRun }>(
    `/sessions/${sessionId}/retry`,
    {},
  );
  return { ...res, session: normalizeSession(res.session) };
}

export async function cancelSessionSubtree(sessionId: string | number): Promise<{
  cancelled_session_ids?: number[];
  cancelled?: number[];
  session_ids?: number[];
}> {
  return api.post(`/sessions/${sessionId}/cancel-subtree`, {});
}

export async function updateSessionDependencies(
  sessionId: string | number,
  body: { depends_on?: number[]; on_failure?: string },
): Promise<{ session: Session; depends_on: import('../types/bot').SessionDependencyView[] }> {
  const res = await api.post<{
    session: unknown;
    depends_on: import('../types/bot').SessionDependencyView[];
  }>(`/sessions/${sessionId}/dependencies`, body);
  return { ...res, session: normalizeSession(res.session) };
}

export async function getSessionPlan(sessionId: string | number): Promise<import('../types/bot').SessionPlanStatus> {
  return api.get<import('../types/bot').SessionPlanStatus>(`/sessions/${sessionId}/plan`);
}

export async function getSessionGoalCondition(
  sessionId: string | number,
): Promise<{ goal_condition: string }> {
  return api.get<{ goal_condition: string }>(`/sessions/${sessionId}/goal-condition`);
}

export async function setSessionGoalCondition(
  sessionId: string | number,
  goalCondition: string,
): Promise<{ goal_condition: string }> {
  return api.put<{ goal_condition: string }>(`/sessions/${sessionId}/goal-condition`, {
    goal_condition: goalCondition,
  });
}

export async function suggestSessionGoalCondition(
  sessionId: string | number,
): Promise<{ suggestion: string }> {
  // The goal panel shows its own localized, sanitized error toast; suppress the
  // global raw API-error toast so backend/CLI details never reach the user.
  return apiFetch<{ suggestion: string }>(`/sessions/${sessionId}/suggest-goal-condition`, {
    method: 'POST',
    body: JSON.stringify({}),
    suppressError: true,
  });
}

export async function getProjectSessions(
  projectId: number | string,
  opts?: { includeArchived?: boolean; owner?: string },
): Promise<ProjectSessionsResponse> {
  const params: Record<string, string | number> = {};
  if (opts?.includeArchived) params.include_archived = 1;
  if (opts?.owner) params.owner = opts.owner;
  const res = await api.get<{ groups: { bot_id: number | null; bot_name: string | null; sessions: unknown[] }[] }>(
    `/projects/${projectId}/sessions`,
    { params: Object.keys(params).length ? params : undefined },
  );
  return {
    groups: (res.groups ?? []).map((g) => ({
      ...g,
      sessions: normalizeSessions(g.sessions),
    })),
  };
}

export async function getBotSessions(
  botId: number | string,
  opts?: { includeArchived?: boolean; kind?: string; status?: string; owner?: string },
): Promise<Session[]> {
  const params: Record<string, string | number> = {};
  if (opts?.includeArchived) params.include_archived = 1;
  if (opts?.kind) params.kind = opts.kind;
  if (opts?.status) params.status = opts.status;
  if (opts?.owner) params.owner = opts.owner;
  const res = await api.get<unknown[]>(`/bots/${botId}/sessions`, {
    params: Object.keys(params).length ? params : undefined,
  });
  return normalizeSessions(res);
}

// Autohost 安全网 hidden-ref checkpoints (refs/niuniu/<ws>/<issue>/<step>). Bound to
// the WORKSPACE because a checkpoint is a per-worktree git snapshot; the backend
// resolves the workspace's 1:1 issue internally.
export const checkpointApi = {
  timeline: (workspaceId: string) =>
    api.get<CheckpointListResponse>(`/sessions/${workspaceId}/checkpoints`),
  diff: (workspaceId: string, checkpointId: number) =>
    api.get<{ checkpoint_id: number; files: GitFileDiff[] }>(
      `/sessions/${workspaceId}/checkpoints/${checkpointId}/diff`),
  revert: (workspaceId: string, step: number) =>
    api.post<CheckpointRevertResponse>(`/sessions/${workspaceId}/checkpoints/revert`, { step }),
  remove: (workspaceId: string, step: number) =>
    api.delete<CheckpointDeleteResponse>(`/sessions/${workspaceId}/checkpoints/${step}`),
};

// Video-project (video creation · P3 layer-2 interactive product editing).
// Frozen REST contract §4.2 of
// docs/superpowers/plans/2026-09-27-video-creation-implementation.md. The
// aggregate GET returns exists=false (not 404) when the workspace has no
// <ws>/video-project/ yet; product saves are revision-guarded (409 = an agent
// regenerated the file meanwhile → the panel tells the user to refresh).
//
// Mutations carry suppressError because the panel owns the error UX — a 409
// gets its targeted "regenerated, refresh and retry" banner instead of the
// generic global toast stacking on top.
export const videoProjectApi = {
  get: (workspaceId: string) =>
    api.get<VideoProjectResponse>(`/sessions/${workspaceId}/video-project`),

  saveProduct: (workspaceId: string, key: string, body: SaveVideoProductBody) =>
    apiFetch<VideoProduct>(
      `/sessions/${workspaceId}/video-project/products/${encodeURIComponent(key)}`,
      { method: 'PUT', body: JSON.stringify(body), suppressError: true },
    ),

  createChange: (workspaceId: string, body: CreateVideoChangeBody) =>
    apiFetch<VideoChange>(`/sessions/${workspaceId}/video-project/changes`, {
      method: 'POST',
      body: JSON.stringify(body),
      suppressError: true,
    }),

};

// Per-workspace MCP configuration API. Spec at
// docs/superpowers/specs/2026-05-17-per-workspace-mcp-config-design.md.
// Backend handlers in server/internal/api/workspace_mcp.go.
//
// - listAvailable: enumerates MCPs reachable under a Claude account (global ~
//   plugin) — used by the create-workspace dialog before any workspace exists.
// - detect: combines available MCPs with the selected repos' detected
//   capabilities to suggest a recommended subset + flag plugin-loaded servers.
// - get: returns the workspace's current servers, the available union, the
//   unavailable subset (selected but no longer installed), and any plugin
//   conflicts.
// - put: overwrites the workspace's MCP selection. Returns whether
//   .mcp.json was rewritten and the post-write effective list.
// - redetect: re-runs detection against current repo state (used by the
//   workspace settings "重新检测" button).
export const mcpApi = {
  detect: (body: { repo_ids: number[] }) =>
    api.post<MCPDetectResult>('/sessions/mcp/detect', body),
  get: (wsId: number) =>
    api.get<WorkspaceMCPState>(`/sessions/${wsId}/mcp`),
  put: (wsId: number, servers: string[]) =>
    api.put<{ written: boolean; written_servers: string[]; unavailable: string[] }>(
      `/sessions/${wsId}/mcp`,
      { servers },
    ),
  redetect: (wsId: number) =>
    api.post<MCPDetectResult>(`/sessions/${wsId}/mcp/redetect`, {}),
  setStrict: (workspaceId: number, strict: boolean) =>
    api.put<{ strict: boolean; restart_required: boolean }>(
      `/sessions/${workspaceId}/mcp/strict`,
      { strict }
    ),
};

// ---------------------------------------------------------------------------
// Scene-based MCP/plugin management (M1).
//
// Backend handlers in server/internal/api/{scene,workspace_scene,project_scene}.go.
// Spec: docs/superpowers/specs/2026-05-17-scene-based-mcp-plugin-management-design.md
// Plan: docs/superpowers/plans/2026-05-18-scene-based-mcp-plugin-management-m1.md
//
// Naming follows the existing per-domain split: `sceneApi` for scene CRUD,
// `workspaceSceneApi` for the per-workspace layer stack + projection,
// `projectSceneApi` for the prefill-only default-scenes list on a project.
// ---------------------------------------------------------------------------
export const sceneApi = {
  list: (params?: { source?: string; tag?: string }) =>
    api.get<Scene[]>('/scenes', { params }),
  get: (id: number) => api.get<Scene>(`/scenes/${id}`),
  create: (body: CreateSceneRequest) => api.post<Scene>('/scenes', body),
  update: (id: number, body: UpdateSceneRequest) =>
    api.put<Scene>(`/scenes/${id}`, body),
  delete: (id: number) => api.delete<void>(`/scenes/${id}`),
  fork: (id: number, newSlug: string, owner?: OwnerRef) =>
    api.post<Scene>(`/scenes/${id}/fork`, {
      new_slug: newSlug,
      ...(owner && owner.id > 0 ? { owner } : {}),
    }),
};

export const workspaceSceneApi = {
  listLayers: (wsId: number) =>
    api.get<SceneLayer[]>(`/sessions/${wsId}/scene-layers`),
  attach: (wsId: number, sceneId: number, position?: number) =>
    api.post<ApplyResult>(`/sessions/${wsId}/scene-layers`, {
      scene_id: sceneId,
      ...(position !== undefined ? { position } : {}),
    }),
  move: (wsId: number, layerId: number, position: number) =>
    api.patch<ApplyResult>(`/sessions/${wsId}/scene-layers/${layerId}`, {
      position,
    }),
  detach: (wsId: number, layerId: number) =>
    api.delete<ApplyResult>(`/sessions/${wsId}/scene-layers/${layerId}`),
  getProjection: (wsId: number) =>
    api.get<ApplyResult>(`/sessions/${wsId}/scene-projection`),
  recompute: (wsId: number) =>
    api.post<ApplyResult>(`/sessions/${wsId}/scene-projection/recompute`),
  /**
   * User-initiated plugin install. `sources` empty means "install all
   * currently pending plugins for this workspace"; passing a list lets
   * the per-row Install button install one plugin at a time.
   */
  installPlugins: (wsId: number, sources?: string[]) =>
    api.post<{ results: PluginInstallResult[] }>(
      `/sessions/${wsId}/scene-projection/plugins/install`,
      sources && sources.length > 0 ? { sources } : {},
    ),
  /**
   * Dismiss (`dismissed` omitted/true) or restore (`dismissed=false`) a
   * scene-declared plugin so the banner stops/resumes surfacing it. Returns
   * the refreshed projection so the banner can re-render immediately.
   */
  dismissPlugin: (wsId: number, source: string, dismissed = true) =>
    api.post<ApplyResult>(
      `/sessions/${wsId}/scene-projection/plugins/dismiss`,
      { source, dismissed },
    ),
  recommendations: (wsId: number, limit = 10) =>
    api.get<RankedScene[]>(`/sessions/${wsId}/scene-recommendations`, {
      params: { limit },
    }),
};

export const projectSceneApi = {
  listDefaults: (projectId: number) =>
    api.get<ProjectDefaultScene[]>(`/projects/${projectId}/default-scenes`),
  attach: (projectId: number, sceneId: number, position?: number) =>
    api.post<ProjectDefaultScene>(`/projects/${projectId}/default-scenes`, {
      scene_id: sceneId,
      ...(position !== undefined ? { position } : {}),
    }),
  detach: (projectId: number, sceneId: number) =>
    api.delete<void>(`/projects/${projectId}/default-scenes/${sceneId}`),
};

// Admin-managed server settings (key/value). Only admin/owner sees the writer
// UI; non-admin requests return 403 from the backend.
export const adminSettingsApi = {
  get: (key: string) =>
    api.get<ServerSetting>(`/admin/settings/${encodeURIComponent(key)}`),
  put: (key: string, value: string) =>
    api.put<ServerSetting>(`/admin/settings/${encodeURIComponent(key)}`, { value }),
};

// ---------------------------------------------------------------------------
// Skill management (issue #666 - cross-agent skill console). Backend handlers
// in server/internal/api/skills.go. Install != enable: installs land in the
// store (or plugin cache) disabled by default; enable is per agent x scope.
// ---------------------------------------------------------------------------
export const skillApi = {
  /** Catalog + install/enable state; workspace_id adds that workspace's scope. */
  list: (workspaceId?: number) =>
    api.get<SkillInfo[]>('/skills', {
      params: workspaceId && workspaceId > 0 ? { session_id: workspaceId } : undefined,
    }),
  /** Global install: store copy (builtin) / plugin install default-disabled (marketplace). */
  install: (name: string) => api.post<{ ok: boolean }>('/skills/install', { name }),
  /** Make the skill agent-visible at the given targets. */
  enable: (body: SkillTargetRequest) =>
    api.post<{ results: SkillActionResult[] }>('/skills/enable', body),
  /** Remove agent visibility at the targets (installs are kept). */
  disable: (body: SkillTargetRequest) =>
    api.post<{ results: SkillActionResult[] }>('/skills/disable', body),
  /** Refresh the store + every enabled copy with the latest payload. */
  update: (name: string) => api.post<{ ok: boolean }>('/skills/update', { name }),
  /** Remove globally: store + all enabled copies / plugin uninstall. */
  uninstall: (name: string) => api.post<{ ok: boolean }>('/skills/uninstall', { name }),
};

