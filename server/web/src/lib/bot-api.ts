import { api, apiFetch } from '@/lib/api';
import type {
  Bot,
  BotMainOpenResponse,
  BotMainResetResponse,
  BotProject,
  BotRun,
  BotTask,
  CreateBotInput,
  CreateBotTaskInput,
  UpdateBotInput,
  UpdateBotTaskInput,
} from '@/types/bot';

export const botApi = {
  list: () => api.get<Bot[]>('/bots'),
  get: (botId: number | string) => api.get<Bot>(`/bots/${botId}`),
  create: (input: CreateBotInput) => api.post<Bot>('/bots', input),
  update: (botId: number | string, input: UpdateBotInput) =>
    api.patch<Bot>(`/bots/${botId}`, input),
  remove: (botId: number | string) => api.delete<void>(`/bots/${botId}`),

  openMain: (botId: number | string) =>
    api.post<BotMainOpenResponse>(`/bots/${botId}/main/open`, {}),
  resetMain: (botId: number | string) =>
    api.post<BotMainResetResponse>(`/bots/${botId}/main/reset`, {}),

  listProjects: (botId: number | string) =>
    api.get<BotProject[]>(`/bots/${botId}/projects`),
  addProject: (botId: number | string, projectId: number, isDefault = false) =>
    api.post<BotProject>(`/bots/${botId}/projects`, {
      project_id: projectId,
      is_default: isDefault,
    }),
  removeProject: (botId: number | string, projectId: number) =>
    api.delete<void>(`/bots/${botId}/projects/${projectId}`),
  setDefaultProject: (botId: number | string, projectId: number) =>
    api.post<Bot>(`/bots/${botId}/projects/${projectId}/default`, {}),

  listTasks: (botId: number | string, includeArchived = false) =>
    api.get<BotTask[]>(`/bots/${botId}/tasks`, {
      params: includeArchived ? { include_archived: 1 } : undefined,
    }),
  getTask: (botId: number | string, taskId: number | string) =>
    api.get<BotTask>(`/bots/${botId}/tasks/${taskId}`),
  createTask: (botId: number | string, input: CreateBotTaskInput) =>
    apiFetch<BotTask>(`/bots/${botId}/tasks`, {
      method: 'POST',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  updateTask: (botId: number | string, taskId: number | string, input: UpdateBotTaskInput) =>
    apiFetch<BotTask>(`/bots/${botId}/tasks/${taskId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
      suppressError: true,
    }),
  deleteTask: (botId: number | string, taskId: number | string) =>
    api.delete<void>(`/bots/${botId}/tasks/${taskId}`),
  archiveTask: (botId: number | string, taskId: number | string) =>
    api.post<BotTask>(`/bots/${botId}/tasks/${taskId}/archive`, {}),
  restoreTask: (botId: number | string, taskId: number | string) =>
    api.post<BotTask>(`/bots/${botId}/tasks/${taskId}/restore`, {}),

  listRuns: (botId: number | string, taskId?: number | string) =>
    api.get<BotRun[]>(`/bots/${botId}/runs`, {
      params: taskId !== undefined ? { task_id: taskId } : undefined,
    }),
};
