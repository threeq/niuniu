import { useMemo, useRef, useState } from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import {
  api,
  apiFetch,
  ApiError,
  batchDeleteWorkspaces,
  markSessionDone,
  unmarkSessionDone,
} from '@/lib/api';
import { normalizeSessions } from '@/lib/session';
import { useAppStore } from '@/stores/app';
import type {
  Session,
  CreateSessionRequest,
  WorktreeChangeStatus,
  ArchivedSession,
  BatchDeleteWorkspacesResult,
  SessionGitStatus,
} from '@/types/api';

type UseSessionsOptions = {
  /** When set, sent as ?created_by=... — 'me' / 'all' / a numeric user id. */
  createdBy?: 'me' | 'all' | number;
};

// mergeSessionGitStatus folds the lazily-loaded git badges into the session
// list by session_id, and per-worktree by name.
export function mergeSessionGitStatus(
  list: Session[] | undefined,
  git: SessionGitStatus[] | undefined,
): Session[] | undefined {
  if (!list) return list;
  if (!git || git.length === 0) return list;
  const byId = new Map(git.map((g) => [g.session_id, g]));
  return list.map((s) => {
    const g = byId.get(s.id) ?? byId.get(String(s.session_id));
    if (!g) return s;
    let worktrees = s.worktrees;
    if (worktrees?.length && g.worktrees?.length) {
      const gwByName = new Map(g.worktrees.map((w) => [w.name, w]));
      worktrees = worktrees.map((w) => {
        const gw = gwByName.get(w.name);
        return gw ? { ...w, changes_count: gw.changes_count, ahead_count: gw.ahead_count } : w;
      });
    }
    return { ...s, changes_count: g.changes_count, ahead_count: g.ahead_count, worktrees };
  });
}

/** Query path for the lazy sidebar git badges, matching the list's created_by scope. */
export function sidebarGitPath(createdBy: 'me' | 'all' | number | null): string {
  return createdBy !== null ? `/sessions/sidebar-git?created_by=${createdBy}` : '/sessions/sidebar-git';
}

export function useSessions(options: UseSessionsOptions = {}) {
  const queryClient = useQueryClient();
  const { removeWorkspaceTab, openWorkspaceTabs } = useAppStore();

  const createdByParam = options.createdBy ?? null;

  const sessionsQuery = useQuery({
    queryKey: ['sessions', createdByParam],
    queryFn: async () => {
      const path = createdByParam !== null
        ? `/sessions?created_by=${createdByParam}`
        : '/sessions';
      return normalizeSessions(await api.get<unknown[]>(path));
    },
    retry: 1,
  });

  const gitStatusQuery = useQuery({
    queryKey: ['sidebar-git', createdByParam],
    queryFn: () => api.get<SessionGitStatus[]>(sidebarGitPath(createdByParam)),
    enabled: !!sessionsQuery.data,
    retry: 1,
  });

  const mergedSessions = useMemo<Session[] | undefined>(
    () => mergeSessionGitStatus(sessionsQuery.data, gitStatusQuery.data),
    [sessionsQuery.data, gitStatusQuery.data],
  );

  const createSessionMutation = useMutation({
    mutationFn: (data: CreateSessionRequest) => api.createSession(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['sessions'] });
      queryClient.invalidateQueries({ queryKey: ['project-sessions'] });
      queryClient.invalidateQueries({ queryKey: ['bot-tasks'] });
    },
  });

  const cleanupSession = (id: string) => {
    queryClient.cancelQueries({ queryKey: ['session', id] });
    queryClient.cancelQueries({ queryKey: ['session-tree-groups', id] });
    if (openWorkspaceTabs.includes(id)) {
      removeWorkspaceTab(id);
    }
    queryClient.removeQueries({ queryKey: ['session', id] });
    queryClient.removeQueries({ queryKey: ['session-tree-groups', id] });
  };

  const deleteSessionMutation = useMutation({
    mutationFn: async (id: string): Promise<WorktreeChangeStatus[] | null> => {
      try {
        await apiFetch<void>(`/sessions/${id}`, { method: 'DELETE', suppressError: false });
        return null;
      } catch (error) {
        if (error instanceof ApiError && error.status === 409) {
          const details = (error.body as { error?: { details?: unknown } })?.error?.details;
          return (details ?? []) as WorktreeChangeStatus[];
        }
        throw error;
      }
    },
    onSuccess: (_data, id) => {
      if (_data === null) {
        cleanupSession(id);
      }
      queryClient.invalidateQueries({ queryKey: ['sessions'] });
      queryClient.invalidateQueries({ queryKey: ['project-sessions'] });
      queryClient.invalidateQueries({ queryKey: ['bot-tasks'] });
    },
  });

  const forceDeleteSessionMutation = useMutation({
    mutationFn: (id: string) =>
      apiFetch<void>(`/sessions/${id}`, { method: 'DELETE', params: { force: true } }),
    onSuccess: (_data, id) => {
      cleanupSession(id);
      queryClient.invalidateQueries({ queryKey: ['sessions'] });
      queryClient.invalidateQueries({ queryKey: ['project-sessions'] });
      queryClient.invalidateQueries({ queryKey: ['bot-tasks'] });
    },
  });

  const archiveSessionMutation = useMutation({
    mutationFn: (id: string) =>
      apiFetch<void>(`/sessions/${id}/archive`, { method: 'POST' }),
    onSuccess: (_data, id) => {
      cleanupSession(id);
      queryClient.invalidateQueries({ queryKey: ['sessions'] });
      queryClient.invalidateQueries({ queryKey: ['sessions', 'archived'] });
      queryClient.invalidateQueries({ queryKey: ['project-sessions'] });
      queryClient.invalidateQueries({ queryKey: ['bot-tasks'] });
    },
  });

  const batchDeleteSessionsMutation = useMutation({
    mutationFn: ({ ids, force }: { ids: string[]; force: boolean }): Promise<BatchDeleteWorkspacesResult> =>
      batchDeleteWorkspaces(ids, force),
    onSuccess: (result) => {
      for (const id of result.accepted) {
        const sid = String(id);
        if (openWorkspaceTabs.includes(sid)) {
          removeWorkspaceTab(sid);
        }
      }
      queryClient.invalidateQueries({ queryKey: ['sessions'] });
      queryClient.invalidateQueries({ queryKey: ['project-sessions'] });
      queryClient.invalidateQueries({ queryKey: ['bot-tasks'] });
    },
  });

  return {
    sessions: mergedSessions,
    isLoading: sessionsQuery.isLoading,
    error: sessionsQuery.error,
    refetch: sessionsQuery.refetch,
    createSession: createSessionMutation.mutateAsync,
    deleteSession: deleteSessionMutation.mutateAsync,
    deleteSessionResult: deleteSessionMutation.data,
    isCreating: createSessionMutation.isPending,
    isDeleting: deleteSessionMutation.isPending || forceDeleteSessionMutation.isPending,
    forceDeleteSession: forceDeleteSessionMutation.mutate,
    archiveSession: archiveSessionMutation.mutateAsync,
    isArchiving: archiveSessionMutation.isPending,
    batchDeleteSessions: batchDeleteSessionsMutation.mutateAsync,
    isBatchDeleting: batchDeleteSessionsMutation.isPending,
  };
}

export function useArchivedSessions() {
  const queryClient = useQueryClient();

  const archivedQuery = useQuery({
    queryKey: ['sessions', 'archived'],
    queryFn: () => api.get<ArchivedSession[]>('/sessions/archived'),
    retry: 1,
  });

  const deleteArchivedMutation = useMutation({
    mutationFn: (id: string) =>
      apiFetch<void>(`/sessions/${id}`, { method: 'DELETE', params: { force: true } }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['sessions', 'archived'] });
    },
  });

  return {
    archivedSessions: archivedQuery.data,
    isLoading: archivedQuery.isLoading,
    deleteArchived: deleteArchivedMutation.mutateAsync,
    isDeleting: deleteArchivedMutation.isPending,
  };
}

export const MIN_CONTENT_SEARCH_CHARS = 4;

export function useSessionContentSearch(query: string) {
  const q = query.trim();
  const enabled = Array.from(q).length >= MIN_CONTENT_SEARCH_CHARS;
  const contentQuery = useQuery({
    queryKey: ['sessions', 'content-search', q],
    queryFn: () =>
      api.get<{ session_ids: number[] }>(
        `/sessions/search?q=${encodeURIComponent(q)}`
      ),
    enabled,
    staleTime: 30_000,
    retry: 1,
  });

  const contentMatchIds = useMemo(
    () => new Set((contentQuery.data?.session_ids ?? []).map(String)),
    [contentQuery.data]
  );

  return {
    contentMatchIds,
    isSearching: enabled && contentQuery.isFetching,
  };
}

export type { Session, CreateSessionRequest, ArchivedSession };

function sessionsQueryKey(scope: 'mine' | 'all') {
  return ['sessions', scope === 'mine' ? 'me' : 'all'] as const;
}

export function useMarkSessionDone(scope: 'mine' | 'all') {
  const qc = useQueryClient();
  const { t } = useTranslation('sessions');
  const inflight = useRef<Set<string>>(new Set());
  const cacheKey = useMemo(() => sessionsQueryKey(scope), [scope]);
  const [pendingIds, setPendingIds] = useState<Set<string>>(() => new Set());

  const setPending = (id: string, on: boolean) => {
    setPendingIds((prev) => {
      const has = prev.has(id);
      if (on === has) return prev;
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  };

  const patchStatus = (id: string, status: string) => {
    qc.setQueryData<Session[]>(cacheKey, (old) =>
      old?.map((s) => (String(s.id) === id ? { ...s, status: status as Session['status'] } : s))
    );
  };

  const undo = async (id: string, previousStatus: string) => {
    patchStatus(id, previousStatus);
    try {
      await unmarkSessionDone(id, previousStatus);
      qc.invalidateQueries({ queryKey: ['sessions'] });
    } catch (err) {
      patchStatus(id, 'done');
      if (err instanceof ApiError && err.status === 409) {
        toast.error(t('sidebar.markDone.undoStale'));
        qc.invalidateQueries({ queryKey: ['sessions'] });
      } else {
        console.error('unmark session done failed', err);
        toast.error(t('sidebar.markDone.undoError'));
      }
    }
  };

  const trigger = async (id: string | number) => {
    const key = String(id);
    if (inflight.current.has(key)) return;

    const list = qc.getQueryData<Session[]>(cacheKey) ?? [];
    const target = list.find((s) => String(s.id) === key);
    if (!target) return;
    const previousStatus = target.status;

    inflight.current.add(key);
    setPending(key, true);
    patchStatus(key, 'done');

    try {
      const result = await markSessionDone(key);
      qc.invalidateQueries({ queryKey: ['sessions'] });
      toast.success(t('sidebar.markDone.success'), {
        action: {
          label: t('sidebar.markDone.undo'),
          onClick: () => { void undo(key, previousStatus); },
        },
        duration: 5000,
      });
      if (result?.warnings?.length) {
        toast.warning(t('sidebar.markDone.partialSuccess'));
      }
    } catch (err) {
      await qc.cancelQueries({ queryKey: cacheKey });
      patchStatus(key, previousStatus);
      if (err instanceof ApiError && err.status === 409) {
        toast.error(t('sidebar.markDone.runningError'));
      } else {
        console.error('mark session done failed', err);
        toast.error(t('sidebar.markDone.error'));
      }
    } finally {
      inflight.current.delete(key);
      setPending(key, false);
    }
  };

  return { trigger, pendingIds };
}
