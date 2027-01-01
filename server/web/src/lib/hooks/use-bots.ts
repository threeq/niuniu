import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  botApi,
  botAssetApi,
  botGroupApi,
  botAutomationApi,
  botMemoryApi,
  botObservabilityApi,
  botSafetyApi,
} from '@/lib/bot-api';
import { sceneApi } from '@/lib/api';
import type {
  TaskSceneSelectionPreviewInput,
  BotEmergencyRollbackInput,
  BotMemoryHubParams,
  BotMemoryListParams,
  BotSecurityAuditParams,
  BotSessionResetTarget,
  UpdateBotMemoryInput,
  BotStatsParams,
  SendBotTaskMessageInput,
  CreateBotAutomationInput,
  UpdateBotAutomationInput,
  CreateBotInput,
  CreateBotGroupInput,
  SendBotGroupMessageInput,
  UpdateBotGroupInput,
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
    // scope=all returns the caller's personal Bots plus every org they belong
    // to (shared org Bots are visible to all org members).
    queryFn: () => botApi.list(undefined, { scope: 'all' }),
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

export function useBotTaskPlan(
  botId: number | string | undefined,
  taskId?: number | string,
) {
  return useQuery({
    queryKey: ['bot-task-plan', String(botId ?? ''), String(taskId ?? '')],
    queryFn: () => botApi.getTaskPlan(botId!, taskId),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    refetchInterval: 10_000,
  });
}

export function useBotTaskMessages(
  botId: number | string | undefined,
  taskId: number | string | undefined,
  options: { enabled?: boolean } = {},
) {
  return useQuery({
    queryKey: ['bot-task-messages', String(botId ?? ''), String(taskId ?? '')],
    queryFn: () => botApi.listTaskMessages(botId!, taskId!),
    enabled:
      botId !== undefined && botId !== '' && taskId !== undefined && taskId !== '' &&
      options.enabled !== false,
    retry: 1,
    refetchInterval: 5_000,
  });
}

export function useSendBotTaskMessage(botId: number | string, taskId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: SendBotTaskMessageInput) => botApi.sendTaskMessage(botId, taskId, input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-task-messages', String(botId), String(taskId)] });
      qc.invalidateQueries({ queryKey: ['bot-task', String(botId), String(taskId)] });
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
    },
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
    queryFn: async () => {
      const res = await botApi.getMain(botId!);
      return { bot: res.bot, workspace: res.session, main_session_id: res.main_session_id };
    },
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
      qc.invalidateQueries({ queryKey: ['sessions'] });
      qc.invalidateQueries({ queryKey: ['project-sessions'] });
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
      qc.invalidateQueries({ queryKey: ['session', String(res.workspace.id)] });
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
      qc.invalidateQueries({ queryKey: ['sessions'] });
      qc.invalidateQueries({ queryKey: ['project-sessions'] });
    },
  });
}

export function usePreviewBotTaskSceneSelection(botId: number | string) {
  return useMutation({
    mutationFn: (input: TaskSceneSelectionPreviewInput) =>
      botApi.previewTaskSceneSelection(botId, input),
  });
}

export function useAccessibleScenes(enabled = true) {
  return useQuery({
    queryKey: ['scenes', 'accessible'],
    queryFn: () => sceneApi.list(),
    enabled,
    retry: 1,
    staleTime: 30_000,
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
      qc.invalidateQueries({ queryKey: ['sessions'] });
      qc.invalidateQueries({ queryKey: ['project-sessions'] });
    },
  });
}

export function useStartBotTask(botId: number | string, taskId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => botApi.startTask(botId, taskId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: ['bot-task', String(botId), String(taskId)] });
      qc.invalidateQueries({ queryKey: ['bot-runs', String(botId)] });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
      qc.invalidateQueries({ queryKey: ['sessions'] });
      qc.invalidateQueries({ queryKey: ['project-sessions'] });
    },
  });
}

export function useStopBotTask(botId: number | string, taskId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => botApi.stopTask(botId, taskId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: ['bot-task', String(botId), String(taskId)] });
      qc.invalidateQueries({ queryKey: ['bot-runs', String(botId)] });
      qc.invalidateQueries({ queryKey: BOTS_KEY });
      qc.invalidateQueries({ queryKey: ['sessions'] });
      qc.invalidateQueries({ queryKey: ['project-sessions'] });
    },
  });
}

export function useArchiveBotTask(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (taskId: number | string) => botApi.archiveTask(botId, taskId),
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
      qc.invalidateQueries({ queryKey: ['sessions'] });
      qc.invalidateQueries({ queryKey: ['project-sessions'] });
    },
  });
}

export function useBotAssets(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-assets', String(botId ?? '')],
    queryFn: () => botAssetApi.list(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useBotAssetVersions(botId: number | string | undefined, assetId: number | undefined) {
  return useQuery({
    queryKey: ['bot-asset-versions', String(botId ?? ''), String(assetId ?? '')],
    queryFn: () => botAssetApi.listVersions(botId!, assetId!),
    enabled: botId !== undefined && botId !== '' && assetId !== undefined,
    retry: 1,
  });
}

export function useBotPendingAssetVersions(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-pending-versions', String(botId ?? '')],
    queryFn: () => botAssetApi.listPending(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useBotAuditEvents(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-audit', String(botId ?? '')],
    queryFn: () => botAssetApi.listAudit(botId!, 100),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useBotMemories(
  botId: number | string | undefined,
  params?: BotMemoryListParams,
) {
  return useQuery({
    queryKey: ['bot-memories', String(botId ?? ''), params ?? {}],
    queryFn: () => botMemoryApi.list(botId!, params),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    // Main-chat agent writes land in bot_memories via MCP while the panel is
    // open; poll so they appear without a restart.
    refetchInterval: 5_000,
  });
}

export function useBotMemoryVersions(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-memory-versions', String(botId ?? '')],
    queryFn: () => botMemoryApi.listVersions(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    refetchInterval: 15_000,
  });
}

function invalidateBotAssetQueries(qc: ReturnType<typeof useQueryClient>, botId: number | string) {
  qc.invalidateQueries({ queryKey: ['bot-assets', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-asset-versions', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-pending-versions', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-audit', String(botId)] });
}

export function useCreateBotAsset(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof botAssetApi.create>[1]) =>
      botAssetApi.create(botId, input),
    onSuccess: () => invalidateBotAssetQueries(qc, botId),
  });
}

export function useUpdateBotAsset(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      assetId,
      ...input
    }: { assetId: number } & Parameters<typeof botAssetApi.update>[2]) =>
      botAssetApi.update(botId, assetId, input),
    onSuccess: () => invalidateBotAssetQueries(qc, botId),
  });
}

export function useRollbackBotAsset(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ assetId, version, summary }: { assetId: number; version: number; summary?: string }) =>
      botAssetApi.rollback(botId, assetId, version, summary),
    onSuccess: () => invalidateBotAssetQueries(qc, botId),
  });
}

export function useApproveBotAssetVersion(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (versionId: number) => botAssetApi.approve(botId, versionId),
    onSuccess: () => invalidateBotAssetQueries(qc, botId),
  });
}

export function useRejectBotAssetVersion(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ versionId, reason }: { versionId: number; reason?: string }) =>
      botAssetApi.reject(botId, versionId, reason),
    onSuccess: () => invalidateBotAssetQueries(qc, botId),
  });
}

export function usePromoteBotAutomationDraft(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (assetId: number) => botAssetApi.promoteAutomation(botId, assetId),
    onSuccess: () => {
      invalidateBotAssetQueries(qc, botId);
      invalidateBotAutomationQueries(qc, botId);
    },
  });
}

function invalidateBotMemoryQueries(
  qc: ReturnType<typeof useQueryClient>,
  botId: number | string,
) {
  qc.invalidateQueries({ queryKey: ['bot-memories', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-memory-versions', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-audit', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-memory-overview', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-memory-session', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-memory-agent', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-memory-local', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-memory-project', String(botId)] });
}

export function useCreateBotMemory(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof botMemoryApi.create>[1]) =>
      botMemoryApi.create(botId, input),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}

export function useUpdateBotMemory(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ memoryId, ...input }: { memoryId: number } & UpdateBotMemoryInput) =>
      botMemoryApi.update(botId, memoryId, input),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}


export function useDeleteBotMemory(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ memoryId, confirm = false }: { memoryId: number; confirm?: boolean }) =>
      botMemoryApi.remove(botId, memoryId, confirm),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}

export function useRestoreBotMemory(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (memoryId: number) => botMemoryApi.restore(botId, memoryId),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}

export function useRunBotMemoryUpkeep(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => botMemoryApi.runUpkeep(botId),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}

export function useUndoBotMemoryVersion(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (versionId: number) => botMemoryApi.undoVersion(botId, versionId),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}

export function useBotMemoryOverview(
  botId: number | string | undefined,
  params?: BotMemoryHubParams,
) {
  return useQuery({
    queryKey: ['bot-memory-overview', String(botId ?? ''), params ?? {}],
    queryFn: () => botMemoryApi.overview(botId!, params),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    refetchInterval: 15_000,
  });
}

export function useBotSessionMemory(
  botId: number | string | undefined,
  workspaceId?: number,
) {
  return useQuery({
    queryKey: ['bot-memory-session', String(botId ?? ''), workspaceId ?? 'default'],
    queryFn: () => botMemoryApi.session(botId!, workspaceId),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useResetBotSessionMemory(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { session_id?: number; targets: BotSessionResetTarget[]; confirm: boolean }) =>
      botMemoryApi.resetSession(botId, input),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}

export function useBotAgentNativeMemory(
  botId: number | string | undefined,
  params?: BotMemoryHubParams,
) {
  return useQuery({
    queryKey: ['bot-memory-agent', String(botId ?? ''), params ?? {}],
    queryFn: () => botMemoryApi.agentNative(botId!, params),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useDeleteBotAgentNativeMemory(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { session_id?: number; layer: 'user' | 'project'; id: string; confirm: boolean }) =>
      botMemoryApi.deleteAgentNative(botId, input),
    onSuccess: () => invalidateBotMemoryQueries(qc, botId),
  });
}

export function useBotLocalMemory(
  botId: number | string | undefined,
  workspaceId?: number,
) {
  return useQuery({
    queryKey: ['bot-memory-local', String(botId ?? ''), workspaceId ?? 'default'],
    queryFn: () => botMemoryApi.local(botId!, workspaceId !== undefined ? { session_id: workspaceId } : undefined),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export function useBotProjectMemoryContext(
  botId: number | string | undefined,
  projectId?: number,
  workspaceId?: number,
) {
  return useQuery({
    queryKey: ['bot-memory-project', String(botId ?? ''), projectId ?? 'default', workspaceId ?? 'default'],
    queryFn: () => botMemoryApi.projectContext(botId!, { project_id: projectId, session_id: workspaceId }),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

function invalidateBotAutomationQueries(qc: ReturnType<typeof useQueryClient>, botId: number | string) {
  qc.invalidateQueries({ queryKey: ['bot-automations', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-automation-runs', String(botId)] });
  qc.invalidateQueries({ queryKey: ['global-automations'] });
  qc.invalidateQueries({ queryKey: ['schedule-overview'] });
}

export function useBotAutomations(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-automations', String(botId ?? '')],
    queryFn: () => botAutomationApi.list(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    refetchInterval: 30_000,
  });
}

export function useBotAutomationRuns(
  botId: number | string | undefined,
  automationId: number | string | undefined,
  options: { enabled?: boolean } = {},
) {
  return useQuery({
    queryKey: ['bot-automation-runs', String(botId ?? ''), String(automationId ?? '')],
    queryFn: () => botAutomationApi.listRuns(botId!, automationId!),
    enabled:
      botId !== undefined && botId !== '' &&
      automationId !== undefined && automationId !== '' &&
      options.enabled !== false,
    retry: 1,
  });
}

export function useCreateBotAutomation(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateBotAutomationInput) => botAutomationApi.create(botId, input),
    onSuccess: () => invalidateBotAutomationQueries(qc, botId),
  });
}

export function useUpdateBotAutomation(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ automationId, input }: { automationId: number | string; input: UpdateBotAutomationInput }) =>
      botAutomationApi.update(botId, automationId, input),
    onSuccess: () => invalidateBotAutomationQueries(qc, botId),
  });
}

export function useDeleteBotAutomation(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (automationId: number | string) => botAutomationApi.remove(botId, automationId),
    onSuccess: () => invalidateBotAutomationQueries(qc, botId),
  });
}

export function useSetBotAutomationEnabled(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ automationId, enabled }: { automationId: number | string; enabled: boolean }) =>
      enabled ? botAutomationApi.enable(botId, automationId) : botAutomationApi.disable(botId, automationId),
    onSuccess: () => invalidateBotAutomationQueries(qc, botId),
  });
}

export function useTriggerBotAutomation(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ automationId, input }: { automationId: number | string; input?: Record<string, unknown> }) =>
      botAutomationApi.trigger(botId, automationId, input),
    onSuccess: () => {
      invalidateBotAutomationQueries(qc, botId);
      qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
      qc.invalidateQueries({ queryKey: ['bot-runs', String(botId)] });
      qc.invalidateQueries({ queryKey: ['bot-assets', String(botId)] });
      qc.invalidateQueries({ queryKey: ['bot-audit', String(botId)] });
    },
  });
}

function invalidateBotObservabilityQueries(qc: ReturnType<typeof useQueryClient>, botId: number | string) {
  qc.invalidateQueries({ queryKey: ['bot-stats', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-evaluation', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-security-audit', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-safety', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-audit', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-tasks', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-runs', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-assets', String(botId)] });
  qc.invalidateQueries({ queryKey: ['bot-automations', String(botId)] });
  qc.invalidateQueries({ queryKey: BOTS_KEY });
  qc.invalidateQueries({ queryKey: botKey(botId) });
}

export function useBotStats(
  botId: number | string | undefined,
  params?: BotStatsParams,
  options: { enabled?: boolean } = {},
) {
  return useQuery({
    queryKey: ['bot-stats', String(botId ?? ''), JSON.stringify(params ?? {})],
    queryFn: () => botObservabilityApi.stats(botId!, params),
    enabled: botId !== undefined && botId !== '' && options.enabled !== false,
    retry: 1,
    refetchInterval: 30_000,
  });
}

export function useBotEvaluation(botId: number | string | undefined, windowDays = 7) {
  return useQuery({
    queryKey: ['bot-evaluation', String(botId ?? ''), windowDays],
    queryFn: () => botObservabilityApi.evaluation(botId!, windowDays),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    refetchInterval: 30_000,
  });
}

export function useBotSecurityAudit(
  botId: number | string | undefined,
  params?: BotSecurityAuditParams,
) {
  return useQuery({
    queryKey: ['bot-security-audit', String(botId ?? ''), JSON.stringify(params ?? {})],
    queryFn: () => botObservabilityApi.securityAudit(botId!, params),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    refetchInterval: 30_000,
  });
}

export function useBotSafety(botId: number | string | undefined) {
  return useQuery({
    queryKey: ['bot-safety', String(botId ?? '')],
    queryFn: () => botSafetyApi.state(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
    refetchInterval: 15_000,
  });
}

export function useBotKillSwitch(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ enabled, reason }: { enabled: boolean; reason?: string }) =>
      botSafetyApi.setKillSwitch(botId, enabled, reason),
    onSuccess: () => invalidateBotObservabilityQueries(qc, botId),
  });
}

export function useSetBotPaused(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ paused, reason }: { paused: boolean; reason?: string }) =>
      paused ? botSafetyApi.pause(botId, reason) : botSafetyApi.resume(botId, reason),
    onSuccess: () => invalidateBotObservabilityQueries(qc, botId),
  });
}

export function useStopAllBotAutomations(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (reason?: string) => botSafetyApi.stopAllAutomations(botId, reason),
    onSuccess: () => invalidateBotObservabilityQueries(qc, botId),
  });
}

export function useEmergencyBotRollback(botId: number | string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input?: BotEmergencyRollbackInput) => botSafetyApi.emergencyRollback(botId, input),
    onSuccess: () => invalidateBotObservabilityQueries(qc, botId),
  });
}

const BOT_GROUPS_KEY = ['bot-groups'] as const;
const BOT_GROUPS_FOR_BOT_KEY = ['bot-groups', 'for-bot'] as const;

function botGroupKey(groupId: number | string) {
  return ['bot-groups', String(groupId)] as const;
}

export function useBotGroups() {
  return useQuery({
    queryKey: BOT_GROUPS_KEY,
    queryFn: () => botGroupApi.list({ scope: 'all' }),
    retry: 1,
    refetchInterval: 30_000,
  });
}

export function useBotGroupsForBot(botId: number | string | undefined) {
  return useQuery({
    queryKey: [...BOT_GROUPS_FOR_BOT_KEY, String(botId ?? '')],
    queryFn: () => botGroupApi.listForBot(botId!),
    enabled: botId !== undefined && botId !== '',
    retry: 1,
  });
}

export interface BotGroupMembershipIndex {
  /** botId -> ids of groups the bot belongs to */
  groupIdsByBot: Map<number, number[]>;
  /** groupId -> ids of member bots */
  botIdsByGroup: Map<number, number[]>;
  isLoading: boolean;
}

export function useBotGroupMembership(
  groups: Array<{ id: number; owner_type: string; owner_id: number }> | undefined,
): BotGroupMembershipIndex {
  const list = groups ?? [];
  const memberQueries = useQueries({
    queries: list.map((group) => ({
      queryKey: [...botGroupKey(group.id), 'members', `${group.owner_type}:${group.owner_id}`],
      queryFn: () => botGroupApi.listMembers(group.id, `${group.owner_type}:${group.owner_id}`),
      retry: 1,
    })),
  });

  const groupIdsByBot = new Map<number, number[]>();
  const botIdsByGroup = new Map<number, number[]>();
  list.forEach((group, idx) => {
    const members = memberQueries[idx]?.data ?? [];
    const botIds: number[] = [];
    for (const member of members) {
      botIds.push(member.bot_id);
      const existing = groupIdsByBot.get(member.bot_id);
      if (existing) existing.push(group.id);
      else groupIdsByBot.set(member.bot_id, [group.id]);
    }
    botIdsByGroup.set(group.id, botIds);
  });

  return {
    groupIdsByBot,
    botIdsByGroup,
    isLoading: memberQueries.some((q) => q.isLoading),
  };
}

export function useBotGroupMembers(groupId: number | string | undefined, owner?: string) {
  return useQuery({
    queryKey: [...botGroupKey(groupId ?? ''), 'members', owner ?? ''],
    queryFn: () => botGroupApi.listMembers(groupId!, owner),
    enabled: groupId !== undefined && groupId !== '',
    retry: 1,
  });
}

export function useBotGroupMessages(groupId: number | string | undefined, owner?: string) {
  return useQuery({
    queryKey: [...botGroupKey(groupId ?? ''), 'messages', owner ?? ''],
    queryFn: () => botGroupApi.listMessages(groupId!, owner, { limit: 50 }),
    enabled: groupId !== undefined && groupId !== '',
    retry: 1,
  });
}

export function useCreateBotGroup() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateBotGroupInput) => botGroupApi.create(input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOT_GROUPS_KEY });
    },
  });
}

export function useUpdateBotGroup(groupId: number | string, owner?: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: UpdateBotGroupInput) => botGroupApi.update(groupId, input, owner),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOT_GROUPS_KEY });
      qc.invalidateQueries({ queryKey: botGroupKey(groupId) });
    },
  });
}

export function useDeleteBotGroup() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ groupId, owner }: { groupId: number | string; owner?: string }) =>
      botGroupApi.remove(groupId, owner),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOT_GROUPS_KEY });
      qc.invalidateQueries({ queryKey: BOT_GROUPS_FOR_BOT_KEY });
    },
  });
}

export function useAddBotGroupMember(groupId: number | string, owner?: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ botId, role }: { botId: number; role?: 'member' | 'moderator' }) =>
      botGroupApi.addMember(groupId, botId, owner, role ?? 'member'),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOT_GROUPS_KEY });
      qc.invalidateQueries({ queryKey: botGroupKey(groupId) });
      qc.invalidateQueries({ queryKey: BOT_GROUPS_FOR_BOT_KEY });
    },
  });
}

export function useRemoveBotGroupMember(groupId: number | string, owner?: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (botId: number) => botGroupApi.removeMember(groupId, botId, owner),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: BOT_GROUPS_KEY });
      qc.invalidateQueries({ queryKey: botGroupKey(groupId) });
      qc.invalidateQueries({ queryKey: BOT_GROUPS_FOR_BOT_KEY });
    },
  });
}

export function useSendBotGroupMessage(groupId: number | string, owner?: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: SendBotGroupMessageInput) =>
      botGroupApi.sendMessage(groupId, input, owner),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: botGroupKey(groupId) });
    },
  });
}

export function useRetryBotGroupDelivery(groupId: number | string, owner?: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ messageId, targetBotId }: { messageId: number; targetBotId?: number }) =>
      botGroupApi.retryDelivery(groupId, messageId, targetBotId, owner),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: botGroupKey(groupId) });
    },
  });
}
