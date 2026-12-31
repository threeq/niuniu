export type ScheduleSource =
  | 'bot_automation'
  | 'workspace_schedule'
  | 'managed_task'
  | 'agent_native'
  | 'project_system';

export interface ScheduleOverviewCapabilities {
  can_toggle: boolean;
  can_edit: boolean;
  can_trigger: boolean;
  can_delete: boolean;
  can_view_history: boolean;
  can_pause: boolean;
  can_resume: boolean;
  read_only: boolean;
  manageable_by?: 'bot' | 'workspace' | 'project' | 'engine' | 'system' | string;
  read_only_reason?: string;
}

export interface ScheduleOverviewItem {
  key: string;
  source: ScheduleSource;
  source_id: string;
  kind?: string;
  name: string;
  description?: string;
  schedule_kind: string;
  expression?: string;
  timezone?: string;
  enabled: boolean;
  status: string;
  next_run_at: string | null;
  last_run_at: string | null;
  last_run_status?: string;
  last_error?: string;
  trigger_kind: string;
  action_type?: string;
  action_summary?: string;
  action_kind?: string;
  session_id?: number;
  workspace_name?: string;
  project_id?: number;
  project_name?: string;
  bot_id?: number;
  bot_name?: string;
  /** Attribution scope for project/system items ("project" | "system"). */
  scope?: 'project' | 'system' | string;
  agent_session_id?: string;
  engine?: string;
  storage_path?: string;
  capabilities: ScheduleOverviewCapabilities;
  created_at?: string;
  updated_at?: string;
}

export interface ScheduleOverviewGroup {
  source: ScheduleSource;
  count: number;
  items: ScheduleOverviewItem[];
}

export interface ScheduleOverviewStats {
  total: number;
  enabled: number;
  upcoming: number;
  failed: number;
}

export interface ScheduleOverview {
  generated_at: string;
  scope: 'bot' | 'workspace' | 'owner' | 'global';
  bot_id?: number;
  session_id?: number;
  stats: ScheduleOverviewStats;
  groups: ScheduleOverviewGroup[];
  items: ScheduleOverviewItem[];
}
