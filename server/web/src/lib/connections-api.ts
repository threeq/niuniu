import { api } from './api';
import type {
  ConnectionApproveResult,
  ConnectionPreset,
  ConnectionStartResult,
  ConnectionState,
  ConnectionView,
} from '@/types/connection';

export interface OwnerScope {
  type: 'user' | 'org';
  id: number;
}

function ownerParams(owner?: OwnerScope): Record<string, string | number> {
  if (!owner || owner.type !== 'org' || owner.id <= 0) return {};
  return { owner_type: owner.type, owner_id: owner.id };
}

export const connectionsApi = {
  catalog: (): Promise<ConnectionPreset[]> =>
    api.get<{ data: ConnectionPreset[] }>('/me/connections/catalog').then(r => r.data),

  list: (owner?: OwnerScope): Promise<ConnectionView[]> =>
    api
      .get<{ data: ConnectionView[] }>('/me/connections', { params: ownerParams(owner) })
      .then(r => r.data),

  start: (body: {
    workspace_id?: number;
    project_id?: number;
    service: string;
    name?: string;
    auth_mode?: string;
    rotate_credential_id?: number;
  }): Promise<ConnectionStartResult> =>
    api.post<{ data: ConnectionStartResult }>('/me/connections/start', body).then(r => r.data),

  state: (q: {
    workspace_id?: number;
    project_id?: number;
    provider: string;
    alias: string;
  }): Promise<ConnectionState> =>
    api
      .get<{ data: ConnectionState }>('/me/connections/state', {
        params: {
          workspace_id: q.workspace_id,
          project_id: q.project_id,
          provider: q.provider,
          alias: q.alias,
        },
      })
      .then(r => r.data),

  approve: (body: {
    workspace_id?: number;
    project_id?: number;
    provider: string;
    alias: string;
    draft_id?: number;
    source_key?: string;
  }): Promise<ConnectionApproveResult> =>
    api.post<{ data: ConnectionApproveResult }>('/me/connections/approve', body).then(r => r.data),

  rotate: (credentialId: number, projectId?: number): Promise<ConnectionStartResult> =>
    api
      .post<{ data: ConnectionStartResult }>('/me/connections/rotate', {
        credential_id: credentialId,
        project_id: projectId,
      })
      .then(r => r.data),

  bind: (credentialId: number, projectId: number): Promise<unknown> =>
    api.post('/me/connections/bind', { credential_id: credentialId, project_id: projectId }),

  unbind: (projectId: number, sourceId: number): Promise<void> =>
    api.post('/me/connections/unbind', { project_id: projectId, source_id: sourceId }),

  delete: (credentialId: number): Promise<void> =>
    api.delete(`/me/connections/${credentialId}`),
};
