import type { Session } from '@/types/api';

export function makeSession(overrides: Partial<Session> = {}): Session {
  const rawId = overrides.id ?? String(overrides.session_id ?? 1);
  return {
    id: String(rawId),
    session_id: overrides.session_id ?? Number(rawId),
    kind: 'agent',
    title: 'session',
    name: 'session',
    project_id: null,
    bot_id: null,
    parent_session_id: null,
    status: 'queued',
    status_reason: '',
    source: 'user',
    source_ref: '',
    goal_condition: '',
    workspace_owned: 0,
    auto_start: 0,
    path: '',
    runtime: { agent_status: '', agent_session_id: '', runtime_status: '' },
    cli_type: 'claude',
    is_studio: 0,
    agent_status: '',
    changes_count: 0,
    ahead_count: 0,
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}
