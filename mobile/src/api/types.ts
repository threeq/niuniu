// API types — aligned with backend Go types (unified Session model)

export interface Project {
  id: number;
  name: string;
  description?: string;
  status?: string;
  color?: string;
  default_cli_type?: string;
  ws_stats?: WsStatusStat[];
  created_at: string;
  updated_at: string;
}

// Session count grouped by sessions.status, e.g. { status: "running", count: 3 }.
// Mirrors server/internal/api/response.go WsStatusStat.
export interface WsStatusStat {
  status: string;
  count: number;
}

export type SessionKind = 'main' | 'agent' | 'terminal';

export type SessionStatus =
  | 'queued'
  | 'running'
  | 'needs_review'
  | 'waiting_human'
  | 'attention'
  | 'blocked'
  | 'done'
  | 'failed'
  | 'cancelled'
  | 'archived';

export interface SessionRuntime {
  agent_status?: string;
  agent_session_id?: string;
  runtime_status?: string;
}

export interface TaskStatsDTO {
  total: number;
  completed: number;
  current_task?: string;
}

export interface BgTaskHighlight {
  kind: 'bash' | 'subagent' | 'wakeup';
  title: string;
  started_at?: string;
  scheduled_for?: string;
}

export interface BgTaskAggregateDTO {
  agent_busy: boolean;
  bash_count: number;
  wakeup_count: number;
  subagent_count: number;
  cron_count: number;
  highlight?: BgTaskHighlight;
}

export interface WorktreeSidebarDTO {
  name: string;
  repo_name: string;
  branch: string;
  base_branch: string;
  changes_count: number;
  ahead_count: number;
}

// Normalized unified Session shape. Mirrors server/internal/api
// SessionResponse / WorkspaceResponse / BotTaskResponse.
export interface Session {
  id: string;
  session_id: number;
  kind: SessionKind;
  title: string;
  name: string;
  project_id: number | null;
  project_name?: string | null;
  bot_id: number | null;
  bot_name?: string | null;
  parent_session_id: number | null;
  status: SessionStatus;
  status_reason?: string;
  source: string;
  source_ref?: string;
  goal_condition?: string;
  contract?: unknown;
  metadata?: Record<string, unknown> | null;
  workspace_owned?: number;
  auto_start?: number;
  path?: string;
  cli_type?: string;
  runtime?: SessionRuntime;
  agent_status?: string;
  is_studio?: number;
  is_archived?: number;
  archived_at?: string | null;
  changes_count?: number;
  ahead_count?: number;
  message_count?: number | null;
  last_message_at?: string | null;
  schedule_count?: number;
  task_stats?: TaskStatsDTO;
  worktrees?: WorktreeSidebarDTO[];
  bg_tasks?: BgTaskAggregateDTO;
  created_at: string;
  updated_at: string;
  last_activity_at?: string;
  result?: unknown;
}

export interface ProjectSessionGroup {
  bot_id: number | null;
  bot_name: string | null;
  sessions: Session[];
}

export interface ProjectSessionsResponse {
  groups: ProjectSessionGroup[];
}

export interface AgentMessage {
  id: string;
  sessionId: number;
  role: string;
  content: string;
  messageId: string;
  eventType: string;
  toolName?: string;
  toolInput?: string;
  toolUseId?: string;
  isError?: boolean;
  costUsd?: number;
  numTurns?: number;
  durationMs?: number;
  attachments?: string;
  createdAt: number;
}

export interface AgentMessagesResponse {
  messages: AgentMessage[];
  hasMore: boolean;
}

export interface ChatAttachment {
  path: string;       // server-relative, e.g. ".attachments/foo.png"
  name: string;
  type: 'upload';
  mimeType: string;
  size: number;
  localUri?: string;  // mobile-only: local file URI for thumbnail preview
}

export interface AttachmentUploadResponse {
  name: string;
  path: string;
  size: number;
  mimeType: string;
}

export interface SessionQueueItem {
  id: number;
  session_id: number;
  content: string;
  position: number;
  source: string;
  attachments?: string | null;
  created_at: string;
}

export interface SessionAgentTask {
  id: number;
  session_id: number;
  subject: string;
  description: string;
  status: string;
  phase: string;
  created_at: string;
}

export interface SessionEvent {
  id: number;
  bot_id: number | null;
  session_id: number;
  run_id: number | null;
  kind: string;
  sender_role: string;
  content: string;
  payload?: unknown;
  message_id?: string | null;
  thread_id?: string | null;
  parent_message_id?: string | null;
  created_at: string;
}

export interface SessionRun {
  id: number;
  bot_id: number | null;
  session_id: number | null;
  project_id: number | null;
  trigger_type: string;
  trigger_ref: string;
  status: string;
  started_at?: string | null;
  finished_at?: string | null;
  input_summary?: string;
  output_summary?: string;
  error?: string;
  cost_usd?: number;
  created_at: string;
  updated_at?: string;
}

// ─── Bot types ──────────────────────────────────────────────────────

export interface Bot {
  id: number;
  owner_type: string;
  owner_id: number;
  name: string;
  description: string;
  avatar: string;
  default_project_id: number | null;
  main_session_id: number | null;
  status: string;
  settings?: unknown;
  created_at: string;
  updated_at: string;
}

export interface BotProject {
  bot_id: number;
  project_id: number;
  is_default: boolean;
  role: string;
  project_name?: string;
  project_description?: string;
  project_status?: string;
}

export interface BotMainResponse {
  bot: Bot;
  session: Session;
  main_session_id: number;
}

export interface BotGroup {
  id: number;
  owner_type: string;
  owner_id: number;
  name: string;
  description: string;
  status: string;
  settings?: unknown;
  created_by?: number | null;
  member_count: number;
  created_at: string;
  updated_at: string;
}

export interface BotGroupMember {
  id: number;
  group_id: number;
  bot_id: number;
  bot_name: string;
  bot_avatar: string;
  bot_status: string;
  role: string;
  enabled: boolean;
  joined_at: string;
}

export interface BotGroupMessage {
  id: number;
  group_id: number;
  sender_type: string;
  sender_bot_id: number | null;
  sender_bot_name: string;
  sender_user_id: number | null;
  to_bot_id: number | null;
  to_bot_name: string;
  kind: string;
  content: string;
  created_at: string;
}

export interface TokenPair {
  access_token: string;
  refresh_token: string;
  expires_in: number;
}

export interface HealthResponse {
  status: string;
  version: string;
  uptime_seconds: number;
  server_id: string;
  auth_enabled: boolean;
  api_version: number;
}

export interface ServerConfig {
  id: string;
  name: string;
  host: string;
  port: number;
  scheme: 'http' | 'https';
  isDefault: boolean;
  lastConnected?: string;
  authEnabled?: boolean;
}

export interface Notification {
  id: string;
  type: string;
  title: string;
  body: string;
  session_id?: number;
  read: boolean;
  created_at: string;
}

// ─── Repository types ─────────────────────────────────────────────

export interface Repository {
  id: number;
  name: string;
  path: string;
  git_remote?: string;
  default_branch?: string;
  created_at: string;
  updated_at: string;
}

export interface RepositoryStats {
  total_commits: number;
  total_branches: number;
  total_contributors: number;
  last_commit_date: string;
}

export interface BranchInfo {
  branches: string[];
  current_branch: string;
}

// Mirrors server/internal/api/response.go ProjectRepositoryBinding — the row
// shape of GET /api/projects/:id/repositories.
export interface ProjectRepositoryBinding {
  repository_id: number;
  name: string;
  path: string;
  repo_default_branch: string;
  project_default_branch: string;
}

export interface CommitEntry {
  hash: string;
  author: string;
  date: string;
  message: string;
}

export interface WorktreeEntry {
  id?: number;
  path: string;
  branch: string;
  is_current: boolean;
  has_changes: boolean;
  session_id?: string;
  workspace_path?: string;
}

export interface TreeNode {
  name: string;
  path: string;
  is_dir: boolean;
  children?: TreeNode[];
}

export interface FileEntry {
  name: string;
  path: string;
  type: 'file' | 'dir';
  size: number;
  mode: string;
}

export interface GitStatusResponse {
  modified: string[];
  added: string[];
  deleted: string[];
  untracked: string[];
}

export type ChangeStatus = 'A' | 'M' | 'D' | '?';

export interface ChangeEntry {
  path: string;
  status: ChangeStatus;
}

export interface RepositoryGitInfo {
  current_branch: string;
  branches: string[];
  has_changes: boolean;
}

export interface RepositoryDetail {
  id: number;
  name: string;
  path: string;
  default_branch: string;
  git: RepositoryGitInfo;
  files: { tree: TreeNode };
}

export interface FileContent {
  path: string;
  content: string;
  size: number;
}
