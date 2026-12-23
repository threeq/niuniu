import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { botApi } from '@/lib/bot-api';
import type {
  CreateBotInput,
  CreateBotTaskInput,
  UpdateBotInput,
  UpdateBotTaskInput,
} from '@/types/bot';

const BOTS_KEY = ['bots'] as const;

function botKey(botId: number | string) {
  return ['bots', String(botId)] as const;
}

function botTasksKey(botId: number | string, includeArchived: boolean) {
  return ['bot-tasks', String(botId), includeArchived ? 'all' : 'active'] as const;
}

export function useBots() {
  return useQuery({
    queryKey: ['bots'],
    queryFn: () => botApi.list(),
    retry: 1,
    refetchInterval: 30_000,
  });
}

export function useBot(botId: number | string | undefined) {
  return useQuery({
    queryKey: botKey(botId ?? ''),
    queryFn: () => botApi.get(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useBotProjects(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-projects', String(botId ?? '')],
    queryFn: () => botApi.listProjects(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useBotTasks(
  botId: number | string | undefined,
  options: { includeArchived?: boolean; enabled?: boolean } = {},
) {
  const includeArchived = options.includeArchived ?? false;
  return useQuery({
    queryKey: botTasksKey(botId ?? '', includeArchived),
    queryFn: () => botApi.listTasks(botId!, includeArchived),
    enabled: (botId !== undefined && botId !== '') && options.enabled !== false,
    retry: 1,
    refetchInterval: 15_000,
  });
}

export function useBotTask(
  botId: number | string | undefined,
  taskId: number | string | undefined,
) {
  return useQuery({
    queryKey: ['bot-task', String(botId ?? ''), String(taskId ?? '')],
    queryFn: () => botApi.getTask(botId!, taskId!),
    enabled: botId !== undefined && botId !== '' && taskId !== undefined && taskId !== '',
    retry: 1,
    refetchInterval: 10_000,
  });
}

export function useBotRuns(botId: number | string | undefined, taskId?: number | string) {
  return useQuery({
    queryKey: ['bot-runs', String(botId ?? ''), taskId !== undefined ? String(taskId) : 'all'],
    queryFn: () => botApi.listRuns(botId!, taskId),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useBotMainWorkspace(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-main', String(botId ?? '')],
    queryFn: () => botApi.openMain(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    staleTime: 5 * 60_000,
    refetchOnWindowFocus: false,
  });
}

export function useCreateBot() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateBotInput) => botApi.create(input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOTS_KEY });
    },
  });
}

export function useUpdateBot(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: UpdateBotInput) => botApi.update(botId, input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOTS_KEY });
      qc.invalidateQueries({ queryKey: botKey(botId) });
      qc.invalidateQueries({ queryKey: ['bot-main', String(botId)] });
      qc.invalidateQueries({ queryKey: ['bot-projects', String(botId)] });
    },
  });
}

export function useDeleteBot() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (botId: number | string) => botApi.remove(botId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOTS_KEY });
      qc.invalidateQueries({ queryKey: ['workspaces'] });
    },
  });
}

export function useAddBotProject(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ projectId, isDefault }: { projectId: number; isDefault?: boolean }) =>
      botApi.addProject(botId, projectId, isDefault ?? false),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-projects', String(botId)] });
      qc.invalidateQueries({ queryKey: botKey(botId) });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
    },
  });
}

export function useRemoveBotProject(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (projectId: number) => botApi.removeProject(botId, projectId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-projects', String(botId)] });
      qc.invalidateQueries({ queryKey: botKey(botId) });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
    },
  });
}

export function useSetBotDefaultProject(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (projectId: number) => botApi.setDefaultProject(botId, projectId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-projects', String(botId)] });
      qc.invalidateQueries({ queryKey: botKey(botId) });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
    },
  });
}

export function useResetBotMain(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => botApi.resetMain(botId),
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ['bot-main', String(botId)] });
      qc.invalidateQueries({ queryKey: ['workspace', String(res.workspace.id)] });
      qc.invalidateQueries({ queryKey: botKey(botId) });
    },
  });
}

export function useCreateBotTask(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateBotTaskInput) => botApi.createTask(botId, input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
      qc.invalidateQueries({ queryKey: ['workspaces'] });
    },
  });
}

export function useUpdateBotTask(botId: number | string, taskId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: UpdateBotTaskInput) => botApi.updateTask(botId, taskId, input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: ['bot-task', String(botId), String(taskId)] });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
      qc.invalidateQueries({ queryKey: ['workspaces'] });
    },
  });
}

export function useArchiveBotTask(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (taskId: number | string) =>
      botApi.updateTask(botId, taskId, { status: 'archived' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
    },
  });
}

export function useRestoreBotTask(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (taskId: number | string) => botApi.restoreTask(botId, taskId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
    },
  });
}

export function useDeleteBotTask(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (taskId: number | string) => botApi.deleteTask(botId, taskId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
      qc.invalidateQueries({ queryKey: ['workspaces'] });
    },
  });
}
