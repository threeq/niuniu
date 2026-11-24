// One-sentence connection pipeline: the chat card and Settings → 连接 share
// these shapes. A connection is a view over a provider + one credential + its
// project bindings; ids are credential ids.

export interface ConnectionOperation {
  name: string;
  method: string;
  path: string;
}

export interface ConnectionPreset {
  key: string;
  label: string;
  provider: string;
  auth_mode: string;
  fields: string[];
  operations: ConnectionOperation[];
  custom?: boolean;
}

export interface ConnectionStartResult {
  service: string;
  service_label: string;
  provider: string;
  auth_mode: string;
  credential_alias: string;
  credential_fields: string[];
  credential_url: string;
  expires_in_seconds: number;
  draft_id?: number;
  owner_type: string;
  owner_id: number;
  project_id: number;
  workspace_id?: number;
  operations: ConnectionOperation[];
  needs_admin?: boolean;
  detail?: string;
}

export interface ConnectionState {
  credential_present: boolean;
  provider_enabled: boolean;
  bound: boolean;
  connected: boolean;
  detail?: string;
}

export interface ConnectionApproveResult {
  connected: boolean;
  provider: string;
  source_key: string;
  project_id: number;
  verify?: {
    ok: boolean;
    status?: number;
    detail?: string;
  };
  detail?: string;
  next_action?: string;
}

export interface ConnectionProject {
  project_id: number;
  project_name: string;
  source_id: number;
  source_key: string;
}

export interface ConnectionView {
  id: number;
  service: string;
  label: string;
  provider: string;
  auth_mode: string;
  credential_alias: string;
  owner_type: 'user' | 'org';
  owner_id: number;
  status: 'connected' | 'unbound' | 'disabled';
  health_status?: string;
  last_verified_at?: string;
  projects: ConnectionProject[];
}
